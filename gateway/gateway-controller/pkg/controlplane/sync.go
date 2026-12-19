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
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/agent"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// syncDiffResult holds the categorised results of comparing remote deployments
// against the local database state.
type syncDiffResult struct {
	// toFetch contains deployments that are missing locally or have a newer
	// deployed_at on the remote side and need their full artifact fetched.
	toFetch []models.ControlPlaneDeployment

	// toUpdateStatus contains deployments whose state differs (e.g. remote
	// says "undeployed" but local still shows "deployed"). Only the status
	// needs updating — no artifact re-fetch required.
	toUpdateStatus []models.ControlPlaneDeployment

	// toDelete contains local artifact IDs that are not present in the remote
	// deployment list and should be deleted as orphans.
	toDelete []string
}

// syncDeployments performs a one-time bulk sync against the platform-API.
// It fetches the expected deployment list, computes a diff against local state,
// and processes fetches, status updates, and deletions with log-and-continue
// error handling so that a single failure does not block the rest of the sync.
func (c *Client) syncDeployments(gatewayID string) {
	c.logger.Info("Starting deployment sync",
		slog.String("gateway_id", gatewayID),
	)

	if c.apiUtilsService == nil {
		c.logger.Error("Cannot sync deployments: apiUtilsService is nil")
		return
	}

	// 1. Get local control-plane-originated configs from DB (gateway-API configs are excluded).
	//    Read before the remote list, so an artifact deployed in between is never seen as an orphan.
	localConfigs, err := c.db.GetAllConfigsByOrigin(models.OriginControlPlane)
	if err != nil {
		c.logger.Error("Failed to get local configs for sync diff",
			slog.Any("error", err),
		)
		return
	}

	// 2. Fetch expected deployments from the control plane (full sync — no since filter)
	remoteDeployments, err := c.apiUtilsService.FetchControlPlaneDeployments(nil)
	if err != nil {
		if errors.Is(err, utils.ErrDeploymentSyncNotSupported) {
			c.logger.Info("Control plane does not support startup deployment sync; skipping",
				slog.Bool("on_prem", c.isOnPrem()),
			)
			return
		}
		c.logger.Error("Failed to fetch control plane deployments for sync",
			slog.Any("error", err),
		)
		return
	}

	c.logger.Info("Fetched remote deployments for sync",
		slog.Int("count", len(remoteDeployments)),
	)

	// Match bottom-up synced artifacts by their local UUID, as resolveLocalArtifactID does for
	// live events; otherwise each is fetched as new and also treated as an orphan.
	remoteDeployments = c.resolveSyncArtifactIDs(remoteDeployments, localConfigs)

	// 3. Compute diff
	diff := computeSyncDiff(remoteDeployments, localConfigs)

	c.logger.Info("Computed sync diff",
		slog.Int("to_fetch", len(diff.toFetch)),
		slog.Int("to_update_status", len(diff.toUpdateStatus)),
		slog.Int("to_delete", len(diff.toDelete)),
	)

	// 4. Process deletions for orphaned artifacts first (reverse dependency order: REST APIs → proxies → providers)
	//    Deleting before fetching frees resources and avoids transient route conflicts.
	//    Before deleting, check with the platform which artifacts still exist — artifacts
	//    that exist but have no deployment (e.g., deployment was deleted) should be retained
	//    to preserve their API keys and subscriptions on the gateway.
	if len(diff.toDelete) > 0 && c.isOnPrem() {
		// On-prem APIM lists only deployed APIs and can't say whether an unlisted one still exists,
		// so undeploy it like the live api.undeployed handler. Deletes arrive as api.deleted events.
		c.processSyncOrphansAsUndeployed(diff.toDelete, localConfigs, gatewayID)
		diff.toDelete = nil
	}
	if len(diff.toDelete) > 0 {
		// Check artifact existence (platform-API control planes only; on-prem handled above).
		if c.apiUtilsService != nil && !c.isOnPrem() {
			existingIDs, err := c.apiUtilsService.CheckArtifactsExist(diff.toDelete)
			if err != nil {
				c.logger.Warn("Failed to check artifact existence, skipping deletions to avoid data loss",
					slog.Any("error", err),
					slog.Int("orphan_count", len(diff.toDelete)),
				)
				// Clear toDelete so no orphans are removed — a transient error
				// (network, CP restart) must not cause destructive deletion of
				// artifacts that may still exist on the platform.
				diff.toDelete = nil
			} else if len(existingIDs) > 0 {
				// Filter out artifacts that still exist on the platform
				existingSet := make(map[string]struct{}, len(existingIDs))
				for _, id := range existingIDs {
					existingSet[id] = struct{}{}
				}
				var actualOrphans []string
				for _, id := range diff.toDelete {
					if _, exists := existingSet[id]; !exists {
						actualOrphans = append(actualOrphans, id)
					} else {
						c.logger.Info("Retaining artifact (exists on platform but has no deployment)",
							slog.String("artifact_id", id),
						)
					}
				}
				diff.toDelete = actualOrphans
			}
		}

		if len(diff.toDelete) > 0 {
			c.processSyncDeletions(diff.toDelete, gatewayID)
		}
	}

	// 5. Process fetches in chunked batches (dependency order: providers → proxies → REST APIs)
	if len(diff.toFetch) > 0 {
		c.processSyncFetches(diff.toFetch, gatewayID)
	}

	// 6. Process status-only updates
	if len(diff.toUpdateStatus) > 0 {
		c.processSyncStatusUpdates(diff.toUpdateStatus, gatewayID)
	}

	c.logger.Info("Deployment sync completed",
		slog.String("gateway_id", gatewayID),
	)
}

// computeSyncDiff compares remote deployments from the platform-API against
// local configs from the database and categorises them into fetch, status-update,
// and delete buckets.
func computeSyncDiff(remote []models.ControlPlaneDeployment, local []*models.StoredConfig) syncDiffResult {
	// Build a map of local configs by artifact ID (UUID) for O(1) lookup.
	// Caller is expected to pass only control-plane-originated configs
	// (e.g. via GetAllConfigsByOrigin).
	localMap := make(map[string]*models.StoredConfig, len(local))
	for _, cfg := range local {
		localMap[cfg.UUID] = cfg
	}

	var result syncDiffResult

	// Track which remote artifact IDs we've seen (for orphan detection)
	remoteIDs := make(map[string]struct{}, len(remote))

	for _, dep := range remote {
		remoteIDs[dep.ArtifactID] = struct{}{}

		localCfg, exists := localMap[dep.ArtifactID]
		if !exists {
			// Not in local DB — only fetch if the remote state is deployed.
			// There is no point creating an artifact locally when the control
			// plane already considers it undeployed (e.g. fresh gateway DB).
			if remoteState, valid := models.ParseDesiredState(dep.State); valid && remoteState == models.StateDeployed {
				result.toFetch = append(result.toFetch, dep)
			}
			continue
		}

		// 1. Deployment ID mismatch — entirely different deployment version,
		//    need to fetch new content regardless of state.
		if localCfg.DeploymentID != dep.DeploymentID {
			result.toFetch = append(result.toFetch, dep)
			continue
		}

		// 2. Same deployment ID but state differs (either direction):
		//    remote undeployed / local deployed, or remote deployed / local undeployed.
		remoteState, valid := models.ParseDesiredState(dep.State)
		if !valid {
			// Unrecognised state — skip rather than persisting an invalid value.
			continue
		}
		if remoteState != localCfg.DesiredState {
			result.toUpdateStatus = append(result.toUpdateStatus, dep)
			continue
		}

		// 3. Same deployment ID and state, but remote deployed_at is newer (or null locally).
		//    An older one is skipped: the guarded upsert would discard it on every start.
		if localCfg.DeployedAt == nil || dep.DeployedAt.After(*localCfg.DeployedAt) {
			result.toFetch = append(result.toFetch, dep)
			continue
		}
	}

	// Find orphans: local control-plane configs not in remote list
	for id := range localMap {
		if _, exists := remoteIDs[id]; !exists {
			result.toDelete = append(result.toDelete, id)
		}
	}

	return result
}

