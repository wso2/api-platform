/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package callerctx

import (
	"encoding/json"
	"strconv"
	"strings"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// Derive builds the caller from verified claims. cfg may be nil (no caller block): the chain is
// still filled structurally and every type stays unknown. tokenIssuer is the token's iss, or for
// an opaque token raw["iss"] else the provider's issuer.
//
// The result depends only on the claims and cfg, so it is stored with a cached verdict or
// introspection entry and shared across requests: never modify it. Attach copies it.
func Derive(claims map[string]any, cfg *Config, tokenIssuer, keyManager string) *policy.CallerContext {
	c := &policy.CallerContext{
		SubjectType: policy.CallerTypeUnknown,
		KeyManager:  keyManager,
	}
	tokIss := normaliseIssuer(tokenIssuer)

	// Step 1: chain.
	facts := tierFacts{caller: c}
	actors := walkAct(claims, &facts)
	if len(actors) == 0 && cfg != nil && cfg.ActorFromClaims != nil && !c.Delegated {
		afc := cfg.ActorFromClaims
		if v, ok := resolve(claims, afc.Claim).(string); ok && v != "" && v != stringClaim(claims, "sub") && allHold(afc.Match, claims, nil) {
			actors = []policy.ActorInfo{{Subject: v, Synthesised: true}}
			c.Delegated = true
		}
	}

	// Step 2: external.
	for i := range actors {
		a := &actors[i]
		if a.Malformed || (tokIss == "" && !a.Synthesised) {
			facts.markUnknown(i)
		}
		if a.Malformed && a.Subject == "" {
			continue
		}
		// An actor without act.iss is taken to come from the token's issuer.
		if tokIss != "" && a.Issuer != "" {
			a.External = normaliseIssuer(a.Issuer) != tokIss
		}
		if a.External {
			c.ExternalInChain = true
		}
	}

	// Step 3: subject type: subjectTypeMap, then subjectTypeRules.
	if cfg != nil {
		if t, ok := typeFrom(cfg.SubjectTypeMap, cfg.SubjectTypeRules, claims); ok {
			c.SubjectType = t
		}
	}

	// Step 4: actor type. Every path is read from the token root, so the mapping and the rules
	// describe the acting party (actors[0]) only. Inner actors stay unknown: they are reported,
	// and no decision is made on them.
	for i := range actors {
		actors[i].Type = policy.CallerTypeUnknown
	}
	if cfg != nil && len(actors) > 0 && !actors[0].Malformed {
		if t, ok := typeFrom(cfg.ActorTypeMap, cfg.ActorTypeRules, claims); ok {
			actors[0].Type = t
		}
	}

	if len(actors) > 0 {
		first := actors[0]
		c.Actor = &first
		if len(actors) > 1 {
			c.ActorChain = append([]policy.ActorInfo(nil), actors[1:]...)
		}
		c.DelegationDepth = len(actors)
	}

	// Step 5: tier (external facts are known now).
	if cfg != nil {
		for _, t := range cfg.Tiers {
			if allHold(t.Match, claims, &facts) {
				c.TrustTier = t.Name
				break
			}
		}
	}

	return c
}

// tierFacts keeps uncertainty local to tier matching. An unknown origin cannot
// satisfy a negative test, but does not hide evidence of an external actor.
type tierFacts struct {
	caller                     *policy.CallerContext
	actorUnknown, chainUnknown bool
}

func (f *tierFacts) markUnknown(level int) {
	f.chainUnknown = true
	if level == 0 {
		f.actorUnknown = true
	}
}

// walkAct reads act, act.act, ... and returns the actors. A level that is
// not an object with a non-empty string sub (a string, a number, an array, an object without
// sub) is kept as a Malformed entry, counted in the depth, and ends the walk. ChainTruncated
// means only that the chain went past MaxDelegationDepth.
func walkAct(claims map[string]any, facts *tierFacts) []policy.ActorInfo {
	c := facts.caller
	raw, present := claims["act"]
	if !present || raw == nil {
		return nil
	}
	c.Delegated = true
	var actors []policy.ActorInfo
	cur := raw
	for level := 0; cur != nil; level++ {
		if level >= policy.MaxDelegationDepth {
			c.ChainTruncated = true
			break
		}
		switch v := cur.(type) {
		case map[string]any:
			sub, ok := v["sub"].(string)
			if !ok || sub == "" {
				// Malformed at any level is kept, never dropped (D11): the chain ends here.
				actors = append(actors, policy.ActorInfo{Malformed: true})
				return actors
			}
			iss, _ := v["iss"].(string)
			// Omission means the token issuer. An explicitly invalid issuer does not.
			if _, supplied := v["iss"]; supplied && strings.TrimSpace(iss) == "" {
				facts.markUnknown(level)
			}
			cid, _ := v["client_id"].(string)
			actors = append(actors, policy.ActorInfo{Subject: sub, Issuer: iss, ClientID: cid})
			cur = v["act"]
		case string:
			// WSO2 IS impersonation tokens carry act as a string.
			actors = append(actors, policy.ActorInfo{Subject: v, Malformed: true})
			return actors
		default:
			actors = append(actors, policy.ActorInfo{Malformed: true})
			return actors
		}
	}
	return actors
}

func normaliseIssuer(s string) string {
	return strings.TrimSuffix(s, "/")
}

func stringClaim(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// resolve walks a path of object keys. A path that meets anything but an object before its
// last segment does not resolve (nil).
func resolve(base map[string]any, path []string) any {
	if base == nil || len(path) == 0 {
		return nil
	}
	var cur any = base
	for _, seg := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[seg]
		if !ok {
			return nil
		}
	}
	return cur
}

// typeFrom returns the type the mapping gives, else the type of the first rule whose conditions
// all hold, else ok=false.
func typeFrom(tm *TypeMap, rules []Rule, claims map[string]any) (policy.CallerType, bool) {
	if t, ok := mapType(tm, claims); ok {
		return t, true
	}
	for i := range rules {
		if allHold(rules[i].Match, claims, nil) {
			return rules[i].Type, true
		}
	}
	return "", false
}

// mapType reads the mapping's claim. A scalar gives the type its value is listed under. A list
// gives a type only when every listed element it holds means the same type: ["agent", "user"]
// is ambiguous and gives none. Unlisted values and other shapes give none.
func mapType(tm *TypeMap, claims map[string]any) (policy.CallerType, bool) {
	if tm == nil {
		return "", false
	}
	v := resolve(claims, tm.Path)
	if list, ok := v.([]any); ok {
		var found policy.CallerType
		for _, item := range list {
			s, ok := scalarString(item)
			if !ok {
				continue
			}
			t, ok := tm.Values[s]
			if !ok {
				continue
			}
			if found != "" && found != t {
				return "", false
			}
			found = t
		}
		return found, found != ""
	}
	s, ok := scalarString(v)
	if !ok {
		return "", false
	}
	t, ok := tm.Values[s]
	return t, ok
}

func allHold(conds []Condition, base map[string]any, facts *tierFacts) bool {
	for i := range conds {
		if !holds(&conds[i], base, facts) {
			return false
		}
	}
	return true
}

func holds(cond *Condition, base map[string]any, facts *tierFacts) bool {
	if cond.ExternalActor || cond.ExternalInChain {
		if facts == nil || facts.caller == nil {
			return false
		}
		c := facts.caller
		if cond.ExternalActor {
			external := c.Actor != nil && c.Actor.External
			if cond.Negate {
				return !external && !facts.actorUnknown
			}
			return external
		}
		if cond.Negate {
			return !c.ExternalInChain && !c.ChainTruncated && !facts.chainUnknown
		}
		return c.ExternalInChain
	}
	v := resolve(base, cond.Path)
	if cond.Present {
		return (v != nil) != cond.Negate
	}
	if list, ok := v.([]any); ok {
		for _, item := range list {
			if scalarMatches(cond, item) {
				return true
			}
		}
		return false
	}
	return scalarMatches(cond, v)
}

func scalarMatches(cond *Condition, v any) bool {
	s, ok := scalarString(v)
	if !ok {
		return false
	}
	if cond.Pattern != nil {
		return cond.Pattern.MatchString(s)
	}
	for _, want := range cond.Values {
		if s == want {
			return true
		}
	}
	return false
}

func scalarString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return strconv.FormatFloat(f, 'f', -1, 64), true
		}
		return x.String(), true
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	}
	return "", false
}

// Attach puts a copy of the caller on the auth layer the policy authenticated, with the layer's
// Subject and Issuer, so the caller's ids always match what the layer (and analytics) report.
// c is never modified, so it may be the caller Derive returned and a cache holds; a nil c
// attaches the all-unknown caller. A nil layer does nothing. Set the layer's Subject and Issuer
// before calling Attach, and don't change them afterwards, or the caller's copies go stale.
func Attach(layer *policy.AuthContext, c *policy.CallerContext) {
	if layer == nil {
		return
	}
	out := c.Clone()
	if out == nil {
		u := policy.UnknownCaller()
		out = &u
	}
	out.Subject, out.Issuer = layer.Subject, layer.Issuer
	layer.Caller = out
}
