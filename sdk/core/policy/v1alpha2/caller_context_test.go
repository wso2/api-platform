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

import "testing"

func TestCallerContextDelegation(t *testing.T) {
	for want, c := range map[Delegation]*CallerContext{
		DelegationDirect:      {},
		DelegationDelegated:   {Delegated: true, Actor: &ActorInfo{Subject: "a"}},
		DelegationSynthesised: {Delegated: true, Actor: &ActorInfo{Subject: "a", Synthesised: true}},
		DelegationTruncated:   {Delegated: true, ChainTruncated: true, Actor: &ActorInfo{Subject: "a", Synthesised: true}},
		DelegationMalformed:   {Delegated: true, ChainTruncated: true, Actor: &ActorInfo{Malformed: true}},
	} {
		if got := c.Delegation(); got != want {
			t.Errorf("Delegation() = %q, want %q (%+v)", got, want, c)
		}
	}
	var none *CallerContext
	if got := none.Delegation(); got != DelegationDirect {
		t.Errorf("nil Delegation() = %q", got)
	}
}

// The worked-out values, for the running example's requests.
// Known keeps the closed values and turns anything else, including "", into unknown / none.
func TestKnown(t *testing.T) {
	for in, want := range map[CallerType]CallerType{
		CallerTypeUser: CallerTypeUser, CallerTypeAgent: CallerTypeAgent, CallerTypeApplication: CallerTypeApplication,
		CallerTypeUnknown: CallerTypeUnknown, "": CallerTypeUnknown, "robot": CallerTypeUnknown, "Agent": CallerTypeUnknown,
	} {
		if got := in.Known(); got != want {
			t.Errorf("CallerType(%q).Known() = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[TypeSource]TypeSource{
		TypeSourceClaim: TypeSourceClaim, TypeSourceLookup: TypeSourceLookup, TypeSourceLookupNotFound: TypeSourceLookupNotFound,
		TypeSourceNone: TypeSourceNone, "": TypeSourceNone, "guess": TypeSourceNone,
	} {
		if got := in.Known(); got != want {
			t.Errorf("TypeSource(%q).Known() = %q, want %q", in, got, want)
		}
	}
}

func TestCallerContextMethods(t *testing.T) {
	agent := func(id string) *ActorInfo { return &ActorInfo{Subject: id, Type: CallerTypeAgent} }
	for _, tc := range []struct {
		name     string
		c        *CallerContext
		acting   CallerType
		agent    string
		user     string
		external bool
	}{
		{"nil caller", nil, CallerTypeUnknown, "", "", false},
		{"zero value: empty types read as unknown", &CallerContext{}, CallerTypeUnknown, "", "", false},
		{"Alice herself", &CallerContext{Subject: "alice", SubjectType: CallerTypeUser}, CallerTypeUser, "", "alice", false},
		{"agent books for Alice", &CallerContext{Subject: "alice", SubjectType: CallerTypeUser, Actor: agent("agent-travel-42")}, CallerTypeAgent, "agent-travel-42", "alice", false},
		{"agent with its own token", &CallerContext{Subject: "agent-travel-42", SubjectType: CallerTypeAgent}, CallerTypeAgent, "agent-travel-42", "", false},
		{"billing service", &CallerContext{Subject: "billing-svc", SubjectType: CallerTypeApplication}, CallerTypeApplication, "", "", false},
		{"untyped actor", &CallerContext{Subject: "alice", SubjectType: CallerTypeUser, Actor: &ActorInfo{Subject: "mystery-bot", Type: CallerTypeUnknown}}, CallerTypeUnknown, "", "alice", false},
		{"actor with an empty type", &CallerContext{Subject: "alice", SubjectType: CallerTypeUser, Actor: &ActorInfo{Subject: "x"}}, CallerTypeUnknown, "", "alice", false},
		{"another IdP's agent", &CallerContext{Subject: "alice", SubjectType: CallerTypeUser, Actor: &ActorInfo{Subject: "booking-bot", Type: CallerTypeAgent, External: true}}, CallerTypeAgent, "booking-bot", "alice", true},
		{"unrecognised subject type reads as unknown", &CallerContext{Subject: "r2", SubjectType: "robot"}, CallerTypeUnknown, "", "", false},
		{"unrecognised actor type reads as unknown", &CallerContext{Subject: "alice", SubjectType: CallerTypeUser, Actor: &ActorInfo{Subject: "r2", Type: "robot"}}, CallerTypeUnknown, "", "alice", false},
		{"a user acts for an agent subject", &CallerContext{Subject: "agent-travel-42", SubjectType: CallerTypeAgent, Actor: &ActorInfo{Subject: "bob", Type: CallerTypeUser}}, CallerTypeUser, "agent-travel-42", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.c.ActingType(); got != tc.acting {
				t.Errorf("ActingType() = %q, want %q", got, tc.acting)
			}
			if got := tc.c.Agent(); got != tc.agent {
				t.Errorf("Agent() = %q, want %q", got, tc.agent)
			}
			if got := tc.c.User(); got != tc.user {
				t.Errorf("User() = %q, want %q", got, tc.user)
			}
			if got := tc.c.ExternalActor(); got != tc.external {
				t.Errorf("ExternalActor() = %v, want %v", got, tc.external)
			}
		})
	}
}

func TestCallerLayer(t *testing.T) {
	caller := &CallerContext{Subject: "alice", SubjectType: CallerTypeUser, Actor: &ActorInfo{Subject: "ag", Type: CallerTypeAgent}}
	jwt := &AuthContext{Authenticated: true, Subject: "alice", AuthType: "jwt", Caller: caller}
	for _, tc := range []struct {
		name string
		head *AuthContext
		want *AuthContext
	}{
		{"no auth", nil, nil},
		{"jwt-auth only", jwt, jwt},
		{"jwt-auth, then a failed check", &AuthContext{Authenticated: false, Previous: jwt}, jwt},
		{"jwt-auth, then api-key-auth", &AuthContext{Authenticated: true, AuthType: "apikey", Previous: jwt}, jwt},
		{"jwt-auth, then aws-authentication and oauth2-generator", &AuthContext{Authenticated: true, AuthType: "oauth2", Previous: &AuthContext{Authenticated: true, AuthType: "aws", Previous: jwt}}, jwt},
		{"api-key-auth only", &AuthContext{Authenticated: true, AuthType: "apikey"}, nil},
		{"a caller on a failed layer is ignored", &AuthContext{Authenticated: false, Caller: caller}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CallerLayer(tc.head); got != tc.want {
				t.Fatalf("CallerLayer() = %p, want %p", got, tc.want)
			}
		})
	}
	newer := &AuthContext{Authenticated: true, Caller: &CallerContext{Subject: "bob"}, Previous: jwt}
	if CallerLayer(newer) != newer {
		t.Fatal("of two layers with a caller, the newer one describes the request")
	}
}

