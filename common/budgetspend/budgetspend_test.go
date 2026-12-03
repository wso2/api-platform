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

package budgetspend

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCounterIDsAreReadableAndCarryTheBudget(t *testing.T) {
	values := []Value{{"llmProvider", "openai"}, {"apiKey", "support-key"}, {"agent", "online-shop/support-assistant"}}
	id := CounterID("online-shop-monthly", Who(values))
	if want := "online-shop-monthly:agent=online-shop/support-assistant|apiKey=support-key|llmProvider=openai"; id != want {
		t.Fatalf("CounterID = %s, want %s", id, want)
	}
	if got := CounterID("online-shop-team", Who(nil)); got != "online-shop-team:all" {
		t.Fatalf("shared CounterID = %s", got)
	}
	if !strings.HasPrefix(id, CounterIDPrefix("online-shop-monthly")) || strings.HasPrefix(id, CounterIDPrefix("online-shop")) {
		t.Fatal("the prefix does not pick out exactly the budget's counters")
	}
}

// What is read back from a counter ID is what was written, separators included.
func TestCounterIDsParseBack(t *testing.T) {
	values := []Value{{"attribute", "R&D: a|b=c 50%"}, {"attribute", "%3A"}, {"llmProvider", "openai"}}
	for _, name := range []string{"research", "a:b|c%"} {
		budget, got, ok := ParseCounterID(CounterID(name, Who(values)))
		if !ok || budget != name || !slices.Equal(got, values) {
			t.Fatalf("parsed %q %v %v, want %q %v", budget, got, ok, name, values)
		}
	}
	if budget, got, ok := ParseCounterID("team:all"); !ok || budget != "team" || got != nil {
		t.Fatalf("shared: %q %v %v", budget, got, ok)
	}
	for _, bad := range []string{"", "team", ":all", "team:", "team:openai", "team:=x"} {
		if _, _, ok := ParseCounterID(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
	want := map[string]string{"attribute": "R&D: a|b=c 50%", "attribute.2": "%3A", "llmProvider": "openai"}
	if got := Labels(values); !maps.Equal(got, want) {
		t.Fatalf("Labels = %v", got)
	}
}

// The control plane already holds spend and cost under these IDs: they were produced by
// the code that counted under UUID keys, and must not change.
func TestControlPlaneIDsAreUnchanged(t *testing.T) {
	usages := []struct {
		budget string
		values []Value
		want   string
	}{
		{"online-shop-monthly", []Value{{"agent", "online-shop/support-assistant"}, {"apiKey", "support-key"}, {"llmProvider", "openai"}},
			"11403fc5-3477-5d64-b985-1933410340e8"},
		{"online-shop-team", nil, "5bacfde5-ebca-56b3-a3d7-a5b20c27b4cf"},
		{"research", []Value{{"attribute", "R&D: a|b=c 50%"}, {"attribute", "alice@wso2.com"}, {"llmProvider", "openai"}},
			"9de5ef70-d91e-56d1-9f56-f47c207a0f70"},
	}
	for _, u := range usages {
		_, parsed, ok := ParseCounterID(CounterID(u.budget, Who(u.values)))
		if got := UsageUUID(u.budget, parsed); !ok || got != u.want {
			t.Errorf("%s: usage ID %s, want %s", u.budget, got, u.want)
		}
	}
	costs := []struct {
		values []Value
		want   string
	}{
		{[]Value{{"agent", "support-assistant"}, {"apiKey", "support-key"}, {"llmProvider", "openai"}, {"model", "gpt-4o"}, {"project", "online-shop"}},
			"adc7adf8-8e54-57f0-b807-4cf41a7a36f9"},
		{[]Value{{"llmProvider", "openai"}, {"model", "ft:gpt-4o:wso2:support"}, {"user", "alice@wso2.com"}, {"environment", "prod"}},
			"49c730d9-c356-5e3a-97e0-f3960a9a407d"},
	}
	for _, c := range costs {
		parsed, ok := ParseWho(Who(c.values))
		if got := CostID(Labels(parsed)); !ok || got != c.want {
			t.Errorf("cost ID %s, want %s", got, c.want)
		}
	}
}

func TestPeriods(t *testing.T) {
	now := time.Date(2026, 11, 18, 15, 4, 5, 0, time.UTC) // a Wednesday
	cases := []struct{ period, start, end string }{
		{PeriodDay, "2026-11-18", "2026-11-19"},
		{PeriodWeek, "2026-11-16", "2026-11-23"},
		{PeriodMonth, "2026-11-01", "2026-12-01"},
	}
	for _, c := range cases {
		start := PeriodStart(c.period, now)
		if got := start.Format(time.DateOnly); got != c.start {
			t.Errorf("%s start = %s, want %s", c.period, got, c.start)
		}
		if got := PeriodEnd(c.period, start).Format(time.DateOnly); got != c.end {
			t.Errorf("%s end = %s, want %s", c.period, got, c.end)
		}
	}
}

func TestFormatUSD(t *testing.T) {
	if got := FormatUSD(0.1 + 0.2); got != "0.3" {
		t.Fatalf("FormatUSD = %s", got)
	}
}

type recordingDeleter struct{ calls []string }

func (r *recordingDeleter) Delete(_ context.Context, namespace, prefix string) error {
	r.calls = append(r.calls, namespace+"|"+prefix)
	return nil
}

func TestDeleteSpendClearsBothNamespaces(t *testing.T) {
	r := &recordingDeleter{}
	if err := DeleteSpend(context.Background(), r, "team"); err != nil {
		t.Fatal(err)
	}
	prefix := CounterIDPrefix("team")
	want := []string{NamespaceSpend + "|" + prefix, NamespaceUnpriced + "|" + prefix}
	if len(r.calls) != 2 || r.calls[0] != want[0] || r.calls[1] != want[1] {
		t.Fatalf("deleted %v, want %v", r.calls, want)
	}
}
