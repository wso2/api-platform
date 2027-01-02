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

package publishers

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/moesif/moesifapi-go"
	"github.com/moesif/moesifapi-go/models"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	hdrs "github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/headers"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
)

const (
	anonymous         = "anonymous"
	userIDPropertyKey = "x-wso2-user-id"

	// a2aAnalyticsProperty is the event property the collector assembles the A2A
	// dimensions under. An in-process handle only — what leaves this publisher is
	// Moesif's own `a2a` event block, so this name appears nowhere on the wire.
	// Spelled here rather than imported from the collector package because publishers
	// deliberately do not depend on it.
	a2aAnalyticsProperty = "a2aAnalytics"

	// modelAnalyticsProperty is the event property the collector reports the model
	// gateway facts under, published as metadata under the same name. Spelled here for
	// the same reason as a2aAnalyticsProperty.
	modelAnalyticsProperty = "modelAnalytics"
)

var (
	// emptyMoesifHeaders is shared across events that have no configured headers so
	// Publish avoids allocating two empty maps per request while preserving the
	// map[string]interface{} type contract expected by consumers and tests.
	// Callers must treat this map as read-only.
	emptyMoesifHeaders = map[string]interface{}{}
	anonymousUserID    = anonymous
)

// moesifEventAlloc packs EventModel and its scalar pointer targets into a single
// heap allocation and copies strings/timestamps off dto.Event so queued events
// do not pin the caller's dto.Event graph in memory.
type moesifEventAlloc struct {
	model      models.EventModel
	reqTime    time.Time
	respTime   time.Time
	apiVersion string
	ipAddress  string
	userID     string
	companyID  string
}

// Moesif represents a Moesif publisher.
type Moesif struct {
	cfg     *config.MoesifPublisherConfig
	api     moesifapi.API
	events  []*models.EventModel
	mu      sync.Mutex
	closed  bool
	flushMu sync.Mutex
	done    chan struct{}
	closeOnce sync.Once
	// closeErr is the result of the one-and-only shutdown flush, so every caller
	// of Close sees the same outcome rather than the second one getting a
	// misleading nil.
	closeErr error
}

func (m *Moesif) batchCap() int {
	if m.cfg != nil && m.cfg.BatchSize > 0 {
		return m.cfg.BatchSize
	}
	return 0
}

func (m *Moesif) flushPending(batch []*models.EventModel) {
	if len(batch) == 0 || m.api == nil {
		return
	}
	if slog.Default().Enabled(context.Background(), slog.LevelDebug) {
		slog.Debug("Publishing events to Moesif", "count", len(batch))
	}
	if err := m.api.QueueEvents(batch); err != nil {
		slog.Error("Error publishing events to Moesif", "error", err)
	}
}

// MoesifConfig holds the configs specific for the Moesif publisher.
// Deprecated: Use config.MoesifPublisherConfig directly instead.
type MoesifConfig struct {
	ApplicationID      string `mapstructure:"application_id"`
	BaseURL            string `mapstructure:"moesif_base_url"`
	PublishInterval    int    `mapstructure:"publish_interval"`
	EventQueueSize     int    `mapstructure:"event_queue_size"`
	BatchSize          int    `mapstructure:"batch_size"`
	TimerWakeupSeconds int    `mapstructure:"timer_wakeup_seconds"`
}

