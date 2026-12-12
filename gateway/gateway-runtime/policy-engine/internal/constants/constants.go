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

package constants

const (
	ExtProcFilterName = "api_platform.policy_engine.envoy.filters.http.ext_proc"
	ExtProcFilter     = "envoy.filters.http.ext_proc"

	// Connection-level ext_proc attributes carrying the mTLS verdict and peer
	// certificate, read from req.Attributes[ExtProcFilter].Fields. The strings
	// must match the controller's copies exactly: the modules share no type.
	ExtProcAttrConnectionMTLS                   = "connection.mtls"
	ExtProcAttrConnectionPeerCertificate        = "connection.peer_certificate"
	ExtProcAttrConnectionPeerCertificateDigest  = "connection.sha256_peer_certificate_digest"
	ExtProcAttrConnectionSubjectPeerCertificate = "connection.subject_peer_certificate"
	ExtProcAttrConnectionURISANPeerCertificate  = "connection.uri_san_peer_certificate"
	ExtProcAttrConnectionDNSSANPeerCertificate  = "connection.dns_san_peer_certificate"
	ExtProcAttrConnectionTLSVersion             = "connection.tls_version"
	ExtProcAttrConnectionRequestedServerName    = "connection.requested_server_name"
	ExtProcAttrConnectionPeerCertificateValid   = "connection.peer_certificate_valid"

	// ExtProcAttrSourceAddress is the client address Envoy resolved ("ip:port"), honouring the
	// listener's X-Forwarded-For trust settings. Must match the controller's copy.
	ExtProcAttrSourceAddress = "source.address"

	// Dynamic metadata key for target upstream/cluster routing
	// Used by policies to dynamically select which upstream definition to route to
	TargetUpstreamNameKey = "target_upstream_name"

	// Dynamic metadata key for the full cluster name (with prefix)
	// This is read by Lua filter to set the x-target-upstream header
	TargetUpstreamClusterKey = "target_upstream_cluster"

	// Header name for target upstream cluster routing
	// This header is set by the policy engine when UpstreamName is used
	// Envoy routes configured with cluster_header will read this to determine the target cluster
	TargetUpstreamHeader = "x-target-upstream"

	// UpstreamDefinitionClusterPrefix is the prefix used for clusters created from upstreamDefinitions
	// Must match the gateway-controller constant
	UpstreamDefinitionClusterPrefix = "upstream_"

	// CurrentUpstreamKey is the dynamic metadata key for the request's current effective
	// upstream (an UpstreamInfo object: cluster_name/url/base_path). Always present —
	// starts as the route's compiled-in default and is overwritten in place whenever a
	// dynamic-routing policy (UpstreamName) redirects the request, so
	// downstream consumers (Lua filter, analytics, response-phase processing) always see
	// the request's actual destination.
	CurrentUpstreamKey = "current_upstream"

	// Policy Engine Socket Path (matches gateway-controller constant)
	DefaultPolicyEngineSocketPath = "/var/run/api-platform/policy-engine.sock"

	// Gateway Analytics Socket Path (matches gateway-controller constant)
	DefaultALSSocketPath = "/var/run/api-platform/gateway-analytics.sock"

	// ALS Log Name (matches gateway-controller constant)
	DefaultALSLogName = "envoy_access_log"

	// xDS Client Constants
	// NodeID identifies this policy engine instance to the xDS server
	XDSNodeID = "policy-engine"
	// Cluster identifies the cluster this policy engine belongs to
	XDSCluster = "policy-engine-cluster"

	// NodeMetaResolutionProtocolVersion is the Node.Metadata key carrying the
	// operation-resolution protocol version this runtime implements. The control
	// plane reads it to decide whether this runtime can be sent routes that need
	// request-time operation resolution.
	NodeMetaResolutionProtocolVersion = "resolution_protocol_version"
	// NodeMetaSupportedResolvers is the Node.Metadata key carrying the sorted list
	// of operation resolvers registered in this runtime.
	NodeMetaSupportedResolvers = "supported_resolvers"

	// Tracing Span Names
	SpanExternalProcessingProcess = "external_processing.process"
	SpanProcessRequestHeaders     = "external_processing.process_request_headers"
	SpanProcessRequestBody        = "external_processing.process_request_body"
	SpanProcessResponseHeaders    = "external_processing.process_response_headers"
	SpanProcessResponseBody       = "external_processing.process_response_body"
	SpanPolicyRequestFormat       = "policy.request.%s"
	SpanPolicyResponseFormat      = "policy.response.%s"

	// Tracing Attributes
	AttrRouteName                 = "route_name"
	AttrAPIName                   = "api_name"
	AttrAPIVersion                = "api_version"
	AttrAPIContext                = "api_context"
	AttrOperationPath             = "operation_path"
	AttrPolicyCount               = "policy_count"
	AttrError                     = "error"
	AttrErrorReasonNoContext      = "no_execution_context"
	AttrPolicyName                = "policy.name"
	AttrPolicyVersion             = "policy.version"
	AttrPolicyEnabled             = "policy.enabled"
	AttrPolicySkipped             = "policy.skipped"
	AttrSkipReason                = "skip.reason"
	AttrSkipReasonConditionNotMet = "condition_not_met"
	AttrPolicyExecutionTimeNS     = "policy.execution_time_ns"
	AttrPolicyShortCircuit        = "policy.short_circuit"
	AttrResolverName              = "resolver.name"
	AttrPolicyChainKey            = "policy_chain_key"
	AttrResolvedOperation         = "resolver.operation"

	// Attributes describing a request the engine refused before binding a chain.
	//
	// AttrResolutionPhase names *what was being checked* rather than which ext_proc
	// callback it happened on: a body-resolved route runs operation resolution at
	// the request-body callback and a bodyless one runs it at the header callback,
	// and both are the same check with the same meaning.
	AttrResolutionPhase = "resolution.phase"
	// AttrResolutionFailureReason is the resolver's own bounded classification. It
	// is safe on a span and as a metric label; the caller-supplied value that
	// provoked it is not, and never appears on either.
	AttrResolutionFailureReason = "resolution.failure_reason"

	// Values for AttrResolutionPhase.
	//
	// ResolutionPhaseHeaders is the header-only validation a prepared resolver may
	// run before anything is bound or buffered — the A2A request protocol version is
	// the one that exists today. ResolutionPhaseOperation is the selection of the
	// logical operation, and therefore of the chain.
	ResolutionPhaseHeaders   = "headers"
	ResolutionPhaseOperation = "operation"

	// Terminal-outcome attributes. The status code itself is recorded under the
	// OTel semantic-convention key http.response.status_code by
	// tracing.RecordHTTPOutcome; these two are policy-engine specific.
	AttrTerminalReason  = "terminal.reason"
	AttrTerminalErrorID = "terminal.error_id"

	// Values for AttrTerminalReason. A 4xx keeps span status Unset, so these are
	// the tag that keeps denials queryable.
	TerminalReasonUpstream             = "upstream_response"      // pass-through with no policy status override; status came from the backend unmodified. The one reason exempt from the Error span status — see tracing.upstreamFaultReasons.
	TerminalReasonPolicyStatusOverride = "policy_status_override" // a response-body policy set DownstreamResponseModifications.StatusCode
	TerminalReasonPolicyDenied         = "policy_denied"          // a policy returned an ImmediateResponse refusing the request (>= 400)
	TerminalReasonPolicyError          = "policy_error"           // handlePolicyError generated a 500
	TerminalReasonPayloadTooLarge      = "payload_too_large"      // handlePayloadTooLarge generated a 413
	TerminalReasonNoPolicyChain        = "no_policy_chain"        // route resolved but no chain registered
	TerminalReasonUnknownMessageType   = "unknown_message_type"   // unrecognised ext_proc message
	TerminalReasonProcessingFailed     = "processing_failed"      // a phase returned a fatal (stream-ending) error with no ImmediateResponse to classify
	TerminalReasonUnsupportedEncoding  = "unsupported_encoding"   // Content-Encoding the kernel cannot round-trip, on a body the policy chain requires

	// TerminalReasonPolicyAnswered marks a request a policy answered itself with a
	// non-denial status, rather than refusing it: the request stopped at the
	// gateway because that is the feature, not because it was rejected.
	//
	// A managed Agent Card is the case that exists today — the A2A system policy
	// serves the card body with a 200, or a 304 when the client's If-None-Match
	// still matches. Both share the short-circuit mechanism with an auth denial
	// and are otherwise indistinguishable from one, so without this reason every
	// card fetch is filed under TerminalReasonPolicyDenied and a success-rate
	// dashboard counts discovery traffic as gateway rejections — an Agent then
	// looks broken in proportion to how often its card is read.
	//
	// The two are split by status rather than by a flag a policy sets, so the
	// classification comes from what actually goes on the wire and no policy can
	// describe its own refusal as an answer.
	TerminalReasonPolicyAnswered = "policy_answered"

	// TerminalReasonResolutionFailed marks a request whose logical operation could not
	// be resolved to a policy chain. It exists because the status alone cannot identify
	// one — an unknown-operation failure is an HTTP 404 just like an Envoy route miss.
	TerminalReasonResolutionFailed = "resolution_failed"

	// TerminalReasonA2AVersionRejected marks a request refused because of the A2A
	// protocol version it stated — absent, malformed, contradictory, or a version
	// this Agent does not expose.
	//
	// Separated from TerminalReasonResolutionFailed because the two say different
	// things about the caller and want different answers. A resolution failure means
	// the client asked for an operation that does not exist or sent a payload that
	// did not parse; this means the client is speaking a different protocol version,
	// and the fix is a header, not a payload. Keeping them apart is what lets an
	// operator see a fleet of clients that never adopted the version requirement as
	// its own signal rather than as a rise in malformed requests.
	//
	// The resolver's bounded failure kind (invalid-parameter,
	// conflicting-parameter, version-not-supported) is retained alongside it on the
	// span and the metric, so the reason stays closed while the detail survives.
	TerminalReasonA2AVersionRejected = "a2a-version-rejected"

	// Analytics metadata and property keys shared across packages.
	GuardrailHitMetadataKey  = "isGuardrailHit"
	GuardrailNameMetadataKey = "guardrailName"
	LLMCostMetadataKey       = "x-llm-cost"
	LLMCostPropertyKey       = "llmCost"
	RequestModelPropertyKey  = "requestModel" // Holds the model named in the request
	RequestPathPropertyKey   = "requestPath"  // Holds the concrete request path, query string removed.
)

