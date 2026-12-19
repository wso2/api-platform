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

package config

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	toml "github.com/knadh/koanf/parsers/toml/v2"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
	"github.com/wso2/api-platform/common/collector"
	"github.com/wso2/api-platform/common/configcompat"
	"github.com/wso2/api-platform/common/configinterpolate"
	"github.com/wso2/api-platform/gateway/common/counterstore"
)

const (
	// DefaultMaxDecompressedBytes is the default cap on decompressed bytes buffered
	// from a Content-Encoded body — the whole body when buffered, each chunk when
	// streaming. Applied when max_decompressed_bytes is unset for a direction.
	DefaultMaxDecompressedBytes int64 = 10 * 1024 * 1024 // 10 MiB

	// MaxCorrelationStoreShards and MaxCorrelationStoreCapacity bound
	// [collector.correlation_store]: the store allocates its shards and slots up
	// front, so an unbounded value would exhaust memory at startup.
	MaxCorrelationStoreShards   = 1024
	MaxCorrelationStoreCapacity = 10_000_000

	// ExtProcMessageOverheadBytes is the headroom an ext_proc message needs above the
	// body it carries: request/response headers, Envoy attributes, dynamic metadata and
	// protobuf framing all travel in the same message. The gRPC message limits are
	// validated against the body ceilings plus this, because a limit sized to the body
	// alone fails mid-request with ResourceExhausted on any request whose headers are
	// large — a failure that looks like a gateway fault rather than a misconfiguration.
	ExtProcMessageOverheadBytes int64 = 1 * 1024 * 1024 // 1 MiB

	// maxConfigurableDecompressedBytes is the largest body ceiling that can still have
	// ExtProcMessageOverheadBytes added to it without overflowing int64. Validate rejects
	// anything above it, which is what lets RequiredExtProcMessageBytes add without
	// checking. Far beyond any real deployment — the point is that the arithmetic is
	// total, not that the number is reachable.
	maxConfigurableDecompressedBytes int64 = math.MaxInt64 - ExtProcMessageOverheadBytes

	// DefaultMaxConcurrentStreams bounds in-flight ext_proc calls on the Envoy
	// connection, one stream per request being processed. gRPC's own default is
	// effectively unlimited, so an explicit value is what makes the stream budget a
	// bounded resource rather than whatever the peer asks for.
	//
	// Deliberately generous. This is not a load-shedding control: Envoy does not
	// degrade gracefully when it runs out of streams, it stalls, so a value below a
	// pod's peak concurrent in-flight requests costs availability rather than
	// protecting anything. Raise it if a single runtime instance legitimately carries
	// more concurrency than this.
	DefaultMaxConcurrentStreams uint32 = 10000

	// DefaultCorrelationStoreHeaderBytes is the captured-header budget used when
	// collector.correlation_store.max_body_bytes is 0 (body storage disabled).
	DefaultCorrelationStoreHeaderBytes int64 = 16 << 20

	// CorrelationStoreMode* are the values of collector.correlation_store.mode.
	CorrelationStoreModeAuto = "auto"
	CorrelationStoreModeOn   = "on"
	CorrelationStoreModeOff  = "off"
)

// defaultFileSourceAllowlist is the policy-engine's default set of directories that
// a {{ file "..." }} config-interpolation token may read from. It uses the
// operator-visible container name (gateway-runtime), and can be overridden via the
// shared APIP_CONFIG_FILE_SOURCE_ALLOWLIST env var
// (see configinterpolate.ResolveAllowlist).
var defaultFileSourceAllowlist = []string{
	"/etc/gateway-runtime",
	"/secrets/gateway-runtime",
}

type Config struct {
	PolicyEngine         PolicyEngine           `koanf:"policy_engine"`
	GatewayController    map[string]interface{} `koanf:"gateway_controller"`
	PolicyConfigurations map[string]interface{} `koanf:"policy_configurations"`
	Collector            CollectorConfig        `koanf:"collector"`
	Analytics            AnalyticsConfig        `koanf:"analytics"`
	TrafficLogging       TrafficLoggingConfig   `koanf:"traffic_logging"`
	TracingConfig        TracingConfig          `koanf:"tracing"`
	Signing              SigningConfig          `koanf:"signing"`
	// Redis is [redis]: the Redis (or Valkey) the engine and the gateway-controller share, with
	// the same settings as the controller's. The shared counters any policy can use
	// (sdk/core/counters) are synced with it when it is enabled, and otherwise through the
	// gateway-controller.
	Redis counterstore.Config `koanf:"redis"`
}

// CollectorConfig holds the data-collection ("collector") configuration. The
// collector is the shared capture pipeline that gathers request/response headers
// and bodies and ships them to the policy-engine over ALS. It underpins every
// consumer of that data (analytics and traffic logging) and is implicitly active
// whenever a consumer is enabled — see Config.IsCollectorEnabled. This section
// tunes capture and transport; it has no on/off flag of its own.
type CollectorConfig struct {
	// RequestBody / ResponseBody attach captured request/response bodies
	// onto the collected event.
	RequestBody  bool `koanf:"request_body"`
	ResponseBody bool `koanf:"response_body"`
	// RequestHeaders / ResponseHeaders are read only to warn about traffic log
	// template fields that read headers the collector does not capture. The
	// gateway-controller reads the same keys to switch header capture on.
	RequestHeaders  bool `koanf:"request_headers"`
	ResponseHeaders bool `koanf:"response_headers"`
	// Server tunes the policy-engine ALS receiver (the gRPC server that ingests
	// collected access logs). It is part of the collector transport and is
	// configured under the shared [collector.server] section (the controller
	// reads the same section to configure Envoy's sender side).
	Server AccessLogsServiceConfig `koanf:"server"`
	// IgnorePathPrefixes is collector.ignore_path_prefixes, shared with the
	// controller, which configures Envoy to send no access-log entry for these
	// client paths. The policy engine reads it only so the correlation store does
	// not hold fields for requests whose access-log entry will never arrive.
	IgnorePathPrefixes []string `koanf:"ignore_path_prefixes"`
	// CorrelationStore tunes the in-process ext_proc→ALS correlation store (see
	// internal/analytics/correlation) that carries captured request/response headers
	// and bodies directly from the ext_proc handler to the ALS handler, keyed by a
	// per-stream token, instead of round-tripping them through Envoy dynamic
	// metadata and the ALS filter_metadata echo. It serves every collector consumer
	// (analytics and traffic logging) and is only consulted while the collector is
	// active (Config.IsCollectorEnabled); see CorrelationStoreConfig for field docs.
	CorrelationStore CorrelationStoreConfig `koanf:"correlation_store"`
}

// AnalyticsConfig holds analytics configuration
type AnalyticsConfig struct {
	Enabled            bool                      `koanf:"enabled"`
	EnabledPublishers  []string                  `koanf:"enabled_publishers"`
	Publishers         AnalyticsPublishersConfig `koanf:"publishers"`
	GRPCEventServerCfg map[string]interface{}    `koanf:"grpc_event_server"`
	// AccessLogsServiceCfg is a deprecated alias. ALS receiver tuning moved to
	// [collector.server]; when set here it is migrated onto the collector during
	// validation (with a warning). Prefer [collector.server].
	AccessLogsServiceCfg AccessLogsServiceConfig `koanf:"access_logs_service"`
	// AllowPayloads, SendRequestBody and SendResponseBody are deprecated aliases.
	// Body capture now lives under [collector]. When set, these are mapped onto
	// collector.request_body / collector.response_body during validation
	// (with a warning). Prefer the [collector] fields directly.
	AllowPayloads    bool `koanf:"allow_payloads"`
	SendRequestBody  bool `koanf:"send_request_body"`
	SendResponseBody bool `koanf:"send_response_body"`
}

// CorrelationStoreConfig tunes the in-process, sharded store the ext_proc handler
// writes captured headers and bodies into as each phase's response is built, and
// the ALS handler reads at access-log-entry time, replacing their round trip
// through Envoy dynamic metadata. A field is left out of metadata only once the
// store has accepted it, and unread entries are never evicted, so sizing these
// limits trades memory against how often fields fall back to metadata -- not
// against losing them.
type CorrelationStoreConfig struct {
	// Mode controls whether the store is used. The store only works when the
	// ext_proc stream and the ALS stream of a request reach the same policy-engine
	// process, which is guaranteed only when both run over UDS (policy_engine.server
	// and collector.server in "uds" mode):
	//   - "auto" (default, also when empty): used only when both are in "uds" mode. With "tcp", the
	//     host may resolve to several policy-engine processes, so every field stays
	//     in Envoy metadata.
	//   - "on": always used. Only safe when router.policy_engine.host resolves to
	//     exactly one policy-engine process.
	//   - "off": never used; every field travels through Envoy metadata.
	Mode string `koanf:"mode"`
	// Capacity bounds the number of entries held across all shards combined: one
	// per request from its first captured field until the ALS handler reads it.
	// When a shard has no free slot, new requests keep their captured fields in
	// Envoy metadata instead.
	Capacity int `koanf:"capacity"`
	// TTL is how long an entry whose response the ext_proc side saw finish waits
	// for its access-log entry before its slot may be reclaimed for a new request.
	// The ALS handler normally reads an entry about a second after the request ends
	// (Envoy's 1s/16KiB access-log buffer). An entry reclaimed before it is read
	// loses its fields, so the TTL should comfortably exceed the access-log flush
	// interval plus any backlog of the access-log consumers; a TTL not longer than
	// the flush interval is raised to twice it at startup, with a warning. An entry
	// whose response was not seen to finish (for example a long streamed response
	// after the ext_proc stream closed) is not affected by the TTL; it may only be
	// reclaimed after MaxEntryAge. Reclaiming happens only when the slot or bytes are
	// needed, and is counted by the evictions metric. Paths in
	// collector.ignore_path_prefixes are not stored at all.
	TTL time.Duration `koanf:"ttl"`
	// Shards is the number of independently-locked partitions the store is split
	// into, selected by hashing the per-stream correlation token. A single mutex
	// would itself become a bottleneck at the request rates this store targets
	// (several thousand req/s); splitting the lock lets concurrent writers/readers on different
	// shards proceed without contending on each other. Rounded up to the next
	// power of two if it is not one already; at most MaxCorrelationStoreShards, and
	// at most Capacity.
	Shards int `koanf:"shards"`
	// MaxPayloadBytes is the largest captured request/response body carried
	// in-process through the store; a larger body stays in Envoy dynamic metadata
	// (the old path), so it is never lost. Bodies in metadata are re-serialized on
	// every later ext_proc message and again in the access-log entry, so keeping
	// them in-process matters most for exactly the large bodies body logging is
	// configured for. 0 disables body storage.
	MaxPayloadBytes int `koanf:"max_payload_bytes"`
	// MaxBodyBytes bounds the captured bytes -- headers and bodies -- held across
	// all shards combined. Entries are removed as soon as their access-log entry is
	// processed; a field that does not fit stays in Envoy metadata. 0 disables body
	// storage; headers then share DefaultCorrelationStoreHeaderBytes instead.
	MaxBodyBytes int64 `koanf:"max_body_bytes"`
	// MaxEntryAge is how long an entry whose response was never seen to finish may
	// hold its slot before it can be reclaimed for another request. Such entries
	// are mostly requests whose access-log entry Envoy dropped, but a response that
	// keeps streaming longer than this can also lose its captured fields if the
	// store needs the slot. Raised to the TTL if lower; 0 means the default (5m).
	MaxEntryAge time.Duration `koanf:"max_entry_age"`
}

// AnalyticsPublishersConfig holds configuration for all analytics publishers
type AnalyticsPublishersConfig struct {
	Moesif MoesifPublisherConfig `koanf:"moesif"`
	OTel   OTelPublisherConfig   `koanf:"otel"`
}

// OTelPublisherConfig configures the OpenTelemetry analytics publisher, which
// exports each event as an OTLP log record over OTLP/HTTP.
type OTelPublisherConfig struct {
	// Endpoint is the full OTLP/HTTP logs URL, including the /v1/logs path.
	Endpoint string `koanf:"endpoint"`
	// Headers are sent on every export request. Use for a vendor's OTLP intake
	// that authenticates by header. Values are secrets and are never logged.
	Headers map[string]string `koanf:"headers"`
	// ServiceName / ServiceVersion populate the OTLP resource.
	ServiceName    string `koanf:"service_name"`
	ServiceVersion string `koanf:"service_version"`
	// ResourceAttributes are added to the OTLP resource, alongside service.*.
	ResourceAttributes map[string]string `koanf:"resource_attributes"`
	// BatchSize is the record count that triggers an export before FlushInterval.
	BatchSize int `koanf:"batch_size"`
	// FlushInterval bounds how long a record waits when traffic is too slow to
	// fill a batch.
	FlushInterval time.Duration `koanf:"flush_interval"`
	// QueueCapacity bounds records held in memory when the endpoint is slow.
	// Once full, OnQueueFull decides which record is dropped.
	QueueCapacity int `koanf:"queue_capacity"`
	// OnQueueFull is QueueDropNew (default) or QueueDropOldest.
	OnQueueFull string `koanf:"on_queue_full"`
	// Timeout bounds a single export attempt.
	Timeout time.Duration `koanf:"timeout"`
	// MaxRetries is the number of retry attempts after the initial one. Only
	// transport errors, 429 and 5xx are retried; any other 4xx means the endpoint
	// rejected the payload's shape, which retrying can only amplify.
	MaxRetries int `koanf:"max_retries"`
	// RetryBackoff is the base delay for exponential backoff, with full jitter
	// applied per attempt so replicas retrying after a shared outage do not
	// resynchronize into a thundering herd.
	RetryBackoff time.Duration `koanf:"retry_backoff"`
	// RetryAbortQueueRatio is the fraction of QueueCapacity at which a retrying
	// batch abandons its remaining budget and returns to draining. One worker
	// exports, so nothing drains the queue while a batch retries: past this
	// depth, retrying to save one batch costs more records than it rescues. 0
	// disables the check and lets every batch use its full budget.
	RetryAbortQueueRatio float64 `koanf:"retry_abort_queue_ratio"`
	// Compression is "none" (default, the OTLP spec's own default) or "gzip".
	Compression string `koanf:"compression"`
	// AllowInsecureTransport permits a plaintext http:// endpoint. Off by default
	AllowInsecureTransport bool `koanf:"allow_insecure_transport"`
	// TLS configures the client side of an https endpoint. Ignored for http.
	TLS OTelTLSConfig `koanf:"tls"`
}

// Accepted values for analytics.publishers.otel.compression.
const (
	// OTelCompressionNone sends the OTLP-JSON payload uncompressed.
	OTelCompressionNone = "none"
	// OTelCompressionGzip sends it gzip-encoded with Content-Encoding: gzip.
	OTelCompressionGzip = "gzip"
)

// DefaultOTelRetryAbortQueueRatio is the fraction of the OTel publisher's queue at
// which a retrying batch gives up, matching the traffic-log sink's midpoint: high
// enough that an ordinary blip still gets its full retry budget, low enough that a
// hung endpoint cannot consume the whole queue before exporting resumes.
const DefaultOTelRetryAbortQueueRatio = 0.5

// EffectiveRetryAbortDepth returns the queue depth at which a retrying batch stops
// retrying. Zero means the check is disabled.
func (c OTelPublisherConfig) EffectiveRetryAbortDepth() int {
	depth := int(float64(c.QueueCapacity) * c.RetryAbortQueueRatio)
	if depth < 1 && c.RetryAbortQueueRatio > 0 {
		depth = 1
	}
	return depth
}

// OTelTLSConfig configures TLS to the OTLP endpoint
// ([analytics.publishers.otel.tls]). Deliberately a separate type from
// TrafficLogHTTPTLSConfig despite the identical keys: the two config blocks are
// independent, and sharing one type would couple them.
type OTelTLSConfig struct {
	// CAFile is a PEM bundle used to verify the endpoint's certificate. Empty
	// means the system trust store, which is correct for a vendor's OTLP intake
	// and usually wrong for an in-cluster collector fronted by a private CA.
	CAFile string `koanf:"ca_file"`
	// CertFile / KeyFile enable mTLS. Both must be set, or neither.
	CertFile string `koanf:"cert_file"`
	KeyFile  string `koanf:"key_file"`
	// InsecureSkipVerify disables endpoint certificate verification. Off by
	// default; when on, startup logs a warning naming the endpoint, because
	// analytics records carry request metadata and, when body capture is
	// enabled, request and response bodies.
	InsecureSkipVerify bool `koanf:"insecure_skip_verify"`
}

