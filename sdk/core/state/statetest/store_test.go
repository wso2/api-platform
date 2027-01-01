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

package statetest

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	_ "time/tzdata" // the tests resolve the same zones on every machine, as the Policy Engine does

	"github.com/wso2/api-platform/sdk/core/state"
)

// The SDK module has no third-party test dependencies, so these tests use the
// standard library only.

var ctx = context.Background()

func mustNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStoreSatisfiesTheInterfaces(t *testing.T) {
	s := NewTestStore()
	shared, err := s.Shared("model-health")
	mustNoErr(t, err)
	again, err := s.Shared("model-health")
	mustNoErr(t, err)
	if shared != again {
		t.Error("Shared returned a different state for the same name")
	}
}

func TestKVRoundTripAndDelete(t *testing.T) {
	kv := NewTestStore().Private().KeyValue()
	key := state.NewKey("api-1", "k")
	mustNoErr(t, kv.Set(ctx, key, []byte("v")))
	v, ok, err := kv.Get(ctx, key)
	mustNoErr(t, err)
	if !ok || string(v) != "v" {
		t.Fatalf("Get = %q, %v; want \"v\", true", v, ok)
	}
	mustNoErr(t, kv.Delete(ctx, key))
	mustNoErr(t, kv.Delete(ctx, key)) // deleting an absent key is not an error
	if _, ok, _ := kv.Get(ctx, key); ok {
		t.Error("the key is still there after Delete")
	}
}

// FR-005: the store keeps its own copy on Set and SetIfAbsent, and Get returns a
// copy (the buffer-change cases of T022).
func TestKVKeepsItsOwnCopies(t *testing.T) {
	kv := NewTestStore().Private().KeyValue()
	setKey, leaseKey := state.NewKey("set"), state.NewKey("lease")

	buf := []byte("original")
	mustNoErr(t, kv.Set(ctx, setKey, buf))
	for i := range buf {
		buf[i] = 'x'
	}
	lease := []byte("original")
	written, err := kv.SetIfAbsent(ctx, leaseKey, lease)
	mustNoErr(t, err)
	if !written {
		t.Fatal("SetIfAbsent on an absent key did not write")
	}
	for i := range lease {
		lease[i] = 'x'
	}

	for _, key := range []state.Key{setKey, leaseKey} {
		got, ok, err := kv.Get(ctx, key)
		mustNoErr(t, err)
		if !ok || string(got) != "original" {
			t.Fatalf("Get = %q after the caller changed its buffer, want \"original\"", got)
		}
		for i := range got {
			got[i] = 'y'
		}
		again, _, _ := kv.Get(ctx, key)
		if string(again) != "original" {
			t.Fatalf("Get = %q after the caller changed a returned slice, want \"original\"", again)
		}
	}
}

func TestSetIfAbsentWritesOnce(t *testing.T) {
	kv := NewTestStore().Private().KeyValue()
	key := state.NewKey("lease")
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w, err := kv.SetIfAbsent(ctx, key, []byte("owner"))
			if err == nil && w {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d callers wrote, want exactly 1", wins.Load())
	}
}

func TestTTLExpiresEntries(t *testing.T) {
	st := NewTestStore().Private()
	key := state.NewKey("short")
	mustNoErr(t, st.KeyValue().Set(ctx, key, []byte("v"), state.WithTTL(20*time.Millisecond)))
	mustNoErr(t, st.Objects().Set(ctx, key, 1, state.WithTTL(20*time.Millisecond)))
	written, err := st.KeyValue().SetIfAbsent(ctx, state.NewKey("lease"), []byte("a"), state.WithTTL(20*time.Millisecond))
	mustNoErr(t, err)
	if !written {
		t.Fatal("SetIfAbsent did not write")
	}
	time.Sleep(40 * time.Millisecond)
	if _, ok, _ := st.KeyValue().Get(ctx, key); ok {
		t.Error("the key-value entry outlived its TTL")
	}
	if _, ok, _ := st.Objects().Get(ctx, key); ok {
		t.Error("the object outlived its TTL")
	}
	written, err = st.KeyValue().SetIfAbsent(ctx, state.NewKey("lease"), []byte("b"))
	mustNoErr(t, err)
	if !written {
		t.Error("SetIfAbsent did not write over an expired lease")
	}
}

func TestValueTooLarge(t *testing.T) {
	kv := NewTestStore().Private().KeyValue()
	key := state.NewKey("big")
	if err := kv.Set(ctx, key, make([]byte, 64<<10+1)); !errors.Is(err, state.ErrValueTooLarge) {
		t.Fatalf("Set of 64 KB + 1 = %v, want ErrValueTooLarge", err)
	}
	if _, err := kv.SetIfAbsent(ctx, key, make([]byte, 64<<10+1)); !errors.Is(err, state.ErrValueTooLarge) {
		t.Fatalf("SetIfAbsent of 64 KB + 1 = %v, want ErrValueTooLarge", err)
	}
	if _, ok, _ := kv.Get(ctx, key); ok {
		t.Error("a value that was too large was stored")
	}
	mustNoErr(t, kv.Set(ctx, key, make([]byte, 64<<10)))
}

