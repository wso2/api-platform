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
	"strings"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	anypb "google.golang.org/protobuf/types/known/anypb"
)

const (
	staticHeaderOpSet    = "set"
	staticHeaderOpAppend = "append"
	staticHeaderOpRemove = "remove"
)

type staticHeaderOp struct {
	opType string
	value  string
}

type staticHeaderOpsList struct {
	order []string
	ops   map[string][]staticHeaderOp
}

func newStaticHeaderOpsList() *staticHeaderOpsList {
	return &staticHeaderOpsList{
		ops: make(map[string][]staticHeaderOp),
	}
}

func (l *staticHeaderOpsList) add(name, opType, value string) {
	if _, exists := l.ops[name]; !exists {
		l.order = append(l.order, name)
	}
	l.ops[name] = append(l.ops[name], staticHeaderOp{opType: opType, value: value})
}

// unsafeOffloadHeaders lists hop-by-hop, framing, and routing-sensitive headers
// that must never be statically offloaded to Envoy route header mutations.
var unsafeOffloadHeaders = map[string]struct{}{
	"host":                  {},
	"content-length":        {},
	"transfer-encoding":     {},
	"connection":            {},
	"te":                    {},
	"upgrade":               {},
	"keep-alive":            {},
	"proxy-connection":      {},
	"x-envoy-original-path":  {},
	"x-target-upstream":      {},
	"x-wso2-internal-loopback": {},
}

func isValidStaticHeaderName(name string) bool {
	if name == "" || strings.HasPrefix(name, ":") {
		return false
	}
	if _, blocked := unsafeOffloadHeaders[name]; blocked {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z')
		if isAlphaNum {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		default:
			return false
		}
	}
	return true
}

func isValidStaticHeaderValue(val string) bool {
	if strings.Contains(val, "${") {
		// Reject expression template syntax as defense-in-depth.
		return false
	}
	for i := 0; i < len(val); i++ {
		switch val[i] {
		case '\r', '\n', 0, '%':
			// Reject CRLF/NUL and Envoy command operator syntax (%...%).
			return false
		}
	}
	return true
}

func isSupportedSetHeadersVersion(version string) bool {
	v := strings.TrimSpace(strings.ToLower(version))
	switch v {
	case "", "v1", "v1.0", "v1.1", "v1.2":
		return true
	}
	return strings.HasPrefix(v, "v1.0.") || strings.HasPrefix(v, "v1.1.") || strings.HasPrefix(v, "v1.2.")
}

func isSupportedRemoveHeadersVersion(version string) bool {
	v := strings.TrimSpace(strings.ToLower(version))
	switch v {
	case "", "v1", "v1.0":
		return true
	}
	return strings.HasPrefix(v, "v1.0.")
}

func isStaticHandleUpstreamFaultsEnabled(c *config.Config) bool {
	if c == nil || c.PolicyEngine == nil {
		return false
	}
	faultRaw, exists := c.PolicyEngine["fault_policies"]
	if !exists || faultRaw == nil {
		return false
	}
	faultMap, ok := faultRaw.(map[string]interface{})
	if !ok {
		return true
	}
	val, exists := faultMap["handle_upstream_faults"]
	if !exists || val == nil {
		return false
	}
	switch v := val.(type) {
	case bool:
		return v
	case string:
		lower := strings.ToLower(strings.TrimSpace(v))
		return lower == "true" || lower == "1" || lower == "yes"
	default:
		return true
	}
}

func isStaticAnalyticsCaptureParamTruthy(params map[string]interface{}, key string) bool {
	raw, ok := params[key]
	if !ok || raw == nil {
		return false
	}
	switch v := raw.(type) {
	case bool:
		return v
	case string:
		lower := strings.ToLower(strings.TrimSpace(v))
		return lower == "true" || lower == "1" || lower == "yes"
	default:
		return true
	}
}

func isStaticAnalyticsOnlyPolicy(p models.Policy) bool {
	if p.Name != constants.ANALYTICS_SYSTEM_POLICY_NAME || p.ExecutionCondition != nil {
		return false
	}
	for _, key := range []string{"request_headers", "response_headers", "request_body", "response_body"} {
		if isStaticAnalyticsCaptureParamTruthy(p.Params, key) {
			return false
		}
	}
	return true
}

func getStaticPhaseHeaders(params map[string]interface{}, phaseKey, legacyKey string) (interface{}, bool, bool) {
	if params == nil {
		return nil, false, false
	}
	if phaseRaw, ok := params[phaseKey]; ok {
		phaseMap, ok := phaseRaw.(map[string]interface{})
		if !ok {
			return nil, false, false
		}
		headersRaw, ok := phaseMap["headers"]
		if !ok {
			return nil, false, false
		}
		return headersRaw, true, true
	}
	if headersRaw, ok := params[legacyKey]; ok {
		return headersRaw, true, true
	}
	return nil, false, true
}

