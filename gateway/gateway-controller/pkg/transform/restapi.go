/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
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

package transform

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	commonconstants "github.com/wso2/api-platform/common/constants"
	versionutil "github.com/wso2/api-platform/common/version"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/xds"
	policyv1alpha "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	policyenginev1 "github.com/wso2/api-platform/sdk/core/policyengine"
)

// RestAPITransformer transforms a StoredConfig (RestAPI kind) into a RuntimeDeployConfig.
type RestAPITransformer struct {
	routerConfig      *config.RouterConfig
	systemConfig      *config.Config
	policyDefinitions map[string]models.PolicyDefinition
	latestVersions    map[string]string // pre-computed policyName -> latest full semver
	// backendRouting lists the policy parameters annotated x-choreolabs-backend-routing; a route
	// whose chain sets one selects its cluster per request among the global Backends.
	backendRouting config.BackendRoutingIndex
}

// NewRestAPITransformer creates a new RestAPITransformer.
func NewRestAPITransformer(
	routerConfig *config.RouterConfig,
	systemConfig *config.Config,
	policyDefinitions map[string]models.PolicyDefinition,
) *RestAPITransformer {
	return &RestAPITransformer{
		routerConfig:      routerConfig,
		systemConfig:      systemConfig,
		policyDefinitions: policyDefinitions,
		latestVersions:    config.BuildLatestVersionIndex(policyDefinitions),
		backendRouting:    config.BuildBackendRoutingIndex(policyDefinitions),
	}
}

// chainRoutesToBackends reports whether a route's policy chain may route a request to a global
// Backend — it holds a policy instance that sets a parameter annotated x-choreolabs-backend-routing.
// Such a route must read its cluster from x-target-upstream even when the API has no upstream
// definitions or sandbox, or the policy engine's choice would be ignored.
func (t *RestAPITransformer) chainRoutesToBackends(chain []policyenginev1.PolicyInstance) bool {
	for _, instance := range chain {
		if t.backendRouting.RoutesToBackends(instance.Name, instance.Version, instance.Parameters) {
			return true
		}
	}
	return false
}

// Transform converts a StoredConfig with RestAPI configuration into a RuntimeDeployConfig.
// extractProjectID reads project ID from the annotation (preferred) then falls back to the
// deprecated bare label, logging a warning if only the label is present.
func extractProjectID(cfg *models.StoredConfig) string {
	if annotations := cfg.GetAnnotations(); annotations != nil {
		if pid, exists := (*annotations)[commonconstants.AnnotationProjectID]; exists {
			return pid
		}
	}
	if labels := cfg.GetLabels(); labels != nil {
		if pid, exists := (*labels)[commonconstants.DeprecatedLabelProjectID]; exists {
			slog.Warn("deprecated project-id label detected; migrate to annotation",
				"annotation", commonconstants.AnnotationProjectID,
				"api", cfg.Handle)
			return pid
		}
	}
	return ""
}

// extractAnnotation returns the value of one annotation, or "" when it is absent.
func extractAnnotation(cfg *models.StoredConfig, key string) string {
	if annotations := cfg.GetAnnotations(); annotations != nil {
		return (*annotations)[key]
	}
	return ""
}

