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

package eventlistener

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

type secretChange struct {
	key      string
	revision string // empty for an explicit Management API notification
}

type revisionReader interface {
	Revision(context.Context, string) (string, error)
}

// Watch outside the event loop. Each replica compares against what it actually
// rendered, so it never needs a distributed lock or a shared polling cursor.
func (l *EventListener) watchSecrets(interval time.Duration, check func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-ticker.C:
			check()
		}
	}
}

// A committed write can race subscriber startup or a failed EventHub publish.
// Recover missed updates with one metadata query, without decrypting the rows.
func (l *EventListener) reconcileLocalSecrets() {
	for _, key := range l.store.SecretKeys() {
		if vault.IsExternalRef(key) {
			continue
		}
		secrets, err := l.db.GetSecrets()
		if err != nil {
			l.logger.Warn("Could not reconcile local secret revisions", slog.Any("error", err))
			return
		}
		for _, secret := range secrets {
			if l.ctx.Err() != nil {
				return
			}
			l.notifyRotation(secret.Handle, secret.UpdatedAt.UTC().Format(time.RFC3339Nano))
		}
		return
	}
}

func (l *EventListener) pollExternalSecrets() {
	reader, ok := l.secretResolver.(revisionReader)
	if !ok {
		return
	}
	for _, key := range l.store.SecretKeys() {
		if l.ctx.Err() != nil {
			return
		}
		if !vault.IsExternalRef(key) {
			continue
		}
		revision, err := reader.Revision(l.ctx, key)
		if err != nil {
			if l.ctx.Err() == nil {
				l.logger.Warn("Could not check external secret revision", slog.Any("error", err))
			}
			continue
		}
		l.notifyRotation(key, revision)
	}
}

func (l *EventListener) notifyRotation(key, revision string) {
	for _, rendered := range l.store.SecretUsers(key) {
		if rendered == revision {
			continue
		}
		select {
		case l.rotations <- secretChange{key: key, revision: revision}:
		case <-l.ctx.Done():
		}
		return
	}
}

// Serialize refresh with deploy and undeploy. Recheck dependencies after the
// probe, then use the existing replica processors to read the authoritative
// artifact, hydrate it, resolve credentials and publish both xDS snapshots.
// These are local events only: no deployment, acknowledgement or rebroadcast.
func (l *EventListener) refreshSecret(change secretChange) {
	for id, rendered := range l.store.SecretUsers(change.key) {
		if change.revision != "" && rendered == change.revision {
			continue
		}
		cfg, err := l.store.Get(id)
		if err != nil || cfg.DesiredState != models.StateDeployed {
			continue
		}
		kind, ok := eventTypeForKind(cfg.Kind)
		if !ok {
			continue
		}
		// Probe on the retry worker before allowing a potentially slow
		// external dependency onto the serialized lifecycle queue.
		event := eventhub.Event{EventType: kind, EntityID: id, Action: "UPDATE", EventID: "secret-refresh"}
		l.queueSecretRefresh(event)
	}
}

// Rendering can wait for an external store while another replica replaces
// or undeploys the artifact. Discard a superseded render before publishing it.
// The normal lifecycle event will apply the new row.
func (l *EventListener) renderReplica(cfg *models.StoredConfig) error {
	if err := templateengine.RenderSpec(cfg, l.secretResolver, l.logger); err != nil {
		return err
	}
	if len(cfg.SecretRevisions) == 0 {
		return nil
	}
	// A first deployment has no previous revision to refresh.
	if existing, _ := l.store.Get(cfg.UUID); existing == nil || len(existing.SecretRevisions) == 0 {
		return nil
	}
	latest, err := l.db.GetConfig(cfg.UUID)
	if err != nil {
		if storage.IsNotFoundError(err) {
			return err
		}
		return fmt.Errorf("%w: %w", errReplicaRead, err)
	}
	if latest.DesiredState != models.StateDeployed || latest.DeploymentID != cfg.DeploymentID ||
		latest.DataVersion != cfg.DataVersion || !latest.UpdatedAt.Equal(cfg.UpdatedAt) {
		return errors.New("artifact changed during secret resolution")
	}
	return nil
}
