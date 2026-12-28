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

package constants

import (
	"regexp"
	"time"
)

// SecretPlaceholderRe matches {{ secret "handle" }} placeholders embedded in YAML
// or JSON content. The quotes may be JSON-escaped (\") so both forms are matched.
// The handle is in capture group 1.
//
// This is the single canonical definition — use it everywhere secret handles must
// be extracted (on-demand sync, template pre-scan, etc.) to guarantee that
// extraction and rendering can never silently diverge.
var SecretPlaceholderRe = regexp.MustCompile(`\{\{\s*secret\s+\\?"([^"\\]+)\\?"\s*\}\}`)

const (
	PlatformGatewayId = "platform-gateway-id"
	// XDS/Envoy Constants
	TransportSocketPrefix   = "ts"
	LoadBalancerIDKey       = "lb_id"
	TransportSocketMatchKey = "envoy.transport_socket_match"

	// TLS Protocol Versions
	TLSVersion10 = "TLS1_0"
	TLSVersion11 = "TLS1_1"
	TLSVersion12 = "TLS1_2"
	TLSVersion13 = "TLS1_3"

	// ALPN Protocol Names
	ALPNProtocolHTTP2  = "h2"
	ALPNProtocolHTTP11 = "http/1.1"

	// TLS Cipher Configuration
	CipherSuiteSeparator = ","

	// Network Configuration
	HTTPDefaultPort  = uint32(80)
	HTTPSDefaultPort = uint32(443)

	// URL Schemes
	SchemeHTTP  = "http"
	SchemeHTTPS = "https"

	// Localhost
	LocalhostIP = "127.0.0.1"

	// Transport Socket Configuration
	EnvoyTLSTransportSocket = "envoy.transport_sockets.tls"
	DefaultCertificateKey   = "default"
	DefaultMatchID          = "0"

	// Configuration Validation Constants
	MaxReasonableTimeoutMs       = uint32(3600000) // 1 hour in milliseconds
	MaxReasonablePolicyTimeoutMs = uint32(60000)   // 60 seconds in milliseconds

	// MaxReasonableBufferLimitBytes caps the downstream per-connection buffer limit in bytes,
	// preventing unreasonably large values that could lead to resource exhaustion or performance degradation.
	MaxReasonableBufferLimitBytes = uint32(104857600) // 100 MiB

	// MaxReasonableConnectionTimeoutMs caps connection-level timeouts (request, request-headers,etc.),
	// allowing higher values than MaxReasonableTimeoutMs to support long-lived idle connections.
	MaxReasonableConnectionTimeoutMs = uint32(86400000) // 24 hours in milliseconds

	// Cipher Suite Validation
	CipherInvalidChars1 = ";"
	CipherInvalidChars2 = "|"

	// TLS Version Ordering
	TLSVersionOrderTLS10 = 0
	TLSVersionOrderTLS11 = 1
	TLSVersionOrderTLS12 = 2
	TLSVersionOrderTLS13 = 3

	// External Processor (ext_proc) Filter
	ExtProcFilterName                = "api_platform.policy_engine.envoy.filters.http.ext_proc"
	ExtProcConfigType                = "type.googleapis.com/envoy.extensions.filters.http.ext_proc.v3.ExternalProcessor"
	ExtProcMetadataNamespace         = ExtProcFilterName
	ExtProcRouteCacheActionDefault   = "DEFAULT"
	ExtProcRouteCacheActionRetain    = "RETAIN"
	ExtProcRouteCacheActionClear     = "CLEAR"
	ExtProcHeaderModeDefault         = "DEFAULT"
	ExtProcHeaderModeSend            = "SEND"
	ExtProcHeaderModeSkip            = "SKIP"
	ExtProcRequestAttributeRouteName = "xds.route_name"

	// Connection attributes sent to the policy engine so mtls-auth can
	// authenticate the certificate presented on the connection.
	ExtProcRequestAttributeConnectionMTLS                   = "connection.mtls"
	ExtProcRequestAttributeConnectionPeerCertificate        = "connection.peer_certificate"
	ExtProcRequestAttributeConnectionPeerCertificateDigest  = "connection.sha256_peer_certificate_digest"
	ExtProcRequestAttributeConnectionSubjectPeerCertificate = "connection.subject_peer_certificate"
	ExtProcRequestAttributeConnectionURISANPeerCertificate  = "connection.uri_san_peer_certificate"
	ExtProcRequestAttributeConnectionDNSSANPeerCertificate  = "connection.dns_san_peer_certificate"
	ExtProcRequestAttributeConnectionTLSVersion             = "connection.tls_version"
	ExtProcRequestAttributeConnectionRequestedServerName    = "connection.requested_server_name"
	ExtProcRequestAttributeConnectionPeerCertificateValid   = "connection.peer_certificate_valid"
	// ExtProcResponseAttributeCodeDetails carries Envoy's own account of who produced
	// the response: "via_upstream" when the backend answered, and a specific reason
	// ("no_healthy_upstream", "response_timeout",
	// "upstream_reset_before_response_started{connection_failure}") when Envoy
	// generated the response itself. It is the only signal that separates a backend's
	// own 503 from the router's, which no status-code rule can do.
	// Do NOT add "response.flags" here expecting it to work as a coarser alternative.
	// It is empty at the response-headers phase — response flags are finalised at log
	// time, so the same request that reports "UF" in the access log delivers "" over
	// ext_proc. Verified against a running gateway. code_details is the only usable
	// provenance signal on the request path.
	ExtProcResponseAttributeCodeDetails = "response.code_details"

	// Policy Engine
	PolicyEngineClusterName       = "api-platform/policy-engine"
	DefaultPolicyEngineSocketPath = "/var/run/api-platform/policy-engine.sock"

	// GatewayHealthPathPrefix is reserved for the gateway's own readiness/liveness
	// direct-response routes (see GatewayReadyPath/GatewayHealthyPath). No API,
	// LLMProvider, or LLMProxy resource may register a path under this prefix —
	// path validation for those resource kinds must reject it.
	GatewayHealthPathPrefix = "/_gateway-health"
	GatewayReadyPath        = GatewayHealthPathPrefix + "/ready"
	GatewayHealthyPath      = GatewayHealthPathPrefix + "/healthy"

	// GatewayJWKSPath is the gateway JWKS endpoint: the public keys of the
	// gateway signing keys ([signing] in the policy engine), present on every
	// virtual host whatever is deployed. It is reserved exactly — no resource
	// may register this path — but not as a prefix, because /.well-known/ is a
	// shared namespace other gateway routes (Agent Cards, MCP protected
	// resource metadata) legitimately use.
	GatewayJWKSPath = "/.well-known/jwks"

	// GatewayJWKSRouteKey names the JWKS route in both xDS streams: the Envoy
	// route name on every virtual host, and the key of its single policy chain
	// in policy-xDS. One key serves every vhost, because the chain is the same
	// whichever host the request arrived on.
	GatewayJWKSRouteKey = "GET|" + GatewayJWKSPath + "|*"

	// GatewayInternalSinkClusterName is a cluster with no endpoints, the target
	// of gateway routes a policy always answers itself. If the policy engine
	// fails open, such a request gets Envoy's 503 rather than reaching anything.
	GatewayInternalSinkClusterName = "api-platform/gateway-internal-sink"

	// GatewayReadyRouteName and GatewayHealthyRouteName name the Envoy routes for
	// GatewayReadyPath and GatewayHealthyPath. The policy engine recognises health
	// requests by these route names, so they must not change independently of it.
	GatewayReadyRouteName   = "gateway-ready"
	GatewayHealthyRouteName = "gateway-healthy"

	// RBACFilterName is Envoy's RBAC HTTP filter. Every listener carries it with no
	// rules and disabled by default; the gateway health routes enable it per route to
	// admit only router.health.allowed_clients.
	RBACFilterName = "envoy.filters.http.rbac"
	// LuaFilterName is the Lua HTTP filter that applies the path, host and method rewrites
	// the policy engine leaves in ext_proc dynamic metadata. A route that skips the policy
	// engine disables it per route under this name.
	LuaFilterName = "envoy.filters.http.lua"
	// GatewayHealthClientsPolicyName names the RBAC policy on the gateway health routes.
	GatewayHealthClientsPolicyName = "health-clients"

	// gRPC Access Log Service
	GRPCAccessLogClusterName = "apip_als_cluster"
	DefaultALSSocketPath     = "/var/run/api-platform/gateway-analytics.sock"
	DefaultALSLogName        = "envoy_access_log"

	// MCP related constants
	MCP_RESOURCE_PATH          = "/mcp"
	MCP_PRM_RESOURCE_PATH      = "/.well-known/oauth-protected-resource"
	SPEC_VERSION_2025_JUNE     = "2025-06-18"
	SPEC_VERSION_2025_NOVEMBER = "2025-11-25"
	SPEC_VERSION_2026_JULY     = "2026-07-28"

	// Router constants
	BASE_PATH = "/"
	WILD_CARD = "*"
	// VHostGatewayDefault is the sentinel value written by platform-api to indicate that the
	// gateway-controller should resolve and persist its current configured default vhost values.
	VHostGatewayDefault = "_gateway_default_"

	WEBSUBHUB_INTERNAL_CLUSTER_NAME = "WEBSUBHUB_INTERNAL_CLUSTER"

	// Target Upstream Header for dynamic cluster selection
	// This header is set by the policy engine when UpstreamName is used
	// Routes can be configured with cluster_header to read this header and select the target cluster
	TargetUpstreamHeader = "x-target-upstream"

	// InternalLoopbackHeader marks the LLM proxy's internal loopback forward to its provider.
	// The proxy stamps it via a set-headers policy; the analytics system policy reads it on the
	// provider hop so the duplicate provider analytics event can be dropped from Moesif.
	InternalLoopbackHeader = "x-wso2-internal-loopback"

	// UpstreamDefinitionClusterPrefix is the prefix used for clusters created from upstreamDefinitions
	// Cluster names follow the format: upstream_<definition_name>
	UpstreamDefinitionClusterPrefix = "upstream_"

	WEBSUB_PATH                    = "/hub"
	WEBSUB_HUB_INTERNAL_HTTP_PORT  = 8083
	WEBSUB_HUB_INTERNAL_HTTPS_PORT = 8446
	WEBSUB_HUB_DYNAMIC_HTTP_PORT   = 8082
	WEBSUB_HUB_DYNAMIC_HTTPS_PORT  = 8445

	API_KEY_AUTH_POLICY_NAME           = "api-key-auth"
	UPSTREAM_AUTH_APIKEY_POLICY_NAME   = "set-headers"
	UPSTREAM_AUTH_APIKEY_POLICY_PARAMS = "request:\n" +
		"  headers:\n" +
		"    - name: '%s'\n" +
		"      value: '%s'\n"
	UPSTREAM_AUTH_OAUTH2_POLICY_NAME = "oauth2-generator"
	PROXY_HOST__HEADER_POLICY_NAME   = "host-rewrite"
	PROXY_HOST__HEADER_POLICY_PARAMS = "host: '%s'\n"

	ACCESS_CONTROL_DENY_POLICY_NAME = "respond"
	// YAML for default 404 respond policy params
	ACCESS_CONTROL_DENY_POLICY_PARAMS = "statusCode: 404\n" +
		"body: \"{\\\"message\\\": \\\"Resource not found.\\\"}\"\n" +
		"headers:\n" +
		"  - name: Content-Type\n" +
		"    value: application/json\n"

	SET_HEADERS_POLICY_NAME   = "set-headers"
	SET_HEADERS_POLICY_PARAMS = "request:\n" +
		"  headers:\n" +
		"    - name: '%s'\n" +
		"      value: '%s'\n"
	// set-headers request.phase: "body" applies request headers after the request
	// body phase has run (set-headers v1.2.0+).
	SET_HEADERS_REQUEST_PHASE_PARAM = "phase"
	SET_HEADERS_REQUEST_PHASE_BODY  = "body"

	// API Key constants
	APIKeyPrefix = "apip_"
	APIKeyLen    = 32 // Length of the random part of the API key in bytes

	// API Key length constants
	DefaultMinAPIKeyLength = 36
	DefaultMaxAPIKeyLength = 128

	// API Key name and display name length constants
	APIKeyNameMinLength  = 3
	APIKeyNameMaxLength  = 63
	DisplayNameMaxLength = 100

	// HashingAlgorithm constants
	HashingAlgorithmSHA256 = "sha256"

	// System policy constants
	ANALYTICS_SYSTEM_POLICY_NAME    = "wso2_apip_sys_analytics"
	ANALYTICS_SYSTEM_POLICY_VERSION = "v1"

	// A2A_SYSTEM_POLICY_NAME is the in-repo policy that answers the A2A requests
	// the gateway serves itself rather than proxying to the agent behind it
	// (gateway/system-policies/a2a). It serves a managed public Agent Card, and
	// answers the protected (extended) Agent Card operation — requiring an
	// authenticated request, then serving the configured card or forwarding to
	// the upstream. It is named for the protocol so each such concern joins it
	// instead of becoming another policy, another module, and another build-lock
	// line.
	//
	// Unlike the analytics policy it is not a defaultSystemPolicies entry: those
	// inject into every chain and have no route predicate, whereas this is
	// attached per route by the Agent transformer. The shared "wso2_apip_sys_"
	// prefix is what keeps it out of the control-plane gateway manifest
	// (pkg/controlplane/client.go), which is the only enforcement point for
	// "internal, not user-attachable" — a name without it would be published to
	// the control plane as an author-attachable policy.
	A2A_SYSTEM_POLICY_NAME = "wso2_apip_sys_a2a"

	// JWKS_SYSTEM_POLICY_NAME is the in-repo policy that answers the gateway
	// JWKS route (gateway/system-policies/jwks). Like the A2A policy it is
	// attached by the controller, to the one gateway-owned JWKS route, and the
	// "wso2_apip_sys_" prefix keeps it out of the control-plane manifest. The
	// policy module asserts the same literal on its side.
	JWKS_SYSTEM_POLICY_NAME = "wso2_apip_sys_jwks"

	// AI_COST_SYSTEM_POLICY_NAME is the in-repo policy that enforces budgets
	// (gateway/system-policies/ai-cost). Like the A2A policy it is not a
	// defaultSystemPolicies entry: the LLM transform places it on every LLM provider
	// route, after authentication and just before the policy that prices the
	// response, the way llm-cost-based-ratelimit sits. An LLM proxy call reaches its
	// provider's route over the internal loopback, so it is counted there, once. The
	// "choreolabs_apip_sys_" prefix keeps it out of the control-plane manifest (pkg/controlplane/client.go).
	AI_COST_SYSTEM_POLICY_NAME    = "choreolabs_apip_sys_ai_cost"
	AI_COST_SYSTEM_POLICY_VERSION = "v1"

	// BudgetAdmittedHeader carries an LLM proxy route's stamp to the provider route it
	// forwards to, so the request is counted once. Never sent to an LLM provider: the
	// provider route's AI cost policy removes it, and Envoy drops it there too.
	BudgetAdmittedHeader = "x-choreolabs-budget-admitted"

	// LLM_COST_POLICY_NAME prices LLM responses for budgets. Every LLM provider
	// route gets it unless the route already has it or AZURE_LLM_COST_POLICY_NAME.
	LLM_COST_POLICY_NAME       = "llm-cost"
	LLM_COST_POLICY_VERSION    = "v1"
	AZURE_LLM_COST_POLICY_NAME = "azure-llm-cost"

	// SOAP_SYSTEM_POLICY_NAME is the in-repo policy that rewrites the backend's
	// URLs in a SoapApi's service description (gateway/system-policies/soap).
	// Like the A2A policy it is attached per route by the SoapApi transformer —
	// to the GET route that serves ?wsdl — and never by an API author.
	SOAP_SYSTEM_POLICY_NAME = "wso2_apip_sys_soap"

	// SOAP_POLICY_PARAM_* are the parameter names the policy above reads, spelled
	// once on each side like the A2A ones (soap.ParamWSDLRewrite and friends).
	SOAP_POLICY_PARAM_WSDL_REWRITE = "wsdlRewrite"
	SOAP_POLICY_PARAM_GATEWAY_PATH = "gatewayPath"
	SOAP_POLICY_PARAM_UPSTREAM_URL = "upstreamUrl"
	SOAP_POLICY_PARAM_VHOST        = "vhost"
	SOAP_POLICY_PARAM_MAX_BYTES    = "maxResponseBytes"
	// SOAP_POLICY_MIN_MAX_BYTES is the minimum the policy definition declares for
	// maxResponseBytes.
	SOAP_POLICY_MIN_MAX_BYTES uint32 = 1024

	// A2A_POLICY_PARAM_* are the parameter names the policy above reads. Each
	// gateway-answered A2A concern takes a nested block of its own rather than
	// top-level fields, so the two cannot be confused for one another: a chain
	// carries at most one instance per block, and an instance carrying the wrong
	// block would serve the wrong thing on the wrong route.
	//
	// The policy's module cannot import this one, so the names are spelled once
	// on each side (a2a.ParamAgentCard / ParamProtectedAgentCard / ParamContent /
	// ParamETag) and a test on each side asserts the literal.
	A2A_POLICY_PARAM_AGENT_CARD = "agentCard"
	A2A_POLICY_PARAM_CONTENT    = "content"
	A2A_POLICY_PARAM_ETAG       = "etag"

	// A2A_POLICY_PARAM_PROTECTED_AGENT_CARD is the block configuring the
	// protected (extended) Agent Card. It is attached to the canonical
	// GetExtendedAgentCard chain of an Agent with an explicit
	// agentCard.protected block, in either mode, and to nothing else.
	//
	// It sits at the tail of that chain, after everything the author attached, so
	// their own policies decide the request first — the order they configure is
	// theirs, and the gateway adds itself at the end rather than in the middle of
	// it. Whichever of those policies authenticated the caller, and in whichever
	// scope, the instance sees the result.
	//
	// The block is present in both modes and carries content only in managed
	// mode. An empty block means passthrough: require an authenticated request,
	// then forward the operation to the upstream unchanged.
	A2A_POLICY_PARAM_PROTECTED_AGENT_CARD = "protectedAgentCard"

	// A2A_POLICY_PARAM_REWRITE_URLS is the nested block that turns on interface
	// URL rewriting for a *passthrough* card, in either representation. Its
	// presence is what enables rewriting: a card block carrying neither it nor
	// content is plain passthrough, and the response is forwarded untouched.
	//
	// It carries the mapping rather than a bare boolean because the runtime
	// cannot derive it. Rewriting means replacing each advertised interface URL
	// with the gateway endpoint serving that protocol binding, and the gateway's
	// own path for a binding is spec.context joined with that transport's
	// pathPrefix — configuration the policy engine never sees. Sending a boolean
	// and letting the runtime guess would put a second, weaker copy of the route
	// arithmetic in the data plane.
	A2A_POLICY_PARAM_REWRITE_URLS = "rewriteUrls"

	// A2A_POLICY_PARAM_PROTOCOL_VERSION is the A2A protocol version the gateway
	// endpoints in the mapping serve.
	//
	// The runtime matches it against each advertised interface's own
	// protocolVersion, alongside the binding: an Agent's routes are generated for
	// one protocol version, so an endpoint speaks that version and no other, and
	// an interface claiming a different one has no correct gateway URL to be
	// given. It is therefore load-bearing rather than provenance — omitting it
	// leaves the runtime unable to decide what it serves.
	A2A_POLICY_PARAM_PROTOCOL_VERSION = "protocolVersion"

	// A2A_POLICY_PARAM_INTERFACES is the per-binding gateway endpoint mapping:
	// one entry per configured transport, each naming a protocolBinding and the
	// absolute gateway path serving it.
	//
	// Every configured transport is listed, and the runtime selects by binding
	// rather than by position — a card advertises interfaces in whatever order
	// its author wrote them, which has nothing to do with the order transports
	// are configured in.
	A2A_POLICY_PARAM_INTERFACES = "interfaces"

	// A2A_POLICY_PARAM_PROTOCOL_BINDING and A2A_POLICY_PARAM_PATH are the fields
	// of one interface mapping entry. The binding values are the management API's
	// own protocolBinding enum, which is also what an Agent Card's
	// supportedInterfaces[].protocolBinding carries, so the two can be compared
	// without translation.
	A2A_POLICY_PARAM_PROTOCOL_BINDING = "protocolBinding"
	A2A_POLICY_PARAM_PATH             = "path"

	// MODEL_SYSTEM_POLICY_NAME is the in-repo policy that decides and answers the
	// parts of a model endpoint the gateway owns (gateway/system-policies/model):
	// resolving a Model's routing choice to one target and scoping provider
	// metadata around it, answering a request that names no deployed model, and
	// serving the model catalog. Attached by the model endpoint compiler
	// (pkg/transform/model_gateway.go), never by an author; the "wso2_apip_sys_"
	// prefix keeps it out of the control-plane manifest, as for the A2A policy.
	MODEL_SYSTEM_POLICY_NAME = "wso2_apip_sys_model"

	// MODEL_POLICY_PARAM_* are the parameter names the policy above reads, spelled
	// once on each side and asserted by a test on each side, as for the A2A policy.
	// Each job is a block of its own; an instance carries exactly one.
	MODEL_POLICY_PARAM_ROUTE          = "route"
	MODEL_POLICY_PARAM_PROVIDER_SCOPE = "providerScope"
	MODEL_POLICY_PARAM_DISPATCH_ERROR = "dispatchError"
	MODEL_POLICY_PARAM_CATALOG        = "catalog"

	MODEL_POLICY_PARAM_MODEL_HANDLE    = "modelHandle"
	MODEL_POLICY_PARAM_MODEL_NAME      = "modelName"
	MODEL_POLICY_PARAM_SCOPE           = "scope"
	MODEL_POLICY_PARAM_TEMPLATE_HANDLE = "templateHandle"
	MODEL_POLICY_PARAM_PROVIDER_NAME   = "providerName"
	MODEL_POLICY_PARAM_TARGETS         = "targets"
	MODEL_POLICY_PARAM_MODEL_LOCATION  = "modelLocation"

	// MODEL_POLICY_PARAM_FORMAT names the endpoint's inbound format (openai,
	// anthropic, gemini), which decides the shape of every body the policy writes:
	// its errors and the catalog.
	MODEL_POLICY_PARAM_FORMAT = "format"

	// The catalog block lists the Models the endpoint serves; the policy renders
	// them in the endpoint's format and filters them by the caller's key scope.
	MODEL_POLICY_PARAM_CATALOG_MODELS       = "models"
	MODEL_POLICY_PARAM_CATALOG_HANDLE       = "handle"
	MODEL_POLICY_PARAM_CATALOG_NAME         = "name"
	MODEL_POLICY_PARAM_CATALOG_DISPLAY_NAME = "displayName"
	MODEL_POLICY_PARAM_CATALOG_CREATED      = "created"

	MODEL_POLICY_PARAM_TARGET_NAME           = "name"
	MODEL_POLICY_PARAM_TARGET_PROVIDER       = "provider"
	MODEL_POLICY_PARAM_TARGET_UPSTREAM_MODEL = "upstreamModel"
	MODEL_POLICY_PARAM_TARGET_TEMPLATE       = "template"
	MODEL_POLICY_PARAM_TARGET_DISPLAY_NAME   = "providerDisplayName"
	MODEL_POLICY_PARAM_TARGET_ROUTED         = "routed"

	// LLM_MODEL_DISPATCH_RESOLVER_NAME is the policy engine resolver that binds a
	// request on a model endpoint's dispatch routes to its Model's chain, reading
	// the model where the endpoint's inbound template says (policy-engine
	// internal/resolver/llm_model.go). LLM_MODEL_DISPATCH_ERROR_OPERATION is the
	// reserved chain a request binds to when it names no deployed model; it cannot
	// collide with a Model, whose handle is a metadata name and cannot contain "_".
	//
	// A model endpoint's routes also carry a per-route error format, its inbound
	// format's name (pkg/modelgateway/inbound), so every gateway error on them is
	// answered in the shape its clients parse. Set per route rather than per kind,
	// so no LLM proxy's error bodies change.
	LLM_MODEL_DISPATCH_RESOLVER_NAME   = "llm-model-dispatch"
	LLM_MODEL_DISPATCH_ERROR_OPERATION = "__dispatch__"

	// ResilienceDurationPattern is the single source of truth for the format of resilience
	// timeout strings.
	//   - accepted:  "30s", "500ms", "1m", "2h", "1.5s", and "0s" (zero disables the timeout)
	//   - rejected:  compound durations ("1h30m"), negatives ("-30s"), and unitless values ("0", "30")
	ResilienceDurationPattern = `^\d+(\.\d+)?(ms|s|m|h)$`
)

// DP->CP artifact push timing. The bottom-up (DP->CP) push waits for the local deployment
// to be reflected in the in-memory store before pushing to the control plane.
const (
	// CPPushDeploymentTimeout is the maximum time to wait for a gateway-originated artifact
	// to finish deploying before abandoning the DP->CP push.
	CPPushDeploymentTimeout = 60 * time.Second
	// CPPushPollInterval is how often the in-memory store is re-checked while waiting.
	CPPushPollInterval = 500 * time.Millisecond
)

var WILDCARD_HTTP_METHODS = []string{
	"GET",
	"POST",
	"PUT",
	"PATCH",
	"DELETE",
	"OPTIONS",
}

// ResilienceDurationRegex is the compiled ResilienceDurationPattern, shared by the management-API
// validator and the xDS downstream parser so both enforce exactly what the
// CRD admission controller enforces.
var ResilienceDurationRegex = regexp.MustCompile(ResilienceDurationPattern)
