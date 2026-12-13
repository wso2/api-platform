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

// Derived is the claim-only result of steps 1–6, stored with a cached verdict or introspection
// entry. It is shared across requests: never modify it; Finish clones.
type Derived struct {
	Caller *policy.CallerContext
	// Ids for the lookup (step 7), read from each party's idClaim. Empty when not resolvable.
	subjectID string
	actorID   string
}

// Derive runs steps 1–6 on verified claims. cfg may be nil (no caller block): the chain is still
// filled structurally and every type stays unknown. tokenIssuer is the token's iss, or for an
// opaque token raw["iss"] else the provider's issuer.
func Derive(claims map[string]any, cfg *Config, tokenIssuer, keyManager string) *Derived {
	c := &policy.CallerContext{
		SubjectType:       policy.CallerTypeUnknown,
		SubjectTypeSource: policy.TypeSourceNone,
		KeyManager:        keyManager,
	}
	tokIss := normaliseIssuer(tokenIssuer)

	// Step 1: chain.
	actors := walkAct(claims, c)
	if len(actors) == 0 && cfg != nil && cfg.ActorFromClaims != nil && !c.Delegated {
		afc := cfg.ActorFromClaims
		if v, ok := resolve(claims, afc.Claim).(string); ok && v != "" && v != stringClaim(claims, "sub") && allHold(afc.Match, claims, nil) {
			actors = []policy.ActorInfo{{Subject: v, Synthesised: true}}
			c.Delegated = true
		}
	}

	// Step 2: external.
	noIssuer := false
	for i := range actors {
		a := &actors[i]
		if a.Malformed && a.Subject == "" {
			continue
		}
		// An actor without act.iss is taken to come from the token's issuer.
		switch {
		case tokIss == "":
			if i == 0 {
				noIssuer = true
			}
		case a.Issuer != "":
			a.External = normaliseIssuer(a.Issuer) != tokIss
		}
		if a.External {
			c.ExternalInChain = true
		}
	}

	// Step 3: subject type: the subjectType mapping, then the subject rules.
	if cfg != nil {
		if t, ok := typeFrom(cfg.SubjectType, cfg.Subject, claims, c); ok {
			c.SubjectType, c.SubjectTypeSource = t, policy.TypeSourceClaim
		}
	}

	// Step 4: actor type. Every path is read from the token root, so the mapping and the rules
	// describe the acting party (actors[0]) only. Inner actors stay unknown: they are reported,
	// and no decision is made on them.
	for i := range actors {
		actors[i].Type, actors[i].TypeSource = policy.CallerTypeUnknown, policy.TypeSourceNone
	}
	if cfg != nil && len(actors) > 0 && !actors[0].Malformed {
		if t, ok := typeFrom(cfg.ActorType, cfg.Actor, claims, c); ok {
			actors[0].Type, actors[0].TypeSource = t, policy.TypeSourceClaim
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
			if allHold(t.Match, claims, c) {
				c.TrustTier = t.Name
				break
			}
		}
	}

	d := &Derived{Caller: c}
	// Ids for step 7. A disabled lookup records nothing: no ids, and the outcome stays
	// LookupNone ("no lookup attempted"), as Finish leaves it.
	if cfg != nil && cfg.Lookup != nil && cfg.Lookup.Enabled {
		if cfg.Lookup.Subject != nil {
			d.subjectID, _ = resolve(claims, cfg.Lookup.Subject.IDClaim).(string)
		}
		if c.Actor != nil && cfg.Lookup.Actor != nil && !c.Actor.Malformed {
			switch {
			case c.Actor.External:
				c.Actor.Lookup = policy.LookupSkippedExternal
			case noIssuer:
				c.Actor.Lookup = policy.LookupSkippedNoIssuer
			case c.Actor.Synthesised:
				d.actorID = c.Actor.Subject
			default:
				d.actorID, _ = resolve(claims, cfg.Lookup.Actor.IDClaim).(string)
			}
		}
	}
	return d
}

// walkAct reads act, act.act, ... and returns the actors. A level that is
// not an object with a non-empty string sub (a string, a number, an array, an object without
// sub) is kept as a Malformed entry, counted in the depth, and ends the walk. ChainTruncated
// means only that the chain went past MaxDelegationDepth.
func walkAct(claims map[string]any, c *policy.CallerContext) []policy.ActorInfo {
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
func typeFrom(tm *TypeMap, rules []Rule, claims map[string]any, c *policy.CallerContext) (policy.CallerType, bool) {
	if t, ok := mapType(tm, claims); ok {
		return t, true
	}
	for i := range rules {
		if allHold(rules[i].Match, claims, c) {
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

func allHold(conds []Condition, base map[string]any, c *policy.CallerContext) bool {
	for i := range conds {
		if !holds(&conds[i], base, c) {
			return false
		}
	}
	return true
}

func holds(cond *Condition, base map[string]any, c *policy.CallerContext) bool {
	switch {
	case cond.ExternalActor:
		return c != nil && c.Actor != nil && c.Actor.External
	case cond.ExternalInChain:
		return c != nil && c.ExternalInChain
	}
	v := resolve(base, cond.Path)
	if cond.Present {
		return v != nil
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

// Attach puts the caller on the auth layer the policy authenticated, copying the layer's Subject
// and Issuer into it, so the caller's ids always match what the layer (and analytics) report.
// Call it once the caller is final (after Finish). A nil layer or caller does nothing.
//
// Attach writes to c, so c must belong to this request alone: pass the copy Finish returns, never
// a caller held in a cache or shared between requests. Set the layer's Subject and Issuer before
// calling Attach, and don't change them afterwards, or the caller's copies go stale.
func Attach(layer *policy.AuthContext, c *policy.CallerContext) {
	if layer == nil || c == nil {
		return
	}
	c.Subject, c.Issuer = layer.Subject, layer.Issuer
	layer.Caller = c
}
