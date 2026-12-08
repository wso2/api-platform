// --------------------------------------------------------------------
// Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.
// --------------------------------------------------------------------

// Package analytics records WebSub and WebBroker events for publishers such as
// Moesif. Recording never blocks the caller.
package analytics

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

// Publisher sends events to one analytics backend. Publish runs on the request
// or delivery goroutine, so it must return at once and never wait.
type Publisher interface {
	Publish(ev Event)
}

// Closer is implemented by publishers that buffer events and must flush them
// on shutdown.
type Closer interface {
	Close(ctx context.Context) error
}

var current atomic.Pointer[[]Publisher]

// SetDefault makes publishers receive every recorded event; none turns
// recording off.
func SetDefault(publishers ...Publisher) {
	if len(publishers) == 0 {
		current.Store(nil)
		return
	}
	current.Store(&publishers)
}

// Record gives ev to each publisher, stamping the current time if it has none.
// It does nothing when analytics is off.
func Record(ev Event) {
	publishers := current.Load()
	if publishers == nil {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	for _, p := range *publishers {
		publish(p, ev)
	}
}

func publish(p Publisher, ev Event) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Analytics publisher panicked", "panic", r)
		}
	}()
	p.Publish(ev)
}
