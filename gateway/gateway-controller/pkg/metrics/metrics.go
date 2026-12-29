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

package metrics

import (
	"fmt"
	"runtime"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

const (
	namespace = "gateway_controller"
)

var (
	once     sync.Once
	registry *prometheus.Registry

	APIOperationsTotal          CounterVec
	APIOperationDurationSeconds HistogramVec
	APIsTotal                   GaugeVec
	ValidationErrorsTotal       CounterVec
	DeploymentLatencySeconds    Histogram

	SnapshotGenerationDurationSeconds HistogramVec
	SnapshotGenerationTotal           CounterVec
	SnapshotSize                      GaugeVec
	PolicyEngineSnapshotSize          GaugeVec
	TranslationErrorsTotal            CounterVec
	RoutesPerAPI                      Histogram

	XDSClientsConnected      GaugeVec
	XDSStreamRequestsTotal   CounterVec
	XDSSnapshotAckTotal      CounterVec
	XDSReplicaBehindSince    GaugeVec
	XDSStreamDurationSeconds HistogramVec

	DatabaseOperationsTotal          CounterVec
	DatabaseOperationDurationSeconds HistogramVec
	DatabaseSizeBytes                GaugeVec
	ConfigStoreSize                  GaugeVec
	StorageErrorsTotal               CounterVec

	CertificatesTotal          GaugeVec
	CertificateOperationsTotal CounterVec
	CertificateExpirySeconds   GaugeVec
	SDSUpdatesTotal            CounterVec

	PoliciesTotal               GaugeVec
	PolicyChainLength           HistogramVec
	PolicySnapshotUpdatesTotal  CounterVec
	PolicyValidationErrorsTotal CounterVec

	ControlPlaneConnectionState       GaugeVec
	ControlPlaneReconnectionsTotal    Counter
	ControlPlaneEventsSentTotal       CounterVec
	ControlPlaneMessageLatencySeconds Histogram

	HTTPRequestsTotal          CounterVec
	HTTPRequestDurationSeconds HistogramVec
	HTTPRequestSizeBytes       HistogramVec
	HTTPResponseSizeBytes      HistogramVec
	ConcurrentRequests         Gauge

	LLMProvidersTotal         GaugeVec
	LLMProviderTemplatesTotal Gauge
	MCPProxiesTotal           GaugeVec
	AgentsTotal               GaugeVec
	LLMOperationsTotal        CounterVec

	Up                     Gauge
	Info                   GaugeVec
	Goroutines             GaugeFunc
	MemoryBytes            GaugeVec
	SnapshotCacheSizeBytes Gauge
	ConfigReloadTimestamp  Gauge

	ValidationDurationSeconds HistogramVec
	ErrorsTotal               CounterVec
	PanicRecoveriesTotal      CounterVec
)

// initMetrics initializes all metric variables.
// This must be called after SetEnabled() to ensure proper noop behavior when disabled.
func initMetrics() {
	APIOperationsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "api_operations_total",
			Help:      "Total number of API operations",
		},
		[]string{"operation", "status", "api_type"},
	)

	APIOperationDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "api_operation_duration_seconds",
			Help:      "Duration of API operations in seconds",
			Buckets:   []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0},
		},
		[]string{"operation", "api_type"},
	)

	APIsTotal = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "apis_total",
			Help:      "Total number of deployed APIs",
		},
		[]string{"api_type", "status"},
	)

	ValidationErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "validation_errors_total",
			Help:      "Total number of validation errors",
		},
		[]string{"operation", "error_type"},
	)

	DeploymentLatencySeconds = newHistogram(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "deployment_latency_seconds",
			Help:      "End-to-end deployment latency in seconds",
			Buckets:   []float64{0.1, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0, 60.0},
		},
	)

	SnapshotGenerationDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "snapshot_generation_duration_seconds",
			Help:      "Duration of snapshot generation in seconds",
			Buckets:   []float64{0.01, 0.05, 0.1, 0.5, 1.0, 2.5, 5.0, 10.0},
		},
		[]string{"type"},
	)

	SnapshotGenerationTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "snapshot_generation_total",
			Help:      "Total number of snapshot generations",
		},
		[]string{"type", "status", "trigger"},
	)

	SnapshotSize = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "snapshot_size",
			Help:      "Size of xDS snapshot resources",
		},
		[]string{"resource_type"},
	)

	PolicyEngineSnapshotSize = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "policy_engine_snapshot_size",
			Help:      "Size of xDS snapshot resources sent to policy engine",
		},
		[]string{"resource_type"},
	)

	TranslationErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "translation_errors_total",
			Help:      "Total number of configuration translation errors",
		},
		[]string{"error_type"},
	)

	RoutesPerAPI = newHistogram(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "routes_per_api",
			Help:      "Number of routes per API",
			Buckets:   []float64{1, 5, 10, 25, 50, 100, 250},
		},
	)

	XDSClientsConnected = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "xds_clients_connected",
			Help:      "Number of connected xDS clients",
		},
		[]string{"server", "node_id"},
	)

	XDSStreamRequestsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "xds_stream_requests_total",
			Help:      "Total number of xDS stream requests",
		},
		[]string{"server", "type_url", "operation"},
	)

	XDSSnapshotAckTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "xds_snapshot_ack_total",
			Help:      "Total number of xDS snapshot ACK/NACK",
		},
		[]string{"server", "node_id", "status"},
	)

	XDSReplicaBehindSince = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "xds_replica_behind_since_timestamp_seconds",
			Help:      "When a connected gateway replica was sent the oldest configuration update it has not accepted, or subscribed again if that was later, as a Unix timestamp; 0 when it has accepted everything",
		},
		[]string{"server", "replica", "type_url"},
	)

	XDSStreamDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "xds_stream_duration_seconds",
			Help:      "Duration of xDS streams in seconds",
			Buckets:   []float64{1, 5, 30, 60, 300, 600, 1800, 3600},
		},
		[]string{"server", "node_id"},
	)

	DatabaseOperationsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "database_operations_total",
			Help:      "Total number of database operations",
		},
		[]string{"operation", "table", "status"},
	)

	DatabaseOperationDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "database_operation_duration_seconds",
			Help:      "Duration of database operations in seconds",
			Buckets:   []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1.0},
		},
		[]string{"operation", "table"},
	)

	DatabaseSizeBytes = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "database_size_bytes",
			Help:      "Size of database in bytes",
		},
		[]string{"database"},
	)

	ConfigStoreSize = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "config_store_size",
			Help:      "Number of items in config store",
		},
		[]string{"type"},
	)

	StorageErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "storage_errors_total",
			Help:      "Total number of storage errors",
		},
		[]string{"operation", "error_type"},
	)

	CertificatesTotal = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "certificates_total",
			Help:      "Total number of certificates",
		},
		[]string{"usage"},
	)

	CertificateOperationsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "certificate_operations_total",
			Help:      "Total number of certificate operations",
		},
		[]string{"operation", "status"},
	)

	CertificateExpirySeconds = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "certificate_expiry_seconds",
			Help:      "Certificate expiry time in seconds since epoch",
		},
		[]string{"cert_id", "cert_name"},
	)

	SDSUpdatesTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "sds_updates_total",
			Help:      "Total number of SDS updates",
		},
		[]string{"status"},
	)

	PoliciesTotal = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "policies_total",
			Help:      "Total number of policies",
		},
		[]string{"api_id", "route"},
	)

	PolicyChainLength = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "policy_chain_length",
			Help:      "Length of policy chains",
			Buckets:   []float64{0, 1, 2, 5, 10, 20, 50},
		},
		[]string{"api_id", "route"},
	)

	PolicySnapshotUpdatesTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "policy_snapshot_updates_total",
			Help:      "Total number of policy snapshot updates",
		},
		[]string{"status"},
	)

	PolicyValidationErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "policy_validation_errors_total",
			Help:      "Total number of policy validation errors",
		},
		[]string{"error_type"},
	)

	ControlPlaneConnectionState = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "control_plane_connection_state",
			Help:      "Control plane connection state (1=connected, 0=disconnected)",
		},
		[]string{"state"},
	)

	ControlPlaneReconnectionsTotal = newCounter(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "control_plane_reconnections_total",
			Help:      "Total number of control plane reconnections",
		},
	)

	ControlPlaneEventsSentTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "control_plane_events_sent_total",
			Help:      "Total number of control plane events sent",
		},
		[]string{"event_type", "status"},
	)

	ControlPlaneMessageLatencySeconds = newHistogram(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "control_plane_message_latency_seconds",
			Help:      "Control plane message latency in seconds",
			Buckets:   []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0},
		},
	)

	HTTPRequestsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "http_requests_total",
			Help:      "Total number of HTTP requests",
		},
		[]string{"method", "endpoint", "status_code"},
	)

	HTTPRequestDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "http_request_duration_seconds",
			Help:      "HTTP request duration in seconds",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0},
		},
		[]string{"method", "endpoint"},
	)

	HTTPRequestSizeBytes = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "http_request_size_bytes",
			Help:      "HTTP request size in bytes",
			Buckets:   []float64{100, 1000, 10000, 100000, 1000000},
		},
		[]string{"endpoint"},
	)

	HTTPResponseSizeBytes = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "http_response_size_bytes",
			Help:      "HTTP response size in bytes",
			Buckets:   []float64{100, 1000, 10000, 100000, 1000000},
		},
		[]string{"endpoint"},
	)

	ConcurrentRequests = newGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "concurrent_requests",
			Help:      "Number of concurrent HTTP requests",
		},
	)

	LLMProvidersTotal = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "llm_providers_total",
			Help:      "Total number of LLM providers",
		},
		[]string{"status"},
	)

	LLMProviderTemplatesTotal = newGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "llm_provider_templates_total",
			Help:      "Total number of LLM provider templates",
		},
	)

	MCPProxiesTotal = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "mcp_proxies_total",
			Help:      "Total number of MCP proxies",
		},
		[]string{"type", "status"},
	)

	// A resource count, not an invocation count: it says how many Agents this
	// controller has deployed, and never moves when one of them is called. Agent
	// invocation volume is a business metric computed downstream from analytics
	// events, where it can be broken down by canonical operation and consumer —
	// dimensions that have no place on a gauge.
	AgentsTotal = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "agents_total",
			Help:      "Total number of deployed Agents",
		},
		[]string{"status"},
	)

	LLMOperationsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "llm_operations_total",
			Help:      "Total number of LLM operations",
		},
		[]string{"operation", "status"},
	)

	Up = newGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "up",
			Help:      "Gateway controller liveness indicator (1=up, 0=down)",
		},
	)

	Info = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "info",
			Help:      "Gateway controller build information",
		},
		[]string{"version", "storage_type", "build_date"},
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

	SnapshotCacheSizeBytes = newGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "snapshot_cache_size_bytes",
			Help:      "Size of xDS snapshot cache in bytes",
		},
	)

	ConfigReloadTimestamp = newGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "config_reload_timestamp",
			Help:      "Timestamp of last configuration reload",
		},
	)

	ValidationDurationSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "validation_duration_seconds",
			Help:      "Duration of validation operations in seconds",
			Buckets:   []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1},
		},
		[]string{"validator_type"},
	)

	ErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "errors_total",
			Help:      "Total number of errors by component",
		},
		[]string{"component", "error_type"},
	)

	PanicRecoveriesTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "panic_recoveries_total",
			Help:      "Total number of panic recoveries",
		},
		[]string{"component"},
	)
}

