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
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

const thunderIss = "https://thunder.example.com/oauth2/token"

// parse turns a JSON literal into the generic map shape config and claims arrive in.
func parse(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("bad JSON %s: %v", s, err)
	}
	return m
}

func compile(t *testing.T, raw string) *Config {
	t.Helper()
	cfg, err := Compile("km", parse(t, raw))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return cfg
}

const thunderRules = `{
  "subjectTypeRules": [
    {"type": "agent", "match": [{"claim": "$.sub_type", "values": ["agent"]}]},
    {"type": "application", "match": [{"claim": "$.sub_type", "values": ["application"]}]}
  ],
  "trustTiers": [
    {"name": "external", "match": [{"externalInChain": true}]},
    {"name": "first-party", "match": [{"claim": "$.ouHandle", "values": ["internal"]}]}
  ]
}`

const auth0Rules = `{
  "subjectTypeRules": [
    {"type": "agent", "match": [{"claim": "$.sub_profile", "pattern": "(^| )ai_agent( |$)"}]},
    {"type": "user", "match": [{"claim": "$.sub_profile", "pattern": "(^| )user( |$)"}]}
  ],
  "actorTypeRules": [
    {"type": "agent", "match": [{"claim": "$.act.sub_profile", "pattern": "(^| )ai_agent( |$)"}]}
  ]
}`

func TestWorkedExamples(t *testing.T) {
	thunder := compile(t, thunderRules)
	auth0 := compile(t, auth0Rules)
	entra := compile(t, `{
	  "actorFromClaims": {"claim": "$.azp", "match": [{"claim": "$.xms_act_fct", "pattern": "(^| )11( |$)"}]},
	  "actorTypeRules": [{"type": "agent", "match": [{"claim": "$.xms_act_fct", "pattern": "(^| )11( |$)"}]}]
	}`)

	t.Run("E1 user without act", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u-alice"}`), thunder, thunderIss, "thunder")
		if c.SubjectType != "unknown" || c.Delegated || c.DelegationDepth != 0 || c.KeyManager != "thunder" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("E2 agent own token", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"ag-travel","sub_type":"agent"}`), thunder, thunderIss, "thunder")
		if c.SubjectType != "agent" || c.Actor != nil {
			t.Fatalf("%+v", c)
		}
		layer := &policy.AuthContext{Subject: "ag-travel"}
		Attach(layer, c)
		if c := layer.Caller; c.Agent() != "ag-travel" || c.User() != "" {
			t.Fatal("Agent should be the subject")
		}
	})
	t.Run("E3 on behalf, actor untyped by claims", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u-alice","act":{"sub":"ag-travel"}}`), thunder, thunderIss, "thunder")
		if c.Actor == nil || c.Actor.Subject != "ag-travel" || c.Actor.Type != "unknown" || c.DelegationDepth != 1 || !c.Delegated || c.Actor.External {
			t.Fatalf("%+v %+v", c, c.Actor)
		}
	})
	t.Run("E4 auth0 typed by claims", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"auth0|alice","sub_profile":"user","act":{"sub":"agt_7Hq","sub_profile":"service ai_agent","client_id":"c1"}}`), auth0, "https://tenant.auth0.com/", "auth0")
		if c.SubjectType != "user" || c.Actor.Type != "agent" || c.Actor.ClientID != "c1" {
			t.Fatalf("%+v %+v", c, c.Actor)
		}
		layer := &policy.AuthContext{Subject: "auth0|alice"}
		Attach(layer, c)
		if c := layer.Caller; c.Agent() != "agt_7Hq" || c.ActingType() != policy.CallerTypeAgent || c.User() != "auth0|alice" {
			t.Fatal("acting party should be the actor")
		}
	})
	t.Run("E5 nested chain", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u","act":{"sub":"ag-planner","act":{"sub":"ag-booker"}}}`), thunder, thunderIss, "thunder")
		if c.Actor.Subject != "ag-planner" || len(c.ActorChain) != 1 || c.ActorChain[0].Subject != "ag-booker" || c.DelegationDepth != 2 {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("E6 external actor", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u","iss":"x","act":{"sub":"ag-x","iss":"https://other.example"}}`), thunder, thunderIss+"/", "thunder")
		if !c.Actor.External || !c.ExternalInChain || c.TrustTier != "external" || c.Actor.Type != "unknown" {
			t.Fatalf("%+v %+v", c, c.Actor)
		}
	})
	t.Run("E7 malformed act", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u","act":42}`), thunder, thunderIss, "thunder")
		if !c.Delegated || c.Actor == nil || !c.Actor.Malformed || c.Actor.Type != "unknown" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("E8 application", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"svc","sub_type":"application"}`), thunder, thunderIss, "thunder")
		if c.SubjectType != "application" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("E9 no caller block", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u","sub_type":"agent","act":{"sub":"a","act":{"sub":"b"}}}`), nil, thunderIss, "km")
		if c.SubjectType != "unknown" || c.DelegationDepth != 2 || c.TrustTier != "" || c.Actor.Type != "unknown" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("E11 entra synthesised actor", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"pairwise","azp":"agent-app","xms_act_fct":"3 11"}`), entra, "https://login.microsoftonline.com/t/v2.0", "entra")
		if c.Actor == nil || !c.Actor.Synthesised || c.Actor.Subject != "agent-app" || c.Actor.Type != "agent" || c.DelegationDepth != 1 || !c.Delegated {
			t.Fatalf("%+v", c)
		}
		// azp equal to sub, or condition false: no actor.
		for _, tok := range []string{`{"sub":"x","azp":"x","xms_act_fct":"11"}`, `{"sub":"x","azp":"y","xms_act_fct":"1"}`} {
			if c := Derive(parse(t, tok), entra, "i", "entra"); c.Actor != nil || c.Delegated {
				t.Fatalf("%s: %+v", tok, c)
			}
		}
	})
	t.Run("E12 external inner actor", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u","act":{"sub":"ag-local","act":{"sub":"ext-1","iss":"https://other.example"}}}`), thunder, thunderIss, "thunder")
		if c.Actor.External || !c.ExternalInChain || c.TrustTier != "external" {
			t.Fatalf("%+v", c)
		}
	})
}

