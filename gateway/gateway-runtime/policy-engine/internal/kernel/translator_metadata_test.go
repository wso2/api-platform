/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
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

package kernel

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
)

func TestBuildDynamicMetadata(t *testing.T) {
	path := "/v1/orders"
	method := "POST"
	host := "api.example.com"

	t.Run("empty returns nil", func(t *testing.T) {
		assert.Nil(t, buildDynamicMetadata(nil, nil, nil))
		assert.Nil(t, buildDynamicMetadata(nil, &RequestMutations{}, map[string]map[string]interface{}{}))
	})

	t.Run("analytics only", func(t *testing.T) {
		as := &structpb.Struct{Fields: map[string]*structpb.Value{
			"apiName": structpb.NewStringValue("orders"),
		}}
		got := buildDynamicMetadata(as, nil, nil)
		require.NotNil(t, got)
		require.Len(t, got.Fields, 1)
		ns := got.Fields[constants.ExtProcFilterName].GetStructValue()
		require.NotNil(t, ns)
		require.Len(t, ns.Fields, 1)
		assert.Equal(t, "orders", ns.Fields["analytics_data"].GetStructValue().Fields["apiName"].GetStringValue())
	})

	t.Run("mutations only", func(t *testing.T) {
		got := buildDynamicMetadata(nil, &RequestMutations{
			Path:   &path,
			Method: &method,
			Host:   &host,
		}, nil)
		require.NotNil(t, got)
		require.Len(t, got.Fields, 1)
		ns := got.Fields[constants.ExtProcFilterName].GetStructValue()
		require.NotNil(t, ns)
		assert.Equal(t, path, ns.Fields["path"].GetStringValue())
		assert.Equal(t, method, ns.Fields["method"].GetStringValue())
		assert.Equal(t, host, ns.Fields["host"].GetStringValue())
	})

	t.Run("analytics and extra metadata preserves reserved keys", func(t *testing.T) {
		as := &structpb.Struct{Fields: map[string]*structpb.Value{
			"apiName": structpb.NewStringValue("orders"),
		}}
		extra := map[string]map[string]interface{}{
			constants.ExtProcFilterName: {
				"analytics_data":              "overwrite-attempt",
				analytics.CorrelationTokenKey: "overwrite-token",
				"path":                        "/evil",
				"method":                      "DELETE",
				"host":                        "evil.example.com",
				"custom_policy_key":           "allowed-value",
			},
			"custom.namespace": {
				"flag": true,
			},
		}
		got := buildDynamicMetadata(as, &RequestMutations{Path: &path}, extra)
		require.NotNil(t, got)
		require.Len(t, got.Fields, 2)

		ns := got.Fields[constants.ExtProcFilterName].GetStructValue()
		require.NotNil(t, ns)
		assert.Equal(t, "orders", ns.Fields["analytics_data"].GetStructValue().Fields["apiName"].GetStringValue())
		assert.Equal(t, path, ns.Fields["path"].GetStringValue())
		assert.NotContains(t, ns.Fields, analytics.CorrelationTokenKey)
		assert.NotContains(t, ns.Fields, "method")
		assert.NotContains(t, ns.Fields, "host")
		assert.Equal(t, "allowed-value", ns.Fields["custom_policy_key"].GetStringValue())

		customNS := got.Fields["custom.namespace"].GetStructValue()
		require.NotNil(t, customNS)
		assert.True(t, customNS.Fields["flag"].GetBoolValue())
	})

	t.Run("extra with only nil or invalid entries returns nil", func(t *testing.T) {
		extra := map[string]map[string]interface{}{
			"nil.ns":     nil,
			"invalid.ns": {"bad": func() {}},
		}
		assert.Nil(t, buildDynamicMetadata(nil, nil, extra))
	})
}

func BenchmarkBuildDynamicMetadata(b *testing.B) {
	as := &structpb.Struct{Fields: map[string]*structpb.Value{
		"apiName": structpb.NewStringValue("orders"),
	}}
	path := "/v1/orders"
	method := "POST"
	muts := &RequestMutations{Path: &path, Method: &method}
	extra := map[string]map[string]interface{}{
		"custom.namespace": {"k": "v"},
	}

	b.Run("Empty", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = buildDynamicMetadata(nil, nil, nil)
		}
	})
	b.Run("AnalyticsOnly", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = buildDynamicMetadata(as, nil, nil)
		}
	})
	b.Run("AnalyticsAndMutations", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = buildDynamicMetadata(as, muts, nil)
		}
	})
	b.Run("WithExtraNamespace", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = buildDynamicMetadata(as, muts, extra)
		}
	})
}