func TestInvalidKeys(t *testing.T) {
	st := NewTestStore().Private()
	w := state.Window{Size: time.Minute}
	for _, key := range []state.Key{{}, state.NewKey(""), state.NewKey("a\nb"), state.NewKey(strings.Repeat("a", state.MaxKeyBytes+1))} {
		errs := []error{st.KeyValue().Set(ctx, key, nil), st.Objects().Set(ctx, key, 1)}
		_, _, err := st.KeyValue().Get(ctx, key)
		errs = append(errs, err)
		_, err = st.Counters().IncrBy(ctx, key, w, 1, state.Strict)
		errs = append(errs, err)
		_, err = st.Objects().GetOrLoad(ctx, key, func(context.Context) (any, time.Duration, error) {
			t.Error("the loader ran for an invalid key")
			return nil, 0, nil
		})
		errs = append(errs, err)
		for _, err := range errs {
			if !errors.Is(err, state.ErrInvalidKey) {
				t.Errorf("got %v, want ErrInvalidKey", err)
			}
		}
	}
	if _, err := st.Counters().IncrBy(ctx, state.NewKey("k"), state.Window{}, 1, state.Strict); !errors.Is(err, state.ErrInvalidWindow) {
		t.Errorf("IncrBy with a zero window = %v, want ErrInvalidWindow", err)
	}
}

// FR-008: different key parts never reach the same entry, and states are separate.
func TestKeysAndStatesAreKeptApart(t *testing.T) {
	s := NewTestStore()
	kv := s.Private().KeyValue()
	keys := []state.Key{state.NewKey("a", "b"), state.NewKey("ab"), state.NewKey("a:b"), state.NewKey("1:a1:b"), state.NewKey("a", "", "b")}
	for i, k := range keys {
		mustNoErr(t, kv.Set(ctx, k, []byte{byte(i)}))
	}
	for i, k := range keys {
		v, ok, _ := kv.Get(ctx, k)
		if !ok || !bytes.Equal(v, []byte{byte(i)}) {
			t.Errorf("key %v reached another key's entry", k.Parts())
		}
	}
	shared, err := s.Shared("other")
	mustNoErr(t, err)
	if _, ok, _ := shared.KeyValue().Get(ctx, keys[0]); ok {
		t.Error("a shared state read the private state's entry")
	}
}

// FR-004: the object cache returns the stored object itself.
func TestObjectsReturnTheSamePointer(t *testing.T) {
	objs := NewTestStore().Private().Objects()
	key := state.NewKey("obj")
	obj := &struct{ n int }{n: 1}
	mustNoErr(t, objs.Set(ctx, key, obj))
	got, ok, err := objs.Get(ctx, key)
	mustNoErr(t, err)
	if !ok || got != any(obj) {
		t.Fatalf("Get returned %p, want the stored pointer %p", got, obj)
	}
	loaded, err := objs.GetOrLoad(ctx, key, func(context.Context) (any, time.Duration, error) {
		t.Error("the loader ran for a cached key")
		return nil, 0, nil
	})
	mustNoErr(t, err)
	if loaded != any(obj) {
		t.Error("GetOrLoad did not return the cached pointer")
	}
	mustNoErr(t, objs.Delete(ctx, key))
	if _, ok, _ := objs.Get(ctx, key); ok {
		t.Error("the object is still there after Delete")
	}
}

// FR-003: concurrent misses share one load.
func TestGetOrLoadCoalesces(t *testing.T) {
	objs := NewTestStore().Private().Objects()
	key := state.NewKey("shared-miss")
	var calls atomic.Int32
	release := make(chan struct{})
	obj := &struct{}{}
	load := func(context.Context) (any, time.Duration, error) {
		calls.Add(1)
		<-release
		return obj, 0, nil
	}
	var wg sync.WaitGroup
	results := make(chan any, 100)
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := objs.GetOrLoad(ctx, key, load)
			if err != nil {
				t.Error(err)
			}
			results <- v
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	close(results)
	if calls.Load() != 1 {
		t.Fatalf("the loader ran %d times, want 1", calls.Load())
	}
	for v := range results {
		if v != any(obj) {
			t.Fatal("a waiter got a different object")
		}
	}
	if v, ok, _ := objs.Get(ctx, key); !ok || v != any(obj) {
		t.Error("the loaded object was not cached")
	}
}

func TestGetOrLoadErrorsCacheNothing(t *testing.T) {
	objs := NewTestStore().Private().Objects()
	boom := errors.New("boom")
	cases := map[string]struct {
		load state.Loader
		want error
	}{
		"error": {func(context.Context) (any, time.Duration, error) { return nil, 0, boom }, boom},
		"panic": {func(context.Context) (any, time.Duration, error) { panic("secret value") }, state.ErrLoaderPanic},
	}
	for name, c := range cases {
		key := state.NewKey(name)
		_, err := objs.GetOrLoad(ctx, key, c.load)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: the error carries the panic value", name)
		}
		if _, ok, _ := objs.Get(ctx, key); ok {
			t.Errorf("%s: something was cached", name)
		}
	}
}

// A loader that runs past the loader timeout gives every waiter ErrLoadTimeout and
// caches nothing; the next call loads again.
func TestGetOrLoadTimeout(t *testing.T) {
	objs := NewTestStore(withLoaderTimeout(20 * time.Millisecond)).Private().Objects()
	key := state.NewKey("stuck")
	var calls atomic.Int32
	stuck := func(ctx context.Context) (any, time.Duration, error) {
		calls.Add(1)
		<-ctx.Done()
		time.Sleep(10 * time.Millisecond) // ignores its context for a while, as a careless loader might
		return "late", 0, nil
	}

	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := objs.GetOrLoad(ctx, key, stuck)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, state.ErrLoadTimeout) {
			t.Errorf("a waiter got %v, want ErrLoadTimeout", err)
		}
	}
	// No exact count: a caller scheduled after the first load timed out starts a load
	// of its own, which times out too. TestGetOrLoadCoalesces checks coalescing.
	if calls.Load() == 0 {
		t.Error("the loader never ran")
	}

	time.Sleep(30 * time.Millisecond) // let the stuck loaders return their late values
	if _, ok, _ := objs.Get(ctx, key); ok {
		t.Fatal("a timed-out load cached its late value")
	}
	v, err := objs.GetOrLoad(ctx, key, func(context.Context) (any, time.Duration, error) { return "fresh", 0, nil })
	mustNoErr(t, err)
	if v != "fresh" {
		t.Errorf("the next GetOrLoad got %v, want a new load", v)
	}
}