func (t *RestAPITransformer) Transform(cfg *models.StoredConfig) (*models.RuntimeDeployConfig, error) {
	restCfg, ok := cfg.Configuration.(api.RestAPI)
	if !ok {
		return nil, fmt.Errorf("configuration is not a RestAPI")
	}
	apiData := restCfg.Spec

	projectID := extractProjectID(cfg)

	rdc := &models.RuntimeDeployConfig{
		Metadata: models.Metadata{
			UUID:          cfg.UUID,
			Kind:          cfg.Kind,
			Handle:        cfg.Handle,
			Version:       apiData.Version,
			DisplayName:   apiData.DisplayName,
			ProjectID:     projectID,
			AgentID:       extractAnnotation(cfg, commonconstants.AnnotationAgentID),
			EnvironmentID: extractAnnotation(cfg, commonconstants.AnnotationEnvironmentID),
		},
		Context:             strings.ReplaceAll(apiData.Context, "$version", apiData.Version),
		PolicyChainResolver: "route-key",
		Routes:              make(map[string]*models.Route),
		PolicyChains:        make(map[string]*models.PolicyChain),
		UpstreamClusters:    make(map[string]*models.UpstreamCluster),
		SensitiveValues:     cfg.SensitiveValues,
	}

	// Collect validated API-level policies
	apiPolicies := t.collectAPIPolicies(apiData.Policies)
	// The API-level fault policies are resolved once; each route then prepends its own
	// operation-level entries (see mergeFaultPolicies). Order is preserved and duplicates
	// are kept: a sequence may legitimately repeat a policy (two notifications to two
	// destinations).
	apiFaultPolicies := t.collectFaultPolicies(apiData.FaultPolicies, policyv1alpha.LevelAPI)
	// Resolved once for the whole API rather than per route: the parameters come from the
	// runtime config, so every route would build an identical list.
	faultSystemPolicies := sdkChainToModel(utils.FaultSystemPolicies(t.systemConfig, nil)).Policies

	// An MCP proxy carries every logical operation — tools/call, tools/list,
	// server/discover — on one POST endpoint, so that route's policy chain is selected
	// by a resolver reading the request rather than by the route name. Decided once
	// here; applied to that single route below. False for every other kind.
	mcpResolved, err := mcpResolutionApplies(cfg)
	if err != nil {
		return nil, err
	}

	// Hint the analytics system policy at injection time with this API's kind (RestApi, Mcp,
	// LlmProvider, LlmProxy), via the existing additionalProps/"_shared" mechanism
	// InjectSystemPolicies already supports (see utils.SharedParamsKey doc comment). The
	// analytics policy's Mode() (gateway/system-policies/analytics/analytics.go) uses this to
	// decide whether request/response body buffering can be skipped when request_body/
	// response_body capture is off: MCP (session id, JSON-RPC method) and LLM Provider/Proxy
	// (token usage) derive analytics from the body unconditionally, so skipping body processing
	// for those kinds would silently break that analytics. cfg.Kind is constant for the whole
	// API, so this is computed once outside the per-operation loop below.
	systemPolicyProps := map[string]any{
		utils.SharedParamsKey: map[string]interface{}{
			"api_kind": cfg.Kind,
		},
	}

	// Determine effective vhosts. vhosts.main may carry several production hostnames separated
	// by ";" (e.g. when a Gateway-API HTTPRoute attaches to multiple listener hostnames); every
	// entry serves the main upstream and the first is the primary vhost. When unset, the gateway
	// default applies. Sandbox is always a single hostname, active when a sandbox upstream is
	// configured via either url or ref.
	mainVhosts, effectiveSandboxVHost, hasSandbox := config.RestAPIVhosts(apiData, t.routerConfig.VHosts)

	// Build main upstream cluster. A main upstream that refers to a global Backend has none: the
	// policy engine routes its requests to the Backend's current revision cluster.
	mainBackend := upstreamBackendRef(&apiData.Upstream.Main, apiData.UpstreamDefinitions)
	mainUpstream, err := resolveSlotUpstream(rdc, "main", &apiData.Upstream.Main, apiData.UpstreamDefinitions, mainBackend)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve main upstream: %w", err)
	}

	// Check if dynamic cluster selection should be used. Enabled whenever the API has named
	// upstream definitions (so a policy can select one) OR a sandbox upstream (so a policy can
	// redirect between the API's own main/sandbox slots). Must mirror pkg/xds/translator.go's
	// useClusterHeader computation exactly — that's what determines whether Envoy's route uses
	// cluster_header routing; if this RDC (which feeds the policy engine's default-cluster
	// fallback) disagrees, Envoy expects a header the policy engine never sets.
	hasUpstreamDefinitions := apiData.UpstreamDefinitions != nil && len(*apiData.UpstreamDefinitions) > 0
	// A main upstream that is a Backend has no compiled-in cluster, so its routes always take
	// the cluster the policy engine names. (A sandbox Backend needs nothing more: hasSandbox
	// already turns cluster-header routing on.)
	useClusterHeader := hasUpstreamDefinitions || hasSandbox || mainBackend != ""
	defaultCluster := ""
	if useClusterHeader {
		// The default cluster must be the name Envoy actually knows the cluster by.
		// translateRuntimeConfig names clusters by their rdc.UpstreamClusters map key
		// (ClusterKey, e.g. "upstream_main_<host>_<port>"), NOT the sanitized
		// "cluster_<scheme>_<host>" form (EnvoyClusterName), so the cluster-header
		// fallback must reference ClusterKey or it points at a non-existent cluster.
		defaultCluster = mainUpstream.ClusterKey
	}

	// Determine auto host rewrite for main upstream
	mainAutoHostRewrite := true
	if apiData.Upstream.Main.HostRewrite != nil && *apiData.Upstream.Main.HostRewrite == api.UpstreamHostRewriteManual {
		mainAutoHostRewrite = false
	}

	// Guard: sandbox and main vhosts must differ, otherwise sandbox routes would
	// overwrite main routes (same route key) and the sandbox patch would leave only
	// a sandbox-cluster route with no main-cluster route at all.
	if hasSandbox {
		for _, mv := range mainVhosts {
			if mv == effectiveSandboxVHost {
				return nil, fmt.Errorf("sandbox upstream is configured but resolves to the same vhost %q as a main upstream; configure distinct vhosts to avoid route conflicts", effectiveSandboxVHost)
			}
		}
	}

	// Resolve API-level resilience timeouts once; operation-level values override these.
	apiTimeout, apiIdleTimeout, err := xds.ResolveResilience(apiData.Resilience)
	if err != nil {
		return nil, fmt.Errorf("invalid API-level resilience: %w", err)
	}

	// Build routes and policy chains for each operation
	for i, op := range apiData.Operations {
		// Operation-level resilience overrides API-level (per field); nil leaves the
		// global route timeout default in effect.
		opTimeout, opIdleTimeout, err := xds.ResolveResilience(op.Resilience)
		if err != nil {
			return nil, fmt.Errorf("invalid resilience for operation %s %s: %w", op.EffectiveMethod(), op.EffectivePath(), err)
		}
		routeTimeout := buildRouteTimeout(opTimeout, apiTimeout, opIdleTimeout, apiIdleTimeout)

		vhosts := append([]string{}, mainVhosts...)
		if hasSandbox {
			vhosts = append(vhosts, effectiveSandboxVHost)
		}

		// Resolve the effective matching criteria (simple top-level form or the richer match
		// block) once per operation. Header matchers and their discriminator are vhost-
		// independent; the discriminator keeps the route key unique across operations that
		// share method/path/vhost but match on different headers (e.g. multiple Gateway-API
		// HTTPRoute rules on the same path).
		method := op.EffectiveMethod()
		opPath := op.EffectivePath()
		pathMatchType := op.EffectivePathMatchType()
		headerMatches := routeHeaderMatches(op)
		discriminator := xds.HeaderMatchDiscriminator(headerMatches)

		for _, vhost := range vhosts {
			routeKey := xds.GenerateRouteNameWithDiscriminator(method, apiData.Context, apiData.Version, opPath, vhost, discriminator)

			// Build route. Default is this route's own upstream (main's, until the sandbox
			// patch below overwrites it for sandbox-vhost routes) — the single field exposed
			// to the policy engine as the route's compiled-in upstream, regardless of slot.
			rdcRoute := &models.Route{
				Method:          method,
				Path:            xds.ConstructFullPath(apiData.Context, apiData.Version, opPath),
				OperationPath:   opPath,
				Vhost:           vhost,
				AutoHostRewrite: mainAutoHostRewrite,
				MatchHeaders:    headerMatches,
				PathMatchType:   pathMatchType,
				Order:           i,
				Timeout:         routeTimeout,
				Upstream: models.RouteUpstream{
					ClusterKey:       mainUpstream.ClusterKey,
					UseClusterHeader: useClusterHeader,
					DefaultCluster:   defaultCluster,
					Default:          mainUpstream.defaultInfo(),
					DefaultBackend:   mainBackend,
				},
			}
			rdc.Routes[routeKey] = rdcRoute

			// MCP POST routes use a resolver-generated chain key instead of the route key.
			// The resolver and transformer must build the same key for policy-chain lookup.
			// ResolverConfig and CanonicalChainKey are not needed for this resolver.
			chainKey := routeKey
			resolverBearing := mcpResolved && isMCPMultiplexedRoute(method, opPath)
			if resolverBearing {
				rdcRoute.ResolverName = MCPResolverName
				chainKey = rdc.ChainKeyFor(vhost, mcpResolverOperation)
			}

			// Build policy chain: API-level + operation-level + system policies
			chain := t.withBudgets(cfg, t.buildPolicyChain(apiPolicies, op.Policies))

			// A route whose chain can pick a global Backend is divertible on its own, per route:
			// APIs that never route to Backends keep today's route shape exactly.
			if !rdcRoute.Upstream.UseClusterHeader && t.chainRoutesToBackends(chain) {
				rdcRoute.Upstream.UseClusterHeader = true
				rdcRoute.Upstream.DefaultCluster = mainUpstream.ClusterKey
			}

			injected := utils.InjectSystemPolicies(chain, t.systemConfig, systemPolicyProps)
			routeChain := sdkChainToModel(injected)
			// Fault policies: this operation's entries then the API's, which is the order
			// they execute in, and then the fault-path system policies LAST.
			//
			// NOT InjectSystemPolicies: that prepends every enabled system policy, and
			// both halves are wrong here. Prepending would run the collector before the
			// operator's handlers, publishing the failure as it looked before they shaped
			// it; and only a system policy that implements the FaultPolicy contract can
			// run here at all, which is what FaultPath opts into.
			//
			// Protocol-specific error formatting is still not a chain entry — it is a
			// default the engine applies after this chain runs (policy-engine
			// internal/faultformat) — so an API with no fault policies of its own gets a
			// body its client can parse, and now also gets its failure recorded.
			routeChain.FaultPolicies = appendFaultSystemPolicies(
				mergeFaultPolicies(
					t.collectFaultPolicies(op.FaultPolicies, policyv1alpha.LevelRoute),
					apiFaultPolicies,
				),
				faultSystemPolicies,
			)
			// Keyed by chainKey, not routeKey: an MCP multiplexed POST route files its
			// chain under a resolver-generated key, and fault policies have to land on
			// the same chain the engine will look up.
			rdc.PolicyChains[chainKey] = routeChain
		}
	}

	// Add upstream definition clusters for dynamic routing
	if apiData.UpstreamDefinitions != nil {
		for _, def := range *apiData.UpstreamDefinitions {
			if len(def.Upstreams) == 0 || def.Upstreams[0].Url == "" {
				continue
			}
			defClusterKey := "upstream_" + cfg.Kind + "_" + cfg.UUID + "_" + SanitizeUpstreamDefinitionName(def.Name)
			uc, err := UpstreamClusterFromDefinition(def)
			if err != nil {
				return nil, err
			}
			rdc.UpstreamClusters[defClusterKey] = uc
		}
	}

	// Add sandbox upstream and update sandbox routes if present
	if hasSandbox {
		sbBackend := upstreamBackendRef(apiData.Upstream.Sandbox, apiData.UpstreamDefinitions)
		sbUpstream, err := resolveSlotUpstream(rdc, "sandbox", apiData.Upstream.Sandbox, apiData.UpstreamDefinitions, sbBackend)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve sandbox upstream: %w", err)
		}

		sbAutoHostRewrite := true
		if apiData.Upstream.Sandbox.HostRewrite != nil && *apiData.Upstream.Sandbox.HostRewrite == api.UpstreamHostRewriteManual {
			sbAutoHostRewrite = false
		}

		// Update sandbox vhost routes to point to sandbox cluster. The route key must be
		// derived with the same header-match discriminator used when the routes were built
		// above, otherwise header-matched routes would not be found and re-pointed.
		for _, op := range apiData.Operations {
			discriminator := xds.HeaderMatchDiscriminator(routeHeaderMatches(op))
			routeKey := xds.GenerateRouteNameWithDiscriminator(op.EffectiveMethod(), apiData.Context, apiData.Version, op.EffectivePath(), effectiveSandboxVHost, discriminator)
			if r, exists := rdc.Routes[routeKey]; exists {
				r.Upstream.ClusterKey = sbUpstream.ClusterKey
				// Mirror main on sandbox routes: cluster_header lets a dynamic-endpoint policy
				// divert sandbox traffic, defaulting to the sandbox cluster when none does.
				r.Upstream.UseClusterHeader = useClusterHeader
				if useClusterHeader {
					// Use ClusterKey (the name Envoy knows the cluster by), not
					// EnvoyClusterName — see the main-cluster default above.
					r.Upstream.DefaultCluster = sbUpstream.ClusterKey
				} else {
					r.Upstream.DefaultCluster = ""
				}
				// This route belongs to the sandbox slot — its own default upstream is
				// the sandbox's, not main's, and so is its Backend, if it has one.
				r.Upstream.Default = sbUpstream.defaultInfo()
				r.Upstream.DefaultBackend = sbBackend
				r.AutoHostRewrite = sbAutoHostRewrite
			}
		}
	}

	return rdc, nil
}

