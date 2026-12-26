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

package eventlistener

import (
	"context"
	"log/slog"
	"time"

	"github.com/wso2/api-platform/common/eventhub"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/upstreamguard"
)

// processAPIEvent dispatches API events by action
func (l *EventListener) processAPIEvent(event eventhub.Event) {
	switch event.Action {
	case "CREATE", "UPDATE":
		l.handleAPICreateOrUpdate(event)
	case "DELETE":
		l.handleAPIDelete(event)
	default:
		l.logger.Warn("Unknown API event action",
			slog.String("action", event.Action),
			slog.String("entity_id", event.EntityID))
	}
}

func (l *EventListener) updateSnapshot(entityID, correlationID, failureMessage string) {
	if l.snapshotManager == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := l.snapshotManager.UpdateSnapshot(ctx, correlationID); err != nil {
		if l.store != nil {
			l.store.RetrySecretUsers(entityID)
		}
		l.logger.Error(failureMessage,
			slog.String("entity_id", entityID),
			slog.Any("error", err))
	}
}

// handleAPICreateOrUpdate handles API create or update events
func (l *EventListener) handleAPICreateOrUpdate(event eventhub.Event) {
	entityID := event.EntityID

	l.logger.Info("Processing API create/update event",
		slog.String("api_id", entityID),
		slog.String("action", event.Action),
		slog.String("event_id", event.EventID))

	storedConfig, err := l.db.GetConfig(entityID)
	if err != nil {
		if l.retryIfLoadFailed(event, err) {
			return
		}
		l.logger.Error("Failed to fetch API configuration from database",
			slog.String("api_id", entityID),
			slog.Any("error", err))
		return
	}

	if storedConfig.DesiredState == models.StateUndeployed {
		l.applyUndeployed(storedConfig, event.EventID)
		l.clearRetry(event)
		return
	}

	// Render template expressions in the spec (e.g. {{ secret "..." }}, {{ env "..." }}).
	// storedConfig.Configuration is set to the resolved version; SourceConfiguration stays unrendered.
	if err := l.renderReplica(storedConfig); err != nil {
		if upstreamguard.IsArtifactRefusal(err) {
			l.undeployAfterRefusal(storedConfig, event.EventID, err)
			return
		}
		if l.retryIfUnavailable(event, err) {
			return
		}
		l.logger.Error("Failed to render config templates for API",
			slog.String("api_id", entityID),
			slog.String("event_id", event.EventID),
			slog.Any("error", err))
		return
	}

	// RenderSpec JSON-roundtrips the config, which resets all policy params to strings.
	// Coerce them back to their schema-declared types (integer, number, boolean).
	if l.policyValidator != nil {
		if restAPI, ok := storedConfig.Configuration.(api.RestAPI); ok {
			l.policyValidator.CoerceRestAPIPolicies(&restAPI)
			storedConfig.Configuration = restAPI
		}
	}

	// Update in-memory store
	existing, _ := l.store.Get(entityID)
	if existing != nil {
		// Update existing config
		if err := l.store.Update(storedConfig); err != nil {
			l.logger.Error("Failed to update API configuration in memory store",
				slog.String("api_id", entityID),
				slog.Any("error", err))
			return
		}
	} else {
		// Add new config
		if err := l.store.Add(storedConfig); err != nil {
			l.logger.Error("Failed to add API configuration to memory store",
				slog.String("api_id", entityID),
				slog.Any("error", err))
			return
		}
	}

	// Update xDS snapshot for REST APIs only (WebSubApi and WebBrokerApi use Policy xDS)
	if storedConfig.Kind != models.KindWebSubApi && storedConfig.Kind != models.KindWebBrokerApi {
		l.updateSnapshot(entityID, event.EventID, "Failed to update xDS snapshot after replica sync")
	}

	// Update policies
	l.updatePoliciesForAPI(storedConfig, event.EventID)
	l.syncAPIKeysForAPI(storedConfig, event.EventID)
	if models.TakesSubscriptions(storedConfig.Kind) {
		l.refreshSubscriptions(entityID, event.EventID)
	}

	l.clearRetry(event)
	l.logger.Info("Successfully processed API create/update event",
		slog.String("api_id", entityID),
		slog.String("event_id", event.EventID))
}

