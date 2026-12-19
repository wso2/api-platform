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

package transform_test

import (
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	listener "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	extproc "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_proc/v3"
	luav3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/lua/v3"
	hcm "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"github.com/envoyproxy/go-control-plane/pkg/wellknown"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/transform"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/xds"
)

// TestTranslateConfigs_HTTPFiltersCreatedPerRoute checks, for every route the gateway
// generates for a RestApi, which HTTP filters Envoy creates for a request on it. A filter
// with nothing to do on a route must not be created there: creating RBAC, ext_proc and Lua
// costs CPU on every request, even when the filter then steps aside.
func TestTranslateConfigs_HTTPFiltersCreatedPerRoute(t *testing.T) {
	const (
		rbac    = constants.RBACFilterName
		extProc = constants.ExtProcFilterName
		lua     = constants.LuaFilterName
	)

	routerCfg := routingTestRouterConfig()
	routerCfg.PolicyEngine.EnableEmptyChainBypass = true
	routerCfg.Health.AllowedClients = config.ClientList{"127.0.0.1"}
	systemCfg := &config.Config{Router: *routerCfg}
	translator, err := xds.NewTranslator(slog.New(slog.NewTextHandler(io.Discard, nil)), routerCfg, nil, systemCfg)
	require.NoError(t, err)
	translator.SetGatewayJWKSRoute(true)
	restT := transform.NewRestAPITransformer(routerCfg, systemCfg, map[string]models.PolicyDefinition{
		"set-headers|v1.0.0": {Name: "set-headers", Version: "v1.0.0"},
	})
	translator.SetTransformers(map[string]models.ConfigTransformer{
		models.KindRestApi: transform.NewRegistry(restT, nil, nil, nil, nil),
	})

	spec := api.APIConfigData{
		DisplayName: "shop",
		Context:     "/shop",
		Version:     "1.0.0",
		Operations: []api.Operation{
			{Method: api.Ptr(api.OperationMethod("GET")), Path: api.Ptr("/items")},
			{
				Method:   api.Ptr(api.OperationMethod("GET")),
				Path:     api.Ptr("/orders"),
				Policies: &[]api.Policy{{Name: "set-headers", Version: "v1"}},
			},
		},
	}
	spec.Upstream.Main = api.Upstream{Url: api.Ptr("http://backend:8080")}
	shop := &models.StoredConfig{
		UUID: "shop", Kind: models.KindRestApi, Handle: "shop", DesiredState: models.StateDeployed,
		Configuration: api.RestAPI{Kind: api.RestAPIKindRestApi, Metadata: api.Metadata{Name: "shop"}, Spec: spec},
	}

	resources, err := translator.TranslateConfigs([]*models.StoredConfig{shop}, "")
	require.NoError(t, err)

	var managers []*hcm.HttpConnectionManager
	for _, res := range resources[resource.ListenerType] {
		for _, chain := range res.(*listener.Listener).GetFilterChains() {
			manager := &hcm.HttpConnectionManager{}
			require.NoError(t, chain.GetFilters()[0].GetTypedConfig().UnmarshalTo(manager))
			managers = append(managers, manager)
		}
	}
	require.NotEmpty(t, managers)

	// What each route needs, by route: the health routes admit only the allowed clients
	// and are answered by the policy engine, as is the JWKS route; the 404 routes keep Lua
	// but not the engine; a route with no policies needs nothing.
	want := func(r *route.Route) ([]string, bool) {
		name := r.GetName()
		switch {
		case name == constants.GatewayReadyRouteName, name == constants.GatewayHealthyRouteName:
			return []string{rbac, extProc, lua}, true
		case name == constants.GatewayJWKSRouteKey:
			return []string{extProc, lua}, true
		case name == "no-api-found", strings.HasSuffix(name, "|case-variant-guard"):
			return []string{lua}, true
		case strings.HasPrefix(name, "GET|/shop/orders|"):
			return []string{extProc, lua}, true
		case strings.HasPrefix(name, "GET|/shop/items|"):
			return []string{}, true
		}
		return nil, false
	}

	var routeNames []string
	for _, res := range resources[resource.RouteType] {
		for _, vh := range res.(*route.RouteConfiguration).GetVirtualHosts() {
			require.Empty(t, vh.GetTypedPerFilterConfig(), "virtual host %q: per-filter config is expected on routes only", vh.GetName())
			for _, r := range vh.GetRoutes() {
				expected, known := want(r)
				require.True(t, known, "no expectation for route %q", r.GetName())
				for _, manager := range managers {
					assert.Equal(t, expected, filtersCreated(t, manager, r), "route %q", r.GetName())
				}
				routeNames = append(routeNames, r.GetName())
			}
		}
	}
	for _, prefix := range []string{"GET|/shop/items|", "GET|/shop/orders|"} {
		assert.True(t, slices.ContainsFunc(routeNames, func(n string) bool { return strings.HasPrefix(n, prefix) }),
			"no route %s* was generated", prefix)
	}
}

