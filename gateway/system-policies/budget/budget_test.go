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

package budget

import (
	"context"
	"encoding/json"
	"github.com/wso2/api-platform/common/budgetspend"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wso2/api-platform/sdk/core/counters"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

const (
	testBudgetUUID = "0b5e4f8a-6d1c-4c8e-9a52-3f1d2c7b9e10"
	otherUUID      = "9a41c7e0-1b3d-4e8f-a6c5-0d9b2e7f1a34"
)

// fakeSource stands in for the lazy-resource store.
type fakeSource struct {
	version   uint64
	resources map[string]*policy.LazyResource
}

func (f *fakeSource) Version() uint64 { return f.version }

func (f *fakeSource) GetResourcesByType(resourceType string) (map[string]*policy.LazyResource, error) {
	out := map[string]*policy.LazyResource{}
	for id, r := range f.resources {
		if r.ResourceType == resourceType {
			out[id] = r
		}
	}
	return out, nil
}

// set publishes budgets, replacing what was there, as the controller does.
func (f *fakeSource) set(bodies ...map[string]any) {
	f.resources = map[string]*policy.LazyResource{}
	for _, body := range bodies {
		name := body["name"].(string)
		f.resources[name] = &policy.LazyResource{ID: name, ResourceType: LazyResourceType, Resource: body}
	}
	f.version++
}

// budgetBody is a published budget, in the form it arrives over xDS.
func budgetBody(name, id, amount, period, action string, resource map[string]any, extra map[string]any) map[string]any {
	body := map[string]any{
		"uuid": id, "name": name,
		"limit":    map[string]any{"amount": amount, "period": period, "action": action, "blockAt": float64(100)},
		"resource": resource,
	}
	for k, v := range extra {
		if k == "blockAt" {
			body["limit"].(map[string]any)["blockAt"] = v
			continue
		}
		body[k] = v
	}
	return body
}

func oneProvider(id string) map[string]any {
	return map[string]any{"type": "llmProvider", "allocation": "shared", "id": id}
}

var (
	allProviders  = map[string]any{"type": "llmProvider", "allocation": "shared"}
	eachProvider  = map[string]any{"type": "llmProvider", "allocation": "separate"}
	wednesdayNoon = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
)

func consumers(entries ...map[string]any) map[string]any {
	list := make([]any, len(entries))
	for i, e := range entries {
		list[i] = e
	}
	return map[string]any{"consumers": list}
}

func attribute(allocation, expression string) map[string]any {
	return map[string]any{"type": "attribute", "allocation": allocation, "expression": expression}
}

// testPolicy is a policy over a fake source with a fixed clock.
func testPolicy(t *testing.T, bodies ...map[string]any) (*BudgetSystemPolicy, *fakeSource, *time.Time) {
	t.Helper()
	source := &fakeSource{}
	source.set(bodies...)
	p := newPolicy(source)
	p.tracker = newTracker(counters.NewMemory())
	now := wednesdayNoon
	p.now = func() time.Time { return now }
	return p, source, &now
}

// call is one request: its provider, token claims and headers.
type call struct {
	provider    string
	subject     string
	claims      map[string]any
	headers     map[string][]string
	params      map[string]any // the route's policy parameters
	project     string         // the route's project ID
	environment string         // the route's environment ID
	apiKey      string         // the hash of the API key the request authenticated with
}

func (c call) context() *policy.RequestHeaderContext {
	shared := &policy.SharedContext{Metadata: map[string]any{}, ProjectID: c.project, EnvironmentID: c.environment}
	if c.provider != "" {
		shared.Metadata[metadataProviderName] = c.provider
	}
	if c.subject != "" || c.claims != nil {
		shared.AuthContext = &policy.AuthContext{Authenticated: true, AuthType: "jwt", Subject: c.subject, TypedProperties: c.claims}
	}
	if c.apiKey != "" {
		shared.APIId = "route-1"
		shared.AuthContext = &policy.AuthContext{Authenticated: true, AuthType: "apikey", TokenId: c.apiKey}
	}
	return &policy.RequestHeaderContext{SharedContext: shared, Headers: policy.NewHeaders(c.headers), Path: "/chat/completions", Method: http.MethodPost}
}

// send admits the call and, when it is admitted, ends its response with the given cost.
// It returns the refusal, or nil when the call was admitted.
func send(t *testing.T, p *BudgetSystemPolicy, c call, cost string) *policy.ImmediateResponse {
	t.Helper()
	req := c.context()
	action := p.OnRequestHeaders(context.Background(), req, c.params)
	if refused, ok := action.(policy.ImmediateResponse); ok {
		return &refused
	}
	if cost != "" {
		req.Metadata[metadataLLMCost] = cost
		req.Metadata[metadataLLMCostStatus] = costStatusCalculated
	}
	p.OnResponseBodyChunk(context.Background(), &policy.ResponseStreamContext{SharedContext: req.SharedContext}, &policy.StreamBody{EndOfStream: true}, nil)
	return nil
}

func TestBlockBudgetRefusesAtItsBlockPoint(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("team-daily", testBudgetUUID, "10.00", "day", "block", oneProvider("openai"),
		map[string]any{"blockAt": float64(50)}))
	openai := call{provider: "openai", subject: "alice"}

	if refused := send(t, p, openai, "4.9900000000"); refused != nil {
		t.Fatalf("refused below the block point: %s", refused.Body)
	}
	if refused := send(t, p, openai, "0.0100000000"); refused != nil {
		t.Fatalf("refused below the block point: %s", refused.Body)
	}
	refused := send(t, p, openai, "")
	if refused == nil {
		t.Fatal("admitted at the block point ($5 of $10 at 50%)")
	}
	if refused.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status %d", refused.StatusCode)
	}
	var body refusalBody
	if err := json.Unmarshal(refused.Body, &body); err != nil {
		t.Fatal(err)
	}
	want := refusedBudget{Budget: "team-daily", Limit: "10.00", Period: "day", ResetsAt: "2026-11-12T00:00:00Z"}
	if body.Code != policy.FaultCodeThrottledCustomPolicy || len(body.Budgets) != 1 || body.Budgets[0] != want {
		t.Fatalf("body %+v", body)
	}
	if !refused.IsFault || refused.Fault == nil || refused.Fault.Code != policy.FaultCodeThrottledCustomPolicy ||
		refused.Fault.Type != policy.FaultTypeThrottling || refused.Fault.Direction != policy.DirectionRequest {
		t.Fatalf("not declared a throttling fault: %+v %+v", refused.IsFault, refused.Fault)
	}
	if got := refused.Headers["Retry-After"]; got != "43200" {
		t.Fatalf("Retry-After %q, want 43200 (12 hours)", got)
	}

	// Another provider is not covered.
	if refused := send(t, p, call{provider: "anthropic", subject: "alice"}, ""); refused != nil {
		t.Fatal("refused a provider the budget does not cover")
	}
}

