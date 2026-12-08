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

package analytics

import (
	"context"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"
)

type recordingPublisher struct {
	mu     sync.Mutex
	events []Event
}

func (p *recordingPublisher) Publish(ev Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, ev)
}

func (p *recordingPublisher) topics() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	topics := make([]string, len(p.events))
	for i, ev := range p.events {
		topics[i] = ev.Topic
	}
	return topics
}

type panickingPublisher struct{}

func (panickingPublisher) Publish(Event) { panic("publisher failed") }

func useDefault(t *testing.T, publishers ...Publisher) {
	t.Helper()
	SetDefault(publishers...)
	t.Cleanup(func() { SetDefault() })
}

func TestRecord_GivesEveryPublisherEachEventInOrder(t *testing.T) {
	first, second := &recordingPublisher{}, &recordingPublisher{}
	useDefault(t, first, second)

	for _, topic := range []string{"a", "b", "c"} {
		Record(Event{Kind: KindDelivery, Topic: topic})
	}

	for name, p := range map[string]*recordingPublisher{"first": first, "second": second} {
		if got := p.topics(); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
			t.Errorf("%s publisher got %v, want [a b c]", name, got)
		}
	}
}

func TestRecord_APanickingPublisherDoesNotStopTheOthers(t *testing.T) {
	healthy := &recordingPublisher{}
	useDefault(t, panickingPublisher{}, healthy)

	Record(Event{Topic: "first"})
	Record(Event{Topic: "second"})

	if got := healthy.topics(); len(got) != 2 {
		t.Errorf("healthy publisher got %v, want both events", got)
	}
}

func TestRecord_StampsTheTimeOnlyWhenMissing(t *testing.T) {
	p := &recordingPublisher{}
	useDefault(t, p)
	set := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)

	before := time.Now()
	Record(Event{Topic: "unset"})
	Record(Event{Topic: "set", Time: set})

	if got := p.events[0].Time; got.Before(before) || got.Location() != time.UTC {
		t.Errorf("unset time = %v, want now in UTC", got)
	}
	if got := p.events[1].Time; !got.Equal(set) {
		t.Errorf("set time = %v, want it kept as %v", got, set)
	}
}

func TestRecord_DoesNothingWhileAnalyticsIsOff(t *testing.T) {
	p := &recordingPublisher{}
	SetDefault()
	Record(Event{Topic: "before"}) // must not panic with analytics off

	useDefault(t, p)
	Record(Event{Topic: "on"})
	SetDefault()
	Record(Event{Topic: "after"})

	if got := p.topics(); len(got) != 1 || got[0] != "on" {
		t.Errorf("publisher got %v, want [on]", got)
	}
}

func TestOutcomeOf_OnlyA2xxIsASuccess(t *testing.T) {
	tests := []struct {
		status int
		want   Outcome
	}{
		{200, OutcomeSuccess},
		{202, OutcomeSuccess},
		{299, OutcomeSuccess},
		{0, OutcomeFailed},
		{199, OutcomeFailed},
		{300, OutcomeFailed},
		{404, OutcomeFailed},
		{500, OutcomeFailed},
	}
	for _, tt := range tests {
		if got := OutcomeOf(tt.status); got != tt.want {
			t.Errorf("OutcomeOf(%d) = %q, want %q", tt.status, got, tt.want)
		}
	}
}

func TestTraceID_IsEmptyWithoutASpanAndTheTraceIDWithOne(t *testing.T) {
	if got := TraceID(context.Background()); got != "" {
		t.Errorf("TraceID without a span = %q, want empty", got)
	}

	traceID := trace.TraceID{0x4b, 0xf9, 0x2f, 0x35, 0x77, 0xb3, 0x4d, 0xa6, 0xa3, 0xce, 0x92, 0x9d, 0x0e, 0x0e, 0x47, 0x36}
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: trace.SpanID{1}})
	ctx := trace.ContextWithSpanContext(context.Background(), sc)
	if got, want := TraceID(ctx), "4bf92f3577b34da6a3ce929d0e0e4736"; got != want {
		t.Errorf("TraceID = %q, want %q", got, want)
	}
}