// remoteDesiredState is the state the control plane holds for a deployment being
// fetched. A new deployment ID is fetched whatever its state, so one the control plane
// marked undeployed must be stored undeployed rather than have its routes published.
// An unrecognised state falls back to deployed, as before.
func remoteDesiredState(dep models.ControlPlaneDeployment) models.DesiredState {
	if state, valid := models.ParseDesiredState(dep.State); valid {
		return state
	}
	return models.StateDeployed
}

// processSyncFetches fetches deployment artifacts in chunked batches, ordered by
// dependency: LLM Providers first, then LLM Proxies, then REST APIs.
func (c *Client) processSyncFetches(deployments []models.ControlPlaneDeployment, gatewayID string) {
	// Sort by dependency order: providers → model endpoints → Models → proxies →
	// REST APIs/MCP proxies/agents/GraphQL APIs/SOAP APIs. A Model names endpoints and
	// providers that must already be on the gateway.
	var providers, modelEndpoints, modelDeps, proxies, restAPIs, mcpProxies, agents, graphqlAPIs, soapAPIs []models.ControlPlaneDeployment
	for _, dep := range deployments {
		switch dep.Kind {
		case models.KindLlmProvider:
			providers = append(providers, dep)
		case models.KindModelEndpoint:
			modelEndpoints = append(modelEndpoints, dep)
		case models.KindModel:
			modelDeps = append(modelDeps, dep)
		case models.KindLlmProxy:
			proxies = append(proxies, dep)
		case models.KindRestApi:
			restAPIs = append(restAPIs, dep)
		case models.KindMcp:
			mcpProxies = append(mcpProxies, dep)
		case models.KindAgent:
			agents = append(agents, dep)
		case models.KindGraphQLApi:
			graphqlAPIs = append(graphqlAPIs, dep)
		case models.KindSoapApi:
			soapAPIs = append(soapAPIs, dep)
		default:
			c.logger.Warn("Skipping deployment of an unsupported kind during sync",
				slog.String("artifact_id", dep.ArtifactID),
				slog.String("kind", dep.Kind),
			)
		}
	}

	// Process in dependency order
	ordered := make([]models.ControlPlaneDeployment, 0, len(deployments))
	ordered = append(ordered, providers...)
	ordered = append(ordered, modelEndpoints...)
	ordered = append(ordered, modelDeps...)
	ordered = append(ordered, proxies...)
	ordered = append(ordered, restAPIs...)
	ordered = append(ordered, mcpProxies...)
	ordered = append(ordered, agents...)
	ordered = append(ordered, graphqlAPIs...)
	ordered = append(ordered, soapAPIs...)

	batchSize := c.config.SyncBatchSize
	if batchSize <= 0 {
		batchSize = 50
	}

	for i := 0; i < len(ordered); i += batchSize {
		end := i + batchSize
		if end > len(ordered) {
			end = len(ordered)
		}
		batch := ordered[i:end]
		c.processSyncFetchBatch(batch, gatewayID)
	}
}

// processSyncFetchBatch fetches and processes a single batch of deployment artifacts.
func (c *Client) processSyncFetchBatch(batch []models.ControlPlaneDeployment, gatewayID string) {
	// Collect deployment IDs for batch fetch
	deploymentIDs := make([]string, len(batch))
	depMap := make(map[string]models.ControlPlaneDeployment, len(batch))
	for i, dep := range batch {
		deploymentIDs[i] = dep.DeploymentID
		depMap[dep.DeploymentID] = dep
	}

	c.logger.Info("Fetching sync batch",
		slog.Int("batch_size", len(batch)),
	)

	// Batch fetch zip from platform-API
	zipData, err := c.apiUtilsService.BatchFetchDeployments(deploymentIDs)
	if err != nil {
		c.logger.Error("Failed to batch fetch deployments during sync",
			slog.Any("error", err),
			slog.Int("batch_size", len(batch)),
		)
		return
	}

	// Extract YAML content from zip
	yamlMap, err := c.apiUtilsService.ExtractDeploymentsFromBatchZip(zipData)
	if err != nil {
		c.logger.Error("Failed to extract deployments from batch zip during sync",
			slog.Any("error", err),
		)
		return
	}

	// Templates refreshed in this batch, so a template shared by several
	// providers is fetched once.
	refreshedTemplates := map[string]struct{}{}

	// Process each deployment in the batch
	for _, dep := range batch {
		yamlData, ok := yamlMap[dep.DeploymentID]
		if !ok {
			c.logger.Warn("Deployment not found in batch zip response",
				slog.String("deployment_id", dep.DeploymentID),
				slog.String("artifact_id", dep.ArtifactID),
			)
			continue
		}

		correlationID := syncCorrelationID(dep)
		deployedAt := dep.DeployedAt
		// A Model or model endpoint is saved in the state the control plane holds, so one fetched while undeployed
		// is never served first and undeployed afterwards. An unknown state is saved as deployed, as before.
		remoteState, _ := models.ParseDesiredState(dep.State)

		switch dep.Kind {
		case models.KindLlmProvider:
			if c.llmDeploymentService == nil {
				c.logger.Warn("Skipping LLM provider sync: llmDeploymentService is nil",
					slog.String("artifact_id", dep.ArtifactID),
				)
				continue
			}
			c.ensureLLMProviderTemplateFromYAML(yamlData, correlationID, refreshedTemplates)
			_, err = c.apiUtilsService.CreateLLMProviderFromYAML(yamlData, dep.ArtifactID,
				dep.DeploymentID, &deployedAt, correlationID, c.llmDeploymentService)

		case models.KindLlmProxy:
			if c.llmDeploymentService == nil {
				c.logger.Warn("Skipping LLM proxy sync: llmDeploymentService is nil",
					slog.String("artifact_id", dep.ArtifactID),
				)
				continue
			}
			_, err = c.apiUtilsService.CreateLLMProxyFromYAML(yamlData, dep.ArtifactID,
				dep.DeploymentID, &deployedAt, correlationID, c.llmDeploymentService)

		case models.KindModelEndpoint:
			if c.llmDeploymentService == nil {
				c.logger.Warn("Skipping model endpoint sync: llmDeploymentService is nil",
					slog.String("artifact_id", dep.ArtifactID),
				)
				continue
			}
			_, err = c.apiUtilsService.CreateModelEndpointFromYAML(yamlData, dep.ArtifactID,
				dep.DeploymentID, &deployedAt, remoteState, correlationID, c.llmDeploymentService)

		case models.KindModel:
			if c.llmDeploymentService == nil {
				c.logger.Warn("Skipping Model sync: llmDeploymentService is nil",
					slog.String("artifact_id", dep.ArtifactID),
				)
				continue
			}
			_, err = c.apiUtilsService.CreateModelFromYAML(yamlData, dep.ArtifactID,
				dep.DeploymentID, &deployedAt, remoteState, correlationID, c.llmDeploymentService)

		case models.KindRestApi:
			_, err = c.apiUtilsService.CreateAPIFromYAMLWithState(yamlData, dep.ArtifactID,
				dep.DeploymentID, &deployedAt, correlationID, remoteDesiredState(dep), c.deploymentService)

		case models.KindMcp:
			if c.mcpDeploymentService == nil {
				c.logger.Warn("Skipping MCP proxy sync: mcpDeploymentService is nil",
					slog.String("artifact_id", dep.ArtifactID),
				)
				continue
			}
			_, err = c.apiUtilsService.CreateMCPProxyFromYAML(yamlData, dep.ArtifactID,
				dep.DeploymentID, &deployedAt, correlationID, c.mcpDeploymentService)

		case models.KindAgent:
			if c.agentService == nil {
				c.logger.Warn("Skipping agent sync: agentService is nil",
					slog.String("artifact_id", dep.ArtifactID),
				)
				continue
			}
			// CreateFromYAML lives on the Agent service rather than on
			// apiUtilsService like its counterparts, because that package imports
			// pkg/utils. Same call shape either way.
			_, err = c.agentService.CreateFromYAML(yamlData, dep.ArtifactID,
				dep.DeploymentID, &deployedAt, correlationID, c.logger)
		case models.KindGraphQLApi, models.KindSoapApi:
			// GraphQLApi and SoapApi have no dedicated deployment service — each
			// self-registers into APIDeploymentService's generic kindDeployParsers
			// extension point (see the init() of pkg/utils/graphql_deployment.go and
			// soap_deployment.go), so they are deployed through the same generic
			// deploymentService RestApi uses, keyed off the YAML's own "kind" field
			// rather than a per-kind service reference.
			_, err = c.apiUtilsService.CreateAPIFromYAMLWithState(yamlData, dep.ArtifactID,
				dep.DeploymentID, &deployedAt, correlationID, remoteDesiredState(dep), c.deploymentService)
		}

		if err != nil {
			c.logger.Error("Failed to process deployment during sync",
				slog.String("artifact_id", dep.ArtifactID),
				slog.String("deployment_id", dep.DeploymentID),
				slog.String("kind", dep.Kind),
				slog.Any("error", err),
			)
			continue
		}

		c.logger.Info("Successfully synced deployment",
			slog.String("artifact_id", dep.ArtifactID),
			slog.String("kind", dep.Kind),
			slog.String("correlation_id", correlationID),
		)
	}
}

