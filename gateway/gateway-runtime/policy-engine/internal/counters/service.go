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

// Package counters is the policy engine's shared counter service (sdk/core/counters).
// Adds and reads are in memory; about once a second the Syncer reports the adds and takes
// back the shared totals of the counters this engine uses: from Redis when one is set up
// and can be reached, otherwise through the gateway-controller.
package counters

import (
	"strconv"
	"sync"
	"time"

	"github.com/wso2/api-platform/common/budgetspend"
	sdkcounters "github.com/wso2/api-platform/sdk/core/counters"

	"github.com/wso2/api-platform/gateway/common/counterproto"
)

// DefaultIdleTimeout is how long a counter keeps being synced after this engine last
// used it, when no other is configured.
const DefaultIdleTimeout = 10 * time.Minute

// maxBatch is how many counters one request carries, as many as a cost or usage message
// to the control plane. A sync of more counters sends one request after another, so that
// neither a request nor its response outgrows what gRPC accepts.
const maxBatch = 500

// keepIdleTotalsFor is how long after its window starts an idle counter's last total is
// kept: the longest window counters are used for (a budget's month). An idle counter
// stops being synced but keeps its total, so its next use is judged against what was
// spent, not against nothing: a used-up budget whose traffic is rarer than the idle
// timeout stays used up. Within a window the shared total only grows, so a kept total
// is never above the real one.
const keepIdleTotalsFor = 32 * 24 * time.Hour

// report is adds sent and not yet counted; it is sent again as it is until it is.
type report struct {
	id   string
	adds map[sdkcounters.Key]float64
}

// entry is what this engine keeps for one counter it uses.
type entry struct {
	// total is the shared total from the last sync; synced is false until one arrives.
	total  float64
	synced bool
	// pending holds adds not yet in a report.
	pending float64
	// expiresAt is pushed forward on every use; past it, with nothing left to report,
	// the counter is no longer synced. Its last total is kept while its window can still
	// be current (keepIdleTotalsFor); then it is forgotten.
	expiresAt time.Time
}

// Service implements sdk/core/counters.Service.
type Service struct {
	mu sync.Mutex
	// source names this engine in its reports for the life of the process.
	source      string
	idleTimeout time.Duration
	seq         uint64
	entries     map[sdkcounters.Key]*entry
	// sent is the report not yet counted.
	sent *report
	now  func() time.Time
	// used is closed when a policy first uses a counter: until then there is nothing to
	// sync and the engine does not connect to anything.
	used     chan struct{}
	usedOnce sync.Once
}

// NewService returns an empty Service. source must be unique per engine process;
// idleTimeout is how long a counter keeps being synced after its last use
// (DefaultIdleTimeout when not positive).
func NewService(source string, idleTimeout time.Duration) *Service {
	if idleTimeout <= 0 {
		idleTimeout = DefaultIdleTimeout
	}
	return &Service{
		source:      source,
		idleTimeout: idleTimeout,
		entries:     map[sdkcounters.Key]*entry{},
		now:         time.Now,
		used:        make(chan struct{}),
	}
}

// Used is closed once a policy has used a counter.
func (s *Service) Used() <-chan struct{} {
	return s.used
}

// use returns the counter's entry, creating it, and pushes its expiry forward.
// Callers hold mu.
func (s *Service) use(key sdkcounters.Key) *entry {
	e := s.entries[key]
	if e == nil {
		e = &entry{}
		s.entries[key] = e
		s.usedOnce.Do(func() { close(s.used) })
	}
	e.expiresAt = s.now().Add(s.idleTimeout)
	return e
}

