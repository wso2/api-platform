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

package analytics

import (
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	v3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
)

type stubRouteMetadataLookup struct {
	routes map[string]RouteStaticMetadata
}

func (s stubRouteMetadataLookup) LookupRouteStaticMetadata(routeName string) (RouteStaticMetadata, bool) {
	meta, ok := s.routes[routeName]
	return meta, ok
}

func baseParityLogEntry(routeName string, startTime time.Time) *v3.HTTPAccessLogEntry {
	return &v3.HTTPAccessLogEntry{
		CommonProperties: &v3.AccessLogCommon{
			RouteName: routeName,
			StreamId:  "stream-123",
			StartTime: timestamppb.New(startTime),
			DownstreamRemoteAddress: &corev3.Address{
				Address: &corev3.Address_SocketAddress{
					SocketAddress: &corev3.SocketAddress{Address: "10.0.0.10"},
				},
			},
			DownstreamDirectRemoteAddress: &corev3.Address{
				Address: &corev3.Address_SocketAddress{
					SocketAddress: &corev3.SocketAddress{Address: "10.0.0.10"},
				},
			},
			TimeToLastRxByte:            durationpb.New(1 * time.Millisecond),
			TimeToFirstUpstreamTxByte:   durationpb.New(2 * time.Millisecond),
			TimeToLastUpstreamTxByte:    durationpb.New(3 * time.Millisecond),
			TimeToFirstUpstreamRxByte:   durationpb.New(6 * time.Millisecond),
			TimeToLastUpstreamRxByte:    durationpb.New(7 * time.Millisecond),
			TimeToFirstDownstreamTxByte: durationpb.New(8 * time.Millisecond),
			TimeToLastDownstreamTxByte:  durationpb.New(9 * time.Millisecond),
		},
		Request: &v3.HTTPRequestProperties{
			RequestMethod:    corev3.RequestMethod_GET,
			Authority:        "gateway.local",
			Path:             "/orders/42?debug=1",
			OriginalPath:     "/api/1.0/orders/42?debug=1",
			UserAgent:        "parity-agent/1.0",
			RequestBodyBytes: 0,
		},
		Response: &v3.HTTPResponseProperties{
			ResponseCode:        wrapperspb.UInt32(200),
			ResponseCodeDetails: "via_upstream",
			ResponseBodyBytes:   128,
		},
	}
}

func TestPrepareAnalyticEvent_RouteMetadataAndHeaderFallbackParity(t *testing.T) {
	const routeName = "GET|/api/1.0/orders/{id}|*"
	startTime := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)

	full := baseParityLogEntry(routeName, startTime)
	analyticsStruct, err := structpb.NewStruct(map[string]any{
		APIIDKey:                 "api-uuid-1",
		APINameKey:               "OrdersAPI",
		APIVersionKey:            "v1.0",
		APIContextKey:            "/api/1.0",
		dto.PropKeyOperationPath: "/orders/{id}",
		APITypeKey:               "RestApi",
		ProjectIDKey:             "proj-1",
		AppIDKey:                 "app-42",
		AppNameKey:               "MobileApp",
		"response_content_type":  "application/json",
	})
	require.NoError(t, err)
	full.CommonProperties.Metadata = &corev3.Metadata{
		FilterMetadata: map[string]*structpb.Struct{
			constants.ExtProcFilterName: {
				Fields: map[string]*structpb.Value{
					"analytics_data": structpb.NewStructValue(analyticsStruct),
				},
			},
		},
	}

	bypassed := baseParityLogEntry(routeName, startTime)
	bypassed.Request.RequestHeaders = map[string]string{
		AppIDKey:   "app-42",
		AppNameKey: "MobileApp",
	}
	bypassed.Response.ResponseHeaders = map[string]string{
		"content-type": "application/json",
	}

	fullAnalytics := NewAnalytics(&config.Config{})
	fullEvent := fullAnalytics.prepareAnalyticEvent(full)

	bypassedAnalytics := NewAnalytics(&config.Config{})
	bypassedAnalytics.SetRouteMetadataLookup(stubRouteMetadataLookup{
		routes: map[string]RouteStaticMetadata{
			routeName: {
				APIID:         "api-uuid-1",
				APIName:       "OrdersAPI",
				APIVersion:    "v1.0",
				APIContext:    "/api/1.0",
				OperationPath: "/orders/{id}",
				APIKind:       "RestApi",
				ProjectID:     "proj-1",
			},
		},
	})
	bypassedEvent := bypassedAnalytics.prepareAnalyticEvent(bypassed)

	assert.Equal(t, fullEvent, bypassedEvent)
}