func TestChainShapes(t *testing.T) {
	cases := []struct {
		name, token          string
		depth                int
		truncated, malformed bool
	}{
		{"null act", `{"sub":"u","act":null}`, 0, false, false},
		{"string act (WSO2 IS impersonation)", `{"sub":"u","act":"admin"}`, 1, false, true},
		{"empty sub", `{"sub":"u","act":{"sub":""}}`, 1, false, true},
		// A malformed inner level is kept as a Malformed chain entry and counted (D11); it is
		// not truncation, and the outermost actor stays well-formed.
		{"bad inner level", `{"sub":"u","act":{"sub":"a","act":[1]}}`, 2, false, false},
		{"inner without sub", `{"sub":"u","act":{"sub":"a","act":{"x":1}}}`, 2, false, false},
		{"inner string", `{"sub":"u","act":{"sub":"a","act":"b"}}`, 2, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Derive(parse(t, tc.token), nil, "i", "km")
			if c.DelegationDepth != tc.depth || c.ChainTruncated != tc.truncated || (c.Actor != nil && c.Actor.Malformed) != tc.malformed {
				t.Fatalf("%+v %+v", c, c.Actor)
			}
		})
	}
	// 12 levels keep 10.
	act := `{"sub":"a12"}`
	for i := 11; i >= 1; i-- {
		act = fmt.Sprintf(`{"sub":"a%d","act":%s}`, i, act)
	}
	c := Derive(parse(t, `{"sub":"u","act":`+act+`}`), nil, "i", "km")
	if c.DelegationDepth != policy.MaxDelegationDepth || !c.ChainTruncated || len(c.ActorChain) != 9 {
		t.Fatalf("depth %d truncated %v chain %d", c.DelegationDepth, c.ChainTruncated, len(c.ActorChain))
	}
}

func TestActorWithoutIssuerAndNoTokenIssuer(t *testing.T) {
	// An actor without act.iss is taken to come from the token's issuer: not external.
	if c := Derive(parse(t, `{"sub":"u","act":{"sub":"a"}}`), nil, "iss", "km"); c.Actor.External || c.ExternalInChain {
		t.Fatalf("%+v", c.Actor)
	}
	// A token without an issuer: the actor's origin can't be compared, so it is not external.
	if c := Derive(parse(t, `{"sub":"u","act":{"sub":"a","iss":"https://other.example"}}`), nil, "", "km"); c.Actor.External {
		t.Fatalf("%+v", c.Actor)
	}
}

