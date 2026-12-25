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

package apperror

import (
	"net/http"
)

// This file is the error catalog: every client-facing error condition is
// declared here exactly once, binding its code, HTTP status, and message
// template together (see resources/ERROR_CATALOG_PLAN.md). Codes reference
// the string constants in codes.go, which stay the single source for the
// code values while handlers not yet on the error-mapper pattern still
// build responses from them directly.
//
// Message templates are client-sterile: no internal detail, no file paths,
// no raw error text. A template of "%s" marks a code whose human message is
// genuinely call-site-specific (validation-style codes); interpolated args
// must be user-supplied values (names, handles, IDs), never internal error
// strings. Fixed-message entries are called with no args.
//
// allDefs feeds the catalog integrity test (catalog_test.go): unique codes,
// valid statuses, and message/verb sanity are asserted there.

var allDefs []Def

func def(code string, status int, messageFmt string) Def {
	d := Def{Code: code, HTTPStatus: status, MessageFmt: messageFmt}
	allDefs = append(allDefs, d)
	return d
}

// Common, domain-agnostic entries. Unauthorized is intentionally the ONLY
// 401 entry, with a fixed message: every authentication failure (missing,
// expired, invalid, revoked) returns the identical payload per the unified
// auth-failure rule in error-handling.md; the specific reason travels in the
// wrapped cause / log message only.
var (
	Unauthorized        = def(CodeCommonUnauthorized, http.StatusUnauthorized, "Invalid or expired credentials.")
	Forbidden           = def(CodeCommonForbidden, http.StatusForbidden, "You do not have permission to perform this action.")
	ValidationFailed    = def(CodeCommonValidationFailed, http.StatusBadRequest, "%s")
	NotFound            = def(CodeCommonNotFound, http.StatusNotFound, "The requested resource could not be found.")
	Conflict            = def(CodeCommonConflict, http.StatusConflict, "The request conflicts with the current state of the resource.")
	NotAcceptable       = def(CodeCommonNotAcceptable, http.StatusNotAcceptable, "The requested media type is not supported.")
	UnprocessableEntity = def(CodeCommonUnprocessableEntity, http.StatusUnprocessableEntity, "The request could not be processed.")
	Internal            = def(CodeCommonInternalError, http.StatusInternalServerError, "An unexpected error occurred.")
	ServiceUnavailable  = def(CodeCommonServiceUnavailable, http.StatusServiceUnavailable, "The service is temporarily unavailable.")
	TooManyRequests     = def(CodeCommonTooManyRequests, http.StatusTooManyRequests, "%s")
	PayloadTooLarge     = def(CodeCommonPayloadTooLarge, http.StatusRequestEntityTooLarge, "%s")
	// UnsupportedMediaType is the 415 a body-bearing operation returns when the
	// request declares a media type it does not accept. It is distinct from
	// NotAcceptable (406), which is about the media type the client asked to
	// *receive*.
	UnsupportedMediaType = def(CodeCommonUnsupportedMediaType, http.StatusUnsupportedMediaType,
		"This operation accepts application/json only.")
	// DestinationNotAllowed is the 400 for a tenant- or user-supplied URL that
	// server.network_security.access_control refuses. Every operation that takes
	// such a URL already declares 400. It never says which rule refused the URL or
	// what the host resolved to; that goes to the log only.
	DestinationNotAllowed = def(CodeCommonDestinationNotAllowed, http.StatusBadRequest,
		"The URL's destination is not permitted.")
)

