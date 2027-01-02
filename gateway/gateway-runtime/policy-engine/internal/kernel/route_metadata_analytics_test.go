/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package kernel

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/correlation"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

func testRouteMetadataExecCtx(k *Kernel, store *correlation.Store, routeKey string, sc *policy.SharedContext) *PolicyExecutionContext {
	server := NewExternalProcessorServer(k, executor.NewChainExecutor(nil, nil, nil), config.TracingConfig{}, "", testMaxDecompressedBytes, testMaxDecompressedBytes, store)
	ec := newPolicyExecutionContext(server, routeKey, &registry.PolicyChain{})
	ec.sharedCtx = sc
	return ec
}

func TestBuildAnalyticsStruct_OmitsStaticRouteMetadataWhenInProcess(t *testing.T) {
	const routeKey = "GET|/api/1.0/orders|*"
	k := NewKernel()
	k.ApplyWholeRouteConfigs(map[string]*RouteConfig{
		routeKey: {
			Metadata: RouteMetadata{
				APIId:         "api-1",
				APIName:       "Orders",
				APIVersion:    "v1.0",
				Context:       "/api/1.0",
				OperationPath: "/orders",
				APIKind:       "RestApi",
				ProjectID:     "proj-1",
			},
		},
	})
	store := correlation.NewStore(100, time.Minute, 4)

	sc := &policy.SharedContext{
		APIId:         "api-1",
		APIName:       "Orders",
		APIVersion:    "v1.0",
		APIContext:    "/api/1.0",
		OperationPath: "/orders",
		APIKind:       policy.APIKindRestApi,
		ProjectID:     "proj-1",
	}

	// Empty policy data -> empty analytics struct, nil DynamicMetadata.
	ec := testRouteMetadataExecCtx(k, store, routeKey, sc)
	st, err := buildAnalyticsStruct(map[string]any{}, ec)
	require.NoError(t, err)
	require.NotNil(t, st)
	assert.Empty(t, st.Fields)
	assert.Nil(t, buildDynamicMetadata(st, nil, nil))

	// Dynamic fields (policy metadata, ResolvedOperation, trace context) are still emitted.
	scResolved := *sc
	scResolved.ResolvedOperation = "SendMessage"
	ecResolved := testRouteMetadataExecCtx(k, store, routeKey, &scResolved)
	ecResolved.rootSpan = spanWithContext(t, 1)
	st2, err := buildAnalyticsStruct(map[string]any{"custom": "val"}, ecResolved)
	require.NoError(t, err)
	assert.Equal(t, "val", st2.Fields["custom"].GetStringValue())
	assert.Equal(t, "SendMessage", st2.Fields[ResolvedOperationKey].GetStringValue())
	assert.NotEmpty(t, st2.Fields[analytics.TraceIDKey].GetStringValue())
	assert.NotEmpty(t, st2.Fields[analytics.SpanIDKey].GetStringValue())
	for _, staticKey := range []string{APIIDKey, APINameKey, APIVersionKey, APIContextKey, OperationPathKey, APIKindKey, ProjectIDKey} {
		assert.NotContains(t, st2.Fields, staticKey)
	}
	assert.NotNil(t, buildDynamicMetadata(st2, nil, nil))
}