func registerCounterVec(v CounterVec) {
	if !Enabled {
		return
	}
	wrapper, ok := v.(*counterVecWrapper)
	if !ok {
		panic("registerCounterVec: type assertion failed for CounterVec wrapper")
	}
	if err := registry.Register(wrapper.CounterVec); err != nil {
		if _, ok := err.(*prometheus.AlreadyRegisteredError); ok {
			// Metric already registered, ignore
			return
		}
		// Surface other registration errors
		panic(fmt.Errorf("registerCounterVec: failed to register metric: %w", err))
	}
}

func registerHistogramVec(v HistogramVec) {
	if !Enabled {
		return
	}
	wrapper, ok := v.(*histogramVecWrapper)
	if !ok {
		panic("registerHistogramVec: type assertion failed for HistogramVec wrapper")
	}
	if err := registry.Register(wrapper.HistogramVec); err != nil {
		if _, ok := err.(*prometheus.AlreadyRegisteredError); ok {
			// Metric already registered, ignore
			return
		}
		// Surface other registration errors
		panic(fmt.Errorf("registerHistogramVec: failed to register metric: %w", err))
	}
}

func registerHistogram(v Histogram) {
	if !Enabled {
		return
	}
	h, ok := v.(prometheus.Histogram)
	if !ok {
		panic("registerHistogram: type assertion failed for Histogram")
	}
	if err := registry.Register(h); err != nil {
		if _, ok := err.(*prometheus.AlreadyRegisteredError); ok {
			// Metric already registered, ignore
			return
		}
		// Surface other registration errors
		panic(fmt.Errorf("registerHistogram: failed to register metric: %w", err))
	}
}

