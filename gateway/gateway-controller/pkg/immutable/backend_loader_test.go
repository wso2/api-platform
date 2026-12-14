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

package immutable

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/backend"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/restapi"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

const ordersBackendArtifact = `apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: orders
spec:
  basePath: /v1
  endpoints:
    - url: http://orders.internal:9080
`

const ordersAPIArtifact = `apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: orders-api
spec:
  displayName: Orders
  version: v1.0
  context: /orders
  upstream:
    main:
      ref: orders
  operations:
    - method: GET
      path: /items
`

// newBackendGW builds an ImmutableGW whose REST API validator looks Backends up in the
// database, as the controller wires it, and whose Backend service is set unless withBackends
// is false.
func newBackendGW(t *testing.T, artifactsDir string, withBackends bool) (*ImmutableGW, storage.Storage, storage.BackendStorage) {
	t.Helper()
	metrics.Init()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := storage.NewStorage(storage.BackendConfig{
		Type:       "sqlite",
		SQLitePath: filepath.Join(t.TempDir(), "immutable-backend.db"),
		GatewayID:  "test-gateway",
	}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	backendDB, ok := storage.AsBackendStorage(db)
	require.True(t, ok, "SQLite storage holds Backends")

	validator := config.NewAPIValidator()
	validator.SetBackendLookup(func(name string) (bool, error) {
		if _, err := backendDB.GetBackendByHandle(name); err != nil {
			if storage.IsNotFoundError(err) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	})

	routerCfg := &config.RouterConfig{GatewayHost: "localhost"}
	systemCfg := &config.Config{
		Controller: config.Controller{Server: config.ServerConfig{GatewayID: "test-gateway"}},
	}
	deploymentService := utils.NewAPIDeploymentService(
		nil, db, nil, validator, routerCfg, discardEventHub{}, "test-gateway", nil, nil)
	restService := restapi.NewRestAPIService(
		nil, db, nil, nil, deploymentService, nil, nil,
		routerCfg, systemCfg, nil, config.NewParser(), validator,
		logger, discardEventHub{}, nil,
	)

	gw := NewImmutableGW(
		config.ImmutableGatewayConfig{Enabled: true, ArtifactsDir: artifactsDir},
		restService, nil, nil, nil,
	)
	if withBackends {
		gw.SetBackendService(backend.NewService(backend.ServiceConfig{DB: backendDB, GatewayID: "test-gateway", Logger: logger}))
	}
	return gw, db, backendDB
}

// The API's file sorts before the Backend's, so the API deploys only because Backends load in
// an earlier pass.
func TestLoadArtifacts_LoadsABackendBeforeTheAPIThatNamesIt(t *testing.T) {
	dir := t.TempDir()
	writeArtifact(t, dir, "a-orders-api.yaml", ordersAPIArtifact)
	writeArtifact(t, dir, "b-orders-backend.yaml", ordersBackendArtifact)
	gw, db, backendDB := newBackendGW(t, dir, true)

	require.NoError(t, gw.LoadArtifacts(slog.New(slog.NewTextHandler(io.Discard, nil))))

	stored, err := backendDB.GetBackendByHandle("orders")
	require.NoError(t, err)
	assert.Equal(t, models.OriginGatewayAPI, stored.Origin)

	_, err = db.GetConfigByKindAndHandle(models.KindRestApi, "orders-api")
	require.NoError(t, err, "the API naming the Backend deployed")
}

// The same API as above, without the Backend's file: the loader refuses it. The loader reports
// only how many validation errors an artifact has, so the missing Backend is what this test
// changes, not what it reads.
func TestLoadArtifacts_APINamingAMissingBackendFails(t *testing.T) {
	dir := t.TempDir()
	writeArtifact(t, dir, "orders-api.yaml", ordersAPIArtifact)
	gw, db, _ := newBackendGW(t, dir, true)

	err := gw.LoadArtifacts(slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "orders-api.yaml: configuration validation failed")

	_, err = db.GetConfigByKindAndHandle(models.KindRestApi, "orders-api")
	assert.True(t, storage.IsNotFoundError(err), "nothing deployed, got %v", err)
}

func TestLoadArtifacts_BackendWithoutBackendStorageFails(t *testing.T) {
	dir := t.TempDir()
	writeArtifact(t, dir, "orders.yaml", ordersBackendArtifact)
	gw, _, _ := newBackendGW(t, dir, false)

	err := gw.LoadArtifacts(slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "global backends are not available on this gateway")
}