// Traffic-log sink names accepted in traffic_logging.outputs.
const (
	// TrafficLogSinkStdout writes each line to the process's stdout. This is the
	// default and the historical behavior.
	TrafficLogSinkStdout = "stdout"
	// TrafficLogSinkFile appends each line to a local file, rotating at a size
	// ceiling. Keeps request/response bodies out of the container log.
	TrafficLogSinkFile = "file"
	// TrafficLogSinkHTTP batches lines and POSTs them to an operator-named
	// endpoint. Requires no co-located log collector.
	TrafficLogSinkHTTP = "http"
)

// Traffic-log HTTP auth types accepted in traffic_logging.http.auth.type.
const (
	// TrafficLogAuthNone sends no authentication material.
	TrafficLogAuthNone = "none"
	// TrafficLogAuthBearer sends "Authorization: Bearer <token>".
	TrafficLogAuthBearer = "bearer"
	// TrafficLogAuthBasic sends "Authorization: Basic <base64(user:pass)>".
	TrafficLogAuthBasic = "basic"
	// TrafficLogAuthHeader sends an arbitrary header. Required for receivers
	// whose scheme is not Bearer — Splunk HEC uses "Authorization: Splunk <token>".
	TrafficLogAuthHeader = "header"
)

// Behavior when a bounded publisher queue is full. Shared vocabulary: both
// traffic_logging.http.on_queue_full and analytics.publishers.otel.on_queue_full
// accept exactly these values, so the two must never diverge.
const (
	// QueueDropNew discards the incoming item, preserving older queued ones.
	QueueDropNew = "drop_new"
	// QueueDropOldest evicts the oldest queued item to make room for the new one.
	QueueDropOldest = "drop_oldest"
)

// TrafficLoggingConfig holds configuration for the traffic-logging feature, which
// writes each collected event as a JSON line to one or more sinks. It is a consumer
// of the collector; enabling it implicitly activates the collector. There is a single
// mode: when Enabled, a line is emitted for every request to every API, with no
// policy required — including requests denied by an auth policy short-circuit.
//
// The line contains request/response bodies when the corresponding capture flags are
// on, so the choice of sink is a data-protection decision, not just a routing one:
// the default stdout sink puts those bodies in the container log, and therefore on
// the node's disk and into any node-level log collector.
type TrafficLoggingConfig struct {
	// Enabled turns JSON traffic logging on.
	Enabled bool `koanf:"enabled"`
	// Outputs names the sinks each line is written to. Valid entries are
	// "stdout", "file" and "http" (see the TrafficLogSink* constants); order is
	// irrelevant and duplicates are rejected. Unset or empty resolves to
	// ["stdout"] with a warning, preserving the historical behavior exactly; an
	// unknown name is rejected at startup. Only a typo can be mistaken for an
	// intent that was not honoured, so only a typo fails — an empty list
	// expresses no intent to keep bodies out of the container log.
	Outputs []string `koanf:"outputs"`
	// File configures the "file" sink. Only read when Outputs contains "file".
	File TrafficLogFileConfig `koanf:"file"`
	// HTTP configures the "http" sink. Only read when Outputs contains "http".
	HTTP TrafficLogHTTPConfig `koanf:"http"`
	// ShutdownTimeout bounds the flush of buffering sinks on SIGTERM. Only the
	// HTTP sink buffers; the stdout and file sinks write straight to their fd and
	// have nothing to flush.
	ShutdownTimeout time.Duration `koanf:"shutdown_timeout"`
	// MaskedHeaders lists header names (case-insensitive) whose values are
	// redacted in the logged requestHeaders/responseHeaders.
	MaskedHeaders []string `koanf:"masked_headers"`
	// MaxPayloadSize caps the number of bytes of request/response payload written
	// to the log line (0 = no limit). Truncation is applied at the publisher, so
	// the collector still captures the full body and other consumers (e.g. Moesif)
	// are unaffected.
	MaxPayloadSize int `koanf:"max_payload_size"`
	// RequestHeaders / RequestBody / ResponseHeaders / ResponseBody select which
	// captured fields are attached to the log line. Each is a no-op if the
	// corresponding [collector] capture flag is off — this directive can only
	// select among what the collector already captured.
	RequestHeaders  bool `koanf:"request_headers"`
	RequestBody     bool `koanf:"request_body"`
	ResponseHeaders bool `koanf:"response_headers"`
	ResponseBody    bool `koanf:"response_body"`
	// ExcludeFields drops the named fields from the emitted line and keeps
	// everything else, layered on top of the flow selection above. Names are
	// top-level keys (e.g. "latencies", "requestHeaders") or dotted paths of
	// arbitrary depth into nested JSON objects (e.g. "requestHeaders.authorization",
	// or "properties.claims.internal_debug" to reach into a nested object produced
	// by a Properties $ctx: expression that evaluates to a CEL map wholesale).
	// With a template, the paths name fields of the template line.
	ExcludeFields []string `koanf:"exclude_fields"`
	// Properties adds extra key->value pairs to the emitted line's top-level
	// "properties" object. A value prefixed "$ctx:" is evaluated as a CEL
	// expression against a request-context surface built from the collected
	// event (see publishers.globalPropertyEvaluator), including a real auth.*
	// namespace backed by analytics metadata the collector system policy stamps
	// generically for any authenticated request; other values are emitted as
	// literal strings.
	Properties map[string]string `koanf:"properties"`
	// Template is the template (JSON text). Non-empty selects template lines.
	Template string `koanf:"template"`
}

// TrafficLogFileConfig configures the "file" traffic-log sink
// ([traffic_logging.file]).
//
// The file holds request/response bodies, so it is created 0600 inside a 0700
// directory, with both modes established at creation time rather than chmod'd
// afterwards. There is deliberately no file_mode knob: 0600 is the only defensible
// value for this content, and making it configurable only creates a way to get it
// wrong.
type TrafficLogFileConfig struct {
	// Path is the absolute path of the live log file. Required when the "file"
	// sink is selected. A relative path is rejected rather than resolved against
	// the process's working directory, which is almost never what was meant.
	Path string `koanf:"path"`
	// MaxSizeMB is the size at which the live file is rotated. Rotation renames
	// the live file to <path>.1 (clobbering any previous backup) and reopens, so
	// the worst-case on-disk total is 2 x MaxSizeMB.
	//
	// 0 disables rotation entirely. That is permitted — an operator mounting a
	// dedicated, sized volume may want the volume to be the bound — but it is not
	// the default and it logs a warning at startup, because stdout is bounded by
	// the kubelet today and an unrotated file is not bounded by anything.
	MaxSizeMB int `koanf:"max_size_mb"`
}

// TrafficLogHTTPConfig configures the "http" traffic-log sink
// ([traffic_logging.http]): lines are queued, batched, and POSTed to an
// operator-named endpoint. This removes the need for any co-located log collector
// (sidecar or node-level agent) and keeps the bodies off the node's disk entirely.
//
// The endpoint is operator configuration, at the same trust tier as the rest of
// config.toml, so the dial-time private-IP guard that ssrf-prevention.md requires
// for request-derived URLs does not apply here — this is a destination the operator
// chose deliberately, and internal ones are the normal case.
type TrafficLogHTTPConfig struct {
	// Endpoint is the absolute URL each batch is POSTed to. Required when the
	// "http" sink is selected. Must be https:// unless AllowInsecureTransport is
	// explicitly set.
	Endpoint string `koanf:"endpoint"`
	// ContentType is the Content-Type header sent with each batch. Defaults to
	// application/x-ndjson, which matches the newline-delimited body this sink
	// produces and is accepted by Splunk HEC's /raw endpoint, Elasticsearch and
	// OpenSearch _bulk, Fluent Bit's http input, and the OTel collector.
	ContentType string `koanf:"content_type"`
	// AllowInsecureTransport permits a plaintext http:// endpoint. Off by default
	// and intended only for a local collector on the pod network; the traffic log
	// carries request/response bodies, so plaintext is a real disclosure.
	AllowInsecureTransport bool `koanf:"allow_insecure_transport"`

	// BatchMaxEvents / BatchMaxBytes / FlushInterval close a batch on whichever
	// bound is reached first.
	BatchMaxEvents int           `koanf:"batch_max_events"`
	BatchMaxBytes  int           `koanf:"batch_max_bytes"`
	FlushInterval  time.Duration `koanf:"flush_interval"`

	// QueueCapacity bounds the in-memory queue between the access-log ingest path
	// and the sending goroutine. It must be bounded: an unbounded queue in front
	// of a bounded sender is just deferred unbounded memory growth, and these
	// events carry bodies, so the growth is fast.
	QueueCapacity int `koanf:"queue_capacity"`
	// OnQueueFull selects what happens when the queue is full — "drop_new"
	// (default, preserves older lines) or "drop_oldest" (preserves recency).
	// Either way a line is dropped and counted; the sink never blocks the caller
	// and never falls back to stdout.
	OnQueueFull string `koanf:"on_queue_full"`

	// RequestTimeout bounds a single POST attempt.
	RequestTimeout time.Duration `koanf:"request_timeout"`
	// MaxRetries is the number of retry attempts after the initial one. Retries
	// apply to transport errors, 5xx and 429 only; a 4xx means the receiver
	// rejected the batch's shape and retrying would just amplify it.
	MaxRetries int `koanf:"max_retries"`
	// RetryBackoff is the base delay for exponential backoff. Jitter is applied
	// per attempt so replicas retrying after a shared outage do not synchronize.
	RetryBackoff time.Duration `koanf:"retry_backoff"`
	// RetryAbortQueueRatio is the fraction of QueueCapacity at which a retrying
	// batch abandons its remaining attempts so the single sender can resume
	// draining.
	//
	// There is one sender and it retries synchronously, so nothing drains the
	// queue while a batch waits. Retrying is free while the queue is shallow and
	// expensive once it is filling, which is exactly what this ratio expresses.
	//
	// The value is used literally, never remapped: 0 means retries are always
	// abandoned (one attempt per batch), and 1 means never abort early — the
	// behaviour before this existed, where a hung receiver holds the sender for
	// the whole retry budget. Omitting the key leaves the shipped 0.5 default,
	// which is distinct from writing 0. See EffectiveRetryAbortDepth.
	RetryAbortQueueRatio float64 `koanf:"retry_abort_queue_ratio"`

	// Auth configures per-request authentication material.
	Auth TrafficLogHTTPAuthConfig `koanf:"auth"`
	// TLS configures the transport's trust and client-certificate material.
	TLS TrafficLogHTTPTLSConfig `koanf:"tls"`
}

// TrafficLogHTTPAuthConfig configures authentication for the HTTP sink
// ([traffic_logging.http.auth]).
//
// Secret values should be supplied via the config interpolation tokens rather than
// inlined, e.g. token = '{{ file "/secrets/gateway-runtime/hec-token" }}' or
// '{{ env "TRAFFIC_LOG_TOKEN" }}'. Nothing in this struct is ever logged, including
// on a transport error.
// Type selects the scheme and each scheme's fields live in its own sub-table, the
// same discriminator-plus-named-section shape [analytics] uses for
// enabled_publishers / [analytics.publishers.moesif]. Keeping the fields separated
// means a field can never be read under a type it does not belong to, and adding a
// scheme later touches only its own struct.
type TrafficLogHTTPAuthConfig struct {
	// Type selects the scheme: "none" (default), "bearer", "basic" or "header".
	// Only the matching sub-table below is read; the others are ignored entirely.
	Type string `koanf:"type"`

	// Bearer is read only when Type is "bearer" ([traffic_logging.http.auth.bearer]).
	Bearer TrafficLogHTTPAuthBearerConfig `koanf:"bearer"`
	// Basic is read only when Type is "basic" ([traffic_logging.http.auth.basic]).
	Basic TrafficLogHTTPAuthBasicConfig `koanf:"basic"`
	// Header is read only when Type is "header" ([traffic_logging.http.auth.header]).
	Header TrafficLogHTTPAuthHeaderConfig `koanf:"header"`
}

// TrafficLogHTTPAuthBearerConfig configures the "bearer" scheme
// ([traffic_logging.http.auth.bearer]), sending "Authorization: Bearer <token>".
type TrafficLogHTTPAuthBearerConfig struct {
	// Token is required when the "bearer" type is selected.
	Token string `koanf:"token"`
}

// TrafficLogHTTPAuthBasicConfig configures the "basic" scheme
// ([traffic_logging.http.auth.basic]), sending
// "Authorization: Basic <base64(username:password)>".
type TrafficLogHTTPAuthBasicConfig struct {
	// Username and Password are both required when the "basic" type is selected.
	Username string `koanf:"username"`
	Password string `koanf:"password"`
}

// TrafficLogHTTPAuthHeaderConfig configures the "header" scheme
// ([traffic_logging.http.auth.header]), sending one literal header verbatim.
//
// This exists because not every receiver uses the Bearer scheme: Splunk HEC
// expects "Authorization: Splunk <token>", which "bearer" cannot express. It also
// covers receivers authenticating on a non-Authorization header entirely.
type TrafficLogHTTPAuthHeaderConfig struct {
	// Name and Value are both required when the "header" type is selected.
	Name  string `koanf:"name"`
	Value string `koanf:"value"`
}

// TrafficLogHTTPTLSConfig configures TLS for the HTTP sink
// ([traffic_logging.http.tls]).
type TrafficLogHTTPTLSConfig struct {
	// CAFile is a PEM bundle used to verify the receiver's certificate. Empty
	// means the system trust store, which is correct for a public SaaS receiver
	// and usually wrong for an internal collector with a private CA.
	CAFile string `koanf:"ca_file"`
	// CertFile / KeyFile enable mTLS. Both must be set, or neither.
	CertFile string `koanf:"cert_file"`
	KeyFile  string `koanf:"key_file"`
	// InsecureSkipVerify disables receiver certificate verification. Off by
	// default; when on, startup logs a warning naming the endpoint, because this
	// exposes request/response bodies to anyone who can intercept the connection.
	InsecureSkipVerify bool `koanf:"insecure_skip_verify"`
}

// Policy event outputs. "otel" is the OTLP/HTTP logs exporter; the others are
// the traffic log's sinks, built for this stream under their own labels.
const (
	PolicyEventsOutputOTel = "otel"
	// DefaultPolicyEventsFilePath is the default "file" output path. The
	// gateway-runtime image creates its directory for the runtime user.
	DefaultPolicyEventsFilePath = "/var/log/wso2/policy-events.log"
)

// PolicyEventsConfig is [policy_engine.policy_events]. Events are written to the
// outputs whatever [policy_engine.logging] level is set, and never to stdout
// unless "stdout" is listed. Trace events are governed by [tracing], not here.
type PolicyEventsConfig struct {
	// Enabled writes policy events to the outputs. Default true.
	//
	// migrate:next added/breaking
	//   New and on by default: the engine writes /var/log/wso2/policy-events.log
	//   and refuses to start if it cannot. Set false to keep the previous behaviour.
	Enabled bool `koanf:"enabled"`
	// IncludePasses also writes clean passes (a policy that ran and found
	// nothing). Default false: an upgrade adds no line per passed request.
	IncludePasses bool `koanf:"include_passes"`
	// Outputs is any of "file", "otel", "http", "stdout". Default ["file"].
	Outputs []string `koanf:"outputs"`
	// File, OTel and HTTP configure the outputs of the same name, with the same
	// keys as [traffic_logging.file], [analytics.publishers.otel] and
	// [traffic_logging.http].
	File TrafficLogFileConfig `koanf:"file"`
	OTel OTelPublisherConfig  `koanf:"otel"`
	HTTP TrafficLogHTTPConfig `koanf:"http"`
}

// MoesifPublisherConfig holds Moesif-specific configuration
type MoesifPublisherConfig struct {
	ApplicationID      string `koanf:"application_id"`
	BaseURL            string `koanf:"moesif_base_url"`
	PublishInterval    int    `koanf:"publish_interval"`
	EventQueueSize     int    `koanf:"event_queue_size"`
	BatchSize          int    `koanf:"batch_size"`
	TimerWakeupSeconds int    `koanf:"timer_wakeup_seconds"`
}

