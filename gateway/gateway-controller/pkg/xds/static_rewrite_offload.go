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
	"fmt"
	"net/url"
	"strings"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	luav3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/lua/v3"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	anypb "google.golang.org/protobuf/types/known/anypb"
)

type staticQueryRule struct {
	action    string // "ADD", "REPLACE", "REMOVE", "APPEND"
	name      string
	value     string
	separator string
}

type parsedStaticRewrite struct {
	queryRules    []staticQueryRule
	methodRewrite string
}

func isAllowedStaticRewriteMethod(method string) bool {
	switch method {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
		return true
	default:
		return false
	}
}

func isSafeStaticRewriteString(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\r', '\n', 0:
			return false
		}
	}
	return true
}

func isStaticHandleUpstreamFaultsEnabledForRewrite(c *config.Config) bool {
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
	if enabledRaw, ok := faultMap["handle_upstream_faults"]; ok {
		enabled, isBool := enabledRaw.(bool)
		if !isBool || enabled {
			return true
		}
	}
	return false
}

func isSupportedRequestRewriteVersion(version string) bool {
	v := strings.TrimSpace(strings.ToLower(version))
	switch v {
	case "", "v1", "v1.0", "v1.1":
		return true
	}
	return strings.HasPrefix(v, "v1.0.") || strings.HasPrefix(v, "v1.1.")
}

// parseStaticRequestRewritePolicy extracts unconditionally-applied static
// queryRewrite (Add/Replace/Remove/Append) and methodRewrite operations.
// It fails closed on match conditions, pathRewrite, ReplaceRegexMatch,
// unknown keys/actions, or control characters.
func parseStaticRequestRewritePolicy(params map[string]interface{}) (parsedStaticRewrite, bool) {
	var out parsedStaticRewrite
	if len(params) == 0 {
		return out, false
	}

	// Fail closed on unknown top-level parameters so new semantics stay in ext_proc.
	for k := range params {
		switch k {
		case "attachedTo", "match", "pathRewrite", "queryRewrite", "methodRewrite":
		default:
			return out, false
		}
	}

	// Fail closed if any match condition is non-empty.
	if matchRaw, exists := params["match"]; exists && matchRaw != nil {
		matchMap, ok := matchRaw.(map[string]interface{})
		if !ok {
			return out, false
		}
		if hdrs, ok := matchMap["headers"]; ok && hdrs != nil {
			list, isList := hdrs.([]interface{})
			if !isList || len(list) > 0 {
				return out, false
			}
		}
		if qps, ok := matchMap["queryParams"]; ok && qps != nil {
			list, isList := qps.([]interface{})
			if !isList || len(list) > 0 {
				return out, false
			}
		}
	}

	// Keep pathRewrite in ext_proc for v1 so api_context / upstream_base_path semantics stay exact.
	if prRaw, exists := params["pathRewrite"]; exists && prRaw != nil {
		return out, false
	}

	if methodRaw, exists := params["methodRewrite"]; exists && methodRaw != nil {
		m, ok := methodRaw.(string)
		if !ok {
			return out, false
		}
		trimmed := strings.ToUpper(strings.TrimSpace(m))
		if trimmed != "" {
			if !isAllowedStaticRewriteMethod(trimmed) {
				return out, false
			}
			out.methodRewrite = trimmed
		}
	}

	if qrRaw, exists := params["queryRewrite"]; exists && qrRaw != nil {
		qrMap, ok := qrRaw.(map[string]interface{})
		if !ok {
			return out, false
		}
		rulesRaw, exists := qrMap["rules"]
		if !exists || rulesRaw == nil {
			return out, false
		}
		rulesList, ok := rulesRaw.([]interface{})
		if !ok {
			return out, false
		}
		for _, item := range rulesList {
			rm, ok := item.(map[string]interface{})
			if !ok {
				return out, false
			}
			for rk := range rm {
				switch rk {
				case "action", "name", "value", "separator":
				default:
					return out, false
				}
			}
			actionRaw, ok := rm["action"].(string)
			if !ok {
				return out, false
			}
			action := strings.ToUpper(strings.TrimSpace(actionRaw))
			switch action {
			case "ADD", "REPLACE", "REMOVE", "APPEND":
			default:
				return out, false
			}
			nameRaw, ok := rm["name"].(string)
			if !ok {
				return out, false
			}
			name := strings.TrimSpace(nameRaw)
			if name == "" || !isSafeStaticRewriteString(name) {
				return out, false
			}
			value := ""
			if vRaw, hasV := rm["value"]; hasV && vRaw != nil {
				vs, ok := vRaw.(string)
				if !ok || !isSafeStaticRewriteString(vs) {
					return out, false
				}
				value = vs
			}
			sep := ""
			if sRaw, hasS := rm["separator"]; hasS && sRaw != nil {
				ss, ok := sRaw.(string)
				if !ok || !isSafeStaticRewriteString(ss) {
					return out, false
				}
				sep = ss
			}
			out.queryRules = append(out.queryRules, staticQueryRule{
				action:    action,
				name:      name,
				value:     value,
				separator: sep,
			})
		}
	}

	if len(out.queryRules) == 0 && out.methodRewrite == "" {
		return out, false
	}
	return out, true
}

