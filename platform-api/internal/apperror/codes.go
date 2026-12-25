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

package apperror

// Common, domain-agnostic catalog codes. These mirror the codes documented
// as shared response examples in resources/openapi.yaml, and are
// the fallback used by NewErrorResponse when a handler hasn't been
// migrated to a more specific domain code via NewErrorResponseWithCode.
const (
	CodeCommonValidationFailed      = "VALIDATION_FAILED"
	CodeCommonUnauthorized          = "UNAUTHORIZED"
	CodeCommonForbidden             = "FORBIDDEN"
	CodeCommonNotFound              = "NOT_FOUND"
	CodeCommonConflict              = "CONFLICT"
	CodeCommonNotAcceptable         = "NOT_ACCEPTABLE"
	CodeCommonUnprocessableEntity   = "UNPROCESSABLE_ENTITY"
	CodeCommonInternalError         = "INTERNAL_ERROR"
	CodeCommonServiceUnavailable    = "SERVICE_UNAVAILABLE"
	CodeCommonTooManyRequests       = "TOO_MANY_REQUESTS"
	CodeCommonPayloadTooLarge       = "PAYLOAD_TOO_LARGE"
	CodeCommonUnsupportedMediaType  = "UNSUPPORTED_MEDIA_TYPE"
	CodeCommonDestinationNotAllowed = "DESTINATION_NOT_ALLOWED"
)

// LLM provider/proxy domain codes, matching the examples documented in
// resources/openapi.yaml for the corresponding operations.
const (
	CodeLLMProviderNotFound                   = "LLM_PROVIDER_NOT_FOUND"
	CodeLLMProviderExists                     = "LLM_PROVIDER_EXISTS"
	CodeLLMProviderAPIKeyNotFound             = "LLM_PROVIDER_API_KEY_NOT_FOUND"
	CodeLLMProviderDeploymentValidationFailed = "LLM_PROVIDER_DEPLOYMENT_VALIDATION_FAILED"
	CodeLLMProxyNotFound                      = "LLM_PROXY_NOT_FOUND"
	CodeLLMProxyExists                        = "LLM_PROXY_EXISTS"
	CodeLLMProxyAPIKeyNotFound                = "LLM_PROXY_API_KEY_NOT_FOUND"
	CodeLLMProviderRefNotFound                = "LLM_PROVIDER_REF_NOT_FOUND"
	CodeLLMProxyDeploymentValidationFailed    = "LLM_PROXY_DEPLOYMENT_VALIDATION_FAILED"
	CodeLLMProviderAPIKeyForbidden            = "LLM_PROVIDER_API_KEY_FORBIDDEN"
	CodeLLMProxyAPIKeyForbidden               = "LLM_PROXY_API_KEY_FORBIDDEN"
	CodeLLMProviderAPIKeyConflict             = "LLM_PROVIDER_API_KEY_CONFLICT"
	CodeLLMProxyAPIKeyConflict                = "LLM_PROXY_API_KEY_CONFLICT"
)

// LLM provider template domain codes. The *_VERSION_* and *_REF_* codes keep
// one HTTP status per code in the apperror catalog: NOT_FOUND codes are 404s
// for the resource targeted by the URL, REF_NOT_FOUND codes are 400s for a
// resource referenced in the request body, and VERSION codes distinguish a
// missing/duplicate version from a missing/duplicate template.
const (
	CodeLLMProviderTemplateNotFound          = "LLM_PROVIDER_TEMPLATE_NOT_FOUND"
	CodeLLMProviderTemplateVersionNotFound   = "LLM_PROVIDER_TEMPLATE_VERSION_NOT_FOUND"
	CodeLLMProviderTemplateRefNotFound       = "LLM_PROVIDER_TEMPLATE_REF_NOT_FOUND"
	CodeLLMProviderTemplateExists            = "LLM_PROVIDER_TEMPLATE_EXISTS"
	CodeLLMProviderTemplateVersionExists     = "LLM_PROVIDER_TEMPLATE_VERSION_EXISTS"
	CodeLLMProviderTemplateManagedByReserved = "LLM_PROVIDER_TEMPLATE_MANAGED_BY_RESERVED"
	CodeLLMProviderTemplateInUse             = "LLM_PROVIDER_TEMPLATE_IN_USE"
	CodeLLMProviderTemplateDisabled          = "LLM_PROVIDER_TEMPLATE_DISABLED"
	CodeLLMProviderTemplateReadOnly          = "LLM_PROVIDER_TEMPLATE_READ_ONLY"
	CodeLLMProviderTemplateNotToggleable     = "LLM_PROVIDER_TEMPLATE_NOT_TOGGLEABLE"
	CodeLLMProviderTemplateBuiltInImmutable  = "LLM_PROVIDER_TEMPLATE_BUILT_IN_IMMUTABLE"
)

