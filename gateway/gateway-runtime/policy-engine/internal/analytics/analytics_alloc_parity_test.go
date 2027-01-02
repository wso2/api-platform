/*
 *  Copyright (c) 2027, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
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
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	v3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestPrepareAnalyticEvent_NilFilterMetadata(t *testing.T) {
	a := &Analytics{cfg: &config.Config{}}
	entry := &v3.HTTPAccessLogEntry{
		CommonProperties: &v3.AccessLogCommon{
			StreamId: "stream-empty",
		},
		Request: &v3.HTTPRequestProperties{
			RequestMethod: corev3.RequestMethod_GET,
			Path:          "/items?foo=bar",
			OriginalPath:  "/items",
		},
		Response: &v3.HTTPResponseProperties{
			ResponseCode: wrapperspb.UInt32(200),
		},
	}

	ev := a.prepareAnalyticEvent(entry)
	require.NotNil(t, ev)
	assert.Nil(t, ev.Latencies)
	assert.Nil(t, ev.TrafficLogLatencies)
	assert.Equal(t, "stream-empty", ev.MetaInfo.CorrelationID)
	assert.Equal(t, 200, ev.ProxyResponseCode)
	assert.Equal(t, "", ev.ErrorType)
	assert.Nil(t, ev.Error)
}

func TestPrepareAnalyticEvent_GuardrailAndFaultTypedMetadata(t *testing.T) {
	a := &Analytics{cfg: &config.Config{}}

	t.Run("bool guardrail hit and float64 fault fields", func(t *testing.T) {
		entry := &v3.HTTPAccessLogEntry{
			CommonProperties: &v3.AccessLogCommon{
				Metadata: &corev3.Metadata{
					FilterMetadata: map[string]*structpb.Struct{
						constants.ExtProcFilterName: {
							Fields: map[string]*structpb.Value{
								"analytics_data": structpb.NewStructValue(&structpb.Struct{
									Fields: map[string]*structpb.Value{
										constants.GuardrailHitMetadataKey:  structpb.NewBoolValue(true),
										constants.GuardrailNameMetadataKey: structpb.NewStringValue("pii-check"),
										dto.PropKeyFaultCode:               structpb.NewStringValue("900501"),
										dto.PropKeyFaultType:               structpb.NewStringValue("guardrail"),
										dto.PropKeyFaultOriginalStatus:     structpb.NewNumberValue(200),
										dto.PropKeyFaultJSONRPCCode:        structpb.NewNumberValue(-32001),
									},
								}),
							},
						},
					},
				},
			},
			Request: &v3.HTTPRequestProperties{
				RequestMethod: corev3.RequestMethod_POST,
				Path:          "/chat",
				OriginalPath:  "/chat",
			},
			Response: &v3.HTTPResponseProperties{
				ResponseCode: wrapperspb.UInt32(446),
			},
		}

		ev := a.prepareAnalyticEvent(entry)
		require.NotNil(t, ev)
		assert.Equal(t, true, ev.Properties[constants.GuardrailHitMetadataKey])
		assert.Equal(t, "pii-check", ev.Properties[constants.GuardrailNameMetadataKey])
		require.NotNil(t, ev.Error)
		assert.Equal(t, 900501, ev.Error.Wso2ErrorCode)
		assert.Equal(t, 200, ev.Error.OriginalStatus)
		assert.Equal(t, -32001, ev.Error.JSONRPCCode)
	})

	t.Run("string guardrail hit parsed as bool", func(t *testing.T) {
		entry := &v3.HTTPAccessLogEntry{
			CommonProperties: &v3.AccessLogCommon{
				Metadata: &corev3.Metadata{
					FilterMetadata: map[string]*structpb.Struct{
						constants.ExtProcFilterName: {
							Fields: map[string]*structpb.Value{
								constants.GuardrailHitMetadataKey: structpb.NewStringValue("true"),
							},
						},
					},
				},
			},
			Request:  &v3.HTTPRequestProperties{RequestMethod: corev3.RequestMethod_GET, Path: "/a", OriginalPath: "/a"},
			Response: &v3.HTTPResponseProperties{ResponseCode: wrapperspb.UInt32(200)},
		}

		ev := a.prepareAnalyticEvent(entry)
		assert.Equal(t, true, ev.Properties[constants.GuardrailHitMetadataKey])
	})
}

func TestClassifyFault_NilResponseFlagsHealthy200(t *testing.T) {
	entry := &v3.HTTPAccessLogEntry{
		CommonProperties: &v3.AccessLogCommon{},
		Response: &v3.HTTPResponseProperties{
			ResponseCode: wrapperspb.UInt32(200),
		},
	}
	assert.Equal(t, faultClassification{}, classifyFault(entry))
}
