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
//	store := statetest.NewTestStore(statetest.WithError("KV.Set", state.ErrEvictionLimit))
//	p, _ := GetPolicy(policy.PolicyMetadata{State: store}, params)
package statetest

import (
	"context"
	"fmt"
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
	"Objects.Get":       true,
	"Objects.Set":       true,
	"Objects.Delete":    true,
	"Objects.GetOrLoad": true,
	"KV.Get":            true,
	"KV.Set":            true,
	"KV.Delete":         true,
	"KV.SetIfAbsent":    true,
	"Counters.IncrBy":   true,
	"Counters.Get":      true,
}

// Option configures a test store.
type Option func(*options)

type options struct {
	errs          map[string]error
	loaderTimeout time.Duration
}

// withLoaderTimeout shortens the loader timeout, so this package's tests can check
// ErrLoadTimeout without waiting for the default.
func withLoaderTimeout(d time.Duration) Option {
	return func(o *options) { o.loaderTimeout = d }
}

// WithError makes every call to the named operation return err, so a policy can test
// how it handles errors the test store never produces on its own, such as
// state.ErrFull, state.ErrEvictionLimit or state.ErrUnavailable. op names one method
// of one interface, so a test can fail KV().Get without failing Objects().Get:
// "Objects.Get", "Objects.Set", "Objects.Delete", "Objects.GetOrLoad", "KV.Get",
// "KV.Set", "KV.Delete", "KV.SetIfAbsent", "Counters.IncrBy" or "Counters.Get". It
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
// counters, and an object cache with coalesced GetOrLoad. It has no shards, quotas,
// eviction, Redis or metrics, so it never returns state.ErrFull or
// state.ErrEvictionLimit by itself. Every shared state is granted read-write, and
// Degraded is always false. It follows the real store's copy rules: KV Set and
// SetIfAbsent keep their own copy, KV Get returns a copy, and the object cache
// returns the stored object itself. It validates keys and value sizes as the real
// store does, and applies the Policy Engine's default limits: a TTL <= 0 means 1
// hour, a TTL above 24 hours is clamped to 24 hours, a value above 64 KB returns
// state.ErrValueTooLarge, and a loader that runs past 5 seconds gives
// state.ErrLoadTimeout. Expired entries are removed when they are next read or
// written.
func NewTestStore(opts ...Option) state.Store {
	o := options{errs: make(map[string]error), loaderTimeout: defaultLoaderTimeout}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	s := &store{errs: o.errs, loaderTimeout: o.loaderTimeout, shared: make(map[string]*testState)}
	s.private = newTestState(s)
	return s
}

// store is the test store. One mutex guards every state; a loader runs without it.
type store struct {
	errs          map[string]error // read-only after NewTestStore
	loaderTimeout time.Duration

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

func (s *store) Degraded() bool { return false }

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

type counterEntry struct {
	total   int64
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
func (t *testState) KV() state.KeyValue         { return (*keyValue)(t) }
func (t *testState) Counters() state.Counters   { return (*counters)(t) }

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

// expiry returns when an entry written now with opts expires: a TTL <= 0 gets
// defaultTTL, one above maxTTL is clamped, then a random 0..jitter is added.
func expiry(opts []state.EntryOption) time.Time {
	o := state.ResolveOptions(opts...)
	ttl := o.TTL
	if ttl <= 0 {
		ttl = defaultTTL
	}
	ttl = min(ttl, maxTTL)
	if o.Jitter > 0 {
		ttl += rand.N(o.Jitter + 1)
	}
	return time.Now().Add(ttl)
}

func live(expires time.Time) bool { return time.Now().Before(expires) }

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
	if !live(e.expires) {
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
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	c.objects[k] = objEntry{value: value, expires: expiry(opts)}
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
		if live(e.expires) {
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
			opts = append(opts[:len(opts):len(opts)], state.WithTTL(r.ttl))
		}
		c.objects[k] = objEntry{value: r.val, expires: expiry(opts)}
	}
	delete(c.loads, k)
	c.s.mu.Unlock()
	close(ld.done)
}

// keyValue is a testState's state.KeyValue.
type keyValue testState

func (kv *keyValue) Get(_ context.Context, key state.Key) ([]byte, bool, error) {
	if err := kv.s.injected("KV.Get"); err != nil {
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
	if !live(e.expires) {
		delete(kv.kv, k)
		return nil, false, nil
	}
	return append([]byte{}, e.value...), true, nil
}

func (kv *keyValue) Set(_ context.Context, key state.Key, value []byte, opts ...state.EntryOption) error {
	if err := kv.s.injected("KV.Set"); err != nil {
		return err
	}
	_, err := kv.write(key, value, opts, false)
	return err
}

func (kv *keyValue) Delete(_ context.Context, key state.Key) error {
	if err := kv.s.injected("KV.Delete"); err != nil {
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
	if err := kv.s.injected("KV.SetIfAbsent"); err != nil {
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
	kv.s.mu.Lock()
	defer kv.s.mu.Unlock()
	if onlyIfAbsent {
		if e, ok := kv.kv[k]; ok && live(e.expires) {
			return false, nil
		}
	}
	kv.kv[k] = kvEntry{value: append([]byte{}, value...), expires: expiry(opts)}
	return true, nil
}

// counters is a testState's state.Counters. Strict and Batched behave the same.
type counters testState

// windowKey returns the counter's key for the window of size w that contains now,
// aligned with time.Truncate as the real store aligns it.
func windowKey(key state.Key, w state.Window, now time.Time) (string, time.Time, error) {
	k, err := encode(key)
	if err != nil {
		return "", time.Time{}, err
	}
	if w.Size <= 0 {
		return "", time.Time{}, fmt.Errorf("%w: the counter window must be positive", state.ErrInvalidKey)
	}
	start := now.Truncate(w.Size)
	return k + "\x00" + strconv.FormatInt(start.UnixNano(), 10), start, nil
}

func (c *counters) IncrBy(_ context.Context, key state.Key, w state.Window, n int64, _ state.Consistency) (int64, error) {
	if err := c.s.injected("Counters.IncrBy"); err != nil {
		return 0, err
	}
	now := time.Now()
	k, start, err := windowKey(key, w, now)
	if err != nil {
		return 0, err
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	e, ok := c.counters[k]
	if !ok || !now.Before(e.expires) {
		// A counter lives until its window ends plus a random 0 to 5 seconds,
		// whatever maxTTL is.
		e = counterEntry{expires: start.Add(w.Size + rand.N(counterGrace+1))}
	}
	e.total += n
	c.counters[k] = e
	return e.total, nil
}

func (c *counters) Get(_ context.Context, key state.Key, w state.Window, _ state.Consistency) (int64, error) {
	if err := c.s.injected("Counters.Get"); err != nil {
		return 0, err
	}
	now := time.Now()
	k, _, err := windowKey(key, w, now)
	if err != nil {
		return 0, err
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	e, ok := c.counters[k]
	if !ok {
		return 0, nil
	}
	if !now.Before(e.expires) {
		delete(c.counters, k)
		return 0, nil
	}
	return e.total, nil
}
