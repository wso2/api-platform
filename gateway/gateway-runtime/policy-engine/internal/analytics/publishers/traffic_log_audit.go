/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package publishers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
)

// Event properties the collector assembles the AI and MCP facts under. In-process
// handles, spelled here because publishers do not import the analytics package.
const (
	aiMetadataProperty   = "aiMetadata"
	aiTokenUsageProperty = "aiTokenUsage"
	mcpAnalyticsProperty = "mcpAnalytics"
	// graphqlAnalyticsProperty is where prepareAnalyticEvent puts the collector's GraphQL
	// request/response properties for a GraphQLApi request.
	graphqlAnalyticsProperty = "graphqlAnalytics"
)

// TrafficLogGateway identifies the emitting gateway, from [traffic_logging] config.
type TrafficLogGateway struct {
	ID           string `json:"id,omitempty"`
	Organization string `json:"organization,omitempty"`
	Environment  string `json:"environment,omitempty"`
}

// TrafficLogAuth is the caller identity, from the auth-context properties the
// collector system policy (or, on a policy short-circuit, the kernel) stamps.
type TrafficLogAuth struct {
	Subject string `json:"subject,omitempty"`
	// Authenticated is derived exactly as the global properties' auth.authenticated
	// (see authContextAuthenticated). Never false-valued — omitted otherwise.
	Authenticated *bool    `json:"authenticated,omitempty"`
	Type          string   `json:"type,omitempty"`
	Issuer        string   `json:"issuer,omitempty"`
	ClientID      string   `json:"clientId,omitempty"`
	TokenID       string   `json:"tokenId,omitempty"`
	Audience      []string `json:"audience,omitempty"`
	Scopes        []string `json:"scopes,omitempty"`
	Authorized    *bool    `json:"authorized,omitempty"`
	// Claims are the AuthContext.Properties named in traffic_logging.audit_claims —
	// custom claims only; the raw token is never part of them.
	Claims map[string]any `json:"claims,omitempty"`
}

// TrafficLogAI carries the LLM facts of the request.
type TrafficLogAI struct {
	Provider string `json:"provider,omitempty"`
	// ProviderVersion is dto.AIMetadata.VendorVersion, which the collector fills from
	// the API version (x-wso2-api-version) of the provider API.
	ProviderVersion string `json:"providerVersion,omitempty"`
	Model           string `json:"model,omitempty"`
	RequestModel    string `json:"requestModel,omitempty"`
	// Token counts are omitted when zero: the collector cannot tell a missing count
	// from a zero one.
	PromptTokens     int `json:"promptTokens,omitempty"`
	CompletionTokens int `json:"completionTokens,omitempty"`
	TotalTokens      int `json:"totalTokens,omitempty"`
	// Cost is a float64 when the llm-cost value parsed as a number, else the raw string.
	Cost any `json:"cost,omitempty"`
	// Model gateway facts, present only for a request on a model endpoint: the Model's
	// handle and the name clients request it by, the Model target that served the
	// request, and the LlmProvider behind that target (its handle and the template its
	// wire format follows). All are gateway configuration, never request content.
	ModelHandle      string `json:"modelHandle,omitempty"`
	ModelName        string `json:"modelName,omitempty"`
	ModelTarget      string `json:"modelTarget,omitempty"`
	ProviderHandle   string `json:"providerHandle,omitempty"`
	ProviderTemplate string `json:"providerTemplate,omitempty"`
}

// TrafficLogMCPClientInfo is the client's self-description from an MCP request.
type TrafficLogMCPClientInfo struct {
	RequestedProtocolVersion string `json:"requestedProtocolVersion,omitempty"`
	Name                     string `json:"name,omitempty"`
	Version                  string `json:"version,omitempty"`
}

// TrafficLogMCP carries the MCP JSON-RPC facts of the request.
type TrafficLogMCP struct {
	Method      string                   `json:"method,omitempty"`
	ID          string                   `json:"id,omitempty"`
	Capability  string                   `json:"capability,omitempty"`
	Name        string                   `json:"name,omitempty"`
	ResourceURI string                   `json:"resourceUri,omitempty"`
	SessionID   string                   `json:"sessionId,omitempty"`
	ClientInfo  *TrafficLogMCPClientInfo `json:"clientInfo,omitempty"`
	IsError     *bool                    `json:"isError,omitempty"`
	// ErrorCode is a JSON-RPC error code as a number, or the raw string a policy
	// supplied when it was not an integer.
	ErrorCode  any    `json:"errorCode,omitempty"`
	ResultType string `json:"resultType,omitempty"`
	ServerInfo any    `json:"serverInfo,omitempty"`
}

