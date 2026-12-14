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
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package callerctx

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// A caller table reaches the policy as the gateway's TOML loader (koanf's toml/v2 parser)
// decodes config.toml: lists are []any and tables map[string]any. JSON-typed tests use
// float64 and plain JSON shapes, so this shape is checked on its own.
func TestCompileTOMLDecodedShape(t *testing.T) {
	raw := func() map[string]any {
		return map[string]any{
			"subjectTypeRules": []any{
				map[string]any{"type": "agent", "match": []any{
					map[string]any{"claim": "$.sub_type", "values": []any{"agent"}},
				}},
			},
			"trustTiers": []any{
				map[string]any{"name": "partner", "match": []any{map[string]any{"externalActor": true}}},
			},
		}
	}
	cfg, err := Compile("km", raw())
	if err != nil {
		t.Fatalf("TOML-shaped table refused: %v", err)
	}
	if got := Derive(map[string]any{"sub": "a", "sub_type": "agent"}, cfg, "iss", "km").SubjectType; got != policy.CallerTypeAgent {
		t.Fatalf("rules from the TOML shape: subject type %s", got)
	}
}

// Misconfigurations an operator can actually write, each refused with the field that is
// wrong, and the limits checked on both sides.
func TestCompileRefusesMisconfigurations(t *testing.T) {
	rule := `{"type":"user","match":[{"claim":"$.a","present":true}]}`
	tier := func(i int) string { return fmt.Sprintf(`{"name":"t%d","match":[{"externalActor":true}]}`, i) }
	cond := `{"claim":"$.a","present":true}`
	repeat := func(n int, f func(int) string) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = f(i)
		}
		return strings.Join(parts, ",")
	}
	values := func(n int) string { return repeat(n, func(i int) string { return fmt.Sprintf(`"v%d"`, i) }) }
	refused := []struct{ name, raw, field string }{
		{"rules given as a table", `{"subjectTypeRules":{"type":"user"}}`, "caller.subjectTypeRules"},
		{"map given as a list", `{"actorTypeMap":[{"claim":"$.act.t"}]}`, "caller.actorTypeMap"},
		{"rule is a string", `{"subjectTypeRules":["user"]}`, "caller.subjectTypeRules[0]"},
		{"too many rules", `{"subjectTypeRules":[` + repeat(maxRules+1, func(int) string { return rule }) + `]}`, "caller.subjectTypeRules"},
		{"trustTiers is a table", `{"trustTiers":{"name":"t"}}`, "caller.trustTiers"},
		{"tier is a string", `{"trustTiers":["t"]}`, "caller.trustTiers[0]"},
		{"too many tiers", `{"trustTiers":[` + repeat(maxRules+1, tier) + `]}`, "caller.trustTiers"},
		{"too many conditions", `{"subjectTypeRules":[{"type":"user","match":[` + repeat(maxConditions+1, func(int) string { return cond }) + `]}]}`, "caller.subjectTypeRules[0].match"},
		{"condition is a string", `{"subjectTypeRules":[{"type":"user","match":["$.a"]}]}`, "caller.subjectTypeRules[0].match[0]"},
		{"externalActor string", `{"trustTiers":[{"name":"t","match":[{"externalActor":"false"}]}]}`, "caller.trustTiers[0].match[0].externalActor"},
		{"externalInChain string", `{"trustTiers":[{"name":"t","match":[{"externalInChain":"false"}]}]}`, "caller.trustTiers[0].match[0].externalInChain"},
		{"present string", `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","present":"false"}]}]}`, "caller.subjectTypeRules[0].match[0].present"},
		{"values empty", `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","values":[]}]}]}`, "caller.subjectTypeRules[0].match[0].values"},
		{"too many values", `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","values":[` + values(maxValues+1) + `]}]}]}`, "caller.subjectTypeRules[0].match[0].values"},
		{"value not a string", `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","values":[7]}]}]}`, "caller.subjectTypeRules[0].match[0].values"},
		{"pattern empty", `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","pattern":""}]}]}`, "caller.subjectTypeRules[0].match[0].pattern"},
		{"pattern too long", `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","pattern":"` + strings.Repeat("a", maxPatternLen+1) + `"}]}]}`, "caller.subjectTypeRules[0].match[0].pattern"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Compile("km", parse(t, tc.raw))
			var ce *ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("expected ConfigError, got %v", err)
			}
			if ce.Field != tc.field {
				t.Fatalf("field %q, want %q (%s)", ce.Field, tc.field, ce.Reason)
			}
		})
	}
	if _, err := Compile("km", "not a table"); err == nil {
		t.Fatal("a caller value that is not a table must be refused")
	}

	accepted := map[string]string{
		"maxRules rules":     `{"subjectTypeRules":[` + repeat(maxRules, func(int) string { return rule }) + `]}`,
		"maxRules tiers":     `{"trustTiers":[` + repeat(maxRules, tier) + `]}`,
		"maxConditions":      `{"subjectTypeRules":[{"type":"user","match":[` + repeat(maxConditions, func(int) string { return cond }) + `]}]}`,
		"maxValues values":   `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","values":[` + values(maxValues) + `]}]}]}`,
		"maxPatternLen":      `{"subjectTypeRules":[{"type":"user","match":[{"claim":"$.a","pattern":"` + strings.Repeat("a", maxPatternLen) + `"}]}]}`,
		"externalInChain on": `{"trustTiers":[{"name":"t","match":[{"externalInChain":true}]}]}`,
	}
	for name, raw := range accepted {
		if _, err := Compile("km", parse(t, raw)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The externalActor tier condition looks at the acting party only: an external actor matches;
// an external party further down the chain, or an actor from the token's own issuer, does not.
func TestTierExternalActor(t *testing.T) {
	cfg := compile(t, `{"trustTiers":[{"name":"partner","match":[{"externalActor":true}]}]}`)
	cases := []struct{ name, token, tier string }{
		{"acting party from another IdP", `{"sub":"alice","act":{"sub":"booking-bot","iss":"https://idp.acme.example"}}`, "partner"},
		{"only an earlier actor is external", `{"sub":"alice","act":{"sub":"travel","act":{"sub":"booking-bot","iss":"https://idp.acme.example"}}}`, ""},
		{"actor from the token's issuer", `{"sub":"alice","act":{"sub":"travel","iss":"https://idp.example"}}`, ""},
		{"no actor", `{"sub":"alice"}`, ""},
	}
	for _, tc := range cases {
		c := Derive(parse(t, tc.token), cfg, "https://idp.example", "km")
		if c.TrustTier != tc.tier {
			t.Errorf("%s: tier %q, want %q", tc.name, c.TrustTier, tc.tier)
		}
	}
}