func TestPrepareAnalyticEvent_FilterMetadataTakesPrecedence(t *testing.T) {
	const routeName = "GET|/api/1.0/orders|*"
	startTime := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)

	entry := baseParityLogEntry(routeName, startTime)
	entry.Request.RequestHeaders = map[string]string{
		AppIDKey:   "header-app-id",
		AppNameKey: "header-app-name",
	}
	analyticsStruct, err := structpb.NewStruct(map[string]any{
		APINameKey: "FilterOrdersAPI",
		AppIDKey:   "filter-app-id",
	})
	require.NoError(t, err)
	entry.CommonProperties.Metadata = &corev3.Metadata{
		FilterMetadata: map[string]*structpb.Struct{
			constants.ExtProcFilterName: {
				Fields: map[string]*structpb.Value{
					"analytics_data": structpb.NewStructValue(analyticsStruct),
				},
			},
		},
	}

	a := NewAnalytics(&config.Config{})
	a.SetRouteMetadataLookup(stubRouteMetadataLookup{
		routes: map[string]RouteStaticMetadata{
			routeName: {
				APIID:   "api-id-lookup",
				APIName: "LookupOrdersAPI",
			},
		},
	})

	event := a.prepareAnalyticEvent(entry)
	assert.Equal(t, "FilterOrdersAPI", event.API.APIName)
	assert.Equal(t, "api-id-lookup", event.API.APIID)
	assert.Equal(t, "filter-app-id", event.Application.ApplicationID)
	assert.Equal(t, "header-app-name", event.Application.ApplicationName)
}

func TestPrepareAnalyticEvent_InternalLoopbackHeaderFallback(t *testing.T) {
	const routeName = "POST|/provider/chat|*"
	entry := baseParityLogEntry(routeName, time.Now().UTC())
	entry.CommonProperties.DownstreamDirectRemoteAddress = &corev3.Address{
		Address: &corev3.Address_SocketAddress{
			SocketAddress: &corev3.SocketAddress{Address: "127.0.0.1"},
		},
	}
	entry.Request.RequestHeaders = map[string]string{
		InternalLoopbackMetadataKey: "1",
	}

	a := NewAnalytics(&config.Config{})
	a.SetRouteMetadataLookup(stubRouteMetadataLookup{
		routes: map[string]RouteStaticMetadata{
			routeName: {APIKind: "LlmProvider"},
		},
	})

	event := a.prepareAnalyticEvent(entry)
	assert.Equal(t, true, event.Properties[PropInternalLoopbackProvider])
}

func TestPrepareAnalyticEvent_NoRouteAndNilLookupUnchanged(t *testing.T) {
	entry := baseParityLogEntry("", time.Now().UTC())
	a := NewAnalytics(&config.Config{})
	event := a.prepareAnalyticEvent(entry)
	require.NotNil(t, event)
	assert.Empty(t, event.API.APIID)

	entryUnknown := baseParityLogEntry("GET|/unknown|*", time.Now().UTC())
	a.SetRouteMetadataLookup(stubRouteMetadataLookup{routes: map[string]RouteStaticMetadata{}})
	eventUnknown := a.prepareAnalyticEvent(entryUnknown)
	require.NotNil(t, eventUnknown)
	assert.Empty(t, eventUnknown.API.APIID)
}
