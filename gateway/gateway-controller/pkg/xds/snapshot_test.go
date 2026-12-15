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

package xds

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"github.com/envoyproxy/go-control-plane/pkg/server/stream/v3"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

func makeRestAPI(uuid, name, ctx string) *models.StoredConfig {
	cfg := api.RestAPI{
		Kind:     api.RestAPIKindRestApi,
		Metadata: api.Metadata{Name: name},
		Spec: api.APIConfigData{
			DisplayName: name,
			Version:     "v1.0",
			Context:     ctx,
			Upstream: struct {
				Main    api.Upstream  `json:"main" yaml:"main"`
				Sandbox *api.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
			}{
				Main: api.Upstream{Url: api.Ptr("http://backend:8080")},
			},
			Operations: []api.Operation{
				{Method: api.Ptr(api.OperationMethodGET), Path: api.Ptr("/resource")},
			},
		},
	}
	return &models.StoredConfig{
		UUID:                uuid,
		Kind:                models.KindRestApi,
		Handle:              name,
		DisplayName:         name,
		Version:             "v1.0",
		DesiredState:        models.StateDeployed,
		Configuration:       cfg,
		SourceConfiguration: cfg,
	}
}

// TestConcurrentUpdateSnapshot reproduces a race where two goroutines call
// UpdateSnapshot and the final snapshot only contains api-one instead of
// both api-one and api-two. The slower goroutine reads the store before
// api-two is added, but writes last with a higher version, overwriting
// the correct snapshot.
//
// A test hook forces this interleaving:
//
//	Step 1: A: GetAll() → [api-one]
//	             ↓ hook blocks A
//	Step 2: Main: store.Add(api-two)
//	Step 3: B: GetAll() → [api-one, api-two]
//	           SetSnapshot(v2, both)    ✓
//	             ↓ hook releases A
//	Step 4: A: SetSnapshot(v3, [api-one])  ✗ api-two lost
//
// Without mutex: A wins (higher version, stale data) → FAIL
// With mutex:    B can't run while A holds the lock. A finishes first,
//
//	then B reads the full store and writes the final snapshot → PASS
func TestConcurrentUpdateSnapshot(t *testing.T) {
	t.Run("stale GetAll cannot overwrite a newer complete snapshot", func(t *testing.T) {
		metrics.Init()
		store := storage.NewConfigStore()

		if err := store.Add(makeRestAPI("uuid-api-1", "api-one", "/api-one")); err != nil {
			t.Fatalf("Add api-one: %v", err)
		}

		sm, err := NewSnapshotManager(store, createTestLogger(), testRouterConfig(), nil, testConfig())
		if err != nil {
			t.Fatalf("NewSnapshotManager: %v", err)
		}

		// Step 1: A reads store, blocks in hook
		aGotAll := make(chan struct{})
		bDone := make(chan struct{})

		// Only block the first caller (A); let B pass through.
		var hooked atomic.Bool
		sm.afterGetAll = func() {
			if !hooked.CompareAndSwap(false, true) {
				return
			}
			close(aGotAll)
			select {
			case <-bDone:
				// pre-fix path: B raced past A → stale overwrite will occur
			case <-time.After(200 * time.Millisecond):
				// post-fix path: mutex held, B is queued behind A
			}
		}

		errA := make(chan error, 1)
		go func() {
			errA <- sm.UpdateSnapshot(context.Background(), "corr-A")
		}()
		<-aGotAll

		// Step 2: add api-two behind A's back
		if err := store.Add(makeRestAPI("uuid-api-2", "api-two", "/api-two")); err != nil {
			t.Fatalf("Add api-two: %v", err)
		}

		// Step 3: B sees [api-one, api-two], completes, releases A
		errB := make(chan error, 1)
		go func() {
			err := sm.UpdateSnapshot(context.Background(), "corr-B")
			close(bDone)
			errB <- err
		}()

		// Step 4: A resumes with stale [api-one], overwrites B's snapshot
		if err := <-errA; err != nil {
			t.Fatalf("goroutine A UpdateSnapshot: %v", err)
		}
		if err := <-errB; err != nil {
			t.Fatalf("goroutine B UpdateSnapshot: %v", err)
		}

		assertSnapshotContainsAPIs(t, sm, []string{"/api-one", "/api-two"})
	})
}

func assertSnapshotContainsAPIs(t *testing.T, sm *SnapshotManager, expectedContexts []string) {
	t.Helper()

	snap, err := sm.GetCache().GetSnapshot("router-node")
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}

	var routePaths []string
	for _, res := range snap.GetResources(resource.RouteType) {
		routeCfg, ok := res.(*route.RouteConfiguration)
		if !ok {
			continue
		}
		for _, vh := range routeCfg.GetVirtualHosts() {
			for _, r := range vh.GetRoutes() {
				if regex, ok := r.GetMatch().GetPathSpecifier().(*route.RouteMatch_SafeRegex); ok {
					routePaths = append(routePaths, regex.SafeRegex.GetRegex())
				}
			}
		}
	}

	for _, ctx := range expectedContexts {
		found := false
		for _, p := range routePaths {
			if strings.Contains(p, ctx) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("snapshot after concurrent UpdateSnapshot is missing %s; got routes: %v", ctx, routePaths)
		}
	}
}

