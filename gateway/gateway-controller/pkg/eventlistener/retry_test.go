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
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/common/eventhub"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

// flakyResolver is unavailable until up is set.
type flakyResolver struct {
	up    atomic.Bool
	calls atomic.Int64
}

func (f *flakyResolver) Resolve(string) (string, error) {
	f.calls.Add(1)
	if !f.up.Load() {
		return "", fmt.Errorf("%w: request to openbao failed", vault.ErrUnavailable)
	}
	return "https://backend.example.com", nil
}

func newRetryingListener(t *testing.T, store *storage.ConfigStore, db storage.Storage, resolver funcs.SecretResolver) *EventListener {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := newRenderRetries()
	r.base, r.max = 10*time.Millisecond, 20*time.Millisecond
	if db == nil {
		db = retryTestStorage{get: func(string) (*models.StoredConfig, error) {
			return &models.StoredConfig{Kind: models.KindRestApi}, nil
		}}
	}
	return &EventListener{store: store, db: db, logger: newTestLogger(), secretResolver: resolver,
		retries: r, ctx: ctx, cancel: cancel}
}

func TestReplica_RetriesUntilSecretStoreRecoversAndAppliesLatestRevision(t *testing.T) {
	store := storage.NewConfigStore()
	db := setupSQLiteDBForEventListenerTests(t)
	cfg := testRestStoredConfig("api-retry-id", "retry-api", "Retry API", "v1.0.0", models.StateDeployed)
	restAPI := cfg.SourceConfiguration.(api.RestAPI)
	restAPI.Spec.Upstream.Main.Url = stringPtr(`{{ secret "vault://bao/apps/backend" }}`)
	cfg.Configuration, cfg.SourceConfiguration = restAPI, restAPI
	require.NoError(t, db.SaveConfig(cfg))

	resolver := &flakyResolver{}
	listener := newRetryingListener(t, store, db, resolver)
	listener.handleEvent(eventhub.Event{EventType: eventhub.EventTypeAPI, Action: "CREATE", EntityID: cfg.UUID, EventID: "e1"})

	_, err := store.Get(cfg.UUID)
	assert.True(t, storage.IsNotFoundError(err), "nothing is applied while the secret is unreadable")

	// While the store stays down, the probe keeps backing off off the loop:
	// no replay reaches the listener loop.
	select {
	case <-listener.retries.ch:
		t.Fatal("a replay reached the loop while its secret store was still down")
	case <-time.After(100 * time.Millisecond):
	}
	assert.Greater(t, resolver.calls.Load(), int64(1), "the probe re-read the unavailable reference")

	// A newer revision lands while the store is down; the replay must apply it.
	latest := testRestStoredConfig(cfg.UUID, cfg.Handle, "Retry API v2", cfg.Version, models.StateDeployed)
	latest.Configuration, latest.SourceConfiguration = restAPI, restAPI
	require.NoError(t, db.UpdateConfig(latest))
	resolver.up.Store(true)

	var replay eventhub.Event
	select {
	case replay = <-listener.retries.ch:
	case <-time.After(time.Second):
		t.Fatal("no replay after the store recovered")
	}
	listener.handleEvent(replay)

	stored, err := store.Get(cfg.UUID)
	require.NoError(t, err)
	assert.Equal(t, "Retry API v2", stored.DisplayName, "the replay re-reads the latest stored revision")
	rendered := stored.Configuration.(api.RestAPI)
	assert.Equal(t, "https://backend.example.com", *rendered.Spec.Upstream.Main.Url)
	listener.retries.mu.Lock()
	defer listener.retries.mu.Unlock()
	assert.Empty(t, listener.retries.attempts, "backoff is cleared once applied")
}

