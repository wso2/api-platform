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

// costSweepInterval is how often old report markers and old totals are forgotten.
const costSweepInterval = time.Minute

// costKeptFor is how long after its month starts a sent total is kept, as budget totals
// are. A cost added after that starts a new total with its own source, which the control
// plane adds to the old one.
const costKeptFor = 32 * 24 * time.Hour

// costUnsentKeptFor is how long after its month starts a total is kept whether it was sent
// or not: the control plane keeps cost for 3 months (at most 93 days), so an older total has
// nowhere to go. It keeps totals nothing can send (no control plane token, an on-prem control
// plane) from piling up.
const costUnsentKeptFor = 93 * 24 * time.Hour

// CostRow is the running total one combination of values reached in one month, as one
// source counted it. Dimension strings are empty when unknown.
type CostRow struct {
	// Month is the month's first day, UTC, as YYYY-MM-DD.
	Month   string
	CostKey string
	// Source tells this total apart from the totals others count for the same values; the
	// control plane keeps the higher total of a source and adds the sources up.
	Source                                           string
	Project, Agent, APIKey, User, LLMProvider, Model string
	// Environment is the environment of the request's route; empty when it names none.
	Environment string
	// Micros is the cost in millionths of a dollar, rounded.
	Micros                   int64
	MissingPriceRequests     uint64
	UsageUnavailableRequests uint64

	key totalKey // the total it was made from, in a CostStore
}

type totalKey struct {
	id     string
	window int64
}

// maxCostMicros is the most a row's cost holds: a trillion dollars, where the amount still fits.
const maxCostMicros = 1e18

// NewCostRow makes the row of the cost counter id's total in the month starting at window,
// as source counted it. ok is false when the counter names nothing or the total is nothing.
func NewCostRow(id string, window int64, source string, usd, missing, unavailable float64) (CostRow, bool) {
	// The counter's ID names what is known about the cost.
	values, ok := budgetspend.ParseWho(id)
	if !ok || len(values) == 0 {
		return CostRow{}, false
	}
	micros := int64(max(min(math.Round(usd*1e6), maxCostMicros), 0))
	missingCount, unavailableCount := uint64(math.Round(max(missing, 0))), uint64(math.Round(max(unavailable, 0)))
	if micros == 0 && missingCount == 0 && unavailableCount == 0 {
		return CostRow{}, false
	}
	labels := budgetspend.Labels(values)
	return CostRow{
		Month:   time.Unix(window, 0).UTC().Format(time.DateOnly),
		CostKey: budgetspend.CostID(labels), Source: source,
		Micros: micros, MissingPriceRequests: missingCount, UsageUnavailableRequests: unavailableCount,
		Project: labels["project"], Agent: labels["agent"], APIKey: labels["apiKey"],
		User: labels["user"], LLMProvider: labels["llmProvider"], Model: labels["model"],
		Environment: labels["environment"],
	}, true
}

// costTotal is what one combination of values reached in one month.
type costTotal struct {
	source      string
	cost        float64
	missing     float64
	unavailable float64
	changed     bool // it holds something not sent yet
}

func (t *costTotal) row(key totalKey) (CostRow, bool) {
	row, ok := NewCostRow(key.id, key.window, t.source, t.cost, t.missing, t.unavailable)
	row.key = key
	return row, ok
}

// CostStore keeps the running totals of the AI cost counters policy engines report to this
// controller process. They live only in process memory: never in Redis and never in the
// controller database. Counters sync adds deltas into them (once per engine report); the
// control-plane cost reporter sends the totals that changed.
type CostStore struct {
	logger *slog.Logger
	now    func() time.Time

	mu        sync.Mutex
	totals    map[totalKey]*costTotal
	applied   map[string]time.Time
	lastSweep time.Time
	reports   uint64 // reports with cost applied
}

// NewCostStore returns an empty store.
func NewCostStore(logger *slog.Logger) *CostStore {
	return &CostStore{
		logger: logger, now: time.Now,
		totals: map[totalKey]*costTotal{}, applied: map[string]time.Time{},
	}
}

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
	if values, ok := budgetspend.ParseWho(add.Key.ID); !ok || len(values) == 0 {
		s.logger.Debug("Cost add ignored: its counter names nothing", slog.String("namespace", add.Key.Namespace))
		return
	}
	key := totalKey{add.Key.ID, add.Key.Window}
	t := s.totals[key]
	if t == nil {
		t = &costTotal{source: uuid.NewString()}
		s.totals[key] = t
	}
	switch add.Key.Namespace {
	case budgetspend.NamespaceCost:
		t.cost += add.Delta
	case budgetspend.NamespaceCostMissingPrice:
		t.missing += add.Delta
	case budgetspend.NamespaceCostUsageUnavailable:
		t.unavailable += add.Delta
	}
	t.changed = true
}

// Changed returns the totals that hold something not sent yet. They stay so until Sent.
func (s *CostStore) Changed() []CostRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rows []CostRow
	for key, t := range s.totals {
		if !t.changed {
			continue
		}
		if row, ok := t.row(key); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

// Waiting is the number of totals that hold something not sent yet.
func (s *CostStore) Waiting() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, t := range s.totals {
		if t.changed {
			n++
		}
	}
	return n
}

// Sent marks the totals of rows as sent; one that grew since stays changed.
func (s *CostStore) Sent(rows []CostRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sent := range rows {
		t := s.totals[sent.key]
		if t == nil {
			continue
		}
		if row, ok := t.row(sent.key); ok && row == sent {
			t.changed = false
		}
	}
}

// ResendAll marks every total as changed, so that all of them are sent again.
func (s *CostStore) ResendAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.totals {
		t.changed = true
	}
}

// Totals returns nothing: policy engines do not read cost back.
func (s *CostStore) Totals(context.Context, string, string) ([]counterproto.Total, error) {
	return nil, nil
}

// Close does nothing.
func (s *CostStore) Close() error { return nil }

// sweepLocked forgets old report markers, old sent totals and totals too old for the control plane, at most once a minute.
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
	for key, t := range s.totals {
		age := now.Sub(time.Unix(key.window, 0))
		if (!t.changed && age > costKeptFor) || age > costUnsentKeptFor {
			delete(s.totals, key)
		}
	}
}