func registerGaugeVec(v GaugeVec) {
	if !Enabled {
		return
	}
	wrapper, ok := v.(*gaugeVecWrapper)
	if !ok {
		panic("registerGaugeVec: type assertion failed for GaugeVec wrapper")
	}
	if err := registry.Register(wrapper.GaugeVec); err != nil {
		if _, ok := err.(*prometheus.AlreadyRegisteredError); ok {
			// Metric already registered, ignore
			return
		}
		// Surface other registration errors
		panic(fmt.Errorf("registerGaugeVec: failed to register metric: %w", err))
	}
}

func registerGauge(v Gauge) {
	if !Enabled {
		return
	}
	g, ok := v.(prometheus.Gauge)
	if !ok {
		panic("registerGauge: type assertion failed for Gauge")
	}
	if err := registry.Register(g); err != nil {
		if _, ok := err.(*prometheus.AlreadyRegisteredError); ok {
			// Metric already registered, ignore
			return
		}
		// Surface other registration errors
		panic(fmt.Errorf("registerGauge: failed to register metric: %w", err))
	}
}

func registerCounter(v Counter) {
	if !Enabled {
		return
	}
	c, ok := v.(prometheus.Counter)
	if !ok {
		panic("registerCounter: type assertion failed for Counter")
	}
	if err := registry.Register(c); err != nil {
		if _, ok := err.(*prometheus.AlreadyRegisteredError); ok {
			// Metric already registered, ignore
			return
		}
		// Surface other registration errors
		panic(fmt.Errorf("registerCounter: failed to register metric: %w", err))
	}
}

