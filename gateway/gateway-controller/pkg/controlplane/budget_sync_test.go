/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

package controlplane

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// fakeBudgetApplier records what the client asks of the budget service.
type fakeBudgetApplier struct {
	applied []utils.ControlPlaneBudget
	deleted []string
	stored  []string
}

func (f *fakeBudgetApplier) ApplyControlPlaneBudget(b utils.ControlPlaneBudget, _ string, _ *slog.Logger) error {
	f.applied = append(f.applied, b)
	return nil
}

func (f *fakeBudgetApplier) DeleteControlPlaneBudget(id, _ string, _ *slog.Logger) error {
	f.deleted = append(f.deleted, id)
	return nil
}

func (f *fakeBudgetApplier) ControlPlaneBudgetIDs() ([]string, error) { return f.stored, nil }

func TestSyncBudgets_SavesTheListedBudgetsAndDropsTheRest(t *testing.T) {
	updated := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	client := newManifestTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/internal/v1/budgets", r.URL.Path)
		assert.Equal(t, "test-token", r.Header.Get("api-key"))
		_ = json.NewEncoder(w).Encode([]utils.ControlPlaneBudget{{
			BudgetID: "b-listed", UpdatedAt: updated,
			Budget: json.RawMessage(`{"apiVersion":"gateway.choreolabs.com/v1","kind":"Budget","metadata":{"name":"org-monthly"}}`),
		}})
	})
	applier := &fakeBudgetApplier{stored: []string{"b-listed", "b-gone"}}
	client.SetBudgetApplier(applier)

	client.syncBudgets()

	require.Len(t, applier.applied, 1)
	assert.Equal(t, "b-listed", applier.applied[0].BudgetID)
	assert.True(t, applier.applied[0].UpdatedAt.Equal(updated))
	assert.JSONEq(t, `{"apiVersion":"gateway.choreolabs.com/v1","kind":"Budget","metadata":{"name":"org-monthly"}}`,
		string(applier.applied[0].Budget))
	assert.Equal(t, []string{"b-gone"}, applier.deleted, "a control-plane budget no longer listed is deleted")
}

// namedBudgetApplier keeps the budget service's rule: a gateway holds one budget per name.
type namedBudgetApplier struct {
	stored map[string]string // budget ID to name
}

func (f *namedBudgetApplier) ApplyControlPlaneBudget(b utils.ControlPlaneBudget, _ string, _ *slog.Logger) error {
	var kind struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(b.Budget, &kind); err != nil {
		return err
	}
	for id, name := range f.stored {
		if id != b.BudgetID && name == kind.Metadata.Name {
			return fmt.Errorf("this gateway already has a budget named %q", name)
		}
	}
	f.stored[b.BudgetID] = kind.Metadata.Name
	return nil
}

func (f *namedBudgetApplier) DeleteControlPlaneBudget(id, _ string, _ *slog.Logger) error {
	delete(f.stored, id)
	return nil
}

func (f *namedBudgetApplier) ControlPlaneBudgetIDs() ([]string, error) {
	return slices.Collect(maps.Keys(f.stored)), nil
}

// A budget deleted and made again under its name while the gateway was disconnected is
// listed with a new ID. The old one must go first, or the new one is refused for its name.
func TestSyncBudgets_SavesABudgetMadeAgainUnderItsName(t *testing.T) {
	client := newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]utils.ControlPlaneBudget{{
			BudgetID: "b-new", UpdatedAt: time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC),
			Budget: json.RawMessage(`{"metadata":{"name":"org-monthly"}}`),
		}})
	})
	applier := &namedBudgetApplier{stored: map[string]string{"b-old": "org-monthly"}}
	client.SetBudgetApplier(applier)

	client.syncBudgets()

	assert.Equal(t, map[string]string{"b-new": "org-monthly"}, applier.stored)
}

