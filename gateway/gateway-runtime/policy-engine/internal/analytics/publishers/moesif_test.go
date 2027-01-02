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
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	moesifapi "github.com/moesif/moesifapi-go"
	"github.com/moesif/moesifapi-go/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
)

// createTestMoesifWithoutAPI creates a Moesif publisher without a real API for testing Publish method.
// The api field is nil, but Publish doesn't call api methods - it only queues events.
func createTestMoesifWithoutAPI() *Moesif {
	return &Moesif{
		cfg: &config.MoesifPublisherConfig{
			ApplicationID:      "test-app-id",
			PublishInterval:    5,
			EventQueueSize:     100,
			BatchSize:          10,
			TimerWakeupSeconds: 1,
		},
		api:    nil, // Publish method doesn't call api methods
		events: []*models.EventModel{},
		mu:     sync.Mutex{},
	}
}

// getMetadata extracts the metadata map from an EventModel.
func getMetadata(event *models.EventModel) map[string]interface{} {
	if event.Metadata == nil {
		return nil
	}
	return event.Metadata.(map[string]interface{})
}

// createBaseEvent creates a basic event for testing.
func createBaseEvent() *dto.Event {
	now := time.Now()
	return &dto.Event{
		RequestTimestamp:  now,
		ProxyResponseCode: 200,
		UserAgentHeader:   "test-agent",
		UserIP:            "192.168.1.1",
		Properties:        make(map[string]interface{}),
		API: &dto.ExtendedAPI{
			API: dto.API{
				APIID:      "api-123",
				APIName:    "test-api",
				APIVersion: "v1.0",
				APIType:    "Rest",
				SubType:    "Rest",
			},
			APIContext: "/test",
			ProjectID:  "project-123",
		},
		Operation: &dto.Operation{
			APIMethod:           "GET",
			APIResourceTemplate: "/resource",
		},
		MetaInfo: &dto.MetaInfo{
			CorrelationID: "corr-123",
		},
		Latencies: &dto.Latencies{
			ResponseLatency: 100,
		},
		TrafficLogLatencies: &dto.TrafficLogLatencies{
			DurationUs:                 250000,
			RequestMediationLatencyUs:  50000,
			ResponseMediationLatencyUs: 30000,
			BackendLatencyUs:           40000,
		},
	}
}

func TestNewMoesif_NilConfig(t *testing.T) {
	result := NewMoesif(nil)
	assert.Nil(t, result, "NewMoesif should return nil when config is nil")
}

func TestNewMoesif_DefaultBaseURL(t *testing.T) {
	// Clear MOESIF_KEY env var to ensure we use config
	originalKey := os.Getenv("MOESIF_KEY")
	os.Unsetenv("MOESIF_KEY")
	defer func() {
		if originalKey != "" {
			os.Setenv("MOESIF_KEY", originalKey)
		}
	}()

	pubCfg := &config.MoesifPublisherConfig{
		ApplicationID:      "test-app-id",
		PublishInterval:    1,
		EventQueueSize:     100,
		BatchSize:          10,
		TimerWakeupSeconds: 1,
		// No BaseURL - should use default
	}

	result := NewMoesif(pubCfg)
	require.NotNil(t, result, "NewMoesif should return a valid publisher")
	t.Cleanup(func() {
		_ = result.Close(context.Background())
	})
}

func TestNewMoesif_EnvVarOverridesConfig(t *testing.T) {
	// Set MOESIF_KEY env var
	os.Setenv("MOESIF_KEY", "env-app-id")
	defer os.Unsetenv("MOESIF_KEY")

	pubCfg := &config.MoesifPublisherConfig{
		ApplicationID:      "config-app-id",
		BaseURL:            "http://test.moesif.com",
		PublishInterval:    1,
		EventQueueSize:     100,
		BatchSize:          10,
		TimerWakeupSeconds: 1,
	}

	result := NewMoesif(pubCfg)
	require.NotNil(t, result, "NewMoesif should return a valid publisher")
	t.Cleanup(func() {
		_ = result.Close(context.Background())
	})
}

func TestPublish_BasicEvent(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	moesif.Publish(event)

	assert.Len(t, moesif.events, 1, "Should have one event queued")
	assert.Equal(t, "/resource", moesif.events[0].Request.Uri)
	assert.Equal(t, "GET", moesif.events[0].Request.Verb)
	assert.Equal(t, 200, moesif.events[0].Response.Status)
}

func TestPublish_WithRequestHeaders(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"Content-Type":"application/json","X-Custom":"value"}`

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	headers := moesif.events[0].Request.Headers.(map[string]interface{})
	assert.Equal(t, "application/json", headers["Content-Type"])
	assert.Equal(t, "value", headers["X-Custom"])
}

func TestPublish_WithInvalidRequestHeaders(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Properties["requestHeaders"] = `invalid json`

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	// Invalid JSON: no headers configured -> no headers published (no defaults).
	headers := moesif.events[0].Request.Headers.(map[string]interface{})
	assert.Empty(t, headers)
}

func TestPublish_WithEmptyRequestHeaders(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{}`

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	// Empty JSON object -> no headers published (no defaults).
	headers := moesif.events[0].Request.Headers.(map[string]interface{})
	assert.Empty(t, headers)
}