// REST API entries.
var (
	RESTAPINotFound = def(CodeRESTAPINotFound, http.StatusNotFound, "The specified REST API could not be found.")
	// RESTAPIExists covers three distinct conflicts (handle, name+version,
	// project) — the call site supplies which one.
	RESTAPIExists                     = def(CodeRESTAPIExists, http.StatusConflict, "%s")
	RESTAPIDeploymentValidationFailed = def(CodeRESTAPIDeploymentValidationFailed, http.StatusBadRequest, "%s")
	RESTAPIAPIKeyNotFound             = def(CodeRESTAPIAPIKeyNotFound, http.StatusNotFound, "The specified API key could not be found.")
	RESTAPIAPIKeyForbidden            = def(CodeRESTAPIAPIKeyForbidden, http.StatusForbidden, "You do not have permission to access this API key.")

	// Invoking a REST API through a gateway. The messages never name the
	// resolved address or which check refused a request; that goes to the log.
	RESTAPIInvokeGatewayNotDeployed = def(CodeRESTAPIInvokeGatewayNotDeployed, http.StatusNotFound,
		"This REST API is not deployed to the selected gateway.")
	RESTAPIInvokeGatewayNoEndpoint = def(CodeRESTAPIInvokeGatewayNoEndpoint, http.StatusUnprocessableEntity,
		"The selected gateway has no endpoint configured.")
	RESTAPIInvokeGatewayUnsupportedScheme = def(CodeRESTAPIInvokeGatewayUnsupportedScheme, http.StatusUnprocessableEntity,
		"The selected gateway's endpoint is not an http or https address.")
	RESTAPIInvokeTargetNotAllowed = def(CodeRESTAPIInvokeTargetNotAllowed, http.StatusForbidden,
		"This gateway cannot be reached from the control plane.")
	RESTAPIInvokeRequestInvalid = def(CodeRESTAPIInvokeRequestInvalid, http.StatusBadRequest,
		"This request cannot be sent as written.")
	RESTAPIInvokeBusy = def(CodeRESTAPIInvokeBusy, http.StatusServiceUnavailable,
		"Too many test requests are in flight; try again shortly.")
	RESTAPIInvokeUpstreamTimeout = def(CodeRESTAPIInvokeUpstreamTimeout, http.StatusGatewayTimeout,
		"The gateway did not respond in time.")
	RESTAPIInvokeUpstreamUnreachable = def(CodeRESTAPIInvokeUpstreamUnreachable, http.StatusBadGateway,
		"The gateway could not be reached.")
)

// LLM provider / proxy entries.
var (
	LLMProviderNotFound                   = def(CodeLLMProviderNotFound, http.StatusNotFound, "The specified LLM provider could not be found.")
	LLMProviderRefNotFound                = def(CodeLLMProviderRefNotFound, http.StatusBadRequest, "The referenced LLM provider could not be found.")
	LLMProviderExists                     = def(CodeLLMProviderExists, http.StatusConflict, "An LLM provider with this ID already exists.")
	LLMProviderAPIKeyNotFound             = def(CodeLLMProviderAPIKeyNotFound, http.StatusNotFound, "The specified API key could not be found.")
	LLMProviderAPIKeyForbidden            = def(CodeLLMProviderAPIKeyForbidden, http.StatusForbidden, "You do not have permission to access this API key.")
	LLMProviderAPIKeyConflict             = def(CodeLLMProviderAPIKeyConflict, http.StatusConflict, "An API key with this name already exists.")
	LLMProxyAPIKeyConflict                = def(CodeLLMProxyAPIKeyConflict, http.StatusConflict, "An API key with this name already exists.")
	LLMProviderDeploymentValidationFailed = def(CodeLLMProviderDeploymentValidationFailed, http.StatusBadRequest, "%s")

	LLMProxyNotFound                   = def(CodeLLMProxyNotFound, http.StatusNotFound, "The specified LLM proxy could not be found.")
	LLMProxyExists                     = def(CodeLLMProxyExists, http.StatusConflict, "An LLM proxy with this ID already exists.")
	LLMProxyAPIKeyNotFound             = def(CodeLLMProxyAPIKeyNotFound, http.StatusNotFound, "The specified API key could not be found.")
	LLMProxyAPIKeyForbidden            = def(CodeLLMProxyAPIKeyForbidden, http.StatusForbidden, "You do not have permission to access this API key.")
	LLMProxyDeploymentValidationFailed = def(CodeLLMProxyDeploymentValidationFailed, http.StatusBadRequest, "%s")
)

