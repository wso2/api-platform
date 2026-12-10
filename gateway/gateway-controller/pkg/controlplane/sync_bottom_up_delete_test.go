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

package controlplane

import (
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

// logCapture collects the client's log lines so a test can assert on what an operator would read.
type logCapture struct {
	mu    sync.Mutex
	lines []string
}

func (l *logCapture) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, string(p))
	return len(p), nil
}

func (l *logCapture) has(sub string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.Contains(line, sub) {
			return true
		}
	}
	return false
}

func (l *logCapture) line(sub string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.Contains(line, sub) {
			return line
		}
	}
	return ""
}

func (l *logCapture) waitFor(t *testing.T, sub string) {
	t.Helper()
	require.Eventually(t, func() bool { return l.has(sub) }, 10*time.Second, 10*time.Millisecond,
		"log line %q never appeared", sub)
}

func captureLogs(c *Client) *logCapture {
	l := &logCapture{}
	c.logger = slog.New(slog.NewTextHandler(l, nil))
	return l
}

// deployedThenMarkedForUndeploy syncs an API to APIM, then marks it undeployed and pending, the
// state the delete handler leaves the row in. It returns the copy of the row the handler takes.
func deployedThenMarkedForUndeploy(t *testing.T, c *Client, f *fakeAPIM, uuid string) *models.StoredConfig {
	t.Helper()
	runSync(t, c, f)
	editGatewayAPI(t, c.db, uuid, shopV("v2"), models.StateUndeployed)
	snapshot, err := c.db.GetConfig(uuid)
	require.NoError(t, err)
	return snapshot
}

func TestUndeployFromOnPremAPIM_UndeploysAndReportsFinished(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	snapshot := deployedThenMarkedForUndeploy(t, c, f, uuid)
	id := readSyncRow(t, db, uuid).Info.ID

	finished := c.UndeployFromOnPremAPIM(f.config(), snapshot, 10*time.Second)

	assert.True(t, finished)
	assert.Equal(t, 1, f.count("undeploy:"+id), "the revision is undeployed from APIM")
}

// The delete removes the row right after the wait ends, so the undeploy must not depend on it.
func TestUndeployFromOnPremAPIM_StillUndeploysAfterTheRowIsDeleted(t *testing.T) {
	c, db := newSyncTestClient(t)
	logs := captureLogs(c)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	snapshot := deployedThenMarkedForUndeploy(t, c, f, uuid)
	id := readSyncRow(t, db, uuid).Info.ID
	require.NoError(t, db.DeleteConfig(uuid))

	finished := c.UndeployFromOnPremAPIM(f.config(), snapshot, 10*time.Second)

	assert.True(t, finished)
	assert.Equal(t, 1, f.count("undeploy:"+id), "the undeploy ran from the copy, with no row to read")
	assert.True(t, logs.has("API was deleted during the run"))
	assert.False(t, logs.has("failed to record sync status"), "a deleted row is not an error")
	assert.False(t, logs.has("undeployed successfully"), "nothing was recorded, so nothing is reported as recorded")
}

// A slow APIM must not hold the caller (the delete) past its limit, and must not lose the undeploy.
func TestUndeployFromOnPremAPIM_ReturnsAtTheLimitAndFinishesInTheBackground(t *testing.T) {
	c, db := newSyncTestClient(t)
	logs := captureLogs(c)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	snapshot := deployedThenMarkedForUndeploy(t, c, f, uuid)
	id := readSyncRow(t, db, uuid).Info.ID

	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	var calls atomic.Int32
	f.onUndeploy = func() {
		calls.Add(1)
		<-release
	}

	start := time.Now()
	finished := c.UndeployFromOnPremAPIM(f.config(), snapshot, 100*time.Millisecond)

	assert.False(t, finished, "the undeploy is still running when the wait ends")
	assert.Less(t, time.Since(start), 5*time.Second)
	require.NoError(t, db.DeleteConfig(uuid)) // what the delete does next

	once.Do(func() { close(release) })
	logs.waitFor(t, "API was deleted during the run")
	assert.Equal(t, int32(1), calls.Load())
	assert.Equal(t, 1, f.count("undeploy:"+id), "the undeploy completed in the background")
	assert.False(t, logs.has("failed to record sync status"))
}