// TrafficLogGraphQL identifies the GraphQL operation of a GraphQLApi request. Only
// structural identifiers: never the query document, variable values or variable names.
type TrafficLogGraphQL struct {
	// OperationName is the client-supplied operation name, emitted only when it is a
	// GraphQL Name (/[_A-Za-z][_0-9A-Za-z]*/), so free text cannot ride in it.
	OperationName string `json:"operationName,omitempty"`
	// OperationType is query, mutation or subscription, derived from the document.
	OperationType string `json:"operationType,omitempty"`
	// RequestType separates schema introspection from operation invocations.
	RequestType string `json:"requestType,omitempty"`
	IsBatched   *bool  `json:"isBatched,omitempty"`
	// IsError reports a GraphQL-level error in the response (delivered inside a 200).
	IsError *bool `json:"isError,omitempty"`
}

// TrafficLogSubscription identifies the subscription a request was admitted under, from
// the identifiers subscription-validation records. Opaque identifiers and labels only —
// the subscription token is never part of it.
type TrafficLogSubscription struct {
	// BillingSubscriptionID and BillingCustomerID are the external billing system's
	// opaque identifiers (the management API documents them as billing identifiers for
	// analytics tracking).
	BillingSubscriptionID string `json:"billingSubscriptionId,omitempty"`
	BillingCustomerID     string `json:"billingCustomerId,omitempty"`
	PlanName              string `json:"planName,omitempty"`
	Status                string `json:"status,omitempty"`
}

// TrafficLogGuardrail records a guardrail intervention.
type TrafficLogGuardrail struct {
	Hit  bool   `json:"hit"`
	Name string `json:"name,omitempty"`
}

// TrafficLogDeniedBy names the policy that denied the request.
type TrafficLogDeniedBy struct {
	Policy  string `json:"policy,omitempty"`
	Version string `json:"version,omitempty"`
	Phase   string `json:"phase,omitempty"`
}

// TrafficLogDecision is the engine's own attribution of a request it ended.
type TrafficLogDecision struct {
	TerminalReason string              `json:"terminalReason,omitempty"`
	DeniedBy       *TrafficLogDeniedBy `json:"deniedBy,omitempty"`
}

// newTrafficLogGateway returns nil when no identity is configured, so the block is
// omitted entirely.
func newTrafficLogGateway(id, organization, environment string) *TrafficLogGateway {
	gw := TrafficLogGateway{ID: id, Organization: organization, Environment: environment}
	if gw == (TrafficLogGateway{}) {
		return nil
	}
	return &gw
}

// propString returns the string property at key, or "".
func propString(props map[string]interface{}, key string) string {
	s, _ := props[key].(string)
	return s
}

// splitAuthAudience and splitAuthScopes undo the collector's encodings (audience
// comma-joined, scopes space-joined). Shared with the global properties' auth.*
// variables so both read one format.
func splitAuthAudience(raw string) []string {
	if raw == "" {
		return nil
	}
	return strings.Split(raw, ",")
}

func splitAuthScopes(raw string) []string {
	if raw == "" {
		return nil
	}
	return strings.Split(raw, " ")
}

// authContextAuthenticated reports whether the event carries an authenticated
// identity. The collector (and the kernel, on a denial) stamps the auth-context keys
// only for an authenticated layer, and always stamps x-wso2-auth-authorized with them;
// a layer without a subject — api-key-auth sets none — is still authenticated. Shared
// with the global properties' auth.authenticated so both agree.
func authContextAuthenticated(props map[string]interface{}) bool {
	return propString(props, dto.PropKeyAuthUserID) != "" || propString(props, dto.PropKeyAuthAuthorized) != ""
}