// Gateway domain codes, matching the examples documented in resources/openapi.yaml.
const (
	CodeGatewayNotFound              = "GATEWAY_NOT_FOUND"
	CodeGatewayTokenNotFound         = "GATEWAY_TOKEN_NOT_FOUND"
	CodeGatewayConnectionUnavailable = "GATEWAY_CONNECTION_UNAVAILABLE"
	CodeGatewayHasActiveDeployments  = "GATEWAY_HAS_ACTIVE_DEPLOYMENTS"
	CodeGatewayNameConflict          = "GATEWAY_NAME_CONFLICT"
	CodeGatewayTokenLimitReached     = "GATEWAY_TOKEN_LIMIT_REACHED"
)

// Deployment domain codes, shared across REST API / LLM provider / LLM proxy /
// MCP proxy deployment operations (identical conditions across all four).
const (
	CodeBuildNotFound             = "BUILD_NOT_FOUND"
	CodeBuildLimitReached         = "BUILD_LIMIT_REACHED"
	CodeBuildInUse                = "BUILD_IN_USE"
	CodeDeploymentBaseNotFound    = "DEPLOYMENT_BASE_NOT_FOUND"
	CodeDeploymentRestoreConflict = "DEPLOYMENT_RESTORE_CONFLICT"
	CodeDeploymentNotFound        = "DEPLOYMENT_NOT_FOUND"
	CodeDeploymentNotActive       = "DEPLOYMENT_NOT_ACTIVE"
	CodeDeploymentGatewayMismatch = "DEPLOYMENT_GATEWAY_MISMATCH"
	CodeDeploymentActive          = "DEPLOYMENT_ACTIVE"
	CodeDeploymentInvalidStatus   = "DEPLOYMENT_INVALID_STATUS"
	// CodeDeploymentKindUnsupportedByGateway: the target gateway's release does not
	// have the artifact kind (e.g. an Agent proxy on an LTS gateway).
	CodeDeploymentKindUnsupportedByGateway = "DEPLOYMENT_KIND_UNSUPPORTED_BY_GATEWAY"
	// CodeDeploymentSecretResolutionFailed: a gateway that needs secrets inlined
	// fetched a deployment and a secret it references could not be resolved.
	CodeDeploymentSecretResolutionFailed = "DEPLOYMENT_SECRET_RESOLUTION_FAILED"
)

// REST API domain codes.
const (
	CodeRESTAPINotFound                   = "REST_API_NOT_FOUND"
	CodeRESTAPIExists                     = "REST_API_EXISTS"
	CodeRESTAPIDeploymentValidationFailed = "REST_API_DEPLOYMENT_VALIDATION_FAILED"
	CodeRESTAPIAPIKeyNotFound             = "REST_API_API_KEY_NOT_FOUND"
	CodeRESTAPIAPIKeyForbidden            = "REST_API_API_KEY_FORBIDDEN"

	// Sending a test request to a REST API through a gateway it is deployed to
	// (POST /gateway-relay/invoke).
	CodeRESTAPIInvokeGatewayNotDeployed       = "REST_API_INVOKE_GATEWAY_NOT_DEPLOYED"
	CodeRESTAPIInvokeGatewayNoEndpoint        = "REST_API_INVOKE_GATEWAY_NO_ENDPOINT"
	CodeRESTAPIInvokeGatewayUnsupportedScheme = "REST_API_INVOKE_GATEWAY_UNSUPPORTED_SCHEME"
	CodeRESTAPIInvokeTargetNotAllowed         = "REST_API_INVOKE_TARGET_NOT_ALLOWED"
	CodeRESTAPIInvokeRequestInvalid           = "REST_API_INVOKE_REQUEST_INVALID"
	CodeRESTAPIInvokeBusy                     = "REST_API_INVOKE_BUSY"
	CodeRESTAPIInvokeUpstreamTimeout          = "REST_API_INVOKE_UPSTREAM_TIMEOUT"
	CodeRESTAPIInvokeUpstreamUnreachable      = "REST_API_INVOKE_UPSTREAM_UNREACHABLE"
)