// processSyncStatusUpdates handles deployments where only the desired state has
// changed (e.g. undeploy or redeploy) while the deployment ID remains the same.
// Releases are applied before activations: an activation is refused while another
// deployed artifact holds its routes, and a release in the same sync can free them.
func (c *Client) processSyncStatusUpdates(deployments []models.ControlPlaneDeployment, gatewayID string) {
	for _, dep := range releasesFirst(deployments) {
		correlationID := syncCorrelationID(dep)

		cfg, err := c.db.GetConfig(dep.ArtifactID)
		if err != nil {
			c.logger.Error("Failed to get config for sync status update",
				slog.String("artifact_id", dep.ArtifactID),
				slog.Any("error", err),
			)
			continue
		}

		// Map remote state to local desired state
		desiredState, ok := models.ParseDesiredState(dep.State)
		if !ok {
			c.logger.Error("Skipping sync status update: unrecognised remote state",
				slog.String("artifact_id", dep.ArtifactID),
				slog.String("remote_state", dep.State),
			)
			continue
		}
		deployedAt := dep.DeployedAt
		cfg.DesiredState = desiredState
		cfg.DeploymentID = dep.DeploymentID
		cfg.DeployedAt = &deployedAt
		cfg.UpdatedAt = time.Now()

		// Activating an artifact claims its routes, so it passes the same route check as a
		// deployment, under the route lock, before the write.
		releaseRoutes, err := utils.GuardRoutesForUpsert(c.db, nil, nil, cfg, c.logger)
		if errors.Is(err, utils.ErrStaleRouteClaim) {
			c.logger.Debug("Skipped stale sync status update (newer version in DB)",
				slog.String("artifact_id", dep.ArtifactID),
			)
			continue
		}
		if err != nil {
			c.logger.Error("Refusing sync status update: route check failed",
				slog.String("artifact_id", dep.ArtifactID),
				slog.Any("error", err),
			)
			continue
		}
		affected, err := c.db.UpsertConfig(cfg)
		releaseRoutes()
		if err != nil {
			c.logger.Error("Failed to upsert config for sync status update",
				slog.String("artifact_id", dep.ArtifactID),
				slog.Any("error", err),
			)
			continue
		}

		if !affected {
			c.logger.Debug("Skipped stale sync status update (newer version in DB)",
				slog.String("artifact_id", dep.ArtifactID),
			)
			continue
		}

		// Publish event or update in-memory store
		if c.eventHub != nil {
			evtType := syncEventType(cfg.Kind)
			evt := eventhub.Event{
				EventType: evtType,
				Action:    "UPDATE",
				EntityID:  dep.ArtifactID,
				EventID:   correlationID,
			}
			if err := c.eventHub.PublishEvent(c.gatewayID, evt); err != nil {
				c.logger.Error("Failed to publish sync status update event",
					slog.String("artifact_id", dep.ArtifactID),
					slog.Any("error", err),
				)
			}
		} else {
			if err := c.store.Update(cfg); err != nil {
				c.logger.Error("Failed to update config in memory store during sync",
					slog.String("artifact_id", dep.ArtifactID),
					slog.Any("error", err),
				)
				continue
			}
			c.updateXDSSnapshotAsync(dep.ArtifactID, correlationID, false, true)
		}

		c.logger.Info("Synced status update",
			slog.String("artifact_id", dep.ArtifactID),
			slog.String("new_state", dep.State),
			slog.String("correlation_id", correlationID),
		)
	}
}

// processSyncOrphansAsUndeployed marks artifacts that an on-prem control plane no longer lists
// as undeployed, keeping the row and API keys. local is the snapshot the diff was computed from.
func (c *Client) processSyncOrphansAsUndeployed(artifactIDs []string, local []*models.StoredConfig, gatewayID string) {
	snapshot := make(map[string]*models.StoredConfig, len(local))
	for _, cfg := range local {
		snapshot[cfg.UUID] = cfg
	}
	var updates []models.ControlPlaneDeployment
	for _, id := range artifactIDs {
		cfg, ok := snapshot[id]
		if !ok || cfg.DesiredState == models.StateUndeployed {
			continue
		}
		// 1 ms after the diffed deploy time rather than the gateway clock, so any later
		// control-plane event (e.g. a redeploy) still wins the guarded upsert.
		undeployedAt := time.Now().Truncate(time.Millisecond)
		if cfg.DeployedAt != nil {
			undeployedAt = cfg.DeployedAt.Add(time.Millisecond)
		}
		c.logger.Info("Marking artifact undeployed during sync (not deployed on on-prem control plane)",
			slog.String("artifact_id", id),
			slog.String("kind", cfg.Kind),
		)
		updates = append(updates, models.ControlPlaneDeployment{
			ArtifactID:   id,
			DeploymentID: cfg.DeploymentID,
			Kind:         cfg.Kind,
			State:        string(models.StateUndeployed),
			DeployedAt:   undeployedAt,
		})
	}
	if len(updates) > 0 {
		c.processSyncStatusUpdates(updates, gatewayID)
	}
}

// resolveSyncArtifactIDs rewrites remote artifact IDs that match a local artifact's
// cp_artifact_id (a bottom-up synced artifact, of either origin) to its local UUID.
func (c *Client) resolveSyncArtifactIDs(remote []models.ControlPlaneDeployment, controlPlaneLocal []*models.StoredConfig) []models.ControlPlaneDeployment {
	localByCPID := make(map[string]string)
	index := func(cfgs []*models.StoredConfig) {
		for _, cfg := range cfgs {
			if cfg != nil && cfg.CPArtifactID != "" && cfg.CPArtifactID != cfg.UUID {
				localByCPID[cfg.CPArtifactID] = cfg.UUID
			}
		}
	}
	index(controlPlaneLocal)
	gatewayLocal, err := c.db.GetAllConfigsByOrigin(models.OriginGatewayAPI)
	if err != nil {
		c.logger.Warn("Failed to load gateway-origin configs for sync ID mapping", slog.Any("error", err))
	}
	index(gatewayLocal)

	for i := range remote {
		if localID, ok := localByCPID[remote[i].ArtifactID]; ok {
			remote[i].ArtifactID = localID
		}
	}
	return remote
}

