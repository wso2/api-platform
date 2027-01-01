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

package state

import (
	"context"
	"time"
)

// Store is a policy's handle to the state store, PolicyMetadata.State. It is bound to
// one policy name and major version. It is safe for concurrent use and lives as long
// as the process.
type Store interface {
	// Private returns the policy's private state: one area per policy and major
	// version, across every API and route the policy is attached to.
	Private() State

	// Shared returns a shared state the policy owns or lists in GetStateDeclarations.
	// Any other name returns an error matching ErrPermission. Access is
	// resolved when the policy loads; this call never grants access.
	Shared(name string) (State, error)
}

// State is one unit of quota and access: a private state or one shared state.
type State interface {
	// Objects returns the state's object cache, held in replica memory only.
	Objects() ObjectCache
	// KeyValue returns the state's key-value store.
	KeyValue() KeyValue
	// Counters returns the state's window counters of whole amounts.
	Counters() Counters
	// FloatCounters returns the state's window counters of fractional amounts, such
	// as currency.
	FloatCounters() FloatCounters
}

// ObjectCache holds live Go values in replica memory. Objects are
// never serialized and never leave the replica, in either mode. They are charged by
// entry count, not bytes.
//
// Stored objects are read-only. Every caller that reads a key gets the same object,
// so no caller, the policy that stored it included, may change an object after
// storing it or after reading it; to change an entry, build a new object and Set it.
// The store does not enforce this. A change would be seen by every caller on the
// replica but not by other replicas, and a change made while other requests read
// the object is a data race. In a shared state every policy with access holds the
// same object; read-only access governs store operations, not an object's contents.
type ObjectCache interface {
	// Get returns the live object without copying it. ok is false when the key is
	// absent or expired. The caller must not change the object.
	Get(ctx context.Context, key Key) (value any, ok bool, err error)

	// Set stores a live object. A TTL <= 0 applies the operator default; a TTL above
	// the operator maximum is clamped. NoExpiry stores it without expiry when the
	// operator allows that, and with the operator maximum otherwise. The caller must
	// not change value after the call.
	Set(ctx context.Context, key Key, value any, opts ...EntryOption) error

	// Delete removes the object. Deleting an absent key is not an error.
	Delete(ctx context.Context, key Key) error

	// GetOrLoad returns the cached object, or runs load once for all concurrent
	// callers that miss the same key. load runs with its own context,
	// bounded by the operator's loader timeout (default 5 s). On timeout every waiter
	// gets ErrLoadTimeout; when load panics every waiter gets ErrLoaderPanic. An
	// error, panic or timeout caches nothing. ctx bounds only this caller's wait. Under read-only access every call returns ErrPermission,
	// whether or not the object is cached, and load never runs; a read-only
	// caller reads objects with Get.
	GetOrLoad(ctx context.Context, key Key, load Loader, opts ...EntryOption) (any, error)
}

// Loader returns the object to cache. It may also return a TTL that overrides the
// one in the entry options; a return of 0 keeps the options' TTL. A return of
// NoExpiry asks for no expiry, which the store grants only when the operator allows
// it, as for WithTTL.
type Loader func(ctx context.Context) (value any, ttl time.Duration, err error)

// KeyValue holds byte values with a time-to-live.
type KeyValue interface {
	// Get returns a copy of the value. In redis mode it is served from the local copy
	// when one exists, except while the change feed is lost and the store still sends
	// operations to Redis; otherwise from Redis (and then copied locally while the
	// change feed is healthy).
	Get(ctx context.Context, key Key) (value []byte, ok bool, err error)

	// Set writes the value with a TTL (default, clamp and NoExpiry as for
	// ObjectCache.Set). It
	// returns ErrValueTooLarge when the value exceeds the maximum value size
	// (default 64 KB). The store keeps its own copy, so the caller may reuse or
	// change value after the call without changing the stored value.
	Set(ctx context.Context, key Key, value []byte, opts ...EntryOption) error

	// Delete removes the value. Deleting an absent key is not an error.
	Delete(ctx context.Context, key Key) error

	// SetIfAbsent writes only when the key is absent and reports whether it wrote. It
	// is atomic across the fleet in redis mode and usable as an exclusive lease, within
	// four limits a lease holder must allow for:
	//   - Under the fallback_local failure mode, a replica grants the lease from its
	//     own memory while the circuit breaker refuses calls, which lasts until just
	//     after Redis comes back, so several replicas can hold it at once during an
	//     outage and around its end. The holder can't tell that its lease came from
	//     replica memory. A policy that needs a single holder documents that it needs
	//     redis mode with fail_closed; in local mode each replica keeps its own
	//     leases.
	//   - The lease ends with its TTL whether or not the holder has finished, so work
	//     that runs past the TTL can overlap the next holder's. Choose a TTL well beyond
	//     the work. A lease taken with NoExpiry, where the operator allows it, is held
	//     until it is deleted, so a holder that stops without deleting it keeps it.
	//   - Delete removes the key whoever holds it, so a holder whose lease has expired
	//     deletes the next holder's. A holder that may have run past its TTL lets the
	//     lease expire instead of deleting it.
	//   - The lease lasts only as long as Redis keeps it, under every failure mode. A
	//     failover in a sentinel or cluster deployment can lose a lease not yet copied
	//     to the new master, and so can a Redis restart that loses its data or an
	//     eviction; another caller can then take it while this one still holds it.
	// A call Redis fails or doesn't answer in time may still have taken the lease
	// there; it reports false under fallback_local and fail_open, so then nobody holds
	// the lease until its TTL ends, and never two callers. Like Set, it keeps its own
	// copy of value.
	SetIfAbsent(ctx context.Context, key Key, value []byte, opts ...EntryOption) (written bool, err error)
}

