/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package controlplane

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

func TestCrossRunBackoff_DoublesAndIsCapped(t *testing.T) {
	assert.Equal(t, 30*time.Second, crossRunBackoff(1))
	assert.Equal(t, time.Minute, crossRunBackoff(2))
	assert.Equal(t, 2*time.Minute, crossRunBackoff(3))
	assert.Equal(t, 10*time.Minute, crossRunBackoff(20))
	assert.Equal(t, 10*time.Minute, crossRunBackoff(1000))
}

// realWait makes a failed API wait a minute, as in production.
func realWait(t *testing.T) {
	t.Helper()
	old := crossRunBackoff
	crossRunBackoff = func(int) time.Duration { return time.Minute }
	t.Cleanup(func() { crossRunBackoff = old })
}

func TestSync_TransientFailureStoresTheRetryState(t *testing.T) {
	c, db := newSyncTestClient(t)
	realWait(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	f.failAlways("import", 503)

	runSync(t, c, f)

	info := readSyncRow(t, db, uuid).Info
	assert.False(t, info.Permanent)
	assert.Equal(t, 1, info.Attempts)
	assert.Greater(t, info.NextRetryAt, time.Now().Unix())
}

func TestSync_FailedAPIWaitsForItsNextRetryTime(t *testing.T) {
	c, db := newSyncTestClient(t)
	realWait(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	f.failAlways("import", 503)
	runSync(t, c, f)
	require.Equal(t, 3, f.count("import"), "the first failure is tried three times in the run")

	f.clearFailures()
	f.resetLog()
	runSync(t, c, f)

	assert.Empty(t, f.opLog(), "APIM is not called before the next retry time")
	assert.Equal(t, models.CPSyncStatusFailed, readSyncRow(t, db, uuid).Status)
}

func TestSync_RetryRunsOnceAfterTheFirstFailedRun(t *testing.T) {
	c, db := newSyncTestClient(t) // failed APIs are due again at once
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	f.failAlways("import", 503)
	runSync(t, c, f)
	require.Equal(t, 3, f.count("import"))

	f.resetLog()
	runSync(t, c, f)

	assert.Equal(t, 1, f.count("import"), "no sleeping retries once the API has failed in an earlier run")
	info := readSyncRow(t, db, uuid).Info
	assert.Equal(t, 2, info.Attempts)
}

func TestSync_SuccessClearsTheRetryState(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	f.failAlways("import", 503)
	runSync(t, c, f)
	require.Equal(t, 1, readSyncRow(t, db, uuid).Info.Attempts)

	f.clearFailures()
	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Zero(t, row.Info.Attempts)
	assert.Zero(t, row.Info.NextRetryAt)
}

func TestSync_PermanentFailureHasNoRetryTime(t *testing.T) {
	c, db := newSyncTestClient(t)
	realWait(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	f.failAlways("import", 409)

	runSync(t, c, f)

	info := readSyncRow(t, db, uuid).Info
	assert.True(t, info.Permanent)
	assert.Zero(t, info.Attempts)
	assert.Zero(t, info.NextRetryAt)
}

func TestSync_AnEditedAPIIsNotHeldBackByTheWait(t *testing.T) {
	c, db := newSyncTestClient(t)
	realWait(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	f.failAlways("import", 503)
	runSync(t, c, f)
	require.Equal(t, 1, readSyncRow(t, db, uuid).Info.Attempts)

	f.clearFailures()
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed) // the edit sets it back to pending
	runSync(t, c, f)

	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

func TestSyncAPI_SyncsOnlyThatAPIAndIgnoresTheWait(t *testing.T) {
	c, db := newSyncTestClient(t)
	realWait(t)
	f := newFakeAPIM(t)
	failing := seedGatewayAPI(t, db, shopV("v2"))
	f.failAlways("import", 503)
	runSync(t, c, f)
	require.Equal(t, models.CPSyncStatusFailed, readSyncRow(t, db, failing).Status)

	f.clearFailures()
	f.resetLog()
	require.NoError(t, c.SyncAPIToOnPremAPIM(f.config(), failing))

	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, failing).Status, "an explicit sync is not held back by the wait")
}

func TestSyncAPI_RejectsAnUnknownAPI(t *testing.T) {
	c, _ := newSyncTestClient(t)
	f := newFakeAPIM(t)
	assert.Error(t, c.SyncAPIToOnPremAPIM(f.config(), "no-such-uuid"))
	assert.Error(t, c.SyncAPIToOnPremAPIM(nil, "x"))
}

// The checkpoint written before the old version is undeployed moves updated_at. That write is the
// run's own, so a later failure in the same run must still count as a failed run, not as an edit.
func TestSync_VersionChangeUndeployTransientFailureKeepsTheBackoff(t *testing.T) {
	c, db := newSyncTestClient(t)
	realWait(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 503)
	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	require.Equal(t, models.CPSyncStatusFailed, row.Status)
	require.Equal(t, "apim-1", row.Info.PreviousID, "the checkpoint was written")
	assert.False(t, row.Info.Permanent)
	assert.Equal(t, 1, row.Info.Attempts, "the checkpoint write is not an edit")
	assert.Greater(t, row.Info.NextRetryAt, time.Now().Unix(), "the failed undeploy waits before the next run")
}

func TestSync_VersionChangeUndeployPermanentFailureIsNotRetried(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 400)
	runSync(t, c, f)

	// The new version is deployed, but the old one is still deployed here: that is a failure the
	// next full run must not skip over as a success.
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status, "a refused undeploy of the old version is not a success")
	assert.True(t, row.Info.Permanent)
	assert.Contains(t, row.Info.Error, "previous version")
	assert.Equal(t, "apim-2", row.Info.ID, "the new version's APIM id is kept")
	assert.Equal(t, "apim-1", row.Info.PreviousID, "the old version stays recorded")
	assert.Equal(t, 1, f.count("undeploy"), "a 400 is final: it is not retried")

	f.resetLog()
	runSync(t, c, f)
	assert.Zero(t, f.count("import")+f.count("undeploy"), "nothing is retried until the API is updated")
}

