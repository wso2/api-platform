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

package registry

import (
	"fmt"
	"log/slog"
	"sort"
	"sync"

	"github.com/wso2/api-platform/common/version"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// PolicyEntry holds a policy definition and its factory function together
type PolicyEntry struct {
	Definition *policy.PolicyDefinition
	Factory    policy.PolicyFactory
}

// PolicyRegistry provides centralized policy lookup
// THREAD-SAFETY: This registry is initialized during program startup (via init() functions)
// before any concurrent access begins. All Register() calls must complete before the gRPC
// server starts serving requests. After initialization, the map is read-only and safe for
// concurrent access without synchronization.
type PolicyRegistry struct {
	// Policies indexed by "name:vN" composite key (major version only)
	// Example key: "jwtValidation:v1"
	Policies map[string]*PolicyEntry

	// ConfigResolver resolves ${config} CEL expressions in systemParameters
	ConfigResolver *ConfigResolver
}

// Global singleton registry
var globalRegistry *PolicyRegistry
var registryOnce sync.Once

// GetRegistry returns the global policy registry singleton
func GetRegistry() *PolicyRegistry {
	registryOnce.Do(func() {
		globalRegistry = &PolicyRegistry{
			Policies: make(map[string]*PolicyEntry),
		}
	})
	return globalRegistry
}

// mergeParams merges initParams (resolved) with runtime params
// Runtime params override init params when keys conflict
func mergeParams(initParams, params map[string]interface{}) map[string]interface{} {
	merged := make(map[string]interface{}, len(initParams)+len(params))

	// Copy initParams first
	for k, v := range initParams {
		merged[k] = v
	}

	// Override with runtime params
	for k, v := range params {
		merged[k] = v
	}

	return merged
}

// droppedParams remembers which route|policy|param drops were already reported, so a chain
// rebuild (every xDS update) neither logs nor counts them again. It is bounded: when full it is
// cleared, which at worst reports a drop a second time.
var droppedParams = struct {
	sync.Mutex
	seen map[string]struct{}
}{seen: map[string]struct{}{}}

const maxDroppedParamsTracked = 4096

// firstDrop reports whether this route, policy and param drop is new.
func firstDrop(key string) bool {
	droppedParams.Lock()
	defer droppedParams.Unlock()
	if _, ok := droppedParams.seen[key]; ok {
		return false
	}
	if len(droppedParams.seen) >= maxDroppedParamsTracked {
		droppedParams.seen = map[string]struct{}{}
	}
	droppedParams.seen[key] = struct{}{}
	return true
}

// isolateParams keeps only the declared parameter names. Each dropped name is logged and counted
// once per route and policy, without its value.
func isolateParams(def *policy.PolicyDefinition, route string, params map[string]interface{}) map[string]interface{} {
	if len(params) == 0 {
		return params
	}
	declared := make(map[string]struct{}, len(def.ParameterNames))
	for _, n := range def.ParameterNames {
		declared[n] = struct{}{}
	}
	kept := make(map[string]interface{}, len(params))
	for k, v := range params {
		if _, ok := declared[k]; ok {
			kept[k] = v
			continue
		}
		if firstDrop(route + "|" + def.Name + "|" + k) {
			if metrics.PolicyParamsDroppedTotal != nil {
				metrics.PolicyParamsDroppedTotal.WithLabelValues(def.Name, def.Version).Inc()
			}
			slog.Warn("Dropped an API parameter the policy does not declare",
				"policy", def.Name, "version", def.Version, "route", route, "param", k)
		}
	}
	return kept
}

// ParamIsolationCoverage reports whether every registered definition carries its parameter
// name lists, and names the ones that do not.
func (r *PolicyRegistry) ParamIsolationCoverage() (bool, []string) {
	var missing []string
	for key, e := range r.Policies {
		if e.Definition == nil || e.Definition.ParameterNames == nil {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	return len(missing) == 0, missing
}

// GetInstance returns a policy instance for a specific route-policy combination.
// The factory may return a new instance or a cached one — this is up to the policy implementation.
// Returns the policy instance and the merged parameters (initParams + params)
func (r *PolicyRegistry) GetInstance(
	name, version string,
	metadata policy.PolicyMetadata,
	params map[string]interface{},
) (policy.Policy, map[string]interface{}, error) {
	key := compositeKey(name, version)

	entry, ok := r.Policies[key]
	if !ok {
		return nil, nil, fmt.Errorf("policy not found: %s", key)
	}

	// Extract initParams from PolicyDefinition
	initParams := entry.Definition.SystemParameters
	if initParams == nil {
		initParams = make(map[string]interface{})
	}

	// Resolve ${config} references in initParams
	if r.ConfigResolver == nil {
		return nil, nil, fmt.Errorf("policy %s: ConfigResolver is not initialized", key)
	}
	var err error
	initParams, err = r.ConfigResolver.ResolveMap(initParams)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to resolve config for policy %s: %w", key, err)
	}

	// Parameter isolation (D3): an API may set only the parameters the policy declares, so it
	// cannot override an operator-only system parameter. A definition built without the name
	// lists keeps the old merge.
	if entry.Definition.ParameterNames != nil {
		params = isolateParams(entry.Definition, metadata.RouteName, params)
	}

	// Merge resolved initParams with runtime params (params override initParams)
	mergedParams := mergeParams(initParams, params)

	// Call factory to create instance with merged params
	instance, err := entry.Factory(metadata, mergedParams)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create policy instance %s: %w", key, err)
	}

	return instance, mergedParams, nil
}

// PolicyExists checks if a policy with the given name and version is registered
// (both definition and factory must exist)
func (r *PolicyRegistry) PolicyExists(name, version string) error {
	key := compositeKey(name, version)
	if _, ok := r.Policies[key]; !ok {
		return fmt.Errorf("policy not found: %s", key)
	}
	return nil
}

// Register registers a policy definition and factory function.
// The registry key uses the major version extracted from def.Version (e.g., "jwt-auth:v1").
// Only one version per major version can be registered.
// This method is ONLY called during init() before any concurrent access begins. Hence no need for synchronization.
func (r *PolicyRegistry) Register(def *policy.PolicyDefinition, factory policy.PolicyFactory) error {
	majorVer := version.MajorVersion(def.Version)
	key := compositeKey(def.Name, majorVer)

	// Check for duplicates
	if existingEntry, exists := r.Policies[key]; exists {
		return fmt.Errorf("duplicate policies for major version %s: attempting to register (name: %s, version: %s) but already registered (name: %s, version: %s)",
			majorVer,
			def.Name, def.Version,
			existingEntry.Definition.Name, existingEntry.Definition.Version)
	}

	r.Policies[key] = &PolicyEntry{
		Definition: def,
		Factory:    factory,
	}
	return nil
}

// SetConfig sets the configuration for resolving ${config} references in systemParameters
// This should be called during startup after loading the config file
func (r *PolicyRegistry) SetConfig(config map[string]interface{}) error {
	resolver, err := NewConfigResolver(config)
	if err != nil {
		return fmt.Errorf("failed to create config resolver: %w", err)
	}
	r.ConfigResolver = resolver
	return nil
}

// compositeKey creates a composite key from name and version
func compositeKey(name, version string) string {
	return fmt.Sprintf("%s:%s", name, version)
}

// ImplementationVersion returns the full version of the registered implementation a chain
// entry resolves to (a chain names "v1" and gets the one v1.x.y registered), or version itself
// when the policy is not registered. Records that name a policy use it, so they say which code
// made the decision.
func (r *PolicyRegistry) ImplementationVersion(name, ver string) string {
	if r == nil {
		return ver
	}
	if e, ok := r.Policies[compositeKey(name, version.MajorVersion(ver))]; ok && e.Definition != nil && e.Definition.Version != "" {
		return e.Definition.Version
	}
	return ver
}

// DumpPolicies returns all registered policy definitions for debugging
// Returns a copy of the definitions map
func (r *PolicyRegistry) DumpPolicies() map[string]*policy.PolicyDefinition {
	dump := make(map[string]*policy.PolicyDefinition, len(r.Policies))
	for key, entry := range r.Policies {
		dump[key] = entry.Definition
	}
	return dump
}