// processSyncDeletions removes orphaned artifacts that exist locally but are
// no longer present in the remote deployment list. Processes in reverse
// dependency order: REST APIs first, then LLM Proxies, then LLM Providers.
func (c *Client) processSyncDeletions(artifactIDs []string, gatewayID string) {
	// Look up configs to determine kind for ordering
	type deletionEntry struct {
		id   string
		kind string
	}

	var restAPIs, proxies, providers, modelEntries, modelEndpoints, mcpProxies, agents, graphqlAPIs, soapAPIs, unknown []deletionEntry

	for _, id := range artifactIDs {
		cfg, err := c.db.GetConfig(id)
		if err != nil {
			if storage.IsNotFoundError(err) {
				continue // Already deleted
			}
			c.logger.Error("Failed to get config for sync deletion",
				slog.String("artifact_id", id),
				slog.Any("error", err),
			)
			continue
		}

		entry := deletionEntry{id: id, kind: cfg.Kind}
		switch cfg.Kind {
		case models.KindLlmProvider:
			providers = append(providers, entry)
		case models.KindLlmProxy:
			proxies = append(proxies, entry)
		case models.KindModel:
			modelEntries = append(modelEntries, entry)
		case models.KindModelEndpoint:
			modelEndpoints = append(modelEndpoints, entry)
		case models.KindRestApi:
			restAPIs = append(restAPIs, entry)
		case models.KindMcp:
			mcpProxies = append(mcpProxies, entry)
		case models.KindAgent:
			agents = append(agents, entry)
		case models.KindGraphQLApi:
			graphqlAPIs = append(graphqlAPIs, entry)
		case models.KindSoapApi:
			soapAPIs = append(soapAPIs, entry)
		default:
			unknown = append(unknown, entry)
		}
	}

	// Reverse dependency order: agents/MCP proxies/REST APIs/GraphQL APIs/SOAP APIs → proxies →
	// Models → model endpoints → providers. A model endpoint or a provider cannot be
	// deleted while a Model still names it.
	ordered := make([]deletionEntry, 0, len(artifactIDs))
	ordered = append(ordered, agents...)
	ordered = append(ordered, mcpProxies...)
	ordered = append(ordered, restAPIs...)
	ordered = append(ordered, graphqlAPIs...)
	ordered = append(ordered, soapAPIs...)
	ordered = append(ordered, unknown...)
	ordered = append(ordered, proxies...)
	ordered = append(ordered, modelEntries...)
	ordered = append(ordered, modelEndpoints...)
	ordered = append(ordered, providers...)

	for _, entry := range ordered {
		c.processSyncDeletion(entry.id, entry.kind, gatewayID)
	}
}

// processSyncDeletion deletes a single orphaned artifact during sync.
func (c *Client) processSyncDeletion(artifactID, kind, gatewayID string) {
	correlationID := utils.GenerateDeterministicUUIDv7(artifactID, time.Now())

	c.logger.Info("Deleting orphaned artifact during sync",
		slog.String("artifact_id", artifactID),
		slog.String("kind", kind),
	)

	switch kind {
	case models.KindLlmProvider:
		if c.llmDeploymentService != nil {
			cfg, err := c.findAPIConfig(artifactID)
			if err != nil {
				c.logger.Error("Failed to find LLM provider config for sync deletion",
					slog.String("artifact_id", artifactID),
					slog.Any("error", err),
				)
				return
			}
			_, err = c.llmDeploymentService.DeleteLLMProvider(cfg.Handle, correlationID, "", c.logger)
			if err != nil {
				c.logger.Error("Failed to delete LLM provider during sync",
					slog.String("artifact_id", artifactID),
					slog.Any("error", err),
				)
				return
			}
		}

	case models.KindLlmProxy:
		if c.llmDeploymentService != nil {
			cfg, err := c.findAPIConfig(artifactID)
			if err != nil {
				c.logger.Error("Failed to find LLM proxy config for sync deletion",
					slog.String("artifact_id", artifactID),
					slog.Any("error", err),
				)
				return
			}
			_, err = c.llmDeploymentService.DeleteLLMProxy(cfg.Handle, correlationID, "", c.logger)
			if err != nil {
				c.logger.Error("Failed to delete LLM proxy during sync",
					slog.String("artifact_id", artifactID),
					slog.Any("error", err),
				)
				return
			}
		}

	case models.KindRestApi, models.KindGraphQLApi, models.KindSoapApi:
		// REST API / WebSub / GraphQL API / SOAP API — follow the performFullAPIDeletion
		// pattern. GraphQLApi and SoapApi are stored as generic StoredConfig artifacts
		// (no dedicated deployment/deletion service — see their case in
		// processSyncFetchBatch), so the same generic deletion path REST/WebSub use
		// applies unmodified.
		apiConfig, err := c.findAPIConfig(artifactID)
		if err != nil {
			if storage.IsNotFoundError(err) {
				c.cleanupOrphanedResources(artifactID, correlationID)
				return
			}
			c.logger.Error("Failed to find API config for sync deletion",
				slog.String("artifact_id", artifactID),
				slog.Any("error", err),
			)
			return
		}
		c.performFullAPIDeletion(artifactID, apiConfig, correlationID)

	case models.KindModel, models.KindModelEndpoint:
		if c.llmDeploymentService != nil {
			cfg, err := c.findAPIConfig(artifactID)
			if err != nil {
				c.logger.Error("Failed to find config for sync deletion",
					slog.String("artifact_id", artifactID),
					slog.String("kind", kind),
					slog.Any("error", err),
				)
				return
			}
			if kind == models.KindModel {
				_, err = c.llmDeploymentService.DeleteModel(cfg.Handle, correlationID, "", c.logger)
			} else {
				_, err = c.llmDeploymentService.DeleteModelEndpoint(cfg.Handle, correlationID, "", c.logger)
			}
			if err != nil {
				c.logger.Error("Failed to delete artifact during sync",
					slog.String("artifact_id", artifactID),
					slog.String("kind", kind),
					slog.Any("error", err),
				)
				return
			}
		}

	case models.KindMcp:
		if c.mcpDeploymentService != nil {
			cfg, err := c.findAPIConfig(artifactID)
			if err != nil {
				c.logger.Error("Failed to find MCP proxy config for sync deletion",
					slog.String("artifact_id", artifactID),
					slog.Any("error", err),
				)
				return
			}
			_, err = c.mcpDeploymentService.DeleteMCPProxy(cfg.Handle, correlationID, "", c.logger)
			if err != nil {
				c.logger.Error("Failed to delete MCP proxy during sync",
					slog.String("artifact_id", artifactID),
					slog.Any("error", err),
				)
				return
			}
		}

	case models.KindAgent:
		if c.agentService != nil {
			cfg, err := c.findAPIConfig(artifactID)
			if err != nil {
				c.logger.Error("Failed to find agent config for sync deletion",
					slog.String("artifact_id", artifactID),
					slog.Any("error", err),
				)
				return
			}
			_, err = c.agentService.Delete(agent.DeleteParams{
				Handle:        cfg.Handle,
				CorrelationID: correlationID,
				Logger:        c.logger,
			})
			if err != nil {
				c.logger.Error("Failed to delete agent during sync",
					slog.String("artifact_id", artifactID),
					slog.Any("error", err),
				)
				return
			}
		}

	default:
		// Reported rather than passed over: an orphan of a kind with no case here
		// stays deployed, and the log below would otherwise claim it was removed.
		c.logger.Warn("Cannot delete orphaned artifact of an unsupported kind during sync",
			slog.String("artifact_id", artifactID),
			slog.String("kind", kind),
		)
		return
	}

	c.logger.Info("Successfully deleted orphaned artifact during sync",
		slog.String("artifact_id", artifactID),
		slog.String("kind", kind),
	)
}

// syncCorrelationID returns the correlation ID for a sync deployment.
// Uses the Etag if provided, otherwise generates a deterministic UUID
// from the artifact ID and deployed-at timestamp.
func syncCorrelationID(dep models.ControlPlaneDeployment) string {
	if dep.Etag != "" {
		return dep.Etag
	}
	return utils.GenerateDeterministicUUIDv7(dep.ArtifactID, dep.DeployedAt)
}

