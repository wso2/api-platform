/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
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

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// ratelimitDefs is a small set of loaded policy definitions used across the LLM tests.
func ratelimitDefs() map[string]models.PolicyDefinition {
	return map[string]models.PolicyDefinition{
		"basic-ratelimit|v1.0.0":       {Name: "basic-ratelimit", Version: "v1.0.0"},
		"basic-ratelimit|v2.0.0":       {Name: "basic-ratelimit", Version: "v2.0.0"},
		"token-based-ratelimit|v1.0.0": {Name: "token-based-ratelimit", Version: "v1.0.0"},
	}
}

func TestPolicyValidator_ValidateLLMProviderPolicies_Valid(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)

	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			GlobalPolicies: &[]api.Policy{
				{Name: "basic-ratelimit", Version: "v1"},
			},
			OperationPolicies: &[]api.OperationPolicy{
				{Name: "token-based-ratelimit", Version: "v1"},
			},
		},
	}

	errors := validator.ValidateLLMProviderPolicies(cfg)
	assert.Empty(t, errors, "expected no errors for valid LLM provider policies")
}

func TestPolicyValidator_ValidateLLMProviderPolicies_NonExistentName(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)

	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			GlobalPolicies: &[]api.Policy{
				{Name: "this-policy-does-not-exist", Version: "v1"},
			},
		},
	}

	errors := validator.ValidateLLMProviderPolicies(cfg)
	assert.Len(t, errors, 1, "expected one error for a non-existent policy name")
	assert.Contains(t, errors[0].Field, "spec.globalPolicies[0]")
	assert.Contains(t, errors[0].Message, "not found")
}

func TestPolicyValidator_ValidateLLMProviderPolicies_NonExistentMajorVersion(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)

	// The reproduction from issue #2466: a policy that exists but at a non-existent major version.
	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			GlobalPolicies: &[]api.Policy{
				{Name: "basic-ratelimit", Version: "v999"},
			},
		},
	}

	errors := validator.ValidateLLMProviderPolicies(cfg)
	assert.Len(t, errors, 1, "expected one error for a non-existent major version")
	assert.Contains(t, errors[0].Field, "spec.globalPolicies[0].version")
	assert.Contains(t, errors[0].Message, "major version 'v999' not found")
}

func TestPolicyValidator_ValidateLLMProviderPolicies_EmptyVersionResolvesToLatest(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)

	// An empty version is a valid input: it resolves to the latest available version.
	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			GlobalPolicies: &[]api.Policy{
				{Name: "basic-ratelimit", Version: ""},
			},
		},
	}

	errors := validator.ValidateLLMProviderPolicies(cfg)
	assert.Empty(t, errors, "expected empty version to resolve to latest without errors")
}

func TestPolicyValidator_ValidateLLMProviderPolicies_LegacyAndOperationErrors(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)

	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			OperationPolicies: &[]api.OperationPolicy{
				{Name: "missing-op-policy", Version: "v1"},
			},
			// Deprecated policies list is still honoured and must be validated.
			Policies: &[]api.LLMPolicy{
				{Name: "missing-legacy-policy", Version: "v1"},
			},
		},
	}

	errors := validator.ValidateLLMProviderPolicies(cfg)
	assert.Len(t, errors, 2, "expected errors for both operation and legacy policies")
	fields := []string{errors[0].Field, errors[1].Field}
	assert.Contains(t, fields, "spec.operationPolicies[0].version")
	assert.Contains(t, fields, "spec.policies[0].version")
}

func TestPolicyValidator_ValidateLLMProxyPolicies_Valid(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)

	cfg := &api.LLMProxyConfiguration{
		Spec: api.LLMProxyConfigData{
			GlobalPolicies: &[]api.Policy{
				{Name: "basic-ratelimit", Version: "v2"},
			},
		},
	}

	errors := validator.ValidateLLMProxyPolicies(cfg)
	assert.Empty(t, errors, "expected no errors for a valid LLM proxy policy")
}

func TestPolicyValidator_ValidateLLMProxyPolicies_NonExistentMajorVersion(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)

	cfg := &api.LLMProxyConfiguration{
		Spec: api.LLMProxyConfigData{
			GlobalPolicies: &[]api.Policy{
				{Name: "basic-ratelimit", Version: "v999"},
			},
		},
	}

	errors := validator.ValidateLLMProxyPolicies(cfg)
	assert.Len(t, errors, 1, "expected one error for a non-existent major version")
	assert.Contains(t, errors[0].Message, "major version 'v999' not found")
}

