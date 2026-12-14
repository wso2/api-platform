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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// TestTranslator_RouteExtProcBypass verifies that a route whose effective policy
// chain is empty gets the policy-engine ext_proc filter disabled per route, and
// that every other route keeps it.
func TestTranslator_RouteExtProcBypass(t *testing.T) {
	translator, err := NewTranslator(createTestLogger(), testRouterConfig(), nil, testConfig())
	require.NoError(t, err)
	const routeKey = "GET|/api/v1.0/items|"

	withPolicy := &models.PolicyChain{Policies: []models.Policy{{Name: "set-headers", Version: "v1"}}}

	tests := []struct {
		name             string
		resolver         string
		chains           map[string]*models.PolicyChain
		useClusterHeader bool
		wantDisabled     bool
	}{
		{name: "no chain entry", resolver: "route-key", chains: map[string]*models.PolicyChain{}, wantDisabled: true},
		{name: "empty chain", resolver: "route-key", chains: map[string]*models.PolicyChain{routeKey: {}}, wantDisabled: true},
		{name: "chain with a policy", resolver: "route-key", chains: map[string]*models.PolicyChain{routeKey: withPolicy}, wantDisabled: false},
		{name: "empty chain but upstream picked via cluster header", resolver: "route-key", chains: map[string]*models.PolicyChain{routeKey: {}}, useClusterHeader: true, wantDisabled: false},
		{name: "empty chain with another resolver", resolver: "mcp-tool", chains: map[string]*models.PolicyChain{routeKey: {}}, wantDisabled: false},
		{name: "empty chain with no resolver set", resolver: "", chains: map[string]*models.PolicyChain{routeKey: {}}, wantDisabled: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rdc := &models.RuntimeDeployConfig{
				PolicyChainResolver: tt.resolver,
				PolicyChains:        tt.chains,
				UpstreamClusters: map[string]*models.UpstreamCluster{
					"main": {Endpoints: []models.Endpoint{{Host: "echo", Port: 80}}},
				},
			}
			rdcRoute := &models.Route{
				Method:        "GET",
				Path:          "/api/v1.0/items",
				OperationPath: "/items",
				Upstream: models.RouteUpstream{
					ClusterKey:       "main",
					UseClusterHeader: tt.useClusterHeader,
					DefaultCluster:   "main",
				},
			}

			r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
			require.NotNil(t, r)

			cfg, ok := r.GetTypedPerFilterConfig()[constants.ExtProcFilterName]
			if !tt.wantDisabled {
				assert.False(t, ok, "ext_proc must stay enabled on this route")
				return
			}
			require.True(t, ok, "expected a per-route ext_proc override")
			perRoute := &extproc.ExtProcPerRoute{}
			require.NoError(t, cfg.UnmarshalTo(perRoute))
			assert.True(t, perRoute.GetDisabled(), "ext_proc should be disabled for a route with no policies")
		})
	}
}