type parsedStaticSetEntry struct {
	name  string
	value string
}

type parsedStaticHeaderPolicy struct {
	isRemove    bool
	modeAppend  bool
	reqSet      []parsedStaticSetEntry
	respSet     []parsedStaticSetEntry
	reqRemove   []string
	respRemove  []string
}

func parseStaticSetHeaderEntries(raw interface{}, existingReqRemove map[string]struct{}, isRequest bool) ([]parsedStaticSetEntry, bool) {
	items, ok := raw.([]interface{})
	if !ok || len(items) == 0 {
		return nil, false
	}
	out := make([]parsedStaticSetEntry, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]interface{})
		if !ok {
			return nil, false
		}
		for k := range m {
			if k != "name" && k != "value" {
				return nil, false
			}
		}
		nameRaw, ok := m["name"].(string)
		if !ok {
			return nil, false
		}
		value, ok := m["value"].(string)
		if !ok {
			return nil, false
		}
		name := strings.ToLower(strings.TrimSpace(nameRaw))
		if !isValidStaticHeaderName(name) || !isValidStaticHeaderValue(value) {
			return nil, false
		}
		if isRequest {
			if _, collides := existingReqRemove[name]; collides {
				return nil, false
			}
		}
		out = append(out, parsedStaticSetEntry{name: name, value: value})
	}
	return out, true
}

func parseStaticRemoveHeaderEntries(raw interface{}, existingReqRemove map[string]struct{}, isRequest bool) ([]string, bool) {
	items, ok := raw.([]interface{})
	if !ok || len(items) == 0 {
		return nil, false
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]interface{})
		if !ok {
			return nil, false
		}
		for k := range m {
			if k != "name" {
				return nil, false
			}
		}
		nameRaw, ok := m["name"].(string)
		if !ok {
			return nil, false
		}
		name := strings.ToLower(strings.TrimSpace(nameRaw))
		if !isValidStaticHeaderName(name) {
			return nil, false
		}
		if isRequest {
			if _, collides := existingReqRemove[name]; collides {
				return nil, false
			}
		}
		out = append(out, name)
	}
	return out, true
}

func parseStaticSetHeadersPolicy(params map[string]interface{}, existingReqRemove map[string]struct{}) (parsedStaticHeaderPolicy, bool) {
	var parsed parsedStaticHeaderPolicy
	if params == nil {
		return parsed, false
	}
	for k := range params {
		switch k {
		case "attachedTo", "mode", "request", "response", "requestHeaders", "responseHeaders":
		default:
			return parsed, false
		}
	}
	if modeRaw, ok := params["mode"]; ok {
		mode, ok := modeRaw.(string)
		if !ok || (mode != "set" && mode != "append") {
			return parsed, false
		}
		parsed.modeAppend = mode == "append"
	}
	reqRaw, hasReq, ok := getStaticPhaseHeaders(params, "request", "requestHeaders")
	if !ok {
		return parsed, false
	}
	respRaw, hasResp, ok := getStaticPhaseHeaders(params, "response", "responseHeaders")
	if !ok {
		return parsed, false
	}
	if !hasReq && !hasResp {
		return parsed, false
	}
	if hasReq {
		// Fail closed unless request.phase is omitted or explicitly "header".
		if reqMap, ok := params["request"].(map[string]interface{}); ok {
			if phaseRaw, exists := reqMap["phase"]; exists {
				phase, ok := phaseRaw.(string)
				if !ok || phase != "header" {
					return parsed, false
				}
			}
		}
		entries, ok := parseStaticSetHeaderEntries(reqRaw, existingReqRemove, true)
		if !ok {
			return parsed, false
		}
		parsed.reqSet = entries
	}
	if hasResp {
		entries, ok := parseStaticSetHeaderEntries(respRaw, existingReqRemove, false)
		if !ok {
			return parsed, false
		}
		parsed.respSet = entries
	}
	return parsed, true
}