// Consistency selects how a counter increment reaches the store.
type Consistency int

const (
	// Strict applies every increment immediately in the store.
	Strict Consistency = iota
	// Batched accumulates increments locally and flushes them every flush interval.
	// The fleet-wide total can overshoot by at most replicas × increments per
	// replica in one flush interval.
	Batched
)

// Counters count whole amounts within windows. A counter is identified by its key,
// its window (the size of a fixed window, the period and time zone of a calendar
// window, or a lifetime window) and the kind of amount it holds, so a one-minute and
// a one-hour window on the same key never share a total, and a FloatCounters counter
// never shares one with a Counters counter. A counter lives until its window ends plus
// a random 0 to 5 seconds, whatever the operator's maximum TTL. A Lifetime() window
// has no end: its counter never resets while the operator allows entries without
// expiry (enable_no_expiry), and otherwise lives the operator's maximum TTL plus the
// same random 0 to 5 seconds from its first increment and then starts again from
// zero, at a time a policy can't read. A policy chooses Strict or Batched on each
// call, and both reach the same counter.
//
// Every method returns ErrInvalidWindow for a window that fails Window.Validate, and
// ErrInvalidKey for a key that fails Key.Validate.
//
// This interface may gain methods in later releases. Only the store and statetest
// implement it; a policy that needs a fake uses statetest.
type Counters interface {
	// IncrBy adds n to the counter for the window that contains now, and returns the
	// window total as this replica knows it: exact for Strict; for Batched, the last
	// total read from the distributed store plus every increment of this replica the
	// store hasn't confirmed, including one a flush has sent and awaits a reply for, so
	// the total never drops while a flush is in flight. An increment that would take the
	// total past the int64 range returns ErrOverflow and changes nothing.
	IncrBy(ctx context.Context, key Key, w Window, n int64, c Consistency) (total int64, err error)

	// Get returns the current window total, on the same basis as IncrBy. A Strict
	// read of a counter that is also incremented in Batched mode returns the total in
	// the distributed store, which lacks other replicas' unflushed increments.
	Get(ctx context.Context, key Key, w Window, c Consistency) (total int64, err error)

	// IncrByIfBelow adds n only if the window total afterwards is at or below limit,
	// as one atomic step, and reports whether it added. It is always Strict. n must be
	// greater than zero (ErrInvalidAmount otherwise); give an amount back with IncrBy.
	// When it doesn't add, total is the unchanged window total.
	IncrByIfBelow(ctx context.Context, key Key, w Window, n, limit int64) (total int64, added bool, err error)

	// Reset sets the current window's total to zero. It is exact for a counter used
	// only in Strict mode. In redis mode, increments other replicas made in Batched
	// mode up to one flush interval before the reset may still be added after it, and
	// so may this replica's in a flush that timed out before it. A reset drops this
	// replica's Batched increments Redis hasn't confirmed before it calls Redis, and
	// still drops them when the failure mode answers it: if Redis applied its DEL, the
	// total starts again from zero, and if not, it keeps whatever Redis holds, which can
	// already include those of the dropped increments Redis applied without confirming
	// them. Either way, the late increments described above can still be added. Under
	// fail_closed, ErrUnavailable means the reset's outcome is unknown. Under
	// fallback_local, a reset made while the store has stopped calling Redis reads as
	// zero on this replica, plus what it counts after the reset, until Redis recovers,
	// and is then discarded: the counter reads Redis's total again, plus what this
	// replica counted after the reset; what it counted during the outage before the
	// reset is not added.
	Reset(ctx context.Context, key Key, w Window) error
}

// FloatCounters has the same operations as Counters for fractional amounts. A float
// counter and a whole-amount counter with the same key and window are two counters.
// An amount or an IncrByIfBelow limit that isn't a finite number, or an increment
// whose total would no longer be finite, returns ErrInvalidAmount and changes
// nothing.
//
// Float counters add in floating point, so a total can differ from the exact decimal
// sum in its last digits, and replicas that add in a different order can differ in
// the same way. They suit totals that are estimates, such as spend checked against a
// soft budget; count amounts that must reconcile exactly in whole sub-units with
// Counters.
//
// This interface may gain methods in later releases. Only the store and statetest
// implement it.
type FloatCounters interface {
	// IncrBy adds n to the counter for the window that contains now and returns the
	// window total, on the same basis as Counters.IncrBy.
	IncrBy(ctx context.Context, key Key, w Window, n float64, c Consistency) (total float64, err error)

	// Get returns the current window total, on the same basis as Counters.Get.
	Get(ctx context.Context, key Key, w Window, c Consistency) (total float64, err error)

	// IncrByIfBelow adds n only if the window total afterwards is at or below limit,
	// as one atomic step, and reports whether it added. It is always Strict. n must be
	// a finite number greater than zero, and limit a finite number
	// (ErrInvalidAmount otherwise). When it doesn't add, total is the unchanged window
	// total.
	IncrByIfBelow(ctx context.Context, key Key, w Window, n, limit float64) (total float64, added bool, err error)

	// Reset sets the current window's total to zero, on the same terms as
	// Counters.Reset.
	Reset(ctx context.Context, key Key, w Window) error
}