func TestAllowBudgetNeverRefuses(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("watch", testBudgetUUID, "1", "day", "allow", allProviders, nil))
	for i := 0; i < 3; i++ {
		if refused := send(t, p, call{provider: "openai"}, "5.0"); refused != nil {
			t.Fatal("an Allow budget refused")
		}
	}
	shared := sharedUsage("watch")
	if got := p.tracker.spentIn(spendKey{budgetspend.SpendID("watch"), shared, periodStart(periodDay, wednesdayNoon)}); got != 15 {
		t.Fatalf("spent %v, want 15", got)
	}
}

func TestEveryRefusingBudgetIsListedOnceInHandleOrder(t *testing.T) {
	p, _, _ := testPolicy(t,
		budgetBody("z-monthly", otherUUID, "1", "month", "block", allProviders, nil),
		budgetBody("a-weekly", testBudgetUUID, "1", "week", "block", allProviders, nil),
	)
	send(t, p, call{provider: "openai"}, "2")
	refused := send(t, p, call{provider: "openai"}, "")
	if refused == nil {
		t.Fatal("admitted")
	}
	var body refusalBody
	_ = json.Unmarshal(refused.Body, &body)
	if len(body.Budgets) != 2 || body.Budgets[0].Budget != "a-weekly" || body.Budgets[1].Budget != "z-monthly" {
		t.Fatalf("budgets %+v", body.Budgets)
	}
	if body.Budgets[0].ResetsAt != "2026-11-16T00:00:00Z" || body.Budgets[1].ResetsAt != "2026-12-01T00:00:00Z" {
		t.Fatalf("resets %+v", body.Budgets)
	}
	// Retry after the last one resets: 1 Dec 00:00 is 19.5 days away.
	if got := refused.Headers["Retry-After"]; got != "1684800" {
		t.Fatalf("Retry-After %q", got)
	}
}

func TestConsumersAndExemptions(t *testing.T) {
	research := attribute("shared", `'research' in request.Auth.Claims["groups"]`)
	p, _, _ := testPolicy(t, budgetBody("research", testBudgetUUID, "1", "day", "block", allProviders, map[string]any{
		"consumers":  []any{research},
		"exemptions": []any{map[string]any{"type": "attribute", "expression": `request.Auth.Claims["sub"] == "admin"`}},
	}))
	member := call{provider: "openai", subject: "alice", claims: map[string]any{"groups": []any{"research", "ml"}}}
	outsider := call{provider: "openai", subject: "bob", claims: map[string]any{"groups": []any{"sales"}}}
	admin := call{provider: "openai", subject: "admin", claims: map[string]any{"groups": []any{"research"}}}
	anonymous := call{provider: "openai"}

	send(t, p, member, "1")
	if send(t, p, member, "") == nil {
		t.Fatal("a member was admitted after the budget was used up")
	}
	if send(t, p, outsider, "") != nil {
		t.Fatal("a non-member was refused")
	}
	if send(t, p, admin, "") != nil {
		t.Fatal("an exempt caller was refused")
	}
	if send(t, p, anonymous, "") != nil {
		t.Fatal("a request without the claim failed or was refused")
	}
}

func TestAnLLMProviderAndAnAPIKeyCanBeExempted(t *testing.T) {
	for _, exemption := range []map[string]any{
		{"type": "llmProvider", "id": "azure"},
	} {
		p, _, _ := testPolicy(t, budgetBody("skip-azure", testBudgetUUID, "1", "day", "block", allProviders, map[string]any{
			"exemptions": []any{exemption},
		}))
		if len(p.catalog.current()) != 1 {
			t.Fatalf("a budget with exemption %v was not applied", exemption)
		}
		openai := call{provider: "openai", subject: "alice"}
		azure := call{provider: "azure", subject: "alice"}
		send(t, p, openai, "1")
		if send(t, p, openai, "") == nil {
			t.Fatal("an openai request was admitted after the budget was used up")
		}
		if send(t, p, azure, "") != nil {
			t.Fatal("an azure request was refused though azure is exempted")
		}
	}
}

func TestSeparateUsages(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("per-user", testBudgetUUID, "1", "day", "block", allProviders,
		consumers(attribute("separate", `request.Auth.Claims["sub"]`))))
	alice := call{provider: "openai", subject: "alice"}
	bob := call{provider: "openai", subject: "bob"}

	send(t, p, alice, "1")
	if send(t, p, alice, "") == nil {
		t.Fatal("alice was admitted after using up her usage")
	}
	if send(t, p, bob, "") != nil {
		t.Fatal("bob was refused for alice's spend")
	}
	if send(t, p, call{provider: "openai"}, "") != nil {
		t.Fatal("a request without a subject was refused instead of not matching")
	}
}

func TestSeparateListClaimChargesEveryValue(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("per-team", testBudgetUUID, "1", "day", "block", allProviders,
		consumers(attribute("separate", `request.Auth.Claims["groups"]`))))

	send(t, p, call{provider: "openai", subject: "alice", claims: map[string]any{"groups": []any{"research", "ml"}}}, "1")

	for _, team := range []string{"research", "ml"} {
		if send(t, p, call{provider: "openai", subject: "carol", claims: map[string]any{"groups": []any{team}}}, "") == nil {
			t.Fatalf("team %s was not charged", team)
		}
	}
	if send(t, p, call{provider: "openai", subject: "dave", claims: map[string]any{"groups": []any{"sales"}}}, "") != nil {
		t.Fatal("an uncharged team was refused")
	}
}

func TestSeparateProviders(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("per-provider", testBudgetUUID, "1", "day", "block", eachProvider, nil))
	send(t, p, call{provider: "openai"}, "1")
	if send(t, p, call{provider: "openai"}, "") == nil {
		t.Fatal("openai's usage was not used up")
	}
	if send(t, p, call{provider: "anthropic"}, "") != nil {
		t.Fatal("anthropic was refused for openai's spend")
	}
}