// A SoapApi route keeps the policy engine even when the API has no policies of its own, with
// the empty-chain bypass on: the engine rewrites WSDL addresses on the GET route and renders SOAP
// faults on both, so skipping it would serve the backend's own addresses and plain-text errors.
func TestTranslateConfigs_SoapAPIRoutesKeepThePolicyEngine(t *testing.T) {
	routerCfg := routingTestRouterConfig()
	routerCfg.PolicyEngine.EnableEmptyChainBypass = true
	systemCfg := &config.Config{Router: *routerCfg}
	translator, err := xds.NewTranslator(slog.New(slog.NewTextHandler(io.Discard, nil)), routerCfg, nil, systemCfg)
	require.NoError(t, err)
	soapT := transform.NewSoapAPITransformer(routerCfg, systemCfg, map[string]models.PolicyDefinition{
		constants.SOAP_SYSTEM_POLICY_NAME + "|v1.0.0": {Name: constants.SOAP_SYSTEM_POLICY_NAME, Version: "v1.0.0"},
	})
	translator.SetTransformers(map[string]models.ConfigTransformer{
		models.KindSoapApi: transform.NewRegistry(nil, nil, nil, nil, soapT),
	})

	spec := api.SoapAPIData{DisplayName: "Calculator", Context: "/calc/$version", Version: "v1.0"}
	spec.Upstream.Main = api.Upstream{Url: api.Ptr("http://backend:3002/calculator")}
	calc := &models.StoredConfig{
		UUID: "calc", Kind: models.KindSoapApi, Handle: "calc", DesiredState: models.StateDeployed,
		Configuration: api.SoapAPI{Kind: api.SoapAPIKindSoapApi, Metadata: api.Metadata{Name: "calc"}, Spec: spec},
	}

	resources, err := translator.TranslateConfigs([]*models.StoredConfig{calc}, "")
	require.NoError(t, err)

	var managers []*hcm.HttpConnectionManager
	for _, res := range resources[resource.ListenerType] {
		for _, chain := range res.(*listener.Listener).GetFilterChains() {
			manager := &hcm.HttpConnectionManager{}
			require.NoError(t, chain.GetFilters()[0].GetTypedConfig().UnmarshalTo(manager))
			managers = append(managers, manager)
		}
	}
	require.NotEmpty(t, managers)

	vhost := routerCfg.VHosts.Main.Default
	want := map[string]bool{}
	for _, method := range []string{"POST", "GET"} {
		want[xds.GenerateRouteName(method, "/calc/$version", "v1.0", transform.SoapWildcardPath, vhost)] = false
	}
	for _, res := range resources[resource.RouteType] {
		for _, vh := range res.(*route.RouteConfiguration).GetVirtualHosts() {
			for _, r := range vh.GetRoutes() {
				if _, ok := want[r.GetName()]; !ok {
					continue
				}
				want[r.GetName()] = true
				for _, manager := range managers {
					assert.Equal(t, []string{constants.ExtProcFilterName, constants.LuaFilterName},
						filtersCreated(t, manager, r), "route %q", r.GetName())
				}
			}
		}
	}
	for name, seen := range want {
		assert.True(t, seen, "no route %q was generated", name)
	}
}

// filtersCreated lists, in chain order and without the router, the HTTP filters Envoy
// creates for a request on r. It follows Envoy's rule: a route's per-filter config decides
// whether a filter is disabled, and the listener's default applies when the route has
// none. A route FilterConfig carries its own disabled flag; any other per-route config
// enables the filter. It also fails the test when a route keeps a filter only to have it
// step aside with its own disabled override.
func filtersCreated(t *testing.T, manager *hcm.HttpConnectionManager, r *route.Route) []string {
	t.Helper()
	created := []string{}
	for _, f := range manager.GetHttpFilters() {
		if f.GetName() == wellknown.Router {
			continue
		}
		disabled := f.GetDisabled()
		if cfg, ok := r.GetTypedPerFilterConfig()[f.GetName()]; ok {
			filterCfg := &route.FilterConfig{}
			if cfg.MessageIs(filterCfg) {
				require.NoError(t, cfg.UnmarshalTo(filterCfg))
				disabled = filterCfg.GetDisabled()
			} else {
				disabled = false
				extProcCfg, luaCfg := &extproc.ExtProcPerRoute{}, &luav3.LuaPerRoute{}
				switch {
				case cfg.MessageIs(extProcCfg):
					require.NoError(t, cfg.UnmarshalTo(extProcCfg))
					assert.False(t, extProcCfg.GetDisabled(), "route %q creates ext_proc only to disable it", r.GetName())
				case cfg.MessageIs(luaCfg):
					require.NoError(t, cfg.UnmarshalTo(luaCfg))
					assert.False(t, luaCfg.GetDisabled(), "route %q creates lua only to disable it", r.GetName())
				}
			}
		}
		if !disabled {
			created = append(created, f.GetName())
		}
	}
	return created
}
