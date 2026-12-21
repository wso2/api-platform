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

package xds

import (
	"fmt"
	"os"
	"strings"
	"testing"

	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	luav3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/lua/v3"
	router "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	upstreamcodec "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/upstream_codec/v3"
	hcm "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoyproxy/go-control-plane/pkg/wellknown"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/certstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// requireUpstreamPathRouter checks that f is the router, with the upstream filter that writes the
// path the request transformation script computed, followed by the codec filter.
func requireUpstreamPathRouter(t *testing.T, f *hcm.HttpFilter) {
	t.Helper()
	require.Equal(t, wellknown.Router, f.GetName())
	r := &router.Router{}
	require.NoError(t, f.GetTypedConfig().UnmarshalTo(r))

	upstream := r.GetUpstreamHttpFilters()
	require.Len(t, upstream, 2, "the router's upstream chain is the path filter and the codec")

	assert.Equal(t, upstreamPathFilterName, upstream[0].GetName())
	lua := &luav3.Lua{}
	require.NoError(t, upstream[0].GetTypedConfig().UnmarshalTo(lua))
	code := lua.GetDefaultSourceCode().GetInlineString()
	assert.Contains(t, code, `dynamicMetadata():get("`+upstreamPathMetadataNamespace+`")`)
	assert.Contains(t, code, `md["`+upstreamPathMetadataKey+`"]`)
	assert.Contains(t, code, `handle:headers():replace(":path", path)`)

	assert.Equal(t, upstreamCodecFilterName, upstream[1].GetName(), "the codec filter must end the upstream chain")
	require.NoError(t, upstream[1].GetTypedConfig().UnmarshalTo(&upstreamcodec.UpstreamCodec{}))
}

// The router applies the route's own path rewrite to the path it forwards, so the path the Lua
// filter computes is written by the router's upstream filter, after that rewrite. Every listener
// ends its chain with that router, after the Lua filter.
func TestTranslator_CreateListener_RouterWritesTheComputedPathAfterTheRouteRewrite(t *testing.T) {
	for _, isHTTPS := range []bool{false, true} {
		t.Run(fmt.Sprintf("https=%t", isHTTPS), func(t *testing.T) {
			logger := createTestLogger()
			routerCfg := testRouterConfig()
			routerCfg.HTTPSEnabled = isHTTPS
			routerCfg.HTTPSPort = 8443
			cfg := testConfig()
			cfg.Router = *routerCfg
			translator, err := NewTranslator(logger, routerCfg, nil, cfg)
			require.NoError(t, err)
			translator.certStore = certstore.NewCertStore(logger, nil, "", "")

			lis, _, err := translator.createListener(nil, isHTTPS, isHTTPS)
			require.NoError(t, err)
			require.NotEmpty(t, lis.GetFilterChains())

			for _, chain := range lis.GetFilterChains() {
				manager := &hcm.HttpConnectionManager{}
				require.NoError(t, chain.GetFilters()[0].GetTypedConfig().UnmarshalTo(manager))
				filters := manager.GetHttpFilters()
				require.GreaterOrEqual(t, len(filters), 2)
				assert.Equal(t, "envoy.filters.http.lua", filters[len(filters)-2].GetName(),
					"the Lua filter must run just before the router")
				requireUpstreamPathRouter(t, filters[len(filters)-1])
			}
		})
	}
}

// The event gateway builds its own filter chains around the same Lua filter, so it takes the
// router from CreateRouterFilter.
func TestTranslator_CreateRouterFilter_CarriesTheUpstreamPathFilter(t *testing.T) {
	translator, err := NewTranslator(createTestLogger(), testRouterConfig(), nil, testConfig())
	require.NoError(t, err)
	f, err := translator.CreateRouterFilter()
	require.NoError(t, err)
	requireUpstreamPathRouter(t, f)
}

// routeMapsAFixedPath reports whether route r carries the marker the request transformation
// script reads, under the script's filter name, to leave the route's own rewrite in charge.
func routeMapsAFixedPath(r *route.Route) bool {
	return r.GetMetadata().GetFilterMetadata()[wellknown.Lua].GetFields()[fixedUpstreamPathRouteKey].GetBoolValue()
}

// routeIsAWildcardOperation reports whether route r carries the wildcard operation marker the
// request transformation script reads.
func routeIsAWildcardOperation(r *route.Route) bool {
	return r.GetMetadata().GetFilterMetadata()[wellknown.Lua].GetFields()[wildcardOperationRouteKey].GetBoolValue()
}

// A route whose rewrite maps its whole path to one fixed upstream path is marked for the request
// transformation script. The script completes a path by stripping the API context and prepending
// the upstream's base path, which is not where such a route sends a request: written back after
// the route's rewrite, that path would override the route's mapping (an MCP proxy whose context
// equals its upstream's path would reach <path>/mcp instead of <path>). Every other route keeps the
// write-back.
func TestTranslator_RoutesThatMapAFixedPathAreMarkedForTheScript(t *testing.T) {
	newTranslator := func(appendMCPResourcePath bool) *Translator {
		cfg := testConfig()
		cfg.MCP.AppendResourcePathToBackend = appendMCPResourcePath
		translator, err := NewTranslator(createTestLogger(), testRouterConfig(), nil, cfg)
		require.NoError(t, err)
		return translator
	}
	translator, appending := newTranslator(false), newTranslator(true)

	// The marker is read under the script's filter name.
	lua, err := translator.createLuaFilter()
	require.NoError(t, err)
	require.Equal(t, wellknown.Lua, lua.GetName())

	fromRDC := func(tr *Translator, kind models.ArtifactKind, method, fullPath, operationPath, override string) *route.Route {
		rdc := &models.RuntimeDeployConfig{
			Metadata: models.Metadata{Kind: string(kind)},
			UpstreamClusters: map[string]*models.UpstreamCluster{
				"main": {BasePath: "/api", Endpoints: []models.Endpoint{{Host: "echo", Port: 80}}},
			},
		}
		r := tr.createRouteFromRDC(method+"|"+fullPath+"|", &models.Route{
			Method:               method,
			Path:                 fullPath,
			OperationPath:        operationPath,
			UpstreamPathOverride: override,
			AutoHostRewrite:      true,
			Upstream:             models.RouteUpstream{ClusterKey: "main"},
		}, rdc)
		require.NotNil(t, r)
		return r
	}
	legacy := func(tr *Translator, kind models.ArtifactKind, method, path string) *route.Route {
		r := tr.createRoute("test-id", "Test", "v1.0", "/api", method, path, "test-cluster", "/api",
			"localhost", string(kind), "", "", nil, "", nil, false, nil)
		require.NotNil(t, r)
		return r
	}
	mcp := constants.MCP_RESOURCE_PATH

	tests := []struct {
		name  string
		route *route.Route
		fixed bool
	}{
		{"MCP endpoint", fromRDC(translator, models.KindMcp, "POST", "/api"+mcp, mcp, ""), true},
		{"MCP endpoint, legacy route builder", legacy(translator, models.KindMcp, "POST", mcp), true},
		{"GraphQL API", fromRDC(translator, models.KindGraphQLApi, "POST", "/countries/v1.0/graphql", "graphql", ""), true},
		{"agent card", fromRDC(translator, models.KindAgent, "GET", "/weather/card", "/card", "/.well-known/agent-card.json"), true},
		{"WebSub topic subscription", translator.createRoutePerTopic("test-id", "News", "v1.0", "/news", "SUB", "/topic",
			"test-cluster", "localhost", "WebSubApi", ""), true},
		{"MCP endpoint appending /mcp", fromRDC(appending, models.KindMcp, "POST", "/api"+mcp, mcp, ""), false},
		{"MCP endpoint appending /mcp, legacy route builder", legacy(appending, models.KindMcp, "POST", mcp), false},
		{"MCP protected resource metadata", fromRDC(translator, models.KindMcp, "GET", "/api"+constants.MCP_PRM_RESOURCE_PATH, constants.MCP_PRM_RESOURCE_PATH, ""), false},
		{"REST operation", fromRDC(translator, models.KindRestApi, "GET", "/api/v1.0/items", "/items", ""), false},
		{"REST operation, legacy route builder", legacy(translator, models.KindRestApi, "GET", "/items"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.fixed, routeMapsAFixedPath(tt.route))
		})
	}
}