// LLM provider template entries.
var (
	LLMProviderTemplateNotFound          = def(CodeLLMProviderTemplateNotFound, http.StatusNotFound, "The specified LLM provider template could not be found.")
	LLMProviderTemplateVersionNotFound   = def(CodeLLMProviderTemplateVersionNotFound, http.StatusNotFound, "The specified LLM provider template version could not be found.")
	LLMProviderTemplateRefNotFound       = def(CodeLLMProviderTemplateRefNotFound, http.StatusBadRequest, "The referenced LLM provider template could not be found.")
	LLMProviderTemplateExists            = def(CodeLLMProviderTemplateExists, http.StatusConflict, "An LLM provider template with this ID already exists.")
	LLMProviderTemplateVersionExists     = def(CodeLLMProviderTemplateVersionExists, http.StatusConflict, "This template version already exists.")
	LLMProviderTemplateManagedByReserved = def(CodeLLMProviderTemplateManagedByReserved, http.StatusBadRequest, "'wso2' is reserved and cannot be used as managedBy on custom templates.")
	LLMProviderTemplateInUse             = def(CodeLLMProviderTemplateInUse, http.StatusConflict, "This template version is in use by one or more providers.")
	LLMProviderTemplateDisabled          = def(CodeLLMProviderTemplateDisabled, http.StatusBadRequest, "The referenced LLM provider template is disabled.")
	LLMProviderTemplateReadOnly          = def(CodeLLMProviderTemplateReadOnly, http.StatusForbidden, "Built-in templates are read-only and cannot be modified.")
	LLMProviderTemplateNotToggleable     = def(CodeLLMProviderTemplateNotToggleable, http.StatusForbidden, "Only built-in templates can be enabled or disabled.")
	LLMProviderTemplateBuiltInImmutable  = def(CodeLLMProviderTemplateBuiltInImmutable, http.StatusForbidden, "Built-in templates cannot have new versions. Create a copy to make a custom template.")
)

// Gateway entries.
var (
	GatewayNotFound              = def(CodeGatewayNotFound, http.StatusNotFound, "The specified gateway could not be found.")
	GatewayTokenNotFound         = def(CodeGatewayTokenNotFound, http.StatusNotFound, "The specified gateway token could not be found.")
	GatewayConnectionUnavailable = def(CodeGatewayConnectionUnavailable, http.StatusServiceUnavailable, "No gateway connections are currently available.")
	GatewayHasActiveDeployments  = def(CodeGatewayHasActiveDeployments, http.StatusConflict, "The gateway has active deployments and cannot be deleted.")
	GatewayNameConflict          = def(CodeGatewayNameConflict, http.StatusConflict, "A gateway with this name already exists.")
	GatewayTokenLimitReached     = def(CodeGatewayTokenLimitReached, http.StatusConflict, "Gateway token limit reached.")
)

// Deployment entries, shared across REST API / LLM provider / LLM proxy /
// MCP proxy deployment operations. DeploymentNotActive's verb is the artifact
// kind, e.g. "API", "LLM provider".
var (
	BuildNotFound             = def(CodeBuildNotFound, http.StatusNotFound, "The specified build could not be found.")
	BuildLimitReached         = def(CodeBuildLimitReached, http.StatusConflict, "This API already has its maximum of %d builds, and every one is in use by a deployment. Undeploy one, or delete a build you no longer need, to make room for another.")
	BuildInUse                = def(CodeBuildInUse, http.StatusConflict, "The build is on a gateway and cannot be deleted. Undeploy it first, then delete the build.")
	DeploymentBaseNotFound    = def(CodeDeploymentBaseNotFound, http.StatusNotFound, "The specified base deployment could not be found.")
	DeploymentRestoreConflict = def(CodeDeploymentRestoreConflict, http.StatusConflict, "Cannot restore the currently deployed deployment, or the deployment is invalid.")
	DeploymentNotFound        = def(CodeDeploymentNotFound, http.StatusNotFound, "The specified deployment could not be found.")
	DeploymentNotActive       = def(CodeDeploymentNotActive, http.StatusConflict, "No active deployment found for this %s on the gateway.")
	DeploymentGatewayMismatch = def(CodeDeploymentGatewayMismatch, http.StatusBadRequest, "Deployment is bound to a different gateway.")
	DeploymentActive          = def(CodeDeploymentActive, http.StatusConflict, "Cannot delete an active deployment - undeploy it first.")
	DeploymentInvalidStatus   = def(CodeDeploymentInvalidStatus, http.StatusBadRequest, "The specified deployment status filter is invalid.")
	// Args: the control-plane kind name, what the gateway would need (gwversion.Requirement).
	DeploymentKindUnsupportedByGateway = def(CodeDeploymentKindUnsupportedByGateway, http.StatusBadRequest,
		"This gateway does not support %s artifacts; %s.")
	// Raised by the gateway-facing fetch of a deployment whose {{ secret }}
	// placeholder platform-api had to inline and could not (missing, deprecated
	// or undecryptable secret). The message names no handle.
	DeploymentSecretResolutionFailed = def(CodeDeploymentSecretResolutionFailed, http.StatusUnprocessableEntity,
		"A secret referenced by this deployment could not be resolved for the gateway.")
)

