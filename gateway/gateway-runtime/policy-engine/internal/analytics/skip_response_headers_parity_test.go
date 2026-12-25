/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

package analytics

import (
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	v3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/correlation"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
)

func TestPrepareAnalyticEvent_SkipResponseHeadersParityWithSend(t *testing.T) {
	store := correlation.NewStore(10, time.Minute, 16)
	a := NewAnalytics(&config.Config{})
	a.SetCorrelationStore(store)

	require.True(t, store.Merge("tok-send", correlation.Payload{
		RequestHeaders: map[string]string{"x-req-id": "req-1"},
	}))
	require.True(t, store.Merge("tok-skip", correlation.Payload{
		RequestHeaders: map[string]string{"x-req-id": "req-1"},
	}))

	baseMeta := func(token string) map[string]string {
		return map[string]string{
			APIIDKey:                  "api-1",
			APINameKey:                "orders",
			APIVersionKey:             "v1",
			APITypeKey:                "Rest",
			APIContextKey:             "/orders",
			APIUserNameKey:            "alice",
			UserIDMetadataKey:         "alice",
			dto.PropKeyAuthType:       "jwt",
			dto.PropKeyAuthIssuer:     "https://idp.example.com",
			dto.PropKeyAuthAuthorized: "true",
			dto.PropKeyMetadata:       `{"tenant":"acme"}`,
			BillingCustomerIDKey:      "cus_1",
			BillingSubscriptionIDKey:  "sub_1",
			SubscriptionStatusKey:     "active",
			SubscriptionPlanNameKey:   "gold",
			CorrelationTokenKey:       token,
		}
	}

	attachHTTP := func(entry *v3.HTTPAccessLogEntry, alsRespHeaders map[string]string) {
		entry.Request = &v3.HTTPRequestProperties{
			RequestMethod: corev3.RequestMethod_GET,
			Path:          "/orders/v1/items",
		}
		entry.Response = &v3.HTTPResponseProperties{
			ResponseHeaders:   alsRespHeaders,
			ResponseBodyBytes: 128,
		}
	}

	// SEND path: response_content_type arrives via OnResponseHeaders metadata.
	sendMeta := baseMeta("tok-send")
	sendMeta["response_content_type"] = "application/json"
	sendEntry := createLogEntryWithMetadata(sendMeta)
	attachHTTP(sendEntry, nil)

	// SKIP path: response_content_type is omitted from metadata; Envoy ALS supplies content-type
	// via AdditionalResponseHeadersToLog: []string{"content-type"}.
	skipEntry := createLogEntryWithMetadata(baseMeta("tok-skip"))
	attachHTTP(skipEntry, map[string]string{"content-type": "application/json"})

	sendEvent := a.prepareAnalyticEvent(sendEntry)
	skipEvent := a.prepareAnalyticEvent(skipEntry)

	require.NotNil(t, sendEvent)
	require.NotNil(t, skipEvent)
	assert.Equal(t, "application/json", skipEvent.Properties["responseContentType"])
	assert.Equal(t, "alice", skipEvent.Properties["userName"])
	assert.Equal(t, "jwt", skipEvent.Properties[dto.PropKeyAuthType])
	assert.Equal(t, "https://idp.example.com", skipEvent.Properties[dto.PropKeyAuthIssuer])
	assert.Equal(t, "true", skipEvent.Properties[dto.PropKeyAuthAuthorized])
	assert.Equal(t, `{"tenant":"acme"}`, skipEvent.Properties[dto.PropKeyMetadata])
	assert.Equal(t, &dto.Subscription{
		BillingCustomerID:     "cus_1",
		BillingSubscriptionID: "sub_1",
		Status:                "active",
		PlanName:              "gold",
	}, skipEvent.Subscription)

	// Normalize timestamp & correlation ID fields before comparing the full event structs.
	sendEvent.MetaInfo.CorrelationID = ""
	skipEvent.MetaInfo.CorrelationID = ""
	sendEvent.RequestTimestamp = skipEvent.RequestTimestamp
	assert.Equal(t, sendEvent, skipEvent)
}