func TestUsageUUIDs(t *testing.T) {
	b := &budget{name: "team", spendID: budgetspend.SpendID("team")}
	if got, want := b.usageUUID(nil), uuid.NewSHA1(b.spendID, []byte("")).String(); got != want {
		t.Fatalf("shared %s, want %s", got, want)
	}
	got := b.usageUUID([]allocated{{valueTypeLLMProvider, "openai"}, {valueTypeAttribute, "alice@wso2.com"}})
	want := uuid.NewSHA1(b.spendID, []byte("attribute=alice%40wso2.com|llmProvider=openai")).String()
	if got != want {
		t.Fatalf("separate %s, want %s", got, want)
	}
}

func TestProxyLoopbackCallsAreCountedAndOtherRoutesSkipped(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "1", "day", "block", allProviders, nil))
	if send(t, p, call{}, "5") != nil {
		t.Fatal("a route without a provider was matched")
	}
	// An LLM proxy's call reaches the provider route over the loopback; that is where it counts.
	send(t, p, call{provider: "openai", headers: map[string][]string{"x-wso2-internal-loopback": {"1"}}}, "1")
	if send(t, p, call{provider: "openai"}, "") == nil {
		t.Fatal("the proxy's call was not charged")
	}
}

func TestUnpricedRequestsChargeNothingButAreCounted(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "1", "day", "block", allProviders, nil))
	req := call{provider: "openai"}.context()
	p.OnRequestHeaders(context.Background(), req, nil)
	req.Metadata[metadataLLMCost] = "0.0000000000"
	req.Metadata[metadataLLMCostStatus] = "not_calculated"
	p.OnResponseBody(context.Background(), &policy.ResponseContext{SharedContext: req.SharedContext}, nil)

	key := spendKey{budgetspend.SpendID("all"), sharedUsage("all"), periodStart(periodDay, wednesdayNoon)}
	if p.tracker.spentIn(key) != 0 || p.tracker.unpricedIn(key) != 1 {
		t.Fatalf("spent %v unpriced %d", p.tracker.spentIn(key), p.tracker.unpricedIn(key))
	}
}

func TestARequestIsChargedOnce(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "10", "day", "block", allProviders, nil))
	req := call{provider: "openai"}.context()
	p.OnRequestHeaders(context.Background(), req, nil)
	req.Metadata[metadataLLMCost] = "1"
	req.Metadata[metadataLLMCostStatus] = costStatusCalculated
	p.OnResponseBodyChunk(context.Background(), &policy.ResponseStreamContext{SharedContext: req.SharedContext}, &policy.StreamBody{Chunk: []byte("x")}, nil)
	p.OnResponseBodyChunk(context.Background(), &policy.ResponseStreamContext{SharedContext: req.SharedContext}, &policy.StreamBody{EndOfStream: true}, nil)
	p.OnResponseBody(context.Background(), &policy.ResponseContext{SharedContext: req.SharedContext}, nil)

	key := spendKey{budgetspend.SpendID("all"), sharedUsage("all"), periodStart(periodDay, wednesdayNoon)}
	if got := p.tracker.spentIn(key); got != 1 {
		t.Fatalf("spent %v, want 1", got)
	}
}

func TestChargedToThePeriodItWasAdmittedIn(t *testing.T) {
	p, _, now := testPolicy(t, budgetBody("all", testBudgetUUID, "10", "day", "block", allProviders, nil))
	req := call{provider: "openai"}.context()
	*now = time.Date(2026, 11, 11, 23, 59, 59, 0, time.UTC)
	p.OnRequestHeaders(context.Background(), req, nil)
	*now = time.Date(2026, 11, 12, 0, 0, 1, 0, time.UTC)
	req.Metadata[metadataLLMCost] = "3"
	req.Metadata[metadataLLMCostStatus] = costStatusCalculated
	p.OnResponseBody(context.Background(), &policy.ResponseContext{SharedContext: req.SharedContext}, nil)

	shared := sharedUsage("all")
	if got := p.tracker.spentIn(spendKey{budgetspend.SpendID("all"), shared, time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)}); got != 3 {
		t.Fatalf("admitted period spent %v, want 3", got)
	}
}

func TestANewPeriodLiftsTheBlock(t *testing.T) {
	p, _, now := testPolicy(t, budgetBody("all", testBudgetUUID, "1", "day", "block", allProviders, nil))
	send(t, p, call{provider: "openai"}, "1")
	if send(t, p, call{provider: "openai"}, "") == nil {
		t.Fatal("admitted after the budget was used up")
	}
	*now = now.AddDate(0, 0, 1)
	if send(t, p, call{provider: "openai"}, "") != nil {
		t.Fatal("still refused in the next period")
	}
}

func TestEditsApplyAtOnceAndKeepSpend(t *testing.T) {
	p, source, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "1", "day", "block", allProviders, nil))
	send(t, p, call{provider: "openai"}, "1")
	if send(t, p, call{provider: "openai"}, "") == nil {
		t.Fatal("admitted after the budget was used up")
	}

	source.set(budgetBody("all", testBudgetUUID, "2", "day", "block", allProviders, nil))
	if send(t, p, call{provider: "openai"}, "0.5") != nil {
		t.Fatal("raising the amount did not lift the block")
	}
	source.set(budgetBody("all", testBudgetUUID, "1", "day", "block", allProviders, nil))
	if send(t, p, call{provider: "openai"}, "") == nil {
		t.Fatal("lowering the amount below spend did not block at once")
	}
	source.set()
	if send(t, p, call{provider: "openai"}, "") != nil {
		t.Fatal("a withdrawn budget still refused")
	}
}

func TestAnInvalidBudgetIsSkipped(t *testing.T) {
	p, _, _ := testPolicy(t,
		budgetBody("broken", otherUUID, "1", "day", "block", allProviders, consumers(attribute("shared", `request.Auth.Claims[`))),
		budgetBody("wrong-type", uuid.NewString(), "1", "day", "block", allProviders, consumers(attribute("shared", `"text"`))),
		budgetBody("works", testBudgetUUID, "1", "day", "block", allProviders, nil),
	)
	if got := len(p.catalog.current()); got != 1 {
		t.Fatalf("%d budgets compiled, want 1", got)
	}
	send(t, p, call{provider: "openai"}, "1")
	if send(t, p, call{provider: "openai"}, "") == nil {
		t.Fatal("the valid budget did not apply")
	}
}