// handleAPIDelete handles API delete events
func (l *EventListener) handleAPIDelete(event eventhub.Event) {
	entityID := event.EntityID

	l.logger.Info("Processing API delete event",
		slog.String("api_id", entityID),
		slog.String("event_id", event.EventID))

	existingConfig, err := l.store.Get(entityID)
	if err != nil && !storage.IsNotFoundError(err) {
		l.logger.Error("Failed to load API from memory store before deletion",
			slog.String("api_id", entityID),
			slog.Any("error", err))
		return
	}

	// Remove from in-memory store
	if err := l.store.Delete(entityID); err != nil {
		if !storage.IsNotFoundError(err) {
			l.logger.Error("Failed to delete API from memory store",
				slog.String("api_id", entityID),
				slog.Any("error", err))
		}
	}

	if err := l.store.RemoveAPIKeysByAPI(entityID); err != nil && !storage.IsNotFoundError(err) {
		l.logger.Warn("Failed to remove API keys from memory store after API deletion",
			slog.String("api_id", entityID),
			slog.Any("error", err))
	}

	l.deleteSubscriptionsOf(existingConfig, entityID, event.EventID)

	if l.apiKeyXDSManager != nil {
		var apiName, apiVersion string
		if existingConfig != nil {
			apiName, apiVersion = extractAPINameVersion(existingConfig)
		}
		if err := l.apiKeyXDSManager.RemoveAPIKeysByAPI(entityID, apiName, apiVersion, event.EventID); err != nil {
			l.logger.Warn("Failed to remove API keys from policy engine after API deletion",
				slog.String("api_id", entityID),
				slog.String("api_name", apiName),
				slog.String("api_version", apiVersion),
				slog.String("event_id", event.EventID),
				slog.Any("error", err))
		}
	}

	// Update xDS snapshot for REST APIs only (WebSubApi and WebBrokerApi use Policy xDS)
	if existingConfig == nil || (existingConfig.Kind != models.KindWebSubApi && existingConfig.Kind != models.KindWebBrokerApi) {
		l.updateSnapshot(entityID, event.EventID, "Failed to update xDS snapshot after API deletion")
	}

	// Remove runtime config for the deleted API
	if l.policyManager != nil && existingConfig != nil {
		if existingConfig.Kind == models.KindWebSubApi || existingConfig.Kind == models.KindWebBrokerApi {
			// WebSubApi/WebBrokerApi: refresh event channel cache (config already removed from ConfigStore)
			if err := l.policyManager.UpdateEventChannelSnapshot(); err != nil {
				l.logger.Warn("Failed to update event channel snapshot after event API deletion",
					slog.String("api_id", entityID),
					slog.String("kind", string(existingConfig.Kind)),
					slog.Any("error", err))
			}
		} else if err := l.policyManager.DeleteAPIConfig(existingConfig.Kind, existingConfig.Handle); err != nil {
			l.logger.Warn("Failed to remove runtime config after API deletion",
				slog.String("api_id", entityID),
				slog.Any("error", err))
		}
	}

	l.clearRetry(event)
	l.logger.Info("Successfully processed API delete event",
		slog.String("api_id", entityID),
		slog.String("event_id", event.EventID))
}

// undeployAfterRefusal applies, on this replica, the undeploy of an artifact the
// gateway configuration refuses (cause): its spec reads an environment variable
// outside the env access allow list, or names a URL network access control does
// not permit. The artifact is kept in the in-memory store as undeployed, then its
// route and runtime config (policy chain) are dropped, or, for WebSubApi and
// WebBrokerApi, its event channel. Nothing is written to the database; the replica
// that refused the artifact persists the undeploy.
func (l *EventListener) undeployAfterRefusal(cfg *models.StoredConfig, eventID string, cause error) {
	cfg.DesiredState = models.StateUndeployed
	l.logger.Warn("Undeploying artifact: refused by the gateway configuration",
		slog.String("id", cfg.UUID),
		slog.String("kind", cfg.Kind),
		slog.String("handle", cfg.Handle),
		slog.String("refused_by", upstreamguard.RefusalReason(cause)),
		slog.String("event_id", eventID))
	l.applyUndeployed(cfg, eventID)
}

// applyUndeployed records cfg as undeployed in memory and removes its route
// and runtime config. It never renders templates: taking an artifact offline
// must not depend on reading its secrets or environment.
func (l *EventListener) applyUndeployed(cfg *models.StoredConfig, eventID string) {
	existing, _ := l.store.Get(cfg.UUID)
	if existing != nil {
		if err := l.store.Update(cfg); err != nil {
			l.logger.Error("Failed to mark artifact undeployed in memory store",
				slog.String("id", cfg.UUID),
				slog.Any("error", err))
			return
		}
	} else if err := l.store.Add(cfg); err != nil {
		l.logger.Error("Failed to add undeployed artifact to memory store",
			slog.String("id", cfg.UUID),
			slog.Any("error", err))
		return
	}

	// WebSubApi and WebBrokerApi are served through the event channel snapshot,
	// whose translation keeps only deployed configs, so refreshing it drops the
	// channel. Every other kind has a router route and a runtime config.
	if cfg.Kind == models.KindWebSubApi || cfg.Kind == models.KindWebBrokerApi {
		if l.policyManager != nil {
			if err := l.policyManager.UpdateEventChannelSnapshot(); err != nil {
				l.logger.Error("Failed to update event channel snapshot after undeploying artifact",
					slog.String("id", cfg.UUID),
					slog.Any("error", err))
			}
		}
		return
	}

	l.updateSnapshot(cfg.UUID, eventID, "Failed to update xDS snapshot after undeploying artifact")
	if cfg.Kind == models.KindLlmProvider {
		l.refreshEndpointsForProvider(cfg.Handle, eventID)
	}

	if l.policyManager != nil {
		if err := l.policyManager.DeleteAPIConfig(cfg.Kind, cfg.Handle); err != nil {
			l.logger.Warn("Failed to remove runtime config of undeployed artifact",
				slog.String("id", cfg.UUID),
				slog.Any("error", err))
		}
	}
}