// buildAuthBlock maps the auth-context properties onto TrafficLogAuth, emitting only
// the claims named in allowedClaims. Nil when none is present.
// authTypeMTLS is mtls-auth's auth type. Its credential id is the client certificate's
// SHA-256 thumbprint, so that layer's clientId is protected like a token fingerprint.
const authTypeMTLS = "mtls"

// protectTokenID keeps credential fingerprints out of the log. It is applied to the
// token id and the credential id (auth.tokenId / auth.clientId). A value that is a
// SHA-256 hex digest is the unsalted hash of a credential — of a raw key or opaque token
// (api-key-auth, opaque tokens; the value a key store keeps as its verifier), or of a
// client certificate (mtls-auth's CredentialID thumbprint) — so it is replaced by
// "hmac-sha256:" + hex(HMAC-SHA256(key, id)), or dropped when no key is configured.
// Any other id (a JWT jti) is a token identifier, not a credential, and passes through.
func protectTokenID(id string, key []byte) string {
	if !isSHA256Hex(id) {
		return id
	}
	if len(key) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(strings.ToLower(id)))
	return "hmac-sha256:" + hex.EncodeToString(mac.Sum(nil))
}

// isSHA256Hex reports whether s is exactly 64 hexadecimal characters.
func isSHA256Hex(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func buildAuthBlock(props map[string]interface{}, allowedClaims map[string]bool) *TrafficLogAuth {
	a := &TrafficLogAuth{
		Subject:  propString(props, dto.PropKeyAuthUserID),
		Type:     propString(props, dto.PropKeyAuthType),
		Issuer:   propString(props, dto.PropKeyAuthIssuer),
		ClientID: propString(props, dto.PropKeyAuthCredentialID),
		TokenID:  propString(props, dto.PropKeyAuthTokenID),
		Audience: splitAuthAudience(propString(props, dto.PropKeyAuthAudience)),
		Scopes:   splitAuthScopes(propString(props, dto.PropKeyAuthScopes)),
		Claims:   decodeAuthClaims(propString(props, dto.PropKeyAuthProperties), allowedClaims),
	}
	if authContextAuthenticated(props) {
		authenticated := true
		a.Authenticated = &authenticated
	}
	if raw := propString(props, dto.PropKeyAuthAuthorized); raw != "" {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			a.Authorized = &parsed
		}
	}
	if a.Subject == "" && a.Type == "" && a.Issuer == "" && a.ClientID == "" && a.TokenID == "" &&
		len(a.Audience) == 0 && len(a.Scopes) == 0 && len(a.Claims) == 0 && a.Authorized == nil &&
		a.Authenticated == nil {
		return nil
	}
	return a
}

// decodeAuthClaims decodes the JSON-encoded AuthContext.Properties and keeps only the
// claims named in allowed (claims are personal data; nothing is emitted unless the
// operator listed it). The collector marshals a map[string]string, so every value is a
// string, and auth policies flatten a structured claim (an object or array, e.g. the
// RFC 8693 act chain or groups) into a JSON string; such a value is decoded back so it
// stays addressable (act.sub, act.act.sub). A value that already arrives decoded is
// kept as-is. Malformed input yields no claims.
func decodeAuthClaims(raw string, allowed map[string]bool) map[string]any {
	if raw == "" || len(allowed) == 0 {
		return nil
	}
	var claims map[string]any
	if err := json.Unmarshal([]byte(raw), &claims); err != nil {
		slog.Debug("traffic log: failed to parse auth properties metadata", "error", err)
		return nil
	}
	out := make(map[string]any, len(allowed))
	for name, value := range claims {
		if !allowed[name] {
			continue
		}
		if str, ok := value.(string); ok {
			if trimmed := strings.TrimSpace(str); strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
				var decoded any
				if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
					value = decoded
				}
			}
		}
		out[name] = value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// buildAIBlock maps the collector's aiMetadata/aiTokenUsage/requestModel properties and