// UpstreamClusterFromDefinition converts an upstreamDefinitions entry — or a gateway-wide
// Endpoint, which has the same shape — into the upstream-cluster model the xDS translator builds
// a cluster from. Weights are kept, every target is used, and a definition mixing https and
// plaintext targets is rejected.
func UpstreamClusterFromDefinition(def api.UpstreamDefinition) (*models.UpstreamCluster, error) {
	basePath := "/"
	if def.BasePath != nil && *def.BasePath != "" {
		basePath = *def.BasePath
	}
	connectTimeout, err := definitionConnectTimeout(&def)
	if err != nil {
		return nil, fmt.Errorf("upstream definition '%s': %w", def.Name, err)
	}
	endpoints := make([]models.Endpoint, 0, len(def.Upstreams))
	tlsExists := false
	plaintextExists := false
	for _, up := range def.Upstreams {
		parsedURL, err := url.Parse(up.Url)
		if err != nil {
			return nil, fmt.Errorf("invalid URL in upstream definition '%s': %w", def.Name, err)
		}
		ep := models.Endpoint{Host: parsedURL.Hostname(), Port: ResolvePort(parsedURL)}
		if up.Weight != nil {
			ep.Weight = up.Weight
		}
		endpoints = append(endpoints, ep)
		if parsedURL.Scheme == "https" {
			tlsExists = true
		} else {
			plaintextExists = true
		}
	}
	// A single Envoy cluster has one transport socket, and the model carries one TLS bit
	// for the whole cluster (createWeightedCluster applies it to every endpoint). A weighted
	// definition that mixes https and non-https endpoints therefore cannot be represented —
	// the plaintext endpoints would be silently dialed over TLS. Reject it with a clear error
	// instead of collapsing to an ambiguous single flag. Uniform definitions (all https or all
	// plaintext) are unaffected: Enabled = tlsExists matches the previous "any https" result.
	if tlsExists && plaintextExists {
		return nil, fmt.Errorf("upstream definition '%s' mixes https and non-https endpoints; "+
			"all endpoints in a definition must use the same scheme", def.Name)
	}
	return &models.UpstreamCluster{
		Name:           def.Name,
		BasePath:       basePath,
		Endpoints:      endpoints,
		TLS:            upstreamTLSFromParams(def.Tls, tlsExists),
		ConnectTimeout: connectTimeout,
	}, nil
}

