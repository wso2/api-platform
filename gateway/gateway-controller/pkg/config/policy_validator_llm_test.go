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

	soap := &api.SoapAPI{Spec: api.SoapAPIData{FaultPolicies: &mtls}}
	errs = validator.ValidateSoapAPIPolicies(soap)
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

// A Model's routing policy takes the policy's own parameters, validated against its
// schema as written, alongside the Model's other policies.
func TestPolicyValidator_ValidateModelPolicies_RoutingParams(t *testing.T) {
	schema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"models": map[string]interface{}{
				"type": "array",
				"items": map[string]interface{}{
					"type":       "object",
					"properties": map[string]interface{}{"model": map[string]interface{}{"type": "string"}},
					"required":   []interface{}{"model"},
				},
			},
		},
		"required":             []interface{}{"models"},
		"additionalProperties": false,
	}
	validator := NewPolicyValidator(map[string]models.PolicyDefinition{
		"model-round-robin|v1.1.1": {Name: "model-round-robin", Version: "v1.1.1", Parameters: &schema},
	}, nil)
	model := func(params map[string]interface{}) *api.ModelConfiguration {
		return &api.ModelConfiguration{Spec: api.ModelConfigData{Routing: &api.ModelRouting{
			Policy: api.ModelRoutingPolicy{Name: "model-round-robin", Version: "v1"},
			Params: &params,
		}}}
	}

	valid := map[string]interface{}{"models": []interface{}{map[string]interface{}{"model": "primary"}}}
	assert.Empty(t, validator.ValidateModelPolicies(model(valid)))

	errs := validator.ValidateModelPolicies(model(map[string]interface{}{"targets": []interface{}{"primary"}}))
	require.NotEmpty(t, errs, "params the router does not declare are refused")
	for _, e := range errs {
		assert.Contains(t, e.Field, "spec.routing.params")
	}

	errs = validator.ValidateModelPolicies(&api.ModelConfiguration{Spec: api.ModelConfigData{Routing: &api.ModelRouting{
		Policy: api.ModelRoutingPolicy{Name: "model-round-robin", Version: "v9"},
	}}})
	require.NotEmpty(t, errs)
	assert.Equal(t, "spec.routing.policy.version", errs[0].Field)
}

// A system policy is attached by the gateway, never by an API author: it is refused on every
// kind, at every level a policy can be declared, whichever system policy it names.
func TestPolicyValidator_RefusesSystemPoliciesOnEveryKind(t *testing.T) {
	const msg = "system policies are attached by the gateway and cannot be declared on an API"
	validator := NewPolicyValidator(ratelimitDefs(), nil)
	soapSys := []api.Policy{{Name: "wso2_apip_sys_soap", Version: "v1"}}
	analyticsSys := []api.Policy{{Name: "wso2_apip_sys_analytics", Version: "v1"}}
	requireRefused := func(t *testing.T, errs []ValidationError, fields ...string) {
		t.Helper()
		require.Len(t, errs, len(fields))
		for i, field := range fields {
			assert.Equal(t, field, errs[i].Field)
			assert.Equal(t, msg, errs[i].Message)
		}
	}

	t.Run("SoapApi", func(t *testing.T) {
		soap := &api.SoapAPI{Spec: api.SoapAPIData{Policies: &soapSys, FaultPolicies: &analyticsSys}}
		requireRefused(t, validator.ValidateSoapAPIPolicies(soap), "spec.policies[0]", "spec.faultPolicies[0]")
	})
	t.Run("RestApi", func(t *testing.T) {
		rest := &api.RestAPI{Kind: api.RestAPIKindRestApi, Spec: api.APIConfigData{
			Policies:      &soapSys,
			FaultPolicies: &analyticsSys,
			Operations: []api.Operation{{
				Method:   api.Ptr(api.OperationMethod("GET")),
				Path:     api.Ptr("/wsdl"),
				Policies: &soapSys,
			}},
		}}
		errs := validator.ValidateRestAPIPolicies(rest)
		require.Len(t, errs, 3)
		for _, err := range errs {
			assert.Equal(t, msg, err.Message, "field %s", err.Field)
		}
	})
	t.Run("GraphQLApi", func(t *testing.T) {
		gql := &api.GraphQLAPI{Spec: api.GraphQLAPIConfigData{Policies: &soapSys}}
		requireRefused(t, validator.ValidateGraphQLAPIPolicies(gql), "spec.policies[0]")
	})
	t.Run("Mcp", func(t *testing.T) {
		mcp := &api.MCPProxyConfiguration{Spec: api.MCPProxyConfigData{Policies: &soapSys}}
		requireRefused(t, validator.ValidateMCPProxyPolicies(mcp), "spec.policies[0]")
	})
	t.Run("LlmProvider", func(t *testing.T) {
		ops := []api.OperationPolicy{{Name: "wso2_apip_sys_soap", Version: "v1", Paths: []api.OperationPolicyPath{}}}
		llm := &api.LLMProviderConfiguration{Spec: api.LLMProviderConfigData{GlobalPolicies: &soapSys, OperationPolicies: &ops}}
		errs := validator.ValidateLLMProviderPolicies(llm)
		require.Len(t, errs, 2)
		for _, err := range errs {
			assert.Equal(t, msg, err.Message, "field %s", err.Field)
		}
	})
	t.Run("an ordinary policy is still validated", func(t *testing.T) {
		rest := &api.RestAPI{Kind: api.RestAPIKindRestApi, Spec: api.APIConfigData{
			Policies: &[]api.Policy{{Name: "not-a-policy", Version: "v1"}},
		}}
		errs := validator.ValidateRestAPIPolicies(rest)
		require.NotEmpty(t, errs)
		assert.NotEqual(t, msg, errs[0].Message)
	})
}
