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

package xds

import (
	"testing"

	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	grpc_accesslogv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/access_loggers/grpc/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// TestCreateRouteFromRDC_PolicyEngineBypass checks the Envoy side of the bypass: a route
// that needs nothing from the policy engine gets ext_proc and Lua disabled per route,
// only while router.policy_engine.enable_empty_chain_bypass is on, and a route that picked
// its upstream through the cluster header names its default cluster instead. Which routes
// need the engine is covered by the RouteNeedsPolicyEngine tests in pkg/models and
// pkg/transform.
func TestCreateRouteFromRDC_PolicyEngineBypass(t *testing.T) {
	const routeKey = "GET|/api/v1.0/items|"
	withPolicy := &models.PolicyChain{Policies: []models.Policy{{Name: "set-headers", Version: "v1"}}}

	tests := []struct {
		name          string
		bypassOn      bool
		chain         *models.PolicyChain
		clusterHeader bool
		wantDisabled  bool
	}{
		{name: "empty chain, bypass on", bypassOn: true, chain: &models.PolicyChain{}, wantDisabled: true},
		{name: "empty chain, bypass off", bypassOn: false, chain: &models.PolicyChain{}, wantDisabled: false},
		{name: "chain with a policy, bypass on", bypassOn: true, chain: withPolicy, wantDisabled: false},
		{name: "cluster header, empty chain, bypass on", bypassOn: true, chain: &models.PolicyChain{}, clusterHeader: true, wantDisabled: true},
		{name: "cluster header, empty chain, bypass off", bypassOn: false, chain: &models.PolicyChain{}, clusterHeader: true, wantDisabled: false},
		{name: "cluster header, chain with a policy, bypass on", bypassOn: true, chain: withPolicy, clusterHeader: true, wantDisabled: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			routerCfg := testRouterConfig()
			routerCfg.PolicyEngine.EnableEmptyChainBypass = tt.bypassOn
			translator, err := NewTranslator(createTestLogger(), routerCfg, nil, testConfig())
			require.NoError(t, err)

			rdc := &models.RuntimeDeployConfig{
				Metadata:            models.Metadata{Kind: string(models.KindRestApi)},
				PolicyChainResolver: models.RouteKeyResolverName,
				PolicyChains:        map[string]*models.PolicyChain{routeKey: tt.chain},
				UpstreamClusters: map[string]*models.UpstreamCluster{
					"main": {Endpoints: []models.Endpoint{{Host: "echo", Port: 80}}},
				},
			}
			rdcRoute := &models.Route{
				Method:        "GET",
				Path:          "/api/v1.0/items",
				OperationPath: "/items",
				Upstream:      models.RouteUpstream{ClusterKey: "main"},
			}
			if tt.clusterHeader {
				rdcRoute.Upstream.UseClusterHeader = true
				rdcRoute.Upstream.DefaultCluster = "main"
			}

			r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
			require.NotNil(t, r)
			perFilter := r.GetTypedPerFilterConfig()

			if tt.clusterHeader {
				// The header is stripped either way: a client must not steer the request
				// through it, whether or not the engine runs.
				assert.Contains(t, r.GetRequestHeadersToRemove(), constants.TargetUpstreamHeader)
				if tt.wantDisabled {
					assert.Equal(t, "main", r.GetRoute().GetCluster(), "bypassed route names the default cluster")
					assert.Empty(t, r.GetRoute().GetClusterHeader())
				} else {
					assert.Equal(t, constants.TargetUpstreamHeader, r.GetRoute().GetClusterHeader(), "the engine still picks the upstream")
					assert.Empty(t, r.GetRoute().GetCluster())
				}
			}

			if !tt.wantDisabled {
				assert.NotContains(t, perFilter, constants.ExtProcFilterName, "ext_proc must stay on")
				assert.NotContains(t, perFilter, constants.LuaFilterName, "lua must stay on")
				return
			}

			assertFilterDisabledOnRoute(t, r, constants.ExtProcFilterName)
			assertFilterDisabledOnRoute(t, r, constants.LuaFilterName)
		})
	}
}

// assertFilterDisabledOnRoute checks that r turns the named HTTP filter off with Envoy's
// generic per-route FilterConfig, so Envoy never creates the filter for the route's
// requests. A filter-specific override such as ExtProcPerRoute{disabled} would leave Envoy
// creating the filter on every request, only for it to step aside.
func assertFilterDisabledOnRoute(t *testing.T, r *route.Route, filterName string) {
	t.Helper()
	cfg, ok := r.GetTypedPerFilterConfig()[filterName]
	require.True(t, ok, "route %q has no per-route config for %s", r.GetName(), filterName)
	filterCfg := &route.FilterConfig{}
	require.NoError(t, cfg.UnmarshalTo(filterCfg),
		"route %q must turn %s off with a route FilterConfig, not the filter's own override", r.GetName(), filterName)
	assert.True(t, filterCfg.GetDisabled(), "route %q must disable %s", r.GetName(), filterName)
}

