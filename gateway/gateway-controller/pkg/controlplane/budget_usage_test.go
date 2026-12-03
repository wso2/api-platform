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
			<-release // hold the first send while totals keep changing
		}
		sent <- m
		return nil
	})

	r.Observe([]counterproto.Add{{Key: spend, Delta: 1}}, []counterproto.Total{{Key: spend, Total: 1}})
	time.Sleep(50 * time.Millisecond) // the first send is now in flight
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

func TestBudgetUsage_SendsTheUsageUUIDAndForgetsDeletedBudgets(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	window := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	gone := counterproto.KeyFor("budget", "a:all", window)
	kept := counterproto.KeyFor("budget", "b:apiKey=red", window)
	r.Observe([]counterproto.Add{{Key: gone, Delta: 1}, {Key: kept, Delta: 2}},
		[]counterproto.Total{{Key: gone, Total: 1}, {Key: kept, Total: 2}})

	r.Forget("a")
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
