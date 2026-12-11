/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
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

package analytics

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
)

// A policy may remove x-request-id, so Envoy's stream_id/request_id come back empty.
// The ID captured before the policies ran must still become the correlation ID.
func TestPrepareAnalyticEvent_CorrelationIDFromClientRequestID(t *testing.T) {
	entry := createLogEntryWithMetadataValues(map[string]*structpb.Value{
		ClientRequestIDKey: structpb.NewStringValue("req-1"),
	})
	entry.CommonProperties.StreamId = ""

	event := NewAnalytics(&config.Config{}).prepareAnalyticEvent(entry)

	assert.Equal(t, "req-1", event.MetaInfo.CorrelationID)
}

// It wins over Envoy's own stream ID, and Envoy's ID is the fallback when absent.
func TestPrepareAnalyticEvent_CorrelationIDPrecedence(t *testing.T) {
	entry := createLogEntryWithMetadataValues(map[string]*structpb.Value{
		ClientRequestIDKey: structpb.NewStringValue("req-1"),
	})
	entry.CommonProperties.StreamId = "stream-1"
	event := NewAnalytics(&config.Config{}).prepareAnalyticEvent(entry)
	assert.Equal(t, "req-1", event.MetaInfo.CorrelationID)

	entry = createLogEntryWithMetadataValues(map[string]*structpb.Value{})
	entry.CommonProperties.StreamId = "stream-1"
	event = NewAnalytics(&config.Config{}).prepareAnalyticEvent(entry)
	assert.Equal(t, "stream-1", event.MetaInfo.CorrelationID)
}

// The client path becomes an event property; the reserved keys are not otherwise
// exposed as free-form metadata.
func TestPrepareAnalyticEvent_ClientPathProperty(t *testing.T) {
	entry := createLogEntryWithMetadataValues(map[string]*structpb.Value{
		ClientPathKey: structpb.NewStringValue("/orders/v1/items"),
	})

	event := NewAnalytics(&config.Config{}).prepareAnalyticEvent(entry)

	assert.Equal(t, "/orders/v1/items", event.Properties[dto.PropKeyClientPath])
}

// The reserved keys are only honoured inside analytics_data (written by the engine).
// The same names as top-level ext_proc metadata come from a policy and must be
// ignored, so the correlation ID falls back to Envoy's stream ID.
func TestPrepareAnalyticEvent_TopLevelReservedKeysIgnored(t *testing.T) {
	entry := createLogEntryWithMetadataValues(map[string]*structpb.Value{})
	entry.CommonProperties.StreamId = "stream-1"
	extProc := entry.CommonProperties.Metadata.FilterMetadata[constants.ExtProcFilterName]
	require.NotNil(t, extProc, "fixture must carry the ext_proc metadata")
	extProc.Fields[ClientRequestIDKey] = structpb.NewStringValue("forged-id")
	extProc.Fields[ClientPathKey] = structpb.NewStringValue("/forged")

	event := NewAnalytics(&config.Config{}).prepareAnalyticEvent(entry)

	assert.Equal(t, "stream-1", event.MetaInfo.CorrelationID)
	assert.NotContains(t, event.Properties, dto.PropKeyClientPath)
}

// No client request ID and no stream ID: the old request.request_id fallback still applies.
func TestPrepareAnalyticEvent_FallsBackToRequestID(t *testing.T) {
	entry := createLogEntryWithMetadataValues(map[string]*structpb.Value{})
	entry.CommonProperties.StreamId = ""
	entry.Request.RequestId = "envoy-req-1"

	event := NewAnalytics(&config.Config{}).prepareAnalyticEvent(entry)

	assert.Equal(t, "envoy-req-1", event.MetaInfo.CorrelationID)
}