// The per-route override must name the Lua filter exactly as the listener does, or Envoy
// would apply it to nothing.
func TestLuaFilterNameMatchesListenerFilter(t *testing.T) {
	translator, err := NewTranslator(createTestLogger(), testRouterConfig(), nil, testConfig())
	require.NoError(t, err)
	luaFilter, err := translator.createLuaFilter()
	require.NoError(t, err)
	assert.Equal(t, constants.LuaFilterName, luaFilter.GetName())
}

func TestCreateRouteFromRDC_AnalyticsOnlyRestBypass(t *testing.T) {
	const routeKey = "GET|/api/v1.0/items|"
	cond := "request.method == 'GET'"

	baseAnalyticsChain := func() *models.PolicyChain {
		p := models.Policy{
			Name:    constants.ANALYTICS_SYSTEM_POLICY_NAME,
			Version: "v1",
			Params: map[string]interface{}{
				"request_headers":  false,
				"response_headers": false,
				"request_body":     false,
				"response_body":    false,
			},
		}
		return &models.PolicyChain{
			Policies:      []models.Policy{p},
			FaultPolicies: []models.Policy{p},
		}
	}

	baseCfg := func() (*config.RouterConfig, *config.Config) {
		routerCfg := testRouterConfig()
		routerCfg.PolicyEngine.EnableEmptyChainBypass = true
		routerCfg.PolicyEngine.Mode = "uds"
		cfg := testConfig()
		cfg.Analytics.Enabled = true
		cfg.Collector.Server = config.GRPCEventServerConfig{
			Mode:                "uds",
			BufferFlushInterval: 1000,
			BufferSizeBytes:     16384,
			GRPCRequestTimeout:  5000,
		}
		return routerCfg, cfg
	}

	baseRDC := func(chain *models.PolicyChain) *models.RuntimeDeployConfig {
		return &models.RuntimeDeployConfig{
			Metadata:            models.Metadata{Kind: string(models.KindRestApi)},
			PolicyChainResolver: models.RouteKeyResolverName,
			PolicyChains:        map[string]*models.PolicyChain{routeKey: chain},
			UpstreamClusters: map[string]*models.UpstreamCluster{
				"main": {Endpoints: []models.Endpoint{{Host: "echo", Port: 80}}},
			},
		}
	}

	baseRoute := func() *models.Route {
		return &models.Route{
			Method:        "GET",
			Path:          "/api/v1.0/items",
			OperationPath: "/items",
			Upstream:      models.RouteUpstream{ClusterKey: "main"},
		}
	}

	tests := []struct {
		name         string
		mutate       func(routerCfg *config.RouterConfig, cfg *config.Config, rdc *models.RuntimeDeployConfig, rt *models.Route)
		wantDisabled bool
	}{
		{
			name:         "analytics-only RestApi bypasses ext_proc and lua",
			mutate:       func(*config.RouterConfig, *config.Config, *models.RuntimeDeployConfig, *models.Route) {},
			wantDisabled: true,
		},
		{
			name: "cluster header pins default cluster when bypassed",
			mutate: func(_ *config.RouterConfig, _ *config.Config, _ *models.RuntimeDeployConfig, rt *models.Route) {
				rt.Upstream.UseClusterHeader = true
				rt.Upstream.DefaultCluster = "main"
			},
			wantDisabled: true,
		},
		{
			name: "bypass flag off keeps engine enabled",
			mutate: func(rc *config.RouterConfig, _ *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				rc.PolicyEngine.EnableEmptyChainBypass = false
			},
		},
		{
			name: "tracing enabled keeps engine enabled",
			mutate: func(_ *config.RouterConfig, cfg *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				cfg.TracingConfig.Enabled = true
			},
		},
		{
			name: "collector request_headers enabled keeps engine enabled",
			mutate: func(_ *config.RouterConfig, cfg *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				cfg.Collector.RequestHeaders = true
			},
		},
		{
			name: "collector response_headers enabled keeps engine enabled",
			mutate: func(_ *config.RouterConfig, cfg *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				cfg.Collector.ResponseHeaders = true
			},
		},
		{
			name: "collector request_body enabled keeps engine enabled",
			mutate: func(_ *config.RouterConfig, cfg *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				cfg.Collector.RequestBody = true
			},
		},
		{
			name: "collector response_body enabled keeps engine enabled",
			mutate: func(_ *config.RouterConfig, cfg *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				cfg.Collector.ResponseBody = true
			},
		},
		{
			name: "router policy_engine tcp mode keeps engine enabled",
			mutate: func(rc *config.RouterConfig, _ *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				rc.PolicyEngine.Mode = "tcp"
			},
		},
		{
			name: "collector server tcp mode keeps engine enabled",
			mutate: func(_ *config.RouterConfig, cfg *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				cfg.Collector.Server.Mode = "tcp"
			},
		},
		{
			name: "policy_engine server tcp mode keeps engine enabled",
			mutate: func(_ *config.RouterConfig, cfg *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				cfg.PolicyEngine = map[string]interface{}{"server": map[string]interface{}{"mode": "tcp"}}
			},
		},
		{
			name: "correlation store off keeps engine enabled",
			mutate: func(_ *config.RouterConfig, cfg *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				cfg.Collector.CorrelationStore.Mode = "off"
			},
		},
		{
			name: "handle_upstream_faults enabled keeps engine enabled",
			mutate: func(_ *config.RouterConfig, cfg *config.Config, _ *models.RuntimeDeployConfig, _ *models.Route) {
				cfg.PolicyEngine = map[string]interface{}{"fault_policies": map[string]interface{}{"handle_upstream_faults": true}}
			},
		},
		{
			name: "non-RestApi LlmProvider keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, rdc *models.RuntimeDeployConfig, _ *models.Route) {
				rdc.Metadata.Kind = string(models.KindLlmProvider)
			},
		},
		{
			name: "non-RestApi Mcp keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, rdc *models.RuntimeDeployConfig, _ *models.Route) {
				rdc.Metadata.Kind = string(models.KindMcp)
			},
		},
		{
			name: "non-RestApi Agent keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, rdc *models.RuntimeDeployConfig, _ *models.Route) {
				rdc.Metadata.Kind = string(models.KindAgent)
			},
		},
		{
			name: "non-RestApi GraphQLApi keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, rdc *models.RuntimeDeployConfig, _ *models.Route) {
				rdc.Metadata.Kind = string(models.KindGraphQLApi)
			},
		},
		{
			name: "non-direct resolver keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, rdc *models.RuntimeDeployConfig, _ *models.Route) {
				rdc.PolicyChainResolver = "mcp"
			},
		},
		{
			name: "chain with set-headers keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, rdc *models.RuntimeDeployConfig, _ *models.Route) {
				rdc.PolicyChains[routeKey].Policies = append(rdc.PolicyChains[routeKey].Policies, models.Policy{Name: "set-headers", Version: "v1"})
			},
		},
		{
			name: "chain with non-analytics fault policy keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, rdc *models.RuntimeDeployConfig, _ *models.Route) {
				rdc.PolicyChains[routeKey].FaultPolicies = append(rdc.PolicyChains[routeKey].FaultPolicies, models.Policy{Name: "custom-fault", Version: "v1"})
			},
		},
		{
			name: "conditional analytics policy keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, rdc *models.RuntimeDeployConfig, _ *models.Route) {
				rdc.PolicyChains[routeKey].Policies[0].ExecutionCondition = &cond
			},
		},
		{
			name: "analytics policy param request_headers true keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, rdc *models.RuntimeDeployConfig, _ *models.Route) {
				rdc.PolicyChains[routeKey].Policies[0].Params["request_headers"] = true
			},
		},
		{
			name: "error format keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, _ *models.RuntimeDeployConfig, rt *models.Route) {
				rt.ErrorFormat = "openai"
			},
		},
		{
			name: "cluster header without default cluster keeps engine enabled",
			mutate: func(_ *config.RouterConfig, _ *config.Config, _ *models.RuntimeDeployConfig, rt *models.Route) {
				rt.Upstream.UseClusterHeader = true
				rt.Upstream.DefaultCluster = ""
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			routerCfg, cfg := baseCfg()
			rdc := baseRDC(baseAnalyticsChain())
			rt := baseRoute()
			tt.mutate(routerCfg, cfg, rdc, rt)

			translator, err := NewTranslator(createTestLogger(), routerCfg, nil, cfg)
			require.NoError(t, err)
			r := translator.createRouteFromRDC(routeKey, rt, rdc)
			require.NotNil(t, r)

			if tt.wantDisabled {
				assertFilterDisabledOnRoute(t, r, constants.ExtProcFilterName)
				assertFilterDisabledOnRoute(t, r, constants.LuaFilterName)
				if rt.Upstream.UseClusterHeader {
					assert.Equal(t, "main", r.GetRoute().GetCluster())
				}
			} else {
				assert.NotContains(t, r.GetTypedPerFilterConfig(), constants.ExtProcFilterName)
				assert.NotContains(t, r.GetTypedPerFilterConfig(), constants.LuaFilterName)
			}
		})
	}
}

func TestTranslator_CreateGRPCAccessLog_LogsAnalyticsRequestHeaders(t *testing.T) {
	routerCfg := testRouterConfig()
	cfg := testConfig()
	cfg.Collector.Server = config.GRPCEventServerConfig{
		Mode:                "uds",
		BufferFlushInterval: 1000,
		BufferSizeBytes:     16384,
		GRPCRequestTimeout:  5000,
	}
	translator, err := NewTranslator(createTestLogger(), routerCfg, nil, cfg)
	require.NoError(t, err)

	accessLog, err := translator.createGRPCAccessLog()
	require.NoError(t, err)
	grpcCfg := &grpc_accesslogv3.HttpGrpcAccessLogConfig{}
	require.NoError(t, accessLog.GetTypedConfig().UnmarshalTo(grpcCfg))

	assert.Equal(t, []string{
		"x-wso2-application-id",
		"x-wso2-application-name",
		"x-wso2-internal-loopback",
	}, grpcCfg.GetAdditionalRequestHeadersToLog())
	assert.Equal(t, []string{"content-type"}, grpcCfg.GetAdditionalResponseHeadersToLog())
}