// TestUpdateSnapshotNotifiesWatchAfterCallerDeadline covers a caller whose
// context has already expired by the time UpdateSnapshot reaches the cache
// (the 10s budget spent waiting for sm.mu or translating). SetSnapshot
// notifies open watches with a select on the watch channel and ctx.Done();
// with an expired ctx Go picks either case at random, so before the fix about
// half of the open Envoy watches were never told about the new snapshot and
// Envoy kept its old config. Repeating makes a regression fail reliably.
func TestUpdateSnapshotNotifiesWatchAfterCallerDeadline(t *testing.T) {
	metrics.Init()

	for i := 0; i < 50; i++ {
		store := storage.NewConfigStore()
		if err := store.Add(makeRestAPI("uuid-api-1", "api-one", "/api-one")); err != nil {
			t.Fatalf("Add api-one: %v", err)
		}
		sm, err := NewSnapshotManager(store, createTestLogger(), testRouterConfig(), nil, testConfig())
		if err != nil {
			t.Fatalf("NewSnapshotManager: %v", err)
		}

		// An Envoy waiting on its listener watch, as after an ACK.
		watch := make(chan cache.Response, 1)
		req := &cache.Request{Node: &core.Node{Id: "router-node"}, TypeUrl: resource.ListenerType}
		sub := stream.NewSotwSubscription(nil, true)
		cancelWatch, err := sm.GetCache().CreateWatch(req, &sub, watch)
		if err != nil {
			t.Fatalf("CreateWatch: %v", err)
		}

		expired, cancel := context.WithCancel(context.Background())
		cancel()
		if err := sm.UpdateSnapshot(expired, "corr-expired"); err != nil {
			t.Fatalf("iteration %d: UpdateSnapshot with an expired caller context: %v", i, err)
		}

		select {
		case resp := <-watch:
			if resp.GetResponseVersion() == "" {
				t.Fatalf("iteration %d: watch notified without a version", i)
			}
		default:
			t.Fatalf("iteration %d: open watch was not notified of the new snapshot", i)
		}
		cancelWatch()
	}
}

type unavailableEndpoint struct{}

func (unavailableEndpoint) Transform(*models.StoredConfig) (*models.RuntimeDeployConfig, error) {
	return nil, vault.ErrUnavailable
}

type failFirstPublication struct {
	cache.SnapshotCache
	attempts  int
	published chan struct{}
}

func (c *failFirstPublication) SetSnapshot(ctx context.Context, node string, snapshot cache.ResourceSnapshot) error {
	c.attempts++
	if c.attempts == 1 {
		return errors.New("temporary cache failure")
	}
	err := c.SnapshotCache.SetSnapshot(ctx, node, snapshot)
	if err == nil && c.attempts == 2 {
		close(c.published)
	}
	return err
}

func TestTemporarySecretFailureRetainsRouterSnapshotAndRetries(t *testing.T) {
	metrics.Init()
	store := storage.NewConfigStore()
	if err := store.Add(makeRestAPI("one", "one", "/one")); err != nil {
		t.Fatal(err)
	}
	sm, err := NewSnapshotManager(store, createTestLogger(), testRouterConfig(), nil, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := sm.UpdateSnapshot(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	first := store.GetSnapshotVersion()
	sm.translator.SetTransformers(map[string]models.ConfigTransformer{models.KindModelEndpoint: unavailableEndpoint{}})
	endpoint := &models.StoredConfig{Kind: models.KindModelEndpoint, UUID: "endpoint", Handle: "model-endpoint", DesiredState: models.StateDeployed}
	if err := store.Add(endpoint); err != nil {
		t.Fatal(err)
	}
	if err := sm.UpdateSnapshot(t.Context(), ""); !errors.Is(err, vault.ErrUnavailable) {
		t.Fatalf("unexpected result %v", err)
	}
	if store.GetSnapshotVersion() != first {
		t.Fatal("published a partial snapshot")
	}
	assertSnapshotContainsAPIs(t, sm, []string{"/one"})
	// Recovery must use the current store even if the error predated listener startup.
	if err := store.Delete(endpoint.UUID); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(makeRestAPI("two", "two", "/two")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	published := make(chan struct{})
	sm.cache = &failFirstPublication{SnapshotCache: sm.cache, published: published}
	go func() { defer close(done); sm.RetrySecretFailures(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case <-published:
	case <-time.After(8 * time.Second):
		t.Fatal("snapshot recovery stalled after cache failure")
	}
	cancel()
	<-done
	assertSnapshotContainsAPIs(t, sm, []string{"/one", "/two"})
}
