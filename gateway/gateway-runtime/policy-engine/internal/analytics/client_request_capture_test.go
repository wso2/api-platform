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
	// The forged value is never used. The fixture has no original path, so the property
	// comes from the logged request path instead.
	assert.Equal(t, "/test/resource", event.Properties[dto.PropKeyClientPath])
}

// clientPathFor runs one access-log entry with the given logged path, original path and
// captured client path (empty means the engine captured nothing) and returns the event.
func clientPathFor(t *testing.T, path, originalPath, captured string) *dto.Event {
	t.Helper()
	fields := map[string]*structpb.Value{}
	if captured != "" {
		fields[ClientPathKey] = structpb.NewStringValue(captured)
	}
	entry := createLogEntryWithMetadataValues(fields)
	entry.Request.Path = path
	entry.Request.OriginalPath = originalPath
	return NewAnalytics(&config.Config{}).prepareAnalyticEvent(entry)
}

// A request the engine never captured and that nothing rewrote (a router 404, an undefined
// operation): the logged path is the client's, without its query string. Encoded characters
// and a second '?' are kept (Envoy has already normalised the path).
func TestPrepareAnalyticEvent_ClientPathFallsBackToLoggedPathWhenNothingRewrote(t *testing.T) {
	event := clientPathFor(t, "/nobody/v1/a%2Fb/c%20d?k=v?x=1", "", "")

	assert.Equal(t, "/nobody/v1/a%2Fb/c%20d", event.Properties[dto.PropKeyClientPath])
	assert.Equal(t, "/nobody/v1/a", clientPathFor(t, "/nobody/v1/a#frag?token=x", "", "").Properties[dto.PropKeyClientPath], "a fragment is dropped too")
	assert.Equal(t, "", event.Operation.APIResourceTemplate, "the access-log path itself is unchanged")
}

// The captured path always wins, whatever the access log's path and original path say.
func TestPrepareAnalyticEvent_CapturedClientPathBeatsLoggedPath(t *testing.T) {
	event := clientPathFor(t, "/products", "/forged/path", "/orders/v1/items")

	assert.Equal(t, "/orders/v1/items", event.Properties[dto.PropKeyClientPath])
}

// A client can send x-envoy-original-path itself, and Envoy keeps it on a request no route
// rewrote. For a request the engine never captured the original path is therefore not
// trusted: the logged path is used, while the other publishers still see the original path.
func TestPrepareAnalyticEvent_ClientPathFallbackIgnoresForgeableOriginalPath(t *testing.T) {
	event := clientPathFor(t, "/nobody/v1/x?k=v", "/forged/path", "")

	assert.Equal(t, "/nobody/v1/x", event.Properties[dto.PropKeyClientPath])
	assert.Equal(t, "/forged/path", event.Operation.APIResourceTemplate, "other publishers are unchanged")
}

// Nothing to report: an empty logged path and a path that is only a query string.
func TestPrepareAnalyticEvent_NoClientPathFallbackForEmptyLoggedPath(t *testing.T) {
	assert.NotContains(t, clientPathFor(t, "", "", "").Properties, dto.PropKeyClientPath)
	assert.NotContains(t, clientPathFor(t, "?only=query", "", "").Properties, dto.PropKeyClientPath)
}

// No client request ID and no stream ID: the old request.request_id fallback still applies.
func TestPrepareAnalyticEvent_FallsBackToRequestID(t *testing.T) {
	entry := createLogEntryWithMetadataValues(map[string]*structpb.Value{})
	entry.CommonProperties.StreamId = ""
	entry.Request.RequestId = "envoy-req-1"

	event := NewAnalytics(&config.Config{}).prepareAnalyticEvent(entry)

	assert.Equal(t, "envoy-req-1", event.MetaInfo.CorrelationID)
}
