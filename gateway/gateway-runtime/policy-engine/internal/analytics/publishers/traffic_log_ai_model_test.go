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
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
)

// modelFacts is the modelAnalytics property as prepareAnalyticEvent decodes it from the
// collector's llm_model_properties JSON.
func modelFacts() map[string]interface{} {
	return map[string]interface{}{
		"handle":              "chat-default",
		"name":                "gpt-chat",
		"target":              "primary",
		"upstreamModel":       "gpt-4o-2024-08-06",
		"providerHandle":      "openai-prod",
		"providerTemplate":    "openai",
		"providerDisplayName": "OpenAI (prod)",
	}
}

func TestToTrafficLogEvent_AIBlockCarriesModelGatewayFacts(t *testing.T) {
	ev := createBaseEvent()
	ev.Properties[aiMetadataProperty] = dto.AIMetadata{VendorName: "openai", Model: "gpt-4o-2024-08-06"}
	ev.Properties[modelAnalyticsProperty] = modelFacts()

	_, line := auditLine(t, ev)

	assert.Equal(t, map[string]interface{}{
		"provider":         "openai",
		"model":            "gpt-4o-2024-08-06",
		"modelHandle":      "chat-default",
		"modelName":        "gpt-chat",
		"modelTarget":      "primary",
		"providerHandle":   "openai-prod",
		"providerTemplate": "openai",
	}, obj(t, line["ai"]))
}

// A model endpoint request that failed before any usage was read still names the
// configuration that was selected.
func TestToTrafficLogEvent_AIBlockFromModelFactsAlone(t *testing.T) {
	ev := createBaseEvent()
	ev.Properties[modelAnalyticsProperty] = modelFacts()

	_, line := auditLine(t, ev)

	ai := obj(t, line["ai"])
	assert.Equal(t, "chat-default", ai["modelHandle"])
	assert.Equal(t, "openai", ai["providerTemplate"])
	assert.NotContains(t, ai, "provider")
	assert.NotContains(t, ai, "cost")
}

func TestToTrafficLogEvent_AIBlockOmittedWithoutAnyFacts(t *testing.T) {
	ev := createBaseEvent()
	ev.Properties[modelAnalyticsProperty] = map[string]interface{}{"unrelated": "x"}
	_, line := auditLine(t, ev)
	assert.NotContains(t, line, "ai")

	ev = createBaseEvent()
	ev.Properties[modelAnalyticsProperty] = "not-a-map"
	_, line = auditLine(t, ev)
	assert.NotContains(t, line, "ai")
}

// A completion without model gateway facts serializes the ai block exactly as before.
func TestToTrafficLogEvent_AIBlockUnchangedWithoutModelFacts(t *testing.T) {
	ev := createBaseEvent()
	ev.Properties[aiMetadataProperty] = dto.AIMetadata{VendorName: "openai", VendorVersion: "v1", Model: "gpt-4o"}
	_, line := auditLine(t, ev)
	assert.Equal(t, map[string]interface{}{"provider": "openai", "providerVersion": "v1", "model": "gpt-4o"}, obj(t, line["ai"]))
}