// A wildcard operation's route is marked for the request transformation script, because its
// rewrite forwards the bare API context as the upstream's base path with no slash added ("/orders"
// reaches "/v2"), where a root operation's route adds one ("/v2/"). The script reads the marker to
// complete a policy's path for the bare context the way the route itself would. A route that maps
// a fixed path, or serves any other operation path, is not marked.
func TestTranslator_WildcardOperationRoutesAreMarkedForTheScript(t *testing.T) {
	translator, err := NewTranslator(createTestLogger(), testRouterConfig(), nil, testConfig())
	require.NoError(t, err)

	fromRDC := func(kind models.ArtifactKind, fullPath, operationPath string) *route.Route {
		rdc := &models.RuntimeDeployConfig{
			Metadata: models.Metadata{Kind: string(kind)},
			UpstreamClusters: map[string]*models.UpstreamCluster{
				"main": {BasePath: "/v2", Endpoints: []models.Endpoint{{Host: "echo", Port: 80}}},
			},
		}
		r := translator.createRouteFromRDC("GET|"+fullPath+"|", &models.Route{
			Method:          "GET",
			Path:            fullPath,
			OperationPath:   operationPath,
			AutoHostRewrite: true,
			Upstream:        models.RouteUpstream{ClusterKey: "main"},
		}, rdc)
		require.NotNil(t, r)
		return r
	}
	legacy := func(path, upstreamPath string) *route.Route {
		r := translator.createRoute("test-id", "Test", "v1.0", "/orders", "GET", path, "test-cluster", upstreamPath,
			"localhost", string(models.KindRestApi), "", "", nil, "", nil, false, nil)
		require.NotNil(t, r)
		return r
	}

	tests := []struct {
		name     string
		route    *route.Route
		wildcard bool
	}{
		{"catch-all operation", fromRDC(models.KindRestApi, "/orders/*", "/*"), true},
		{"wildcard under a literal prefix", fromRDC(models.KindRestApi, "/orders/items/*", "/items/*"), true},
		{"catch-all operation, legacy route builder", legacy("/*", "/v2"), true},
		{"catch-all operation to a root upstream, legacy route builder", legacy("/*", "/"), true},
		{"root operation", fromRDC(models.KindRestApi, "/orders/", "/"), false},
		{"exact operation", fromRDC(models.KindRestApi, "/orders/items", "/items"), false},
		{"parameterised operation", fromRDC(models.KindRestApi, "/orders/items/{id}", "/items/{id}"), false},
		{"GraphQL API", fromRDC(models.KindGraphQLApi, "/countries/v1.0", "graphql"), false},
		{"MCP endpoint", fromRDC(models.KindMcp, "/orders"+constants.MCP_RESOURCE_PATH, constants.MCP_RESOURCE_PATH), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wildcard, routeIsAWildcardOperation(tt.route))
			assert.False(t, tt.wildcard && routeMapsAFixedPath(tt.route), "a wildcard route doesn't map a fixed path")
		})
	}
}