// splitVhosts parses a vhosts.main value into its individual hostnames; see
// config.SplitVhosts.
func splitVhosts(raw string) []string {
	return config.SplitVhosts(raw)
}

// routeHeaderMatches converts an operation's Gateway-API-style header matchers into the model form
// used for both the Envoy route match and the route-key discriminator. Returning a single canonical
// slice keeps the main route build and the sandbox patch loop in agreement on the route key.
func routeHeaderMatches(op api.Operation) []models.RouteHeaderMatch {
	headers := op.EffectiveHeaders()
	if len(headers) == 0 {
		return nil
	}
	matches := make([]models.RouteHeaderMatch, 0, len(headers))
	for _, h := range headers {
		headerType := "Exact"
		if h.Type != nil {
			headerType = string(*h.Type)
		}
		matches = append(matches, models.RouteHeaderMatch{
			Name:  h.Name,
			Value: h.Value,
			Type:  headerType,
		})
	}
	return matches
}

// collectAPIPolicies validates and collects API-level policies into SDK format.
// buildRouteTimeout applies operation-over-API precedence (per field) and returns a
// *models.RouteTimeout, or nil when neither level configured any timeout (so the global
// route timeout default applies).
func buildRouteTimeout(opTimeout, apiTimeout, opIdle, apiIdle *time.Duration) *models.RouteTimeout {
	timeout := opTimeout
	if timeout == nil {
		timeout = apiTimeout
	}
	idle := opIdle
	if idle == nil {
		idle = apiIdle
	}
	if timeout == nil && idle == nil {
		return nil
	}
	return &models.RouteTimeout{Timeout: timeout, IdleTimeout: idle}
}