func TestPeriods(t *testing.T) {
	cases := []struct {
		period      string
		start, ends string
	}{
		{periodDay, "2026-11-11T00:00:00Z", "2026-11-12T00:00:00Z"},
		{periodWeek, "2026-11-09T00:00:00Z", "2026-11-16T00:00:00Z"},
		{periodMonth, "2026-11-01T00:00:00Z", "2026-12-01T00:00:00Z"},
	}
	for _, tc := range cases {
		start := periodStart(tc.period, wednesdayNoon)
		if got := start.Format(time.RFC3339); got != tc.start {
			t.Errorf("%s starts %s, want %s", tc.period, got, tc.start)
		}
		if got := periodEnd(tc.period, start).Format(time.RFC3339); got != tc.ends {
			t.Errorf("%s ends %s, want %s", tc.period, got, tc.ends)
		}
	}
	sunday := time.Date(2026, 11, 15, 23, 0, 0, 0, time.UTC)
	if got := periodStart(periodWeek, sunday).Format(time.RFC3339); got != "2026-11-09T00:00:00Z" {
		t.Errorf("a Sunday belongs to the week that started %s", got)
	}
}

// budgetProp is the budget property inside a policy's analytics metadata (nil when absent).
func budgetProp(analytics map[string]any) map[string]any {
	prop, _ := analytics[analyticsBudget].(map[string]any)
	return prop
}

// TestAnalyticsPropertyAcrossPhases follows one request through both phases the way the
// engine does, where a phase's top-level key replaces the earlier phase's, and checks the
// final budget property has every field, with lists as []any (what the engine's metadata accepts).
func TestAnalyticsPropertyAcrossPhases(t *testing.T) {
	p, _, _ := testPolicy(t,
		budgetBody("b-openai", testBudgetUUID, "1", "day", "block", oneProvider("openai"), nil),
		budgetBody("a-all", otherUUID, "100", "day", "allow", allProviders, nil),
	)
	req := call{provider: "openai"}.context()
	mods := p.OnRequestHeaders(context.Background(), req, nil).(policy.UpstreamRequestHeaderModifications)
	engine := map[string]any{}
	maps.Copy(engine, mods.AnalyticsMetadata)
	req.Metadata[metadataLLMCost] = "0.12345678"
	req.Metadata[metadataLLMCostStatus] = costStatusCalculated
	resp := p.OnResponseBody(context.Background(), &policy.ResponseContext{SharedContext: req.SharedContext}, nil).(policy.DownstreamResponseModifications)
	maps.Copy(engine, resp.AnalyticsMetadata)

	want := map[string]any{
		"names":      []any{"a-all", "b-openai"},
		"limits":     []any{"a-all ($100/day)", "b-openai ($1/day)"},
		"costStatus": costStatusPriced,
		"costUsd":    0.123457,
	}
	got := budgetProp(engine)
	if len(got) != len(want) {
		t.Fatalf("budget property %v, want %v", got, want)
	}
	for k, v := range want {
		if list, isList := v.([]any); isList {
			if !equalAny(got[k], list) {
				t.Errorf("%s = %v, want %v", k, got[k], v)
			}
		} else if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

func TestAnalyticsNameMatchedBudgetsAndCostStatus(t *testing.T) {
	p, _, _ := testPolicy(t,
		budgetBody("b-openai", testBudgetUUID, "1", "day", "block", oneProvider("openai"), nil),
		budgetBody("a-all", otherUUID, "100", "day", "allow", allProviders, nil),
	)

	// Admitted: every matched budget, in name order.
	req := call{provider: "openai"}.context()
	mods, ok := p.OnRequestHeaders(context.Background(), req, nil).(policy.UpstreamRequestHeaderModifications)
	if !ok {
		t.Fatal("admitted request was not forwarded")
	}
	if got := budgetProp(mods.AnalyticsMetadata)["names"]; !equalAny(got, []any{"a-all", "b-openai"}) {
		t.Fatalf("names %v", got)
	}
	if got := budgetProp(mods.AnalyticsMetadata)["limits"]; !equalAny(got, []any{"a-all ($100/day)", "b-openai ($1/day)"}) {
		t.Fatalf("limits %v", got)
	}
	if _, ok := budgetProp(mods.AnalyticsMetadata)["blocked"]; ok {
		t.Fatal("an admitted request names blocking budgets")
	}
	req.Metadata[metadataLLMCost] = "1"
	req.Metadata[metadataLLMCostStatus] = costStatusCalculated
	chunk := p.OnResponseBodyChunk(context.Background(), &policy.ResponseStreamContext{SharedContext: req.SharedContext}, &policy.StreamBody{EndOfStream: true}, nil).(policy.ForwardResponseChunk)
	if got := budgetProp(chunk.AnalyticsMetadata)["costStatus"]; got != costStatusPriced {
		t.Fatalf("cost status %v", got)
	}
	if got := budgetProp(chunk.AnalyticsMetadata)["costUsd"]; got != 1.0 {
		t.Fatalf("cost %v, want 1 as a number", got)
	}

	// Refused: the refusal carries the names too.
	refused, ok := p.OnRequestHeaders(context.Background(), call{provider: "openai"}.context(), nil).(policy.ImmediateResponse)
	if !ok {
		t.Fatal("not refused")
	}
	if got := budgetProp(refused.AnalyticsMetadata)["names"]; !equalAny(got, []any{"a-all", "b-openai"}) {
		t.Fatalf("refusal names %v", got)
	}
	// Only the Block budget that was used up refused it; the Allow budget did not.
	if got := budgetProp(refused.AnalyticsMetadata)["blocked"]; !equalAny(got, []any{"b-openai"}) {
		t.Fatalf("blocked %v", got)
	}

	// Another provider: only the budget that covers it.
	mods, _ = p.OnRequestHeaders(context.Background(), call{provider: "anthropic"}.context(), nil).(policy.UpstreamRequestHeaderModifications)
	if got := budgetProp(mods.AnalyticsMetadata)["names"]; !equalAny(got, []any{"a-all"}) {
		t.Fatalf("anthropic names %v", got)
	}
	// Not covered: nothing is added.
	mods, _ = p.OnRequestHeaders(context.Background(), call{}.context(), nil).(policy.UpstreamRequestHeaderModifications)
	if mods.AnalyticsMetadata != nil {
		t.Fatalf("an uncovered request got analytics %v", mods.AnalyticsMetadata)
	}
	resp := p.OnResponseBody(context.Background(), &policy.ResponseContext{SharedContext: (call{}).context().SharedContext}, nil).(policy.DownstreamResponseModifications)
	if resp.AnalyticsMetadata != nil {
		t.Fatalf("an uncovered response got analytics %v", resp.AnalyticsMetadata)
	}
}

func TestUnpricedReasons(t *testing.T) {
	cases := []struct {
		name        string
		usageStatus string
		want        string
	}{
		{"usage but no price", usageStatusExtracted, costStatusMissingPrice},
		{"no usage in the response", "no_usage", costStatusUsageUnavailable},
		{"llm-cost did not run", "", costStatusUsageUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, _, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "10", "day", "block", allProviders, nil))
			req := call{provider: "openai"}.context()
			p.OnRequestHeaders(context.Background(), req, nil)
			req.Metadata[metadataLLMCost] = "0.0000000000"
			req.Metadata[metadataLLMCostStatus] = "not_calculated"
			if tc.usageStatus != "" {
				req.Metadata[metadataUsageStatus] = tc.usageStatus
			}
			resp := p.OnResponseBody(context.Background(), &policy.ResponseContext{SharedContext: req.SharedContext}, nil).(policy.DownstreamResponseModifications)
			if got := budgetProp(resp.AnalyticsMetadata)["costStatus"]; got != tc.want {
				t.Fatalf("cost status %v, want %s", got, tc.want)
			}
		})
	}
}

