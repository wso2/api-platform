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
	"context"
	"github.com/wso2/api-platform/common/budgetspend"
	"strings"
	"testing"

	"github.com/wso2/api-platform/sdk/core/counters"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// fakeUsage stands for sdk/ai/llmusage's Usage: the policy reads only its Model field.
type fakeUsage struct {
	Model string
}

// costRoute is an agent's route with cost stats on.
func costRoute(agent string) map[string]any {
	params := agentRoute(agent)
	params[paramCostStats] = true
	return params
}

// sendWithUsage admits c and ends its response with the cost, cost status and the model
// the usage extraction found.
func sendWithUsage(t *testing.T, p *BudgetSystemPolicy, c call, cost, status, usageStatus, model string) {
	t.Helper()
	sendWithStatus(t, p, c, 0, cost, status, usageStatus, model)
}

// sendWithStatus is sendWithUsage for a response with an HTTP status (0: not set).
func sendWithStatus(t *testing.T, p *BudgetSystemPolicy, c call, httpStatus int, cost, status, usageStatus, model string) {
	t.Helper()
	req := c.context()
	if _, refused := p.OnRequestHeaders(context.Background(), req, c.params).(policy.ImmediateResponse); refused {
		t.Fatal("refused")
	}
	req.Metadata[metadataLLMCost] = cost
	req.Metadata[metadataLLMCostStatus] = status
	if usageStatus != "" {
		req.Metadata[metadataUsageStatus] = usageStatus
	}
	if model != "" {
		req.Metadata[metadataUsage] = fakeUsage{Model: model}
	}
	p.OnResponseBody(context.Background(),
		&policy.ResponseContext{SharedContext: req.SharedContext, ResponseStatus: httpStatus}, nil)
}

// costWho is the counter ID of the cost of requests with these values.
func costWho(values map[string]string) string {
	var list []budgetspend.Value
	for t, v := range values {
		list = append(list, budgetspend.Value{Type: t, Value: v})
	}
	return budgetspend.Who(list)
}

func costKey(namespace string, values map[string]string) counters.Key {
	return counters.Key{Namespace: namespace, ID: costWho(values), Window: monthStart(wednesdayNoon)}
}

func TestCostStatsCountEveryRequestWithoutABudget(t *testing.T) {
	p, _, _ := testPolicy(t)
	mem := counters.NewMemory()
	p.tracker = newTracker(mem)

	support := call{provider: "openai", project: "api-platform", subject: "alice@choreolabs.com", params: costRoute("support-agent")}
	sendWithUsage(t, p, support, "1.5", costStatusCalculated, usageStatusExtracted, "gpt-4o")
	sendWithUsage(t, p, support, "0.5", costStatusCalculated, usageStatusExtracted, "gpt-4o")

	labels := map[string]string{
		costLabelProject: "api-platform", costLabelAgent: "support-agent", costLabelUser: "alice@choreolabs.com",
		costLabelLLMProvider: "openai", costLabelModel: "gpt-4o",
	}
	key := costKey(namespaceCost, labels)
	if total, _ := mem.Total(key); total != 2 {
		t.Fatalf("cost %v, want 2", total)
	}
	if want := "agent=support-agent|llmProvider=openai|model=gpt-4o|project=api-platform|user=alice@choreolabs.com"; key.ID != want {
		t.Fatalf("counter ID %s, want %s", key.ID, want)
	}
}

func TestCostStatsAreOffUnlessTheRouteAsks(t *testing.T) {
	p, _, _ := testPolicy(t)
	mem := counters.NewMemory()
	p.tracker = newTracker(mem)
	sendWithUsage(t, p, call{provider: "openai", project: "api-platform", params: agentRoute("support-agent")},
		"1", costStatusCalculated, usageStatusExtracted, "gpt-4o")
	labels := map[string]string{
		costLabelProject: "api-platform", costLabelAgent: "support-agent", costLabelLLMProvider: "openai", costLabelModel: "gpt-4o",
	}
	if total, _ := mem.Total(costKey(namespaceCost, labels)); total != 0 {
		t.Fatal("counted without costStats on the route")
	}
}

