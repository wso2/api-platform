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
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

func shopV(version string) gatewayAPI {
	return gatewayAPI{
		Name: "TestShop", Version: version, Context: "/testshop", Upstream: "https://backend.example.com",
		Ops: [][2]string{{"GET", "/items"}},
	}
}

// waitUntilBlockedOnAPILock waits until a goroutine running syncBottomUpAPI is blocked waiting for a
// per-API lock. It is how a test knows a second pass has really reached the lock, instead of
// assuming it did after a fixed sleep. The timeout is only the failure deadline.
func waitUntilBlockedOnAPILock(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		buf := make([]byte, 1<<20)
		dump := string(buf[:runtime.Stack(buf, true)])
		for _, g := range strings.Split(dump, "\n\n") {
			if strings.Contains(g, "syncBottomUpAPI") && strings.Contains(g, "lockBottomUpAPI") &&
				(strings.Contains(g, "sync.(*Mutex).Lock") || strings.Contains(g, "sync.(*Mutex).lockSlow")) &&
				strings.Contains(g, "sync.runtime_SemacquireMutex") {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no pass is waiting for the per-API lock")
}

// syncedShop seeds one API at version v2, syncs it once and returns its UUID.
func syncedShop(t *testing.T, c *Client, f *fakeAPIM) string {
	t.Helper()
	uuid := seedGatewayAPI(t, c.db, shopV("v2"))
	runSync(t, c, f)
	row := readSyncRow(t, c.db, uuid)
	require.Equal(t, models.CPSyncStatusSuccess, row.Status)
	require.Equal(t, "apim-1", row.ArtifactID)
	f.resetLog()
	return uuid
}

// --- first sync, id storage ---

func TestSync_FirstSyncStoresIDAndRevision(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))

	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-1", row.ArtifactID)
	assert.Equal(t, "apim-1", row.Info.ID)
	assert.NotEmpty(t, row.Info.Revision)
	assert.Empty(t, row.Info.Error)
	assert.Equal(t, []string{"import"}, f.opLog(), "a first sync only imports")
}

func TestSync_ExportsContextTemplate(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	g := shopV("v2")
	g.Context = "/testshop/$version"
	seedGatewayAPI(t, db, g)

	runSync(t, c, f)

	assert.Equal(t, "/testshop/{version}", f.lastImport().Context)
}

// --- swagger: APIM's definition is kept as it is ---