// A loader that returns as soon as its deadline passes, with a value or with its
// context's error, has timed out: every waiter gets ErrLoadTimeout and nothing is
// cached, as in the real store.
func TestGetOrLoadResultAtTheDeadlineIsATimeout(t *testing.T) {
	objs := NewTestStore(withLoaderTimeout(time.Nanosecond)).Private().Objects()
	loaders := map[string]state.Loader{
		"value": func(ctx context.Context) (any, time.Duration, error) {
			<-ctx.Done()
			return "late", 0, nil
		},
		"context error": func(ctx context.Context) (any, time.Duration, error) {
			<-ctx.Done()
			return nil, 0, ctx.Err()
		},
	}
	i := 0
	for name, load := range loaders {
		for range 200 {
			i++
			key := state.NewKey(strconv.Itoa(i))
			if _, err := objs.GetOrLoad(ctx, key, load); !errors.Is(err, state.ErrLoadTimeout) {
				t.Fatalf("%s, attempt %d: got %v, want ErrLoadTimeout", name, i, err)
			}
			if _, ok, _ := objs.Get(ctx, key); ok {
				t.Fatalf("%s: a result at the deadline was cached", name)
			}
		}
	}
}

// The loader timeout policy authors get is the Policy Engine's default.
func TestDefaultLoaderTimeout(t *testing.T) {
	if got := NewTestStore().(*store).loaderTimeout; got != 5*time.Second {
		t.Errorf("loader timeout = %s, want 5s", got)
	}
}

// A caller whose own context ends stops waiting without cancelling the load for the
// others.
func TestGetOrLoadCallerCancelDoesNotCancelTheLoad(t *testing.T) {
	objs := NewTestStore().Private().Objects()
	key := state.NewKey("slow")
	release := make(chan struct{})
	load := func(ctx context.Context) (any, time.Duration, error) {
		select {
		case <-release:
			return "loaded", 0, nil
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := objs.GetOrLoad(cctx, key, load)
		done <- err
	}()
	other := make(chan any, 1)
	go func() {
		v, _ := objs.GetOrLoad(ctx, key, load)
		other <- v
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("the cancelled caller got %v, want context.Canceled", err)
	}
	close(release)
	if v := <-other; v != "loaded" {
		t.Fatalf("the other caller got %v, want the loaded value", v)
	}
}

func TestGetOrLoadUsesTheLoadersTTL(t *testing.T) {
	objs := NewTestStore().Private().Objects()
	key := state.NewKey("ttl")
	_, err := objs.GetOrLoad(ctx, key, func(context.Context) (any, time.Duration, error) {
		return 1, 20 * time.Millisecond, nil
	}, state.WithTTL(time.Hour))
	mustNoErr(t, err)
	time.Sleep(40 * time.Millisecond)
	if _, ok, _ := objs.Get(ctx, key); ok {
		t.Error("the loader's TTL did not replace the option's")
	}
}

func TestCounters(t *testing.T) {
	c := NewTestStore().Private().Counters()
	key := state.NewKey("api-1", "client")
	w := state.Window{Size: time.Hour}
	for i := range int64(5) {
		total, err := c.IncrBy(ctx, key, w, 2, state.Strict)
		mustNoErr(t, err)
		if total != 2*(i+1) {
			t.Fatalf("IncrBy total = %d, want %d", total, 2*(i+1))
		}
	}
	total, err := c.Get(ctx, key, w, state.Batched)
	mustNoErr(t, err)
	if total != 10 {
		t.Fatalf("Get = %d, want 10", total)
	}
	if total, _ := c.Get(ctx, state.NewKey("other"), w, state.Strict); total != 0 {
		t.Errorf("Get of an absent counter = %d, want 0", total)
	}
}

// fakeClock is a clock a test moves by hand.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	return loc
}

// A counter is identified by its key, its window and its amount kind: a one-minute
// and a one-hour window on one key, and a whole-amount and a float counter with the
// same key and window, never share a total, even when their windows start together.
func TestCounterIdentity(t *testing.T) {
	clk := &fakeClock{now: time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)}
	st := NewTestStore(withClock(clk.Now)).Private()
	key := state.NewKey("api-1", "client")
	minute, hour := state.Window{Size: time.Minute}, state.Window{Size: time.Hour}

	_, err := st.Counters().IncrBy(ctx, key, minute, 1, state.Strict)
	mustNoErr(t, err)
	_, err = st.Counters().IncrBy(ctx, key, hour, 10, state.Strict)
	mustNoErr(t, err)
	_, err = st.FloatCounters().IncrBy(ctx, key, hour, 0.5, state.Strict)
	mustNoErr(t, err)

	clk.set(clk.Now().Add(90 * time.Second)) // past the minute window, inside the hour
	if total, _ := st.Counters().Get(ctx, key, minute, state.Strict); total != 0 {
		t.Errorf("the next minute's total = %d, want 0", total)
	}
	if total, _ := st.Counters().Get(ctx, key, hour, state.Strict); total != 10 {
		t.Errorf("the hour total = %d after the minute window ended, want 10", total)
	}
	if total, _ := st.FloatCounters().Get(ctx, key, hour, state.Strict); total != 0.5 {
		t.Errorf("the float hour total = %v, want 0.5", total)
	}
	if total, _ := st.Counters().Get(ctx, key, state.Calendar(state.Day, nil), state.Strict); total != 0 {
		t.Errorf("a calendar day on the same key = %d, want 0", total)
	}
}