func TestBuildAnalyticsStruct_KeepsStaticRouteMetadataOnFallbackCases(t *testing.T) {
	const routeKey = "GET|/api/1.0/orders|*"
	k := NewKernel()
	k.ApplyWholeRouteConfigs(map[string]*RouteConfig{
		routeKey: {
			Metadata: RouteMetadata{
				APIId:         "api-1",
				APIName:       "Orders",
				APIVersion:    "v1.0",
				Context:       "/api/1.0",
				OperationPath: "/orders",
				APIKind:       "RestApi",
				ProjectID:     "proj-1",
			},
		},
	})
	matchingSC := func() *policy.SharedContext {
		return &policy.SharedContext{
			APIId:         "api-1",
			APIName:       "Orders",
			APIVersion:    "v1.0",
			APIContext:    "/api/1.0",
			OperationPath: "/orders",
			APIKind:       policy.APIKindRestApi,
			ProjectID:     "proj-1",
		}
	}

	t.Run("no correlation store", func(t *testing.T) {
		ec := testRouteMetadataExecCtx(k, nil, routeKey, matchingSC())
		st, err := buildAnalyticsStruct(map[string]any{}, ec)
		require.NoError(t, err)
		assert.Equal(t, "api-1", st.Fields[APIIDKey].GetStringValue())
		assert.Equal(t, "Orders", st.Fields[APINameKey].GetStringValue())
	})

	t.Run("missing route config", func(t *testing.T) {
		store := correlation.NewStore(100, time.Minute, 4)
		ec := testRouteMetadataExecCtx(k, store, "GET|/missing|*", matchingSC())
		st, err := buildAnalyticsStruct(map[string]any{}, ec)
		require.NoError(t, err)
		assert.Equal(t, "api-1", st.Fields[APIIDKey].GetStringValue())
	})

	t.Run("loopback hop", func(t *testing.T) {
		store := correlation.NewStore(100, time.Minute, 4)
		ec := testRouteMetadataExecCtx(k, store, routeKey, matchingSC())
		ec.analyticsMetadata[analyticsInternalLoopbackKey] = "true"
		st, err := buildAnalyticsStruct(map[string]any{}, ec)
		require.NoError(t, err)
		assert.Equal(t, "api-1", st.Fields[APIIDKey].GetStringValue())
	})

	t.Run("shared context differs from route config", func(t *testing.T) {
		store := correlation.NewStore(100, time.Minute, 4)
		sc := matchingSC()
		sc.OperationPath = "/orders/override"
		ec := testRouteMetadataExecCtx(k, store, routeKey, sc)
		st, err := buildAnalyticsStruct(map[string]any{}, ec)
		require.NoError(t, err)
		assert.Equal(t, "/orders/override", st.Fields[OperationPathKey].GetStringValue())
	})

	t.Run("policy explicitly supplies static key", func(t *testing.T) {
		store := correlation.NewStore(100, time.Minute, 4)
		ec := testRouteMetadataExecCtx(k, store, routeKey, matchingSC())
		st, err := buildAnalyticsStruct(map[string]any{APINameKey: "PolicyName"}, ec)
		require.NoError(t, err)
		assert.Equal(t, "api-1", st.Fields[APIIDKey].GetStringValue())
	})
}

func TestKernel_LookupRouteStaticMetadata_RetiredGraceRetention(t *testing.T) {
	const routeKey = "GET|/api/1.0/orders|*"
	k := NewKernel()
	k.ApplyWholeRouteConfigs(map[string]*RouteConfig{
		routeKey: {
			Metadata: RouteMetadata{
				APIId:   "api-1",
				APIName: "Orders",
			},
		},
	})

	meta, ok := k.LookupRouteStaticMetadata(routeKey)
	require.True(t, ok)
	assert.Equal(t, "api-1", meta.APIID)
	assert.Equal(t, "Orders", meta.APIName)

	// Remove route: retained within grace window.
	k.ApplyWholeRouteConfigs(map[string]*RouteConfig{})
	meta, ok = k.LookupRouteStaticMetadata(routeKey)
	require.True(t, ok)
	assert.Equal(t, "api-1", meta.APIID)

	// Expire retired entry and trigger prune via ApplyWholeRouteConfigs.
	k.mu.Lock()
	entry := k.retiredRouteMetadata[routeKey]
	entry.retiredAt = time.Now().Add(-retiredRouteMetadataTTL - time.Second)
	k.retiredRouteMetadata[routeKey] = entry
	k.mu.Unlock()

	k.ApplyWholeRouteConfigs(map[string]*RouteConfig{})
	_, ok = k.LookupRouteStaticMetadata(routeKey)
	assert.False(t, ok)

	// Re-deploy clears retired entry and serves updated metadata.
	k.ApplyWholeRouteConfigs(map[string]*RouteConfig{
		routeKey: {Metadata: RouteMetadata{APIId: "api-2", APIName: "OrdersV2"}},
	})
	k.ApplyWholeRouteConfigs(map[string]*RouteConfig{})
	meta, ok = k.LookupRouteStaticMetadata(routeKey)
	require.True(t, ok)
	assert.Equal(t, "api-2", meta.APIID)

	k.ApplyWholeRouteConfigs(map[string]*RouteConfig{
		routeKey: {Metadata: RouteMetadata{APIId: "api-3", APIName: "OrdersV3"}},
	})
	k.mu.RLock()
	_, inRetired := k.retiredRouteMetadata[routeKey]
	k.mu.RUnlock()
	assert.False(t, inRetired)
	meta, ok = k.LookupRouteStaticMetadata(routeKey)
	require.True(t, ok)
	assert.Equal(t, "api-3", meta.APIID)
}