func TestUnpricedRequestsAreCountedByReason(t *testing.T) {
	p, _, _ := testPolicy(t)
	mem := counters.NewMemory()
	p.tracker = newTracker(mem)
	key := call{provider: "openai", apiKey: "hash-1", params: map[string]any{paramCostStats: true}}
	p.apiKeyName = func(_, _ string) string { return "ci-key" }

	sendWithUsage(t, p, key, "0", "not_calculated", usageStatusExtracted, "gpt-4o")
	sendWithUsage(t, p, key, "0", "not_calculated", "no_usage", "")

	missing := map[string]string{costLabelAPIKey: "ci-key", costLabelLLMProvider: "openai", costLabelModel: "gpt-4o"}
	if total, _ := mem.Total(costKey(namespaceCostMissingPrice, missing)); total != 1 {
		t.Fatalf("missing price %v, want 1", total)
	}
	noUsage := map[string]string{costLabelAPIKey: "ci-key", costLabelLLMProvider: "openai"}
	if total, _ := mem.Total(costKey(namespaceCostUsageUnavailable, noUsage)); total != 1 {
		t.Fatalf("usage unavailable %v, want 1", total)
	}
	if total, _ := mem.Total(costKey(namespaceCost, missing)); total != 0 {
		t.Fatal("an unpriced request adds no cost")
	}
}

// A response that names a model but has no usage is counted as usage unavailable, not as
// a priced request that cost nothing; a free response with usage stays priced.
func TestAResponseWithoutUsageIsCountedInTheCostStats(t *testing.T) {
	p, _, _ := testPolicy(t)
	mem := counters.NewMemory()
	p.tracker = newTracker(mem)
	key := call{provider: "openai", apiKey: "hash-1", params: map[string]any{paramCostStats: true}}
	p.apiKeyName = func(_, _ string) string { return "ci-key" }

	sendWithUsage(t, p, key, "0.0000000000", costStatusCalculated, usageStatusNoUsage, "gpt-4o")

	// The backend answered, so the model it answered for is kept, as for any unpriced request.
	who := map[string]string{costLabelAPIKey: "ci-key", costLabelLLMProvider: "openai", costLabelModel: "gpt-4o"}
	if total, _ := mem.Total(costKey(namespaceCostUsageUnavailable, who)); total != 1 {
		t.Fatalf("usage unavailable %v, want 1", total)
	}
	if total, _ := mem.Total(costKey(namespaceCost, who)); total != 0 {
		t.Fatal("a response without usage adds no cost")
	}

	sendWithUsage(t, p, key, "0.0000000000", costStatusCalculated, usageStatusExtracted, "gpt-4o")
	if total, _ := mem.Total(costKey(namespaceCostUsageUnavailable, who)); total != 1 {
		t.Fatalf("a free response with usage was counted as unavailable: %v", total)
	}
}

// A model name in a cost counter is cut to maxModelLabel characters, so a long name cannot make
// a counter name of any length.
func TestACostCounterModelNameIsCut(t *testing.T) {
	p, _, _ := testPolicy(t)
	mem := counters.NewMemory()
	p.tracker = newTracker(mem)
	key := call{provider: "openai", apiKey: "hash-1", params: map[string]any{paramCostStats: true}}
	p.apiKeyName = func(_, _ string) string { return "ci-key" }
	with := func(model string) map[string]string {
		return map[string]string{costLabelAPIKey: "ci-key", costLabelLLMProvider: "openai", costLabelModel: model}
	}

	long := strings.Repeat("m", maxModelLabel+72)
	sendWithUsage(t, p, key, "2", costStatusCalculated, usageStatusExtracted, long)

	if total, _ := mem.Total(costKey(namespaceCost, with(strings.Repeat("m", maxModelLabel)))); total != 2 {
		t.Fatalf("the cut label holds %v, want 2", total)
	}
	if total, _ := mem.Total(costKey(namespaceCost, with(long))); total != 0 {
		t.Fatal("a name over the limit was used whole")
	}
}

// A request the policy refuses never gets a response: the policy records nothing at request time,
// so an authentication failure or a refusal leaves nothing behind in the cost stats.
func TestARefusedRequestLeavesNothingInTheCostStats(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "1", "day", "block", allProviders, nil))
	mem := counters.NewMemory()
	p.tracker = newTracker(mem)
	key := call{provider: "openai", apiKey: "hash-1", params: map[string]any{paramCostStats: true}}
	p.apiKeyName = func(_, _ string) string { return "ci-key" }

	if refused := send(t, p, key, "1"); refused != nil {
		t.Fatal("the first request was refused")
	}
	if refused := send(t, p, key, ""); refused == nil {
		t.Fatal("the used-up budget did not refuse")
	}

	who := map[string]string{costLabelAPIKey: "ci-key", costLabelLLMProvider: "openai"}
	if total, _ := mem.Total(costKey(namespaceCostUsageUnavailable, who)); total != 0 {
		t.Fatalf("a refused request was counted: %v", total)
	}
}

