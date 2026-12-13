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
	"reflect"
	"strings"
	"testing"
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
		if got := PropertyNames(tc.schema); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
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
		{"unreferenced $defs are not parameters", map[string]interface{}{
			"properties": obj("p")["properties"],
			"$defs":      map[string]interface{}{"unused": obj("q")},
		}, []string{"p"}},
	}
	for _, tc := range cases {
		got := PropertyNames(tc.schema)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") || got == nil {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