// the model gateway facts. Emitted when aiMetadata or the model gateway facts are present
// — the latter alone for a model endpoint request that failed before a usage was read,
// so the record still names the Model and provider that were selected. The token-usage
// hour is not carried.
func buildAIBlock(props map[string]interface{}) *TrafficLogAI {
	var meta *dto.AIMetadata
	switch v := props[aiMetadataProperty].(type) {
	case dto.AIMetadata:
		meta = &v
	case *dto.AIMetadata:
		meta = v
	}
	model, _ := props[modelAnalyticsProperty].(map[string]interface{})
	if meta == nil && model == nil {
		// Most requests are not LLM calls; allocate nothing for them.
		return nil
	}
	ai := &TrafficLogAI{RequestModel: propString(props, constants.RequestModelPropertyKey)}
	if model != nil {
		str := func(key string) string { s, _ := model[key].(string); return s }
		ai.ModelHandle = str("handle")
		ai.ModelName = str("name")
		ai.ModelTarget = str("target")
		ai.ProviderHandle = str("providerHandle")
		ai.ProviderTemplate = str("providerTemplate")
	}
	if meta == nil {
		if *ai == (TrafficLogAI{}) {
			return nil
		}
		return ai
	}
	ai.Provider = meta.VendorName
	ai.ProviderVersion = meta.VendorVersion
	ai.Model = meta.Model
	ai.Cost = meta.LLMCost
	var usage *dto.AITokenUsage
	switch v := props[aiTokenUsageProperty].(type) {
	case dto.AITokenUsage:
		usage = &v
	case *dto.AITokenUsage:
		usage = v
	}
	if usage != nil {
		ai.PromptTokens = usage.PromptToken
		ai.CompletionTokens = usage.CompletionToken
		ai.TotalTokens = usage.TotalToken
	}
	return ai
}

// buildMCPBlock maps the flattened mcpAnalytics map (McpRequestAnalyticsProperties and
// McpResponseAnalyticsProperties merged, plus sessionId). Nil when nothing is present.
func buildMCPBlock(props map[string]interface{}) *TrafficLogMCP {
	m, ok := props[mcpAnalyticsProperty].(map[string]interface{})
	if !ok || len(m) == 0 {
		return nil
	}
	// The collector falls back to the raw strings when a policy's MCP properties did
	// not parse; they have no fixed shape, so they are not mapped into the block.
	if _, raw := m["mcp_request_properties"]; raw {
		slog.Debug("traffic log: unparsed MCP request properties not mapped to the mcp block")
	}
	if _, raw := m["mcp_response_properties"]; raw {
		slog.Debug("traffic log: unparsed MCP response properties not mapped to the mcp block")
	}
	str := func(key string) string { s, _ := m[key].(string); return s }
	mcp := &TrafficLogMCP{
		Method:      str("jsonRpcMethod"),
		ID:          str("jsonRpcId"),
		Capability:  str("capability"),
		Name:        str("capabilityName"),
		ResourceURI: str("resourceUri"),
		SessionID:   str("sessionId"),
		ResultType:  str("resultType"),
		ErrorCode:   m["errorCode"],
		ServerInfo:  m["serverInfo"],
	}
	if b, ok := m["isError"].(bool); ok {
		mcp.IsError = &b
	}
	if ci, ok := m["clientInfo"].(map[string]interface{}); ok {
		info := TrafficLogMCPClientInfo{}
		info.RequestedProtocolVersion, _ = ci["requestedProtocolVersion"].(string)
		info.Name, _ = ci["name"].(string)
		info.Version, _ = ci["version"].(string)
		if info != (TrafficLogMCPClientInfo{}) {
			mcp.ClientInfo = &info
		}
	}
	if mcp.Method == "" && mcp.ID == "" && mcp.Capability == "" && mcp.Name == "" && mcp.ResourceURI == "" &&
		mcp.SessionID == "" && mcp.ResultType == "" && mcp.ErrorCode == nil && mcp.ServerInfo == nil &&
		mcp.IsError == nil && mcp.ClientInfo == nil {
		return nil
	}
	return mcp
}

// buildA2ABlock returns the collector's typed A2A dimensions as-is.
func buildA2ABlock(props map[string]interface{}) *dto.A2AAnalytics {
	a2a, _ := props[a2aAnalyticsProperty].(*dto.A2AAnalytics)
	return a2a
}

// buildGuardrailBlock is emitted only when a guardrail was hit or named.
func buildGuardrailBlock(props map[string]interface{}) *TrafficLogGuardrail {
	hit, _ := props[constants.GuardrailHitMetadataKey].(bool)
	name := propString(props, constants.GuardrailNameMetadataKey)
	if !hit && name == "" {
		return nil
	}
	return &TrafficLogGuardrail{Hit: hit, Name: name}
}

