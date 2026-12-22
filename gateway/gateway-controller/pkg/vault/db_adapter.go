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

package vault

import (
	"errors"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/secrets"
)

var errStoreNotConfigured = errors.New("the gateway's local secret store is not configured")

// Vault resolves artifact secrets and stores values pulled from the control plane.
type Vault interface {
	Resolve(handle string) (string, error)
	UpsertFromPlatform(handle, displayName, plaintext string) error
}

// DBAdapter uses the gateway's existing encrypted secret service.
type DBAdapter struct {
	store *secrets.SecretService
}

// NewDBAdapter wraps the secret service, which may be nil when encryption is disabled.
func NewDBAdapter(store *secrets.SecretService) *DBAdapter {
	return &DBAdapter{store: store}
}

// Resolve decrypts the secret stored under handle.
func (a *DBAdapter) Resolve(handle string) (string, error) {
	if a.store == nil {
		return "", errStoreNotConfigured
	}
	return a.store.Resolve(handle)
}

// UpsertFromPlatform encrypts and stores a secret pulled from the control plane.
func (a *DBAdapter) UpsertFromPlatform(handle, displayName, plaintext string) error {
	if a.store == nil {
		return errStoreNotConfigured
	}
	return a.store.UpsertFromPlatform(handle, displayName, plaintext)
}
