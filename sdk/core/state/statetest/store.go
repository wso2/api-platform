/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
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
 *
 */

// Package statetest provides an in-memory state.Store for policy unit tests, so a
// policy can be tested without a running Policy Engine or Redis (SC-013). It imports
// only the standard library and the state package.
//
//	store := statetest.NewTestStore(statetest.WithError("KeyValue.Set", state.ErrEvictionLimit))
//	p, _ := GetPolicy(policy.PolicyMetadata{State: store}, params)
package statetest

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wso2/api-platform/sdk/core/state"
)

// The limits the test store applies, which are the Policy Engine's defaults.
const (
	// defaultTTL applies to a key-value or object entry written with a TTL <= 0.
	defaultTTL = time.Hour
	// maxTTL is the most time-to-live an entry gets; a longer TTL is clamped to it.
	maxTTL = 24 * time.Hour
	// maxValueBytes is the largest key-value value; a larger one returns
	// state.ErrValueTooLarge.
	maxValueBytes = 64 << 10
	// defaultLoaderTimeout bounds a GetOrLoad loader; one that runs longer gives
	// every waiter state.ErrLoadTimeout.
	defaultLoaderTimeout = 5 * time.Second
	// counterGrace is the most random time a counter outlives its window.
	counterGrace = 5 * time.Second
)

// operations are the names WithError accepts: one method of one interface each.
var operations = map[string]bool{
	"Objects.Get":                 true,
	"Objects.Set":                 true,
	"Objects.Delete":              true,
	"Objects.GetOrLoad":           true,
	"KeyValue.Get":                true,
	"KeyValue.Set":                true,
	"KeyValue.Delete":             true,
	"KeyValue.SetIfAbsent":        true,
	"Counters.IncrBy":             true,
	"Counters.Get":                true,
	"Counters.IncrByIfBelow":      true,
	"Counters.Reset":              true,
	"FloatCounters.IncrBy":        true,
	"FloatCounters.Get":           true,
	"FloatCounters.IncrByIfBelow": true,
	"FloatCounters.Reset":         true,
}

// Option configures a test store.
type Option func(*options)

type options struct {
	errs          map[string]error
	loaderTimeout time.Duration
	now           func() time.Time
	noExpiry      bool
}

// EnableNoExpiry makes the test store allow entries without expiry, as the Policy
// Engine does when the operator sets enable_no_expiry. Then a key-value or object
// entry written with state.NoExpiry, or loaded by a loader that returns it, never
// expires, and a state.Lifetime() counter never resets. Without it, the store
// resolves state.NoExpiry as the Policy Engine's default does: the entry gets the
// maximum TTL of 24 hours, plus the jitter asked for, and a lifetime counter lives 24
// hours plus a random 0 to 5 seconds from its first increment, then starts again from
// zero.
func EnableNoExpiry() Option {
	return func(o *options) { o.noExpiry = true }
}

// withLoaderTimeout shortens the loader timeout, so this package's tests can check
// ErrLoadTimeout without waiting for the default.
func withLoaderTimeout(d time.Duration) Option {
	return func(o *options) { o.loaderTimeout = d }
}

// withClock makes the store read the time from now, so this package's tests can move
// a counter across a window boundary.
func withClock(now func() time.Time) Option {
	return func(o *options) { o.now = now }
}

// WithError makes every call to the named operation return err, so a policy can test
// how it handles errors the test store never produces on its own, such as
// state.ErrFull, state.ErrEvictionLimit or state.ErrUnavailable. op names one method
// of one interface, so a test can fail KeyValue().Get without failing Objects().Get:
// "Objects.Get", "Objects.Set", "Objects.Delete", "Objects.GetOrLoad",
// "KeyValue.Get", "KeyValue.Set", "KeyValue.Delete", "KeyValue.SetIfAbsent",
// "Counters.IncrBy", "Counters.Get", "Counters.IncrByIfBelow", "Counters.Reset",
// "FloatCounters.IncrBy", "FloatCounters.Get", "FloatCounters.IncrByIfBelow" or
// "FloatCounters.Reset". It
// applies in every state of the store. NewTestStore panics on any other name, so a
// typo fails the test instead of injecting nothing. A later WithError for the same
// op replaces an earlier one, and a nil err removes it.
func WithError(op string, err error) Option {
	return func(o *options) {
		if !operations[op] {
			panic(fmt.Sprintf("statetest: WithError: unknown operation %q", op))
		}
		if err == nil {
			delete(o.errs, op)
			return
		}
		o.errs[op] = err
	}
}