// The authorization decision on a request, as the engine records it in SharedContext.Metadata
// (readable in the traffic log as $ctx:metadata['authorization_decision']) and copies into
// analytics_data under the matching AuthorizationAnalytics key. One request can carry several
// decisions: the single-value keys hold the last one, and each decision replaces all of them;
// AuthorizationDecisionsMetadataKey holds every one, in order, as a JSON array.
const (
	AuthorizationDecisionMetadataKey      = "authorization_decision"       // allow | deny | challenge
	AuthorizationReasonMetadataKey        = "authorization_reason"         // closed reason code
	AuthorizationPolicyMetadataKey        = "authorization_policy"         // policy name
	AuthorizationPolicyVersionMetadataKey = "authorization_policy_version" // version of the implementation that ran
	// AuthorizationDecisionsMetadataKey is a JSON array of every decision made on the request,
	// oldest first: [{"policy","policy_version","decision","reason","details"}].
	AuthorizationDecisionsMetadataKey = "authorization_decisions"
	// AuthorizationDecisionsOmittedMetadataKey counts the decisions left out of that list
	// because the list or a policy's per-invocation limit was full. Absent when none was.
	AuthorizationDecisionsOmittedMetadataKey = "authorization_decisions_omitted"
)

// AuthorizationAnalyticsKeys maps each decision metadata key to its analytics_data key.
var AuthorizationAnalyticsKeys = map[string]string{
	AuthorizationDecisionMetadataKey:         "x-wso2-authorization-decision",
	AuthorizationReasonMetadataKey:           "x-wso2-authorization-reason",
	AuthorizationPolicyMetadataKey:           "x-wso2-authorization-policy",
	AuthorizationPolicyVersionMetadataKey:    "x-wso2-authorization-policy-version",
	AuthorizationDecisionsMetadataKey:        "x-wso2-authorization-decisions",
	AuthorizationDecisionsOmittedMetadataKey: "x-wso2-authorization-decisions-omitted",
}