// A calendar month rolls over at midnight on the 1st in its zone, and a counter
// counts until its month ends.
func TestCalendarMonthRollover(t *testing.T) {
	colombo := mustZone(t, "Asia/Colombo")
	clk := &fakeClock{now: time.Date(2027, 1, 31, 23, 59, 59, 0, colombo)}
	c := NewTestStore(withClock(clk.Now)).Private().Counters()
	key := state.NewKey("budget")
	month := state.Calendar(state.Month, colombo)

	total, err := c.IncrBy(ctx, key, month, 5, state.Strict)
	mustNoErr(t, err)
	if total != 5 {
		t.Fatalf("IncrBy = %d, want 5", total)
	}
	clk.set(time.Date(2027, 2, 1, 0, 0, 0, 0, colombo).Add(-time.Nanosecond))
	if total, _ := c.Get(ctx, key, month, state.Strict); total != 5 {
		t.Errorf("the last instant of January = %d, want 5", total)
	}
	clk.set(time.Date(2027, 2, 1, 0, 0, 0, 0, colombo)) // 18:30 UTC on 31 January
	if total, _ := c.Get(ctx, key, month, state.Strict); total != 0 {
		t.Errorf("the first instant of February = %d, want 0", total)
	}
	total, err = c.IncrBy(ctx, key, month, 1, state.Strict)
	mustNoErr(t, err)
	if total != 1 {
		t.Errorf("February's first increment = %d, want 1", total)
	}
	// The UTC month hasn't rolled over yet, so it is a different counter.
	if total, _ := c.Get(ctx, key, state.Calendar(state.Month, nil), state.Strict); total != 0 {
		t.Errorf("a UTC month on the same key = %d, want 0", total)
	}
}

// A window that fails Window.Validate, such as a calendar window in time.Local,
// returns ErrInvalidWindow from every counter operation.
func TestInvalidWindows(t *testing.T) {
	st := NewTestStore().Private()
	key := state.NewKey("k")
	for name, w := range map[string]state.Window{
		"time.Local":    state.Calendar(state.Day, time.Local),
		"a fixed zone":  state.Calendar(state.Month, time.FixedZone("IST", 19800)),
		"zero":          {},
		"negative size": {Size: -time.Minute},
	} {
		_, err1 := st.Counters().IncrBy(ctx, key, w, 1, state.Strict)
		_, err2 := st.Counters().Get(ctx, key, w, state.Strict)
		_, _, err3 := st.Counters().IncrByIfBelow(ctx, key, w, 1, 10)
		err4 := st.Counters().Reset(ctx, key, w)
		_, err5 := st.FloatCounters().IncrBy(ctx, key, w, 1, state.Strict)
		_, err6 := st.FloatCounters().Get(ctx, key, w, state.Strict)
		_, _, err7 := st.FloatCounters().IncrByIfBelow(ctx, key, w, 1, 10)
		err8 := st.FloatCounters().Reset(ctx, key, w)
		for i, err := range []error{err1, err2, err3, err4, err5, err6, err7, err8} {
			if !errors.Is(err, state.ErrInvalidWindow) {
				t.Errorf("%s: operation %d = %v, want ErrInvalidWindow", name, i+1, err)
			}
		}
	}
}

func TestIncrByIfBelow(t *testing.T) {
	c := NewTestStore().Private().Counters()
	key, w := state.NewKey("k"), state.Window{Size: time.Hour}

	total, added, err := c.IncrByIfBelow(ctx, key, w, 7, 10)
	mustNoErr(t, err)
	if !added || total != 7 {
		t.Fatalf("IncrByIfBelow(7, 10) = %d, %v; want 7, true", total, added)
	}
	total, added, err = c.IncrByIfBelow(ctx, key, w, 3, 10)
	mustNoErr(t, err)
	if !added || total != 10 {
		t.Fatalf("IncrByIfBelow to exactly the limit = %d, %v; want 10, true", total, added)
	}
	total, added, err = c.IncrByIfBelow(ctx, key, w, 1, 10)
	mustNoErr(t, err)
	if added || total != 10 {
		t.Fatalf("IncrByIfBelow past the limit = %d, %v; want 10, false", total, added)
	}
	for _, n := range []int64{0, -1} {
		if _, _, err := c.IncrByIfBelow(ctx, key, w, n, 100); !errors.Is(err, state.ErrInvalidAmount) {
			t.Errorf("IncrByIfBelow(%d) = %v, want ErrInvalidAmount", n, err)
		}
	}
	// An addition past the int64 range is past every limit.
	big := state.NewKey("big")
	_, err = c.IncrBy(ctx, big, w, 1<<62, state.Strict)
	mustNoErr(t, err)
	total, added, err = c.IncrByIfBelow(ctx, big, w, 1<<62, 1<<63-1)
	mustNoErr(t, err)
	if added || total != 1<<62 {
		t.Errorf("IncrByIfBelow past the int64 range = %d, %v; want %d, false", total, added, int64(1<<62))
	}
	if total, _ := c.Get(ctx, key, w, state.Strict); total != 10 {
		t.Errorf("Get = %d, want 10", total)
	}
}