// ReportConfig reaches the engine's observer; a second SetObserver does not replace the first.
func TestReportConfig(t *testing.T) {
	// Start from no observer and put back whatever was there, so repeated runs stay independent.
	prev := observer.Swap(nil)
	t.Cleanup(func() { observer.Store(prev) })
	var got []string
	SetObserver(Observer{ConfigInvalid: func(p, km string, invalid bool) { got = append(got, fmt.Sprintf("%s/%s/%t", p, km, invalid)) }})
	SetObserver(Observer{})
	ReportConfig("jwt-auth", "auth0", true)
	if len(got) != 1 || got[0] != "jwt-auth/auth0/true" {
		t.Fatalf("config reports %v", got)
	}
}

func TestConditionSemantics(t *testing.T) {
	cfg := compile(t, `{"subjectTypeRules":[
	  {"type":"agent","match":[{"claim":"$.roles","values":["agent"]}]},
	  {"type":"application","match":[{"claim":"$.meta.kind","values":["svc"]},{"claim":"$.gty","present":true}]},
	  {"type":"user","match":[{"claim":"$.n","values":["7","7.5"]}]},
	  {"type":"agent","match":[{"claim":"$.flag","values":["true"]}]}
	]}`)
	cases := map[string]string{
		`{"roles":["x","agent"]}`:            "agent",
		`{"roles":"agent"}`:                  "agent",
		`{"meta":{"kind":"svc"},"gty":"cc"}`: "application",
		`{"meta":{"kind":"svc"}}`:            "unknown", // all conditions must hold
		`{"meta":"svc","gty":"cc"}`:          "unknown", // path meets a non-object
		`{"n":7}`:                            "user",    // numbers compare as text
		`{"n":7.5}`:                          "user",    // decimals too
		`{"flag":true}`:                      "agent",   // and booleans
		`{"flag":"TRUE"}`:                    "unknown", // as exact text
		`{"roles":[{"agent":true}]}`:         "unknown",
		`{"roles":["Agent"]}`:                "unknown", // exact
	}
	for tok, want := range cases {
		if got := Derive(parse(t, tok), cfg, "i", "km").SubjectType; string(got) != want {
			t.Errorf("%s: got %s want %s", tok, got, want)
		}
	}
	// Claims decoded with UseNumber (json.Number) or from TOML (int64) compare the same way.
	for name, claims := range map[string]map[string]any{
		"json.Number": {"n": json.Number("7")},
		"int64":       {"n": int64(7)},
		"int":         {"n": 7},
	} {
		if got := Derive(claims, cfg, "i", "km").SubjectType; got != policy.CallerTypeUser {
			t.Errorf("%s 7: got %s want user", name, got)
		}
	}
}

func TestCompileRefusals(t *testing.T) {
	refused := map[string]string{
		"unknown key":          `{"subjects":[]}`,
		"unknown rule key":     `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","present":true}],"x":1}]}`,
		"two tests":            `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","present":true,"values":["b"]}]}]}`,
		"zero tests":           `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a"}]}]}`,
		"no conditions":        `{"subjectTypeRules":[{"type":"user","match":[]}]}`,
		"empty segment":        `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a.","present":true}]}]}`,
		"path too deep":        `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.1.2.3.4.5.6.7.8.9","present":true}]}]}`,
		"claim without $":      `{"subjectTypeRules":[{"type":"user","match":[{"claim":"a","present":true}]}]}`,
		"claim as list":        `{"subjectTypeRules":[{"type":"user","match":[{"claim":["a"],"present":true}]}]}`,
		"structural in rule":   `{"subjectTypeRules":[{"type":"user","match":[{"externalActor":true}]}]}`,
		"structural + claim":   `{"trustTiers":[{"name":"t","match":[{"externalActor":true,"claim":"$.a"}]}]}`,
		"bad regex":            `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","pattern":"("}]}]}`,
		"unknown type":         `{"subjectTypeRules":[{"type":"unknown","match":[{"claim":"$.a","present":true}]}]}`,
		"in on subject":        `{"subjectTypeRules":[{"type":"user","in":"token","match":[{"claim":"$.a","present":true}]}]}`,
		"in on actor":          `{"actorTypeRules":[{"type":"user","in":"act","match":[{"claim":"$.a","present":true}]}]}`,
		"map no claim":         `{"subjectTypeMap":{"agent":["a"]}}`,
		"map no types":         `{"subjectTypeMap":{"claim":"$.t"}}`,
		"map unknown key":      `{"actorTypeMap":{"claim":"$.act.t","robot":["r"]}}`,
		"map dup value":        `{"subjectTypeMap":{"claim":"$.t","agent":["a"],"user":["a"]}}`,
		"map value twice":      `{"subjectTypeMap":{"claim":"$.t","agent":["a","a"]}}`,
		"map empty list":       `{"subjectTypeMap":{"claim":"$.t","agent":[]}}`,
		"map empty value":      `{"subjectTypeMap":{"claim":"$.t","agent":[""]}}`,
		"map bad path":         `{"actorTypeMap":{"claim":"$.act[0]","agent":["a"]}}`,
		"dup tier":             `{"trustTiers":[{"name":"t","match":[{"externalActor":true}]},{"name":"t","match":[{"externalActor":true}]}]}`,
		"bad tier name":        `{"trustTiers":[{"name":"T T","match":[{"externalActor":true}]}]}`,
		"reserved tier name":   `{"trustTiers":[{"name":"none","match":[{"externalActor":true}]}]}`,
		"actorFromClaims half": `{"actorFromClaims":{"claim":"$.azp"}}`,
		"actorIssuer unknown":  `{"actorIssuer":"unknown"}`,
		"lookup unknown":       `{"lookup":{"enabled":false}}`,
	}
	for name, raw := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := Compile("km", parse(t, raw))
			var ce *ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("expected ConfigError, got %v", err)
			}
		})
	}
	if cfg, err := Compile("km", nil); cfg != nil || err != nil {
		t.Fatal("nil block means no rules")
	}
}