// NewTestStore returns an in-memory store: key-value with TTL and set-if-absent,
// whole-amount and float counters, and an object cache with coalesced GetOrLoad. It has no shards, quotas,
// eviction, Redis or metrics, so it never returns state.ErrFull or
// state.ErrEvictionLimit by itself. Every shared state is granted read-write. It
// follows the real store's copy rules: KeyValue Set and SetIfAbsent keep their own
// copy, KeyValue Get returns a copy, and the object cache returns the stored object
// itself. It validates keys and value sizes as the real
// store does, and applies the Policy Engine's default limits: a TTL <= 0 means 1
// hour, a TTL above 24 hours is clamped to 24 hours, a value above 64 KB returns
// state.ErrValueTooLarge, and a loader that runs past 5 seconds gives
// state.ErrLoadTimeout. state.NoExpiry gets the maximum TTL unless EnableNoExpiry is
// passed. Counters follow the real store's window, identity and amount rules, through
// state.Window's Validate, Identity and Bounds; Strict and Batched behave the same.
// Expired entries are removed when they are next read or written.
func NewTestStore(opts ...Option) state.Store {
	o := options{errs: make(map[string]error), loaderTimeout: defaultLoaderTimeout, now: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	s := &store{errs: o.errs, loaderTimeout: o.loaderTimeout, now: o.now, noExpiry: o.noExpiry, shared: make(map[string]*testState)}
	s.private = newTestState(s)
	return s
}

// store is the test store. One mutex guards every state; a loader runs without it.
type store struct {
	errs          map[string]error // read-only after NewTestStore
	loaderTimeout time.Duration
	now           func() time.Time
	noExpiry      bool // EnableNoExpiry

	mu      sync.Mutex
	private *testState
	shared  map[string]*testState
}

func (s *store) Private() state.State { return s.private }

// Shared returns the named shared state, creating it on first use. The test store
// grants every shared state read-write.
func (s *store) Shared(name string) (state.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.shared[name]
	if st == nil {
		st = newTestState(s)
		s.shared[name] = st
	}
	return st, nil
}

// injected returns the error WithError set for op, if any.
func (s *store) injected(op string) error { return s.errs[op] }

type kvEntry struct {
	value   []byte
	expires time.Time
}

type objEntry struct {
	value   any
	expires time.Time
}

// counterEntry is one counter's window. A whole-amount counter uses total and a float
// counter ftotal; the amount kind is part of the map key, so one entry never holds
// both.
type counterEntry struct {
	total   int64
	ftotal  float64
	expires time.Time
}

// load is one in-flight GetOrLoad. done is closed once val and err are set.
type load struct {
	done chan struct{}
	val  any
	err  error
}

// testState is one state: the private state or one shared state. Its maps are
// guarded by the store's mutex.
type testState struct {
	s        *store
	kv       map[string]kvEntry
	objects  map[string]objEntry
	counters map[string]counterEntry
	loads    map[string]*load
}

func newTestState(s *store) *testState {
	return &testState{
		s:        s,
		kv:       make(map[string]kvEntry),
		objects:  make(map[string]objEntry),
		counters: make(map[string]counterEntry),
		loads:    make(map[string]*load),
	}
}

func (t *testState) Objects() state.ObjectCache { return (*objectCache)(t) }
func (t *testState) KeyValue() state.KeyValue   { return (*keyValue)(t) }
func (t *testState) Counters() state.Counters   { return (*counters)(t) }
func (t *testState) FloatCounters() state.FloatCounters {
	return (*floatCounters)(t)
}

// encode validates key and returns a map key that keeps its parts apart: each part
// is length-prefixed, so no two different keys share an encoding.
func encode(key state.Key) (string, error) {
	if err := key.Validate(); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, p := range key.Parts() {
		b.WriteString(strconv.Itoa(len(p)))
		b.WriteByte(':')
		b.WriteString(p)
	}
	return b.String(), nil
}

// expiry returns when an entry written now with the resolved options o expires: a
// TTL <= 0 gets defaultTTL, one above maxTTL is clamped, then a random 0..jitter is
// added. state.NoExpiry, with EnableNoExpiry, gets the zero time, which means never,
// and no jitter. Callers resolve the options before taking s.mu, since an option is
// the policy's own code and may call the store.
func (s *store) expiry(o state.EntryOptions) time.Time {
	if o.TTL == state.NoExpiry && s.noExpiry {
		return time.Time{}
	}
	ttl := o.TTL
	if ttl <= 0 {
		ttl = defaultTTL
	}
	ttl = min(ttl, maxTTL)
	if o.Jitter > 0 {
		ttl += rand.N(o.Jitter + 1)
	}
	return s.now().Add(ttl)
}

// live reports whether an entry that expires at expires is still there. The zero time
// is an entry without expiry.
func (s *store) live(expires time.Time) bool { return alive(s.now(), expires) }

// alive reports whether an entry that expires at expires is still there at now.
func alive(now, expires time.Time) bool { return expires.IsZero() || now.Before(expires) }

// objectCache is a testState's state.ObjectCache.
type objectCache testState

func (c *objectCache) Get(_ context.Context, key state.Key) (any, bool, error) {
	if err := c.s.injected("Objects.Get"); err != nil {
		return nil, false, err
	}
	k, err := encode(key)
	if err != nil {
		return nil, false, err
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	e, ok := c.objects[k]
	if !ok {
		return nil, false, nil
	}
	if !c.s.live(e.expires) {
		delete(c.objects, k)
		return nil, false, nil
	}
	return e.value, true, nil
}

func (c *objectCache) Set(_ context.Context, key state.Key, value any, opts ...state.EntryOption) error {
	if err := c.s.injected("Objects.Set"); err != nil {
		return err
	}
	k, err := encode(key)
	if err != nil {
		return err
	}
	o := state.ResolveOptions(opts...)
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	c.objects[k] = objEntry{value: value, expires: c.s.expiry(o)}
	return nil
}

func (c *objectCache) Delete(_ context.Context, key state.Key) error {
	if err := c.s.injected("Objects.Delete"); err != nil {
		return err
	}
	k, err := encode(key)
	if err != nil {
		return err
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	delete(c.objects, k)
	return nil
}

// GetOrLoad returns the cached object, or runs load once for every concurrent caller
// that misses the same key. load runs in its own goroutine with its own context,
// bounded by the loader timeout, so a caller whose ctx ends stops waiting without
// cancelling the load for the others. A loader error is returned to every waiter; a
// timeout is state.ErrLoadTimeout and a panic state.ErrLoaderPanic. None of them
// caches anything.
func (c *objectCache) GetOrLoad(ctx context.Context, key state.Key, fn state.Loader, opts ...state.EntryOption) (any, error) {
	if err := c.s.injected("Objects.GetOrLoad"); err != nil {
		return nil, err
	}
	k, err := encode(key)
	if err != nil {
		return nil, err
	}
	c.s.mu.Lock()
	if e, ok := c.objects[k]; ok {
		if c.s.live(e.expires) {
			c.s.mu.Unlock()
			return e.value, nil
		}
		delete(c.objects, k)
	}
	ld := c.loads[k]
	if ld == nil {
		ld = &load{done: make(chan struct{})}
		c.loads[k] = ld
		go c.run(k, ld, fn, opts)
	}
	c.s.mu.Unlock()

	select {
	case <-ld.done:
		return ld.val, ld.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type loadResult struct {
	val      any
	ttl      time.Duration
	err      error
	panicked bool
}

// run runs one load and releases its waiters. The loader runs in a goroutine of its
// own, so one that ignores its context can't hold the waiters past the loader timeout.
func (c *objectCache) run(k string, ld *load, fn state.Loader, opts []state.EntryOption) {
	ctx, cancel := context.WithTimeout(context.Background(), c.s.loaderTimeout)
	defer cancel()
	o := state.ResolveOptions(opts...)

	results := make(chan loadResult, 1)
	go func() {
		defer func() {
			if recover() != nil {
				results <- loadResult{panicked: true}
			}
		}()
		v, ttl, err := fn(ctx)
		results <- loadResult{val: v, ttl: ttl, err: err}
	}()

	var r loadResult
	timedOut := false
	select {
	case r = <-results:
		// When the result and the deadline are ready together, select picks either,
		// so a result that arrives once the deadline has passed is a timeout too: it
		// reaches no waiter and is not cached.
		timedOut = ctx.Err() != nil
	case <-ctx.Done():
		timedOut = true
	}

	c.s.mu.Lock()
	switch {
	case timedOut:
		ld.err = state.ErrLoadTimeout
	case r.panicked:
		ld.err = state.ErrLoaderPanic
	case r.err != nil:
		ld.err = r.err
	default:
		ld.val = r.val
		if r.ttl != 0 {
			o.TTL = r.ttl
		}
		c.objects[k] = objEntry{value: r.val, expires: c.s.expiry(o)}
	}
	delete(c.loads, k)
	c.s.mu.Unlock()
	close(ld.done)
}

// keyValue is a testState's state.KeyValue.
type keyValue testState

func (kv *keyValue) Get(_ context.Context, key state.Key) ([]byte, bool, error) {
	if err := kv.s.injected("KeyValue.Get"); err != nil {
		return nil, false, err
	}
	k, err := encode(key)
	if err != nil {
		return nil, false, err
	}
	kv.s.mu.Lock()
	defer kv.s.mu.Unlock()
	e, ok := kv.kv[k]
	if !ok {
		return nil, false, nil
	}
	if !kv.s.live(e.expires) {
		delete(kv.kv, k)
		return nil, false, nil
	}
	return append([]byte{}, e.value...), true, nil
}

func (kv *keyValue) Set(_ context.Context, key state.Key, value []byte, opts ...state.EntryOption) error {
	if err := kv.s.injected("KeyValue.Set"); err != nil {
		return err
	}
	_, err := kv.write(key, value, opts, false)
	return err
}

func (kv *keyValue) Delete(_ context.Context, key state.Key) error {
	if err := kv.s.injected("KeyValue.Delete"); err != nil {
		return err
	}
	k, err := encode(key)
	if err != nil {
		return err
	}
	kv.s.mu.Lock()
	defer kv.s.mu.Unlock()
	delete(kv.kv, k)
	return nil
}

func (kv *keyValue) SetIfAbsent(_ context.Context, key state.Key, value []byte, opts ...state.EntryOption) (bool, error) {
	if err := kv.s.injected("KeyValue.SetIfAbsent"); err != nil {
		return false, err
	}
	return kv.write(key, value, opts, true)
}

// write stores a copy of value, so the caller may change its slice afterwards.
func (kv *keyValue) write(key state.Key, value []byte, opts []state.EntryOption, onlyIfAbsent bool) (bool, error) {
	k, err := encode(key)
	if err != nil {
		return false, err
	}
	if len(value) > maxValueBytes {
		return false, state.ErrValueTooLarge
	}
	o := state.ResolveOptions(opts...)
	kv.s.mu.Lock()
	defer kv.s.mu.Unlock()
	if onlyIfAbsent {
		if e, ok := kv.kv[k]; ok && kv.s.live(e.expires) {
			return false, nil
		}
	}
	kv.kv[k] = kvEntry{value: append([]byte{}, value...), expires: kv.s.expiry(o)}
	return true, nil
}

// Amount kinds, as in a counter's key part (data-model.md, Counter identity).
const (
	amountWhole = 'i'
	amountFloat = 'f'
)

// slot is one counter's window: its map key, and when the entry for it expires.
type slot struct {
	key     string
	expires time.Time
}

// counterSlot validates key and w and returns the slot of the window that contains
// now. The map key follows the real store's layout: the key, a NUL byte, the amount
// kind, w.Identity(), ':' and the window start, so a counter is told apart by its key,
// window and amount kind, and never shares a map key with another counter. The rules
// are state.Window's, never the test store's own. A lifetime window's start is the
// Unix epoch, so its counter has one map key whatever the time.
func (s *store) counterSlot(key state.Key, w state.Window, amount byte, now time.Time) (slot, error) {
	k, err := encode(key)
	if err != nil {
		return slot{}, err
	}
	if err := w.Validate(); err != nil {
		return slot{}, err
	}
	start, end := w.Bounds(now)
	// A counter lives until its window ends plus a random 0 to 5 seconds, whatever
	// maxTTL is. A lifetime window has no end: its counter never expires with
	// EnableNoExpiry, and otherwise lives maxTTL plus the same grace from its first
	// increment, since entry keeps the expiry of the slot that created it.
	var expires time.Time
	switch {
	case !end.IsZero():
		expires = end.Add(rand.N(counterGrace + 1))
	case !s.noExpiry:
		expires = now.Add(maxTTL + rand.N(counterGrace+1))
	}
	return slot{
		key:     k + "\x00" + string(amount) + w.Identity() + ":" + strconv.FormatInt(start.UnixNano(), 10),
		expires: expires,
	}, nil
}

// entry returns the live counter for sl, or a new one when there is none. The caller
// holds the store's mutex and stores the entry back if it changes it.
func (t *testState) entry(sl slot, now time.Time) counterEntry {
	e, ok := t.counters[sl.key]
	if !ok || !alive(now, e.expires) {
		return counterEntry{expires: sl.expires}
	}
	return e
}

// read returns the live counter for the window of w that contains now, or a zero
// entry when there is none, removing it when it has expired.
func (t *testState) read(op string, key state.Key, w state.Window, amount byte) (counterEntry, error) {
	if err := t.s.injected(op); err != nil {
		return counterEntry{}, err
	}
	now := t.s.now()
	sl, err := t.s.counterSlot(key, w, amount, now)
	if err != nil {
		return counterEntry{}, err
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	e, ok := t.counters[sl.key]
	if ok && !alive(now, e.expires) {
		delete(t.counters, sl.key)
		return counterEntry{}, nil
	}
	return e, nil
}

// update runs change on the counter for the window of w that contains now, under the
// store's mutex, and stores the result when change reports that it changed it.
func (t *testState) update(op string, key state.Key, w state.Window, amount byte, change func(e *counterEntry) (bool, error)) (counterEntry, error) {
	if err := t.s.injected(op); err != nil {
		return counterEntry{}, err
	}
	now := t.s.now()
	sl, err := t.s.counterSlot(key, w, amount, now)
	if err != nil {
		return counterEntry{}, err
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	e := t.entry(sl, now)
	changed, err := change(&e)
	if err != nil {
		return counterEntry{}, err
	}
	if changed {
		t.counters[sl.key] = e
	}
	return e, nil
}

// reset removes the counter for the window of w that contains now.
func (t *testState) reset(op string, key state.Key, w state.Window, amount byte) error {
	if err := t.s.injected(op); err != nil {
		return err
	}
	sl, err := t.s.counterSlot(key, w, amount, t.s.now())
	if err != nil {
		return err
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	delete(t.counters, sl.key)
	return nil
}

// addInt returns a + b, or false when the sum is outside the int64 range.
func addInt(a, b int64) (int64, bool) {
	sum := a + b
	if (b > 0 && sum < a) || (b < 0 && sum > a) {
		return 0, false
	}
	return sum, true
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// counters is a testState's state.Counters. Strict and Batched behave the same.
type counters testState

func (c *counters) IncrBy(_ context.Context, key state.Key, w state.Window, n int64, _ state.Consistency) (int64, error) {
	e, err := (*testState)(c).update("Counters.IncrBy", key, w, amountWhole, func(e *counterEntry) (bool, error) {
		sum, ok := addInt(e.total, n)
		if !ok {
			return false, state.ErrOverflow
		}
		e.total = sum
		return true, nil
	})
	return e.total, err
}

func (c *counters) Get(_ context.Context, key state.Key, w state.Window, _ state.Consistency) (int64, error) {
	e, err := (*testState)(c).read("Counters.Get", key, w, amountWhole)
	return e.total, err
}

func (c *counters) IncrByIfBelow(_ context.Context, key state.Key, w state.Window, n, limit int64) (int64, bool, error) {
	added := false
	e, err := (*testState)(c).update("Counters.IncrByIfBelow", key, w, amountWhole, func(e *counterEntry) (bool, error) {
		if n <= 0 {
			return false, fmt.Errorf("%w: the amount must be greater than zero", state.ErrInvalidAmount)
		}
		// A sum past the int64 range is past every limit.
		if sum, ok := addInt(e.total, n); ok && sum <= limit {
			e.total, added = sum, true
		}
		return added, nil
	})
	return e.total, added, err
}

func (c *counters) Reset(_ context.Context, key state.Key, w state.Window) error {
	return (*testState)(c).reset("Counters.Reset", key, w, amountWhole)
}

// floatCounters is a testState's state.FloatCounters. Strict and Batched behave the
// same.
type floatCounters testState

func (c *floatCounters) IncrBy(_ context.Context, key state.Key, w state.Window, n float64, _ state.Consistency) (float64, error) {
	e, err := (*testState)(c).update("FloatCounters.IncrBy", key, w, amountFloat, func(e *counterEntry) (bool, error) {
		if !finite(n) {
			return false, fmt.Errorf("%w: the amount must be a finite number", state.ErrInvalidAmount)
		}
		sum := e.ftotal + n
		if !finite(sum) {
			return false, fmt.Errorf("%w: the total would not be a finite number", state.ErrInvalidAmount)
		}
		e.ftotal = sum
		return true, nil
	})
	return e.ftotal, err
}

func (c *floatCounters) Get(_ context.Context, key state.Key, w state.Window, _ state.Consistency) (float64, error) {
	e, err := (*testState)(c).read("FloatCounters.Get", key, w, amountFloat)
	return e.ftotal, err
}

func (c *floatCounters) IncrByIfBelow(_ context.Context, key state.Key, w state.Window, n, limit float64) (float64, bool, error) {
	added := false
	e, err := (*testState)(c).update("FloatCounters.IncrByIfBelow", key, w, amountFloat, func(e *counterEntry) (bool, error) {
		if !finite(n) || n <= 0 || !finite(limit) {
			return false, fmt.Errorf("%w: the amount must be a finite number greater than zero and the limit finite", state.ErrInvalidAmount)
		}
		sum := e.ftotal + n
		if !finite(sum) {
			return false, fmt.Errorf("%w: the total would not be a finite number", state.ErrInvalidAmount)
		}
		if sum <= limit {
			e.ftotal, added = sum, true
		}
		return added, nil
	})
	return e.ftotal, added, err
}

func (c *floatCounters) Reset(_ context.Context, key state.Key, w state.Window) error {
	return (*testState)(c).reset("FloatCounters.Reset", key, w, amountFloat)
}
