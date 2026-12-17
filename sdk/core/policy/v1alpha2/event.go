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
)

// Event is one noteworthy decision a policy made for the current request, such
// as a guardrail blocking or redacting content. The policy engine writes it to
// the policy event outputs and adds it to the policy's span in the request's
// trace, adding the correlation fields (request id, API, policy, direction,
// trace ids) itself.
//
// Keys in Attrs belong to the policy. Use the policy's own namespace for its
// fields ("ratelimit.quota"), the shared "guardrail.*" keys for a guardrail's
// outcome, action, matched items, count and failure, and a provider's namespace
// for provider-specific ids ("aws.bedrock.guardrail.id"). A key that collides
// with an envelope key the engine adds (for example "request_id") is dropped.
//
// Example, a guardrail that anonymised two email addresses:
//
//	policy.RecordEvent(ctx, policy.Event{
//		Name: "guardrail.evaluation",
//		Attrs: []slog.Attr{
//			slog.String("guardrail.outcome", "INTERVENED"),
//			slog.String("guardrail.action", "ANONYMIZE"),
//			slog.Any("guardrail.matched", []string{"pii:EMAIL=2"}),
//			slog.Int("guardrail.count", 2),
//		},
//	})
type Event struct {
	// Name is required: dotted, lower case and stable, for example
	// "guardrail.evaluation". It becomes the record's "event" field and the
	// span event name.
	Name string

	// Attrs are the policy's own fields. They must be content-free: types,
	// configured names, counts and ids only, never request or response
	// content, matched text, masked values or credentials.
	Attrs []slog.Attr

	// Content holds content-bearing fields. The engine never writes them to
	// the outputs or the trace in this release.
	Content []slog.Attr

	// Pass marks a clean pass (the policy ran and found nothing). It is always
	// added to the span, and written to the outputs only when the operator
	// turns on policy_engine.policy_events.include_passes.
	Pass bool
}

// EventRecorder receives events for one policy call. It is implemented by the
// policy engine; policies use RecordEvent instead of calling it directly.
type EventRecorder interface {
	RecordEvent(ctx context.Context, e Event)
}

type eventRecorderKey struct{}

// WithEventRecorder returns a copy of ctx carrying r. The policy engine calls
// it before each policy call; policies do not.
func WithEventRecorder(ctx context.Context, r EventRecorder) context.Context {
	return context.WithValue(ctx, eventRecorderKey{}, r)
}

// RecordEvent reports e to the recorder carried by ctx. Call it with the ctx
// the engine handed to the current phase; a ctx from another phase or request
// records against the wrong request. It is a no-op when ctx carries no
// recorder (an older engine, a unit test), never blocks on I/O and never
// returns an error.
func RecordEvent(ctx context.Context, e Event) {
	if ctx == nil {
		return
	}
	if r, ok := ctx.Value(eventRecorderKey{}).(EventRecorder); ok && r != nil {
		r.RecordEvent(ctx, e)
	}
}