// buildDecisionBlock maps the kernel's terminal-reason and denied-by stamps. deniedBy
// is emitted only for a policy_denied outcome: the kernel writes it only then, and a
// stray value on any other line is not an engine fact.
func buildDecisionBlock(props map[string]interface{}) *TrafficLogDecision {
	d := &TrafficLogDecision{TerminalReason: propString(props, dto.PropKeyTerminalReason)}
	if d.TerminalReason != constants.TerminalReasonPolicyDenied {
		if d.TerminalReason == "" {
			return nil
		}
		return d
	}
	deniedBy := TrafficLogDeniedBy{
		Policy:  propString(props, dto.PropKeyDeniedByPolicy),
		Version: propString(props, dto.PropKeyDeniedByPolicyVersion),
		Phase:   propString(props, dto.PropKeyDeniedPhase),
	}
	if deniedBy != (TrafficLogDeniedBy{}) {
		d.DeniedBy = &deniedBy
	}
	return d
}

// Fault sources (policy.FaultSource* in the SDK) a derived deniedBy may come from. A
// backend, router or noRoute failure is not a policy's refusal even if a policy name were
// present, so only the gateway's own failures — or a fault that reported no source — qualify.
const (
	faultSourceGateway = "gateway"
)

// faultPhaseToDeniedPhase maps dto.Error.PolicyPhase — FaultContext.PolicyPhase, one of the
// SDK's policy.PolicyPhase* values — onto the decision.deniedBy.phase vocabulary the kernel
// stamps (kernel.DeniedPhase*). The four phases a policy can be attributed in are spelled
// identically in both. response_body_stream has no fault-flow counterpart: a mid-stream
// failure attributes no policy and names no phase, so it is never derived. Any value not
// listed is left out of the derived block rather than guessed at.
var faultPhaseToDeniedPhase = map[string]string{
	"request_headers":  "request_headers",
	"request_body":     "request_body",
	"response_headers": "response_headers",
	"response_body":    "response_body",
}

// guardrailFromFault derives the guardrail block from the fault flow's error object. The
// error carries a guardrail only when a guardrail's intervention is what failed the
// request, so hit is true; the name is the intervening guardrail's, when it reported one.
// Action and reason stay on the error object, where they already are. Nil when the error
// describes no guardrail.
func guardrailFromFault(e *dto.Error) *TrafficLogGuardrail {
	if e == nil || e.Guardrail == nil {
		return nil
	}
	return &TrafficLogGuardrail{Hit: true, Name: e.Guardrail.Name}
}

// deniedByFromFault derives decision.deniedBy from the fault flow's error object, and only
// for a policy denial: the error names the policy that produced the failure (Policy is
// empty for an infrastructure failure, by the SDK's contract) and the failure is the
// gateway's own rather than a backend's, router's or unmatched route's. The phase is
// mapped through faultPhaseToDeniedPhase and omitted when it does not map. The error object
// has no policy version, so none is derived.
//
// The fault chain also names a policy that merely relabelled a failure, or that declared
// a fault on a response it let through (upstream's isFaultResponse is status >= 400 OR a
// declared fault). Neither is a denial, so a policy is named as the denier only when the
// response it produced is an error (errorCode >= 400) and the response it replaced was not
// already one (originalStatus absent or below 400): a backend 500 relabelled to 502 keeps
// originalStatus 500, and a declared fault on a 200 keeps errorCode 200.
func deniedByFromFault(e *dto.Error) *TrafficLogDeniedBy {
	if e == nil || e.Policy == "" {
		return nil
	}
	if e.Source != "" && e.Source != faultSourceGateway {
		return nil
	}
	if e.ErrorCode < 400 || e.OriginalStatus >= 400 {
		return nil
	}
	return &TrafficLogDeniedBy{Policy: e.Policy, Phase: faultPhaseToDeniedPhase[e.PolicyPhase]}
}

