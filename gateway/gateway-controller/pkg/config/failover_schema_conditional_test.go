/*
 *  Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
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
 */

package config

import "testing"

// This file pins the mechanism that replaced validateFailoverParams: a cross-field constraint
// expressed as a draft-7 if/then in the policy's OWN parameter schema, enforced by the generic
// schema pass every policy attachment already goes through.
//
// It exists because the deleted Go check carried a comment asserting the schema "cannot express"
// such a rule. It can: gojsonschema.Validate is called at its default Hybrid draft, which parses
// if/then/else regardless of a declared $schema. These tests fail if that ever stops being true —
// a library bump that dropped the keyword would otherwise make the rule silently unenforced,
// which is indistinguishable from a valid configuration.
//
// The schema fragment below is the one in model-failover's policy-definition.yaml. The manifest's
// own copy is guarded in wso2/gateway-controllers; this side guards that the controller HONOURS
// it, which is the half that lives here.
//
// Integer literals are `int` to mirror yaml.v3's decode of the manifest, and params are float64
// to mirror the management API's JSON decode of an attachment — the real pairing at runtime.
func failoverSuspensionSchema() map[string]interface{} {
	return map[string]interface{}{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]interface{}{
			"suspendDuration":      map[string]interface{}{"type": "integer", "minimum": 0, "default": 30},
			"maxSuspendMultiplier": map[string]interface{}{"type": "integer", "minimum": 1, "default": 8},
		},
		// A multiplier above 1 has nothing to multiply unless suspendDuration is non-zero;
		// suspendDuration 0 disables suspension tracking entirely.
		"if": map[string]interface{}{
			"properties": map[string]interface{}{
				"maxSuspendMultiplier": map[string]interface{}{"minimum": 2},
			},
			"required": []interface{}{"maxSuspendMultiplier"},
		},
		"then": map[string]interface{}{
			"properties": map[string]interface{}{
				"suspendDuration": map[string]interface{}{"minimum": 1},
			},
			"required": []interface{}{"suspendDuration"},
		},
	}
}

func TestFailoverSuspensionSchema_CrossFieldRule(t *testing.T) {
	pv := &PolicyValidator{}
	schema := failoverSuspensionSchema()

	cases := []struct {
		name    string
		params  map[string]interface{}
		wantErr bool
		why     string
	}{
		{
			name:    "multiplier without any duration",
			params:  map[string]interface{}{"maxSuspendMultiplier": float64(8)},
			wantErr: true,
			why:     "a multiplier with no base to multiply silently does nothing",
		},
		{
			name: "multiplier with a zero duration",
			params: map[string]interface{}{
				"suspendDuration":      float64(0),
				"maxSuspendMultiplier": float64(8),
			},
			wantErr: true,
			why:     "suspendDuration 0 disables suspension, so the multiplier is still inert",
		},
		{
			name: "multiplier with a real duration",
			params: map[string]interface{}{
				"suspendDuration":      float64(30),
				"maxSuspendMultiplier": float64(8),
			},
			wantErr: false,
			why:     "the documented, working combination",
		},
		{
			name:    "multiplier of 1 alone",
			params:  map[string]interface{}{"maxSuspendMultiplier": float64(1)},
			wantErr: false,
			why:     "1 disables doubling, so it needs no base",
		},
		{
			name:    "neither set",
			params:  map[string]interface{}{},
			wantErr: false,
			why:     "both defaults apply and the rule must not fire on an empty attachment",
		},
		{
			name:    "duration alone",
			params:  map[string]interface{}{"suspendDuration": float64(30)},
			wantErr: false,
			why:     "the rule is about the multiplier, not the duration",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := pv.validatePolicyParams(tc.params, schema, "policies[0].params", nil)
			if tc.wantErr && len(errs) == 0 {
				t.Fatalf("expected a rejection (%s), got none", tc.why)
			}
			if !tc.wantErr && len(errs) != 0 {
				t.Fatalf("expected acceptance (%s), got %v", tc.why, errs)
			}
		})
	}
}

// The rule must not leak onto another policy. It cannot by construction — it lives in
// model-failover's own schema and a different policy is validated against a different schema —
// but the deleted Go check needed an explicit policy-name guard to achieve this, so the
// property is worth asserting rather than assuming.
func TestFailoverSuspensionSchema_DoesNotApplyToAnotherPolicysSchema(t *testing.T) {
	pv := &PolicyValidator{}
	otherSchema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"maxSuspendMultiplier": map[string]interface{}{"type": "integer"},
		},
	}
	params := map[string]interface{}{"maxSuspendMultiplier": float64(8)}
	if errs := pv.validatePolicyParams(params, otherSchema, "p", nil); len(errs) != 0 {
		t.Fatalf("another policy's schema carries no such rule, so this must pass: %v", errs)
	}
}

// FR-006a, re-pointed at the mechanism that now enforces the schema: a target naming a provider
// that is not deployed in THIS environment is dropped from the chain at transform time and the
// rest of the chain still works. Validation must therefore accept it. Failing the deployment
// instead would make failover the one policy that blocks a GitOps rollout over an environment
// mismatch — so this asserts an absence, which is exactly the kind of property that rots
// silently once the check it guarded is gone.
//
// This side asserts the generic schema pass does not reject it. The matching guarantee — that
// model-failover's manifest never adds an enum or pattern to `provider` — belongs to the policy
// repo that owns the manifest, and cannot be asserted from here.
func TestFailoverTargetsSchema_NeverRejectsAnUnresolvableProvider(t *testing.T) {
	pv := &PolicyValidator{}
	// The targets fragment as the manifest declares it: free-form strings, no enum, no pattern.
	schema := map[string]interface{}{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]interface{}{
			"targets": map[string]interface{}{
				"type": "array",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"model":    map[string]interface{}{"type": "string"},
						"provider": map[string]interface{}{"type": "string"},
						"fallbacks": map[string]interface{}{
							"type": "array",
							"items": map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"model":    map[string]interface{}{"type": "string"},
									"provider": map[string]interface{}{"type": "string"},
								},
							},
						},
					},
				},
			},
		},
	}
	params := map[string]interface{}{
		"targets": []interface{}{
			map[string]interface{}{
				"model": "gpt-4o",
				"fallbacks": []interface{}{
					map[string]interface{}{"model": "x", "provider": "provider-not-in-this-environment"},
				},
			},
		},
	}
	if errs := pv.validatePolicyParams(params, schema, "p", nil); len(errs) != 0 {
		t.Fatalf("an unresolvable provider must not fail validation: %v", errs)
	}
}
