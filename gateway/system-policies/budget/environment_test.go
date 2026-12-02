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
	"testing"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/sdk/core/counters"
)

// An environment filter covers the proxy-route requests of that environment and no others.
func TestEnvironmentFilterAppliesToItsEnvironment(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("prod-only", testBudgetUUID, "1", "day", "block", allProviders,
		consumers(map[string]any{"type": "environment", "allocation": "shared", "id": "production"})))
	prod := call{provider: "openai", project: "api-platform", environment: "production", params: agentRoute("support-agent")}
	staging := call{provider: "openai", project: "api-platform", environment: "staging", params: agentRoute("support-agent")}
	none := call{provider: "openai", project: "api-platform", params: agentRoute("support-agent")}
	provider := call{provider: "openai", environment: "production"}

	send(t, p, prod, "1")
	if send(t, p, prod, "") == nil {
		t.Fatal("the environment's usage was not used up")
	}
	for name, c := range map[string]call{"another environment": staging, "no environment": none, "a provider route": provider} {
		if send(t, p, c, "") != nil {
			t.Errorf("%s was covered by a production filter", name)
		}
	}
}

// An environment exemption leaves its environment out; a caller with none is never exempt.
func TestEnvironmentExemption(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("all-but-dev", testBudgetUUID, "1", "day", "block", allProviders, map[string]any{
		"exemptions": []any{map[string]any{"type": "environment", "id": "development"}},
	}))
	dev := call{provider: "openai", environment: "development", params: agentRoute("support-agent")}
	prod := call{provider: "openai", environment: "production", params: agentRoute("support-agent")}
	none := call{provider: "openai", params: agentRoute("support-agent")}

	if send(t, p, dev, "5") != nil || send(t, p, dev, "") != nil {
		t.Fatal("an exempt environment was counted")
	}
	send(t, p, prod, "1")
	if send(t, p, none, "") == nil {
		t.Fatal("a caller with no environment was exempted")
	}
}

// A filter or an exemption names its environment: any one is not allowed.
func TestEnvironmentFilterAndExemptionAreNamedOnly(t *testing.T) {
	for _, body := range []map[string]any{
		consumers(map[string]any{"type": "environment", "allocation": "shared"}),
		{"exemptions": []any{map[string]any{"type": "environment"}}},
	} {
		p, _, _ := testPolicy(t, budgetBody("bad-environment", testBudgetUUID, "1", "day", "block", allProviders, body))
		if len(p.catalog.current()) != 0 {
			t.Errorf("a budget with %v was applied", body)
		}
	}
}

// The environment labels cost rows only when the route names one; a counter without it
// keeps its ID.
func TestCostLabelsCarryTheEnvironmentOnlyWhenSet(t *testing.T) {
	p, _, _ := testPolicy(t)
	mem := counters.NewMemory()
	p.tracker = newTracker(mem)
	params := costRoute("support-agent")
	sendWithUsage(t, p, call{provider: "openai", project: "api-platform", environment: "production", params: params},
		"2", costStatusCalculated, usageStatusExtracted, "gpt-4o")

	with := map[string]string{
		costLabelProject: "api-platform", costLabelAgent: "support-agent", costLabelLLMProvider: "openai",
		costLabelModel: "gpt-4o", costLabelEnvironment: "production",
	}
	if got := mem.Labels(costKey(namespaceCost, with)); got[costLabelEnvironment] != "production" {
		t.Fatalf("labels %v, want the environment", got)
	}
	without := map[string]string{costLabelProject: "api-platform", costLabelAgent: "support-agent", costLabelLLMProvider: "openai", costLabelModel: "gpt-4o"}
	if costID(without) == costID(with) {
		t.Fatal("the environment does not change the counter's ID")
	}
	sendWithUsage(t, p, call{provider: "openai", project: "api-platform", params: params},
		"1", costStatusCalculated, usageStatusExtracted, "gpt-4o")
	if got := mem.Labels(costKey(namespaceCost, without)); got == nil || got[costLabelEnvironment] != "" {
		t.Fatalf("labels %v: the request without an environment carries one, or is not counted", got)
	}
}

// A split by environment gives each environment its own usage; a caller with no environment
// is not counted, as with a split by agent or API key.
func TestSeparateByEnvironment(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("per-environment", testBudgetUUID, "1", "day", "block", allProviders,
		consumers(map[string]any{"type": "environment", "allocation": "separate"})))
	prod := call{provider: "openai", project: "api-platform", environment: "production", params: agentRoute("support-agent")}
	staging := call{provider: "openai", project: "api-platform", environment: "staging", params: agentRoute("support-agent")}
	send(t, p, prod, "2")
	if send(t, p, prod, "") == nil {
		t.Fatal("the environment's own usage was not used up")
	}
	if send(t, p, staging, "") != nil {
		t.Fatal("another environment shares the usage")
	}
	for name, c := range map[string]call{
		"no environment":   {provider: "openai", project: "api-platform", params: agentRoute("support-agent")},
		"a provider route": {provider: "openai", environment: "production"},
	} {
		if send(t, p, c, "5") != nil || send(t, p, c, "") != nil {
			t.Errorf("a call with %s was matched by a separate environment consumer", name)
		}
	}
}

// A usage separated by environment is described to the control plane with the environment.
func TestSeparateEnvironmentUsageLabels(t *testing.T) {
	p, _, _ := testPolicy(t, budgetBody("per-environment", testBudgetUUID, "10", "day", "block", allProviders,
		consumers(map[string]any{"type": "environment", "allocation": "separate"})))
	mem := counters.NewMemory()
	p.tracker = newTracker(mem)
	prod := call{provider: "openai", environment: "production", params: agentRoute("support-agent")}
	if send(t, p, prod, "2") != nil || send(t, p, prod, "") != nil {
		t.Fatal("refused")
	}
	usages, _ := p.catalog.current()[0].matches("openai", caller{environment: "production"}, nil)
	if len(usages) != 1 {
		t.Fatalf("usages %v", usages)
	}
	key := spendKey{spendID: budgetspend.SpendID("per-environment"), usage: usages[0].id, periodStart: periodStart(periodDay, wednesdayNoon)}
	for _, counter := range []counters.Key{spendCounter(key), unpricedCounter(key)} {
		if got := mem.Labels(counter); len(got) != 2 || got["budget"] != "per-environment" || got["environment"] != "production" {
			t.Fatalf("%s labels %v, want budget and environment", counter.Namespace, got)
		}
	}
}