// Config represents the complete policy engine configuration
type PolicyEngine struct {
	Server     ServerConfig     `koanf:"server"`
	Admin      AdminConfig      `koanf:"admin"`
	Metrics    MetricsConfig    `koanf:"metrics"`
	ConfigMode ConfigModeConfig `koanf:"config_mode"`
	XDS        XDSConfig        `koanf:"xds"`
	FileConfig FileConfigConfig `koanf:"file_config"`
	Logging    LoggingConfig    `koanf:"logging"`
	// PolicyEvents is [policy_engine.policy_events]: where policy events
	// (guardrail interventions, failures, bypasses, restores) are written.
	PolicyEvents   PolicyEventsConfig   `koanf:"policy_events"`
	Health         HealthConfig         `koanf:"health"`
	PythonExecutor PythonExecutorConfig `koanf:"python_executor"`
	FaultPolicies  FaultPoliciesConfig  `koanf:"fault_policies"`
	// LLMErrors is [policy_engine.llm_errors].
	LLMErrors LLMErrorsConfig `koanf:"llm_errors"`
	// HTTPClient configures the single shared outbound *http.Client built once at
	// startup (see cmd/policy-engine/main.go) and injected into every policy
	// instance via PolicyMetadata.SharedHTTPClient — see HTTPClientConfig's doc
	// comment for the full rationale.
	HTTPClient HTTPClientConfig `koanf:"http_client"`
	// Tracing holds OpenTelemetry exporter configuration
	TracingServiceName string `koanf:"tracing_service_name"`

	// RequestBody and ResponseBody hold body-processing limits per direction, so
	// request bodies can be bounded differently from response bodies.
	RequestBody  BodyConfig `koanf:"request_body"`
	ResponseBody BodyConfig `koanf:"response_body"`

	// RawConfig holds the complete raw configuration map including custom fields
	// This is used for resolving ${config} CEL expressions in policy systemParameters
	// Note: No struct tag - populated manually via k.Raw()
	RawConfig map[string]interface{}
}

// HealthConfig tunes the policy engine's health checks ([policy_engine.health]).
// Settings that belong to one dependency live in that dependency's sub-table.
type HealthConfig struct {
	// CacheTTL is how long an evaluated health result is reused before the
	// checks run again.
	CacheTTL time.Duration `koanf:"cache_ttl"`
	// XDSConnection tunes the xds_connection check.
	XDSConnection HealthXDSConnectionConfig `koanf:"xds_connection"`
	// PythonExecutor tunes the python_executor check.
	PythonExecutor HealthPythonExecutorConfig `koanf:"python_executor"`
}

// HealthXDSConnectionConfig tunes the xds_connection check
// ([policy_engine.health.xds_connection]).
type HealthXDSConnectionConfig struct {
	// Grace is how long the connection to the controller may be down before the
	// runtime stops counting as ready. The last configuration keeps being served
	// meanwhile, so a routine controller restart never takes runtimes out of service.
	Grace time.Duration `koanf:"grace"`
}

// HealthPythonExecutorConfig tunes the python_executor check
// ([policy_engine.health.python_executor]).
type HealthPythonExecutorConfig struct {
	// CheckTimeout is the deadline for each run of the check.
	CheckTimeout time.Duration `koanf:"check_timeout"`
}

// FaultPoliciesConfig tunes which failures reach an API's fault policies
// ([policy_engine.fault_policies]).
//
// A policy's OWN rejection always reaches them and is not configurable here — that is the
// contract a policy opts into by declaring the fault, and nothing reached the fault flow
// before the feature existed, so there is no prior behaviour to preserve.
type FaultPoliciesConfig struct {
	// HandleUpstreamFaults routes a failure the UPSTREAM or the ROUTER produced through the
	// fault flow instead of the ordinary response policies.
	//
	// Off by default, and that default is the whole point. Every previous generation of
	// this gateway ran an upstream error through the response policies, so switching them
	// to the fault flow silently changes where an operator's existing mediation runs — a
	// backend 503 that used to reach a response transformer or a response guardrail would
	// stop reaching it. That is a behavioural change on a GA product, so it is opt-in.
	//
	// Disabled: an upstream or router error is an ordinary response. The response
	// policies run over it exactly as before, including the analytics collector, and the
	// fault policies do not run.
	//
	// Enabled: the fault policies handle it INSTEAD of the response policies, none of which
	// run over that response. The collector runs at the end of the fault chain, where the
	// fault's code and class are resolved. A streamed error is buffered so the fault
	// policies see the whole body.
	//
	// A failure is recognised by its status alone (>= 400).
	HandleUpstreamFaults bool `koanf:"handle_upstream_faults"`
}

// LLMErrorsConfig is [policy_engine.llm_errors]: how gateway-produced errors on LlmProvider and
// LlmProxy routes reach the client. Separate from fault_policies, which decides what reaches the
// fault policies rather than what the client receives.
type LLMErrorsConfig struct {
	// EnableOpenAIFormat renders gateway-produced errors on LLM APIs in the OpenAI envelope.
	// True by default (see defaultConfig); false sends errors as produced.
	EnableOpenAIFormat bool `koanf:"enable_openai_format"`
}

// BodyConfig holds body-processing limits for one direction
// ([policy_engine.request_body] or [policy_engine.response_body]).
type BodyConfig struct {
	// MaxDecompressedBytes caps decompressed bytes buffered per body (buffered mode)
	// or per chunk (streaming) — not cumulative, so long-lived streams such as SSE
	// are unaffected. Defaults to DefaultMaxDecompressedBytes when unset.
	MaxDecompressedBytes int64 `koanf:"max_decompressed_bytes"`
}

// HTTPClientConfig configures the single shared outbound *http.Client that the
// policy-engine builds once at startup and injects into every policy instance
// via PolicyMetadata.SharedHTTPClient (see internal/registry.PolicyRegistry).
// It mirrors github.com/wso2/api-platform/httpkit/httpclient.Config field-for-field (see
// that package's own doc comments for full semantics) so every knob the
// library exposes that has a natural TOML shape is operator-configurable here
// under [policy_engine.http_client], rather than left for each policy to
// reinvent. The few fields httpclient.Config exposes that CANNOT be expressed
// in TOML — Go callback hooks (GetClientCertificate, VerifyPeerCertificate,
// VerifyConnection, ConnectHeader) and a pre-built *x509.CertPool — are not
// represented here.
//
// Timeouts.Overall is only a generous safety-net budget: a policy issuing a
// call with its own tighter per-operation deadline should use
// context.WithTimeout, since http.Client.Do honors a request's context
// deadline independent of the client-level Timeout.
//
// The destination guard is off by default (see HTTPClientDestinationGuardConfig) since not every
// policy dials a tenant/user-supplied URL. A policy whose outbound target
// comes from request-derived or tenant-configured data — as opposed to a
// fixed, operator-configured backend — should have its operator enable SSRF
// guarding here; see ssrf-prevention.md.
type HTTPClientConfig struct {
	Pooling          HTTPClientPoolingConfig          `koanf:"pooling"`
	Timeouts         HTTPClientTimeoutsConfig         `koanf:"timeouts"`
	TLS              HTTPClientTLSConfig              `koanf:"tls"`
	Proxy            HTTPClientProxyConfig            `koanf:"proxy"`
	DestinationGuard HTTPClientDestinationGuardConfig `koanf:"destination_guard"`
}

// HTTPClientPoolingConfig mirrors httpclient.PoolingConfig.
type HTTPClientPoolingConfig struct {
	MaxIdleConns        int           `koanf:"max_idle_conns"`
	MaxIdleConnsPerHost int           `koanf:"max_idle_conns_per_host"`
	MaxConnsPerHost     int           `koanf:"max_conns_per_host"`
	IdleConnTimeout     time.Duration `koanf:"idle_conn_timeout"`
	KeepAlive           time.Duration `koanf:"keep_alive"`
	DisableKeepAlives   bool          `koanf:"disable_keep_alives"`
	// EnableHTTP2 opts into HTTP/2. See httpclient.PoolingConfig.EnableHTTP2's doc comment
	// on the HTTP/2 connection-coalescing caveat before enabling.
	EnableHTTP2 bool `koanf:"enable_http2"`
}

// HTTPClientTimeoutsConfig mirrors httpclient.TimeoutsConfig.
type HTTPClientTimeoutsConfig struct {
	Overall          time.Duration `koanf:"overall"` // safety-net only; see HTTPClientConfig's doc comment
	Dial             time.Duration `koanf:"dial"`
	TLSHandshake     time.Duration `koanf:"tls_handshake"`
	ResponseHeader   time.Duration `koanf:"response_header"`
	ExpectContinue   time.Duration `koanf:"expect_continue"`
	MaxResponseBytes int64         `koanf:"max_response_bytes"` // 0 = package default (10MiB); negative disables the bound
}

// HTTPClientTLSConfig mirrors the TOML-expressible subset of httpclient.TLSConfig.
type HTTPClientTLSConfig struct {
	MinVersion       string `koanf:"min_version"`       // one of "TLS1_0".."TLS1_3"
	MaxVersion       string `koanf:"max_version"`       // one of "TLS1_0".."TLS1_3"
	CipherSuites     string `koanf:"cipher_suites"`     // comma-separated Go crypto/tls cipher suite names; TLS 1.2 and below only
	CurvePreferences string `koanf:"curve_preferences"` // comma-separated, e.g. "X25519MLKEM768,X25519,P-256"
	RootCAFile       string `koanf:"root_ca_file"`      // PEM CA bundle; empty uses the system root pool
	ClientCertFile   string `koanf:"client_cert_file"`  // mTLS to the origin; both cert and key must be set together
	ClientKeyFile    string `koanf:"client_key_file"`
	// InsecureSkipVerify disables certificate chain and hostname verification for EVERY
	// outbound call every policy makes through this client. Off by default. Prefer
	// root_ca_file to trust a specific private CA; this is for development and test
	// environments.
	InsecureSkipVerify bool `koanf:"insecure_skip_verify"`
	// InsecureSkipHostnameVerify skips only the check that a server's certificate names the
	// host being dialed. The certificate chain, validity dates and server-auth usage are
	// still verified against root_ca_file (or the system roots). Off by default; it suits a
	// private CA whose certificates do not carry the names the policies dial. Setting it
	// together with insecure_skip_verify is rejected, since that already skips every check.
	InsecureSkipHostnameVerify bool `koanf:"insecure_skip_hostname_verify"`
}

// HTTPClientProxyConfig mirrors the TOML-expressible subset of httpclient.ProxyConfig.
type HTTPClientProxyConfig struct {
	// Mode selects how the proxy is determined: "none" (default), "environment"
	// (HTTP_PROXY/HTTPS_PROXY/NO_PROXY), or "url" (URL/Username/Password/NoProxy below).
	Mode     string   `koanf:"mode"`
	URL      string   `koanf:"url"`
	Username string   `koanf:"username"`
	Password string   `koanf:"password"`
	NoProxy  []string `koanf:"no_proxy"` // exact host, ".suffix", or CIDR entries; only used when mode == "url"

	TLS HTTPClientProxyTLSConfig `koanf:"tls"`

	// Egress states how origin-destination SSRF risk is handled when a forward proxy is
	// also configured: "delegated" (trust the proxy's own egress controls) or
	// "manual_connect" (validate the origin locally before ever issuing CONNECT). Must be
	// set explicitly whenever Mode != "none" and SSRF.Enabled — httpclient.New fails
	// closed at startup otherwise rather than silently choosing one.
	Egress string `koanf:"egress"`
}

// HTTPClientProxyTLSConfig mirrors httpclient.ProxyTLSConfig (the proxy's own TLS
// handshake, fully decoupled from the origin TLS handshake in HTTPClientTLSConfig).
type HTTPClientProxyTLSConfig struct {
	RootCAFile         string `koanf:"root_ca_file"`
	ClientCertFile     string `koanf:"client_cert_file"`
	ClientKeyFile      string `koanf:"client_key_file"`
	InsecureSkipVerify bool   `koanf:"insecure_skip_verify"`
}

// HTTPClientDestinationGuardConfig mirrors the TOML-expressible subset of httpclient.DestinationGuardConfig. Off by
// default — see HTTPClientConfig's doc comment on when a policy's operator should enable it.
type HTTPClientDestinationGuardConfig struct {
	Enabled bool `koanf:"enabled"`
	// Preset selects a built-in netguard policy: "permit_private_block_metadata" (a
	// backend that is normally private — a ClusterIP, a service-DNS name, localhost —
	// stays reachable; only link-local/metadata/unspecified/multicast are refused) or
	// "public_only" (stricter: every private/loopback/link-local/CGNAT address is
	// refused, for a URL expected to point at the public internet). Required when Enabled
	// is true. Custom CIDR allow/deny lists have no natural TOML shape and are not
	// exposed here — use the httpclient/netguard packages directly in code for that.
	Preset         string   `koanf:"preset"`
	MaxRedirects   int      `koanf:"max_redirects"`
	AllowedSchemes []string `koanf:"allowed_schemes"` // empty defaults to {"https"}
}

// MetricsConfig holds Prometheus metrics server configuration
type MetricsConfig struct {
	// Enabled indicates whether the metrics server should be started
	Enabled bool `koanf:"enabled"`

	// Port is the port for the metrics HTTP server
	Port int `koanf:"port"`
}

// OTLP transports for TracingConfig.Protocol.
const (
	TracingProtocolGRPC = "grpc"
	TracingProtocolHTTP = "http"
)

// TracingConfig holds OpenTelemetry tracing configuration
type TracingConfig struct {
	// Enabled toggles tracing on/off
	Enabled bool `koanf:"enabled"`

	// Endpoint is the OTLP collector endpoint (host:port): the gRPC port (4317) for
	// protocol "grpc", the HTTP port (4318) for protocol "http".
	Endpoint string `koanf:"endpoint"`

	// Protocol is the OTLP transport: "grpc" (default) or "http" (OTLP/HTTP protobuf,
	// POST /v1/traces). Collectors that accept only OTLP/HTTP need "http".
	Protocol string `koanf:"protocol"`

	// Insecure indicates whether to use an insecure connection (no TLS)
	Insecure bool `koanf:"insecure"`

	// ServiceVersion is the service version reported to the tracing backend
	ServiceVersion string `koanf:"service_version"`

	// BatchTimeout is the export batch timeout
	BatchTimeout time.Duration `koanf:"batch_timeout"`

	// MaxExportBatchSize is the maximum batch size for exports
	MaxExportBatchSize int `koanf:"max_export_batch_size"`

	// SamplingRate is the ratio of requests to sample (0.0 to 1.0)
	// 1.0 = sample all requests, 0.1 = sample 10% of requests
	// If set to 0 or not specified, defaults to 1.0 (sample all)
	SamplingRate float64 `koanf:"sampling_rate"`

	// ResourceAttributes are OpenTelemetry resource attributes attached to every
	// exported span, e.g. {"deployment.environment": "prod"}. The same block is
	// read by the gateway-controller to configure the router's (Envoy's) resource
	// detector, so one setting covers both components. Attributes discovered from
	// the environment (OTEL_RESOURCE_ATTRIBUTES) are still honoured, but these
	// take precedence.
	ResourceAttributes map[string]string `koanf:"resource_attributes"`

	// GenAI configures the GenAI, MCP and A2A client spans ([tracing.genai]).
	GenAI GenAITracingConfig `koanf:"genai"`
}

// GenAITracingConfig configures the spans the policy engine records for calls to
// LLM providers, MCP servers and A2A agents, following the OpenTelemetry GenAI and
// MCP semantic conventions. It applies only when tracing is enabled.
type GenAITracingConfig struct {
	// Enabled records a client span per LLM, MCP or A2A call. To read token usage
	// and the response metadata, the engine reads the request and response bodies
	// of LLM provider and MCP routes even when no policy needs them.
	Enabled bool `koanf:"enabled"`

	// CaptureContent records prompts, completions and tool arguments and results
	// on the spans. Off by default: they can hold personal or confidential data.
	CaptureContent bool `koanf:"capture_content"`

	// MaxContentBytes caps each captured content attribute; longer content is
	// truncated.
	MaxContentBytes int `koanf:"max_content_bytes"`
}

// ServerConfig holds ext_proc server configuration
type ServerConfig struct {
	// Mode is the connection mode: "uds" (default) or "tcp"
	// In UDS mode, the socket path is a constant (not configurable)
	Mode string `koanf:"mode"`

	// ExtProcPort is the port for the ext_proc gRPC server (TCP mode only)
	ExtProcPort int `koanf:"extproc_port"`

	// MaxRecvMsgBytes and MaxSendMsgBytes bound one ext_proc message in each
	// direction. Both must accommodate the larger of the two body decompression
	// ceilings plus ExtProcMessageOverheadBytes, because both directions carry both
	// kinds of body: the engine receives a request body and may return a mutated one,
	// then receives a response body and may return a mutated one.
	//
	// They exist because gRPC's defaults are not this service's threat model — the
	// receive default is 4 MiB regardless of how the body ceilings are configured, and
	// the send default is unbounded.
	MaxRecvMsgBytes int64 `koanf:"max_recv_msg_bytes"`
	MaxSendMsgBytes int64 `koanf:"max_send_msg_bytes"`

	// MaxConcurrentStreams bounds concurrent in-flight ext_proc calls. See
	// DefaultMaxConcurrentStreams for why this is a generous bound rather than a
	// load-shedding knob.
	MaxConcurrentStreams uint32 `koanf:"max_concurrent_streams"`
}