func TestPublish_WithResponseHeaders(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Properties["responseHeaders"] = `{"Content-Type":"text/html","X-Response":"value"}`

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	headers := moesif.events[0].Response.Headers.(map[string]interface{})
	assert.Equal(t, "text/html", headers["Content-Type"])
	assert.Equal(t, "value", headers["X-Response"])
}

func TestPublish_WithInvalidResponseHeaders(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Properties["responseHeaders"] = `not valid json`

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	// Invalid JSON: no headers configured -> no headers published (no defaults).
	headers := moesif.events[0].Response.Headers.(map[string]interface{})
	assert.Empty(t, headers)
}

// TestPublish_HeaderSourceIndependent is the Moesif half of the "Step 4" safety
// net (see log_test.go's TestLog_Publish_GoldenLine_HeaderSourceIndependent):
// event.Properties[dto.PropKeyRequestHeaders/PropKeyResponseHeaders] can now
// arrive as either an already-typed map[string]string (a correlation-store hit)
// or a JSON string (the metadata-decode fallback path). Both must produce an
// identical Headers payload for the same logical content.
func TestPublish_HeaderSourceIndependent(t *testing.T) {
	moesifString := createTestMoesifWithoutAPI()
	eventString := createBaseEvent()
	eventString.Properties[dto.PropKeyRequestHeaders] = `{"Content-Type":"application/json","X-Custom":"value"}`
	eventString.Properties[dto.PropKeyResponseHeaders] = `{"Content-Type":"text/html"}`
	moesifString.Publish(eventString)

	moesifTyped := createTestMoesifWithoutAPI()
	eventTyped := createBaseEvent()
	eventTyped.Properties[dto.PropKeyRequestHeaders] = map[string]string{"Content-Type": "application/json", "X-Custom": "value"}
	eventTyped.Properties[dto.PropKeyResponseHeaders] = map[string]string{"Content-Type": "text/html"}
	moesifTyped.Publish(eventTyped)

	require.Len(t, moesifString.events, 1)
	require.Len(t, moesifTyped.events, 1)
	assert.Equal(t, moesifString.events[0].Request.Headers, moesifTyped.events[0].Request.Headers)
	assert.Equal(t, moesifString.events[0].Response.Headers, moesifTyped.events[0].Response.Headers)

	headers := moesifTyped.events[0].Request.Headers.(map[string]interface{})
	assert.Equal(t, "application/json", headers["Content-Type"])
	assert.Equal(t, "value", headers["X-Custom"])
}

func TestPublish_NoHeadersConfigured(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	// No requestHeaders/responseHeaders in event properties (analytics-header-filter
	// policy not configured) -> both header sets must be empty.

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	reqHeaders := moesif.events[0].Request.Headers.(map[string]interface{})
	rspHeaders := moesif.events[0].Response.Headers.(map[string]interface{})
	assert.Empty(t, reqHeaders)
	assert.Empty(t, rspHeaders)
}

func TestPublish_LlmProviderWithAIMetadata(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.API.APIType = "LlmProvider"
	event.Properties["aiMetadata"] = dto.AIMetadata{
		Model:      "gpt-4",
		VendorName: "openai",
	}
	event.Properties["aiTokenUsage"] = dto.AITokenUsage{
		PromptToken:     100,
		CompletionToken: 50,
		TotalToken:      150,
	}

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.NotNil(t, metadata["aiMetadata"])
	assert.NotNil(t, metadata["aiTokenUsage"])

	aiMeta := metadata["aiMetadata"].(dto.AIMetadata)
	assert.Equal(t, "gpt-4", aiMeta.Model)
	assert.Equal(t, "openai", aiMeta.VendorName)

	tokenUsage := metadata["aiTokenUsage"].(dto.AITokenUsage)
	assert.Equal(t, 100, tokenUsage.PromptToken)
	assert.Equal(t, 50, tokenUsage.CompletionToken)
}

func TestPublish_LlmProxyWithAIMetadata(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.API.APIType = "LlmProxy"
	event.Properties["aiMetadata"] = dto.AIMetadata{
		Model:      "gpt-4",
		VendorName: "openai",
	}
	event.Properties["aiTokenUsage"] = dto.AITokenUsage{
		PromptToken:     100,
		CompletionToken: 50,
		TotalToken:      150,
	}

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.NotNil(t, metadata["aiMetadata"])
	assert.NotNil(t, metadata["aiTokenUsage"])

	aiMeta := metadata["aiMetadata"].(dto.AIMetadata)
	assert.Equal(t, "gpt-4", aiMeta.Model)
	assert.Equal(t, "openai", aiMeta.VendorName)

	tokenUsage := metadata["aiTokenUsage"].(dto.AITokenUsage)
	assert.Equal(t, 150, tokenUsage.TotalToken)
}

func TestPublish_LlmProviderMissingAIMetadata(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.API.APIType = "LlmProvider"
	// No aiMetadata or aiTokenUsage in properties

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.Nil(t, metadata["aiMetadata"])
	assert.Nil(t, metadata["aiTokenUsage"])
}

