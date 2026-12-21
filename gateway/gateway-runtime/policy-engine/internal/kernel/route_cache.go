/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * Licensed under the Apache License, Version 2.0 (the "License").
 * You may obtain a copy of the License at
 * http://www.apache.org/licenses/LICENSE-2.0
 */

package kernel

import (
	"context"
	"strings"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	commonconstants "github.com/wso2/api-platform/common/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	"golang.org/x/net/http/httpguts"
	"google.golang.org/grpc/peer"
)

type routeCacheDecision int

const (
	routeCacheUnqualified routeCacheDecision = iota
	routeCacheUnsupportedMutation
	routeCacheMatchingHeader
	routeCacheEligible
	routeCacheRetained
	routeCacheDecisionCount
)

type routeCacheRetention struct {
	enabled        bool
	allowedHeaders map[string]struct{}
	decisions      [routeCacheDecisionCount]metrics.Counter
}

// ConfigureRouteCacheRetention installs a validated config before the gRPC server starts.
func (s *ExternalProcessorServer) ConfigureRouteCacheRetention(cfg config.RouteCacheConfig) {
	if cfg.Mode != "enabled" && cfg.Mode != "observe" {
		return
	}
	retention := &routeCacheRetention{
		enabled:        cfg.Mode == "enabled",
		allowedHeaders: make(map[string]struct{}, len(cfg.AllowedHeaders)),
	}
	for _, key := range cfg.AllowedHeaders {
		retention.allowedHeaders[key] = struct{}{}
	}
	for decision, label := range [routeCacheDecisionCount]string{
		routeCacheUnqualified:         "unqualified_route_or_request",
		routeCacheUnsupportedMutation: "unsupported_mutation",
		routeCacheMatchingHeader:      "routing_header",
		routeCacheEligible:            "eligible",
		routeCacheRetained:            "retained",
	} {
		retention.decisions[decision] = metrics.RouteCacheDecisionsTotal.WithLabelValues(cfg.Mode, label)
	}
	s.routeCache = retention
}

// The attribute originates in Envoy's own route snapshot and travels on the
// private Unix socket. The downstream HTTP headers are never a source for it.
func trustedRouteCacheHeaders(ctx context.Context, req *extprocv3.ProcessingRequest) string {
	if !req.GetRequestHeaders().GetEndOfStream() {
		return ""
	}
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil || p.Addr.Network() != "unix" {
		return ""
	}
	return req.GetAttributes()[constants.ExtProcFilter].GetFields()[commonconstants.ExtProcRouteCacheHeaders].GetStringValue()
}

func (ec *PolicyExecutionContext) requestRouteCacheClear(headers *extprocv3.HeaderMutation, mutations RequestMutations, upstream bool, body *extprocv3.BodyMutation, extraMetadata bool) bool {
	if ec.server == nil || ec.server.routeCache == nil {
		return true
	}
	retention := ec.server.routeCache
	decision := ec.routeCacheDecision(retention, headers, mutations, upstream, body, extraMetadata)
	if decision == routeCacheEligible && retention.enabled {
		retention.decisions[routeCacheRetained].Inc()
		return false
	}
	retention.decisions[decision].Inc()
	return true
}

func (ec *PolicyExecutionContext) routeCacheDecision(retention *routeCacheRetention, headers *extprocv3.HeaderMutation, mutations RequestMutations, upstream bool, body *extprocv3.BodyMutation, extraMetadata bool) routeCacheDecision {
	matchHeaders, known := strings.CutPrefix(ec.routeCacheHeaders, commonconstants.RouteCacheMetadataVersion+"|")
	if !known || len(ec.routeCacheHeaders) > commonconstants.MaxRouteCacheMetadataBytes ||
		ec.sharedCtx == nil || ec.sharedCtx.APIKind != policy.APIKindRestApi || ec.requestHeaderCtx == nil ||
		(ec.requestHeaderCtx.Method != "GET" && ec.requestHeaderCtx.Method != "HEAD") {
		return routeCacheUnqualified
	}
	if mutations.Path != nil || mutations.Method != nil || mutations.Host != nil || upstream ||
		ec.defaultUpstreamCluster != "" || body != nil || extraMetadata ||
		len(headers.GetRemoveHeaders()) != 0 || len(headers.GetSetHeaders()) == 0 {
		return routeCacheUnsupportedMutation
	}
	for _, write := range headers.GetSetHeaders() {
		key := write.GetHeader().GetKey()
		if _, allowed := retention.allowedHeaders[key]; !allowed ||
			write.GetAppendAction() != corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD || write.GetAppend().GetValue() {
			return routeCacheUnsupportedMutation
		}
	}
	if matchHeaders == "" {
		return routeCacheEligible
	}
	var previous string
	for header := range strings.SplitSeq(matchHeaders, ",") {
		if header <= previous || header != strings.ToLower(header) ||
			!httpguts.ValidHeaderFieldName(strings.TrimPrefix(header, ":")) {
			return routeCacheUnqualified
		}
		previous = header
		for _, write := range headers.GetSetHeaders() {
			if header == write.GetHeader().GetKey() {
				return routeCacheMatchingHeader
			}
		}
	}
	return routeCacheEligible
}