// RequiredExtProcMessageBytes is the smallest message limit coherent with the
// configured body ceilings. Both directions are sized off the larger ceiling, since
// each carries request and response bodies alike.
//
// The addition cannot overflow: Validate rejects a ceiling above
// maxConfigurableDecompressedBytes before reaching here. That ordering matters — an
// overflowed sum would be *negative*, and a negative requirement compares below every
// configured message limit, so the coherence checks that follow would pass an absurd
// ceiling instead of refusing it.
func (p PolicyEngine) RequiredExtProcMessageBytes() int64 {
	ceiling := p.RequestBody.MaxDecompressedBytes
	if p.ResponseBody.MaxDecompressedBytes > ceiling {
		ceiling = p.ResponseBody.MaxDecompressedBytes
	}
	return ceiling + ExtProcMessageOverheadBytes
}

// PythonExecutorConfig holds configuration for the Python executor bridge.
// The Policy Engine uses this to connect to the Python executor process.
type PythonExecutorConfig struct {
	Server  PythonExecutorServerConfig `koanf:"server"`
	Timeout time.Duration              `koanf:"timeout"`
}

// PythonExecutorServerConfig holds Python executor connection configuration
type PythonExecutorServerConfig struct {
	// Mode is the connection mode: "uds" (default) or "tcp"
	Mode string `koanf:"mode"`

	// Port is the TCP port for the Python executor gRPC server (TCP mode only)
	Port int `koanf:"port"`

	// Host is the TCP host for the Python executor (TCP mode only, default: "localhost")
	Host string `koanf:"host"`

	// Path is the Unix Domain Socket path (UDS mode only)
	Path string `koanf:"path"`
}

// AdminConfig holds admin HTTP server configuration
type AdminConfig struct {
	// Enabled indicates whether the admin server should be started
	Enabled bool `koanf:"enabled"`

	// Port is the port for the admin HTTP server
	Port int `koanf:"port"`

	// AllowedIPs is a list of IP addresses allowed to access the admin API
	// Defaults to localhost only (127.0.0.1 and ::1)
	AllowedIPs []string `koanf:"allowed_ips"`

	// Pprof gates the Go runtime profiling endpoints served on this admin server.
	Pprof PprofConfig `koanf:"pprof"`

	// ConfigDump gates the /config_dump endpoint served on this admin server.
	ConfigDump ConfigDumpConfig `koanf:"config_dump"`

	// TLS starts a second, TLS-only listener on TLS.Port serving the same
	// routes as the plaintext listener on Port. Off by default.
	TLS AdminTLSConfig `koanf:"tls"`
}

// AdminTLSConfig holds configuration for an additional TLS listener for the
// admin HTTP server. It is served alongside — not instead of — the plaintext
// listener on AdminConfig.Port, so enabling it never breaks an existing
// plaintext deployment.
type AdminTLSConfig struct {
	// Enabled starts the TLS listener on Port. Off by default: no certificate
	// is provisioned by default, and the plaintext listener keeps working
	// either way.
	Enabled bool `koanf:"enabled"`

	// Port is the port for the TLS admin listener. Must differ from every
	// other configured policy-engine port (admin.port, server.extproc_port,
	// metrics.port).
	Port int `koanf:"port"`

	// CertPath and KeyPath are the PEM-encoded server certificate and private
	// key for the TLS listener. Required when Enabled.
	CertPath string `koanf:"cert_path"`
	KeyPath  string `koanf:"key_path"`

	// MinimumProtocolVersion and MaximumProtocolVersion bound the negotiated
	// TLS version: one of "TLS1_0", "TLS1_1", "TLS1_2", "TLS1_3". Same
	// vocabulary as the router's downstream_tls/upstream_tls for consistency
	// within this shared config file.
	MinimumProtocolVersion string `koanf:"minimum_protocol_version"`
	MaximumProtocolVersion string `koanf:"maximum_protocol_version"`

	// Ciphers is a comma-separated list of Go crypto/tls cipher suite names
	// (e.g. "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256"), restricting which
	// suites this listener will negotiate. Empty by default, meaning Go's own
	// secure default set/order applies. Only affects TLS 1.2 and below —
	// TLS 1.3 suite selection is not configurable in Go's crypto/tls.
	//
	// Note this is a different naming scheme than the router's ciphers field
	// (OpenSSL/BoringSSL names like "ECDHE-ECDSA-AES128-GCM-SHA256"): this
	// listener is served by Go's own crypto/tls, not Envoy, so it uses Go's
	// canonical cipher suite names — see crypto/tls.CipherSuites for the
	// supported list.
	Ciphers string `koanf:"ciphers"`

	// EcdhCurves is a comma-separated list of TLS 1.3 key-exchange groups,
	// most preferred first. Defaults to the hybrid post-quantum group
	// ("X25519MLKEM768", FIPS 203 ML-KEM-768 + X25519) first, with classical
	// fallbacks after (e.g. "X25519MLKEM768,X25519,P-256").
	//
	// Unlike the router's EcdhCurves (gateway-controller/pkg/config), this
	// listener is served directly by this process's own Go crypto/tls
	// (1.23+ implements X25519MLKEM768 natively) rather than pushed as xDS
	// config to a separate Envoy process, so defaulting to the hybrid group
	// here carries none of the "already-running peer NACKs the update" risk
	// documented on the router's EcdhCurves field — TLS 1.3 negotiation
	// simply falls back to a later classical entry in this same list for a
	// client that doesn't offer the hybrid group.
	EcdhCurves string `koanf:"ecdh_curves"`
}

// ConfigDumpConfig gates the /config_dump endpoint served on the admin HTTP
// server. Disabled by default — /health and other admin routes are unaffected
// by this flag; when disabled, /config_dump returns 404 rather than a payload.
type ConfigDumpConfig struct {
	Enabled bool `koanf:"enabled"`
}

// PprofConfig gates the Go runtime profiling endpoints (net/http/pprof) served on
// the admin HTTP server. Disabled by default; when disabled the /debug/pprof/*
// routes are not registered at all (they return 404, not 403).
type PprofConfig struct {
	// Enabled registers the /debug/pprof/* handlers on the admin server.
	Enabled bool `koanf:"enabled"`

	// BlockProfileRate is passed to runtime.SetBlockProfileRate (0 = block profiling off).
	BlockProfileRate int `koanf:"block_profile_rate"`

	// MutexProfileFraction is passed to runtime.SetMutexProfileFraction (0 = mutex profiling off).
	MutexProfileFraction int `koanf:"mutex_profile_fraction"`
}

// ConfigModeConfig specifies how policy chains are configured
type ConfigModeConfig struct {
	// Mode can be "file" or "xds"
	Mode string `koanf:"mode"`
}

// XDSConfig holds xDS client configuration
type XDSConfig struct {
	// ConnectTimeout is the timeout for establishing initial connection
	ConnectTimeout time.Duration `koanf:"connect_timeout"`

	// RequestTimeout is the timeout for individual xDS requests
	RequestTimeout time.Duration `koanf:"request_timeout"`

	// InitialReconnectDelay is the initial delay before reconnecting
	InitialReconnectDelay time.Duration `koanf:"initial_reconnect_delay"`

	// MaxReconnectDelay is the maximum delay between reconnection attempts
	MaxReconnectDelay time.Duration `koanf:"max_reconnect_delay"`

	// KeepaliveTime is how long the connection to the xDS server may be idle
	// before the client sends an HTTP/2 PING. Without it a connection that
	// dies silently leaves the client blocked in Recv and it stops receiving
	// config. Must be at least gateway-controller's keepalive MinTime (5s).
	KeepaliveTime time.Duration `koanf:"keepalive_time"`

	// KeepaliveTimeout is how long the client waits for the PING ack before
	// closing the connection and reconnecting.
	KeepaliveTimeout time.Duration `koanf:"keepalive_timeout"`

	// TLS configuration
	TLS XDSTLSConfig `koanf:"tls"`
}

// XDSTLSConfig holds TLS configuration for xDS connection
type XDSTLSConfig struct {
	// Enabled indicates whether to use TLS
	Enabled bool `koanf:"enabled"`

	// CertPath is the path to the TLS certificate file
	CertPath string `koanf:"cert_path"`

	// KeyPath is the path to the TLS private key file
	KeyPath string `koanf:"key_path"`

	// CAPath is the path to the CA certificate for server verification
	CAPath string `koanf:"ca_path"`

	// Ciphers is a comma-separated list of Go crypto/tls cipher suite names
	// (e.g. "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256"), restricting which
	// suites this client offers. Empty by default -- Go's own secure default
	// set/order applies. Only affects TLS 1.2 and below; TLS 1.3 suite
	// selection is not configurable in Go's crypto/tls. Parsed with the same
	// ParseAdminCiphers helper the admin TLS listener uses (config.go),
	// reused here rather than duplicated.
	Ciphers string `koanf:"ciphers"`

	// EcdhCurves is a comma-separated list of TLS 1.3 key-exchange groups
	// this client offers, most preferred first. Defaults to the hybrid
	// post-quantum group ("X25519MLKEM768", FIPS 203 ML-KEM-768 + X25519)
	// first, with classical fallbacks after (e.g. "X25519MLKEM768,X25519,P-256").
	// This is Go's own crypto/tls (1.23+ implements X25519MLKEM768
	// natively), so a peer that doesn't offer the hybrid group simply falls
	// back to a later classical entry in this same list rather than failing
	// the handshake.
	EcdhCurves string `koanf:"ecdh_curves"`
}

// FileConfigConfig holds file-based configuration settings
type FileConfigConfig struct {
	// Path is the path to the policy chains YAML file
	Path string `koanf:"path"`
}

// LoggingConfig holds logging configuration
type LoggingConfig struct {
	// Level can be "debug", "info", "warn", "error"
	Level string `koanf:"level"`

	// Format can be "json" or "text"
	Format string `koanf:"format"`
}

// AccessLogsServiceConfig holds access logs service configuration
type AccessLogsServiceConfig struct {
	Mode string `koanf:"mode"` // Connection mode: "uds" (default) or "tcp"
	// ServerPort overrides the fixed ALS listener port (collector.ServerPort, 18090),
	// used only in "tcp" mode. Deprecated: no longer defaulted here or documented in
	// config-template.toml/Helm charts, so new deployments have no way to discover or
	// set it. Kept solely so a config that already sets it explicitly keeps working;
	// leave unset (0) to use the fixed port. Must match the gateway-controller's
	// collector.server.port override, or the two sides will fail to connect.
	ServerPort            int           `koanf:"server_port"`
	ShutdownTimeout       time.Duration `koanf:"shutdown_timeout"`
	PublicKeyPath         string        `koanf:"public_key_path"`
	PrivateKeyPath        string        `koanf:"private_key_path"`
	ALSPlainText          bool          `koanf:"als_plain_text"`
	ExtProcMaxMessageSize int           `koanf:"max_message_size"`
	ExtProcMaxHeaderLimit int           `koanf:"max_header_limit"`
	// BufferFlushInterval is Envoy's access-log flush interval in nanoseconds. The
	// gateway-controller configures Envoy with it; the policy engine reads it only to
	// check that collector.correlation_store.ttl is longer.
	BufferFlushInterval int64 `koanf:"buffer_flush_interval"`
}

// Load loads configuration from one or more files layered over built-in defaults.
// Priority: Config files > Defaults.
//
// Files are merged in the order given with last-wins precedence: a key set in a
// later file overrides the same key from an earlier file. Merge semantics follow
// koanf — nested tables (maps) deep-merge, while list/array values are replaced
// wholesale, not appended. A field may be overridden across files with a different
// representation — e.g. a numeric value in the base and an {{ env }} token (a string)
// in an overlay — and still resolve, because types are only checked after
// interpolation by the weakly-typed unmarshal (a non-coercible value still fails there).
//
// At least one config file path is required; each must exist and parse. The loader
// fails closed rather than silently running on built-in defaults when no file is
// supplied. {{ env }} / {{ file }} interpolation runs once, after all files are
// merged, so a token declared in an earlier file can be resolved by a later overlay.
//
// The configuration supports Go-style duration strings (e.g., "10s", "5m", "1h")
// for all duration fields. The DecodeHook automatically converts string durations
// to time.Duration values before assignment.
func Load(configPaths ...string) (*Config, error) {
	cfg := defaultConfig()

	if len(configPaths) == 0 {
		return nil, fmt.Errorf("at least one config file path is required")
	}

	// Deliberately NOT koanf StrictMerge: strict merging compares the raw parsed
	// types across files, but an {{ env }} / {{ file }} interpolation token is a
	// string until it is resolved after the merge — so strict merging would reject a
	// numeric/bool field that one file sets natively and another overrides with a
	// token. Cross-file type errors are instead caught downstream by the weakly-typed
	// unmarshal and Validate.
	k := koanf.New(".")

	if err := k.Load(confmap.Provider(defaultResolvableConfig(), "."), nil); err != nil {
		return nil, fmt.Errorf("failed to seed resolvable config defaults: %w", err)
	}

	// Load each config file in order. Successive loads deep-merge maps and replace
	// arrays, giving last-wins precedence for keys set in more than one file.
	for _, configPath := range configPaths {
		if err := k.Load(file.Provider(configPath), toml.Parser()); err != nil {
			return nil, fmt.Errorf("failed to load config file %q: %w", configPath, err)
		}
	}

	// Resolve Go template tokens ({{ env }} / {{ file }}) in string leaves of the
	// file-loaded config before unmarshalling; fails closed on a missing required
	// value or a disallowed/oversize file. A token-free config is a no-op. Must run
	// before the RawConfig capture below so policies see resolved values in ${config}
	// expressions.
	k, err := interpolate(k)
	if err != nil {
		return nil, err
	}

	// Unknown keys in the health tables would otherwise be silently ignored and leave
	// the defaults in effect. Fail loudly instead.
	if err := checkHealthKeys(k); err != nil {
		return nil, err
	}

	// Unmarshal into pre-populated config struct with defaults
	// Koanf will merge: fields from file/env overwrite defaults, unset fields keep defaults
	if err := k.UnmarshalWithConf("", cfg, koanf.UnmarshalConf{
		DecoderConfig: &mapstructure.DecoderConfig{
			TagName:          "koanf",
			WeaklyTypedInput: true,
			Result:           cfg,
			DecodeHook:       mapstructure.StringToTimeDurationHookFunc(),
		},
	}); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	// Capture complete raw config for CEL ${config} expression resolution.
	// Uses the interpolated instance so ${config} expressions resolve to the
	// materialized values, not the literal {{ ... }} tokens.
	cfg.PolicyEngine.RawConfig = k.Raw()
	// A policy parameter may still reference the destination guard under its
	// previous name (${config.policy_engine.http_client.ssrf...}); keep that path
	// resolving to the migrated table. Raw() is a copy, so k is unaffected.
	configcompat.AliasLegacyDestinationGuard(cfg.PolicyEngine.RawConfig, "policy_engine")

	// Validate
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return cfg, nil
}

// interpolate resolves Go template tokens ({{ env }} / {{ file }}) in the merged
// config and returns a fresh koanf instance holding the expanded values. It uses a
// new instance (rather than reloading into k) so no un-expanded leaves survive. The
// file-source allowlist is the policy-engine default, overridable via the shared
// APIP_CONFIG_FILE_SOURCE_ALLOWLIST env var. Resolved values are never logged; only
// reference counts are emitted at info level.
func interpolate(k *koanf.Koanf) (*koanf.Koanf, error) {
	opts := configinterpolate.Options{
		FileAllowlist: configinterpolate.ResolveAllowlist(defaultFileSourceAllowlist),
	}
	expanded, stats, err := configinterpolate.Expand(k.Raw(), opts)
	if err != nil {
		return nil, fmt.Errorf("config interpolation failed: %w", err)
	}

	// http_client.destination_guard shipped under an earlier name; a config that
	// still uses it keeps working, with a deprecation warning.
	deprecated, err := configcompat.MigrateDestinationGuard(expanded, "policy_engine")
	if err != nil {
		return nil, err
	}
	if deprecated != "" {
		slog.Warn("Deprecated configuration key; rename it to http_client.destination_guard",
			slog.String("key", deprecated))
	}

	out := koanf.New(".")
	if err := out.Load(confmap.Provider(expanded, "."), nil); err != nil {
		return nil, fmt.Errorf("failed to reload interpolated config: %w", err)
	}
	if stats.Fields > 0 {
		slog.Info("config interpolation complete",
			slog.Int("env_refs", stats.EnvRefs),
			slog.Int("file_refs", stats.FileRefs),
			slog.Int("fields", stats.Fields))
	}
	return out, nil
}