// collectAPIPolicies returns the resolved API-level policies as a slice in spec order.
// A slice (not a name-keyed map) is used deliberately: the same policy name may legitimately
// appear more than once at the API level (e.g. an LLM provider attaching two set-headers
// guardrails), and each occurrence must be preserved rather than collapsed to the last one.
func (t *RestAPITransformer) collectAPIPolicies(policies *[]api.Policy) []policyenginev1.PolicyInstance {
	return resolvePolicyInstances(t.policyDefinitions, t.latestVersions, policies, policyv1alpha.LevelAPI)
}

// resolvePolicyInstances resolves one attachment scope's policies to SDK instances,
// preserving spec order and dropping (with a log line) any whose version cannot be
// resolved. It is a free function rather than a method because every kind's
// transformer does exactly this over its own scopes — an Agent has three of them
// (operation-common, per-operation, public Agent Card) and no api.RestAPI to hang
// them off — and a second copy of the resolve-or-drop rule is how the two drift.
func resolvePolicyInstances(
	definitions map[string]models.PolicyDefinition,
	latestVersions map[string]string,
	policies *[]api.Policy,
	level policyv1alpha.Level,
) []policyenginev1.PolicyInstance {
	var result []policyenginev1.PolicyInstance
	if policies == nil {
		return result
	}
	for _, p := range *policies {
		resolved, err := config.ResolvePolicyVersion(definitions, latestVersions, p.Name, p.Version)
		if err != nil {
			slog.Error("Failed to resolve policy version",
				"policy_name", p.Name, "attached_to", string(level), "error", err)
			continue
		}
		result = append(result, convertAPIPolicyToSDK(p, level, versionutil.MajorVersion(resolved)))
	}
	return result
}

// collectFaultPolicies resolves one level's fault policies into the model policies that
// travel to the engine. Unlike collectAPIPolicies the result is returned as models.Policy
// directly, because fault policies bypass buildPolicyChain and InjectSystemPolicies
// entirely: it is the authored list, in the order declared.
//
// An entry whose version cannot be resolved is dropped with an error logged, matching the
// normal chain — a bad failure-path entry must not stop the API deploying.
func (t *RestAPITransformer) collectFaultPolicies(
	faultPolicies *[]api.Policy,
	level policyv1alpha.Level,
) []models.Policy {
	return collectFaultPolicies(t.policyDefinitions, t.latestVersions, faultPolicies, level)
}

// collectFaultPolicies resolves a fault list against the policy registry.
//
// A free function rather than a method because two transformers need it and they are
// different types: a REST API and an Agent resolve the same list the same way, and the only
// thing either brings is the registry to resolve against. Duplicating it per transformer is
// how the two would drift on which errors are skipped versus fatal.
func collectFaultPolicies(
	policyDefinitions map[string]models.PolicyDefinition,
	latestVersions map[string]string,
	faultPolicies *[]api.Policy,
	level policyv1alpha.Level,
) []models.Policy {
	if faultPolicies == nil || len(*faultPolicies) == 0 {
		return nil
	}
	result := make([]models.Policy, 0, len(*faultPolicies))
	for _, p := range *faultPolicies {
		resolved, err := config.ResolvePolicyVersion(policyDefinitions, latestVersions, p.Name, p.Version)
		if err != nil {
			slog.Error("Failed to resolve policy version for fault-policies policy",
				"policy_name", p.Name, "level", string(level), "error", err)
			continue
		}
		inst := convertAPIPolicyToSDK(p, level, versionutil.MajorVersion(resolved))
		result = append(result, models.Policy{
			Name:               inst.Name,
			Version:            inst.Version,
			Params:             inst.Parameters,
			ExecutionCondition: inst.ExecutionCondition,
		})
	}
	return result
}