func TestDigestStable(t *testing.T) {
	a := parse(t, `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","present":true}]}]}`)
	b := parse(t, `{"subjectTypeRules":[{"match":[{"present":true,"claim":"$.a"}],"type":"user"}]}`)
	if Digest(a) != Digest(b) || Digest(a) == Digest(parse(t, `{}`)) {
		t.Fatal("digest must ignore key order and differ by content")
	}
}

func TestAttach(t *testing.T) {
	layer := &policy.AuthContext{Authenticated: true, Subject: "alice", Issuer: "https://idp"}
	// c may be shared (a cached Derive result): Attach puts a copy on the layer, with the
	// layer's ids, and never writes to c.
	c := &policy.CallerContext{Subject: "stale", SubjectType: policy.CallerTypeUser}
	Attach(layer, c)
	got := layer.Caller
	if got == c || got.Subject != "alice" || got.Issuer != "https://idp" || got.User() != "alice" || c.Subject != "stale" {
		t.Fatalf("attached %+v, original %+v", got, c)
	}
	Attach(nil, c) // no layer: nothing to do
	// No caller derived: the layer gets the all-unknown caller, with its own ids.
	other := &policy.AuthContext{Authenticated: true, Subject: "bob"}
	Attach(other, nil)
	if other.Caller == nil || other.Caller.SubjectType != policy.CallerTypeUnknown || other.Caller.Subject != "bob" {
		t.Fatalf("%+v", other.Caller)
	}
	// A later layer without a caller (api-key-auth) does not hide it.
	head := &policy.AuthContext{Authenticated: true, AuthType: "apikey", Previous: layer}
	if got, ok := policy.ResolveCaller(head); !ok || got.User() != "alice" {
		t.Fatalf("%+v %v", got, ok)
	}
}

// ---- review fixes ----

func TestCompileRefusesNonFiniteNumbers(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		a := map[string]any{
			"subjectTypeRules": []any{map[string]any{"type": "agent", "match": []any{map[string]any{"claim": "$.t", "present": true}}}},
			"trustTiers":       []any{map[string]any{"name": "t", "match": []any{map[string]any{"claim": "$.n", "values": []any{v}}}}},
		}
		if _, err := Compile("km", a); err == nil {
			t.Fatalf("a %v in a condition must be refused", v)
		}
	}
	// Two blocks that differ only in rules must never share a digest, marshalable or not.
	mk := func(typ string) map[string]any {
		return map[string]any{
			"subjectTypeRules": []any{map[string]any{"type": typ}},
			"trustTiers":       []any{map[string]any{"name": "t", "match": []any{map[string]any{"claim": "$.n", "values": []any{math.NaN()}}}}},
		}
	}
	if Digest(mk("agent")) == Digest(mk("user")) {
		t.Fatal("unmarshalable blocks with different rules share a digest")
	}
}

