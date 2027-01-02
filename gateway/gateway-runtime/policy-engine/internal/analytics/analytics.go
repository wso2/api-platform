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

package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	v3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/correlation"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	hdrs "github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/headers"
	analytics_publisher "github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/publishers"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

const lazyResourceTypeLLMProviderTemplate = "LlmProviderTemplate"
const lazyResourceTypeProviderTemplateMapping = "ProviderTemplateMapping"

// EventCategory represents the category of an event.
type EventCategory string

// FaultCategory represents the category of a fault.
type FaultCategory string

// RFC3339Millis represents the RFC3339 date format with milliseconds.
const RFC3339Millis = "2006-01-02T15:04:05.000Z07:00"

const (
	// EventCategorySuccess represents a successful event.
	EventCategorySuccess EventCategory = "SUCCESS"
	// EventCategoryFault represents a fault event.
	EventCategoryFault EventCategory = "FAULT"
	// EventCategoryInvalid represents an invalid event.
	EventCategoryInvalid EventCategory = "INVALID"
	// FaultCategoryTargetConnectivity represents a target connectivity fault.
	FaultCategoryTargetConnectivity FaultCategory = "TARGET_CONNECTIVITY"
	// FaultCategoryOther represents other faults.
	FaultCategoryOther FaultCategory = "OTHER"
	// DefaultAnalyticsPublisher represents the default analytics publisher.
	DefaultAnalyticsPublisher = "default"
	// MoesifAnalyticsPublisher represents the Moesif analytics publisher.
	MoesifAnalyticsPublisher = "moesif"
	// OTelAnalyticsPublisher represents the OpenTelemetry analytics publisher
	OTelAnalyticsPublisher = "otel"

	// RequestHeadersKey, ResponseHeadersKey, RequestPayloadKey and
	// ResponsePayloadKey are the analytics_data keys that carry captured headers
	// and bodies. The analytics system policy writes them, the ext_proc handler
	// (internal/kernel) hands them to the correlation store, and the ALS side reads
	// them back. This is their only definition in the policy engine.
	RequestHeadersKey  = "request_headers"
	ResponseHeadersKey = "response_headers"
	RequestPayloadKey  = "request_payload"
	ResponsePayloadKey = "response_payload"

	// PromptTokenCountMetadataKey represents the prompt token count metadata key.
	PromptTokenCountMetadataKey string = "aitoken:prompttokencount"
	// CompletionTokenCountMetadataKey represents the completion token count metadata key.
	CompletionTokenCountMetadataKey string = "aitoken:completiontokencount"
	// TotalTokenCountMetadataKey represents the total token count metadata key.
	TotalTokenCountMetadataKey string = "aitoken:totaltokencount"
	// ModelIDMetadataKey represents the model name metadata key.
	ModelIDMetadataKey string = "aitoken:modelid"

	// AIProviderNameMetadataKey represents the AI provider metadata key.
	AIProviderNameMetadataKey string = "ai:providername"
	// AIProviderAPIVersionMetadataKey represents the AI provider API version metadata key.
	AIProviderAPIVersionMetadataKey string = "ai:providerversion"

	// ModelPropertiesMetadataKey carries the model gateway facts for a request on the
	// model endpoint — the Model asked for, the target that served it and the provider
	// behind that target — as a JSON object. Written by the analytics system policy
	// (gateway/system-policies/analytics, ModelPropertiesKey), which must spell it the same.
	ModelPropertiesMetadataKey string = "llm_model_properties"
	// ModelAnalyticsProperty is the event property the model gateway facts are reported under.
	ModelAnalyticsProperty = "modelAnalytics"

	// RequestModelIDMetadataKey represents the model named in the request
	// (Separate from ModelIDMetadataKey (which resolves to the response model).
	RequestModelIDMetadataKey string = "aitoken:requestmodelid"

	// UserIDMetadataKey represents the user ID metadata key for analytics.
	UserIDMetadataKey string = "x-wso2-user-id"

	// InternalLoopbackMetadataKey is the analytics metadata key for the marker added to the proxy's
	// internal loopback request to the provider.
	InternalLoopbackMetadataKey string = "x-wso2-internal-loopback"

	// PropInternalLoopbackProvider marks the provider-side loopback hop of a proxy call
	// so Process can drop the duplicate event before publisher fan-out.
	PropInternalLoopbackProvider string = "isInternalLoopbackProvider"
)

// RouteStaticMetadata holds the deploy-time route metadata needed to populate
// an analytics event without round-tripping static strings through Envoy ext_proc
// dynamic metadata.
type RouteStaticMetadata struct {
	APIID         string
	APIName       string
	APIVersion    string
	APIContext    string
	OperationPath string
	APIKind       string
	ProjectID     string
}

// RouteMetadataLookup resolves immutable route metadata by Envoy route name
// (AccessLogCommon.RouteName) within the policy-engine process.
type RouteMetadataLookup interface {
	LookupRouteStaticMetadata(routeName string) (RouteStaticMetadata, bool)
}

// Analytics represents analytics collector service.
type Analytics struct {
	// cfg represents the server configuration.
	cfg *config.Config
	// publishers represents the publishers.
	publishers []analytics_publisher.Publisher
	// missingDirectPeerWarn limits the "direct remote address unavailable" warning to one
	// line per process which otherwise repeating it once per request would flood the logs
	missingDirectPeerWarn sync.Once
	// correlationStore looks up captured request/response headers and bodies by
	// request id, written by the ext_proc handler as it builds each phase's
	// response (see internal/analytics/correlation and internal/kernel's
	// storeInProcess).
	// Nil when the collector is disabled, or in any test/caller that never calls
	// SetCorrelationStore -- prepareAnalyticEvent treats a nil store exactly like
	// a miss, falling back to decoding headers from the access-log entry's own
	// metadata, so every existing caller keeps working unchanged.
	correlationStore *correlation.Store
	// routeMetadata resolves immutable deploy-time route metadata by Envoy route
	// name within this process, avoiding ext_proc dynamic-metadata round-trips
	// and preserving analytics parity when ext_proc is bypassed.
	routeMetadata RouteMetadataLookup
}

// SetCorrelationStore wires the ext_proc↔ALS correlation store into this
// Analytics instance. Called once at startup from
// internal/utils.newAccessLogServiceServer when the collector is enabled; left
// unset (nil) otherwise, and in every test that constructs Analytics directly.
func (c *Analytics) SetCorrelationStore(store *correlation.Store) {
	c.correlationStore = store
}

// SetRouteMetadataLookup wires an in-process route metadata lookup into this
// Analytics instance. Called once at startup before serving ALS requests.
func (c *Analytics) SetRouteMetadataLookup(lookup RouteMetadataLookup) {
	c.routeMetadata = lookup
}