func TestPublish_LlmProviderWrongTypeAIMetadata(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.API.APIType = "LlmProvider"
	event.Properties["aiMetadata"] = "wrong type"
	event.Properties["aiTokenUsage"] = map[string]int{"wrong": 123}

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	// Should not be present since type assertion fails
	assert.Nil(t, metadata["aiMetadata"])
	assert.Nil(t, metadata["aiTokenUsage"])
}

func TestPublish_McpAPIType(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.API.APIType = "Mcp"
	event.Properties["mcpAnalytics"] = map[string]interface{}{
		"toolName": "search",
		"duration": 150,
	}

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.NotNil(t, metadata["mcpAnalytics"])
	mcpAnalytics := metadata["mcpAnalytics"].(map[string]interface{})
	assert.Equal(t, "search", mcpAnalytics["toolName"])
}

// The model endpoint's facts reach Moesif as metadata on its LlmProxy event; another
// kind's event never carries them.
func TestPublish_ModelAnalytics(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()
	event := createBaseEvent()
	event.API.APIType = "LlmProxy"
	event.Properties[modelAnalyticsProperty] = map[string]interface{}{
		"handle": "gpt", "name": "gpt-4o", "target": "primary", "providerTemplate": "openai",
	}
	moesif.Publish(event)
	require.Len(t, moesif.events, 1)
	block, ok := getMetadata(moesif.events[0])[modelAnalyticsProperty].(map[string]interface{})
	require.True(t, ok, "modelAnalytics is published")
	assert.Equal(t, "primary", block["target"])

	other := createBaseEvent()
	other.API.APIType = "RestApi"
	other.Properties[modelAnalyticsProperty] = map[string]interface{}{"handle": "gpt"}
	moesif.Publish(other)
	require.Len(t, moesif.events, 2)
	assert.NotContains(t, getMetadata(moesif.events[1]), modelAnalyticsProperty)
}

// Total latency has to reach the publisher, not just the event: the other four
// latencies are all partial spans, so a percentile computed from them measures a phase
// rather than what the caller waited.
func TestPublish_ForwardsTotalDuration(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Latencies = &dto.Latencies{
		Duration:                 250,
		BackendLatency:           100,
		ResponseLatency:          100,
		RequestMediationLatency:  50,
		ResponseMediationLatency: 50,
	}

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.Equal(t, int64(250), metadata["duration"],
		"total request duration must be forwarded, not only its component spans")
	assert.Equal(t, int64(100), metadata["backendLatency"])
}

// The published A2A contract, asserted at its actual boundary: what Moesif ingests is
// the serialized event, so the whole block is checked as JSON rather than field by
// field through Go accessors. It pins the three things the move to the schema block
// changed — snake_case names, the request/response nesting, and the two response
// identifiers losing the `response` prefix the flat model needed to keep them apart.
func TestPublish_A2ABlockShape(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	partCount := 2
	returnImmediately, isError, terminal := false, false, true
	event := createBaseEvent()
	event.API.APIType = "Agent"
	event.Properties[a2aAnalyticsProperty] = &dto.A2AAnalytics{
		RequestType:     "operation",
		Operation:       "SendMessage",
		Transport:       "JSONRPC",
		ProtocolVersion: "1.0",
		A2ARequestAnalytics: dto.A2ARequestAnalytics{
			MessageID:         "msg-1",
			TaskID:            "task-existing",
			InputPartCount:    &partCount,
			ReturnImmediately: &returnImmediately,
		},
		A2AResponseAnalytics: dto.A2AResponseAnalytics{
			IsError:           &isError,
			PayloadType:       "task",
			ResponseTaskID:    "task-9",
			ResponseContextID: "ctx-9",
			TaskState:         "TASK_STATE_COMPLETED",
		},
		Terminal: &terminal,
		Outcome:  "SUCCESS",
	}

	moesif.Publish(event)

	require.Len(t, moesif.events, 1)
	require.NotNil(t, moesif.events[0].A2a, "an Agent event must carry the a2a block")

	encoded, err := json.Marshal(moesif.events[0].A2a)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"request_type": "operation",
		"operation": "SendMessage",
		"transport": "JSONRPC",
		"protocol_version": "1.0",
		"agent_id": "api-123",
		"agent_name": "test-api",
		"request": {
			"message_id": "msg-1",
			"task_id": "task-existing",
			"input_part_count": 2,
			"return_immediately": false
		},
		"response": {
			"is_error": false,
			"payload_type": "task",
			"task_id": "task-9",
			"context_id": "ctx-9",
			"task_state": "TASK_STATE_COMPLETED"
		},
		"terminal": true,
		"outcome": "SUCCESS"
	}`, string(encoded))
}

// The block is the schema's field, not a metadata key. Neither the `agentAnalytics`
// envelope it replaced nor the flat `a2aAnalytics` key before that may be published
// alongside it: a consumer finding the same event in two shapes would pick one, and
// whichever it picked would go stale silently when the other stopped being written.
func TestPublish_A2ADimensionsAreNotAlsoPublishedAsMetadata(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.API.APIType = "Agent"
	event.Properties[a2aAnalyticsProperty] = &dto.A2AAnalytics{
		RequestType: "operation", Operation: "SendMessage",
	}

	moesif.Publish(event)

	require.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.NotContains(t, metadata, "a2aAnalytics")
	assert.NotContains(t, metadata, "agentAnalytics")
	assert.NotNil(t, moesif.events[0].A2a, "the dimensions travel in the schema block instead")
}

// A card fetch carries only its request type. Operation and transport are required by
// the schema, so they carry the catch-alls rather than being sent absent — requestType
// is what keeps the fetch distinguishable from an invocation, out at the consumer and
// not only inside the gateway.
func TestPublish_AgentCardEventCarriesRequestTypeAndCatchAlls(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.API.APIType = "Agent"
	event.Properties[a2aAnalyticsProperty] = &dto.A2AAnalytics{RequestType: "agentCard"}

	moesif.Publish(event)

	require.Len(t, moesif.events, 1)
	encoded, err := json.Marshal(moesif.events[0].A2a)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"request_type": "agentCard",
		"operation": "Unknown",
		"transport": "UNKNOWN",
		"agent_id": "api-123",
		"agent_name": "test-api"
	}`, string(encoded))
}

