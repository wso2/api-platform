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
	"slices"
	"strings"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	commonconstants "github.com/wso2/api-platform/common/constants"
	"google.golang.org/protobuf/types/known/structpb"
)

const routeCacheMetadataNamespace = commonconstants.RouteCacheMetadataNamespace

// addRouteCacheMetadata publishes explicit header predicates for each supported
// virtual host. A header can change which route wins even when the original
// route has no predicate for that header. Include redirects and direct responses
// when collecting predicates. Store their names once per host and mark the
// individual routes that forward to fixed clusters.
func addRouteCacheMetadata(virtualHosts []*route.VirtualHost) {
	fixedCluster := &structpb.Struct{Fields: map[string]*structpb.Value{
		"fixed_cluster": structpb.NewBoolValue(true),
	}}
	for _, virtualHost := range virtualHosts {
		headers, supported := routeCacheMatchHeaders(virtualHost)
		encoded := commonconstants.RouteCacheMetadataVersion + "|" + strings.Join(headers, ",")
		supported = supported && len(encoded) <= commonconstants.MaxRouteCacheMetadataBytes
		anyFixedCluster := false
		for _, candidate := range virtualHost.GetRoutes() {
			action := candidate.GetRoute()
			if !supported || action.GetCluster() == "" || len(action.ProtoReflect().GetUnknown()) != 0 {
				delete(candidate.GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
				continue
			}
			ensureRouteFilterMetadata(candidate)[routeCacheMetadataNamespace] = fixedCluster
			anyFixedCluster = true
		}
		if !anyFixedCluster {
			delete(virtualHost.GetMetadata().GetFilterMetadata(), routeCacheMetadataNamespace)
			continue
		}

		if virtualHost.Metadata == nil {
			virtualHost.Metadata = &core.Metadata{}
		}
		if virtualHost.Metadata.FilterMetadata == nil {
			virtualHost.Metadata.FilterMetadata = make(map[string]*structpb.Struct)
		}
		virtualHost.Metadata.FilterMetadata[routeCacheMetadataNamespace] = &structpb.Struct{Fields: map[string]*structpb.Value{
			"match_headers": structpb.NewStringValue(encoded),
		}}
	}
}

// routeCacheMatchHeaders covers ordered path/header matching. A matcher outside
// this subset anywhere in the virtual host makes the metadata unavailable.
// The engine must separately protect authority, path, method and other inputs
// that can influence routing independently of an explicit header predicate.
func routeCacheMatchHeaders(virtualHost *route.VirtualHost) ([]string, bool) {
	if virtualHost == nil || virtualHost.GetMatcher() != nil || len(virtualHost.ProtoReflect().GetUnknown()) != 0 {
		return nil, false
	}
	headers := make(map[string]struct{})
	for _, candidate := range virtualHost.Routes {
		match := candidate.GetMatch()
		if match == nil || len(candidate.ProtoReflect().GetUnknown()) != 0 ||
			len(match.ProtoReflect().GetUnknown()) != 0 || match.GetRuntimeFraction() != nil ||
			match.GetGrpc() != nil || match.GetTlsContext() != nil || len(match.GetQueryParameters()) != 0 ||
			len(match.GetCookies()) != 0 || len(match.GetDynamicMetadata()) != 0 || len(match.GetFilterState()) != 0 {
			return nil, false
		}
		switch match.GetPathSpecifier().(type) {
		case *route.RouteMatch_Path, *route.RouteMatch_Prefix,
			*route.RouteMatch_PathSeparatedPrefix, *route.RouteMatch_SafeRegex:
		default:
			return nil, false
		}
		for _, header := range match.GetHeaders() {
			name := strings.ToLower(header.GetName())
			if name == "" || strings.ContainsAny(name, ", \t\r\n") || len(header.ProtoReflect().GetUnknown()) != 0 {
				return nil, false
			}
			headers[name] = struct{}{}
		}
	}
	result := make([]string, 0, len(headers))
	for name := range headers {
		result = append(result, name)
	}
	slices.Sort(result)
	return result, true
}