// budgetEvent is a budget.created or budget.deleted event as the connection delivers it.
func budgetEvent(t *testing.T, kind, id, name string) map[string]interface{} {
	t.Helper()
	text := fmt.Sprintf(`{"type": %q, "payload": {"budgetId": %q, "updatedAt": "2026-11-14T10:00:00Z",
		"budget": {"metadata": {"name": %q}}}, "correlationId": "c-%s"}`, kind, id, name, id)
	var event map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(text), &event))
	return event
}

func listOf(ids map[string]string) []utils.ControlPlaneBudget {
	var out []utils.ControlPlaneBudget
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		out = append(out, utils.ControlPlaneBudget{
			BudgetID: id, UpdatedAt: time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC),
			Budget: json.RawMessage(fmt.Sprintf(`{"metadata":{"name":%q}}`, ids[id])),
		})
	}
	return out
}

// A budget created while the sync runs: the list the sync fetched was made before it, so
// the sync must not take the budget for one the control plane no longer has.
func TestSyncBudgets_KeepsABudgetAnEventCreatedMeanwhile(t *testing.T) {
	var client *Client
	client = newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		client.handleBudgetEvent(budgetEvent(t, "budget.created", "b-new", "new-one"))
		_ = json.NewEncoder(w).Encode(listOf(map[string]string{"b-keep": "kept"}))
	})
	applier := &namedBudgetApplier{stored: map[string]string{"b-keep": "kept"}}
	client.SetBudgetApplier(applier)

	client.syncBudgets()

	assert.Equal(t, map[string]string{"b-keep": "kept", "b-new": "new-one"}, applier.stored)
}

// A budget deleted while the sync runs: the list still has it, and saving it again would
// bring back a budget that no longer exists.
func TestSyncBudgets_DoesNotBringBackABudgetAnEventDeletedMeanwhile(t *testing.T) {
	var client *Client
	client = newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		client.handleBudgetDeletedEvent(budgetEvent(t, "budget.deleted", "b-gone", "gone"))
		_ = json.NewEncoder(w).Encode(listOf(map[string]string{"b-keep": "kept", "b-gone": "gone"}))
	})
	applier := &namedBudgetApplier{stored: map[string]string{"b-keep": "kept", "b-gone": "gone"}}
	client.SetBudgetApplier(applier)

	client.syncBudgets()

	assert.Equal(t, map[string]string{"b-keep": "kept"}, applier.stored)
}

// A budget made again under its name while the gateway was away, whose own live event comes
// during the sync before the old budget is deleted: the event fails (the old budget still holds
// the name), so it changed nothing, and the sync must still save the budget once the old one is
// gone.
func TestSyncBudgets_SavesAReplacementWhoseEventFailedMeanwhile(t *testing.T) {
	var client *Client
	client = newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		client.handleBudgetEvent(budgetEvent(t, "budget.created", "b-new", "org-monthly"))
		_ = json.NewEncoder(w).Encode(listOf(map[string]string{"b-new": "org-monthly"}))
	})
	applier := &namedBudgetApplier{stored: map[string]string{"b-old": "org-monthly"}}
	client.SetBudgetApplier(applier)

	client.syncBudgets()

	assert.Equal(t, map[string]string{"b-new": "org-monthly"}, applier.stored)
}

// versionedBudgetApplier keeps the budget service's rule: a copy no newer than the stored
// one is ignored, without an error.
type versionedBudgetApplier struct {
	stored map[string]time.Time // budget ID to the control plane's change time
}

func (f *versionedBudgetApplier) ApplyControlPlaneBudget(b utils.ControlPlaneBudget, _ string, _ *slog.Logger) error {
	if at, ok := f.stored[b.BudgetID]; !ok || b.UpdatedAt.After(at) {
		f.stored[b.BudgetID] = b.UpdatedAt.UTC()
	}
	return nil
}

func (f *versionedBudgetApplier) DeleteControlPlaneBudget(id, _ string, _ *slog.Logger) error {
	delete(f.stored, id)
	return nil
}

func (f *versionedBudgetApplier) ControlPlaneBudgetIDs() ([]string, error) {
	return slices.Collect(maps.Keys(f.stored)), nil
}

