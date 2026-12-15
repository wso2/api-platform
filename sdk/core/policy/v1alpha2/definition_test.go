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

package policyv1alpha2

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPropertyNames(t *testing.T) {
	cases := map[string]struct {
		schema map[string]interface{}
		want   []string
	}{
		"nil":   {nil, []string{}},
		"empty": {map[string]interface{}{"type": "object"}, []string{}},
		"top level": {map[string]interface{}{"properties": map[string]interface{}{"b": 1, "a": 2}},
			[]string{"a", "b"}},
		"combinators only": {map[string]interface{}{
			"oneOf": []interface{}{
				map[string]interface{}{"properties": map[string]interface{}{"x": 1}},
				map[string]interface{}{"allOf": []interface{}{map[string]interface{}{"properties": map[string]interface{}{"y": 1}}}},
			},
			"anyOf": []interface{}{"not a schema", map[string]interface{}{"properties": map[string]interface{}{"x": 1, "z": 1}}},
		}, []string{"x", "y", "z"}},
		"mixed": {map[string]interface{}{
			"properties": map[string]interface{}{"a": 1},
			"allOf":      []interface{}{map[string]interface{}{"properties": map[string]interface{}{"b": 1}}},
		}, []string{"a", "b"}},
	}
	for name, tc := range cases {
		if got, err := PropertyNames(tc.schema); err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v (%v), want %v", name, got, err, tc.want)
		}
	}
}

// Parameters declared behind a local $ref are found, as the controller's validation finds
// them; otherwise parameter isolation would drop every one of them (#4673 review).
func TestPropertyNamesFollowsLocalRef(t *testing.T) {
	obj := func(names ...string) map[string]interface{} {
		props := map[string]interface{}{}
		for _, n := range names {
			props[n] = map[string]interface{}{"type": "string"}
		}
		return map[string]interface{}{"type": "object", "properties": props}
	}
	cases := []struct {
		name   string
		schema map[string]interface{}
		want   []string
	}{
		{"root $ref to $defs", map[string]interface{}{
			"$ref":  "#/$defs/params",
			"$defs": map[string]interface{}{"params": obj("audiences", "maxBookings")},
		}, []string{"audiences", "maxBookings"}},
		// gojsonschema validates only the referenced schema, so a beside the $ref is never
		// checked and is not a declared parameter.
		{"keywords beside $ref are ignored", map[string]interface{}{
			"properties":  obj("a")["properties"],
			"$ref":        "#/definitions/more",
			"definitions": map[string]interface{}{"more": obj("b")},
		}, []string{"b"}},
		{"beside a broken $ref too", map[string]interface{}{
			"properties": obj("a")["properties"],
			"$ref":       "#/definitions/none",
		}, []string{}},
		{"beside an external $ref too", map[string]interface{}{
			"properties": obj("a")["properties"],
			"$ref":       "other.yaml#/params",
		}, []string{}},
		{"percent-encoded pointer", map[string]interface{}{
			"$ref":  "#/$defs/my%20params",
			"$defs": map[string]interface{}{"my params": obj("enc")},
		}, []string{"enc"}},
		{"percent-encoded percent", map[string]interface{}{
			"$ref":  "#/$defs/a%25b",
			"$defs": map[string]interface{}{"a%b": obj("pct")},
		}, []string{"pct"}},
		{"$ref inside allOf", map[string]interface{}{
			"allOf": []interface{}{map[string]interface{}{"$ref": "#/$defs/x"}},
			"$defs": map[string]interface{}{"x": obj("x1")},
		}, []string{"x1"}},
		{"chained $ref", map[string]interface{}{
			"$ref":  "#/$defs/a",
			"$defs": map[string]interface{}{"a": map[string]interface{}{"$ref": "#/$defs/b"}, "b": obj("deep")},
		}, []string{"deep"}},
		{"escaped pointer", map[string]interface{}{
			"$ref":  "#/$defs/a~1b",
			"$defs": map[string]interface{}{"a/b": obj("esc")},
		}, []string{"esc"}},
		{"cycle ends", map[string]interface{}{
			"$ref": "#/$defs/a",
			"$defs": map[string]interface{}{
				"a": map[string]interface{}{"$ref": "#/$defs/b"},
				"b": map[string]interface{}{"$ref": "#/$defs/a"},
			},
		}, []string{}},
		{"self reference ends", map[string]interface{}{"$ref": "#"}, []string{}},
		{"other document not followed", map[string]interface{}{"$ref": "other.yaml#/params"}, []string{}},
		{"missing target", map[string]interface{}{"$ref": "#/$defs/none"}, []string{}},
		{"pointer through an array", map[string]interface{}{
			"$ref":        "#/definitions/variants/1",
			"definitions": map[string]interface{}{"variants": []interface{}{obj("v0"), obj("v1")}},
		}, []string{"v1"}},
		{"array index out of range", map[string]interface{}{
			"$ref":        "#/definitions/variants/2",
			"definitions": map[string]interface{}{"variants": []interface{}{obj("v0"), obj("v1")}},
		}, []string{}},
		{"array index not a number", map[string]interface{}{
			"$ref":        "#/definitions/variants/first",
			"definitions": map[string]interface{}{"variants": []interface{}{obj("v0")}},
		}, []string{}},
		{"pointer through a scalar", map[string]interface{}{
			"$ref":        "#/definitions/name/x",
			"definitions": map[string]interface{}{"name": "params"},
		}, []string{}},
		{"anchor is not a pointer", map[string]interface{}{
			"$ref":  "#params",
			"$defs": map[string]interface{}{"params": obj("p")},
		}, []string{}},
		{"unreferenced $defs are not parameters", map[string]interface{}{
			"properties": obj("p")["properties"],
			"$defs":      map[string]interface{}{"unused": obj("q")},
		}, []string{"p"}},
	}
	for _, tc := range cases {
		got, err := PropertyNames(tc.schema)
		if err != nil || strings.Join(got, ",") != strings.Join(tc.want, ",") || got == nil {
			t.Errorf("%s: got %v (%v), want %v", tc.name, got, err, tc.want)
		}
	}
}

