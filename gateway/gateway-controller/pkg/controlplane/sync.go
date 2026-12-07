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

	// 1. Fetch expected deployments from platform-API (full sync — no since filter)
	remoteDeployments, err := c.apiUtilsService.FetchControlPlaneDeployments(nil)
	if err != nil {
		c.logger.Error("Failed to fetch control plane deployments for sync",
			slog.Any("error", err),
		)
		return
	}

	c.logger.Info("Fetched remote deployments for sync",
		slog.Int("count", len(remoteDeployments)),
	)

	// 2. Get local control-plane-originated configs from DB (gateway-API configs are excluded)
	localConfigs, err := c.db.GetAllConfigsByOrigin(models.OriginControlPlane)
	if err != nil {
		c.logger.Error("Failed to get local configs for sync diff",
			slog.Any("error", err),
		)
		return
	}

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
	if len(diff.toDelete) > 0 {
		// Check artifact existence only for non-on-prem control planes.
		// On-prem CP does not support the /artifacts/exists endpoint.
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

		// 3. Same deployment ID, same state, but deployed_at is different or
		//    null locally — re-fetch to ensure consistency with platform-API.
		if localCfg.DeployedAt == nil || !dep.DeployedAt.Equal(*localCfg.DeployedAt) {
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

// processSyncFetches fetches deployment artifacts in chunked batches, ordered by
// dependency: LLM Providers first, then LLM Proxies, then REST APIs.
func (c *Client) processSyncFetches(deployments []models.ControlPlaneDeployment, gatewayID string) {
	// Sort by dependency order: providers → proxies → REST APIs/MCP proxies/agents/GraphQL APIs
	var providers, proxies, restAPIs, mcpProxies, agents, graphqlAPIs []models.ControlPlaneDeployment
	for _, dep := range deployments {
		switch dep.Kind {
		case models.KindLlmProvider:
			providers = append(providers, dep)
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
		}
	}

	// Process in dependency order
	ordered := make([]models.ControlPlaneDeployment, 0, len(deployments))
	ordered = append(ordered, providers...)
	ordered = append(ordered, proxies...)
	ordered = append(ordered, restAPIs...)
	ordered = append(ordered, mcpProxies...)
	ordered = append(ordered, agents...)
	ordered = append(ordered, graphqlAPIs...)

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

		switch dep.Kind {
		case models.KindLlmProvider:
			if c.llmDeploymentService == nil {
				c.logger.Warn("Skipping LLM provider sync: llmDeploymentService is nil",
					slog.String("artifact_id", dep.ArtifactID),
				)
				continue
			}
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

		case models.KindRestApi:
			_, err = c.apiUtilsService.CreateAPIFromYAML(yamlData, dep.ArtifactID,
				dep.DeploymentID, &deployedAt, correlationID, c.deploymentService)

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
		case models.KindGraphQLApi:
			// GraphQLApi has no dedicated deployment service — it self-registers into
			// APIDeploymentService's generic kindDeployParsers extension point (see
			// pkg/utils/graphql_deployment.go's init()), so it is deployed through the
			// same generic deploymentService RestApi uses, keyed off the YAML's own
			// "kind: GraphQLApi" field rather than a per-kind service reference.
			_, err = c.apiUtilsService.CreateAPIFromYAML(yamlData, dep.ArtifactID,
				dep.DeploymentID, &deployedAt, correlationID, c.deploymentService)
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
func (c *Client) processSyncStatusUpdates(deployments []models.ControlPlaneDeployment, gatewayID string) {
	for _, dep := range deployments {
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

		affected, err := c.db.UpsertConfig(cfg)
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

// processSyncDeletions removes orphaned artifacts that exist locally but are
// no longer present in the remote deployment list. Processes in reverse
// dependency order: REST APIs first, then LLM Proxies, then LLM Providers.
func (c *Client) processSyncDeletions(artifactIDs []string, gatewayID string) {
	// Look up configs to determine kind for ordering
	type deletionEntry struct {
		id   string
		kind string
	}

	var restAPIs, proxies, providers, mcpProxies, agents, graphqlAPIs, unknown []deletionEntry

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
		case models.KindRestApi:
			restAPIs = append(restAPIs, entry)
		case models.KindMcp:
			mcpProxies = append(mcpProxies, entry)
		case models.KindAgent:
			agents = append(agents, entry)
		case models.KindGraphQLApi:
			graphqlAPIs = append(graphqlAPIs, entry)
		}
	}

	// Reverse dependency order: agents/MCP proxies/REST APIs/GraphQL APIs → proxies → providers
	ordered := make([]deletionEntry, 0, len(artifactIDs))
	ordered = append(ordered, agents...)
	ordered = append(ordered, mcpProxies...)
	ordered = append(ordered, restAPIs...)
	ordered = append(ordered, graphqlAPIs...)
	ordered = append(ordered, unknown...)
	ordered = append(ordered, proxies...)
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
			_, err = c.llmDeploymentService.DeleteLLMProvider(cfg.Handle, correlationID, c.logger)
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
			_, err = c.llmDeploymentService.DeleteLLMProxy(cfg.Handle, correlationID, c.logger)
			if err != nil {
				c.logger.Error("Failed to delete LLM proxy during sync",
					slog.String("artifact_id", artifactID),
					slog.Any("error", err),
				)
				return
			}
		}

	case models.KindRestApi, models.KindGraphQLApi:
		// REST API / WebSub / GraphQL API — follow the performFullAPIDeletion pattern.
		// GraphQLApi is stored as a generic StoredConfig artifact (no dedicated
		// deployment/deletion service — see the KindGraphQLApi case in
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
			_, err = c.mcpDeploymentService.DeleteMCPProxy(cfg.Handle, correlationID, c.logger)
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

	// The query returns metadata only; load each full config to push.
	full := make([]*models.StoredConfig, 0, len(configs))
	for _, meta := range configs {
		cfg, err := c.db.GetConfig(meta.UUID)
		if err != nil || cfg == nil {
			c.logger.Warn("Failed to load full config for control plane push",
				slog.String("artifact_id", meta.UUID), slog.Any("error", err))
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
			if dbErr := c.db.UpdateCPSyncStatus(cfg.UUID, "", models.CPSyncStatusFailed, item.Error); dbErr != nil {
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
	default:
		return eventhub.EventTypeAPI
	}
}
