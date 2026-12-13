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
	"container/list"
	"sync"
	"time"
)

// ttlLRU is a bounded LRU whose entries carry their own expiry.
type ttlLRU[V any] struct {
	mu    sync.Mutex
	max   int
	ll    *list.List
	items map[string]*list.Element
	// onEvict, when set, is told how many live entries a set pushed out for lack of room (not
	// expiry): the sign that max is too small.
	onEvict func(n int)
}

type lruEntry[V any] struct {
	key     string
	val     V
	expires time.Time
}

func newTTLLRU[V any](max int) *ttlLRU[V] {
	return &ttlLRU[V]{max: max, ll: list.New(), items: map[string]*list.Element{}}
}

func (c *ttlLRU[V]) get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero V
	el, ok := c.items[key]
	if !ok {
		return zero, false
	}
	e := el.Value.(*lruEntry[V])
	if time.Now().After(e.expires) {
		c.ll.Remove(el)
		delete(c.items, key)
		return zero, false
	}
	c.ll.MoveToFront(el)
	return e.val, true
}

func (c *ttlLRU[V]) set(key string, val V, ttl time.Duration) {
	// onEvict is called after the lock is released, so a listener that uses this cache, or
	// is slow, neither deadlocks nor holds up other requests.
	if evicted := c.store(key, val, ttl); evicted > 0 && c.onEvict != nil {
		c.onEvict(evicted)
	}
}

// store adds or updates key under the lock and returns how many live entries it pushed out.
func (c *ttlLRU[V]) store(key string, val V, ttl time.Duration) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		e := el.Value.(*lruEntry[V])
		e.val, e.expires = val, time.Now().Add(ttl)
		c.ll.MoveToFront(el)
		return 0
	}
	c.items[key] = c.ll.PushFront(&lruEntry[V]{key: key, val: val, expires: time.Now().Add(ttl)})
	now, evicted := time.Now(), 0
	for c.ll.Len() > c.max {
		old := c.ll.Back()
		c.ll.Remove(old)
		e := old.Value.(*lruEntry[V])
		delete(c.items, e.key)
		if now.Before(e.expires) {
			evicted++
		}
	}
	return evicted
}

func (c *ttlLRU[V]) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

// flightGroup runs one call per key; every caller gets the result on its own channel, so a
// caller can stop waiting at its own deadline without cancelling the shared call.
type flightGroup[V any] struct {
	mu    sync.Mutex
	calls map[string][]chan V
}

func (g *flightGroup[V]) do(key string, fn func() V) <-chan V {
	ch := make(chan V, 1)
	g.mu.Lock()
	if g.calls == nil {
		g.calls = map[string][]chan V{}
	}
	if waiters, ok := g.calls[key]; ok {
		g.calls[key] = append(waiters, ch)
		g.mu.Unlock()
		return ch
	}
	g.calls[key] = []chan V{ch}
	g.mu.Unlock()
	go func() {
		v := fn()
		g.mu.Lock()
		waiters := g.calls[key]
		delete(g.calls, key)
		g.mu.Unlock()
		for _, w := range waiters {
			w <- v
		}
	}()
	return ch
}