func TestSync_UpdateKeepsAPIMSwaggerAsItIs(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	// An APIM user edits the description of /items in the stored swagger.
	f.update("apim-1", func(a *fakeAPIMAPI) {
		a.Swagger = strings.Replace(a.Swagger, "Successful response", "Edited in APIM", 1)
	})
	stored := f.get("apim-1").Swagger

	g := shopV("v2")
	g.Ops = append(g.Ops, [2]string{"GET", "/extra"})
	editGatewayAPI(t, db, uuid, g, models.StateDeployed)
	runSync(t, c, f)

	swagger := f.lastImport().Swagger
	assert.Equal(t, stored, swagger, "the swagger APIM holds is sent back unchanged")
	assert.NotContains(t, swagger, "/extra", "an operation added on the gateway is not applied")
	assert.Contains(t, swagger, "Edited in APIM", "APIM's edit survives")
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

func TestSync_RemovedOperationStaysInAPIMSwagger(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	two := shopV("v2")
	two.Ops = [][2]string{{"GET", "/items"}, {"GET", "/more"}}
	uuid := seedGatewayAPI(t, db, two)
	runSync(t, c, f)
	require.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
	stored := f.get("apim-1").Swagger
	require.Contains(t, stored, "/more", "APIM starts with both operations")
	f.resetLog() // so lastImport below can only be the import of the second sync

	one := shopV("v2") // the gateway drops /more
	editGatewayAPI(t, db, uuid, one, models.StateDeployed)
	runSync(t, c, f)

	assert.Equal(t, stored, f.lastImport().Swagger, "an operation removed on the gateway is not removed from APIM")
	assert.Contains(t, f.lastImport().Swagger, "/more", "the removed operation is still in APIM's swagger")
}

func TestSync_SwaggerFetchNotFoundFallsBackToGeneration(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	f.failAlways("swagger:apim-1", 404)

	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	runSync(t, c, f)

	assert.Equal(t, 1, f.count("import"))
	assert.Contains(t, f.lastImport().Swagger, "/items", "the swagger is generated locally")
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

func TestSync_SwaggerFetchOtherErrorsNeverFallBackSilently(t *testing.T) {
	for _, status := range []int{500, 503, 401, 403, 429} {
		t.Run(statusName(status), func(t *testing.T) {
			c, db := newSyncTestClient(t)
			f := newFakeAPIM(t)
			uuid := syncedShop(t, c, f)
			f.failAlways("swagger:apim-1", status)

			editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
			runSync(t, c, f)

			assert.Equal(t, 0, f.count("import"), "APIM's swagger must not be overwritten after a failed read")
			assert.Equal(t, maxBottomUpSyncAttempts, f.count("swagger"), "a transient read error is retried")
			row := readSyncRow(t, db, uuid)
			assert.Equal(t, models.CPSyncStatusFailed, row.Status)
			assert.False(t, row.Info.Permanent)
			assert.Equal(t, "apim-1", row.ArtifactID, "the id survives")
		})
	}
}

func statusName(code int) string { return fmt.Sprintf("status_%d", code) }

// --- R3: version change ---

func TestSync_VersionChangeImportsNewVersionAndUndeploysOld(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	f.update("apim-1", func(a *fakeAPIMAPI) { a.Status = "PUBLISHED" })

	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	runSync(t, c, f)

	assert.Equal(t, []string{"info:apim-1", "import", "undeploy:apim-1"}, f.opLog(),
		"read the stored version, import the new one, undeploy the old revision, leave its lifecycle alone")
	assert.Equal(t, 2, f.apiCount())

	v3 := f.get("apim-2")
	require.NotNil(t, v3)
	assert.Equal(t, "v3", v3.Version)
	assert.Contains(t, f.lastImport().Swagger, "/items", "the new version gets a generated swagger")

	old := f.get("apim-1")
	assert.False(t, old.Deployed, "the old version is undeployed")
	assert.Equal(t, "PUBLISHED", old.Status, "the old version's lifecycle state is not changed")

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-2", row.ArtifactID)
	assert.Equal(t, "apim-2", row.Info.ID)
	assert.Empty(t, row.Info.PreviousID, "nothing left to undeploy")
	assert.Empty(t, row.Info.PreviousError)
}

func TestSync_VersionChangeNeverChangesTheOldVersionLifecycle(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f) // fake status stays CREATED

	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	runSync(t, c, f)

	assert.Equal(t, 0, f.count("lifecycle"), "the lifecycle is never changed")
	assert.Equal(t, 1, f.count("undeploy"))
	assert.False(t, f.get("apim-1").Deployed)
	assert.Equal(t, "CREATED", f.get("apim-1").Status)
}

func TestSync_VersionChangeNeverUsesCopyAPI(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	runSync(t, c, f)
	for _, op := range f.opLog() {
		assert.NotContains(t, op, "copy", "version change is import-only")
	}
}

func TestSync_VersionChangeUndeployFailureIsResumedWithoutAnotherAPI(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	f.update("apim-1", func(a *fakeAPIMAPI) { a.Status = "PUBLISHED" })

	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 503) // the undeploy of the old version keeps failing after the import
	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.False(t, row.Info.Permanent, "a 503 is retried on the next run")
	assert.Equal(t, "apim-2", row.Info.ID, "the new id is stored before the undeploy step")
	assert.Equal(t, "apim-1", row.Info.PreviousID, "the old version is remembered for the undeploy")
	assert.NotEmpty(t, row.Info.PreviousRevision)
	assert.Equal(t, "apim-2", row.ArtifactID)
	assert.Equal(t, 2, f.apiCount())

	// APIM recovers: the next run (no edit) must finish the undeploy and not create a third API.
	f.clearFailures()
	runSync(t, c, f)

	assert.Equal(t, 2, f.apiCount(), "a re-run updates the new version, it never creates another")
	row = readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-2", row.Info.ID)
	assert.Empty(t, row.Info.PreviousID)
	assert.False(t, f.get("apim-1").Deployed)
	assert.Equal(t, "PUBLISHED", f.get("apim-1").Status, "the lifecycle state is left as it was")
}

func TestSync_VersionChangeAfterCrashBeforeIDWasStoredUpdatesSameNewVersion(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	// First attempt: the import landed in APIM, but the controller died before it stored the new id.
	// APIM therefore already holds v3 while the DB still points at the old version.
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.mu.Lock()
	f.nextID = 2
	f.apis["apim-2"] = &fakeAPIMAPI{ID: "apim-2", Name: "TestShop", Version: "v3", Status: "CREATED", Revision: "rev-x", Deployed: true}
	f.mu.Unlock()
	require.Equal(t, "apim-1", readSyncRow(t, db, uuid).ArtifactID, "the DB still points at the old version")

	runSync(t, c, f)

	assert.Equal(t, 2, f.apiCount(), "the import matched the existing v3 by name+version, no third API")
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-2", row.Info.ID)
	assert.Empty(t, row.Info.PreviousID)
	assert.False(t, f.get("apim-1").Deployed, "the old version is still undeployed")
}