// MCP proxy entries. MCPProxyUpstreamUnauthorized covers an upstream MCP
// server rejecting the credentials we introspect it with. It must NOT reuse
// Unauthorized: that entry means "the caller's own credentials are invalid",
// and clients act on it by tearing down their session — which an upstream's
// 401 must never trigger. A remote peer's status is data, not our status.
var (
	MCPProxyNotFound                   = def(CodeMCPProxyNotFound, http.StatusNotFound, "The specified MCP proxy could not be found.")
	MCPProxyExists                     = def(CodeMCPProxyExists, http.StatusConflict, "An MCP proxy with this ID already exists.")
	MCPProxyDeploymentValidationFailed = def(CodeMCPProxyDeploymentValidationFailed, http.StatusBadRequest, "%s")
	MCPProxyUpstreamUnauthorized       = def(CodeMCPProxyUpstreamUnauthorized, http.StatusBadRequest,
		"The MCP server rejected the supplied credentials.")
)

// Agent proxy entries.
var (
	AgentProxyNotFound = def(CodeAgentProxyNotFound, http.StatusNotFound, "The specified Agent proxy could not be found.")
	AgentProxyExists   = def(CodeAgentProxyExists, http.StatusConflict, "An Agent proxy with this ID already exists.")
	// AgentProxyUpstreamUnreachable is deliberately a 503 rather than a 500 or a
	// 404: the Agent proxy exists and the control plane is healthy — it simply
	// could not reach the upstream to read its Agent Card. Collapsing it into
	// 500 would leave a client unable to tell a down agent from a broken control
	// plane, which is exactly the distinction the card-unavailable display state
	// is built on. The call site supplies a sterile reason sentence; the upstream
	// URL, its credentials and its raw body never appear in it.
	AgentProxyUpstreamUnreachable = def(CodeAgentProxyUpstreamUnreachable, http.StatusServiceUnavailable, "%s")
	// AgentProxyDeploymentValidationFailed is a malformed deployment request
	// (base, buildId, gatewayId). The call site supplies the sentence.
	AgentProxyDeploymentValidationFailed = def(CodeAgentProxyDeploymentValidationFailed, http.StatusBadRequest, "%s")
	// AgentProxyDeploymentNotUndeployed refuses to delete a deployment record
	// that is not UNDEPLOYED. An active one gets DeploymentActive instead, whose
	// "undeploy it first" is the actionable answer; this entry covers the states
	// where undeploying is not the fix (in progress, failed, superseded).
	AgentProxyDeploymentNotUndeployed = def(CodeAgentProxyDeploymentNotUndeployed, http.StatusConflict,
		"Only an undeployed deployment can be deleted.")
)