// mergeFaultPolicies combines an operation's fault entries with the API's, in the order
// they will EXECUTE: operation-level first, then API-level.
//
// The construction order is the opposite of buildPolicyChain's because a fault list executes
// FORWARD, while the response chain is built API-then-operation and executed back to front.
// Both end up running the operation's entries first.
//
// Both levels run; the operation does not override the API. A fault entry is a handler rather
// than a setting, so two of them are additive.
func mergeFaultPolicies(opFault, apiFault []models.Policy) []models.Policy {
	if len(opFault) == 0 {
		return apiFault
	}
	if len(apiFault) == 0 {
		return opFault
	}
	merged := make([]models.Policy, 0, len(opFault)+len(apiFault))
	merged = append(merged, opFault...)
	merged = append(merged, apiFault...)
	return merged
}

// appendFaultSystemPolicies puts the fault-path system policies after the operator's own.
//
// A separate function from mergeFaultPolicies because the two answer different questions.
// mergeFaultPolicies decides precedence between two levels an operator authored, and either
// side may legitimately be empty. This appends entries the operator did not author and
// cannot reorder, and it must hold even when the operator authored nothing — an API with no
// fault policies still has its failures recorded.
func appendFaultSystemPolicies(authored, systemFault []models.Policy) []models.Policy {
	if len(systemFault) == 0 {
		return authored
	}
	out := make([]models.Policy, 0, len(authored)+len(systemFault))
	out = append(out, authored...)
	out = append(out, systemFault...)
	return out
}

// buildPolicyChain builds a merged list: API-level + operation-level policies (SDK format).
func (t *RestAPITransformer) buildPolicyChain(
	apiPolicies []policyenginev1.PolicyInstance,
	opPolicies *[]api.Policy,
) []policyenginev1.PolicyInstance {
	var result []policyenginev1.PolicyInstance

	// API-level policies (already resolved, in spec order, evaluated before operation-level).
	result = append(result, apiPolicies...)

	// Operation-level policies
	result = append(result,
		resolvePolicyInstances(t.policyDefinitions, t.latestVersions, opPolicies, policyv1alpha.LevelRoute)...)

	return result
}

// upstreamClusterResult holds the result of resolving and registering an upstream cluster.
type upstreamClusterResult struct {
	// ClusterKey is the internal key used in rdc.UpstreamClusters.
	ClusterKey string
	// EnvoyClusterName is the Envoy cluster name matching pkg/xds/translator.go's
	// sanitizeClusterName format ("cluster_<scheme>_<sanitized_host>").
	// This is the value Envoy knows the cluster by, so PE must use it for x-target-upstream.
	EnvoyClusterName string
	// BasePath is the URL path component of the upstream (e.g. "/anything/foo").
	BasePath string
	// URL is the resolved upstream origin (scheme://host[:port], no path — see BasePath).
	URL string
}

// UpstreamInfo converts the resolved cluster result into the shared wire shape
// carried to the policy engine (sdk/core/policyengine.UpstreamInfo).
func (r *upstreamClusterResult) UpstreamInfo() policyenginev1.UpstreamInfo {
	return policyenginev1.UpstreamInfo{
		ClusterName: r.EnvoyClusterName,
		URL:         r.URL,
		BasePath:    r.BasePath,
	}
}

// defaultInfo is the route's compiled-in default upstream for the policy engine, or nil for a
// slot that refers to a global Backend, whose current record the engine reads per request.
func (r *upstreamClusterResult) defaultInfo() *policyenginev1.UpstreamInfo {
	if r.ClusterKey == "" {
		return nil
	}
	info := r.UpstreamInfo()
	return &info
}

// upstreamBackendRef returns the global Backend an API's main or sandbox upstream refers to: a
// ref that names no entry of the API's upstreamDefinitions, which take precedence. It returns
// "" for a URL, or for a ref to one of the API's own definitions.
func upstreamBackendRef(up *api.Upstream, defs *[]api.UpstreamDefinition) string {
	if up == nil || up.Ref == nil {
		return ""
	}
	name := strings.TrimSpace(*up.Ref)
	if name == "" || lookupUpstreamDefinition(name, defs) != nil {
		return ""
	}
	return name
}

// resolveSlotUpstream resolves an API's main or sandbox upstream. A slot that refers to a global
// Backend gets no cluster of its own; any other is added to the RuntimeDeployConfig.
func resolveSlotUpstream(
	rdc *models.RuntimeDeployConfig,
	upstreamName string,
	up *api.Upstream,
	upstreamDefinitions *[]api.UpstreamDefinition,
	backend string,
) (*upstreamClusterResult, error) {
	if backend != "" {
		return &upstreamClusterResult{}, nil
	}
	return addUpstreamCluster(rdc, upstreamName, up, upstreamDefinitions)
}

