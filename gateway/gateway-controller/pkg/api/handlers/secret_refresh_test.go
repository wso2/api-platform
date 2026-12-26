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

package handlers

import (
	"crypto/rand"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/encryption"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/encryption/aesgcm"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/secrets"
)

func TestUpdateSecretPublishesOnlyCommittedHandle(t *testing.T) {
	logger := slog.Default()
	path := filepath.Join(t.TempDir(), "key")
	key := make([]byte, aesgcm.AESKeySize)
	_, err := rand.Read(key)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, key, 0600))
	provider, err := aesgcm.NewAESGCMProvider([]aesgcm.KeyConfig{{Version: "v1", FilePath: path}}, logger)
	require.NoError(t, err)
	manager, err := encryption.NewProviderManager([]encryption.EncryptionProvider{provider}, logger)
	require.NoError(t, err)
	db := NewMockStorage()
	hub := &mockEventHub{}
	s := &APIServer{gatewayID: "gw", eventHub: hub, logger: logger, secretService: secrets.NewSecretsService(db, manager, logger)}
	update := func() int {
		r := httptest.NewRequest(http.MethodPut, "/secrets/my-secret", strings.NewReader(`apiVersion: gateway.api-platform.wso2.com/v1
kind: Secret
metadata:
  name: my-secret
spec:
  displayName: My secret
  value: rotated
`))
		r.Header.Set("Content-Type", "application/yaml")
		w := httptest.NewRecorder()
		s.UpdateSecret(w, r, "my-secret")
		return w.Code
	}
	require.GreaterOrEqual(t, update(), 400)
	require.Empty(t, hub.publishedEvents)
	require.NoError(t, db.SaveSecret(&models.Secret{Handle: "my-secret"}))
	require.Equal(t, http.StatusOK, update())
	require.Len(t, hub.publishedEvents, 1)
	e := hub.publishedEvents[0].event
	require.Equal(t, eventhub.EventTypeSecret, e.EventType)
	require.Equal(t, "UPDATE", e.Action)
	require.Equal(t, "my-secret", e.EntityID)
	require.Equal(t, "gw", e.GatewayID)
	require.Equal(t, eventhub.EmptyEventData, e.EventData)
	value, err := s.secretService.Resolve("my-secret")
	require.NoError(t, err)
	require.Equal(t, "rotated", value)
}
