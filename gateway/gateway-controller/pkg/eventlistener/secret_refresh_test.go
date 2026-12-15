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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/common/eventhub"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/policyxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/transform"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault/openbao"
)

type rotatingStore struct {
	vault.Vault
	value   string
	updated time.Time
}

func (s *rotatingStore) ResolveWithRevision(string) (string, string, error) {
	return s.value, s.updated.UTC().Format(time.RFC3339Nano), nil
}

func applyReadyRefresh(t *testing.T, l *EventListener) {
	t.Helper()
	select {
	case event := <-l.retries.ch:
		l.handleEvent(event)
	case <-time.After(3 * time.Second):
		t.Fatal("missing refresh after successful probe")
	}
}

func TestSecretRefreshTwoReplicasAndMissedEvent(t *testing.T) {
	db := setupSQLiteDBForEventListenerTests(t)
	cfg := testAgentStoredConfig("agent-rotate", "weather-agent", "Weather Agent", "v1.0", models.StateDeployed,
		withAgentOperationPolicy(api.Policy{Name: "rate-limit", Version: "v1", Params: &map[string]any{"limit": `{{ secret "agent-limit" }}`}}))
	require.NoError(t, db.SaveConfig(cfg))
	local := &rotatingStore{value: "42", updated: time.Now()}
	resolver := vault.New(vault.NewDBAdapter(local), nil, nil)
	replicas := []*agentReplica{newAgentReplica(t, db), newAgentReplica(t, db)}
	for _, replica := range replicas {
		l := replica.listener
		l.secretResolver = resolver
		l.ctx = t.Context()
		l.retries = newRenderRetries()
		l.handleEvent(agentEvent("CREATE", cfg.UUID, "deploy"))
		require.Len(t, l.store.SecretUsers("agent-limit"), 1)
	}
	local.value = "67"
	require.NoError(t, db.SaveSecret(&models.Secret{Handle: "agent-limit", DisplayName: "Limit", Ciphertext: []byte("test")}))
	row, err := db.GetSecret("agent-limit")
	require.NoError(t, err)
	local.updated = row.UpdatedAt
	event := eventhub.Event{EventType: eventhub.EventTypeSecret, EntityID: "agent-limit", Action: "UPDATE"}
	replicas[0].listener.handleEvent(event)
	applyReadyRefresh(t, replicas[0].listener)
	// Replica B missed the publication. Its metadata pass must catch up.
	b := replicas[1].listener
	b.ctx = t.Context()
	b.rotations = make(chan secretChange, 1)
	b.reconcileLocalSecrets()
	require.Len(t, b.rotations, 1)
	b.refreshSecret(<-b.rotations)
	applyReadyRefresh(t, b)
	b.reconcileLocalSecrets()
	require.Empty(t, b.rotations)
	for _, replica := range replicas {
		rdc, ok := replica.runtimeStore.Get(storage.Key(cfg.Kind, cfg.Handle))
		require.True(t, ok)
		chains, err := json.Marshal(rdc.PolicyChains)
		require.NoError(t, err)
		require.Contains(t, string(chains), `"limit":67`)
		before, _ := replica.store.Get(cfg.UUID)
		event.EntityID = "unused"
		replica.listener.handleEvent(event)
		after, _ := replica.store.Get(cfg.UUID)
		require.Same(t, before, after)
	}
}