// An API whose previous version could not be undeployed, and whose manifest cannot be exported,
// is rejected locally before any call is made to APIM.
func TestSync_UnexportableManifestIsRejectedBeforeTheOldVersionIsUndeployed(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 503)
	runSync(t, c, f)
	require.Equal(t, "apim-1", readSyncRow(t, db, uuid).Info.PreviousID)

	f.clearFailures()
	f.resetLog()
	broken := shopV("v3")
	broken.Upstream = "" // no upstream URL: it cannot be exported
	editGatewayAPI(t, db, uuid, broken, models.StateDeployed)
	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.True(t, row.Info.Permanent, "a local export error is permanent")
	assert.Zero(t, f.count("undeploy")+f.count("import")+f.count("info"), "APIM is not called for it")
}

// A reconnect tries a transiently failed API again at once; an ordinary run still waits for it.
func TestResync_OnReconnectIgnoresTheRetryDelay(t *testing.T) {
	c, db := newSyncTestClient(t)
	realWait(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	f.failAlways("import", 503)
	runSync(t, c, f)
	row := readSyncRow(t, db, uuid)
	require.Equal(t, models.CPSyncStatusFailed, row.Status)
	require.Greater(t, row.Info.NextRetryAt, time.Now().Unix())

	f.clearFailures()
	f.resetLog()
	runSync(t, c, f)
	assert.Zero(t, f.count("import"), "an ordinary run waits for the retry time")

	require.NoError(t, c.ResyncArtifactsToOnPremAPIM(f.config()))
	assert.Equal(t, 1, f.count("import"), "a reconnect does not")
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

func TestResync_OnReconnectStillSkipsPermanentFailures(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	f.failAlways("import", 409)
	runSync(t, c, f)
	require.True(t, readSyncRow(t, db, uuid).Info.Permanent)

	f.clearFailures()
	f.resetLog()
	require.NoError(t, c.ResyncArtifactsToOnPremAPIM(f.config()))
	assert.Zero(t, f.count("import"), "a permanent failure waits for an edit")
}

// An edit that arrives while the run is importing the older content must not be marked synced.
func TestSync_EditDuringImportLeavesTheAPIPending(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	edited := shopV("v2")
	edited.Context = "/testshop-new"
	var once sync.Once
	f.onImport = func() {
		once.Do(func() { editGatewayAPIFromHook(t, db, uuid, edited, models.StateDeployed) })
	}

	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusPending, row.Status, "the edit has not been sent yet")
	assert.Equal(t, "apim-1", row.Info.ID, "the APIM id from this import is kept")

	// The next run sends the edit to the same APIM API.
	runSync(t, c, f)
	row = readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, 1, f.apiCount(), "the edit updates the same APIM API")
	assert.Equal(t, "/testshop-new", f.lastImport().Context)
}

// A retry time further away than the longest backoff comes from a clock that moved; it must not
// keep the API waiting.
func TestRetryNotDue_IgnoresARetryTimeBeyondTheLongestBackoff(t *testing.T) {
	now := time.Now()
	mk := func(next time.Time) *models.StoredConfig {
		info := models.CPSyncInfoData{Error: "e", Attempts: 2, NextRetryAt: next.Unix()}
		return &models.StoredConfig{CPSyncStatus: models.CPSyncStatusFailed, CPSyncInfo: info.Encode()}
	}
	assert.True(t, retryNotDue(mk(now.Add(time.Minute)), now), "within the longest backoff: wait")
	assert.False(t, retryNotDue(mk(now.Add(maxCrossRunBackoff+time.Hour)), now), "implausibly far: due")
	assert.False(t, retryNotDue(mk(now.Add(-time.Second)), now), "in the past: due")
}

// The window the compare-and-set closes: the edit commits after the run last looked at the row
// and before its status write. The run must not overwrite the edit's pending status.
func TestSync_EditJustBeforeTheSuccessWriteLeavesTheAPIPending(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	edited := shopV("v2")
	edited.Context = "/testshop-new"
	var once sync.Once
	c.db = &faultyDB{Storage: c.db, beforeStatusWrite: func(id string, status models.CPSyncStatus) {
		if status == models.CPSyncStatusSuccess {
			once.Do(func() { editGatewayAPIFromHook(t, db, id, edited, models.StateDeployed) })
		}
	}}

	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusPending, row.Status, "the edit has not been sent yet")
	assert.Equal(t, "apim-1", row.Info.ID, "the APIM id from this import is kept")

	runSync(t, c, f)
	row = readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, 1, f.apiCount(), "the edit updates the same APIM API")
	assert.Equal(t, "/testshop-new", f.lastImport().Context)
}

// An edit that lands while the old version is being undeployed comes after the run's own
// checkpoint write. Taking a fresh baseline from a read after that write would swallow it.
func TestSync_EditDuringThePreviousVersionUndeployLeavesTheAPIPending(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	edited := shopV("v3")
	edited.Context = "/testshop-v3-new"
	var once sync.Once
	f.onUndeploy = func() {
		once.Do(func() { editGatewayAPIFromHook(t, db, uuid, edited, models.StateDeployed) })
	}

	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusPending, row.Status, "the edit made during the undeploy is not marked synced")
	assert.Equal(t, "apim-2", row.Info.ID, "the new version's APIM id is kept")

	runSync(t, c, f)
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
	assert.Equal(t, "/testshop-v3-new", f.lastImport().Context, "the next run sends the edit")
}
