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

package controlplane

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

func usageReporter(now *time.Time) *BudgetUsageReporter {
	r := NewBudgetUsageReporter(slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.now = func() time.Time { return *now }
	r.sending = true // as run sets it once a control plane is configured
	return r
}

// sent decodes what flush sent.
type sentUsage struct{ messages []BudgetUsageMessage }

func (s *sentUsage) send(data []byte) error {
	var m BudgetUsageMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	s.messages = append(s.messages, m)
	return nil
}

func TestBudgetUsage_ReportsUsageTotals(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	window := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	values := []budgetspend.Value{{Type: "agent", Value: "api-platform/support-agent"}}
	id := budgetspend.CounterID("per-agent", budgetspend.Who(values))
	spend := counterproto.KeyFor("budget", id, window)
	unpriced := counterproto.KeyFor("budget-unpriced", id, window)
	other := counterproto.KeyFor("ratelimit", "x", time.Time{})

	r.Observe([]counterproto.Add{
		{Key: spend, Delta: 0.5},
		{Key: unpriced, Delta: 1},
		{Key: other, Delta: 1},
	}, []counterproto.Total{{Key: spend, Total: 80.14000000000001}, {Key: unpriced, Total: 3}, {Key: other, Total: 9}})

	s := &sentUsage{}
	r.flush(s.send)
	require.Len(t, s.messages, 1)
	assert.Equal(t, "budget.usage", s.messages[0].Type)
	assert.Equal(t, []UsageEntry{{
		Budget: "per-agent", PeriodStart: "2026-11-01", UsageUUID: budgetspend.UsageUUID("per-agent", values),
		Usage: map[string]string{"agent": "api-platform/support-agent"},
		Spent: "80.14", UnpricedRequests: 3,
	}}, s.messages[0].Payload.Usages)

	r.flush(s.send)
	assert.Len(t, s.messages, 1, "unchanged totals are not sent again")

	// Spend from another gateway arrives with a later report without adds for it.
	r.Observe(nil, []counterproto.Total{{Key: spend, Total: 95}})
	r.flush(s.send)
	require.Len(t, s.messages, 2)
	assert.Equal(t, "95", s.messages[1].Payload.Usages[0].Spent)
}

func TestBudgetUsage_KeepsTotalsUntilSentAndResendsThemOnConnect(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	spend := counterproto.KeyFor("budget", "daily:all", time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC))
	r.Observe([]counterproto.Add{{Key: spend, Delta: 1}},
		[]counterproto.Total{{Key: spend, Total: 1}})

	r.flush(func([]byte) error { return errors.New("not connected") })
	s := &sentUsage{}
	r.flush(s.send)
	require.Len(t, s.messages, 1, "a total that failed to send is sent later")
	assert.Empty(t, s.messages[0].Payload.Usages[0].Usage, "a shared budget's usage has no values")

	r.flush(s.send)
	assert.Len(t, s.messages, 1, "a sent total is not sent again by itself")

	r.Resync()
	r.flush(s.send)
	require.Len(t, s.messages, 2, "a (re)connect sends every kept total again")
	assert.Equal(t, "1", s.messages[1].Payload.Usages[0].Spent)

	now = now.Add(33 * 24 * time.Hour)
	other := counterproto.KeyFor("budget", "daily:apiKey=red", time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC))
	r.Observe([]counterproto.Add{{Key: other, Delta: 1}},
		[]counterproto.Total{{Key: other, Total: 1}})
	assert.Len(t, r.entries, 1, "a sent total whose window is long over is forgotten")
}