// The delete queues behind the API a run is importing, so that wait is bounded too.
func TestUndeployFromOnPremAPIM_ReturnsAtTheLimitWhileARunHoldsTheLock(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	runSync(t, c, f)
	id := readSyncRow(t, db, uuid).Info.ID
	// A run is importing another API. The first API is marked for undeploy only after the run
	// has chosen its candidates, as a delete arriving mid-run would.
	seedGatewayAPI(t, db, otherShop())
	release, done := startRunBlockedOnTheFirstImport(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)
	snapshot, err := db.GetConfig(uuid)
	require.NoError(t, err)

	finished := c.UndeployFromOnPremAPIM(f.config(), snapshot, 100*time.Millisecond)
	assert.False(t, finished, "the run still holds the lock")
	assert.Equal(t, 0, f.count("undeploy:"+id))

	release()
	require.NoError(t, <-done)
	require.Eventually(t, func() bool { return f.count("undeploy:"+id) == 1 }, 10*time.Second, 10*time.Millisecond,
		"the undeploy runs once the run lets go")
}

func TestUndeployFromOnPremAPIM_IgnoresWhatItCannotSync(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	assert.True(t, c.UndeployFromOnPremAPIM(f.config(), nil, time.Second))
	assert.True(t, c.UndeployFromOnPremAPIM(nil, &models.StoredConfig{Origin: models.OriginGatewayAPI}, time.Second))
	notGateway := seedGatewayAPI(t, db, shopV("v2"))
	row, err := db.GetConfig(notGateway)
	require.NoError(t, err)
	row.Origin = models.OriginControlPlane
	assert.True(t, c.UndeployFromOnPremAPIM(f.config(), row, time.Second), "an API from APIM is not undeployed from here")
	assert.Empty(t, f.opLog())
}

func TestSync_ADeletedAPIIsNotReportedAsEditedOrSynced(t *testing.T) {
	c, db := newSyncTestClient(t)
	logs := captureLogs(c)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	var once sync.Once
	f.onImport = func() { once.Do(func() { require.NoError(t, db.DeleteConfig(uuid)) }) }

	runSync(t, c, f)

	assert.True(t, logs.has("API was deleted during the run"))
	assert.False(t, logs.has("edited during the run"), "the API was deleted, not edited")
	assert.False(t, logs.has("failed to record sync status"), "a deleted row is not an error")
	assert.False(t, logs.has("API synced successfully"))
}

func TestSync_AnEditedAPIIsNotReportedAsSynced(t *testing.T) {
	c, db := newSyncTestClient(t)
	logs := captureLogs(c)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	edited := shopV("v2")
	edited.Context = "/testshop-new"
	var once sync.Once
	f.onImport = func() {
		once.Do(func() { editGatewayAPIFromHook(t, db, uuid, edited, models.StateDeployed) })
	}

	runSync(t, c, f)

	assert.True(t, logs.has("edited during the run, leaving it pending"))
	assert.False(t, logs.has("API synced successfully"), "the edit has not been sent, so the API is not synced")
	assert.Equal(t, models.CPSyncStatusPending, readSyncRow(t, db, uuid).Status)
}

func TestSync_AnAPISyncedNormallyIsReportedAsSynced(t *testing.T) {
	c, db := newSyncTestClient(t)
	logs := captureLogs(c)
	f := newFakeAPIM(t)
	seedGatewayAPI(t, db, shopV("v2"))

	runSync(t, c, f)

	assert.True(t, logs.has("API synced successfully"))
	assert.True(t, logs.has("Bottom-up API sync completed"))
	assert.False(t, logs.has("finished with failures"))
	assert.Contains(t, logs.line("Bottom-up API sync completed"), "synced=1")
}

