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

import "errors"

// Every error the store returns is one of these sentinels, or wraps one, so a policy
// checks it with errors.Is. No error message contains a value or a raw key.
var (
	// ErrInvalidKey means the key breaks the key rules: no parts, an empty key, more
	// than MaxKeyBytes bytes, or a control character in a part.
	ErrInvalidKey = errors.New("state: invalid key")

	// ErrValueTooLarge means the value is larger than the operator's maximum value
	// size. Nothing is stored.
	ErrValueTooLarge = errors.New("state: value too large")

	// ErrPermission means the policy neither owns nor lists the shared state it asked
	// for, or it tried to write, delete, set-if-absent, increment, reset a counter or
	// call the object cache's GetOrLoad where it has read-only access.
	ErrPermission = errors.New("state: permission denied")

	// ErrFull means a single entry is larger than its state's quota or the global
	// ceiling, so no eviction can ever make room for it. Retrying never helps.
	ErrFull = errors.New("state: entry larger than the state can hold")

	// ErrEvictionLimit means the write reached the per-write eviction limit before it
	// fit, usually because other writes took the freed room at the same time.
	// Nothing is stored. The write may succeed if retried; a policy that only caches
	// can carry on without storing.
	ErrEvictionLimit = errors.New("state: eviction limit reached")

	// ErrLoadTimeout means a GetOrLoad loader ran longer than the operator's loader
	// timeout. Nothing is cached.
	ErrLoadTimeout = errors.New("state: loader timed out")

	// ErrLoaderPanic means a GetOrLoad loader panicked. The store recovers the panic,
	// so the Policy Engine keeps running, and returns this error to every caller
	// waiting on that load. Nothing is cached, and nothing from the panic is in the
	// error, since it could hold a key or a value.
	ErrLoaderPanic = errors.New("state: loader panicked")

	// ErrUnavailable means the operator chose the fail_closed failure mode and the
	// store couldn't serve the operation, because it has stopped sending operations to
	// the distributed store or because the distributed store failed or didn't answer
	// this one in time. The operation's outcome is unknown, and the policy decides how
	// to respond.
	ErrUnavailable = errors.New("state: store unavailable")

	// ErrInvalidWindow means a counter's window is unusable: the zero Window, a fixed
	// window whose size is zero or negative, a calendar window with an unknown period
	// or with a Size set, or a calendar window whose zone is time.Local or a name the
	// IANA time zone database doesn't hold. Window.Validate returns it.
	ErrInvalidWindow = errors.New("state: invalid counter window")

	// ErrInvalidAmount means IncrByIfBelow was given an amount of zero or less, or a
	// float counter was given an amount or an IncrByIfBelow limit, or would reach a
	// total, that isn't a finite number. Nothing changes.
	ErrInvalidAmount = errors.New("state: invalid counter amount")

	// ErrOverflow means an increment would take a whole-amount counter's total past
	// the int64 range. Nothing changes.
	ErrOverflow = errors.New("state: counter total out of range")
)