func TestSync_VersionRevertImportsOntoTheOldVersionWithoutError(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	f.update("apim-1", func(a *fakeAPIMAPI) { a.Status = "PUBLISHED" })
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	runSync(t, c, f)
	require.Equal(t, "apim-2", readSyncRow(t, db, uuid).ArtifactID)
	require.Equal(t, "PUBLISHED", f.get("apim-1").Status, "the version the gateway left stays published")

	// Version set back to v2: the v2 API already exists in APIM.
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	runSync(t, c, f)

	assert.Equal(t, 2, f.apiCount(), "no third API is created")
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-1", row.Info.ID)
	assert.Empty(t, row.Info.Error)
	assert.False(t, f.get("apim-2").Deployed, "the version the gateway left is undeployed")

	// And the next trigger has nothing to do: no error loop.
	f.resetLog()
	runSync(t, c, f)
	assert.Empty(t, f.opLog())
}

func TestSync_UndeployPreviousNotFoundCountsAsDone(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 404)

	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status, "a 404 on the undeploy means it is already done")
	assert.Empty(t, row.Info.PreviousID)
	assert.Empty(t, row.Info.PreviousError)
	assert.Equal(t, 1, f.count("import"))
	assert.Equal(t, 1, f.count("undeploy"), "a 404 is final: it is not retried")
}

func TestSync_UndeployPreviousNotFoundIsFinalEvenIfLaterCallsWouldFail(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failNext("undeploy:apim-1", 404, 503, 503)

	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status, "the 404 already confirmed the undeploy")
	assert.Empty(t, row.Info.PreviousID)
	assert.Equal(t, 1, f.count("undeploy"))
}

func TestSync_UndeployPreviousTransientErrorIsRetriedWithinTheRun(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failNext("undeploy:apim-1", 503)

	runSync(t, c, f)

	assert.Equal(t, 2, f.count("undeploy"))
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
	assert.Equal(t, 1, f.count("import"), "only the undeploy call is repeated, not the import")
}

func TestSync_PermanentPreviousErrorKeepsThePreviousVersionAndDoesNotBlock(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 400)

	runSync(t, c, f)

	assert.Equal(t, 1, f.count("undeploy"), "a permanent error is not retried")
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status, "the new version is in place; the sync does not stay failed")
	assert.Equal(t, "apim-2", row.Info.ID)
	assert.Contains(t, row.Info.PreviousError, "400")
	assert.Equal(t, "apim-1", row.Info.PreviousID, "the cleanup target is not lost")
	assert.NotEmpty(t, row.Info.PreviousRevision)

	f.resetLog()
	runSync(t, c, f)
	assert.Empty(t, f.opLog(), "nothing is retried automatically afterwards")

	// An update of the API tries the undeploy again; once APIM accepts it the error is cleared.
	f.clearFailures()
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	runSync(t, c, f)
	row = readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Empty(t, row.Info.PreviousID)
	assert.Empty(t, row.Info.PreviousError)
	assert.False(t, f.get("apim-1").Deployed)
}

func TestSync_UndeployCheckpointIsResumedEvenWhenTheImportCannotRun(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 503)
	runSync(t, c, f)
	require.Equal(t, "apim-1", readSyncRow(t, db, uuid).Info.PreviousID)

	// The undeploy endpoint recovers, but reading the new version from APIM now fails: the old
	// code never reached the undeploy step in that case.
	f.clearFailures()
	f.failAlways("info:apim-2", 503)
	f.resetLog()
	runSync(t, c, f)

	assert.False(t, f.get("apim-1").Deployed, "the previous version is undeployed without waiting for the import")
	row := readSyncRow(t, db, uuid)
	assert.Empty(t, row.Info.PreviousID, "the checkpoint is cleared once the undeploy worked")
	assert.Equal(t, models.CPSyncStatusFailed, row.Status, "the pending update still fails and is retried")
	assert.Equal(t, "apim-2", row.Info.ID)
}

func TestSync_UndeployCheckpointStillFailingStopsBeforeTheImport(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 503)
	runSync(t, c, f)
	f.resetLog()

	runSync(t, c, f) // still failing

	assert.Equal(t, 0, f.count("import"))
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.False(t, row.Info.Permanent)
	assert.Equal(t, "apim-1", row.Info.PreviousID, "the checkpoint is kept for the next attempt")
}

func TestSync_SecondVersionChangeWhileUndeployIsBlockedIsPermanent(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 400)
	runSync(t, c, f)
	require.Equal(t, "apim-1", readSyncRow(t, db, uuid).Info.PreviousID, "version change v2->v3 is blocked")
	f.resetLog()

	editGatewayAPI(t, db, uuid, shopV("v4"), models.StateDeployed)
	runSync(t, c, f)

	assert.Equal(t, 0, f.count("import"), "no third API is created")
	assert.Equal(t, 2, f.apiCount())
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.True(t, row.Info.Permanent)
	assert.Contains(t, row.Info.Error, "could not be undeployed")
	assert.Equal(t, "apim-2", row.Info.ID, "ids are kept")
	assert.Equal(t, "apim-1", row.Info.PreviousID, "the pending undeploy is kept")

	// Setting the version back to the current one is a plain update: it syncs, and the blocked
	// undeploy stays recorded.
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	runSync(t, c, f)
	row = readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-1", row.Info.PreviousID)
}

