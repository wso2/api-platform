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
	"math"
	"strings"
	"testing"
	"time"
)

func TestValidName(t *testing.T) {
	valid := []string{"a", "model-health", "tenant-flags", "x1", "0", "-", strings.Repeat("a", MaxNameLength)}
	invalid := []string{"", "Model_Health", "model_health", "Model", "a b", "a.b", "a:b", "café", strings.Repeat("a", MaxNameLength+1)}
	for _, n := range valid {
		if !ValidName(n) {
			t.Errorf("ValidName(%q) = false, want true", n)
		}
	}
	for _, n := range invalid {
		if ValidName(n) {
			t.Errorf("ValidName(%q) = true, want false", n)
		}
	}
}

func TestAccessString(t *testing.T) {
	for a, want := range map[Access]string{AccessNone: "none", ReadOnly: "read-only", ReadWrite: "read-write", Access(9): "unknown"} {
		if got := a.String(); got != want {
			t.Errorf("Access(%d).String() = %q, want %q", int(a), got, want)
		}
	}
}

func TestResolveOptions(t *testing.T) {
	if got := ResolveOptions(); got != (EntryOptions{}) {
		t.Errorf("ResolveOptions() = %+v, want zero", got)
	}
	got := ResolveOptions(WithTTL(time.Minute), nil, WithJitter(time.Second), WithTTL(2*time.Minute))
	want := EntryOptions{TTL: 2 * time.Minute, Jitter: time.Second}
	if got != want {
		t.Errorf("ResolveOptions(...) = %+v, want %+v (later options override earlier ones)", got, want)
	}
}

// T197 (FR-020a): WithTTL(NoExpiry) resolves to NoExpiry, and WithJitter beside it
// leaves the TTL as it is; the store decides what the jitter means.
func TestResolveOptionsNoExpiry(t *testing.T) {
	if NoExpiry <= 0 || NoExpiry != time.Duration(math.MaxInt64) {
		t.Fatalf("NoExpiry = %d, want the largest time.Duration", NoExpiry)
	}
	for _, opts := range [][]EntryOption{
		{WithTTL(NoExpiry)},
		{WithTTL(NoExpiry), WithJitter(time.Minute)},
		{WithJitter(time.Minute), WithTTL(NoExpiry)},
	} {
		if got := ResolveOptions(opts...).TTL; got != NoExpiry {
			t.Errorf("ResolveOptions(...).TTL = %v, want NoExpiry", got)
		}
	}
}
