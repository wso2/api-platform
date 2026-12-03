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
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Redis is an in-memory mock for the Redis backend: it applies syncScript's rules
// (a report's adds once, under its marker; counters expire after the retention) without a
// Redis server. down makes every call fail, as an unreachable Redis does.
type Redis struct {
	mu      sync.Mutex
	values  map[string]string
	sets    map[string]map[string]bool
	hashes  map[string]map[string]string
	expires map[string]time.Time
	now     time.Time
	down    bool
}

// New returns an empty mock.
func New() *Redis {
	return &Redis{values: map[string]string{}, sets: map[string]map[string]bool{}, hashes: map[string]map[string]string{}, expires: map[string]time.Time{}, now: time.Unix(1_800_000_000, 0)}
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

// get returns key's value, dropping it when expired. Callers hold mu.
func (f *Redis) get(key string) (string, bool) {
	if at, ok := f.expires[key]; ok && !f.now.Before(at) {
		delete(f.values, key)
		delete(f.expires, key)
	}
	v, ok := f.values[key]
	return v, ok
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
	if _, seen := f.get(keys[0]); n > 0 && !seen {
		f.values[keys[0]] = "1"
		f.expires[keys[0]] = f.now.Add(markerTTL)
		for i := 2; i < n+2; i++ {
			current, _ := f.get(keys[i])
			total, _ := strconv.ParseFloat(orZero(current), 64)
			delta, _ := strconv.ParseFloat(args[1+i].(string), 64)
			f.values[keys[i]] = strconv.FormatFloat(total+delta, 'f', -1, 64)
			f.expires[keys[i]] = f.now.Add(retention)
			f.set(keys[1])[keys[i]] = true
		}
	}
	out := make([]string, 0, len(keys)-n-2)
	for _, k := range keys[n+2:] {
		v, _ := f.get(k)
		out = append(out, orZero(v))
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

// Get returns key's value.
func (f *Redis) Get(_ context.Context, key string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return "", false, errDown
	}
	v, ok := f.get(key)
	return v, ok, nil
}

// DeleteIf deletes key while it holds value.
func (f *Redis) DeleteIf(_ context.Context, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errDown
	}
	if v, ok := f.get(key); ok && v == value {
		delete(f.values, key)
		delete(f.expires, key)
	}
	return nil
}

// Lease applies counterstore's lease script.
func (f *Redis) Lease(_ context.Context, key, holder string, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return false, errDown
	}
	if v, ok := f.get(key); ok && v != holder {
		return false, nil
	}
	f.values[key] = holder
	f.expires[key] = f.now.Add(ttl)
	return true, nil
}

// Sender applies counterstore's sender script.
func (f *Redis) Sender(_ context.Context, key, newSource string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errDown
	}
	h := f.hash(key)
	if h["source"] == "" {
		h["source"] = newSource
	}
	return []string{h["source"], orZero(h["seq"])}, nil
}

// hash returns the hash at key, creating it. Callers hold mu.
func (f *Redis) hash(key string) map[string]string {
	if f.hashes[key] == nil {
		f.hashes[key] = map[string]string{}
	}
	return f.hashes[key]
}

// Take applies counterstore's take script.
func (f *Redis) Take(_ context.Context, keys []string, args []any) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return false, errDown
	}
	holder, _ := f.get(keys[0])
	_, kept := f.get(keys[1])
	seq, _ := strconv.Atoi(args[1].(string))
	if last, _ := strconv.Atoi(orZero(f.hash(keys[2])["seq"])); holder != args[0].(string) || kept || last != seq-1 {
		return false, nil
	}
	for i := 4; i < len(keys); i++ {
		current, ok := f.get(keys[i])
		if !ok {
			continue
		}
		total, _ := strconv.ParseFloat(current, 64)
		taken, _ := strconv.ParseFloat(args[i-1].(string), 64)
		if left := total - taken; math.Abs(left) < 1e-12 {
			delete(f.values, keys[i])
			delete(f.expires, keys[i])
			delete(f.sets[keys[3]], keys[i])
		} else {
			f.values[keys[i]] = strconv.FormatFloat(left, 'f', -1, 64)
		}
	}
	f.values[keys[1]] = args[2].(string)
	delete(f.expires, keys[1])
	f.hash(keys[2])["seq"] = args[1].(string)
	return true, nil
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
	for k := range f.values {
		if _, ok := f.get(k); ok && strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

var globUnescaper = strings.NewReplacer(`\\`, `\`, `\*`, "*", `\?`, "?", `\[`, "[", `\]`, "]")

// MGet returns the keys' values.
func (f *Redis) MGet(_ context.Context, keys ...string) ([]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errDown
	}
	out := make([]any, len(keys))
	for i, k := range keys {
		if v, ok := f.get(k); ok {
			out[i] = v
		}
	}
	return out, nil
}

// Unlink removes keys.
func (f *Redis) Unlink(_ context.Context, keys ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errDown
	}
	for _, k := range keys {
		delete(f.values, k)
		delete(f.expires, k)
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
	clear(f.values)
	clear(f.sets)
	clear(f.hashes)
	clear(f.expires)
}

// Keys returns the keys that exist.
func (f *Redis) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range f.values {
		if _, ok := f.get(k); ok {
			keys = append(keys, k)
		}
	}
	return keys
}
