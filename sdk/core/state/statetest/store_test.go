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
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	if s.Degraded() {
		t.Error("Degraded() = true, want false")
	}
	shared, err := s.Shared("model-health")
	mustNoErr(t, err)
	again, err := s.Shared("model-health")
	mustNoErr(t, err)
	if shared != again {
		t.Error("Shared returned a different state for the same name")
	}
}

func TestKVRoundTripAndDelete(t *testing.T) {
	kv := NewTestStore().Private().KV()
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
	kv := NewTestStore().Private().KV()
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
	kv := NewTestStore().Private().KV()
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
	mustNoErr(t, st.KV().Set(ctx, key, []byte("v"), state.WithTTL(20*time.Millisecond)))
	mustNoErr(t, st.Objects().Set(ctx, key, 1, state.WithTTL(20*time.Millisecond)))
	written, err := st.KV().SetIfAbsent(ctx, state.NewKey("lease"), []byte("a"), state.WithTTL(20*time.Millisecond))
	mustNoErr(t, err)
	if !written {
		t.Fatal("SetIfAbsent did not write")
	}
	time.Sleep(40 * time.Millisecond)
	if _, ok, _ := st.KV().Get(ctx, key); ok {
		t.Error("the key-value entry outlived its TTL")
	}
	if _, ok, _ := st.Objects().Get(ctx, key); ok {
		t.Error("the object outlived its TTL")
	}
	written, err = st.KV().SetIfAbsent(ctx, state.NewKey("lease"), []byte("b"))
	mustNoErr(t, err)
	if !written {
		t.Error("SetIfAbsent did not write over an expired lease")
	}
}

func TestValueTooLarge(t *testing.T) {
	kv := NewTestStore().Private().KV()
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
		errs := []error{st.KV().Set(ctx, key, nil), st.Objects().Set(ctx, key, 1)}
		_, _, err := st.KV().Get(ctx, key)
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
	if _, err := st.Counters().IncrBy(ctx, state.NewKey("k"), state.Window{}, 1, state.Strict); !errors.Is(err, state.ErrInvalidKey) {
		t.Errorf("IncrBy with a zero window = %v, want ErrInvalidKey", err)
	}
}

// FR-008: different key parts never reach the same entry, and states are separate.
func TestKeysAndStatesAreKeptApart(t *testing.T) {
	s := NewTestStore()
	kv := s.Private().KV()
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
	if _, ok, _ := shared.KV().Get(ctx, keys[0]); ok {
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
	if calls.Load() != 1 {
		t.Errorf("the loader ran %d times, want 1", calls.Load())
	}

	time.Sleep(30 * time.Millisecond) // let the stuck loader return its late value
	if _, ok, _ := objs.Get(ctx, key); ok {
		t.Fatal("a timed-out load cached its late value")
	}
	v, err := objs.GetOrLoad(ctx, key, func(context.Context) (any, time.Duration, error) { return "fresh", 0, nil })
	mustNoErr(t, err)
	if v != "fresh" {
		t.Errorf("the next GetOrLoad got %v, want a new load", v)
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

func TestWithErrorFailsOnlyTheNamedOperation(t *testing.T) {
	s := NewTestStore(WithError("KV.Set", state.ErrEvictionLimit), WithError("Counters.IncrBy", state.ErrUnavailable))
	shared, err := s.Shared("flags")
	mustNoErr(t, err)
	key := state.NewKey("k")
	for _, st := range []state.State{s.Private(), shared} {
		if err := st.KV().Set(ctx, key, []byte("v")); !errors.Is(err, state.ErrEvictionLimit) {
			t.Errorf("KV.Set = %v, want ErrEvictionLimit", err)
		}
		if _, err := st.Counters().IncrBy(ctx, key, state.Window{Size: time.Minute}, 1, state.Strict); !errors.Is(err, state.ErrUnavailable) {
			t.Errorf("Counters.IncrBy = %v, want ErrUnavailable", err)
		}
		written, err := st.KV().SetIfAbsent(ctx, key, []byte("v"))
		mustNoErr(t, err)
		if !written {
			t.Error("SetIfAbsent did not write")
		}
		if _, _, err := st.KV().Get(ctx, key); err != nil {
			t.Errorf("KV.Get = %v, want no error", err)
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
		"Objects.Get":       func(st state.State) error { _, _, err := st.Objects().Get(ctx, key); return err },
		"Objects.Set":       func(st state.State) error { return st.Objects().Set(ctx, key, 1) },
		"Objects.Delete":    func(st state.State) error { return st.Objects().Delete(ctx, key) },
		"Objects.GetOrLoad": func(st state.State) error { _, err := st.Objects().GetOrLoad(ctx, key, never); return err },
		"KV.Get":            func(st state.State) error { _, _, err := st.KV().Get(ctx, key); return err },
		"KV.Set":            func(st state.State) error { return st.KV().Set(ctx, key, nil) },
		"KV.Delete":         func(st state.State) error { return st.KV().Delete(ctx, key) },
		"KV.SetIfAbsent":    func(st state.State) error { _, err := st.KV().SetIfAbsent(ctx, key, nil); return err },
		"Counters.IncrBy":   func(st state.State) error { _, err := st.Counters().IncrBy(ctx, key, w, 1, state.Strict); return err },
		"Counters.Get":      func(st state.State) error { _, err := st.Counters().Get(ctx, key, w, state.Strict); return err },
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
	for _, op := range []string{"KV.set", "Set", "KV().Set", ""} {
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
	s := NewTestStore(WithError("KV.Set", state.ErrFull), WithError("KV.Set", nil))
	mustNoErr(t, s.Private().KV().Set(ctx, state.NewKey("k"), []byte("v")))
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