// PushGatewayArtifactsToControlPlane pushes every gateway-originated artifact to the
// platform-API control plane via the generic import endpoint. It runs on first connect
// and on every reconnect so artifacts created while disconnected (or before the CP was
// reachable) become visible in the control plane. It is best-effort: a failure to push
// one artifact is logged and does not stop the others.
//
// This is distinct from SyncArtifactsToOnPremAPIM, which targets the legacy on-prem APIM
// product. Both may run; this one is gated only on deployment_sync_enabled.
func (c *Client) PushGatewayArtifactsToControlPlane() {
	if c.IsConnected() && c.config.DeploymentSyncEnabled && !c.IsOnPrem() {
		c.pushGatewayArtifacts()
	}
}

// pushGatewayArtifacts performs the actual listing and pushing of gateway-origin
// artifacts. It is separated from the connection/flag gating so it can be tested in
// isolation.
func (c *Client) pushGatewayArtifacts() {
	if c.db == nil {
		c.logger.Warn("Cannot push gateway artifacts to control plane: database is not available")
		return
	}

	// Push ALL gateway-origin artifacts.
	configs, err := c.db.GetGatewayOriginArtifactsForSync()
	if err != nil {
		c.logger.Error("Failed to list gateway-originated artifacts for control plane push", slog.Any("error", err))
		return
	}
	if len(configs) == 0 {
		return
	}

	// The query returns metadata only; load each full config to push. A control plane
	// that cannot import a kind fails that item alone, so every kind is pushed.
	full := make([]*models.StoredConfig, 0, len(configs))
	for _, meta := range configs {
		cfg, err := c.db.GetConfig(meta.UUID)
		if err != nil || cfg == nil {
			c.logger.Warn("Failed to load full config for control plane push",
				slog.String("artifact_id", meta.UUID), slog.Any("error", err))
			continue
		}
		if isTemplateFromControlPlane(cfg) {
			continue
		}
		full = append(full, cfg)
	}
	if len(full) == 0 {
		return
	}

	c.logger.Info("Pushing gateway-originated artifacts to control plane", slog.Int("count", len(full)))

	// Push the whole set as a single ordered, zipped batch.
	resp, err := c.pushArtifactsWithRetry(full)
	if err != nil {
		// Transport-level failure: the artifacts keep their pending/failed cp_sync_status and
		// are retried on the next (re)connect.
		c.logger.Error("Failed to push gateway artifacts to control plane", slog.Any("error", err))
		return
	}

	// Reconcile each artifact's cp_sync_status from its per-dpid result in the response.
	for _, cfg := range full {
		item, ok := resp.Artifacts[cfg.UUID]
		if !ok {
			c.logger.Warn("Control plane returned no result for pushed artifact; leaving it pending",
				slog.String("artifact_id", cfg.UUID))
			continue
		}
		if item.Error != "" {
			if dbErr := c.db.UpdateCPSyncStatus(cfg.UUID, cfg.CPArtifactID, models.CPSyncStatusFailed, item.Error); dbErr != nil {
				c.logger.Warn("Failed to record artifact CP sync failure",
					slog.String("artifact_id", cfg.UUID), slog.Any("error", dbErr))
			}
			continue
		}
		if dbErr := c.db.UpdateCPSyncStatus(cfg.UUID, item.ID, models.CPSyncStatusSuccess, ""); dbErr != nil {
			c.logger.Warn("Failed to record artifact CP sync success",
				slog.String("artifact_id", cfg.UUID), slog.Any("error", dbErr))
		}
	}
	c.logger.Info("Completed pushing gateway-originated artifacts to control plane",
		slog.Int("total", resp.Total), slog.Int("success", resp.Success), slog.Int("failed", resp.Failed))
}

// SyncArtifactsToOnPremAPIM SyncBottomUpAPIs pushes all pending gateway-created APIs to the on-prem control plane.
// It is called on connect/reconnect (when IsOnPrem() is true) and immediately after a
// gateway-initiated create/update/undeploy when the gateway is already connected.
//
// For each API with cp_sync_status IN ('pending', 'failed'):
//   - Calls PushAPIDeployment (with initiatedFromGateway=true) up to maxRetries times.
//   - On success: records cp_sync_status=success and stores any returned deploymentId.
//   - On all retries exhausted: records cp_sync_status=failed with the error reason.
func (c *Client) SyncArtifactsToOnPremAPIM(apimConfig *utils.APIMConfig) error {
	return c.syncArtifactsToOnPremAPIM(apimConfig, false)
}

// ResyncArtifactsToOnPremAPIM is SyncArtifactsToOnPremAPIM for a (re)connect to the control
// plane: an API that failed transiently is tried again now instead of waiting for its stored
// next-retry time, because the connection coming back is the likeliest sign that APIM is healthy
// again and no other run would be triggered when that time passes. Permanent failures are still
// left alone until the API is updated.
func (c *Client) ResyncArtifactsToOnPremAPIM(apimConfig *utils.APIMConfig) error {
	return c.syncArtifactsToOnPremAPIM(apimConfig, true)
}

func (c *Client) syncArtifactsToOnPremAPIM(apimConfig *utils.APIMConfig, ignoreRetryDelay bool) error {
	if !c.isOnPrem() {
		return fmt.Errorf("bottom-up API sync skipped: on-prem control plane mode is not enabled")
	}

	if c.db == nil {
		return fmt.Errorf("cannot run bottom-up sync: database is not available")
	}

	if apimConfig == nil {
		return fmt.Errorf("cannot run bottom-up sync: APIM configuration is nil")
	}

	// The pending set is read without the lock: it only picks the candidates. Each API is then
	// synced under the lock after its row is read again, so a run never holds the lock for the
	// whole set (a delete waits for one API, not for the run) and never acts on a stale row.
	apis, err := c.db.GetPendingBottomUpAPIs()
	if err != nil {
		c.logger.Error("Bottom-up sync: failed to query pending APIs", slog.Any("error", err))
		return fmt.Errorf("failed to query pending bottom-up APIs: %w", err)
	}

	now := time.Now()
	due := apis[:0]
	for _, api := range apis {
		if !ignoreRetryDelay && retryNotDue(api, now) {
			c.logger.Debug("Bottom-up sync: API is waiting for its next retry",
				slog.String("uuid", api.UUID), slog.String("display_name", api.DisplayName))
			continue
		}
		due = append(due, api)
	}
	apis = due

	if len(apis) == 0 {
		c.logger.Info("Bottom-up sync: no pending APIs to process")
		return nil
	}

	c.logger.Info("Bottom-up sync: starting", slog.Int("pending", len(apis)))

	var synced, failed, skipped int
	for _, api := range apis {
		switch c.syncPendingAPI(apimConfig, api.UUID, ignoreRetryDelay) {
		case syncAttemptSynced:
			synced++
		case syncAttemptFailed:
			failed++
		default:
			skipped++
		}
	}

	// A run that failed some or all of its APIs is not a successful run: say so, with the counts.
	summary := []any{
		slog.Int("candidates", len(apis)), slog.Int("synced", synced),
		slog.Int("failed", failed), slog.Int("skipped", skipped),
	}
	if failed > 0 {
		c.logger.Warn("Bottom-up API sync finished with failures", summary...)
	} else {
		c.logger.Info("Bottom-up API sync completed", summary...)
	}
	return nil
}

// syncAttempt is what one candidate of a run came to.
type syncAttempt int

const (
	// syncAttemptSkipped: the API was gone, no longer due, or edited so the sync was left pending.
	syncAttemptSkipped syncAttempt = iota
	// syncAttemptSynced: the API was synced to APIM and its success recorded.
	syncAttemptSynced
	// syncAttemptFailed: the sync was attempted and the API is recorded as failed.
	syncAttemptFailed
)