// DefaultLLMCostPricingFile is the model-pricing file the llm-cost policy fallback
const DefaultLLMCostPricingFile = "/etc/policy-engine/llm-pricing/model_prices.json"

// DefaultAzureLLMCostPricingFile is the model-pricing file the azure-llm-cost policy
// fallback; it shares the llm-cost pricing file.
const DefaultAzureLLMCostPricingFile = DefaultLLMCostPricingFile

// defaultResolvableConfig returns defaults for config keys that policy definitions
// reference via ${config...} system-parameter markers
func defaultResolvableConfig() map[string]interface{} {
	return map[string]interface{}{
		"policy_configurations.llm_cost_v1.pricing_file":       DefaultLLMCostPricingFile,
		"policy_configurations.azure_llm_cost_v1.pricing_file": DefaultAzureLLMCostPricingFile,
	}
}

// defaultMaskedHeaders returns the header names whose values traffic logging redacts
func defaultMaskedHeaders() []string {
	return []string{"authorization", "x-api-key", "x-jwt-assertion"}
}

// defaultTrafficLogFileConfig returns the defaults for the "file" traffic-log sink.
// Path is intentionally empty: it is required only when the sink is selected, and a
// default path would create a file nobody asked for.
func defaultTrafficLogFileConfig() TrafficLogFileConfig {
	return TrafficLogFileConfig{
		Path: "",
		// 100 MiB live + 100 MiB backup = 200 MiB worst case, comfortably under a
		// modest emptyDir sizeLimit while still holding a useful window of traffic.
		MaxSizeMB: 100,
	}
}

// defaultTrafficLogHTTPConfig returns the defaults for the "http" traffic-log sink.
// Endpoint is intentionally empty: it is required only when the sink is selected.
func defaultTrafficLogHTTPConfig() TrafficLogHTTPConfig {
	return TrafficLogHTTPConfig{
		Endpoint:    "",
		ContentType: "application/x-ndjson",
		// 100 events / 1 MiB / 5s: small enough that a low-traffic gateway still
		// delivers promptly, large enough that a busy one is not doing a POST per
		// request.
		BatchMaxEvents: 100,
		BatchMaxBytes:  1 << 20,
		FlushInterval:  5 * time.Second,
		// 10k lines is roughly 100 MiB at the 10 KiB/line worst case — enough to
		// ride out a short receiver blip without letting a long outage grow the
		// heap without bound.
		QueueCapacity:  10000,
		OnQueueFull:    QueueDropNew,
		RequestTimeout: 10 * time.Second,
		MaxRetries:     3,
		RetryBackoff:   time.Second,
		// Half: retry freely while the queue is shallow, stop once it is filling.
		RetryAbortQueueRatio: DefaultTrafficLogRetryAbortQueueRatio,
		Auth:                 TrafficLogHTTPAuthConfig{Type: TrafficLogAuthNone},
		TLS:                  TrafficLogHTTPTLSConfig{},
	}
}

// defaultPolicyEventsConfig returns the [policy_engine.policy_events] defaults:
// on, passes off, a rotating file on the runtime's own volume.
func defaultPolicyEventsConfig() PolicyEventsConfig {
	file := defaultTrafficLogFileConfig()
	file.Path = DefaultPolicyEventsFilePath
	return PolicyEventsConfig{
		Enabled:       true,
		IncludePasses: false,
		Outputs:       []string{TrafficLogSinkFile},
		File:          file,
		OTel: OTelPublisherConfig{
			Endpoint:             "http://otel-collector:4318/v1/logs",
			ServiceName:          "gateway-runtime",
			BatchSize:            100,
			FlushInterval:        5 * time.Second,
			QueueCapacity:        10000,
			OnQueueFull:          QueueDropNew,
			Timeout:              10 * time.Second,
			MaxRetries:           3,
			RetryBackoff:         time.Second,
			RetryAbortQueueRatio: DefaultOTelRetryAbortQueueRatio,
			Compression:          OTelCompressionNone,
		},
		HTTP: defaultTrafficLogHTTPConfig(),
	}
}

// defaultAccessLogsServiceConfig returns the default policy-engine ALS receiver tuning.
// Shared by the collector (canonical) and the deprecated [analytics].access_logs_service
// alias so a partial alias override migrates cleanly.
func defaultAccessLogsServiceConfig() AccessLogsServiceConfig {
	return AccessLogsServiceConfig{
		Mode:                  "",
		ShutdownTimeout:       600 * time.Second,
		PublicKeyPath:         "",
		PrivateKeyPath:        "",
		ALSPlainText:          true,
		ExtProcMaxMessageSize: 1000000000,
		ExtProcMaxHeaderLimit: 8192,
		BufferFlushInterval:   int64(time.Second),
	}
}

// defaultCorrelationStoreConfig returns the default ext_proc→ALS correlation-store
// tuning. See CorrelationStoreConfig for the reasoning behind each default.
func defaultCorrelationStoreConfig() CorrelationStoreConfig {
	return CorrelationStoreConfig{
		Mode:            CorrelationStoreModeAuto,
		Capacity:        20000,
		TTL:             30 * time.Second,
		Shards:          32,
		MaxPayloadBytes: 256 << 10,
		MaxBodyBytes:    16 << 20,
		MaxEntryAge:     5 * time.Minute,
	}
}

// defaultConfig returns a Config struct with default configuration values
func defaultConfig() *Config {
	return &Config{
		PolicyEngine: PolicyEngine{
			LLMErrors:    LLMErrorsConfig{EnableOpenAIFormat: true},
			PolicyEvents: defaultPolicyEventsConfig(),
			Server: ServerConfig{
				Mode:        "",
				ExtProcPort: 9001,
				// MaxRecvMsgBytes and MaxSendMsgBytes are deliberately left zero: Validate
				// derives them from the effective body ceilings, and a default here would
				// pre-empt that derivation. Since Load starts from this config, a non-zero
				// default is indistinguishable from an operator's explicit choice — so
				// raising request_body.max_decompressed_bytes would fail startup demanding
				// the message limits be restated, instead of following the ceiling up.
				MaxConcurrentStreams: DefaultMaxConcurrentStreams,
			},
			Admin: AdminConfig{
				Enabled:    true,
				Port:       9002,
				AllowedIPs: []string{"*"},
				Pprof: PprofConfig{
					Enabled:              false,
					BlockProfileRate:     0,
					MutexProfileFraction: 0,
				},
				ConfigDump: ConfigDumpConfig{
					Enabled: false,
				},
				TLS: AdminTLSConfig{
					Enabled:                false,
					Port:                   9004,
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					Ciphers:                "",
					EcdhCurves:             "X25519MLKEM768,X25519,P-256",
				},
			},
			Metrics: MetricsConfig{
				Enabled: false,
				Port:    9003,
			},
			ConfigMode: ConfigModeConfig{
				Mode: "xds",
			},
			XDS: XDSConfig{
				ConnectTimeout:        10 * time.Second,
				RequestTimeout:        5 * time.Second,
				InitialReconnectDelay: 1 * time.Second,
				MaxReconnectDelay:     60 * time.Second,
				KeepaliveTime:         30 * time.Second,
				KeepaliveTimeout:      10 * time.Second,
				TLS: XDSTLSConfig{
					Enabled:    false,
					EcdhCurves: "X25519MLKEM768,X25519,P-256",
				},
			},
			FileConfig: FileConfigConfig{
				Path: "",
			},
			Logging: LoggingConfig{
				Level:  "info",
				Format: "text",
			},
			Health: HealthConfig{
				CacheTTL:       3 * time.Second,
				XDSConnection:  HealthXDSConnectionConfig{Grace: 5 * time.Minute},
				PythonExecutor: HealthPythonExecutorConfig{CheckTimeout: 2 * time.Second},
			},
			PythonExecutor: PythonExecutorConfig{
				Server: PythonExecutorServerConfig{
					Mode: "",
					Port: 9010,
					Host: "localhost",
				},
				Timeout: 30 * time.Second,
			},
			HTTPClient: HTTPClientConfig{
				Pooling: HTTPClientPoolingConfig{
					MaxIdleConns:        100,
					MaxIdleConnsPerHost: 10,
					MaxConnsPerHost:     100,
					IdleConnTimeout:     90 * time.Second,
					KeepAlive:           30 * time.Second,
				},
				Timeouts: HTTPClientTimeoutsConfig{
					Overall:        30 * time.Second, // safety-net only; see HTTPClientConfig's doc comment
					Dial:           10 * time.Second,
					TLSHandshake:   10 * time.Second,
					ResponseHeader: 10 * time.Second,
					ExpectContinue: 1 * time.Second,
				},
				TLS: HTTPClientTLSConfig{
					MinVersion:       "TLS1_2",
					MaxVersion:       "TLS1_3",
					CurvePreferences: "",
				},
				Proxy: HTTPClientProxyConfig{
					Mode: "none",
				},
				DestinationGuard: HTTPClientDestinationGuardConfig{
					Enabled: false,
				},
			},
			TracingServiceName: "policy-engine",
			RequestBody: BodyConfig{
				MaxDecompressedBytes: DefaultMaxDecompressedBytes,
			},
			ResponseBody: BodyConfig{
				MaxDecompressedBytes: DefaultMaxDecompressedBytes,
			},
		},
		Collector: CollectorConfig{
			RequestBody:      false,
			ResponseBody:     false,
			RequestHeaders:   false,
			ResponseHeaders:  false,
			Server:           defaultAccessLogsServiceConfig(),
			CorrelationStore: defaultCorrelationStoreConfig(),
		},
		TrafficLogging: TrafficLoggingConfig{
			Enabled: false,
			// Default to stdout so an existing deployment that upgrades without
			// touching its config keeps byte-identical behavior.
			Outputs:         []string{TrafficLogSinkStdout},
			File:            defaultTrafficLogFileConfig(),
			HTTP:            defaultTrafficLogHTTPConfig(),
			ShutdownTimeout: DefaultTrafficLogShutdownTimeout,
			MaskedHeaders:   defaultMaskedHeaders(),
			MaxPayloadSize:  0,
			RequestHeaders:  false,
			RequestBody:     false,
			ResponseHeaders: false,
			ResponseBody:    false,
			ExcludeFields:   []string{},
			Properties:      map[string]string{},
			Template:        "",
		},
		Redis: counterstore.DefaultConfig(),
		Analytics: AnalyticsConfig{
			Enabled:           false,
			EnabledPublishers: []string{"moesif"},
			Publishers: AnalyticsPublishersConfig{
				Moesif: MoesifPublisherConfig{
					ApplicationID:      "",
					BaseURL:            "https://api.moesif.net",
					PublishInterval:    5,
					EventQueueSize:     10000,
					BatchSize:          50,
					TimerWakeupSeconds: 3,
				},
				OTel: OTelPublisherConfig{
					Endpoint:       "http://otel-collector:4318/v1/logs",
					ServiceName:    "gateway-runtime",
					ServiceVersion: "",
					BatchSize:      100,
					FlushInterval:  5 * time.Second,
					QueueCapacity:  10000,
					OnQueueFull:    QueueDropNew,
					Timeout:        10 * time.Second,
					MaxRetries:     3,
					RetryBackoff:   time.Second,
					// Half: retry freely while the queue is shallow, stop once it fills.
					RetryAbortQueueRatio: DefaultOTelRetryAbortQueueRatio,
					Compression:          OTelCompressionNone,
				},
			},
			GRPCEventServerCfg: map[string]interface{}{
				"server_port":           18090,
				"buffer_flush_interval": 1000000000,
				"buffer_size_bytes":     16384,
				"grpc_request_timeout":  20000000000,
			},
			// Deprecated alias: default mirrors the collector so a partial
			// [analytics.access_logs_service] override migrates cleanly.
			AccessLogsServiceCfg: defaultAccessLogsServiceConfig(),
			AllowPayloads:        false,
			SendRequestBody:      false,
			SendResponseBody:     false,
		},
		Signing: SigningConfig{
			JWKSCacheMaxAge: DefaultJWKSCacheMaxAge,
		},
		TracingConfig: TracingConfig{
			Enabled:            false,
			Endpoint:           "otel-collector:4317",
			Protocol:           TracingProtocolGRPC,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       1 * time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
			GenAI: GenAITracingConfig{
				Enabled:         true,
				CaptureContent:  false,
				MaxContentBytes: 16384,
			},
		},
	}
}