// Organization / project / application entries.
var (
	OrganizationNotFound = def(CodeOrganizationNotFound, http.StatusNotFound, "The specified organization could not be found.")
	OrganizationExists   = def(CodeOrganizationExists, http.StatusConflict, "An organization with this name already exists.")
	ProjectNotFound      = def(CodeProjectNotFound, http.StatusNotFound, "The specified project could not be found.")
	ProjectRefNotFound   = def(CodeProjectRefNotFound, http.StatusBadRequest, "The referenced project could not be found.")
	ProjectExists        = def(CodeProjectExists, http.StatusConflict, "A project with this name already exists in the organization.")
	ApplicationNotFound  = def(CodeApplicationNotFound, http.StatusNotFound, "The specified application could not be found.")
	ApplicationExists    = def(CodeApplicationExists, http.StatusConflict, "An application with this name already exists.")
)

// API Portal entries.
var (
	APIPortalNotFound = def(CodeAPIPortalNotFound, http.StatusNotFound, "The specified API Portal could not be found.")
	APIPortalExists   = def(CodeAPIPortalExists, http.StatusConflict, "An API Portal with this handle already exists in the organization.")
)

// Subscription entries.
var (
	SubscriptionNotFound     = def(CodeSubscriptionNotFound, http.StatusNotFound, "The specified subscription could not be found.")
	SubscriptionExists       = def(CodeSubscriptionExists, http.StatusConflict, "A subscription for this application and API already exists.")
	SubscriptionForbidden    = def(CodeSubscriptionForbidden, http.StatusForbidden, "You do not have permission to access this subscription.")
	SubscriptionPlanNotFound = def(CodeSubscriptionPlanNotFound, http.StatusNotFound, "The specified subscription plan could not be found.")
	SubscriptionPlanExists   = def(CodeSubscriptionPlanExists, http.StatusConflict, "A subscription plan with this name already exists.")
)

// Custom policy entries.
var (
	PolicyVersionConflict     = def(CodePolicyVersionConflict, http.StatusConflict, "The policy version conflicts with an existing version.")
	PolicyInvalidState        = def(CodePolicyInvalidState, http.StatusConflict, "The policy is not in a valid state for this operation.")
	PolicyInUse               = def(CodePolicyInUse, http.StatusConflict, "The policy is in use and cannot be deleted.")
	CustomPolicyNotFound      = def(CodeCustomPolicyNotFound, http.StatusNotFound, "The specified policy could not be found.")
	CustomPolicyVersionNotFnd = def(CodeCustomPolicyVersionNotFound, http.StatusNotFound, "The specified policy version could not be found.")
)

// Secret entries.
var (
	SecretNotFound = def(CodeSecretNotFound, http.StatusNotFound, "The specified secret could not be found.")
	SecretExists   = def(CodeSecretExists, http.StatusConflict, "A secret with this name already exists.")
	SecretInUse    = def(CodeSecretInUse, http.StatusConflict, "The secret is in use and cannot be deleted.")
	// SecretNotInControlPlane names no handle: the caller already knows what it
	// stored. It does not claim the secret is on the gateway, since a mistyped
	// handle reaches it too.
	SecretNotInControlPlane = def(CodeSecretNotInControlPlane, http.StatusUnprocessableEntity,
		"The upstream credential references a secret that is not in the control plane, so it cannot be used here.")
)

// Webhook secret entries.
var (
	WebhookSecretNotFound     = def(CodeWebhookSecretNotFound, http.StatusNotFound, "The specified webhook secret could not be found.")
	WebhookSecretExists       = def(CodeWebhookSecretExists, http.StatusConflict, "A webhook secret with this id already exists.")
	WebhookSecretVersionLimit = def(CodeWebhookSecretVersionLimit, http.StatusConflict, "The maximum number of secret versions is reached. Delete a version before rotating.")
	WebhookSecretLastVersion  = def(CodeWebhookSecretLastVersion, http.StatusConflict, "The last remaining secret version cannot be deleted. Delete the webhook secret instead.")
)