// 50 concurrent callers against a limit of 10 add exactly 10 times.
func TestIncrByIfBelowIsAtomic(t *testing.T) {
	st := NewTestStore().Private()
	key, w := state.NewKey("k"), state.Window{Size: time.Hour}
	var ints, floats atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, added, err := st.Counters().IncrByIfBelow(ctx, key, w, 1, 10); err == nil && added {
				ints.Add(1)
			}
			if _, added, err := st.FloatCounters().IncrByIfBelow(ctx, key, w, 0.5, 5); err == nil && added {
				floats.Add(1)
			}
		}()
	}
	wg.Wait()
	if ints.Load() != 10 || floats.Load() != 10 {
		t.Errorf("%d whole and %d float additions, want 10 each", ints.Load(), floats.Load())
	}
}

// Reset zeroes the current window of that one counter only.
func TestReset(t *testing.T) {
	clk := &fakeClock{now: time.Date(2027, 1, 4, 10, 0, 30, 0, time.UTC)}
	st := NewTestStore(withClock(clk.Now)).Private()
	key, other := state.NewKey("k"), state.NewKey("other")
	minute, hour := state.Window{Size: time.Minute}, state.Window{Size: time.Hour}
	for _, k := range []state.Key{key, other} {
		_, err := st.Counters().IncrBy(ctx, k, minute, 3, state.Strict)
		mustNoErr(t, err)
	}
	_, err := st.Counters().IncrBy(ctx, key, hour, 4, state.Strict)
	mustNoErr(t, err)
	_, err = st.FloatCounters().IncrBy(ctx, key, minute, 1.5, state.Strict)
	mustNoErr(t, err)

	mustNoErr(t, st.Counters().Reset(ctx, key, minute))
	mustNoErr(t, st.Counters().Reset(ctx, state.NewKey("absent"), minute)) // resetting nothing is not an error
	for _, c := range []struct {
		name string
		got  float64
		want float64
	}{
		{"the reset counter", get(t, st.Counters(), key, minute), 0},
		{"another key", get(t, st.Counters(), other, minute), 3},
		{"another window", get(t, st.Counters(), key, hour), 4},
		{"the float counter", getFloat(t, st.FloatCounters(), key, minute), 1.5},
	} {
		if c.got != c.want {
			t.Errorf("%s = %v after Reset, want %v", c.name, c.got, c.want)
		}
	}
	total, err := st.Counters().IncrBy(ctx, key, minute, 2, state.Strict)
	mustNoErr(t, err)
	if total != 2 {
		t.Errorf("IncrBy after Reset = %d, want 2", total)
	}
	mustNoErr(t, st.FloatCounters().Reset(ctx, key, minute))
	if got := getFloat(t, st.FloatCounters(), key, minute); got != 0 {
		t.Errorf("the float counter = %v after its Reset, want 0", got)
	}
}

func get(t *testing.T, c state.Counters, key state.Key, w state.Window) float64 {
	t.Helper()
	total, err := c.Get(ctx, key, w, state.Strict)
	mustNoErr(t, err)
	return float64(total)
}

func getFloat(t *testing.T, c state.FloatCounters, key state.Key, w state.Window) float64 {
	t.Helper()
	total, err := c.Get(ctx, key, w, state.Strict)
	mustNoErr(t, err)
	return total
}

// An increment past either end of the int64 range returns ErrOverflow and leaves the
// total unchanged.
func TestCounterOverflow(t *testing.T) {
	c := NewTestStore().Private().Counters()
	w := state.Window{Size: time.Hour}
	for _, edge := range []struct {
		name     string
		fill, by int64
	}{
		{"top", 1<<63 - 1, 1},
		{"bottom", -1 << 63, -1},
	} {
		key := state.NewKey(edge.name)
		total, err := c.IncrBy(ctx, key, w, edge.fill, state.Strict)
		mustNoErr(t, err)
		if total != edge.fill {
			t.Fatalf("%s: IncrBy = %d, want %d", edge.name, total, edge.fill)
		}
		if _, err := c.IncrBy(ctx, key, w, edge.by, state.Strict); !errors.Is(err, state.ErrOverflow) {
			t.Errorf("%s: IncrBy past the range = %v, want ErrOverflow", edge.name, err)
		}
		if got := get(t, c, key, w); got != float64(edge.fill) {
			t.Errorf("%s: the total changed to %v", edge.name, got)
		}
		// Moving back towards zero still works.
		if _, err := c.IncrBy(ctx, key, w, -edge.by, state.Strict); err != nil {
			t.Errorf("%s: IncrBy back into the range = %v", edge.name, err)
		}
	}
}