// The block is gated on the API kind, the way the MCP block is: an Agent's dimensions
// are meaningless on any other kind, and building it unconditionally would put an
// empty object on every event the gateway publishes. Non-A2A traffic must ingest
// exactly as it did before the field existed.
func TestPublish_A2ABlockNotForwardedForOtherKinds(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.API.APIType = "RestApi"
	event.Properties[a2aAnalyticsProperty] = &dto.A2AAnalytics{Operation: "SendMessage"}

	moesif.Publish(event)

	require.Len(t, moesif.events, 1)
	assert.Nil(t, moesif.events[0].A2a)
	assert.NotContains(t, getMetadata(moesif.events[0]), "a2aAnalytics")
}

// The fault taxonomy reaches Moesif, not only the OTLP publisher: both read the
// same classification off the canonical event. Exactly three keys, matching what
// API Manager's Moesif integration already reads.
func TestPublish_WithFaultClassification(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.ErrorType = string(dto.FaultCategoryTargetConnectivity)
	event.Error = &dto.Error{ErrorCode: 504, ErrorMessage: dto.TargetConnectivityConnectionTimeout}

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.Equal(t, "TARGET_CONNECTIVITY", metadata["errorType"])
	assert.Equal(t, 504, metadata["errorCode"])
	assert.Equal(t, "CONNECTION_TIMEOUT", metadata["errorMessage"])
	// The category/event-category enums belong to the in-development fault flow
	// and must not be published from here.
	for _, absent := range []string{"eventCategory", "faultCategory", "faultSubCategory"} {
		assert.NotContains(t, metadata, absent)
	}
}

// A request that was not a gateway fault carries none of the three keys, so a
// consumer can filter on presence.
func TestPublish_SuccessOmitsFaultFields(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()
	moesif.Publish(createBaseEvent())

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	for _, key := range []string{"errorType", "errorCode", "errorMessage"} {
		assert.NotContains(t, metadata, key, "%s must be absent on a successful event", key)
	}
}

// Every value errorType can take is one of the four categories API Manager
// expects — never an Envoy flag name or a status code.
func TestPublish_ErrorTypeIsAlwaysAFaultCategory(t *testing.T) {
	for _, category := range []dto.FaultCategory{
		dto.FaultCategoryAuth, dto.FaultCategoryThrottled,
		dto.FaultCategoryTargetConnectivity, dto.FaultCategoryOther,
	} {
		moesif := createTestMoesifWithoutAPI()
		event := createBaseEvent()
		event.ErrorType = string(category)
		moesif.Publish(event)

		metadata := getMetadata(moesif.events[0])
		assert.Equal(t, string(category), metadata["errorType"])
	}
}

func TestPublish_GraphQLAPIType(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.API.APIType = "GraphQLApi"
	event.Properties["graphqlAnalytics"] = map[string]interface{}{
		"operationName": "CreatePost",
		"operationType": "mutation",
	}

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.NotNil(t, metadata["graphqlAnalytics"])
	graphqlAnalytics := metadata["graphqlAnalytics"].(map[string]interface{})
	assert.Equal(t, "CreatePost", graphqlAnalytics["operationName"])
	assert.Equal(t, "mutation", graphqlAnalytics["operationType"])
}