// Service account entries.
var (
	ServiceAccountNotFound = def(CodeServiceAccountNotFound, http.StatusNotFound, "The specified service account could not be found.")
	ServiceAccountExists   = def(CodeServiceAccountExists, http.StatusConflict, "A service account with this ID already exists.")
	// Same body for a missing scope and an ungranted one, so it does not list the account's grants.
	ServiceAccountInvalidScope = def(CodeServiceAccountInvalidScope, http.StatusBadRequest,
		"The requested scope is missing, or is not granted to this service account.")
)

// Artifact entries — generic artifact-reference flows and the
// data-plane-origin guard. The guard produces client-appropriate messages at
// the call site, so these are passthrough templates.
var (
	ArtifactNotFound         = def(CodeArtifactNotFound, http.StatusNotFound, "The specified artifact could not be found.")
	ArtifactExists           = def(CodeArtifactExists, http.StatusConflict, "The artifact already exists.")
	ArtifactReadOnly         = def(CodeArtifactReadOnly, http.StatusForbidden, "%s")
	ArtifactRuntimeImmutable = def(CodeArtifactRuntimeImmutable, http.StatusForbidden, "%s")
	ArtifactDeployed         = def(CodeArtifactDeployed, http.StatusConflict, "%s")
)

// Application API key entries.
var (
	ApplicationAPIKeyNotFound  = def(CodeApplicationAPIKeyNotFound, http.StatusNotFound, "The specified API key could not be found.")
	ApplicationAPIKeyForbidden = def(CodeApplicationAPIKeyForbidden, http.StatusForbidden, "You do not have permission to access this API key.")
)

// WebSub / WebBroker API entries.
var (
	WebSubAPINotFound    = def(CodeWebSubAPINotFound, http.StatusNotFound, "The specified WebSub API could not be found.")
	WebSubAPIExists      = def(CodeWebSubAPIExists, http.StatusConflict, "A WebSub API with this ID already exists.")
	WebBrokerAPINotFound = def(CodeWebBrokerAPINotFound, http.StatusNotFound, "The specified WebBroker API could not be found.")
	WebBrokerAPIExists   = def(CodeWebBrokerAPIExists, http.StatusConflict, "A WebBroker API with this ID already exists.")
)

// GraphQL API entries (GraphQL is a core artifact kind, not a plugin).
// GraphQLAPISchemaResolveFailed is the generic 422 for both "introspection
// against upstream.main.url failed" and
// "the supplied SDL could not be parsed" — the message never echoes the resolved
// IP, the parser's internal error text, or which specific reason applied
// (error-handling.md / ssrf-prevention.md).
var (
	GraphQLAPINotFound = def(CodeGraphQLAPINotFound, http.StatusNotFound, "The specified GraphQL API could not be found.")
	// GraphQLAPIExists covers two distinct conflicts (handle, name+version) —
	// the call site supplies which one, as for RESTAPIExists.
	GraphQLAPIExists                     = def(CodeGraphQLAPIExists, http.StatusConflict, "%s")
	GraphQLAPISchemaResolveFailed        = def(CodeGraphQLAPISchemaResolveFailed, http.StatusUnprocessableEntity, "The provided endpoint could not be used to derive a GraphQL schema, or the supplied SDL could not be parsed.")
	GraphQLAPIDeploymentValidationFailed = def(CodeGraphQLAPIDeploymentValidationFailed, http.StatusBadRequest, "%s")

	// Invoking a GraphQL API through a gateway, as RESTAPIInvoke* do for a REST API.
	GraphQLAPIInvokeGatewayNotDeployed = def(CodeGraphQLAPIInvokeGatewayNotDeployed, http.StatusNotFound,
		"This GraphQL API is not deployed to the selected gateway.")
	GraphQLAPIInvokeGatewayNoEndpoint = def(CodeGraphQLAPIInvokeGatewayNoEndpoint, http.StatusUnprocessableEntity,
		"The selected gateway has no endpoint configured.")
	GraphQLAPIInvokeGatewayUnsupportedScheme = def(CodeGraphQLAPIInvokeGatewayUnsupportedScheme, http.StatusUnprocessableEntity,
		"The selected gateway's endpoint is not an http or https address.")
	GraphQLAPIInvokeTargetNotAllowed = def(CodeGraphQLAPIInvokeTargetNotAllowed, http.StatusForbidden,
		"This gateway cannot be reached from the control plane.")
	GraphQLAPIInvokeRequestInvalid = def(CodeGraphQLAPIInvokeRequestInvalid, http.StatusBadRequest,
		"This request cannot be sent as written.")
	GraphQLAPIInvokeBusy = def(CodeGraphQLAPIInvokeBusy, http.StatusServiceUnavailable,
		"Too many test requests are in flight; try again shortly.")
	GraphQLAPIInvokeUpstreamTimeout = def(CodeGraphQLAPIInvokeUpstreamTimeout, http.StatusGatewayTimeout,
		"The gateway did not respond in time.")
	GraphQLAPIInvokeUpstreamUnreachable = def(CodeGraphQLAPIInvokeUpstreamUnreachable, http.StatusBadGateway,
		"The gateway could not be reached.")
)