func TestFloatCounters(t *testing.T) {
	c := NewTestStore().Private().FloatCounters()
	key, w := state.NewKey("spend"), state.Window{Size: time.Hour}
	total, err := c.IncrBy(ctx, key, w, 0.25, state.Strict)
	mustNoErr(t, err)
	total, err = c.IncrBy(ctx, key, w, 0.5, state.Batched)
	mustNoErr(t, err)
	if total != 0.75 {
		t.Fatalf("IncrBy total = %v, want 0.75", total)
	}
	for _, n := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := c.IncrBy(ctx, key, w, n, state.Strict); !errors.Is(err, state.ErrInvalidAmount) {
			t.Errorf("IncrBy(%v) = %v, want ErrInvalidAmount", n, err)
		}
		if _, _, err := c.IncrByIfBelow(ctx, key, w, n, 10); !errors.Is(err, state.ErrInvalidAmount) {
			t.Errorf("IncrByIfBelow(%v) = %v, want ErrInvalidAmount", n, err)
		}
	}
	if _, _, err := c.IncrByIfBelow(ctx, key, w, 1, math.NaN()); !errors.Is(err, state.ErrInvalidAmount) {
		t.Errorf("IncrByIfBelow with a NaN limit = %v, want ErrInvalidAmount", err)
	}
	if _, _, err := c.IncrByIfBelow(ctx, key, w, 0, 10); !errors.Is(err, state.ErrInvalidAmount) {
		t.Errorf("IncrByIfBelow(0) = %v, want ErrInvalidAmount", err)
	}
	// A total that would no longer be finite is refused too.
	huge := state.NewKey("huge")
	_, err = c.IncrBy(ctx, huge, w, math.MaxFloat64, state.Strict)
	mustNoErr(t, err)
	if _, err := c.IncrBy(ctx, huge, w, math.MaxFloat64, state.Strict); !errors.Is(err, state.ErrInvalidAmount) {
		t.Errorf("an infinite total = %v, want ErrInvalidAmount", err)
	}
	if _, _, err := c.IncrByIfBelow(ctx, huge, w, math.MaxFloat64, math.MaxFloat64); !errors.Is(err, state.ErrInvalidAmount) {
		t.Errorf("IncrByIfBelow to an infinite total = %v, want ErrInvalidAmount", err)
	}
	if got := getFloat(t, c, huge, w); got != math.MaxFloat64 {
		t.Errorf("the total changed to %v", got)
	}
	if got := getFloat(t, c, key, w); got != 0.75 {
		t.Errorf("Get = %v, want 0.75", got)
	}
}

func TestWithErrorFailsOnlyTheNamedOperation(t *testing.T) {
	s := NewTestStore(WithError("KeyValue.Set", state.ErrEvictionLimit), WithError("Counters.IncrBy", state.ErrUnavailable))
	shared, err := s.Shared("flags")
	mustNoErr(t, err)
	key := state.NewKey("k")
	for _, st := range []state.State{s.Private(), shared} {
		if err := st.KeyValue().Set(ctx, key, []byte("v")); !errors.Is(err, state.ErrEvictionLimit) {
			t.Errorf("KeyValue.Set = %v, want ErrEvictionLimit", err)
		}
		if _, err := st.Counters().IncrBy(ctx, key, state.Window{Size: time.Minute}, 1, state.Strict); !errors.Is(err, state.ErrUnavailable) {
			t.Errorf("Counters.IncrBy = %v, want ErrUnavailable", err)
		}
		written, err := st.KeyValue().SetIfAbsent(ctx, key, []byte("v"))
		mustNoErr(t, err)
		if !written {
			t.Error("SetIfAbsent did not write")
		}
		if _, _, err := st.KeyValue().Get(ctx, key); err != nil {
			t.Errorf("KeyValue.Get = %v, want no error", err)
		}
		mustNoErr(t, st.Objects().Set(ctx, key, 1))
	}
}

func TestWithErrorEveryOperation(t *testing.T) {
	key, w := state.NewKey("k"), state.Window{Size: time.Minute}
	never := func(context.Context) (any, time.Duration, error) {
		t.Error("the loader ran for an injected GetOrLoad error")
		return nil, 0, nil
	}
	calls := map[string]func(st state.State) error{
		"Objects.Get":          func(st state.State) error { _, _, err := st.Objects().Get(ctx, key); return err },
		"Objects.Set":          func(st state.State) error { return st.Objects().Set(ctx, key, 1) },
		"Objects.Delete":       func(st state.State) error { return st.Objects().Delete(ctx, key) },
		"Objects.GetOrLoad":    func(st state.State) error { _, err := st.Objects().GetOrLoad(ctx, key, never); return err },
		"KeyValue.Get":         func(st state.State) error { _, _, err := st.KeyValue().Get(ctx, key); return err },
		"KeyValue.Set":         func(st state.State) error { return st.KeyValue().Set(ctx, key, nil) },
		"KeyValue.Delete":      func(st state.State) error { return st.KeyValue().Delete(ctx, key) },
		"KeyValue.SetIfAbsent": func(st state.State) error { _, err := st.KeyValue().SetIfAbsent(ctx, key, nil); return err },
		"Counters.IncrBy":      func(st state.State) error { _, err := st.Counters().IncrBy(ctx, key, w, 1, state.Strict); return err },
		"Counters.Get":         func(st state.State) error { _, err := st.Counters().Get(ctx, key, w, state.Strict); return err },
		"Counters.IncrByIfBelow": func(st state.State) error {
			_, _, err := st.Counters().IncrByIfBelow(ctx, key, w, 1, 10)
			return err
		},
		"Counters.Reset": func(st state.State) error { return st.Counters().Reset(ctx, key, w) },
		"FloatCounters.IncrBy": func(st state.State) error {
			_, err := st.FloatCounters().IncrBy(ctx, key, w, 1, state.Strict)
			return err
		},
		"FloatCounters.Get": func(st state.State) error {
			_, err := st.FloatCounters().Get(ctx, key, w, state.Strict)
			return err
		},
		"FloatCounters.IncrByIfBelow": func(st state.State) error {
			_, _, err := st.FloatCounters().IncrByIfBelow(ctx, key, w, 1, 10)
			return err
		},
		"FloatCounters.Reset": func(st state.State) error { return st.FloatCounters().Reset(ctx, key, w) },
	}
	if len(calls) != len(operations) {
		t.Fatalf("the test covers %d operations, the store accepts %d", len(calls), len(operations))
	}
	for op, call := range calls {
		if !operations[op] {
			t.Fatalf("operation %q is not accepted by WithError", op)
		}
		st := NewTestStore(WithError(op, state.ErrFull)).Private()
		if err := call(st); !errors.Is(err, state.ErrFull) {
			t.Errorf("%s = %v, want the injected ErrFull", op, err)
		}
	}
}