// NewAnalytics creates a new instance of Analytics. Publishers are assembled from
// each independently-configured consumer of the collected data: the analytics
// consumer ([analytics], e.g. Moesif) and the traffic-logging consumer
// ([traffic_logging], stdout JSON). Both rely on the collector being enabled to
// receive any events.
func NewAnalytics(cfg *config.Config) *Analytics {
	analyticsCfg := cfg.Analytics
	publishers := make([]analytics_publisher.Publisher, 0)
	if analyticsCfg.Enabled {
		for _, publisherName := range analyticsCfg.EnabledPublishers {
			switch publisherName {
			case MoesifAnalyticsPublisher:
				publisher := analytics_publisher.NewMoesif(&analyticsCfg.Publishers.Moesif)
				if publisher != nil {
					publishers = append(publishers, publisher)
					slog.Info("Moesif publisher added")
				}
			case OTelAnalyticsPublisher:
				publisher, err := analytics_publisher.NewOTel(&analyticsCfg.Publishers.OTel)
				if err != nil {
					// Fail closed on invalid TLS material to avoid a healthy-looking gateway
					// silently exporting nothing. Validation already confirms the material loads.
					slog.Error("Failed to initialize the OTel analytics publisher; refusing to start", "error", err)
					panic(fmt.Sprintf("otel analytics publisher configuration is unusable: %v", err))
				}
				publishers = append(publishers, publisher)
				slog.Info("OTel publisher added")
			default:
				slog.Warn("Unknown publisher type", "type", publisherName)
			}
		}
	}

	// Traffic logging is a standalone consumer, independent of analytics.
	if cfg.TrafficLogging.Enabled {
		logPublisher, err := analytics_publisher.NewLog(&cfg.TrafficLogging, &cfg.Collector)
		if err != nil {
			// Fail closed. Continuing without the configured sinks would leave
			// traffic logging on stdout or on nothing at all, and the stdout path
			// writes request and response bodies into the container log — the
			// exact disclosure a file or http sink is configured to prevent. This
			// is a startup-time condition verified locally, so refusing to run is
			// the correct outcome; config.Validate has already proven every sink
			// is constructible, which makes this branch defensive rather than
			// reachable in practice, except for a mistake in the template's content.
			slog.Error("Failed to initialize traffic logging; refusing to start", "error", err)
			panic(fmt.Sprintf("traffic logging configuration is unusable: %v", err))
		}
		publishers = append(publishers, logPublisher)
		slog.Info("Traffic logging publisher added", "outputs", cfg.TrafficLogging.Outputs)
	}

	if len(publishers) == 0 {
		slog.Debug("No analytics publishers found. Collected events will not be published.")
	}
	return &Analytics{
		cfg:        cfg,
		publishers: publishers,
	}
}

// Process processes event and publishes the data
func (c *Analytics) Process(event *v3.HTTPAccessLogEntry) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panic occurred",
				"error", r,
				"context", "Recovered from panic in Process method",
			)
		}
	}()
	if c.isInvalid(event) {
		slog.Error("Invalid event received from the access log service")
		return
	}

	analyticEvent := c.prepareAnalyticEvent(event)

	// Suppress the internal loopback provider hop of an LLM proxy call so a single client
	// call is counted once, detecting using the marker header set by the proxy
	// when carrying on its loopback forward
	if v, ok := analyticEvent.Properties[PropInternalLoopbackProvider].(bool); ok && v {
		correlationID := ""
		if analyticEvent.MetaInfo != nil {
			correlationID = analyticEvent.MetaInfo.CorrelationID
		}
		apiType := ""
		if analyticEvent.API != nil {
			apiType = analyticEvent.API.APIType
		}
		slog.Debug("Suppressing internal loopback provider analytics event",
			"apiType", apiType,
			"correlationId", correlationID,
		)
		return
	}

	for _, publisher := range c.publishers {
		publisher.Publish(analyticEvent)
	}

}