// syncPendingAPI syncs one candidate of a run. It takes the sync lock, then reads the API again:
// while it waited, another run may have synced it, the API may have been deleted, edited (the
// edit is then synced, not the old content) or failed permanently. It reports what came of it.
func (c *Client) syncPendingAPI(apimConfig *utils.APIMConfig, uuid string, ignoreRetryDelay bool) syncAttempt {
	c.bottomUpSyncMu.Lock()
	defer c.bottomUpSyncMu.Unlock()

	api, err := c.db.GetConfig(uuid)
	if err != nil {
		c.logger.Debug("Bottom-up sync: API is gone, skipping",
			slog.String("uuid", uuid), slog.Any("error", err))
		return syncAttemptSkipped
	}
	if !bottomUpSyncDue(api, time.Now(), ignoreRetryDelay) {
		c.logger.Debug("Bottom-up sync: API no longer needs a sync, skipping",
			slog.String("uuid", uuid), slog.String("display_name", api.DisplayName))
		return syncAttemptSkipped
	}
	c.syncBottomUpAPI(apimConfig, api)

	// The outcome is what the sync stored: failed, success, or still pending (edited meanwhile).
	after, err := c.db.GetConfig(uuid)
	if err != nil {
		return syncAttemptSkipped
	}
	switch after.CPSyncStatus {
	case models.CPSyncStatusFailed:
		return syncAttemptFailed
	case models.CPSyncStatusSuccess:
		return syncAttemptSynced
	default:
		return syncAttemptSkipped
	}
}

// bottomUpSyncDue reports whether a run should sync the API now: it was created on the gateway
// and is pending, or failed with a transient error whose retry time has come (or is ignored).
func bottomUpSyncDue(api *models.StoredConfig, now time.Time, ignoreRetryDelay bool) bool {
	if api.Origin != models.OriginGatewayAPI {
		return false
	}
	switch api.CPSyncStatus {
	case models.CPSyncStatusPending:
		return true
	case models.CPSyncStatusFailed:
		if models.ParseCPSyncInfo(api.CPSyncInfo).Permanent {
			return false
		}
		return ignoreRetryDelay || !retryNotDue(api, now)
	default:
		return false
	}
}

// SyncAPIToOnPremAPIM syncs only the API with the given UUID, whatever its retry state. It is
// used where one API must be brought up to date without waiting for a failing neighbour, such
// as the undeploy before a delete.
func (c *Client) SyncAPIToOnPremAPIM(apimConfig *utils.APIMConfig, uuid string) error {
	if !c.isOnPrem() {
		return fmt.Errorf("bottom-up API sync skipped: on-prem control plane mode is not enabled")
	}
	if c.db == nil {
		return fmt.Errorf("cannot run bottom-up sync: database is not available")
	}
	if apimConfig == nil {
		return fmt.Errorf("cannot run bottom-up sync: APIM configuration is nil")
	}

	// Same lock as a full run: the two must not import the same API at once.
	c.bottomUpSyncMu.Lock()
	defer c.bottomUpSyncMu.Unlock()

	api, err := c.db.GetConfig(uuid)
	if err != nil {
		return fmt.Errorf("failed to load API %s for the bottom-up sync: %w", uuid, err)
	}
	if api.Origin != models.OriginGatewayAPI {
		return fmt.Errorf("API %s was not created on the gateway", uuid)
	}
	c.syncBottomUpAPI(apimConfig, api)
	return nil
}