// addUpstreamCluster resolves an upstream and adds it to the RuntimeDeployConfig.
//
// A free function rather than a transformer method: it reads nothing from the
// transformer, and every kind resolves its upstream the same way. The Agent
// transformer calls it directly so that an Agent's cluster key, base path, Envoy
// cluster name and TLS flag are derived by the identical code path as a REST API's
// — those four values are what the route rewrite and the policy engine's
// default-upstream both key off. GraphQLAPITransformer calls it directly for the
// same reason, to resolve its own main/sandbox upstream clusters without
// duplicating the resolution logic (URL/ref lookup, port defaulting, TLS
// detection, connect-timeout resolution).
func addUpstreamCluster(
	rdc *models.RuntimeDeployConfig,
	upstreamName string,
	up *api.Upstream,
	upstreamDefinitions *[]api.UpstreamDefinition,
) (*upstreamClusterResult, error) {
	rawURL, refBasePath, err := resolveUpstreamURL(upstreamName, up, upstreamDefinitions)
	if err != nil {
		return nil, err
	}

	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid %s upstream URL: %w", upstreamName, err)
	}
	if parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return nil, fmt.Errorf("invalid %s upstream URL: must include host and http/https scheme", upstreamName)
	}

	port := ResolvePort(parsedURL)
	// Direct URLs carry their base path in the path; a ref takes its base path solely from
	// the definition's basePath field (upstreamDefinitions URLs are host[:port] only).
	basePath := parsedURL.Path
	if refBasePath != nil {
		basePath = *refBasePath
	}
	if basePath == "" {
		basePath = "/"
	}

	// Only a referenced upstreamDefinition can carry a connect timeout or a
	// tls block; a direct-URL upstream has neither.
	var connectTimeout *time.Duration
	var refDef *api.UpstreamDefinition
	if up != nil && up.Ref != nil && strings.TrimSpace(*up.Ref) != "" {
		refDef = lookupUpstreamDefinition(*up.Ref, upstreamDefinitions)
		ct, terr := definitionConnectTimeout(refDef)
		if terr != nil {
			return nil, fmt.Errorf("%s upstream: %w", upstreamName, terr)
		}
		connectTimeout = ct
	}

	var tls *map[string]interface{}
	if refDef != nil {
		tls = refDef.Tls
	}
	upstreamTLS := upstreamTLSFromParams(tls, parsedURL.Scheme == "https")
	clusterKey := upstreamClusterKey(upstreamName, parsedURL.Hostname(), port, parsedURL.Scheme, upstreamTLS)

	// The definition name keys the per-upstream trust secret, so it must
	// match the one the definitions loop uses.
	defName := ""
	if refDef != nil {
		defName = refDef.Name
	}

	rdc.UpstreamClusters[clusterKey] = &models.UpstreamCluster{
		Name:     defName,
		BasePath: basePath,
		Endpoints: []models.Endpoint{{
			Host: parsedURL.Hostname(),
			Port: port,
		}},
		TLS:            upstreamTLS,
		ConnectTimeout: connectTimeout,
	}

	return &upstreamClusterResult{
		ClusterKey:       clusterKey,
		EnvoyClusterName: sanitizeEnvoyClusterName(parsedURL.Host, parsedURL.Scheme),
		BasePath:         basePath,
		URL:              fmt.Sprintf("%s://%s", parsedURL.Scheme, parsedURL.Host),
	}, nil
}

// upstreamClusterKey names the Envoy cluster for an API's main or sandbox
// upstream. Envoy keeps one cluster per name across every deployed API, so an
// upstream without a tls block is named by host and port alone, while one with
// a tls block also carries a suffix derived from its TLS settings: two APIs
// reach the same host:port through one cluster only when they present the same
// identity and trust the same authorities.
func upstreamClusterKey(upstreamName, host string, port int, scheme string, tls *models.UpstreamTLS) string {
	key := fmt.Sprintf("upstream_%s_%s_%d", upstreamName, host, port)
	if tls == nil || !tls.HasTLSBlock {
		return key
	}
	trustedCAs := append([]string{}, tls.TrustedCANames...)
	sort.Strings(trustedCAs)
	settings, _ := json.Marshal(struct {
		Scheme         string   `json:"scheme"`
		Identity       string   `json:"identity"`
		TrustedCAs     []string `json:"trustedCAs"`
		VerifyHostName bool     `json:"verifyHostName"`
	}{scheme, tls.IdentityName, trustedCAs, tls.VerifyHostName})
	sum := sha256.Sum256(settings)
	return key + "_" + hex.EncodeToString(sum[:4])
}

// sanitizeEnvoyClusterName computes the Envoy cluster name from a URL host and scheme,
// matching the sanitizeClusterName logic in pkg/xds/translator.go.
func sanitizeEnvoyClusterName(host, scheme string) string {
	name := strings.ReplaceAll(host, ".", "_")
	name = strings.ReplaceAll(name, ":", "_")
	return "cluster_" + scheme + "_" + name
}