func TestSync_SecondVersionChangeResumesTheUndeployFirst(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 503)
	runSync(t, c, f)
	require.Equal(t, "apim-1", readSyncRow(t, db, uuid).Info.PreviousID)
	f.clearFailures()

	editGatewayAPI(t, db, uuid, shopV("v4"), models.StateDeployed)
	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status, "the pending undeploy is finished, then v4 is created")
	assert.Equal(t, "apim-3", row.Info.ID)
	assert.Empty(t, row.Info.PreviousID)
	assert.False(t, f.get("apim-1").Deployed)
	assert.False(t, f.get("apim-2").Deployed)
}

func TestSync_VersionCheckReadErrorNeverImportsABlindDuplicate(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("info:apim-1", 503)

	runSync(t, c, f)

	assert.Equal(t, 0, f.count("import"), "a failed read must not skip the version check")
	assert.Equal(t, 1, f.apiCount())
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.False(t, row.Info.Permanent)
	assert.Equal(t, "apim-1", row.ArtifactID)

	f.clearFailures()
	runSync(t, c, f)
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status, "recovers once APIM answers")
	assert.Equal(t, "apim-2", readSyncRow(t, db, uuid).ArtifactID)
}

func TestSync_StoredAPIGoneInAPIMImportsByNameAndVersion(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	f.mu.Lock()
	delete(f.apis, "apim-1") // deleted in APIM by an admin
	f.mu.Unlock()

	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	runSync(t, c, f)

	assert.Equal(t, 0, f.count("swagger"), "nothing to merge with")
	assert.Equal(t, 1, f.count("import"))
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-2", row.Info.ID, "the id is corrected by the import")
}

// --- R5: failure handling ---

func TestSync_PermanentFailureKeepsIDAndIsNotRetried(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	before := readSyncRow(t, db, uuid)
	f.failAlways("import", 409)

	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	runSync(t, c, f)

	assert.Equal(t, 1, f.count("import"), "a 409 is tried once")
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.True(t, row.Info.Permanent)
	assert.Contains(t, row.Info.Error, "409")
	assert.Equal(t, "apim-1", row.ArtifactID, "the failed sync must not wipe the APIM id")
	assert.Equal(t, before.Info.ID, row.Info.ID)
	assert.Equal(t, before.Info.Revision, row.Info.Revision)

	// Another API is added: the permanent failure must not be retried.
	f.resetLog()
	seedGatewayAPI(t, db, gatewayAPI{Name: "OtherAPI", Version: "v1", Context: "/other", Upstream: "https://backend.example.com", Ops: [][2]string{{"GET", "/x"}}})
	f.clearFailures()
	runSync(t, c, f)
	assert.Equal(t, 1, f.count("import"), "only the new API is imported")
	assert.Equal(t, models.CPSyncStatusFailed, readSyncRow(t, db, uuid).Status)

	// Fixing the API (an update sets it pending again) recovers it and clears the error.
	f.resetLog()
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	runSync(t, c, f)
	row = readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.False(t, row.Info.Permanent)
	assert.Empty(t, row.Info.Error)
}

func TestSync_ClassificationOfImportStatuses(t *testing.T) {
	tests := []struct {
		status    int
		permanent bool
	}{
		{400, true}, {409, true}, {422, true},
		{401, false}, {403, false}, {404, false}, {408, false}, {429, false}, {500, false}, {502, false}, {503, false},
	}
	for _, tc := range tests {
		t.Run(statusName(tc.status), func(t *testing.T) {
			c, db := newSyncTestClient(t)
			f := newFakeAPIM(t)
			uuid := seedGatewayAPI(t, db, shopV("v2"))
			f.failAlways("import", tc.status)

			runSync(t, c, f)

			row := readSyncRow(t, db, uuid)
			assert.Equal(t, models.CPSyncStatusFailed, row.Status)
			assert.Equal(t, tc.permanent, row.Info.Permanent)
			if tc.permanent {
				assert.Equal(t, 1, f.count("import"))
			} else {
				assert.Equal(t, maxBottomUpSyncAttempts, f.count("import"), "transient errors are retried with backoff")
			}
		})
	}
}

