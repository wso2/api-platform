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

package xdsclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/common/apikey"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/faultformat"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/kernel"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	policyenginev1 "github.com/wso2/api-platform/sdk/core/policyengine"
)

// TransportMetadata carries out-of-band data that is not part of the policy configuration
// itself but needed by the PE for runtime behavior (e.g., redacting sensitive values in dumps).
type TransportMetadata struct {
	SensitiveValues []string `json:"sensitive_values,omitempty"`
}

// StoredPolicyConfig represents stored policy configuration from gateway-controller
// Uses SDK types for routes, adds gateway-specific metadata wrapper
type StoredPolicyConfig struct {
	ID                string                       `json:"id"`
	Configuration     policyenginev1.Configuration `json:"configuration"`
	Version           int64                        `json:"version"`
	TransportMetadata *TransportMetadata           `json:"transport_metadata,omitempty"`
}

// appliedRoute records the signature and built chain last applied for a route,
// so a subsequent snapshot can reuse the chain when the config is unchanged.
type appliedRoute struct {
	signature string
	chain     *registry.PolicyChain
}

// ResourceHandler handles xDS resource updates
type ResourceHandler struct {
	kernel              *kernel.Kernel
	registry            *registry.PolicyRegistry
	resolvers           resolver.ResolverRegistry
	configLoader        *kernel.ConfigLoader
	apiKeyHandler       *APIKeyOperationHandler
	lazyResourceHandler *LazyResourceHandler
	subscriptionStore   *policyenginev1.SubscriptionStore
	subscriptionHandler *SubscriptionStateHandler

	// lastApplied maps routeKey -> the signature and chain currently applied.
	// Used by HandlePolicyChainUpdate to reuse unchanged chains instead of
	// re-invoking each policy's GetPolicy factory on every SotW snapshot.
	// Safe without a lock: HandlePolicyChainUpdate runs serially on the single
	// ADS recv goroutine.
	lastApplied map[string]appliedRoute
}

// NewResourceHandler creates a new ResourceHandler.
// resolvers is the frozen operation-resolver registry; a nil value is treated as
// an identity-only registry, so a route naming any other resolver is skipped at
// ingest rather than resolving by identity behind the operator's back.
func NewResourceHandler(k *kernel.Kernel, reg *registry.PolicyRegistry, resolvers resolver.ResolverRegistry) *ResourceHandler {
	apiKeyStore := apikey.GetAPIkeyStoreInstance()
	lazyResourceStore := policy.GetLazyResourceStoreInstance()
	subStore := policyenginev1.GetSubscriptionStoreInstance()
	return &ResourceHandler{
		kernel:              k,
		registry:            reg,
		resolvers:           resolvers,
		configLoader:        kernel.NewConfigLoader(k, reg),
		apiKeyHandler:       NewAPIKeyOperationHandler(apiKeyStore, slog.Default()),
		lazyResourceHandler: NewLazyResourceHandler(lazyResourceStore, slog.Default()),
		subscriptionStore:   subStore,
		subscriptionHandler: NewSubscriptionStateHandler(subStore, slog.Default()),
		lastApplied:         make(map[string]appliedRoute),
	}
}

// policyChainWithMetadata pairs a PolicyChain config with its API metadata
type policyChainWithMetadata struct {
	config   *policyenginev1.PolicyChain
	metadata policyenginev1.Metadata
}

