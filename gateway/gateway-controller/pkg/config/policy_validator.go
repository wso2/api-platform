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

package config

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	versionutil "github.com/wso2/api-platform/common/version"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/xeipuuv/gojsonschema"
)

// PolicyValidator validates policies referenced in API configurations
type PolicyValidator struct {
	policyDefinitions map[string]models.PolicyDefinition
	latestVersions    map[string]string // policyName -> latest full semver, pre-computed at construction
	mtlsAuthValidator *MtlsAuthValidator
}

// NewPolicyValidator creates a new policy validator. A nil mtlsAuthValidator
// disables mtls-auth-specific validation.
func NewPolicyValidator(policyDefinitions map[string]models.PolicyDefinition, mtlsAuthValidator *MtlsAuthValidator) *PolicyValidator {
	return &PolicyValidator{
		policyDefinitions: policyDefinitions,
		latestVersions:    BuildLatestVersionIndex(policyDefinitions),
		mtlsAuthValidator: mtlsAuthValidator,
	}
}

// BuildLatestVersionIndex scans policy definitions once and builds a map of
// policyName -> latest full semver. Used for O(1) empty-version resolution.
func BuildLatestVersionIndex(definitions map[string]models.PolicyDefinition) map[string]string {
	index := make(map[string]string)
	for _, def := range definitions {
		if !fullSemverPattern.MatchString(def.Version) {
			continue
		}
		existing, ok := index[def.Name]
		if !ok || versionutil.CompareSemver(def.Version, existing) > 0 {
			index[def.Name] = def.Version
		}
	}
	return index
}