func TestPolicyValidator_MtlsAuthRefusedOutsideRestAPI(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)

	llm := &api.LLMProxyConfiguration{Spec: api.LLMProxyConfigData{
		GlobalPolicies: &[]api.Policy{{Name: MtlsAuthPolicyName, Version: "v0"}},
	}}
	errs := validator.ValidateLLMProxyPolicies(llm)
	require.Len(t, errs, 1)
	assert.Equal(t, "spec.globalPolicies[0]", errs[0].Field)
	assert.Equal(t, "mtls-auth is supported on RestApi only", errs[0].Message)

	mcp := &api.MCPProxyConfiguration{Spec: api.MCPProxyConfigData{
		Policies: &[]api.Policy{{Name: MtlsAuthPolicyName, Version: "v0"}},
	}}
	errs = validator.ValidateMCPProxyPolicies(mcp)
	require.Len(t, errs, 1)
	assert.Equal(t, "spec.policies[0]", errs[0].Field)
	assert.Equal(t, "mtls-auth is supported on RestApi only", errs[0].Message)

	graphql := &api.GraphQLAPI{Spec: api.GraphQLAPIConfigData{
		Policies: &[]api.Policy{{Name: "basic-ratelimit", Version: "v1"}, {Name: MtlsAuthPolicyName, Version: "v0"}},
	}}
	errs = validator.ValidateGraphQLAPIPolicies(graphql)
	require.Len(t, errs, 1)
	assert.Equal(t, "spec.policies[1]", errs[0].Field)
	assert.Equal(t, "mtls-auth is supported on RestApi only", errs[0].Message)
}

// mtls-auth in a fault policy list is refused on every kind: on a non-REST kind
// for the same reason as anywhere else on it, and on a RestApi because a fault
// policy runs after the request was let through and could never deny it.
func TestPolicyValidator_MtlsAuthRefusedAsFaultPolicy(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)
	mtls := []api.Policy{{Name: MtlsAuthPolicyName, Version: "v0"}}

	llm := &api.LLMProxyConfiguration{Spec: api.LLMProxyConfigData{
		GlobalFaultPolicies: &mtls,
	}}
	errs := validator.ValidateLLMProxyPolicies(llm)
	require.Len(t, errs, 1)
	assert.Equal(t, "spec.globalFaultPolicies[0]", errs[0].Field)
	assert.Equal(t, "mtls-auth is supported on RestApi only", errs[0].Message)

	mcp := &api.MCPProxyConfiguration{Spec: api.MCPProxyConfigData{FaultPolicies: &mtls}}
	errs = validator.ValidateMCPProxyPolicies(mcp)
	require.Len(t, errs, 1)
	assert.Equal(t, "spec.faultPolicies[0]", errs[0].Field)
	assert.Equal(t, "mtls-auth is supported on RestApi only", errs[0].Message)

	rest := &api.RestAPI{Kind: api.RestAPIKindRestApi, Spec: api.APIConfigData{
		FaultPolicies: &mtls,
		Operations: []api.Operation{{
			Method:        api.Ptr(api.OperationMethod("GET")),
			Path:          api.Ptr("/hello"),
			FaultPolicies: &mtls,
		}},
	}}
	errs = validator.ValidateRestAPIPolicies(rest)
	require.Len(t, errs, 2)
	assert.Equal(t, "spec.faultPolicies[0]", errs[0].Field)
	assert.Equal(t, "spec.operations[0].faultPolicies[0]", errs[1].Field)
	for _, e := range errs {
		assert.Equal(t, "mtls-auth cannot be a fault policy", e.Message)
	}
}

// paramDefs returns definitions whose "token-based-ratelimit" policy declares a parameter
// schema, so per-path params on operation-level and deprecated policies can be exercised.
// additionalProperties:false mirrors the shipped policy definitions.
func paramDefs() map[string]models.PolicyDefinition {
	schema := map[string]interface{}{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []interface{}{"limit"},
		"properties": map[string]interface{}{
			"limit":    map[string]interface{}{"type": "integer", "minimum": float64(1)},
			"duration": map[string]interface{}{"type": "string"},
		},
	}
	return map[string]models.PolicyDefinition{
		"token-based-ratelimit|v1.0.0": {Name: "token-based-ratelimit", Version: "v1.0.0", Parameters: &schema},
		"no-schema-policy|v1.0.0":      {Name: "no-schema-policy", Version: "v1.0.0"},
	}
}

