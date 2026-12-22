/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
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

package transform

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

func dynamicEndpointV11Definitions() map[string]models.PolicyDefinition {
	params := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"targetUpstream":    map[string]interface{}{"type": "string", config.BackendRoutingAnnotation: config.BackendRoutingName},
			"backendExpression": map[string]interface{}{"type": "string", config.BackendRoutingAnnotation: config.BackendRoutingExpression},
		},
	}
	unannotated := map[string]interface{}{
		"type":       "object",
		"properties": map[string]interface{}{"targetUpstream": map[string]interface{}{"type": "string"}},
	}
	fixed := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"targetUpstream": map[string]interface{}{"type": "string", config.BackendRoutingAnnotation: config.BackendRoutingName},
		},
	}
	// dynamic-endpoint names a fixed target only; a custom policy may also choose by expression.
	return map[string]models.PolicyDefinition{
		"dynamic-endpoint|v1.1.0":       {Name: "dynamic-endpoint", Version: "v1.1.0", Parameters: &fixed},
		"dynamic-endpoint|v0.9.0":       {Name: "dynamic-endpoint", Version: "v0.9.0", Parameters: &unannotated},
		"dynamic-backend-router|v1.0.0": {Name: "dynamic-backend-router", Version: "v1.0.0", Parameters: &params},
	}
}

func dynamicEndpointPolicy(params map[string]interface{}) api.Policy {
	return api.Policy{Name: "dynamic-endpoint", Version: "v1", Params: &params}
}

const helloRouteKey = "GET|/test/hello|main.local"

func TestRestAPITransformer_BackendRoutingMakesTheRouteDivertible(t *testing.T) {
	transformer := NewRestAPITransformer(testRouterCfg(), &config.Config{}, dynamicEndpointV11Definitions())

	t.Run("a custom policy's expression at API level", func(t *testing.T) {
		rdc, err := transformer.Transform(makeRestAPIStoredConfig([]api.Policy{{Name: "dynamic-backend-router", Version: "v1",
			Params: &map[string]interface{}{"backendExpression": "x-backend"}}}, nil))
		require.NoError(t, err)
		route := rdc.Routes[helloRouteKey]
		require.NotNil(t, route)
		assert.True(t, route.Upstream.UseClusterHeader)
		assert.Equal(t, route.Upstream.ClusterKey, route.Upstream.DefaultCluster,
			"a request no policy diverts goes to the API's own upstream")
	})

	t.Run("a custom policy whose target comes from the gateway configuration", func(t *testing.T) {
		param := map[string]interface{}{"type": "string", config.BackendRoutingAnnotation: config.BackendRoutingName}
		params := map[string]interface{}{"type": "object", "properties": map[string]interface{}{"targetUpstream": param}}
		system := map[string]interface{}{"type": "object", "properties": map[string]interface{}{
			"targetUpstream": map[string]interface{}{"type": "string", "wso2/defaultValue": "${config.router.default_target}"}}}
		definitions := dynamicEndpointV11Definitions()
		definitions["config-router|v1.0.0"] = models.PolicyDefinition{Name: "config-router", Version: "v1.0.0",
			Parameters: &params, SystemParameters: &system}
		withDefault := NewRestAPITransformer(testRouterCfg(), &config.Config{}, definitions)

		rdc, err := withDefault.Transform(makeRestAPIStoredConfig([]api.Policy{{Name: "config-router", Version: "v1",
			Params: &map[string]interface{}{}}}, nil))
		require.NoError(t, err)
		route := rdc.Routes[helloRouteKey]
		require.NotNil(t, route)
		assert.True(t, route.Upstream.UseClusterHeader,
			"the policy engine sets targetUpstream from the gateway configuration, so the route must follow it")
		assert.Equal(t, route.Upstream.ClusterKey, route.Upstream.DefaultCluster)
	})

	t.Run("fixed target at operation level", func(t *testing.T) {
		rdc, err := transformer.Transform(makeRestAPIStoredConfig(nil, []api.Policy{dynamicEndpointPolicy(map[string]interface{}{
			"targetUpstream": "tenant-a",
		})}))
		require.NoError(t, err)
		assert.True(t, rdc.Routes[helloRouteKey].Upstream.UseClusterHeader)
	})
}