func TestWithErrorUnknownOperationPanics(t *testing.T) {
	// "KV.Set" is the name before State.KV became State.KeyValue.
	for _, op := range []string{"KV.Set", "KeyValue.set", "Set", "KeyValue().Set", "", "Counters.Increment", "FloatCounters.Incr", "FloatCounter.IncrBy"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("NewTestStore accepted WithError(%q)", op)
				}
			}()
			NewTestStore(WithError(op, state.ErrFull))
		}()
	}
}

func TestWithNilErrorRemovesAnInjection(t *testing.T) {
	s := NewTestStore(WithError("KeyValue.Set", state.ErrFull), WithError("KeyValue.Set", nil))
	mustNoErr(t, s.Private().KeyValue().Set(ctx, state.NewKey("k"), []byte("v")))
}

// FR-037: the test store imports only the standard library and the SDK.
func TestImportsOnlyStandardLibrary(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go command not found; the import check needs it: %v", err)
	}
	out, err := exec.Command(goBin, "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "./").Output()
	if err != nil {
		t.Fatalf("go list failed: %v", err)
	}
	for _, path := range strings.Fields(string(out)) {
		if !strings.HasPrefix(path, "github.com/wso2/api-platform/sdk/core/") {
			t.Errorf("package statetest depends on %q; it may import only the standard library and the SDK", path)
		}
	}
}

// T133 (finding 13): entry options are resolved before the store's lock is taken, so
// an option that reads the store doesn't deadlock it, for every call that takes
// options.
func TestOptionThatReadsTheStoreDoesNotDeadlock(t *testing.T) {
	st := NewTestStore().Private()
	key := state.NewKey("k")
	other := state.NewKey("other")
	if err := st.KeyValue().Set(ctx, other, []byte("v")); err != nil {
		t.Fatal(err)
	}
	reads := func(o *state.EntryOptions) {
		if _, _, err := st.KeyValue().Get(ctx, other); err != nil {
			t.Error(err)
		}
		o.TTL = time.Minute
	}
	calls := map[string]func() error{
		"KeyValue.Set": func() error { return st.KeyValue().Set(ctx, key, []byte("v"), reads) },
		"KeyValue.SetIfAbsent": func() error {
			_, err := st.KeyValue().SetIfAbsent(ctx, state.NewKey("lease"), []byte("v"), reads)
			return err
		},
		"Objects.Set": func() error { return st.Objects().Set(ctx, key, 1, reads) },
		"Objects.GetOrLoad": func() error {
			_, err := st.Objects().GetOrLoad(ctx, state.NewKey("loaded"), func(context.Context) (any, time.Duration, error) {
				return 1, 0, nil
			}, reads)
			return err
		},
	}
	for name, call := range calls {
		done := make(chan error, 1)
		go func() { done <- call() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s deadlocked on an option that reads the store", name)
		}
	}
	if _, ok, _ := st.KeyValue().Get(ctx, key); !ok {
		t.Error("the write with the option was stored")
	}
}

// noExpiryEntries writes a key-value entry, a lease and three objects (Set, GetOrLoad,
// and a loader that returns NoExpiry), all asking for no expiry, with jitter beside
// the request that must change nothing when no expiry is granted.
func noExpiryEntries(t *testing.T, st state.State) {
	t.Helper()
	noExpiry := []state.EntryOption{state.WithTTL(state.NoExpiry), state.WithJitter(time.Minute)}
	mustNoErr(t, st.KeyValue().Set(ctx, state.NewKey("kv"), []byte("v"), noExpiry...))
	written, err := st.KeyValue().SetIfAbsent(ctx, state.NewKey("lease"), []byte("holder"), noExpiry...)
	mustNoErr(t, err)
	if !written {
		t.Fatal("SetIfAbsent did not write")
	}
	mustNoErr(t, st.Objects().Set(ctx, state.NewKey("obj"), 1, noExpiry...))
	_, err = st.Objects().GetOrLoad(ctx, state.NewKey("loaded"), func(context.Context) (any, time.Duration, error) {
		return 2, 0, nil
	}, noExpiry...)
	mustNoErr(t, err)
	_, err = st.Objects().GetOrLoad(ctx, state.NewKey("loader-ttl"), func(context.Context) (any, time.Duration, error) {
		return 3, state.NoExpiry, nil
	}, state.WithTTL(time.Minute))
	mustNoErr(t, err)
}

// noExpiryPresent reports which of noExpiryEntries' entries are still there.
func noExpiryPresent(t *testing.T, st state.State) map[string]bool {
	t.Helper()
	present := make(map[string]bool)
	_, ok, err := st.KeyValue().Get(ctx, state.NewKey("kv"))
	mustNoErr(t, err)
	present["kv"] = ok
	written, err := st.KeyValue().SetIfAbsent(ctx, state.NewKey("lease"), []byte("next"))
	mustNoErr(t, err)
	present["lease"] = !written
	for _, k := range []string{"obj", "loaded", "loader-ttl"} {
		_, ok, err := st.Objects().Get(ctx, state.NewKey(k))
		mustNoErr(t, err)
		present[k] = ok
	}
	return present
}