// UndeployFromOnPremAPIM undeploys a gateway-created API from APIM. The caller passes a copy of
// the API's row because it deletes the row without waiting for the undeploy to end; the copy is
// only used when the row is already gone, since a sync that held the lock meanwhile (a version
// change, say) may have moved the API to another APIM id and revision, and those are what must
// be undeployed. It runs on the same queue and under the same lock as every other sync. It waits
// up to maxWait and reports whether the undeploy finished; an unfinished one keeps running in
// the background, so a slow APIM cannot hold the delete past the server's write timeout.
func (c *Client) UndeployFromOnPremAPIM(apimConfig *utils.APIMConfig, api *models.StoredConfig, maxWait time.Duration) bool {
	if !c.isOnPrem() || c.db == nil || apimConfig == nil || api == nil || api.Origin != models.OriginGatewayAPI {
		return true
	}

	done := make(chan struct{})
	task := func() {
		defer close(done)
		c.bottomUpSyncMu.Lock()
		defer c.bottomUpSyncMu.Unlock()
		c.syncBottomUpAPI(apimConfig, c.undeployTarget(api))
	}
	if c.apimSyncPool == nil {
		go task()
	} else if !c.apimSyncPool.Submit(task) {
		c.logger.Warn("APIM undeploy before delete not scheduled: worker pool queue full",
			slog.String("uuid", api.UUID))
		return true
	}

	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// undeployTarget returns what to undeploy for an API whose delete is under way, read under the
// sync lock: the stored row, which holds the APIM id and revision of any sync that finished
// while the undeploy waited for the lock. When the row is gone (the delete went ahead after its
// wait ended) the copy taken by the delete is used instead.
func (c *Client) undeployTarget(copied *models.StoredConfig) *models.StoredConfig {
	var err error
	for attempt := 1; attempt <= maxBottomUpSyncAttempts; attempt++ {
		var current *models.StoredConfig
		current, err = c.db.GetConfig(copied.UUID)
		if err == nil {
			current.DesiredState = models.StateUndeployed
			return current
		}
		if storage.IsNotFoundError(err) {
			return copied
		}
		// A failed read says nothing about the row. It may have moved to another APIM id and
		// revision, which the copy does not know, so the read is tried again before the copy is used.
		if attempt < maxBottomUpSyncAttempts {
			time.Sleep(syncRetryBackoff(attempt))
		}
	}
	c.logger.Warn("Bottom-up sync: could not reload the API before its undeploy, using the copy taken by the delete",
		slog.String("uuid", copied.UUID), slog.Any("error", err))
	return copied
}

// retryNotDue reports whether the API failed transiently and its next retry time has not come.
// Only a failed API waits: a pending one (a new create or edit) is always tried.
func retryNotDue(api *models.StoredConfig, now time.Time) bool {
	if api.CPSyncStatus != models.CPSyncStatusFailed {
		return false
	}
	info := models.ParseCPSyncInfo(api.CPSyncInfo)
	if info.Permanent {
		return false
	}
	// A retry time further away than the longest backoff can only come from a clock that was
	// stepped forward and back; treat it as due instead of leaving the API waiting for it.
	return info.NextRetryAt > now.Unix() && info.NextRetryAt <= now.Add(maxCrossRunBackoff).Unix()
}

// maxBottomUpSyncAttempts is how many times one APIM call is tried before the sync of an API fails.
var maxBottomUpSyncAttempts = 3

// crossRunBackoff is how long an API that failed transiently waits before a later run tries it
// again: 30s after the first failed run, doubling up to 10 minutes.
var crossRunBackoff = func(failedRuns int) time.Duration {
	d := 30 * time.Second
	for i := 1; i < failedRuns && d < maxCrossRunBackoff; i++ {
		d *= 2
	}
	if d > maxCrossRunBackoff {
		d = maxCrossRunBackoff
	}
	return d
}

// maxCrossRunBackoff is the longest wait between two runs that try the same failed API.
const maxCrossRunBackoff = 10 * time.Minute

// syncRetryBackoff is the wait before attempt+1 after a failed attempt.
var syncRetryBackoff = func(attempt int) time.Duration {
	return time.Duration(attempt) * 2 * time.Second
}

// syncBottomUpAPI syncs one pending API to APIM. The APIM id is kept on every outcome, so a
// failed sync never loses track of the APIM API.
func (c *Client) syncBottomUpAPI(apimConfig *utils.APIMConfig, api *models.StoredConfig) {
	info := models.ParseCPSyncInfo(api.CPSyncInfo)
	if info.ID == "" {
		// Rows written before cp_sync_info kept the id on failure still have it here.
		info.ID = api.CPArtifactID
	}

	if api.DesiredState == models.StateUndeployed {
		c.undeployBottomUpAPI(apimConfig, api, info)
		return
	}
	c.deployBottomUpAPI(apimConfig, api, info)
}

func (c *Client) undeployBottomUpAPI(apimConfig *utils.APIMConfig, api *models.StoredConfig, info models.CPSyncInfoData) {
	if info.ID == "" {
		// Never synced to APIM: nothing to undeploy.
		c.logger.Info("Bottom-up sync: API was never synced to APIM, skipping undeploy",
			slog.String("uuid", api.UUID),
			slog.String("display_name", api.DisplayName),
		)
		c.recordSyncSuccess(api, info)
		return
	}

	// An empty revision means nothing is deployed; calling APIM without a revisionId would only fail.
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

	// A version change whose old version could not be undeployed yet still has it deployed.
	// Try it again here, and do not report the undeploy as done while it is still deployed.
	if info.PreviousID != "" {
		if err := c.undeployPreviousVersion(api, apimConfig, &info); err != nil {
			info.Revision = ""
			c.recordSyncFailure(api, info, fmt.Errorf("failed to undeploy the previous version: %w", err))
			return
		}
		if info.PreviousID != "" {
			info.Revision = ""
			c.recordSyncFailure(api, info, &utils.PermanentSyncError{Err: fmt.Errorf(
				"the API was undeployed, but the previous version (APIM API %s) could not be undeployed; undeploy it in APIM",
				info.PreviousID)})
			return
		}
	}

	// The APIM id stays stored (only the revision is cleared) so a later redeploy can still
	// detect a version change.
	info.Revision = ""
	if c.recordSyncSuccess(api, info) {
		c.logger.Info("Bottom-up sync: API undeployed successfully",
			slog.String("uuid", api.UUID),
			slog.String("display_name", api.DisplayName),
		)
	}
}

func (c *Client) deployBottomUpAPI(apimConfig *utils.APIMConfig, api *models.StoredConfig, info models.CPSyncInfoData) {
	// Local validation first: nothing is sent to APIM for an API that cannot be exported,
	// including the undeploy of a previous version left by an earlier run.
	if err := utils.ValidateExportable(api); err != nil {
		c.recordSyncFailure(api, info, err)
		return
	}
	_, manifestVersion, _ := utils.ExportedNameAndVersion(api) // cannot fail after ValidateExportable

	// An undeploy of the previous version left by an earlier run is finished first.
	if info.PreviousID != "" {
		if err := c.undeployPreviousVersion(api, apimConfig, &info); err != nil {
			c.recordSyncFailure(api, info, fmt.Errorf("failed to undeploy the previous version: %w", err))
			return
		}
	}

	// Compare the manifest version with the version of the APIM API synced before.
	versionChanged := false
	storedKnown := false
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
			if info.PreviousID != "" {
				// A version change is refused while the previous version is still deployed, and the
				// version of a missing API cannot be compared.
				c.recordSyncFailure(api, info, &utils.PermanentSyncError{Err: fmt.Errorf(
					"the stored APIM API %s was not found while the previous version (APIM API %s) is still deployed; "+
						"undeploy it in APIM, then update the API again", info.ID, info.PreviousID)})
				return
			}
			// The stored API no longer exists in APIM: the import matches by name and version.
			c.logger.Warn("Bottom-up sync: stored APIM API not found, importing without it",
				slog.String("uuid", api.UUID), slog.String("apim_api_id", info.ID))
		default:
			// Never skip the version check on a failed read: the import would create a duplicate API.
			c.recordSyncFailure(api, info, fmt.Errorf("failed to read the stored APIM API: %w", err))
			return
		}
	}

	if versionChanged && info.PreviousID != "" {
		// Only reached when the undeploy above failed permanently.
		c.recordSyncFailure(api, info, &utils.PermanentSyncError{Err: fmt.Errorf(
			"the version changed to %q while the previous version (APIM API %s) could not be undeployed; "+
				"undeploy it in APIM, then update the API again", manifestVersion, info.PreviousID)})
		return
	}

	// For an update, APIM's swagger is sent back as it is. A version change is built from the
	// gateway definition: the swagger is generated locally, and it replaces the swagger of the
	// target version if APIM already holds it (APIM matches the target by name and version only,
	// and the previous version's swagger must not be reused).
	swaggerOverride := ""
	if storedKnown && !versionChanged {
		swagger, err := utils.FetchSwaggerFromAPIM(*apimConfig, c.httpClient, info.ID, c.logger)
		if err != nil {
			c.logger.Warn("Bottom-up sync: failed to fetch swagger from APIM, falling back to local generation",
				slog.String("uuid", api.UUID),
				slog.String("apim_api_id", info.ID),
				slog.Any("error", err),
			)
		} else {
			swaggerOverride = swagger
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
	// The API may be deleted while the import runs. A delete of an API with no APIM id yet (its
	// first import) had nothing to undeploy, so whatever this import deployed is undone here.
	defer c.undeployImportedIfDeleted(apimConfig, api, importResp.ID, importResp.Revision)
	if versionChanged && oldID != "" && oldID != importResp.ID {
		// Store the new id together with the previous one before undeploying it, so a failed
		// undeploy is resumed by the next sync instead of being forgotten.
		info.PreviousID, info.PreviousRevision = oldID, oldRevision
		if err := c.recordSyncPending(api, info); err != nil {
			// Without the stored previous id a failed undeploy could not be resumed, so the old
			// version is left alone until the checkpoint can be written.
			c.recordSyncFailure(api, info, fmt.Errorf("failed to record the previous version before undeploying it: %w", err))
			return
		}
		if err := c.undeployPreviousVersion(api, apimConfig, &info); err != nil {
			c.recordSyncFailure(api, info, fmt.Errorf("failed to undeploy the previous version: %w", err))
			return
		}
	}
	if info.PreviousID != "" {
		// The new version is deployed, but APIM refused to undeploy the previous one. Success
		// would drop the API from the next runs while the old version is still deployed here.
		c.recordSyncFailure(api, info, &utils.PermanentSyncError{Err: fmt.Errorf(
			"the API was synced, but the previous version (APIM API %s) could not be undeployed; undeploy it in APIM, then update the API again",
			info.PreviousID)})
		return
	}
	if c.recordSyncSuccess(api, info) {
		c.logger.Info("Bottom-up sync: API synced successfully",
			slog.String("uuid", api.UUID),
			slog.String("display_name", api.DisplayName),
			slog.String("desired_state", string(api.DesiredState)),
			slog.String("api_id", info.ID),
			slog.String("revision", info.Revision),
			slog.Bool("version_changed", versionChanged),
		)
	}
}

// undeployImportedIfDeleted undeploys the revision an import just deployed when the API was
// deleted while that import ran. The delete could not undeploy it: for a first import the API had
// no APIM id yet, and for a later one the delete's undeploy ran before the import deployed the
// new revision. Nothing is done while the API still exists. A failure is only logged, as the
// API no longer has a row to hold a retry state.
func (c *Client) undeployImportedIfDeleted(apimConfig *utils.APIMConfig, api *models.StoredConfig, apimID, revision string) {
	if _, err := c.db.GetConfig(api.UUID); !storage.IsNotFoundError(err) {
		return
	}
	if apimID == "" || revision == "" {
		return
	}
	err := c.callWithRetry(api, "undeploy after delete", []int{http.StatusNotFound}, func() error {
		return utils.UndeployRevisionFromAPIM(*apimConfig, c.httpClient, apimID, revision, c.logger)
	})
	// 404: the revision is already gone, which is what was asked for.
	if err != nil && !utils.IsAPIMStatus(err, http.StatusNotFound) {
		c.logger.Warn("Bottom-up sync: API was deleted during its import, but the imported revision could not be undeployed from APIM",
			slog.String("uuid", api.UUID),
			slog.String("display_name", api.DisplayName),
			slog.String("api_id", apimID),
			slog.String("revision", revision),
			slog.Any("error", err),
		)
		return
	}
	c.logger.Info("Bottom-up sync: API was deleted during its import, undeployed the imported revision from APIM",
		slog.String("uuid", api.UUID),
		slog.String("display_name", api.DisplayName),
		slog.String("api_id", apimID),
		slog.String("revision", revision),
	)
}

// undeployPreviousVersion undeploys the APIM version recorded as previous in info from this
// gateway (its lifecycle state is not changed) and clears it from info on success. A 404 counts
// as success. A permanent APIM failure keeps the previous id so it is not lost, and is returned
// as nil: retrying cannot help, and it must not block the current version. A transient failure
// is returned so the sync is retried.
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
		info.PreviousID, info.PreviousRevision = "", ""
		return nil
	case utils.IsPermanentAPIMError(err):
		c.logger.Error("Bottom-up sync: previous version could not be undeployed, undeploy it in APIM",
			slog.String("uuid", api.UUID),
			slog.String("previous_apim_api_id", info.PreviousID),
			slog.Any("error", err),
		)
		return nil
	default:
		return err
	}
}