// TestPublish_APIResourceTemplateMetadata pins metadata.apiResourceTemplate —
// the field legacy WSO2 APIM's Moesif publisher (SynapseAnalyticsDataProvider)
// writes and existing Moesif charts (e.g. "Top Queries/Mutations") group on via
// metadata.apiResourceTemplate.raw — so those charts keep working unmodified
// for API-Platform-origin traffic too.
func TestPublish_APIResourceTemplateMetadata(t *testing.T) {
	t.Run("REST mirrors Operation.APIResourceTemplate", func(t *testing.T) {
		moesif := createTestMoesifWithoutAPI()

		event := createBaseEvent()
		event.Operation.APIResourceTemplate = "/pets/{petId}"

		moesif.Publish(event)

		metadata := getMetadata(moesif.events[0])
		assert.Equal(t, "/pets/{petId}", metadata["apiResourceTemplate"])
	})


	t.Run("GraphQL uses operationName when present", func(t *testing.T) {
		moesif := createTestMoesifWithoutAPI()

		event := createBaseEvent()
		event.API.APIType = "GraphQLApi"
		event.Operation.APIResourceTemplate = "/graphql" // fixed single route, not operation identity
		event.Properties["graphqlAnalytics"] = map[string]interface{}{
			"operationName": "CreatePost",
			"operationType": "mutation",
		}

		moesif.Publish(event)

		metadata := getMetadata(moesif.events[0])
		assert.Equal(t, "CreatePost", metadata["apiResourceTemplate"])
	})

	t.Run("GraphQL falls back to operationType when unnamed", func(t *testing.T) {
		moesif := createTestMoesifWithoutAPI()

		event := createBaseEvent()
		event.API.APIType = "GraphQLApi"
		event.Operation.APIResourceTemplate = "/graphql"
		event.Properties["graphqlAnalytics"] = map[string]interface{}{
			"operationType": "query",
		}

		moesif.Publish(event)

		metadata := getMetadata(moesif.events[0])
		assert.Equal(t, "query", metadata["apiResourceTemplate"])
	})

	t.Run("GraphQL without graphqlAnalytics falls back to the fixed route", func(t *testing.T) {
		moesif := createTestMoesifWithoutAPI()

		event := createBaseEvent()
		event.API.APIType = "GraphQLApi"
		event.Operation.APIResourceTemplate = "/graphql"

		moesif.Publish(event)

		metadata := getMetadata(moesif.events[0])
		assert.Equal(t, "/graphql", metadata["apiResourceTemplate"])
	})
}

func TestPublish_NonGraphQLAPIDoesNotIncludeGraphQLAnalytics(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.API.APIType = "RestApi"
	event.Properties["graphqlAnalytics"] = map[string]interface{}{"operationName": "should-not-appear"}

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.Nil(t, metadata["graphqlAnalytics"])
}

func TestPublish_WithPayloads(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Properties["request_payload"] = `{"query": "test"}`
	event.Properties["response_payload"] = `{"result": "success"}`

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.Equal(t, `{"query": "test"}`, metadata["request_payload"])
	assert.Equal(t, `{"result": "success"}`, metadata["response_payload"])
}

func TestPublish_WithLLMCost(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Properties[constants.LLMCostPropertyKey] = 0.00004231

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.Equal(t, 0.00004231, metadata[constants.LLMCostPropertyKey])
}

func TestPublish_WithGuardrailMetadata(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Properties[constants.GuardrailHitMetadataKey] = true
	event.Properties[constants.GuardrailNameMetadataKey] = "word-count-guardrail"

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.Equal(t, true, metadata[constants.GuardrailHitMetadataKey])
	assert.Equal(t, "word-count-guardrail", metadata[constants.GuardrailNameMetadataKey])
}

func TestPublish_WithApplicationMetadata(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Application = &dto.Application{
		ApplicationID:   "app-123",
		ApplicationName: "gold-plan-app",
	}

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.Equal(t, "app-123", metadata["applicationId"])
	assert.Equal(t, "gold-plan-app", metadata["applicationName"])
}

func TestPublish_WithUserID(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Properties["x-wso2-user-id"] = "user-123"

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	assert.Equal(t, "user-123", *moesif.events[0].UserId)
}

func TestPublish_WithEmptyUserID(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Properties["x-wso2-user-id"] = ""

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	assert.Equal(t, "anonymous", *moesif.events[0].UserId)
}

func TestPublish_WithoutLatencies(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Latencies = nil

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	// Response time should equal request timestamp when no latencies
	assert.Equal(t, event.RequestTimestamp, *moesif.events[0].Response.Time)
}

func TestPublish_WithEmptyResourceTemplate(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.Operation.APIResourceTemplate = ""

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	// URI should be constructed from context + template
	assert.Equal(t, "/test", moesif.events[0].Request.Uri)
}

func TestPublish_RequestHeadersNonString(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	// Set requestHeaders to a non-string value
	event.Properties["requestHeaders"] = 12345

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	// Non-string value -> no headers configured -> no headers published (no defaults).
	headers := moesif.events[0].Request.Headers.(map[string]interface{})
	assert.Empty(t, headers)
}

func TestPublish_ResponseHeadersNonString(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	// Set responseHeaders to a non-string value
	event.Properties["responseHeaders"] = []int{1, 2, 3}

	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	// Non-string value -> no headers configured -> no headers published (no defaults).
	headers := moesif.events[0].Response.Headers.(map[string]interface{})
	assert.Empty(t, headers)
}

func TestPublish_MetadataContainsAPIInfo(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	moesif.Publish(event)

	assert.Len(t, moesif.events, 1)
	metadata := getMetadata(moesif.events[0])
	assert.Equal(t, "corr-123", metadata["correlationId"])
	assert.Equal(t, "/test", metadata["apiContext"])
	assert.Equal(t, "test-api", metadata["apiName"])
	assert.Equal(t, "v1.0", metadata["apiVersion"])
	assert.Equal(t, "Rest", metadata["apiType"])
	assert.Equal(t, "Rest", metadata["subType"])
	assert.Equal(t, "api-123", metadata["apiId"])
	assert.Equal(t, "project-123", metadata["projectId"])
}