func TestRetryIfUnavailable_IgnoresOtherErrorsAndCoalesces(t *testing.T) {
	listener := newRetryingListener(t, nil, nil, &flakyResolver{})
	event := eventhub.Event{EventType: eventhub.EventTypeAPI, EntityID: "a"}

	assert.False(t, listener.retryIfUnavailable(event, errors.New("secret not found")),
		"a bad config is not retried")
	assert.True(t, listener.retryIfUnavailable(event, vault.ErrUnavailable))
	assert.True(t, listener.retryIfUnavailable(event, vault.ErrUnavailable))

	<-listener.retries.ch
	select {
	case <-listener.retries.ch:
		t.Fatal("only one replay per entity is pending")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestRenderRetries_DelayIsBounded(t *testing.T) {
	r := newRenderRetries()
	assert.Equal(t, retryBaseDelay, r.delay(1))
	assert.Equal(t, 2*retryBaseDelay, r.delay(2))
	assert.Equal(t, retryMaxDelay, r.delay(50))
}

func TestRetryDeferred_WaitsOffLoopForStartupSecret(t *testing.T) {
	db := setupSQLiteDBForEventListenerTests(t)
	cfg := retryRESTConfig("startup-retry", "vault://bao/startup")
	require.NoError(t, db.SaveConfig(cfg))
	resolver := &flakyResolver{}
	listener := newRetryingListener(t, storage.NewConfigStore(), db, resolver)
	listener.RetryDeferred([]*models.StoredConfig{
		cfg, {UUID: "unsupported", Kind: models.KindWebSubApi},
	})

	require.Eventually(t, func() bool { return resolver.calls.Load() >= 2 }, time.Second, time.Millisecond)
	select {
	case <-listener.retries.ch:
		t.Fatal("a startup replay reached the listener during the outage")
	default:
	}
	resolver.up.Store(true)
	awaitReplay(t, listener, "the startup replay did not reach the listener after recovery")
}

func TestRetryIfLoadFailed_ReschedulesOnlyPendingReplays(t *testing.T) {
	listener := newRetryingListener(t, nil, nil, &flakyResolver{})
	event := eventhub.Event{EventType: eventhub.EventTypeAgent, Action: "UPDATE", EntityID: "agent-1"}
	dbErr := fmt.Errorf("%w: connection refused", storage.ErrDatabaseUnavailable)

	assert.False(t, listener.retryIfLoadFailed(event, dbErr), "an entity with no pending replay is not retried")

	// A secret store outage starts a replay; the replay then hits a database error.
	require.True(t, listener.retryIfUnavailable(event, vault.ErrUnavailable))
	replay := <-listener.retries.ch
	assert.True(t, listener.retryIfLoadFailed(replay, dbErr), "a pending replay survives a database error")
	select {
	case <-listener.retries.ch:
	case <-time.After(time.Second):
		t.Fatal("no replay after the database error")
	}

	// A deleted entity ends the retry.
	assert.False(t, listener.retryIfLoadFailed(replay, storage.ErrNotFound))
	listener.retries.mu.Lock()
	defer listener.retries.mu.Unlock()
	assert.Empty(t, listener.retries.attempts)
	assert.Empty(t, listener.retries.queued, "fired replays leave no queued entries")
}

func TestFireRetry_DropsReplayOnceEntityWasApplied(t *testing.T) {
	listener := newRetryingListener(t, nil, nil, &flakyResolver{})
	event := eventhub.Event{EventType: eventhub.EventTypeAPI, EntityID: "a"}
	require.True(t, listener.retryIfUnavailable(event, vault.ErrUnavailable))
	// A live event applied the entity before the timer fired.
	listener.clearRetry(event)

	select {
	case <-listener.retries.ch:
		t.Fatal("a replay was queued for an entity that was already applied")
	case <-time.After(100 * time.Millisecond):
	}
}

type retryTestStorage struct {
	storage.Storage
	get         func(string) (*models.StoredConfig, error)
	providerErr error
}

func (s retryTestStorage) GetConfig(id string) (*models.StoredConfig, error) {
	return s.get(id)
}

func (s retryTestStorage) GetConfigByKindAndHandle(string, string) (*models.StoredConfig, error) {
	return nil, s.providerErr
}

type retryResolverFunc func(string) (string, error)

func (f retryResolverFunc) Resolve(ref string) (string, error) { return f(ref) }

func retryRESTConfig(id, ref string) *models.StoredConfig {
	cfg := testRestStoredConfig(id, id, "Retry API", "v1.0.0", models.StateDeployed)
	apiConfig := cfg.SourceConfiguration.(api.RestAPI)
	apiConfig.Spec.Upstream.Main.Url = stringPtr(`{{ secret "` + ref + `" }}`)
	cfg.Configuration, cfg.SourceConfiguration = apiConfig, apiConfig
	return cfg
}

func awaitReplay(t *testing.T, l *EventListener, why string) {
	t.Helper()
	select {
	case <-l.retries.ch:
	case <-time.After(time.Second):
		t.Fatal(why)
	}
}

// A retry cleared by a successful event must not block the retry a later
// failure schedules for the same entity.
func TestScheduleRetry_ClearedTimerDoesNotSuppressANewRetry(t *testing.T) {
	listener := newRetryingListener(t, nil, nil, &flakyResolver{})
	listener.retries.base, listener.retries.max = 50*time.Millisecond, 50*time.Millisecond
	event := eventhub.Event{EventType: eventhub.EventTypeAPI, EntityID: "a"}

	listener.scheduleRetry(event, "first failure", vault.ErrUnavailable)
	listener.clearRetry(event) // a live update applied the entity
	listener.scheduleRetry(event, "a later failure", vault.ErrUnavailable)

	awaitReplay(t, listener, "the later failure's retry was suppressed by the cleared timer")
}

func TestRetry_DatabaseFailureThenLatestRevision(t *testing.T) {
	var loadAttempts atomic.Int32
	db := retryTestStorage{get: func(id string) (*models.StoredConfig, error) {
		switch loadAttempts.Add(1) {
		case 1:
			return retryRESTConfig(id, "vault://bao/old"), nil
		case 2:
			return nil, storage.ErrDatabaseUnavailable
		default:
			return retryRESTConfig(id, "vault://bao/new"), nil
		}
	}}
	resolver := retryResolverFunc(func(ref string) (string, error) {
		if ref == "vault://bao/old" {
			return "", vault.ErrUnavailable
		}
		return "https://example.com", nil
	})
	listener := newRetryingListener(t, nil, db, resolver)
	event := eventhub.Event{EventType: eventhub.EventTypeAPI, Action: "UPDATE", EntityID: "latest"}
	listener.handleEvent(event)
	awaitReplay(t, listener, "the replay did not load the latest row after the DB recovered")
	assert.GreaterOrEqual(t, loadAttempts.Load(), int32(3))
}

func TestRetry_RechecksRevisionChangedDuringProbe(t *testing.T) {
	const oldRef, newRef = "vault://bao/old", "vault://bao/new"
	var latest atomic.Bool
	var newReads atomic.Int32
	probing, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	db := retryTestStorage{get: func(id string) (*models.StoredConfig, error) {
		if latest.Load() {
			return retryRESTConfig(id, newRef), nil
		}
		return retryRESTConfig(id, oldRef), nil
	}}
	resolver := retryResolverFunc(func(ref string) (string, error) {
		if ref == oldRef {
			close(probing)
			<-release
			return "https://example.com", nil
		}
		newReads.Add(1)
		return "", vault.ErrUnavailable
	})
	listener := newRetryingListener(t, nil, db, resolver)
	event := eventhub.Event{EventType: eventhub.EventTypeAPI, EntityID: "changing"}
	listener.scheduleRetry(event, "first revision failed", vault.ErrUnavailable)
	select {
	case <-probing:
	case <-time.After(time.Second):
		t.Fatal("old revision was not probed")
	}
	latest.Store(true)
	listener.scheduleRetry(event, "new revision failed", vault.ErrUnavailable)
	close(release)
	require.Eventually(t, func() bool { return newReads.Load() > 0 }, time.Second, time.Millisecond)
	select {
	case <-listener.retries.ch:
		t.Fatal("the old probe queued the replay")
	default:
	}
}

func TestRetry_LLMProxyHydrationDistinguishesDatabaseErrors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		retry bool
	}{
		{"transient", storage.ErrDatabaseUnavailable, true},
		{"missing provider", storage.ErrNotFound, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testLLMProxyStoredConfig("proxy", "proxy", "provider", nil)
			db := retryTestStorage{
				get:         func(string) (*models.StoredConfig, error) { return cfg, nil },
				providerErr: tc.err,
			}
			listener := newRetryingListener(t, storage.NewConfigStore(), db, nil)
			event := eventhub.Event{EventType: eventhub.EventTypeLLMProxy, Action: "UPDATE", EntityID: cfg.UUID}
			_, err := listener.checkReplayDependencies(event.EntityID)
			if tc.retry {
				require.ErrorIs(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}

			listener.retries.base = time.Hour
			listener.retries.attempts[retryKey(event)] = 1
			listener.handleEvent(event)
			listener.retries.mu.Lock()
			defer listener.retries.mu.Unlock()
			assert.Equal(t, tc.retry, listener.retries.queued[retryKey(event)] != 0)
		})
	}
}