func TestPolicyValidator_ValidateLLMProviderPolicies_OperationPolicyParamsValid(t *testing.T) {
	validator := NewPolicyValidator(paramDefs(), nil)

	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			OperationPolicies: &[]api.OperationPolicy{
				{Name: "token-based-ratelimit", Version: "v1", Paths: []api.OperationPolicyPath{
					{Path: "/chat/completions", Params: map[string]interface{}{"limit": 100, "duration": "1m"}},
				}},
			},
		},
	}

	assert.Empty(t, validator.ValidateLLMProviderPolicies(cfg))
}

func TestPolicyValidator_ValidateLLMProviderPolicies_OperationPolicyParamsInvalid(t *testing.T) {
	validator := NewPolicyValidator(paramDefs(), nil)

	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			OperationPolicies: &[]api.OperationPolicy{
				{Name: "token-based-ratelimit", Version: "v1", Paths: []api.OperationPolicyPath{
					{Path: "/chat/completions", Params: map[string]interface{}{"limit": 100}},
					{Path: "/embeddings", Params: map[string]interface{}{"duration": "1m"}},
					{Path: "/responses", Params: map[string]interface{}{"limit": 0}},
					{Path: "/models", Params: map[string]interface{}{"limit": 1, "bogus": "x"}},
				}},
			},
		},
	}

	errors := validator.ValidateLLMProviderPolicies(cfg)
	assert.Len(t, errors, 3, "expected one error each for the missing, out-of-range and unknown param")

	fields := make([]string, 0, len(errors))
	for _, e := range errors {
		fields = append(fields, e.Field)
	}
	assert.NotContains(t, fields, "spec.operationPolicies[0].paths[0].params",
		"paths[0] is valid and must not be reported")
	assert.Contains(t, fields, "spec.operationPolicies[0].paths[1].params")
	assert.Contains(t, errors[0].Message, "limit is required")
	assert.Equal(t, "spec.operationPolicies[0].paths[2].params.limit", errors[1].Field)
	assert.Contains(t, errors[2].Message, "Additional property bogus is not allowed")
}

func TestPolicyValidator_ValidateLLMProviderPolicies_OperationPolicyMissingParamsFailsRequired(t *testing.T) {
	validator := NewPolicyValidator(paramDefs(), nil)

	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			OperationPolicies: &[]api.OperationPolicy{
				{Name: "token-based-ratelimit", Version: "v1", Paths: []api.OperationPolicyPath{
					{Path: "/chat/completions"}, // no params at all
				}},
			},
		},
	}

	errors := validator.ValidateLLMProviderPolicies(cfg)
	assert.Len(t, errors, 1)
	assert.Equal(t, "spec.operationPolicies[0].paths[0].params", errors[0].Field)
	assert.Contains(t, errors[0].Message, "limit is required")
}

func TestPolicyValidator_ValidateLLMProviderPolicies_OperationPolicyParamsCoerced(t *testing.T) {
	validator := NewPolicyValidator(paramDefs(), nil)

	// A rendered template ({{ env "LIMIT" }}) always produces a string; coercion must run
	// before schema validation so "100" satisfies the integer param.
	params := map[string]interface{}{"limit": "100", "duration": "1m"}
	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			OperationPolicies: &[]api.OperationPolicy{
				{Name: "token-based-ratelimit", Version: "v1", Paths: []api.OperationPolicyPath{
					{Path: "/chat/completions", Params: params},
				}},
			},
		},
	}

	assert.Empty(t, validator.ValidateLLMProviderPolicies(cfg))
	assert.Equal(t, float64(100), params["limit"], "params must be coerced in place")
}

func TestPolicyValidator_ValidateLLMProviderPolicies_OperationPolicyNoSchemaSkipsParams(t *testing.T) {
	validator := NewPolicyValidator(paramDefs(), nil)

	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			OperationPolicies: &[]api.OperationPolicy{
				{Name: "no-schema-policy", Version: "v1", Paths: []api.OperationPolicyPath{
					{Path: "/chat/completions", Params: map[string]interface{}{"anything": "goes"}},
				}},
			},
		},
	}

	assert.Empty(t, validator.ValidateLLMProviderPolicies(cfg),
		"a definition without a parameter schema must not reject params")
}

func TestPolicyValidator_ValidateLLMProviderPolicies_BadRefSkipsParamValidation(t *testing.T) {
	validator := NewPolicyValidator(paramDefs(), nil)

	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			OperationPolicies: &[]api.OperationPolicy{
				{Name: "token-based-ratelimit", Version: "v999", Paths: []api.OperationPolicyPath{
					{Path: "/chat/completions", Params: map[string]interface{}{"bogus": "x"}},
				}},
			},
		},
	}

	errors := validator.ValidateLLMProviderPolicies(cfg)
	assert.Len(t, errors, 1, "an unresolvable reference must report once, not also per path")
	assert.Contains(t, errors[0].Message, "major version 'v999' not found")
}

