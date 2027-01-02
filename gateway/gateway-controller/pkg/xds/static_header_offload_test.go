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
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package xds

import (
	"testing"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

func staticSetHeadersPolicy(params map[string]interface{}) models.Policy {
	return models.Policy{Name: "set-headers", Version: "v1.2.0", Params: params}
}

func staticRemoveHeadersPolicy(params map[string]interface{}) models.Policy {
	return models.Policy{Name: "remove-headers", Version: "v1.0.1", Params: params}
}

func staticTestRDC(routeKey string, kind, resolver string, chain *models.PolicyChain) (*models.RuntimeDeployConfig, *models.Route) {
	chains := map[string]*models.PolicyChain{}
	if chain != nil {
		chains[routeKey] = chain
	}
	rdc := &models.RuntimeDeployConfig{
		Metadata:            models.Metadata{Kind: kind},
		PolicyChainResolver: resolver,
		PolicyChains:        chains,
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
	return rdc, rdcRoute
}

func headerOptionMap(opts []*core.HeaderValueOption) map[string][]struct {
	val    string
	action core.HeaderValueOption_HeaderAppendAction
} {
	out := make(map[string][]struct {
		val    string
		action core.HeaderValueOption_HeaderAppendAction
	}, len(opts))
	for _, o := range opts {
		k := o.GetHeader().GetKey()
		out[k] = append(out[k], struct {
			val    string
			action core.HeaderValueOption_HeaderAppendAction
		}{val: o.GetHeader().GetValue(), action: o.GetAppendAction()})
	}
	return out
}

func TestStaticHeaderOffload_SingleAndLegacyPolicies(t *testing.T) {
	const routeKey = "GET|/api/v1.0/items|"
	routerCfg := testRouterConfig()
	routerCfg.PolicyEngine.EnableEmptyChainBypass = true
	translator, err := NewTranslator(createTestLogger(), routerCfg, nil, testConfig())
	require.NoError(t, err)

	t.Run("set request and response headers", func(t *testing.T) {
		chain := &models.PolicyChain{
			Policies: []models.Policy{
				staticSetHeadersPolicy(map[string]interface{}{
					"attachedTo": "route",
					"request": map[string]interface{}{
						"headers": []interface{}{
							map[string]interface{}{"name": "X-Req", "value": "r1"},
							map[string]interface{}{"name": "x-req", "value": "r2"}, // last wins in set mode
						},
					},
					"response": map[string]interface{}{
						"headers": []interface{}{
							map[string]interface{}{"name": "X-Resp", "value": "v1"},
						},
					},
				}),
			},
		}
		rdc, rdcRoute := staticTestRDC(routeKey, string(models.KindRestApi), models.RouteKeyResolverName, chain)
		r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
		require.NotNil(t, r)
		assertFilterDisabledOnRoute(t, r, constants.ExtProcFilterName)
		assertFilterDisabledOnRoute(t, r, constants.LuaFilterName)

		reqMap := headerOptionMap(r.GetRequestHeadersToAdd())
		require.Len(t, reqMap["x-req"], 1)
		assert.Equal(t, "r2", reqMap["x-req"][0].val)
		assert.Equal(t, core.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD, reqMap["x-req"][0].action)

		respMap := headerOptionMap(r.GetResponseHeadersToAdd())
		require.Len(t, respMap["x-resp"], 1)
		assert.Equal(t, "v1", respMap["x-resp"][0].val)
		assert.Equal(t, core.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD, respMap["x-resp"][0].action)
	})

	t.Run("append mode preserves duplicate entries in order", func(t *testing.T) {
		chain := &models.PolicyChain{
			Policies: []models.Policy{
				staticSetHeadersPolicy(map[string]interface{}{
					"mode": "append",
					"requestHeaders": []interface{}{
						map[string]interface{}{"name": "X-Tag", "value": "a"},
						map[string]interface{}{"name": "X-Tag", "value": "b"},
					},
					"responseHeaders": []interface{}{
						map[string]interface{}{"name": "X-Out", "value": "x"},
					},
				}),
			},
		}
		rdc, rdcRoute := staticTestRDC(routeKey, string(models.KindRestApi), models.RouteKeyResolverName, chain)
		r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
		assertFilterDisabledOnRoute(t, r, constants.ExtProcFilterName)

		reqMap := headerOptionMap(r.GetRequestHeadersToAdd())
		require.Len(t, reqMap["x-tag"], 2)
		assert.Equal(t, "a", reqMap["x-tag"][0].val)
		assert.Equal(t, core.HeaderValueOption_APPEND_IF_EXISTS_OR_ADD, reqMap["x-tag"][0].action)
		assert.Equal(t, "b", reqMap["x-tag"][1].val)
		assert.Equal(t, core.HeaderValueOption_APPEND_IF_EXISTS_OR_ADD, reqMap["x-tag"][1].action)

		respMap := headerOptionMap(r.GetResponseHeadersToAdd())
		require.Len(t, respMap["x-out"], 1)
		assert.Equal(t, core.HeaderValueOption_APPEND_IF_EXISTS_OR_ADD, respMap["x-out"][0].action)
	})

	t.Run("remove-headers offloads both directions", func(t *testing.T) {
		chain := &models.PolicyChain{
			Policies: []models.Policy{
				staticRemoveHeadersPolicy(map[string]interface{}{
					"request":  map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-Drop-Req"}}},
					"response": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-Drop-Resp"}}},
				}),
			},
		}
		rdc, rdcRoute := staticTestRDC(routeKey, string(models.KindRestApi), models.RouteKeyResolverName, chain)
		r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
		assertFilterDisabledOnRoute(t, r, constants.ExtProcFilterName)
		assert.Contains(t, r.GetRequestHeadersToRemove(), "x-drop-req")
		assert.Contains(t, r.GetResponseHeadersToRemove(), "x-drop-resp")
	})

	t.Run("cluster header pins default cluster on offload", func(t *testing.T) {
		chain := &models.PolicyChain{
			Policies: []models.Policy{
				staticSetHeadersPolicy(map[string]interface{}{
					"attachedTo": "route",
					"request": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-A", "value": "1"}}},
				}),
			},
		}
		rdc, rdcRoute := staticTestRDC(routeKey, string(models.KindRestApi), models.RouteKeyResolverName, chain)
		rdcRoute.Upstream.UseClusterHeader = true
		rdcRoute.Upstream.DefaultCluster = "main"
		r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
		assertFilterDisabledOnRoute(t, r, constants.ExtProcFilterName)
		assert.Equal(t, "main", r.GetRoute().GetCluster())
		assert.Empty(t, r.GetRoute().GetClusterHeader())
		assert.Contains(t, r.GetRequestHeadersToRemove(), constants.TargetUpstreamHeader)
	})
}

func TestStaticHeaderOffload_MultiPolicyOrdering(t *testing.T) {
	const routeKey = "GET|/api/v1.0/items|"
	routerCfg := testRouterConfig()
	routerCfg.PolicyEngine.EnableEmptyChainBypass = true
	translator, err := NewTranslator(createTestLogger(), routerCfg, nil, testConfig())
	require.NoError(t, err)

	t.Run("forward on request and reverse on response", func(t *testing.T) {
		chain := &models.PolicyChain{
			Policies: []models.Policy{
				staticSetHeadersPolicy(map[string]interface{}{
					"request":  map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-Order", "value": "first"}}},
					"response": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-Order", "value": "first"}}},
				}),
				staticSetHeadersPolicy(map[string]interface{}{
					"request":  map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-Order", "value": "second"}}},
					"response": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-Order", "value": "second"}}},
				}),
			},
		}
		rdc, rdcRoute := staticTestRDC(routeKey, string(models.KindRestApi), models.RouteKeyResolverName, chain)
		r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
		assertFilterDisabledOnRoute(t, r, constants.ExtProcFilterName)

		assert.Equal(t, "second", headerOptionMap(r.GetRequestHeadersToAdd())["x-order"][0].val)
		assert.Equal(t, "first", headerOptionMap(r.GetResponseHeadersToAdd())["x-order"][0].val)
	})

	t.Run("set then remove yields remove only", func(t *testing.T) {
		chain := &models.PolicyChain{
			Policies: []models.Policy{
				staticSetHeadersPolicy(map[string]interface{}{
					"attachedTo": "route",
					"request": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-A", "value": "1"}}},
				}),
				staticRemoveHeadersPolicy(map[string]interface{}{
					"request": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-A"}}},
				}),
			},
		}
		rdc, rdcRoute := staticTestRDC(routeKey, string(models.KindRestApi), models.RouteKeyResolverName, chain)
		r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
		assertFilterDisabledOnRoute(t, r, constants.ExtProcFilterName)
		assert.Empty(t, r.GetRequestHeadersToAdd())
		assert.Contains(t, r.GetRequestHeadersToRemove(), "x-a")
	})

	t.Run("remove then set yields set only", func(t *testing.T) {
		chain := &models.PolicyChain{
			Policies: []models.Policy{
				staticRemoveHeadersPolicy(map[string]interface{}{
					"request": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-A"}}},
				}),
				staticSetHeadersPolicy(map[string]interface{}{
					"request": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-A", "value": "2"}}},
				}),
			},
		}
		rdc, rdcRoute := staticTestRDC(routeKey, string(models.KindRestApi), models.RouteKeyResolverName, chain)
		r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
		assertFilterDisabledOnRoute(t, r, constants.ExtProcFilterName)
		assert.Equal(t, "2", headerOptionMap(r.GetRequestHeadersToAdd())["x-a"][0].val)
		assert.NotContains(t, r.GetRequestHeadersToRemove(), "x-a")
	})

	t.Run("set then append emits overwrite then append", func(t *testing.T) {
		chain := &models.PolicyChain{
			Policies: []models.Policy{
				staticSetHeadersPolicy(map[string]interface{}{
					"mode":    "set",
					"request": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-A", "value": "base"}}},
				}),
				staticSetHeadersPolicy(map[string]interface{}{
					"mode":    "append",
					"request": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-A", "value": "extra"}}},
				}),
			},
		}
		rdc, rdcRoute := staticTestRDC(routeKey, string(models.KindRestApi), models.RouteKeyResolverName, chain)
		r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
		assertFilterDisabledOnRoute(t, r, constants.ExtProcFilterName)
		entries := headerOptionMap(r.GetRequestHeadersToAdd())["x-a"]
		require.Len(t, entries, 2)
		assert.Equal(t, "base", entries[0].val)
		assert.Equal(t, core.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD, entries[0].action)
		assert.Equal(t, "extra", entries[1].val)
		assert.Equal(t, core.HeaderValueOption_APPEND_IF_EXISTS_OR_ADD, entries[1].action)
	})

	t.Run("remove then append fails closed", func(t *testing.T) {
		chain := &models.PolicyChain{
			Policies: []models.Policy{
				staticRemoveHeadersPolicy(map[string]interface{}{
					"request": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-A"}}},
				}),
				staticSetHeadersPolicy(map[string]interface{}{
					"mode":    "append",
					"request": map[string]interface{}{"headers": []interface{}{map[string]interface{}{"name": "X-A", "value": "extra"}}},
				}),
			},
		}
		rdc, rdcRoute := staticTestRDC(routeKey, string(models.KindRestApi), models.RouteKeyResolverName, chain)
		r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
		assert.NotContains(t, r.GetTypedPerFilterConfig(), constants.ExtProcFilterName)
		assert.Empty(t, r.GetRequestHeadersToAdd())
	})
}

func TestStaticHeaderOffload_FailClosed(t *testing.T) {
	const routeKey = "GET|/api/v1.0/items|"
	cond := "request.method == 'GET'"
	validReq := func(name, value string) map[string]interface{} {
		return map[string]interface{}{
			"request": map[string]interface{}{
				"headers": []interface{}{map[string]interface{}{"name": name, "value": value}},
			},
		}
	}

	tests := []struct {
		name     string
		kind     string
		resolver string
		chain    *models.PolicyChain
		cfgMut   func(*config.Config)
		routeMut func(*models.Route)
	}{
		{
			name:     "request phase body",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain: &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(map[string]interface{}{
				"request": map[string]interface{}{
					"phase":   "body",
					"headers": []interface{}{map[string]interface{}{"name": "X-A", "value": "1"}},
				},
			})}},
		},
		{
			name:     "execution condition set",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain: &models.PolicyChain{Policies: []models.Policy{{
				Name:               "set-headers",
				Version:            "v1",
				Params:             validReq("X-A", "1"),
				ExecutionCondition: &cond,
			}}},
		},
		{
			name:     "envoy command operator in value",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq("X-A", "%REQ(:PATH)%"))}},
		},
		{
			name:     "newline in value",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq("X-A", "a\r\nb"))}},
		},
		{
			name:     "pseudo header rejected",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq(":path", "/other"))}},
		},
		{
			name:     "host header rejected",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq("Host", "evil.example"))}},
		},
		{
			name:     "content-length rejected",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq("Content-Length", "0"))}},
		},
		{
			name:     "collision with system stripped header",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq("x-client-cert", "x"))}},
			routeMut: func(rt *models.Route) {
				// Use x-target-upstream which is stripped on cluster_header routes.
				rt.Upstream.UseClusterHeader = true
				rt.Upstream.DefaultCluster = "main"
			},
		},
		{
			name:     "mixed with basic-ratelimit",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain: &models.PolicyChain{Policies: []models.Policy{
				{Name: "basic-ratelimit", Version: "v1"},
				staticSetHeadersPolicy(validReq("X-A", "1")),
			}},
		},
		{
			name:     "fault policy present",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain: &models.PolicyChain{
				Policies:      []models.Policy{staticSetHeadersPolicy(validReq("X-A", "1"))},
				FaultPolicies: []models.Policy{{Name: "log-message", Version: "v1"}},
			},
		},
		{
			name:     "analytics policy without C3 bypass",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain: &models.PolicyChain{Policies: []models.Policy{
				{Name: constants.ANALYTICS_SYSTEM_POLICY_NAME, Version: "v1"},
				staticSetHeadersPolicy(validReq("X-A", "1")),
			}},
		},
		{
			name:     "tracing enabled",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq("X-A", "1"))}},
			cfgMut:   func(c *config.Config) { c.TracingConfig.Enabled = true },
		},
		{
			name:     "handle_upstream_faults enabled",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq("X-A", "1"))}},
			cfgMut: func(c *config.Config) {
				c.PolicyEngine = map[string]interface{}{
					"fault_policies": map[string]interface{}{"handle_upstream_faults": true},
				}
			},
		},
		{
			name:     "non RestApi",
			kind:     string(models.KindLlmProvider),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq("X-A", "1"))}},
		},
		{
			name:     "non direct resolver",
			kind:     string(models.KindRestApi),
			resolver: "mcp",
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq("X-A", "1"))}},
		},
		{
			name:     "missing params",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(nil)}},
		},
		{
			name:     "non string value",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain: &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(map[string]interface{}{
				"request": map[string]interface{}{
					"headers": []interface{}{map[string]interface{}{"name": "X-A", "value": 123}},
				},
			})}},
		},
		{
			name:     "set-headers v1.3.0 rejected",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain: &models.PolicyChain{Policies: []models.Policy{{
				Name:    "set-headers",
				Version: "v1.3.0",
				Params:  validReq("X-A", "1"),
			}}},
		},
		{
			name:     "remove-headers v1.1.0 rejected",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain: &models.PolicyChain{Policies: []models.Policy{{
				Name:    "remove-headers",
				Version: "v1.1.0",
				Params: map[string]interface{}{
					"request": map[string]interface{}{
						"headers": []interface{}{map[string]interface{}{"name": "X-A"}},
					},
				},
			}}},
		},
		{
			name:     "expression template value rejected",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain:    &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(validReq("X-A", "${request.headers['x-b']}"))}},
		},
		{
			name:     "unknown top-level param rejected",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain: &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(map[string]interface{}{
				"unknownFlag": true,
				"request": map[string]interface{}{
					"headers": []interface{}{map[string]interface{}{"name": "X-A", "value": "1"}},
				},
			})}},
		},
		{
			name:     "unknown entry field rejected",
			kind:     string(models.KindRestApi),
			resolver: models.RouteKeyResolverName,
			chain: &models.PolicyChain{Policies: []models.Policy{staticSetHeadersPolicy(map[string]interface{}{
				"request": map[string]interface{}{
					"headers": []interface{}{map[string]interface{}{"name": "X-A", "value": "1", "expression": "true"}},
				},
			})}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			routerCfg := testRouterConfig()
			routerCfg.PolicyEngine.EnableEmptyChainBypass = true
			cfg := testConfig()
			if tt.cfgMut != nil {
				tt.cfgMut(cfg)
			}
			translator, err := NewTranslator(createTestLogger(), routerCfg, nil, cfg)
			require.NoError(t, err)

			rdc, rdcRoute := staticTestRDC(routeKey, tt.kind, tt.resolver, tt.chain)
			if tt.routeMut != nil {
				tt.routeMut(rdcRoute)
				// Also swap header name to collide with stripped target upstream header.
				if tt.name == "collision with system stripped header" {
					rdc.PolicyChains[routeKey].Policies[0].Params = validReq(constants.TargetUpstreamHeader, "evil")
				}
			}
			r := translator.createRouteFromRDC(routeKey, rdcRoute, rdc)
			require.NotNil(t, r)
			assert.NotContains(t, r.GetTypedPerFilterConfig(), constants.ExtProcFilterName)
			assert.Empty(t, r.GetRequestHeadersToAdd())
			assert.Empty(t, r.GetResponseHeadersToAdd())
			assert.Empty(t, r.GetResponseHeadersToRemove())
		})
	}
}
