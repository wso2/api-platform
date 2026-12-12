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
