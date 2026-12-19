/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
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

package policyv1alpha2

import (
	"context"
	"log/slog"
	"testing"
)

type fakeRecorder struct{ got []Event }

func (f *fakeRecorder) RecordEvent(_ context.Context, e Event) { f.got = append(f.got, e) }

func TestRecordEventWithoutRecorderIsNoop(t *testing.T) {
	RecordEvent(context.Background(), Event{Name: "guardrail.evaluation"})
	RecordEvent(nil, Event{Name: "guardrail.evaluation"}) //nolint:staticcheck // nil ctx must not panic
}

func TestRecordEventReachesRecorder(t *testing.T) {
	r := &fakeRecorder{}
	ctx := WithEventRecorder(context.Background(), r)
	e := Event{
		Name:    "guardrail.evaluation",
		Attrs:   []slog.Attr{slog.String("guardrail.outcome", "NONE")},
		Content: []slog.Attr{slog.String("body", "secret")},
		Pass:    true,
	}
	RecordEvent(ctx, e)
	if len(r.got) != 1 {
		t.Fatalf("got %d events, want 1", len(r.got))
	}
	got := r.got[0]
	if got.Name != e.Name || !got.Pass || len(got.Attrs) != 1 || len(got.Content) != 1 {
		t.Fatalf("event changed on the way: %+v", got)
	}
}

func TestRecordEventFoundFromDerivedContext(t *testing.T) {
	r := &fakeRecorder{}
	type k struct{}
	ctx, cancel := context.WithCancel(WithEventRecorder(context.Background(), r))
	defer cancel()
	RecordEvent(context.WithValue(ctx, k{}, 1), Event{Name: "x.y"})
	if len(r.got) != 1 {
		t.Fatalf("recorder not found from derived ctx")
	}
}
