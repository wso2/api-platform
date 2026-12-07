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
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// maxBottomUpSyncAttempts is how many times one APIM call is tried in a sync run.
var maxBottomUpSyncAttempts = 3

// syncRetryBackoff is the wait before attempt+1 after attempt failed. A variable so
// tests can make it tiny.
var syncRetryBackoff = func(attempt int) time.Duration {
	return time.Duration(attempt) * 2 * time.Second
}

// SyncArtifactsToOnPremAPIM pushes all pending gateway-created APIs to the on-prem
// control plane (APIM). It is called on connect/reconnect (when IsOnPrem() is true) and
// right after a gateway-initiated create/update/undeploy when the gateway is connected.
//
// Passes may overlap (each trigger runs its own), but a per-API lock stops two of them
// working on the same API together: the second one re-reads the row and skips it if the
// first has already synced it.
//
// For each API with cp_sync_status IN ('pending', 'failed') (failed rows with a
// permanent error excluded, see GetPendingBottomUpAPIs):
//   - the export is validated locally before any APIM call;
//   - a changed version is imported as a new APIM version and the previous version is
//     undeployed from this gateway afterwards (its lifecycle state is not changed);
//   - the swagger APIM holds is sent back as it is (operations are not synced);
//   - transient errors are retried with backoff, permanent ones (400/409/422 and local
//     errors) are recorded and not retried until the API is updated;
//   - the APIM id is kept on every outcome.
func (c *Client) SyncArtifactsToOnPremAPIM(apimConfig *utils.APIMConfig) error {
	if !c.isOnPrem() {
		return fmt.Errorf("bottom-up API sync skipped: on-prem control plane mode is not enabled")
	}

	if c.db == nil {
		return fmt.Errorf("cannot run bottom-up sync: database is not available")
	}

	if apimConfig == nil {
		return fmt.Errorf("cannot run bottom-up sync: APIM configuration is nil")
	}

	return c.runBottomUpSync(apimConfig)
}

// runBottomUpSync does one pass over the pending APIs.
func (c *Client) runBottomUpSync(apimConfig *utils.APIMConfig) error {
	apis, err := c.db.GetPendingBottomUpAPIs()
	if err != nil {
		c.logger.Error("Bottom-up sync: failed to query pending APIs", slog.Any("error", err))
		return fmt.Errorf("failed to query pending bottom-up APIs: %w", err)
	}

	if len(apis) == 0 {
		c.logger.Info("Bottom-up sync: no pending APIs to process")
		return nil
	}

	c.logger.Info("Bottom-up sync: starting", slog.Int("pending", len(apis)))

	for _, pending := range apis {
		c.syncBottomUpAPI(apimConfig, pending)
	}

	c.logger.Info("Bottom-up API sync completed successfully", slog.Int("processed", len(apis)))
	return nil
}

