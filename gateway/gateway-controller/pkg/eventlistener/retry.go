/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package eventlistener

import (
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

const (
	retryBaseDelay = 2 * time.Second
	retryMaxDelay  = time.Minute
)

// renderRetries replays create/update events whose render failed because a
// secret store was unavailable. The event cursor has already moved past such
// an event, so without a replay the replica keeps its old config until the
// next change. A replay goes through the normal handler, which re-reads the
// latest stored revision, so it never applies a stale one. Nothing is applied
// until the render succeeds, so the artifact is never served unresolved.
//
// Replays share the listener loop with live events, so a replay must not wait
// on a store that is still down. Before a replay is queued, the references
// that were unavailable are read again off the loop, and the replay goes back
// on the loop only once they answer.
type renderRetries struct {
	mu       sync.Mutex
	attempts map[string]int
	// queued holds the generation of each entity's pending timer. A timer
	// whose generation is no longer current was cleared or replaced, and
	// leaves the entity's state alone.
	queued  map[string]uint64
	nextGen uint64
	// refs holds, per entity, the references that the latest failed render
	// could not read. The pending timer probes these.
	refs map[string][]string
	ch   chan eventhub.Event
	base time.Duration
	max  time.Duration

	// unavailable collects the references the event being handled could not
	// read because their store was unavailable. Only the listener loop renders,
	// so it belongs to the event in progress.
	unavailable []string
}

func newRenderRetries() *renderRetries {
	return &renderRetries{
		attempts: map[string]int{},
		queued:   map[string]uint64{},
		refs:     map[string][]string{},
		ch:       make(chan eventhub.Event, 64),
		base:     retryBaseDelay,
		max:      retryMaxDelay,
	}
}

// recordingResolver notes each reference whose store was unavailable.
type recordingResolver struct {
	inner funcs.SecretResolver
	r     *renderRetries
}

func (rr recordingResolver) Resolve(reference string) (string, error) {
	value, err := rr.inner.Resolve(reference)
	if errors.Is(err, vault.ErrUnavailable) {
		rr.r.mu.Lock()
		rr.r.unavailable = append(rr.r.unavailable, reference)
		rr.r.mu.Unlock()
	}
	return value, err
}

// renderResolver is the resolver the listener renders artifacts with.
func (l *EventListener) renderResolver() funcs.SecretResolver {
	if l.retries == nil || l.secretResolver == nil {
		return l.secretResolver
	}
	return recordingResolver{inner: l.secretResolver, r: l.retries}
}

// takeUnavailable returns and forgets the references recorded so far.
func (r *renderRetries) takeUnavailable() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	refs := r.unavailable
	r.unavailable = nil
	return refs
}

func retryKey(event eventhub.Event) string {
	return string(event.EventType) + "/" + event.EntityID
}

// delay doubles from base per attempt and stops growing at max.
func (r *renderRetries) delay(attempt int) time.Duration {
	d := r.base
	for i := 1; i < attempt && d < r.max; i++ {
		d *= 2
	}
	return min(d, r.max)
}

// retryIfUnavailable schedules a replay of event when err says a secret store
// was unavailable, and reports whether it did. Only one replay per entity is
// pending at a time.
func (l *EventListener) retryIfUnavailable(event eventhub.Event, err error) bool {
	if l.retries == nil || !errors.Is(err, vault.ErrUnavailable) {
		return false
	}
	l.scheduleRetry(event, l.retries.takeUnavailable(), "Secret store unavailable; will retry the event", err)
	return true
}

// retryIfLoadFailed reschedules a pending replay when reading its stored
// artifact failed, and reports whether it did. A replay is the only delivery
// left for that entity, so dropping it on a database error would leave the old
// config active after the database and the secret store recover. A missing
// row means the entity was deleted, which ends the retry. Any other read error
// is treated as transient. Events for entities with no pending replay are left
// to the caller.
func (l *EventListener) retryIfLoadFailed(event eventhub.Event, err error) bool {
	if l.retries == nil {
		return false
	}
	if storage.IsNotFoundError(err) {
		l.clearRetry(event)
		return false
	}
	l.retries.mu.Lock()
	pending := l.retries.attempts[retryKey(event)] > 0
	l.retries.mu.Unlock()
	if !pending {
		return false
	}
	l.scheduleRetry(event, nil, "Could not read the stored artifact for a replayed event; will retry", err)
	return true
}

