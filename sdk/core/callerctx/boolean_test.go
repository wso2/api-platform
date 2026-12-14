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
	"fmt"
	"testing"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

func TestPresentBooleans(t *testing.T) {
	for _, want := range []bool{true, false} {
		cfg := compile(t, fmt.Sprintf(`{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a.b","present":%t}]}]}`, want))
		for _, tc := range []struct {
			claims  string
			present bool
		}{
			{`{"a":{"b":"agent"}}`, true}, {`{"a":{"b":""}}`, true}, {`{"a":{"b":false}}`, true},
			{`{"a":{"b":0}}`, true}, {`{"a":{"b":[]}}`, true}, {`{"a":{"b":{}}}`, true},
			{`{"a":{"b":null}}`, false}, {`{"a":{}}`, false}, {`{"a":42}`, false}, {`{}`, false},
		} {
			c := Derive(parse(t, tc.claims), cfg, thunderIss, "km")
			if (c.SubjectType == policy.CallerTypeUser) != (tc.present == want) {
				t.Errorf("present=%t claims=%s got %s", want, tc.claims, c.SubjectType)
			}
		}
	}
}

func TestMissingTypeFallback(t *testing.T) {
	cfg := compile(t, `{"subjectTypeMap":{"claim":"$.sub_type","agent":["agent"]},"subjectTypeRules":[{"type":"user","match":[{"claim":"$.sub_type","present":false},{"claim":"$.sub","present":true}]}]}`)
	for token, want := range map[string]string{`{"sub":"u"}`: "user", `{"sub":"x","sub_type":"weird"}`: "unknown", `{"sub":"a","sub_type":"agent"}`: "agent", `{}`: "unknown"} {
		if got := Derive(parse(t, token), cfg, thunderIss, "km").SubjectType; string(got) != want {
			t.Errorf("%s got %s want %s", token, got, want)
		}
	}
}

func TestBooleanTierMatrix(t *testing.T) {
	const issuer = "https://ours.example"
	local := func(inner any) map[string]any { return map[string]any{"sub": "local", "act": inner} }
	external := map[string]any{"sub": "partner", "iss": "https://other.example"}
	cut := func(inner any) any {
		for i := 0; i < policy.MaxDelegationDepth; i++ {
			inner = local(inner)
		}
		return inner
	}
	// Two tiers distinguish false from a fact that cannot be established (no match).
	tiers := func(key string) *Config {
		return compile(t, fmt.Sprintf(`{
      "actorFromClaims":{"claim":"$.azp","match":[{"claim":"$.azp","present":true}]},
      "trustTiers":[{"name":"yes","match":[{"%[1]s":true}]},{"name":"no","match":[{"%[1]s":false}]}]}`, key))
	}
	actor, chain := tiers("externalActor"), tiers("externalInChain")
	first := compile(t, `{"trustTiers":[{"name":"first-party","match":[{"claim":"$.iss","values":["https://ours.example"]},{"externalInChain":false}]}]}`)
	const partner = `{"name":"partner","match":[{"externalActor":true}]}`
	const prior = `{"name":"laundered","match":[{"externalActor":false},{"externalInChain":true}]}`
	forward := compile(t, `{"trustTiers":[`+partner+","+prior+`]}`)
	reverse := compile(t, `{"trustTiers":[`+prior+","+partner+`]}`)
	for _, tc := range []struct {
		name                         string
		act                          any
		actor, chain, first, history string
	}{
		{"direct", nil, "no", "no", "first-party", ""},
		{"local", local(nil), "no", "no", "first-party", ""},
		{"same issuer", map[string]any{"sub": "a", "iss": issuer + "/"}, "no", "no", "first-party", ""},
		{"internal chain", local(local(nil)), "no", "no", "first-party", ""},
		{"partner", external, "yes", "yes", "", "partner"},
		{"third", local(local(external)), "no", "yes", "", "laundered"},
		{"bad issuer", map[string]any{"sub": "a", "iss": 42}, "", "", "", ""},
		{"empty inner issuer", local(map[string]any{"sub": "a", "iss": ""}), "no", "", "", ""},
		{"visible partner before cut", local(map[string]any{"sub": "b", "iss": "https://other.example", "act": cut(nil)}), "no", "yes", "", "laundered"},
		{"malformed", "bad", "", "", "", ""},
		{"malformed inner", local(map[string]any{}), "no", "", "", ""},
		{"hidden partner", cut(external), "no", "", "", ""},
		{"truncated internal", cut(local(nil)), "no", "", "", ""},
		{"synthetic", nil, "no", "no", "first-party", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := map[string]any{"iss": issuer, "sub": "alice"}
			if tc.act != nil {
				claims["act"] = tc.act
			}
			if tc.name == "synthetic" {
				claims["azp"] = "agent"
			}
			for _, test := range []struct {
				name string
				cfg  *Config
				want string
			}{
				{"actor", actor, tc.actor}, {"chain", chain, tc.chain}, {"first", first, tc.first}, {"history", forward, tc.history}, {"reversed", reverse, tc.history},
			} {
				c := Derive(claims, test.cfg, issuer, "km")
				if tc.name == "synthetic" && test.cfg == actor && (c.Actor == nil || !c.Actor.Synthesised) {
					t.Fatal("missing synthesised actor")
				}
				if c.TrustTier != test.want {
					t.Errorf("%s got %q want %q", test.name, c.TrustTier, test.want)
				}
			}
		})
	}
}

func TestBooleanConditionDigest(t *testing.T) {
	for _, test := range []string{`"claim":"$.x","present"`, `"externalActor"`, `"externalInChain"`} {
		raw := func(b bool) map[string]any {
			return parse(t, fmt.Sprintf(`{"trustTiers":[{"name":"t","match":[{%s:%t}]}]}`, test, b))
		}
		if Digest(raw(true)) == Digest(raw(false)) {
			t.Errorf("digest ignores %s", test)
		}
	}
}

func TestNoIssuerComparison(t *testing.T) {
	for _, key := range []string{"externalActor", "externalInChain"} {
		for _, value := range []bool{false, true} {
			cfg := compile(t, fmt.Sprintf(`{"trustTiers":[{"name":"matched","match":[{"%s":%t}]}]}`, key, value))
			c := Derive(parse(t, `{"act":{"sub":"a","iss":"https://elsewhere.example"}}`), cfg, "", "km")
			if c.TrustTier != "" {
				t.Errorf("missing issuer matched %s=%t", key, value)
			}
		}
	}
}

func TestBooleanConditionsRejectInvalidShapes(t *testing.T) {
	for _, raw := range []string{
		`{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.x"}]}]}`,
		`{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.x","present":false,"pattern":"a"}]}]}`,
		`{"subjectTypeRules":[{"type":"user","match":[{"externalActor":false}]}]}`,
		`{"actorFromClaims":{"claim":"$.azp","match":[{"externalInChain":false}]}}`,
		`{"trustTiers":[{"name":"t","match":[{"claim":"$.x","externalActor":false}]}]}`,
		`{"trustTiers":[{"name":"t","match":[{"externalActor":false,"externalInChain":false}]}]}`,
		`{"trustTiers":[{"name":"t","match":[{"externalInChain":null}]}]}`,
	} {
		if _, err := Compile("km", parse(t, raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