// MCP proxy domain codes. MCP_PROXY_UPSTREAM_UNAUTHORIZED reports that the
// *remote* MCP server rejected our credentials — deliberately not a 401, so a
// client cannot confuse it with its own session expiring (see catalog.go).
const (
	CodeMCPProxyNotFound                   = "MCP_PROXY_NOT_FOUND"
	CodeMCPProxyExists                     = "MCP_PROXY_EXISTS"
	CodeMCPProxyDeploymentValidationFailed = "MCP_PROXY_DEPLOYMENT_VALIDATION_FAILED"
	CodeMCPProxyUpstreamUnauthorized       = "MCP_PROXY_UPSTREAM_UNAUTHORIZED"
)

// Agent proxy domain codes.
const (
	CodeAgentProxyNotFound                   = "AGENT_PROXY_NOT_FOUND"
	CodeAgentProxyExists                     = "AGENT_PROXY_EXISTS"
	CodeAgentProxyUpstreamUnreachable        = "AGENT_PROXY_UPSTREAM_UNREACHABLE"
	CodeAgentProxyDeploymentValidationFailed = "AGENT_PROXY_DEPLOYMENT_VALIDATION_FAILED"
	CodeAgentProxyDeploymentNotUndeployed    = "AGENT_PROXY_DEPLOYMENT_NOT_UNDEPLOYED"
)

// Organization domain codes.
const (
	CodeOrganizationNotFound = "ORGANIZATION_NOT_FOUND"
	CodeOrganizationExists   = "ORGANIZATION_EXISTS"
)

// Project domain codes. PROJECT_REF_NOT_FOUND is the 400 counterpart of
// PROJECT_NOT_FOUND for a project referenced in a request body (e.g. the
// projectId in a create request) rather than targeted by the URL.
const (
	CodeProjectNotFound    = "PROJECT_NOT_FOUND"
	CodeProjectRefNotFound = "PROJECT_REF_NOT_FOUND"
	CodeProjectExists      = "PROJECT_EXISTS"
)

// Application domain codes.
const (
	CodeApplicationNotFound = "APPLICATION_NOT_FOUND"
	CodeApplicationExists   = "APPLICATION_EXISTS"
)

// API Portal domain codes.
const (
	CodeAPIPortalNotFound = "API_PORTAL_NOT_FOUND"
	CodeAPIPortalExists   = "API_PORTAL_EXISTS"
)

// Subscription domain codes.
const (
	CodeSubscriptionNotFound     = "SUBSCRIPTION_NOT_FOUND"
	CodeSubscriptionExists       = "SUBSCRIPTION_EXISTS"
	CodeSubscriptionForbidden    = "SUBSCRIPTION_FORBIDDEN"
	CodeSubscriptionPlanNotFound = "SUBSCRIPTION_PLAN_NOT_FOUND"
	CodeSubscriptionPlanExists   = "SUBSCRIPTION_PLAN_EXISTS"
)

// Custom policy domain codes.
const (
	CodePolicyVersionConflict = "POLICY_VERSION_CONFLICT"
	CodePolicyInvalidState    = "POLICY_INVALID_STATE"
	CodePolicyInUse           = "POLICY_IN_USE"
)

// Secret domain codes.
const (
	CodeSecretNotFound = "SECRET_NOT_FOUND"
	CodeSecretExists   = "SECRET_EXISTS"
	CodeSecretInUse    = "SECRET_IN_USE"
	// CodeSecretNotInControlPlane: a stored credential references a secret that is
	// not in the control plane (one added to the gateway itself, or a mistyped
	// handle), so the control plane cannot use it, e.g. to fetch from the upstream.
	CodeSecretNotInControlPlane = "SECRET_NOT_IN_CONTROL_PLANE"
)

// Webhook secret domain codes.
const (
	CodeWebhookSecretNotFound     = "WEBHOOK_SECRET_NOT_FOUND"
	CodeWebhookSecretExists       = "WEBHOOK_SECRET_EXISTS"
	CodeWebhookSecretVersionLimit = "WEBHOOK_SECRET_VERSION_LIMIT"
	CodeWebhookSecretLastVersion  = "WEBHOOK_SECRET_LAST_VERSION"
)

