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

// Package storetest stands in for Redis in tests of the packages that use counterstore.
package storetest

import (
	"context"
	"errors"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Redis is an in-memory mock for the Redis backend: it applies syncScript's rules
// (a report's adds once, under its marker; hashes expire after the retention) without a
// Redis server. down makes every call fail, as an unreachable Redis does.
type Redis struct {
	mu      sync.Mutex
	markers map[string]bool
	sets    map[string]map[string]bool
	hashes  map[string]map[string]string
	expires map[string]time.Time
	now     time.Time
	down    bool
}

// New returns an empty mock.
func New() *Redis {
	return &Redis{markers: map[string]bool{}, sets: map[string]map[string]bool{}, hashes: map[string]map[string]string{}, expires: map[string]time.Time{}, now: time.Unix(1_800_000_000, 0)}
}

var errDown = errors.New("connection refused")

// SetDown takes Redis away (true) or brings it back with its data (false).
func (f *Redis) SetDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

// Advance moves the mock's clock, expiring keys.
func (f *Redis) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// TTL is how long key has left, or 0 when it has no expiry or does not exist.
func (f *Redis) TTL(key string) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	if at, ok := f.expires[key]; ok {
		return at.Sub(f.now)
	}
	return 0
}

// expire drops key when its time has passed. Callers hold mu.
func (f *Redis) expire(key string) {
	if at, ok := f.expires[key]; ok && !f.now.Before(at) {
		delete(f.markers, key)
		delete(f.hashes, key)
		delete(f.expires, key)
	}
}

// Sync applies counterstore's script.
func (f *Redis) Sync(_ context.Context, keys []string, args []any) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errDown
	}
	retention := time.Duration(toInt(args[0])) * time.Second
	markerTTL := time.Duration(toInt(args[1])) * time.Second
	n := toInt(args[2])
	f.expire(keys[0])
	if n > 0 && !f.markers[keys[0]] {
		f.markers[keys[0]] = true
		f.expires[keys[0]] = f.now.Add(markerTTL)
		for i := range n {
			key := keys[2+i]
			field, delta, id := args[3+3*i].(string), args[4+3*i].(string), args[5+3*i].(string)
			f.expire(key)
			if f.hashes[key] == nil {
				f.hashes[key] = map[string]string{}
			}
			h := f.hashes[key]
			total, _ := strconv.ParseFloat(orZero(h[field]), 64)
			add, _ := strconv.ParseFloat(delta, 64)
			h[field] = strconv.FormatFloat(total+add, 'f', -1, 64)
			if id != "" && h["id"] == "" {
				h["id"] = id
			}
			f.expires[key] = f.now.Add(retention)
			f.set(keys[1])[key] = true
		}
	}
	out := make([]string, 0, len(keys)-n-2)
	for i, key := range keys[n+2:] {
		f.expire(key)
		out = append(out, orZero(f.hashes[key][args[3+3*n+i].(string)]))
	}
	return out, nil
}

// set returns the set at key, creating it. Callers hold mu.
func (f *Redis) set(key string) map[string]bool {
	if f.sets[key] == nil {
		f.sets[key] = map[string]bool{}
	}
	return f.sets[key]
}

// SAdd adds members to a set; the double keeps no expiry for sets.
func (f *Redis) SAdd(_ context.Context, key string, _ time.Duration, members ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errDown
	}
	for _, m := range members {
		f.set(key)[m] = true
	}
	return nil
}

// SRem removes members from a set.
func (f *Redis) SRem(_ context.Context, key string, members ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errDown
	}
	for _, m := range members {
		delete(f.sets[key], m)
	}
	return nil
}

// SetScan returns the set's members matching the pattern.
func (f *Redis) SetScan(_ context.Context, key, pattern string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errDown
	}
	// The store only scans for "<escaped literal prefix>*".
	prefix := globUnescaper.Replace(strings.TrimSuffix(pattern, "*"))
	var members []string
	for m := range f.sets[key] {
		if strings.HasPrefix(m, prefix) {
			members = append(members, m)
		}
	}
	return members, nil
}

// Members returns the members of the set at key.
func (f *Redis) Members(key string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var members []string
	for m := range f.sets[key] {
		members = append(members, m)
	}
	return members
}

// Scan returns the matching keys.
func (f *Redis) Scan(_ context.Context, pattern string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errDown
	}
	// The store only scans for "<escaped literal prefix>*".
	prefix := globUnescaper.Replace(strings.TrimSuffix(pattern, "*"))
	var keys []string
	for k := range f.hashes {
		f.expire(k)
		if _, ok := f.hashes[k]; ok && strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

var globUnescaper = strings.NewReplacer(`\\`, `\`, `\*`, "*", `\?`, "?", `\[`, "[", `\]`, "]")

// HGetAll returns each key's hash; empty for a key that is gone.
func (f *Redis) HGetAll(_ context.Context, keys []string) ([]map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errDown
	}
	out := make([]map[string]string, len(keys))
	for i, k := range keys {
		f.expire(k)
		out[i] = maps.Clone(f.hashes[k])
	}
	return out, nil
}

// HDel removes field from each key's hash; a hash left empty is gone.
func (f *Redis) HDel(_ context.Context, field string, keys []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errDown
	}
	for _, k := range keys {
		delete(f.hashes[k], field)
		if len(f.hashes[k]) == 0 {
			delete(f.hashes, k)
			delete(f.expires, k)
		}
	}
	return nil
}

// Ping fails while Redis is down.
func (f *Redis) Ping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errDown
	}
	return nil
}

// Close does nothing.
func (f *Redis) Close() error { return nil }

func toInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	}
	return 0
}

func orZero(v string) string {
	if v == "" {
		return "0"
	}
	return v
}

// Flush loses everything, as a Redis that comes back without its data does.
func (f *Redis) Flush() {
	f.mu.Lock()
	defer f.mu.Unlock()
	clear(f.markers)
	clear(f.sets)
	clear(f.hashes)
	clear(f.expires)
}

// Keys returns the keys that exist: report markers and hashes.
func (f *Redis) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range f.expires {
		if f.expire(k); f.markers[k] || f.hashes[k] != nil {
			keys = append(keys, k)
		}
	}
	return keys
}
