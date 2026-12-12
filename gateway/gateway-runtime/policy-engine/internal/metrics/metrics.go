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

package metrics

import (
	"runtime"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

const (
	namespace = "policy_engine"
)

var (
	once     sync.Once
	registry *prometheus.Registry

	RequestsTotal          CounterVec
	RequestDurationSeconds HistogramVec
	RequestErrorsTotal     CounterVec
	ShortCircuitsTotal     CounterVec

	PolicyExecutionsTotal CounterVec
	PolicyDurationSeconds HistogramVec
	PolicySkippedTotal    CounterVec
	PoliciesPerChain      GaugeVec

	PolicyChainsLoaded GaugeVec
	XDSUpdatesTotal    CounterVec
	XDSConnectionState GaugeVec
	SnapshotSize       GaugeVec

	ActiveStreams               Gauge
	BodyBytesProcessed          CounterVec
	ContextBuildDurationSeconds HistogramVec

	Up                    Gauge
	GRPCConnectionsActive GaugeVec
	Goroutines            GaugeFunc
	MemoryBytes           GaugeVec

	PolicyErrorsTotal        CounterVec
	StreamErrorsTotal        CounterVec
	RouteLookupFailuresTotal Counter
	PanicRecoveriesTotal     CounterVec

	TrafficLogWrittenTotal        CounterVec
	TrafficLogDroppedTotal        CounterVec
	TrafficLogQueueDepth          GaugeVec
	TrafficLogQueueCapacity       GaugeVec
	TrafficLogFlushDurationSecond HistogramVec
	TrafficLogWriteErrorsTotal    CounterVec

	// Analytics publisher metrics, labelled by publisher so a second publisher
	// (Moesif, or a future one) reports on the same series rather than its own.
	AnalyticsPublishedTotal        CounterVec
	AnalyticsDroppedTotal          CounterVec
	AnalyticsQueueDepth            GaugeVec
	AnalyticsQueueCapacity         GaugeVec
	AnalyticsExportDurationSeconds HistogramVec
	AnalyticsExportErrorsTotal     CounterVec

	// ResolutionFailuresTotal counts requests whose logical operation could not be
	// resolved to a policy chain, labelled by resolver name and FailureKind. It
	// sits alongside RouteLookupFailuresTotal rather than replacing it: that one
	// counts a route with no chain at all, this one counts a route that resolved
	// to no chain. Dashboards need both, because an unknown-operation failure is
	// rendered as an HTTP 404 that is otherwise indistinguishable from an Envoy
	// route-not-found.
	ResolutionFailuresTotal CounterVec

	// RouteResolutionIngestFailuresTotal counts routes dropped at xDS ingest
	// because their resolution config is unusable — the reason labels emitted today
	// are unknown_resolver, invalid_resolver_config and prepare_failed. A non-zero
	// value here means part of a deployment is not being served, which no
	// request-time metric shows.
	RouteResolutionIngestFailuresTotal CounterVec

	CorrelationStoreWritesTotal    CounterVec
	CorrelationStoreReadsTotal     CounterVec
	CorrelationStoreEvictionsTotal CounterVec

	// Agent identity (caller context).
	PolicyParamsDroppedTotal    CounterVec
	CallerClassificationsTotal  CounterVec
	CallerLookupsTotal          CounterVec
	CallerLookupDurationSeconds HistogramVec
	CallerConfigInvalid         GaugeVec
	CallerLookupBreakerOpen     GaugeVec
	// CallerLookupCacheEvictionsTotal counts unexpired lookup answers dropped for lack of room.
	CallerLookupCacheEvictionsTotal CounterVec

	// Authorization decisions.
	AuthzDecisionsTotal CounterVec
)

// initMetrics initializes all metric variables.
// This must be called after SetEnabled() to ensure proper noop behavior when disabled.
func initMetrics() {
	RequestsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "requests_total",
			Help:      "Total number of requests processed by the policy engine",
		},
		[]string{"phase", "route", "api_name", "api_version"},
	)

	RequestDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "request_duration_seconds",
			Help:      "Duration of request processing in seconds",
			Buckets:   []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5},
		},
		[]string{"phase", "route"},
	)

	RequestErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "request_errors_total",
			Help:      "Total number of request processing errors",
		},
		[]string{"phase", "error_type", "route"},
	)

	ShortCircuitsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "short_circuits_total",
			Help:      "Total number of short-circuited requests (e.g., auth failures, rate limits)",
		},
		[]string{"route", "policy_name"},
	)

	PolicyExecutionsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "policy_executions_total",
			Help:      "Total number of policy executions",
		},
		[]string{"policy_name", "policy_version", "api", "route", "status"},
	)

	PolicyDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "policy_duration_seconds",
			Help:      "Duration of individual policy execution in seconds",
			Buckets:   []float64{0.0001, 0.0005, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5},
		},
		[]string{"policy_name", "policy_version", "api", "route"},
	)

	PolicySkippedTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "policy_skipped_total",
			Help:      "Total number of skipped policies",
		},
		[]string{"policy_name", "api", "route", "reason"},
	)

	PoliciesPerChain = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "policies_per_chain",
			Help:      "Current number of policies in each policy chain",
		},
		[]string{"route", "api"},
	)

	PolicyChainsLoaded = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "policy_chains_loaded",
			Help:      "Number of policy chains currently loaded",
		},
		[]string{"mode"},
	)

	XDSUpdatesTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "xds_updates_total",
			Help:      "Total number of xDS configuration updates",
		},
		[]string{"status", "type"},
	)

	XDSConnectionState = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "xds_connection_state",
			Help:      "Current xDS connection state (1=connected, 0=disconnected)",
		},
		[]string{"state"},
	)

	SnapshotSize = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "snapshot_size",
			Help:      "Size of received xDS snapshot resources",
		},
		[]string{"resource_type"},
	)

	ActiveStreams = newGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "active_streams",
			Help:      "Number of active ext_proc streams",
		},
	)

	BodyBytesProcessed = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "body_bytes_processed",
			Help:      "Total bytes of request/response body processed",
		},
		[]string{"phase", "operation"},
	)

	ContextBuildDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "context_build_duration_seconds",
			Help:      "Duration of building execution context in seconds",
			Buckets:   []float64{0.0001, 0.0005, 0.001, 0.005, 0.01, 0.025, 0.05},
		},
		[]string{"type"},
	)

	Up = newGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "up",
			Help:      "Policy engine liveness indicator (1=up, 0=down)",
		},
	)

	GRPCConnectionsActive = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "grpc_connections_active",
			Help:      "Number of active gRPC connections",
		},
		[]string{"type"},
	)

	Goroutines = newGaugeFunc(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "goroutines",
			Help:      "Current number of goroutines",
		},
		func() float64 {
			return float64(runtime.NumGoroutine())
		},
	)

	MemoryBytes = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "memory_bytes",
			Help:      "Memory usage in bytes",
		},
		[]string{"type"},
	)

	PolicyErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "policy_errors_total",
			Help:      "Total number of policy-specific errors",
		},
		[]string{"policy_name", "error_type"},
	)

	StreamErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "stream_errors_total",
			Help:      "Total number of gRPC stream errors",
		},
		[]string{"error_type"},
	)

	RouteLookupFailuresTotal = newCounter(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "route_lookup_failures_total",
			Help:      "Total number of route lookup failures",
		},
	)

	PanicRecoveriesTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "panic_recoveries_total",
			Help:      "Total number of panic recoveries",
		},
		[]string{"component"},
	)

	// Traffic-log sink metrics. The traffic log carries request/response bodies,
	// so silent loss is both an observability gap and a compliance one (an event
	// that never reached the log store cannot be audited). dropped_total is the
	// series to alert on; the rest exist to diagnose it.
	TrafficLogWrittenTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "traffic_log_written_total",
			Help:      "Total number of traffic-log lines successfully written, by sink",
		},
		[]string{"sink"},
	)

	TrafficLogDroppedTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "traffic_log_dropped_total",
			Help: "Total number of traffic-log lines dropped, by sink and reason " +
				"(queue_full, send_failed, write_failed, rotate_failed)",
		},
		[]string{"sink", "reason"},
	)

	TrafficLogQueueDepth = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "traffic_log_queue_depth",
			Help:      "Current number of traffic-log lines queued for delivery, by sink",
		},
		[]string{"sink"},
	)

	// Published so an alert can compare depth against capacity as a RATIO. A
	// fixed depth threshold is meaningless on its own: 1000 is 10% of the
	// default 10000 queue (fires far too early) and unreachable on a queue
	// configured smaller than that (never fires at all).
	TrafficLogQueueCapacity = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "traffic_log_queue_capacity",
			Help:      "Configured capacity of the traffic-log delivery queue, by sink",
		},
		[]string{"sink"},
	)

	TrafficLogFlushDurationSecond = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "traffic_log_flush_duration_seconds",
			Help:      "Duration of a traffic-log batch delivery attempt, by sink",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0},
		},
		[]string{"sink"},
	)

	TrafficLogWriteErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "traffic_log_write_errors_total",
			Help: "Total number of traffic-log delivery errors, by sink and code " +
				"(HTTP status, or a short error class for local sinks)",
		},
		[]string{"sink", "code"},
	)

	// Analytics publisher metrics. An analytics event that never reaches its
	// destination is invisible to the customer's own dashboards and billing
	// views, so dropped_total is the series to alert on; the rest exist to
	// diagnose it. Labelled by publisher rather than named per publisher, so
	// "are we losing analytics?" is one query regardless of how many are enabled.
	AnalyticsPublishedTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "analytics_published_total",
			Help:      "Total number of analytics records successfully delivered, by publisher",
		},
		[]string{"publisher"},
	)

	AnalyticsDroppedTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "analytics_dropped_total",
			Help: "Total number of analytics records dropped, by publisher and reason " +
				"(queue_full, send_failed, backpressure, rejected, serialize_failed)",
		},
		[]string{"publisher", "reason"},
	)

	AnalyticsQueueDepth = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "analytics_queue_depth",
			Help:      "Current number of analytics records queued for export, by publisher",
		},
		[]string{"publisher"},
	)

	// Published so an alert can compare depth against capacity as a RATIO. A
	// fixed depth threshold is meaningless on its own: 1000 is 10% of the
	// default 10000 queue (fires far too early) and unreachable on a queue
	// configured smaller than that (never fires at all).
	AnalyticsQueueCapacity = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "analytics_queue_capacity",
			Help:      "Configured capacity of the analytics export queue, by publisher",
		},
		[]string{"publisher"},
	)

	// Covers the whole delivery of one batch including retries and backoff, not a
	// single request: that total is what holds the export worker, and therefore
	// what lets the queue fill behind it.
	AnalyticsExportDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "analytics_export_duration_seconds",
			Help:      "Duration of an analytics batch delivery including retries, by publisher",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0},
		},
		[]string{"publisher"},
	)

	AnalyticsExportErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "analytics_export_errors_total",
			Help: "Total number of analytics export errors, by publisher and code " +
				"(HTTP status, or a short error class for non-HTTP failures)",
		},
		[]string{"publisher", "code"},
	)

	ResolutionFailuresTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "resolution_failures_total",
			Help:      "Total number of requests whose logical operation could not be resolved to a policy chain",
		},
		[]string{"resolver", "kind"},
	)

	RouteResolutionIngestFailuresTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "route_resolution_ingest_failures_total",
			Help:      "Total number of routes skipped at xDS ingest because their resolution config is unusable",
		},
		[]string{"reason"},
	)

	// Correlation-store metrics (internal/analytics/correlation): the in-process
	// ext_proc->ALS handoff for captured headers and bodies, keyed per stream,
	// that replaces their Envoy dynamic-metadata round trip. A rejected write keeps
	// that field in metadata, so rejected_* results show how often the store is
	// too small rather than any data loss.
	CorrelationStoreWritesTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "correlation_store_writes_total",
			Help: "Total number of captured fields offered to the correlation store, by result " +
				"(stored; rejected_full or rejected_budget, which keep the field in Envoy metadata). " +
				"Fields refused while body storage is disabled are not counted.",
		},
		[]string{"result"},
	)

	CorrelationStoreReadsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "correlation_store_reads_total",
			Help:      "Total number of ALS correlation-store lookups, by result (hit, miss)",
		},
		[]string{"result"},
	)

	CorrelationStoreEvictionsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "correlation_store_evictions_total",
			Help: "Total number of unread correlation-store entries reclaimed to make room, by reason " +
				"(ttl: response finished more than the TTL ago; max_age: response never seen to finish " +
				"within max_entry_age, usually an access-log entry Envoy dropped)",
		},
		[]string{"reason"},
	)

	PolicyParamsDroppedTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "policy_params_dropped_total",
			Help:      "API parameters dropped because the policy does not declare them (parameter isolation), counted once per route, policy and parameter",
		},
		[]string{"policy_name", "policy_version"},
	)
	CallerClassificationsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "caller_classifications_total",
			Help:      "Requests whose auth policy set a caller context, by caller classification",
		},
		[]string{"policy_name", "subject_type", "subject_source", "actor_type", "actor_source", "trust_tier", "delegation", "external_in_chain"},
	)
	CallerLookupsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "caller_lookups_total",
			Help:      "Agent-registry lookup outcomes per party",
		},
		[]string{"policy_name", "key_manager", "party", "outcome"},
	)
	CallerLookupDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "caller_lookup_duration_seconds",
			Help:      "Duration of remote agent-registry lookups",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2},
		},
		[]string{"key_manager", "outcome"},
	)
	CallerConfigInvalid = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "caller_config_invalid",
			Help:      "1 when a key manager or introspection provider is refused for an invalid caller configuration",
		},
		[]string{"policy_name", "key_manager"},
	)
	CallerLookupBreakerOpen = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "caller_lookup_breaker_open",
			Help:      "1 while a key manager's agent-registry lookup breaker is open",
		},
		[]string{"key_manager"},
	)
	CallerLookupCacheEvictionsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "caller_lookup_cache_evictions_total",
			Help:      "Unexpired agent-registry lookup answers dropped to make room; a steady increase means lookup.maxEntries is too small",
		},
		[]string{"key_manager"},
	)
	AuthzDecisionsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "authorization_decisions_total",
			Help:      "Authorization decisions made by policies (allow, deny, challenge), by closed reason code and caller classification",
		},
		[]string{"policy_name", "decision", "reason", "subject_type", "actor_type", "trust_tier"},
	)
}

