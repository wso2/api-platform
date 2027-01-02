/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.org) All Rights Reserved.
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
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

package xds

import (
	"testing"

	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	luav3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/lua/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

func newStaticRewriteTestTranslator(t *testing.T) *Translator {
	t.Helper()
	routerCfg := testRouterConfig()
	routerCfg.PolicyEngine.EnableEmptyChainBypass = true
	tr, err := NewTranslator(createTestLogger(), routerCfg, nil, testConfig())
	require.NoError(t, err)
	return tr
}

func newStaticRewriteTestRoute(pinned bool) (*route.Route, *models.Route, *models.RuntimeDeployConfig) {
	up := models.RouteUpstream{ClusterKey: "main"}
	if pinned {
		up.UseClusterHeader = true
		up.DefaultCluster = "pinned-cluster"
	}
	r := &route.Route{
		Name: "GET|/api/1.0/items|*",
		Action: &route.Route_Route{
			Route: &route.RouteAction{},
		},
	}
	rdcRoute := &models.Route{
		Method:        "GET",
		Path:          "/api/1.0/items",
		OperationPath: "/items",
		Upstream:      up,
	}
	rdc := &models.RuntimeDeployConfig{
		Metadata:     models.Metadata{Kind: string(models.KindRestApi)},
		PolicyChains: map[string]*models.PolicyChain{},
	}
	return r, rdcRoute, rdc
}

func TestTryOffloadStaticRequestRewritePolicies_QueryAdd(t *testing.T) {
	tr := newStaticRewriteTestTranslator(t)
	r, rdcRoute, rdc := newStaticRewriteTestRoute(true)
	rdc.PolicyChains[r.Name] = &models.PolicyChain{
		Policies: []models.Policy{
			{
				Name:    "request-rewrite",
				Version: "v1.1.0",
				Params: map[string]interface{}{
					"attachedTo": "route",
					"queryRewrite": map[string]interface{}{
						"rules": []interface{}{
							map[string]interface{}{"action": "Add", "name": "source", "value": "gw"},
						},
					},
				},
			},
		},
	}

	ok := tr.tryOffloadStaticRequestRewritePolicies(r, r.Name, rdcRoute, rdc)
	require.True(t, ok)

	extAny := r.TypedPerFilterConfig[constants.ExtProcFilterName]
	require.NotNil(t, extAny)
	var extCfg route.FilterConfig
	require.NoError(t, extAny.UnmarshalTo(&extCfg))
	assert.True(t, extCfg.GetDisabled())

	luaAny := r.TypedPerFilterConfig[constants.LuaFilterName]
	require.NotNil(t, luaAny)
	var luaCfg luav3.LuaPerRoute
	require.NoError(t, luaAny.UnmarshalTo(&luaCfg))
	src := luaCfg.GetSourceCode().GetInlineString()
	assert.Contains(t, src, `local NO_QUERY_SUFFIX = "?source=gw"`)
	assert.Contains(t, src, `headers:replace(":path", path .. NO_QUERY_SUFFIX)`)
	assert.Contains(t, src, `has_bad_percent`)
	assert.Contains(t, src, `not part:find(";", 1, true)`)
	assert.Equal(t, "pinned-cluster", r.GetRoute().GetCluster())
}

func TestTryOffloadStaticRequestRewritePolicies_AllSupportedOpsAndMethod(t *testing.T) {
	tr := newStaticRewriteTestTranslator(t)
	r, rdcRoute, rdc := newStaticRewriteTestRoute(false)
	rdc.PolicyChains[r.Name] = &models.PolicyChain{
		Policies: []models.Policy{
			{
				Name:    "request-rewrite",
				Version: "v1",
				Params: map[string]interface{}{
					"methodRewrite": "post",
					"queryRewrite": map[string]interface{}{
						"rules": []interface{}{
							map[string]interface{}{"action": "add", "name": "b", "value": "hello world"},
							map[string]interface{}{"action": "replace", "name": "a", "value": "1"},
							map[string]interface{}{"action": "append", "name": "a", "value": "2", "separator": ","},
							map[string]interface{}{"action": "remove", "name": "drop"},
						},
					},
				},
			},
		},
	}

	ok := tr.tryOffloadStaticRequestRewritePolicies(r, r.Name, rdcRoute, rdc)
	require.True(t, ok)

	var luaCfg luav3.LuaPerRoute
	require.NoError(t, r.TypedPerFilterConfig[constants.LuaFilterName].UnmarshalTo(&luaCfg))
	src := luaCfg.GetSourceCode().GetInlineString()
	assert.Contains(t, src, `local NO_QUERY_SUFFIX = "?a=1%2C2&b=hello+world"`)
	assert.Contains(t, src, `headers:replace(":method", "POST")`)
	assert.Contains(t, src, `vals["drop"] = nil`)
}

func TestTryOffloadStaticRequestRewritePolicies_FailClosed(t *testing.T) {
	cond := "request.method == 'GET'"
	tests := []struct {
		name     string
		mutate   func(tr *Translator, r *route.Route, rdcRoute *models.Route, rdc *models.RuntimeDeployConfig)
		policies []models.Policy
	}{
		{
			name: "execution condition present",
			policies: []models.Policy{
				{
					Name:               "request-rewrite",
					Version:            "v1",
					ExecutionCondition: &cond,
					Params: map[string]interface{}{
						"methodRewrite": "POST",
					},
				},
			},
		},
		{
			name: "match headers present",
			policies: []models.Policy{
				{
					Name:    "request-rewrite",
					Version: "v1",
					Params: map[string]interface{}{
						"match":         map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "x-a", "type": "EXACT", "value": "1"}}},
						"methodRewrite": "POST",
					},
				},
			},
		},
		{
			name: "pathRewrite present",
			policies: []models.Policy{
				{
					Name:    "request-rewrite",
					Version: "v1",
					Params: map[string]interface{}{
						"pathRewrite": map[string]interface{}{"type": "REPLACEFULLPATH", "replaceFullPath": "/v2"},
					},
				},
			},
		},
		{
			name: "query regex replace",
			policies: []models.Policy{
				{
					Name:    "request-rewrite",
					Version: "v1",
					Params: map[string]interface{}{
						"queryRewrite": map[string]interface{}{
							"rules": []interface{}{
								map[string]interface{}{"action": "ReplaceRegexMatch", "name": "q", "pattern": "a", "substitution": "b"},
							},
						},
					},
				},
			},
		},
		{
			name: "invalid method",
			policies: []models.Policy{
				{
					Name:    "request-rewrite",
					Version: "v1",
					Params:  map[string]interface{}{"methodRewrite": "TRACE"},
				},
			},
		},
		{
			name: "control char in query value",
			policies: []models.Policy{
				{
					Name:    "request-rewrite",
					Version: "v1",
					Params: map[string]interface{}{
						"queryRewrite": map[string]interface{}{
							"rules": []interface{}{
								map[string]interface{}{"action": "Add", "name": "k", "value": "a\r\nb"},
							},
						},
					},
				},
			},
		},
		{
			name: "cluster header without default",
			mutate: func(_ *Translator, _ *route.Route, rdcRoute *models.Route, _ *models.RuntimeDeployConfig) {
				rdcRoute.Upstream.UseClusterHeader = true
				rdcRoute.Upstream.DefaultCluster = ""
			},
			policies: []models.Policy{
				{
					Name:    "request-rewrite",
					Version: "v1",
					Params:  map[string]interface{}{"methodRewrite": "POST"},
				},
			},
		},
		{
			name: "fault policies enabled",
			mutate: func(tr *Translator, _ *route.Route, _ *models.Route, _ *models.RuntimeDeployConfig) {
				tr.config.PolicyEngine = map[string]interface{}{
					"fault_policies": map[string]interface{}{"handle_upstream_faults": true},
				}
			},
			policies: []models.Policy{
				{
					Name:    "request-rewrite",
					Version: "v1",
					Params:  map[string]interface{}{"methodRewrite": "POST"},
				},
			},
		},
		{
			name: "bypass disabled",
			mutate: func(tr *Translator, _ *route.Route, _ *models.Route, _ *models.RuntimeDeployConfig) {
				tr.routerConfig.PolicyEngine.EnableEmptyChainBypass = false
			},
			policies: []models.Policy{
				{
					Name:    "request-rewrite",
					Version: "v1",
					Params:  map[string]interface{}{"methodRewrite": "POST"},
				},
			},
		},
		{
			name: "unknown policy in chain",
			policies: []models.Policy{
				{Name: "custom-policy", Version: "v1"},
				{Name: "request-rewrite", Version: "v1", Params: map[string]interface{}{"methodRewrite": "POST"}},
			},
		},
		{
			name: "unsupported v1.2.0 version",
			policies: []models.Policy{
				{Name: "request-rewrite", Version: "v1.2.0", Params: map[string]interface{}{"methodRewrite": "POST"}},
			},
		},
		{
			name: "unsupported v2 version",
			policies: []models.Policy{
				{Name: "request-rewrite", Version: "v2.0.0", Params: map[string]interface{}{"methodRewrite": "POST"}},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr := newStaticRewriteTestTranslator(t)
			r, rdcRoute, rdc := newStaticRewriteTestRoute(false)
			if tc.mutate != nil {
				tc.mutate(tr, r, rdcRoute, rdc)
			}
			rdc.PolicyChains[r.Name] = &models.PolicyChain{Policies: tc.policies}
			assert.False(t, tr.tryOffloadStaticRequestRewritePolicies(r, r.Name, rdcRoute, rdc))
			assert.Empty(t, r.TypedPerFilterConfig)
		})
	}
}
