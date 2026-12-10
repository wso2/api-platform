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

package aicost

import (
	"strings"
	"testing"
)

// A budget that cannot be applied is reported by what is wrong with it, never by repeating what was
// configured: its amount, period, types and expressions are an operator's input, and the error is logged.
func TestCompileErrorsDoNotRepeatTheConfiguredValues(t *testing.T) {
	c, err := newCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	const value = "value-from-the-budget"
	body := func(change func(m map[string]any)) map[string]any {
		m := map[string]any{
			"name":     "b",
			"limit":    map[string]any{"amount": "10", "period": "month", "action": "block"},
			"resource": map[string]any{"allocation": "shared"},
		}
		change(m)
		return m
	}
	cases := map[string]map[string]any{
		"amount":         body(func(m map[string]any) { m["limit"].(map[string]any)["amount"] = value }),
		"period":         body(func(m map[string]any) { m["limit"].(map[string]any)["period"] = value }),
		"allocation":     body(func(m map[string]any) { m["resource"].(map[string]any)["allocation"] = value }),
		"consumer type":  body(func(m map[string]any) { m["consumers"] = []any{map[string]any{"type": value}} }),
		"exemption type": body(func(m map[string]any) { m["exemptions"] = []any{map[string]any{"type": value}} }),
		"expression": body(func(m map[string]any) {
			m["consumers"] = []any{map[string]any{"type": "attribute", "expression": "request." + value + " ==="}}
		}),
	}
	for name, b := range cases {
		_, err := c.compile(b)
		if err == nil {
			t.Errorf("%s: a budget with a bad value was accepted", name)
			continue
		}
		if strings.Contains(err.Error(), value) {
			t.Errorf("%s: the error repeats the configured value: %v", name, err)
		}
	}
}