// Add adds delta to the counter; it is reported on the next sync.
func (s *Service) Add(key sdkcounters.Key, delta float64) {
	key = normalize(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.use(key).pending += delta
}

// Total returns the last shared total plus this engine's adds not yet in it. ok is
// false until a shared total has come back for the counter.
func (s *Service) Total(key sdkcounters.Key) (float64, bool) {
	key = normalize(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.use(key)
	total := e.total + e.pending
	if s.sent != nil {
		total += s.sent.adds[key]
	}
	return total, e.synced
}

// batches lists the counters to sync now, a request's worth at a time. Those of the
// report not yet counted come first, on their own, so that it is sent again as it was.
// Counters past their expiry with nothing left to report are no longer synced: their last
// total is kept for the rest of their window, and the rest are forgotten.
func (s *Service) batches() [][]sdkcounters.Key {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	r := s.sent
	var again, others []sdkcounters.Key
	if r != nil {
		for key := range r.adds {
			again = append(again, key)
		}
	}
	for key, e := range s.entries {
		if r != nil {
			if _, sent := r.adds[key]; sent {
				continue
			}
		}
		if now.After(e.expiresAt) && e.pending == 0 {
			if e.synced && !key.Window.IsZero() && now.Before(key.Window.Add(keepIdleTotalsFor)) {
				continue // idle: not synced, its total kept until it is used again
			}
			delete(s.entries, key)
			continue
		}
		if e.pending == 0 && budgetspend.IsCostNamespace(key.Namespace) {
			continue // a cost counter is never read back: nothing to send until it has a new add
		}
		others = append(others, key)
	}
	var batches [][]sdkcounters.Key
	if len(again) > 0 {
		batches = append(batches, again)
	}
	for len(others) > 0 {
		n := min(maxBatch, len(others))
		batches = append(batches, others[:n])
		others = others[n:]
	}
	return batches
}

// request builds the request for one batch: the amounts of the report not yet counted, or
// of a new report made from the batch's pending adds, and the batch's other counters to be
// read. A report is sent again under its ID until it is counted; a request that only reads
// gets an ID of its own.
func (s *Service) request(keys []sdkcounters.Key) *counterproto.SyncRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sent == nil {
		adds := map[sdkcounters.Key]float64{}
		for _, key := range keys {
			if e := s.entries[key]; e != nil && e.pending != 0 {
				adds[key], e.pending = e.pending, 0
			}
		}
		if len(adds) > 0 {
			s.sent = &report{id: s.nextID(), adds: adds}
		}
	}
	r := s.sent
	req := &counterproto.SyncRequest{Counters: map[string]counterproto.Counter{}}
	add := func(key sdkcounters.Key, delta float64) {
		req.Counters[wire(key).Text()] = counterproto.Counter{Add: delta}
	}
	if r != nil {
		for key, delta := range r.adds {
			add(key, delta)
		}
	}
	for _, key := range keys {
		if r != nil {
			if _, sent := r.adds[key]; sent {
				continue
			}
		}
		add(key, 0)
	}
	if r != nil {
		req.ID = r.id
	} else if len(req.Counters) > 0 {
		req.ID = s.nextID()
	}
	return req
}

// nextID names a new request: this engine, and a number. Callers hold mu.
func (s *Service) nextID() string {
	s.seq++
	return s.source + "/" + strconv.FormatUint(s.seq, 10)
}

// apply takes in a response: a counted report, and the totals of the counters still in
// use. It reports whether the next batch can be sent: false when the store failed or the
// report is still not counted.
func (s *Service) apply(resp *counterproto.SyncResponse) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !resp.OK {
		return false // the store failed; the report is sent again
	}
	if r := s.sent; r != nil && resp.ID == r.id {
		s.sent = nil
	}
	// Totals apply on every sync, with adds or without, so an engine that has nothing
	// to report still sees what other gateways spend.
	for text, total := range resp.Totals {
		key, ok := counterproto.ParseKey(text)
		if !ok {
			continue
		}
		if e := s.entries[local(key)]; e != nil {
			e.total, e.synced = total, true
		}
	}
	return s.sent == nil
}

// normalize makes keys that name the same window equal.
func normalize(key sdkcounters.Key) sdkcounters.Key {
	if !key.Window.IsZero() {
		key.Window = time.Unix(key.Window.Unix(), 0).UTC()
	}
	return key
}

func wire(key sdkcounters.Key) counterproto.Key {
	return counterproto.KeyFor(key.Namespace, key.ID, key.Window)
}

func local(key counterproto.Key) sdkcounters.Key {
	return sdkcounters.Key{Namespace: key.Namespace, ID: key.ID, Window: key.WindowTime()}
}
