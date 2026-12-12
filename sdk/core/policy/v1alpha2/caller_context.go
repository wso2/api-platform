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

// CallerType is the kind of party behind a request: a person, an AI agent or an application.
type CallerType string

// Caller types. A party the gateway could not classify is CallerTypeUnknown.
const (
	CallerTypeUser        CallerType = "user"
	CallerTypeAgent       CallerType = "agent"
	CallerTypeApplication CallerType = "application"
	CallerTypeUnknown     CallerType = "unknown"
)

// Known returns t when it is one of the four caller types, otherwise CallerTypeUnknown. An empty
// or unrecognised value never reaches a condition, a metric or a policy decision as free text.
func (t CallerType) Known() CallerType {
	switch t {
	case CallerTypeUser, CallerTypeAgent, CallerTypeApplication:
		return t
	}
	return CallerTypeUnknown
}

// TypeSource says where a party's CallerType came from. It says where, not how far to trust it.
type TypeSource string

// Type sources.
const (
	TypeSourceClaim          TypeSource = "claim"            // a type mapping or rule matched a token claim
	TypeSourceLookup         TypeSource = "lookup"           // the registry answered 200
	TypeSourceLookupNotFound TypeSource = "lookup_not_found" // the registry answered 404; notFoundMeans was applied
	TypeSourceNone           TypeSource = "none"             // nothing typed the party
)

// Known returns s when it is one of the four type sources, otherwise TypeSourceNone.
func (s TypeSource) Known() TypeSource {
	switch s {
	case TypeSourceClaim, TypeSourceLookup, TypeSourceLookupNotFound:
		return s
	}
	return TypeSourceNone
}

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

// CallerContext describes the caller: the parties behind the request. That is the subject (whom
// the token is about) and, when someone acts for the subject, the actor and any earlier actors.
// It describes and never denies. Fields are the facts the authentication policy established;
// methods work values out from them.
type CallerContext struct {
	Subject           string        // the subject's id: the same value as the auth layer's Subject
	Issuer            string        // the token's issuer: the same value as the auth layer's Issuer
	SubjectType       CallerType    // the subject's type
	SubjectTypeSource TypeSource    // where SubjectType came from
	Actor             *ActorInfo    // the acting party; nil for a direct call
	ActorChain        []ActorInfo   // inner actors, outermost first, excluding Actor; audit only
	Delegated         bool          // the token carries a non-null act, or an actor was synthesised
	DelegationDepth   int           // 0 direct; 1 + len(ActorChain) when Actor != nil (capped)
	ChainTruncated    bool          // act nesting exceeded MaxDelegationDepth
	ExternalInChain   bool          // any actor (outer or inner) has External=true
	TrustTier         string        // the matched tier's name; "" when no tier matched
	KeyManager        string        // key manager / introspection provider that verified the token
	SubjectLookup     LookupOutcome // LookupNone when no lookup was attempted
}

// ActorInfo is one party in the delegation chain.
type ActorInfo struct {
	Subject     string        // act.sub (or the synthesised claim value)
	Issuer      string        // act.iss, "" if absent
	ClientID    string        // act.client_id, "" if absent
	Type        CallerType    // the actor's type
	TypeSource  TypeSource    // where Type came from
	External    bool          // issued by another issuer than the token
	Malformed   bool          // act was not an object with a non-empty string sub
	Synthesised bool          // built by caller.actorFromClaims
	Lookup      LookupOutcome // outermost actor only
}

// Delegation says how a call was delegated, and so how far its chain can be trusted.
type Delegation string

// Delegation values. Every signal that reports the caller (analytics, metrics) uses these.
const (
	DelegationDirect      Delegation = "direct"      // no actor: the subject called itself
	DelegationDelegated   Delegation = "delegated"   // a readable act chain names the actor
	DelegationSynthesised Delegation = "synthesised" // the actor was taken from a claim (actorFromClaims), not act
	DelegationTruncated   Delegation = "truncated"   // act nesting exceeded MaxDelegationDepth
	DelegationMalformed   Delegation = "malformed"   // act is present but unreadable
)