// Validate validates the configuration
func (c *Config) Validate() error {
	// Validate policy engine connection mode
	switch c.PolicyEngine.Server.Mode {
	case "uds", "":
	case "tcp":
		if c.PolicyEngine.Server.ExtProcPort <= 0 || c.PolicyEngine.Server.ExtProcPort > 65535 {
			return fmt.Errorf("invalid extproc_port: %d (must be 1-65535)", c.PolicyEngine.Server.ExtProcPort)
		}
	default:
		return fmt.Errorf("server.mode must be 'uds' or 'tcp', got: %s", c.PolicyEngine.Server.Mode)
	}

	// Validate python executor config
	switch c.PolicyEngine.PythonExecutor.Server.Mode {
	case "uds", "":
	case "tcp":
		if c.PolicyEngine.PythonExecutor.Server.Host == "" {
			return fmt.Errorf("invalid policy_engine.python_executor.server.host: must be non-empty when mode = 'tcp'")
		}
		if c.PolicyEngine.PythonExecutor.Server.Port <= 0 || c.PolicyEngine.PythonExecutor.Server.Port > 65535 {
			return fmt.Errorf("invalid policy_engine.python_executor.server.port: %d (must be 1-65535)", c.PolicyEngine.PythonExecutor.Server.Port)
		}
	default:
		return fmt.Errorf("policy_engine.python_executor.server.mode must be 'uds' or 'tcp', got: %s", c.PolicyEngine.PythonExecutor.Server.Mode)
	}
	if c.PolicyEngine.PythonExecutor.Timeout <= 0 {
		return fmt.Errorf("policy_engine.python_executor.timeout must be positive")
	}

	// Validate admin config
	if c.PolicyEngine.Admin.Enabled {
		if c.PolicyEngine.Admin.Port <= 0 || c.PolicyEngine.Admin.Port > 65535 {
			return fmt.Errorf("invalid admin.port: %d (must be 1-65535)", c.PolicyEngine.Admin.Port)
		}
		// Only check port conflict if using TCP mode
		if c.PolicyEngine.Server.Mode == "tcp" && c.PolicyEngine.Admin.Port == c.PolicyEngine.Server.ExtProcPort {
			return fmt.Errorf("admin.port cannot be same as server.extproc_port")
		}
		if len(c.PolicyEngine.Admin.AllowedIPs) == 0 {
			return fmt.Errorf("admin.allowed_ips cannot be empty when admin is enabled")
		}

		// Validate admin TLS config
		if c.PolicyEngine.Admin.TLS.Enabled {
			if c.PolicyEngine.Admin.TLS.Port <= 0 || c.PolicyEngine.Admin.TLS.Port > 65535 {
				return fmt.Errorf("invalid admin.tls.port: %d (must be 1-65535)", c.PolicyEngine.Admin.TLS.Port)
			}
			if c.PolicyEngine.Admin.TLS.Port == c.PolicyEngine.Admin.Port {
				return fmt.Errorf("admin.tls.port cannot be same as admin.port")
			}
			if c.PolicyEngine.Server.Mode == "tcp" && c.PolicyEngine.Admin.TLS.Port == c.PolicyEngine.Server.ExtProcPort {
				return fmt.Errorf("admin.tls.port cannot be same as server.extproc_port")
			}
			if c.PolicyEngine.Admin.TLS.CertPath == "" {
				return fmt.Errorf("admin.tls.cert_path is required when admin.tls.enabled")
			}
			if c.PolicyEngine.Admin.TLS.KeyPath == "" {
				return fmt.Errorf("admin.tls.key_path is required when admin.tls.enabled")
			}
			if err := ValidateAdminTLSVersions(c.PolicyEngine.Admin.TLS.MinimumProtocolVersion, c.PolicyEngine.Admin.TLS.MaximumProtocolVersion); err != nil {
				return fmt.Errorf("admin.tls: %w", err)
			}
			if _, err := ParseAdminCiphers(c.PolicyEngine.Admin.TLS.Ciphers); err != nil {
				return fmt.Errorf("admin.tls.ciphers: %w", err)
			}
			if _, err := ParseAdminEcdhCurves(c.PolicyEngine.Admin.TLS.EcdhCurves); err != nil {
				return fmt.Errorf("admin.tls.ecdh_curves: %w", err)
			}
		}
	}

	// Validate metrics config
	if c.PolicyEngine.Metrics.Enabled {
		if c.PolicyEngine.Metrics.Port <= 0 || c.PolicyEngine.Metrics.Port > 65535 {
			return fmt.Errorf("invalid metrics.port: %d (must be 1-65535)", c.PolicyEngine.Metrics.Port)
		}
		// Only check port conflict if using TCP mode
		if c.PolicyEngine.Server.Mode == "tcp" && c.PolicyEngine.Metrics.Port == c.PolicyEngine.Server.ExtProcPort {
			return fmt.Errorf("metrics.port cannot be same as server.extproc_port")
		}
		if c.PolicyEngine.Metrics.Port == c.PolicyEngine.Admin.Port {
			return fmt.Errorf("metrics.port cannot be same as admin.port")
		}
		if c.PolicyEngine.Admin.TLS.Enabled && c.PolicyEngine.Metrics.Port == c.PolicyEngine.Admin.TLS.Port {
			return fmt.Errorf("metrics.port cannot be same as admin.tls.port")
		}
	}

	if c.PolicyEngine.RequestBody.MaxDecompressedBytes <= 0 {
		return fmt.Errorf("policy_engine.request_body.max_decompressed_bytes must be positive, got %d", c.PolicyEngine.RequestBody.MaxDecompressedBytes)
	}
	if c.PolicyEngine.ResponseBody.MaxDecompressedBytes <= 0 {
		return fmt.Errorf("policy_engine.response_body.max_decompressed_bytes must be positive, got %d", c.PolicyEngine.ResponseBody.MaxDecompressedBytes)
	}

	// Both ceilings feed RequiredExtProcMessageBytes, which adds
	// ExtProcMessageOverheadBytes to the larger of them. Bounding them here, before that
	// addition happens, is what keeps it total.
	for name, v := range map[string]int64{
		"request_body":  c.PolicyEngine.RequestBody.MaxDecompressedBytes,
		"response_body": c.PolicyEngine.ResponseBody.MaxDecompressedBytes,
	} {
		if v > maxConfigurableDecompressedBytes {
			return fmt.Errorf(
				"policy_engine.%s.max_decompressed_bytes is %d, which exceeds the maximum %d — "+
					"a larger ceiling cannot have the %d of ext_proc message overhead added to it "+
					"without overflowing",
				name, v, maxConfigurableDecompressedBytes, ExtProcMessageOverheadBytes)
		}
	}

	// ext_proc gRPC message and stream limits.
	//
	// Unset means "derive from the body ceilings" rather than "reject", so a Config built
	// in code (tests, embedders) stays usable and an operator who raises a body ceiling
	// does not also have to restate the message limits. Load() starts from
	// defaultConfig(), so a file-sourced config already carries values; this covers the
	// rest. Same normalise-then-validate shape as the router's
	// per_connection_buffer_limit_bytes.
	required := c.PolicyEngine.RequiredExtProcMessageBytes()
	if c.PolicyEngine.Server.MaxRecvMsgBytes == 0 {
		c.PolicyEngine.Server.MaxRecvMsgBytes = required
	}
	if c.PolicyEngine.Server.MaxSendMsgBytes == 0 {
		c.PolicyEngine.Server.MaxSendMsgBytes = required
	}
	if c.PolicyEngine.Server.MaxConcurrentStreams == 0 {
		c.PolicyEngine.Server.MaxConcurrentStreams = DefaultMaxConcurrentStreams
	}

	// An *explicit* value below the ceiling is still refused: a message limit under the
	// body a policy is allowed to buffer fails mid-request with ResourceExhausted, which
	// surfaces as a gateway fault on live traffic instead of a startup error naming the
	// two settings that disagree. Refusing to start is the cheaper failure.
	if c.PolicyEngine.Server.MaxRecvMsgBytes < required {
		return fmt.Errorf(
			"policy_engine.server.max_recv_msg_bytes is %d, which is below the %d required by the configured "+
				"body decompression ceilings plus %d of ext_proc message overhead",
			c.PolicyEngine.Server.MaxRecvMsgBytes, required, ExtProcMessageOverheadBytes)
	}
	if c.PolicyEngine.Server.MaxSendMsgBytes < required {
		return fmt.Errorf(
			"policy_engine.server.max_send_msg_bytes is %d, which is below the %d required by the configured "+
				"body decompression ceilings plus %d of ext_proc message overhead",
			c.PolicyEngine.Server.MaxSendMsgBytes, required, ExtProcMessageOverheadBytes)
	}
	// grpc.MaxRecvMsgSize/MaxSendMsgSize take an int, so a value that does not survive
	// the conversion would silently become a different limit than the one configured.
	// int is 64-bit on every platform this ships on, making this unreachable there —
	// which is the point of asserting it here rather than at the conversion.
	for name, v := range map[string]int64{
		"max_recv_msg_bytes": c.PolicyEngine.Server.MaxRecvMsgBytes,
		"max_send_msg_bytes": c.PolicyEngine.Server.MaxSendMsgBytes,
	} {
		if int64(int(v)) != v {
			return fmt.Errorf("policy_engine.server.%s is %d, which does not fit this platform's int", name, v)
		}
	}

	// Validate config mode
	if c.PolicyEngine.ConfigMode.Mode != "file" && c.PolicyEngine.ConfigMode.Mode != "xds" {
		return fmt.Errorf("invalid config_mode.mode: %s (must be 'file' or 'xds')", c.PolicyEngine.ConfigMode.Mode)
	}

	// Validate based on config mode
	if c.PolicyEngine.ConfigMode.Mode == "xds" {
		if err := c.validateXDSConfig(); err != nil {
			return err
		}
	} else if c.PolicyEngine.ConfigMode.Mode == "file" {
		if c.PolicyEngine.FileConfig.Path == "" {
			return fmt.Errorf("file_config.path is required when config_mode.mode is 'file'")
		}
	}

	// Validate logging
	validLevels := map[string]bool{"debug": true, "info": true, "warn": true, "error": true}
	if !validLevels[c.PolicyEngine.Logging.Level] {
		return fmt.Errorf("invalid logging.level: %s (must be debug, info, warn, or error)", c.PolicyEngine.Logging.Level)
	}

	validFormats := map[string]bool{"json": true, "text": true}
	if !validFormats[c.PolicyEngine.Logging.Format] {
		return fmt.Errorf("invalid logging.format: %s (must be json or text)", c.PolicyEngine.Logging.Format)
	}

	if err := c.validateHealthConfig(); err != nil {
		return err
	}
	if err := c.validateCollectorConfig(); err != nil {
		return err
	}
	if c.TrafficLogging.MaxPayloadSize < 0 {
		return fmt.Errorf("traffic_logging.max_payload_size must be >= 0, got %d", c.TrafficLogging.MaxPayloadSize)
	}
	if err := validatePolicyEventsConfig(c.PolicyEngine.PolicyEvents); err != nil {
		return err
	}
	if err := c.validateTrafficLoggingConfig(); err != nil {
		return err
	}
	// The correlation store is only ever consulted while the collector is active
	// (see CorrelationStoreConfig doc comment) -- validating it unconditionally
	// would force every deployment to size a knob that does nothing for them.
	if c.IsCollectorEnabled() {
		if err := c.validateCorrelationStoreConfig(); err != nil {
			return err
		}
		c.adjustCorrelationStoreTTL()
	}
	if c.Analytics.Enabled {
		if err := c.validateAnalyticsConfig(); err != nil {
			return fmt.Errorf("analytics configuration validation failed: %v", err)
		}
	}
	if err := c.validateSigningConfig(); err != nil {
		return err
	}
	if c.TracingConfig.Enabled {
		if c.TracingConfig.Endpoint == "" {
			return fmt.Errorf("tracing.endpoint is required when tracing is enabled")
		}
		if p := c.TracingConfig.Protocol; p != "" && p != TracingProtocolGRPC && p != TracingProtocolHTTP {
			return fmt.Errorf("tracing.protocol must be %q or %q, got %q", TracingProtocolGRPC, TracingProtocolHTTP, p)
		}
		if c.TracingConfig.BatchTimeout <= 0 {
			return fmt.Errorf("tracing.batch_timeout must be positive")
		}
		if c.TracingConfig.MaxExportBatchSize <= 0 {
			return fmt.Errorf("tracing.max_export_batch_size must be positive")
		}
		if c.TracingConfig.SamplingRate <= 0.0 || c.TracingConfig.SamplingRate > 1.0 {
			return fmt.Errorf("tracing.sampling_rate must be > 0.0 and <= 1.0, got %f", c.TracingConfig.SamplingRate)
		}
		if c.TracingConfig.GenAI.Enabled && c.TracingConfig.GenAI.MaxContentBytes <= 0 {
			return fmt.Errorf("tracing.genai.max_content_bytes must be positive, got %d", c.TracingConfig.GenAI.MaxContentBytes)
		}
	}

	return nil
}

// MaxCountersSyncReconnectDelay bounds the counter stream's reconnect delay, whatever
// policy_engine.xds.max_reconnect_delay is: the gateway-controller remembers an applied
// report for 10 minutes so a resent one is not counted twice, and a resend must arrive well
// within that.
const MaxCountersSyncReconnectDelay = 5 * time.Minute

// MinXDSKeepaliveTime is gateway-controller's xDS keepalive
// EnforcementPolicy.MinTime. A client pinging more often than this is sent
// GOAWAY "too_many_pings" and loses its connection.
const MinXDSKeepaliveTime = 5 * time.Second

// validateXDSConfig validates xDS configuration
func (c *Config) validateXDSConfig() error {
	if c.PolicyEngine.XDS.ConnectTimeout <= 0 {
		return fmt.Errorf("xds.connect_timeout must be positive")
	}

	if c.PolicyEngine.XDS.RequestTimeout <= 0 {
		return fmt.Errorf("xds.request_timeout must be positive")
	}

	if c.PolicyEngine.XDS.InitialReconnectDelay <= 0 {
		return fmt.Errorf("xds.initial_reconnect_delay must be positive")
	}

	if c.PolicyEngine.XDS.MaxReconnectDelay <= 0 {
		return fmt.Errorf("xds.max_reconnect_delay must be positive")
	}

	if c.PolicyEngine.XDS.KeepaliveTime < MinXDSKeepaliveTime {
		return fmt.Errorf("xds.keepalive_time must be at least %s", MinXDSKeepaliveTime)
	}

	if c.PolicyEngine.XDS.KeepaliveTimeout <= 0 {
		return fmt.Errorf("xds.keepalive_timeout must be positive")
	}

	if err := counterstore.ValidateSettings(c.Redis); err != nil {
		return err
	}

	if c.PolicyEngine.XDS.TLS.Enabled {
		if c.PolicyEngine.XDS.TLS.CertPath == "" {
			return fmt.Errorf("xds.tls.cert_path is required when TLS is enabled")
		}
		if c.PolicyEngine.XDS.TLS.KeyPath == "" {
			return fmt.Errorf("xds.tls.key_path is required when TLS is enabled")
		}
		if c.PolicyEngine.XDS.TLS.CAPath == "" {
			return fmt.Errorf("xds.tls.ca_path is required when TLS is enabled")
		}
		if _, err := ParseAdminCiphers(c.PolicyEngine.XDS.TLS.Ciphers); err != nil {
			return fmt.Errorf("xds.tls.ciphers: %w", err)
		}
		if _, err := ParseAdminEcdhCurves(c.PolicyEngine.XDS.TLS.EcdhCurves); err != nil {
			return fmt.Errorf("xds.tls.ecdh_curves: %w", err)
		}
	}

	return nil
}

// validateOTelPublisherConfig validates [analytics.publishers.otel].
func validateOTelPublisherConfig(cfg OTelPublisherConfig) error {
	if cfg.Endpoint == "" {
		return fmt.Errorf("analytics.publishers.otel.endpoint is required when otel is enabled")
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Host == "" {
		return fmt.Errorf("analytics.publishers.otel.endpoint must be a valid URL (e.g. http://otel-collector:4318/v1/logs), got %q", cfg.Endpoint)
	}
	// Reject URL credentials to prevent endpoint leakage through logs and HTTP errors;
	// use headers for authentication.
	if u.User != nil {
		return fmt.Errorf("analytics.publishers.otel.endpoint must not contain credentials in the "+
			"URL (user:password@%s); the endpoint is written to logs, so use "+
			"analytics.publishers.otel.headers to authenticate instead", u.Host)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !cfg.AllowInsecureTransport {
			return fmt.Errorf("analytics.publishers.otel.endpoint uses plaintext http:// but "+
				"analytics.publishers.otel.allow_insecure_transport is false; analytics records carry "+
				"API keys and consumer identity, so set allow_insecure_transport = true only for a "+
				"trusted local collector, got %q", cfg.Endpoint)
		}
		slog.Warn("analytics.publishers.otel endpoint is plaintext http://; analytics records are "+
			"transmitted unencrypted", "host", u.Host)
		// Headers are the endpoint's intake credential. Over plaintext they are on
		// the wire in clear text on every export, which the scheme warning alone
		// does not convey.
		if len(cfg.Headers) > 0 {
			slog.Warn("analytics.publishers.otel.headers are sent over a plaintext http:// endpoint; "+
				"the credential they carry is exposed to anyone able to intercept this connection",
				"host", u.Host, "headerCount", len(cfg.Headers))
		}
	default:
		return fmt.Errorf("analytics.publishers.otel.endpoint scheme must be https (or http with "+
			"allow_insecure_transport), got %q", u.Scheme)
	}
	if cfg.ServiceName == "" {
		return fmt.Errorf("analytics.publishers.otel.service_name is required")
	}
	if cfg.BatchSize <= 0 {
		return fmt.Errorf("analytics.publishers.otel.batch_size must be > 0, got %d", cfg.BatchSize)
	}
	if cfg.QueueCapacity <= 0 {
		return fmt.Errorf("analytics.publishers.otel.queue_capacity must be > 0, got %d; an unbounded "+
			"queue in front of a bounded exporter is deferred unbounded memory growth", cfg.QueueCapacity)
	}
	// A queue smaller than a batch can never fill one, so every export would be
	// interval-driven regardless of load.
	if cfg.QueueCapacity < cfg.BatchSize {
		return fmt.Errorf("analytics.publishers.otel.queue_capacity (%d) must be >= batch_size (%d)", cfg.QueueCapacity, cfg.BatchSize)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.OnQueueFull)) {
	case QueueDropNew, QueueDropOldest:
	default:
		return fmt.Errorf("analytics.publishers.otel.on_queue_full must be %q or %q, got %q",
			QueueDropNew, QueueDropOldest, cfg.OnQueueFull)
	}
	if cfg.FlushInterval <= 0 {
		return fmt.Errorf("analytics.publishers.otel.flush_interval must be > 0, got %s", cfg.FlushInterval)
	}
	if cfg.Timeout <= 0 {
		return fmt.Errorf("analytics.publishers.otel.timeout must be > 0, got %s", cfg.Timeout)
	}
	if cfg.MaxRetries < 0 {
		return fmt.Errorf("analytics.publishers.otel.max_retries must be >= 0, got %d", cfg.MaxRetries)
	}
	if cfg.MaxRetries > 0 && cfg.RetryBackoff <= 0 {
		return fmt.Errorf("analytics.publishers.otel.retry_backoff must be positive when max_retries > 0, got %s",
			cfg.RetryBackoff)
	}
	if cfg.RetryAbortQueueRatio < 0 || cfg.RetryAbortQueueRatio > 1 {
		return fmt.Errorf("analytics.publishers.otel.retry_abort_queue_ratio must be between 0 and 1, got %v",
			cfg.RetryAbortQueueRatio)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Compression)) {
	case "", OTelCompressionNone, OTelCompressionGzip:
	default:
		return fmt.Errorf("analytics.publishers.otel.compression must be %q or %q, got %q",
			OTelCompressionNone, OTelCompressionGzip, cfg.Compression)
	}
	if err := validateOTelTLS(cfg.TLS, u.Host); err != nil {
		return fmt.Errorf("analytics.publishers.otel.tls: %w", err)
	}
	return nil
}

// tlsKeyPermMask is the set of permission bits that must be clear on a TLS
// private key: anything readable by group or other.
const tlsKeyPermMask os.FileMode = 0o077

// verifyTLSKeyPerms fails when a TLS private key is readable by group or other
// (GO-AUTH-018). Shared so traffic_logging.http.tls can adopt the same check.
func verifyTLSKeyPerms(field, path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("cannot stat %s %q: %w", field, path, err)
	}
	if fi.IsDir() {
		return fmt.Errorf("%s %q is a directory, not a private key file", field, path)
	}
	if perm := fi.Mode().Perm(); perm&tlsKeyPermMask != 0 {
		return fmt.Errorf("%s %q has permissions %#o, which allow group/other access to a private "+
			"key; fix it with `chmod 600 %s` and restart", field, path, perm, path)
	}
	return nil
}