func TestResolveCaller(t *testing.T) {
	caller := &CallerContext{Subject: "alice", SubjectType: CallerTypeUser, Actor: &ActorInfo{Subject: "ag", Type: CallerTypeAgent}}
	head := &AuthContext{Authenticated: true, AuthType: "apikey", Previous: &AuthContext{Authenticated: true, Caller: caller}}
	c, ok := ResolveCaller(head)
	if !ok || c.Agent() != "ag" || c.User() != "alice" {
		t.Fatalf("%+v %v", c, ok)
	}
	c.Actor.Subject = "changed"
	if caller.Actor.Subject != "ag" {
		t.Fatal("ResolveCaller must return a copy")
	}
	c, ok = ResolveCaller(&AuthContext{Authenticated: true, AuthType: "apikey"})
	if ok || c.SubjectType != CallerTypeUnknown || c.ActingType() != CallerTypeUnknown {
		t.Fatalf("no caller: %+v %v", c, ok)
	}
}

func TestParamIsolationFirstCallWins(t *testing.T) {
	old := paramIsolation.Load()
	defer paramIsolation.Store(old)
	paramIsolation.Store(paramIsolationUnset)
	SetParamIsolationActive(true)
	SetParamIsolationActive(false)
	if !ParamIsolationActive() {
		t.Fatal("the first call decides")
	}
}