func TestRestAPITransformer_RoutesWithoutBackendRoutingKeepTheirShape(t *testing.T) {
	transformer := NewRestAPITransformer(testRouterCfg(), &config.Config{}, dynamicEndpointV11Definitions())

	t.Run("no policy", func(t *testing.T) {
		rdc, err := transformer.Transform(makeRestAPIStoredConfig(nil, nil))
		require.NoError(t, err)
		route := rdc.Routes[helloRouteKey]
		assert.False(t, route.Upstream.UseClusterHeader)
		assert.Empty(t, route.Upstream.DefaultCluster)
	})

	t.Run("targetUpstream of a policy version without the annotation", func(t *testing.T) {
		rdc, err := transformer.Transform(makeRestAPIStoredConfig([]api.Policy{{
			Name: "dynamic-endpoint", Version: "v0", Params: &map[string]interface{}{"targetUpstream": "alt"},
		}}, nil))
		require.NoError(t, err)
		assert.False(t, rdc.Routes[helloRouteKey].Upstream.UseClusterHeader,
			"only an annotated parameter changes the route's shape")
	})
}

type backendList []*models.StoredBackend

func (l backendList) ListBackends() []*models.StoredBackend { return l }

func TestBackendClusterSource_ConvertsEveryBackend(t *testing.T) {
	weight := 70
	basePath := "/v1"
	good := &models.StoredBackend{UUID: "u-1", Configuration: api.BackendRequest{
		Metadata: api.Metadata{Name: "tenant-a"},
		Spec: api.BackendConfiguration{BasePath: &basePath, Endpoints: []struct {
			Url    string `json:"url" yaml:"url"`
			Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
		}{{Url: "http://a1:9080", Weight: &weight}, {Url: "http://a2:9081"}}},
	}}
	mixed := &models.StoredBackend{UUID: "u-2", Configuration: api.BackendRequest{
		Metadata: api.Metadata{Name: "mixed"},
		Spec: api.BackendConfiguration{Endpoints: []struct {
			Url    string `json:"url" yaml:"url"`
			Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
		}{{Url: "https://a:443"}, {Url: "http://b:80"}}},
	}}

	clusters := NewBackendClusterSource(backendList{good, mixed}, nil).BackendClusters()
	require.Len(t, clusters, 1, "a Backend that cannot be converted is skipped")
	c := clusters[0]
	assert.Equal(t, "tenant-a", c.Name)
	assert.Equal(t, good.ClusterName(), c.ClusterName)
	assert.True(t, strings.HasPrefix(c.ClusterName, "backend_tenant-a_"), c.ClusterName)
	assert.Equal(t, "/v1", c.Upstream.BasePath)
	require.Len(t, c.Upstream.Endpoints, 2)
	assert.Equal(t, "a1", c.Upstream.Endpoints[0].Host)
	assert.Equal(t, 9081, c.Upstream.Endpoints[1].Port)
	assert.Equal(t, 70, *c.Upstream.Endpoints[0].Weight)
}

// recordingBackendList records the built-cluster reports it receives.
type recordingBackendList struct {
	backendList
	built []string
}

func (l *recordingBackendList) ClustersBuilt(names []string) { l.built = names }

// The source passes the translator's report of the clusters it built on to a lister that records
// it, and ignores it for one that does not.
func TestBackendClusterSource_PassesTheBuiltClustersToTheLister(t *testing.T) {
	recorder := &recordingBackendList{}
	NewBackendClusterSource(recorder, nil).BackendClustersBuilt([]string{"tenant-a"})
	assert.Equal(t, []string{"tenant-a"}, recorder.built)

	assert.NotPanics(t, func() {
		NewBackendClusterSource(backendList{}, nil).BackendClustersBuilt([]string{"tenant-a"})
	})
}

// A templated Backend becomes a cluster input with no fixed endpoints and its template: the host
// is the one each request's key expands to. TLS and the connect timeout come from the definition,
// as for any Backend. A broken template is skipped like any Backend that cannot be converted.
func TestBackendClusterSource_ConvertsATemplatedBackend(t *testing.T) {
	endpoint := func(url string) []struct {
		Url    string `json:"url" yaml:"url"`
		Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
	} {
		return []struct {
			Url    string `json:"url" yaml:"url"`
			Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
		}{{Url: url}}
	}
	connect := "2s"
	templated := &models.StoredBackend{UUID: "u-3", Configuration: api.BackendRequest{
		Metadata: api.Metadata{Name: "env-router"},
		Spec: api.BackendConfiguration{Endpoints: endpoint("https://url-{key}.url.fr"),
			Timeout: &api.UpstreamTimeout{Connect: &connect}},
	}}
	broken := &models.StoredBackend{UUID: "u-4", Configuration: api.BackendRequest{
		Metadata: api.Metadata{Name: "broken"},
		Spec:     api.BackendConfiguration{Endpoints: endpoint("https://{key}")},
	}}

	clusters := NewBackendClusterSource(backendList{templated, broken}, nil).BackendClusters()
	require.Len(t, clusters, 1, "a broken template is skipped")
	c := clusters[0]
	assert.Equal(t, templated.ClusterName(), c.ClusterName)
	assert.Equal(t, "https://url-{key}.url.fr", c.Upstream.HostTemplate)
	assert.Empty(t, c.Upstream.Endpoints, "the host is chosen per request")
	require.NotNil(t, c.Upstream.TLS)
	assert.True(t, c.Upstream.TLS.Enabled)
	require.NotNil(t, c.Upstream.ConnectTimeout)
	assert.Equal(t, "2s", c.Upstream.ConnectTimeout.String())
}