func luaQuoteString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\r':
			b.WriteString(`\r`)
		case '\n':
			b.WriteString(`\n`)
		case 0:
			b.WriteString(`\0`)
		default:
			if c < 0x20 || c >= 0x7f {
				fmt.Fprintf(&b, `\%03d`, c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func applyStaticQueryRulesToValues(values url.Values, rules []staticQueryRule) {
	for _, r := range rules {
		switch r.action {
		case "ADD":
			values.Add(r.name, r.value)
		case "REPLACE":
			values.Set(r.name, r.value)
		case "REMOVE":
			values.Del(r.name)
		case "APPEND":
			vals, exists := values[r.name]
			if !exists || len(vals) == 0 {
				values.Set(r.name, r.value)
				continue
			}
			updated := make([]string, len(vals))
			for i, v := range vals {
				updated[i] = v + r.separator + r.value
			}
			values[r.name] = updated
		}
	}
}

// buildStaticRewriteLuaScript generates a minimal, self-contained Envoy LuaPerRoute
// script with exact Go net/url.Values parity for static query and method rewrites.
func buildStaticRewriteLuaScript(rules []staticQueryRule, methodRewrite string) string {
	var b strings.Builder
	if len(rules) > 0 {
		// Pre-compute the exact empty-query result in Go for an O(1) fast path.
		emptyVals := url.Values{}
		applyStaticQueryRulesToValues(emptyVals, rules)
		noQueryEncoded := emptyVals.Encode()

		b.WriteString(`local function has_bad_percent(s)
  local pos = 1
  local slen = #s
  while true do
    local p = s:find("%%", pos)
    if not p then return false end
    local hex = s:sub(p + 1, p + 2)
    if #hex < 2 or not hex:match("^%x%x$") then return true end
    pos = p + 3
  end
end
local function pct_decode(s)
  s = s:gsub("+", " ")
  return (s:gsub("%%(%x%x)", function(h) return string.char(tonumber(h, 16)) end))
end
local function pct_encode(s)
  return (s:gsub("([^A-Za-z0-9%-_%.~])", function(c)
    if c == " " then return "+" end
    return string.format("%%%02X", string.byte(c))
  end))
end
local function parse_query(q)
  local vals = {}
  if q == "" then return vals end
  local pos = 1
  local qlen = #q
  while pos <= qlen do
    local amp = q:find("&", pos, true)
    local part
    if amp then
      part = q:sub(pos, amp - 1)
      pos = amp + 1
    else
      part = q:sub(pos)
      pos = qlen + 1
    end
    if part ~= "" and not part:find(";", 1, true) then
      local eq = part:find("=", 1, true)
      local rk, rv
      if eq then
        rk = part:sub(1, eq - 1)
        rv = part:sub(eq + 1)
      else
        rk = part
        rv = ""
      end
      if not has_bad_percent(rk) and not has_bad_percent(rv) then
        local k = pct_decode(rk)
        local v = pct_decode(rv)
        local list = vals[k]
        if list == nil then
          vals[k] = { v }
        else
          list[#list + 1] = v
        end
      end
    end
  end
  return vals
end
local function encode_query(vals)
  local keys = {}
  for k in pairs(vals) do
    keys[#keys + 1] = k
  end
  table.sort(keys)
  local out = {}
  for _, k in ipairs(keys) do
    local ek = pct_encode(k)
    local list = vals[k]
    for _, v in ipairs(list) do
      out[#out + 1] = ek .. "=" .. pct_encode(v)
    end
  end
  return table.concat(out, "&")
end
`)
		fmt.Fprintf(&b, "local NO_QUERY_SUFFIX = %s\n", luaQuoteString(func() string {
			if noQueryEncoded == "" {
				return ""
			}
			return "?" + noQueryEncoded
		}()))
	}

	b.WriteString("function envoy_on_request(handle)\n")
	b.WriteString("  local headers = handle:headers()\n")

	if len(rules) > 0 {
		b.WriteString("  local path = headers:get(\":path\")\n")
		b.WriteString("  if path ~= nil then\n")
		b.WriteString("    local qpos = path:find(\"?\", 1, true)\n")
		b.WriteString("    if qpos == nil then\n")
		b.WriteString("      if NO_QUERY_SUFFIX ~= \"\" then\n")
		b.WriteString("        headers:replace(\":path\", path .. NO_QUERY_SUFFIX)\n")
		b.WriteString("      end\n")
		b.WriteString("    else\n")
		b.WriteString("      local base = path:sub(1, qpos - 1)\n")
		b.WriteString("      local vals = parse_query(path:sub(qpos + 1))\n")
		for _, r := range rules {
			qk := luaQuoteString(r.name)
			qv := luaQuoteString(r.value)
			switch r.action {
			case "ADD":
				fmt.Fprintf(&b, "      do local l = vals[%s]; if l == nil then vals[%s] = {%s} else l[#l+1] = %s end end\n", qk, qk, qv, qv)
			case "REPLACE":
				fmt.Fprintf(&b, "      vals[%s] = {%s}\n", qk, qv)
			case "REMOVE":
				fmt.Fprintf(&b, "      vals[%s] = nil\n", qk)
			case "APPEND":
				qs := luaQuoteString(r.separator)
				fmt.Fprintf(&b, "      do local l = vals[%s]; if l == nil or #l == 0 then vals[%s] = {%s} else for i=1,#l do l[i] = l[i] .. %s .. %s end end end\n", qk, qk, qv, qs, qv)
			}
		}
		b.WriteString("      local enc = encode_query(vals)\n")
		b.WriteString("      if enc == \"\" then\n")
		b.WriteString("        headers:replace(\":path\", base)\n")
		b.WriteString("      else\n")
		b.WriteString("        headers:replace(\":path\", base .. \"?\" .. enc)\n")
		b.WriteString("      end\n")
		b.WriteString("    end\n")
		b.WriteString("  end\n")
	}

	if methodRewrite != "" {
		fmt.Fprintf(&b, "  headers:replace(\":method\", %s)\n", luaQuoteString(methodRewrite))
	}
	b.WriteString("end\n")
	return b.String()
}

// tryOffloadStaticRequestRewritePolicies offloads RestApi routes whose policy chain
// contains only unconditional static request-rewrite policies (queryRewrite
// Add/Replace/Remove/Append and/or methodRewrite) to a per-route Envoy LuaPerRoute
// filter, disabling ext_proc completely. Fail closed on any unsupported feature.
func (t *Translator) tryOffloadStaticRequestRewritePolicies(
	r *route.Route,
	routeKey string,
	rdcRoute *models.Route,
	rdc *models.RuntimeDeployConfig,
) bool {
	if r == nil || r.GetRoute() == nil || rdcRoute == nil || rdc == nil {
		return false
	}
	if !t.routerConfig.PolicyEngine.EnableEmptyChainBypass {
		return false
	}
	if rdc.Metadata.Kind != string(models.KindRestApi) {
		return false
	}
	if !models.IsDirectlyResolved(rdc.EffectiveResolverName(rdcRoute)) {
		return false
	}
	if rdcRoute.ErrorFormat != "" {
		return false
	}
	if rdcRoute.Upstream.UseClusterHeader && rdcRoute.Upstream.DefaultCluster == "" {
		return false
	}
	if t.config != nil {
		if t.config.TracingConfig.Enabled || isStaticHandleUpstreamFaultsEnabledForRewrite(t.config) {
			return false
		}
	}
	chain, ok := rdc.PolicyChains[rdc.EffectiveCanonicalChainKey(routeKey, rdcRoute)]
	if !ok || chain == nil || len(chain.Policies) == 0 {
		return false
	}
	if len(chain.FaultPolicies) > 0 {
		return false
	}

	var rules []staticQueryRule
	methodRewrite := ""
	hasRewrite := false
	for _, p := range chain.Policies {
		if p.ExecutionCondition != nil {
			return false
		}
		if p.Name != "request-rewrite" || !isSupportedRequestRewriteVersion(p.Version) {
			return false
		}
		parsed, ok := parseStaticRequestRewritePolicy(p.Params)
		if !ok {
			return false
		}
		rules = append(rules, parsed.queryRules...)
		if parsed.methodRewrite != "" {
			methodRewrite = parsed.methodRewrite
		}
		hasRewrite = true
	}
	if !hasRewrite {
		return false
	}

	script := buildStaticRewriteLuaScript(rules, methodRewrite)

	// Build both filter overrides before mutating r so a failure leaves r untouched.
	extProcOff, err := disabledFilterConfig()
	if err != nil {
		t.logger.Warn("Failed to build ext_proc override for static request-rewrite offload; keeping policy engine",
			"route", routeKey, "error", err)
		return false
	}
	luaOverride, err := anypb.New(&luav3.LuaPerRoute{
		Override: &luav3.LuaPerRoute_SourceCode{
			SourceCode: &core.DataSource{
				Specifier: &core.DataSource_InlineString{
					InlineString: script,
				},
			},
		},
	})
	if err != nil {
		t.logger.Warn("Failed to build lua override for static request-rewrite offload; keeping policy engine",
			"route", routeKey, "error", err)
		return false
	}

	if r.TypedPerFilterConfig == nil {
		r.TypedPerFilterConfig = map[string]*anypb.Any{}
	}
	r.TypedPerFilterConfig[constants.ExtProcFilterName] = extProcOff
	r.TypedPerFilterConfig[constants.LuaFilterName] = luaOverride
	if cluster, ok := rdcRoute.Upstream.PinnedCluster(); ok {
		r.GetRoute().ClusterSpecifier = &route.RouteAction_Cluster{Cluster: cluster}
	}
	return true
}
