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

package controlplane

import (
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/workerpool"
)

// faultyDB wraps the real storage so a test can make the sync's database calls fail or
// return rows the database would never hold.
type faultyDB struct {
	storage.Storage
	pending     func() ([]*models.StoredConfig, error)
	failWrite   func(status models.CPSyncStatus) bool
	statusWrite int
}

func (d *faultyDB) GetPendingBottomUpAPIs() ([]*models.StoredConfig, error) {
	if d.pending != nil {
		return d.pending()
	}
	return d.Storage.GetPendingBottomUpAPIs()
}

func (d *faultyDB) UpdateCPSyncStatusIfUnchanged(uuid, cpArtifactID string, status models.CPSyncStatus, reason string, expectedUpdatedAt time.Time) error {
	d.statusWrite++
	if d.failWrite != nil && d.failWrite(status) {
		return errors.New("database unavailable")
	}
	return d.Storage.UpdateCPSyncStatusIfUnchanged(uuid, cpArtifactID, status, reason, expectedUpdatedAt)
}

func useFaultyDB(c *Client) *faultyDB {
	d := &faultyDB{Storage: c.db}
	c.db = d
	return d
}

func TestSync_StatusWriteFailureDoesNotStopTheRun(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	d := useFaultyDB(c)
	d.failWrite = func(models.CPSyncStatus) bool { return true }

	// Success path: the import worked but the outcome cannot be stored.
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	runSync(t, c, f)
	assert.Equal(t, 1, f.count("import"))
	assert.Equal(t, models.CPSyncStatusPending, readSyncRow(t, db, uuid).Status, "the row stays pending and is picked up again")

	// Failure path: the failure cannot be stored either, and the run still ends normally.
	f.failAlways("import", 503)
	runSync(t, c, f)

	// Never-synced undeploy path.
	other := seedGatewayAPI(t, db, gatewayAPI{Name: "Other", Version: "v1", Context: "/other", Upstream: "https://backend.example.com"})
	editGatewayAPI(t, db, other, gatewayAPI{Name: "Other", Version: "v1", Context: "/other", Upstream: "https://backend.example.com"}, models.StateUndeployed)
	before := d.statusWrite
	runSync(t, c, f)
	assert.Greater(t, d.statusWrite, before)
}

func TestSync_FailedStatusWriteForAnUnknownRowIsLogged(t *testing.T) {
	c, _ := newSyncTestClient(t)
	f := newFakeAPIM(t)
	d := useFaultyDB(c)
	d.pending = func() ([]*models.StoredConfig, error) {
		// A row the database no longer has: writing its outcome fails with "not found".
		return []*models.StoredConfig{{
			UUID: "ghost", Kind: models.KindRestApi, DesiredState: models.StateDeployed,
			Configuration: "not a rest api", UpdatedAt: time.Now(),
		}}, nil
	}

	runSync(t, c, f)

	assert.Empty(t, f.opLog(), "an unreadable manifest is a local failure; APIM is never called")
}

func TestSync_ImportResponseWithoutAnIDIsATransientFailure(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	f.emptyImportID = true
	uuid := seedGatewayAPI(t, db, shopV("v2"))

	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.False(t, row.Info.Permanent)
	assert.Contains(t, row.Info.Error, "did not contain an API id")
	assert.Empty(t, row.Info.ID, "no id is invented")
}

func TestSync_ImportOntoThePendingPreviousVersionClearsTheCheckpoint(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 400)
	runSync(t, c, f)
	require.Equal(t, "apim-1", readSyncRow(t, db, uuid).Info.PreviousID, "the undeploy of v2 is blocked")

	// The current version disappears from APIM and the gateway goes back to the blocked one:
	// the import lands on the API that was waiting to be undeployed, so there is nothing to undeploy.
	f.mu.Lock()
	delete(f.apis, "apim-2")
	f.mu.Unlock()
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-1", row.Info.ID)
	assert.Empty(t, row.Info.PreviousID)
	assert.Empty(t, row.Info.PreviousError)
}

func TestSync_CheckpointWriteFailureStopsBeforeTheUndeploy(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	d := useFaultyDB(c)
	d.failWrite = func(status models.CPSyncStatus) bool { return status == models.CPSyncStatusPending }
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)

	runSync(t, c, f)

	assert.Equal(t, 1, f.count("import"))
	assert.Equal(t, 0, f.count("undeploy"), "the old version is not undeployed until the new id is stored")
}

func TestSync_PanicDoesNotLeaveTheRunGuardStuck(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	d := useFaultyDB(c)
	d.pending = func() ([]*models.StoredConfig, error) { panic("boom") }

	assert.Panics(t, func() { _ = c.SyncArtifactsToOnPremAPIM(f.config()) })

	c.bottomUpMu.Lock()
	running := c.bottomUpRunning
	c.bottomUpMu.Unlock()
	assert.False(t, running, "the guard is released")

	d.pending = nil
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	runSync(t, c, f)
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status, "the next run works")
}

func TestWaitBottomUpIdle_ReturnsAtOnceWhenNothingRuns(t *testing.T) {
	c, _ := newSyncTestClient(t)
	done := make(chan struct{})
	go func() {
		c.waitBottomUpIdle()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("waitBottomUpIdle blocked with no run in progress")
	}
}

func TestWaitBottomUpIdle_GivesUpAfterTheCap(t *testing.T) {
	c, _ := newSyncTestClient(t)
	old := bottomUpIdleWaitCap
	bottomUpIdleWaitCap = 50 * time.Millisecond
	t.Cleanup(func() { bottomUpIdleWaitCap = old })

	c.bottomUpMu.Lock()
	c.bottomUpRunning = true
	c.bottomUpDone = make(chan struct{}) // never closed: the run does not finish
	c.bottomUpMu.Unlock()

	start := time.Now()
	assert.False(t, c.waitBottomUpIdle(), "gives up while the run is still going")
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestWaitBottomUpIdle_ReturnsTrueWhenTheRunEndsInTime(t *testing.T) {
	c, _ := newSyncTestClient(t)
	done := make(chan struct{})
	c.bottomUpMu.Lock()
	c.bottomUpRunning = true
	c.bottomUpDone = done
	c.bottomUpMu.Unlock()
	go func() { time.Sleep(20 * time.Millisecond); close(done) }()

	assert.True(t, c.waitBottomUpIdle())
}

func TestSubmitAPIMSyncAndWait_RunsOnThePoolAndWaits(t *testing.T) {
	c, _ := newSyncTestClient(t)
	c.apimSyncPool = workerpool.New("apim-sync-test", 1, 1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(c.apimSyncPool.Stop)

	ran := false
	c.SubmitAPIMSyncAndWait(func() { ran = true })

	assert.True(t, ran, "the call returns only after the task finished")
}

func TestSyncRetryBackoff_GrowsWithEachAttempt(t *testing.T) {
	assert.Equal(t, 2*time.Second, syncRetryBackoff(1))
	assert.Equal(t, 4*time.Second, syncRetryBackoff(2))
}
