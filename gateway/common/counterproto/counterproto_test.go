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
	"strings"
	"testing"
	"time"
)

// exampleRequest and exampleResponse are the examples of the contract
// (specs/002-budgets-direct-redis/contracts/redis-keys-and-counter-message.md).
const (
	exampleRequest = `{
  "id": "6c1e0a52-5b0e-4a8e-9a7b-2f4f0f1d9c33/1841",
  "counters": {
    "budget:online-shop-monthly:agent=online-shop/support-assistant|apiKey=support-key|llmProvider=openai:2026-12-01": {"add": 0.0135, "inRedis": 42.50},
    "budget-unpriced:online-shop-monthly:agent=online-shop/support-assistant|apiKey=support-key|llmProvider=openai:2026-12-01": {"add": 1, "inRedis": 2},
    "budget:online-shop-team:all:2026-12-01": {"add": 0.0135, "inRedis": 52.77},
    "budget-unpriced:online-shop-team:all:2026-12-01": {"add": 1, "inRedis": 3},
    "budget:online-shop-monthly:agent=online-shop/order-tracker|apiKey=tracker-key|llmProvider=openai:2026-12-01": {"add": 0, "inRedis": 3.05},
    "cost:agent=support-assistant|apiKey=support-key|llmProvider=openai|model=gpt-4o|project=online-shop:2026-12-01": {"add": 0.0135},
    "cost-missing-price:agent=support-assistant|apiKey=support-key|llmProvider=openai|model=ft%3Agpt-4o%3Awso2%3Asupport|project=online-shop:2026-12-01": {"add": 1}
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
	for text, c := range req.Counters {
		key, ok := ParseKey(text)
		if !ok || key.Text() != text || !key.WindowTime().Equal(december) {
			t.Errorf("key %q parsed as %+v, %v", text, key, ok)
		}
		if budget := strings.HasPrefix(key.Namespace, "budget"); budget != (c.InRedis != nil) {
			t.Errorf("%q inRedis %v", text, c.InRedis)
		}
	}
	team := req.Counters["budget:online-shop-team:all:2026-12-01"]
	if team.Add != 0.0135 || team.InRedis == nil || *team.InRedis != 52.77 {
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

// A counter with nothing new still says add: 0, and inRedis is left out while the engine
// has Redis; a response that did not count says ok: false.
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
	if FullSyncMethod != "/wso2.apip.counters.v1.Counters/Sync" {
		t.Fatalf("method path %s", FullSyncMethod)
	}
}