// Test that the subType in metadata mirrors the APIType for various API types.
func TestPublish_SubTypeMirrorsAPIType(t *testing.T) {
	for _, apiType := range []string{"Rest", "LlmProvider", "LlmProxy", "Mcp"} {
		t.Run(apiType, func(t *testing.T) {
			moesif := createTestMoesifWithoutAPI()

			event := createBaseEvent()
			// Production populates APIType and SubType from the same metadata source
			// (see analytics.go); mirror that here so the fixture matches the real event.
			event.API.APIType = apiType
			event.API.SubType = apiType
			moesif.Publish(event)

			assert.Len(t, moesif.events, 1)
			metadata := getMetadata(moesif.events[0])
			assert.Equal(t, apiType, metadata["subType"])
			assert.Equal(t, metadata["apiType"], metadata["subType"])
		})
	}
}

// fakeMoesifAPI records what Close hands to the client. Only the two methods
// Close exercises do anything; the rest satisfy the interface.
type fakeMoesifAPI struct {
	mu      sync.Mutex
	queued  [][]*models.EventModel
	flushes int
}

func (f *fakeMoesifAPI) QueueEvents(e []*models.EventModel) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queued = append(f.queued, e)
	return nil
}
func (f *fakeMoesifAPI) Flush() { f.mu.Lock(); f.flushes++; f.mu.Unlock() }
func (f *fakeMoesifAPI) snapshot() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, b := range f.queued {
		n += len(b)
	}
	return n, f.flushes
}

func (f *fakeMoesifAPI) QueueEvent(*models.EventModel) error                  { return nil }
func (f *fakeMoesifAPI) QueueUser(*models.UserModel) error                    { return nil }
func (f *fakeMoesifAPI) QueueUsers([]*models.UserModel) error                 { return nil }
func (f *fakeMoesifAPI) QueueCompany(*models.CompanyModel) error              { return nil }
func (f *fakeMoesifAPI) QueueCompanies([]*models.CompanyModel) error          { return nil }
func (f *fakeMoesifAPI) QueueSubscription(*models.SubscriptionModel) error    { return nil }
func (f *fakeMoesifAPI) QueueSubscriptions([]*models.SubscriptionModel) error { return nil }
func (f *fakeMoesifAPI) CreateEvent(*models.EventModel) (http.Header, error)  { return nil, nil }
func (f *fakeMoesifAPI) CreateEventsBatch([]*models.EventModel) (http.Header, error) {
	return nil, nil
}
func (f *fakeMoesifAPI) CreateEventSync(*models.EventModel) (int, http.Header, error) {
	return 0, nil, nil
}
func (f *fakeMoesifAPI) UpdateUser(*models.UserModel) error                         { return nil }
func (f *fakeMoesifAPI) UpdateUsersBatch([]*models.UserModel) error                 { return nil }
func (f *fakeMoesifAPI) GetAppConfig() (*http.Response, error)                      { return nil, nil }
func (f *fakeMoesifAPI) UpdateCompany(*models.CompanyModel) error                   { return nil }
func (f *fakeMoesifAPI) UpdateCompaniesBatch([]*models.CompanyModel) error          { return nil }
func (f *fakeMoesifAPI) UpdateSubscription(*models.SubscriptionModel) error         { return nil }
func (f *fakeMoesifAPI) UpdateSubscriptionsBatch([]*models.SubscriptionModel) error { return nil }
func (f *fakeMoesifAPI) GetGovernanceRules() (moesifapi.GovernanceRulesResponse, error) {
	return moesifapi.GovernanceRulesResponse{}, nil
}
func (f *fakeMoesifAPI) SetEventsHeaderCallback(string, func(string)) {}
func (f *fakeMoesifAPI) Close()                                       {}

// TestMoesif_CloseFlushesBufferedEvents pins that shutdown does not abandon the
// events accumulated between publish ticks. Close previously only stopped the
// ticker goroutine, so up to one full publish_interval of events was silently
// lost on every restart, rolling update and scale-down.
func TestMoesif_CloseFlushesBufferedEvents(t *testing.T) {
	fake := &fakeMoesifAPI{}
	m := &Moesif{
		api:    fake,
		done:   make(chan struct{}),
		events: []*models.EventModel{{}, {}, {}},
	}

	require.NoError(t, m.Close(context.Background()))

	queued, flushes := fake.snapshot()
	assert.Equal(t, 3, queued, "buffered events must be handed to the client on shutdown")
	assert.Equal(t, 1, flushes, "the client queue must be flushed, not left to its own timer")

	// Idempotent: a second Close must not re-queue the same events.
	require.NoError(t, m.Close(context.Background()))
	queued2, _ := fake.snapshot()
	assert.Equal(t, 3, queued2, "Close must be idempotent and never double-publish")
}

// slowMoesifAPI blocks in Flush until released, standing in for an unreachable
// Moesif endpoint. moesifapi-go's Flush is synchronous with no context, so this
// is the only way the sink can be held.
type slowMoesifAPI struct {
	fakeMoesifAPI
	release chan struct{}
}

