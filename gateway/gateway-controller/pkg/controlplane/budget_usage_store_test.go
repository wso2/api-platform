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
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/common/counterstore/storetest"
)

// redisUsage is a reporter sending from an in-memory Redis that policy engines write to.
type redisUsage struct {
	r     *BudgetUsageReporter
	redis *storetest.Redis
	store *counterstore.Redis
	up    bool
	now   time.Time
	seq   int
}

func newRedisUsage() *redisUsage {
	u := &redisUsage{redis: storetest.New(), up: true, now: time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)}
	u.store = counterstore.NewRedisWithBackend(u.redis, "{apip}:", time.Hour)
	u.r = usageReporter(&u.now)
	u.r.SetRedis(func() *counterstore.Redis {
		if u.up {
			return u.store
		}
		return nil
	})
	return u
}

func (u *redisUsage) engineAdds(t *testing.T, adds ...counterproto.Add) {
	t.Helper()
	u.seq++
	_, err := u.store.Sync(context.Background(), "engine", fmt.Sprint(u.seq), adds, nil)
	require.NoError(t, err)
}

// flush returns the usages one flush sends, by budget name.
func (u *redisUsage) flush(t *testing.T) map[string]UsageEntry {
	t.Helper()
	s := &sentUsage{}
	u.r.flush(s.send)
	out := map[string]UsageEntry{}
	for _, m := range s.messages {
		assert.Equal(t, "budget.usage", m.Type)
		for _, e := range m.Payload.Usages {
			out[e.Budget] = e
		}
	}
	return out
}

var (
	redisWindow = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	perAgent    = []budgetspend.Value{{Type: "agent", Value: "api-platform/support-agent"}}
	agentSpend  = counterproto.KeyFor("budget", budgetspend.CounterID("per-agent", budgetspend.Who(perAgent)), redisWindow)
	agentFree   = counterproto.KeyFor("budget-unpriced", agentSpend.ID, redisWindow)
	teamSpend   = counterproto.KeyFor("budget", budgetspend.CounterID("team", budgetspend.Who(nil)), redisWindow)
)

func TestBudgetUsage_SendsWhatEnginesWroteToRedis(t *testing.T) {
	u := newRedisUsage()
	u.engineAdds(t, counterproto.Add{Key: agentSpend, Delta: 0.5}, counterproto.Add{Key: agentFree, Delta: 2},
		counterproto.Add{Key: counterproto.KeyFor("cost", "llmProvider=openai", redisWindow), Delta: 0.5})

	sent := u.flush(t)
	require.Contains(t, sent, "per-agent")
	source := sent["per-agent"].Source
	assert.NotEmpty(t, source, "the hash's own ID")
	assert.Equal(t, map[string]UsageEntry{"per-agent": {
		Budget: "per-agent", PeriodStart: "2026-11-01",
		UsageUUID: budgetspend.UsageUUID("per-agent", perAgent), Source: source, Usage: map[string]string{"agent": "api-platform/support-agent"},
		Spent: "0.5", UnpricedRequests: 2,
	}}, sent)
	assert.Empty(t, u.flush(t), "nothing changed since")

	u.engineAdds(t, counterproto.Add{Key: teamSpend, Delta: 1})
	got := u.flush(t)
	assert.Len(t, got, 1, "only what changed")
	assert.Equal(t, "1", got["team"].Spent)
	assert.Empty(t, u.r.entries, "nothing is kept in the controller")
}

func TestBudgetUsage_KeepsUnsentSpendListedInRedis(t *testing.T) {
	u := newRedisUsage()
	u.engineAdds(t, counterproto.Add{Key: teamSpend, Delta: 1})
	sends := 0
	u.r.flush(func([]byte) error { sends++; return errors.New("not connected") })
	require.Equal(t, 1, sends)

	assert.Empty(t, u.flush(t), "not tried again at once")
	u.now = u.now.Add(usageRetryInterval)
	assert.Equal(t, "1", u.flush(t)["team"].Spent)
}

func TestBudgetUsage_SendsAllSpendAgainOnConnect(t *testing.T) {
	u := newRedisUsage()
	u.engineAdds(t, counterproto.Add{Key: teamSpend, Delta: 1}, counterproto.Add{Key: agentSpend, Delta: 2})
	assert.Len(t, u.flush(t), 2)
	u.r.flush(func([]byte) error { return errors.New("not connected") })

	u.r.Resync()

	assert.Len(t, u.flush(t), 2, "a snapshot, at once")
	assert.Empty(t, u.flush(t))
}