func TestPolicyValidator_ValidateLLMProxyPolicies_LegacyPolicyParamsInvalid(t *testing.T) {
	validator := NewPolicyValidator(paramDefs(), nil)

	cfg := &api.LLMProxyConfiguration{
		Spec: api.LLMProxyConfigData{
			Policies: &[]api.LLMPolicy{
				{Name: "token-based-ratelimit", Version: "v1", Paths: []api.LLMPolicyPath{
					{Path: "/chat/completions", Params: map[string]interface{}{"limit": 100}},
					{Path: "/embeddings", Params: map[string]interface{}{"limit": "not-a-number"}},
				}},
			},
		},
	}

	errors := validator.ValidateLLMProxyPolicies(cfg)
	assert.Len(t, errors, 1)
	assert.Equal(t, "spec.policies[0].paths[1].params.limit", errors[0].Field)
}

// The LLM->RestAPI transform merges the provider template's extraction params
// (requestModel, promptTokens, ...) into every operation-level policy attachment. Those keys
// are declared by no policy schema, and most schemas set additionalProperties:false — so
// validation must run against the user-authored params, never the post-merge result.
func TestPolicyValidator_ValidateLLMProviderPolicies_TemplateExtractionParamsNotRequired(t *testing.T) {
	validator := NewPolicyValidator(paramDefs(), nil)

	cfg := &api.LLMProviderConfiguration{
		Spec: api.LLMProviderConfigData{
			OperationPolicies: &[]api.OperationPolicy{
				{Name: "token-based-ratelimit", Version: "v1", Paths: []api.OperationPolicyPath{
					{Path: "/chat/completions", Params: map[string]interface{}{"limit": 100}},
				}},
			},
		},
	}
	assert.Empty(t, validator.ValidateLLMProviderPolicies(cfg),
		"user-authored params alone must validate; template params are merged later")

	// Sanity check that the merged shape would indeed be rejected, which is why the
	// derived RestAPI is deliberately not the validation input.
	merged := map[string]interface{}{
		"limit":        100,
		"requestModel": map[string]interface{}{"location": "payload", "identifier": "$.model"},
	}
	def := paramDefs()["token-based-ratelimit|v1.0.0"]
	assert.NotEmpty(t, validator.validatePolicyParams(merged, *def.Parameters, "p", nil))
}

// FR-040 on BOTH provider shapes (T024a0). The per-upstream walk read
// spec.AdditionalProviders directly, so a proxy authored in the canonical `providers` form
// could list model-failover per upstream and deploy clean — the rule existed but was
// unreachable from the shape the approved design document's own example uses.
func TestPolicyValidator_FailoverRefusedPerUpstream_BothProviderShapes(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)
	offending := []api.Policy{{Name: FailoverPolicyName}}

	t.Run("legacy additionalProviders", func(t *testing.T) {
		cfg := &api.LLMProxyConfiguration{Spec: api.LLMProxyConfigData{
			Provider: &api.LLMProxyProvider{Id: "openai-provider"},
			AdditionalProviders: &[]api.LLMProxyAdditionalProvider{
				{Id: "anthropic-provider", Policies: &offending},
			},
		}}
		errs := validator.ValidateLLMProxyPolicies(cfg)
		require.NotEmpty(t, errs)
		assert.Equal(t, "spec.additionalProviders[0].policies[0].name", errs[0].Field)
	})

	t.Run("canonical providers", func(t *testing.T) {
		cfg := &api.LLMProxyConfiguration{Spec: api.LLMProxyConfigData{
			Providers: &[]api.LLMProxyProviderEntry{
				{Id: "openai-provider", IsPrimary: true},
				{Id: "anthropic-provider", Policies: &offending},
			},
		}}
		errs := validator.ValidateLLMProxyPolicies(cfg)
		require.NotEmpty(t, errs, "model-failover per upstream must be refused on the canonical shape too")
		// The path names the entry the operator wrote, at its authored index — not the
		// position normalisation moved it to.
		assert.Equal(t, "spec.providers[1].policies[0].name", errs[0].Field)
	})

	// The canonical shape is the only one that can attach policies to the PRIMARY, so the
	// rule has to reach there as well.
	t.Run("canonical primary", func(t *testing.T) {
		cfg := &api.LLMProxyConfiguration{Spec: api.LLMProxyConfigData{
			Providers: &[]api.LLMProxyProviderEntry{
				{Id: "openai-provider", IsPrimary: true, Policies: &offending},
			},
		}}
		errs := validator.ValidateLLMProxyPolicies(cfg)
		require.NotEmpty(t, errs)
		assert.Equal(t, "spec.providers[0].policies[0].name", errs[0].Field)
	})
}