func TestOpenBaoRefreshProviderPolicies(t *testing.T) {
	var version, reads atomic.Int32
	version.Store(1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		v := version.Load()
		if v == 0 || r.URL.Path != "/v1/secret/data/apps/key" {
			w.WriteHeader(503)
			return
		}
		if r.URL.Query().Get("version") == "1" {
			v = 1
		}
		fmt.Fprintf(w, `{"data":{"data":{"api_key":"credential-%d","other":"second-%d"},"metadata":{"version":%d}}}`, v, v, v)
	}))
	defer srv.Close()
	token := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(token, []byte("test"), 0600))
	kv, err := openbao.New(openbao.Config{Name: "team", Address: srv.URL, TokenFile: token}, newTestLogger())
	require.NoError(t, err)
	resolver := vault.New(nil, map[string]vault.Adapter{"team": kv}, newTestLogger())
	store := storage.NewConfigStore()
	db := setupSQLiteDBForEventListenerTests(t)
	tmpl := testLLMProviderTemplate("tmpl", "openai")
	require.NoError(t, store.AddTemplate(tmpl))
	require.NoError(t, db.SaveLLMProviderTemplate(tmpl))
	l := newRetryingListener(t, store, db, resolver)
	l.routerConfig = agentTestRouterConfig()
	l.systemConfig = &config.Config{Router: *l.routerConfig}
	l.rotations = make(chan secretChange, 4)
	defs := map[string]models.PolicyDefinition{"set-headers|v1.0.0": {Name: "set-headers", Version: "v1.0.0"}}
	l.policyDefinitions = defs
	runtime := storage.NewRuntimeConfigStore()
	snapshots := policyxds.NewSnapshotManager(l.logger)
	snapshots.SetRuntimeStore(runtime)
	l.policyManager = policyxds.NewPolicyManager(snapshots, l.logger)
	l.policyManager.SetRuntimeStore(runtime)
	llm := transform.NewLLMTransformer(store, db, l.routerConfig, l.systemConfig, defs, utils.NewLoadedPolicyVersionResolver(defs))
	l.policyManager.SetTransformers(transform.NewRegistry(nil, llm, nil, nil))

	const key = "vault://team/apps/key"
	for name, suffix := range map[string]string{"first": "?field=api_key", "second": "?field=other", "pinned": "?field=api_key&version=1"} {
		cfg := testLLMProviderStoredConfig(name, name, "openai", nil)
		cfg.DisplayName = name
		provider := cfg.SourceConfiguration.(api.LLMProviderConfiguration)
		provider.Spec.DisplayName = name
		provider.Spec.Context = stringPtr("/" + name)
		auth := map[string]any{"auth": map[string]string{"type": "api-key", "header": "Authorization", "value": fmt.Sprintf(`Bearer {{ secret "%s" }}`, key+suffix)}}
		data, err := json.Marshal(auth)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, &provider.Spec.Upstream))
		cfg.SourceConfiguration = provider
		require.NoError(t, db.SaveConfig(cfg))
		l.handleEvent(eventhub.Event{EventType: eventhub.EventTypeLLMProvider, EntityID: name, Action: "CREATE"})
	}
	check := func(name, want string) {
		t.Helper()
		rdc, ok := runtime.Get(storage.Key(models.KindLlmProvider, name))
		require.True(t, ok, name)
		data, err := json.Marshal(rdc.PolicyChains)
		require.NoError(t, err)
		require.Contains(t, string(data), "set-headers")
		require.Contains(t, string(data), "Bearer "+want)
	}
	check("first", "credential-1")
	require.Equal(t, []string{key}, store.SecretKeys())
	require.Len(t, store.SecretUsers(key), 2)
	reads.Store(0)
	l.pollExternalSecrets()
	require.EqualValues(t, 1, reads.Load())
	require.Empty(t, l.rotations)
	version.Store(0)
	l.pollExternalSecrets()
	require.Empty(t, l.rotations)
	check("first", "credential-1")
	version.Store(2)
	l.pollExternalSecrets()
	require.Len(t, l.rotations, 1)
	l.refreshSecret(<-l.rotations)
	applyReadyRefresh(t, l)
	applyReadyRefresh(t, l)
	check("first", "credential-2")
	check("second", "second-2")
	// A publish failure after a successful render must leave only the
	// failed consumer pending. Restore the publisher and reconcile again.
	publisher := l.policyManager
	l.policyManager = policyxds.NewPolicyManager(snapshots, l.logger)
	second, err := store.Get("second")
	require.NoError(t, err)
	l.updatePoliciesForAPI(second, "failed-publish")
	l.policyManager = publisher
	require.Empty(t, store.SecretUsers(key)["second"])
	require.NotEmpty(t, store.SecretUsers(key)["first"])
	l.pollExternalSecrets()
	require.Len(t, l.rotations, 1)
	l.refreshSecret(<-l.rotations)
	applyReadyRefresh(t, l)
	require.NotEmpty(t, store.SecretUsers(key)["second"])
	check("pinned", "credential-1")
	l.pollExternalSecrets()
	require.Empty(t, l.rotations)
	stored, err := db.GetConfig("first")
	require.NoError(t, err)
	source, err := json.Marshal(stored.SourceConfiguration)
	require.NoError(t, err)
	require.NotContains(t, string(source), "credential-")
	require.Contains(t, string(source), key)

	// Exercise the real timer, channel and listener loop as well.
	l.systemConfig.Controller.Vault.PollInterval = 10 * time.Millisecond
	version.Store(3)
	done := make(chan struct{})
	go func() {
		defer close(done)
		l.watchSecrets(l.systemConfig.Controller.Vault.PollInterval, l.pollExternalSecrets)
	}()
	processed := make(chan struct{})
	go func() { defer close(processed); l.processEvents() }()
	defer func() { l.cancel(); <-done; <-processed }()
	require.Eventually(t, func() bool {
		users := store.SecretUsers(key)
		return users["first"] == "3/" && users["second"] == "3/"
	}, 3*time.Second, 10*time.Millisecond)
	l.cancel()
	<-processed
	check("first", "credential-3")
	check("second", "second-3")
	check("pinned", "credential-1")
}

func TestSecretIndexStartupReplacementAndRemoval(t *testing.T) {
	store := storage.NewConfigStore()
	cfg := retryRESTConfig("a", "local")
	require.NoError(t, store.Add(cfg))
	resolver := vault.New(vault.NewDBAdapter(&rotatingStore{value: "https://example.org"}), nil, nil)
	require.NoError(t, templateengine.RenderSpec(cfg, resolver, nil))
	store.RebuildSecretUsers()
	require.Len(t, store.SecretUsers("local"), 1)
	replacement := retryRESTConfig("a", "other")
	require.NoError(t, templateengine.RenderSpec(replacement, resolver, nil))
	require.NoError(t, store.Update(replacement))
	require.Empty(t, store.SecretUsers("local"))
	require.Len(t, store.SecretUsers("other"), 1)
	offline := *replacement
	offline.DesiredState = models.StateUndeployed
	require.NoError(t, store.Update(&offline))
	require.Empty(t, store.SecretKeys())
	require.NoError(t, store.Update(replacement))
	require.NoError(t, store.Delete("a"))
	require.Empty(t, store.SecretKeys())
}

