/*
 * Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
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
	"bytes"
	"log/slog"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	v3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
)

// The debug level can be switched on in a running engine, and an access log entry holds the
// request's URL, headers, payloads and who sent it.
func TestPrepareAnalyticEvent_LogsNoValues(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	metadata, err := structpb.NewStruct(map[string]interface{}{
		"analytics_data": map[string]interface{}{
			RequestHeadersKey: `{"authorization":"Bearer s3cret"}`,
			UserIDMetadataKey: "s3cret-user",
		},
	})
	require.NoError(t, err)
	event := NewAnalytics(&config.Config{}).prepareAnalyticEvent(&v3.HTTPAccessLogEntry{
		CommonProperties: &v3.AccessLogCommon{
			RouteName: "orders-route",
			Metadata:  &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{constants.ExtProcFilterName: metadata}},
		},
		Request:  &v3.HTTPRequestProperties{RequestId: "request-1", Path: "/orders?key=s3cret"},
		Response: &v3.HTTPResponseProperties{},
	})
	require.NotNil(t, event)

	for _, readable := range []string{"request-1", "orders-route", RequestHeadersKey, UserIDMetadataKey} {
		assert.Contains(t, log.String(), readable)
	}
	assert.NotContains(t, log.String(), "s3cret")
}