// scheduleRetry replays event after a backoff, unless a replay for the same
// entity is already pending. refs are the references the latest render could
// not read; they replace any recorded earlier, so a pending timer waits on the
// latest revision's references. nil keeps the recorded ones.
func (l *EventListener) scheduleRetry(event eventhub.Event, refs []string, msg string, err error) {
	key := retryKey(event)
	r := l.retries
	r.mu.Lock()
	if refs != nil {
		r.refs[key] = refs
	}
	if r.queued[key] != 0 {
		r.mu.Unlock()
		return
	}
	r.attempts[key]++
	attempt := r.attempts[key]
	r.nextGen++
	gen := r.nextGen
	r.queued[key] = gen
	r.mu.Unlock()

	delay := r.delay(attempt)
	l.logger.Warn(msg,
		slog.String("event_type", string(event.EventType)),
		slog.String("entity_id", event.EntityID),
		slog.Int("attempt", attempt),
		slog.Duration("retry_in", delay),
		slog.Any("error", err))

	replay := eventhub.Event{
		EventType: event.EventType,
		Action:    "UPDATE",
		EntityID:  event.EntityID,
		EventID:   event.EventID,
	}
	time.AfterFunc(delay, func() { l.fireRetry(key, replay, gen) })
}

// fireRetry runs on the retry timer, off the listener loop. It queues the
// replay once the references that were unavailable can be read again, and
// otherwise backs off again without touching the loop. A replay whose entity
// was applied or deleted in the meantime is dropped: clearing it retired this
// timer's generation.
func (l *EventListener) fireRetry(key string, replay eventhub.Event, gen uint64) {
	r := l.retries
	if l.ctx.Err() != nil {
		return
	}
	r.mu.Lock()
	if r.queued[key] != gen {
		r.mu.Unlock()
		return
	}
	refs := r.refs[key]
	r.mu.Unlock()

	probeErr := l.probeReferences(refs)

	r.mu.Lock()
	if r.queued[key] != gen {
		r.mu.Unlock()
		return
	}
	delete(r.queued, key)
	r.mu.Unlock()
	if probeErr != nil {
		l.scheduleRetry(replay, nil, "Secret store still unavailable; will retry the event", probeErr)
		return
	}
	select {
	case r.ch <- replay:
	case <-l.ctx.Done():
	}
}

// probeReferences reads each reference and returns the first error that says
// its store is still unavailable. Any other result is left for the replay to
// report. Each read is bounded by its adapter's request timeout.
func (l *EventListener) probeReferences(refs []string) error {
	for _, ref := range refs {
		if l.ctx.Err() != nil {
			return l.ctx.Err()
		}
		if _, err := l.secretResolver.Resolve(ref); errors.Is(err, vault.ErrUnavailable) {
			return err
		}
	}
	return nil
}

// clearRetry forgets the backoff for an entity once its event was applied or
// the entity was deleted.
func (l *EventListener) clearRetry(event eventhub.Event) {
	if l.retries == nil {
		return
	}
	key := retryKey(event)
	l.retries.mu.Lock()
	delete(l.retries.attempts, key)
	delete(l.retries.queued, key) // retires the pending timer, if any
	delete(l.retries.refs, key)
	l.retries.mu.Unlock()
}

// RetryDeferred queues stored artifacts that startup left out because a secret
// store was unavailable. Each is applied through the normal event handler once
// its secrets resolve. Call it after Start.
func (l *EventListener) RetryDeferred(configs []*models.StoredConfig) {
	if l.retries == nil {
		return
	}
	for _, cfg := range configs {
		eventType, ok := eventTypeForKind(cfg.Kind)
		if !ok {
			continue
		}
		event := eventhub.Event{EventType: eventType, Action: "UPDATE", EntityID: cfg.UUID, EventID: "startup-deferred"}
		l.scheduleRetry(event, nil, "Secret store unavailable at startup; will apply the artifact once it recovers", vault.ErrUnavailable)
	}
}

func eventTypeForKind(kind string) (eventhub.EventType, bool) {
	switch kind {
	case models.KindRestApi, models.KindGraphQLApi:
		return eventhub.EventTypeAPI, true
	case models.KindMcp:
		return eventhub.EventTypeMCPProxy, true
	case models.KindLlmProvider:
		return eventhub.EventTypeLLMProvider, true
	case models.KindLlmProxy:
		return eventhub.EventTypeLLMProxy, true
	case models.KindAgent:
		return eventhub.EventTypeAgent, true
	default:
		return "", false
	}
}