// The shipped request transformation script writes the path it computes to :path, as before, so
// a path it could not complete (the policy engine sent no context) is still mapped by the route's
// own rewrite. A path it completed (the API context stripped, the target upstream's base path
// prepended) also goes to the router's upstream filter, under the namespace and key that filter
// reads, so the filter can write it back after the route's rewrite: the route would rewrite it
// again whenever it still began with the API context. A route marked as mapping a fixed path
// keeps its own rewrite.
func TestRequestTransformationScript_HandsACompletedPathToTheUpstreamFilter(t *testing.T) {
	script, err := os.ReadFile("../../lua/request_transformation.lua")
	require.NoError(t, err)

	// The script's code without comments, its whitespace collapsed.
	var code []string
	for _, line := range strings.Split(string(script), "\n") {
		c, _, _ := strings.Cut(line, "--")
		code = append(code, strings.Fields(c)...)
	}
	s := strings.Join(code, " ")

	assert.Contains(t, s, `local UPSTREAM_PATH_NAMESPACE = "`+upstreamPathMetadataNamespace+`"`)
	assert.Contains(t, s, `local UPSTREAM_PATH_KEY = "`+upstreamPathMetadataKey+`"`)
	assert.Contains(t, s, `local FIXED_UPSTREAM_PATH_KEY = "`+fixedUpstreamPathRouteKey+`"`)
	assert.Contains(t, s, `local WILDCARD_OPERATION_KEY = "`+wildcardOperationRouteKey+`"`)

	// A root operation's request with a query string keeps the slash before the query once the
	// context is stripped ("/orders?limit=10" reaches the upstream as "/?limit=10", not "?limit=10").
	// On a wildcard operation's route the bare context gets no slash, as that route's own rewrite
	// forwards it ("/orders" reaches "/v2", "/orders?limit=10" reaches "/v2?limit=10").
	assert.Contains(t, s, `if wildcard_operation and (relative_path == "" or string.sub(relative_path, 1, 1) == "?") then `+
		`bare_context = true `+
		`elseif relative_path == "" then relative_path = "/" `+
		`elseif string.sub(relative_path, 1, 1) == "?" then relative_path = "/" .. relative_path end`)
	assert.Contains(t, s, `if upstream_base_path == "" or upstream_base_path == "/" then `+
		`if bare_context then return "/" .. relative_path, stripped end return relative_path, stripped end `+
		`if bare_context then return upstream_base_path .. relative_path, stripped end`)

	// compute_upstream_path says whether the path is complete, on every path it returns: the
	// context was stripped, or the context is the root, which leaves nothing to strip. A path that
	// came with no context is not complete, and the route's own rewrite maps it.
	assert.Equal(t, 2, strings.Count(s, "stripped = true"), "a stripped context or a root context completes a path")
	assert.Contains(t, s, `elseif api_context == "/" then stripped = true`)
	assert.Contains(t, s, `if api_context ~= "" and api_context ~= "/" then`)
	assert.Equal(t, 6, strings.Count(s, ", stripped"), "every computed path is returned with its flag")
	assert.Contains(t, s, `local final_path, complete = compute_upstream_path(handle, target_path, api_context, upstream_base_path, `+
		`route_is_a_wildcard_operation(handle))`)

	// The route's metadata under this filter's name says whether it maps a fixed path.
	assert.Contains(t, s, `local function route_maps_a_fixed_path(handle) `+
		`local route_metadata = handle:metadata() `+
		`return route_metadata ~= nil and route_metadata:get(FIXED_UPSTREAM_PATH_KEY) == true end`)
	assert.Contains(t, s, `local function route_is_a_wildcard_operation(handle) `+
		`local route_metadata = handle:metadata() `+
		`return route_metadata ~= nil and route_metadata:get(WILDCARD_OPERATION_KEY) == true end`)

	assert.Contains(t, s, `handle:headers():replace(":path", final_path) `+
		`if complete and not route_maps_a_fixed_path(handle) then `+
		`stream_info:dynamicMetadata():set(UPSTREAM_PATH_NAMESPACE, UPSTREAM_PATH_KEY, final_path) end`)
	assert.Equal(t, 1, strings.Count(s, `":path"`), "the script writes :path in one place")
	assert.Equal(t, 1, strings.Count(s, "dynamicMetadata():set("), "only a completed path goes to the upstream filter")
}