// lookupUpstreamDefinition returns the upstream definition named ref (after trimming
// whitespace), or nil if defs is nil or no definition matches.
func lookupUpstreamDefinition(ref string, defs *[]api.UpstreamDefinition) *api.UpstreamDefinition {
	if defs == nil {
		return nil
	}
	name := strings.TrimSpace(ref)
	for i := range *defs {
		if strings.TrimSpace((*defs)[i].Name) == name {
			return &(*defs)[i]
		}
	}
	return nil
}

// definitionConnectTimeout parses an upstream definition's timeout.connect into a
// *time.Duration. A nil definition, absent timeout, or empty string yields (nil, nil)
// meaning "use the router's global default". A malformed or non-positive value is an
// error so a bad config fails fast instead of silently falling back to the default.
func definitionConnectTimeout(def *api.UpstreamDefinition) (*time.Duration, error) {
	if def == nil || def.Timeout == nil || def.Timeout.Connect == nil {
		return nil, nil
	}
	s := strings.TrimSpace(*def.Timeout.Connect)
	if s == "" {
		return nil, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return nil, fmt.Errorf("invalid connect timeout %q: %w", s, err)
	}
	if d <= 0 {
		return nil, fmt.Errorf("connect timeout must be positive, got %v", d)
	}
	return &d, nil
}

// resolveUpstreamURL resolves the URL from an upstream (direct URL or ref). For a ref it
// also returns the referenced definition's base path (from basePath, never the URL); for a
// direct URL the returned base-path pointer is nil, signalling the caller to use the URL path.
func resolveUpstreamURL(name string, up *api.Upstream, defs *[]api.UpstreamDefinition) (string, *string, error) {
	if up.Url != nil && strings.TrimSpace(*up.Url) != "" {
		return strings.TrimSpace(*up.Url), nil, nil
	}
	if up.Ref != nil && strings.TrimSpace(*up.Ref) != "" {
		refName := strings.TrimSpace(*up.Ref)
		if defs == nil {
			return "", nil, fmt.Errorf("upstream definition '%s' referenced but no definitions provided", refName)
		}
		for _, def := range *defs {
			if def.Name == refName {
				if len(def.Upstreams) == 0 || def.Upstreams[0].Url == "" {
					return "", nil, fmt.Errorf("upstream definition '%s' has no URLs", refName)
				}
				basePath := ""
				if def.BasePath != nil {
					basePath = *def.BasePath
				}
				return def.Upstreams[0].Url, &basePath, nil
			}
		}
		return "", nil, fmt.Errorf("upstream definition '%s' not found", refName)
	}
	return "", nil, fmt.Errorf("%s upstream has no URL or ref", name)
}

// ResolvePort returns the port from a URL, defaulting to 80/443.
func ResolvePort(u *url.URL) int {
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err == nil {
			return port
		}
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}

// upstreamTLSFromParams builds the runtime TLS model for one API-traffic
// upstream cluster. tls is the validated tls block, or nil; enabled is
// whether the target uses https.
func upstreamTLSFromParams(tls *map[string]interface{}, enabled bool) *models.UpstreamTLS {
	if tls == nil {
		return &models.UpstreamTLS{Enabled: enabled, APITraffic: true}
	}
	identity, trustedCAs, verifyHostName := config.ResolveUpstreamTLSFromParams(*tls)
	return &models.UpstreamTLS{
		Enabled:        enabled,
		APITraffic:     true,
		HasTLSBlock:    true,
		IdentityName:   identity,
		TrustedCANames: trustedCAs,
		VerifyHostName: verifyHostName,
	}
}

// SanitizeUpstreamDefinitionName replaces dots and colons for Envoy cluster name compatibility.
func SanitizeUpstreamDefinitionName(name string) string {
	name = strings.ReplaceAll(name, ".", "_")
	name = strings.ReplaceAll(name, ":", "_")
	return name
}

// convertAPIPolicyToSDK converts an api.Policy to policyenginev1.PolicyInstance.
func convertAPIPolicyToSDK(p api.Policy, attachedTo policyv1alpha.Level, resolvedVersion string) policyenginev1.PolicyInstance {
	paramsMap := make(map[string]interface{})
	if p.Params != nil {
		for k, v := range *p.Params {
			paramsMap[k] = v
		}
	}
	if attachedTo != "" {
		paramsMap["attachedTo"] = string(attachedTo)
	}

	return policyenginev1.PolicyInstance{
		Name:               p.Name,
		Version:            resolvedVersion,
		Enabled:            true,
		ExecutionCondition: p.ExecutionCondition,
		Parameters:         paramsMap,
	}
}

// sdkChainToModel converts a slice of SDK PolicyInstance to a models.PolicyChain.
func sdkChainToModel(instances []policyenginev1.PolicyInstance) *models.PolicyChain {
	chain := &models.PolicyChain{
		Policies: make([]models.Policy, 0, len(instances)),
	}
	for _, inst := range instances {
		chain.Policies = append(chain.Policies, models.Policy{
			Name:               inst.Name,
			Version:            inst.Version,
			Params:             inst.Parameters,
			ExecutionCondition: inst.ExecutionCondition,
		})
	}
	return chain
}