// reconcileFaultAttribution fills the decision and guardrail blocks from the fault flow's
// error object where the engine's own attribution is missing. Precedence, highest first:
//
//  1. The kernel-stamped facts (x-wso2-terminal-reason, x-wso2-denied-by-*, and the
//     guardrail keys a guardrail policy reports) are authoritative. When present they are
//     kept as-is, even where the error object disagrees — the kernel recorded what the
//     engine did, while the error is what the fault chain reported afterwards.
//  2. Only where they are absent — a failure that never passed through the kernel's
//     short-circuit attribution, such as a response guardrail that rejected by overriding
//     the status, which reaches the fault chain as an outgoing response — is the error
//     object consulted: guardrail{hit,name} from error.guardrail, and decision.deniedBy
//     {policy,phase} from error.policy/error.policyPhase for a policy denial (see
//     deniedByFromFault). A derived decision carries no terminalReason: the engine did not
//     state one, and a status override is not the same outcome as an ImmediateResponse
//     denial, so none is invented.
//  3. The error object itself is never modified: it is shared read-only by every publisher.
//
// A decision the kernel stamped as policy_denied without naming the policy (it found no
// ImmediateResponse result to attribute) counts as absent for deniedBy only; its
// terminalReason is kept.
func reconcileFaultAttribution(tl *TrafficLogEvent, e *dto.Error) {
	if e == nil {
		return
	}
	if tl.Guardrail == nil {
		tl.Guardrail = guardrailFromFault(e)
	}
	missingDeniedBy := tl.Decision == nil ||
		(tl.Decision.TerminalReason == constants.TerminalReasonPolicyDenied && tl.Decision.DeniedBy == nil)
	if !missingDeniedBy {
		return
	}
	if deniedBy := deniedByFromFault(e); deniedBy != nil {
		if tl.Decision == nil {
			tl.Decision = &TrafficLogDecision{}
		}
		tl.Decision.DeniedBy = deniedBy
	}
}

// maxGraphQLOperationName bounds operationName on the line: a Name is an identifier, and
// anything longer is more likely data than a name.
const maxGraphQLOperationName = 128

// isGraphQLName reports whether s is a GraphQL Name ([_A-Za-z][_0-9A-Za-z]*) of at most
// maxGraphQLOperationName bytes.
func isGraphQLName(s string) bool {
	if s == "" || len(s) > maxGraphQLOperationName {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// graphqlOperationTypes and graphqlRequestTypes are the closed sets the collector emits;
// anything else is not carried.
var (
	graphqlOperationTypes = map[string]bool{"query": true, "mutation": true, "subscription": true}
	graphqlRequestTypes   = map[string]bool{"introspection": true, "operation": true}
)

// buildGraphQLBlock maps the collector's graphqlAnalytics property onto the graphql block,
// keeping only identifiers. Nil when none is present. The raw-string fallbacks
// prepareAnalyticEvent keeps for properties that did not parse are never carried.
func buildGraphQLBlock(props map[string]interface{}) *TrafficLogGraphQL {
	m, ok := props[graphqlAnalyticsProperty].(map[string]interface{})
	if !ok || len(m) == 0 {
		return nil
	}
	str := func(key string) string { s, _ := m[key].(string); return s }
	g := &TrafficLogGraphQL{}
	if name := str("operationName"); isGraphQLName(name) {
		g.OperationName = name
	}
	if t := strings.ToLower(str("operationType")); graphqlOperationTypes[t] {
		g.OperationType = t
	}
	if t := str("requestType"); graphqlRequestTypes[t] {
		g.RequestType = t
	}
	if b, ok := m["isBatched"].(bool); ok && b {
		g.IsBatched = &b
	}
	if b, ok := m["isError"].(bool); ok {
		g.IsError = &b
	}
	if *g == (TrafficLogGraphQL{}) {
		return nil
	}
	return g
}

// buildSubscriptionBlock maps Event.Subscription. prepareAnalyticEvent always sets an
// (often all-empty) Subscription, so the block is nil unless one field is present.
func buildSubscriptionBlock(sub *dto.Subscription) *TrafficLogSubscription {
	if sub == nil {
		return nil
	}
	s := TrafficLogSubscription{
		BillingSubscriptionID: sub.BillingSubscriptionID,
		BillingCustomerID:     sub.BillingCustomerID,
		PlanName:              sub.PlanName,
		Status:                sub.Status,
	}
	if s == (TrafficLogSubscription{}) {
		return nil
	}
	return &s
}