func parseStaticRemoveHeadersPolicy(params map[string]interface{}, existingReqRemove map[string]struct{}) (parsedStaticHeaderPolicy, bool) {
	parsed := parsedStaticHeaderPolicy{isRemove: true}
	if params == nil {
		return parsed, false
	}
	for k := range params {
		switch k {
		case "attachedTo", "request", "response", "requestHeaders", "responseHeaders":
		default:
			return parsed, false
		}
	}
	reqRaw, hasReq, ok := getStaticPhaseHeaders(params, "request", "requestHeaders")
	if !ok {
		return parsed, false
	}
	respRaw, hasResp, ok := getStaticPhaseHeaders(params, "response", "responseHeaders")
	if !ok {
		return parsed, false
	}
	if !hasReq && !hasResp {
		return parsed, false
	}
	if hasReq {
		names, ok := parseStaticRemoveHeaderEntries(reqRaw, existingReqRemove, true)
		if !ok {
			return parsed, false
		}
		parsed.reqRemove = names
	}
	if hasResp {
		names, ok := parseStaticRemoveHeaderEntries(respRaw, existingReqRemove, false)
		if !ok {
			return parsed, false
		}
		parsed.respRemove = names
	}
	return parsed, true
}

func recordStaticSetEntries(dst *staticHeaderOpsList, modeAppend bool, entries []parsedStaticSetEntry) {
	if len(entries) == 0 {
		return
	}
	if modeAppend {
		for _, e := range entries {
			dst.add(e.name, staticHeaderOpAppend, e.value)
		}
		return
	}
	// Match set-headers convertToSetHeaderMap: last value wins for duplicate names
	// within a single policy while preserving deterministic order.
	order := make([]string, 0, len(entries))
	last := make(map[string]string, len(entries))
	for _, e := range entries {
		if _, exists := last[e.name]; !exists {
			order = append(order, e.name)
		}
		last[e.name] = e.value
	}
	for _, name := range order {
		dst.add(name, staticHeaderOpSet, last[name])
	}
}

func resolveStaticHeaderOps(l *staticHeaderOpsList) ([]*core.HeaderValueOption, []string, bool) {
	var add []*core.HeaderValueOption
	var remove []string
	for _, name := range l.order {
		ops := l.ops[name]
		if len(ops) == 0 {
			continue
		}
		last := ops[len(ops)-1]
		switch last.opType {
		case staticHeaderOpRemove:
			remove = append(remove, name)
		case staticHeaderOpSet:
			add = append(add, &core.HeaderValueOption{
				Header: &core.HeaderValue{
					Key:   name,
					Value: last.value,
				},
				AppendAction: core.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
			})
		case staticHeaderOpAppend:
			lastBreakIdx := -1
			lastBreakType := ""
			for i := len(ops) - 1; i >= 0; i-- {
				if ops[i].opType == staticHeaderOpSet || ops[i].opType == staticHeaderOpRemove {
					lastBreakIdx = i
					lastBreakType = ops[i].opType
					break
				}
			}
			// Fail closed on remove-then-append to avoid subtle ordering divergence
			// between Envoy route headers and ext_proc mutations.
			if lastBreakType == staticHeaderOpRemove {
				return nil, nil, false
			}
			if lastBreakType == staticHeaderOpSet {
				add = append(add, &core.HeaderValueOption{
					Header: &core.HeaderValue{
						Key:   name,
						Value: ops[lastBreakIdx].value,
					},
					AppendAction: core.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
				})
			}
			for i := lastBreakIdx + 1; i < len(ops); i++ {
				if ops[i].opType == staticHeaderOpAppend {
					add = append(add, &core.HeaderValueOption{
						Header: &core.HeaderValue{
							Key:   name,
							Value: ops[i].value,
						},
						AppendAction: core.HeaderValueOption_APPEND_IF_EXISTS_OR_ADD,
					})
				}
			}
		default:
			return nil, nil, false
		}
	}
	return add, remove, true
}

