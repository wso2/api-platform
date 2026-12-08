/*
 *  Copyright (c) 2025, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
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

package dto

import "time"

// Property keys written into Event.Properties by the analytics pipeline and read
// back by publishers (e.g. the Log publisher's masking and field-projection paths).
// Both sides must use these constants so a rename stays in one place.
const (
	// PropKeyRequestHeaders / PropKeyResponseHeaders hold captured headers under
	// EITHER of two shapes, and every reader must accept both (see
	// internal/analytics/publishers/log.go's headersFromEventProperty):
	//   - map[string]string: the correlation-store-hit path (internal/analytics/
	//     correlation) -- already typed, no decoding needed.
	//   - string: the metadata-decode fallback path (no store hit) -- a
	//     JSON-encoded object, decoded via parseHeadersFromString.
	PropKeyRequestHeaders  = "requestHeaders"
	PropKeyResponseHeaders = "responseHeaders"
	PropKeyRequestPayload  = "request_payload"
	PropKeyResponsePayload = "response_payload"

	// PropKeyAIUsage holds a dto.AIUsage for LLM events.
	PropKeyAIUsage = "aiUsage"

	// Auth-context property keys. Populated generically (auth-type-agnostic) by the
	// collector system policy (gateway/system-policies/analytics, a separate Go module —
	// hence the matching string literals there rather than a shared Go constant) whenever
	// SharedContext.AuthContext is set by any auth policy, so these are available
	// regardless of jwt-auth/opaque-token-auth/api-key-auth/etc. Key names match the raw
	// analytics metadata 1:1 (no case translation, unlike PropKeyRequestHeaders above), so
	// prepareAnalyticEvent copies them straight into Event.Properties. Consumed by the
	// stdout traffic-logging publisher's global "$ctx:auth.*" properties (see
	// internal/analytics/publishers/global_properties.go).
	PropKeyAuthUserID       = "x-wso2-user-id"
	PropKeyAuthType         = "x-wso2-auth-type"
	PropKeyAuthIssuer       = "x-wso2-auth-issuer"
	PropKeyAuthCredentialID = "x-wso2-auth-credential-id"
	PropKeyAuthTokenID      = "x-wso2-auth-token-id"
	PropKeyAuthAudience     = "x-wso2-auth-audience"
	PropKeyAuthScopes       = "x-wso2-auth-scopes"
	PropKeyAuthProperties   = "x-wso2-auth-properties"
	PropKeyAuthAuthorized   = "x-wso2-auth-authorized"

	// PropKeyMetadata carries the JSON-encoded contents of SharedContext.Metadata —
	// a generic map[string]interface{} bag ANY policy (including third-party/Python
	// policies) can write to for inter-policy communication, populated generically
	// (unlike the specific PropKeyAuth* fields above, which mirror the strongly-typed
	// AuthContext) by the collector system policy's populateGenericMetadata. There is
	// no fixed schema: whatever keys a policy happens to write are whatever keys show
	// up here. Consumed by the stdout traffic-logging publisher's global
	// "$ctx:metadata['<key>']" property (see internal/analytics/publishers/global_properties.go).
	PropKeyMetadata = "x-wso2-metadata"

	// PropKeyTerminalReason and the PropKeyDeniedBy* keys carry the engine's own
	// attribution of a request it ended rather than forwarded: why (one of the
	// constants.TerminalReason* values), and for a policy denial which policy, which
	// version, and in which phase ("request_headers"/"request_body"). Stamped by the
	// kernel (kernel.TerminalReasonKey, kernel.DeniedBy*Key) and copied 1:1 into
	// Event.Properties by prepareAnalyticEvent. Absent on a pass-through.
	PropKeyTerminalReason        = "x-wso2-terminal-reason"
	PropKeyDeniedByPolicy        = "x-wso2-denied-by-policy"
	PropKeyDeniedByPolicyVersion = "x-wso2-denied-by-policy-version"
	PropKeyDeniedPhase           = "x-wso2-denied-phase"

	// PropKeyOperationPath carries the matched operation path template (e.g.
	// "/basepath/auth/{channel}") as configured on the API, as opposed to the concrete
	// request path. Consumed by the traffic-logging global "$ctx:request.pathTemplate" property.
	PropKeyOperationPath = "x-wso2-operation-path"

	// Fault metadata keys, written only on the fault path by the collector system policy's
	// OnFault (gateway/system-policies/analytics — a separate Go module, hence the matching
	// string literals here rather than a shared Go constant, exactly as for PropKeyAuth*
	// above).
	//
	// Unlike every other PropKey* in this block, these are TRANSPORT ONLY and never become
	// event properties. The collector reaches the engine over Envoy's dynamic metadata,
	// which is a flat map, so a flat key is the only shape available on that hop;
	// prepareAnalyticEvent reads them and builds the typed Error object instead (see the
	// doc on Error for why a property bag was the wrong home for this).
	//
	// There is deliberately no key for the fault's Description or a guardrail's
	// Assessments: for a guardrail rejection those hold the content the guardrail existed
	// to stop, and an event goes to external publishers.
	PropKeyFaultCode            = "x-wso2-fault-code"
	PropKeyFaultType            = "x-wso2-fault-type"
	PropKeyFaultDirection       = "x-wso2-fault-direction"
	PropKeyFaultMessage         = "x-wso2-fault-message"
	PropKeyFaultPolicy          = "x-wso2-fault-policy"
	PropKeyFaultPolicyPhase     = "x-wso2-fault-policy-phase"
	PropKeyFaultSource          = "x-wso2-fault-source"
	PropKeyFaultStatus          = "x-wso2-fault-status"
	PropKeyFaultOriginalStatus  = "x-wso2-fault-original-status"
	PropKeyFaultGuardrail       = "x-wso2-fault-guardrail"
	PropKeyFaultGuardrailAction = "x-wso2-fault-guardrail-action"
	PropKeyFaultGuardrailReason = "x-wso2-fault-guardrail-reason"
	PropKeyFaultJSONRPCCode     = "x-wso2-fault-jsonrpc-code"
)

// Event represents analytics event data.
type Event struct {
	API               *ExtendedAPI           `json:"api,omitempty" bson:"api"`
	Operation         *Operation             `json:"operation,omitempty" bson:"operation"`
	Target            *Target                `json:"target,omitempty" bson:"target"`
	Application       *Application           `json:"application,omitempty" bson:"application"`
	Subscription      *Subscription          `json:"subscription,omitempty" bson:"subscription"`
	Latencies         *Latencies             `json:"latencies,omitempty" bson:"latencies"`
	MetaInfo          *MetaInfo              `json:"metaInfo,omitempty" bson:"meta_info"`
	Error             *Error                 `json:"error,omitempty" bson:"error"`
	ProxyResponseCode int                    `json:"proxyResponseCode,omitempty" bson:"proxy_response_code"`
	RequestTimestamp  time.Time              `json:"requestTimestamp,omitempty" bson:"request_timestamp"`
	UserAgentHeader   string                 `json:"userAgentHeader,omitempty" bson:"user_agent_header"`
	UserName          string                 `json:"userName,omitempty" bson:"user_name"`
	UserIP            string                 `json:"userIp,omitempty" bson:"user_ip"`
	ErrorType         string                 `json:"errorType,omitempty" bson:"error_type"`
	Properties        map[string]interface{} `json:"properties,omitempty" bson:"properties"`

	// TrafficLogLatencies carries microsecond-precision gateway/backend timings
	// for the stdout traffic-logging publisher. It is computed from the same ALS
	// CommonProperties timepoints as Latencies but at full precision, and is kept
	// separate so Moesif's millisecond units are unaffected. Never serialized
	// (json:"-") and not sent to other publishers.
	TrafficLogLatencies *TrafficLogLatencies `json:"-" bson:"-"`

	// DownstreamPeerIP is the physical TCP peer of the downstream connection (the ALS
	// entry's downstream_direct_remote_address), as opposed to UserIP, which is Envoy's
	// downstream_remote_address and — with use_remote_address unset on the listener —
	// is taken from the caller-settable X-Forwarded-For. Carried for the stdout
	// traffic-logging publisher so the two can be compared. Empty when Envoy did not
	// report it. Never serialized (json:"-") and not sent to other publishers.
	DownstreamPeerIP string `json:"-" bson:"-"`
}

// TrafficLogDirective is the presentation config for the stdout traffic-logging
// publisher, built from [traffic_logging] config (see
// publishers.buildGlobalDirective). A nil flow means that flow was not configured.
type TrafficLogDirective struct {
	Request  *TrafficLogFlow `json:"request,omitempty"`
	Response *TrafficLogFlow `json:"response,omitempty"`
	// Properties holds the resolved global properties (context references already
	// expanded at request time). The Log publisher emits them as a top-level
	// "properties" object on the log line.
	Properties map[string]interface{} `json:"properties,omitempty"`
}

// TrafficLogFlow is the per-flow (request or response) presentation config.
type TrafficLogFlow struct {
	Payload bool `json:"payload"`
	Headers bool `json:"headers"`
}

// TrafficLogFields selects which fields are dropped from the emitted line,
// keeping everything else. Names are top-level keys (e.g. "latencies",
// "requestHeaders") or dotted paths of arbitrary depth into nested JSON objects
// (e.g. "requestHeaders.authorization", "properties.env", or
// "properties.claims.internal_debug" for a nested object produced by a
// properties $ctx: expression that evaluates to a CEL map wholesale).
type TrafficLogFields struct {
	Exclude []string `json:"exclude,omitempty"`
}
