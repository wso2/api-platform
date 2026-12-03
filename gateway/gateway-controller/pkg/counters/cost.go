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

package counters

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
)

// costSweepInterval is how often old report markers are forgotten.
const costSweepInterval = time.Minute

// remainderEpsilon is the size below which a rounding remainder is treated as zero (float
// noise), so a fully reported key leaves nothing behind.
const remainderEpsilon = 1e-12

// CostRow is the increment one combination of values accrued in one month since the
// previous acknowledged batch of its source. Dimension strings are empty when unknown.
type CostRow struct {
	// Month is the month's first day, UTC, as YYYY-MM-DD.
	Month                                            string
	CostKey                                          string
	Project, Agent, APIKey, User, LLMProvider, Model string
	// Environment is the environment of the request's route; empty when it names none.
	Environment string
	// Micros is the cost in millionths of a dollar, already rounded; the sub-micro
	// remainder stays pending.
	Micros                   int64
	MissingPriceRequests     uint64
	UsageUnavailableRequests uint64
}

type pendingKey struct {
	id     string
	window int64
}

// pendingCost is what one key accrued and has not been handed to a batch yet.
type pendingCost struct {
	labels      map[string]string
	cost        float64
	missing     uint64
	unavailable uint64
}

// CostStore is the pending accumulator of the AI cost counters of this controller process.
// It lives only in process memory: never in Redis and never in the controller database.
// Counters sync adds deltas into it (once per engine report); the control-plane cost
// reporter takes increments out with Take and the control plane's acknowledgement is
// what finally releases them. It keeps no running totals.
type CostStore struct {
	source string
	logger *slog.Logger
	now    func() time.Time

	mu        sync.Mutex
	pending   map[pendingKey]*pendingCost
	applied   map[string]time.Time
	lastSweep time.Time
	reports   uint64 // reports with cost applied
}

// NewCostStore returns an empty accumulator with a new source: a random UUID that identifies
// this controller process for as long as it runs.
func NewCostStore(logger *slog.Logger) *CostStore {
	return &CostStore{
		source: uuid.NewString(), logger: logger, now: time.Now,
		pending: map[pendingKey]*pendingCost{}, applied: map[string]time.Time{},
	}
}

// Source identifies this process's cost increments at the control plane: 36 characters,
// different for every process start.
func (s *CostStore) Source() string { return s.source }

// Sync adds the deltas of a report once per (source, reportID). Cost is not read back, so
// it answers with no totals.
func (s *CostStore) Sync(_ context.Context, source, reportID string, adds []counterproto.Add, _ []counterproto.Key) ([]counterproto.Total, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweepLocked(now)
	if len(adds) == 0 {
		return nil, nil
	}
	marker := source + "\x00" + reportID
	if _, done := s.applied[marker]; done {
		return nil, nil
	}
	s.applied[marker] = now
	s.reports++
	for _, add := range adds {
		s.addLocked(add)
	}
	return nil, nil
}

// Reports counts the engine reports that carried cost and were applied: it tells a shutdown
// that this process has had cost traffic, and when another report arrives.
func (s *CostStore) Reports() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reports
}

func (s *CostStore) addLocked(add counterproto.Add) {
	if math.IsNaN(add.Delta) || math.IsInf(add.Delta, 0) || add.Delta <= 0 {
		return
	}
	// The counter's ID names what is known about the cost.
	values, ok := budgetspend.ParseWho(add.Key.ID)
	if !ok || len(values) == 0 {
		s.logger.Debug("Cost add ignored: its counter names nothing", slog.String("namespace", add.Key.Namespace))
		return
	}
	key := pendingKey{add.Key.ID, add.Key.Window}
	p := s.pending[key]
	if p == nil {
		p = &pendingCost{labels: budgetspend.Labels(values)}
		s.pending[key] = p
	}
	switch add.Key.Namespace {
	case budgetspend.NamespaceCost:
		p.cost += add.Delta
	case budgetspend.NamespaceCostMissingPrice:
		p.missing += uint64(math.Round(add.Delta))
	case budgetspend.NamespaceCostUsageUnavailable:
		p.unavailable += uint64(math.Round(add.Delta))
	}
}