// model-failover is refused on the kinds whose requests carry no model at all. Unlike an
// unresolvable target, which is dropped so the same configuration still deploys in an
// environment that lacks the provider (FR-006a), this configuration is meaningless in EVERY
// environment — and it is not inert, because the route still generates a retry policy that
// re-attempts each request against providers the API never named (FR-030a, amended 2026-11-16).
func TestPolicyValidator_FailoverRefusedOnKindsWithoutModels(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)
	failover := []api.Policy{{Name: FailoverPolicyName, Version: "v0"}}

	graphql := &api.GraphQLAPI{Spec: api.GraphQLAPIConfigData{Policies: &failover}}
	errs := validator.ValidateGraphQLAPIPolicies(graphql)
	require.Len(t, errs, 1)
	assert.Equal(t, "spec.policies[0]", errs[0].Field)
	assert.Contains(t, errs[0].Message, "not supported on GraphQLApi")

	agent := &api.AgentConfiguration{}
	agent.Spec.A2a.OperationConfigs.Policies = &failover
	errs = validator.ValidateAgentPolicies(agent)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Field, "policies[0]")
	assert.Contains(t, errs[0].Message, "not supported on Agent")
}

// The refusal is scoped to kinds that structurally cannot carry a model. RestApi proxies
// anything — including an LLM backend whose body does carry one — which is the case FR-030a
// exists to keep open, so refusing there would reintroduce the kind allowlist it forbids.
//
// Without this, refusing model-failover everywhere would pass the test above.
func TestPolicyValidator_FailoverAllowedOnRestAPI(t *testing.T) {
	validator := NewPolicyValidator(map[string]models.PolicyDefinition{
		FailoverPolicyName + "|v0.1.0": {Name: FailoverPolicyName, Version: "v0.1.0"},
	}, nil)

	rest := &api.RestAPI{Spec: api.APIConfigData{
		Policies: &[]api.Policy{{Name: FailoverPolicyName, Version: "v0"}},
	}}
	assert.Empty(t, validator.ValidateRestAPIPolicies(rest),
		"model-failover on a RestApi must not be refused: FR-030a forbids a kind allowlist, and a "+
			"RestApi can proxy an LLM backend whose body carries a model")
}

// The refusal must name model-failover specifically, not every policy on those kinds.
func TestPolicyValidator_OtherPoliciesStillAllowedOnKindsWithoutModels(t *testing.T) {
	validator := NewPolicyValidator(ratelimitDefs(), nil)

	mcp := &api.MCPProxyConfiguration{Spec: api.MCPProxyConfigData{
		Policies: &[]api.Policy{{Name: "basic-ratelimit", Version: "v1"}},
	}}
	assert.Empty(t, validator.ValidateMCPProxyPolicies(mcp))
}

// Mcp is deliberately NOT in the denylist, even though its requests carry no model either.
//
// Unlike GraphQLApi and Agent, an MCP proxy has upstreamDefinitions and no failover mechanism of
// its own — spec.resilience carries timeouts only. Attaching model-failover there generates the
// priority groups and retry budget, and although the policy itself goes inert at request time
// (FR-060, no model to steer on), Envoy still retries one MCP server onto the next. That is the
// only endpoint failover available to an MCP proxy today, so refusing it would remove a working
// capability and offer nothing in its place.
func TestPolicyValidator_FailoverAllowedOnMCP(t *testing.T) {
	validator := NewPolicyValidator(map[string]models.PolicyDefinition{
		FailoverPolicyName + "|v0.1.0": {Name: FailoverPolicyName, Version: "v0.1.0"},
	}, nil)

	mcp := &api.MCPProxyConfiguration{Spec: api.MCPProxyConfigData{
		Policies: &[]api.Policy{{Name: FailoverPolicyName, Version: "v0"}},
	}}
	assert.Empty(t, validator.ValidateMCPProxyPolicies(mcp),
		"model-failover on an Mcp must not be refused: it is that kind's only endpoint-failover "+
			"mechanism, and spec.resilience offers timeouts only")
}
