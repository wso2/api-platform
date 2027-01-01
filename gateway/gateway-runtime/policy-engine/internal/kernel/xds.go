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

package kernel

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	policyenginev1 "github.com/wso2/api-platform/sdk/core/policyengine"
)

// ConfigLoader loads policy chain configurations
// T077: Implement file-based configuration loader as fallback
type ConfigLoader struct {
	kernel   *Kernel
	registry *registry.PolicyRegistry
}

// NewConfigLoader creates a new configuration loader
func NewConfigLoader(kernel *Kernel, reg *registry.PolicyRegistry) *ConfigLoader {
	return &ConfigLoader{
		kernel:   kernel,
		registry: reg,
	}
}

// LoadFromFile loads policy chain configurations from a YAML file
// T077: File-based configuration loader implementation
func (cl *ConfigLoader) LoadFromFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("failed to read config file %s: %w", path, err)
	}

	var configs []policyenginev1.PolicyChain
	if err := yaml.Unmarshal(data, &configs); err != nil {
		return fmt.Errorf("failed to parse config file %s: %w", path, err)
	}

	// T075: Implement configuration validation before applying
	for _, config := range configs {
		if err := cl.validateConfig(&config); err != nil {
			return fmt.Errorf("invalid configuration for route %s: %w", config.RouteKey, err)
		}
	}

	// T076: Implement atomic PolicyChain replacement in Routes map
	// Build all chains first, then replace atomically
	chains := make(map[string]*registry.PolicyChain)
	for _, config := range configs {
		// File-based config doesn't have API metadata, pass empty values
		chain, err := cl.buildPolicyChain(config.RouteKey, &config, policyenginev1.Metadata{})
		if err != nil {
			return fmt.Errorf("failed to build policy chain for route %s: %w", config.RouteKey, err)
		}
		chains[config.RouteKey] = chain
	}

	// Replace routes atomically
	cl.kernel.mu.Lock()
	defer cl.kernel.mu.Unlock()

	ctx := context.Background()
	for routeKey, chain := range chains {
		cl.kernel.PolicyChains[routeKey] = chain
		slog.InfoContext(ctx, "Loaded policy chain for route",
			"route", routeKey,
			"policies", len(chain.Policies))
	}

	return nil
}

// validateConfig validates a policy chain configuration
// T075: Configuration validation implementation
func (cl *ConfigLoader) validateConfig(config *policyenginev1.PolicyChain) error {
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
		if err := cl.registry.PolicyExists(policyConfig.Name, policyConfig.Version); err != nil {
			return fmt.Errorf("policy[%d]: %w", i, err)
		}
	}

	return nil
}

// buildPolicyChain builds a PolicyChain from configuration
func (cl *ConfigLoader) buildPolicyChain(routeKey string, config *policyenginev1.PolicyChain, apiMetadata policyenginev1.Metadata) (*registry.PolicyChain, error) {
	var policyList []policy.Policy
	var policySpecs []policy.PolicySpec

	requiresRequestBody := false
	requiresResponseBody := false
	hasExecutionConditions := false
	requiresRequestHeader := false
	requiresResponseHeader := false
	supportsRequestStreaming := true
	supportsResponseStreaming := true
	hasRequestBodyPolicy := false
	hasResponseBodyPolicy := false

	slog.Debug("[chain-build] building policy chain (file mode)",
		"route", routeKey,
		"policy_count", len(config.Policies),
	)

	for _, policyConfig := range config.Policies {
		metadata := policy.PolicyMetadata{
			RouteName:  routeKey,
			APIId:      apiMetadata.APIId,
			APIName:    apiMetadata.APIName,
			APIVersion: apiMetadata.Version,
		}

		impl, mergedParams, err := cl.registry.GetInstance(policyConfig.Name, policyConfig.Version, metadata, policyConfig.Parameters)
		if err != nil {
			return nil, fmt.Errorf("failed to create policy instance %s:%s for route %s: %w",
				policyConfig.Name, policyConfig.Version, routeKey, err)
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
				slog.Warn("[chain-build] policy declares non-SKIP RequestBodyMode but does not implement RequestPolicy (may be cross-phase body access)",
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

	chain := &registry.PolicyChain{
		Policies:                  policyList,
		PolicySpecs:               policySpecs,
		RequiresRequestBody:       requiresRequestBody,
		RequiresResponseBody:      requiresResponseBody,
		HasExecutionConditions:    hasExecutionConditions,
		RequiresRequestHeader:     requiresRequestHeader,
		RequiresResponseHeader:    requiresResponseHeader,
		SupportsRequestStreaming:  supportsRequestStreaming,
		SupportsResponseStreaming: supportsResponseStreaming,
	}

	ApplyResponseHeaderSkipCapability(chain)

	return chain, nil
}

// PolicyDiscoveryService would implement full xDS protocol
// T071-T074, T076: xDS service (stub for future implementation)
// For MVP, we use file-based configuration via ConfigLoader above
type PolicyDiscoveryService struct {
	// Future: implement xDS streaming service
	// This would handle StreamPolicyMappings with versioning
	// For now, rely on ConfigLoader for static configuration
}
