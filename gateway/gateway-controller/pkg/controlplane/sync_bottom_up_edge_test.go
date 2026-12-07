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
	"bytes"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

// defaultSyncBackoff is the production backoff, captured before any test replaces it.
var defaultSyncBackoff = syncRetryBackoff

func TestSyncRetryBackoff_GrowsWithTheAttempt(t *testing.T) {
	assert.Equal(t, 2*time.Second, defaultSyncBackoff(1))
	assert.Equal(t, 4*time.Second, defaultSyncBackoff(2))
}

// faultyDB makes the sync's database calls fail.
type faultyDB struct {
	storage.Storage
	pendingErr error
	writeErr   error
}

func (d *faultyDB) GetPendingBottomUpAPIs() ([]*models.StoredConfig, error) {
	if d.pendingErr != nil {
		return nil, d.pendingErr
	}
	return d.Storage.GetPendingBottomUpAPIs()
}

func (d *faultyDB) UpdateCPSyncStatus(uuid, cpArtifactID string, status models.CPSyncStatus, reason string) error {
	if d.writeErr != nil {
		return d.writeErr
	}
	return d.Storage.UpdateCPSyncStatus(uuid, cpArtifactID, status, reason)
}

func TestSync_NoDatabaseIsAnError(t *testing.T) {
	c, _ := newSyncTestClient(t)
	c.db = nil
	assert.Error(t, c.SyncArtifactsToOnPremAPIM(newFakeAPIM(t).config()))
}

func TestSync_PendingQueryFailureIsReturned(t *testing.T) {
	c, _ := newSyncTestClient(t)
	c.db = &faultyDB{Storage: c.db, pendingErr: errors.New("database unavailable")}
	assert.Error(t, c.SyncArtifactsToOnPremAPIM(newFakeAPIM(t).config()))
}

func TestSync_FailedStatusWriteIsLoggedAndDoesNotStopTheRun(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	var logs bytes.Buffer
	c.logger = slog.New(slog.NewTextHandler(&logs, nil))
	c.db = &faultyDB{Storage: c.db, writeErr: errors.New("database unavailable")}
	uuid := seedGatewayAPI(t, db, shopV("v2"))

	runSync(t, c, f)

	assert.Equal(t, 1, f.count("import"), "the import still ran")
	assert.Contains(t, logs.String(), "failed to record sync status")
	assert.Equal(t, models.CPSyncStatusPending, readSyncRow(t, db, uuid).Status, "the row stays pending and is picked up again")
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