// callWithRetry runs fn up to maxBottomUpSyncAttempts times with backoff. Permanent errors, and
// APIM responses with one of finalStatuses (a status the caller handles itself), are returned
// without retrying.
func (c *Client) callWithRetry(api *models.StoredConfig, operation string, finalStatuses []int, fn func() error) error {
	// An API that already failed in an earlier run is tried once per run: it is waiting on its
	// stored next-retry time, and sleeping here would delay every run (and a delete) behind it.
	maxAttempts := maxBottomUpSyncAttempts
	if api.CPSyncStatus == models.CPSyncStatusFailed && models.ParseCPSyncInfo(api.CPSyncInfo).Attempts > 0 {
		maxAttempts = 1
	}
	var err error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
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
		if attempt < maxAttempts {
			time.Sleep(syncRetryBackoff(attempt))
		}
	}
	return err
}

// recordSyncFailure stores the failure and keeps the APIM id, revision and any pending previous
// version. A permanent failure is not retried until the API is updated.
func (c *Client) recordSyncFailure(api *models.StoredConfig, info models.CPSyncInfoData, err error) {
	info.Error = err.Error()
	info.Permanent = utils.IsPermanentAPIMError(err)
	edited := c.editedSince(api)
	if info.Permanent && edited {
		// The attempt used the older content. The edit made since then may well succeed, so it
		// must not be skipped as permanently failed: it stays eligible for the next sync.
		info.Permanent = false
	}
	switch {
	case info.Permanent || edited:
		// Nothing to wait for: a permanent failure waits for an update, and an edited API is
		// tried again by the next run.
		info.Attempts, info.NextRetryAt = 0, 0
	default:
		info.Attempts++
		info.NextRetryAt = time.Now().Add(crossRunBackoff(info.Attempts)).Unix()
	}
	c.logger.Error("Bottom-up sync: API sync failed",
		slog.String("uuid", api.UUID),
		slog.String("display_name", api.DisplayName),
		slog.Bool("permanent", info.Permanent),
		slog.Any("error", err),
	)
	_, _ = c.writeSyncStatus(api, info.ID, models.CPSyncStatusFailed, info)
}

// editedSince reports whether the API was changed after the sync read it.
func (c *Client) editedSince(api *models.StoredConfig) bool {
	current, err := c.db.GetConfig(api.UUID)
	return err == nil && !current.UpdatedAt.Equal(api.UpdatedAt)
}

// recordSyncSuccess stores the success and reports whether it was stored as given. It is false
// when the API was edited or deleted during the run, or the write failed; each of those is
// logged by writeSyncStatus, and the caller must not then report the API as synced.
func (c *Client) recordSyncSuccess(api *models.StoredConfig, info models.CPSyncInfoData) bool {
	info.Error, info.Permanent = "", false
	info.Attempts, info.NextRetryAt = 0, 0
	stored, _ := c.writeSyncStatus(api, info.ID, models.CPSyncStatusSuccess, info)
	return stored
}

func (c *Client) recordSyncPending(api *models.StoredConfig, info models.CPSyncInfoData) error {
	info.Error, info.Permanent = "", false
	info.Attempts, info.NextRetryAt = 0, 0
	_, err := c.writeSyncStatus(api, info.ID, models.CPSyncStatusPending, info)
	return err
}

// writeSyncStatus stores the outcome only if the API has not been edited since the run read it
// (compare-and-set on updated_at). The write's own updated_at becomes the new baseline, so the
// run's checkpoints are not mistaken for edits and an edit that lands between two of them is
// still seen. When an edit did land, the APIM id and revision are kept but the row is left
// pending with no retry state, so the next run sends the edit instead of marking it synced.
// A row deleted during the run has nothing to record: that is logged, not reported as an error.
// It returns true only when the status was stored as given.
func (c *Client) writeSyncStatus(api *models.StoredConfig, artifactID string, status models.CPSyncStatus, info models.CPSyncInfoData) (bool, error) {
	updatedAt, applied, dbErr := c.db.UpdateCPSyncStatusIfUnchanged(api.UUID, artifactID, status, info.Encode(), api.UpdatedAt)
	if dbErr == nil && applied {
		api.UpdatedAt = updatedAt
		return true, nil
	}
	if dbErr == nil {
		// Not applied: the row was edited, or it is gone.
		if _, getErr := c.db.GetConfig(api.UUID); storage.IsNotFoundError(getErr) {
			dbErr = getErr
		} else {
			c.logger.Info("Bottom-up sync: API was edited during the run, leaving it pending",
				slog.String("uuid", api.UUID),
				slog.String("display_name", api.DisplayName),
			)
			info.Permanent = false
			info.Attempts, info.NextRetryAt = 0, 0
			dbErr = c.db.UpdateCPSyncStatus(api.UUID, artifactID, models.CPSyncStatusPending, info.Encode())
			if dbErr == nil {
				return false, nil
			}
		}
	}
	if storage.IsNotFoundError(dbErr) {
		c.logger.Info("Bottom-up sync: API was deleted during the run, sync status not recorded",
			slog.String("uuid", api.UUID),
			slog.String("display_name", api.DisplayName),
			slog.String("status", string(status)),
		)
		return false, nil
	}
	c.logger.Error("Bottom-up sync: failed to record sync status",
		slog.String("uuid", api.UUID),
		slog.String("display_name", api.DisplayName),
		slog.String("status", string(status)),
		slog.Any("error", dbErr),
	)
	return false, dbErr
}

// syncEventType maps an artifact kind to the corresponding eventhub.EventType.
func syncEventType(kind string) eventhub.EventType {
	switch kind {
	case models.KindLlmProvider:
		return eventhub.EventTypeLLMProvider
	case models.KindLlmProxy:
		return eventhub.EventTypeLLMProxy
	case models.KindMcp:
		return eventhub.EventTypeMCPProxy
	case models.KindAgent:
		return eventhub.EventTypeAgent
	case models.KindModel:
		return eventhub.EventTypeModel
	case models.KindModelEndpoint:
		return eventhub.EventTypeModelEndpoint
	default:
		return eventhub.EventTypeAPI
	}
}

// releasesFirst returns deployments with every one whose remote state is not deployed
// ahead of those that are, keeping the control plane's order within each group.
func releasesFirst(deployments []models.ControlPlaneDeployment) []models.ControlPlaneDeployment {
	ordered := make([]models.ControlPlaneDeployment, 0, len(deployments))
	for _, dep := range deployments {
		if state, ok := models.ParseDesiredState(dep.State); !ok || state != models.StateDeployed {
			ordered = append(ordered, dep)
		}
	}
	for _, dep := range deployments {
		if state, ok := models.ParseDesiredState(dep.State); ok && state == models.StateDeployed {
			ordered = append(ordered, dep)
		}
	}
	return ordered
}
