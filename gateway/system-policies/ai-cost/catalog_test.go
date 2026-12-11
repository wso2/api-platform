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
	"fmt"
	"slices"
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

// A request that would charge more than maxUsagesPerBudget usages of one budget is charged to
// the first of them (sorted), not skipped; a second split gets what is left of the cap.
func TestASplitBeyondTheCapIsChargedToTheFirstUsages(t *testing.T) {
	values := func(n int, prefix string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s%03d", prefix, i)
		}
		return out
	}
	usagesOf := func(splits []string, headers map[string][]string) []usage {
		t.Helper()
		var consumers []any
		for _, expression := range splits {
			consumers = append(consumers, attribute("separate", expression))
		}
		source := &fakeSource{}
		source.set(budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, map[string]any{"consumers": consumers}))
		c, err := newCatalog(source)
		if err != nil {
			t.Fatal(err)
		}
		activation := func() map[string]any { return map[string]any{"request": map[string]any{"Headers": headers}} }
		got, ok := c.current()[0].matches("openai", caller{}, activation)
		if !ok {
			t.Fatal("the budget was not applied")
		}
		return got
	}
	team := `request.Headers["x-team"]`
	region := `request.Headers["x-region"]`

	if got := usagesOf([]string{team}, map[string][]string{"x-team": values(maxUsagesPerBudget, "t")}); len(got) != maxUsagesPerBudget {
		t.Errorf("at the cap: %d usages, want %d", len(got), maxUsagesPerBudget)
	}

	// Sent in reverse, so "the first" can only mean the sorted first.
	all := values(100, "t")
	reversed := slices.Clone(all)
	slices.Reverse(reversed)
	got := usagesOf([]string{team}, map[string][]string{"x-team": reversed})
	want := usagesOf([]string{team}, map[string][]string{"x-team": all[:maxUsagesPerBudget]})
	if len(got) != maxUsagesPerBudget {
		t.Fatalf("over the cap: %d usages, want %d", len(got), maxUsagesPerBudget)
	}
	ids := map[string]bool{}
	for _, u := range want {
		ids[u.id] = true
	}
	for _, u := range got {
		if !ids[u.id] {
			t.Errorf("usage %s is not one of the first %d values", u.id, maxUsagesPerBudget)
		}
	}

	// 10 teams use 10 of the cap; the second split gets floor(64/10) = 6 of its 30 regions.
	two := usagesOf([]string{team, region}, map[string][]string{"x-team": values(10, "t"), "x-region": values(30, "r")})
	if len(two) != 60 {
		t.Errorf("two splits: %d usages, want 60", len(two))
	}
}
