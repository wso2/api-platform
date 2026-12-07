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
	"fmt"
	"os"
	"strings"
	"testing"

	luav3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/lua/v3"
	router "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	upstreamcodec "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/upstream_codec/v3"
	hcm "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoyproxy/go-control-plane/pkg/wellknown"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/certstore"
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

// The shipped request transformation script writes the path it computes to :path, as before, so
// a path it could not complete (the policy engine sent no context) is still mapped by the route's
// own rewrite. A path it completed (the API context stripped, the target upstream's base path
// prepended) also goes to the router's upstream filter, under the namespace and key that filter
// reads, so the filter can write it back after the route's rewrite: the route would rewrite it
// again whenever it still began with the API context.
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

	// compute_upstream_path says whether it stripped the context, on every path it returns.
	assert.Equal(t, 1, strings.Count(s, "stripped = true"), "only stripping the context completes a path")
	assert.Equal(t, 4, strings.Count(s, ", stripped"), "every computed path is returned with its flag")
	assert.Contains(t, s, `local final_path, complete = compute_upstream_path(`)

	assert.Contains(t, s, `handle:headers():replace(":path", final_path) `+
		`if complete then `+
		`stream_info:dynamicMetadata():set(UPSTREAM_PATH_NAMESPACE, UPSTREAM_PATH_KEY, final_path) end`)
	assert.Equal(t, 1, strings.Count(s, `":path"`), "the script writes :path in one place")
	assert.Equal(t, 1, strings.Count(s, "dynamicMetadata():set("), "only a completed path goes to the upstream filter")
}
