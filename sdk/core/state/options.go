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

import "time"

// EntryOption sets how one key-value or object-cache entry is stored.
type EntryOption func(*EntryOptions)

// EntryOptions holds the options a policy passed for one entry. The Policy Engine
// reads them with ResolveOptions; a policy uses WithTTL and WithJitter.
type EntryOptions struct {
	// TTL is the requested time-to-live. Zero or less means the operator default.
	// The store clamps a TTL above the operator maximum.
	TTL time.Duration
	// Jitter is the most random time the store adds to the effective TTL, so
	// entries written together don't expire together. Zero or less adds none.
	Jitter time.Duration
}

// WithTTL requests a time-to-live. d <= 0 applies the operator default, and a d
// above the operator maximum is clamped to it.
func WithTTL(d time.Duration) EntryOption {
	return func(o *EntryOptions) { o.TTL = d }
}

// WithJitter adds a random duration between 0 and d to the effective time-to-live.
func WithJitter(d time.Duration) EntryOption {
	return func(o *EntryOptions) { o.Jitter = d }
}

// ResolveOptions applies opts in order, so a later option overrides an earlier one,
// and returns the result. Nil options are ignored.
func ResolveOptions(opts ...EntryOption) EntryOptions {
	var o EntryOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	return o
}