func TestSync_ARunThatFailedEveryAPIIsNotReportedAsSuccessful(t *testing.T) {
	c, db := newSyncTestClient(t)
	logs := captureLogs(c)
	f := newFakeAPIM(t)
	seedGatewayAPI(t, db, shopV("v2"))
	seedGatewayAPI(t, db, otherShop())
	f.failAlways("import", 503)

	runSync(t, c, f)

	assert.True(t, logs.has("Bottom-up API sync finished with failures"))
	assert.False(t, logs.has("Bottom-up API sync completed"), "a run where everything failed did not complete")
	line := logs.line("finished with failures")
	assert.Contains(t, line, "failed=2")
	assert.Contains(t, line, "synced=0")
	assert.Contains(t, line, "candidates=2")
}

func TestSync_ARunWithOneFailureCountsBoth(t *testing.T) {
	c, db := newSyncTestClient(t)
	logs := captureLogs(c)
	f := newFakeAPIM(t)
	seedGatewayAPI(t, db, shopV("v2"))
	other := seedGatewayAPI(t, db, otherShop())
	// The second API fails permanently on import; the first is fine.
	var imports atomic.Int32
	f.onImport = func() {
		if imports.Add(1) == 2 {
			f.failNext("import", 400)
		}
	}

	runSync(t, c, f)

	assert.Equal(t, models.CPSyncStatusFailed, readSyncRow(t, db, other).Status)
	line := logs.line("finished with failures")
	assert.Contains(t, line, "failed=1")
	assert.Contains(t, line, "synced=1")
}

// A delete of an API whose first import is still running has no APIM id to undeploy, so the
// sync undoes what the import deployed once it sees the row is gone.
func TestSync_AnAPIDeletedDuringItsFirstImportIsUndeployedFromAPIM(t *testing.T) {
	c, db := newSyncTestClient(t)
	logs := captureLogs(c)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	var once sync.Once
	f.onImport = func() { once.Do(func() { require.NoError(t, db.DeleteConfig(uuid)) }) }

	runSync(t, c, f)

	require.Equal(t, 1, f.apiCount(), "the import went through")
	assert.Equal(t, 1, f.count("undeploy"), "the imported revision is undeployed")
	for id, a := range f.apis {
		assert.Equal(t, a.Revision, f.undeployedRevision[id], "it is the revision the import created")
	}
	assert.True(t, logs.has("undeployed the imported revision from APIM"))
	assert.False(t, logs.has("failed to record sync status"))
	assert.False(t, logs.has("API synced successfully"))
}

// A later import (the API already has an APIM id) is undone the same way: the delete's own
// undeploy ran before this import deployed its new revision.
func TestSync_AnAPIDeletedDuringALaterImportIsUndeployedFromAPIM(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	runSync(t, c, f)
	require.Equal(t, 0, f.count("undeploy"))
	edited := shopV("v2")
	edited.Context = "/testshop-new"
	editGatewayAPI(t, db, uuid, edited, models.StateDeployed)
	var once sync.Once
	f.onImport = func() { once.Do(func() { require.NoError(t, db.DeleteConfig(uuid)) }) }

	runSync(t, c, f)

	assert.Equal(t, 1, f.apiCount(), "the edit updates the same APIM API")
	assert.Equal(t, 1, f.count("undeploy"), "the revision the second import deployed is undeployed")
	for id, a := range f.apis {
		assert.Equal(t, a.Revision, f.undeployedRevision[id])
	}
}

func TestSync_AnAPIThatStillExistsIsNotUndeployedAfterItsImport(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	seedGatewayAPI(t, db, shopV("v2"))

	runSync(t, c, f)

	assert.Equal(t, 0, f.count("undeploy"))
}

func TestSync_AnEditedAPIIsNotUndeployedAfterItsImport(t *testing.T) {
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

	assert.Equal(t, 0, f.count("undeploy"), "an edit keeps the API; only a delete undoes the import")
}

func TestSync_AFailedUndeployAfterADeleteIsOnlyLogged(t *testing.T) {
	c, db := newSyncTestClient(t)
	logs := captureLogs(c)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	f.failAlways("undeploy:apim-1", 503)
	var once sync.Once
	f.onImport = func() { once.Do(func() { require.NoError(t, db.DeleteConfig(uuid)) }) }

	runSync(t, c, f) // must return normally

	assert.True(t, logs.has("the imported revision could not be undeployed from APIM"))
	assert.False(t, logs.has("undeployed the imported revision from APIM"))
}