// HandlePolicyChainUpdate processes custom PolicyChainConfig resources from ADS response
func (h *ResourceHandler) HandlePolicyChainUpdate(ctx context.Context, resources []*anypb.Any, version string) error {
	slog.InfoContext(ctx, "Handling policy chain update via ADS",
		"version", version,
		"num_resources", len(resources))

	// Parse all resources first (validation phase)
	// Each resource is a StoredPolicyConfig containing multiple routes with shared API metadata
	configsWithMetadata := make([]policyChainWithMetadata, 0)
	var allSensitiveValues []string

	// snapshotRouteKeys records every route key that appeared in this snapshot,
	// including routes that fail validation or rebuild below. Removal detection
	// keys off this set (not the successfully-built chains) so a route that is
	// present-but-rejected is not misreported as REMOVED — its own warning/error
	// log already explains why it was dropped.
	snapshotRouteKeys := make(map[string]bool)

	for i, resource := range resources {
		if resource.TypeUrl != PolicyChainTypeURL {
			slog.WarnContext(ctx, "Skipping resource with unexpected type",
				"expected", PolicyChainTypeURL,
				"actual", resource.TypeUrl,
				"index", i)
			continue
		}

		// Unmarshal google.protobuf.Struct from the Any
		// The xDS server double-wraps: res.Value contains serialized Any,
		// which in turn contains the serialized Struct
		innerAny := &anypb.Any{}
		if err := proto.Unmarshal(resource.Value, innerAny); err != nil {
			return fmt.Errorf("failed to unmarshal inner Any from resource: %w", err)
		}

		// Now unmarshal the Struct from the inner Any's Value
		policyStruct := &structpb.Struct{}
		if err := proto.Unmarshal(innerAny.Value, policyStruct); err != nil {
			return fmt.Errorf("failed to unmarshal policy struct from inner Any: %w", err)
		}

		// Convert Struct to JSON then to StoredPolicyConfig
		jsonBytes, err := protojson.Marshal(policyStruct)
		if err != nil {
			return fmt.Errorf("failed to marshal policy struct to JSON: %w", err)
		}

		var storedConfig StoredPolicyConfig
		if err := json.Unmarshal(jsonBytes, &storedConfig); err != nil {
			return fmt.Errorf("failed to unmarshal stored policy config from JSON: %w", err)
		}

		slog.InfoContext(ctx, "Parsed StoredPolicyConfig",
			"id", storedConfig.ID,
			"api_name", storedConfig.Configuration.Metadata.APIName,
			"routes", len(storedConfig.Configuration.Routes))

		// Collect sensitive values from transport metadata for redaction.
		if storedConfig.TransportMetadata != nil {
			allSensitiveValues = append(allSensitiveValues, storedConfig.TransportMetadata.SensitiveValues...)
		}

		// Extract API metadata (shared by all routes in this StoredPolicyConfig)
		apiMetadata := storedConfig.Configuration.Metadata

		// Extract PolicyChain configurations (already in SDK format)
		routeConfigs := h.convertStoredConfigToPolicyChains(&storedConfig)

		// Validate each route configuration and pair with metadata
		// Note: We log errors but continue to avoid NACK loops when policies are missing
		for _, config := range routeConfigs {
			snapshotRouteKeys[config.RouteKey] = true
			if err := h.validatePolicyChainConfig(config); err != nil {
				slog.WarnContext(ctx, "Skipping invalid route configuration",
					"route", config.RouteKey,
					"error", err)
				continue // Skip this route but process others
			}
			configsWithMetadata = append(configsWithMetadata, policyChainWithMetadata{
				config:   config,
				metadata: apiMetadata,
			})
		}
	}

	// Reconcile against the last-applied set: reuse the existing chain when a
	// route's behavioral config is unchanged (skipping every GetPolicy factory
	// call for that route), rebuild only changed/new routes, and drop routes
	// absent from this snapshot. This keeps a redeploy of one API from
	// re-instantiating every other API's policies (xDS is State-of-the-World, so
	// every snapshot carries all routes).
	chains := make(map[string]*registry.PolicyChain)
	nextApplied := make(map[string]appliedRoute, len(configsWithMetadata))
	var reused, rebuilt, added int

	for _, cwm := range configsWithMetadata {
		routeKey := cwm.config.RouteKey

		// Fail-safe: if the signature can't be computed, treat the route as
		// changed and rebuild — never risk serving a stale chain.
		sig, sigErr := routeSignature(cwm.config, cwm.metadata)

		if sigErr == nil {
			if prev, ok := h.lastApplied[routeKey]; ok && prev.signature == sig {
				chains[routeKey] = prev.chain
				nextApplied[routeKey] = prev
				reused++
				slog.DebugContext(ctx, "Policy chain reconcile decision",
					"route", routeKey, "decision", "REUSED",
					"policyCount", len(prev.chain.Policies), "sig", shortSig(sig))
				continue
			}
		} else {
			slog.WarnContext(ctx, "Failed to compute route signature, forcing rebuild",
				"route", routeKey, "error", sigErr)
		}

		_, existed := h.lastApplied[routeKey]

		chain, err := h.buildPolicyChain(routeKey, cwm.config, cwm.metadata)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to build policy chain for route, skipping",
				"route", routeKey,
				"error", err)
			continue // Skip this route but process others
		}
		chains[routeKey] = chain
		// Only remember the signature when we could compute it; a failed
		// signature stays absent so the route rebuilds again next snapshot.
		if sigErr == nil {
			nextApplied[routeKey] = appliedRoute{signature: sig, chain: chain}
		}

		decision := "NEW"
		if existed {
			decision = "REBUILT"
			rebuilt++
		} else {
			added++
		}
		slog.DebugContext(ctx, "Policy chain reconcile decision",
			"route", routeKey, "decision", decision,
			"policyCount", len(chain.Policies), "sig", shortSig(sig))
	}

	// Report routes that dropped out of the snapshot (removed APIs/operations).
	// A route absent from chains but still present in the snapshot failed
	// validation/rebuild — it is logged elsewhere, not counted as REMOVED.
	removed := 0
	for routeKey := range h.lastApplied {
		if !snapshotRouteKeys[routeKey] {
			removed++
			slog.DebugContext(ctx, "Policy chain reconcile decision",
				"route", routeKey, "decision", "REMOVED")
		}
	}

	// Log the full set of routes being applied so we can detect missing routes
	chainKeys := make([]string, 0, len(chains))
	for key := range chains {
		chainKeys = append(chainKeys, key)
	}
	slog.DebugContext(ctx, "Applying policy chains (State of the World)",
		"count", len(chains),
		"routes", chainKeys)

	// Apply routes and sensitive values atomically so a concurrent config dump can never
	// observe new policy chains with stale sensitive values (which would bypass redaction).
	h.kernel.ApplyWholeRoutesAndSensitiveValues(chains, allSensitiveValues)

	// Commit the reconciliation state so the next snapshot diffs against exactly
	// what was just applied.
	h.lastApplied = nextApplied

	// Record metrics for policy chains loaded
	metrics.PolicyChainsLoaded.WithLabelValues("ads").Set(float64(len(chains)))

	// Calculate and record policies per chain
	for routeKey, chain := range chains {
		policyCount := float64(len(chain.Policies))
		// Extract API name from route key (format: "api-name::route-name" or just routeKey)
		apiName := routeKey
		if strings.Contains(routeKey, "::") {
			parts := strings.SplitN(routeKey, "::", 2)
			if len(parts) == 2 {
				apiName = parts[0]
			}
		}
		metrics.PoliciesPerChain.WithLabelValues(routeKey, apiName).Set(policyCount)
	}

	slog.InfoContext(ctx, "Policy chain update completed successfully",
		"version", version,
		"total_routes", len(chains),
		"reused", reused,
		"rebuilt", rebuilt,
		"new", added,
		"removed", removed)

	return nil
}