// NewMoesif creates a new Moesif publisher.
func NewMoesif(moesifCfg *config.MoesifPublisherConfig) *Moesif {
	if moesifCfg == nil {
		slog.Error("Moesif config is nil")
		return nil
	}

	// Read moesifApplicationId from environment variable first, fallback to config
	moesifApplicationId := os.Getenv("MOESIF_KEY")
	if moesifApplicationId == "" {
		moesifApplicationId = moesifCfg.ApplicationID
	}

	// Moesif Client Configs
	eventQueueSize, batchSize, timerWakeupSeconds :=
		moesifCfg.EventQueueSize,
		moesifCfg.BatchSize,
		moesifCfg.TimerWakeupSeconds

	var apiEndpoint *string
	if moesifCfg.BaseURL != "" {
		apiEndpoint = &moesifCfg.BaseURL
	}
	apiClient := moesifapi.NewAPI(moesifApplicationId, apiEndpoint, eventQueueSize, batchSize, timerWakeupSeconds)
	initialCap := 0
	if batchSize > 0 {
		initialCap = batchSize
	}
	moesif := &Moesif{
		cfg:    moesifCfg,
		events: make([]*models.EventModel, 0, initialCap),
		api:    apiClient,
		mu:     sync.Mutex{},
		done:   make(chan struct{}),
	}
	go func() {
		ticker := time.NewTicker(time.Duration(moesifCfg.PublishInterval) * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-moesif.done:
				return
			case <-ticker.C:
				var batch []*models.EventModel
				moesif.mu.Lock()
				if len(moesif.events) > 0 && !moesif.closed {
					batch = moesif.events
					moesif.events = make([]*models.EventModel, 0, moesif.batchCap())
				}
				moesif.mu.Unlock()
				if len(batch) > 0 {
					moesif.flushMu.Lock()
					moesif.flushPending(batch)
					moesif.flushMu.Unlock()
				}
			}
		}
	}()
	return moesif
}

// Close stops the background publishing goroutine and flushes whatever it had
// not yet published, satisfying Closer so Analytics.Close reaches it during
// graceful shutdown. Safe to call multiple times.
//
// Stopping the ticker alone is not enough: events accumulate in m.events between
// ticks, so a shutdown landing mid-interval would abandon up to one full
// interval's worth. They are handed to the client and then flushed, because
// QueueEvents only moves them into the client's own queue — which has its own
// timer and would otherwise be discarded when the process exits.
//
// The flush is bounded by ctx. moesifapi-go v1.1.5 exposes no context or
// configurable timeout on QueueEvents/Flush — Flush is synchronous and subject
// only to the SDK's own HTTP defaults — so it is run on its own goroutine and
// abandoned if ctx expires first. That goroutine may briefly outlive Close; the
// process is exiting, and the alternative is letting an unreachable Moesif
// endpoint hold shutdown open past the operator's budget until the kubelet
// SIGKILLs the pod, which would lose the traffic-log sinks' flush too.
func (m *Moesif) Close(ctx context.Context) error {
	m.closeOnce.Do(func() {
		if m.done != nil {
			close(m.done)
		}

		// Serialised with the ticker and eager batch flushes: mu marks closed
		// and drains m.events, then flushMu ensures any in-flight QueueEvents
		// finishes before the final pending batch is queued and Flush runs.
		m.mu.Lock()
		m.closed = true
		pending := m.events
		m.events = nil
		m.mu.Unlock()

		if m.api == nil {
			return
		}

		// Buffered so the goroutine can always finish and exit even after ctx
		// expired and nobody is left reading.
		flushed := make(chan error, 1)
		go func() {
			var err error
			m.flushMu.Lock()
			if len(pending) > 0 {
				slog.Info("Flushing buffered Moesif events on shutdown", "count", len(pending))
				if qErr := m.api.QueueEvents(pending); qErr != nil {
					err = fmt.Errorf("queueing %d buffered event(s) on shutdown: %w", len(pending), qErr)
				}
			}
			m.flushMu.Unlock()
			m.api.Flush()
			flushed <- err
		}()

		select {
		case err := <-flushed:
			m.closeErr = err
		case <-ctx.Done():
			m.closeErr = fmt.Errorf("moesif shutdown flush did not complete within the "+
				"shutdown budget; %d buffered event(s) may be lost: %w", len(pending), ctx.Err())
		}
		if m.closeErr != nil {
			slog.Error("Moesif shutdown flush did not complete cleanly", "error", m.closeErr)
		}
	})
	return m.closeErr
}