func (s *slowMoesifAPI) Flush() {
	<-s.release
	s.fakeMoesifAPI.Flush()
}

// TestMoesif_CloseHonoursShutdownDeadline pins CodeRabbit #2: a hung Moesif
// endpoint must not hold shutdown open past the operator's budget. Doing so
// would also cost the traffic-log sinks their own flush, since Analytics.Close
// runs them in sequence.
func TestMoesif_CloseHonoursShutdownDeadline(t *testing.T) {
	api := &slowMoesifAPI{release: make(chan struct{})}
	t.Cleanup(func() { close(api.release) }) // let the goroutine finish after the test
	m := &Moesif{api: api, done: make(chan struct{}), events: []*models.EventModel{{}}}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := m.Close(ctx)
	elapsed := time.Since(start)

	require.Error(t, err, "an unfinished flush must be reported, not swallowed")
	assert.Contains(t, err.Error(), "shutdown budget")
	assert.Less(t, elapsed, time.Second, "Close must return on the deadline, not block on Flush")

	// The error is remembered, so a second Close reports the same outcome rather
	// than a misleading nil.
	assert.Equal(t, err, m.Close(context.Background()))
}

// Moesif must carry the failure classification too. Same gap as the traffic log: this
// publisher projects dto.Event into Moesif's own EventModel rather than serialising it, so
// Event.Error reached it and went nowhere — every 4xx/5xx arrived in Moesif with a status
// and no cause.
func TestPublish_CarriesTheFailureClassification(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	event := createBaseEvent()
	event.ErrorType = "AUTH"
	event.Error = &dto.Error{
		ErrorCode:    900902,
		ErrorMessage: dto.AuthenticationFailure,
		Type:         "authentication",
		Summary:      "Valid credentials required",
		Policy:       "jwt-auth",
		Source:       "gateway",
	}

	moesif.Publish(event)

	require.Len(t, moesif.events, 1)
	metadata, ok := moesif.events[0].Metadata.(map[string]interface{})
	require.True(t, ok, "expected a metadata map, got %T", moesif.events[0].Metadata)

	assert.Equal(t, "AUTH", metadata["errorType"], "the category stays a flat key")

	// Nested under one key, following the aiMetadata/mcpAnalytics precedent, rather than
	// flattened into a dozen error_* siblings.
	errObj, ok := metadata["error"].(*dto.Error)
	require.True(t, ok, "expected the error object, got %T", metadata["error"])
	assert.Equal(t, 900902, errObj.ErrorCode)
	assert.Equal(t, "jwt-auth", errObj.Policy)
	assert.Equal(t, "gateway", errObj.Source)
}

// A successful request must not gain an error key in Moesif metadata either.
func TestPublish_SuccessCarriesNoError(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()

	moesif.Publish(createBaseEvent())

	require.Len(t, moesif.events, 1)
	metadata, ok := moesif.events[0].Metadata.(map[string]interface{})
	require.True(t, ok)
	assert.NotContains(t, metadata, "error")
	assert.NotContains(t, metadata, "errorType")
}

// A paid subscription's billing customer is sent as the company, which Moesif's billing
// meters match usage by.
func TestPublish_BillingCustomerIsTheCompany(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()
	event := createBaseEvent()
	event.Subscription = &dto.Subscription{BillingCustomerID: "cus_123", BillingSubscriptionID: "sub_456"}

	moesif.Publish(event)

	require.Len(t, moesif.events, 1)
	require.NotNil(t, moesif.events[0].CompanyId)
	assert.Equal(t, "cus_123", *moesif.events[0].CompanyId)
	// A call made with only a subscription key is sent without the anonymous user, which
	// Moesif would otherwise tie to this company.
	assert.Nil(t, moesif.events[0].UserId)
	metadata := getMetadata(moesif.events[0])
	assert.Equal(t, "cus_123", metadata["billingCustomerId"])
	assert.Equal(t, "sub_456", metadata["billingSubscriptionId"])
}

// A signed-in user on a paid call is still sent, together with the company.
func TestPublish_BillingCustomerKeepsTheSignedInUser(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()
	event := createBaseEvent()
	event.Properties["x-wso2-user-id"] = "user-123"
	event.Subscription = &dto.Subscription{BillingCustomerID: "cus_123"}

	moesif.Publish(event)

	require.Len(t, moesif.events, 1)
	require.NotNil(t, moesif.events[0].UserId)
	assert.Equal(t, "user-123", *moesif.events[0].UserId)
	require.NotNil(t, moesif.events[0].CompanyId)
	assert.Equal(t, "cus_123", *moesif.events[0].CompanyId)
}

// A call without a billing customer has no company and keeps the anonymous user.
func TestPublish_NoCompanyWithoutBillingCustomer(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()
	event := createBaseEvent()
	event.Subscription = &dto.Subscription{Status: "ACTIVE"}

	moesif.Publish(event)
	moesif.Publish(createBaseEvent())

	require.Len(t, moesif.events, 2)
	for _, published := range moesif.events {
		assert.Nil(t, published.CompanyId)
		require.NotNil(t, published.UserId)
		assert.Equal(t, "anonymous", *published.UserId)
	}
}