// validateOTelTLS checks that any referenced TLS material exists and parses, so a
// bad path fails at startup rather than on the first export.
func validateOTelTLS(cfg OTelTLSConfig, host string) error {
	if cfg.InsecureSkipVerify {
		slog.Warn("analytics.publishers.otel.tls.insecure_skip_verify is true: the endpoint's "+
			"certificate is not verified, so analytics records are exposed to anyone able to "+
			"intercept this connection", "host", host)
	}
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return fmt.Errorf("cannot read ca_file %q: %w", cfg.CAFile, err)
		}
		if !x509.NewCertPool().AppendCertsFromPEM(pem) {
			return fmt.Errorf("ca_file %q contains no usable PEM certificate", cfg.CAFile)
		}
	}
	if (cfg.CertFile == "") != (cfg.KeyFile == "") {
		return fmt.Errorf("cert_file and key_file must be set together for mTLS (one is set, the other is not)")
	}
	if cfg.CertFile != "" {
		// Permissions first: a key anyone can read is a finding whether or not it parses.
		if err := verifyTLSKeyPerms("key_file", cfg.KeyFile); err != nil {
			return err
		}
		if _, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile); err != nil {
			return fmt.Errorf("cannot load client certificate/key pair: %w", err)
		}
	}
	return nil
}

// validateCollectorConfig migrates deprecated analytics capture aliases onto the
// collector and enforces the collector prerequisite: a consumer (analytics or
// traffic logging) requires the collector that feeds it. The collector has no
// on/off flag of its own: it is implicitly active whenever a consumer is enabled
// (see IsCollectorEnabled), so its transport is validated only in that case.
func (c *Config) validateCollectorConfig() error {
	c.migrateDeprecatedAnalyticsCapture()
	c.migrateDeprecatedAnalyticsTransport()

	if c.IsCollectorEnabled() {
		if err := validateAccessLogsServiceConfig(c.Collector.Server); err != nil {
			return err
		}
	}
	return nil
}

// IsCollectorEnabled reports whether the collector should run. The collector is
// implicit: it is active whenever any consumer of the collected data is enabled
// (analytics or stdout traffic logging), and off otherwise.
func (c *Config) IsCollectorEnabled() bool {
	return collector.IsEnabled(c.Analytics.Enabled, c.TrafficLogging.Enabled)
}

// migrateDeprecatedAnalyticsTransport maps a deprecated [analytics].access_logs_service
// override onto the collector when the collector's receiver tuning is still at its
// default, so existing configs keep working after the transport moved to [collector].
// See collector.MigrateDeprecatedTransport for the shared (with the gateway-controller)
// migration logic and its guarding-while-analytics-enabled rationale.
func (c *Config) migrateDeprecatedAnalyticsTransport() {
	collector.MigrateDeprecatedTransport(
		c.Analytics.Enabled,
		c.Analytics.AccessLogsServiceCfg,
		&c.Collector.Server,
		defaultAccessLogsServiceConfig(),
		"analytics.access_logs_service",
	)
}

// validateAccessLogsServiceConfig validates the policy-engine ALS receiver tuning.
// The transport port is normally the fixed, non-configurable collector.ServerPort
// constant (see collector.ServerPort); als.ServerPort is a deprecated override honored
// only for backward compatibility with configs that already set it (see its doc comment).
func validateAccessLogsServiceConfig(als AccessLogsServiceConfig) error {
	switch als.Mode {
	case "uds", "tcp", "":
	default:
		return fmt.Errorf("collector.server.mode must be 'uds' or 'tcp', got: %s", als.Mode)
	}
	if als.ServerPort != 0 {
		slog.Warn("collector.server.server_port is deprecated and no longer documented; the ALS port is fixed at " +
			strconv.Itoa(collector.ServerPort) + " by default. Honoring the configured override for backward " +
			"compatibility — ensure the gateway-controller's collector.server.port matches, or the two sides will fail to connect.")
		if als.ServerPort < 0 || als.ServerPort > 65535 {
			return fmt.Errorf("collector.server.server_port must be between 1 and 65535, got %d", als.ServerPort)
		}
	}
	if als.ShutdownTimeout <= 0 {
		return fmt.Errorf("collector.server.shutdown_timeout must be positive, got %s", als.ShutdownTimeout)
	}
	if als.ExtProcMaxMessageSize <= 0 {
		return fmt.Errorf("collector.server.max_message_size must be positive, got %d", als.ExtProcMaxMessageSize)
	}
	if als.ExtProcMaxHeaderLimit <= 0 {
		return fmt.Errorf("collector.server.max_header_limit must be positive, got %d", als.ExtProcMaxHeaderLimit)
	}
	if als.ExtProcMaxHeaderLimit > math.MaxUint32 {
		return fmt.Errorf("collector.server.max_header_limit must be <= %d, got %d", uint64(math.MaxUint32), als.ExtProcMaxHeaderLimit)
	}
	return nil
}

// migrateDeprecatedAnalyticsCapture maps the deprecated analytics.allow_payloads /
// analytics.send_request_body / analytics.send_response_body onto the collector's
// body-capture flags, so existing configs keep working after capture settings
// moved under [collector]. See collector.MigrateDeprecatedCapture for the shared
// (with the gateway-controller) migration logic and its guarding-while-analytics-
// enabled rationale.
func (c *Config) migrateDeprecatedAnalyticsCapture() {
	collector.MigrateDeprecatedCapture(
		c.Analytics.Enabled,
		collector.CaptureFlags{
			SendRequestBody:  c.Analytics.SendRequestBody,
			SendResponseBody: c.Analytics.SendResponseBody,
			AllowPayloads:    c.Analytics.AllowPayloads,
		},
		&c.Collector.RequestBody,
		&c.Collector.ResponseBody,
	)
}

// validateCorrelationStoreConfig validates the ext_proc→ALS correlation-store
// tuning. Only called while the collector is active (see call site in Validate).
func (c *Config) validateCorrelationStoreConfig() error {
	corr := c.Collector.CorrelationStore
	switch corr.Mode {
	case "", CorrelationStoreModeAuto, CorrelationStoreModeOn, CorrelationStoreModeOff:
	default:
		return fmt.Errorf("collector.correlation_store.mode must be %q, %q or %q, got %q",
			CorrelationStoreModeAuto, CorrelationStoreModeOn, CorrelationStoreModeOff, corr.Mode)
	}
	if corr.Capacity <= 0 {
		return fmt.Errorf("collector.correlation_store.capacity must be positive, got %d", corr.Capacity)
	}
	if corr.TTL <= 0 {
		return fmt.Errorf("collector.correlation_store.ttl must be positive, got %s", corr.TTL)
	}
	if corr.Shards <= 0 {
		return fmt.Errorf("collector.correlation_store.shards must be positive, got %d", corr.Shards)
	}
	if corr.Shards > MaxCorrelationStoreShards {
		return fmt.Errorf("collector.correlation_store.shards must not exceed %d, got %d", MaxCorrelationStoreShards, corr.Shards)
	}
	if corr.Capacity > MaxCorrelationStoreCapacity {
		return fmt.Errorf("collector.correlation_store.capacity must not exceed %d, got %d", MaxCorrelationStoreCapacity, corr.Capacity)
	}
	if corr.Capacity < corr.Shards {
		return fmt.Errorf("collector.correlation_store.capacity (%d) must be at least shards (%d): every shard holds at least one entry", corr.Capacity, corr.Shards)
	}
	if corr.MaxPayloadBytes < 0 {
		return fmt.Errorf("collector.correlation_store.max_payload_bytes must not be negative, got %d", corr.MaxPayloadBytes)
	}
	if corr.MaxBodyBytes < 0 {
		return fmt.Errorf("collector.correlation_store.max_body_bytes must not be negative, got %d", corr.MaxBodyBytes)
	}
	if corr.MaxEntryAge < 0 {
		return fmt.Errorf("collector.correlation_store.max_entry_age must not be negative, got %s", corr.MaxEntryAge)
	}
	return nil
}

// alsFlushInterval is the access-log flush interval Envoy is configured with:
// collector.server.buffer_flush_interval, or the deprecated
// [analytics.grpc_event_server] value, which the gateway-controller still honors
// while analytics is enabled (see collector.MigrateDeprecatedTransport). The larger
// of the two is used, so the TTL adjustment below can only err on the long side.
func (c *Config) alsFlushInterval() time.Duration {
	flush := time.Duration(c.Collector.Server.BufferFlushInterval)
	if c.Analytics.Enabled {
		if v, ok := durationNanos(c.Analytics.GRPCEventServerCfg["buffer_flush_interval"]); ok && v > flush {
			flush = v
		}
	}
	return flush
}

// durationNanos reads a nanosecond count that koanf may have decoded as any
// numeric type.
func durationNanos(v interface{}) (time.Duration, bool) {
	switch n := v.(type) {
	case int:
		return time.Duration(n), true
	case int64:
		return time.Duration(n), true
	case float64:
		return time.Duration(n), true
	}
	return 0, false
}

// adjustCorrelationStoreTTL makes sure an entry's TTL outlasts Envoy's access-log
// flush interval, or completed entries could be reclaimed before their access-log
// entry is even sent. It never fails startup: an existing configuration with a long
// flush interval keeps working, with the TTL raised to twice the flush interval and
// a warning. Only applies while the store is in use.
func (c *Config) adjustCorrelationStoreTTL() {
	if !c.CorrelationStoreEnabled() {
		return
	}
	corr := &c.Collector.CorrelationStore
	if flush := c.alsFlushInterval(); flush > 0 && corr.TTL <= flush {
		raised := 2 * flush
		slog.Warn("collector.correlation_store.ttl is not longer than the access-log flush interval; raising it",
			"ttl", corr.TTL, "buffer_flush_interval", flush, "effective_ttl", raised)
		corr.TTL = raised
	}
}

// CorrelationStoreEnabled reports whether the ext_proc->ALS correlation store is
// used (see CorrelationStoreConfig.Mode). It is never used while the collector is
// disabled.
func (c *Config) CorrelationStoreEnabled() bool {
	if !c.IsCollectorEnabled() {
		return false
	}
	switch c.Collector.CorrelationStore.Mode {
	case CorrelationStoreModeOn:
		return true
	case CorrelationStoreModeOff:
		return false
	default:
		return c.PolicyEngine.Server.Mode != "tcp" && c.Collector.Server.Mode != "tcp"
	}
}

// validateAnalyticsConfig validates the analytics consumer configuration (publishers).
// ALS transport validation lives in validateCollectorConfig.
func (c *Config) validateAnalyticsConfig() error {
	if c.Analytics.Enabled {
		// Validate enabled publishers
		for _, publisherName := range c.Analytics.EnabledPublishers {
			switch publisherName {
			case "moesif":
				moesifCfg := c.Analytics.Publishers.Moesif
				if moesifCfg.ApplicationID == "" {
					return fmt.Errorf("analytics.publishers.moesif.application_id is required when moesif is enabled")
				}
				if moesifCfg.PublishInterval <= 0 {
					return fmt.Errorf("analytics.publishers.moesif.publish_interval must be > 0 seconds, got %d", moesifCfg.PublishInterval)
				}
				if moesifCfg.BaseURL != "" {
					if u, err := url.Parse(moesifCfg.BaseURL); err != nil || u.Scheme == "" || u.Host == "" {
						return fmt.Errorf("analytics.publishers.moesif.moesif_base_url must be a valid URL (e.g. https://api.moesif.net), got %q", moesifCfg.BaseURL)
					}
				}
			case "otel":
				if err := validateOTelPublisherConfig(c.Analytics.Publishers.OTel); err != nil {
					return err
				}
			default:
				return fmt.Errorf("unknown publisher type in enabled_publishers: %s", publisherName)
			}
		}
	}
	return nil
}

// checkHealthKeys rejects an unknown key in the policy engine's health tables, which
// would otherwise be silently ignored and leave the default in effect. It inspects only
// the policy_engine subtree, since the gateway configuration file is shared with other
// components.
func checkHealthKeys(k *koanf.Koanf) error {
	for _, table := range []struct {
		path  string
		known map[string]bool
	}{
		{"policy_engine.health", koanfKeys(reflect.TypeOf(HealthConfig{}))},
		{"policy_engine.health.xds_connection", koanfKeys(reflect.TypeOf(HealthXDSConnectionConfig{}))},
		{"policy_engine.health.python_executor", koanfKeys(reflect.TypeOf(HealthPythonExecutorConfig{}))},
	} {
		if err := checkTableKeys(k, table.path, table.known); err != nil {
			return err
		}
	}
	return nil
}

// checkTableKeys rejects a key in the table at path that is not one of known. A missing
// table is fine; a value set where the table belongs is not.
func checkTableKeys(k *koanf.Koanf, path string, known map[string]bool) error {
	if !k.Exists(path) {
		return nil
	}
	table, ok := k.Get(path).(map[string]interface{})
	if !ok {
		return fmt.Errorf("%s must be a table", path)
	}
	keys := make([]string, 0, len(table))
	for key := range table {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !known[key] {
			return fmt.Errorf("%s: unknown key %q", path, key)
		}
	}
	return nil
}

// koanfKeys returns the koanf key names of a struct type's fields.
func koanfKeys(t reflect.Type) map[string]bool {
	keys := make(map[string]bool, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		if tag := t.Field(i).Tag.Get("koanf"); tag != "" {
			keys[tag] = true
		}
	}
	return keys
}

// defaultProbeTimeout is the probe timeout health checkers apply by default;
// a check deadline at or above it can outlast the probe that asked for it.
const defaultProbeTimeout = 5 * time.Second

// validateHealthConfig validates the health section.
func (c *Config) validateHealthConfig() error {
	h := &c.PolicyEngine.Health

	if h.CacheTTL <= 0 {
		return fmt.Errorf("policy_engine.health.cache_ttl must be > 0")
	}
	if h.XDSConnection.Grace <= 0 {
		return fmt.Errorf("policy_engine.health.xds_connection.grace must be > 0")
	}
	if h.PythonExecutor.CheckTimeout <= 0 {
		return fmt.Errorf("policy_engine.health.python_executor.check_timeout must be > 0")
	}
	if h.PythonExecutor.CheckTimeout >= defaultProbeTimeout {
		slog.Warn("policy_engine.health.python_executor.check_timeout is at or above the default 5s probe timeout; "+
			"probes may give up before the python_executor check completes",
			"check_timeout", h.PythonExecutor.CheckTimeout)
	}
	return nil
}

// validateTrafficLoggingConfig validates the traffic-logging config and warns
// about settings that have no effect.
func (c *Config) validateTrafficLoggingConfig() error {
	tl := c.TrafficLogging

	if !tl.Enabled {
		if len(tl.Properties) > 0 {
			slog.Warn("traffic_logging.properties is set but traffic_logging.enabled is false; it has no effect")
		}
		if tl.Template != "" {
			slog.Warn("traffic_logging.template is set but traffic_logging.enabled is false; the template has no effect")
		}
		return nil
	}

	if tl.RequestBody && !c.Collector.RequestBody {
		slog.Warn("traffic_logging.request_body is true but collector.request_body is false; " +
			"traffic logging can only select among what the collector captured, so no request body will be logged")
	}
	if tl.ResponseBody && !c.Collector.ResponseBody {
		slog.Warn("traffic_logging.response_body is true but collector.response_body is false; " +
			"traffic logging can only select among what the collector captured, so no response body will be logged")
	}

	// A non-positive shutdown timeout is not a misconfiguration worth refusing to
	// start over — it only means "do not wait for buffered sinks to flush", which
	// is degraded but not a disclosure. It is clamped to the default at the point
	// of use (see DefaultTrafficLogShutdownTimeout). Negative is still nonsense.
	if tl.ShutdownTimeout < 0 {
		return fmt.Errorf("traffic_logging.shutdown_timeout must not be negative, got %s", tl.ShutdownTimeout)
	}

	// Validate the effective sink set, not each section in isolation: a sink that
	// cannot be built must fail startup rather than silently leaving the operator
	// on stdout, which would put request/response bodies back into the container
	// log — the exact disclosure a file/http sink is configured to prevent.
	outputs, err := NormalizeTrafficLogOutputs(tl.Outputs)
	if err != nil {
		return err
	}
	for _, out := range outputs {
		switch out {
		case TrafficLogSinkStdout:
			// Nothing to validate; always available.
		case TrafficLogSinkFile:
			if err := validateTrafficLogFileConfig(tl.File); err != nil {
				return fmt.Errorf("traffic_logging.file: %w", err)
			}
		case TrafficLogSinkHTTP:
			if err := validateTrafficLogHTTPConfig(tl.HTTP); err != nil {
				return fmt.Errorf("traffic_logging.http: %w", err)
			}
		}
	}

	return nil
}

