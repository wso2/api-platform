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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package publishers

import (
	"encoding/json"
	"strconv"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
)

// callerField maps one caller analytics key onto the field name a publisher exports and
// the value kind it is exported as.
type callerField struct {
	key  string
	name string
	kind byte // 's' string, 'b' bool, 'i' integer
}

// callerFields lists every caller key the analytics policy writes, in export order.
var callerFields = []callerField{
	{dto.PropKeyCallerSubjectType, "subject_type", 's'},
	{dto.PropKeyCallerSubjectSource, "subject_source", 's'},
	{dto.PropKeyCallerActorID, "actor_id", 's'},
	{dto.PropKeyCallerActorType, "actor_type", 's'},
	{dto.PropKeyCallerActorSource, "actor_source", 's'},
	{dto.PropKeyCallerActorExternal, "actor_external", 'b'},
	{dto.PropKeyCallerActorSynthesised, "actor_synthesised", 'b'},
	{dto.PropKeyCallerActorChain, "actor_chain", 's'},
	{dto.PropKeyCallerDelegationDepth, "delegation_depth", 'i'},
	{dto.PropKeyCallerExternalInChain, "external_in_chain", 'b'},
	{dto.PropKeyCallerTrustTier, "trust_tier", 's'},
	{dto.PropKeyCallerKeyManager, "key_manager", 's'},
	{dto.PropKeyCallerDelegation, "delegation", 's'},
}

// authorizationFields lists the authorization decision keys, in export order: the last
// decision made on the request and by which policy; then every decision, as a JSON array
// ('j': exported as the string by OTel, as a list to Moesif); then how many decisions the list
// is missing ('i', present only when it is incomplete).
var authorizationFields = []callerField{
	{dto.PropKeyAuthorizationDecision, "decision", 's'},
	{dto.PropKeyAuthorizationReason, "reason", 's'},
	{dto.PropKeyAuthorizationPolicy, "policy", 's'},
	{dto.PropKeyAuthorizationPolicyVersion, "policy_version", 's'},
	{dto.PropKeyAuthorizationDecisions, "decisions", 'j'},
	{dto.PropKeyAuthorizationDecisionsOmitted, "decisions_omitted", 'i'},
}

// authorizationAnalyticsFields returns the decision recorded on an event, keyed by export name;
// nil when no policy decided on the request.
func authorizationAnalyticsFields(props map[string]interface{}) map[string]interface{} {
	var out map[string]interface{}
	for _, f := range authorizationFields {
		s, ok := props[f.key].(string)
		if !ok || s == "" {
			continue
		}
		var v interface{} = s
		switch f.kind {
		case 'j':
			var list []interface{}
			if err := json.Unmarshal([]byte(s), &list); err != nil {
				continue // not a list the engine wrote: leave it out rather than export junk
			}
			v = list
		case 'i':
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				continue
			}
			v = n
		}
		if out == nil {
			out = make(map[string]interface{}, len(authorizationFields))
		}
		out[f.name] = v
	}
	return out
}

// callerAnalyticsFields returns the caller context recorded on an event, keyed by export
// name, with booleans and the depth typed. It is nil when the event has no caller (the
// request was not authenticated by a policy that derives one), so publishers add nothing.
// A value of the wrong type or an unparsable number is left out rather than guessed.
func callerAnalyticsFields(props map[string]interface{}) map[string]interface{} {
	if len(props) == 0 {
		return nil
	}
	var out map[string]interface{}
	set := func(name string, v interface{}) {
		if out == nil {
			out = make(map[string]interface{}, len(callerFields))
		}
		out[name] = v
	}
	for _, f := range callerFields {
		raw, ok := props[f.key]
		if !ok || raw == nil {
			continue
		}
		switch f.kind {
		case 's':
			if s, ok := raw.(string); ok && s != "" {
				set(f.name, s)
			}
		case 'b':
			switch v := raw.(type) {
			case bool:
				set(f.name, v)
			case string:
				if b, err := strconv.ParseBool(v); err == nil {
					set(f.name, b)
				}
			}
		case 'i':
			switch v := raw.(type) {
			case int:
				set(f.name, int64(v))
			case int64:
				set(f.name, v)
			case float64:
				set(f.name, int64(v))
			case string:
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					set(f.name, n)
				}
			}
		}
	}
	return out
}