// syncDuringEvent syncs a gateway holding stored, delivering a budget.updated event for id
// (changed at 10:00) while the list, which has listed, is being fetched.
func syncDuringEvent(t *testing.T, stored map[string]time.Time, id string, listed map[string]time.Time) map[string]time.Time {
	t.Helper()
	var client *Client
	client = newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		client.handleBudgetEvent(budgetEvent(t, "budget.updated", id, id))
		budgets := []utils.ControlPlaneBudget{}
		for _, listedID := range slices.Sorted(maps.Keys(listed)) {
			budgets = append(budgets, utils.ControlPlaneBudget{
				BudgetID: listedID, UpdatedAt: listed[listedID], Budget: json.RawMessage(`{}`),
			})
		}
		_ = json.NewEncoder(w).Encode(budgets)
	})
	applier := &versionedBudgetApplier{stored: stored}
	client.SetBudgetApplier(applier)
	client.syncBudgets()
	return applier.stored
}

func changedAt(hour int) time.Time { return time.Date(2026, 11, 14, hour, 0, 0, 0, time.UTC) }

// A repeat of an older change arriving during the sync changes nothing, so the newer copy
// the sync fetched is still saved.
func TestSyncBudgets_SavesANewerCopyWhenAnOlderEventArrivesMeanwhile(t *testing.T) {
	stored := syncDuringEvent(t, map[string]time.Time{"b-1": changedAt(10)}, "b-1",
		map[string]time.Time{"b-1": changedAt(11)})
	assert.Equal(t, map[string]time.Time{"b-1": changedAt(11)}, stored)
}

// The same for a budget the control plane no longer has: it is still dropped.
func TestSyncBudgets_DropsAnUnlistedBudgetWhenAnOlderEventArrivesMeanwhile(t *testing.T) {
	stored := syncDuringEvent(t, map[string]time.Time{"b-keep": changedAt(10), "b-gone": changedAt(10)}, "b-gone",
		map[string]time.Time{"b-keep": changedAt(10)})
	assert.Equal(t, map[string]time.Time{"b-keep": changedAt(10)}, stored)
}

// A change newer than the fetched list, applied during the sync, is not set back.
func TestSyncBudgets_KeepsAChangeAnEventMadeMeanwhile(t *testing.T) {
	stored := syncDuringEvent(t, map[string]time.Time{"b-1": changedAt(8)}, "b-1",
		map[string]time.Time{"b-1": changedAt(9)})
	assert.Equal(t, map[string]time.Time{"b-1": changedAt(10)}, stored)
}

// signalBudgetApplier reports each budget it is asked to save on a channel.
type signalBudgetApplier struct {
	applied chan utils.ControlPlaneBudget
}

func (f *signalBudgetApplier) ApplyControlPlaneBudget(b utils.ControlPlaneBudget, _ string, _ *slog.Logger) error {
	f.applied <- b
	return nil
}
func (f *signalBudgetApplier) DeleteControlPlaneBudget(string, string, *slog.Logger) error {
	return nil
}
func (f *signalBudgetApplier) ControlPlaneBudgetIDs() ([]string, error) { return nil, nil }

// The client starts before the budget service exists. A connection that is up when the
// applier is registered had its sync find no applier and do nothing; registering one must run it,
// or the control plane's budgets stay missing until the next reconnect.
func TestSetBudgetApplier_RunsTheSyncAConnectionSkipped(t *testing.T) {
	client := newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(listOf(map[string]string{"b-1": "org-monthly"}))
	})
	// Connected as IsConnected sees it: the state and a connection. The connection is never used.
	client.state.mu.Lock()
	client.state.Current, client.state.Conn = Connected, &websocket.Conn{}
	client.state.mu.Unlock()
	t.Cleanup(func() {
		client.state.mu.Lock()
		client.state.Conn = nil
		client.state.mu.Unlock()
	})
	applier := &signalBudgetApplier{applied: make(chan utils.ControlPlaneBudget, 1)}

	client.SetBudgetApplier(applier)

	select {
	case b := <-applier.applied:
		assert.Equal(t, "b-1", b.BudgetID)
	case <-time.After(5 * time.Second):
		t.Fatal("registering the applier on a connected client did not run the budget sync")
	}
	client.wg.Wait()
}

