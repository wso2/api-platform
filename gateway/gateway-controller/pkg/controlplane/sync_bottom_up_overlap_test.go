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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// A second run that starts while the first is importing must wait for it. Without that, both
// read the API as pending and import it twice, and APIM ends up with a duplicate or a broken API.
func TestSync_OverlappingRunsDoNotImportTheSameAPITwice(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	var imports atomic.Int32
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
		t.Fatal("the first run never reached the import")
	}

	second := make(chan error, 1)
	go func() { second <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	// Give the second run time to do its damage if nothing stops it.
	time.Sleep(300 * time.Millisecond)
	once.Do(func() { close(release) })
	require.NoError(t, <-first)
	require.NoError(t, <-second)

	assert.Equal(t, 1, f.count("import"), "the API is imported once")
	assert.Equal(t, 1, f.apiCount())
	f.mu.Lock()
	assert.Equal(t, 1, f.maxInImport, "never two imports at the same time")
	f.mu.Unlock()
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
}

// An API-specific sync (the undeploy before a delete) takes the same lock as a full run.
func TestSyncAPI_WaitsForARunInProgress(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := seedGatewayAPI(t, db, shopV("v2"))

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	var imports atomic.Int32
	f.onImport = func() {
		if imports.Add(1) == 1 {
			close(entered)
			<-release
		}
	}

	run := make(chan error, 1)
	go func() { run <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the run never reached the import")
	}

	single := make(chan error, 1)
	go func() { single <- c.SyncAPIToOnPremAPIM(f.config(), uuid) }()
	select {
	case <-single:
		t.Fatal("the single-API sync ran while a full run was in progress")
	case <-time.After(300 * time.Millisecond):
	}

	once.Do(func() { close(release) })
	require.NoError(t, <-run)
	require.NoError(t, <-single)
	// The single-API sync always syncs its API, so it imports again; it is an update of the same APIM API.
	assert.Equal(t, 1, f.apiCount(), "no second APIM API")
	f.mu.Lock()
	assert.Equal(t, 1, f.maxInImport, "never two imports at the same time")
	f.mu.Unlock()
}

// otherShop is a second gateway API, created after TestShop so a run handles it second.
func otherShop() gatewayAPI {
	return gatewayAPI{
		Name: "OtherShop", Version: "v1", Context: "/othershop", Upstream: "https://backend.example.com",
		Ops: [][2]string{{"GET", "/items"}},
	}
}

// startRunBlockedOnTheFirstImport starts a full run and returns once it is inside the import of
// the first API, so the test can change the rest of the pending set before the run reaches it.
func startRunBlockedOnTheFirstImport(t *testing.T, c *Client, f *fakeAPIM) (release func(), done <-chan error) {
	t.Helper()
	entered := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(gate) }) })
	var imports atomic.Int32
	f.onImport = func() {
		if imports.Add(1) == 1 {
			close(entered)
			<-gate
		}
	}
	res := make(chan error, 1)
	go func() { res <- c.SyncArtifactsToOnPremAPIM(f.config()) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the run never reached the first import")
	}
	return func() { once.Do(func() { close(gate) }) }, res
}

// The run takes the lock per API and reads the row again under it. An API that another run synced
// while this one was busy with a neighbour must not be imported a second time.
func TestSync_AnAPISyncedMeanwhileIsNotImportedAgain(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	seedGatewayAPI(t, db, shopV("v2"))
	second := seedGatewayAPI(t, db, otherShop())

	release, done := startRunBlockedOnTheFirstImport(t, c, f)
	require.NoError(t, db.UpdateCPSyncStatus(second, "apim-other", models.CPSyncStatusSuccess, ""))
	release()
	require.NoError(t, <-done)

	assert.Equal(t, 1, f.count("import"), "only the first API is imported")
}

// An edit that lands while the run is busy with a neighbour is synced with its new content.
func TestSync_AnEditMadeWhileWaitingIsSyncedWithTheNewContent(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	seedGatewayAPI(t, db, shopV("v2"))
	second := seedGatewayAPI(t, db, otherShop())

	release, done := startRunBlockedOnTheFirstImport(t, c, f)
	edited := otherShop()
	edited.Context = "/othershop-new"
	editGatewayAPI(t, db, second, edited, models.StateDeployed)
	release()
	require.NoError(t, <-done)

	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.imports, 2)
	assert.Equal(t, "/othershop-new", f.imports[1].Context, "the run imports the edited row, not the one it read first")
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, second).Status)
}

// An API deleted while the run waits is skipped, without an error and without touching APIM.
func TestSync_AnAPIDeletedWhileWaitingIsSkipped(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	seedGatewayAPI(t, db, shopV("v2"))
	second := seedGatewayAPI(t, db, otherShop())

	release, done := startRunBlockedOnTheFirstImport(t, c, f)
	require.NoError(t, db.DeleteConfig(second))
	release()
	require.NoError(t, <-done)

	assert.Equal(t, 1, f.count("import"))
}

// An API that fails permanently while the run waits stays out of the run.
func TestSync_AnAPIThatFailedPermanentlyWhileWaitingIsSkipped(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	seedGatewayAPI(t, db, shopV("v2"))
	second := seedGatewayAPI(t, db, otherShop())

	release, done := startRunBlockedOnTheFirstImport(t, c, f)
	require.NoError(t, db.UpdateCPSyncStatus(second, "", models.CPSyncStatusFailed,
		(&models.CPSyncInfoData{Error: "refused", Permanent: true}).Encode()))
	release()
	require.NoError(t, <-done)

	assert.Equal(t, 1, f.count("import"))
}

func TestBottomUpSyncDue(t *testing.T) {
	now := time.Now()
	row := func(origin models.Origin, status models.CPSyncStatus, info models.CPSyncInfoData) *models.StoredConfig {
		return &models.StoredConfig{Origin: origin, CPSyncStatus: status, CPSyncInfo: info.Encode()}
	}
	future := models.CPSyncInfoData{NextRetryAt: now.Add(time.Minute).Unix()}
	cases := []struct {
		name   string
		api    *models.StoredConfig
		ignore bool
		want   bool
	}{
		{"pending", row(models.OriginGatewayAPI, models.CPSyncStatusPending, models.CPSyncInfoData{}), false, true},
		{"success", row(models.OriginGatewayAPI, models.CPSyncStatusSuccess, models.CPSyncInfoData{}), false, false},
		{"not created on the gateway", row(models.OriginControlPlane, models.CPSyncStatusPending, models.CPSyncInfoData{}), false, false},
		{"failed, retry time not reached", row(models.OriginGatewayAPI, models.CPSyncStatusFailed, future), false, false},
		{"failed, retry time not reached but ignored", row(models.OriginGatewayAPI, models.CPSyncStatusFailed, future), true, true},
		{"failed, retry time passed", row(models.OriginGatewayAPI, models.CPSyncStatusFailed, models.CPSyncInfoData{NextRetryAt: now.Add(-time.Second).Unix()}), false, true},
		{"failed permanently, even when ignoring the delay", row(models.OriginGatewayAPI, models.CPSyncStatusFailed, models.CPSyncInfoData{Permanent: true}), true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, bottomUpSyncDue(tc.api, now, tc.ignore))
		})
	}
}