func TestSync_TransientErrorRecoversWithinTheRun(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	f.failNext("import", 503, 401)

	runSync(t, c, f)

	assert.Equal(t, 3, f.count("import"))
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

func TestSync_TransientFailureIsRetriedOnTheNextRunAndKeepsID(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	f.failAlways("import", 503)
	runSync(t, c, f)
	row := readSyncRow(t, db, uuid)
	require.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.Equal(t, "apim-1", row.ArtifactID)

	f.clearFailures()
	runSync(t, c, f)
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

func TestSync_LocalValidationFailsBeforeAnyAPIMCall(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	g := shopV("v2")
	g.Upstream = "" // no upstream URL: the export cannot be built
	uuid := seedGatewayAPI(t, db, g)

	runSync(t, c, f)

	assert.Empty(t, f.opLog(), "no APIM call, so no orphan API and no extra copy")
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.True(t, row.Info.Permanent, "the same manifest fails the same way every time")
	assert.Contains(t, row.Info.Error, "no upstream URL")

	runSync(t, c, f)
	assert.Empty(t, f.opLog(), "not retried until the API is updated")
}

func TestSync_LocalValidationFailureOnVersionChangeLeavesAPIMUntouched(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	g := shopV("v3")
	g.Upstream = ""
	editGatewayAPI(t, db, uuid, g, models.StateDeployed)
	runSync(t, c, f)

	assert.Empty(t, f.opLog())
	assert.Equal(t, 1, f.apiCount())
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, "apim-1", row.ArtifactID)
	assert.True(t, row.Info.Permanent)
}

// --- compatibility with state written by the previous version ---

func TestSync_OldFormatSuccessRowKeepsSyncing(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	// Row exactly as the previous controller wrote it.
	require.NoError(t, db.UpdateCPSyncStatus(uuid, "apim-1", models.CPSyncStatusSuccess, `{"id":"apim-1","revision":"rev-1"}`))

	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	runSync(t, c, f)

	assert.Equal(t, 1, f.apiCount(), "the same APIM API is updated, no duplicate")
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-1", row.ArtifactID)
}

func TestSync_OldFailedRowWithPlainTextAndNoIDIsRetried(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	require.NoError(t, db.UpdateCPSyncStatus(uuid, "", models.CPSyncStatusFailed, "API import failed with status 503: down"))

	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-1", row.ArtifactID)
	assert.Empty(t, row.Info.Error)
}

func TestSync_FallsBackToArtifactIDColumnWhenInfoHasNoID(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	// cp_sync_info lost its id (plain error text) but cp_artifact_id still has it.
	require.NoError(t, db.UpdateCPSyncStatus(uuid, "apim-1", models.CPSyncStatusFailed, "old error text"))

	runSync(t, c, f)

	assert.Equal(t, 1, f.apiCount())
	assert.Equal(t, 1, f.count("swagger"), "the stored id is used to merge the swagger")
	assert.Equal(t, "apim-1", readSyncRow(t, db, uuid).ArtifactID)
}

// --- undeploy flow ---

func TestSync_UndeployKeepsIDAndClearsRevision(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	rev := readSyncRow(t, db, uuid).Info.Revision

	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)
	runSync(t, c, f)

	assert.Equal(t, []string{"undeploy:apim-1"}, f.opLog(), "the stored id and revision are used")
	f.mu.Lock()
	sentRevision := f.undeployedRevision["apim-1"]
	f.mu.Unlock()
	assert.Equal(t, rev, sentRevision, "the stored revision is the one undeployed")
	assert.False(t, f.get("apim-1").Deployed)
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-1", row.ArtifactID, "the id survives the undeploy")
	assert.Equal(t, "apim-1", row.Info.ID)
	assert.Empty(t, row.Info.Revision)
	assert.NotEmpty(t, rev)
}

func TestSync_UndeployWithoutRevisionMakesNoCall(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	require.NoError(t, db.UpdateCPSyncStatus(uuid, "apim-1", models.CPSyncStatusPending, models.CPSyncInfoData{ID: "apim-1"}.Encode()))
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)

	runSync(t, c, f)

	assert.Empty(t, f.opLog(), "an empty revisionId must not be sent to APIM")
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Equal(t, "apim-1", row.ArtifactID)
}

func TestSync_UndeployAlsoUndeploysThePendingPreviousVersion(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	f.update("apim-1", func(a *fakeAPIMAPI) { a.Status = "PUBLISHED" })
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 503)
	runSync(t, c, f)
	require.Equal(t, "apim-1", readSyncRow(t, db, uuid).Info.PreviousID)
	f.clearFailures()

	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateUndeployed)
	runSync(t, c, f)

	got := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, got.Status)
	assert.Equal(t, "apim-2", got.Info.ID)
	assert.Empty(t, got.Info.Revision)
	assert.Empty(t, got.Info.PreviousID, "the previous version is cleaned up with the undeploy")
	assert.False(t, f.get("apim-2").Deployed)
	assert.False(t, f.get("apim-1").Deployed)
	assert.Equal(t, "PUBLISHED", f.get("apim-1").Status)
}