func registerCounterVec(v CounterVec) {
	if !Enabled {
		return
	}
	if wrapper, ok := v.(*counterVecWrapper); ok {
		if err := registry.Register(wrapper.CounterVec); err != nil {
			// Already registered or other error - ignore
		}
	}
}

func registerHistogramVec(v HistogramVec) {
	if !Enabled {
		return
	}
	if wrapper, ok := v.(*histogramVecWrapper); ok {
		if err := registry.Register(wrapper.HistogramVec); err != nil {
			// Already registered or other error - ignore
		}
	}
}

func registerGaugeVec(v GaugeVec) {
	if !Enabled {
		return
	}
	if wrapper, ok := v.(*gaugeVecWrapper); ok {
		if err := registry.Register(wrapper.GaugeVec); err != nil {
			// Already registered or other error - ignore
		}
	}
}

func registerGauge(v Gauge) {
	if !Enabled {
		return
	}
	if g, ok := v.(prometheus.Gauge); ok {
		if err := registry.Register(g); err != nil {
			// Already registered or other error - ignore
		}
	}
}

func registerCounter(v Counter) {
	if !Enabled {
		return
	}
	if c, ok := v.(prometheus.Counter); ok {
		if err := registry.Register(c); err != nil {
			// Already registered or other error - ignore
		}
	}
}

