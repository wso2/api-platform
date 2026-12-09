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