func TestBudgetUsage_SendsASnapshotAfterRedisFailed(t *testing.T) {
	u := newRedisUsage()
	u.engineAdds(t, counterproto.Add{Key: teamSpend, Delta: 1})
	assert.Len(t, u.flush(t), 1)

	u.redis.SetDown(true)
	assert.Empty(t, u.flush(t))
	u.redis.SetDown(false)
	u.now = u.now.Add(usageRetryInterval)

	assert.Len(t, u.flush(t), 1, "a change may have been lost track of")
}

func TestBudgetUsage_SendsNothingWhileRedisIsAway(t *testing.T) {
	u := newRedisUsage()
	u.engineAdds(t, counterproto.Add{Key: teamSpend, Delta: 7})
	u.up = false
	u.r.Observe([]counterproto.Add{{Key: teamSpend, Delta: 1}}, []counterproto.Total{{Key: teamSpend, Total: 1}})
	assert.Empty(t, u.flush(t))
	assert.Empty(t, u.r.entries, "nothing is kept in the controller")

	u.up = true
	assert.Equal(t, "7", u.flush(t)["team"].Spent)
}

// A budget just made has the current period's totals of its key sent again from Redis,
// under its name; while Redis is away that waits for it.
func TestBudgetUsage_ResendsABudgetsCurrentPeriodFromRedis(t *testing.T) {
	u := newRedisUsage()
	u.r.SetBudgets(gatewayBudgets{monthlyBudget("research", "research-2027")})
	october := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	u.engineAdds(t, counterproto.Add{Key: counterproto.KeyFor("budget", "research-2027:all", redisWindow), Delta: 3},
		counterproto.Add{Key: counterproto.KeyFor("budget", "research-2027:all", october), Delta: 1}, counterproto.Add{Key: teamSpend, Delta: 2})
	u.flush(t)
	assert.Empty(t, u.flush(t))

	u.up = false
	u.r.Resend("research")
	assert.Empty(t, u.flush(t), "Redis is away")
	u.up = true
	s := &sentUsage{}
	u.r.flush(s.send)

	require.Len(t, s.messages, 1)
	require.Len(t, s.messages[0].Payload.Usages, 1)
	source := s.messages[0].Payload.Usages[0].Source
	assert.NotEmpty(t, source)
	assert.Equal(t, []UsageEntry{{
		Budget: "research", PeriodStart: "2026-11-01", UsageUUID: budgetspend.UsageUUID("research", nil),
		Source: source, Usage: map[string]string{}, Spent: "3",
	}}, s.messages[0].Payload.Usages)
}

// While the control plane cannot be reached the changed list is left alone: another
// gateway-controller on the same Redis can send it, and it expires if none does.
func TestBudgetUsage_LeavesTheListWhileDisconnected(t *testing.T) {
	u := newRedisUsage()
	connected := false
	u.r.connected = func() bool { return connected }
	u.engineAdds(t, counterproto.Add{Key: teamSpend, Delta: 2})

	assert.Empty(t, u.flush(t))
	assert.Len(t, u.redis.Members(u.store.ChangedKey()), 1)

	connected = true
	assert.Len(t, u.flush(t), 1)
	assert.Empty(t, u.redis.Members(u.store.ChangedKey()))
}

// Totals read from Redis are reported with the source of the hash they were read from, the
// same on every send.
func TestBudgetUsage_ReportsTheSourceOfTheRedisHash(t *testing.T) {
	u := newRedisUsage()
	u.engineAdds(t, counterproto.Add{Key: teamSpend, Delta: 2})
	first := u.flush(t)["team"]
	require.NotEmpty(t, first.Source)

	u.engineAdds(t, counterproto.Add{Key: teamSpend, Delta: 1})
	assert.Equal(t, first.Source, u.flush(t)["team"].Source, "a counter keeps its source")

	u.redis.Flush() // Redis loses its data
	u.engineAdds(t, counterproto.Add{Key: teamSpend, Delta: 1})
	assert.NotEqual(t, first.Source, u.flush(t)["team"].Source, "a counter made again is told apart")
}
