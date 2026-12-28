/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

package gateway

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wso2/api-platform/cli/utils"
	"gopkg.in/yaml.v3"
)

func writeTempCR(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write temp file: %v", err)
	}
	return path
}

func TestParseResourceCR_ValidYAML(t *testing.T) {
	path := writeTempCR(t, "plan.yaml", `apiVersion: gateway.api-platform.wso2.com/v1
kind: SubscriptionPlan
metadata:
  name: bronze-1k-per-min
spec:
  planName: Bronze
  throttleLimitCount: 1000
  throttleLimitUnit: Min
`)

	cr, err := ParseResourceCR(path, "SubscriptionPlan")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cr.Metadata.Name != "bronze-1k-per-min" {
		t.Errorf("metadata.name = %q, want bronze-1k-per-min", cr.Metadata.Name)
	}
	if cr.Spec["planName"] != "Bronze" {
		t.Errorf("spec.planName = %v, want Bronze", cr.Spec["planName"])
	}
}

func TestParseResourceCR_ValidJSON(t *testing.T) {
	path := writeTempCR(t, "plan.json", `{"kind":"SubscriptionPlan","metadata":{"name":"gold"},"spec":{"planName":"Gold"}}`)

	cr, err := ParseResourceCR(path, "SubscriptionPlan")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cr.Metadata.Name != "gold" {
		t.Errorf("metadata.name = %q, want gold", cr.Metadata.Name)
	}
}

// A JSON file's numbers reach the gateway as written: going through YAML would turn an integer
// above 2^53 into the nearest float64.
func TestParseResourceCR_JSONKeepsExactNumbers(t *testing.T) {
	path := writeTempCR(t, "plan.json", `{"kind":"SubscriptionPlan","metadata":{"name":"gold"},"spec":{"planName":"Gold",`+
		`"conditions":[{"id":"quota","type":"custom","params":{"n":9007199254740993,"ratio":0.5}}]}}`)

	cr, err := ParseResourceCR(path, "SubscriptionPlan")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, err := json.Marshal(cr.Spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"n":9007199254740993`, `"ratio":0.5`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("spec sent as %s, want it to contain %s", out, want)
		}
	}
}

// A file that starts with { but isn't one JSON object is still read as YAML, as before.
func TestParseResourceCR_NotOneJSONObjectIsReadAsYAML(t *testing.T) {
	path := writeTempCR(t, "plan.yaml", `{kind: SubscriptionPlan, metadata: {name: gold}, spec: {planName: Gold}}`)

	cr, err := ParseResourceCR(path, "SubscriptionPlan")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cr.Spec["planName"] != "Gold" {
		t.Errorf("spec.planName = %v, want Gold", cr.Spec["planName"])
	}
}

func TestParseResourceCR_NestedSpecIsStringKeyed(t *testing.T) {
	// yaml.v3 decodes nested maps as map[string]interface{}, which command
	// handlers rely on (e.g. spec.parentRef in the ApiKey CR).
	path := writeTempCR(t, "apikey.yaml", `kind: ApiKey
metadata:
  name: petstore-key-acme
spec:
  parentRef:
    kind: RestApi
    name: petstore-api-v1.0
`)

	cr, err := ParseResourceCR(path, "ApiKey")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	parentRef, ok := cr.Spec["parentRef"].(map[string]interface{})
	if !ok {
		t.Fatalf("spec.parentRef is %T, want map[string]interface{}", cr.Spec["parentRef"])
	}
	if parentRef["name"] != "petstore-api-v1.0" {
		t.Errorf("parentRef.name = %v, want petstore-api-v1.0", parentRef["name"])
	}
}

func TestParseResourceCR_Errors(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"wrong kind", "kind: Subscription\nmetadata:\n  name: x\nspec:\n  apiId: a\n"},
		{"missing kind", "metadata:\n  name: x\nspec:\n  planName: p\n"},
		{"missing name", "kind: SubscriptionPlan\nspec:\n  planName: p\n"},
		{"missing spec", "kind: SubscriptionPlan\nmetadata:\n  name: x\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempCR(t, "cr.yaml", tc.content)
			if _, err := ParseResourceCR(path, "SubscriptionPlan"); err == nil {
				t.Errorf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestParseResourceCR_FileNotFound(t *testing.T) {
	if _, err := ParseResourceCR(filepath.Join(t.TempDir(), "nope.yaml"), "SubscriptionPlan"); err == nil {
		t.Error("expected error for missing file, got nil")
	}
}

// oldJSONSpec reads a JSON CR the way ParseResourceCR did before it kept integers exact: JSON to
// YAML through float64, then YAML.
func oldJSONSpec(t *testing.T, content string) string {
	t.Helper()
	converted, err := utils.ConvertJSONToYAMLIfNeeded([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	var cr ResourceCR
	if err := yaml.Unmarshal(converted, &cr); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(cr.Spec)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// A JSON CR sends every number as before, except an integer above 2^53, which is now exact. A
// gateway field that takes an integer still gets 1000 for 1e3 and 1 for 1.0.
func TestParseResourceCR_JSONNumbersAreSentAsBefore(t *testing.T) {
	sameAsBefore := []string{"0", "-0", "50", "-7", "1e3", "1E3", "1.0", "1000.0", "0.5", "-2.5", "1e-3",
		"1.5e2", "9007199254740992", "1e21", "1e300", "12345678901234567890", "1e400"}
	nowExact := []string{"9007199254740993", "9223372036854775807", "-9007199254740993"}

	for _, number := range append(sameAsBefore, nowExact...) {
		content := `{"kind":"SubscriptionPlan","metadata":{"name":"gold"},"spec":{"throttleLimitCount":` + number +
			`,"conditions":[{"id":"quota","type":"custom","params":{"n":[` + number + `]}}]}}`
		path := writeTempCR(t, "plan.json", content)
		cr, err := ParseResourceCR(path, "SubscriptionPlan")
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", number, err)
		}
		got, err := json.Marshal(cr.Spec)
		if err != nil {
			t.Fatal(err)
		}
		old := oldJSONSpec(t, content)
		exact := `{"conditions":[{"id":"quota","params":{"n":[` + number + `]},"type":"custom"}],"throttleLimitCount":` + number + `}`

		switch {
		case slices.Contains(nowExact, number):
			if string(got) != exact {
				t.Errorf("%s: spec sent as %s, want %s", number, got, exact)
			}
			if old == exact {
				t.Errorf("%s: the old path was already exact; move it to sameAsBefore", number)
			}
		case string(got) != old:
			t.Errorf("%s: spec sent as %s, before it was %s", number, got, old)
		}
	}
}

// 1e3 and 1.0 reach the gateway as integers, which its integer fields need.
func TestParseResourceCR_JSONIntegerSpellingsStayIntegers(t *testing.T) {
	path := writeTempCR(t, "plan.json", `{"kind":"SubscriptionPlan","metadata":{"name":"gold"},`+
		`"spec":{"throttleLimitCount":1e3,"timeAmount":1.0}}`)

	cr, err := ParseResourceCR(path, "SubscriptionPlan")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, err := json.Marshal(cr.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"throttleLimitCount":1000,"timeAmount":1}`; string(out) != want {
		t.Errorf("spec sent as %s, want %s", out, want)
	}
}
