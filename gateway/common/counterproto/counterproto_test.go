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

package counterproto

import (
	"math"
	"testing"
	"time"
)

// exampleRequest and exampleResponse are the examples of the contract
// (specs/002-budgets-direct-redis/contracts/redis-keys-and-counter-message.md).
const (
	exampleRequest = `{
  "id": "6c1e0a52-5b0e-4a8e-9a7b-2f4f0f1d9c33/1841",
  "counters": {
    "budget:online-shop-monthly:agent=online-shop/support-assistant|apiKey=support-key|llmProvider=openai:2026-12-01": {"add": 0.0135},
    "budget-unpriced:online-shop-monthly:agent=online-shop/support-assistant|apiKey=support-key|llmProvider=openai:2026-12-01": {"add": 1},
    "budget:online-shop-team:all:2026-12-01": {"add": 0.0135},
    "budget-unpriced:online-shop-team:all:2026-12-01": {"add": 1},
    "budget:online-shop-monthly:agent=online-shop/order-tracker|apiKey=tracker-key|llmProvider=openai:2026-12-01": {"add": 0},
    "cost:agent=support-assistant|apiKey=support-key|llmProvider=openai|model=gpt-4o|project=online-shop:2026-12-01": {"add": 0.0135},
    "cost-missing-price:agent=support-assistant|apiKey=support-key|llmProvider=openai|model=ft%3Agpt-4o%3Achoreo%3Asupport|project=online-shop:2026-12-01": {"add": 1}
  }
}`
	exampleResponse = `{
  "id": "6c1e0a52-5b0e-4a8e-9a7b-2f4f0f1d9c33/1841",
  "ok": true,
  "totals": {
    "budget:online-shop-monthly:agent=online-shop/support-assistant|apiKey=support-key|llmProvider=openai:2026-12-01": 42.5135,
    "budget:online-shop-team:all:2026-12-01": 52.7835
  }
}`
)