// An error answer of the backend (an unknown model, a rejected provider key, a rate limit, a
// failure) without token usage stores nothing: no cost row, no unpriced count.
func TestAnErrorAnswerWithoutUsageStoresNothing(t *testing.T) {
	for _, httpStatus := range []int{400, 401, 404, 429, 500, 503} {
		p, _, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "1", "day", "block", allProviders, nil))
		mem := counters.NewMemory()
		p.tracker = newTracker(mem)
		key := call{provider: "openai", apiKey: "hash-1", params: map[string]any{paramCostStats: true}}
		p.apiKeyName = func(_, _ string) string { return "ci-key" }

		sendWithStatus(t, p, key, httpStatus, "0", "not_calculated", usageStatusNoUsage, "made-up-by-the-caller")

		budgetKey := spendKey{"all", sharedUsage, periodStart(periodDay, wednesdayNoon)}
		if p.tracker.unpricedIn(budgetKey) != 0 || p.tracker.spentIn(budgetKey) != 0 {
			t.Fatalf("status %d: the budget counted %d unpriced, %v spent", httpStatus, p.tracker.unpricedIn(budgetKey), p.tracker.spentIn(budgetKey))
		}
		base := map[string]string{costLabelAPIKey: "ci-key", costLabelLLMProvider: "openai"}
		named := map[string]string{costLabelAPIKey: "ci-key", costLabelLLMProvider: "openai", costLabelModel: "made-up-by-the-caller"}
		for _, namespace := range []string{namespaceCost, namespaceCostMissingPrice, namespaceCostUsageUnavailable} {
			for _, who := range []map[string]string{base, named} {
				if total, _ := mem.Total(costKey(namespace, who)); total != 0 {
					t.Fatalf("status %d: the cost stats hold %v in %s", httpStatus, total, namespace)
				}
			}
		}
	}
}

// An error answer stores nothing, even if its body carries token usage: the backend service
// did not complete the request, and no common provider returns usage with an error status.
func TestAnErrorAnswerStoresNothingEvenWithUsage(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "10", "day", "block", allProviders, nil))
	key := call{provider: "openai"}

	sendWithStatus(t, p, key, 500, "2", costStatusCalculated, usageStatusExtracted, "gpt-4o")

	budgetKey := spendKey{"all", sharedUsage, periodStart(periodDay, wednesdayNoon)}
	if got := p.tracker.spentIn(budgetKey); got != 0 {
		t.Fatalf("spent %v, want 0", got)
	}
}

func TestABudgetAndTheCostStatsAreBothCharged(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("all", testBudgetUUID, "10", "day", "allow", allProviders, nil))
	mem := counters.NewMemory()
	p.tracker = newTracker(mem)
	sendWithUsage(t, p, call{provider: "openai", params: map[string]any{paramCostStats: true}},
		"3", costStatusCalculated, usageStatusExtracted, "gpt-4o")

	if total, _ := mem.Total(costKey(namespaceCost, map[string]string{costLabelLLMProvider: "openai", costLabelModel: "gpt-4o"})); total != 3 {
		t.Fatalf("cost %v, want 3", total)
	}
	usages, _ := p.catalog.current()[0].matches("openai", caller{}, nil)
	spent, _ := mem.Total(spendCounter(spendKey{budget: "all", usage: usages[0].id, periodStart: periodStart(periodDay, wednesdayNoon)}))
	if spent != 3 {
		t.Fatalf("budget spend %v, want 3", spent)
	}
}

func TestUsageModel(t *testing.T) {
	model := fakeUsage{Model: "gpt-4o"}
	var none *fakeUsage
	for _, tc := range []struct {
		usage any
		want  string
	}{
		{model, "gpt-4o"}, {&model, "gpt-4o"}, {none, ""}, {nil, ""}, {"gpt-4o", ""}, {struct{ Model int }{1}, ""},
	} {
		if got := usageModel(tc.usage); got != tc.want {
			t.Fatalf("usageModel(%#v) = %q, want %q", tc.usage, got, tc.want)
		}
	}
}