// A client that is not connected yet syncs when it connects, as it always did.
func TestSetBudgetApplier_WaitsForTheConnectionWhenThereIsNone(t *testing.T) {
	var hits atomic.Int32
	client := newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(listOf(nil))
	})

	client.SetBudgetApplier(&signalBudgetApplier{applied: make(chan utils.ControlPlaneBudget, 1)})
	client.wg.Wait()

	assert.Zero(t, hits.Load(), "no sync before a connection")
}

// What an event touched only counts for the sync it arrived in.
func TestSyncBudgets_ForgetsWhatEventsTouchedOnceItIsDone(t *testing.T) {
	var client *Client
	listed := map[string]string{"b-keep": "kept"}
	touch := true
	client = newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if touch {
			client.handleBudgetEvent(budgetEvent(t, "budget.created", "b-new", "new-one"))
		}
		_ = json.NewEncoder(w).Encode(listOf(listed))
	})
	applier := &namedBudgetApplier{stored: map[string]string{"b-keep": "kept"}}
	client.SetBudgetApplier(applier)

	client.syncBudgets()
	require.Contains(t, applier.stored, "b-new")

	touch = false
	client.syncBudgets()
	assert.Equal(t, map[string]string{"b-keep": "kept"}, applier.stored, "a later sync drops a budget the control plane does not list")
}

// An event outside any sync is applied as before and leaves nothing behind.
func TestBudgetEvents_OutsideASyncLeaveNothingBehind(t *testing.T) {
	client := createTestClient(t)
	applier := &namedBudgetApplier{stored: map[string]string{}}
	client.SetBudgetApplier(applier)

	client.handleBudgetEvent(budgetEvent(t, "budget.created", "b-1", "one"))
	client.handleBudgetDeletedEvent(budgetEvent(t, "budget.deleted", "b-1", "one"))

	assert.Empty(t, applier.stored)
	client.budgetSyncMu.Lock()
	defer client.budgetSyncMu.Unlock()
	assert.Empty(t, client.budgetDeleted)
}

func TestSyncBudgets_KeepsBudgetsWhenTheControlPlaneFails(t *testing.T) {
	client := newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	applier := &fakeBudgetApplier{stored: []string{"b-1"}}
	client.SetBudgetApplier(applier)

	client.syncBudgets()

	assert.Empty(t, applier.applied)
	assert.Empty(t, applier.deleted, "a failed fetch never deletes")
}

func TestBudgetEvents_ReachTheBudgetService(t *testing.T) {
	client := createTestClient(t)
	applier := &fakeBudgetApplier{}
	client.SetBudgetApplier(applier)

	var created map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(`{
		"type": "budget.created",
		"payload": {
			"budgetId": "b-1",
			"updatedAt": "2026-11-14T10:00:00Z",
			"budget": {"apiVersion": "gateway.choreolabs.com/v1", "kind": "Budget", "metadata": {"name": "org-monthly"}}
		},
		"timestamp": "2026-11-14T10:00:01Z",
		"correlationId": "c-1"
	}`), &created))
	client.handleBudgetEvent(created)
	require.Len(t, applier.applied, 1)
	assert.Equal(t, "b-1", applier.applied[0].BudgetID)
	assert.Contains(t, string(applier.applied[0].Budget), `"org-monthly"`)

	var deleted map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(`{"type": "budget.deleted", "payload": {"budgetId": "b-1"}}`), &deleted))
	client.handleBudgetDeletedEvent(deleted)
	assert.Equal(t, []string{"b-1"}, applier.deleted)
}

func TestBudgetEvents_IgnoredWithoutBudgets(t *testing.T) {
	client := createTestClient(t)
	client.handleBudgetEvent(map[string]interface{}{"type": "budget.created"})
	client.handleBudgetDeletedEvent(map[string]interface{}{"type": "budget.deleted"})
	client.syncBudgets()
}