// validatePolicyEventsConfig checks the selected policy event outputs. It does
// no I/O: the file output is opened, and fails startup, when it is built.
func validatePolicyEventsConfig(cfg PolicyEventsConfig) error {
	if !cfg.Enabled {
		return nil
	}
	outputs, err := NormalizePolicyEventsOutputs(cfg.Outputs)
	if err != nil {
		return err
	}
	for _, out := range outputs {
		switch out {
		case TrafficLogSinkFile:
			if _, err := ResolveTrafficLogFilePath(cfg.File.Path); err != nil {
				return fmt.Errorf("policy_engine.policy_events.file: %w", err)
			}
			if cfg.File.MaxSizeMB < 0 {
				return fmt.Errorf("policy_engine.policy_events.file: max_size_mb must be >= 0, got %d", cfg.File.MaxSizeMB)
			}
		case TrafficLogSinkHTTP:
			if err := validateTrafficLogHTTPConfig(cfg.HTTP); err != nil {
				return fmt.Errorf("policy_engine.policy_events.http: %w", err)
			}
		case PolicyEventsOutputOTel:
			if err := validateOTelPublisherConfig(cfg.OTel); err != nil {
				return fmt.Errorf("policy_engine.policy_events.otel: %w", err)
			}
		}
	}
	return nil
}

// NormalizePolicyEventsOutputs lower-cases and trims the policy event outputs,
// rejecting an unknown name, a duplicate or an empty list (turn events off with
// enabled = false instead). The engine builds its outputs from this same list.
func NormalizePolicyEventsOutputs(outputs []string) ([]string, error) {
	normalized := make([]string, 0, len(outputs))
	seen := make(map[string]bool, len(outputs))
	for _, raw := range outputs {
		out := strings.ToLower(strings.TrimSpace(raw))
		switch out {
		case TrafficLogSinkFile, TrafficLogSinkHTTP, TrafficLogSinkStdout, PolicyEventsOutputOTel:
		default:
			return nil, fmt.Errorf("unknown policy_engine.policy_events.outputs entry %q (valid: file, otel, http, stdout)", raw)
		}
		if seen[out] {
			return nil, fmt.Errorf("duplicate policy_engine.policy_events.outputs entry %q", raw)
		}
		seen[out] = true
		normalized = append(normalized, out)
	}
	if len(normalized) == 0 {
		return nil, fmt.Errorf("policy_engine.policy_events.outputs is empty; list at least one output, or set enabled = false")
	}
	return normalized, nil
}

// NormalizeTrafficLogOutputs lower-cases and trims the configured sink names,
// rejecting an unknown name or a duplicate. It is exported so the publisher layer
// builds its sinks from exactly the same normalized list that was validated here,
// rather than re-parsing the raw strings and possibly disagreeing.
//
// An unset or empty list resolves to ["stdout"], the historical behavior, with a
// warning. It is deliberately not an error: the case that must fail loudly is a
// name that was meant to select a sink and does not (a typo such as "flie"), which
// would otherwise leave an operator who asked for a file sink writing bodies to the
// container log. An empty list expresses no such intent and cannot be mistaken for
// one.
func NormalizeTrafficLogOutputs(outputs []string) ([]string, error) {
	normalized := make([]string, 0, len(outputs))
	seen := make(map[string]bool, len(outputs))
	for _, raw := range outputs {
		out := strings.ToLower(strings.TrimSpace(raw))
		if out == "" {
			continue
		}
		switch out {
		case TrafficLogSinkStdout, TrafficLogSinkFile, TrafficLogSinkHTTP:
		default:
			return nil, fmt.Errorf("unknown traffic_logging.outputs entry %q (valid: %s, %s, %s)",
				raw, TrafficLogSinkStdout, TrafficLogSinkFile, TrafficLogSinkHTTP)
		}
		if seen[out] {
			return nil, fmt.Errorf("traffic_logging.outputs lists %q more than once", out)
		}
		seen[out] = true
		normalized = append(normalized, out)
	}
	if len(normalized) == 0 {
		if len(outputs) > 0 {
			// The operator wrote something that reduced to nothing (e.g. outputs =
			// [""]); say so rather than silently substituting a default.
			slog.Warn("traffic_logging.outputs contains no usable sink name; falling back to " +
				TrafficLogSinkStdout)
		}
		return []string{TrafficLogSinkStdout}, nil
	}
	return normalized, nil
}

// EffectiveRetryAbortDepth returns the queue depth at or above which a retrying
// batch gives up. The configured ratio is used literally — it is NOT remapped, so
// what an operator writes is what runs:
//
//	0            depth 0, which every queue length satisfies: retries are always
//	             abandoned, i.e. one delivery attempt per batch.
//	0 < r <= 1   depth = queue_capacity * r.
//
// An omitted key keeps the shipped default (see defaultTrafficLogHTTPConfig),
// because config.Load unmarshals over a pre-populated struct: absent leaves 0.5
// in place, while an explicit 0 overwrites it. That is what makes "0 means 0"
// safe here — the two cases are genuinely distinguishable.
//
// The floor applies only to a NON-zero ratio, where a depth of 0 could only come
// from rounding a small ratio against a small queue and would silently mean
// something the operator did not ask for.
func (c TrafficLogHTTPConfig) EffectiveRetryAbortDepth() int {
	depth := int(float64(c.QueueCapacity) * c.RetryAbortQueueRatio)
	if depth < 1 && c.RetryAbortQueueRatio > 0 {
		depth = 1
	}
	return depth
}

// DefaultTrafficLogRetryAbortQueueRatio is the fraction of the HTTP sink's queue
// at which a retrying batch gives up. Half is a deliberate midpoint: high enough
// that an ordinary blip still gets its full retry budget, low enough that a hung
// receiver cannot consume the whole queue before the sender resumes draining.
const DefaultTrafficLogRetryAbortQueueRatio = 0.5

// DefaultTrafficLogShutdownTimeout bounds the flush of buffering traffic-log sinks
// when traffic_logging.shutdown_timeout is unset or non-positive.
const DefaultTrafficLogShutdownTimeout = 5 * time.Second

// EffectiveShutdownTimeout returns the shutdown timeout to actually use, applying
// the default when the configured value is unset or non-positive. This keeps a
// hand-built Config (tests, embedding callers) from ending up with a zero timeout
// that would skip the flush entirely.
func (t TrafficLoggingConfig) EffectiveShutdownTimeout() time.Duration {
	if t.ShutdownTimeout <= 0 {
		return DefaultTrafficLogShutdownTimeout
	}
	return t.ShutdownTimeout
}

// validateTrafficLogFileConfig checks the file sink can actually be used, and
// proves it by creating the parent directory and opening the file. Doing the real
// I/O here — rather than deferring it to first write — means a permissions or
// mount problem surfaces as a clean startup failure instead of silently dropping
// traffic logs at runtime, once PII is already flowing.
func validateTrafficLogFileConfig(cfg TrafficLogFileConfig) error {
	path, err := ResolveTrafficLogFilePath(cfg.Path)
	if err != nil {
		return err
	}
	if cfg.MaxSizeMB < 0 {
		return fmt.Errorf("max_size_mb must be >= 0, got %d", cfg.MaxSizeMB)
	}
	if cfg.MaxSizeMB == 0 {
		slog.Warn("traffic_logging.file.max_size_mb is 0: rotation is disabled and the traffic log "+
			"will grow until the volume is full. Set a size ceiling, or make sure the mounted volume "+
			"bounds it.", "path", path)
	}

	// 0700 on the directory and 0600 on the file, established at creation. umask
	// can only clear permission bits, never add them, so these modes hold under
	// any umask; a post-hoc chmod would leave a window where the file is readable.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("cannot create directory for %q: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("cannot open %q for append: %w", path, err)
	}
	permErr := VerifyTrafficLogPerms(f, path)
	if err := f.Close(); err != nil {
		return fmt.Errorf("cannot close %q: %w", path, err)
	}
	return permErr
}

// TrafficLogPermMask is the set of permission bits that must be clear on the
// traffic-log file and its directory: anything readable by group or other.
const TrafficLogPermMask os.FileMode = 0o077

// VerifyTrafficLogPerms fails when the traffic-log file or its directory is more
// permissive than the modes this sink creates.
//
// MkdirAll and O_CREATE apply their mode only when they actually create; a path
// left behind by an earlier run, restored from a backup, or pre-created on a
// mounted volume silently keeps its old permissions. That file holds request and
// response bodies, so a world-readable one left over from before defeats the
// entire reason for choosing the file sink.
//
// The file is a hard failure, per GO-AUTH-018: it is the confidentiality
// boundary, and it fails rather than chmod'ing because the restrictive mode must
// be established at creation time — a chmod after the descriptor is open leaves a
// window in which the file is both populated and readable.
//
// The containing directory only warns. A 0600 file is unreadable regardless of
// its directory's mode, so a permissive directory is an integrity and
// defence-in-depth concern rather than a disclosure. It cannot be an error
// because the directory is frequently not ours: under Kubernetes an emptyDir
// mount point is created 0777 by the kubelet, so an operator who points
// file.path straight at the mount root would otherwise be unable to start at all.
func VerifyTrafficLogPerms(f *os.File, path string) error {
	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("cannot stat %q: %w", path, err)
	}
	if perm := fi.Mode().Perm(); perm&TrafficLogPermMask != 0 {
		return fmt.Errorf("%q has permissions %#o, which allow group/other access to logged "+
			"request and response bodies; it already existed so it kept its previous mode. "+
			"Fix it with `chmod 600 %s` (or remove the file) and restart", path, perm, path)
	}

	dir := filepath.Dir(path)
	if di, err := os.Stat(dir); err == nil {
		if perm := di.Mode().Perm(); perm&TrafficLogPermMask != 0 {
			slog.Warn("traffic-log directory is group/other accessible; the log file itself is "+
				"0600 so its contents are not exposed, but consider placing the file in a "+
				"dedicated 0700 subdirectory of the mount rather than at its root",
				"dir", dir, "mode", fmt.Sprintf("%#o", perm))
		}
	}
	return nil
}

// ResolveTrafficLogFilePath validates and cleans a traffic-log file path. Exported
// so the file sink resolves the path identically to the way it was validated.
func ResolveTrafficLogFilePath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("path is required when the %q sink is selected", TrafficLogSinkFile)
	}
	if strings.ContainsRune(path, 0) {
		return "", fmt.Errorf("path must not contain a null byte")
	}
	if !filepath.IsAbs(path) {
		// A relative path resolves against the process's working directory, which
		// is an implementation detail of the image and almost never intended.
		return "", fmt.Errorf("path must be absolute, got %q", path)
	}
	// filepath.Clean RESOLVES ".." rather than rejecting it, so
	// "/var/log/wso2/../../etc/traffic.log" would silently become
	// "/etc/traffic.log" — outside whatever volume the operator mounted for it,
	// and past the chart's mount-containment check, which compares the
	// un-normalized string. Reject the traversal instead of quietly relocating
	// the file (file-access.md directive 1).
	for _, segment := range strings.Split(path, string(filepath.Separator)) {
		if segment == ".." {
			return "", fmt.Errorf("path must not contain %q segments, got %q", "..", path)
		}
	}
	return filepath.Clean(path), nil
}

// validateTrafficLogHTTPConfig checks the HTTP sink's endpoint, bounds, auth and
// TLS material. Any secret material referenced here has already been resolved by
// the {{ file }} / {{ env }} interpolation pass, so a missing secret file fails
// before this point.
func validateTrafficLogHTTPConfig(cfg TrafficLogHTTPConfig) error {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return fmt.Errorf("endpoint is required when the %q sink is selected", TrafficLogSinkHTTP)
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return fmt.Errorf("endpoint is not a valid URL: %w", err)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !cfg.AllowInsecureTransport {
			return fmt.Errorf("endpoint uses plaintext http:// but allow_insecure_transport is false; " +
				"the traffic log carries request and response bodies, so set allow_insecure_transport = true " +
				"only for a trusted local collector")
		}
		slog.Warn("traffic_logging.http endpoint is plaintext http://; request and response bodies "+
			"are transmitted unencrypted", "host", u.Host)
	default:
		return fmt.Errorf("endpoint scheme must be https (or http with allow_insecure_transport), got %q", u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("endpoint must include a host, got %q", cfg.Endpoint)
	}

	if cfg.BatchMaxEvents <= 0 {
		return fmt.Errorf("batch_max_events must be positive, got %d", cfg.BatchMaxEvents)
	}
	if cfg.BatchMaxBytes <= 0 {
		return fmt.Errorf("batch_max_bytes must be positive, got %d", cfg.BatchMaxBytes)
	}
	if cfg.FlushInterval <= 0 {
		return fmt.Errorf("flush_interval must be positive, got %s", cfg.FlushInterval)
	}
	if cfg.QueueCapacity <= 0 {
		return fmt.Errorf("queue_capacity must be positive, got %d; an unbounded queue in front of a "+
			"bounded sender is deferred unbounded memory growth", cfg.QueueCapacity)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.OnQueueFull)) {
	case QueueDropNew, QueueDropOldest:
	default:
		return fmt.Errorf("on_queue_full must be %q or %q, got %q",
			QueueDropNew, QueueDropOldest, cfg.OnQueueFull)
	}
	if cfg.RequestTimeout <= 0 {
		return fmt.Errorf("request_timeout must be positive, got %s", cfg.RequestTimeout)
	}
	if cfg.MaxRetries < 0 {
		return fmt.Errorf("max_retries must be >= 0, got %d", cfg.MaxRetries)
	}
	if cfg.MaxRetries > 0 && cfg.RetryBackoff <= 0 {
		return fmt.Errorf("retry_backoff must be positive when max_retries > 0, got %s", cfg.RetryBackoff)
	}
	if cfg.RetryAbortQueueRatio < 0 || cfg.RetryAbortQueueRatio > 1 {
		return fmt.Errorf("retry_abort_queue_ratio must be between 0 and 1 "+
			"(0 = always abandon retries, 1 = never abort early), got %v",
			cfg.RetryAbortQueueRatio)
	}

	if err := validateTrafficLogHTTPAuth(cfg.Auth); err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if err := validateTrafficLogHTTPTLS(cfg.TLS, u.Host); err != nil {
		return fmt.Errorf("tls: %w", err)
	}
	return nil
}

// validateTrafficLogHTTPAuth checks the auth type and that its required fields are
// present. Error messages never include the secret value itself.
func validateTrafficLogHTTPAuth(cfg TrafficLogHTTPAuthConfig) error {
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case "", TrafficLogAuthNone:
		return nil
	case TrafficLogAuthBearer:
		if cfg.Bearer.Token == "" {
			return fmt.Errorf("bearer.token is required when type is %q", TrafficLogAuthBearer)
		}
	case TrafficLogAuthBasic:
		if cfg.Basic.Username == "" || cfg.Basic.Password == "" {
			return fmt.Errorf("basic.username and basic.password are both required when type is %q",
				TrafficLogAuthBasic)
		}
	case TrafficLogAuthHeader:
		if cfg.Header.Name == "" || cfg.Header.Value == "" {
			return fmt.Errorf("header.name and header.value are both required when type is %q",
				TrafficLogAuthHeader)
		}
	default:
		return fmt.Errorf("unknown type %q (valid: %s, %s, %s, %s)", cfg.Type,
			TrafficLogAuthNone, TrafficLogAuthBearer, TrafficLogAuthBasic, TrafficLogAuthHeader)
	}
	return nil
}

// validateTrafficLogHTTPTLS checks that any referenced TLS material exists and
// parses, so a bad path fails at startup rather than on the first batch.
func validateTrafficLogHTTPTLS(cfg TrafficLogHTTPTLSConfig, host string) error {
	if cfg.InsecureSkipVerify {
		slog.Warn("traffic_logging.http.tls.insecure_skip_verify is true: the receiver's certificate "+
			"is not verified, so request and response bodies are exposed to anyone able to intercept "+
			"this connection", "host", host)
	}
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return fmt.Errorf("cannot read ca_file %q: %w", cfg.CAFile, err)
		}
		if !x509.NewCertPool().AppendCertsFromPEM(pem) {
			return fmt.Errorf("ca_file %q contains no usable PEM certificate", cfg.CAFile)
		}
	}
	if (cfg.CertFile == "") != (cfg.KeyFile == "") {
		return fmt.Errorf("cert_file and key_file must be set together for mTLS (one is set, the other is not)")
	}
	if cfg.CertFile != "" {
		if _, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile); err != nil {
			return fmt.Errorf("cannot load client certificate/key pair: %w", err)
		}
	}
	return nil
}
