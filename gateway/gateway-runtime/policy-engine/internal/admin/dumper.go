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

package admin

import (
	"strings"
	"time"

	"github.com/wso2/api-platform/common/chainkey"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/kernel"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// DumpConfig dumps the current policy engine configuration.
// routes must be a snapshot obtained from kernel.DumpRoutesAndSensitiveValues so that the
// policy chains in the dump correspond to the same xDS generation as the sensitive values
// used for redaction in the caller.
func DumpConfig(routes map[string]*registry.PolicyChain, k *kernel.Kernel, reg *registry.PolicyRegistry, policyChainVersion string) *ConfigDumpResponse {
	return &ConfigDumpResponse{
		Timestamp:      time.Now(),
		PolicyRegistry: dumpPolicyRegistry(reg),
		PolicyChains:   dumpPolicyChains(routes),
		RouteMetadata:  dumpRouteMetadata(k),
		LazyResources:  dumpLazyResources(),
		XDSSync: XDSSyncInfo{
			PolicyChainVersion: policyChainVersion,
		},
	}
}

// dumpPolicyRegistry creates a dump of the policy registry
func dumpPolicyRegistry(reg *registry.PolicyRegistry) PolicyRegistryDump {
	policies := reg.DumpPolicies()

	policyInfos := make([]PolicyInfo, 0, len(policies))
	for _, def := range policies {
		policyInfos = append(policyInfos, PolicyInfo{
			Name:    def.Name,
			Version: def.Version,
		})
	}

	return PolicyRegistryDump{
		TotalPolicies: len(policyInfos),
		Policies:      policyInfos,
	}
}

// dumpPolicyChains creates a dump of all policy chain configurations from a pre-fetched
// snapshot. The map is keyed by chain key, so that is what each entry reports.
func dumpPolicyChains(chains map[string]*registry.PolicyChain) PolicyChainsDump {
	entries := make([]PolicyChainEntry, 0, len(chains))
	for chainKey, chain := range chains {
		entry := PolicyChainEntry{
			ChainKey:             chainKey,
			RequiresRequestBody:  chain.RequiresRequestBody,
			RequiresResponseBody: chain.RequiresResponseBody,
			TotalPolicies:        len(chain.PolicySpecs),
			Policies:             dumpPolicySpecs(chain.PolicySpecs),
		}
		// A route-key chain has no components to report, and a composed key that will
		// not split is left whole rather than reported in pieces that do not add up to
		// it — the key itself is still there to read.
		if apiID, vhost, operation, ok := chainkey.Split(chainKey); ok {
			entry.APIID, entry.Vhost, entry.Operation = apiID, vhost, operation
		}
		entries = append(entries, entry)
	}

	return PolicyChainsDump{
		TotalPolicyChains: len(entries),
		PolicyChains:      entries,
	}
}

// dumpRouteMetadata creates a dump of all route metadata
func dumpRouteMetadata(k *kernel.Kernel) RouteMetadataDump {
	configs := k.DumpRouteConfigs()

	entries := make([]RouteMetadataEntry, 0, len(configs))
	for routeKey, cfg := range configs {
		entries = append(entries, RouteMetadataEntry{
			RouteKey:                routeKey,
			APIId:                   cfg.Metadata.APIId,
			APIName:                 cfg.Metadata.APIName,
			APIVersion:              cfg.Metadata.APIVersion,
			Context:                 cfg.Metadata.Context,
			OperationPath:           cfg.Metadata.OperationPath,
			Vhost:                   cfg.Metadata.Vhost,
			APIKind:                 cfg.Metadata.APIKind,
			TemplateHandle:          cfg.Metadata.TemplateHandle,
			ProviderName:            cfg.Metadata.ProviderName,
			ProjectID:               cfg.Metadata.ProjectID,
			AgentID:                 cfg.Metadata.AgentID,
			EnvironmentID:           cfg.Metadata.EnvironmentID,
			DefaultUpstreamCluster:  cfg.Metadata.DefaultUpstreamCluster,
			UpstreamBasePath:        cfg.Metadata.UpstreamBasePath,
			UpstreamDefinitionPaths: cfg.Metadata.UpstreamDefinitionPaths,
			UpstreamDefinitionURLs:  cfg.Metadata.UpstreamDefinitionURLs,
			DefaultUpstream:         cfg.Metadata.DefaultUpstream,

			CanonicalChainKey:   cfg.CanonicalChainKey,
			ChainKey:            resolverStaticChainKey(cfg),
			ResolverName:        cfg.ResolverName,
			ChainKeyPrefix:      resolverChainKeyPrefix(cfg),
			MaxRequestBodyBytes: resolverBufferLimit(cfg),
			ResolverStatic:      cfg.Prepared.IsStatic(),
			ResolverBuffersBody: resolverBuffersBody(cfg),
		})
	}

	return RouteMetadataDump{
		TotalRoutes: len(entries),
		Routes:      entries,
	}
}

// resolverChainKeyPrefix returns the apiID/vhost prefix the engine composes this
// route's operation chain keys from, or "" for an identity route, which composes
// nothing. Built with the same shared helper as the keys themselves — passing an empty
// operation yields exactly the prefix — so the dump cannot drift from what is probed.
func resolverChainKeyPrefix(cfg *kernel.RouteConfig) string {
	if cfg == nil || cfg.IsIdentity() {
		return ""
	}
	return chainkey.For(cfg.Metadata.APIId, cfg.Metadata.Vhost, "")
}

// resolverStaticChainKey returns the chain key a statically-resolved route binds, or ""
// for a route that picks its chain per request.
//
// It is read from the resolution the route prepared at ingest — the same value BindStatic
// looks the chain up by — rather than recomposed here, so the dump names the chain that
// actually runs even if a resolver's composition and this file's idea of it ever diverge.
func resolverStaticChainKey(cfg *kernel.RouteConfig) string {
	if cfg == nil || cfg.Prepared == nil || cfg.Prepared.StaticResolution == nil {
		return ""
	}
	return cfg.Prepared.StaticResolution.ChainKey
}

// resolverBuffersBody reports whether this route's resolver reads the request body,
// which is what defers chain selection — and every policy on it — to the request-body
// callback.
func resolverBuffersBody(cfg *kernel.RouteConfig) bool {
	if cfg == nil || cfg.Prepared == nil {
		return false
	}
	return cfg.Prepared.Requirements.BuffersBody()
}

// resolverBufferLimit reports the wire-byte ceiling in force on a body-resolved
// route, resolving the default rather than reporting 0 — an operator reading the dump
// needs the bound that actually applies. Every other route reports nothing, since the
// limit only governs bodies buffered before the chain (and therefore authentication)
// is known.
func resolverBufferLimit(cfg *kernel.RouteConfig) int64 {
	if !resolverBuffersBody(cfg) {
		return 0
	}
	return cfg.EffectiveMaxRequestBodyBytes()
}

// dumpPolicySpecs converts SDK PolicySpecs to admin PolicySpecs
func dumpPolicySpecs(specs []policy.PolicySpec) []PolicySpec {
	result := make([]PolicySpec, 0, len(specs))
	for _, spec := range specs {
		result = append(result, PolicySpec{
			Name:               spec.Name,
			Version:            spec.Version,
			Enabled:            spec.Enabled,
			ExecutionCondition: spec.ExecutionCondition,
			Parameters:         redactParams(spec.Parameters.Raw),
		})
	}
	return result
}

// dumpLazyResources creates a dump of all lazy resources
func dumpLazyResources() LazyResourcesDump {
	// Get the singleton lazy resource store
	lazyResourceStore := policy.GetLazyResourceStoreInstance()

	// Get all resources
	allResources := lazyResourceStore.GetAllResources()

	// Group resources by type
	resourcesByType := make(map[string][]LazyResourceInfo)
	for _, resource := range allResources {
		info := LazyResourceInfo{
			ID:           resource.ID,
			ResourceType: resource.ResourceType,
			Resource:     resource.Resource,
		}
		resourcesByType[resource.ResourceType] = append(resourcesByType[resource.ResourceType], info)
	}

	return LazyResourcesDump{
		TotalResources:  len(allResources),
		ResourcesByType: resourcesByType,
	}
}

// redactedValue replaces the value of a credential-named parameter in the config dump.
const redactedValue = "[REDACTED]"

// sensitiveParamKeys are parameter names whose values the config dump never shows, at any
// depth (S9): key-manager and lookup credentials, inline keys and certificates. This is in
// addition to the value-based redaction of resolved secrets. Over-redacting a dump is harmless;
// missing a credential is not.
var sensitiveParamKeys = map[string]struct{}{"token": {}, "inline": {}}

// sensitiveKeyParts redact any key that contains them (awsSecretAccessKey, llmApiKey,
// client_secret, ...).
var sensitiveKeyParts = []string{"secret", "password", "passwd", "apikey", "privatekey", "accesskey", "sessiontoken", "credential"}

// isSensitiveKey matches a key case-insensitively and ignoring '_' and '-'. A key ending in
// "token" is sensitive only when it holds a string, so settings such as forwardToken (a bool)
// stay visible.
func isSensitiveKey(k string, val interface{}) bool {
	n := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(k))
	if _, ok := sensitiveParamKeys[n]; ok {
		return true
	}
	for _, part := range sensitiveKeyParts {
		if strings.Contains(n, part) {
			return true
		}
	}
	if strings.HasSuffix(n, "token") {
		_, isString := val.(string)
		return isString
	}
	return false
}

// redactParams returns a copy of params with the values of sensitive keys replaced. The input
// is the chain's shared, immutable snapshot, so it is never modified.
func redactParams(params map[string]interface{}) map[string]interface{} {
	if params == nil {
		return nil
	}
	out, _ := redactValue(params).(map[string]interface{})
	return out
}

func redactValue(v interface{}) interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(x))
		for k, val := range x {
			if val != nil && isSensitiveKey(k, val) {
				out[k] = redactedValue
				continue
			}
			out[k] = redactValue(val)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(x))
		for i, val := range x {
			out[i] = redactValue(val)
		}
		return out
	}
	return v
}