// Service account domain codes.
const (
	CodeServiceAccountNotFound = "SERVICE_ACCOUNT_NOT_FOUND"
	CodeServiceAccountExists   = "SERVICE_ACCOUNT_EXISTS"
	// CodeServiceAccountInvalidScope is RFC 6749's invalid_scope at the token endpoint.
	CodeServiceAccountInvalidScope = "SERVICE_ACCOUNT_INVALID_SCOPE"
)

// Artifact domain codes. Used by flows that operate on a generic artifact
// reference (REST API / LLM provider / LLM proxy / MCP proxy) — API keys,
// subscriptions, and application associations — where the caller shouldn't
// need to know which concrete artifact kind was targeted, and by the
// data-plane-origin guard that protects DP-originated artifacts from
// control-plane mutation.
const (
	CodeArtifactNotFound         = "ARTIFACT_NOT_FOUND"
	CodeArtifactExists           = "ARTIFACT_EXISTS"
	CodeArtifactReadOnly         = "ARTIFACT_READ_ONLY"
	CodeArtifactRuntimeImmutable = "ARTIFACT_RUNTIME_IMMUTABLE"
	CodeArtifactDeployed         = "ARTIFACT_DEPLOYED"
)

// API document domain codes.
const (
	CodeAPIDocumentNameExists = "API_DOCUMENT_NAME_EXISTS"
)

// Custom policy domain codes.
const (
	CodeCustomPolicyNotFound        = "CUSTOM_POLICY_NOT_FOUND"
	CodeCustomPolicyVersionNotFound = "CUSTOM_POLICY_VERSION_NOT_FOUND"
)

// Application API key domain codes (application-scoped API key mappings,
// distinct from the LLM provider/proxy API key codes above).
const (
	CodeApplicationAPIKeyNotFound  = "APPLICATION_API_KEY_NOT_FOUND"
	CodeApplicationAPIKeyForbidden = "APPLICATION_API_KEY_FORBIDDEN"
)

// WebSub and WebBroker API domain codes, raised by the event-gateway plugin
// and by the two gateway-internal artifact lookups.
const (
	CodeWebSubAPINotFound    = "WEBSUB_API_NOT_FOUND"
	CodeWebSubAPIExists      = "WEBSUB_API_EXISTS"
	CodeWebBrokerAPINotFound = "WEBBROKER_API_NOT_FOUND"
	CodeWebBrokerAPIExists   = "WEBBROKER_API_EXISTS"
)

// GraphQL API domain codes (GraphQL is a core artifact kind, not a plugin).
const (
	CodeGraphQLAPINotFound                   = "GRAPHQL_API_NOT_FOUND"
	CodeGraphQLAPIExists                     = "GRAPHQL_API_EXISTS"
	CodeGraphQLAPISchemaResolveFailed        = "GRAPHQL_API_SCHEMA_RESOLVE_FAILED"
	CodeGraphQLAPIDeploymentValidationFailed = "GRAPHQL_API_DEPLOYMENT_VALIDATION_FAILED"

	// Sending a test request to a GraphQL API through a gateway it is deployed to
	// (POST /gateway-relay/invoke).
	CodeGraphQLAPIInvokeGatewayNotDeployed       = "GRAPHQL_API_INVOKE_GATEWAY_NOT_DEPLOYED"
	CodeGraphQLAPIInvokeGatewayNoEndpoint        = "GRAPHQL_API_INVOKE_GATEWAY_NO_ENDPOINT"
	CodeGraphQLAPIInvokeGatewayUnsupportedScheme = "GRAPHQL_API_INVOKE_GATEWAY_UNSUPPORTED_SCHEME"
	CodeGraphQLAPIInvokeTargetNotAllowed         = "GRAPHQL_API_INVOKE_TARGET_NOT_ALLOWED"
	CodeGraphQLAPIInvokeRequestInvalid           = "GRAPHQL_API_INVOKE_REQUEST_INVALID"
	CodeGraphQLAPIInvokeBusy                     = "GRAPHQL_API_INVOKE_BUSY"
	CodeGraphQLAPIInvokeUpstreamTimeout          = "GRAPHQL_API_INVOKE_UPSTREAM_TIMEOUT"
	CodeGraphQLAPIInvokeUpstreamUnreachable      = "GRAPHQL_API_INVOKE_UPSTREAM_UNREACHABLE"
)

