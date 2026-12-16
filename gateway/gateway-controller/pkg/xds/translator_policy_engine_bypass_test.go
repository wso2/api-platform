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

	extproc "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_proc/v3"
	luav3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/lua/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// TestCreateRouteFromRDC_PolicyEngineBypass checks the Envoy side of the bypass: a route
// that needs nothing from the policy engine gets ext_proc and Lua turned off per route,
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

			require.Contains(t, perFilter, constants.ExtProcFilterName)
			extProcOverride := &extproc.ExtProcPerRoute{}
			require.NoError(t, perFilter[constants.ExtProcFilterName].UnmarshalTo(extProcOverride))
			assert.True(t, extProcOverride.GetDisabled(), "ext_proc must be disabled on the route")

			require.Contains(t, perFilter, constants.LuaFilterName)
			luaOverride := &luav3.LuaPerRoute{}
			require.NoError(t, perFilter[constants.LuaFilterName].UnmarshalTo(luaOverride))
			assert.True(t, luaOverride.GetDisabled(), "lua must be disabled on the route")
		})
	}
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
