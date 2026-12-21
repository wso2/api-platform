/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the
 * License at http://www.apache.org/licenses/LICENSE-2.0
 */

package xds

import (
	"testing"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	extproc "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_proc/v3"
	resource "github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"github.com/stretchr/testify/require"
	commonconstants "github.com/wso2/api-platform/common/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"google.golang.org/protobuf/proto"
)

func TestTranslateConfigs_RouteCacheMetadataOptIn(t *testing.T) {
	routerConfig := testRouterConfig()
	config := testConfig()
	configs := []*models.StoredConfig{makeRestAPI("test-api", "test-api", "/test")}
	attributes := func() []string {
		t.Helper()
		translator, err := NewTranslator(createTestLogger(), routerConfig, nil, config)
		require.NoError(t, err)
		filter, err := translator.createExtProcFilter()
		require.NoError(t, err)
		var extProcConfig extproc.ExternalProcessor
		require.NoError(t, filter.GetTypedConfig().UnmarshalTo(&extProcConfig))
		require.Equal(t, extproc.ExternalProcessor_DEFAULT, extProcConfig.GetRouteCacheAction())
		return extProcConfig.GetRequestAttributes()
	}
	translate := func() (*route.VirtualHost, *route.Route) {
		t.Helper()
		translator, err := NewTranslator(createTestLogger(), routerConfig, nil, config)
		require.NoError(t, err)
		resources, err := translator.TranslateConfigs(configs, "")
		require.NoError(t, err)
		for _, entry := range resources[resource.RouteType] {
			for _, virtualHost := range entry.(*route.RouteConfiguration).GetVirtualHosts() {
				for _, candidate := range virtualHost.GetRoutes() {
					if candidate.GetRoute().GetCluster() != "" {
						return virtualHost, candidate
					}
				}
			}
		}
		t.Fatal("expected a fixed upstream in translated RDS")
		return nil, nil
	}

	disabledHost, disabled := translate()
	require.NotContains(t, disabledHost.GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
	require.NotContains(t, disabled.GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
	disabledAttributes := attributes()
	require.Contains(t, disabledAttributes, constants.ExtProcRequestAttributeRouteName)
	require.NotContains(t, disabledAttributes, commonconstants.ExtProcRouteCacheHeaders)
	routerConfig.PolicyEngine.RouteCacheMetadata = true
	enabledHost, enabled := translate()
	require.Equal(t, "v1|:method", routeCacheHeaders(t, enabledHost))
	require.Equal(t, append(disabledAttributes, commonconstants.ExtProcRouteCacheHeaders), attributes())
	require.True(t, enabled.GetMetadata().GetFilterMetadata()[routeCacheMetadataNamespace].GetFields()["fixed_cluster"].GetBoolValue())
	delete(enabled.GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
	require.True(t, proto.Equal(disabled, enabled), "publishing a fixed-cluster marker must preserve the rest of the route")
}

func TestRouteCacheMetadata_CompetingRoutesAndUpdates(t *testing.T) {
	stable := &route.VirtualHost{Routes: []*route.Route{fixedRouteForRouteCache()}}
	otherHost := &route.VirtualHost{Routes: []*route.Route{fixedRouteForRouteCache()}}
	addRouteCacheMetadata([]*route.VirtualHost{stable, otherHost})
	require.Equal(t, "v1|", routeCacheHeaders(t, stable))

	updated := proto.CloneOf(stable)
	redirect := &route.Route{
		Match: &route.RouteMatch{
			PathSpecifier: &route.RouteMatch_Path{Path: "/orders"},
			Headers:       []*route.HeaderMatcher{{Name: "X-Region"}, {Name: "X-Canary"}, {Name: "x-region"}},
		},
		Action: &route.Route_Redirect{Redirect: &route.RedirectAction{PathRewriteSpecifier: &route.RedirectAction_PathRedirect{PathRedirect: "/regional"}}},
	}
	dynamic := fixedRouteForRouteCache()
	dynamic.GetRoute().ClusterSpecifier = &route.RouteAction_ClusterHeader{ClusterHeader: "x-upstream"}
	dynamic.Match.Headers = []*route.HeaderMatcher{{Name: "X-Backend"}}
	updated.Routes = append([]*route.Route{redirect, dynamic}, updated.Routes...)
	addRouteCacheMetadata([]*route.VirtualHost{updated, otherHost})

	require.Equal(t, "v1|x-backend,x-canary,x-region", routeCacheHeaders(t, updated))
	require.Equal(t, "v1|", routeCacheHeaders(t, stable), "the previous snapshot retains its own metadata")
	require.Equal(t, "v1|", routeCacheHeaders(t, otherHost), "a different virtual host has independent predicates")
	require.Contains(t, updated.Routes[2].GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
	require.NotContains(t, redirect.GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
	require.NotContains(t, dynamic.GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
}

func TestRouteCacheMetadata_UnsupportedMatchers(t *testing.T) {
	for name, modify := range map[string]func(*route.RouteMatch){
		"extension path matcher": func(match *route.RouteMatch) {
			match.PathSpecifier = &route.RouteMatch_PathMatchPolicy{}
		},
		"runtime fraction": func(match *route.RouteMatch) {
			match.RuntimeFraction = &core.RuntimeFractionalPercent{}
		},
		"cookie match": func(match *route.RouteMatch) {
			match.Cookies = []*route.CookieMatcher{{Name: "variant"}}
		},
		"invalid header name": func(match *route.RouteMatch) {
			match.Headers = []*route.HeaderMatcher{{Name: "x-first,x-second"}}
		},
		"unknown field": func(match *route.RouteMatch) {
			match.ProtoReflect().SetUnknown([]byte{0xf8, 0x07, 0x01})
		},
	} {
		t.Run(name, func(t *testing.T) {
			unsupported := fixedRouteForRouteCache()
			modify(unsupported.Match)
			otherwiseEligible := fixedRouteForRouteCache()
			virtualHost := &route.VirtualHost{Routes: []*route.Route{otherwiseEligible}}
			addRouteCacheMetadata([]*route.VirtualHost{virtualHost})
			require.Contains(t, otherwiseEligible.GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
			virtualHost.Routes = append(virtualHost.Routes, unsupported)
			addRouteCacheMetadata([]*route.VirtualHost{virtualHost})
			require.NotContains(t, virtualHost.GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
			require.NotContains(t, otherwiseEligible.GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
		})
	}
}

func fixedRouteForRouteCache() *route.Route {
	return &route.Route{
		Match: &route.RouteMatch{PathSpecifier: &route.RouteMatch_Path{Path: "/orders"}},
		Action: &route.Route_Route{Route: &route.RouteAction{
			ClusterSpecifier: &route.RouteAction_Cluster{Cluster: "orders"},
		}},
	}
}

func routeCacheHeaders(t *testing.T, virtualHost *route.VirtualHost) string {
	t.Helper()
	metadata := virtualHost.GetMetadata().GetFilterMetadata()[routeCacheMetadataNamespace]
	require.NotNil(t, metadata)
	headers := metadata.GetFields()["match_headers"]
	require.NotNil(t, headers)
	return headers.GetStringValue()
}