// lockBottomUpAPI serialises work on one API, so two sync passes that overlap (event triggers,
// or a delete's own pass) never sync the same API at the same moment. It returns the unlock
// function.
func (c *Client) lockBottomUpAPI(uuid string) func() {
	m, _ := c.bottomUpAPILocks.LoadOrStore(uuid, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// readPendingAPI re-reads an API and returns it only if it still needs a sync: an API that another
// caller has just synced or deleted, or that failed permanently, returns nil.
func (c *Client) readPendingAPI(uuid string) *models.StoredConfig {
	api, err := c.db.GetConfig(uuid)
	if err != nil {
		if !storage.IsNotFoundError(err) {
			c.logger.Error("Bottom-up sync: failed to re-read the API, skipping it",
				slog.String("uuid", uuid), slog.Any("error", err))
		}
		return nil
	}
	if api.CPSyncStatus != models.CPSyncStatusPending &&
		!(api.CPSyncStatus == models.CPSyncStatusFailed && !models.ParseCPSyncInfo(api.CPSyncInfo).Permanent) {
		return nil // already synced by another caller, or failed permanently
	}
	return api
}

// syncBottomUpAPI syncs one API. A deploy or update holds the API's lock and works on a fresh copy of the row,
// so an API that another caller has just synced or deleted is skipped, never synced twice.
func (c *Client) syncBottomUpAPI(apimConfig *utils.APIMConfig, pending *models.StoredConfig) {
	// An undeploy (including the one a delete triggers) does not wait for the lock: as before,
	// it must not queue behind a run that is stuck on a slow APIM, or a delete would take the
	// time of both runs added together.
	locked := false
	if pending.DesiredState != models.StateUndeployed {
		unlock := c.lockBottomUpAPI(pending.UUID)
		defer unlock()
		locked = true
	}

	api := c.readPendingAPI(pending.UUID)
	if api == nil {
		return
	}
	// The API may have been set to deploy again after the pass listed it as undeployed. A deploy
	// always runs under the lock, so take it and read the row again.
	if !locked && api.DesiredState != models.StateUndeployed {
		unlock := c.lockBottomUpAPI(pending.UUID)
		defer unlock()
		if api = c.readPendingAPI(pending.UUID); api == nil {
			return
		}
	}

	info := models.ParseCPSyncInfo(api.CPSyncInfo)
	if info.ID == "" {
		// Rows written before cp_sync_info carried the id on failure still have it here.
		info.ID = api.CPArtifactID
	}

	// --- Undeploy flow ---
	// The APIM id stays stored (only the revision is cleared) so a later redeploy can
	// still detect a version change.
	if api.DesiredState == models.StateUndeployed {
		if info.ID == "" {
			// Never synced to APIM: nothing to undeploy.
			c.logger.Info("Bottom-up sync: API was never synced to APIM, skipping undeploy",
				slog.String("uuid", api.UUID),
				slog.String("display_name", api.DisplayName),
			)
			if dbErr := c.writeSyncStatus(api, "", models.CPSyncStatusSuccess, ""); dbErr != nil {
				c.logger.Error("Bottom-up sync: failed to record success status",
					slog.String("uuid", api.UUID),
					slog.Any("error", dbErr),
				)
			}
			return
		}

		// An empty revision means nothing is deployed (already undeployed); calling APIM with
		// an empty revisionId would only fail.
		if info.Revision != "" {
			err := c.callWithRetry(api, "undeploy", []int{http.StatusNotFound}, func() error {
				return utils.UndeployRevisionFromAPIM(*apimConfig, c.httpClient, info.ID, info.Revision, c.logger)
			})
			// 404: the revision is already gone, which is what was asked for.
			if err != nil && !utils.IsAPIMStatus(err, http.StatusNotFound) {
				c.recordSyncFailure(api, info, err)
				return
			}
		}

		info.Revision = ""

		// A version change whose previous version was not undeployed yet still has it deployed.
		// Clean it up too, and keep the checkpoint if that fails so the cleanup can be retried.
		if info.PreviousID != "" {
			if err := c.undeployPreviousVersion(api, apimConfig, &info); err != nil {
				c.recordSyncFailure(api, info, fmt.Errorf("failed to undeploy the previous version: %w", err))
				return
			}
		}

		c.recordSyncSuccess(api, info)
		c.logger.Info("Bottom-up sync: API undeployed successfully",
			slog.String("uuid", api.UUID),
			slog.String("display_name", api.DisplayName),
		)
		return
	}

	// --- Deploy / update flow ---
	// An undeploy of the previous version that was checkpointed by an earlier run is resumed
	// first, independently of the import below: it must not depend on the manifest being
	// exportable or on APIM accepting the next import. If it still fails the checkpoint stays
	// and is retried.
	if info.PreviousID != "" {
		if err := c.undeployPreviousVersion(api, apimConfig, &info); err != nil {
			c.recordSyncFailure(api, info, fmt.Errorf("failed to undeploy the previous version: %w", err))
			return
		}
	}

	// When the manifest version differs from the version of the stored APIM API, the
	// import creates the new version and the previous one is undeployed afterwards.
	// Local validation first: nothing may be sent to APIM for an API that cannot be exported.
	_, manifestVersion, err := utils.ExportedNameAndVersion(api)
	if err != nil {
		c.recordSyncFailure(api, info, &utils.LocalExportError{Err: fmt.Errorf("failed to extract API metadata: %w", err)})
		return
	}
	if err := utils.ValidateExportable(api); err != nil {
		c.recordSyncFailure(api, info, err)
		return
	}

	// Compare the manifest version with the version of the API we synced before.
	versionChanged := false
	storedKnown := false // the stored APIM API exists and can be read
	if info.ID != "" {
		var apimInfo *utils.APIMAPIInfo
		err := c.callWithRetry(api, "fetch API info", []int{http.StatusNotFound}, func() error {
			var e error
			apimInfo, e = utils.FetchAPIInfoFromAPIM(*apimConfig, c.httpClient, info.ID, c.logger)
			return e
		})
		switch {
		case err == nil:
			storedKnown = true
			versionChanged = apimInfo.Version != manifestVersion
		case utils.IsAPIMStatus(err, http.StatusNotFound):
			// The stored API no longer exists in APIM: there is nothing to compare or to
			// merge with. The import matches by name+version and stores the id it returns.
			c.logger.Warn("Bottom-up sync: stored APIM API not found, importing without it",
				slog.String("uuid", api.UUID),
				slog.String("apim_api_id", info.ID),
			)
		default:
			// Never skip the version check on a failed read: the import would create a duplicate API.
			c.recordSyncFailure(api, info, fmt.Errorf("failed to read the stored APIM API: %w", err))
			return
		}
	}

	if versionChanged && info.PreviousID != "" {
		// Only reached when the undeploy above failed permanently: a transient failure stops the run earlier.
		c.recordSyncFailure(api, info, &utils.PermanentSyncError{Err: fmt.Errorf(
			"the version changed to %q while the previous version could not be undeployed (previous APIM API %s: %s); "+
				"undeploy it in APIM, then update the API again", manifestVersion, info.PreviousID, info.PreviousError)})
		return
	}

	// Keep APIM's swagger exactly as it is: it may have been edited in the Publisher, and
	// operations added or removed on the gateway are not applied to it. A new version has no
	// APIM swagger yet, so it is generated locally. Only 404 falls back to local generation;
	// any other read error fails the run rather than silently replacing APIM's swagger.
	swaggerOverride := ""
	if storedKnown && !versionChanged {
		var swagger string
		err := c.callWithRetry(api, "fetch swagger", []int{http.StatusNotFound}, func() error {
			var e error
			swagger, e = utils.FetchSwaggerFromAPIM(*apimConfig, c.httpClient, info.ID, c.logger)
			return e
		})
		switch {
		case err == nil:
			swaggerOverride = swagger
		case utils.IsAPIMStatus(err, http.StatusNotFound):
			c.logger.Warn("Bottom-up sync: swagger not found in APIM, generating it locally",
				slog.String("uuid", api.UUID),
				slog.String("apim_api_id", info.ID),
			)
		default:
			c.recordSyncFailure(api, info, fmt.Errorf("failed to read the APIM swagger: %w", err))
			return
		}
	}

	zipBuffer, err := utils.ExportAPIAsZip(api, apimConfig.GatewayName, swaggerOverride)
	if err != nil {
		c.recordSyncFailure(api, info, err)
		return
	}
	zipBytes := zipBuffer.Bytes()

	var importResp *utils.OnPremAPIMImportResponse
	err = c.callWithRetry(api, "import", nil, func() error {
		var e error
		importResp, e = utils.ImportAPIToAPIMWithConfig(*apimConfig, c.httpClient, c.logger, api.UUID+".zip", bytes.NewBuffer(zipBytes))
		return e
	})
	if err == nil && (importResp == nil || importResp.ID == "") {
		err = fmt.Errorf("APIM import response did not contain an API id")
	}
	if err != nil {
		c.recordSyncFailure(api, info, err)
		return
	}

	oldID, oldRevision := info.ID, info.Revision
	info.ID = importResp.ID
	info.Revision = importResp.Revision
	undeployNow := false // only a version change made by this import is undeployed here
	if versionChanged && oldID != "" && oldID != importResp.ID {
		info.PreviousID = oldID
		info.PreviousRevision = oldRevision
		undeployNow = true
	}
	if info.PreviousID == info.ID {
		// The import landed on the API that was meant to be undeployed (a version set back).
		info.PreviousID, info.PreviousRevision, info.PreviousError = "", "", ""
		undeployNow = false
	}

	if undeployNow {
		// Store the new id and the previous id before retiring, so a crash or a failed
		// the undeploy resumes from here instead of repeating the version change.
		info.Error, info.Permanent = "", false
		if dbErr := c.writeSyncStatus(api, info.ID, models.CPSyncStatusPending, info.Encode()); dbErr != nil {
			if storage.IsNotFoundError(dbErr) {
				// The API was deleted while the import was running: the revision it created is
				// not recorded anywhere, so remove it now.
				c.logger.Info("Bottom-up sync: the API was deleted during the import, undeploying the new revision",
					slog.String("uuid", api.UUID))
				c.undeployOrphanedRevision(api, apimConfig, info.ID, info.Revision)
				return
			}
			c.logger.Error("Bottom-up sync: failed to store the new APIM id; the next run repeats the import",
				slog.String("uuid", api.UUID),
				slog.Any("error", dbErr),
			)
			return
		}

		if err := c.undeployPreviousVersion(api, apimConfig, &info); err != nil {
			// The import still landed: record it, and let the check below remove the new
			// revision if the API was undeployed or deleted in the meantime.
			c.recordSyncFailure(api, info, fmt.Errorf("failed to undeploy the previous version: %w", err))
			c.undeployIfNoLongerWanted(api, apimConfig, &info)
			return
		}
	}

	// Store the new id and revision first, then look at the row: an undeploy that starts after this
	// write sees the new revision and removes it itself, and one that ran before it is found by
	// the check below.
	c.recordSyncSuccess(api, info)

	// The API may have been undeployed or deleted while the import was running. That pass could not
	// see the revision this import created (it did not exist when the pass read the row), so the
	// run that created it removes it again.
	if c.undeployIfNoLongerWanted(api, apimConfig, &info) {
		return
	}

	c.logger.Info("Bottom-up sync: API synced successfully",
		slog.String("uuid", api.UUID),
		slog.String("display_name", api.DisplayName),
		slog.String("desired_state", string(api.DesiredState)),
		slog.String("api_id", info.ID),
		slog.String("revision", info.Revision),
		slog.Bool("version_changed", versionChanged),
	)
}

// undeployIfNoLongerWanted runs after an import has been recorded. It re-reads the row: if the API
// was undeployed or deleted since the run started, the revision the import just created is
// undeployed again and true is returned (the run is finished). If the API is still wanted it does
// nothing and returns false.
//
// An undeploy never waits for a run in progress, so this is what keeps a late import from leaving
// a revision deployed in APIM. If the row cannot be read, or the undeploy fails, the row is left
// pending with the revision stored, so the next pass settles it (a pass on an undeployed API
// undeploys the revision; on a deployed one it syncs again).
func (c *Client) undeployIfNoLongerWanted(api *models.StoredConfig, apimConfig *utils.APIMConfig, info *models.CPSyncInfoData) bool {
	current, err := c.db.GetConfig(api.UUID)
	gone := false
	switch {
	case err == nil:
		if current.DesiredState != models.StateUndeployed {
			return false
		}
	case storage.IsNotFoundError(err):
		gone = true
	default:
		// Not knowing is not the same as the API being wanted: keep the revision for the next pass.
		c.logger.Error("Bottom-up sync: failed to re-read the API after the import, leaving it pending",
			slog.String("uuid", api.UUID), slog.Any("error", err))
		c.keepPending(api, info)
		return true
	}

	c.logger.Info("Bottom-up sync: the API was undeployed or deleted during the import, undeploying the new revision",
		slog.String("uuid", api.UUID), slog.Bool("deleted", gone))
	if gone {
		c.undeployOrphanedRevision(api, apimConfig, info.ID, info.Revision)
		return true
	}
	if info.Revision != "" {
		if err := c.undeployRevision(api, apimConfig, info.ID, info.Revision); err != nil {
			c.logger.Error("Bottom-up sync: could not undeploy the revision created during the import",
				slog.String("uuid", api.UUID), slog.Any("error", err))
			c.keepPending(api, info)
			return true
		}
		info.Revision = ""
	}
	if info.PreviousID != "" {
		// The previous version still has to be cleaned up: keep the row pending so the next pass does it.
		c.keepPending(api, info)
		return true
	}
	c.recordSyncSuccess(api, *info)
	return true
}

// undeployRevision undeploys one revision with the usual retries; a 404 means it is already gone.
func (c *Client) undeployRevision(api *models.StoredConfig, apimConfig *utils.APIMConfig, apiID, revision string) error {
	err := c.callWithRetry(api, "undeploy after the API was removed", []int{http.StatusNotFound}, func() error {
		return utils.UndeployRevisionFromAPIM(*apimConfig, c.httpClient, apiID, revision, c.logger)
	})
	if err != nil && utils.IsAPIMStatus(err, http.StatusNotFound) {
		return nil
	}
	return err
}

// undeployOrphanedRevision removes a revision created for an API whose row no longer exists. There is
// no row left to keep a retry on, so a failure is logged with the ids an operator needs.
func (c *Client) undeployOrphanedRevision(api *models.StoredConfig, apimConfig *utils.APIMConfig, apiID, revision string) {
	if revision == "" {
		return
	}
	if err := c.undeployRevision(api, apimConfig, apiID, revision); err != nil {
		c.logger.Error("Bottom-up sync: a revision created for a deleted API could not be undeployed in APIM; undeploy it manually",
			slog.String("uuid", api.UUID),
			slog.String("apim_api_id", apiID),
			slog.String("revision", revision),
			slog.Any("error", err))
	}
}

// keepPending stores the sync state with the status pending, unconditionally, so the next pass picks
// the API up again with the revision still recorded.
func (c *Client) keepPending(api *models.StoredConfig, info *models.CPSyncInfoData) {
	info.Error, info.Permanent = "", false
	if dbErr := c.db.UpdateCPSyncStatus(api.UUID, info.ID, models.CPSyncStatusPending, info.Encode()); dbErr != nil && !storage.IsNotFoundError(dbErr) {
		c.logger.Error("Bottom-up sync: failed to keep the revision for the next pass",
			slog.String("uuid", api.UUID), slog.Any("error", dbErr))
	}
}

// callWithRetry runs fn up to maxBottomUpSyncAttempts times with backoff. Permanent
// errors, and APIM responses with one of finalStatuses (a status the caller handles
// itself), are returned without retrying.
func (c *Client) callWithRetry(api *models.StoredConfig, operation string, finalStatuses []int, fn func() error) error {
	var err error
	for attempt := 1; attempt <= maxBottomUpSyncAttempts; attempt++ {
		err = fn()
		if err == nil || utils.IsPermanentAPIMError(err) {
			return err
		}
		for _, status := range finalStatuses {
			if utils.IsAPIMStatus(err, status) {
				return err
			}
		}
		c.logger.Warn("Bottom-up sync: attempt failed",
			slog.String("uuid", api.UUID),
			slog.String("operation", operation),
			slog.Int("attempt", attempt),
			slog.Any("error", err),
		)
		if attempt < maxBottomUpSyncAttempts {
			time.Sleep(syncRetryBackoff(attempt))
		}
	}
	return err
}

// undeployPreviousVersion undeploys the APIM version recorded as previous in info from this
// gateway (its lifecycle state is not changed) and updates info:
//   - success: the previous id, revision and any earlier error are cleared. A 404 counts as
//     success, because the revision is already gone, and an empty revision means nothing is
//     deployed, so nothing is called;
//   - permanent failure: retrying cannot help, so it returns nil, but the previous id and
//     revision are kept and PreviousError records why. The target is not lost: a later update or a
//     delete of the API tries it again, and the operator can see what is left to clean up;
//   - transient failure: returned, with info unchanged, so the caller stores it as a retryable failure.
func (c *Client) undeployPreviousVersion(api *models.StoredConfig, apimConfig *utils.APIMConfig, info *models.CPSyncInfoData) error {
	err := c.callWithRetry(api, "undeploy previous version", []int{http.StatusNotFound}, func() error {
		if info.PreviousRevision == "" {
			return nil
		}
		return utils.UndeployRevisionFromAPIM(*apimConfig, c.httpClient, info.PreviousID, info.PreviousRevision, c.logger)
	})
	if err != nil && utils.IsAPIMStatus(err, http.StatusNotFound) {
		err = nil
	}
	switch {
	case err == nil:
		info.PreviousID, info.PreviousRevision, info.PreviousError = "", "", ""
		return nil
	case utils.IsPermanentAPIMError(err):
		c.logger.Error("Bottom-up sync: previous version could not be undeployed",
			slog.String("uuid", api.UUID),
			slog.String("previous_apim_api_id", info.PreviousID),
			slog.Any("error", err),
		)
		info.PreviousError = err.Error()
		return nil
	default:
		return err
	}
}

// writeSyncStatus records the outcome of a sync. The sync works on a snapshot of the API: if
// the API was edited after the snapshot was read, the edit has already marked it pending and
// the outcome must not overwrite that (the edit would be shown as synced, or as permanently
// failed because the older content failed). The id and info are always stored; the status is
// only changed when the API is unchanged since the snapshot. The edit triggered its own sync,
// so the pending row is picked up again by the run that is already queued.
func (c *Client) writeSyncStatus(api *models.StoredConfig, artifactID string, status models.CPSyncStatus, info string) error {
	return c.db.UpdateCPSyncStatusIfUnchanged(api.UUID, artifactID, status, info, api.UpdatedAt)
}

// recordSyncFailure stores the failure and keeps the APIM id, revision and any pending
// previous version. A permanent failure is not retried until the API is updated.
func (c *Client) recordSyncFailure(api *models.StoredConfig, info models.CPSyncInfoData, err error) {
	info.Error = err.Error()
	info.Permanent = utils.IsPermanentAPIMError(err)
	c.logger.Error("Bottom-up sync: API sync failed",
		slog.String("uuid", api.UUID),
		slog.String("display_name", api.DisplayName),
		slog.Bool("permanent", info.Permanent),
		slog.Any("error", err),
	)
	if dbErr := c.writeSyncStatus(api, info.ID, models.CPSyncStatusFailed, info.Encode()); dbErr != nil {
		c.logger.Error("Bottom-up sync: failed to record failed status",
			slog.String("uuid", api.UUID),
			slog.Any("error", dbErr),
		)
	}
}

func (c *Client) recordSyncSuccess(api *models.StoredConfig, info models.CPSyncInfoData) {
	info.Error = ""
	info.Permanent = false
	if dbErr := c.writeSyncStatus(api, info.ID, models.CPSyncStatusSuccess, info.Encode()); dbErr != nil {
		c.logger.Error("Bottom-up sync: failed to record success status",
			slog.String("uuid", api.UUID),
			slog.String("display_name", api.DisplayName),
			slog.Any("error", dbErr),
		)
	}
}