// tryOffloadStaticHeaderPolicies compiles unconditional static set-headers and
// remove-headers chains directly into Envoy route header mutations and disables
// ext_proc + Lua on the route. It is strictly fail-closed: any dynamic condition,
// unsupported header, Envoy command operator, mixed policy, or unsafe gateway
// setting returns false and leaves r completely unmodified.
func (t *Translator) tryOffloadStaticHeaderPolicies(
	r *route.Route,
	routeKey string,
	rdcRoute *models.Route,
	rdc *models.RuntimeDeployConfig,
	allowAnalyticsOnly bool,
) bool {
	if t == nil || t.routerConfig == nil || !t.routerConfig.PolicyEngine.EnableEmptyChainBypass {
		return false
	}
	if r == nil || rdcRoute == nil || rdc == nil {
		return false
	}
	if t.config != nil {
		if t.config.TracingConfig.Enabled || isStaticHandleUpstreamFaultsEnabled(t.config) {
			return false
		}
	}
	if rdc.Metadata.Kind != string(models.KindRestApi) {
		return false
	}
	if !models.IsDirectlyResolved(rdc.EffectiveResolverName(rdcRoute)) {
		return false
	}
	if (rdcRoute.Upstream.UseClusterHeader && rdcRoute.Upstream.DefaultCluster == "") || rdcRoute.ErrorFormat != "" {
		return false
	}
	chain, ok := rdc.PolicyChains[rdc.EffectiveCanonicalChainKey(routeKey, rdcRoute)]
	if !ok || chain == nil || len(chain.Policies) == 0 {
		return false
	}
	for _, p := range chain.FaultPolicies {
		if !allowAnalyticsOnly || !isStaticAnalyticsOnlyPolicy(p) {
			return false
		}
	}

	existingReqRemove := make(map[string]struct{}, len(r.RequestHeadersToRemove))
	for _, h := range r.RequestHeadersToRemove {
		existingReqRemove[strings.ToLower(strings.TrimSpace(h))] = struct{}{}
	}

	parsed := make([]parsedStaticHeaderPolicy, 0, len(chain.Policies))
	hasStaticHeaderPolicy := false
	for _, p := range chain.Policies {
		if p.ExecutionCondition != nil {
			return false
		}
		switch p.Name {
		case constants.ANALYTICS_SYSTEM_POLICY_NAME:
			if !allowAnalyticsOnly || !isStaticAnalyticsOnlyPolicy(p) {
				return false
			}
		case "set-headers":
			if !isSupportedSetHeadersVersion(p.Version) {
				return false
			}
			hp, ok := parseStaticSetHeadersPolicy(p.Params, existingReqRemove)
			if !ok {
				return false
			}
			parsed = append(parsed, hp)
			hasStaticHeaderPolicy = true
		case "remove-headers":
			if !isSupportedRemoveHeadersVersion(p.Version) {
				return false
			}
			hp, ok := parseStaticRemoveHeadersPolicy(p.Params, existingReqRemove)
			if !ok {
				return false
			}
			parsed = append(parsed, hp)
			hasStaticHeaderPolicy = true
		default:
			return false
		}
	}
	if !hasStaticHeaderPolicy {
		return false
	}

	reqOps := newStaticHeaderOpsList()
	for _, hp := range parsed {
		if hp.isRemove {
			for _, name := range hp.reqRemove {
				reqOps.add(name, staticHeaderOpRemove, "")
			}
		} else {
			recordStaticSetEntries(reqOps, hp.modeAppend, hp.reqSet)
		}
	}

	// Response header policies execute in reverse chain order in the policy engine.
	respOps := newStaticHeaderOpsList()
	for i := len(parsed) - 1; i >= 0; i-- {
		hp := parsed[i]
		if hp.isRemove {
			for _, name := range hp.respRemove {
				respOps.add(name, staticHeaderOpRemove, "")
			}
		} else {
			recordStaticSetEntries(respOps, hp.modeAppend, hp.respSet)
		}
	}

	reqAdd, reqRemove, ok := resolveStaticHeaderOps(reqOps)
	if !ok {
		return false
	}
	respAdd, respRemove, ok := resolveStaticHeaderOps(respOps)
	if !ok {
		return false
	}

	// Build filter overrides before mutating r so a failure leaves r untouched.
	extProcOff, err := disabledFilterConfig()
	if err != nil {
		t.logger.Warn("Failed to build ext_proc override for static header offload; keeping policy engine",
			"route", routeKey, "error", err)
		return false
	}
	luaOff, err := disabledFilterConfig()
	if err != nil {
		t.logger.Warn("Failed to build lua override for static header offload; keeping policy engine",
			"route", routeKey, "error", err)
		return false
	}

	if r.TypedPerFilterConfig == nil {
		r.TypedPerFilterConfig = map[string]*anypb.Any{}
	}
	r.TypedPerFilterConfig[constants.ExtProcFilterName] = extProcOff
	r.TypedPerFilterConfig[constants.LuaFilterName] = luaOff
	r.RequestHeadersToAdd = append(r.RequestHeadersToAdd, reqAdd...)
	r.RequestHeadersToRemove = append(r.RequestHeadersToRemove, reqRemove...)
	r.ResponseHeadersToAdd = append(r.ResponseHeadersToAdd, respAdd...)
	r.ResponseHeadersToRemove = append(r.ResponseHeadersToRemove, respRemove...)
	if cluster, ok := rdcRoute.Upstream.PinnedCluster(); ok {
		r.GetRoute().ClusterSpecifier = &route.RouteAction_Cluster{Cluster: cluster}
	}
	return true
}