// withUpstreams sets the API's main and sandbox upstreams and its upstream definitions.
func withUpstreams(cfg *models.StoredConfig, main api.Upstream, sandbox *api.Upstream, defs ...api.UpstreamDefinition) *models.StoredConfig {
	restAPI := cfg.Configuration.(api.RestAPI)
	restAPI.Spec.Upstream.Main = main
	restAPI.Spec.Upstream.Sandbox = sandbox
	if len(defs) > 0 {
		restAPI.Spec.UpstreamDefinitions = &defs
	}
	cfg.Configuration = restAPI
	return cfg
}

// A main upstream whose ref names no upstream definition refers to the gateway-wide Backend of
// that name: no cluster of its own, cluster-header routing, and the Backend named for the policy
// engine to resolve per request.
func TestRestAPITransformer_UpstreamRefToABackend(t *testing.T) {
	transformer := NewRestAPITransformer(testRouterCfg(), &config.Config{}, map[string]models.PolicyDefinition{})
	const sandboxRouteKey = "GET|/test/hello|sandbox.local"

	t.Run("main", func(t *testing.T) {
		rdc, err := transformer.Transform(withUpstreams(makeRestAPIStoredConfig(nil, nil),
			api.Upstream{Ref: ptrStr("catalog")}, nil))
		require.NoError(t, err)
		route := rdc.Routes[helloRouteKey]
		require.NotNil(t, route)
		assert.Equal(t, "catalog", route.Upstream.DefaultBackend)
		assert.True(t, route.Upstream.UseClusterHeader)
		assert.Empty(t, route.Upstream.ClusterKey)
		assert.Empty(t, route.Upstream.DefaultCluster, "there is no compiled-in cluster to fall back to")
		assert.Nil(t, route.Upstream.Default, "the engine reads the Backend's current record instead")
		assert.Empty(t, rdc.UpstreamClusters, "the Backend's clusters are the gateway's, not the API's")
	})

	t.Run("an upstream definition of that name takes precedence", func(t *testing.T) {
		rdc, err := transformer.Transform(withUpstreams(makeRestAPIStoredConfig(nil, nil),
			api.Upstream{Ref: ptrStr("catalog")}, nil, api.UpstreamDefinition{Name: "catalog", Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{{Url: "http://catalog-local:8080"}}}))
		require.NoError(t, err)
		route := rdc.Routes[helloRouteKey]
		assert.Empty(t, route.Upstream.DefaultBackend)
		assert.NotEmpty(t, route.Upstream.ClusterKey)
		assert.Contains(t, rdc.UpstreamClusters, route.Upstream.ClusterKey)
	})

	t.Run("sandbox only: main keeps its cluster, the sandbox route names the Backend", func(t *testing.T) {
		rdc, err := transformer.Transform(withUpstreams(makeRestAPIStoredConfig(nil, nil),
			api.Upstream{Url: ptrStr("http://backend:8080")}, &api.Upstream{Ref: ptrStr("catalog-sandbox")}))
		require.NoError(t, err)
		main, sandbox := rdc.Routes[helloRouteKey], rdc.Routes[sandboxRouteKey]
		require.NotNil(t, main)
		require.NotNil(t, sandbox)
		assert.Empty(t, main.Upstream.DefaultBackend)
		assert.NotNil(t, main.Upstream.Default)
		assert.Equal(t, "catalog-sandbox", sandbox.Upstream.DefaultBackend)
		assert.True(t, sandbox.Upstream.UseClusterHeader)
		assert.Empty(t, sandbox.Upstream.DefaultCluster)
		assert.Nil(t, sandbox.Upstream.Default)
	})

	t.Run("main a Backend, sandbox a URL: the sandbox route doesn't inherit main's Backend", func(t *testing.T) {
		rdc, err := transformer.Transform(withUpstreams(makeRestAPIStoredConfig(nil, nil),
			api.Upstream{Ref: ptrStr("catalog")}, &api.Upstream{Url: ptrStr("http://sandbox-backend:9080")}))
		require.NoError(t, err)
		sandbox := rdc.Routes[sandboxRouteKey]
		require.NotNil(t, sandbox)
		assert.Empty(t, sandbox.Upstream.DefaultBackend)
		assert.Equal(t, "upstream_sandbox_sandbox-backend_9080", sandbox.Upstream.DefaultCluster)
	})
}