// Finding 9: a malformed inner act is kept as a Malformed chain entry, never typed or looked up.
func TestMalformedInnerActKept(t *testing.T) {
	cfg := compile(t, `{"actorTypeRules":[{"type":"agent","match":[{"claim":"$.act.sub","present":true}]}]}`)
	for _, inner := range []string{`"b"`, `42`, `[1]`, `{"x":1}`, `{"sub":""}`} {
		c := Derive(parse(t, `{"sub":"u","act":{"sub":"a","act":`+inner+`}}`), cfg, "iss", "km")
		if c.Actor == nil || c.Actor.Malformed || c.Actor.Type != "agent" || len(c.ActorChain) != 1 ||
			!c.ActorChain[0].Malformed || c.ActorChain[0].Type != policy.CallerTypeUnknown ||
			c.DelegationDepth != 2 || c.ChainTruncated {
			t.Fatalf("%s: %+v actor %+v chain %+v", inner, c, c.Actor, c.ActorChain)
		}
	}
	// Past depth 10 the chain is truncated, and only then.
	act := `"bad"`
	for i := 11; i >= 1; i-- {
		act = fmt.Sprintf(`{"sub":"a%d","act":%s}`, i, act)
	}
	c := Derive(parse(t, `{"sub":"u","act":`+act+`}`), nil, "i", "km")
	if !c.ChainTruncated || c.DelegationDepth != policy.MaxDelegationDepth {
		t.Fatalf("depth %d truncated %v", c.DelegationDepth, c.ChainTruncated)
	}
}

// ---- claim paths and type mappings ----

func TestParsePath(t *testing.T) {
	ok := map[string][]string{
		"$.sub":                          {"sub"},
		"$.act.sub_type":                 {"act", "sub_type"},
		"$['https://example.com/roles']": {"https://example.com/roles"},
		`$["a.b"].c`:                     {"a.b", "c"},
		"$.a-b.C_9":                      {"a-b", "C_9"},
		"$.1.2.3.4.5.6.7.8":              {"1", "2", "3", "4", "5", "6", "7", "8"},
	}
	for in, want := range ok {
		got, valid := parsePath(in)
		if !valid || strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: got %q valid=%v, want %q", in, got, valid, want)
		}
	}
	for _, in := range []string{"", "$", "sub", ".sub", "$sub", "$.", "$..sub", "$.*", "$[*]", "$[0]",
		"$.a[0]", "$['a'", "$['']", "$['a\"]", "$.a b", "$.1.2.3.4.5.6.7.8.9", "$[?(@.a)]", "$['it's']"} {
		if p, valid := parsePath(in); valid {
			t.Errorf("%q must be refused, got %q", in, p)
		}
	}
}

// Every path is read from the token root: an actor rule names act explicitly, and one rule can
// test top-level claims too.
func TestActorRulesReadFromTokenRoot(t *testing.T) {
	cfg := compile(t, `{"actorTypeRules":[
	  {"type":"agent","match":[{"claim":"$.act.sub_type","values":["agent"]}]},
	  {"type":"application","match":[{"claim":"$.azp","present":true}]}
	]}`)
	c := Derive(parse(t, `{"sub":"u","act":{"sub":"a","sub_type":"agent"}}`), cfg, "iss", "km")
	if c.Actor.Type != "agent" {
		t.Fatalf("act.sub_type: %+v", c.Actor)
	}
	// A top-level sub_type describes the subject: it does not type the actor.
	c = Derive(parse(t, `{"sub":"u","sub_type":"agent","act":{"sub":"a"}}`), cfg, "iss", "km")
	if c.Actor.Type != "unknown" {
		t.Fatalf("top-level sub_type must not type the actor: %+v", c.Actor)
	}
	c = Derive(parse(t, `{"sub":"u","azp":"x","act":{"sub":"a"}}`), cfg, "iss", "km")
	if c.Actor.Type != "application" {
		t.Fatalf("top-level azp: %+v", c.Actor)
	}
}