func TestSync_UndeployWithNothingDeployedStillUndeploysThePreviousVersion(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	f.failAlways("undeploy:apim-1", 503)
	runSync(t, c, f)

	// The undeploy removes the current revision, but the previous cleanup keeps failing.
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateUndeployed)
	runSync(t, c, f)
	row := readSyncRow(t, db, uuid)
	require.Equal(t, models.CPSyncStatusFailed, row.Status)
	require.Empty(t, row.Info.Revision, "nothing is deployed for the current version any more")
	require.Equal(t, "apim-1", row.Info.PreviousID)

	// The next run has an empty current revision, which must not count as done.
	f.clearFailures()
	runSync(t, c, f)

	row = readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Empty(t, row.Info.PreviousID)
	assert.False(t, f.get("apim-1").Deployed)
}

func TestSync_UndeployPreviousVersionFailureKeepsTheCheckpoint(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		wantState models.CPSyncStatus
	}{
		{"transient", 503, models.CPSyncStatusFailed},
		{"permanent", 400, models.CPSyncStatusSuccess},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, db := newSyncTestClient(t)
			f := newFakeAPIM(t)
			uuid := syncedShop(t, c, f)
			editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
			f.failAlways("undeploy:apim-1", 503)
			runSync(t, c, f)
			f.clearFailures()
			f.failAlways("undeploy:apim-1", tc.status)

			editGatewayAPI(t, db, uuid, shopV("v3"), models.StateUndeployed)
			runSync(t, c, f)

			got := readSyncRow(t, db, uuid)
			assert.Equal(t, tc.wantState, got.Status)
			assert.Equal(t, "apim-2", got.Info.ID)
			assert.Empty(t, got.Info.Revision, "the current version is undeployed either way")
			assert.Equal(t, "apim-1", got.Info.PreviousID, "the cleanup target is not lost")
			assert.False(t, f.get("apim-2").Deployed)
		})
	}
}

func TestSync_UndeployFailureKeepsIDAndClassifies(t *testing.T) {
	tests := []struct {
		status    int
		permanent bool
		attempts  int
	}{
		{400, true, 1},
		{503, false, 3},
	}
	for _, tc := range tests {
		t.Run(statusName(tc.status), func(t *testing.T) {
			c, db := newSyncTestClient(t)
			f := newFakeAPIM(t)
			uuid := syncedShop(t, c, f)
			f.failAlways("undeploy:apim-1", tc.status)
			editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)

			runSync(t, c, f)

			assert.Equal(t, tc.attempts, f.count("undeploy"))
			row := readSyncRow(t, db, uuid)
			assert.Equal(t, models.CPSyncStatusFailed, row.Status)
			assert.Equal(t, tc.permanent, row.Info.Permanent)
			assert.Equal(t, "apim-1", row.ArtifactID, "the id is never wiped, undeploy included")
			assert.NotEmpty(t, row.Info.Revision, "the revision is kept so the undeploy can be retried")
		})
	}
}

func TestSync_UndeployNotFoundIsDone(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	f.failAlways("undeploy:apim-1", 404)
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)

	runSync(t, c, f)

	assert.Equal(t, 1, f.count("undeploy"), "404 is final, not retried")
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

func TestSync_UndeployOfNeverSyncedAPIMakesNoCall(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)

	runSync(t, c, f)

	assert.Empty(t, f.opLog())
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Empty(t, row.ArtifactID)
}

func TestSync_RedeployAfterUndeployDetectsVersionChange(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)
	runSync(t, c, f)
	require.Equal(t, "apim-1", readSyncRow(t, db, uuid).ArtifactID)
	f.resetLog()

	// Redeployed with a new version: the kept id makes the change visible.
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	runSync(t, c, f)

	assert.Equal(t, 2, f.apiCount(), "a new APIM version is imported")
	assert.Equal(t, "apim-2", readSyncRow(t, db, uuid).ArtifactID)
	assert.Equal(t, 0, f.count("undeploy"), "nothing is deployed on the old version, so no undeploy call")
	assert.Equal(t, 0, f.count("swagger"), "a new version is generated, not merged")
}

func TestSync_RedeployAfterUndeployKeepsAPIMSwagger(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	f.update("apim-1", func(a *fakeAPIMAPI) {
		a.Swagger = strings.Replace(a.Swagger, "Successful response", "Edited in APIM", 1)
	})
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)
	runSync(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	runSync(t, c, f)

	assert.Contains(t, f.lastImport().Swagger, "Edited in APIM", "the id survived the undeploy, so the swagger is still merged")
}

// --- overlapping passes ---