// A stored MCP row carries only its source form, so the replay check must
// hydrate it before rendering or an unavailable secret goes unnoticed.
func TestRetry_MCPReplayChecksSecretsOfStoredSource(t *testing.T) {
	for _, state := range []models.DesiredState{models.StateDeployed, models.StateUndeployed} {
		t.Run(string(state), func(t *testing.T) {
			cfg := testMCPStoredConfig("mcp", "mcp", "MCP", "v1.0", state, nil)
			source := cfg.SourceConfiguration.(api.MCPProxyConfiguration)
			source.Spec.Upstream.Url = stringPtr(`{{ secret "vault://bao/mcp" }}`)
			cfg.SourceConfiguration, cfg.Configuration = source, nil
			db := retryTestStorage{get: func(string) (*models.StoredConfig, error) { return cfg, nil }}
			resolver := retryResolverFunc(func(string) (string, error) { return "", vault.ErrUnavailable })
			listener := newRetryingListener(t, nil, db, resolver)

			_, err := listener.checkReplayDependencies(cfg.UUID)
			if state == models.StateUndeployed {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, vault.ErrUnavailable)
			}
		})
	}
}

func TestRetry_StopsWhenWithheldArtifactIsDeletedOrAgentUndeployed(t *testing.T) {
	for _, tt := range []struct {
		eventType eventhub.EventType
		action    string
	}{
		{eventhub.EventTypeAgent, "DELETE"},
		{eventhub.EventTypeMCPProxy, "DELETE"},
		{eventhub.EventTypeAgent, "UPDATE"},
	} {
		t.Run(string(tt.eventType)+"/"+tt.action, func(t *testing.T) {
			db := retryTestStorage{get: func(id string) (*models.StoredConfig, error) {
				cfg := retryRESTConfig(id, "vault://bao/agent")
				cfg.Kind, cfg.DesiredState = models.KindAgent, models.StateUndeployed
				return cfg, nil
			}}
			listener := newRetryingListener(t, storage.NewConfigStore(), db, nil)
			listener.retries.base = time.Hour
			event := eventhub.Event{EventType: tt.eventType, EntityID: "withheld", Action: tt.action}
			listener.scheduleRetry(event, "secret unavailable", vault.ErrUnavailable)
			listener.handleEvent(event)
			listener.retries.mu.Lock()
			defer listener.retries.mu.Unlock()
			assert.Empty(t, listener.retries.attempts)
			assert.Empty(t, listener.retries.queued)
		})
	}
}
