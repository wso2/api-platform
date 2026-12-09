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