func TestSync_OverlappingPassesNeverSyncTheSameAPIAtTheSameTime(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))

	var imports atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRun)
	f.onImport = func() {
		if imports.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	first := make(chan error, 1)
	go func() { first <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first pass never reached the import")
	}

	// A second pass sees the same pending API but waits for the first pass's lock on it,
	// then finds it already synced and skips it.
	second := make(chan error, 1)
	go func() { second <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	waitUntilBlockedOnAPILock(t) // the second pass is at the lock while the first import still holds it
	select {
	case <-second:
		t.Fatal("the second pass synced an API the first was still working on")
	default:
	}

	releaseRun()
	require.NoError(t, <-first)
	require.NoError(t, <-second)
	assert.Equal(t, int32(1), imports.Load(), "the API was imported once")
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

func TestSync_UndeployPassDoesNotWaitForARunStuckOnTheSameAPI(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRun)
	var blocked atomic.Bool
	f.onImport = func() {
		if blocked.CompareAndSwap(false, true) { // only the first pass's import blocks
			close(entered)
			<-release
		}
	}
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	first := make(chan error, 1)
	go func() { first <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first pass never reached the import")
	}

	// The API is now undeployed (or deleted). Its pass must not queue behind the stuck run.
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)
	second := make(chan error, 1)
	go func() { second <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	select {
	case err := <-second:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the undeploy pass waited for the run that is stuck on the same API")
	}
	assert.Contains(t, f.opLog(), "undeploy:apim-1", "the undeploy was sent while the other run was stuck")

	releaseRun()
	require.NoError(t, <-first)
}

func TestSync_PassThatListedAnUndeployTakesTheLockWhenTheAPIIsDeployedAgain(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRun)
	var imports atomic.Int32
	f.onImport = func() {
		if imports.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	first := make(chan error, 1)
	go func() { first <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first pass never reached the import")
	}

	// A pass that listed the API while it was undeployed, before the redeploy edit.
	stale := &models.StoredConfig{UUID: uuid, DesiredState: models.StateUndeployed}
	second := make(chan struct{})
	go func() { c.syncBottomUpAPI(f.config(), stale); close(second) }()
	waitUntilBlockedOnAPILock(t) // the stale pass is at the lock while the first import still holds it
	select {
	case <-second:
		t.Fatal("a deploy started without the lock while another import was running")
	default:
	}

	releaseRun()
	require.NoError(t, <-first)
	<-second
	assert.Equal(t, int32(1), imports.Load(), "the API was imported once")
}

// An undeploy does not wait for a run in progress. If that run's import lands afterwards, the run
// removes the revision it created, so nothing stays deployed in APIM.
func TestSync_ImportThatLandsAfterAnUndeployIsUndeployedByTheRun(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRun)
	var imports atomic.Int32
	f.onImport = func() {
		if imports.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	first := make(chan error, 1)
	go func() { first <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first pass never reached the import")
	}

	// The undeploy runs while the import is stuck, and does not wait for it.
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)
	runSync(t, c, f)
	assert.Contains(t, f.opLog(), "undeploy:apim-1")

	// The import now reaches APIM and deploys a new revision.
	releaseRun()
	require.NoError(t, <-first)

	f.mu.Lock()
	for _, a := range f.apis {
		assert.False(t, a.Deployed, "API %s is still deployed in APIM after the undeploy", a.ID)
	}
	f.mu.Unlock()
	assert.Equal(t, 2, f.count("undeploy:apim-1"), "the run undeployed the revision its own import created")
	row := readSyncRow(t, db, uuid)
	assert.Empty(t, row.Info.Revision, "no revision is recorded as deployed")
	assert.Equal(t, "apim-1", row.Info.ID, "the APIM id is kept")
}

func TestSync_ImportThatLandsAfterTheAPIWasDeletedIsUndeployed(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRun)
	var imports atomic.Int32
	f.onImport = func() {
		if imports.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	first := make(chan error, 1)
	go func() { first <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	<-entered

	require.NoError(t, db.DeleteConfig(uuid))
	releaseRun()
	require.NoError(t, <-first)

	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.apis {
		assert.False(t, a.Deployed, "API %s is still deployed in APIM after the delete", a.ID)
	}
}

// If the revision created during the import cannot be undeployed, it stays recorded on a pending
// row, so the next pass undeploys it.
func TestSync_ImportThatLandsAfterAnUndeployKeepsTheRevisionWhenCleanupFails(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRun)
	var imports atomic.Int32
	f.onImport = func() {
		if imports.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	first := make(chan error, 1)
	go func() { first <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	<-entered

	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateUndeployed)
	runSync(t, c, f)
	f.failAlways("undeploy:apim-1", http.StatusServiceUnavailable)
	releaseRun()
	require.NoError(t, <-first)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusPending, row.Status, "left pending so the next pass retries")
	assert.NotEmpty(t, row.Info.Revision, "the revision that could not be undeployed is still recorded")

	f.clearFailures()
	runSync(t, c, f)
	f.mu.Lock()
	for _, a := range f.apis {
		assert.False(t, a.Deployed, "API %s is still deployed in APIM", a.ID)
	}
	f.mu.Unlock()
	row = readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusSuccess, row.Status)
	assert.Empty(t, row.Info.Revision)
}

