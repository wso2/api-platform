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

package storage

import (
	"maps"
	"slices"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// replaceSecretUsers runs under the same lock as the artifact change.
func (cs *ConfigStore) replaceSecretUsers(old, next *models.StoredConfig) {
	if old != nil {
		for key := range old.SecretRevisions {
			users := cs.secretUsers[key]
			delete(users, old.UUID)
			if len(users) == 0 {
				delete(cs.secretUsers, key)
			}
		}
	}
	if next == nil || next.DesiredState != models.StateDeployed {
		return
	}
	for key, revision := range next.SecretRevisions {
		if cs.secretUsers[key] == nil {
			cs.secretUsers[key] = make(map[string]string)
		}
		cs.secretUsers[key][next.UUID] = revision
	}
}

// RebuildSecretUsers indexes startup artifacts, which are rendered in place
// after the database loader adds them to the store.
func (cs *ConfigStore) RebuildSecretUsers() {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	clear(cs.secretUsers)
	for _, cfg := range cs.configs {
		cs.replaceSecretUsers(nil, cfg)
	}
}

// SecretKeys snapshots the active entries without holding a lock during I/O.
func (cs *ConfigStore) SecretKeys() []string {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return slices.Collect(maps.Keys(cs.secretUsers))
}

// SecretUsers returns each consumer's own revision, so a failed consumer
// can catch up even after another consumer has refreshed successfully.
func (cs *ConfigStore) SecretUsers(key string) map[string]string {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return maps.Clone(cs.secretUsers[key])
}

// RetrySecretUsers leaves a failed publication behind the observed revision.
// The next reconciliation will retry even if rendering itself succeeded.
func (cs *ConfigStore) RetrySecretUsers(id string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cfg := cs.configs[id]
	if cfg == nil {
		return
	}
	for key := range cfg.SecretRevisions {
		if users := cs.secretUsers[key]; users != nil {
			if _, active := users[id]; active {
				users[id] = ""
			}
		}
	}
}