// T197 (FR-020a): with EnableNoExpiry, an entry that asks for NoExpiry outlives the
// maximum TTL, jitter or not; without it, it gets the maximum TTL, plus the jitter
// asked for, as the store resolves any longer TTL.
func TestNoExpiry(t *testing.T) {
	start := time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		opts    []Option
		outlive bool
	}{
		{"setting on", []Option{EnableNoExpiry()}, true},
		{"setting off", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			clk := &fakeClock{now: start}
			st := NewTestStore(append(c.opts, withClock(clk.Now))...).Private()
			noExpiryEntries(t, st)

			clk.set(start.Add(maxTTL - time.Nanosecond))
			for k, ok := range noExpiryPresent(t, st) {
				if !ok {
					t.Errorf("%s expired before the maximum TTL", k)
				}
			}
			// Past the maximum TTL and the most jitter asked for.
			clk.set(start.Add(maxTTL + time.Minute + time.Second))
			for k, ok := range noExpiryPresent(t, st) {
				if ok != c.outlive {
					t.Errorf("%s present = %v after the maximum TTL, want %v", k, ok, c.outlive)
				}
			}
			clk.set(start.Add(365 * 24 * time.Hour))
			if got := noExpiryPresent(t, st)["kv"]; got != c.outlive {
				t.Errorf("the key-value entry present = %v a year on, want %v", got, c.outlive)
			}
		})
	}
	// Every other TTL resolves as before, with the setting on: one above the maximum
	// is clamped to it.
	clk := &fakeClock{now: start}
	kv := NewTestStore(EnableNoExpiry(), withClock(clk.Now)).Private().KeyValue()
	mustNoErr(t, kv.Set(ctx, state.NewKey("long"), []byte("v"), state.WithTTL(state.NoExpiry-1)))
	clk.set(start.Add(maxTTL))
	if _, ok, _ := kv.Get(ctx, state.NewKey("long")); ok {
		t.Error("a TTL just below NoExpiry was not clamped to the maximum TTL")
	}
}

// T198 (FR-006, FR-020a): a lifetime counter is one counter whatever the time. With
// EnableNoExpiry it never expires; without it, it lives the maximum TTL plus the
// 0 to 5 s grace from its first increment, later increments don't move that, and the
// next increment after it starts again from zero. The rules hold for both kinds and
// for IncrByIfBelow, and Reset zeroes it.
func TestLifetimeCounters(t *testing.T) {
	start := time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)
	life := state.Lifetime()
	key := state.NewKey("calls", "client-1")
	type ops struct {
		name string
		incr func(st state.State, n int) (float64, error)
		get  func(st state.State) float64
	}
	kinds := []ops{
		{"whole", func(st state.State, n int) (float64, error) {
			v, err := st.Counters().IncrBy(ctx, key, life, int64(n), state.Batched)
			return float64(v), err
		}, func(st state.State) float64 { return get(t, st.Counters(), key, life) }},
		{"whole if below", func(st state.State, n int) (float64, error) {
			v, _, err := st.Counters().IncrByIfBelow(ctx, key, life, int64(n), 1000)
			return float64(v), err
		}, func(st state.State) float64 { return get(t, st.Counters(), key, life) }},
		{"float", func(st state.State, n int) (float64, error) {
			return st.FloatCounters().IncrBy(ctx, key, life, float64(n), state.Strict)
		}, func(st state.State) float64 { return getFloat(t, st.FloatCounters(), key, life) }},
		{"float if below", func(st state.State, n int) (float64, error) {
			v, _, err := st.FloatCounters().IncrByIfBelow(ctx, key, life, float64(n), 1000)
			return v, err
		}, func(st state.State) float64 { return getFloat(t, st.FloatCounters(), key, life) }},
	}
	for _, k := range kinds {
		t.Run(k.name+"/setting on", func(t *testing.T) {
			clk := &fakeClock{now: start}
			st := NewTestStore(EnableNoExpiry(), withClock(clk.Now)).Private()
			_, err := k.incr(st, 5)
			mustNoErr(t, err)
			clk.set(start.Add(10 * 365 * 24 * time.Hour))
			total, err := k.incr(st, 2)
			mustNoErr(t, err)
			if total != 7 || k.get(st) != 7 {
				t.Errorf("total = %v ten years on, want 7: a lifetime counter never expires", total)
			}
		})
		t.Run(k.name+"/setting off", func(t *testing.T) {
			clk := &fakeClock{now: start}
			st := NewTestStore(withClock(clk.Now)).Private()
			_, err := k.incr(st, 5)
			mustNoErr(t, err)
			// A later increment doesn't move the restart time.
			clk.set(start.Add(maxTTL - time.Hour))
			_, err = k.incr(st, 2)
			mustNoErr(t, err)
			clk.set(start.Add(maxTTL - time.Nanosecond))
			if got := k.get(st); got != 7 {
				t.Errorf("total = %v just before the maximum TTL, want 7", got)
			}
			clk.set(start.Add(maxTTL + counterGrace + time.Nanosecond))
			if got := k.get(st); got != 0 {
				t.Errorf("total = %v past the maximum TTL and the grace, want 0", got)
			}
			total, err := k.incr(st, 3)
			mustNoErr(t, err)
			if total != 3 {
				t.Errorf("the next increment = %v, want 3: it starts the counter again from zero", total)
			}
		})
	}
	t.Run("reset", func(t *testing.T) {
		st := NewTestStore(EnableNoExpiry()).Private()
		_, err := st.Counters().IncrBy(ctx, key, life, 4, state.Strict)
		mustNoErr(t, err)
		_, err = st.Counters().IncrBy(ctx, key, state.Window{Size: time.Hour}, 1, state.Strict)
		mustNoErr(t, err)
		mustNoErr(t, st.Counters().Reset(ctx, key, life))
		if got := get(t, st.Counters(), key, life); got != 0 {
			t.Errorf("the lifetime counter = %v after Reset, want 0", got)
		}
		if got := get(t, st.Counters(), key, state.Window{Size: time.Hour}); got != 1 {
			t.Errorf("the hour counter on the same key = %v after the lifetime Reset, want 1", got)
		}
	})
}
