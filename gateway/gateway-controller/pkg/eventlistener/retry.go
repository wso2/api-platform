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
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

const (
	retryBaseDelay = 2 * time.Second
	retryMaxDelay  = time.Minute
)

// renderRetries replays events that could not render during an outage.
// The timer reads and renders the latest artifact off the listener loop to
// avoid blocking live events on a dependency that is still unavailable.
type renderRetries struct {
	mu       sync.Mutex
	attempts map[string]int
	queued   map[string]uint64
	changes  map[string]uint64
	nextGen  uint64
	ch       chan eventhub.Event
	probes   chan struct{}
	base     time.Duration
	max      time.Duration
}

func newRenderRetries() *renderRetries {
	return &renderRetries{
		attempts: map[string]int{},
		queued:   map[string]uint64{},
		changes:  map[string]uint64{},
		ch:       make(chan eventhub.Event, 64),
		probes:   make(chan struct{}, 8),
		base:     retryBaseDelay,
		max:      retryMaxDelay,
	}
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

var errReplicaRead = errors.New("could not verify the current artifact after rendering")

// queueSecretRefresh coalesces with any pending probe. A successful probe
// always queues a fresh database read, even if another rotation raced it.
func (l *EventListener) queueSecretRefresh(event eventhub.Event) {
	r := l.retries
	key := retryKey(event)
	r.mu.Lock()
	if r.queued[key] != 0 {
		r.mu.Unlock()
		return
	}
	r.nextGen++
	gen := r.nextGen
	r.queued[key] = gen
	r.attempts[key] = 1
	r.mu.Unlock()
	go l.fireRetry(key, event, gen)
}

// retryIfUnavailable schedules a replay of event when err says a secret store
// was unavailable, and reports whether it did. Only one replay per entity is
// pending at a time.
func (l *EventListener) retryIfUnavailable(event eventhub.Event, err error) bool {
	if l.retries == nil {
		return false
	}
	if errors.Is(err, errReplicaRead) {
		l.scheduleRetry(event, "Artifact verification failed; will retry", err)
		return true
	}
	if !utils.TemporarySecretFailure(err) {
		return false
	}
	l.scheduleRetry(event, "Secret store unavailable; will retry the event", err)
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
	l.scheduleRetry(event, "Could not read the stored artifact for a replayed event; will retry", err)
	return true
}

// scheduleRetry coalesces failures for an entity. A failure recorded while
// the timer checks an older revision invalidates that check.
func (l *EventListener) scheduleRetry(event eventhub.Event, msg string, err error) {
	key := retryKey(event)
	r := l.retries
	r.mu.Lock()
	if r.queued[key] != 0 {
		r.changes[key]++
		r.mu.Unlock()
		return
	}
	r.attempts[key]++
	attempt := r.attempts[key]
	r.nextGen++
	gen := r.nextGen
	r.queued[key] = gen
	r.mu.Unlock()

	replay := event
	replay.Action = "UPDATE"
	l.queueRetryTimer(key, replay, gen, attempt, msg, err)
}

func (l *EventListener) queueRetryTimer(key string, replay eventhub.Event, gen uint64, attempt int, msg string, err error) {
	delay := l.retries.delay(attempt)
	l.logger.Warn(msg,
		slog.String("event_type", string(replay.EventType)),
		slog.String("entity_id", replay.EntityID),
		slog.Int("attempt", attempt),
		slog.Duration("retry_in", delay),
		slog.Any("error", err))
	time.AfterFunc(delay, func() { l.fireRetry(key, replay, gen) })
}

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
	change := r.changes[key]
	r.mu.Unlock()

	// Bound concurrent vault calls during a shared rotation. Never wait
	// for a worker slot on the EventHub loop.
	select {
	case r.probes <- struct{}{}:
	case <-l.ctx.Done():
		return
	}
	r.mu.Lock()
	current := r.queued[key] == gen
	r.mu.Unlock()
	if !current {
		<-r.probes
		return
	}
	deleted, err := l.checkReplayDependencies(replay.EntityID)
	<-r.probes

	r.mu.Lock()
	if r.queued[key] != gen {
		r.mu.Unlock()
		return
	}
	if r.changes[key] != change || err != nil {
		if err != nil {
			r.attempts[key]++
		}
		attempt := r.attempts[key]
		r.mu.Unlock()
		l.queueRetryTimer(key, replay, gen, attempt, "Replay dependencies changed or remain unavailable; will retry", err)
		return
	}
	if !deleted && l.ctx.Err() == nil {
		// Publish while the check's generation is still current. A full
		// channel gets another check before its eventual publication.
		select {
		case r.ch <- replay:
		default:
			attempt := r.attempts[key]
			r.mu.Unlock()
			l.queueRetryTimer(key, replay, gen, attempt, "Replay queue full; will retry", nil)
			return
		}
	}
	delete(r.queued, key)
	delete(r.changes, key)
	if deleted {
		delete(r.attempts, key)
	}
	r.mu.Unlock()
}