func equalAny(got any, want []any) bool {
	list, ok := got.([]any)
	if !ok || len(list) != len(want) {
		return false
	}
	for i := range list {
		if list[i] != want[i] {
			return false
		}
	}
	return true
}

// sharedUsage is the usage ID of a shared budget, from its name.
func sharedUsage(name string) string {
	return uuid.NewSHA1(budgetspend.SpendID(name), nil).String()
}

func TestSpendIsSharedByNameNotUUID(t *testing.T) {
	// The same budget created on two gateways: one name, two UUIDs.
	one, _, _ := testPolicy(t, budgetBody("team", testBudgetUUID, "1", "day", "block", allProviders, nil))
	other, _, _ := testPolicy(t, budgetBody("team", otherUUID, "1", "day", "block", allProviders, nil))
	renamed, _, _ := testPolicy(t, budgetBody("team-2", testBudgetUUID, "1", "day", "block", allProviders, nil))
	ids := func(p *BudgetSystemPolicy) []string {
		usages, _ := p.catalog.current()[0].matches("openai", caller{}, func() map[string]any { return activation(nil, "", "", nil, nil) })
		names := make([]string, len(usages))
		for i, a := range usages {
			names[i] = a.id
		}
		return names
	}

	if a, b := ids(one), ids(other); len(a) != 1 || len(b) != 1 || a[0] != b[0] {
		t.Fatalf("same name, different UUIDs: usages %v and %v differ", a, b)
	}
	if a, c := ids(one), ids(renamed); a[0] == c[0] {
		t.Fatal("different names share an usage")
	}
}

// agentRoute is the policy's parameters on an agent's hidden LLM proxy route.
func agentRoute(agent string) map[string]any {
	return map[string]any{paramAgent: agent, paramRole: roleProxy, paramAdmittedToken: "secret-1"}
}

func TestProjectAgentAndAPIKeyConsumers(t *testing.T) {
	p, _, _ := testPolicy(t,
		budgetBody("platform", testBudgetUUID, "1", "day", "block", allProviders,
			consumers(map[string]any{"type": "project", "allocation": "shared", "id": "api-platform"})),
		budgetBody("support", otherUUID, "1", "day", "block", allProviders,
			consumers(map[string]any{"type": "agent", "allocation": "shared", "project": "api-platform", "id": "support-agent"})),
		budgetBody("prod-key", "0193f1c2-0000-7000-8000-0000000000d3", "1", "day", "block", allProviders,
			consumers(map[string]any{"type": "apiKey", "allocation": "shared", "id": "support-agent-prod"})),
	)
	p.apiKeyName = func(apiID, hash string) string {
		if apiID == "route-1" && hash == "hash-of-prod-key" {
			return "support-agent-prod"
		}
		return ""
	}
	matched := func(c call) []any {
		req := c.context()
		action := p.OnRequestHeaders(context.Background(), req, c.params)
		mods, _ := action.(policy.UpstreamRequestHeaderModifications)
		names, _ := budgetProp(mods.AnalyticsMetadata)["names"].([]any)
		return names
	}

	if got := matched(call{provider: "openai", project: "api-platform", params: agentRoute("support-agent"), apiKey: "hash-of-prod-key"}); !equalAny(got, []any{"platform", "prod-key", "support"}) {
		t.Errorf("the agent's own call matched %v", got)
	}
	if got := matched(call{provider: "openai", project: "other-project", params: agentRoute("support-agent")}); len(got) != 0 {
		t.Errorf("an agent of the same name in another project matched %v", got)
	}
	if got := matched(call{provider: "openai", project: "api-platform", params: agentRoute("hotel-booking")}); !equalAny(got, []any{"platform"}) {
		t.Errorf("another agent of the project matched %v", got)
	}
	if got := matched(call{provider: "openai", apiKey: "hash-of-another-key"}); len(got) != 0 {
		t.Errorf("a call with no project, agent or known key matched %v", got)
	}
}

func TestConsumersWithoutAnIDMatchAnyValueOfTheirType(t *testing.T) {
	p, _, _ := testPolicy(t,
		budgetBody("any-agent", testBudgetUUID, "1", "day", "block", allProviders,
			consumers(map[string]any{"type": "agent", "allocation": "shared"})),
		budgetBody("any-project", otherUUID, "1", "day", "block", allProviders,
			consumers(map[string]any{"type": "project", "allocation": "shared"})),
		budgetBody("any-key", "0193f1c2-0000-7000-8000-0000000000d3", "1", "day", "block", allProviders,
			consumers(map[string]any{"type": "apiKey", "allocation": "shared"})),
	)
	p.apiKeyName = func(apiID, hash string) string {
		if hash == "hash-of-prod-key" {
			return "support-agent-prod"
		}
		return ""
	}
	matched := func(c call) []any {
		action := p.OnRequestHeaders(context.Background(), c.context(), c.params)
		mods, _ := action.(policy.UpstreamRequestHeaderModifications)
		names, _ := budgetProp(mods.AnalyticsMetadata)["names"].([]any)
		return names
	}

	if got := matched(call{provider: "openai", project: "api-platform", params: agentRoute("support-agent")}); !equalAny(got, []any{"any-agent", "any-project"}) {
		t.Errorf("an agent's call matched %v", got)
	}
	direct := call{provider: "openai", params: map[string]any{paramRole: roleProvider, paramAdmittedToken: "secret-1"}, apiKey: "hash-of-prod-key"}
	if got := matched(direct); !equalAny(got, []any{"any-key"}) {
		t.Errorf("a direct provider-key call matched %v", got)
	}
	if got := matched(call{provider: "openai"}); len(got) != 0 {
		t.Errorf("a call with no project, agent or key matched %v", got)
	}

	// A shared consumer adds nothing to the usage: its ID is the shared budget's.
	for _, b := range p.catalog.current() {
		usages, ok := b.matches("openai", caller{project: "api-platform", agent: "support-agent", apiKey: "support-agent-prod"}, nil)
		if !ok || len(usages) != 1 || usages[0].id != b.usageUUID(nil) {
			t.Errorf("budget %s charged %v", b.name, usages)
		}
	}
}