// Publish publishes an event to Moesif.
func (m *Moesif) Publish(event *dto.Event) {
	debugEnabled := slog.Default().Enabled(context.Background(), slog.LevelDebug)
	if debugEnabled {
		slog.Debug("Preparing event to be published to Moesif")
	}
	uri := event.API.APIContext + event.Operation.APIResourceTemplate
	if event.Operation.APIResourceTemplate != "" {
		uri = event.Operation.APIResourceTemplate
	}

	// Headers are only published when the analytics-header-filter policy is configured
	// and has emitted the (already allow/deny filtered) header set into event metadata.
	// When it is not configured, no headers are sent at all.
	//
	// event.Properties[dto.PropKeyRequestHeaders/PropKeyResponseHeaders] arrives in
	// any of the shapes hdrs.Flatten handles: a map from the correlation store, or a
	// JSON string from the access-log entry's own metadata. A repeated header keeps
	// every value, joined with ", ". Moesif's own model wants
	// map[string]interface{}, so the flattened map is copied in.
	headers := emptyMoesifHeaders
	if raw, ok := event.Properties[dto.PropKeyRequestHeaders]; ok && raw != nil {
		if h := hdrs.Flatten(raw); len(h) > 0 {
			if debugEnabled {
				slog.Debug("Request headers (PUBLISHER): ", "requestHeaders", h)
			}
			headers = make(map[string]interface{}, len(h))
			for k, v := range h {
				headers[k] = v
			}
		}
	}

	rspHeaders := emptyMoesifHeaders
	if raw, ok := event.Properties[dto.PropKeyResponseHeaders]; ok && raw != nil {
		if h := hdrs.Flatten(raw); len(h) > 0 {
			if debugEnabled {
				slog.Debug("Response headers (PUBLISHER): ", "responseHeaders", h)
			}
			rspHeaders = make(map[string]interface{}, len(h))
			for k, v := range h {
				rspHeaders[k] = v
			}
		}
	}

	alloc := new(moesifEventAlloc)
	alloc.reqTime = event.RequestTimestamp
	alloc.respTime = event.RequestTimestamp
	if event.Latencies != nil {
		alloc.respTime = event.RequestTimestamp.Add(time.Duration(event.Latencies.ResponseLatency) * time.Millisecond)
	}
	alloc.apiVersion = event.API.APIVersion
	alloc.ipAddress = event.UserIP

	req := models.EventRequestModel{
		Time:       &alloc.reqTime,
		Uri:        uri,
		Verb:       event.Operation.APIMethod,
		ApiVersion: &alloc.apiVersion,
		IpAddress:  &alloc.ipAddress,
		Headers:    headers,
		Body:       nil,
	}

	rsp := models.EventResponseModel{
		Time:    &alloc.respTime,
		Status:  event.ProxyResponseCode,
		Headers: rspHeaders,
	}

	// Medatadata Map for the event
	metadataMap := make(map[string]interface{}, 24)
	// API Metadata
	metadataMap["correlationId"] = event.MetaInfo.CorrelationID
	metadataMap["apiContext"] = event.API.APIContext
	metadataMap["apiName"] = event.API.APIName
	metadataMap["apiVersion"] = event.API.APIVersion
	metadataMap["apiType"] = event.API.APIType
	// subType currently mirrors apiType (populated from the same source on the event).
	metadataMap["subType"] = event.API.SubType
	metadataMap["apiId"] = event.API.APIID
	metadataMap["projectId"] = event.API.ProjectID

	// apiResourceTemplate mirrors legacy WSO2 APIM's Moesif publisher (see
	// SynapseAnalyticsDataProvider#getOperation), which existing Moesif charts
	// (e.g. "Top Queries/Mutations") group on via metadata.apiResourceTemplate.raw.
	// Legacy emitted this for every API kind, so it's intentionally written here
	// for every kind too — REST/LLM/MCP/Agent/WebSub included — not just GraphQL;
	// it duplicates the top-level Uri already sent for every event, so this adds
	// no new exposure, only a redundant (but chart-compatible) metadata field.
	// For a GraphQL API specifically, Operation.APIResourceTemplate is always the
	// single fixed POST route (no per-operation identity, unlike legacy's
	// schema-resolved resource name), so it's replaced with the client-supplied
	// operationName, falling back to operationType, to keep that grouping
	// meaningful — this substitution is the only GraphQL-specific part.
	apiResourceTemplate := event.Operation.APIResourceTemplate
	if event.API.APIType == "GraphQLApi" {
		if graphqlAnalytics, ok := event.Properties["graphqlAnalytics"].(map[string]interface{}); ok {
			if name, ok := graphqlAnalytics["operationName"].(string); ok && name != "" {
				apiResourceTemplate = name
			} else if opType, ok := graphqlAnalytics["operationType"].(string); ok && opType != "" {
				apiResourceTemplate = opType
			}
		}
	}
	if apiResourceTemplate != "" {
		metadataMap["apiResourceTemplate"] = apiResourceTemplate
	}

	// AI Metadata.
	// Only include aiMetadata and aiTokenUsage for LlmProvider and LlmProxy events.
	var aiContext *models.AiContextModel
	if event.API.APIType == "LlmProvider" || event.API.APIType == "LlmProxy" {
		// Published in addition to, not instead of, the aiMetadata and aiTokenUsage
		// metadata keys below, which existing dashboards and queries read.
		aiContext = aiContextBlock(event, apiResourceTemplate)

		// Safely extract aiMetadata with nil check
		if aiMetadataVal, exists := event.Properties["aiMetadata"]; exists && aiMetadataVal != nil {
			if aiMetadata, ok := aiMetadataVal.(dto.AIMetadata); ok {
				slog.Debug("aiMetadata from publisher", "aiMetadata", aiMetadata)
				//[Required Format] key:aiMetadata -> dto.AIMetadata object
				metadataMap["aiMetadata"] = aiMetadata
			} else {
				slog.Warn("AI Metadata property cannot be converted to the required format")
			}
		} else {
			slog.Warn("AI Metadata property cannot be found in the event properties")
		}

		// Safely extract aiTokenUsage with nil check
		if aiTokenUsageVal, exists := event.Properties["aiTokenUsage"]; exists && aiTokenUsageVal != nil {
			if aiTokenUsage, ok := aiTokenUsageVal.(dto.AITokenUsage); ok {
				slog.Debug("tokenUsage from publisher", "tokenUsage", aiTokenUsage)
				//[Required Format] key:aiTokenUsage ->  dto.AITokenUsage object
				metadataMap["aiTokenUsage"] = aiTokenUsage
			} else {
				slog.Warn("Token usage property cannot be converted to the required format")
			}
		} else {
			slog.Warn("AI Token Usage data cannot be found in the event properties")
		}

		// The model gateway facts: which Model a request named and which of its targets
		// served it. Only the model endpoint's requests carry them, so every other LLM
		// event is published unchanged.
		if modelAnalytics, ok := event.Properties[modelAnalyticsProperty]; ok && modelAnalytics != nil {
			metadataMap[modelAnalyticsProperty] = modelAnalytics
		}
	}

	// MCP Analytics
	if event.API.APIType == "Mcp" {
		if mcpAnalytics, ok := event.Properties["mcpAnalytics"]; ok && mcpAnalytics != nil {
			metadataMap["mcpAnalytics"] = mcpAnalytics
		}
	}

	// A2A analytics. Gated on the API kind for the same reason the MCP block above
	// is: an Agent's dimensions are meaningless on any other kind, and building the
	// block unconditionally would put an empty object on every event.
	//
	// Published as the event's first-class `a2a` block (moesifapi-go v1.2.0), not as
	// a metadata key. Moesif now has an A2A schema of its own, and a dimension in the
	// schema is queryable, validated and chartable where the same dimension in
	// metadata is none of the three.
	//
	// It is a move rather than an addition: neither the `agentAnalytics` envelope nor
	// the flat `a2aAnalytics` key before it is published alongside. A consumer finding
	// the same event in two shapes would pick one, and whichever it picked would go
	// stale silently when the other stopped being written.
	var a2aBlock *models.A2aModel
	if event.API.APIType == "Agent" {
		if a2aAnalytics, ok := event.Properties[a2aAnalyticsProperty]; ok && a2aAnalytics != nil {
			if typed, ok := a2aAnalytics.(*dto.A2AAnalytics); ok {
				a2aBlock = a2aEventBlock(typed)
				setA2AAgentIdentity(a2aBlock, event.API)
			} else {
				slog.Warn("A2A analytics property cannot be converted to the required format")
			}
		}
	}

	// GraphQL Analytics
	if event.API.APIType == "GraphQLApi" {
		if graphqlAnalytics, ok := event.Properties["graphqlAnalytics"]; ok && graphqlAnalytics != nil {
			metadataMap["graphqlAnalytics"] = graphqlAnalytics
		}
	}

	// Attach request/response payloads to metadata when present in event properties.
	if requestPayload, ok := event.Properties["request_payload"]; ok && requestPayload != nil {
		metadataMap["request_payload"] = requestPayload
	}
	if responsePayload, ok := event.Properties["response_payload"]; ok && responsePayload != nil {
		metadataMap["response_payload"] = responsePayload
	}

	// responseContentType
	if responseContentType, ok := event.Properties["responseContentType"]; ok && responseContentType != nil {
		metadataMap["responseContentType"] = responseContentType
	}

	// responseSize
	if responseSize, ok := event.Properties["responseSize"]; ok && responseSize != nil {
		metadataMap["responseSize"] = responseSize
	}

	// requestSize
	if requestSize, ok := event.Properties["requestSize"]; ok && requestSize != nil {
		metadataMap["requestSize"] = requestSize
	}

	// Failure classification, absent on a successful request.
	//
	// Nested under one key rather than flattened into a dozen metadata entries: the object
	// is the shape prepareAnalyticEvent already built, and following the aiMetadata /
	// mcpAnalytics precedent keeps Moesif's metadata browsable instead of a wall of
	// error_* siblings. errorType stays a separate key because it is the flat
	// category and a Moesif user filtering on "which bucket" wants it at one level.
	//
	// Safe to send: the collector never stamps the fault's Description or a guardrail's
	// Assessments, so nothing here carries content a guardrail blocked.
	if event.Error != nil {
		metadataMap["error"] = event.Error
	}
	if event.ErrorType != "" {
		metadataMap["errorType"] = event.ErrorType
	}

	// Advanced latency info
	if event.Latencies != nil {
		metadataMap["backendLatency"] = event.Latencies.BackendLatency
		metadataMap["requestMediationLatency"] = event.Latencies.RequestMediationLatency
		metadataMap["responseLatency"] = event.Latencies.ResponseLatency
		metadataMap["responseMediationLatency"] = event.Latencies.ResponseMediationLatency
		// Total request duration. The other four are all partial spans, so a
		// latency-distribution percentile computed from them measures a phase rather
		// than what the caller waited.
		metadataMap["duration"] = event.Latencies.Duration
	}

	// Fault classification, derived in analytics.classifyFault from the Envoy
	// response flags. Three keys only, matching what API Manager's Moesif
	// integration already reads: errorType carries the fault category (AUTH /
	// TARGET_CONNECTIVITY / THROTTLED / OTHER), errorMessage the sub-category.
	// All three are omitted when the request was not a gateway fault.
	if event.Error != nil {
		if event.Error.ErrorCode != 0 {
			metadataMap["errorCode"] = event.Error.ErrorCode
		}
		if event.Error.ErrorMessage != "" {
			metadataMap["errorMessage"] = string(event.Error.ErrorMessage)
		}
	}

	// commonName
	if commonName, ok := event.Properties["commonName"]; ok && commonName != nil {
		metadataMap["commonName"] = commonName
	}

	// guardrail metadata
	if llmCost, ok := event.Properties[constants.LLMCostPropertyKey]; ok && llmCost != nil {
		metadataMap[constants.LLMCostPropertyKey] = llmCost
	}
	if isGuardrailHit, ok := event.Properties[constants.GuardrailHitMetadataKey]; ok && isGuardrailHit != nil {
		metadataMap[constants.GuardrailHitMetadataKey] = isGuardrailHit
	}
	if guardrailName, ok := event.Properties[constants.GuardrailNameMetadataKey]; ok && guardrailName != nil {
		metadataMap[constants.GuardrailNameMetadataKey] = guardrailName
	}

	// application metadata
	if event.Application != nil {
		if event.Application.ApplicationID != "" {
			metadataMap["applicationId"] = event.Application.ApplicationID
		}
		if event.Application.ApplicationName != "" {
			metadataMap["applicationName"] = event.Application.ApplicationName
		}
	}

	// subscription metadata
	if event.Subscription != nil {
		if event.Subscription.BillingCustomerID != "" {
			metadataMap["billingCustomerId"] = event.Subscription.BillingCustomerID
		}
		if event.Subscription.BillingSubscriptionID != "" {
			metadataMap["billingSubscriptionId"] = event.Subscription.BillingSubscriptionID
		}
		if event.Subscription.Status != "" {
			metadataMap["subscriptionStatus"] = event.Subscription.Status
		}
		if event.Subscription.PlanName != "" {
			metadataMap["subscriptionPlanName"] = event.Subscription.PlanName
		}
	}

	// isEgress
	if isEgress, ok := event.Properties["isEgress"]; ok && isEgress != nil {
		metadataMap["isEgress"] = isEgress
	}

	// Determine user ID - use from event properties if available, otherwise anonymous
	userIDPtr := &anonymousUserID
	if userIDVal, ok := event.Properties[userIDPropertyKey]; ok {
		if uid, ok := userIDVal.(string); ok && uid != "" {
			alloc.userID = uid
			userIDPtr = &alloc.userID
			if debugEnabled {
				slog.Debug("Moesif: Using authenticated user ID", "userID", uid)
			}
		}
	}

	alloc.model = models.EventModel{
		Request:   req,
		Response:  rsp,
		UserId:    userIDPtr,
		Metadata:  metadataMap,
		AiContext: aiContext,
		A2a:       a2aBlock,
	}

	// Set company ID to the billing customer of a paid subscription, and remove the
	// anonymous user so that Moesif does not link it to that company
	if event.Subscription != nil && event.Subscription.BillingCustomerID != "" {
		alloc.companyID = event.Subscription.BillingCustomerID
		alloc.model.CompanyId = &alloc.companyID
		if userIDPtr == &anonymousUserID {
			alloc.model.UserId = nil
		}
	}

	var batch []*models.EventModel
	m.mu.Lock()
	m.events = append(m.events, &alloc.model)
	queueSize := len(m.events)
	if m.api != nil && !m.closed {
		if batchSize := m.batchCap(); batchSize > 0 && queueSize >= batchSize {
			batch = m.events
			m.events = make([]*models.EventModel, 0, batchSize)
		}
	}
	m.mu.Unlock()

	if debugEnabled {
		slog.Debug("Event added to the queue", "queueSize", queueSize)
	}
	if len(batch) > 0 {
		m.flushMu.Lock()
		m.flushPending(batch)
		m.flushMu.Unlock()
	}
}