func TestMoesif_PublishFlushesAtBatchSize(t *testing.T) {
	fake := &fakeMoesifAPI{}
	m := &Moesif{
		cfg: &config.MoesifPublisherConfig{
			ApplicationID:      "test-app-id",
			PublishInterval:    60,
			EventQueueSize:     100,
			BatchSize:          3,
			TimerWakeupSeconds: 1,
		},
		api:    fake,
		events: make([]*models.EventModel, 0, 3),
		done:   make(chan struct{}),
	}

	for i := 0; i < 7; i++ {
		m.Publish(createBaseEvent())
	}

	fake.mu.Lock()
	batchCount := len(fake.queued)
	batchSizes := make([]int, 0, batchCount)
	for _, b := range fake.queued {
		batchSizes = append(batchSizes, len(b))
	}
	fake.mu.Unlock()
	assert.Equal(t, []int{3, 3}, batchSizes, "Publish should flush eagerly when len(events) reaches BatchSize")
	assert.Len(t, m.events, 1, "one remainder event should stay buffered until tick or Close")

	require.NoError(t, m.Close(context.Background()))
	queued, flushes := fake.snapshot()
	assert.Equal(t, 7, queued)
	assert.Equal(t, 1, flushes)
}

func TestMoesif_PublishIsolatesDtoEventFromQueuedModel(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()
	event := createBaseEvent()
	origTime := event.RequestTimestamp
	event.API.APIVersion = "v1.0"
	event.UserIP = "192.168.1.1"
	event.Properties[userIDPropertyKey] = "user-1"
	event.Subscription = &dto.Subscription{BillingCustomerID: "cus-1"}

	moesif.Publish(event)

	// Mutate caller's dto.Event after Publish returns.
	event.RequestTimestamp = origTime.Add(10 * time.Minute)
	event.API.APIVersion = "v9.9"
	event.UserIP = "10.0.0.99"
	event.Properties[userIDPropertyKey] = "user-2"
	event.Subscription.BillingCustomerID = "cus-2"

	require.Len(t, moesif.events, 1)
	em := moesif.events[0]
	assert.Equal(t, origTime, *em.Request.Time)
	assert.Equal(t, origTime.Add(100*time.Millisecond), *em.Response.Time)
	assert.Equal(t, "v1.0", *em.Request.ApiVersion)
	assert.Equal(t, "192.168.1.1", *em.Request.IpAddress)
	assert.Equal(t, "user-1", *em.UserId)
	assert.Equal(t, "cus-1", *em.CompanyId)
}

func TestMoesif_PublishEmptyHeadersJSONParity(t *testing.T) {
	moesif := createTestMoesifWithoutAPI()
	moesif.Publish(createBaseEvent())

	require.Len(t, moesif.events, 1)
	reqHeaders, ok := moesif.events[0].Request.Headers.(map[string]interface{})
	require.True(t, ok)
	assert.Empty(t, reqHeaders)
	rspHeaders, ok := moesif.events[0].Response.Headers.(map[string]interface{})
	require.True(t, ok)
	assert.Empty(t, rspHeaders)

	raw, err := json.Marshal(moesif.events[0])
	require.NoError(t, err)
	var decoded map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &decoded))
	reqObj := decoded["request"].(map[string]interface{})
	rspObj := decoded["response"].(map[string]interface{})
	assert.Equal(t, map[string]interface{}{}, reqObj["headers"])
	assert.Equal(t, map[string]interface{}{}, rspObj["headers"])
}

func TestMoesif_ConcurrentPublishAndClose(t *testing.T) {
	fake := &fakeMoesifAPI{}
	m := &Moesif{
		cfg: &config.MoesifPublisherConfig{
			ApplicationID:      "test-app-id",
			PublishInterval:    60,
			EventQueueSize:     1000,
			BatchSize:          16,
			TimerWakeupSeconds: 1,
		},
		api:    fake,
		events: make([]*models.EventModel, 0, 16),
		done:   make(chan struct{}),
	}

	const workers = 8
	const perWorker = 50
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ev := createBaseEvent()
			for i := 0; i < perWorker; i++ {
				m.Publish(ev)
			}
		}()
	}
	wg.Wait()

	require.NoError(t, m.Close(context.Background()))
	queued, flushes := fake.snapshot()
	assert.Equal(t, workers*perWorker, queued)
	assert.Equal(t, 1, flushes)
}

func BenchmarkMoesif_Publish(b *testing.B) {
	fake := &fakeMoesifAPI{}
	m := &Moesif{
		cfg: &config.MoesifPublisherConfig{
			ApplicationID:      "bench-app-id",
			PublishInterval:    60,
			EventQueueSize:     10000,
			BatchSize:          500,
			TimerWakeupSeconds: 3,
		},
		api:    fake,
		events: make([]*models.EventModel, 0, 500),
		done:   make(chan struct{}),
	}
	event := createBaseEvent()
	event.API.APIType = "RestApi"
	event.API.SubType = "RestApi"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.Publish(event)
		if i&1023 == 1023 {
			fake.mu.Lock()
			fake.queued = fake.queued[:0]
			fake.mu.Unlock()
		}
	}
}