// HandleRouteConfigUpdate processes RouteConfig resources from ADS response.
// These contain metadata, resolver name, and upstream path info for each route.
func (h *ResourceHandler) HandleRouteConfigUpdate(ctx context.Context, resources []*anypb.Any, version string) error {
	slog.InfoContext(ctx, "Handling route config update via ADS",
		"version", version,
		"num_resources", len(resources))

	routeConfigs := make(map[string]*kernel.RouteConfig)

	for i, resource := range resources {
		if resource.TypeUrl != RouteConfigTypeURL {
			slog.WarnContext(ctx, "Skipping resource with unexpected type",
				"expected", RouteConfigTypeURL,
				"actual", resource.TypeUrl,
				"index", i)
			continue
		}

		// Unmarshal google.protobuf.Struct from the Any
		innerAny := &anypb.Any{}
		if err := proto.Unmarshal(resource.Value, innerAny); err != nil {
			return fmt.Errorf("failed to unmarshal inner Any from route config resource: %w", err)
		}

		routeStruct := &structpb.Struct{}
		if err := proto.Unmarshal(innerAny.Value, routeStruct); err != nil {
			return fmt.Errorf("failed to unmarshal route config struct from inner Any: %w", err)
		}

		// Convert Struct to JSON then to a map
		jsonBytes, err := protojson.Marshal(routeStruct)
		if err != nil {
			return fmt.Errorf("failed to marshal route config struct to JSON: %w", err)
		}

		var data map[string]interface{}
		if err := json.Unmarshal(jsonBytes, &data); err != nil {
			return fmt.Errorf("failed to unmarshal route config JSON: %w", err)
		}

		routeKey, _ := data["route_key"].(string)
		if routeKey == "" {
			slog.WarnContext(ctx, "Skipping route config with empty route_key", "index", i)
			continue
		}

		rc := &kernel.RouteConfig{}

		// Parse metadata
		if metaMap, ok := data["metadata"].(map[string]interface{}); ok {
			rc.Metadata = kernel.RouteMetadata{
				RouteName:      routeKey,
				APIName:        getStringFromMap(metaMap, "display_name"),
				APIVersion:     getStringFromMap(metaMap, "version"),
				Context:        getStringFromMap(metaMap, "api_context"),
				Vhost:          getStringFromMap(metaMap, "vhost"),
				APIKind:        getStringFromMap(metaMap, "kind"),
				TemplateHandle: getStringFromMap(metaMap, "template_handle"),
				ProviderName:   getStringFromMap(metaMap, "provider_name"),
				ProjectID:      getStringFromMap(metaMap, "project_id"),
				AgentID:        getStringFromMap(metaMap, "agent_id"),
				EnvironmentID:  getStringFromMap(metaMap, "environment_id"),
				OperationPath:  getStringFromMap(metaMap, "path"),
				APIId:          getStringFromMap(metaMap, "uuid"),
			}
		}

		// Resolution config: how this route's policy chain key is derived.
		// A route the resolver registry cannot serve is skipped entirely rather
		// than silently falling back to identity resolution, which would select
		// the route-level chain for every logical operation and look like it works.
		if !h.applyRouteResolution(ctx, routeKey, rc, data) {
			continue
		}

		rc.Metadata.ErrorFormat = routeErrorFormat(ctx, routeKey, data)
		rc.Metadata.DefaultUpstreamCluster = getStringFromMap(data, "default_upstream_cluster")
		rc.Metadata.DefaultBackend = getStringFromMap(data, "default_backend")
		rc.Metadata.UpstreamBasePath = getStringFromMap(data, "upstream_base_path")

		if m, ok := data["default_upstream"].(map[string]interface{}); ok {
			info := policyenginev1.UpstreamInfoFromMap(m)
			rc.Metadata.DefaultUpstream = &info
		}

		if pathsRaw, ok := data["upstream_definition_paths"].(map[string]interface{}); ok {
			paths := make(map[string]string, len(pathsRaw))
			for k, v := range pathsRaw {
				if s, ok := v.(string); ok {
					paths[k] = s
				}
			}
			rc.Metadata.UpstreamDefinitionPaths = paths
		}
		if urlsRaw, ok := data["upstream_definition_urls"].(map[string]interface{}); ok {
			urls := make(map[string]string, len(urlsRaw))
			for k, v := range urlsRaw {
				if s, ok := v.(string); ok && s != "" {
					urls[k] = s
				}
			}
			rc.Metadata.UpstreamDefinitionURLs = urls
		}

		routeConfigs[routeKey] = rc
	}

	// Apply atomically
	h.kernel.ApplyWholeRouteConfigs(routeConfigs)

	slog.InfoContext(ctx, "Route config update completed successfully",
		"version", version,
		"total_routes", len(routeConfigs))

	return nil
}