// Rules and mappings type the acting party only. Inner actors are never typed, even when their
// own act object carries a matching claim.
func TestInnerActorsStayUnknown(t *testing.T) {
	cfg := compile(t, `{"actorTypeMap":{"claim":"$.act.sub_type","agent":["agent"]},
	  "actorTypeRules":[{"type":"agent","match":[{"claim":"$.act.kind","values":["agent"]}]}]}`)
	c := Derive(parse(t, `{"sub":"u","act":{"sub":"p","sub_type":"agent","act":{"sub":"b","sub_type":"agent","kind":"agent"}}}`), cfg, "iss", "km")
	if c.Actor.Type != "agent" || len(c.ActorChain) != 1 || c.ActorChain[0].Type != "unknown" {
		t.Fatalf("actor %+v chain %+v", c.Actor, c.ActorChain)
	}
}

func TestTypeMaps(t *testing.T) {
	cfg := compile(t, `{
	  "subjectTypeMap":{"claim":"$.sub_type","agent":["agent"],"application":["application","service"],"user":["user"]},
	  "subjectTypeRules":[{"type":"user","match":[{"claim":"$.email","present":true}]}],
	  "actorTypeMap":{"claim":"$.act.sub_type","agent":["agent"]}
	}`)
	cases := []struct {
		token   string
		subject policy.CallerType
		actor   policy.CallerType
	}{
		{`{"sub":"s","sub_type":"service"}`, "application", ""},
		{`{"sub":"s","sub_type":"agent"}`, "agent", ""},
		// Not mapped, so the rules run.
		{`{"sub":"s","email":"a@x"}`, "user", ""},
		// The mapping wins over a rule that also holds.
		{`{"sub":"s","sub_type":"agent","email":"a@x"}`, "agent", ""},
		// An unlisted value, a number, an object: unknown.
		{`{"sub":"s","sub_type":"robot"}`, "unknown", ""},
		{`{"sub":"s","sub_type":{"k":"agent"}}`, "unknown", ""},
		// A list: one type if its listed values agree, none if they don't.
		{`{"sub":"s","sub_type":["x","agent"]}`, "agent", ""},
		{`{"sub":"s","sub_type":["agent","user"]}`, "unknown", ""},
		{`{"sub":"u","act":{"sub":"a","sub_type":"agent"}}`, "unknown", "agent"},
		{`{"sub":"u","act":{"sub":"a"}}`, "unknown", "unknown"},
	}
	for _, tc := range cases {
		c := Derive(parse(t, tc.token), cfg, "iss", "km")
		if c.SubjectType != tc.subject {
			t.Errorf("%s: subject %s, want %s", tc.token, c.SubjectType, tc.subject)
		}
		var got policy.CallerType
		if c.Actor != nil {
			got = c.Actor.Type
		}
		if got != tc.actor {
			t.Errorf("%s: actor %q, want %q", tc.token, got, tc.actor)
		}
	}
	// A malformed actor is never typed by a mapping either.
	c := Derive(parse(t, `{"sub":"u","act":"agent"}`), cfg, "iss", "km")
	if !c.Actor.Malformed || c.Actor.Type != "unknown" {
		t.Fatalf("%+v", c.Actor)
	}
}

// A refused path's message names the field and the form, never the configured value.
func TestPathErrorDoesNotQuoteValue(t *testing.T) {
	_, err := Compile("km", parse(t, `{"subjectTypeRules":[{"type":"user","match":[{"claim":"secret-looking-value","present":true}]}]}`))
	var ce *ConfigError
	if !errors.As(err, &ce) || ce.Field != "caller.subjectTypeRules[0].match[0].claim" || strings.Contains(err.Error(), "secret-looking-value") {
		t.Fatalf("%v", err)
	}
}

// "none" is what metrics and decisions report for "no tier", so a tier can't use it; names that only
// contain it are fine.
func TestReservedTierName(t *testing.T) {
	_, err := Compile("km", parse(t, `{"trustTiers":[{"name":"none","match":[{"externalActor":true}]}]}`))
	var ce *ConfigError
	if !errors.As(err, &ce) || ce.Field != "caller.trustTiers[0].name" || !strings.Contains(ce.Reason, "reserved") {
		t.Fatalf("want a reserved-name error on caller.trustTiers[0].name, got %v", err)
	}
	for _, name := range []string{"none-1", "nonexternal", "no-tier"} {
		if _, err := Compile("km", parse(t, `{"trustTiers":[{"name":"`+name+`","match":[{"externalActor":true}]}]}`)); err != nil {
			t.Fatalf("tier %q: %v", name, err)
		}
	}
}