// Close shuts down every publisher that holds resources or buffers events,
// bounded by ctx. Publishers that do not implement Closer are skipped.
//
// Call this only after the ALS server has stopped accepting events, so the flush
// does not race new arrivals. Without it, a buffering publisher (the traffic-log
// HTTP sink, Moesif) loses its in-flight batch on every pod restart, rolling update
// and scale-down.
func (c *Analytics) Close(ctx context.Context) error {
	var errs []error
	for _, publisher := range c.publishers {
		closer, ok := publisher.(analytics_publisher.Closer)
		if !ok {
			continue
		}
		if err := closer.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// isInternalLoopbackHop identifies the provider-side hop of an LLM proxy loopback call by requiring
// both the proxy marker and the unforgeable direct TCP peer; if the peer is unavailable, it fails open, warns once, and allows duplicates.
func (c *Analytics) isInternalLoopbackHop(apiType, marker, directRemoteIP, downstreamListener, correlationID string) bool {
	if apiType != "LlmProvider" || marker != "true" {
		return false
	}
	if directRemoteIP == "" {
		// Warn once so the resulting duplicates are visible at the default (info) log level
		c.missingDirectPeerWarn.Do(func() {
			slog.Warn("Internal loopback marker present but downstream direct remote address is unavailable; not suppressing event (logged once per process)",
				"apiType", apiType,
				"correlationId", correlationID,
			)
		})
		// Enabling debug shows whether this affects all traffic or only some ingress paths.
		slog.Debug("Internal loopback marker present but downstream direct remote address is unavailable",
			"apiType", apiType,
			"downstreamListener", downstreamListener,
			"correlationId", correlationID,
		)
		return false
	}
	return isLoopbackAddress(directRemoteIP)
}

// isLoopbackAddress reports whether ip is an IPv4/IPv6 loopback address.
func isLoopbackAddress(ip string) bool {
	if ip == "127.0.0.1" || ip == "::1" {
		return true
	}
	if parsed := net.ParseIP(ip); parsed != nil {
		return parsed.IsLoopback()
	}
	return false
}

// isInvalid checks if the log entry is invalid.
func (c *Analytics) isInvalid(logEntry *v3.HTTPAccessLogEntry) bool {
	return logEntry.GetResponse() == nil
}

// GetFaultType returns the fault type.
//
// Deprecated: this has always returned FaultCategoryOther unconditionally and has no
// production caller — it cannot do better, because its receiver carries no failure and its
// signature takes no code. The real classification is classifyFault in fault.go, which is
// what populates Event.ErrorType. Kept only so an external caller does not break; use the
// classifier instead.
func (c *Analytics) GetFaultType() FaultCategory {
	return FaultCategoryOther
}

// lookupCorrelationPayload takes this access-log entry's captured headers and
// bodies from the ext_proc↔ALS correlation store. The key is the stream's
// correlation token (CorrelationTokenKey), which the ext_proc handler puts in
// analytics_data whenever it stored anything -- not Envoy's request id, which a
// client can supply and repeat across concurrent requests. The token is read only
// from analytics_data, which the engine alone writes: a same-named top-level
// ext_proc metadata key is ignored.
//
// Returns ok=false when the store was never wired in (collector disabled, or a
// caller that never called SetCorrelationStore), the entry carries no token (no
// ext_proc stream, e.g. a no-route 404, or nothing was stored for this request),
// or the store has no entry for it. None of these are errors: anything the store
// did not take is still in the entry's own metadata. A hit removes the entry,
// releasing any body it carries immediately.
func (c *Analytics) lookupCorrelationPayload(token string) (correlation.Payload, bool) {
	if c.correlationStore == nil {
		return correlation.Payload{}, false
	}
	if token == "" {
		return correlation.Payload{}, false
	}
	return c.correlationStore.Take(token)
}

func (c *Analytics) prepareAnalyticEvent(logEntry *v3.HTTPAccessLogEntry) *dto.Event {
	keyValuePairsFromMetadata := make(map[string]string)
	typedValuePairsFromMetadata := make(map[string]interface{})
	var correlationToken, traceID, spanID string

	// Structured arguments only: slog formats them (including the prototext of the
	// metadata struct below) only when debug logging is enabled.
	slog.Debug("Log entry", "logEntry", logEntry)
	if logEntry.CommonProperties != nil && logEntry.CommonProperties.Metadata != nil && logEntry.CommonProperties.Metadata.FilterMetadata != nil {
		slog.Debug("Proceeding to filtering metadata")
		if sv, exists := logEntry.CommonProperties.Metadata.FilterMetadata[constants.ExtProcFilterName]; exists {
			if sv.Fields != nil {
				slog.Debug("Filter metadata", "metadata", sv)
				for key, value := range sv.Fields {
					if value != nil {
						if key == "analytics_data" {
							// Handle the analytics_data struct
							if analyticsStruct := value.GetStructValue(); analyticsStruct != nil {
								for analyticsKey, analyticsValue := range analyticsStruct.Fields {
									if analyticsValue != nil {
										switch analyticsKey {
										case CorrelationTokenKey:
											correlationToken = analyticsValue.GetStringValue()
											continue
										case TraceIDKey:
											traceID = analyticsValue.GetStringValue()
											continue
										case SpanIDKey:
											spanID = analyticsValue.GetStringValue()
											continue
										}
										metadataValue := analyticsValue.AsInterface()
										typedValuePairsFromMetadata[analyticsKey] = metadataValue
										if stringValue, ok := metadataValue.(string); ok {
											keyValuePairsFromMetadata[analyticsKey] = stringValue
										} else {
											keyValuePairsFromMetadata[analyticsKey] = fmt.Sprintf("%v", metadataValue)
										}
									}
								}
							}
						} else if key == CorrelationTokenKey || key == TraceIDKey || key == SpanIDKey {
							// Reserved for analytics_data: a top-level key of this name
							// comes from a policy and must not select a stored entry.
							continue
						} else {
							// Handle regular string values
							metadataValue := value.AsInterface()
							typedValuePairsFromMetadata[key] = metadataValue
							if stringValue, ok := metadataValue.(string); ok {
								keyValuePairsFromMetadata[key] = stringValue
							} else {
								keyValuePairsFromMetadata[key] = fmt.Sprintf("%v", metadataValue)
							}
						}
					}
				}
			}
		}
	}

	// Fill missing static route fields from the in-process route table so
	// directly-resolved and bypassed routes do not need to round-trip immutable
	// deploy-time strings through Envoy ext_proc dynamic metadata.
	if c.routeMetadata != nil {
		if routeName := logEntry.GetCommonProperties().GetRouteName(); routeName != "" {
			if meta, ok := c.routeMetadata.LookupRouteStaticMetadata(routeName); ok {
				fillIfEmpty := func(key, value string) {
					if value != "" && keyValuePairsFromMetadata[key] == "" {
						keyValuePairsFromMetadata[key] = value
					}
				}
				fillIfEmpty(APIIDKey, meta.APIID)
				fillIfEmpty(APINameKey, meta.APIName)
				fillIfEmpty(APIVersionKey, meta.APIVersion)
				fillIfEmpty(APIContextKey, meta.APIContext)
				fillIfEmpty(dto.PropKeyOperationPath, meta.OperationPath)
				fillIfEmpty(APITypeKey, meta.APIKind)
				fillIfEmpty(ProjectIDKey, meta.ProjectID)
			}
		}
	}

	// Fall back to ALS-logged request headers for the dynamic headers that
	// AnalyticsPolicy.OnRequestHeaders reads on RestApi routes (explicit
	// FilterMetadata always wins).
	if reqHeaders := logEntry.GetRequest().GetRequestHeaders(); len(reqHeaders) > 0 {
		if keyValuePairsFromMetadata[AppIDKey] == "" {
			if v := reqHeaders[AppIDKey]; v != "" {
				keyValuePairsFromMetadata[AppIDKey] = v
			}
		}
		if keyValuePairsFromMetadata[AppNameKey] == "" {
			if v := reqHeaders[AppNameKey]; v != "" {
				keyValuePairsFromMetadata[AppNameKey] = v
			}
		}
		if keyValuePairsFromMetadata[InternalLoopbackMetadataKey] == "" {
			if v := reqHeaders[InternalLoopbackMetadataKey]; v != "" {
				keyValuePairsFromMetadata[InternalLoopbackMetadataKey] = "true"
			}
		}
	}

	// Consulted once here and used below where request/response headers are
	// attached to the event; every other field in this function is unaffected
	// and continues to come from the ALS-decoded metadata above.
	storedPayload, storeHit := c.lookupCorrelationPayload(correlationToken)

	event := &dto.Event{}
	slog.Debug("Analytics metadata", "values", keyValuePairsFromMetadata)

	// Prepare extended API
	extendedAPI := dto.ExtendedAPI{}
	extendedAPI.APIType = keyValuePairsFromMetadata[APITypeKey]
	// subType currently mirrors apiType; populated here so it flows through the analytics event.
	extendedAPI.SubType = keyValuePairsFromMetadata[APITypeKey]
	extendedAPI.APIID = keyValuePairsFromMetadata[APIIDKey]
	extendedAPI.APICreator = keyValuePairsFromMetadata[APICreatorKey]
	extendedAPI.APIName = keyValuePairsFromMetadata[APINameKey]
	extendedAPI.APIVersion = keyValuePairsFromMetadata[APIVersionKey]
	extendedAPI.APICreatorTenantDomain = keyValuePairsFromMetadata[APICreatorTenantDomainKey]
	extendedAPI.OrganizationID = keyValuePairsFromMetadata[APIOrganizationIDKey]
	extendedAPI.APIContext = keyValuePairsFromMetadata[APIContextKey]
	extendedAPI.EnvironmentID = keyValuePairsFromMetadata[APIEnvironmentKey]
	extendedAPI.ProjectID = keyValuePairsFromMetadata[ProjectIDKey]

	request := logEntry.GetRequest()
	response := logEntry.GetResponse()

	// Strip the query once at the source since it is shared across publishers and may contain credentials.
	requestPath, _, _ := strings.Cut(request.GetPath(), "?")
	// OriginalPath is the pre-rewrite :path, so it carries the client's query too.
	originalPath, _, _ := strings.Cut(request.GetOriginalPath(), "?")

	// Prepare operation
	operation := dto.Operation{}
	// operation.APIResourceTemplate = keyValuePairsFromMetadata[APIResourceTemplateKey]
	if request != nil {
		operation.APIResourceTemplate = originalPath
		operation.APIMethod = logEntry.Request.GetRequestMethod().String()
	}

	// Prepare target
	target := dto.Target{}
	target.ResponseCacheHit = isCacheHit(logEntry)
	if response != nil {
		target.TargetResponseCode = int(logEntry.GetResponse().GetResponseCode().GetValue())
		// target.Destination = keyValuePairsFromMetadata[DestinationKey]
		target.Destination = logEntry.GetRequest().GetAuthority() + requestPath
		target.ResponseCodeDetail = logEntry.GetResponse().GetResponseCodeDetails()
	}

	// Prepare Application
	application := &dto.Application{}
	if keyValuePairsFromMetadata[AppIDKey] == Unknown {
		application = c.getAnonymousApp()
	} else {
		application.ApplicationID = keyValuePairsFromMetadata[AppIDKey]
		application.KeyType = keyValuePairsFromMetadata[AppKeyTypeKey]
		application.ApplicationName = keyValuePairsFromMetadata[AppNameKey]
		application.ApplicationOwner = keyValuePairsFromMetadata[AppOwnerKey]
	}

	properties := logEntry.GetCommonProperties()
	if properties != nil && properties.TimeToLastRxByte != nil &&
		properties.TimeToFirstUpstreamTxByte != nil && properties.TimeToFirstUpstreamRxByte != nil &&
		properties.TimeToLastUpstreamRxByte != nil && properties.TimeToLastDownstreamTxByte != nil {

		toMs := func(secs int64, nanos int32) int64 {
			return (secs * 1000) + int64(nanos)/1_000_000
		}
		toUs := func(secs int64, nanos int32) int64 {
			return (secs * 1_000_000) + int64(nanos)/1000
		}

		// Moesif-oriented latencies (milliseconds).
		lastRx := toMs(properties.TimeToLastRxByte.Seconds, properties.TimeToLastRxByte.Nanos)
		firstUpTx := toMs(properties.TimeToFirstUpstreamTxByte.Seconds, properties.TimeToFirstUpstreamTxByte.Nanos)
		firstUpRx := toMs(properties.TimeToFirstUpstreamRxByte.Seconds, properties.TimeToFirstUpstreamRxByte.Nanos)
		lastUpRx := toMs(properties.TimeToLastUpstreamRxByte.Seconds, properties.TimeToLastUpstreamRxByte.Nanos)
		lastDownTx := toMs(properties.TimeToLastDownstreamTxByte.Seconds, properties.TimeToLastDownstreamTxByte.Nanos)

		event.Latencies = &dto.Latencies{
			BackendLatency:           lastUpRx - firstUpTx,
			RequestMediationLatency:  firstUpTx - lastRx,
			ResponseLatency:          lastDownTx - firstUpRx,
			ResponseMediationLatency: lastDownTx - lastUpRx,
			// Total request duration: downstream request received → downstream
			// response sent (DS_RX_BEG → DS_TX_END). None of the other four is a
			// substitute — ResponseLatency starts at the first upstream response byte,
			// so it omits everything the request spent getting there, and
			// BackendLatency covers only the upstream leg. This is the same span the
			// traffic-log path already computes as DurationUs, in milliseconds to match
			// its siblings here.
			Duration: lastDownTx,
		}

		// Traffic-log latencies (microseconds), derived from the same timepoints
		// at full precision. Kept separate from the millisecond Latencies above so
		// Moesif's units are unaffected.
		lastRxUs := toUs(properties.TimeToLastRxByte.Seconds, properties.TimeToLastRxByte.Nanos)
		firstUpTxUs := toUs(properties.TimeToFirstUpstreamTxByte.Seconds, properties.TimeToFirstUpstreamTxByte.Nanos)
		firstUpRxUs := toUs(properties.TimeToFirstUpstreamRxByte.Seconds, properties.TimeToFirstUpstreamRxByte.Nanos)
		lastDownTxUs := toUs(properties.TimeToLastDownstreamTxByte.Seconds, properties.TimeToLastDownstreamTxByte.Nanos)

		trafficLatencies := dto.TrafficLogLatencies{
			DurationUs:                lastDownTxUs,           // DS_RX_BEG → DS_TX_END
			RequestMediationLatencyUs: firstUpTxUs - lastRxUs, // DS_RX_END → US_TX_BEG
		}

		// US_TX_END → US_RX_BEG: time the backend spent before sending the first response byte (TTFB).
		if properties.TimeToLastUpstreamTxByte != nil {
			lastUpTxUs := toUs(properties.TimeToLastUpstreamTxByte.Seconds, properties.TimeToLastUpstreamTxByte.Nanos)
			trafficLatencies.BackendLatencyUs = firstUpRxUs - lastUpTxUs
		}

		// US_RX_BEG → DS_TX_BEG: gateway overhead processing the first response byte before writing downstream.
		if properties.TimeToFirstDownstreamTxByte != nil {
			firstDownTxUs := toUs(properties.TimeToFirstDownstreamTxByte.Seconds, properties.TimeToFirstDownstreamTxByte.Nanos)
			trafficLatencies.ResponseMediationLatencyUs = firstDownTxUs - firstUpRxUs
		}

		event.TrafficLogLatencies = &trafficLatencies
	}

	// prepare metaInfo
	metaInfo := dto.MetaInfo{}
	if logEntry.GetCommonProperties().GetStreamId() != "" {
		metaInfo.CorrelationID = logEntry.GetCommonProperties().GetStreamId()
	} else {
		metaInfo.CorrelationID = logEntry.GetRequest().GetRequestId()
	}
	metaInfo.RegionID = keyValuePairsFromMetadata[RegionKey]
	metaInfo.TraceID = traceID
	metaInfo.SpanID = spanID

	userAgent := logEntry.GetRequest().GetUserAgent()
	userName := keyValuePairsFromMetadata[APIUserNameKey]
	userIP := logEntry.GetCommonProperties().GetDownstreamRemoteAddress().GetSocketAddress().GetAddress()
	if userIP == "" {
		userIP = Unknown
	}
	if userAgent == "" {
		userAgent = Unknown
	}

	// Physical socket peer of the downstream connection. Empty when Envoy did not report it.
	directRemoteIP := logEntry.GetCommonProperties().GetDownstreamDirectRemoteAddress().GetSocketAddress().GetAddress()
	// Address of the listener that accepted the connection. Only used to diagnose a missing directRemoteIP
	downstreamListener := logEntry.GetCommonProperties().GetDownstreamLocalAddress().GetSocketAddress().GetAddress()

	event.MetaInfo = &metaInfo
	event.API = &extendedAPI
	event.Operation = &operation
	event.Target = &target
	event.Application = application
	event.UserAgentHeader = userAgent
	event.UserName = userName
	event.UserIP = userIP
	event.ProxyResponseCode = int(logEntry.GetResponse().GetResponseCode().GetValue())
	event.RequestTimestamp = logEntry.GetCommonProperties().GetStartTime().AsTime()
	event.Properties = make(map[string]interface{}, 0)

	// Set user ID from metadata if available (for analytics/Moesif integration)
	if userID, exists := keyValuePairsFromMetadata[UserIDMetadataKey]; exists && userID != "" {
		event.Properties[UserIDMetadataKey] = userID
		slog.Debug("Analytics: User ID set from metadata", "userID", userID)
	}

	// Flag the internal loopback provider hop of an LLM proxy call — the duplicate of the
	// proxy's own event — so a single client call is counted once.
	if c.isInternalLoopbackHop(extendedAPI.APIType, keyValuePairsFromMetadata[InternalLoopbackMetadataKey],
		directRemoteIP, downstreamListener, metaInfo.CorrelationID) {
		event.Properties[PropInternalLoopbackProvider] = true
	}

	// Auth-context metadata (type, issuer, credential/token IDs, audience, scopes, custom
	// claims), stamped generically by the collector system policy for any authenticated
	// request regardless of auth type; plus PropKeyMetadata, the JSON-encoded raw
	// SharedContext.Metadata bag (see dto.PropKeyMetadata doc comment). Key names match
	// the raw metadata 1:1 (see dto.PropKeyAuth* doc comment), so no case translation is
	// needed here.
	for _, key := range []string{
		dto.PropKeyAuthType, dto.PropKeyAuthIssuer, dto.PropKeyAuthCredentialID,
		dto.PropKeyAuthTokenID, dto.PropKeyAuthAudience, dto.PropKeyAuthScopes, dto.PropKeyAuthProperties,
		dto.PropKeyAuthAuthorized, dto.PropKeyMetadata, dto.PropKeyOperationPath,
	} {
		if v, exists := keyValuePairsFromMetadata[key]; exists && v != "" {
			event.Properties[key] = v
		}
	}

	// Prepare Subscription
	subscription := &dto.Subscription{}
	subscription.BillingCustomerID = keyValuePairsFromMetadata[BillingCustomerIDKey]
	subscription.BillingSubscriptionID = keyValuePairsFromMetadata[BillingSubscriptionIDKey]
	subscription.Status = keyValuePairsFromMetadata[SubscriptionStatusKey]
	subscription.PlanName = keyValuePairsFromMetadata[SubscriptionPlanNameKey]
	event.Subscription = subscription

	// Forward guardrail metadata when available in analytics_data.
	if guardrailHitRaw, exists := typedValuePairsFromMetadata[constants.GuardrailHitMetadataKey]; exists {
		switch guardrailHit := guardrailHitRaw.(type) {
		case bool:
			event.Properties[constants.GuardrailHitMetadataKey] = guardrailHit
		case string:
			if parsed, err := strconv.ParseBool(guardrailHit); err == nil {
				event.Properties[constants.GuardrailHitMetadataKey] = parsed
			}
		}
	}
	if guardrailName, exists := keyValuePairsFromMetadata[constants.GuardrailNameMetadataKey]; exists && guardrailName != "" {
		event.Properties[constants.GuardrailNameMetadataKey] = guardrailName
	}

	// Only a POST invokes a model. Reading a stored result back (GET /responses/{id}) returns
	// the original usage, which any policy may have reported, and which would otherwise be
	// counted and priced as a second call. The provider and model stay on the event.
	if method := request.GetRequestMethod(); method != corev3.RequestMethod_METHOD_UNSPECIFIED && method != corev3.RequestMethod_POST {
		for _, key := range []string{PromptTokenCountMetadataKey, CompletionTokenCountMetadataKey, TotalTokenCountMetadataKey, constants.LLMCostMetadataKey} {
			delete(keyValuePairsFromMetadata, key)
		}
	}

	var parsedLLMCost interface{}

	// Set LLM cost from metadata when available.
	if rawCost, exists := keyValuePairsFromMetadata[constants.LLMCostMetadataKey]; exists && rawCost != "" {

		slog.Debug("Proceeding to process LLM cost metadata")
		if llmCost, err := strconv.ParseFloat(rawCost, 64); err == nil {
			parsedLLMCost = llmCost
		} else {
			parsedLLMCost = rawCost
		}
	}

	// Process AI related metadata only if all the required metadata are present
	if keyValuePairsFromMetadata[AIProviderNameMetadataKey] != "" ||
		keyValuePairsFromMetadata[AIProviderAPIVersionMetadataKey] != "" ||
		keyValuePairsFromMetadata[ModelIDMetadataKey] != "" {
		slog.Debug("Proceeding to process AI related metadata")
		aiMetadata := dto.AIMetadata{}
		aiMetadata.VendorName = keyValuePairsFromMetadata[AIProviderNameMetadataKey]
		aiMetadata.VendorVersion = keyValuePairsFromMetadata[APIVersionKey]
		aiMetadata.Model = keyValuePairsFromMetadata[ModelIDMetadataKey]
		if parsedLLMCost != nil {
			aiMetadata.LLMCost = parsedLLMCost
		}
		event.Properties["aiMetadata"] = aiMetadata
		if requestModel := keyValuePairsFromMetadata[RequestModelIDMetadataKey]; requestModel != "" {
			event.Properties[constants.RequestModelPropertyKey] = requestModel
		}

		aiUsage := dto.AIUsage{
			PromptTokens:     parseTokenCount(keyValuePairsFromMetadata, PromptTokenCountMetadataKey),
			CompletionTokens: parseTokenCount(keyValuePairsFromMetadata, CompletionTokenCountMetadataKey),
			TotalTokens:      parseTokenCount(keyValuePairsFromMetadata, TotalTokenCountMetadataKey),
		}
		event.Properties[dto.PropKeyAIUsage] = aiUsage

		// aiTokenUsage is published as metadata in its existing shape, where an
		// unreported count has always been 0.
		hour := time.Now().Hour()
		event.Properties["aiTokenUsage"] = dto.AITokenUsage{
			PromptToken:     intOrZero(aiUsage.PromptTokens),
			CompletionToken: intOrZero(aiUsage.CompletionTokens),
			TotalToken:      intOrZero(aiUsage.TotalTokens),
			Hour:            &hour,
		}

		if aiMetadata.VendorName != "" {
			event.Properties["isEgress"] = true
			event.Properties["subtype"] = "AIAPI"
		}
	}

	if userName == "" {
		userName = Unknown
	}
	event.Properties["userName"] = userName
	event.Properties["commonName"] = "N/A"
	event.Properties["apiContext"] = extendedAPI.APIContext
	// Resolve responseContentType for all API kinds. The analytics system policy captures
	// it from the response headers into analytics metadata (response_content_type) because
	// the Envoy access log does not carry response headers. Prefer that value; fall back to
	// the access-log header if present, then to Unknown.
	responseContentType := Unknown
	if ct, ok := keyValuePairsFromMetadata["response_content_type"]; ok && ct != "" {
		responseContentType = ct
	} else if logEntry.Response != nil {
		if contentTypeHeader := logEntry.Response.GetResponseHeaders()["content-type"]; contentTypeHeader != "" {
			responseContentType = contentTypeHeader
		}
	}
	event.Properties["responseContentType"] = responseContentType
	if logEntry.Response != nil {
		event.Properties["responseSize"] = logEntry.Response.ResponseBodyBytes
	}

	// requestSize is common to all API kinds; mirror responseSize using the Envoy access-log byte count.
	if request != nil {
		event.Properties["requestSize"] = request.GetRequestBodyBytes()

		// Store the concrete request path (without query parameters), separate from the route template.
		if requestPath != "" {
			event.Properties[constants.RequestPathPropertyKey] = requestPath
		}
	}

	// Adding request and response headers for the analytics event. The
	// correlation-store hit is the steady-state path (see lookupCorrelationPayload
	// above): headers arrive already typed (map[string]string, or
	// map[string][]string when a header filter kept repeated values), so no
	// JSON-decode is needed here at all. Each direction falls back independently
	// to the ALS-decoded metadata (kept for requests the store never had -- e.g.
	// no ext_proc stream at all -- or a genuine store miss), which is always a
	// JSON string; downstream consumers (log.go, global_properties.go, moesif.go)
	// accept both shapes.
	// A stored empty map is a deliberate "no headers" (filtered out in a later phase)
	// and must not fall back to metadata.
	if storeHit && storedPayload.RequestHeaders != nil {
		if hdrs.Count(storedPayload.RequestHeaders) > 0 {
			event.Properties[dto.PropKeyRequestHeaders] = storedPayload.RequestHeaders
		}
	} else if requestHeaders, exists := keyValuePairsFromMetadata[RequestHeadersKey]; exists {
		event.Properties[dto.PropKeyRequestHeaders] = requestHeaders
	}
	if storeHit && storedPayload.ResponseHeaders != nil {
		if hdrs.Count(storedPayload.ResponseHeaders) > 0 {
			event.Properties[dto.PropKeyResponseHeaders] = storedPayload.ResponseHeaders
		}
	} else if responseHeaders, exists := keyValuePairsFromMetadata[ResponseHeadersKey]; exists {
		event.Properties[dto.PropKeyResponseHeaders] = responseHeaders
	}

	// Optionally attach request and response payloads when enabled via the collector.
	// Bodies within the correlation store's limits arrive through it; larger ones,
	// and ones it refused, are still in the access-log metadata.
	if c.cfg.Collector.RequestBody {
		if storeHit && storedPayload.RequestBody != "" {
			event.Properties[dto.PropKeyRequestPayload] = storedPayload.RequestBody
		} else if requestPayload, ok := keyValuePairsFromMetadata[RequestPayloadKey]; ok && requestPayload != "" {
			event.Properties[dto.PropKeyRequestPayload] = requestPayload
			slog.Debug("Analytics request payload captured", "size_bytes", len(requestPayload))
		}
	}
	if c.cfg.Collector.ResponseBody {
		if storeHit && storedPayload.ResponseBody != "" {
			event.Properties[dto.PropKeyResponsePayload] = storedPayload.ResponseBody
		} else if responsePayload, ok := keyValuePairsFromMetadata[ResponsePayloadKey]; ok && responsePayload != "" {
			event.Properties[dto.PropKeyResponsePayload] = responsePayload
			slog.Debug("Analytics response payload captured", "size_bytes", len(responsePayload))
		}
	}

	if keyValuePairsFromMetadata[APITypeKey] != "" && keyValuePairsFromMetadata[APITypeKey] == "Mcp" {
		mcpAnalytics := make(map[string]interface{})
		if mcpSessionID, ok := keyValuePairsFromMetadata["mcp_session_id"]; ok && mcpSessionID != "" {
			mcpAnalytics["sessionId"] = mcpSessionID
		}
		if mcpRequestProps, ok := keyValuePairsFromMetadata["mcp_request_properties"]; ok && mcpRequestProps != "" {
			// Parse the JSON string into a map
			var propsMap map[string]interface{}
			if err := json.Unmarshal([]byte(mcpRequestProps), &propsMap); err == nil {
				maps.Copy(mcpAnalytics, propsMap)
			} else {
				slog.Debug("Failed to unmarshal MCP request properties", "error", err)
				// Fallback to raw string if parsing fails
				mcpAnalytics["mcp_request_properties"] = mcpRequestProps
			}
		}
		if mcpResponseProps, ok := keyValuePairsFromMetadata["mcp_response_properties"]; ok && mcpResponseProps != "" {
			// Parse the JSON string into a map
			var responsePropsMap map[string]interface{}
			if err := json.Unmarshal([]byte(mcpResponseProps), &responsePropsMap); err == nil {
				maps.Copy(mcpAnalytics, responsePropsMap)
			} else {
				slog.Debug("Failed to unmarshal MCP response properties", "error", err)
				// Fallback to raw string if parsing fails
				mcpAnalytics["mcp_response_properties"] = mcpResponseProps
			}
		}
		// Additionally, if there's an error code in the response properties from policies, add it to the response props
		if mcpErrorCode, ok := keyValuePairsFromMetadata["mcpErrorCode"]; ok && mcpErrorCode != "" {
			if _, exists := mcpAnalytics["errorCode"]; !exists {
				if code, err := strconv.Atoi(mcpErrorCode); err == nil {
					mcpAnalytics["errorCode"] = code
				} else {
					slog.Debug("Invalid MCP error code format; storing raw value", "mcpErrorCode", mcpErrorCode, "error", err)
					mcpAnalytics["errorCode"] = mcpErrorCode
				}
			} else {
				slog.Debug("MCP error code already exists in mcpAnalytics, skipping adding it again", "mcpErrorCode", mcpErrorCode)
			}
		}
		event.Properties["mcpAnalytics"] = mcpAnalytics
	}

	if keyValuePairsFromMetadata[APITypeKey] == string(policy.APIKindAgent) {
		event.Properties[A2AAnalyticsProperty] = buildA2AAnalytics(
			keyValuePairsFromMetadata, logEntry, operation.APIMethod, event.ProxyResponseCode)
	}

	// The model gateway facts are reported for every request that carries them,
	// whatever its kind says: the model endpoint is an LlmProxy, and its requests are
	// told apart from other proxies' by the block itself. A request without the block
	// — every other request — is unchanged.
	if raw, ok := keyValuePairsFromMetadata[ModelPropertiesMetadataKey]; ok && raw != "" {
		var modelAnalytics map[string]interface{}
		if err := json.Unmarshal([]byte(raw), &modelAnalytics); err == nil {
			event.Properties[ModelAnalyticsProperty] = modelAnalytics
		} else {
			slog.Debug("Failed to unmarshal model gateway properties", "error", err)
		}
	}

	if keyValuePairsFromMetadata[APITypeKey] == string(policy.APIKindGraphQL) {
		graphqlAnalytics := make(map[string]interface{})
		if graphqlRequestProps, ok := keyValuePairsFromMetadata["graphql_request_properties"]; ok && graphqlRequestProps != "" {
			// Parse the JSON string into a map
			var propsMap map[string]interface{}
			if err := json.Unmarshal([]byte(graphqlRequestProps), &propsMap); err == nil {
				maps.Copy(graphqlAnalytics, propsMap)
			} else {
				slog.Debug("Failed to unmarshal GraphQL request properties", "error", err)
				// Fallback to raw string if parsing fails
				graphqlAnalytics["graphql_request_properties"] = graphqlRequestProps
			}
		}
		if graphqlResponseProps, ok := keyValuePairsFromMetadata["graphql_response_properties"]; ok && graphqlResponseProps != "" {
			// Parse the JSON string into a map
			var responsePropsMap map[string]interface{}
			if err := json.Unmarshal([]byte(graphqlResponseProps), &responsePropsMap); err == nil {
				maps.Copy(graphqlAnalytics, responsePropsMap)
			} else {
				slog.Debug("Failed to unmarshal GraphQL response properties", "error", err)
				// Fallback to raw string if parsing fails
				graphqlAnalytics["graphql_response_properties"] = graphqlResponseProps
			}
		}
		event.Properties["graphqlAnalytics"] = graphqlAnalytics
	}

	// Fault classification, last so it sees the finished event.
	fault := classifyFault(logEntry)
	event.ErrorType = string(fault.ErrorType)
	if fault.SubCategory != "" {
		event.Error = &dto.Error{
			// The client-visible status. The in-development fault flow owns the
			// real WSO2 numeric codes and should supply them here instead.
			ErrorCode:    event.ProxyResponseCode,
			ErrorMessage: fault.SubCategory,
		}
	}

	// The resolved failure, stamped by the collector's OnFault as the last entry of the fault
	// chain. After the classification above, because it ADDS to the error object that built
	// rather than replacing it. A no-op for a successful request, which stamps none of these
	// keys.
	applyFaultDetails(event, keyValuePairsFromMetadata, typedValuePairsFromMetadata)

	return event
}

// parseTokenCount reads one token count from the analytics metadata, or returns nil
// when the provider did not report it or it is not an integer.
func parseTokenCount(metadata map[string]string, key string) *int {
	raw, ok := metadata[key]
	if !ok {
		slog.Debug("Token count not found in response", "metadataKey", key)
		return nil
	}
	count, err := strconv.Atoi(raw)
	if err != nil {
		slog.Error("Error converting token count to integer", "metadataKey", key, "error", err)
		return nil
	}
	return &count
}

func intOrZero(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

// A2AAnalyticsProperty is the event property the A2A dimensions are assembled under,
// for a publisher to read on its way to whatever shape that sink defines.
//
// It is an in-process handle and no longer a key on any published event: Moesif's A2A
// event schema is what the dimensions are serialized into, and its publisher maps them
// field by field. The name matches the type it carries — the earlier `agentAnalytics`
// envelope it replaced existed to give the published JSON a domain-keyed nesting that
// nothing reads any more.
const A2AAnalyticsProperty = "a2aAnalytics"

// buildA2AAnalytics assembles the A2A dimensions for one event.
//
// Every dimension a downstream A2A dashboard needs that is not already a first-class
// field on the event lives here. Latency stays on event.Latencies, which the ALS
// timepoints already give for every kind; consumer identity stays on the auth-context
// properties, which are populated generically for any authenticated request. Only the
// facts specific to A2A — which operation, over which transport, and whether the agent
// actually succeeded — are assembled here.
//
// The result is typed rather than a map. These dimensions are the input to an external
// contract, and a map is a contract only by convention: a renamed key or a value that
// quietly changes type stays invisible until a dashboard goes blank.
//
// Nothing in here is aggregated. Counts, distinct-consumer rollups and success rates
// are computed downstream; this function's whole contract is that the dimensions each
// of those needs are present, bounded where they must be, and derived correctly.
func buildA2AAnalytics(
	metadata map[string]string,
	logEntry *v3.HTTPAccessLogEntry,
	requestMethod string,
	statusCode int,
) *dto.A2AAnalytics {
	a2a := &dto.A2AAnalytics{}

	// The canonical operation, stamped by the kernel from the bound chain key rather
	// than reported by anything that parsed the request — so it names the operation
	// whose policies actually ran.
	operation := metadata[ResolvedOperationKey]
	terminalReason := metadata[TerminalReasonKey]

	a2a.RequestType = a2aRequestType(operation, terminalReason, requestMethod)

	if a2a.RequestType != A2ARequestTypeOperation {
		// A card fetch or a preflight. It gets no operation, no outcome and no
		// transport: it is reported so the traffic is visible, and deliberately not
		// shaped like an invocation so nothing downstream can roll it in with one.
		return a2a
	}

	if operation == "" {
		// An invocation whose operation could not be determined — the request named an
		// operation this protocol version does not define, or was not a well-formed
		// envelope. It is grouped rather than dropped: these are failures a success
		// rate has to count, and grouping keeps the operation dimension bounded when
		// the value that failed to resolve was caller-supplied.
		operation = A2AOperationUnknown
	}
	a2a.Operation = operation

	// Transport, protocol version and the request identifiers, extracted once by the
	// a2a resolver and passed through the analytics system policy. Transport is a
	// separate dimension from operation on purpose: the two A2A bindings of one
	// operation resolve to the same chain and must aggregate to the same operation,
	// while still being distinguishable.
	request := decodeA2ARequestBlock(metadata[A2ARequestPropertiesKey])
	a2a.Transport = request.Transport
	a2a.ProtocolVersion = request.ProtocolVersion
	a2a.A2ARequestAnalytics = request.A2ARequestAnalytics

	a2a.A2AResponseAnalytics = decodeA2AResponseBlock(metadata[A2AResponsePropertiesKey])

	applyA2AResolverAttributes(a2a, metadata)

	a2a.Terminal = a2aTerminal(a2a.TaskState)

	outcome, origin := a2aOutcome(a2a, terminalReason, statusCode,
		logEntry.GetCommonProperties().GetUpstreamRemoteAddress() != nil)
	a2a.Outcome = outcome
	a2a.FailureOrigin = origin

	return a2a
}

// a2aRequestBlock is the wire shape of the analytics system policy's request block:
// the published request fields plus the two protocol facts, which the policy assembles
// alongside the identifiers because they come from the same resolver output. Embedding
// keeps the published type the single definition of the fields it owns.
//
// Decoding into these narrow types rather than straight into dto.A2AAnalytics is what
// stops a policy-supplied block from setting a kernel-owned dimension — requestType,
// operation, outcome and failureOrigin are not fields here, so a block carrying them
// cannot reach them.
type a2aRequestBlock struct {
	dto.A2ARequestAnalytics
	Transport       string `json:"transport,omitempty"`
	ProtocolVersion string `json:"protocolVersion,omitempty"`
}

// decodeA2ARequestBlock and decodeA2AResponseBlock unmarshal the blocks the analytics
// system policy serialized at the Envoy metadata boundary.
//
// A block that will not parse yields an empty one and a debug line, rather than being
// carried onto the event as a raw string the way the earlier flat map did. On a typed
// envelope there is nowhere honest to put it: a consumer reading a named field would
// see it as absent either way, and a stray string where an object belongs is the kind
// of shape change the typing exists to prevent.
func decodeA2ARequestBlock(encoded string) a2aRequestBlock {
	var block a2aRequestBlock
	if encoded == "" {
		return block
	}
	if err := json.Unmarshal([]byte(encoded), &block); err != nil {
		slog.Debug("Failed to unmarshal A2A request analytics properties",
			"key", A2ARequestPropertiesKey, "error", err)
		return a2aRequestBlock{}
	}
	return block
}

func decodeA2AResponseBlock(encoded string) dto.A2AResponseAnalytics {
	var block dto.A2AResponseAnalytics
	if encoded == "" {
		return block
	}
	if err := json.Unmarshal([]byte(encoded), &block); err != nil {
		slog.Debug("Failed to unmarshal A2A response analytics properties",
			"key", A2AResponsePropertiesKey, "error", err)
		return dto.A2AResponseAnalytics{}
	}
	return block
}

// applyA2AResolverAttributes fills in the two bounded protocol facts from the
// resolver's own attributes, for a request the engine refused before any policy ran.
//
// Fallback only, and never an override: on a request that resolved, the analytics
// system policy already put both into the request-properties block, and that block
// is the authority. This adds them for a rejection, where that policy never ran —
// so a version-refused event still says which binding and which configured version
// it was aimed at, instead of only which API.
//
// Both values are fixed at route ingest and drawn from closed sets (a two-valued
// transport enum, a registered protocol version), which is what makes them safe to
// put on an event a dashboard groups by. The version the *caller* stated is not here
// and must not be: it is unbounded and attacker-chosen.
func applyA2AResolverAttributes(a2a *dto.A2AAnalytics, metadata map[string]string) {
	if a2a.Transport == "" {
		a2a.Transport = metadata[A2ATransportAttributeKey]
	}
	if a2a.ProtocolVersion == "" {
		a2a.ProtocolVersion = metadata[A2AProtocolVersionAttributeKey]
	}
}

// a2aTerminal reports whether an observed task state is one the task cannot leave.
//
// Derived here rather than downstream because which A2A states are final is protocol
// knowledge, and a consumer that hard-codes the list goes quietly wrong the release a
// state is added. The four below are A2A 1.0's terminal set; the four in-flight states
// (SUBMITTED, WORKING, INPUT_REQUIRED, AUTH_REQUIRED) are explicitly not terminal, and
// TASK_STATE_UNSPECIFIED says nothing either way.
//
// An unobserved or unspecified state yields nil rather than false, because false is a
// positive claim that the task is still running — the same reason IsError is omitted
// rather than defaulted when no body was read.
func a2aTerminal(taskState string) *bool {
	if taskState == "" || taskState == a2aTaskStateUnspecified {
		return nil
	}
	_, terminal := a2aTerminalTaskStates[taskState]
	return &terminal
}

// a2aTaskStateUnspecified is the protocol's own "no state reported" value. It arrives
// as an ordinary member of the closed set the analytics policy validates against, so it
// is named here rather than treated as absent.
const a2aTaskStateUnspecified = "TASK_STATE_UNSPECIFIED"

// a2aTerminalTaskStates is A2A 1.0's set of final task states — the states from which
// no further update follows.
var a2aTerminalTaskStates = map[string]struct{}{
	"TASK_STATE_COMPLETED": {},
	"TASK_STATE_CANCELED":  {},
	"TASK_STATE_FAILED":    {},
	"TASK_STATE_REJECTED":  {},
}

// a2aRequestType classifies a request on an Agent's routes.
//
// An Agent serves three shapes of traffic on one context: its A2A operations, its
// public Agent Card, and the CORS preflights for both. Only the first is an
// invocation. A resolved operation is the discriminator rather than a path match,
// because the card's gateway-facing path is author-configurable while the a2a resolver
// is attached to operation routes and nothing else.
//
// A request the resolver rejected has no operation either, and it must not be
// misfiled: it was aimed at an operation route and is an attempted invocation that
// failed, not a card fetch. That is what the terminal reason distinguishes — either
// of the two pre-chain reasons, since a request refused for the protocol version it
// stated was every bit as much an attempted invocation as one whose payload named no
// known operation.
func a2aRequestType(operation, terminalReason, requestMethod string) string {
	switch {
	case operation != "" || isA2APreChainRefusal(terminalReason):
		return A2ARequestTypeOperation
	case requestMethod == "OPTIONS":
		return A2ARequestTypePreflight
	default:
		return A2ARequestTypeAgentCard
	}
}

// isA2APreChainRefusal reports whether the engine refused this request before any
// policy chain was bound. Both reasons mean the same thing for classification — an
// attempted invocation that never reached the agent — and they are kept apart only
// so a consumer can tell a protocol-version problem from a payload one.
func isA2APreChainRefusal(terminalReason string) bool {
	return terminalReason == constants.TerminalReasonResolutionFailed ||
		terminalReason == constants.TerminalReasonA2AVersionRejected
}

// a2aOutcome derives whether an Agent invocation succeeded and, if it did not, which
// component is answerable for that.
//
// The HTTP status is not the answer on its own. A JSON-RPC error rides a 200, so a
// status-only reading reports a failed invocation as a success; and a policy denial
// and an agent's own rejection can arrive as the same status, so a status-only reading
// blames the agent for the gateway's refusals. The rules are ordered from the most
// specific fact available to the least:
//
//  1. The engine said what ended the request — a policy short-circuit, or a payload it
//     could not resolve to an operation. Authoritative about *who produced the
//     response*: the engine is the only component that knows, and it knows for certain.
//     Whether that response is a failure is a separate question, and for a
//     short-circuit the status answers it — a policy can answer as well as refuse.
//  2. A 5xx: the agent's if the request reached it, otherwise the gateway's.
//  3. A 4xx: the agent's if the request reached it; otherwise the gateway refused it
//     for something the caller controls, which is a client fault.
//  4. A success status whose body was read: the A2A result decides. An error object
//     inside a 200 is the agent's failure — the case the whole function exists for.
//  5. A success status whose body was *not* read: undetermined, unless the transport
//     itself makes the status authoritative. See a2aSuccessStatusOutcome.
//
// Known gap: a response-phase policy denial is not covered by rule 1 — only
// request-phase short-circuits stamp the terminal reason — so it lands in rule 2 or 3
// and is attributed to the upstream the request did reach.
func a2aOutcome(a2a *dto.A2AAnalytics, terminalReason string, statusCode int, upstreamContacted bool) (string, string) {
	switch terminalReason {
	case constants.TerminalReasonPolicyDenied:
		// A policy refused the request instead of the agent answering it. This is
		// what the attribution exists for: an auth denial and an upstream's own 401
		// are otherwise indistinguishable, and a success-rate dashboard that cannot
		// separate them blames the agent for the gateway's rejections.
		//
		// A policy can also *answer* rather than refuse — a managed Agent Card is
		// served by the gateway's own A2A policy with a 200, or a 304 against the
		// client's If-None-Match, and the request stopping at the gateway is the
		// feature rather than a fault. That case now arrives as
		// TerminalReasonPolicyAnswered and is not handled here at all: it falls
		// through to the ordinary derivation below, which is what keeps every
		// locally served card out of the failure bucket.
		//
		// The status check stays as a guard. The reason is assigned in the kernel
		// (terminalReasonForImmediateResponse) and read here, so if the two ever
		// drift, a success arriving under the denial reason must not be counted as
		// a policy failure on the strength of the label alone.
		if statusCode >= 400 {
			return A2AOutcomeFailure, A2AFailureOriginPolicy
		}
	case constants.TerminalReasonResolutionFailed, constants.TerminalReasonA2AVersionRejected:
		// The payload named no operation this protocol version defines, was not a
		// well-formed envelope at all, or stated a protocol version this Agent does
		// not expose. The caller's, not the agent's — the agent never saw it.
		return A2AOutcomeFailure, A2AFailureOriginClient
	}
	if statusCode >= 500 {
		if upstreamContacted {
			return A2AOutcomeFailure, A2AFailureOriginUpstream
		}
		return A2AOutcomeFailure, A2AFailureOriginGateway
	}
	if statusCode >= 400 {
		if upstreamContacted {
			return A2AOutcomeFailure, A2AFailureOriginUpstream
		}
		return A2AOutcomeFailure, A2AFailureOriginClient
	}
	if a2a.IsError != nil {
		if *a2a.IsError {
			return A2AOutcomeFailure, A2AFailureOriginUpstream
		}
		return A2AOutcomeSuccess, ""
	}
	return a2aSuccessStatusOutcome(a2a), ""
}

// a2aSuccessStatusOutcome decides what a 2xx means when the response body yielded no
// A2A result — it was empty, unreadable, or the response policy never saw it.
//
// The answer depends on the transport, because the two A2A bindings put the outcome in
// different places:
//
//   - JSON-RPC multiplexes everything onto one endpoint and answers 200 whether the
//     call succeeded or failed. The status carries no outcome information whatsoever,
//     so with no readable body there is nothing to conclude. Calling it a success would
//     manufacture the exact false-success this derivation exists to prevent.
//   - HTTP+JSON is REST-shaped: an error is a real error status, not a 200. A 2xx is
//     therefore itself the agent's statement of success, and a bodiless one (a 204 from
//     DeleteTaskPushNotificationConfig, say) is a determined success rather than a
//     missing observation.
//
// An unrecognised or absent transport is treated as undetermined rather than assumed
// REST-shaped: this is the fail-honest direction, and it is not reachable in practice —
// every operation route's resolver stamps the transport at ingest.
func a2aSuccessStatusOutcome(a2a *dto.A2AAnalytics) string {
	if a2a.Transport == a2aTransportHTTPJSON {
		return A2AOutcomeSuccess
	}
	return A2AOutcomeUnknown
}

func (c *Analytics) getAnonymousApp() *dto.Application {
	application := &dto.Application{}
	application.ApplicationID = anonymousValue
	application.ApplicationName = anonymousValue
	application.KeyType = anonymousValue
	application.ApplicationOwner = anonymousValue
	return application
}