// HMAC secret entries. The 32-character minimum is a fixed, publicly
// documented rule, so stating it in the client message reveals nothing the
// API contract does not already.
var (
	HmacSecretNotFound      = def(CodeHmacSecretNotFound, http.StatusNotFound, "The specified HMAC secret could not be found.")
	HmacSecretExists        = def(CodeHmacSecretExists, http.StatusConflict, "An HMAC secret with this name already exists.")
	HmacSecretInvalidValue  = def(CodeHmacSecretInvalidValue, http.StatusBadRequest, "The secret value must be at least 32 characters.")
	HmacSecretNotConfigured = def(CodeHmacSecretNotConfigured, http.StatusServiceUnavailable, "HMAC secret management is not configured on this server.")
)

// API Publication entries: the per-portal draft and the live publication.
var (
	APIPublicationAPINotFound   = def(CodeAPIPublicationAPINotFound, http.StatusNotFound, "The specified API could not be found.")
	APIPublicationDraftNotFound = def(CodeAPIPublicationDraftNotFound, http.StatusNotFound, "No draft has been saved for this API on this API Portal.")
	APIPublicationNotFound      = def(CodeAPIPublicationNotFound, http.StatusNotFound, "This API is not published to this API Portal.")
	// APIPublicationValidationFailed's message is call-site-specific (an
	// unresolvable plan/document handle, or content over the configured size
	// ceiling) — same "%s" pattern as RESTAPIDeploymentValidationFailed.
	APIPublicationValidationFailed = def(CodeAPIPublicationValidationFailed, http.StatusBadRequest, "%s")
	// APIPublicationTypeUnsupported: the API type has no projection onto the
	// API Portal's own API types, so no listing can be created for it.
	APIPublicationTypeUnsupported = def(CodeAPIPublicationTypeUnsupported, http.StatusBadRequest,
		"APIs of this type cannot be published to an API Portal.")
	// APIPublicationPortalConflict is a rejection the portal will keep making
	// (a conflicting handle/display name, active subscriptions/API keys, or
	// any other portal-side rejection) — never retried, distinct from the
	// transient APIPublicationPortalUnavailable.
	// %s carries a short, pre-approved reason phrase — e.g. "active
	// subscriptions are removed" — resolved from a closed allowlist of known
	// portal error codes (HTTPPortalPublisher.portalConflictReason), never
	// the portal's own raw error text; falls back to "the conflict is
	// resolved" (this entry's original, fixed wording) for anything else.
	APIPublicationPortalConflict = def(CodeAPIPublicationPortalConflict, http.StatusConflict,
		"The API Portal cannot accept this request until %s.")
	APIPublicationPortalUnavailable = def(CodeAPIPublicationPortalUnavailable, http.StatusServiceUnavailable,
		"The API Portal could not be reached. Please try again.")
	// APIPublicationStateConflict: the action is not valid for the listing's
	// current status. %s is the full user-facing sentence saying why, so the
	// caller can name the state it found (e.g. "already unpublished").
	APIPublicationStateConflict = def(CodeAPIPublicationStateConflict, http.StatusConflict, "%s")
	// APIPublicationDraftChanged: the draft was saved during its own publish.
	// The push is not undone, so the API Portal may hold the earlier copy until
	// the next publish.
	APIPublicationDraftChanged = def(CodeAPIPublicationDraftChanged, http.StatusConflict,
		"The draft changed while publishing. Review it and publish again.")
	// APIPublicationPlanPricingConflict: the API Portal has a plan with this handle
	// whose pricing differs, for example one left there by an earlier publish of a
	// since-deleted plan. %s is the plan handle.
	APIPublicationPlanPricingConflict = def(CodeAPIPublicationPlanPricingConflict, http.StatusConflict,
		"The API Portal already has a plan %s with different pricing. Create a plan with a different handle and offer that instead.")
	// APIPublicationMeterConflict: the API Portal has a meter with the same id as one a published
	// plan charges for, but with other settings (made there, or left by an earlier publish of a meter
	// changed since). Nothing is written. %s is the meter id.
	APIPublicationMeterConflict = def(CodeAPIPublicationMeterConflict, http.StatusConflict,
		"The API Portal already has a meter %s with different settings. Create a meter with a different id, price a new plan with it and offer that plan instead.")
)