func TestAnAgentConsumerTakesItsIDAndProjectOrNeither(t *testing.T) {
	for _, entry := range []map[string]any{
		{"type": "agent", "allocation": "shared", "project": "api-platform"},
		{"type": "agent", "allocation": "shared", "id": "support-agent"},
	} {
		p, _, _ := testPolicy(t, budgetBody("half-agent", testBudgetUUID, "1", "day", "block", allProviders, consumers(entry)))
		if len(p.catalog.current()) != 0 {
			t.Errorf("a budget with agent consumer %v was applied", entry)
		}
	}
}

func TestExemptionsStillNameTheirValue(t *testing.T) {
	for _, entry := range []map[string]any{
		{"type": "agent"},
		{"type": "project"},
	} {
		p, _, _ := testPolicy(t, budgetBody("bad-exemption", testBudgetUUID, "1", "day", "block", allProviders,
			map[string]any{"exemptions": []any{entry}}))
		if len(p.catalog.current()) != 0 {
			t.Errorf("a budget with exemption %v was applied", entry)
		}
	}
}

func TestSeparateByAgentAndAgentExemption(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("per-agent", testBudgetUUID, "1", "day", "block", allProviders, map[string]any{
		"consumers":  []any{map[string]any{"type": "agent", "allocation": "separate"}},
		"exemptions": []any{map[string]any{"type": "agent", "project": "api-platform", "id": "hotel-booking"}},
	}))
	support := call{provider: "openai", project: "api-platform", params: agentRoute("support-agent")}
	other := call{provider: "openai", project: "api-platform", params: agentRoute("research-agent")}
	send(t, p, support, "2")
	if send(t, p, support, "") == nil {
		t.Fatal("the agent's own usage was not used up")
	}
	if send(t, p, other, "") != nil {
		t.Fatal("another agent shares the usage")
	}
	if send(t, p, call{provider: "openai", project: "api-platform", params: agentRoute("hotel-booking")}, "5") != nil {
		t.Fatal("an exempt agent was counted")
	}
	if send(t, p, call{provider: "openai"}, "") != nil {
		t.Fatal("a call with no agent was matched by a separate agent consumer")
	}
}

func TestProxyRouteStampsAndProviderRouteCountsOnce(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "1", "day", "block", allProviders, nil))
	providerRoute := map[string]any{paramRole: roleProvider, paramAdmittedToken: "secret-1"}

	req := call{provider: "openai", project: "api-platform", params: agentRoute("support-agent")}.context()
	action := p.OnRequestHeaders(context.Background(), req, agentRoute("support-agent"))
	mods, _ := action.(policy.UpstreamRequestHeaderModifications)
	if mods.HeadersToSet[headerAdmitted] != "secret-1" {
		t.Fatalf("the proxy route did not stamp the request: %+v", mods.HeadersToSet)
	}

	// The provider route skips the stamped request and removes the stamp.
	forwarded := call{provider: "openai", params: providerRoute, headers: map[string][]string{headerAdmitted: {"secret-1"}}}
	if send(t, p, forwarded, "5") != nil {
		t.Fatal("the stamped request was refused")
	}
	fwd := forwarded.context()
	skipped, _ := p.OnRequestHeaders(context.Background(), fwd, providerRoute).(policy.UpstreamRequestHeaderModifications)
	if len(skipped.HeadersToRemove) != 1 || skipped.AnalyticsMetadata != nil {
		t.Fatalf("the provider route did not skip the stamped request: %+v", skipped)
	}

	// A forged stamp is counted, and the stamp never reaches the provider.
	forged := call{provider: "openai", params: providerRoute, headers: map[string][]string{headerAdmitted: {"guess"}}}
	send(t, p, forged, "1")
	if send(t, p, forged, "") == nil {
		t.Fatal("a forged stamp skipped the budget")
	}
	empty, _, _ := testPolicy(t)
	noBudgets, _ := empty.OnRequestHeaders(context.Background(), forged.context(), providerRoute).(policy.UpstreamRequestHeaderModifications)
	if len(noBudgets.HeadersToRemove) != 1 {
		t.Fatal("the stamp is not removed when no budget applies")
	}
}

func TestAnUnknownConsumerTypeSkipsTheBudget(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("bad", testBudgetUUID, "1", "day", "block", allProviders,
		consumers(map[string]any{"type": "team", "allocation": "shared", "id": "x"})))
	if len(p.catalog.current()) != 0 {
		t.Fatal("a budget with an unknown consumer type was applied")
	}
}

func TestAProviderRouteNamesNoProject(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("platform", testBudgetUUID, "1", "day", "block", allProviders,
		consumers(map[string]any{"type": "project", "allocation": "shared", "id": "api-platform"})))
	direct := call{provider: "openai", project: "api-platform", params: map[string]any{paramRole: roleProvider, paramAdmittedToken: "secret-1"}}
	send(t, p, direct, "5")
	if send(t, p, direct, "") != nil {
		t.Fatal("a provider route's own project ID was charged as the caller's project")
	}
}

