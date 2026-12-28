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

package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestRouteNeedsPolicyEngine covers each condition under which a route keeps the policy
// engine. Each case changes one thing from a route that needs nothing from the engine.
func TestRouteNeedsPolicyEngine(t *testing.T) {
	const routeKey = "GET|/api/v1.0/items|main.local"
	const composedKey = "main.local|mcp"

	withPolicy := &PolicyChain{Policies: []Policy{{Name: "set-headers", Version: "v1"}}}
	collector := Policy{Name: "wso2_apip_sys_analytics", Version: "v1"}

	tests := []struct {
		name   string
		modify func(rdc *RuntimeDeployConfig, r *Route)
		want   bool
	}{
		{
			name:   "rest api route with an empty chain needs nothing",
			modify: func(*RuntimeDeployConfig, *Route) {},
			want:   false,
		},
		{
			name:   "empty api-level resolver counts as resolved by route key",
			modify: func(rdc *RuntimeDeployConfig, _ *Route) { rdc.PolicyChainResolver = "" },
			want:   false,
		},
		{
			name: "canonical key that names an empty chain needs nothing",
			modify: func(rdc *RuntimeDeployConfig, r *Route) {
				r.CanonicalChainKey = "op-1"
				rdc.PolicyChains = map[string]*PolicyChain{"op-1": {}}
			},
			want: false,
		},
		{
			name:   "a policy on the route",
			modify: func(rdc *RuntimeDeployConfig, _ *Route) { rdc.PolicyChains[routeKey] = withPolicy },
			want:   true,
		},
		{
			name: "only a fault policy on the route",
			modify: func(rdc *RuntimeDeployConfig, _ *Route) {
				rdc.PolicyChains[routeKey] = &PolicyChain{FaultPolicies: []Policy{{Name: "set-headers", Version: "v1"}}}
			},
			want: true,
		},
		{
			name: "collector system policy injected (analytics or traffic logging on)",
			modify: func(rdc *RuntimeDeployConfig, _ *Route) {
				rdc.PolicyChains[routeKey] = &PolicyChain{Policies: []Policy{collector}, FaultPolicies: []Policy{collector}}
			},
			want: true,
		},
		{
			// Upstream definitions or a sandbox upstream: with an empty chain the engine would
			// only set the header to the default, so Envoy routes to it directly instead.
			name: "upstream picked by cluster header, default cluster set",
			modify: func(_ *RuntimeDeployConfig, r *Route) {
				r.Upstream.UseClusterHeader = true
				r.Upstream.DefaultCluster = "upstream_main"
			},
			want: false,
		},
		{
			name:   "upstream picked by cluster header, no default cluster",
			modify: func(_ *RuntimeDeployConfig, r *Route) { r.Upstream.UseClusterHeader = true },
			want:   true,
		},
		{
			name:   "route names an error format",
			modify: func(_ *RuntimeDeployConfig, r *Route) { r.ErrorFormat = "openai" },
			want:   true,
		},
		{
			name:   "mcp kind",
			modify: func(rdc *RuntimeDeployConfig, _ *Route) { rdc.Metadata.Kind = string(KindMcp) },
			want:   true,
		},
		{
			name:   "graphql kind",
			modify: func(rdc *RuntimeDeployConfig, _ *Route) { rdc.Metadata.Kind = string(KindGraphQLApi) },
			want:   true,
		},
		{
			name:   "kind not set",
			modify: func(rdc *RuntimeDeployConfig, _ *Route) { rdc.Metadata.Kind = "" },
			want:   true,
		},
		{
			name:   "api-level protocol resolver",
			modify: func(rdc *RuntimeDeployConfig, _ *Route) { rdc.PolicyChainResolver = "mcp-tool" },
			want:   true,
		},
		{
			// The shape of an MCP proxy's POST /mcp route: the API-level resolver is
			// route-key, the route names the mcp resolver, and its chain (with policies)
			// is filed under a composed key, so nothing is filed under the route key.
			name: "per-route protocol resolver with its chain under a composed key",
			modify: func(rdc *RuntimeDeployConfig, r *Route) {
				r.ResolverName = "mcp"
				rdc.PolicyChains = map[string]*PolicyChain{composedKey: withPolicy}
			},
			want: true,
		},
		{
			name: "per-route protocol resolver even with an empty chain under the route key",
			modify: func(rdc *RuntimeDeployConfig, r *Route) {
				r.ResolverName = "mcp"
				rdc.PolicyChains = map[string]*PolicyChain{routeKey: {}, composedKey: withPolicy}
			},
			want: true,
		},
		{
			name:   "no chain entry for the route",
			modify: func(rdc *RuntimeDeployConfig, _ *Route) { rdc.PolicyChains = map[string]*PolicyChain{} },
			want:   true,
		},
		{
			name:   "nil chain entry for the route",
			modify: func(rdc *RuntimeDeployConfig, _ *Route) { rdc.PolicyChains[routeKey] = nil },
			want:   true,
		},
		{
			name: "canonical key that names a chain with a policy",
			modify: func(rdc *RuntimeDeployConfig, r *Route) {
				r.CanonicalChainKey = "op-1"
				rdc.PolicyChains = map[string]*PolicyChain{routeKey: {}, "op-1": withPolicy}
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rdc := &RuntimeDeployConfig{
				Metadata:            Metadata{Kind: string(KindRestApi)},
				PolicyChainResolver: RouteKeyResolverName,
				PolicyChains:        map[string]*PolicyChain{routeKey: {}},
			}
			r := &Route{Method: "GET", Path: "/api/v1.0/items", Upstream: RouteUpstream{ClusterKey: "main"}}
			tt.modify(rdc, r)
			assert.Equal(t, tt.want, rdc.RouteNeedsPolicyEngine(routeKey, r))
		})
	}
}

// A nil config or route keeps the engine: fail closed.
func TestRouteNeedsPolicyEngine_NilInputs(t *testing.T) {
	var nilRDC *RuntimeDeployConfig
	assert.True(t, nilRDC.RouteNeedsPolicyEngine("k", &Route{}))
	rdc := &RuntimeDeployConfig{Metadata: Metadata{Kind: string(KindRestApi)}, PolicyChains: map[string]*PolicyChain{"k": {}}}
	assert.True(t, rdc.RouteNeedsPolicyEngine("k", nil))
}

func TestRouteUpstreamPinnedCluster(t *testing.T) {
	tests := []struct {
		name        string
		upstream    *RouteUpstream
		wantCluster string
		wantPin     bool
	}{
		{name: "cluster header with default", upstream: &RouteUpstream{ClusterKey: "upstream_main", UseClusterHeader: true, DefaultCluster: "upstream_main"}, wantCluster: "upstream_main", wantPin: true},
		{name: "cluster header without default", upstream: &RouteUpstream{ClusterKey: "upstream_main", UseClusterHeader: true}, wantPin: false},
		{name: "static cluster", upstream: &RouteUpstream{ClusterKey: "upstream_main"}, wantPin: false},
		{name: "nil", upstream: nil, wantPin: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster, pin := tt.upstream.PinnedCluster()
			assert.Equal(t, tt.wantPin, pin)
			assert.Equal(t, tt.wantCluster, cluster)
		})
	}
}