func registerGaugeFunc(v GaugeFunc) {
	if !Enabled || v == nil {
		return
	}
	if err := registry.Register(v); err != nil {
		if _, ok := err.(*prometheus.AlreadyRegisteredError); ok {
			// Metric already registered, ignore
			return
		}
		// Surface other registration errors
		panic(fmt.Errorf("registerGaugeFunc: failed to register metric: %w", err))
	}
}

func initRegistry() {
	registry = prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector())
	registry.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	registerCounterVec(APIOperationsTotal)
	registerHistogramVec(APIOperationDurationSeconds)
	registerGaugeVec(APIsTotal)
	registerCounterVec(ValidationErrorsTotal)
	registerHistogram(DeploymentLatencySeconds)

	registerHistogramVec(SnapshotGenerationDurationSeconds)
	registerCounterVec(SnapshotGenerationTotal)
	registerGaugeVec(SnapshotSize)
	registerGaugeVec(PolicyEngineSnapshotSize)
	registerCounterVec(TranslationErrorsTotal)
	registerHistogram(RoutesPerAPI)

	registerGaugeVec(XDSClientsConnected)
	registerCounterVec(XDSStreamRequestsTotal)
	registerCounterVec(XDSSnapshotAckTotal)
	registerGaugeVec(XDSReplicaBehindSince)
	registerHistogramVec(XDSStreamDurationSeconds)

	registerCounterVec(DatabaseOperationsTotal)
	registerHistogramVec(DatabaseOperationDurationSeconds)
	registerGaugeVec(DatabaseSizeBytes)
	registerGaugeVec(ConfigStoreSize)
	registerCounterVec(StorageErrorsTotal)

	registerGaugeVec(CertificatesTotal)
	registerCounterVec(CertificateOperationsTotal)
	registerGaugeVec(CertificateExpirySeconds)
	registerCounterVec(SDSUpdatesTotal)

	registerGaugeVec(PoliciesTotal)
	registerHistogramVec(PolicyChainLength)
	registerCounterVec(PolicySnapshotUpdatesTotal)
	registerCounterVec(PolicyValidationErrorsTotal)

	registerGaugeVec(ControlPlaneConnectionState)
	registerCounter(ControlPlaneReconnectionsTotal)
	registerCounterVec(ControlPlaneEventsSentTotal)
	registerHistogram(ControlPlaneMessageLatencySeconds)

	registerCounterVec(HTTPRequestsTotal)
	registerHistogramVec(HTTPRequestDurationSeconds)
	registerHistogramVec(HTTPRequestSizeBytes)
	registerHistogramVec(HTTPResponseSizeBytes)
	registerGauge(ConcurrentRequests)

	registerGaugeVec(LLMProvidersTotal)
	registerGauge(LLMProviderTemplatesTotal)
	registerGaugeVec(MCPProxiesTotal)
	registerGaugeVec(AgentsTotal)
	registerCounterVec(LLMOperationsTotal)

	registerGauge(Up)
	registerGaugeVec(Info)
	registerGaugeFunc(Goroutines)
	registerGaugeVec(MemoryBytes)
	registerGauge(SnapshotCacheSizeBytes)
	registerGauge(ConfigReloadTimestamp)

	registerHistogramVec(ValidationDurationSeconds)
	registerCounterVec(ErrorsTotal)
	registerCounterVec(PanicRecoveriesTotal)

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
