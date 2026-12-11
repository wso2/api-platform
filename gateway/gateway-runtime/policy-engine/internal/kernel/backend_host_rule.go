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

package kernel

import (
	"encoding/json"
	"net"
	"sync"

	"github.com/wso2/api-platform/httpkit/netguard"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// Policies see the engine's own check through BackendInfo.AllowsHost, so a policy that checks a
// templated Backend's host before naming it decides exactly as the engine does here.
func init() {
	policy.SetBackendHostCheck(templatedHostAllowed)
}

// compiledHostRules caches each distinct hostname rule compiled once. The rule comes from the
// gateway's network access control, so there are only ever a few, and they change only when the
// controller restarts with new settings.
var compiledHostRules sync.Map // rule key -> compiledHostRule

type compiledHostRule struct {
	rule *netguard.HostRule
	ok   bool
}

// hostRuleKey identifies a rule unambiguously: the mode and the hostname list JSON-encoded, so no
// two different lists share a key however their patterns are written (a pattern may contain any
// character, a newline or a comma included).
func hostRuleKey(rule *policy.BackendHostRule) string {
	key, _ := json.Marshal(struct {
		Mode      string   `json:"mode"`
		Hostnames []string `json:"hostnames"`
	}{rule.Mode, rule.Hostnames})
	return string(key)
}

// templatedHostAllowed reports whether the host a templated Backend's key expanded to passes
// the network access control's hostname rule: the same netguard rule the controller checks an
// upstream URL against when it is saved. authority is host or host:port. No rule permits every
// host; a rule that doesn't compile permits none, so a bad rule never opens the door.
func templatedHostAllowed(rule *policy.BackendHostRule, authority string) bool {
	if rule == nil {
		return true
	}
	key := hostRuleKey(rule)
	cached, found := compiledHostRules.Load(key)
	if !found {
		compiled, err := netguard.CompileHostRule(rule.Mode, rule.Hostnames)
		cached, _ = compiledHostRules.LoadOrStore(key, compiledHostRule{rule: compiled, ok: err == nil})
	}
	c := cached.(compiledHostRule)
	if !c.ok {
		return false
	}
	host := authority
	if h, _, err := net.SplitHostPort(authority); err == nil {
		host = h
	}
	return c.rule.Allows(host)
}
