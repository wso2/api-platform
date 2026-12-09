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

// Package counters is the controller's side of the shared counter service
// (sdk/core/counters): the store the policy engines' adds are applied to, and the
// gRPC stream they report on.
package counters

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
)

// DefaultRetention and appliedReportTTL are those of the Redis store, so the memory
// stores behave like it.
const (
	DefaultRetention = counterstore.DefaultRetention
	appliedReportTTL = counterstore.AppliedReportTTL
)

// Store applies reported adds and returns totals.
type Store interface {
	// Sync applies adds once per (source, reportID) and returns the totals of keys.
	Sync(ctx context.Context, source, reportID string, adds []counterproto.Add, keys []counterproto.Key) ([]counterproto.Total, error)
	// Totals returns every counter of namespace whose ID starts with idPrefix, in every
	// window it has (a budget's spend, by budgetspend.CounterIDPrefix).
	Totals(ctx context.Context, namespace, idPrefix string) ([]counterproto.Total, error)
	Close() error
}

// matches reports whether key is one of namespace's counters whose ID starts with idPrefix.
func matches(key counterproto.Key, namespace, idPrefix string) bool {
	return key.Namespace == namespace && strings.HasPrefix(key.ID, idPrefix)
}

// Memory is a Store in this controller's memory: shared by its own policy engines and
// lost on restart.
type Memory struct {
	mu        sync.Mutex
	totals    map[counterproto.Key]memoryCounter
	applied   map[string]time.Time
	retention time.Duration
	lastSweep time.Time
	now       func() time.Time
	// sources tells the budget counters of this process apart from those of others, as the ID
	// of a Redis hash does; spent and unpriced requests of one counter share one.
	sources map[sourceKey]memorySource
}

type memoryCounter struct {
	total   float64
	touched time.Time
}

// sourceKey is a budget counter without its namespace, as a Redis hash is one for both.
type sourceKey struct {
	id     string
	window int64
}

type memorySource struct {
	id      string
	touched time.Time
}

// NewMemory returns an empty in-memory Store.
func NewMemory(retention time.Duration) *Memory {
	if retention <= 0 {
		retention = DefaultRetention
	}
	return &Memory{
		totals:    map[counterproto.Key]memoryCounter{},
		applied:   map[string]time.Time{},
		retention: retention,
		now:       time.Now,
		sources:   map[sourceKey]memorySource{},
	}
}

// Sync applies adds once per (source, reportID) and returns the totals of keys.
func (m *Memory) Sync(_ context.Context, source, reportID string, adds []counterproto.Add, keys []counterproto.Key) ([]counterproto.Total, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.sweepLocked(now)
	if len(adds) > 0 {
		marker := source + "\x00" + reportID
		if _, done := m.applied[marker]; !done {
			m.applied[marker] = now
			for _, add := range adds {
				c := m.totals[add.Key]
				c.total += add.Delta
				c.touched = now
				m.totals[add.Key] = c
				m.touchSource(add.Key, now)
			}
		}
	}
	totals := make([]counterproto.Total, 0, len(keys))
	for _, key := range keys {
		totals = append(totals, counterproto.Total{Key: key, Total: m.totals[key].total})
	}
	return totals, nil
}

// touchSource gives a budget counter a source when it has none, and notes its use.
func (m *Memory) touchSource(key counterproto.Key, now time.Time) {
	if key.Namespace != budgetspend.NamespaceSpend && key.Namespace != budgetspend.NamespaceUnpriced {
		return
	}
	k := sourceKey{key.ID, key.Window}
	s, ok := m.sources[k]
	if !ok {
		s.id = uuid.NewString()
	}
	s.touched = now
	m.sources[k] = s
}

// SourceOf returns the source of the budget counter key is of: the same for its spent and its
// unpriced requests, new when the counter is made again after it was forgotten. Empty for a
// counter nothing was added to, and for any other counter.
func (m *Memory) SourceOf(key counterproto.Key) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sources[sourceKey{key.ID, key.Window}].id
}

// Totals returns the matching counters.
func (m *Memory) Totals(_ context.Context, namespace, idPrefix string) ([]counterproto.Total, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var totals []counterproto.Total
	for key, c := range m.totals {
		if matches(key, namespace, idPrefix) {
			totals = append(totals, counterproto.Total{Key: key, Total: c.total})
		}
	}
	return totals, nil
}

// Close does nothing.
func (m *Memory) Close() error { return nil }

// sweepLocked forgets old report markers and idle counters, at most once a minute.
func (m *Memory) sweepLocked(now time.Time) {
	if now.Sub(m.lastSweep) < time.Minute {
		return
	}
	m.lastSweep = now
	for marker, at := range m.applied {
		if now.Sub(at) > appliedReportTTL {
			delete(m.applied, marker)
		}
	}
	for key, c := range m.totals {
		touched := c.touched
		// A budget counter's spend and unpriced requests are forgotten together, with their
		// source: one left behind would be reported under a source that has moved on.
		if key.Namespace == budgetspend.NamespaceSpend || key.Namespace == budgetspend.NamespaceUnpriced {
			if s, ok := m.sources[sourceKey{key.ID, key.Window}]; ok {
				touched = s.touched
			}
		}
		if now.Sub(touched) > m.retention {
			delete(m.totals, key)
		}
	}
	for key, s := range m.sources {
		if now.Sub(s.touched) > m.retention {
			delete(m.sources, key)
		}
	}
}
