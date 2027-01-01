/*
 * Copyright (c) 2025-2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package kernel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/utils"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	policyenginev1 "github.com/wso2/api-platform/sdk/core/policyengine"
)

// headerOp represents a single header operation (set, append, or remove)
type headerOp struct {
	opType string // "set", "append", or "remove"
	value  string // for set and append operations
}

// addAppendHeaderOps records an "append" header operation for each value in headersToAppend.
// Append preserves any existing header values (Envoy APPEND_IF_EXISTS_OR_ADD) — unlike "set",
// which overwrites. It mirrors how the HeadersToSet path feeds headerOps. A nil/empty map is a
// no-op, so policies that only set/remove headers are unaffected.
func addAppendHeaderOps(headerOps map[string][]*headerOp, headersToAppend map[string][]string) {
	for key, values := range headersToAppend {
		lk := strings.ToLower(key)
		for _, value := range values {
			headerOps[lk] = append(headerOps[lk], &headerOp{opType: "append", value: value})
		}
	}
}

// Mutations holds header and body mutations for request/response processing
type Mutations struct {
	HeaderMutation *extprocv3.HeaderMutation
	BodyMutation   *extprocv3.BodyMutation
}

// backendLabelPrefix marks a TargetUpstreamNameKey label that names a global Backend rather
// than one of the API's upstream definitions. Definition names cannot contain ':', so the two
// never collide.
const backendLabelPrefix = "backend:"

// lookupBackend resolves a global Backend by name. A variable so tests can substitute it.
var lookupBackend = policy.LookupBackend

// upstreamRedirectDirective captures the last dynamic-routing directive set by any policy in a
// chain — a named upstream definition of the API, a global Backend, or both. They share one
// last-write-wins slot: a policy result that sets either replaces the whole directive.
type upstreamRedirectDirective struct {
	name    *string
	backend *string
	// backendCluster, when set, is the cluster of the Backend revision the policy checked. The
	// request is routed to the Backend only while the Backend's record still names that cluster.
	backendCluster *string
	// backendKey fills a templated Backend's host. It is ignored for any other target.
	backendKey *string
}

// set records one policy result's routing mutation as the new live directive. Call once per
// policy result; nil/empty values leave it unchanged. A result that sets both is resolved by
// resolveUpstreamRedirect: the API's upstream definition when the API has one of that name,
// else the Backend. backendCluster and backendKey apply only with backend. For backendCluster,
// nil leaves the Backend unpinned, and any other value pins it, even an empty one, which no
// revision matches.
func (d *upstreamRedirectDirective) set(name, backend, backendCluster, backendKey *string) {
	hasName := name != nil && *name != ""
	hasBackend := backend != nil && *backend != ""
	if !hasName && !hasBackend {
		return
	}
	d.name, d.backend, d.backendCluster, d.backendKey = nil, nil, nil, nil
	if hasName {
		d.name = name
	}
	if hasBackend {
		d.backend = backend
		d.backendCluster = backendCluster
		d.backendKey = backendKey
	}
}

func (d upstreamRedirectDirective) isSet() bool {
	return d.name != nil || d.backend != nil
}

// settle narrows a directive that names both an upstream definition and a Backend to the one it
// routes to. A policy that named both (dynamic-endpoint's targetUpstream) lets the API's own
// upstream definition take precedence, so creating a Backend can never redirect an API away from
// a definition it declares. On a route the router cannot divert, the name also stays an upstream
// definition's, which is all it could mean before Backends existed: the request keeps the
// route's own upstream, as it always has there.
func (d upstreamRedirectDirective) settle(execCtx *PolicyExecutionContext) upstreamRedirectDirective {
	if d.name != nil && d.backend != nil {
		if _, local := execCtx.upstreamDefinitionPaths[*d.name]; local || !routeCanBeDiverted(execCtx) {
			d.backend, d.backendCluster, d.backendKey = nil, nil, nil
		} else {
			d.name = nil
		}
	}
	return d
}

// routeCanBeDiverted reports whether the router picks this route's cluster from the header the
// engine sets. The controller publishes a default cluster, or the Backend the route's own
// upstream names, for exactly those routes. Any other route has one fixed cluster (a GraphQLApi's
// route, an Agent's without upstream definitions): the router ignores the header there, so a
// redirect to a Backend would only prefix the Backend's base path to a request that still goes to
// the route's own upstream.
func routeCanBeDiverted(execCtx *PolicyExecutionContext) bool {
	return execCtx.defaultUpstreamCluster != "" || execCtx.defaultBackend != ""
}

// backendUnavailableError is a directive that named a global Backend this gateway does not
// hold, no longer holds at the revision the policy checked, can't reach without a valid key,
// may not reach at the host the key expands to, or can't reach from a route with a fixed upstream.
// The request fails closed with a 503, whichever the cause: falling back
// to the route's default upstream would send it to a backend the policy explicitly did not
// choose, and routing to the Backend's new revision would skip the policy's checks.
type backendUnavailableError struct {
	name string
	// revisionChanged reports that the Backend exists but has moved off the revision the policy
	// checked.
	revisionChanged bool
	// keyRejected reports that the Backend is templated and the directive carried no valid key.
	keyRejected bool
	// hostRefused reports that the host a templated Backend's key expands to is refused by the
	// gateway's network access control hostname rules.
	hostRefused bool
	// fixedRoute reports that the route has one fixed cluster, so the router can't send the
	// request to the Backend, whether or not this gateway holds it.
	fixedRoute bool
}

func (e *backendUnavailableError) Error() string {
	switch {
	case e.revisionChanged:
		return fmt.Sprintf("global backend %q changed after the policy checked it", e.name)
	case e.keyRejected:
		return fmt.Sprintf("global backend %q is templated and the request has no valid key for it", e.name)
	case e.hostRefused:
		return fmt.Sprintf("global backend %q expands to a host the network access control refuses", e.name)
	case e.fixedRoute:
		return fmt.Sprintf("the route has a fixed upstream and can't be diverted to global backend %q", e.name)
	}
	return fmt.Sprintf("global backend %q is not available on this gateway", e.name)
}

// upstreamRedirect is a directive resolved to the route it takes.
type upstreamRedirect struct {
	info          policyenginev1.UpstreamInfo
	label         string
	basePathKnown bool
	// host is the authority a templated Backend's key expanded to, which the gateway's dynamic
	// forward proxy resolves and connects to. It is empty for every other target.
	host string
}

// resolveUpstreamRedirect resolves a directive into a concrete route. ok=false with a nil error
// means the directive names no target: callers leave routing to the route's default, exactly as
// if no directive had been set. An upstream-definition name always resolves, to that
// definition's cluster, even when the API has no definition of that name; the router then
// answers 503, as it does for such a name on any route. A non-nil error (a
// *backendUnavailableError) means the request must fail closed.
func resolveUpstreamRedirect(execCtx *PolicyExecutionContext, d upstreamRedirectDirective) (r upstreamRedirect, ok bool, err error) {
	d = d.settle(execCtx)
	if d.backend != nil {
		if !routeCanBeDiverted(execCtx) {
			// The policy chose a Backend and nothing else. Leaving the request on the route's
			// own upstream would send it somewhere the policy did not choose.
			return upstreamRedirect{}, false, &backendUnavailableError{name: *d.backend, fixedRoute: true}
		}
		backend, found := lookupBackend(*d.backend)
		if !found {
			return upstreamRedirect{}, false, &backendUnavailableError{name: *d.backend}
		}
		if d.backendCluster != nil && backend.ClusterName != *d.backendCluster {
			// The Backend changed between the policy's check and this lookup. The check held for
			// the revision the policy saw, not for this one.
			return upstreamRedirect{}, false, &backendUnavailableError{name: *d.backend, revisionChanged: true}
		}
		var url, host string
		if backend.Templated() {
			// The key can only fill the placeholder inside the host's first label, so every host
			// the request can reach ends in the template's fixed domain. Without a valid key the
			// request fails closed: the dynamic forward proxy must never fall back to resolving
			// the client's own Host.
			key := ""
			if d.backendKey != nil {
				key = *d.backendKey
			}
			var expanded bool
			if url, host, expanded = backend.URLTemplate.Expand(key); !expanded {
				return upstreamRedirect{}, false, &backendUnavailableError{name: *d.backend, keyRejected: true}
			}
			// The key chooses the host, so the host is checked against the same hostname rules
			// an upstream URL is checked against when it is saved. The address rules apply after
			// DNS, in the router's resolved-address filter.
			if !templatedHostAllowed(backend.HostRule, host) {
				return upstreamRedirect{}, false, &backendUnavailableError{name: *d.backend, hostRefused: true}
			}
		}
		// The cluster is the one the Backend's record names, which the SDK accepts only as one of
		// that Backend's own clusters (BackendClusterPrefix + its name, optionally with a revision),
		// so a policy can never steer a request to another API's cluster or an internal one. The
		// record and its cluster come from the same revision, so the base path matches the endpoints.
		basePath := backend.BasePath
		if basePath == "" {
			// An empty target base path makes the Lua rewrite keep the API's own base path;
			// "/" tells it to forward the API-relative path as is.
			basePath = "/"
		}
		return upstreamRedirect{
			info:          policyenginev1.UpstreamInfo{ClusterName: backend.ClusterName, URL: url, BasePath: basePath},
			label:         backendLabelPrefix + backend.Name,
			basePathKnown: true,
			host:          host,
		}, true, nil
	}
	if d.name != nil {
		apiKind := execCtx.sharedCtx.APIKind
		apiId := execCtx.sharedCtx.APIId
		sanitizedDefName := sanitizeUpstreamDefinitionName(*d.name)
		clusterName := constants.UpstreamDefinitionClusterPrefix + string(apiKind) + "_" + apiId + "_" + sanitizedDefName
		r = upstreamRedirect{info: policyenginev1.UpstreamInfo{ClusterName: clusterName}, label: *d.name}
		if execCtx.upstreamDefinitionPaths != nil {
			if bp, found := execCtx.upstreamDefinitionPaths[*d.name]; found {
				r.info.BasePath = bp
				r.basePathKnown = true
			}
		}
		if !r.basePathKnown {
			slog.Warn("UpstreamName: target upstream base path not found in upstreamDefinitionPaths",
				"target_upstream", *d.name)
		}
		return r, true, nil
	}

	return upstreamRedirect{}, false, nil
}

// routingDecidedInBodyPhase reports whether the request's routing is settled in the request-body
// phase rather than the header phase: the chain buffers the request body, so Envoy forwards
// nothing until the body-phase policies have run. A streamed request is routed at the header
// phase, so its routing is never deferred.
func routingDecidedInBodyPhase(chain *registry.PolicyChain, execCtx *PolicyExecutionContext) bool {
	return chain != nil && chain.RequiresRequestBody && !execCtx.isStreamingRequest
}

// applyUpstreamRedirect writes a resolved dynamic-routing override to header ops and dynamic
// metadata: the existing x-target-upstream / TargetUpstreamClusterKey / TargetUpstreamNameKey
// mechanism Envoy's cluster_header routing consumes, plus the CurrentUpstreamKey object that
// always reflects the request's actual current destination for downstream consumers.
func applyUpstreamRedirect(
	execCtx *PolicyExecutionContext,
	headerOps map[string][]*headerOp,
	localDynamicMetadata map[string]map[string]interface{},
	pathMutation **string,
	r upstreamRedirect,
) {
	extProcNS := constants.ExtProcFilterName
	info, label, basePathKnown := r.info, r.label, r.basePathKnown

	headerOps[constants.TargetUpstreamHeader] = append(headerOps[constants.TargetUpstreamHeader], &headerOp{
		opType: "set",
		value:  info.ClusterName,
	})
	setTargetUpstreamHost(execCtx, headerOps, r.host)

	if execCtx.dynamicMetadata[extProcNS] == nil {
		execCtx.dynamicMetadata[extProcNS] = make(map[string]interface{})
	}
	if localDynamicMetadata[extProcNS] == nil {
		localDynamicMetadata[extProcNS] = make(map[string]interface{})
	}

	execCtx.dynamicMetadata[extProcNS][constants.TargetUpstreamClusterKey] = info.ClusterName
	execCtx.dynamicMetadata[extProcNS][constants.TargetUpstreamNameKey] = label
	execCtx.dynamicMetadata[extProcNS][constants.CurrentUpstreamKey] = info.ToMap()

	localDynamicMetadata[extProcNS]["api_context"] = execCtx.apiContext
	localDynamicMetadata[extProcNS]["upstream_base_path"] = execCtx.upstreamBasePath
	localDynamicMetadata[extProcNS][constants.CurrentUpstreamKey] = info.ToMap()

	if basePathKnown {
		localDynamicMetadata[extProcNS]["target_upstream_base_path"] = info.BasePath
		execCtx.dynamicMetadata[extProcNS]["target_upstream_base_path"] = info.BasePath

		// Surface the raw request path as metadata["path"] so Lua rewrites :path once;
		// guard so an earlier path-changing policy (e.g. request-rewrite) isn't clobbered.
		if *pathMutation == nil {
			rawPath := execCtx.requestBodyCtx.Path
			*pathMutation = &rawPath
		}
	}
}

// setTargetUpstreamHost sets the host a templated Backend's key expanded to. When the request
// goes anywhere else it removes the header if the client sent it or a policy set it, so only the
// engine ever chooses the host the dynamic forward proxy resolves. The engine's op is the last
// one for the header, so a policy's HeadersToSet can't override it.
func setTargetUpstreamHost(execCtx *PolicyExecutionContext, headerOps map[string][]*headerOp, host string) {
	name := constants.TargetUpstreamHostHeader
	if host != "" {
		headerOps[name] = append(headerOps[name], &headerOp{opType: "set", value: host})
		return
	}
	_, setByPolicy := headerOps[name]
	sentByClient := execCtx.requestBodyCtx != nil && execCtx.requestBodyCtx.Headers != nil &&
		len(execCtx.requestBodyCtx.Headers.Get(name)) > 0
	if setByPolicy || sentByClient {
		headerOps[name] = append(headerOps[name], &headerOp{opType: "remove"})
	}
}

// applyRouteDefault routes a request no policy redirected to the route's own upstream. A route
// whose upstream names a global Backend resolves it now, through the same path as a policy's
// fixed target: the Backend's current revision cluster and base path, and a 503 when the Backend
// doesn't exist or is templated (no policy supplied a key). Every other route keeps its
// compiled-in default cluster. A route with neither is left alone.
func applyRouteDefault(
	execCtx *PolicyExecutionContext,
	headerOps map[string][]*headerOp,
	localDynamicMetadata map[string]map[string]interface{},
	pathMutation **string,
) error {
	if execCtx.defaultBackend != "" {
		// Pinned to the revision the request was bound to, so policies and routing agree on
		// the base path and endpoints; a Backend that moved since gets the revision-changed 503.
		name, pin := execCtx.defaultBackend, execCtx.defaultBackendPin
		redirect, ok, err := resolveUpstreamRedirect(execCtx, upstreamRedirectDirective{backend: &name, backendCluster: &pin})
		if err != nil {
			return err
		}
		if ok {
			applyUpstreamRedirect(execCtx, headerOps, localDynamicMetadata, pathMutation, redirect)
		}
		return nil
	}
	if execCtx.defaultUpstreamCluster != "" {
		applyDefaultUpstream(execCtx, headerOps, localDynamicMetadata)
	}
	return nil
}

// defaultBackendBinding binds a request to the Backend its route's own upstream names: the
// default upstream policies see (the current revision's cluster and base path), and that
// revision's cluster as the pin routing holds the request to. While the Backend doesn't exist
// there is no default upstream, and the pin is empty, which no revision matches.
func defaultBackendBinding(name string) (*policyenginev1.UpstreamInfo, string) {
	backend, found := lookupBackend(name)
	if !found {
		return nil, ""
	}
	info := &policyenginev1.UpstreamInfo{ClusterName: backend.ClusterName, BasePath: backend.BasePath}
	if info.BasePath == "" {
		info.BasePath = "/"
	}
	return info, backend.ClusterName
}

// applyDefaultUpstream writes the route's compiled-in default upstream to header ops and
// dynamic metadata when no dynamic-routing policy overrode it — mirrors applyUpstreamRedirect
// for the no-override path, so CurrentUpstreamKey is always present either way.
func applyDefaultUpstream(
	execCtx *PolicyExecutionContext,
	headerOps map[string][]*headerOp,
	localDynamicMetadata map[string]map[string]interface{},
) {
	extProcNS := constants.ExtProcFilterName

	headerOps[constants.TargetUpstreamHeader] = append(headerOps[constants.TargetUpstreamHeader], &headerOp{
		opType: "set",
		value:  execCtx.defaultUpstreamCluster,
	})
	setTargetUpstreamHost(execCtx, headerOps, "")

	if execCtx.dynamicMetadata[extProcNS] == nil {
		execCtx.dynamicMetadata[extProcNS] = make(map[string]interface{})
	}
	if localDynamicMetadata[extProcNS] == nil {
		localDynamicMetadata[extProcNS] = make(map[string]interface{})
	}

	localDynamicMetadata[extProcNS]["api_context"] = execCtx.apiContext
	localDynamicMetadata[extProcNS]["upstream_base_path"] = execCtx.upstreamBasePath

	// execCtx.defaultUpstream should always be set alongside defaultUpstreamCluster, but fall
	// back to a partial UpstreamInfo built from the cluster name so CurrentUpstreamKey is never
	// silently dropped (e.g. during a rolling upgrade against an older gateway-controller that
	// doesn't yet send the full "default_upstream" metadata field).
	info := execCtx.defaultUpstream
	if info == nil {
		info = &policyenginev1.UpstreamInfo{
			ClusterName: execCtx.defaultUpstreamCluster,
			BasePath:    execCtx.upstreamBasePath,
		}
	}
	execCtx.dynamicMetadata[extProcNS][constants.CurrentUpstreamKey] = info.ToMap()
	localDynamicMetadata[extProcNS][constants.CurrentUpstreamKey] = info.ToMap()
}

// RequestTranslationResult holds the output of translateRequestActionsCore.
type RequestTranslationResult struct {
	HeaderMutation  *extprocv3.HeaderMutation
	BodyMutation    *extprocv3.BodyMutation
	AnalyticsData   map[string]any
	DynamicMetadata map[string]map[string]interface{}
	Mutations       RequestMutations
	ImmediateResp   *extprocv3.ProcessingResponse
}

// translateRequestActionsCore is the shared implementation for request translation
func translateRequestActionsCore(result *executor.RequestExecutionResult, execCtx *PolicyExecutionContext) (*RequestTranslationResult, error) {

	// Check for short-circuit with immediate response
	if result.ShortCircuited && result.FinalAction != nil {
		if immResp, ok := result.FinalAction.(policy.ImmediateResponse); ok {
			// Preserve request-phase analytics metadata from policies executed before
			// the short-circuit action so immediate responses still include it.
			shortCircuitAnalyticsData := make(map[string]any)
			for key, value := range execCtx.analyticsMetadata {
				shortCircuitAnalyticsData[key] = value
			}
			for _, policyResult := range result.Results {
				if policyResult.Skipped || policyResult.Action == nil {
					continue
				}
				mods, ok := policyResult.Action.(policy.UpstreamRequestModifications)
				if !ok {
					continue
				}
				if mods.AnalyticsMetadata != nil {
					for key, value := range mods.AnalyticsMetadata {
						shortCircuitAnalyticsData[key] = value
					}
				}

				dropAction := mods.AnalyticsHeaderFilter
				if dropAction.Action != "" || len(dropAction.Headers) > 0 {
					originalHeaders := execCtx.requestBodyCtx.Headers.GetAll()
					shortCircuitAnalyticsData[analytics.RequestHeadersKey] = finalizeAnalyticsHeaders(dropAction, originalHeaders)
				}
			}
			if immResp.AnalyticsMetadata != nil {
				for key, value := range immResp.AnalyticsMetadata {
					shortCircuitAnalyticsData[key] = value
				}
			}

			response := &extprocv3.ProcessingResponse{
				Response: &extprocv3.ProcessingResponse_ImmediateResponse{
					ImmediateResponse: buildImmediateResponse(immResp),
				},
			}

			// Handle analytics metadata for immediate response
			analyticsStruct, err := buildAnalyticsStruct(shortCircuitAnalyticsData, execCtx)
			if err != nil {
				return nil, fmt.Errorf("failed to build analytics metadata for immediate response: %w", err)
			}
			response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, immResp.DynamicMetadata)
			return &RequestTranslationResult{ImmediateResp: response}, nil
		}
	}

	out := &RequestTranslationResult{
		AnalyticsData:   make(map[string]any),
		DynamicMetadata: make(map[string]map[string]interface{}),
		HeaderMutation:  &extprocv3.HeaderMutation{},
	}

	// Build final action by resolving conflicting header operations
	headerOps := make(map[string][]*headerOp)
	var finalBodyLength int
	bodyModified := false
	// A routing directive selected during request headers remains active during
	// request-body processing unless a body-phase policy explicitly replaces it.
	// UpstreamName == nil means "no change"; applying the default upstream here
	// would otherwise undo a header-phase additional-provider selection. The
	// directive, with any Backend revision pin, comes from the engine's own
	// per-request state, not from dynamic metadata, which policies can write.
	directive := execCtx.routing // Track the last dynamic-routing directive

	// Seed analyticsData from execution context so data set in a previous phase
	// (e.g. request_headers captured during the request-headers phase) is carried
	// forward when this function is called again for the request-body phase.
	for key, value := range execCtx.analyticsMetadata {
		out.AnalyticsData[key] = value
	}

	path := execCtx.requestBodyCtx.Path

	// Collect all operations in order
	for _, policyResult := range result.Results {
		if policyResult.Skipped {
			continue
		}

		if policyResult.Action != nil {
			if mods, ok := policyResult.Action.(policy.UpstreamRequestModifications); ok {
				// Collect SetHeader operations (deprecated flat field)
				for key, value := range mods.HeadersToSet {
					headerOps[strings.ToLower(key)] = append(headerOps[strings.ToLower(key)], &headerOp{opType: "set", value: value})
				}

				// Collect AppendHeader operations (preserve existing values)
				addAppendHeaderOps(headerOps, mods.HeadersToAppend)

				// Collect RemoveHeader operations (deprecated flat field)
				for _, key := range mods.HeadersToRemove {
					headerOps[strings.ToLower(key)] = append(headerOps[strings.ToLower(key)], &headerOp{opType: "remove", value: ""})
				}

				// Handle body modifications (last one wins)
				if mods.Body != nil {
					out.BodyMutation = &extprocv3.BodyMutation{
						Mutation: &extprocv3.BodyMutation_Body{
							Body: mods.Body,
						},
					}
					finalBodyLength = len(mods.Body)
					bodyModified = true
				}

				if mods.QueryParametersToAdd != nil {
					path = utils.AddQueryParametersToPath(path, mods.QueryParametersToAdd)
					out.Mutations.Path = &path
				}

				if mods.QueryParametersToRemove != nil {
					path = utils.RemoveQueryParametersFromPath(path, mods.QueryParametersToRemove)
					out.Mutations.Path = &path
				}

				if mods.Path != nil {
					out.Mutations.Path = mods.Path
				}

				if mods.Host != nil {
					out.Mutations.Host = mods.Host
				}

				if mods.Method != nil {
					out.Mutations.Method = mods.Method
				}

				// Collect analytics metadata from policies
				if mods.AnalyticsMetadata != nil {
					for key, value := range mods.AnalyticsMetadata {
						out.AnalyticsData[key] = value
						// Store in execution context for preservation across phases
						execCtx.analyticsMetadata[key] = value
					}
				}

				// Collect dynamic metadata from policies
				if mods.DynamicMetadata != nil {
					mergeDynamicMetadata(out.DynamicMetadata, mods.DynamicMetadata)
					mergeDynamicMetadata(execCtx.dynamicMetadata, mods.DynamicMetadata)
				}

				dropAction := mods.AnalyticsHeaderFilter
				if dropAction.Action != "" || len(dropAction.Headers) > 0 {
					slog.Debug("Translator: Found analytics header filter action (REQUEST)",
						"action", dropAction.Action,
						"headers", dropAction.Headers,
						"headers_count", len(dropAction.Headers))

					// Set the finalized headers to the analytics data
					originalHeaders := execCtx.requestBodyCtx.Headers.GetAll()
					finalizedHeaders := finalizeAnalyticsHeaders(dropAction, originalHeaders)
					out.AnalyticsData[analytics.RequestHeadersKey] = finalizedHeaders
					execCtx.analyticsMetadata[analytics.RequestHeadersKey] = finalizedHeaders
				}

				// Handle UpstreamName / BackendName for dynamic cluster routing (last one wins)
				directive.set(mods.UpstreamName, mods.BackendName, mods.BackendClusterName, mods.BackendKey)
			}
		}
	}

	// Handle dynamic cluster routing via header. When a policy sets UpstreamName, resolve it
	// and set the x-target-upstream header directly; if it can't be resolved, fall back to the
	// route's default exactly as if no directive had been set. ClearRouteCache is always
	// enabled so Envoy can re-evaluate routing.
	applied := false
	if directive.isSet() {
		redirect, ok, err := resolveUpstreamRedirect(execCtx, directive)
		if err != nil {
			return nil, err
		}
		if ok {
			applyUpstreamRedirect(execCtx, headerOps, out.DynamicMetadata, &out.Mutations.Path, redirect)
			applied = true
		}
	}
	if !applied {
		if err := applyRouteDefault(execCtx, headerOps, out.DynamicMetadata, &out.Mutations.Path); err != nil {
			return nil, err
		}
	}

	// Always pass api_context and upstream_base_path in dynamic metadata when path rewrite is requested
	// This allows the Lua filter to properly compute the final upstream path
	if out.Mutations.Path != nil {
		extProcNS := constants.ExtProcFilterName
		if out.DynamicMetadata[extProcNS] == nil {
			out.DynamicMetadata[extProcNS] = make(map[string]interface{})
		}
		// Only set if not already set by UpstreamName handling above
		if _, ok := out.DynamicMetadata[extProcNS]["api_context"]; !ok {
			out.DynamicMetadata[extProcNS]["api_context"] = execCtx.apiContext
		}
		if _, ok := out.DynamicMetadata[extProcNS]["upstream_base_path"]; !ok {
			out.DynamicMetadata[extProcNS]["upstream_base_path"] = execCtx.upstreamBasePath
		}
	}

	// Re-compress request body if a policy modified it, to preserve the original Content-Encoding.
	// If no policy modified the body, the original compressed bytes are forwarded unchanged.
	if bodyModified && execCtx.requestContentEncoding != "" {
		finalBodyLength = recompressModifiedRequestBody(execCtx, out.BodyMutation, headerOps)
	}

	// Remove any content-length headers from policy operations if we're managing it ourselves
	if bodyModified {
		delete(headerOps, "content-length")
	}

	// Build HeaderMutation with conflict resolution and merge with existing mutations
	mergeHeaderMutations(out.HeaderMutation, headerOps)

	// Set Content-Length header once after all policies have been processed
	if bodyModified {
		setContentLengthHeader(out.HeaderMutation, finalBodyLength)
	}

	return out, nil
}

// recompressModifiedRequestBody re-compresses a policy-modified request body so the
// bytes forwarded upstream still match the Content-Encoding the client sent, and
// returns the length to advertise as Content-Length.
//
// It is shared by every path that can emit a modified request body — the header-phase
// translation and the header+body merge used by the inline no-body and deferred
// (body-phase-bound) paths — because the failure mode is silent: plaintext bytes still
// labelled `content-encoding: gzip` reach the upstream, which then fails to inflate
// them. Only re-encoding can fix that; on failure the header is dropped instead, so
// the upstream at least sees an honest description of what it received.
func recompressModifiedRequestBody(
	execCtx *PolicyExecutionContext,
	bodyMutation *extprocv3.BodyMutation,
	headerOps map[string][]*headerOp,
) int {
	mutated, ok := bodyMutation.GetMutation().(*extprocv3.BodyMutation_Body)
	if !ok {
		// A streamed mutation is recompressed per chunk on its own path.
		return 0
	}

	recompressed, err := recompressBody(mutated.Body, execCtx.requestContentEncoding)
	if err != nil {
		slog.Warn("Failed to re-compress request body, sending uncompressed",
			"encoding", execCtx.requestContentEncoding,
			"error", err,
		)
		// Remove Content-Encoding so the upstream does not try to decompress an uncompressed body.
		headerOps["content-encoding"] = append(headerOps["content-encoding"], &headerOp{opType: "remove", value: ""})
		return len(mutated.Body)
	}
	mutated.Body = recompressed
	return len(recompressed)
}

// buildImmediateResponse is the single construction site for an ext_proc
// ImmediateResponse produced by a policy short-circuit — an auth denial, a rate
// limit, a guardrail rejection. Every phase routes through it so a new
// short-circuit path cannot be added that builds one a different way.
//
// Engine-generated faults (handlePolicyError, handlePayloadTooLarge) deliberately
// do NOT come through here: an internal failure stays a sterile generic response
// built from nothing but its own error kind (error-handling.md).
func buildImmediateResponse(immResp policy.ImmediateResponse) *extprocv3.ImmediateResponse {
	return &extprocv3.ImmediateResponse{
		Status:  &typev3.HttpStatus{Code: typev3.StatusCode(immResp.StatusCode)},
		Headers: buildHeaderValueOptions(immResp.Headers),
		Body:    immResp.Body,
	}
}

// collectShortCircuitAnalytics builds the analytics payload for a rejection raised
// part-way through a chain: everything the policies that already ran contributed, then
// the rejecting policy's own metadata on top.
//
// Dropping the earlier contributions would make a denied request lose fields in — or
// vanish from — traffic logging, because an ImmediateResponse is the only ext_proc
// response that request will produce. That is worst on the deferred (body-phase-bound)
// path: its request-headers response carries no policy metadata at all, so there is no
// earlier response for the ALS line to have picked anything up from.
//
// headerResults and bodyResults may each be nil, for a caller where that phase has not
// run.
func collectShortCircuitAnalytics(
	execCtx *PolicyExecutionContext,
	headerResults []executor.RequestHeaderPolicyResult,
	bodyResults []executor.RequestPolicyResult,
	immResp policy.ImmediateResponse,
) map[string]any {
	out := make(map[string]any, len(execCtx.analyticsMetadata)+len(immResp.AnalyticsMetadata))
	maps.Copy(out, execCtx.analyticsMetadata)

	for _, pr := range headerResults {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		if mods, ok := pr.Action.(policy.UpstreamRequestHeaderModifications); ok {
			mergePolicyAnalytics(execCtx, out, mods.AnalyticsMetadata, mods.AnalyticsHeaderFilter)
		}
	}
	for _, pr := range bodyResults {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		if mods, ok := pr.Action.(policy.UpstreamRequestModifications); ok {
			mergePolicyAnalytics(execCtx, out, mods.AnalyticsMetadata, mods.AnalyticsHeaderFilter)
		}
	}

	// The rejecting policy wins on any key it also sets.
	maps.Copy(out, immResp.AnalyticsMetadata)

	// Attribute the outcome to the policy layer. This is the one place where being
	// short-circuited by a policy is known as a fact rather than inferred from a
	// status code: an auth denial and an upstream's own 401 are indistinguishable
	// downstream otherwise, and a success-rate dashboard that cannot separate them
	// blames the agent for the gateway's rejections. Written last, and not
	// overridable by a policy, because it describes what the engine did rather than
	// anything a policy observed.
	//
	// Which of the two policy-layer reasons it is depends on the status: a policy
	// can answer a request as well as refuse it, and a managed Agent Card served
	// with a 200 or a conditional-GET 304 is not a denial.
	out[TerminalReasonKey] = terminalReasonForImmediateResponse(immResp.StatusCode)
	return out
}

// mergePolicyAnalytics folds one policy result's analytics contribution into dest,
// resolving its header filter against the request headers as they stand.
func mergePolicyAnalytics(
	execCtx *PolicyExecutionContext,
	dest map[string]any,
	metadata map[string]any,
	dropAction policy.DropHeaderAction,
) {
	maps.Copy(dest, metadata)
	if dropAction.Action != "" || len(dropAction.Headers) > 0 {
		dest[analytics.RequestHeadersKey] = finalizeAnalyticsHeaders(dropAction, execCtx.requestBodyCtx.Headers.GetAll())
	}
}

// requestHeaderShortCircuitResponse builds the ImmediateResponse for a
// request-header policy that short-circuited, or reports handled=false when the
// chain did not short-circuit with one. Shared by the header-phase translator and
// the deferred (body-phase) binding path, where header policies run late and can
// short-circuit there instead.
func requestHeaderShortCircuitResponse(
	result *executor.RequestHeaderExecutionResult,
	execCtx *PolicyExecutionContext,
) (*extprocv3.ProcessingResponse, bool, error) {
	if !result.ShortCircuited || result.FinalAction == nil {
		return nil, false, nil
	}
	immResp, ok := result.FinalAction.(policy.ImmediateResponse)
	if !ok {
		return nil, false, nil
	}

	response := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ImmediateResponse{
			ImmediateResponse: buildImmediateResponse(immResp),
		},
	}

	// Preserve request-header-phase analytics metadata from policies that executed
	// before the short-circuit (e.g. request headers captured by the collector system
	// policy) so an immediate response like a 401 still carries it to the ALS access
	// log. Without this, a short-circuiting policy (auth) drops the metadata of any
	// earlier policy and the global traffic-logging publisher's line for that denied
	// request would be missing it.
	shortCircuitAnalyticsData := collectShortCircuitAnalytics(execCtx, result.Results, nil, immResp)

	analyticsStruct, err := buildAnalyticsStruct(shortCircuitAnalyticsData, execCtx)
	if err != nil {
		return nil, true, fmt.Errorf("failed to build analytics metadata for immediate response: %w", err)
	}
	response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, immResp.DynamicMetadata)
	return response, true, nil
}

// TranslateRequestHeaderActions converts a RequestHeaderExecutionResult (from ExecuteRequestHeaderPolicies)
// to an ext_proc response. The ModeOverride instructs Envoy on how to deliver the remaining phases.
func TranslateRequestHeaderActions(result *executor.RequestHeaderExecutionResult, chain *registry.PolicyChain, execCtx *PolicyExecutionContext) (*extprocv3.ProcessingResponse, error) {
	if response, handled, err := requestHeaderShortCircuitResponse(result, execCtx); handled {
		return response, err
	}

	// Collect header ops, path/method mutations, and analytics from all results
	headerOps := make(map[string][]*headerOp)
	analyticsData := make(map[string]any)
	dynamicMetadata := make(map[string]map[string]interface{})
	headerMutation := &extprocv3.HeaderMutation{}

	path := execCtx.requestBodyCtx.Path
	var mutations RequestMutations
	var directive upstreamRedirectDirective

	for _, pr := range result.Results {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		mods, ok := pr.Action.(policy.UpstreamRequestHeaderModifications)
		if !ok {
			continue
		}
		for k, v := range mods.HeadersToSet {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "set", value: v})
		}
		addAppendHeaderOps(headerOps, mods.HeadersToAppend)
		for _, k := range mods.HeadersToRemove {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "remove", value: ""})
		}
		if mods.QueryParametersToAdd != nil {
			path = utils.AddQueryParametersToPath(path, mods.QueryParametersToAdd)
			mutations.Path = &path
		}
		if mods.QueryParametersToRemove != nil {
			path = utils.RemoveQueryParametersFromPath(path, mods.QueryParametersToRemove)
			mutations.Path = &path
		}
		if mods.Path != nil {
			mutations.Path = mods.Path
		}
		if mods.Host != nil {
			mutations.Host = mods.Host
		}
		if mods.Method != nil {
			mutations.Method = mods.Method
		}
		directive.set(mods.UpstreamName, mods.BackendName, mods.BackendClusterName, mods.BackendKey)
		if mods.AnalyticsMetadata != nil {
			for key, value := range mods.AnalyticsMetadata {
				analyticsData[key] = value
				execCtx.analyticsMetadata[key] = value
			}
		}
		if mods.DynamicMetadata != nil {
			mergeDynamicMetadata(dynamicMetadata, mods.DynamicMetadata)
			mergeDynamicMetadata(execCtx.dynamicMetadata, mods.DynamicMetadata)
		}
		dropAction := mods.AnalyticsHeaderFilter
		if dropAction.Action != "" || len(dropAction.Headers) > 0 {
			originalHeaders := execCtx.requestBodyCtx.Headers.GetAll()
			finalizedHeaders := finalizeAnalyticsHeaders(dropAction, originalHeaders)
			analyticsData[analytics.RequestHeadersKey] = finalizedHeaders
			execCtx.analyticsMetadata[analytics.RequestHeadersKey] = finalizedHeaders
		}
	}

	// Handle dynamic cluster routing
	applied := false
	if directive.isSet() {
		directive = directive.settle(execCtx)
		redirect, ok, err := resolveUpstreamRedirect(execCtx, directive)
		var missing *backendUnavailableError
		switch {
		case errors.As(err, &missing) && routingDecidedInBodyPhase(chain, execCtx):
			// A body-phase policy runs before the request is forwarded and may still choose
			// another target, so the missing Backend is decided there: execCtx.routing carries
			// the choice and its pin into the body phase, which fails closed if nothing
			// replaced it. Until then the body policies see the route's own upstream, not an
			// upstream definition an earlier header policy chose.
			execCtx.routing = directive
			execCtx.noteRouteDefault()
		case err != nil:
			return nil, err
		case ok:
			applyUpstreamRedirect(execCtx, headerOps, dynamicMetadata, &mutations.Path, redirect)
			execCtx.routing = directive
			applied = true
			if directive.backend != nil {
				// The request now goes to the Backend, so a body-phase policy sees its upstream,
				// as it sees an upstream definition a header policy redirects to.
				execCtx.noteBackendRedirect(redirect.info)
			}
		}
	}
	if !applied {
		err := applyRouteDefault(execCtx, headerOps, dynamicMetadata, &mutations.Path)
		var missing *backendUnavailableError
		switch {
		case errors.As(err, &missing) && routingDecidedInBodyPhase(chain, execCtx):
			// A body-phase policy may still route the request elsewhere; the body phase applies
			// the route's default again and fails closed if the Backend is still missing.
		case err != nil:
			return nil, err
		}
	}

	mergeHeaderMutations(headerMutation, headerOps)

	response := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestHeaders{
			RequestHeaders: &extprocv3.HeadersResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation:  headerMutation,
					ClearRouteCache: true,
				},
			},
		},
		ModeOverride: execCtx.getModeOverride(),
	}

	execCtx.noteRoutedPath(mutations.Path)
	analyticsStruct, err := buildAnalyticsStruct(analyticsData, execCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
	}
	response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, &mutations, dynamicMetadata)

	return response, nil
}

// mergedRequestResult holds the combined output of a request-header pass and a
// request-body pass over the same chain, ready to be wrapped in whichever ext_proc
// phase response the caller owes Envoy.
type mergedRequestResult struct {
	HeaderMutation  *extprocv3.HeaderMutation
	BodyMutation    *extprocv3.BodyMutation
	AnalyticsData   map[string]any
	DynamicMetadata map[string]map[string]interface{}
	Mutations       RequestMutations
	ImmediateResp   *extprocv3.ProcessingResponse
}

// TranslateRequestHeaderActionsWithBodyMerge merges results from both the request-headers
// phase and the request-body phase into a single RequestHeaders ext_proc response.
// This is used when a request carries no body (GET, Content-Length: 0, EndOfStream in headers)
// so body policies are executed inline during the headers phase.
func TranslateRequestHeaderActionsWithBodyMerge(
	headerResult *executor.RequestHeaderExecutionResult,
	bodyResult *executor.RequestExecutionResult,
	execCtx *PolicyExecutionContext,
) (*extprocv3.ProcessingResponse, error) {
	merged, err := mergeRequestHeaderAndBodyResults(headerResult, bodyResult, execCtx)
	if err != nil {
		return nil, err
	}
	if merged.ImmediateResp != nil {
		return merged.ImmediateResp, nil
	}

	response := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestHeaders{
			RequestHeaders: &extprocv3.HeadersResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation:  merged.HeaderMutation,
					BodyMutation:    merged.BodyMutation,
					ClearRouteCache: true,
				},
			},
		},
		ModeOverride: execCtx.getModeOverride(),
	}

	execCtx.noteRoutedPath(merged.Mutations.Path)
	analyticsStruct, err := buildAnalyticsStruct(merged.AnalyticsData, execCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
	}
	response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, &merged.Mutations, merged.DynamicMetadata)
	return response, nil
}

// TranslateRequestBodyActionsWithHeaderMerge is the mirror image of
// TranslateRequestHeaderActionsWithBodyMerge, for a route whose policy chain is
// only selected at the request-body callback: both the header-phase and body-phase
// policies run there, so both sets of mutations must be emitted on the *body*
// response. This is the one place where a header mutation is not carried by the
// header-phase response — see the deferred-binding path in execution_context.go.
func TranslateRequestBodyActionsWithHeaderMerge(
	headerResult *executor.RequestHeaderExecutionResult,
	bodyResult *executor.RequestExecutionResult,
	execCtx *PolicyExecutionContext,
) (*extprocv3.ProcessingResponse, error) {
	merged, err := mergeRequestHeaderAndBodyResults(headerResult, bodyResult, execCtx)
	if err != nil {
		return nil, err
	}
	if merged.ImmediateResp != nil {
		return merged.ImmediateResp, nil
	}

	response := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestBody{
			RequestBody: &extprocv3.BodyResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation:  merged.HeaderMutation,
					BodyMutation:    merged.BodyMutation,
					ClearRouteCache: true,
				},
			},
		},
		// getModeOverride returns nil for a body-phase-bound route: Envoy applies a
		// ModeOverride only on responses to header callbacks and ignores it on body
		// callbacks, so the resolved chain's response-body mode is returned later,
		// from the response-header callback.
		ModeOverride: execCtx.getModeOverride(),
	}

	execCtx.noteRoutedPath(merged.Mutations.Path)
	analyticsStruct, err := buildAnalyticsStruct(merged.AnalyticsData, execCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
	}
	response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, &merged.Mutations, merged.DynamicMetadata)
	return response, nil
}

// mergeRequestHeaderAndBodyResults collects the mutations, analytics and dynamic
// metadata of a header pass and a body pass over one chain into a single result.
// Either pass may short-circuit; the first that does produces the ImmediateResp.
func mergeRequestHeaderAndBodyResults(
	headerResult *executor.RequestHeaderExecutionResult,
	bodyResult *executor.RequestExecutionResult,
	execCtx *PolicyExecutionContext,
) (*mergedRequestResult, error) {
	// A header-phase short-circuit is only reachable on the deferred-binding path,
	// where header policies run at the body callback. The inline no-body path calls
	// this only after header policies have already been found not to short-circuit,
	// so the check is inert there.
	if response, handled, err := requestHeaderShortCircuitResponse(headerResult, execCtx); handled {
		if err != nil {
			return nil, err
		}
		return &mergedRequestResult{ImmediateResp: response}, nil
	}

	if bodyResult.ShortCircuited && bodyResult.FinalAction != nil {
		if immResp, ok := bodyResult.FinalAction.(policy.ImmediateResponse); ok {
			response := &extprocv3.ProcessingResponse{
				Response: &extprocv3.ProcessingResponse_ImmediateResponse{
					ImmediateResponse: buildImmediateResponse(immResp),
				},
			}
			// Both phases' earlier results count here: on the deferred path the
			// header policies ran in this same callback, so their analytics have
			// never been emitted on any previous response.
			analyticsStruct, err := buildAnalyticsStruct(
				collectShortCircuitAnalytics(execCtx, headerResult.Results, bodyResult.Results, immResp), execCtx)
			if err != nil {
				return nil, fmt.Errorf("failed to build analytics metadata for immediate response: %w", err)
			}
			response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, immResp.DynamicMetadata)
			return &mergedRequestResult{ImmediateResp: response}, nil
		}
	}

	headerOps := make(map[string][]*headerOp)
	analyticsData := make(map[string]any)
	dynamicMetadata := make(map[string]map[string]interface{})
	headerMutation := &extprocv3.HeaderMutation{}
	var mutations RequestMutations
	var bodyMutation *extprocv3.BodyMutation
	var finalBodyLength int
	bodyModified := false
	var directive upstreamRedirectDirective

	path := execCtx.requestBodyCtx.Path

	// Collect mutations from header-phase policies (UpstreamRequestHeaderModifications).
	for _, pr := range headerResult.Results {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		mods, ok := pr.Action.(policy.UpstreamRequestHeaderModifications)
		if !ok {
			continue
		}
		for k, v := range mods.HeadersToSet {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "set", value: v})
		}
		addAppendHeaderOps(headerOps, mods.HeadersToAppend)
		for _, k := range mods.HeadersToRemove {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "remove", value: ""})
		}
		if mods.QueryParametersToAdd != nil {
			path = utils.AddQueryParametersToPath(path, mods.QueryParametersToAdd)
			mutations.Path = &path
		}
		if mods.QueryParametersToRemove != nil {
			path = utils.RemoveQueryParametersFromPath(path, mods.QueryParametersToRemove)
			mutations.Path = &path
		}
		if mods.Path != nil {
			mutations.Path = mods.Path
		}
		if mods.Host != nil {
			mutations.Host = mods.Host
		}
		if mods.Method != nil {
			mutations.Method = mods.Method
		}
		directive.set(mods.UpstreamName, mods.BackendName, mods.BackendClusterName, mods.BackendKey)
		if mods.AnalyticsMetadata != nil {
			for key, value := range mods.AnalyticsMetadata {
				analyticsData[key] = value
				execCtx.analyticsMetadata[key] = value
			}
		}
		if mods.DynamicMetadata != nil {
			mergeDynamicMetadata(dynamicMetadata, mods.DynamicMetadata)
			mergeDynamicMetadata(execCtx.dynamicMetadata, mods.DynamicMetadata)
		}
		dropAction := mods.AnalyticsHeaderFilter
		if dropAction.Action != "" || len(dropAction.Headers) > 0 {
			originalHeaders := execCtx.requestBodyCtx.Headers.GetAll()
			finalizedHeaders := finalizeAnalyticsHeaders(dropAction, originalHeaders)
			analyticsData[analytics.RequestHeadersKey] = finalizedHeaders
			execCtx.analyticsMetadata[analytics.RequestHeadersKey] = finalizedHeaders
		}
	}

	// Collect mutations from body-phase policies (UpstreamRequestModifications).
	for _, pr := range bodyResult.Results {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		mods, ok := pr.Action.(policy.UpstreamRequestModifications)
		if !ok {
			continue
		}
		for k, v := range mods.HeadersToSet {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "set", value: v})
		}
		addAppendHeaderOps(headerOps, mods.HeadersToAppend)
		for _, k := range mods.HeadersToRemove {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "remove", value: ""})
		}
		if mods.Body != nil {
			bodyMutation = &extprocv3.BodyMutation{
				Mutation: &extprocv3.BodyMutation_Body{Body: mods.Body},
			}
			finalBodyLength = len(mods.Body)
			bodyModified = true
		}
		if mods.QueryParametersToAdd != nil {
			path = utils.AddQueryParametersToPath(path, mods.QueryParametersToAdd)
			mutations.Path = &path
		}
		if mods.QueryParametersToRemove != nil {
			path = utils.RemoveQueryParametersFromPath(path, mods.QueryParametersToRemove)
			mutations.Path = &path
		}
		if mods.Path != nil {
			mutations.Path = mods.Path
		}
		if mods.Host != nil {
			mutations.Host = mods.Host
		}
		if mods.Method != nil {
			mutations.Method = mods.Method
		}
		directive.set(mods.UpstreamName, mods.BackendName, mods.BackendClusterName, mods.BackendKey)
		if mods.AnalyticsMetadata != nil {
			for key, value := range mods.AnalyticsMetadata {
				analyticsData[key] = value
				execCtx.analyticsMetadata[key] = value
			}
		}
		if mods.DynamicMetadata != nil {
			mergeDynamicMetadata(dynamicMetadata, mods.DynamicMetadata)
			mergeDynamicMetadata(execCtx.dynamicMetadata, mods.DynamicMetadata)
		}
		dropAction := mods.AnalyticsHeaderFilter
		if dropAction.Action != "" || len(dropAction.Headers) > 0 {
			originalHeaders := execCtx.requestBodyCtx.Headers.GetAll()
			finalizedHeaders := finalizeAnalyticsHeaders(dropAction, originalHeaders)
			analyticsData[analytics.RequestHeadersKey] = finalizedHeaders
			execCtx.analyticsMetadata[analytics.RequestHeadersKey] = finalizedHeaders
		}
	}

	// Handle dynamic cluster routing (last directive wins across both phases).
	applied := false
	if directive.isSet() {
		redirect, ok, err := resolveUpstreamRedirect(execCtx, directive)
		if err != nil {
			return nil, err
		}
		if ok {
			applyUpstreamRedirect(execCtx, headerOps, dynamicMetadata, &mutations.Path, redirect)
			applied = true
		}
	}
	if !applied {
		if err := applyRouteDefault(execCtx, headerOps, dynamicMetadata, &mutations.Path); err != nil {
			return nil, err
		}
	}

	// A body-phase policy that rewrote the body must not leave plaintext behind a
	// Content-Encoding header. This path carries a real compressed body whenever the
	// chain was selected at the request-body callback, so the omission is not
	// theoretical here.
	if bodyModified && bodyMutation != nil && execCtx.requestContentEncoding != "" {
		finalBodyLength = recompressModifiedRequestBody(execCtx, bodyMutation, headerOps)
	}

	if bodyModified {
		delete(headerOps, "content-length")
	}
	mergeHeaderMutations(headerMutation, headerOps)
	if bodyModified {
		setContentLengthHeader(headerMutation, finalBodyLength)
	}

	return &mergedRequestResult{
		HeaderMutation:  headerMutation,
		BodyMutation:    bodyMutation,
		AnalyticsData:   analyticsData,
		DynamicMetadata: dynamicMetadata,
		Mutations:       mutations,
	}, nil
}

// TranslateResponseHeaderActions converts a ResponseHeaderExecutionResult (from ExecuteResponseHeaderPolicies)
// to an ext_proc response. The ModeOverride instructs Envoy on how to deliver the response body.
// Callers may further override ModeOverride for streaming (FULL_DUPLEX_STREAMED).
func TranslateResponseHeaderActions(result *executor.ResponseHeaderExecutionResult, execCtx *PolicyExecutionContext) (*extprocv3.ProcessingResponse, error) {
	// Check for short-circuit with immediate response
	if result.ShortCircuited && result.FinalAction != nil {
		if immResp, ok := result.FinalAction.(policy.ImmediateResponse); ok {
			response := &extprocv3.ProcessingResponse{
				Response: &extprocv3.ProcessingResponse_ImmediateResponse{
					ImmediateResponse: buildImmediateResponse(immResp),
				},
			}
			analyticsStruct, err := buildAnalyticsStruct(immResp.AnalyticsMetadata, execCtx)
			if err != nil {
				return nil, fmt.Errorf("failed to build analytics metadata for immediate response: %w", err)
			}
			response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, immResp.DynamicMetadata)
			return response, nil
		}
	}

	// Collect header ops and analytics from all results
	headerOps := make(map[string][]*headerOp)
	analyticsData := make(map[string]any)
	dynamicMetadata := make(map[string]map[string]interface{})
	headerMutation := &extprocv3.HeaderMutation{}

	// Seed with request-phase analytics so they are not lost when RequiresResponseBody=false
	// and TranslateResponseBodyActions (which also seeds from context) is never called.
	for key, value := range execCtx.analyticsMetadata {
		analyticsData[key] = value
	}
	mergeDynamicMetadata(dynamicMetadata, execCtx.dynamicMetadata)

	var responseHeaderDropAction *policy.DropHeaderAction
	for _, pr := range result.Results {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		mods, ok := pr.Action.(policy.DownstreamResponseHeaderModifications)
		if !ok {
			continue
		}
		for k, v := range mods.HeadersToSet {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "set", value: v})
		}
		addAppendHeaderOps(headerOps, mods.HeadersToAppend)
		for _, k := range mods.HeadersToRemove {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "remove", value: ""})
		}
		if mods.AnalyticsMetadata != nil {
			for key, value := range mods.AnalyticsMetadata {
				analyticsData[key] = value
				execCtx.analyticsMetadata[key] = value
			}
		}
		if mods.DynamicMetadata != nil {
			mergeDynamicMetadata(dynamicMetadata, mods.DynamicMetadata)
			mergeDynamicMetadata(execCtx.dynamicMetadata, mods.DynamicMetadata)
		}
		if dropAction := mods.AnalyticsHeaderFilter; dropAction.Action != "" || len(dropAction.Headers) > 0 {
			responseHeaderDropAction = &dropAction
		}
	}

	// Apply the filter after the loop so a later policy's response_headers (e.g. the
	// system analytics header capture) cannot overwrite it.
	if responseHeaderDropAction != nil {
		originalHeaders := execCtx.responseBodyCtx.ResponseHeaders.GetAll()
		finalizedHeaders := finalizeAnalyticsHeaders(*responseHeaderDropAction, originalHeaders)
		analyticsData[analytics.ResponseHeadersKey] = finalizedHeaders
		execCtx.analyticsMetadata[analytics.ResponseHeadersKey] = finalizedHeaders
	}

	mergeHeaderMutations(headerMutation, headerOps)

	response := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ResponseHeaders{
			ResponseHeaders: &extprocv3.HeadersResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation: headerMutation,
				},
			},
		},
		ModeOverride: execCtx.getModeOverride(),
	}

	analyticsStruct, err := buildAnalyticsStruct(analyticsData, execCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
	}
	response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, dynamicMetadata)

	return response, nil
}

// TranslateResponseHeaderActionsWithBodyMerge merges the results of both response-headers
// and response-body phase policy execution into a single ResponseHeaders ext_proc response.
// This is called during the response-headers phase for bodyless responses where Envoy will not
// deliver a separate ResponseBody phase.
func TranslateResponseHeaderActionsWithBodyMerge(
	headerResult *executor.ResponseHeaderExecutionResult,
	bodyResult *executor.ResponseExecutionResult,
	execCtx *PolicyExecutionContext,
) (*extprocv3.ProcessingResponse, error) {
	// Only body policies can short-circuit here: this function is called exclusively
	// when header policies did NOT short-circuit (see processResponseBodyForEmptyResponse).
	if bodyResult.ShortCircuited && bodyResult.FinalAction != nil {
		if immResp, ok := bodyResult.FinalAction.(policy.ImmediateResponse); ok {
			response := &extprocv3.ProcessingResponse{
				Response: &extprocv3.ProcessingResponse_ImmediateResponse{
					ImmediateResponse: buildImmediateResponse(immResp),
				},
			}
			analyticsStruct, err := buildAnalyticsStruct(immResp.AnalyticsMetadata, execCtx)
			if err != nil {
				return nil, fmt.Errorf("failed to build analytics metadata for immediate response: %w", err)
			}
			response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, immResp.DynamicMetadata)
			return response, nil
		}
	}

	headerOps := make(map[string][]*headerOp)
	analyticsData := make(map[string]any)
	dynamicMetadata := make(map[string]map[string]interface{})
	headerMutation := &extprocv3.HeaderMutation{}
	var bodyMutation *extprocv3.BodyMutation
	var finalBodyLength int
	bodyModified := false

	// Seed with request-phase analytics and dynamic metadata.
	for key, value := range execCtx.analyticsMetadata {
		analyticsData[key] = value
	}
	mergeDynamicMetadata(dynamicMetadata, execCtx.dynamicMetadata)

	var responseHeaderDropAction *policy.DropHeaderAction

	// Collect mutations from header-phase policies (DownstreamResponseHeaderModifications).
	for _, pr := range headerResult.Results {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		mods, ok := pr.Action.(policy.DownstreamResponseHeaderModifications)
		if !ok {
			continue
		}
		for k, v := range mods.HeadersToSet {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "set", value: v})
		}
		addAppendHeaderOps(headerOps, mods.HeadersToAppend)
		for _, k := range mods.HeadersToRemove {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "remove", value: ""})
		}
		if mods.AnalyticsMetadata != nil {
			for key, value := range mods.AnalyticsMetadata {
				analyticsData[key] = value
				execCtx.analyticsMetadata[key] = value
			}
		}
		if mods.DynamicMetadata != nil {
			mergeDynamicMetadata(dynamicMetadata, mods.DynamicMetadata)
			mergeDynamicMetadata(execCtx.dynamicMetadata, mods.DynamicMetadata)
		}
		if dropAction := mods.AnalyticsHeaderFilter; dropAction.Action != "" || len(dropAction.Headers) > 0 {
			responseHeaderDropAction = &dropAction
		}
	}

	// Collect mutations from body-phase policies (DownstreamResponseModifications).
	for _, pr := range bodyResult.Results {
		if pr.Skipped || pr.Error != nil || pr.Action == nil {
			continue
		}
		mods, ok := pr.Action.(policy.DownstreamResponseModifications)
		if !ok {
			continue
		}
		for k, v := range mods.HeadersToSet {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "set", value: v})
		}
		addAppendHeaderOps(headerOps, mods.HeadersToAppend)
		for _, k := range mods.HeadersToRemove {
			headerOps[strings.ToLower(k)] = append(headerOps[strings.ToLower(k)], &headerOp{opType: "remove", value: ""})
		}
		if mods.Body != nil {
			bodyMutation = &extprocv3.BodyMutation{
				Mutation: &extprocv3.BodyMutation_Body{Body: mods.Body},
			}
			finalBodyLength = len(mods.Body)
			bodyModified = true
		}
		if mods.StatusCode != nil {
			headerOps[":status"] = append(headerOps[":status"], &headerOp{opType: "set", value: fmt.Sprintf("%d", *mods.StatusCode)})
		}
		if mods.AnalyticsMetadata != nil {
			for key, value := range mods.AnalyticsMetadata {
				analyticsData[key] = value
				execCtx.analyticsMetadata[key] = value
			}
		}
		if mods.DynamicMetadata != nil {
			mergeDynamicMetadata(dynamicMetadata, mods.DynamicMetadata)
			mergeDynamicMetadata(execCtx.dynamicMetadata, mods.DynamicMetadata)
		}
		if dropAction := mods.AnalyticsHeaderFilter; dropAction.Action != "" || len(dropAction.Headers) > 0 {
			responseHeaderDropAction = &dropAction
		}
	}

	// Apply the filter after both loops so a later policy's response_headers (e.g. the
	// system analytics header capture) cannot overwrite it.
	if responseHeaderDropAction != nil {
		originalHeaders := execCtx.responseBodyCtx.ResponseHeaders.GetAll()
		finalizedHeaders := finalizeAnalyticsHeaders(*responseHeaderDropAction, originalHeaders)
		analyticsData[analytics.ResponseHeadersKey] = finalizedHeaders
		execCtx.analyticsMetadata[analytics.ResponseHeadersKey] = finalizedHeaders
	}

	// Re-compress body if a policy modified it and the original response was compressed.
	if bodyModified && execCtx.responseContentEncoding != "" {
		originalBody := bodyMutation.Mutation.(*extprocv3.BodyMutation_Body).Body
		recompressed, err := recompressBody(originalBody, execCtx.responseContentEncoding)
		if err != nil {
			slog.Warn("Failed to re-compress response body, sending uncompressed",
				"encoding", execCtx.responseContentEncoding,
				"error", err,
			)
			headerOps["content-encoding"] = append(headerOps["content-encoding"], &headerOp{opType: "remove", value: ""})
			finalBodyLength = len(originalBody)
		} else {
			bodyMutation.Mutation.(*extprocv3.BodyMutation_Body).Body = recompressed
			finalBodyLength = len(recompressed)
		}
	}

	if bodyModified {
		delete(headerOps, "content-length")
	}
	mergeHeaderMutations(headerMutation, headerOps)
	if bodyModified {
		setContentLengthHeader(headerMutation, finalBodyLength)
	}

	response := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ResponseHeaders{
			ResponseHeaders: &extprocv3.HeadersResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation: headerMutation,
					BodyMutation:   bodyMutation,
				},
			},
		},
		ModeOverride: execCtx.getModeOverride(),
	}

	analyticsStruct, err := buildAnalyticsStruct(analyticsData, execCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
	}
	response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, dynamicMetadata)

	return response, nil
}

// TranslateRequestHeadersActions converts request headers execution result to ext_proc response
func TranslateRequestHeadersActions(result *executor.RequestExecutionResult, chain *registry.PolicyChain, execCtx *PolicyExecutionContext) (*extprocv3.ProcessingResponse, error) {
	rsl, err := translateRequestActionsCore(result, execCtx)
	if err != nil {
		return nil, err
	}
	if rsl.ImmediateResp != nil {
		return rsl.ImmediateResp, nil
	}

	// Build ProcessingResponse for request headers
	// Always set ClearRouteCache to true so Envoy re-evaluates routing after ext_proc modifications
	response := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestHeaders{
			RequestHeaders: &extprocv3.HeadersResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation:  rsl.HeaderMutation,
					BodyMutation:    rsl.BodyMutation,
					ClearRouteCache: true,
				},
			},
		},
		ModeOverride: execCtx.getModeOverride(),
	}

	// Add analytics metadata
	execCtx.noteRoutedPath(rsl.Mutations.Path)
	analyticsStruct, err := buildAnalyticsStruct(rsl.AnalyticsData, execCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
	}
	response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, &rsl.Mutations, rsl.DynamicMetadata)

	return response, nil
}

// TranslateRequestBodyActions converts request body execution result to ext_proc response
func TranslateRequestBodyActions(result *executor.RequestExecutionResult, chain *registry.PolicyChain, execCtx *PolicyExecutionContext) (*extprocv3.ProcessingResponse, error) {
	rsl, err := translateRequestActionsCore(result, execCtx)
	if err != nil {
		return nil, err
	}
	if rsl.ImmediateResp != nil {
		return rsl.ImmediateResp, nil
	}

	// Build ProcessingResponse for request body
	// Always set ClearRouteCache to true so Envoy re-evaluates routing after ext_proc modifications
	response := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestBody{
			RequestBody: &extprocv3.BodyResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation:  rsl.HeaderMutation,
					BodyMutation:    rsl.BodyMutation,
					ClearRouteCache: true,
				},
			},
		},
		ModeOverride: execCtx.getModeOverride(),
	}

	// Add analytics metadata
	execCtx.noteRoutedPath(rsl.Mutations.Path)
	analyticsStruct, err := buildAnalyticsStruct(rsl.AnalyticsData, execCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
	}
	response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, &rsl.Mutations, rsl.DynamicMetadata)

	return response, nil
}

// translateResponseActionsCore is the shared implementation for response translation
func translateResponseActionsCore(result *executor.ResponseExecutionResult, execCtx *PolicyExecutionContext) (
	headerMutation *extprocv3.HeaderMutation,
	bodyMutation *extprocv3.BodyMutation,
	analyticsData map[string]any,
	dynamicMetadata map[string]map[string]interface{},
	immediateResp *extprocv3.ProcessingResponse,
	err error) {

	// Check for short-circuit with immediate response
	if result.ShortCircuited && result.FinalAction != nil {
		if immResp, ok := result.FinalAction.(policy.ImmediateResponse); ok {
			response := &extprocv3.ProcessingResponse{
				Response: &extprocv3.ProcessingResponse_ImmediateResponse{
					ImmediateResponse: buildImmediateResponse(immResp),
				},
			}

			// Handle analytics metadata for immediate response
			analyticsStruct, err := buildAnalyticsStruct(immResp.AnalyticsMetadata, execCtx)
			if err != nil {
				return nil, nil, nil, nil, nil, fmt.Errorf("failed to build analytics metadata for immediate response: %w", err)
			}
			response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, immResp.DynamicMetadata)
			return nil, nil, nil, nil, response, nil
		}
	}

	// Build final action by resolving conflicting header operations
	headerOps := make(map[string][]*headerOp)
	analyticsData = make(map[string]any)
	dynamicMetadata = make(map[string]map[string]interface{})
	headerMutation = &extprocv3.HeaderMutation{}

	// Merge analytics data from request phase stored in execution context
	for key, value := range execCtx.analyticsMetadata {
		analyticsData[key] = value
	}
	mergeDynamicMetadata(dynamicMetadata, execCtx.dynamicMetadata)
	var finalBodyLength int
	bodyModified := false

	var responseHeaderDropAction *policy.DropHeaderAction

	// Collect all operations in order
	for _, policyResult := range result.Results {
		if policyResult.Skipped || policyResult.Error != nil {
			continue
		}

		if policyResult.Action != nil {
			if mods, ok := policyResult.Action.(policy.DownstreamResponseModifications); ok {
				// Collect SetHeader operations (deprecated flat field)
				for key, value := range mods.HeadersToSet {
					headerOps[strings.ToLower(key)] = append(headerOps[strings.ToLower(key)], &headerOp{opType: "set", value: value})
				}

				// Collect AppendHeader operations (preserve existing values)
				addAppendHeaderOps(headerOps, mods.HeadersToAppend)

				// Collect RemoveHeader operations (deprecated flat field)
				for _, key := range mods.HeadersToRemove {
					headerOps[strings.ToLower(key)] = append(headerOps[strings.ToLower(key)], &headerOp{opType: "remove", value: ""})
				}

				// Handle body modifications (last one wins)
				if mods.Body != nil {
					bodyMutation = &extprocv3.BodyMutation{
						Mutation: &extprocv3.BodyMutation_Body{
							Body: mods.Body,
						},
					}
					finalBodyLength = len(mods.Body)
					bodyModified = true
				}

				// Handle status code modification via :status pseudo-header (last one wins)
				if mods.StatusCode != nil {
					headerOps[":status"] = append(headerOps[":status"], &headerOp{opType: "set", value: fmt.Sprintf("%d", *mods.StatusCode)})
				}

				// Collect analytics metadata from policies
				if mods.AnalyticsMetadata != nil {
					for key, value := range mods.AnalyticsMetadata {
						analyticsData[key] = value
					}
				}

				// Collect dynamic metadata from policies
				if mods.DynamicMetadata != nil {
					mergeDynamicMetadata(dynamicMetadata, mods.DynamicMetadata)
					mergeDynamicMetadata(execCtx.dynamicMetadata, mods.DynamicMetadata)
				}

				if dropAction := mods.AnalyticsHeaderFilter; dropAction.Action != "" || len(dropAction.Headers) > 0 {
					slog.Debug("Translator: Found analytics header filter action (RESPONSE)",
						"action", dropAction.Action,
						"headers", dropAction.Headers,
						"headers_count", len(dropAction.Headers))
					responseHeaderDropAction = &dropAction
				}
			}
		}
	}

	// Apply the filter after the loop so a later policy's response_headers (e.g. the
	// system analytics header capture) cannot overwrite it.
	if responseHeaderDropAction != nil {
		originalHeaders := execCtx.responseBodyCtx.ResponseHeaders.GetAll()
		finalizedHeaders := finalizeAnalyticsHeaders(*responseHeaderDropAction, originalHeaders)
		analyticsData[analytics.ResponseHeadersKey] = finalizedHeaders

		// Include request_headers from execution context if it was set in a previous phase
		if _, exists := execCtx.analyticsMetadata[analytics.RequestHeadersKey]; exists {
			analyticsData[analytics.RequestHeadersKey] = execCtx.analyticsMetadata[analytics.RequestHeadersKey]
		}
	}

	// Re-compress body if a policy modified it and the original response was compressed.
	// Policies receive decompressed bodies; the downstream client expects the original encoding.
	if bodyModified && execCtx.responseContentEncoding != "" {
		originalBody := bodyMutation.Mutation.(*extprocv3.BodyMutation_Body).Body
		recompressed, err := recompressBody(originalBody, execCtx.responseContentEncoding)
		if err != nil {
			slog.Warn("Failed to re-compress response body, sending uncompressed",
				"encoding", execCtx.responseContentEncoding,
				"error", err,
			)
			// Remove Content-Encoding so the client does not try to decompress an uncompressed body.
			headerOps["content-encoding"] = append(headerOps["content-encoding"], &headerOp{opType: "remove", value: ""})
			finalBodyLength = len(originalBody)
		} else {
			bodyMutation.Mutation.(*extprocv3.BodyMutation_Body).Body = recompressed
			finalBodyLength = len(recompressed)
		}
	}

	// Remove any content-length headers from policy operations if we're managing it ourselves
	if bodyModified {
		delete(headerOps, "content-length")
	}

	// Build HeaderMutation with conflict resolution and merge with existing mutations
	mergeHeaderMutations(headerMutation, headerOps)

	// Set Content-Length header once after all policies have been processed
	if bodyModified {
		setContentLengthHeader(headerMutation, finalBodyLength)
	}

	return headerMutation, bodyMutation, analyticsData, dynamicMetadata, nil, nil
}

// finalizeAnalyticsHeaders finalizes the analytics headers based on the drop action
// If action is "allow", only the specified headers that exist in originalHeaders are returned
// If action is "deny", all headers except the specified ones are returned
func finalizeAnalyticsHeaders(dropAction policy.DropHeaderAction, originalHeaders map[string][]string) map[string][]string {
	finalizedHeaders := make(map[string][]string)

	// If no action specified or no headers to filter, return all original headers
	if dropAction.Action == "" || len(dropAction.Headers) == 0 {
		return originalHeaders
	}

	// Create a map of specified headers (normalized to lowercase) for quick lookup
	specifiedHeaders := make(map[string]bool)
	for _, header := range dropAction.Headers {
		specifiedHeaders[strings.ToLower(header)] = true
	}
	switch dropAction.Action {
	case "allow":
		// Allow mode: only include headers that are in the specified list AND exist in original headers
		for headerName, headerValues := range originalHeaders {
			normalizedName := strings.ToLower(headerName)
			if specifiedHeaders[normalizedName] {
				// Include this header in the finalized headers
				finalizedHeaders[headerName] = headerValues
			}
		}
		slog.Debug("Analytics headers filtered (allow mode)",
			"original_count", len(originalHeaders),
			"specified_count", len(dropAction.Headers),
			"finalized_count", len(finalizedHeaders))
	case "deny":
		// Deny mode: include all headers except those in the specified list
		for headerName, headerValues := range originalHeaders {
			normalizedName := strings.ToLower(headerName)
			if !specifiedHeaders[normalizedName] {
				// Include this header (it's not in the deny list)
				finalizedHeaders[headerName] = headerValues
			}
		}
		slog.Debug("Analytics headers filtered (deny mode)",
			"original_count", len(originalHeaders),
			"specified_count", len(dropAction.Headers),
			"finalized_count", len(finalizedHeaders))
	default:
		// Unknown action, log warning and return all original headers
		slog.Warn("Unknown drop action, returning all headers",
			"action", dropAction.Action)
		return originalHeaders
	}

	return finalizedHeaders
}

// TranslateResponseHeadersActions converts response headers execution result to ext_proc response
func TranslateResponseHeadersActions(result *executor.ResponseExecutionResult, execCtx *PolicyExecutionContext) (*extprocv3.ProcessingResponse, error) {
	headerMutation, bodyMutation, analyticsData, dynamicMetadata, immediateResp, err := translateResponseActionsCore(result, execCtx)
	if err != nil {
		return nil, err
	}
	if immediateResp != nil {
		return immediateResp, nil
	}

	// Build ProcessingResponse for response headers
	response := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ResponseHeaders{
			ResponseHeaders: &extprocv3.HeadersResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation: headerMutation,
					BodyMutation:   bodyMutation,
				},
			},
		},
	}

	// Add analytics metadata
	analyticsStruct, err := buildAnalyticsStruct(analyticsData, execCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
	}
	response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, dynamicMetadata)

	return response, nil
}

// TranslateResponseBodyActions converts response body execution result to ext_proc response
func TranslateResponseBodyActions(result *executor.ResponseExecutionResult, execCtx *PolicyExecutionContext) (*extprocv3.ProcessingResponse, error) {
	headerMutation, bodyMutation, analyticsData, dynamicMetadata, immediateResp, err := translateResponseActionsCore(result, execCtx)
	if err != nil {
		return nil, err
	}
	if immediateResp != nil {
		return immediateResp, nil
	}

	// Build ProcessingResponse for response body
	response := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ResponseBody{
			ResponseBody: &extprocv3.BodyResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation: headerMutation,
					BodyMutation:   bodyMutation,
				},
			},
		},
	}

	// Add analytics metadata if present
	if len(analyticsData) > 0 {
		analyticsStruct, err := buildAnalyticsStruct(analyticsData, execCtx)
		if err != nil {
			return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
		}
		response.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, dynamicMetadata)
		return response, nil
	}

	if len(dynamicMetadata) > 0 {
		response.DynamicMetadata = buildDynamicMetadata(nil, nil, dynamicMetadata)
	}

	return response, nil
}

// RequestMutations holds routing mutations (path, method, host) that are
// communicated to Envoy via dynamic metadata for Lua filter processing.
type RequestMutations struct {
	Path   *string
	Method *string
	Host   *string
}

// buildDynamicMetadata creates the dynamic metadata structure for analytics and request mutations
func buildDynamicMetadata(analyticsStruct *structpb.Struct, mutations *RequestMutations, extra map[string]map[string]interface{}) *structpb.Struct {
	namespaces := make(map[string]*structpb.Struct)

	baseFields := make(map[string]*structpb.Value)
	if analyticsStruct != nil {
		baseFields["analytics_data"] = structpb.NewStructValue(analyticsStruct)
	}
	if mutations != nil {
		if mutations.Path != nil {
			baseFields["path"] = structpb.NewStringValue(*mutations.Path)
		}
		if mutations.Method != nil {
			baseFields["method"] = structpb.NewStringValue(*mutations.Method)
		}
		if mutations.Host != nil {
			baseFields["host"] = structpb.NewStringValue(*mutations.Host)
		}
	}
	if len(baseFields) > 0 {
		namespaces[constants.ExtProcFilterName] = &structpb.Struct{Fields: baseFields}
	}

	for namespace, metadata := range extra {
		if metadata == nil {
			continue
		}
		metaStruct, err := structpb.NewStruct(metadata)
		if err != nil {
			slog.Warn("Failed to build dynamic metadata struct", "namespace", namespace, "error", err)
			continue
		}
		if namespace == constants.ExtProcFilterName {
			// Prevent policies from overwriting reserved keys managed by the engine.
			delete(metaStruct.Fields, "analytics_data")
			delete(metaStruct.Fields, analytics.CorrelationTokenKey)
			delete(metaStruct.Fields, "path")
			delete(metaStruct.Fields, "method")
			delete(metaStruct.Fields, "host")
		}
		if existing, ok := namespaces[namespace]; ok {
			for key, value := range metaStruct.Fields {
				existing.Fields[key] = value
			}
			continue
		}
		namespaces[namespace] = metaStruct
	}

	if len(namespaces) == 0 {
		return nil
	}

	metadataStruct := &structpb.Struct{Fields: make(map[string]*structpb.Value)}
	for namespace, metadata := range namespaces {
		metadataStruct.Fields[namespace] = structpb.NewStructValue(metadata)
	}

	return metadataStruct
}

func mergeDynamicMetadata(dest map[string]map[string]interface{}, src map[string]map[string]interface{}) {
	for namespace, metadata := range src {
		if metadata == nil {
			continue
		}
		target, exists := dest[namespace]
		if !exists {
			target = make(map[string]interface{})
			dest[namespace] = target
		}
		for key, value := range metadata {
			target[key] = value
		}
	}
}

// ─── Streaming chunk translators ──────────────────────────────────────────────

// TranslateStreamingRequestChunkAction converts a streaming request execution result
// into an ext_proc StreamedBodyResponse.
func TranslateStreamingRequestChunkAction(ctx context.Context, result *executor.StreamingRequestExecutionResult, originalChunk *policy.StreamBody, execCtx *PolicyExecutionContext) (*extprocv3.ProcessingResponse, error) {
	var outputBody []byte
	if result.FinalChunk != nil {
		outputBody = result.FinalChunk.Chunk
	} else {
		outputBody = originalChunk.Chunk
	}

	// Re-compress the output if the original request was Content-Encoded.
	// The upstream receives the Content-Encoding header as-is, so the body
	// bytes must match the encoding the upstream expects.
	//
	// The whole request must form ONE compressed stream, so the compressor is
	// held on the execution context across chunks and finalised at end of stream —
	// the same contract the response path uses. Calling recompressBody per chunk
	// emits one gzip member (or brotli/zstd/zlib stream) per chunk; the upstream
	// stops decoding after the first, so it sees a truncated body while every byte
	// was in fact sent.
	if execCtx.requestContentEncoding != "" {
		if execCtx.requestStreamComp == nil {
			// Same guard as the response path: buildRequestContexts only stores an
			// encoding isRecompressibleEncoding accepts, but newStreamCompressor can
			// still return nil if the codec rejects its options.
			comp := newStreamCompressor(execCtx.requestContentEncoding)
			if comp == nil {
				slog.ErrorContext(ctx, "[streaming] no compressor available for request encoding; failing stream",
					"encoding", execCtx.requestContentEncoding,
				)
				return nil, fmt.Errorf("no stream compressor for request encoding %q", execCtx.requestContentEncoding)
			}
			execCtx.requestStreamComp = comp
		}
		recompressed, err := execCtx.requestStreamComp.Compress(outputBody, originalChunk.EndOfStream)
		if err != nil {
			// The Content-Encoding header is already on its way upstream, so
			// falling back to plaintext here would corrupt the request. Fail the
			// stream instead and let Envoy reset it.
			slog.ErrorContext(ctx, "[streaming] failed to re-compress request chunk; failing stream",
				"encoding", execCtx.requestContentEncoding,
				"error", err,
			)
			execCtx.requestStreamComp.Close()
			execCtx.requestStreamComp = nil
			return nil, fmt.Errorf("streaming request re-compression failed: %w", err)
		}
		outputBody = recompressed
	}

	analyticsData := make(map[string]any)
	dynamicMetadata := make(map[string]map[string]interface{})
	for _, pr := range result.Results {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		if fwd, ok := pr.Action.(policy.ForwardRequestChunk); ok {
			for key, value := range fwd.AnalyticsMetadata {
				analyticsData[key] = value
				execCtx.analyticsMetadata[key] = value
			}
			mergeDynamicMetadata(dynamicMetadata, fwd.DynamicMetadata)
			mergeDynamicMetadata(execCtx.dynamicMetadata, fwd.DynamicMetadata)
		}
	}

	resp := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestBody{
			RequestBody: &extprocv3.BodyResponse{
				Response: &extprocv3.CommonResponse{
					BodyMutation: &extprocv3.BodyMutation{
						Mutation: &extprocv3.BodyMutation_StreamedResponse{
							StreamedResponse: &extprocv3.StreamedBodyResponse{
								Body:        outputBody,
								EndOfStream: originalChunk.EndOfStream,
							},
						},
					},
				},
			},
		},
	}

	if len(analyticsData) > 0 {
		analyticsStruct, err := buildAnalyticsStruct(analyticsData, execCtx)
		if err != nil {
			return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
		}
		resp.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, dynamicMetadata)
		return resp, nil
	}
	if len(dynamicMetadata) > 0 {
		resp.DynamicMetadata = buildDynamicMetadata(nil, nil, dynamicMetadata)
	}

	return resp, nil
}

// TranslateStreamingResponseChunkAction converts a streaming response execution result
// into an ext_proc StreamedBodyResponse.
func TranslateStreamingResponseChunkAction(ctx context.Context, result *executor.StreamingResponseExecutionResult, originalChunk *policy.StreamBody, execCtx *PolicyExecutionContext) (*extprocv3.ProcessingResponse, error) {
	var outputBody []byte
	if result.FinalChunk != nil {
		outputBody = result.FinalChunk.Chunk
	} else {
		outputBody = originalChunk.Chunk
	}

	// If a policy terminated the stream early (e.g. guardrail intervention), force
	// EndOfStream so Envoy closes the connection cleanly after delivering the final
	// chunk. This is also the end of stream for the compressor below: finalising it
	// on originalChunk.EndOfStream alone would send a terminated gzip/brotli stream
	// without its footer, which the client reads as a truncated body.
	endOfStream := originalChunk.EndOfStream || result.StreamTerminated
	if result.StreamTerminated {
		slog.Info("[streaming] stream terminated by policy; forcing EndOfStream on final chunk")
	}

	// Re-compress the output if the original response was Content-Encoded.
	// Response headers (including Content-Encoding) are already committed downstream
	// in streaming mode and cannot be changed — the body must match the encoding
	// the client expects.
	//
	// The whole response must form ONE compressed stream, so the compressor is
	// held on the execution context across chunks and finalised at end of stream.
	// Compressing each chunk independently would emit one gzip member (or brotli
	// stream) per chunk; clients stop decoding after the first, so the client sees
	// a truncated body even though every byte was transmitted.
	if execCtx.responseContentEncoding != "" {
		if execCtx.responseStreamComp == nil {
			// buildResponseContexts only ever stores an encoding
			// isRecompressibleEncoding accepts, but newStreamCompressor can still
			// return nil for one of those if the codec rejects its options. Fail the
			// stream rather than dereference nil: the alternative is a panic in the
			// ext_proc handler mid-response.
			comp := newStreamCompressor(execCtx.responseContentEncoding)
			if comp == nil {
				slog.ErrorContext(ctx, "[streaming] no compressor available for response encoding; failing stream",
					"encoding", execCtx.responseContentEncoding,
				)
				return nil, fmt.Errorf("no stream compressor for response encoding %q", execCtx.responseContentEncoding)
			}
			execCtx.responseStreamComp = comp
		}
		recompressed, err := execCtx.responseStreamComp.Compress(outputBody, endOfStream)
		if err != nil {
			// The client is mid-stream with a committed Content-Encoding header, so
			// falling back to plaintext here would corrupt the response. Fail the
			// stream instead and let Envoy reset it.
			slog.ErrorContext(ctx, "[streaming] failed to re-compress response chunk; failing stream",
				"encoding", execCtx.responseContentEncoding,
				"error", err,
			)
			execCtx.responseStreamComp.Close()
			execCtx.responseStreamComp = nil
			return nil, fmt.Errorf("streaming response re-compression failed: %w", err)
		}
		outputBody = recompressed
	}

	analyticsData := make(map[string]any)
	dynamicMetadata := make(map[string]map[string]interface{})

	// Seed with request-phase analytics so they are not lost when the final streaming
	// chunk overwrites the analytics_data set by TranslateResponseHeaderActions.
	for key, value := range execCtx.analyticsMetadata {
		if key != analytics.RequestHeadersKey {
			analyticsData[key] = value
		}
	}
	mergeDynamicMetadata(dynamicMetadata, execCtx.dynamicMetadata)

	for _, pr := range result.Results {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		var am map[string]any
		var dm map[string]map[string]any
		switch a := pr.Action.(type) {
		case policy.ForwardResponseChunk:
			am, dm = a.AnalyticsMetadata, a.DynamicMetadata
		case policy.TerminateResponseChunk:
			am, dm = a.AnalyticsMetadata, a.DynamicMetadata
		}
		for key, value := range am {
			analyticsData[key] = value
			execCtx.analyticsMetadata[key] = value
		}
		mergeDynamicMetadata(dynamicMetadata, dm)
		mergeDynamicMetadata(execCtx.dynamicMetadata, dm)
	}

	resp := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ResponseBody{
			ResponseBody: &extprocv3.BodyResponse{
				Response: &extprocv3.CommonResponse{
					BodyMutation: &extprocv3.BodyMutation{
						Mutation: &extprocv3.BodyMutation_StreamedResponse{
							StreamedResponse: &extprocv3.StreamedBodyResponse{
								Body:        outputBody,
								EndOfStream: endOfStream,
							},
						},
					},
				},
			},
		},
	}

	if len(analyticsData) > 0 {
		analyticsStruct, err := buildAnalyticsStruct(analyticsData, execCtx)
		if err != nil {
			return nil, fmt.Errorf("failed to build analytics metadata: %w", err)
		}
		resp.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, dynamicMetadata)
		return resp, nil
	}
	if len(dynamicMetadata) > 0 {
		resp.DynamicMetadata = buildDynamicMetadata(nil, nil, dynamicMetadata)
	}

	return resp, nil
}

// buildHeaderMutationFromOps builds HeaderMutation from header operations with conflict resolution
// Rules:
// - If last operation is Remove: only send Remove
// - If last operation is Set: only send that Set
// - If last operation is Append: send last Set (if any) + all subsequent Appends
func buildHeaderMutationFromOps(headerOps map[string][]*headerOp) *extprocv3.HeaderMutation {
	headerMutation := &extprocv3.HeaderMutation{}

	for key, ops := range headerOps {
		if len(ops) == 0 {
			continue
		}

		// Check the last operation for this header
		lastOp := ops[len(ops)-1]

		if lastOp.opType == "remove" {
			// If last operation is remove, only send remove (ignore all previous operations)
			if headerMutation.RemoveHeaders == nil {
				headerMutation.RemoveHeaders = make([]string, 0)
			}
			headerMutation.RemoveHeaders = append(headerMutation.RemoveHeaders, key)
		} else if lastOp.opType == "set" {
			// If last operation is set, only send that set (ignore all previous operations)
			if headerMutation.SetHeaders == nil {
				headerMutation.SetHeaders = make([]*corev3.HeaderValueOption, 0)
			}
			headerMutation.SetHeaders = append(headerMutation.SetHeaders, &corev3.HeaderValueOption{
				Header: &corev3.HeaderValue{
					Key:      key,
					RawValue: []byte(lastOp.value),
				},
				AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
			})
		} else if lastOp.opType == "append" {
			// If last operation is append, find the last set or remove
			lastBreakIdx := -1
			lastBreakType := ""
			for i := len(ops) - 1; i >= 0; i-- {
				if ops[i].opType == "set" || ops[i].opType == "remove" {
					lastBreakIdx = i
					lastBreakType = ops[i].opType
					break
				}
			}

			if headerMutation.SetHeaders == nil {
				headerMutation.SetHeaders = make([]*corev3.HeaderValueOption, 0)
			}

			// If last break is a Set, send it with OVERWRITE
			if lastBreakType == "set" {
				headerMutation.SetHeaders = append(headerMutation.SetHeaders, &corev3.HeaderValueOption{
					Header: &corev3.HeaderValue{
						Key:      key,
						RawValue: []byte(ops[lastBreakIdx].value),
					},
					AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
				})
			}
			// If last break is a Remove, we discard it (don't send Remove)

			// Send all appends after the last break (or all appends if no break found)
			startIdx := lastBreakIdx + 1
			for i := startIdx; i < len(ops); i++ {
				if ops[i].opType == "append" {
					headerMutation.SetHeaders = append(headerMutation.SetHeaders, &corev3.HeaderValueOption{
						Header: &corev3.HeaderValue{
							Key:      key,
							RawValue: []byte(ops[i].value),
						},
						AppendAction: corev3.HeaderValueOption_APPEND_IF_EXISTS_OR_ADD,
						// Envoy's ext_proc (through at least v1.38) ignores append_action and
						// only honors the deprecated `append` BoolValue when applying
						// set_headers mutations (mutation_utils.cc uses
						// PROTOBUF_GET_WRAPPED_OR_DEFAULT(sh, append, false)). Without this,
						// appends are applied as setCopy (overwrite).
						Append: wrapperspb.Bool(true),
					})
				}
			}
		}
	}

	return headerMutation
}

// mergeHeaderMutations builds HeaderMutation from operations and merges with existing mutations
func mergeHeaderMutations(headerMutation *extprocv3.HeaderMutation, headerOps map[string][]*headerOp) {
	opsMutation := buildHeaderMutationFromOps(headerOps)

	// Merge SetHeaders from ops-based mutation
	if len(opsMutation.SetHeaders) > 0 {
		headerMutation.SetHeaders = append(headerMutation.SetHeaders, opsMutation.SetHeaders...)
	}

	// Merge RemoveHeaders from ops-based mutation
	if len(opsMutation.RemoveHeaders) > 0 {
		headerMutation.RemoveHeaders = append(headerMutation.RemoveHeaders, opsMutation.RemoveHeaders...)
	}
}

// buildHeaderValueOptions converts map of headers to HeaderValueOption array
func buildHeaderValueOptions(headers map[string]string) *extprocv3.HeaderMutation {
	if len(headers) == 0 {
		return nil
	}

	mutation := &extprocv3.HeaderMutation{
		SetHeaders: make([]*corev3.HeaderValueOption, 0, len(headers)),
	}

	for key, value := range headers {
		mutation.SetHeaders = append(mutation.SetHeaders, &corev3.HeaderValueOption{
			Header: &corev3.HeaderValue{
				Key:      strings.ToLower(key),
				RawValue: []byte(value),
			},
			AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
		})
	}

	return mutation
}

// setContentLengthHeader sets the Content-Length header to match the body size
func setContentLengthHeader(mutation *extprocv3.HeaderMutation, bodyLength int) {
	if mutation.SetHeaders == nil {
		mutation.SetHeaders = make([]*corev3.HeaderValueOption, 0, 1)
	}

	mutation.SetHeaders = append(mutation.SetHeaders, &corev3.HeaderValueOption{
		Header: &corev3.HeaderValue{
			Key:      "content-length",
			RawValue: []byte(fmt.Sprintf("%d", bodyLength)),
		},
		AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
	})
}

// sanitizeUpstreamDefinitionName sanitizes an upstream definition name for use in Envoy cluster names.
// Envoy cluster names cannot contain dots or colons.
func sanitizeUpstreamDefinitionName(name string) string {
	sanitized := strings.ReplaceAll(name, ".", "_")
	sanitized = strings.ReplaceAll(sanitized, ":", "_")
	return sanitized
}