// updatePoliciesForAPI upserts the RuntimeDeployConfig for an API into the policy xDS store.
func (l *EventListener) updatePoliciesForAPI(cfg *models.StoredConfig, correlationID string) {
	if l.policyManager == nil {
		return
	}

	if cfg.Kind == models.KindWebSubApi || cfg.Kind == models.KindWebBrokerApi {
		// WebSubApi and WebBrokerApi don't need RuntimeDeployConfig transformation.
		// Just refresh the event channel config cache.
		if err := l.policyManager.UpdateEventChannelSnapshot(); err != nil {
			l.logger.Error("Failed to update event channel snapshot",
				slog.String("api_id", cfg.UUID),
				slog.String("correlation_id", correlationID),
				slog.Any("error", err))
		}
		return
	}

	if err := l.policyManager.UpsertAPIConfig(cfg); err != nil {
		if l.store != nil {
			l.store.RetrySecretUsers(cfg.UUID)
		}
		l.logger.Error("Failed to upsert runtime config from replica sync",
			slog.String("api_id", cfg.UUID),
			slog.String("correlation_id", correlationID),
			slog.Any("error", err))
	}
}

func (l *EventListener) syncAPIKeysForAPI(cfg *models.StoredConfig, correlationID string) {
	if cfg == nil || l.apiKeyXDSManager == nil || l.db == nil {
		return
	}

	apiName, apiVersion := extractAPINameVersion(cfg)
	if apiName == "" {
		return
	}

	apiKeys, err := l.db.GetAPIKeysByAPI(cfg.UUID)
	if err != nil {
		l.logger.Warn("Failed to load API keys while syncing API create/update event",
			slog.String("api_id", cfg.UUID),
			slog.String("correlation_id", correlationID),
			slog.Any("error", err))
		return
	}

	for _, apiKey := range apiKeys {
		if apiKey == nil {
			continue
		}
		if err := l.apiKeyXDSManager.StoreAPIKey(cfg.UUID, apiName, apiVersion, apiKey, correlationID); err != nil {
			l.logger.Warn("Failed to sync existing API key to policy engine after API create/update",
				slog.String("api_id", cfg.UUID),
				slog.String("api_key_id", apiKey.UUID),
				slog.String("correlation_id", correlationID),
				slog.Any("error", err))
		}
	}
}

// extractAPINameVersion extracts the display name and version from a StoredConfig.
// Works for RestApi and WebSubApi kinds by checking the Configuration type.
func extractAPINameVersion(cfg *models.StoredConfig) (string, string) {
	if cfg == nil {
		return "", ""
	}
	// Use denormalized fields on StoredConfig
	return cfg.DisplayName, cfg.Version
}

// deleteSubscriptionsOf removes a deleted artifact's subscriptions (subscriptions.api_id is not a FK)
// and refreshes the subscription xDS so the policy engine drops their tokens. A subscription that
// arrived before the artifact was known here is keyed by the control-plane ID, so that is cleared too.
// A failed delete doesn't stop the other one or the refresh, so whatever was deleted loses its tokens.
// Each delete runs only while the artifact is absent, in the same statement: an artifact redeployed with
// the same ID before or while this deletion is processed keeps its subscriptions.
func (l *EventListener) deleteSubscriptionsOf(cfg *models.StoredConfig, entityID, eventID string) {
	if l.db == nil {
		return
	}
	ids := []string{entityID}
	if cfg != nil && cfg.CPArtifactID != "" && cfg.CPArtifactID != entityID {
		ids = append(ids, cfg.CPArtifactID)
	}
	for _, id := range ids {
		if err := l.db.DeleteSubscriptionsOfRemovedArtifact(id, entityID); err != nil {
			l.logger.Warn("Failed to delete subscriptions from database after API deletion",
				slog.String("api_id", id),
				slog.Any("error", err))
		}
	}
	l.refreshSubscriptions(entityID, eventID)
}

// refreshSubscriptions rebuilds the subscription xDS. After a deployment it picks up subscriptions
// that arrived before the artifact was known here; after a deletion it drops the artifact's tokens.
func (l *EventListener) refreshSubscriptions(entityID, eventID string) {
	if l.subscriptionManager == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := l.subscriptionManager.UpdateSnapshot(ctx); err != nil {
		l.logger.Warn("Failed to refresh subscription snapshot",
			slog.String("api_id", entityID),
			slog.String("event_id", eventID),
			slog.Any("error", err))
	}
}