// Delegation classifies the call. The least trustworthy condition wins: a malformed act, then a
// truncated chain, then a synthesised actor. A nil caller is a direct call.
func (c *CallerContext) Delegation() Delegation {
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

// ActingType is the type of the party making the call: the actor's type when someone acts for
// the subject, otherwise the subject's. It is always one of the four CallerType values: a nil
// caller, or an empty or unrecognised type, reads as CallerTypeUnknown.
func (c *CallerContext) ActingType() CallerType {
	if c == nil {
		return CallerTypeUnknown
	}
	if c.Actor != nil {
		return c.Actor.Type.Known()
	}
	return c.SubjectType.Known()
}

// Agent is the id of the agent in the request, or "": the actor's id when the actor is an agent,
// otherwise the subject's id when the subject is an agent. To ask whether an agent is making the
// call, compare ActingType with CallerTypeAgent instead: when an agent subject has a non-agent
// actor, Agent is the subject while the acting party is not an agent.
func (c *CallerContext) Agent() string {
	switch {
	case c == nil:
		return ""
	case c.Actor != nil && c.Actor.Type == CallerTypeAgent:
		return c.Actor.Subject
	case c.SubjectType == CallerTypeAgent:
		return c.Subject
	}
	return ""
}

// User is the subject's id when the subject is a person, otherwise "".
func (c *CallerContext) User() string {
	if c == nil || c.SubjectType != CallerTypeUser {
		return ""
	}
	return c.Subject
}

// ExternalActor reports whether the acting party was vouched for by another identity provider:
// its act.iss differs from the token's issuer. Inner actors don't count; see ExternalInChain.
func (c *CallerContext) ExternalActor() bool {
	return c != nil && c.Actor != nil && c.Actor.External
}

// Clone returns a deep copy, or nil for a nil caller. Cached verdicts are shared across requests,
// so a policy must clone before changing anything.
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

// UnknownCaller returns the all-unknown caller: no subject, no actor, depth 0, no tier.
func UnknownCaller() CallerContext {
	return CallerContext{SubjectType: CallerTypeUnknown, SubjectTypeSource: TypeSourceNone}
}

// maxAuthLayers bounds the walk through AuthContext.Previous.
const maxAuthLayers = 64

// CallerLayer returns the auth layer the caller came from: the newest authenticated layer that
// carries a Caller, walking from the head through Previous. Nil if no layer does. Only the
// policies that classify callers (jwt-auth, mcp-auth, opaque-token-auth) set Caller, and they
// set it on every success, so a later layer without one (api-key-auth, basic-auth, mtls-auth, a
// backend credential such as aws-authentication, or a failed check) does not hide the caller.
func CallerLayer(ac *AuthContext) *AuthContext {
	for n, hops := ac, 0; n != nil && hops < maxAuthLayers; n, hops = n.Previous, hops+1 {
		if n.Authenticated && n.Caller != nil {
			return n
		}
	}
	return nil
}

// ResolveCaller returns a copy of the caller on CallerLayer(ac), with ok=true. When no layer
// carries a caller (the request was not authenticated, or only by api-key-auth, basic-auth or
// mtls-auth), it returns UnknownCaller() and ok=false.
func ResolveCaller(ac *AuthContext) (CallerContext, bool) {
	n := CallerLayer(ac)
	if n == nil {
		return UnknownCaller(), false
	}
	return *n.Caller.Clone(), true
}

// Parameter isolation states, set once by the policy engine.
const (
	paramIsolationUnset int32 = iota
	paramIsolationInactive
	paramIsolationActive
)

var paramIsolation atomic.Int32

// SetParamIsolationActive is called once by the policy engine at start-up to say whether
// API parameters are restricted to each policy's declared names. Later calls are ignored.
func SetParamIsolationActive(active bool) {
	v := paramIsolationInactive
	if active {
		v = paramIsolationActive
	}
	paramIsolation.CompareAndSwap(paramIsolationUnset, v)
}

// ParamIsolationActive reports whether the engine drops undeclared API parameters, so a
// system parameter can no longer be overridden from an API. False on older engines.
func ParamIsolationActive() bool {
	return paramIsolation.Load() == paramIsolationActive
}