// A delete can arrive while a version change (v2 to v3) is importing. The delete's copy of the row
// holds the v2 APIM id, but by the time the undeploy gets the lock the import has finished and
// moved the API to v3's id, so v3 is what must be undeployed.
func TestUndeployFromOnPremAPIM_UndeploysTheVersionAVersionChangeMovedTo(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	runSync(t, c, f)
	oldID := readSyncRow(t, db, uuid).Info.ID
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed) // a version change, pending

	release, done := startRunBlockedOnTheFirstImport(t, c, f) // importing v3, holding the lock

	// The delete handler marks the row undeployed and copies it, while the import runs.
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateUndeployed)
	copied, err := db.GetConfig(uuid)
	require.NoError(t, err)
	require.Equal(t, oldID, models.ParseCPSyncInfo(copied.CPSyncInfo).ID, "the copy holds the old version's id")
	assert.False(t, c.UndeployFromOnPremAPIM(f.config(), copied, 100*time.Millisecond), "it waits behind the import")

	release()
	require.NoError(t, <-done)

	require.Eventually(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.apis) == 2
	}, 10*time.Second, 10*time.Millisecond, "the import created the v3 API")
	var newID string
	f.mu.Lock()
	for id := range f.apis {
		if id != oldID {
			newID = id
		}
	}
	f.mu.Unlock()
	require.NotEmpty(t, newID)
	require.Eventually(t, func() bool { return f.count("undeploy:"+newID) == 1 }, 10*time.Second, 10*time.Millisecond,
		"the version the import moved the API to is undeployed, not the old one again")
	f.mu.Lock()
	assert.Equal(t, f.apis[newID].Revision, f.undeployedRevision[newID])
	f.mu.Unlock()
}

// flakyGetDB fails GetConfig a set number of times with a database error, then behaves normally.
type flakyGetDB struct {
	storage.Storage
	failures atomic.Int32
	calls    atomic.Int32
}

func (d *flakyGetDB) GetConfig(uuid string) (*models.StoredConfig, error) {
	d.calls.Add(1)
	if d.failures.Add(-1) >= 0 {
		return nil, errors.New("database is busy")
	}
	return d.Storage.GetConfig(uuid)
}

// A failed read of the row is not "the row is gone": the copy would undeploy the old revision
// and leak the one a sync moved the API to. The read is tried again first.
func TestUndeployTarget_RetriesAFailedReadBeforeUsingTheCopy(t *testing.T) {
	c, db := newSyncTestClient(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	copied, err := db.GetConfig(uuid)
	require.NoError(t, err)
	copied.CPArtifactID = "old-copy"
	flaky := &flakyGetDB{Storage: db}
	flaky.failures.Store(2)
	c.db = flaky

	target := c.undeployTarget(copied)

	assert.NotEqual(t, "old-copy", target.CPArtifactID, "the stored row was used once the read worked")
	assert.Equal(t, models.StateUndeployed, target.DesiredState)
	assert.Equal(t, int32(3), flaky.calls.Load())
}

func TestUndeployTarget_UsesTheCopyOnlyWhenTheRowIsGoneOrTheReadKeepsFailing(t *testing.T) {
	c, db := newSyncTestClient(t)
	logs := captureLogs(c)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	copied, err := db.GetConfig(uuid)
	require.NoError(t, err)

	flaky := &flakyGetDB{Storage: db}
	flaky.failures.Store(1000)
	c.db = flaky
	assert.Same(t, copied, c.undeployTarget(copied), "a read that keeps failing falls back to the copy")
	assert.Equal(t, int32(maxBottomUpSyncAttempts), flaky.calls.Load(), "after the same number of tries as an APIM call")
	assert.True(t, logs.has("could not reload the API before its undeploy"))

	c.db = db
	require.NoError(t, db.DeleteConfig(uuid))
	assert.Same(t, copied, c.undeployTarget(copied), "a deleted row falls back to the copy at once")
}