// A control plane without budgets (AI Workspace) answers 404 to GET /budgets: the stored
// budgets stay, and no error is logged as a failure.
func TestSyncBudgets_KeepsBudgetsWhenTheControlPlaneHasNoBudgets(t *testing.T) {
	client := newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	applier := &fakeBudgetApplier{stored: []string{"b-1"}}
	client.SetBudgetApplier(applier)

	client.syncBudgets()

	assert.Empty(t, applier.applied)
	assert.Empty(t, applier.deleted, "a control plane without budgets deletes nothing")
}

// Every connect runs a sync, so two can overlap. The older one's list, fetched before a
// budget was made, must not delete the budget the newer one saved.
func TestSyncBudgets_OverlappingSyncsKeepTheNewerBudget(t *testing.T) {
	var requests atomic.Int32
	olderFetching := make(chan struct{})
	newerDone := make(chan struct{})
	client := newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			// The older sync's answer, made before the budget existed, arrives late: once
			// the newer sync is done, or after a wait when that one is held back behind this one.
			close(olderFetching)
			select {
			case <-newerDone:
			case <-time.After(500 * time.Millisecond):
			}
			_ = json.NewEncoder(w).Encode([]utils.ControlPlaneBudget{})
			return
		}
		_ = json.NewEncoder(w).Encode(listOf(map[string]string{"b-new": "org-monthly"}))
	})
	applier := &namedBudgetApplier{stored: map[string]string{}}
	client.SetBudgetApplier(applier)

	var syncs sync.WaitGroup
	syncs.Add(2)
	go func() { defer syncs.Done(); client.syncBudgets() }()
	<-olderFetching
	go func() { defer syncs.Done(); client.syncBudgets(); close(newerDone) }()
	syncs.Wait()

	assert.Equal(t, map[string]string{"b-new": "org-monthly"}, applier.stored)
}

// A sync still waiting for the one running when the client stops does not start a fetch: Stop
// waits for every sync, and each fetch can take a full timeout.
func TestSyncBudgets_QueuedSyncDoesNotFetchAfterStop(t *testing.T) {
	var fetches atomic.Int32
	client := newManifestTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		_ = json.NewEncoder(w).Encode([]utils.ControlPlaneBudget{})
	})
	client.SetBudgetApplier(&namedBudgetApplier{stored: map[string]string{}})

	client.budgetReconcileMu.Lock() // a sync is running
	queued := make(chan struct{})
	go func() { defer close(queued); client.syncBudgets() }()
	client.cancel() // the client stops while the other sync runs
	client.budgetReconcileMu.Unlock()
	<-queued

	assert.Zero(t, fetches.Load())
}

// A budget is a row in the artifacts table but not an artifact: the upward artifact push lists
// every gateway-made row and must leave budgets out.
func TestPushGatewayArtifacts_LeavesBudgetsOut(t *testing.T) {
	client := createTestClient(t)
	budget := api.BudgetRequest{
		ApiVersion: api.BudgetRequestApiVersionGatewayChoreolabsComv1, Kind: api.BudgetRequestKindBudget,
		Metadata: api.BudgetMetadata{Name: "team-a"},
	}
	db, err := storage.NewStorage(storage.BackendConfig{
		Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "gateway.db"), GatewayID: "test-gateway",
	}, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client.db = db
	require.NoError(t, db.(storage.BudgetStore).SaveBudget(&models.StoredConfig{
		UUID: "budget-a", Kind: models.KindBudget, Handle: "team-a",
		Configuration: budget, SourceConfiguration: budget, Origin: models.OriginGatewayAPI,
	}))
	var requests atomic.Int32
	cp := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer cp.Close()
	client.apiUtilsService.SetBaseURL(cp.URL)

	client.pushGatewayArtifacts()

	assert.Zero(t, requests.Load(), "nothing was sent for the budget")
}