func TestSecretRefreshDiscardsConcurrentUndeploy(t *testing.T) {
	db := setupSQLiteDBForEventListenerTests(t)
	cfg := retryRESTConfig("delayed", "local")
	require.NoError(t, db.SaveConfig(cfg))
	store := storage.NewConfigStore()
	current := *cfg
	current.SecretRevisions = map[string]string{"local": "old"}
	require.NoError(t, store.Add(&current))
	local := &undeployOnRead{remove: func() {
		cfg.DesiredState = models.StateUndeployed
		require.NoError(t, db.UpdateConfig(cfg))
	}}
	l := newRetryingListener(t, store, db, vault.New(vault.NewDBAdapter(local), nil, nil))
	l.handleEvent(eventhub.Event{EventType: eventhub.EventTypeAPI, EntityID: cfg.UUID, Action: "UPDATE"})
	latest, err := db.GetConfig(cfg.UUID)
	require.NoError(t, err)
	require.Equal(t, models.StateUndeployed, latest.DesiredState)
	require.Equal(t, "old", store.SecretUsers("local")[cfg.UUID])
	l.handleEvent(eventhub.Event{EventType: eventhub.EventTypeAPI, EntityID: cfg.UUID, Action: "UPDATE"})
	require.Empty(t, store.SecretUsers("local"))
	l.refreshSecret(secretChange{key: "local"})
	stored, err := store.Get(cfg.UUID)
	require.NoError(t, err)
	require.Equal(t, models.StateUndeployed, stored.DesiredState)
}

type undeployOnRead struct {
	vault.Vault
	remove func()
}

func (s *undeployOnRead) Resolve(string) (string, error) {
	s.remove()
	return "https://superseded.example.org", nil
}

func TestSecretRefreshProbesOffLoop(t *testing.T) {
	db := setupSQLiteDBForEventListenerTests(t)
	cfg := retryRESTConfig("blocked", "local")
	require.NoError(t, db.SaveConfig(cfg))
	store := storage.NewConfigStore()
	cfg.SecretRevisions = map[string]string{"local": "old"}
	require.NoError(t, store.Add(cfg))
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	l := newRetryingListener(t, store, db, retryResolverFunc(func(string) (string, error) {
		close(started)
		<-release
		return "", vault.ErrUnavailable
	}))
	returned := make(chan struct{})
	go func() {
		l.handleEvent(eventhub.Event{EventType: eventhub.EventTypeSecret, EntityID: "local", Action: "UPDATE"})
		close(returned)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("probe blocked EventHub")
	}
	l.cancel()
}

func TestSecretRefreshEndpointReplayRecovers(t *testing.T) {
	db := setupSQLiteDBForEventListenerTests(t)
	cfg := testModelEndpointStoredConfig("delayed", `{{ secret "context" }}`)
	require.NoError(t, db.SaveConfig(cfg))
	var calls atomic.Int32
	l := newRetryingListener(t, storage.NewConfigStore(), db, retryResolverFunc(func(string) (string, error) {
		if calls.Add(1) == 2 {
			return "", vault.ErrUnavailable
		}
		return "/path", nil
	}))
	l.RetryDeferred([]*models.StoredConfig{cfg})
	applyReadyRefresh(t, l)
	_, err := l.store.Get(cfg.UUID)
	require.True(t, storage.IsNotFoundError(err))
	applyReadyRefresh(t, l)
	_, err = l.store.Get(cfg.UUID)
	require.NoError(t, err)
	l.retries.mu.Lock()
	defer l.retries.mu.Unlock()
	require.Empty(t, l.retries.attempts)
}

func TestSecretRefreshRetriesVerificationFailure(t *testing.T) {
	var calls atomic.Int32
	db := retryTestStorage{get: func(id string) (*models.StoredConfig, error) {
		if calls.Add(1) == 2 {
			return nil, fmt.Errorf("transient database read failure")
		}
		row := retryRESTConfig(id, "local")
		row.UpdatedAt = time.Unix(10, 0)
		return row, nil
	}}
	cfg := retryRESTConfig("delayed", "local")
	cfg.SecretRevisions = map[string]string{"local": "old"}
	store := storage.NewConfigStore()
	require.NoError(t, store.Add(cfg))
	resolver := vault.New(vault.NewDBAdapter(&rotatingStore{value: "https://new.example.org"}), nil, nil)
	l := newRetryingListener(t, store, db, resolver)
	l.handleEvent(eventhub.Event{EventType: eventhub.EventTypeAPI, EntityID: cfg.UUID, Action: "UPDATE"})
	require.Equal(t, "old", store.SecretUsers("local")[cfg.UUID])
	applyReadyRefresh(t, l)
	require.NotEqual(t, "old", store.SecretUsers("local")[cfg.UUID])
}