// API document entries.
var (
	APIDocumentNameExists = def(CodeAPIDocumentNameExists, http.StatusConflict,
		"A document with this name already exists for this API.")
)

// Monetization entries. Meters and plan pricing made in the Management Portal are kept here and
// reach an API Portal with the plans published there; those made in an API Portal are copies kept
// current by its webhook events.
var (
	MeterNotFound = def(CodeMeterNotFound, http.StatusNotFound, "The specified meter could not be found.")
	// MeterExists refuses a meter whose id the organization already has; %s is the id. It uses the
	// API Portal's words for the same refusal.
	MeterExists = def(CodeMeterExists, http.StatusConflict, `A meter with id "%s" already exists in this organization.`)
	// MeterInUse refuses changing or deleting a meter that a plan's pricing here uses. %s is the
	// message, which counts the plans that price the meter, in the API Portal's words.
	MeterInUse                      = def(CodeMeterInUse, http.StatusConflict, "%s")
	SubscriptionPlanPricingNotFound = def(CodeSubscriptionPlanPricingNotFound, http.StatusNotFound,
		"This subscription plan has no pricing.")
	// SubscriptionPlanPricingLocked refuses pricing for a plan that already exists, in a plan update
	// or an API Portal plan event that would change it: pricing is set once and never changes.
	SubscriptionPlanPricingLocked = def(CodeSubscriptionPlanPricingLocked, http.StatusConflict,
		"Pricing can't be updated once a plan is created. Create a new plan with the new pricing.")
	// SubscriptionPlanInUse refuses deleting a plan, or changing its name or conditions, while
	// something here offers or uses it. %s is the message, which names the plan and counts what uses it.
	SubscriptionPlanInUse = def(CodeSubscriptionPlanInUse, http.StatusConflict, "%s")
	// SubscriptionPlanDeprecated refuses changing a deprecated plan, attaching or offering it anew, or
	// subscribing to it. %s is the message, which names the plan.
	SubscriptionPlanDeprecated = def(CodeSubscriptionPlanDeprecated, http.StatusConflict, "%s")
	// SubscriptionPlanNameExists refuses creating or renaming a plan to the name of another plan of the
	// organization, deprecated ones included: gateways keep plans by name, and a deprecated plan stays on
	// them for its subscribers. %s is the message, which names the plan.
	SubscriptionPlanNameExists = def(CodeSubscriptionPlanNameExists, http.StatusConflict, "%s")
	// SubscriptionPlanConditionsUnsupported refuses what the database can't store until the upgrade for
	// plan conditions has run: conditions other than a request limit, or a description. %s is the message.
	SubscriptionPlanConditionsUnsupported = def(CodeSubscriptionPlanConditionsUnsupported, http.StatusConflict, "%s")
)