// Len is the number of keys with something pending.
func (s *CostStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending)
}

// Take moves up to max keys' increments out of pending and returns them as rows. The cost is
// rounded to micro-dollars; the sub-micro remainder stays pending and is carried into a
// later batch. A key whose cost rounds to zero and has no unpriced counts stays pending
// until it grows to a row. The caller owns what it took: if it is lost, so is its data.
func (s *CostStore) Take(max int) []CostRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rows []CostRow
	for key, p := range s.pending {
		if len(rows) >= max {
			break
		}
		row, ok := p.row(key)
		if !ok {
			continue
		}
		rows = append(rows, row)
		p.cost -= float64(row.Micros) / 1e6
		p.missing, p.unavailable = 0, 0
		if math.Abs(p.cost) < remainderEpsilon {
			delete(s.pending, key)
		}
	}
	return rows
}

// row is the increment what is pending for key makes now: the cost in whole micro-dollars
// and the unpriced counts. ok is false while that is nothing. A cost rounded up leaves a
// negative remainder, which later cost makes up; it is never taken as an increment, or a
// half micro-dollar would round back and forth without end.
func (p *pendingCost) row(key pendingKey) (CostRow, bool) {
	micros := max(int64(math.Round(p.cost*1e6)), 0)
	if micros == 0 && p.missing == 0 && p.unavailable == 0 {
		return CostRow{}, false
	}
	return CostRow{
		Month:   time.Unix(key.window, 0).UTC().Format(time.DateOnly),
		CostKey: budgetspend.CostID(p.labels), Micros: micros, MissingPriceRequests: p.missing, UsageUnavailableRequests: p.unavailable,
		Project: p.labels["project"], Agent: p.labels["agent"], APIKey: p.labels["apiKey"],
		User: p.labels["user"], LLMProvider: p.labels["llmProvider"], Model: p.labels["model"],
		Environment: p.labels["environment"],
	}, true
}

// CostIncrements turns the cost waiting in counters, as Redis keeps it, into at most max
// rows, and lists what those rows take from each counter. The rows are made as
// CostStore.Take makes them.
func CostIncrements(unsent []counterproto.Total, maxRows int, logger *slog.Logger) (rows []CostRow, taken []counterproto.Add) {
	waiting := NewCostStore(logger)
	for _, t := range unsent {
		if t.Total > 0 { // a negative remainder waits for later cost
			waiting.addLocked(counterproto.Add{Key: t.Key, Delta: t.Total})
		}
	}
	for key, p := range waiting.pending {
		if len(rows) >= maxRows {
			break
		}
		row, ok := p.row(key)
		if !ok {
			continue
		}
		rows = append(rows, row)
		for _, part := range []struct {
			namespace string
			amount    float64
		}{
			{budgetspend.NamespaceCost, float64(row.Micros) / 1e6},
			{budgetspend.NamespaceCostMissingPrice, float64(row.MissingPriceRequests)},
			{budgetspend.NamespaceCostUsageUnavailable, float64(row.UsageUnavailableRequests)},
		} {
			if part.amount != 0 {
				taken = append(taken, counterproto.Add{
					Key:   counterproto.Key{Namespace: part.namespace, ID: key.id, Window: key.window},
					Delta: part.amount,
				})
			}
		}
	}
	return rows, taken
}

// Totals returns nothing: cost is not kept as running totals.
func (s *CostStore) Totals(context.Context, string, string) ([]counterproto.Total, error) {
	return nil, nil
}

// Delete does nothing: cost counters are not deleted with budgets.
func (s *CostStore) Delete(context.Context, string, string) error { return nil }

// Close does nothing.
func (s *CostStore) Close() error { return nil }

// sweepLocked forgets old report markers, at most once a minute.
func (s *CostStore) sweepLocked(now time.Time) {
	if now.Sub(s.lastSweep) < costSweepInterval {
		return
	}
	s.lastSweep = now
	for marker, at := range s.applied {
		if now.Sub(at) > appliedReportTTL {
			delete(s.applied, marker)
		}
	}
}
