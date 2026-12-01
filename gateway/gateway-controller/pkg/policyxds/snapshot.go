/*
 * Copyright (c) 2025, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package policyxds

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	// PolicyChainTypeURL is the custom type URL for policy chain configurations
	PolicyChainTypeURL = "api-platform.wso2.org/v1.PolicyChainConfig"

	// RouteConfigTypeURL is the custom type URL for route config (metadata + resolver)
	RouteConfigTypeURL = "api-platform.wso2.org/v1.RouteConfig"

	// EventChannelConfigTypeURL is the custom type URL for event gateway channel configurations
	EventChannelConfigTypeURL = "api-platform.wso2.org/v1.EventChannelConfig"

	// WebhookSecretStateTypeURL is the custom type URL for webhook-secret (HMAC)
	// state snapshots. Must match event-gateway/gateway-controller's
	// pkg/webhooksecretxds.WebhookSecretStateTypeURL — core only routes xDS
	// watches for this type here; it never produces the resource itself.
	WebhookSecretStateTypeURL = "api-platform.wso2.org/v1.WebhookSecretState"
)

// SnapshotManager manages xDS snapshots for policy and route configurations.
// It holds LinearCaches for PolicyChainConfig, RouteConfig, and EventChannelConfig.
type SnapshotManager struct {
	policyCache       *cache.LinearCache
	routeCache        *cache.LinearCache
	eventChannelCache *cache.LinearCache
	configStore       *storage.ConfigStore
	runtimeStore      *storage.RuntimeConfigStore
	logger            *slog.Logger
	nodeID            string
	mu                sync.RWMutex
	translator        *Translator

	// gatewayConfigs are gateway-owned runtime configs (the JWKS route) that
	// belong in every snapshot whatever is deployed. They are not in the
	// runtime store, which holds deployed resources only.
	gatewayConfigs []*models.RuntimeDeployConfig
}

// NewSnapshotManager creates a new policy snapshot manager with LinearCaches for custom type URLs.
func NewSnapshotManager(logger *slog.Logger) *SnapshotManager {
	policyCache := cache.NewLinearCache(
		PolicyChainTypeURL,
		cache.WithLogger(slogAdapter{logger}),
	)
	routeCache := cache.NewLinearCache(
		RouteConfigTypeURL,
		cache.WithLogger(slogAdapter{logger}),
	)
	eventChannelCache := cache.NewLinearCache(
		EventChannelConfigTypeURL,
		cache.WithLogger(slogAdapter{logger}),
	)

	return &SnapshotManager{
		policyCache:       policyCache,
		routeCache:        routeCache,
		eventChannelCache: eventChannelCache,
		logger:            logger,
		nodeID:            "policy-node",
		translator:        NewTranslator(logger),
	}
}

// SetRuntimeStore sets the RuntimeConfigStore for the new API path.
func (sm *SnapshotManager) SetRuntimeStore(store *storage.RuntimeConfigStore) {
	sm.runtimeStore = store
}

// SetGatewayRuntimeConfigs sets the gateway-owned runtime configs included in
// every snapshot alongside the deployed ones. Set once at startup, before the
// first UpdateSnapshot.
func (sm *SnapshotManager) SetGatewayRuntimeConfigs(rdcs ...*models.RuntimeDeployConfig) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.gatewayConfigs = rdcs
}

// SetConfigStore sets the ConfigStore for translating WebSubApi configs to EventChannelConfig resources.
func (sm *SnapshotManager) SetConfigStore(store *storage.ConfigStore) {
	sm.configStore = store
}

// GetTranslator returns the underlying policy Translator, so an
// event-gateway-controller binary can register its EventChannelTranslator hook.
func (sm *SnapshotManager) GetTranslator() *Translator {
	return sm.translator
}

// GetRouteCache returns the route config cache.
func (sm *SnapshotManager) GetRouteCache() cache.Cache {
	return sm.routeCache
}

// GetEventChannelCache returns the event channel config cache.
func (sm *SnapshotManager) GetEventChannelCache() cache.Cache {
	return sm.eventChannelCache
}

// GetPolicyCache returns the policy chain cache (backward compatible).
func (sm *SnapshotManager) GetPolicyCache() cache.Cache {
	return sm.policyCache
}

// UpdateSnapshot generates new xDS snapshots from all RuntimeDeployConfigs.
func (sm *SnapshotManager) UpdateSnapshot(ctx context.Context) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if sm.runtimeStore == nil {
		sm.logger.Warn("RuntimeConfigStore not set, skipping snapshot update")
		return nil
	}

	deployed := sm.runtimeStore.GetAll()
	rdcs := make([]*models.RuntimeDeployConfig, 0, len(deployed)+len(sm.gatewayConfigs))
	rdcs = append(append(rdcs, deployed...), sm.gatewayConfigs...)

	sm.logger.Info("Updating policy snapshot",
		slog.Int("rdc_count", len(rdcs)),
		slog.String("node_id", sm.nodeID))

	// Translate RuntimeDeployConfigs to xDS resources (both types). The gateway's own
	// health routes go last, so they win over any colliding route key.
	resourcesMap, err := sm.translator.TranslateRuntimeConfigs(append(rdcs, gatewayHealthRuntimeConfig()))
	if err != nil {
		sm.logger.Error("Failed to translate runtime configs", slog.Any("error", err))
		return fmt.Errorf("failed to translate runtime configs: %w", err)
	}

	// Update policy chain cache
	policyResources, _ := resourcesMap[PolicyChainTypeURL]
	policyById := make(map[string]types.Resource)
	for key, res := range policyResources {
		policyById[key] = res
	}
	sm.policyCache.SetResources(policyById)

	// Update route config cache
	routeResources, _ := resourcesMap[RouteConfigTypeURL]
	routeById := make(map[string]types.Resource)
	for key, res := range routeResources {
		routeById[key] = res
	}
	sm.routeCache.SetResources(routeById)

	// Update event channel config cache from WebSubApi configs
	if sm.configStore != nil && sm.translator.eventChannelHooks != nil {
		eventChannelResources := sm.translator.eventChannelHooks.TranslateWebSubApisToEventChannelConfigs(sm.configStore.GetAllByKind("WebSubApi"))

		// Also translate WebBrokerApi configs
		webBrokerResources := sm.translator.eventChannelHooks.TranslateWebBrokerApisToEventChannelConfigs(sm.configStore.GetAllByKind("WebBrokerApi"))

		// Merge both resource maps
		for uuid, resource := range webBrokerResources {
			eventChannelResources[uuid] = resource
		}

		// The go-control-plane LinearCache does not notify SotW wildcard watches
		// when resources are only deleted (non-full-state custom type URL).
		// Work around this by pushing a deletion marker via UpdateResource before
		// calling SetResources so the change is seen as an update, not just a removal.
		currentResources := sm.eventChannelCache.GetResources()
		for uuid := range currentResources {
			if _, exists := eventChannelResources[uuid]; !exists {
				marker, err := buildDeletionMarkerResource(uuid)
				if err != nil {
					sm.logger.Error("Failed to build deletion marker", slog.String("uuid", uuid), slog.Any("error", err))
					continue
				}
				if err := sm.eventChannelCache.UpdateResource(uuid, marker); err != nil {
					sm.logger.Error("Failed to send deletion marker", slog.String("uuid", uuid), slog.Any("error", err))
				} else {
					sm.logger.Info("Sent deletion marker for event channel resource", slog.String("uuid", uuid))
				}
			}
		}

		sm.eventChannelCache.SetResources(eventChannelResources)
		sm.logger.Info("Event channel config cache updated",
			slog.Int("event_channel_resources", len(eventChannelResources)))
	}

	version := sm.runtimeStore.IncrementResourceVersion()
	sm.logger.Info("Policy snapshot updated successfully",
		slog.Int64("version", version),
		slog.Int("policy_resources", len(policyById)),
		slog.Int("route_resources", len(routeById)))

	return nil
}

// Translator converts RuntimeDeployConfig to xDS resources.
type Translator struct {
	logger *slog.Logger

	// eventChannelHooks is an optional hook, set by an event-gateway-controller
	// binary, that translates WebSubApi/WebBrokerApi configs into event-channel
	// xDS resources. Nil (and skipped) when event-gateway support is not
	// compiled in.
	eventChannelHooks EventChannelTranslator
}

// EventChannelTranslator is the extension point through which an external
// event-gateway-controller binary supplies WebSub/WebBroker event-channel xDS
// translation. Core never implements this interface itself.
type EventChannelTranslator interface {
	TranslateWebSubApisToEventChannelConfigs(configs []*models.StoredConfig) map[string]types.Resource
	TranslateWebBrokerApisToEventChannelConfigs(configs []*models.StoredConfig) map[string]types.Resource
}

// SetEventChannelHooks registers the event-gateway event-channel translation hook.
func (t *Translator) SetEventChannelHooks(h EventChannelTranslator) {
	t.eventChannelHooks = h
}

// NewTranslator creates a new policy translator.
func NewTranslator(logger *slog.Logger) *Translator {
	return &Translator{
		logger: logger,
	}
}

// TranslateRuntimeConfigs translates RuntimeDeployConfigs to xDS resources.
// Returns two maps: PolicyChainTypeURL → keyed resources, RouteConfigTypeURL → keyed resources.
func (t *Translator) TranslateRuntimeConfigs(rdcs []*models.RuntimeDeployConfig) (map[string]map[string]types.Resource, error) {
	policyResources := make(map[string]types.Resource)
	routeResources := make(map[string]types.Resource)

	for _, rdc := range rdcs {
		// Build policy chain resources (one per chain, including empty chains)
		for routeKey, chain := range rdc.PolicyChains {
			// Skip-and-log rather than dereference. models.ValidateResolution rejects a nil
			// chain at deploy time, but this translator also runs over configs read back
			// from the store — including ones written before that check existed — and a
			// panic here takes down snapshot generation for every API, not just this one.
			if chain == nil {
				t.logger.Error("Skipping nil policy chain",
					slog.String("route_key", routeKey),
					slog.String("kind", rdc.Metadata.Kind),
					slog.String("name", rdc.Metadata.DisplayName))
				continue
			}
			resource, err := t.createPolicyChainResource(routeKey, chain, rdc.Metadata, rdc.SensitiveValues)
			if err != nil {
				t.logger.Error("Failed to create policy chain resource",
					slog.String("route_key", routeKey),
					slog.Any("error", err))
				continue
			}
			policyResources[routeKey] = resource
		}

		// Per-attempt chains, one per cluster that has upstream work.
		//
		// Published through the same PolicyChain resource type as the route-keyed chains, so
		// the engine's existing receive and chain-building path serves both. Only the key
		// differs — UpstreamChainKey namespaces them so a cluster name can never be mistaken
		// for a route key.
		for cluster, chain := range rdc.UpstreamPolicyChains {
			if chain == nil {
				t.logger.Error("Skipping nil upstream policy chain",
					slog.String("cluster", cluster),
					slog.String("kind", rdc.Metadata.Kind),
					slog.String("name", rdc.Metadata.DisplayName))
				continue
			}
			key := UpstreamChainKey(cluster)
			resource, err := t.createPolicyChainResource(key, chain, rdc.Metadata, rdc.SensitiveValues)
			if err != nil {
				t.logger.Error("Failed to create upstream policy chain resource",
					slog.String("cluster", cluster),
					slog.Any("error", err))
				continue
			}
			policyResources[key] = resource
		}

		// Build route config resources (one per route)
		for routeKey, route := range rdc.Routes {
			// Same reasoning as the nil chain above: route.Upstream is dereferenced on the
			// next line, before createRouteConfigResource is even reached.
			if route == nil {
				t.logger.Error("Skipping nil route",
					slog.String("route_key", routeKey),
					slog.String("kind", rdc.Metadata.Kind),
					slog.String("name", rdc.Metadata.DisplayName))
				continue
			}

			// Find upstream base path from the route's cluster
			upstreamBasePath := "/"
			if uc, ok := rdc.UpstreamClusters[route.Upstream.ClusterKey]; ok {
				upstreamBasePath = uc.BasePath
			}

			// Build upstream definition paths, keyed by definition name so the
			// policy engine can resolve them from a policy's targetUpstream value.
			upstreamDefPaths := make(map[string]string)
			for _, uc := range rdc.UpstreamClusters {
				if uc.Name != "" {
					upstreamDefPaths[uc.Name] = uc.BasePath
				}
			}

			resource, err := t.createRouteConfigResource(routeKey, rdc, upstreamBasePath, upstreamDefPaths)
			if err != nil {
				t.logger.Error("Failed to create route config resource",
					slog.String("route_key", routeKey),
					slog.Any("error", err))
				continue
			}
			routeResources[routeKey] = resource
		}
	}

	result := map[string]map[string]types.Resource{
		PolicyChainTypeURL: policyResources,
		RouteConfigTypeURL: routeResources,
	}

	t.logger.Info("Translated runtime configs to xDS resources",
		slog.Int("total_rdcs", len(rdcs)),
		slog.Int("policy_resources", len(policyResources)),
		slog.Int("route_resources", len(routeResources)))

	return result, nil
}

// gatewayHealthRuntimeConfig describes the gateway's own health routes to the policy
// engine as routes with an empty policy chain and no upstream. A current policy engine
// answers these routes itself, before it looks up any route configuration, so it never
// uses these entries. A policy engine that predates that handling would otherwise find
// no configuration for the routes and reject every health probe; with these entries it
// runs no policy and lets Envoy serve the route's own response, which keeps such
// runtimes healthy while they wait to be upgraded.
func gatewayHealthRuntimeConfig() *models.RuntimeDeployConfig {
	rdc := &models.RuntimeDeployConfig{
		Metadata: models.Metadata{
			Kind:        "GatewayHealth",
			DisplayName: "gateway-health",
		},
		PolicyChainResolver: models.RouteKeyResolverName,
		Routes:              make(map[string]*models.Route, 2),
		PolicyChains:        make(map[string]*models.PolicyChain, 2),
	}
	for routeKey, path := range map[string]string{
		constants.GatewayReadyRouteName:   constants.GatewayReadyPath,
		constants.GatewayHealthyRouteName: constants.GatewayHealthyPath,
	} {
		rdc.Routes[routeKey] = &models.Route{
			Method:        "GET",
			Path:          path,
			OperationPath: path,
			PathMatchType: "Exact",
		}
		rdc.PolicyChains[routeKey] = &models.PolicyChain{}
	}
	return rdc
}

// createPolicyChainResource creates a PolicyChainConfig xDS resource.
func (t *Translator) createPolicyChainResource(routeKey string, chain *models.PolicyChain, metadata models.Metadata, sensitiveValues []string) (types.Resource, error) {
	// Build the policy chain data
	policies := encodePolicyList(chain.Policies)
	// The fault policies travels in its own field, so the engine can keep it out of
	// the normal phases. Omitted entirely when empty to keep snapshots unchanged for
	// APIs that configure none.
	faultPolicies := encodePolicyList(chain.FaultPolicies)

	routeEntry := map[string]interface{}{
		"route_key": routeKey,
		"policies":  policies,
	}
	if len(faultPolicies) > 0 {
		routeEntry["faultPolicies"] = faultPolicies
	}

	data := map[string]interface{}{
		"configuration": map[string]interface{}{
			"routes": []map[string]interface{}{
				routeEntry,
			},
			"metadata": map[string]interface{}{
				"api_name": metadata.DisplayName,
				"version":  metadata.Version,
				"context":  "",
			},
		},
	}

	if len(sensitiveValues) > 0 {
		svSlice := make([]interface{}, len(sensitiveValues))
		for i, v := range sensitiveValues {
			svSlice[i] = v
		}
		data["transport_metadata"] = map[string]interface{}{
			"sensitive_values": svSlice,
		}
	}

	return toAnyResource(data, PolicyChainTypeURL)
}

// createRouteConfigResource creates a RouteConfig xDS resource.
func (t *Translator) createRouteConfigResource(
	routeKey string,
	rdc *models.RuntimeDeployConfig,
	upstreamBasePath string,
	upstreamDefPaths map[string]string,
) (types.Resource, error) {
	route := rdc.Routes[routeKey]

	metadataMap := map[string]interface{}{
		"uuid":         rdc.Metadata.UUID,
		"kind":         rdc.Metadata.Kind,
		"handle":       rdc.Metadata.Handle,
		"version":      rdc.Metadata.Version,
		"display_name": rdc.Metadata.DisplayName,
		"project_id":   rdc.Metadata.ProjectID,
		"api_context":  rdc.Context,
		"vhost":        route.Vhost,
		"path":         route.OperationPath,
	}
	if rdc.Metadata.LLM != nil {
		metadataMap["template_handle"] = rdc.Metadata.LLM.TemplateHandle
		metadataMap["provider_name"] = rdc.Metadata.LLM.ProviderName
	}

	data := map[string]interface{}{
		"route_key": routeKey,
		"metadata":  metadataMap,
		// The effective resolver: the route's own override, or the RDC-level
		// compatibility default. Every transformer shipping today leaves the route
		// field empty, so this is byte-identical to what it emitted before per-route
		// resolvers existed.
		"resolver_name":             rdc.EffectiveResolverName(route),
		"upstream_base_path":        upstreamBasePath,
		"upstream_definition_paths": upstreamDefPaths,
	}

	// Emitted explicitly on every *directly-resolved* route, including one where it
	// equals the route key. The policy engine reads this field and never reconstructs
	// the key, which is what keeps a later move of operation chains into their own key
	// namespace a controller-only change.
	//
	// Omitted on a route naming a protocol resolver: that route derives its key from its
	// own resolver_config, so a canonical key beside it would be a second copy of the
	// same fact, and two copies can disagree with nothing to say which wins.
	// ValidateResolution rejects such a route for carrying one, so emitting the route-key
	// fallback here would put on the wire exactly what the model refuses to accept.
	if models.IsDirectlyResolved(rdc.EffectiveResolverName(route)) {
		data["canonical_chain_key"] = rdc.EffectiveCanonicalChainKey(routeKey, route)
	}

	// Omitted when empty, deliberately. A field serialising as {} or 0 changes the
	// resource's content, which re-versions it and pushes a RouteConfig update to every
	// connected runtime for no behavioural reason. Only routes that actually need
	// request-time resolution carry these.
	if len(route.ResolverConfig) > 0 {
		var decoded interface{}
		if err := json.Unmarshal(route.ResolverConfig, &decoded); err != nil {
			return nil, fmt.Errorf("route %q: resolver_config is not valid JSON: %w", routeKey, err)
		}
		data["resolver_config"] = decoded
	}
	if route.MaxRequestBodyBytes > 0 {
		data["max_request_body_bytes"] = float64(route.MaxRequestBodyBytes)
	}

	// Add default upstream cluster info
	if route.Upstream.UseClusterHeader && route.Upstream.DefaultCluster != "" {
		data["default_upstream_cluster"] = route.Upstream.DefaultCluster
	}

	// This route's own compiled-in upstream (whichever slot it belongs to) — a single,
	// always-present field for the policy engine, regardless of main/sandbox.
	if route.Upstream.Default != nil {
		data["default_upstream"] = route.Upstream.Default.ToMap()
	}

	return toAnyResource(data, RouteConfigTypeURL)
}

// toAnyResource converts a map to an anypb.Any resource with the given type URL.
// buildDeletionMarkerResource creates a minimal EventChannelConfig resource
// with the "deleted" flag set. This is used to work around the go-control-plane
// LinearCache limitation where deletions of non-full-state SotW types don't
// trigger watch notifications.
func buildDeletionMarkerResource(uuid string) (types.Resource, error) {
	data := map[string]interface{}{
		"uuid":    uuid,
		"deleted": true,
	}
	return toAnyResource(data, EventChannelConfigTypeURL)
}

func toAnyResource(data map[string]interface{}, typeURL string) (types.Resource, error) {
	dataJSON, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal to JSON: %w", err)
	}

	var dataMap map[string]interface{}
	if err := json.Unmarshal(dataJSON, &dataMap); err != nil {
		return nil, fmt.Errorf("failed to unmarshal JSON: %w", err)
	}

	dataStruct, err := structpb.NewStruct(dataMap)
	if err != nil {
		return nil, fmt.Errorf("failed to create struct: %w", err)
	}

	anyMsg, err := anypb.New(dataStruct)
	if err != nil {
		return nil, fmt.Errorf("failed to create Any message: %w", err)
	}

	anyMsg.TypeUrl = typeURL
	return anyMsg, nil
}

// ToAnyResource exposes toAnyResource for use by EventChannelTranslator
// implementations living outside this module.
func ToAnyResource(data map[string]interface{}, typeURL string) (types.Resource, error) {
	return toAnyResource(data, typeURL)
}

// slogAdapter adapts slog.Logger to the go-control-plane Logger interface
type slogAdapter struct {
	logger *slog.Logger
}

func (a slogAdapter) Debugf(format string, args ...interface{}) {
	a.logger.Debug(fmt.Sprintf(format, args...))
}

func (a slogAdapter) Infof(format string, args ...interface{}) {
	a.logger.Info(fmt.Sprintf(format, args...))
}

func (a slogAdapter) Warnf(format string, args ...interface{}) {
	a.logger.Warn(fmt.Sprintf(format, args...))
}

func (a slogAdapter) Errorf(format string, args ...interface{}) {
	a.logger.Error(fmt.Sprintf(format, args...))
}

// encodePolicyList converts a policy list into the wire form the policy engine
// unmarshals. Shared by the normal chain and the fault policies so the two can never
// drift in how a policy is represented.
func encodePolicyList(policies []models.Policy) []map[string]interface{} {
	if len(policies) == 0 {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(policies))
	for _, p := range policies {
		pol := map[string]interface{}{
			"name":       p.Name,
			"version":    p.Version,
			"enabled":    true,
			"parameters": p.Params,
		}
		if p.ExecutionCondition != nil {
			pol["executionCondition"] = *p.ExecutionCondition
		}
		out = append(out, pol)
	}
	return out
}

// UpstreamChainPrefix namespaces a per-attempt chain's key so a cluster name can never be
// mistaken for a route key.
//
// CROSS-MODULE CONTRACT: the policy engine builds the same key to look a chain up, and the two
// are separate Go modules that cannot share a constant. A mismatch is silent — the engine finds
// no chain, the attempt runs unmodified, and the request still succeeds against whatever the
// previous attempt left in place. Pinned by a test on each side.
const UpstreamChainPrefix = "upstream:"

// UpstreamChainKey is the policy-chain key for the per-attempt chain of one cluster.
func UpstreamChainKey(cluster string) string {
	return UpstreamChainPrefix + cluster
}