// ValidateMCPProxyPolicies validates all policies in an MCP proxy configuration
func (pv *PolicyValidator) ValidateMCPProxyPolicies(mcpConfig *api.MCPProxyConfiguration) []ValidationError {
	var errors []ValidationError

	if mcpConfig.Spec.Policies != nil {
		for i, policy := range *mcpConfig.Spec.Policies {
			fieldPath := fmt.Sprintf("spec.policies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errs := pv.validatePolicy(policy, fieldPath)
			errors = append(errors, errs...)
		}
	}

	// Fault policies are validated identically: a fault policy IS an ordinary policy
	// invoked on a different path, so the same names, versions and parameter schemas apply.
	if mcpConfig.Spec.FaultPolicies != nil {
		for i, policy := range *mcpConfig.Spec.FaultPolicies {
			fieldPath := fmt.Sprintf("spec.faultPolicies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errs := pv.validatePolicy(policy, fieldPath)
			errors = append(errors, errs...)
		}
	}

	return errors
}

// ValidateGraphQLAPIPolicies validates all policies in a GraphQL API configuration.
// A GraphQLApi has no operations (see transform/graphql.go's buildPolicyChain), so —
// like ValidateMCPProxyPolicies — only the API-level policy list is validated. Without
// this, an unresolvable policy reference (unknown name, or a version not present in the
// loaded policy definitions — e.g. a local/filePath policy whose schema never made it
// into this controller image) is silently dropped from the chain at xDS-generation time
// instead of failing the deploy, unlike RestApi/Mcp/Agent, which all reject such a
// configuration up front via their own ValidateXPolicies call.
func (pv *PolicyValidator) ValidateGraphQLAPIPolicies(apiConfig *api.GraphQLAPI) []ValidationError {
	var errors []ValidationError

	if apiConfig.Spec.Policies == nil {
		return errors
	}

	for i, policy := range *apiConfig.Spec.Policies {
		fieldPath := fmt.Sprintf("spec.policies[%d]", i)
		if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
			errors = append(errors, err)
			continue
		}
		errs := pv.validatePolicy(policy, fieldPath)
		errors = append(errors, errs...)
	}

	return errors
}

// ValidateSoapAPIPolicies validates all policies in a SOAP API configuration. A SoapApi
// is a single wildcard resource with no operations, so only the API-level lists are
// validated: spec.policies and spec.faultPolicies.
func (pv *PolicyValidator) ValidateSoapAPIPolicies(apiConfig *api.SoapAPI) []ValidationError {
	var errors []ValidationError

	if apiConfig.Spec.Policies != nil {
		for i, policy := range *apiConfig.Spec.Policies {
			fieldPath := fmt.Sprintf("spec.policies[%d]", i)
			if err, refused := refuseSystemPolicy(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errs := pv.validatePolicy(policy, fieldPath)
			errors = append(errors, errs...)
		}
	}

	// Fault entries are validated exactly like normal policies, as for RestApi. mtls-auth
	// is refused as it is on every non-REST kind's fault list.
	if apiConfig.Spec.FaultPolicies != nil {
		for i, policy := range *apiConfig.Spec.FaultPolicies {
			fieldPath := fmt.Sprintf("spec.faultPolicies[%d]", i)
			if err, refused := refuseSystemPolicy(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errs := pv.validatePolicy(policy, fieldPath)
			errors = append(errors, errs...)
		}
	}

	return errors
}

// systemPolicyPrefix names the gateway's own system policies (wso2_apip_sys_soap,
// wso2_apip_sys_analytics, ...), which the gateway attaches itself.
const systemPolicyPrefix = "wso2_apip_sys_"

// refuseSystemPolicy reports the validation error for a system policy an API author
// attached. The SOAP system policy, for one, takes the gateway path and upstream it
// advertises as parameters; an author-chosen instance could publish a WSDL that sends
// clients to another host.
func refuseSystemPolicy(policyName, fieldPath string) (ValidationError, bool) {
	if !strings.HasPrefix(policyName, systemPolicyPrefix) {
		return ValidationError{}, false
	}
	return ValidationError{
		Field:   fieldPath,
		Message: "system policies are attached by the gateway and cannot be declared on an API",
	}, true
}

// ValidateRestAPIPolicies validates all policies in a REST API configuration
func (pv *PolicyValidator) ValidateRestAPIPolicies(apiConfig *api.RestAPI) []ValidationError {
	var errors []ValidationError
	// mtls-auth's schema errors are held back until its own validator has
	// run, so a problem both report is reported once.
	var mtlsAuthSchemaErrors []ValidationError
	collect := func(policy api.Policy, fieldPath string) {
		errs := pv.validatePolicy(policy, fieldPath)
		if policy.Name == MtlsAuthPolicyName && pv.mtlsAuthValidator != nil {
			mtlsAuthSchemaErrors = append(mtlsAuthSchemaErrors, errs...)
			return
		}
		errors = append(errors, errs...)
	}

	// Validate API-level policies
	if apiConfig.Spec.Policies != nil {
		for i, policy := range *apiConfig.Spec.Policies {
			collect(policy, fmt.Sprintf("spec.policies[%d]", i))
		}
	}

	// Validate the fault policies. Entries are validated exactly like normal policies —
	// the same names, versions and parameter schemas apply, because fault policies
	// runs ordinary policies over the error response rather than a special kind.
	if apiConfig.Spec.FaultPolicies != nil {
		for i, policy := range *apiConfig.Spec.FaultPolicies {
			fieldPath := fmt.Sprintf("spec.faultPolicies[%d]", i)
			if err, refused := refuseMtlsAuthAsFaultPolicy(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errs := pv.validatePolicy(policy, fieldPath)
			errors = append(errors, errs...)
		}
	}

	// Validate operation-level policies, and operation-level fault entries — which get the
	// same treatment as any other policy reference, for the same reason the API-level fault
	// sequence does: fault policies run ordinary policies, not a special kind.
	for opIdx, operation := range apiConfig.Spec.Operations {
		if operation.Policies != nil {
			for pIdx, policy := range *operation.Policies {
				collect(policy, fmt.Sprintf("spec.operations[%d].policies[%d]", opIdx, pIdx))
			}
		}
		if operation.FaultPolicies != nil {
			for pIdx, policy := range *operation.FaultPolicies {
				fieldPath := fmt.Sprintf("spec.operations[%d].faultPolicies[%d]", opIdx, pIdx)
				if err, refused := refuseMtlsAuthAsFaultPolicy(policy.Name, fieldPath); refused {
					errors = append(errors, err)
					continue
				}
				errs := pv.validatePolicy(policy, fieldPath)
				errors = append(errors, errs...)
			}
		}
	}

	// mtls-auth validation needs every policy chain of the API at once.
	if pv.mtlsAuthValidator != nil {
		mtlsAuthErrors := pv.mtlsAuthValidator.ValidateRestAPI(apiConfig)
		errors = append(errors, mtlsAuthErrors...)
		errors = append(errors, withoutDuplicatesOf(mtlsAuthSchemaErrors, mtlsAuthErrors)...)
	}

	return errors
}

// ValidateAgentPolicies validates all policies in an Agent configuration.
//
// An Agent has three policy scopes, and they are not interchangeable: the
// operation-common list runs for every A2A operation, an operation's own list
// runs after it for that operation only, and the public Agent Card list guards
// card discovery alone — card serving is not an A2A operation and deliberately
// does not inherit the operation policies. All three are user-authored, so all
// three are validated, following ValidateRestAPIPolicies rather than
// ValidateMCPProxyPolicies, which has no operation scope to walk.
func (pv *PolicyValidator) ValidateAgentPolicies(agentConfig *api.AgentConfiguration) []ValidationError {
	var errors []ValidationError

	operationConfigs := &agentConfig.Spec.A2a.OperationConfigs

	if operationConfigs.Policies != nil {
		for i, policy := range *operationConfigs.Policies {
			fieldPath := fmt.Sprintf("spec.a2a.operationConfigs.policies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errors = append(errors, pv.validatePolicy(policy, fieldPath)...)
		}
	}

	if operationConfigs.Operations != nil {
		for opIdx, operation := range *operationConfigs.Operations {
			if operation.Policies == nil {
				continue
			}
			for pIdx, policy := range *operation.Policies {
				fieldPath := fmt.Sprintf("spec.a2a.operationConfigs.operations[%d].policies[%d]", opIdx, pIdx)
				if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
					errors = append(errors, err)
					continue
				}
				errors = append(errors, pv.validatePolicy(policy, fieldPath)...)
			}
		}
	}

	// Read through the shared defaults helper: agentCard and its public block are
	// both optional, and an Agent that omitted them has no card policies rather
	// than a missing scope to fail on.
	card := EffectivePublicCard(agentConfig.Spec.A2a.AgentCard)
	if cardPolicies := card.Policies; cardPolicies != nil {
		for i, policy := range *cardPolicies {
			fieldPath := fmt.Sprintf("spec.a2a.agentCard.public.policies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errors = append(errors, pv.validatePolicy(policy, fieldPath)...)
		}
	}

	// Fault policies, validated exactly like the normal ones across the same three scopes.
	// A fault entry is an ordinary policy reference on a different path, so a misspelled
	// name has to fail at deploy here too — the transformer only logs and skips what it
	// cannot resolve, which would leave a typo as a handler that silently never runs.
	for scope, list := range map[string]*[]api.Policy{
		"spec.a2a.operationConfigs.faultPolicies": operationConfigs.FaultPolicies,
		"spec.a2a.agentCard.public.faultPolicies": card.FaultPolicies,
	} {
		if list == nil {
			continue
		}
		for i, policy := range *list {
			errors = append(errors, pv.validatePolicy(policy, fmt.Sprintf("%s[%d]", scope, i))...)
		}
	}

	if operationConfigs.Operations != nil {
		for opIdx, operation := range *operationConfigs.Operations {
			if operation.FaultPolicies == nil {
				continue
			}
			for pIdx, policy := range *operation.FaultPolicies {
				errors = append(errors, pv.validatePolicy(policy,
					fmt.Sprintf("spec.a2a.operationConfigs.operations[%d].faultPolicies[%d]", opIdx, pIdx))...)
			}
		}
	}

	return errors
}

// ValidateLLMProviderPolicies validates all policy references in an LLM provider configuration.
// Mirrors ValidateRestAPIPolicies: it checks the user-authored global, operation and (deprecated)
// policy references against the loaded policy definitions. Policies injected later by the
// LLM->RestAPI transform (e.g. upstream auth) are intentionally not validated here so the
// semantics match the REST API path, which only validates user-authored policies.
func (pv *PolicyValidator) ValidateLLMProviderPolicies(cfg *api.LLMProviderConfiguration) []ValidationError {
	return pv.validateLLMPolicyRefs(cfg.Spec.GlobalPolicies, cfg.Spec.OperationPolicies, cfg.Spec.Policies,
		cfg.Spec.GlobalFaultPolicies, cfg.Spec.OperationFaultPolicies)
}

// Definitions returns the loaded policy definitions, keyed "name|version". The map is
// shared and must not be modified.
func (pv *PolicyValidator) Definitions() map[string]models.PolicyDefinition {
	return pv.policyDefinitions
}

// ValidateModelPolicies validates a Model's policies: its policies and fault
// policies like any LLM global policy, and its routing policy, whose parameters
// are the policy's own as written and are validated against its schema.
//
// As for an LLM proxy's policies, what is validated is what the author wrote: the
// inbound template's extraction fields, which the compiler merges into the router's
// parameters, are the gateway's, and a router whose schema forbids additional
// properties would refuse them.
func (pv *PolicyValidator) ValidateModelPolicies(cfg *api.ModelConfiguration) []ValidationError {
	var errors []ValidationError
	if cfg.Spec.Policies != nil {
		for i, policy := range *cfg.Spec.Policies {
			fieldPath := fmt.Sprintf("spec.policies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errors = append(errors, pv.validatePolicy(policy, fieldPath)...)
		}
	}
	if cfg.Spec.FaultPolicies != nil {
		for i, policy := range *cfg.Spec.FaultPolicies {
			fieldPath := fmt.Sprintf("spec.faultPolicies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errors = append(errors, pv.validatePolicy(policy, fieldPath)...)
		}
	}
	if routing := cfg.Spec.Routing; routing != nil {
		policyDef, errs := pv.validatePolicyRef(routing.Policy.Name, routing.Policy.Version, "spec.routing.policy")
		errors = append(errors, errs...)
		if len(errs) == 0 && policyDef.Parameters != nil {
			// Copied deeply, so coercion never touches the Model being saved, nested
			// values included.
			params := make(map[string]interface{})
			if routing.Params != nil {
				for k, v := range *routing.Params {
					params[k] = deepCopyParam(v)
				}
			}
			coerceParamsBySchema(params, *policyDef.Parameters)
			errors = append(errors, pv.validatePolicyParams(params, *policyDef.Parameters, "spec.routing.params", nil)...)
		}
	}
	return errors
}

// ValidateModelEndpointPolicies validates a model endpoint's policy references: its
// policies and fault policies like any API-level policy, and every transformer
// entry against the contract a transformer must meet.
//
// A transformer entry names an installed policy, so no arbitrary code is loaded.
// The policy must accept the providerId parameter the compiler injects — it is
// how the transformer names the provider's cluster — and the entry's params,
// with every placeholder filled by a stand-in value and providerId set, must pass
// the policy's own schema. Whether the policy reads the endpoint's inbound format
// is not something a definition states, so it is not checked here.
func (pv *PolicyValidator) ValidateModelEndpointPolicies(cfg *api.ModelEndpointConfiguration) []ValidationError {
	var errors []ValidationError
	for _, list := range []struct {
		field    string
		policies *[]api.Policy
	}{{"spec.policies", cfg.Spec.Policies}, {"spec.faultPolicies", cfg.Spec.FaultPolicies}} {
		if list.policies == nil {
			continue
		}
		for i, policy := range *list.policies {
			fieldPath := fmt.Sprintf("%s[%d]", list.field, i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errors = append(errors, pv.validatePolicy(policy, fieldPath)...)
		}
	}
	if cfg.Spec.Transformers == nil {
		return errors
	}
	for i, entry := range *cfg.Spec.Transformers {
		fieldPath := fmt.Sprintf("spec.transformers[%d]", i)
		typ := strings.TrimSpace(entry.Type)
		if typ == "" || typ == transformerTypeNone || entry.Version == nil {
			continue
		}
		policyDef, errs := pv.validatePolicyRef(typ, strings.TrimSpace(*entry.Version), fieldPath)
		if len(errs) > 0 {
			errors = append(errors, errs...)
			continue
		}
		if !definesParameter(policyDef, providerIDParam) {
			errors = append(errors, ValidationError{Field: fieldPath + ".type", Message: fmt.Sprintf(
				"policy '%s' cannot be a transformer: it declares no '%s' parameter, which names the provider it "+
					"routes to", typ, providerIDParam)})
			continue
		}
		if policyDef.Parameters == nil {
			continue
		}
		params := map[string]interface{}{providerIDParam: "provider"}
		if entry.Params != nil {
			for k, v := range *entry.Params {
				params[k] = withPlaceholderStandIns(v)
			}
		}
		coerceParamsBySchema(params, *policyDef.Parameters)
		errors = append(errors, pv.validatePolicyParams(params, *policyDef.Parameters, fieldPath+".params", nil)...)
	}
	return errors
}

// definesParameter reports whether a policy definition declares a parameter.
func definesParameter(def *models.PolicyDefinition, name string) bool {
	if def == nil || def.Parameters == nil {
		return false
	}
	props, _ := (*def.Parameters)["properties"].(map[string]interface{})
	_, ok := props[name]
	return ok
}

// withPlaceholderStandIns replaces each {apiVersion} placeholder with a stand-in
// value, so a parameter that will hold a version validates as one: the declared
// default when the placeholder has one, otherwise a representative version.
func withPlaceholderStandIns(v interface{}) interface{} {
	switch val := v.(type) {
	case string:
		return knownParamPlaceholder.ReplaceAllStringFunc(val, func(ph string) string {
			if strings.HasPrefix(ph, "{apiVersion:") {
				if def := strings.TrimSuffix(strings.TrimPrefix(ph, "{apiVersion:"), "}"); def != "" {
					return def
				}
			}
			return "v1"
		})
	case map[string]interface{}:
		out := make(map[string]interface{}, len(val))
		for k, inner := range val {
			out[k] = withPlaceholderStandIns(inner)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(val))
		for i, inner := range val {
			out[i] = withPlaceholderStandIns(inner)
		}
		return out
	}
	return v
}

// ValidateLLMProxyPolicies validates all policy references in an LLM proxy configuration.
// See ValidateLLMProviderPolicies for the rationale on validating the source configuration.
func (pv *PolicyValidator) ValidateLLMProxyPolicies(cfg *api.LLMProxyConfiguration) []ValidationError {
	return pv.validateLLMPolicyRefs(cfg.Spec.GlobalPolicies, cfg.Spec.OperationPolicies, cfg.Spec.Policies,
		cfg.Spec.GlobalFaultPolicies, cfg.Spec.OperationFaultPolicies)
}

// validateLLMPolicyRefs validates the policy collections shared by LLM providers and proxies:
// api-level (global) policies, operation-level policies, the deprecated policies list, and
// both levels of fault policy. Every collection gets its name/version reference resolved and
// its params validated against the definition's declared parameter schema. An empty version
// resolves to the latest available version (handled by ResolvePolicyVersion).
func (pv *PolicyValidator) validateLLMPolicyRefs(globalPolicies *[]api.Policy, operationPolicies *[]api.OperationPolicy, legacyPolicies *[]api.LLMPolicy, globalFaultPolicies *[]api.Policy, operationFaultPolicies *[]api.OperationPolicy) []ValidationError {
	var errors []ValidationError

	// Fault policies, validated like any other policy reference for the same reason the
	// REST path does it: a fault policy is an ordinary policy on a different path.
	//
	// The field path says globalFaultPolicies, which is what an LLM kind actually declares —
	// naming it faultPolicies here would point an operator at a field this kind does not have.
	if globalFaultPolicies != nil {
		for i, policy := range *globalFaultPolicies {
			fieldPath := fmt.Sprintf("spec.globalFaultPolicies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errors = append(errors, pv.validatePolicy(policy, fieldPath)...)
		}
	}

	// Operation-level fault policies: name + version, matching how operationPolicies is
	// validated below. Both are OperationPolicy, so both get the same treatment.
	if operationFaultPolicies != nil {
		for i, policy := range *operationFaultPolicies {
			fieldPath := fmt.Sprintf("spec.operationFaultPolicies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			_, errs := pv.validatePolicyRef(policy.Name, policy.Version, fieldPath)
			errors = append(errors, errs...)
		}
	}

	// Global (api-level) policies carry params on the policy itself, so reuse validatePolicy.
	if globalPolicies != nil {
		for i, policy := range *globalPolicies {
			fieldPath := fmt.Sprintf("spec.globalPolicies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			errors = append(errors, pv.validatePolicy(policy, fieldPath)...)
		}
	}

	// Operation-level policies: name + version existence, then each path's params.
	if operationPolicies != nil {
		for i, policy := range *operationPolicies {
			fieldPath := fmt.Sprintf("spec.operationPolicies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			policyDef, errs := pv.validatePolicyRef(policy.Name, policy.Version, fieldPath)
			if len(errs) > 0 {
				errors = append(errors, errs...)
				continue
			}
			for j := range policy.Paths {
				errors = append(errors, pv.validateAttachedPolicyParams(policyDef, policy.Paths[j].Params,
					fmt.Sprintf("%s.paths[%d]", fieldPath, j))...)
			}
		}
	}

	// Deprecated policies list (still honoured): same as operation-level policies.
	if legacyPolicies != nil {
		for i, policy := range *legacyPolicies {
			fieldPath := fmt.Sprintf("spec.policies[%d]", i)
			if err, refused := refuseMtlsAuthOutsideRestAPI(policy.Name, fieldPath); refused {
				errors = append(errors, err)
				continue
			}
			policyDef, errs := pv.validatePolicyRef(policy.Name, policy.Version, fieldPath)
			if len(errs) > 0 {
				errors = append(errors, errs...)
				continue
			}
			for j := range policy.Paths {
				errors = append(errors, pv.validateAttachedPolicyParams(policyDef, policy.Paths[j].Params,
					fmt.Sprintf("%s.paths[%d]", fieldPath, j))...)
			}
		}
	}

	return errors
}

// validateAttachedPolicyParams validates one per-path params map from an LLM operation-level
// or deprecated policy attachment against the resolved definition's parameter schema. Params
// are coerced first, since template rendering always yields strings ({{ env "X" }} -> "100"
// even for an integer param) — mirroring validatePolicy's handling of api-level params.
func (pv *PolicyValidator) validateAttachedPolicyParams(policyDef *models.PolicyDefinition, params map[string]interface{}, fieldPath string) []ValidationError {
	if policyDef == nil || policyDef.Parameters == nil {
		return nil
	}
	if params == nil {
		// A missing params map still has to be validated: the schema may declare
		// required properties, and an empty object must fail the same way.
		params = map[string]interface{}{}
	} else {
		coerceParamsBySchema(params, *policyDef.Parameters)
	}
	return pv.validatePolicyParams(params, *policyDef.Parameters, fieldPath+".params", nil)
}

// validatePolicy validates a single policy reference (name + version existence) and, when the
// definition declares a parameter schema, the policy's params against that schema.
func (pv *PolicyValidator) validatePolicy(policy api.Policy, fieldPath string) []ValidationError {
	policyDef, errors := pv.validatePolicyRef(policy.Name, policy.Version, fieldPath)
	if len(errors) > 0 {
		return errors
	}

	// Coerce then validate policy parameters against the declared JSON schema.
	if policyDef.Parameters != nil {
		params := make(map[string]interface{})
		if policy.Params != nil {
			params = *policy.Params
			// Coerce template-rendered strings to their schema-declared types using the
			// already-resolved policyDef — avoids a second resolvePolicyVersion call.
			coerceParamsBySchema(params, *policyDef.Parameters)
		}
		var keep func(gojsonschema.ResultError) bool
		if policy.Name == MtlsAuthPolicyName && pv.mtlsAuthValidator != nil {
			keep = keepMtlsAuthSchemaError
		}
		schemaErrs := pv.validatePolicyParams(params, *policyDef.Parameters, fieldPath+".params", keep)
		errors = append(errors, schemaErrs...)
	}

	return errors
}

// validatePolicyRef resolves and confirms a policy reference (name + version) exists in the
// loaded policy definitions, returning the resolved definition when found. Version resolution:
// - Accept full semantic versions as-is (vX.Y.Z)
// - Allow major-only versions (vX) and resolve them to a single matching full version
// - An empty version resolves to the latest available version for that policy name
func (pv *PolicyValidator) validatePolicyRef(name, version, fieldPath string) (*models.PolicyDefinition, []ValidationError) {
	resolvedVersion, err := pv.resolvePolicyVersion(name, version)
	if err != nil {
		return nil, []ValidationError{{
			Field:   fieldPath + ".version",
			Message: err.Error(),
		}}
	}

	// Check if policy definition exists
	key := name + "|" + resolvedVersion
	policyDef, exists := pv.policyDefinitions[key]
	if !exists {
		return nil, []ValidationError{{
			Field:   fieldPath + ".name",
			Message: fmt.Sprintf("Policy '%s' version '%s' not found in loaded policy definitions", name, resolvedVersion),
		}}
	}

	return &policyDef, nil
}

var (
	fullSemverPattern   = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	majorVersionPattern = regexp.MustCompile(`^v\d+$`)
)

// resolvePolicyVersion resolves a policy version string. Only major-only
// versions (e.g., v1) are accepted; they are resolved to the unique full
// version (vX.Y.Z) from the loaded definitions. Full semantic version
// (e.g., v1.0.0) is rejected.
func (pv *PolicyValidator) resolvePolicyVersion(name, version string) (string, error) {
	return ResolvePolicyVersion(pv.policyDefinitions, pv.latestVersions, name, version)
}

// ResolvePolicyVersion resolves a policy version using the given definitions map.
// Only major-only versions (e.g., v1) are accepted; they are resolved to the
// unique full version (vX.Y.Z) for that policy name. Full semantic version
// (e.g., v1.0.0) is rejected. Used by both the validator and the derivation path.
// latestVersions is an optional pre-computed index (policyName -> latest full semver)
// for O(1) empty-version resolution; pass nil to fall back to scanning definitions.
func ResolvePolicyVersion(definitions map[string]models.PolicyDefinition, latestVersions map[string]string, name, version string) (string, error) {
	trimmed := strings.TrimSpace(version)
	if trimmed == "" {
		// No version specified: resolve to the latest available full version for this policy.
		if latestVersions != nil {
			if latest, ok := latestVersions[name]; ok {
				return latest, nil
			}
			return "", fmt.Errorf("policy '%s' not found in loaded policy definitions", name)
		}
		// Fallback: scan definitions (no pre-computed index available).
		var latestFull string
		for _, def := range definitions {
			if def.Name != name || !fullSemverPattern.MatchString(def.Version) {
				continue
			}
			if latestFull == "" || versionutil.CompareSemver(def.Version, latestFull) > 0 {
				latestFull = def.Version
			}
		}
		if latestFull == "" {
			return "", fmt.Errorf("policy '%s' not found in loaded policy definitions", name)
		}
		return latestFull, nil
	}

	// Full semantic version (e.g., v1.0.0) – reject; only major-only is allowed
	if fullSemverPattern.MatchString(trimmed) {
		return "", fmt.Errorf("policy '%s' version must be major-only (e.g., v1); full semantic version (e.g., v1.0.0) is not allowed", name)
	}

	// Major-only version (e.g., v1) – resolve to a single matching full version
	if majorVersionPattern.MatchString(trimmed) {
		var matchingVersions []string
		majorPrefix := trimmed + "."

		for _, def := range definitions {
			if def.Name != name {
				continue
			}
			if fullSemverPattern.MatchString(def.Version) && strings.HasPrefix(def.Version, majorPrefix) {
				matchingVersions = append(matchingVersions, def.Version)
			}
		}

		if len(matchingVersions) == 0 {
			return "", fmt.Errorf("policy '%s' major version '%s' not found in loaded policy definitions", name, trimmed)
		}
		if len(matchingVersions) > 1 {
			return "", fmt.Errorf("multiple matching versions for policy '%s' major '%s'; cannot resolve uniquely", name, trimmed)
		}

		return matchingVersions[0], nil
	}

	// Unsupported version format
	return "", fmt.Errorf("invalid version format '%s' for policy '%s'; expected major-only version (e.g., v1)", version, name)
}

// CoerceRestAPIPolicies coerces policy param strings to their schema-declared types for
// a RestAPI config. Must be called after template rendering (e.g. in the event listener)
// so the in-memory store and xDS snapshot receive typed values, not rendered strings.
func (pv *PolicyValidator) CoerceRestAPIPolicies(config *api.RestAPI) {
	if config.Spec.Policies != nil {
		pv.coercePolicySlice(*config.Spec.Policies)
	}
	for i := range config.Spec.Operations {
		if config.Spec.Operations[i].Policies != nil {
			pv.coercePolicySlice(*config.Spec.Operations[i].Policies)
		}
	}
}

// CoerceModelPolicies coerces policy param strings to their schema-declared types for
// a Model: its policies and its routing policy's params. Must be called after template
// rendering in the event listener, as for every other kind, so the compiled routes
// carry typed values rather than rendered strings.
func (pv *PolicyValidator) CoerceModelPolicies(config *api.ModelConfiguration) {
	if config.Spec.Policies != nil {
		pv.coercePolicySlice(*config.Spec.Policies)
	}
	if routing := config.Spec.Routing; routing != nil && routing.Params != nil {
		pv.coerceSinglePolicyParams(routing.Policy.Name, routing.Policy.Version, *routing.Params)
	}
}

// CoerceModelEndpointPolicies coerces policy param strings to their schema-declared
// types for a model endpoint's policies. Must be called after template rendering in
// the event listener, as for every other kind.
func (pv *PolicyValidator) CoerceModelEndpointPolicies(config *api.ModelEndpointConfiguration) {
	if config.Spec.Policies != nil {
		pv.coercePolicySlice(*config.Spec.Policies)
	}
}

// CoerceMCPProxyPolicies coerces policy param strings to their schema-declared types for
// an MCPProxyConfiguration. Must be called after template rendering in the event listener.
func (pv *PolicyValidator) CoerceMCPProxyPolicies(config *api.MCPProxyConfiguration) {
	if config.Spec.Policies != nil {
		pv.coercePolicySlice(*config.Spec.Policies)
	}
}

// CoerceSoapAPIPolicies coerces policy param strings to their schema-declared types for
// a SoapAPI, across the two lists ValidateSoapAPIPolicies walks: spec.policies and
// spec.faultPolicies. Must be called after template rendering wherever a rendered
// configuration reaches the runtime (event listener, startup load).
func (pv *PolicyValidator) CoerceSoapAPIPolicies(config *api.SoapAPI) {
	if config.Spec.Policies != nil {
		pv.coercePolicySlice(*config.Spec.Policies)
	}
	if config.Spec.FaultPolicies != nil {
		pv.coercePolicySlice(*config.Spec.FaultPolicies)
	}
}

// CoerceAgentPolicies coerces policy param strings to their schema-declared types for
// an AgentConfiguration, across the same three scopes ValidateAgentPolicies walks.
// Called by AgentValidator immediately before validation, which is after template
// rendering — text/template emits strings for every value, so without this an
// integer param supplied as a template expression fails its own schema.
func (pv *PolicyValidator) CoerceAgentPolicies(agentConfig *api.AgentConfiguration) {
	operationConfigs := &agentConfig.Spec.A2a.OperationConfigs

	if operationConfigs.Policies != nil {
		pv.coercePolicySlice(*operationConfigs.Policies)
	}
	if operationConfigs.Operations != nil {
		for i := range *operationConfigs.Operations {
			if operation := &(*operationConfigs.Operations)[i]; operation.Policies != nil {
				pv.coercePolicySlice(*operation.Policies)
			}
		}
	}
	// Same optional-block tolerance as ValidateAgentPolicies, and it has to be the
	// same reading: coercion writes back into the configuration that gets stored,
	// so a scope skipped here but validated there would validate coerced values it
	// never received.
	if cardPolicies := EffectivePublicCard(agentConfig.Spec.A2a.AgentCard).Policies; cardPolicies != nil {
		pv.coercePolicySlice(*cardPolicies)
	}
}

// CoerceLLMPolicies coerces policy param strings to their schema-declared types for
// any LLM config (provider or proxy). Pass the three policy collections from the spec.
func (pv *PolicyValidator) CoerceLLMPolicies(globalPolicies *[]api.Policy, operationPolicies *[]api.OperationPolicy, legacyPolicies *[]api.LLMPolicy) {
	pv.coerceLLMPolicyRefs(globalPolicies, operationPolicies, legacyPolicies)
}

// coercePolicySlice calls coerceSinglePolicyParams for every policy in the slice.
func (pv *PolicyValidator) coercePolicySlice(policies []api.Policy) {
	for i := range policies {
		if policies[i].Params == nil {
			continue
		}
		pv.coerceSinglePolicyParams(policies[i].Name, policies[i].Version, *policies[i].Params)
	}
}

// coerceLLMPolicyRefs coerces the three policy collections shared by LLM providers and
// proxies: global (api-level), operation-level, and the deprecated legacy list.
func (pv *PolicyValidator) coerceLLMPolicyRefs(globalPolicies *[]api.Policy, operationPolicies *[]api.OperationPolicy, legacyPolicies *[]api.LLMPolicy) {
	if globalPolicies != nil {
		pv.coercePolicySlice(*globalPolicies)
	}
	if operationPolicies != nil {
		for i := range *operationPolicies {
			op := &(*operationPolicies)[i]
			for j := range op.Paths {
				pv.coerceSinglePolicyParams(op.Name, op.Version, op.Paths[j].Params)
			}
		}
	}
	if legacyPolicies != nil {
		for i := range *legacyPolicies {
			lp := &(*legacyPolicies)[i]
			for j := range lp.Paths {
				pv.coerceSinglePolicyParams(lp.Name, lp.Version, lp.Paths[j].Params)
			}
		}
	}
}

// coerceSinglePolicyParams is the shared core for all per-policy-collection coercers.
// It resolves the policy version, looks up the definition, and calls coerceParamsBySchema.
func (pv *PolicyValidator) coerceSinglePolicyParams(name, version string, params map[string]interface{}) {
	if len(params) == 0 {
		return
	}
	resolvedVersion, err := pv.resolvePolicyVersion(name, version)
	if err != nil {
		return
	}
	key := name + "|" + resolvedVersion
	policyDef, exists := pv.policyDefinitions[key]
	if !exists || policyDef.Parameters == nil {
		return
	}
	coerceParamsBySchema(params, *policyDef.Parameters)
}

// deepCopyParam copies a decoded parameter value, maps and slices included, so a
// coercion of the copy cannot reach the original.
func deepCopyParam(v interface{}) interface{} {
	switch val := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(val))
		for k, inner := range val {
			out[k] = deepCopyParam(inner)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(val))
		for i, inner := range val {
			out[i] = deepCopyParam(inner)
		}
		return out
	}
	return v
}

// coerceParamsBySchema mutates params in-place, replacing string values with their
// parsed equivalents when the JSON-schema property for that key declares a numeric or
// boolean type. It walks the schema recursively through "properties" (nested objects)
// and "items" (array elements) so that params nested inside arrays of objects — for
// example, advanced-ratelimit's limit nested under quotas[].limits[] — are coerced too.
//
// Coercion table:
//   - "integer" or "number" → strconv.ParseFloat → float64 (gojsonschema accepts
//     float64 for both; it additionally verifies no fractional part for integer).
//   - "boolean"             → "true"/"false" literal → bool.
//   - "object"              → recurse into the nested property map.
//   - "array"               → iterate over elements, recursing for object items or
//     coercing each scalar item.
//   - anything else         → left unchanged.
func coerceParamsBySchema(params map[string]interface{}, schema map[string]interface{}) {
	properties, ok := schema["properties"].(map[string]interface{})
	if !ok {
		return
	}
	for key, val := range params {
		propSchema, ok := properties[key].(map[string]interface{})
		if !ok {
			continue
		}
		expectedType, _ := propSchema["type"].(string)
		switch expectedType {
		case "object":
			if nested, ok := val.(map[string]interface{}); ok {
				coerceParamsBySchema(nested, propSchema)
			}
		case "array":
			items, hasItems := propSchema["items"].(map[string]interface{})
			arr, isSlice := val.([]interface{})
			if !hasItems || !isSlice {
				continue
			}
			itemType, _ := items["type"].(string)
			for i, item := range arr {
				if itemType == "object" {
					if itemMap, ok := item.(map[string]interface{}); ok {
						coerceParamsBySchema(itemMap, items)
					}
				} else {
					arr[i] = coerceScalarByType(item, itemType)
				}
			}
		default:
			params[key] = coerceScalarByType(val, expectedType)
		}
	}
}

// coerceScalarByType converts val to the type declared by expectedType when val is a
// string. Non-string values and unrecognised types are returned unchanged.
func coerceScalarByType(val interface{}, expectedType string) interface{} {
	s, isString := val.(string)
	if !isString {
		return val
	}
	switch expectedType {
	case "integer", "number":
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
	case "boolean":
		// Accept only JSON-literal "true"/"false" — same semantics as json.Unmarshal,
		// but avoids a []byte allocation.
		if s == "true" {
			return true
		}
		if s == "false" {
			return false
		}
	}
	return val
}

// validatePolicyParams validates policy parameters against a JSON schema.
// keep, when set, decides which schema errors are reported; nil keeps them all.
func (pv *PolicyValidator) validatePolicyParams(params map[string]interface{}, schema map[string]interface{}, fieldPath string, keep func(gojsonschema.ResultError) bool) []ValidationError {
	var errors []ValidationError

	// Create JSON schema loader
	schemaLoader := gojsonschema.NewGoLoader(schema)
	paramsLoader := gojsonschema.NewGoLoader(params)

	// Validate
	result, err := gojsonschema.Validate(schemaLoader, paramsLoader)
	if err != nil {
		errors = append(errors, ValidationError{
			Field:   fieldPath,
			Message: fmt.Sprintf("Failed to validate policy parameters: %v", err),
		})
		return errors
	}

	// Collect validation errors
	if !result.Valid() {
		for _, validationErr := range result.Errors() {
			if keep != nil && !keep(validationErr) {
				continue
			}
			// Extract field path from the error context
			fieldName := validationErr.Field()
			if fieldName == "(root)" {
				fieldName = fieldPath
			} else {
				// Remove the "(root)." prefix if present
				fieldName = strings.TrimPrefix(fieldName, "(root).")
				fieldName = fieldPath + "." + fieldName
			}

			errors = append(errors, ValidationError{
				Field:   fieldName,
				Message: validationErr.Description(),
			})
		}
	}

	return errors
}

// keepMtlsAuthSchemaError drops the schema's unknown-parameter errors for
// mtls-auth: MtlsAuthValidator reports every unknown parameter itself.
func keepMtlsAuthSchemaError(err gojsonschema.ResultError) bool {
	return err.Type() != "additional_property_not_allowed"
}

// schemaIndexSegment matches a dotted array index in a gojsonschema field
// path, such as the ".0" in "accept.0.ca".
var schemaIndexSegment = regexp.MustCompile(`\.(\d+)\b`)

// withoutDuplicatesOf returns schemaErrs, with array indexes in the
// validator's bracket form, minus every error at a field that one of
// specific already reports on: for one problem the specific message wins.
func withoutDuplicatesOf(schemaErrs, specific []ValidationError) []ValidationError {
	reported := make(map[string]bool, len(specific))
	for _, e := range specific {
		reported[e.Field] = true
	}
	var kept []ValidationError
	for _, e := range schemaErrs {
		e.Field = schemaIndexSegment.ReplaceAllString(e.Field, "[$1]")
		if !reported[e.Field] {
			kept = append(kept, e)
		}
	}
	return kept
}

// refuseMtlsAuthOutsideRestAPI reports the validation error for an mtls-auth
// reference on any kind but RestApi, the only kind that carries
// client-certificate authentication.
func refuseMtlsAuthOutsideRestAPI(policyName, fieldPath string) (ValidationError, bool) {
	if policyName != MtlsAuthPolicyName {
		return ValidationError{}, false
	}
	return ValidationError{
		Field:   fieldPath,
		Message: "mtls-auth is supported on RestApi only",
	}, true
}

// refuseMtlsAuthAsFaultPolicy reports the validation error for an mtls-auth
// reference in a RestApi fault policy list. Fault policies run over the error
// response, after the request was already let through, so client-certificate
// authentication there could never deny anything.
func refuseMtlsAuthAsFaultPolicy(policyName, fieldPath string) (ValidationError, bool) {
	if policyName != MtlsAuthPolicyName {
		return ValidationError{}, false
	}
	return ValidationError{
		Field:   fieldPath,
		Message: "mtls-auth cannot be a fault policy",
	}, true
}