// An API that is still wanted after the import is left alone.
// The API is deleted while a version-change import is running: the new version's revision is not
// recorded anywhere, so the run removes it.
func TestSync_ImportOfANewVersionThatLandsAfterTheAPIWasDeletedIsUndeployed(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRun)
	var imports atomic.Int32
	f.onImport = func() {
		if imports.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed) // a version change
	first := make(chan error, 1)
	go func() { first <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	<-entered

	require.NoError(t, db.DeleteConfig(uuid))
	releaseRun()
	require.NoError(t, <-first)

	f.mu.Lock()
	defer f.mu.Unlock()
	var v3 *fakeAPIMAPI
	for _, a := range f.apis {
		if a.Version == "v3" {
			v3 = a
		}
	}
	require.NotNil(t, v3, "the import created the new version")
	assert.False(t, v3.Deployed, "the new version is not left deployed after the API was deleted")
}

// A version-change import lands after an undeploy, and retiring the previous version fails: the new
// revision is still removed, and the previous version is left to the next pass.
func TestSync_NewVersionImportedAfterAnUndeployIsRemovedEvenWhenRetiringThePreviousVersionFails(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRun)
	var imports atomic.Int32
	f.onImport = func() {
		if imports.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed) // a version change
	first := make(chan error, 1)
	go func() { first <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	<-entered

	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateUndeployed)
	runSync(t, c, f) // undeploys v2 (apim-1) and records success
	f.failAlways("undeploy:apim-1", http.StatusServiceUnavailable)
	releaseRun()
	require.NoError(t, <-first)

	f.mu.Lock()
	for _, a := range f.apis {
		if a.Version == "v3" {
			assert.False(t, a.Deployed, "the new version is not left deployed after the undeploy")
		}
	}
	f.mu.Unlock()
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusPending, row.Status, "left pending: the previous version is still to be cleaned up")
	assert.NotEmpty(t, row.Info.PreviousID, "the previous version is still recorded")

	f.clearFailures()
	runSync(t, c, f)
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

func TestSync_ImportOfAStillWantedAPIMakesNoExtraUndeploy(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed)
	runSync(t, c, f)
	assert.Zero(t, f.count("undeploy"), "no undeploy for an API that stays deployed")
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

func TestSync_OverlappingPassesSyncDifferentAPIsIndependently(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	seedGatewayAPI(t, db, shopV("v2"))

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRun)
	var first atomic.Bool
	f.onImport = func() {
		if first.CompareAndSwap(false, true) { // only the first pass's import blocks
			close(entered)
			<-release
		}
	}
	done := make(chan error, 1)
	go func() { done <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first pass never reached the import")
	}

	// A delete's pass while the first pass is stuck on another API must not wait for it.
	other := seedGatewayAPI(t, db, gatewayAPI{Name: "SecondAPI", Version: "v1", Context: "/second", Upstream: "https://backend.example.com", Ops: [][2]string{{"GET", "/y"}}})
	returned := make(chan error, 1)
	go func() { returned <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	select {
	case err := <-returned:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("a pass waited for an unrelated API's sync")
	}
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, other).Status)

	releaseRun()
	require.NoError(t, <-done)
}

func TestSync_PreconditionErrors(t *testing.T) {
	c, _ := newSyncTestClient(t)
	assert.Error(t, c.SyncArtifactsToOnPremAPIM(nil), "nil APIM config")

	c.gatewayPath = ""
	assert.Error(t, c.SyncArtifactsToOnPremAPIM(newFakeAPIM(t).config()), "not on-prem")
}

// --- an edit made while a sync is running ---

// The API is edited after the sync read it. The sync must not mark the edit as synced, or as
// permanently failed because the older content failed; the next pass syncs the edit.
func TestSync_EditDuringSyncIsNotMarkedSynced(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))

	edited := shopV("v2")
	edited.Context = "/shop-edited"
	var once sync.Once
	f.onImport = func() { once.Do(func() { editGatewayAPI(t, db, uuid, edited, models.StateDeployed) }) }

	runSync(t, c, f)
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusPending, row.Status, "the edit made during the sync is still waiting to be synced")
	assert.Equal(t, "apim-1", row.ArtifactID, "the id from the first import is kept")

	runSync(t, c, f)
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
	assert.Equal(t, "/shop-edited", f.lastImport().Context, "the edit reached APIM")
}

func TestSync_EditDuringFailingSyncIsNotMarkedPermanent(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))

	f.failAlways("import", 409) // the content the sync started with is rejected
	var once sync.Once
	f.onImport = func() { once.Do(func() { editGatewayAPI(t, db, uuid, shopV("v2"), models.StateDeployed) }) }

	runSync(t, c, f)
	assert.Equal(t, models.CPSyncStatusPending, readSyncRow(t, db, uuid).Status,
		"the permanent failure belongs to the old content, so the edit must not be hidden by it")

	f.clearFailures()
	runSync(t, c, f)
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status, "the edit is synced on the next pass")
}