func TestChargedCountersAreDescribedForTheControlPlane(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("per-agent", testBudgetUUID, "10", "day", "block", allProviders,
		consumers(map[string]any{"type": "project", "allocation": "shared", "id": "api-platform"},
			map[string]any{"type": "agent", "allocation": "separate"})))
	mem := counters.NewMemory()
	p.tracker = newTracker(mem)

	support := call{provider: "openai", project: "api-platform", params: agentRoute("support-agent")}
	if send(t, p, support, "2") != nil {
		t.Fatal("refused")
	}
	if send(t, p, call{provider: "openai", project: "api-platform", params: agentRoute("support-agent")}, "") != nil {
		t.Fatal("refused")
	}
	usages, _ := p.catalog.current()[0].matches("openai", caller{project: "api-platform", agent: "support-agent"}, nil)
	if len(usages) != 1 {
		t.Fatalf("usages %v", usages)
	}
	key := spendKey{spendID: budgetspend.SpendID("per-agent"), usage: usages[0].id, periodStart: periodStart(periodDay, wednesdayNoon)}
	want := map[string]string{"budget": "per-agent", "agent": "api-platform/support-agent"}
	for _, counter := range []counters.Key{spendCounter(key), unpricedCounter(key)} {
		if got := mem.Labels(counter); len(got) != 2 || got["budget"] != want["budget"] || got["agent"] != want["agent"] {
			t.Fatalf("%s labels %v, want %v", counter.Namespace, got, want)
		}
	}
}

func TestUsageLabelsNumberRepeatedTypes(t *testing.T) {
	a := usage{values: []allocated{{valueTypeAttribute, "R&D"}, {valueTypeAttribute, "alice@wso2.com"}, {valueTypeLLMProvider, "openai"}}}
	got := a.labels("team")
	if got["budget"] != "team" || got["attribute"] != "R&D" || got["attribute.2"] != "alice@wso2.com" || got["llmProvider"] != "openai" {
		t.Fatalf("labels %v", got)
	}
}

// An expression that does too much work errors, so it matches nothing; a claim check runs.
func TestExpressionCostIsLimited(t *testing.T) {
	c, err := newCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	activation := map[string]any{"request": map[string]any{"Headers": map[string][]string{"x-team": {"red"}}}}
	cheap, err := c.program(`request.Headers["x-team"][0] == "red"`, false)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := evalBool(cheap, activation); err != nil || !ok {
		t.Fatalf("cheap expression: ok=%v err=%v", ok, err)
	}
	list := "[" + strings.Repeat("1,", 99) + "1]"
	costly, err := c.program(list+".all(a, "+list+".all(b, "+list+".all(c, a == b)))", false)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := evalBool(costly, activation); err == nil || ok {
		t.Fatalf("costly expression ran: ok=%v err=%v", ok, err)
	}
}

// A budget deleted, or made again under its name (a new UUID), starts from nothing; one
// that is only changed keeps its spend.
func TestDeletedBudgetSpendIsForgotten(t *testing.T) {
	team := func(id, amount string) map[string]any {
		return budgetBody("team", id, amount, "day", "allow", allProviders, nil)
	}
	p, source, _ := testPolicy(t, team(testBudgetUUID, "10"))
	spent := func() float64 {
		return p.tracker.spentIn(spendKey{budgetspend.SpendID("team"), sharedUsage("team"), periodStart(periodDay, wednesdayNoon)})
	}
	send(t, p, call{provider: "openai"}, "4.0")
	if spent() != 4 {
		t.Fatalf("spent %v, want 4", spent())
	}

	source.set(team(testBudgetUUID, "20")) // updated: same UUID
	send(t, p, call{provider: "openai"}, "1.0")
	if spent() != 5 {
		t.Fatalf("after an update spent %v, want 5", spent())
	}

	source.set(team(otherUUID, "20")) // deleted and made again
	send(t, p, call{provider: "openai"}, "1.0")
	if spent() != 1 {
		t.Fatalf("after it was made again spent %v, want 1", spent())
	}

	source.set() // deleted
	send(t, p, call{provider: "openai"}, "")
	source.set(team(otherUUID, "20"))
	send(t, p, call{provider: "openai"}, "2.0")
	if spent() != 2 {
		t.Fatalf("after delete and create spent %v, want 2", spent())
	}
}

// A request admitted before its budget was deleted is not charged when it ends: the
// gateway-controller has cleared the name's spend, and a late charge would bring it back
// for a budget made again under the name.
func TestARequestEndingAfterItsBudgetWasDeletedIsNotCharged(t *testing.T) {
	team := func(id string) map[string]any {
		return budgetBody("team", id, "10", "day", "allow", allProviders, nil)
	}
	p, source, _ := testPolicy(t, team(testBudgetUUID))
	key := spendKey{budgetspend.SpendID("team"), sharedUsage("team"), periodStart(periodDay, wednesdayNoon)}

	req := call{provider: "openai"}.context()
	p.OnRequestHeaders(context.Background(), req, nil) // admitted under the first budget
	source.set(team(otherUUID))                        // deleted and made again meanwhile
	req.Metadata[metadataLLMCost] = "3"
	req.Metadata[metadataLLMCostStatus] = costStatusCalculated
	p.OnResponseBody(context.Background(), &policy.ResponseContext{SharedContext: req.SharedContext}, nil)

	if got := p.tracker.spentIn(key); got != 0 {
		t.Fatalf("spent %v after the request's budget was deleted, want 0", got)
	}
	send(t, p, call{provider: "openai"}, "1.0")
	if got := p.tracker.spentIn(key); got != 1 {
		t.Fatalf("the budget made again spent %v, want 1", got)
	}
}

// A proxy route that does not know its provider (no provider_name) does not evaluate the
// request, so it does not stamp it: the provider route it forwards to counts it instead.
func TestProxyRouteWithoutAProviderLeavesTheRequestToTheProviderRoute(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "1", "day", "block", allProviders, nil))
	req := call{provider: "", project: "api-platform", params: agentRoute("support-agent")}.context()
	action := p.OnRequestHeaders(context.Background(), req, agentRoute("support-agent"))
	mods, _ := action.(policy.UpstreamRequestHeaderModifications)
	if _, stamped := mods.HeadersToSet[headerAdmitted]; stamped {
		t.Fatalf("a proxy route that did not evaluate the request stamped it: %+v", mods.HeadersToSet)
	}
}

// matchedBy compiles the bodies and reports which budgets cover a request.
func matchedBy(t *testing.T, provider string, who caller, claims map[string]any, bodies ...map[string]any) []string {
	t.Helper()
	source := &fakeSource{}
	source.set(bodies...)
	c, err := newCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	activate := func() map[string]any {
		return activation(nil, "/chat/completions", http.MethodPost, nil,
			&policy.AuthContext{Authenticated: true, TypedProperties: claims})
	}
	var names []string
	for _, b := range c.current() {
		if _, ok := b.matches(provider, who, activate); ok {
			names = append(names, b.name)
		}
	}
	return names
}