// checkReplayDependencies uses a fresh row even when an older revision's
// dependency is still failing. Permanent render errors go to the regular
// handler, which applies its normal refusal and error handling.
func (l *EventListener) checkReplayDependencies(entityID string) (deleted bool, err error) {
	cfg, err := l.db.GetConfig(entityID)
	if storage.IsNotFoundError(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if cfg.Kind == models.KindLlmProvider || cfg.Kind == models.KindLlmProxy {
		if err := l.hydrateLLMConfig(cfg); err != nil {
			if errors.Is(err, utils.ErrLLMDependencyRead) {
				return false, err
			}
			return false, nil
		}
	}
	if cfg.DesiredState != models.StateUndeployed {
		if cfg.Kind == models.KindModelEndpoint {
			if err := l.probeModelEndpointDependencies(cfg); err != nil {
				return false, err
			}
		}
		// Stored MCP rows carry only the source form; rebuild the rendered form
		// so its secrets are checked here, off the listener loop. A hydration
		// failure is permanent and is left to the regular handler.
		if cfg.Kind == string(api.MCPProxyConfigurationKindMcp) {
			if err := utils.HydrateStoredMCPConfig(cfg, l.policyVersionResolver); err != nil {
				return false, nil
			}
		}
		if err := templateengine.RenderSpec(cfg, l.secretResolver, l.logger); utils.TemporarySecretFailure(err) {
			return false, err
		}
	}
	return false, nil
}

// probeModelEndpointDependencies reads provider credentials for every deployed
// Model served by an endpoint. This keeps replay deferred when a provider
// secret is unavailable even though the endpoint itself has no secret fields.
func (l *EventListener) probeModelEndpointDependencies(endpoint *models.StoredConfig) error {
	_, ok := endpoint.SourceConfiguration.(api.ModelEndpointConfiguration)
	if !ok {
		return nil
	}
	configs, err := l.db.GetAllConfigsByKind(models.KindModel)
	if err != nil {
		return err
	}
	lookup := utils.NewDBModelLookup(l.db, l.policyDefinitions, l.secretResolver)
	for _, cfg := range configs {
		if cfg.DesiredState != models.StateDeployed {
			continue
		}
		model, ok := cfg.SourceConfiguration.(api.ModelConfiguration)
		if !ok || !models.ModelNamesEndpoint(model.Spec, endpoint.Handle) {
			continue
		}
		for _, provider := range models.ModelTargetProviderIDs(model.Spec) {
			if _, err := lookup.Provider(provider); err != nil && utils.TemporarySecretFailure(err) {
				return err
			}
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
	delete(l.retries.changes, key)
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
		l.scheduleRetry(event, "Secret store unavailable at startup; will apply the artifact once it recovers", vault.ErrUnavailable)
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
	case models.KindModel:
		return eventhub.EventTypeModel, true
	case models.KindModelEndpoint:
		return eventhub.EventTypeModelEndpoint, true
	case models.KindAgent:
		return eventhub.EventTypeAgent, true
	default:
		return "", false
	}
}