func TestBudgetUsage_SendsAChangeAtOnceAndCoalescesWhileSending(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	spend := counterproto.KeyFor("budget", "daily:all", time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC))

	sent := make(chan BudgetUsageMessage, 10)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	defer close(done)
	first := true
	go r.run(done, func(data []byte) error {
		var m BudgetUsageMessage
		if err := json.Unmarshal(data, &m); err != nil {
			return err
		}
		if first {
			first = false
			close(started)
			<-release // hold the first send while totals keep changing
		}
		sent <- m
		return nil
	})
	require.Eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.sending
	}, 2*time.Second, time.Millisecond, "run takes changes once it has started")

	r.Observe([]counterproto.Add{{Key: spend, Delta: 1}}, []counterproto.Total{{Key: spend, Total: 1}})
	select {
	case <-started: // the first send is now in flight, with total 1
	case <-time.After(2 * time.Second):
		t.Fatal("the first change was not sent")
	}
	for total := 2.0; total <= 5; total++ {
		r.Observe(nil, []counterproto.Total{{Key: spend, Total: total}})
	}
	close(release)

	got := <-sent
	assert.Equal(t, "1", got.Payload.Usages[0].Spent, "the first change is sent at once")
	select {
	case got = <-sent:
		assert.Equal(t, "5", got.Payload.Usages[0].Spent, "changes made while sending go in one next message, latest total")
	case <-time.After(2 * time.Second):
		t.Fatal("the changes made while sending were not sent")
	}
	select {
	case extra := <-sent:
		t.Fatalf("expected one message for the coalesced changes, got another: %+v", extra)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestBudgetUsage_IgnoresCountersThatNameNoBudget(t *testing.T) {
	now := time.Now()
	r := usageReporter(&now)
	spend := counterproto.KeyFor("budget", "a-1", time.Time{})
	r.Observe([]counterproto.Add{{Key: spend, Delta: 1}}, []counterproto.Total{{Key: spend, Total: 1}})
	assert.Empty(t, r.entries)
}

// Without a control plane nothing is sent, so nothing is kept for sending.
func TestBudgetUsage_StandaloneKeepsNothing(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	r.sending = false
	key := counterproto.KeyFor("budget", "team:apiKey=red", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	r.Observe([]counterproto.Add{{Key: key, Delta: 1}}, []counterproto.Total{{Key: key, Total: 1}})
	assert.Empty(t, r.entries)
}

func TestBudgetUsage_SendsTheUsageUUID(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	window := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	spend := counterproto.KeyFor("budget", "b:apiKey=red", window)
	r.Observe([]counterproto.Add{{Key: spend, Delta: 2}},
		[]counterproto.Total{{Key: spend, Total: 2}})

	var s sentUsage
	r.flush(s.send)
	require.Len(t, s.messages, 1)
	require.Len(t, s.messages[0].Payload.Usages, 1)
	assert.Equal(t, "b", s.messages[0].Payload.Usages[0].Budget)
	assert.Equal(t, map[string]string{"apiKey": "red"}, s.messages[0].Payload.Usages[0].Usage)
	assert.Equal(t, budgetspend.UsageUUID("b", []budgetspend.Value{{Type: "apiKey", Value: "red"}}), s.messages[0].Payload.Usages[0].UsageUUID)
}

func TestBudgetUsage_AReconnectDuringASendStillSendsTheSnapshot(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	spend := counterproto.KeyFor("budget", "daily:all", time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC))
	r.Observe([]counterproto.Add{{Key: spend, Delta: 1}},
		[]counterproto.Total{{Key: spend, Total: 1}})

	// The send goes out on a dying connection; the client reconnects (Resync) meanwhile.
	r.flush(func([]byte) error {
		r.Resync()
		return nil
	})
	s := &sentUsage{}
	r.flush(s.send)
	require.Len(t, s.messages, 1, "the snapshot for the new connection is still sent")
	assert.Equal(t, "1", s.messages[0].Payload.Usages[0].Spent)
}

// gatewayBudgets is a gateway's stored budgets.
type gatewayBudgets []*models.StoredConfig

func (b gatewayBudgets) Budgets() []*models.StoredConfig { return b }

// monthlyBudget is a stored month budget, counting under key ("" for its name).
func monthlyBudget(name, key string) *models.StoredConfig {
	req := api.BudgetRequest{
		Metadata: api.BudgetMetadata{Name: name},
		Spec:     api.BudgetSpec{Limit: api.BudgetLimit{Period: api.BudgetLimitPeriodMonth}},
	}
	if key != "" {
		req.Spec.BudgetKey = &key
	}
	return &models.StoredConfig{Kind: models.KindBudget, Handle: name, SourceConfiguration: req}
}

// A usage is reported under the name of the budget counting under its key; a key no budget
// of this gateway counts under is reported as it is.
func TestBudgetUsage_ReportsAKeysUsageUnderTheBudgetsName(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	r.SetBudgets(gatewayBudgets{monthlyBudget("research", "research-2027")})
	window := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	red := []budgetspend.Value{{Type: "apiKey", Value: "red"}}
	keyed := counterproto.KeyFor("budget", budgetspend.CounterID("research-2027", budgetspend.Who(red)), window)
	other := counterproto.KeyFor("budget", "elsewhere:all", window)
	r.Observe([]counterproto.Add{{Key: keyed, Delta: 1}, {Key: other, Delta: 2}},
		[]counterproto.Total{{Key: keyed, Total: 1}, {Key: other, Total: 2}})

	s := &sentUsage{}
	r.flush(s.send)

	require.Len(t, s.messages, 1)
	got := map[string]string{}
	for _, e := range s.messages[0].Payload.Usages {
		got[e.Budget] = e.UsageUUID
	}
	assert.Equal(t, map[string]string{
		"research":  budgetspend.UsageUUID("research", red),
		"elsewhere": budgetspend.UsageUUID("elsewhere", nil),
	}, got)
}

// A budget just made has the current period's totals of its key sent again.
func TestBudgetUsage_ResendsTheCurrentPeriodOfABudgetJustMade(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	r.SetBudgets(gatewayBudgets{monthlyBudget("research", "research-2027")})
	october, november := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	current := counterproto.KeyFor("budget", "research-2027:all", november)
	previous := counterproto.KeyFor("budget", "research-2027:all", october)
	other := counterproto.KeyFor("budget", "elsewhere:all", november)
	r.Observe([]counterproto.Add{{Key: current, Delta: 3}, {Key: previous, Delta: 1}, {Key: other, Delta: 2}},
		[]counterproto.Total{{Key: current, Total: 3}, {Key: previous, Total: 1}, {Key: other, Total: 2}})
	r.flush((&sentUsage{}).send)

	r.Resend("research")
	r.Resend("no-such-budget")
	s := &sentUsage{}
	r.flush(s.send)

	require.Len(t, s.messages, 1)
	require.Len(t, s.messages[0].Payload.Usages, 1)
	assert.Equal(t, "research", s.messages[0].Payload.Usages[0].Budget)
	assert.Equal(t, "3", s.messages[0].Payload.Usages[0].Spent)
	assert.Equal(t, "2026-11-01", s.messages[0].Payload.Usages[0].PeriodStart)
	again := &sentUsage{}
	r.flush(again.send)
	assert.Empty(t, again.messages, "sent once")
}

// A usage separated by environment is reported with the environment handle as its value.
func TestBudgetUsage_ReportsAnEnvironmentUsage(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	window := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	values := []budgetspend.Value{{Type: "environment", Value: "production"}}
	spend := counterproto.KeyFor("budget", budgetspend.CounterID("per-environment", budgetspend.Who(values)), window)
	r.Observe([]counterproto.Add{{Key: spend, Delta: 0.5}},
		[]counterproto.Total{{Key: spend, Total: 2.5}})

	s := &sentUsage{}
	r.flush(s.send)
	require.Len(t, s.messages, 1)
	assert.Equal(t, []UsageEntry{{
		Budget: "per-environment", PeriodStart: "2026-11-01", UsageUUID: budgetspend.UsageUUID("per-environment", values),
		Usage: map[string]string{"environment": "production"}, Spent: "2.5",
	}}, s.messages[0].Payload.Usages)
}

// A usage is reported with the source of the counter it was counted in: asked of the store the
// counters are in, and sent again as it was.
func TestBudgetUsage_ReportsTheSourceOfItsCounter(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	sources := map[string]string{"research:all": "source-a", "support:all": ""}
	r.SetSources(func(k counterproto.Key) string { return sources[k.ID] })
	r.SetBudgets(gatewayBudgets{monthlyBudget("research", "")})
	window := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	research := counterproto.KeyFor("budget", "research:all", window)
	support := counterproto.KeyFor("budget", "support:all", window)
	r.Observe([]counterproto.Add{{Key: research, Delta: 1}, {Key: support, Delta: 1}},
		[]counterproto.Total{{Key: research, Total: 1}, {Key: support, Total: 2}})

	s := &sentUsage{}
	r.flush(s.send)

	require.Len(t, s.messages, 1)
	got := map[string]string{}
	for _, e := range s.messages[0].Payload.Usages {
		got[e.Budget] = e.Source
	}
	assert.Equal(t, map[string]string{"research": "source-a", "support": ""}, got)

	for _, e := range s.messages[0].Payload.Usages {
		raw, err := json.Marshal(e)
		require.NoError(t, err)
		if e.Budget == "research" {
			assert.Contains(t, string(raw), `"source":"source-a"`, "the field is named source in the message")
		} else {
			assert.NotContains(t, string(raw), `"source"`, "a counter with none sends none")
		}
	}

	r.Resend("research")
	again := &sentUsage{}
	r.flush(again.send)
	require.Len(t, again.messages, 1)
	assert.Equal(t, "source-a", again.messages[0].Payload.Usages[0].Source)
}

// A counter made again can reach the total its predecessor had: it is still reported, as its
// own source, also when it appears while a report is on its way.
func TestBudgetUsage_ReportsANewSourceWithAnEqualTotal(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	source := "first"
	r.SetSources(func(counterproto.Key) string { return source })
	r.SetBudgets(gatewayBudgets{monthlyBudget("research", "")})
	key := counterproto.KeyFor("budget", "research:all", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	observe := func() {
		r.Observe([]counterproto.Add{{Key: key, Delta: 1}}, []counterproto.Total{{Key: key, Total: 10}})
	}
	sourcesSent := func(s *sentUsage) []string {
		var got []string
		for _, m := range s.messages {
			for _, e := range m.Payload.Usages {
				got = append(got, e.Source)
			}
		}
		return got
	}
	observe()
	r.flush((&sentUsage{}).send)

	source = "second"
	observe()
	again := &sentUsage{}
	r.flush(again.send)
	assert.Equal(t, []string{"second"}, sourcesSent(again), "the same total from a new source is sent")

	source = "third"
	observe()
	during := &sentUsage{}
	r.flush(func(data []byte) error {
		source = "fourth" // the counter is made again while the report is being sent
		observe()
		return during.send(data)
	})
	after := &sentUsage{}
	r.flush(after.send)
	assert.Equal(t, []string{"fourth"}, sourcesSent(after), "a source that changed during a send stays to be sent")

	// The new counter starts from nothing: the old one's unpriced requests are not its.
	unpriced := counterproto.KeyFor("budget-unpriced", "research:all", key.WindowTime())
	r.Observe([]counterproto.Add{{Key: unpriced, Delta: 1}}, []counterproto.Total{{Key: unpriced, Total: 2}})
	r.flush((&sentUsage{}).send)
	source = "fifth"
	observe()
	fifth := &sentUsage{}
	r.flush(fifth.send)
	require.Len(t, fifth.messages, 1)
	assert.Equal(t, int64(0), fifth.messages[0].Payload.Usages[0].UnpricedRequests)
}