func project(id string) map[string]any {
	return map[string]any{"type": "project", "allocation": "shared", "id": id}
}

func agentOf(project, id string) map[string]any {
	return map[string]any{"type": "agent", "allocation": "shared", "project": project, "id": id}
}

func apiKeyOf(id string) map[string]any {
	return map[string]any{"type": "apiKey", "allocation": "shared", "id": id}
}

func TestSeveralFiltersOfOneTypeAreAlternatives(t *testing.T) {
	severalProviders := map[string]any{"type": "llmProvider", "allocation": "shared", "ids": []any{"openai", "anthropic"}}
	cases := []struct {
		name     string
		provider string
		who      caller
		body     map[string]any
		want     bool
	}{
		{"first project", "openai", caller{project: "a"}, budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, consumers(project("a"), project("b"))), true},
		{"second project", "openai", caller{project: "b"}, budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, consumers(project("a"), project("b"))), true},
		{"a third project", "openai", caller{project: "c"}, budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, consumers(project("a"), project("b"))), false},
		{"no project", "openai", caller{}, budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, consumers(project("a"), project("b"))), false},
		{"first provider", "openai", caller{}, budgetBody("b", testBudgetUUID, "1", "day", "block", severalProviders, nil), true},
		{"second provider", "anthropic", caller{}, budgetBody("b", testBudgetUUID, "1", "day", "block", severalProviders, nil), true},
		{"a third provider", "azure", caller{}, budgetBody("b", testBudgetUUID, "1", "day", "block", severalProviders, nil), false},
		{"first agent", "openai", caller{project: "p1", agent: "x"}, budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, consumers(agentOf("p1", "x"), agentOf("p2", "y"))), true},
		{"second agent", "openai", caller{project: "p2", agent: "y"}, budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, consumers(agentOf("p1", "x"), agentOf("p2", "y"))), true},
		{"the same agent name in another project", "openai", caller{project: "p2", agent: "x"}, budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, consumers(agentOf("p1", "x"), agentOf("p2", "y"))), false},
		{"first key", "openai", caller{apiKey: "k1"}, budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, consumers(apiKeyOf("k1"), apiKeyOf("k2"))), true},
		{"another key", "openai", caller{apiKey: "k3"}, budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, consumers(apiKeyOf("k1"), apiKeyOf("k2"))), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := matchedBy(t, tc.provider, tc.who, nil, tc.body)
			if (len(got) == 1) != tc.want {
				t.Errorf("matched %v, want match=%v", got, tc.want)
			}
		})
	}
}

func TestDifferentTypesAreAllRequired(t *testing.T) {
	body := budgetBody("b", testBudgetUUID, "1", "day", "block", oneProvider("openai"),
		consumers(project("a"), project("b"), apiKeyOf("k1")))
	cases := []struct {
		name     string
		provider string
		who      caller
		want     bool
	}{
		{"project a with the key", "openai", caller{project: "a", apiKey: "k1"}, true},
		{"project b with the key", "openai", caller{project: "b", apiKey: "k1"}, true},
		{"project a without the key", "openai", caller{project: "a"}, false},
		{"the key with another project", "openai", caller{project: "c", apiKey: "k1"}, false},
		{"another provider", "azure", caller{project: "a", apiKey: "k1"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchedBy(t, tc.provider, tc.who, nil, body); (len(got) == 1) != tc.want {
				t.Errorf("matched %v, want match=%v", got, tc.want)
			}
		})
	}
}

func TestAttributeFiltersAreStillAllRequired(t *testing.T) {
	body := budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, consumers(
		attribute("shared", `request.Auth.Claims["team"] == "research"`),
		attribute("shared", `request.Auth.Claims["tier"] == "gold"`)))
	cases := []struct {
		name   string
		claims map[string]any
		want   bool
	}{
		{"both true", map[string]any{"team": "research", "tier": "gold"}, true},
		{"only the first", map[string]any{"team": "research", "tier": "silver"}, false},
		{"only the second", map[string]any{"team": "ops", "tier": "gold"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchedBy(t, "openai", caller{}, tc.claims, body); (len(got) == 1) != tc.want {
				t.Errorf("matched %v, want match=%v", got, tc.want)
			}
		})
	}
}

func TestAnExemptionBeatsAnAlternativeFilter(t *testing.T) {
	body := budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, map[string]any{
		"consumers":  []any{project("a"), project("b")},
		"exemptions": []any{project("b")},
	})
	if got := matchedBy(t, "openai", caller{project: "a"}, nil, body); len(got) != 1 {
		t.Errorf("project a matched %v", got)
	}
	if got := matchedBy(t, "openai", caller{project: "b"}, nil, body); len(got) != 0 {
		t.Errorf("the exempt project b matched %v", got)
	}
}

func TestAlternativesWithASplitChargeOneUsagePerValue(t *testing.T) {
	source := &fakeSource{}
	source.set(budgetBody("b", testBudgetUUID, "1", "day", "block", allProviders, map[string]any{
		"consumers": []any{project("p1"), project("p2"), map[string]any{"type": "agent", "allocation": "separate"}},
	}))
	c, err := newCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	b := c.current()[0]
	first, ok := b.matches("openai", caller{project: "p1", agent: "x"}, nil)
	if !ok || len(first) != 1 {
		t.Fatalf("p1/x: %v %v", first, ok)
	}
	second, ok := b.matches("openai", caller{project: "p2", agent: "y"}, nil)
	if !ok || len(second) != 1 || second[0].id == first[0].id {
		t.Errorf("p2/y shares an usage with p1/x: %v %v", second, first)
	}
	if _, ok := b.matches("openai", caller{project: "p3", agent: "z"}, nil); ok {
		t.Error("p3/z was covered")
	}
}

// The agent comes from the route's agent-id annotation, which reaches the policy as the
// shared context's AgentID the way the project does.
func TestCallerAgentFromSharedContext(t *testing.T) {
	p, _, _ := testPolicy(t)
	req := call{provider: "openai", project: "api-platform"}.context()
	req.SharedContext.AgentID = "support-agent"
	params := map[string]any{paramRole: roleProxy}
	if who := p.callerOf(req, readParams(params)); who.project != "api-platform" || who.agent != "support-agent" {
		t.Errorf("caller = %+v", who)
	}
}