// applyRouteResolution parses a route's resolution fields (resolver_name,
// canonical_chain_key, resolver_config, max_request_body_bytes) onto rc and runs
// the resolver's Prepare hook.
//
// It reports whether the route is usable. A false return skips this one route with
// a logged reason and a metric — it never fails the whole update, because under
// State-of-the-World a NACK keeps the previous version of *every* RouteConfig, so
// one bad deployment would freeze route updates for every API on the gateway. This
// matches the existing per-entry convention in HandleRouteConfigUpdate, where
// structural failures (proto/protojson unmarshal) return an error but per-entry
// semantic problems (unknown type URL, empty route_key) log and continue.
func (h *ResourceHandler) applyRouteResolution(
	ctx context.Context,
	routeKey string,
	rc *kernel.RouteConfig,
	data map[string]interface{},
) bool {
	// canonical_chain_key is emitted on every directly-resolved route by a current
	// controller. An older controller omits it, in which case the route key is the
	// chain key — which is exactly what the pre-resolution policy engine assumed.
	// kernel.PrepareRoute applies that fallback, once, below.
	rc.CanonicalChainKey = getStringFromMap(data, "canonical_chain_key")
	rc.ResolverName = getStringFromMap(data, "resolver_name")
	rc.MaxRequestBodyBytes = getInt64FromMap(data, "max_request_body_bytes")

	// There is no operation map to parse or validate: a resolver-bearing route's chain
	// key is composed from the identified operation at request time, so completeness
	// is a question about the *chains*, which only the controller can answer at deploy
	// time. An unrecognised operation is a per-request outcome, not a bad route.

	if raw, present := data["resolver_config"]; present && raw != nil {
		encoded, err := json.Marshal(raw)
		if err != nil {
			slog.WarnContext(ctx, "Skipping route: resolver_config could not be re-encoded",
				"route", routeKey, "resolver", rc.ResolverName, "error", err)
			metrics.RouteResolutionIngestFailuresTotal.WithLabelValues("invalid_resolver_config").Inc()
			return false
		}
		rc.ResolverConfig = encoded
	}

	// Prepare runs once per route, here, so a resolver that must validate
	// configuration, compile a schema or build an index never does it per request. It
	// is mandatory: even an identity route is prepared, which is what removes the
	// special case from the request path.
	if err := kernel.PrepareRoute(h.resolvers, routeKey, rc); err != nil {
		var re *resolver.ResolutionError
		if errors.As(err, &re) && re.Kind == resolver.FailureUnknownResolver {
			slog.WarnContext(ctx, "Skipping route: unknown operation resolver",
				"route", routeKey, "resolver", rc.ResolverName)
			metrics.RouteResolutionIngestFailuresTotal.WithLabelValues("unknown_resolver").Inc()
			return false
		}
		slog.WarnContext(ctx, "Skipping route: resolver preparation failed",
			"route", routeKey, "resolver", rc.ResolverName, "error", err)
		metrics.RouteResolutionIngestFailuresTotal.WithLabelValues("prepare_failed").Inc()
		return false
	}

	return true
}