// HMAC secret domain codes (WebSub subscriber callback signing secrets).
// HMAC_SECRET_NOT_CONFIGURED is a 503 rather than a 500: the encryption key is
// a deployment-time setting, so the condition is transient from the client's
// point of view and resolvable without a code change.
const (
	CodeHmacSecretNotFound      = "HMAC_SECRET_NOT_FOUND"
	CodeHmacSecretExists        = "HMAC_SECRET_EXISTS"
	CodeHmacSecretInvalidValue  = "HMAC_SECRET_INVALID_VALUE"
	CodeHmacSecretNotConfigured = "HMAC_SECRET_NOT_CONFIGURED"
)

// API Publication domain codes. CodeAPIPublicationAPINotFound covers an
// unknown (apiType, apiId) pair or an apiType this build doesn't serve —
// distinct from CodeArtifactNotFound (used elsewhere in the codebase for the
// same resolution mechanism) because this feature documents API_NOT_FOUND as
// part of its own client-facing contract.
const (
	CodeAPIPublicationAPINotFound       = "API_NOT_FOUND"
	CodeAPIPublicationDraftNotFound     = "DRAFT_NOT_FOUND"
	CodeAPIPublicationNotFound          = "PUBLICATION_NOT_FOUND"
	CodeAPIPublicationValidationFailed  = "PUBLICATION_VALIDATION_FAILED"
	CodeAPIPublicationTypeUnsupported   = "PUBLICATION_TYPE_UNSUPPORTED"
	CodeAPIPublicationPortalConflict    = "PUBLICATION_PORTAL_CONFLICT"
	CodeAPIPublicationPortalUnavailable = "PUBLICATION_PORTAL_UNAVAILABLE"
	// CodeAPIPublicationStateConflict: the action (unpublish, deprecate) is not
	// valid for the listing's current status. Distinct from
	// CodeAPIPublicationNotFound (404, used by the live-listing reads) — this is
	// a 409 on an action, not a missing-resource read.
	CodeAPIPublicationStateConflict = "PUBLICATION_STATE_CONFLICT"
	// CodeAPIPublicationDraftChanged: the draft was saved while a publish of it
	// was in flight, so the copy sent to the portal is no longer the draft.
	CodeAPIPublicationDraftChanged = "PUBLICATION_DRAFT_CHANGED"
	// CodeAPIPublicationPlanPricingConflict: the API Portal already has a plan with
	// a published plan's handle, priced differently. The portal cannot change a
	// plan's pricing, so the plan is not published there.
	CodeAPIPublicationPlanPricingConflict = "PUBLICATION_PLAN_PRICING_CONFLICT"
	// CodeAPIPublicationMeterConflict: the API Portal already has a meter with the same id as one a
	// published plan charges for, but with other settings. The plan is not published there.
	CodeAPIPublicationMeterConflict = "PUBLICATION_METER_CONFLICT"

	// Monetization: meters and plan pricing made in the Management Portal are kept here and reach an
	// API Portal with the plans published there.
	CodeMeterNotFound                   = "METER_NOT_FOUND"
	CodeMeterExists                     = "METER_EXISTS"
	CodeMeterInUse                      = "METER_IN_USE"
	CodeSubscriptionPlanPricingNotFound = "SUBSCRIPTION_PLAN_PRICING_NOT_FOUND"
	// CodeSubscriptionPlanPricingLocked: a request that would change a plan's pricing, which is set
	// once.
	CodeSubscriptionPlanPricingLocked = "SUBSCRIPTION_PLAN_PRICING_LOCKED"
	// CodeSubscriptionPlanInUse: a plan to delete, or whose name or conditions would change, is still
	// offered or used here.
	CodeSubscriptionPlanInUse = "SUBSCRIPTION_PLAN_IN_USE"
	// CodeSubscriptionPlanDeprecated: a deprecated plan can't be changed, newly attached, offered or
	// subscribed to.
	CodeSubscriptionPlanDeprecated = "SUBSCRIPTION_PLAN_DEPRECATED"
	// CodeSubscriptionPlanNameExists: another plan of the organization, deprecated ones included, has the name.
	CodeSubscriptionPlanNameExists = "SUBSCRIPTION_PLAN_NAME_EXISTS"
	// CodeSubscriptionPlanConditionsUnsupported: the database isn't upgraded for plan conditions yet.
	CodeSubscriptionPlanConditionsUnsupported = "SUBSCRIPTION_PLAN_CONDITIONS_UNSUPPORTED"
)