// A route with no policies skips the policy engine, and one that picks its cluster through the
// cluster header is then pinned to its default cluster. A route whose own upstream is a global
// Backend has no cluster of its own: only the engine knows the Backend's current revision
// cluster, so the route keeps the engine and is never pinned.
func TestRestAPITransformer_ARouteToABackendKeepsThePolicyEngine(t *testing.T) {
	transformer := NewRestAPITransformer(testRouterCfg(), &config.Config{}, map[string]models.PolicyDefinition{})
	const sandboxRouteKey = "GET|/test/hello|sandbox.local"
	// The helpers take each subtest's own t, so a failure stops and names that subtest.
	transformed := func(t *testing.T, main api.Upstream, sandbox *api.Upstream) *models.RuntimeDeployConfig {
		t.Helper()
		rdc, err := transformer.Transform(withUpstreams(makeRestAPIStoredConfig(nil, nil), main, sandbox))
		require.NoError(t, err)
		return rdc
	}
	needsEngine := func(t *testing.T, rdc *models.RuntimeDeployConfig, routeKey string) bool {
		t.Helper()
		require.NotNil(t, rdc.Routes[routeKey], routeKey)
		return rdc.RouteNeedsPolicyEngine(routeKey, rdc.Routes[routeKey])
	}
	pinned := func(rdc *models.RuntimeDeployConfig, routeKey string) string {
		cluster, _ := rdc.Routes[routeKey].Upstream.PinnedCluster()
		return cluster
	}

	t.Run("the same API with a URL upstream skips the engine", func(t *testing.T) {
		rdc := transformed(t, api.Upstream{Url: ptrStr("http://backend:8080")}, nil)
		assert.False(t, needsEngine(t, rdc, helloRouteKey), "the check below would pass on any API otherwise")
	})

	t.Run("main names a Backend", func(t *testing.T) {
		rdc := transformed(t, api.Upstream{Ref: ptrStr("catalog")}, nil)
		assert.True(t, needsEngine(t, rdc, helloRouteKey))
		assert.Empty(t, pinned(rdc, helloRouteKey))
	})

	t.Run("only the sandbox names a Backend", func(t *testing.T) {
		rdc := transformed(t, api.Upstream{Url: ptrStr("http://backend:8080")}, &api.Upstream{Ref: ptrStr("catalog-sandbox")})
		assert.False(t, needsEngine(t, rdc, helloRouteKey), "the main route has its own cluster")
		assert.Equal(t, "upstream_main_backend_8080", pinned(rdc, helloRouteKey))
		assert.True(t, needsEngine(t, rdc, sandboxRouteKey))
		assert.Empty(t, pinned(rdc, sandboxRouteKey))
	})

	t.Run("only main names a Backend", func(t *testing.T) {
		rdc := transformed(t, api.Upstream{Ref: ptrStr("catalog")}, &api.Upstream{Url: ptrStr("http://sandbox-backend:9080")})
		assert.True(t, needsEngine(t, rdc, helloRouteKey))
		assert.Empty(t, pinned(rdc, helloRouteKey))
		assert.False(t, needsEngine(t, rdc, sandboxRouteKey), "the sandbox route has its own cluster")
		assert.Equal(t, "upstream_sandbox_sandbox-backend_9080", pinned(rdc, sandboxRouteKey))
	})

	// The decision must not rest on the route happening to have no default cluster.
	t.Run("a Backend route stays on the engine whatever its default cluster", func(t *testing.T) {
		rdc := transformed(t, api.Upstream{Ref: ptrStr("catalog")}, nil)
		route := rdc.Routes[helloRouteKey]
		route.Upstream.DefaultCluster = "some-cluster"
		assert.True(t, rdc.RouteNeedsPolicyEngine(helloRouteKey, route))
		assert.Empty(t, pinned(rdc, helloRouteKey))
	})
}
