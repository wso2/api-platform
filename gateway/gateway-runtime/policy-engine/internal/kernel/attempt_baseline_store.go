/*
 *  Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 */

package kernel

import (
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// baselineTTL bounds how long a request's baseline is remembered.
//
// An entry is written by the first attempt and read by later ones, so it only has to outlive a
// single request. Nothing deletes it on the last attempt because nothing knows which attempt is
// last — a request that succeeds on attempt 1 never comes back for its entry at all. The TTL is
// therefore the only thing standing between this store and an unbounded leak, and it is set well
// above any plausible route timeout so a slow chain still finds its baseline.
const baselineTTL = 5 * time.Minute

// baselineSweepThreshold is the size at which a write sweeps expired entries.
//
// Swept on write rather than by a background goroutine: the store would otherwise need a
// lifecycle (start, stop, leak-on-shutdown) for work that is cheap and only matters when entries
// are actually accumulating.
const baselineSweepThreshold = 1024

// attemptBaselineStore remembers, per request, the shape of the request as it entered the
// upstream chain on the FIRST attempt.
//
// Envoy hands each retry the request as the PREVIOUS attempt left it — both probes measured
// this, a naive prefix rewrite producing "/ctx-2/ctx-1/chat/completions". Resetting to the first
// attempt's shape is what stops a derived value compounding on every retry (FR-038, FR-038a).
//
// Held server-side rather than round-tripped through Envoy's dynamic metadata. The metadata
// route would rest on an assumption never measured — that an UPSTREAM ext_proc's metadata write
// survives into the next attempt — whereas process memory simply does. Agent Router keeps the
// post-downstream request in its own memory for the same reason.
type attemptBaselineStore struct {
	mu      sync.Mutex
	entries map[string]baselineEntry
	// now is injectable so tests can drive expiry without sleeping.
	now func() time.Time
}

type baselineEntry struct {
	baseline requestBaseline
	expires  time.Time

	// servingCluster is the cluster of the LAST attempt that reached the upstream position.
	//
	// LAST write wins, where the baseline above is FIRST write wins, and the asymmetry is the
	// point: the baseline is attempt 1's shape, while the serving cluster is whichever attempt
	// ended up answering. Envoy stops retrying once an attempt is committed, so the last one
	// recorded is the one whose response the client receives (FR-037h).
	//
	// Recorded rather than inferred. The downstream response carries x-envoy-attempt-count, a
	// number, and indexing the published ranking by it is unsafe: Probe G measured Envoy
	// substituting the configured group at a POSITION when a name does not resolve, so the
	// index can be right about position and wrong about target, silently.
	servingCluster string
}

func newAttemptBaselineStore() *attemptBaselineStore {
	return &attemptBaselineStore{
		entries: make(map[string]baselineEntry),
		now:     time.Now,
	}
}

// Remember records a request's baseline if one is not already held.
//
// First write wins: the FIRST attempt's shape is the baseline by definition, so a later attempt
// must never overwrite it with its own already-rewritten state. That is the whole point, and
// getting it backwards would silently restore the compounding this store exists to prevent.
func (s *attemptBaselineStore) Remember(requestID string, baseline requestBaseline) {
	if requestID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.entries[requestID]; ok && existing.expires.After(s.now()) {
		return
	}
	if len(s.entries) >= baselineSweepThreshold {
		s.sweepLocked()
	}
	s.entries[requestID] = baselineEntry{baseline: baseline, expires: s.now().Add(baselineTTL)}
}

// RememberTouchedHeaders merges the headers a per-attempt chain changed into this request's
// baseline, keeping the FIRST value recorded for each name.
//
// Separate from Remember because the two are written at different moments: the request line is
// known before the chain runs, the touched headers only after it has run. First-touch-wins for
// the same reason Remember is first-write-wins — the earliest attempt to touch a header is the
// one holding its post-downstream value, and a later attempt would record its own predecessor's
// leftover instead.
//
// A no-op when the request has no entry: the entry is written by the same attempt that would
// call this, so its absence means the request ID is empty or the entry expired mid-request, and
// inventing one here would record a polluted value as if it were the baseline.
func (s *attemptBaselineStore) RememberTouchedHeaders(requestID string, touched map[string]headerBaseline) {
	if requestID == "" || len(touched) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[requestID]
	if !ok || !entry.expires.After(s.now()) {
		return
	}
	if entry.baseline.Headers == nil {
		entry.baseline.Headers = make(map[string]headerBaseline, len(touched))
	}
	for name, base := range touched {
		if _, seen := entry.baseline.Headers[name]; seen {
			continue
		}
		entry.baseline.Headers[name] = base
	}
	s.entries[requestID] = entry
}

// Lookup returns the baseline recorded by this request's first attempt. ok=false means this IS
// the first attempt (or the entry has expired, which is treated the same way: the attempt
// becomes its own baseline rather than failing).
func (s *attemptBaselineStore) Lookup(requestID string) (requestBaseline, bool) {
	if requestID == "" {
		return requestBaseline{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[requestID]
	if !ok || !entry.expires.After(s.now()) {
		return requestBaseline{}, false
	}
	return entry.baseline, true
}

// Forget drops a request's entry once nothing can read it again.
//
// Called from the downstream stream's teardown in Process, which is the last point at which
// this entry is reachable: every reader lives inside that stream — the per-attempt dispatch
// during the request, and all five callers of servingUpstreamChain during the response (three
// unwind phases, the body-delivery gate, the streaming-capability gate). From the moment the
// stream ends the entry is garbage, rather than baselineTTL later.
//
// Still best-effort, and the TTL remains the correctness guarantee: a stream that dies before
// its teardown runs leaves an entry behind, and expiry is what reclaims it. An early delete
// would surface as the missing-baseline warning on a retry (upstream_dispatch.go), which is the
// diagnostic that exists for exactly this.
//
// Unconditional, unlike the correlation store's Complete. A correlation entry must outlive the
// stream because its access-log entry is still to come; nothing arrives for a baseline after
// the stream ends, so holding one back buys nothing.
func (s *attemptBaselineStore) Forget(requestID string) {
	if requestID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, requestID)
}

func (s *attemptBaselineStore) sweepLocked() {
	now := s.now()
	for id, entry := range s.entries {
		if !entry.expires.After(now) {
			delete(s.entries, id)
		}
	}
}

// RememberServingCluster records the cluster of the attempt currently running, overwriting any
// earlier one.
//
// Unlike Remember, LAST write wins: each attempt supersedes the previous, so when the retries
// stop the stored value is the attempt that served. A no-op when the request has no entry, which
// means the request id is empty or the entry expired — the downstream phase then finds nothing
// and unwinds no chain, which is the same behaviour as before this existed.
func (s *attemptBaselineStore) RememberServingCluster(requestID, cluster string) {
	if requestID == "" || cluster == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[requestID]
	if !ok || !entry.expires.After(s.now()) {
		return
	}
	entry.servingCluster = cluster
	// Each attempt RENEWS the lease. The expiry was set once, at the first attempt, and never
	// extended — so a request whose attempts span the TTL lost its entry while it was still in
	// flight, and the response unwind then found no serving cluster and silently ran nothing,
	// delivering a cross-vendor body untranslated. The TTL exists to reclaim entries for
	// requests that never finish, not to bound a request that is still going.
	entry.expires = s.now().Add(baselineTTL)
	s.entries[requestID] = entry
}

// ServingCluster returns the cluster of the last attempt that reached the upstream position.
//
// ok=false means no attempt was recorded for this request: it never reached the upstream
// position at all (no per-attempt chain, so nothing to unwind), or the entry expired.
func (s *attemptBaselineStore) ServingCluster(requestID string) (string, bool) {
	if requestID == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[requestID]
	if !ok || !entry.expires.After(s.now()) || entry.servingCluster == "" {
		return "", false
	}
	return entry.servingCluster, true
}

// AttemptKeyMetadataField carries the attempt key to the upstream position, inside the engine's
// own dynamic-metadata namespace. Dynamic metadata written by the downstream request phase is
// forwarded to the upstream ext_proc stream — measured — so no header is added and nothing
// reaches the provider.
const AttemptKeyMetadataField = "attempt_key"

// attemptKeySeq makes every attempt key unique within this process.
var attemptKeySeq atomic.Uint64

// newAttemptKey returns a collision-free key for one client request's attempt stores.
//
// Deliberately not the request id. Envoy preserves a client-supplied x-request-id in this
// configuration — measured directly, and without needing an internal-looking x-forwarded-for —
// so the id is caller-controlled and two concurrent requests can share one. The analytics
// correlation store already refuses the request id as a key for exactly this reason; this is the
// same refusal applied to the attempt stores, which the response unwind reads.
func newAttemptKey() string {
	return "ak-" + strconv.FormatUint(attemptKeySeq.Add(1), 36)
}