func TestTheContractExampleDecodes(t *testing.T) {
	req := &SyncRequest{}
	if err := (Codec{}).Unmarshal([]byte(exampleRequest), req); err != nil {
		t.Fatal(err)
	}
	if req.ID != "6c1e0a52-5b0e-4a8e-9a7b-2f4f0f1d9c33/1841" || len(req.Counters) != 7 {
		t.Fatalf("request %q with %d counters", req.ID, len(req.Counters))
	}
	december := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for text := range req.Counters {
		key, ok := ParseKey(text)
		if !ok || key.Text() != text || !key.WindowTime().Equal(december) {
			t.Errorf("key %q parsed as %+v, %v", text, key, ok)
		}
	}
	team := req.Counters["budget:online-shop-team:all:2026-12-01"]
	if team.Add != 0.0135 {
		t.Fatalf("team %+v", team)
	}
	resp := &SyncResponse{}
	if err := (Codec{}).Unmarshal([]byte(exampleResponse), resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.ID != req.ID || resp.Totals["budget:online-shop-team:all:2026-12-01"] != 52.7835 {
		t.Fatalf("response %+v", resp)
	}
}

// A counter with nothing new still says add: 0; a response that did not count says
// ok: false.
func TestMessagesAsTheContractWritesThem(t *testing.T) {
	data, err := Codec{}.Marshal(&SyncRequest{ID: "e/1", Counters: map[string]Counter{"budget:team:all:2026-12-01": {}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"id":"e/1","counters":{"budget:team:all:2026-12-01":{"add":0}}}`; string(data) != want {
		t.Fatalf("request %s", data)
	}
	data, err = Codec{}.Marshal(&SyncResponse{ID: "e/1"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"id":"e/1","ok":false}`; string(data) != want {
		t.Fatalf("response %s", data)
	}
}

func TestKeyTextRoundTrips(t *testing.T) {
	day := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for _, k := range []Key{
		KeyFor("budget", "team:attribute=a%3Ab", day),
		KeyFor("odd:name%", "x:y:z", day.Add(time.Hour)),
		KeyFor("ratelimit", "x", time.Time{}),
		KeyFor("ratelimit", "", day),
	} {
		got, ok := ParseKey(k.Text())
		if !ok || got != k {
			t.Errorf("%+v: %q parsed as %+v, %v", k, k.Text(), got, ok)
		}
	}
	if got := KeyFor("budget", "team:all", day).Text(); got != "budget:team:all:2026-11-01" {
		t.Errorf("text %q", got)
	}
	for _, bad := range []string{"", "budget", "budget:team", ":team:2026-11-01", "budget:team:soon"} {
		if _, ok := ParseKey(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestCodecRejectsOtherTypes(t *testing.T) {
	if _, err := (Codec{}).Marshal("text"); err == nil {
		t.Fatal("encoded a type that is not a counterproto message")
	}
	if err := (Codec{}).Unmarshal([]byte(`{}`), new(string)); err == nil {
		t.Fatal("decoded into a type that is not a counterproto message")
	}
	if FullSyncMethod != "/choreolabs.apip.counters.v1.Counters/Sync" {
		t.Fatalf("method path %s", FullSyncMethod)
	}
}

// Only an amount above zero and up to MaxAdd is added: a counter count is a spend or a request
// count, so NaN, an infinity, a negative number or one above MaxAdd is dropped, and the counter
// is still read back.
func TestPartsAddsOnlyFiniteAmountsAboveZero(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	name := func(who string) string { return KeyFor("budget", who, day).Text() }
	req := SyncRequest{ID: "e/1", Counters: map[string]Counter{
		name("good"):     {Add: 5},
		name("zero"):     {Add: 0},
		name("negative"): {Add: -1},
		name("nan"):      {Add: math.NaN()},
		name("inf"):      {Add: math.Inf(1)},
		name("neginf"):   {Add: math.Inf(-1)},
	}}
	adds, keys, unreadable := req.Parts(func(Key) bool { return true })
	if len(adds) != 1 || adds[0].Key != KeyFor("budget", "good", day) || adds[0].Delta != 5 {
		t.Errorf("adds %+v, want only the 5", adds)
	}
	if len(keys) != 6 || len(unreadable) != 0 {
		t.Errorf("read back %d keys, %d unreadable; want 6 and 0", len(keys), len(unreadable))
	}
}

// An amount is added up to MaxAdd and ignored above it, whatever its size; the counter is still
// read back, and the other counters of the request are added as usual.
func TestPartsIgnoresAmountsAboveMaxAdd(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name  string
		add   float64
		added bool
	}{
		{"just above zero", math.SmallestNonzeroFloat64, true},
		{"at the maximum", MaxAdd, true},
		{"just below the maximum", math.Nextafter(MaxAdd, 0), true},
		{"just above the maximum", math.Nextafter(MaxAdd, math.Inf(1)), false},
		{"ten times the maximum", MaxAdd * 10, false},
		{"largest finite", math.MaxFloat64, false},
		{"positive infinity", math.Inf(1), false},
		{"negative infinity", math.Inf(-1), false},
		{"NaN", math.NaN(), false},
		{"negative", -1, false},
		{"zero", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			big := KeyFor("budget", "big", day)
			other := KeyFor("budget", "other", day)
			req := SyncRequest{ID: "e/1", Counters: map[string]Counter{
				big.Text(): {Add: tt.add}, other.Text(): {Add: 2},
			}}
			adds, keys, unreadable := req.Parts(func(Key) bool { return true })
			var got *Add
			for i := range adds {
				if adds[i].Key == big {
					got = &adds[i]
				}
			}
			if tt.added {
				if got == nil || got.Delta != tt.add {
					t.Errorf("adds %+v, want %v added", adds, tt.add)
				}
			} else if got != nil {
				t.Errorf("adds %+v, want %v ignored", adds, tt.add)
			}
			if len(adds) != map[bool]int{true: 2, false: 1}[tt.added] {
				t.Errorf("%d adds, the other counter must always be added", len(adds))
			}
			if len(keys) != 2 || len(unreadable) != 0 {
				t.Errorf("read back %d keys, %d unreadable; want 2 and 0", len(keys), len(unreadable))
			}
		})
	}
}
