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

package transform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// These tests run RouteNeedsPolicyEngine on what the real transformers emit, so the
// shapes it is judged against are the ones the gateway deploys, not hand-built ones.

func transformRest(t *testing.T, sysCfg *config.Config, cfg *models.StoredConfig) *models.RuntimeDeployConfig {
	t.Helper()
	defs := map[string]models.PolicyDefinition{"set-headers|v1.0.0": {Name: "set-headers", Version: "v1.0.0"}}
	rdc, err := NewRestAPITransformer(testRouterCfg(), sysCfg, defs).Transform(cfg)
	require.NoError(t, err)
	require.NotEmpty(t, rdc.Routes)
	return rdc
}

func assertEveryRoute(t *testing.T, rdc *models.RuntimeDeployConfig, wantNeeds bool) {
	t.Helper()
	for key, r := range rdc.Routes {
		assert.Equal(t, wantNeeds, rdc.RouteNeedsPolicyEngine(key, r), "route %s", key)
	}
}

func TestRouteNeedsPolicyEngine_RestAPIWithoutPolicies(t *testing.T) {
	rdc := transformRest(t, &config.Config{}, makeRestAPIStoredConfig(nil, nil))
	assertEveryRoute(t, rdc, false)
}

func TestRouteNeedsPolicyEngine_RestAPIWithPolicy(t *testing.T) {
	cfg := makeRestAPIStoredConfig(nil, []api.Policy{{Name: "set-headers", Version: "v1"}})
	assertEveryRoute(t, transformRest(t, &config.Config{}, cfg), true)
}

func TestRouteNeedsPolicyEngine_RestAPIWithOnlyFaultPolicy(t *testing.T) {
	cfg := makeRestAPIStoredConfigWithFaultPolicies([]api.Policy{{Name: "set-headers", Version: "v1"}})
	rdc := transformRest(t, &config.Config{}, cfg)
	for key := range rdc.Routes {
		require.Empty(t, rdc.PolicyChains[key].Policies, "fixture must have no normal policies")
		require.NotEmpty(t, rdc.PolicyChains[key].FaultPolicies, "fixture must carry the fault policy")
	}
	assertEveryRoute(t, rdc, true)
}

// Analytics and traffic logging both run through the collector system policy, which the
// transformer injects into every chain. Either one keeps the engine on every route.
func TestRouteNeedsPolicyEngine_CollectorEnabled(t *testing.T) {
	analytics := &config.Config{Analytics: config.AnalyticsConfig{Enabled: true}}
	assertEveryRoute(t, transformRest(t, analytics, makeRestAPIStoredConfig(nil, nil)), true)

	trafficLogging := &config.Config{}
	trafficLogging.TrafficLogging.Enabled = true
	assertEveryRoute(t, transformRest(t, trafficLogging, makeRestAPIStoredConfig(nil, nil)), true)
}

// assertPinnedToOwnCluster checks that every cluster-header route, once the engine is
// skipped, routes to the cluster the engine would have chosen for it: its own upstream,
// which exists in the RDC and is the one its path rewrite is built from.
func assertPinnedToOwnCluster(t *testing.T, rdc *models.RuntimeDeployConfig) {
	t.Helper()
	for key, r := range rdc.Routes {
		require.True(t, r.Upstream.UseClusterHeader, "fixture premise: route %s uses the cluster header", key)
		cluster, pin := r.Upstream.PinnedCluster()
		require.True(t, pin, "route %s", key)
		assert.Equal(t, r.Upstream.ClusterKey, cluster, "route %s must pin to its own upstream", key)
		assert.Contains(t, rdc.UpstreamClusters, cluster, "route %s pins to a cluster the RDC defines", key)
	}
}

// A sandbox upstream makes every route pick its upstream through the cluster header. With
// no policies the engine only ever sets it to the route's default, so the routes bypass the
// engine and name that cluster: the sandbox one on sandbox-vhost routes, main on the rest.
func TestRouteNeedsPolicyEngine_SandboxUpstream(t *testing.T) {
	cfg := makeRestAPIStoredConfig(nil, nil)
	restAPI := cfg.Configuration.(api.RestAPI)
	restAPI.Spec.Upstream.Sandbox = &api.Upstream{Url: ptrStr("http://sandbox-backend:9080")}
	cfg.Configuration = restAPI
	rdc := transformRest(t, &config.Config{}, cfg)
	assertEveryRoute(t, rdc, false)
	assertPinnedToOwnCluster(t, rdc)

	clusters := map[string]bool{}
	for _, r := range rdc.Routes {
		clusters[r.Upstream.ClusterKey] = true
	}
	assert.Len(t, clusters, 2, "main and sandbox routes pin to different clusters")
}

// With a policy on the route, the engine may redirect the upstream, so nothing is pinned.
func TestRouteNeedsPolicyEngine_SandboxUpstreamWithPolicy(t *testing.T) {
	cfg := makeRestAPIStoredConfig(nil, []api.Policy{{Name: "set-headers", Version: "v1"}})
	restAPI := cfg.Configuration.(api.RestAPI)
	restAPI.Spec.Upstream.Sandbox = &api.Upstream{Url: ptrStr("http://sandbox-backend:9080")}
	cfg.Configuration = restAPI
	assertEveryRoute(t, transformRest(t, &config.Config{}, cfg), true)
}

func TestRouteNeedsPolicyEngine_UpstreamDefinitions(t *testing.T) {
	cfg := makeRestAPIStoredConfig(nil, nil)
	restAPI := cfg.Configuration.(api.RestAPI)
	alt := api.UpstreamDefinition{Name: "alt-upstream"}
	alt.Upstreams = append(alt.Upstreams, struct {
		Url    string `json:"url" yaml:"url"`
		Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
	}{Url: "http://alt:8080"})
	restAPI.Spec.UpstreamDefinitions = &[]api.UpstreamDefinition{alt}
	cfg.Configuration = restAPI
	// This is the shape the gateway operator produces for every HTTPRoute: an upstream
	// definition per backend, whether or not a policy on the route refers to one.
	rdc := transformRest(t, &config.Config{}, cfg)
	assertEveryRoute(t, rdc, false)
	assertPinnedToOwnCluster(t, rdc)
}

// An MCP proxy is desugared into a REST API, but its POST /mcp route carries every tool
// call and has its chain picked per request by the mcp resolver. The chain is filed under
// a composed key, so a lookup by route key finds nothing. A check that read "no chain
// under the route key" as "nothing to do" would skip every policy on that route.
func TestRouteNeedsPolicyEngine_MCPProxy(t *testing.T) {
	rdc := transformMCP(t, makeMCPStoredConfig(t, "2025-06-18"))

	postKey, post := findRoute(t, rdc, "POST", "/mcp")
	require.Equal(t, MCPResolverName, post.ResolverName)
	_, filedUnderRouteKey := rdc.PolicyChains[postKey]
	require.False(t, filedUnderRouteKey, "fixture premise: the POST chain is not under the route key")

	assert.True(t, rdc.RouteNeedsPolicyEngine(postKey, post), "POST /mcp must keep the policy engine")
	assertEveryRoute(t, rdc, true)
}
