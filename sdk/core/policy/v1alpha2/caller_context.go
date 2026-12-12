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

package policyv1alpha2

import "sync/atomic"

// Caller types.
const (
	CallerTypeUser        = "user"
	CallerTypeAgent       = "agent"
	CallerTypeApplication = "application"
	CallerTypeUnknown     = "unknown"
)

// Type sources: where a party's type came from.
const (
	TypeSourceClaim          = "claim"
	TypeSourceLookup         = "lookup"
	TypeSourceLookupNotFound = "lookup_not_found"
	TypeSourceNone           = "none"
)

// MaxDelegationDepth caps the act chain walk. Deeper chains are truncated.
const MaxDelegationDepth = 10

// LookupOutcome is the result of a registry lookup for one party.
type LookupOutcome string

// Lookup outcomes. The empty value means no lookup was attempted.
const (
	LookupNone            LookupOutcome = ""
	LookupHit             LookupOutcome = "hit"
	LookupFetched         LookupOutcome = "fetched"
	LookupNotFound        LookupOutcome = "not_found"
	LookupError           LookupOutcome = "error"
	LookupTimeout         LookupOutcome = "timeout"
	LookupShed            LookupOutcome = "shed"
	LookupBreakerOpen     LookupOutcome = "breaker_open"
	LookupSkippedExternal LookupOutcome = "skipped_external"
	LookupSkippedNoIssuer LookupOutcome = "skipped_no_issuer"
	LookupDisabled        LookupOutcome = "disabled"
)

// CallerContext says what kind of caller made the request and who acts for whom.
// It describes and never denies.
type CallerContext struct {
	SubjectType       string        // user | agent | application | unknown
	SubjectTypeSource string        // claim | lookup | lookup_not_found | none
	Actor             *ActorInfo    // the acting party; nil = direct call
	ActorChain        []ActorInfo   // inner actors, outermost first, excluding Actor; audit only
	Delegated         bool          // the token carries a non-null act, or an actor was synthesised
	DelegationDepth   int           // 0 direct; 1 + len(ActorChain) when Actor != nil (capped)
	ChainTruncated    bool          // act nesting exceeded MaxDelegationDepth
	ExternalInChain   bool          // any actor (outer or inner) has External=true
	TrustTier         string        // "" when no tier matched
	KeyManager        string        // key manager / introspection provider that verified the token
	SubjectLookup     LookupOutcome // "" when no lookup was attempted
}

// ActorInfo is one party in the delegation chain.
type ActorInfo struct {
	Subject     string        // act.sub (or the synthesised claim value)
	Issuer      string        // act.iss, "" if absent
	ClientID    string        // act.client_id, "" if absent
	Type        string        // user | agent | application | unknown
	TypeSource  string        // claim | lookup | lookup_not_found | none
	External    bool          // issued by another issuer than the token
	Malformed   bool          // act was not an object with a non-empty string sub
	Synthesised bool          // built by caller.actorFromClaims
	Lookup      LookupOutcome // outermost actor only
}

// Delegation values: how far a delegated call's chain can be trusted. Every signal that
// reports the caller (analytics, audit) uses these, from CallerContext.Delegation.
const (
	DelegationDirect      = "direct"      // no actor: the subject called itself
	DelegationDelegated   = "delegated"   // a readable act chain names the actor
	DelegationSynthesised = "synthesised" // the actor was taken from a claim (actorFromClaims), not act
	DelegationTruncated   = "truncated"   // act nesting exceeded MaxDelegationDepth
	DelegationMalformed   = "malformed"   // act is present but unreadable
)

// Delegation classifies the call. The least trustworthy condition wins: a malformed act,
// then a truncated chain, then a synthesised actor.
func (c *CallerContext) Delegation() string {
	switch {
	case c == nil:
		return DelegationDirect
	case c.Actor != nil && c.Actor.Malformed:
		return DelegationMalformed
	case c.ChainTruncated:
		return DelegationTruncated
	case c.Actor != nil && c.Actor.Synthesised:
		return DelegationSynthesised
	case c.Delegated:
		return DelegationDelegated
	}
	return DelegationDirect
}

// UnknownCaller returns the all-unknown context: no actor, depth 0, no tier.
func UnknownCaller() CallerContext {
	return CallerContext{SubjectType: CallerTypeUnknown, SubjectTypeSource: TypeSourceNone}
}

// Clone returns a deep copy. Cached verdicts are shared across requests, so a policy must
// clone before changing anything.
func (c *CallerContext) Clone() *CallerContext {
	if c == nil {
		return nil
	}
	out := *c
	if c.Actor != nil {
		a := *c.Actor
		out.Actor = &a
	}
	if c.ActorChain != nil {
		out.ActorChain = append([]ActorInfo(nil), c.ActorChain...)
	}
	return &out
}

// ResolveAuthNode returns the first node with Authenticated=true, walking from the head
// through Previous. The first authenticated layer describes the request. Nil if none.
func ResolveAuthNode(ac *AuthContext) *AuthContext {
	for n, hops := ac, 0; n != nil && hops < 64; n, hops = n.Previous, hops+1 {
		if n.Authenticated {
			return n
		}
	}
	return nil
}

// ResolveCaller returns a copy of the caller on the first authenticated node, with ok=true.
// If there is no authenticated node, or that node has no Caller (api-key-auth, basic-auth,
// mtls-auth), it returns UnknownCaller() and ok=false.
func ResolveCaller(ac *AuthContext) (CallerContext, bool) {
	n := ResolveAuthNode(ac)
	if n == nil || n.Caller == nil {
		return UnknownCaller(), false
	}
	return *n.Caller.Clone(), true
}

// ActingType is the type of the party making the call: the actor's type if there is an actor,
// else the subject's. For the all-unknown caller it is "unknown".
func (c CallerContext) ActingType() string {
	if c.Actor != nil {
		return c.Actor.Type
	}
	return c.SubjectType
}

// AgentID is the acting party's id if its type is agent; else subject if the subject is an
// agent; else "". The subject id is not part of CallerContext, so it is passed in.
func (c CallerContext) AgentID(subject string) string {
	if c.Actor != nil && c.Actor.Type == CallerTypeAgent {
		return c.Actor.Subject
	}
	if c.SubjectType == CallerTypeAgent {
		return subject
	}
	return ""
}

var paramIsolation atomic.Int32 // 0 unset, 1 inactive, 2 active

// SetParamIsolationActive is called once by the policy engine at start-up to say whether
// API parameters are restricted to each policy's declared names. Later calls are ignored.
func SetParamIsolationActive(active bool) {
	v := int32(1)
	if active {
		v = 2
	}
	paramIsolation.CompareAndSwap(0, v)
}

// ParamIsolationActive reports whether the engine drops undeclared API parameters, so a
// system parameter can no longer be overridden from an API. False on older engines.
func ParamIsolationActive() bool {
	return paramIsolation.Load() == 2
}
