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

package callerctx

import (
	"testing"
	"time"
)

// Only an unexpired entry pushed out for room counts as an eviction; an expired one being
// cleared does not, since a bigger cache would not have kept it.
func TestTTLLRUReportsCapacityEvictions(t *testing.T) {
	c := newTTLLRU[int](2)
	evicted := 0
	c.onEvict = func(n int) { evicted += n }

	c.set("a", 1, time.Hour)
	c.set("b", 2, time.Hour)
	c.set("a", 3, time.Hour) // update, no eviction
	if evicted != 0 {
		t.Fatalf("evicted = %d after an update", evicted)
	}
	c.set("c", 4, time.Hour) // b is the oldest live entry
	if evicted != 1 {
		t.Fatalf("evicted = %d, want 1", evicted)
	}
	if _, ok := c.get("b"); ok {
		t.Fatal("b should have been evicted")
	}

	d := newTTLLRU[int](1)
	d.onEvict = func(n int) { evicted += n }
	d.set("x", 1, -time.Second) // already expired
	d.set("y", 2, time.Hour)
	if evicted != 1 {
		t.Fatalf("an expired entry was counted as an eviction (evicted = %d)", evicted)
	}
}

// The runtime's answer cache reports evictions to the engine's observer, by key manager.
func TestLookupRuntimeReportsEvictionsToObserver(t *testing.T) {
	got := map[string]int{}
	prev := observer.Load()
	observer.Store(&Observer{CacheEvicted: func(km string, n int) { got[km] += n }})
	t.Cleanup(func() { observer.Store(prev) })

	rt := newLookupRuntime("thunderid", &LookupConfig{MaxEntries: 1})
	rt.good.set("a", answer{}, time.Hour)
	rt.good.set("b", answer{}, time.Hour)
	if got["thunderid"] != 1 {
		t.Fatalf("observer got %v, want thunderid=1", got)
	}
}

// The eviction listener runs without the cache's lock held: a listener that reads the cache
// must not deadlock (#4673 review).
func TestTTLLRUOnEvictRunsUnlocked(t *testing.T) {
	c := newTTLLRU[int](1)
	c.onEvict = func(int) {
		c.get("a")
		_ = c.len()
	}
	done := make(chan struct{})
	go func() {
		c.set("a", 1, time.Hour)
		c.set("b", 2, time.Hour) // evicts a, calls onEvict
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("onEvict deadlocked on the cache lock")
	}
}