// routeErrorFormat reads the error shape a route opts into with error_format, keeping only
// a value this binary can render.
//
// An unknown value is logged and dropped rather than failing the route. Under
// State-of-the-World a refused route stops serving entirely, while a route with no format
// keeps serving with its kind's ordinary errors — the right side to fall on for a field that
// only ever changes how an error is spelled. Carrying the unknown value forward instead would
// leave every request on the route to discover, one at a time, that nothing renders it.
func routeErrorFormat(ctx context.Context, routeKey string, data map[string]interface{}) string {
	format := getStringFromMap(data, "error_format")
	if format == "" || faultformat.IsRouteFormat(format) {
		return format
	}
	slog.WarnContext(ctx, "Ignoring unknown route error_format",
		"route", routeKey, "error_format", format)
	return ""
}

// getStringFromMap safely extracts a string value from a map.
func getStringFromMap(m map[string]interface{}, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// getInt64FromMap safely extracts an integer value from a map. protojson renders
// every Struct number as a float64, and a JSON producer may also emit it as a
// string, so both are accepted. Anything that is not a positive whole number
// representable as an int64 reads as 0, which callers treat as "not configured" and
// resolve to their own default.
func getInt64FromMap(m map[string]interface{}, key string) int64 {
	v, ok := m[key]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case float64:
		// The range check has to happen before the conversion, not after. Go leaves
		// float-to-int conversion undefined when the value does not fit, and on this
		// platform it *saturates*: int64(float64(1<<63)) yields math.MaxInt64. A
		// nonsense value would therefore become the largest possible ceiling rather
		// than falling back to the default — the wrong direction for a limit that
		// bounds unauthenticated work.
		//
		// A fractional value is rejected rather than truncated: a byte count of 4096.5
		// is malformed config, and silently serving 4096 hides the producer's bug.
		// NaN falls out of the Trunc comparison, since NaN != NaN.
		if n < 1 || n >= math.Ldexp(1, 63) || n != math.Trunc(n) {
			return 0
		}
		return int64(n)
	case string:
		parsed, err := strconv.ParseInt(n, 10, 64)
		if err != nil || parsed <= 0 {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// convertStoredConfigToPolicyChains extracts PolicyChain configurations from StoredPolicyConfig
// With SDK types, the routes are already in the correct format
func (h *ResourceHandler) convertStoredConfigToPolicyChains(stored *StoredPolicyConfig) []*policyenginev1.PolicyChain {
	// Routes are already in PolicyChain format from the SDK
	// Just convert from slice values to slice of pointers
	configs := make([]*policyenginev1.PolicyChain, 0, len(stored.Configuration.Routes))
	for i := range stored.Configuration.Routes {
		configs = append(configs, &stored.Configuration.Routes[i])
	}
	return configs
}

// validatePolicyChainConfig validates a PolicyChain configuration.
// Only checks structural requirements (non-empty route key, name, version).
// Policy existence is handled gracefully in buildPolicyChain.
func (h *ResourceHandler) validatePolicyChainConfig(config *policyenginev1.PolicyChain) error {
	if config.RouteKey == "" {
		return fmt.Errorf("route_key is required")
	}

	for i, policyConfig := range config.Policies {
		if policyConfig.Name == "" {
			return fmt.Errorf("policy[%d]: name is required", i)
		}
		if policyConfig.Version == "" {
			return fmt.Errorf("policy[%d]: version is required", i)
		}

		// Check if policy exists in registry
		if err := h.registry.PolicyExists(policyConfig.Name, policyConfig.Version); err != nil {
			return fmt.Errorf("policy[%d]: %w", i, err)
		}
	}

	return nil
}

// getAllRouteKeys returns all registered route keys
// Note: This is a workaround since we can't access kernel.Routes directly
// In a production system, you might want to add a GetAllRoutes() method to Kernel
func (h *ResourceHandler) getAllRouteKeys() []string {
	// Since we can't access kernel.Routes directly, we'll track routes ourselves
	// or implement GetAllRoutes() in the Kernel
	// For now, we'll just return empty slice as xDS State of the World
	// will send all routes anyway, so unregistering is optional
	return []string{}
}

// buildPolicyChain builds a PolicyChain from configuration
// This is a copy of kernel.ConfigLoader.buildPolicyChain logic
func (h *ResourceHandler) buildPolicyChain(routeKey string, config *policyenginev1.PolicyChain, apiMetadata policyenginev1.Metadata) (*registry.PolicyChain, error) {
	var policyList []policy.Policy
	var policySpecs []policy.PolicySpec

	requiresRequestBody := false
	requiresResponseBody := false
	requiresRequestHeader := false
	requiresResponseHeader := false
	hasExecutionConditions := false
	supportsRequestStreaming := true
	supportsResponseStreaming := true
	hasRequestBodyPolicy := false
	hasResponseBodyPolicy := false

	for _, policyConfig := range config.Policies {
		// WARNING: routeSignature (signature.go) must capture every input this
		// function feeds into the policy instance. New keys read from
		// policyConfig.Parameters and new PolicyInstance fields are covered
		// automatically (Parameters and PolicyInstance are hashed wholesale), but
		// a NEW apiMetadata field added below is NOT — routeSignatureView projects
		// Metadata explicitly. If you consume another apiMetadata.* field here, add
		// it to routeSignatureView or reconciliation will reuse stale chains.
		metadata := policy.PolicyMetadata{
			RouteName:  routeKey,
			APIId:      apiMetadata.APIId,
			APIName:    apiMetadata.APIName,
			APIVersion: apiMetadata.Version,
		}

		if val, ok := policyConfig.Parameters["attachedTo"]; ok {
			if attachedTo, ok := val.(string); ok {
				metadata.AttachedTo = policy.Level(attachedTo)
			}
		}

		impl, mergedParams, err := h.registry.GetInstance(policyConfig.Name, policyConfig.Version, metadata, policyConfig.Parameters)
		if err != nil {
			return nil, fmt.Errorf("failed to create policy instance %s:%s: %w", policyConfig.Name, policyConfig.Version, err)
		}

		spec := policy.PolicySpec{
			Name:               policyConfig.Name,
			Version:            policyConfig.Version,
			Enabled:            policyConfig.Enabled,
			ExecutionCondition: policyConfig.ExecutionCondition,
			Parameters: policy.PolicyParameters{
				Raw: mergedParams,
			},
		}

		if policyConfig.ExecutionCondition != nil && *policyConfig.ExecutionCondition != "" {
			hasExecutionConditions = true
		}

		policyList = append(policyList, impl)
		policySpecs = append(policySpecs, spec)

		mode := impl.Mode()
		if mode.RequestBodyMode == policy.BodyModeBuffer || mode.RequestBodyMode == policy.BodyModeStream {
			requiresRequestBody = true
			hasRequestBodyPolicy = true
			if mode.RequestBodyMode == policy.BodyModeStream {
				if _, streaming := impl.(policy.StreamingRequestPolicy); !streaming {
					supportsRequestStreaming = false
					slog.Warn("[chain-build] policy declares RequestBodyMode=STREAM but does not implement StreamingRequestPolicy",
						"policy", policyConfig.Name, "route", routeKey)
				}
			} else {
				supportsRequestStreaming = false
			}
		}
		if mode.ResponseBodyMode == policy.BodyModeBuffer || mode.ResponseBodyMode == policy.BodyModeStream {
			requiresResponseBody = true
			hasResponseBodyPolicy = true
			if mode.ResponseBodyMode == policy.BodyModeStream {
				if _, streaming := impl.(policy.StreamingResponsePolicy); !streaming {
					supportsResponseStreaming = false
					slog.Warn("[chain-build] policy declares ResponseBodyMode=STREAM but does not implement StreamingResponsePolicy",
						"policy", policyConfig.Name, "route", routeKey)
				}
			} else {
				supportsResponseStreaming = false
			}
		}

		if mode.RequestHeaderMode == policy.HeaderModeProcess {
			if _, ok := impl.(policy.RequestHeaderPolicy); ok {
				requiresRequestHeader = true
			} else {
				slog.Warn("[chain-build] policy declares RequestHeaderMode=PROCESS but does not implement RequestHeaderPolicy",
					"policy", policyConfig.Name, "route", routeKey)
			}
		}
		if mode.ResponseHeaderMode == policy.HeaderModeProcess {
			if _, ok := impl.(policy.ResponseHeaderPolicy); ok {
				requiresResponseHeader = true
			} else {
				slog.Warn("[chain-build] policy declares ResponseHeaderMode=PROCESS but does not implement ResponseHeaderPolicy",
					"policy", policyConfig.Name, "route", routeKey)
			}
		}

		if mode.RequestBodyMode != policy.BodyModeSkip {
			if _, ok := impl.(policy.RequestPolicy); !ok {
				slog.Debug("[chain-build] policy declares non-SKIP RequestBodyMode but does not implement RequestPolicy (may be cross-phase body access)",
					"policy", policyConfig.Name, "mode", mode.RequestBodyMode, "route", routeKey)
			}
		}
		if mode.ResponseBodyMode != policy.BodyModeSkip {
			if _, ok := impl.(policy.ResponsePolicy); !ok {
				slog.Warn("[chain-build] policy declares non-SKIP ResponseBodyMode but does not implement ResponsePolicy",
					"policy", policyConfig.Name, "mode", mode.ResponseBodyMode, "route", routeKey)
			}
		}
	}

	if !hasRequestBodyPolicy {
		supportsRequestStreaming = false
	}
	if !hasResponseBodyPolicy {
		supportsResponseStreaming = false
	}

	faultPolicies, faultSpecs, faultHasConditions := h.buildFaultPolicies(routeKey, config, apiMetadata)

	chain := &registry.PolicyChain{
		Policies:                  policyList,
		PolicySpecs:               policySpecs,
		RequiresRequestBody:       requiresRequestBody,
		RequiresResponseBody:      requiresResponseBody,
		RequiresRequestHeader:     requiresRequestHeader,
		RequiresResponseHeader:    requiresResponseHeader,
		HasExecutionConditions:    hasExecutionConditions,
		SupportsRequestStreaming:  supportsRequestStreaming,
		SupportsResponseStreaming: supportsResponseStreaming,

		FaultPolicies:               faultPolicies,
		FaultPolicySpecs:            faultSpecs,
		HasFaultPolicies:            len(faultPolicies) > 0,
		FaultHasExecutionConditions: faultHasConditions,
	}

	// Fault policies run in the response-body phase, which only executes when the
	// chain requires the response body. Attaching a sequence therefore has to turn that
	// on, or the fault chain would silently never fire for an API whose own policies do not
	// need the body. See ApplyFaultPoliciesBodyRequirement for the full reasoning.
	kernel.ApplyFaultPoliciesBodyRequirement(chain)

	return chain, nil
}

// buildFaultPolicies instantiates the route's fault policies — the policies that run
// only when the request is failing. They are kept out of Policies so they can never
// execute in the normal request/response phases.
//
// Body-mode and streaming flags are deliberately NOT derived from these policies. The
// fault policies run over an error response through the response-header contract only,
// so letting a fault policy's Mode() force request-body buffering would make every
// successful request pay for a handler that may never run.
//
// An entry that fails to instantiate is dropped rather than failing the whole chain:
// a misconfigured fault handler must not take the API's normal traffic down with it.
func (h *ResourceHandler) buildFaultPolicies(
	routeKey string,
	config *policyenginev1.PolicyChain,
	apiMetadata policyenginev1.Metadata,
) ([]policy.Policy, []policy.PolicySpec, bool) {
	if len(config.FaultPolicies) == 0 {
		return nil, nil, false
	}

	policies := make([]policy.Policy, 0, len(config.FaultPolicies))
	specs := make([]policy.PolicySpec, 0, len(config.FaultPolicies))
	hasConditions := false

	for _, policyConfig := range config.FaultPolicies {
		metadata := policy.PolicyMetadata{
			RouteName:  routeKey,
			APIId:      apiMetadata.APIId,
			APIName:    apiMetadata.APIName,
			APIVersion: apiMetadata.Version,
		}
		if val, ok := policyConfig.Parameters["attachedTo"]; ok {
			if attachedTo, ok := val.(string); ok {
				metadata.AttachedTo = policy.Level(attachedTo)
			}
		}

		impl, mergedParams, err := h.registry.GetInstance(policyConfig.Name, policyConfig.Version, metadata, policyConfig.Parameters)
		if err != nil {
			slog.Error("[chain-build] skipping fault-policies policy that failed to instantiate",
				"policy", policyConfig.Name, "version", policyConfig.Version, "route", routeKey, "error", err)
			continue
		}

		// A fault entry MUST implement OnFault. Dropped here rather than warned about,
		// because the alternative is a per-request error on the fault path — the worst place
		// to discover a configuration mistake, since the client is already receiving an
		// error. Dropping one entry leaves the rest of the fault chain working, matching how an
		// entry that fails to instantiate is handled above.
		if _, ok := impl.(policy.FaultPolicy); !ok {
			slog.Error("[chain-build] skipping fault-policies policy that does not implement OnFault",
				"policy", policyConfig.Name, "version", policyConfig.Version, "route", routeKey,
				"hint", "a fault policy must implement the FaultPolicy contract (OnFault in Go, on_fault in Python); "+
					"a response-phase policy cannot be used on the fault path")
			continue
		}

		if policyConfig.ExecutionCondition != nil && *policyConfig.ExecutionCondition != "" {
			hasConditions = true
		}

		policies = append(policies, impl)
		specs = append(specs, policy.PolicySpec{
			Name:               policyConfig.Name,
			Version:            policyConfig.Version,
			Enabled:            policyConfig.Enabled,
			ExecutionCondition: policyConfig.ExecutionCondition,
			Parameters:         policy.PolicyParameters{Raw: mergedParams},
		})
	}

	slog.Debug("[chain-build] fault policies built",
		"route", routeKey, "policy_count", len(policies), "has_conditions", hasConditions)

	return policies, specs, hasConditions
}