func registerGaugeFunc(v GaugeFunc) {
	if !Enabled || v == nil {
		return
	}
	if err := registry.Register(v); err != nil {
		// Already registered or other error - ignore
	}
}

func initRegistry() {
	registry = prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector())
	registry.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	registerCounterVec(RequestsTotal)
	registerHistogramVec(RequestDurationSeconds)
	registerCounterVec(RequestErrorsTotal)
	registerCounterVec(ShortCircuitsTotal)

	registerCounterVec(PolicyExecutionsTotal)
	registerHistogramVec(PolicyDurationSeconds)
	registerCounterVec(PolicySkippedTotal)
	registerGaugeVec(PoliciesPerChain)

	registerGaugeVec(PolicyChainsLoaded)
	registerCounterVec(XDSUpdatesTotal)
	registerGaugeVec(XDSConnectionState)
	registerGaugeVec(SnapshotSize)

	registerGauge(ActiveStreams)
	registerCounterVec(BodyBytesProcessed)
	registerHistogramVec(ContextBuildDurationSeconds)

	registerGauge(Up)
	registerGaugeVec(GRPCConnectionsActive)
	registerGaugeFunc(Goroutines)
	registerGaugeVec(MemoryBytes)

	registerCounterVec(PolicyErrorsTotal)
	registerCounterVec(StreamErrorsTotal)
	registerCounter(RouteLookupFailuresTotal)
	registerCounterVec(PanicRecoveriesTotal)

	registerCounterVec(TrafficLogWrittenTotal)
	registerCounterVec(TrafficLogDroppedTotal)
	registerGaugeVec(TrafficLogQueueDepth)
	registerGaugeVec(TrafficLogQueueCapacity)
	registerHistogramVec(TrafficLogFlushDurationSecond)
	registerCounterVec(TrafficLogWriteErrorsTotal)

	registerCounterVec(AnalyticsPublishedTotal)
	registerCounterVec(AnalyticsDroppedTotal)
	registerGaugeVec(AnalyticsQueueDepth)
	registerGaugeVec(AnalyticsQueueCapacity)
	registerHistogramVec(AnalyticsExportDurationSeconds)
	registerCounterVec(AnalyticsExportErrorsTotal)
	registerCounterVec(CorrelationStoreWritesTotal)
	registerCounterVec(CorrelationStoreReadsTotal)
	registerCounterVec(CorrelationStoreEvictionsTotal)
	registerCounterVec(PolicyParamsDroppedTotal)
	registerCounterVec(CallerClassificationsTotal)
	registerCounterVec(CallerLookupsTotal)
	registerHistogramVec(CallerLookupDurationSeconds)
	registerGaugeVec(CallerConfigInvalid)
	registerGaugeVec(CallerLookupBreakerOpen)
	registerCounterVec(CallerLookupCacheEvictionsTotal)
	registerCounterVec(AuthzDecisionsTotal)

	registerCounterVec(ResolutionFailuresTotal)
	registerCounterVec(RouteResolutionIngestFailuresTotal)

	Up.Set(1)
}

// Init initializes the metrics registry with all collectors.
// This must be called after SetEnabled() has been called.
func Init() *prometheus.Registry {
	once.Do(func() {
		// Initialize all metric variables first
		initMetrics()

		if !Enabled {
			registry = prometheus.NewRegistry()
			return
		}
		initRegistry()
	})

	return registry
}

// GetRegistry returns the prometheus registry
func GetRegistry() *prometheus.Registry {
	if registry == nil {
		return Init()
	}
	return registry
}

// UpdateMemoryMetrics updates memory-related metrics
func UpdateMemoryMetrics() {
	if !Enabled {
		return
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	MemoryBytes.WithLabelValues("heap_alloc").Set(float64(m.HeapAlloc))
	MemoryBytes.WithLabelValues("heap_sys").Set(float64(m.HeapSys))
	MemoryBytes.WithLabelValues("stack").Set(float64(m.StackInuse))
}