// nestAllOf wraps leaf in n levels of allOf.
func nestAllOf(n int, leaf map[string]interface{}) map[string]interface{} {
	for i := 0; i < n; i++ {
		leaf = map[string]interface{}{"allOf": []interface{}{leaf}}
	}
	return leaf
}

// A schema the walk cannot read completely is an error, never a shorter list: parameter
// isolation would silently drop every name the list misses (#4673 review).
func TestPropertyNamesRefusesWhatItCannotReadCompletely(t *testing.T) {
	leaf := map[string]interface{}{"properties": map[string]interface{}{"quota": 1}}

	// Exactly at the limit still works; one level more is refused.
	if got, err := PropertyNames(nestAllOf(maxSchemaCombinatorDepth, leaf)); err != nil || !reflect.DeepEqual(got, []string{"quota"}) {
		t.Fatalf("depth %d: %v (%v)", maxSchemaCombinatorDepth, got, err)
	}
	if _, err := PropertyNames(nestAllOf(maxSchemaCombinatorDepth+1, leaf)); err == nil || !strings.Contains(err.Error(), "deeper than") {
		t.Fatalf("depth %d: want a depth error, got %v", maxSchemaCombinatorDepth+1, err)
	}
	// The same through a chain of nine references.
	defs := map[string]interface{}{"r9": leaf}
	for i := 8; i >= 1; i-- {
		defs[fmt.Sprintf("r%d", i)] = map[string]interface{}{"$ref": fmt.Sprintf("#/$defs/r%d", i+1)}
	}
	if _, err := PropertyNames(map[string]interface{}{"$ref": "#/$defs/r1", "$defs": defs}); err == nil {
		t.Fatal("a reference chain past the limit must be refused")
	}

	// An $id below the root changes what "#/..." means for the validator; refuse it.
	scoped := map[string]interface{}{"allOf": []interface{}{map[string]interface{}{
		"$id":   "https://schemas.example/branch.json",
		"$defs": map[string]interface{}{"p": leaf},
		"$ref":  "#/$defs/p",
	}}}
	if _, err := PropertyNames(scoped); err == nil || !strings.Contains(err.Error(), "$id") {
		t.Fatalf("nested $id: want an error, got %v", err)
	}
	// An $id on the root is the document's own name, including when "#" points back to it.
	rooted := map[string]interface{}{"$id": "https://schemas.example/p.json", "properties": map[string]interface{}{"a": 1},
		"allOf": []interface{}{map[string]interface{}{"$ref": "#"}}}
	if got, err := PropertyNames(rooted); err != nil || !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("root $id: %v (%v)", got, err)
	}

	// Too many subschemas, even shallow ones, is refused.
	wide := make([]interface{}, maxSchemaSteps)
	for i := range wide {
		wide[i] = map[string]interface{}{"type": "object"}
	}
	if _, err := PropertyNames(map[string]interface{}{"allOf": wide}); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("wide schema: want a size error, got %v", err)
	}
}

// Shared reference targets are walked once per depth budget, not once per path: three
// definitions with 100 references each to the next would otherwise take about 1e6 steps,
// far past maxSchemaSteps, so this passing shows each target is expanded once.
func TestPropertyNamesSharedReferencesStayLinear(t *testing.T) {
	refs := func(to string) map[string]interface{} {
		all := make([]interface{}, 100)
		for i := range all {
			all[i] = map[string]interface{}{"$ref": "#/$defs/" + to}
		}
		return map[string]interface{}{"allOf": all}
	}
	defs := map[string]interface{}{
		"d1": refs("d2"), "d2": refs("d3"), "d3": refs("d4"),
		"d4": map[string]interface{}{"properties": map[string]interface{}{"limit": 1}},
	}
	start := time.Now()
	got, err := PropertyNames(map[string]interface{}{"$ref": "#/$defs/d1", "$defs": defs})
	if err != nil || !reflect.DeepEqual(got, []string{"limit"}) {
		t.Fatalf("got %v (%v)", got, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v", d)
	}

	// A target first reached with little depth left is walked again when a shorter path
	// reaches it with more, so its deeper names are still found.
	deepFirst := map[string]interface{}{
		"allOf": []interface{}{nestAllOf(maxSchemaCombinatorDepth-3, map[string]interface{}{"$ref": "#/$defs/t"}), map[string]interface{}{"$ref": "#/$defs/t"}},
		"$defs": map[string]interface{}{"t": nestAllOf(1, map[string]interface{}{"properties": map[string]interface{}{"x": 1}})},
	}
	if got, err := PropertyNames(deepFirst); err != nil || !reflect.DeepEqual(got, []string{"x"}) {
		t.Fatalf("deep first: %v (%v)", got, err)
	}
}
