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
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// Model and model endpoint control-plane event handling, exercised against a
// real SQLite store and a real LLMDeploymentService. The control plane is an
// httptest server serving the gateway-internal REST API and acting as the
// WebSocket peer that receives deployment acks.

const (
	modelEvtGatewayID  = "model-events-gateway"
	modelEvtToken      = "gw-api-key"
	modelEvtModelID    = "5b1c2d3e-4f5a-4b6c-8d7e-9f0a1b2c3d4e"
	modelEvtEndpointID = "6c2d3e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f"
	modelEvtProvider   = "openai-direct"
)

func modelEvtModelYAML(endpoint string) string {
	return fmt.Sprintf(`apiVersion: gateway.api-platform.wso2.com/v1
kind: Model
metadata:
  name: gpt
spec:
  displayName: gpt
  version: v1.0
  modelName: gpt-4o
  endpoints:
    - %s
  targets:
    - name: gpt-4o
      provider: %s
      alias: a
`, endpoint, modelEvtProvider)
}

func modelEvtEndpointYAML(handle, context string) string {
	return fmt.Sprintf(`apiVersion: gateway.api-platform.wso2.com/v1
kind: ModelEndpoint
metadata:
  name: %s
spec:
  displayName: Endpoint %s
  version: v1.0
  context: %s
`, handle, handle, context)
}

func modelEvtZip(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, err := w.Create(name)
	require.NoError(t, err)
	_, err = f.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return buf.Bytes()
}

type modelEventsHarness struct {
	client *Client
	db     storage.Storage
	hub    *mockControlPlaneEventHub
	llm    *utils.LLMDeploymentService
	logger *slog.Logger
	acks   chan DeploymentAckPayload

	mu        sync.Mutex
	artifacts map[string][]byte // request path → zip body
	batch     []byte            // fetch-batch tar.gz body
	fetches   []*http.Request
}

func newModelEventsHarness(t *testing.T) *modelEventsHarness {
	t.Helper()
	metrics.Init()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := storage.NewStorage(storage.BackendConfig{
		Type:       "sqlite",
		SQLitePath: filepath.Join(t.TempDir(), "model-events.db"),
		GatewayID:  modelEvtGatewayID,
	}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	h := &modelEventsHarness{
		db:        db,
		hub:       &mockControlPlaneEventHub{},
		logger:    logger,
		acks:      make(chan DeploymentAckPayload, 16),
		artifacts: map[string][]byte{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/internal/v1/", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.fetches = append(h.fetches, r.Clone(r.Context()))
		body, ok := h.artifacts[r.URL.Path]
		batch := h.batch
		h.mu.Unlock()
		if r.URL.Path == "/api/internal/v1/deployments/fetch-batch" && batch != nil {
			w.Header().Set("Content-Type", "application/x-tar+gzip")
			_, _ = w.Write(batch)
			return
		}
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":404,"message":"Not Found"}`))
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(body)
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var envelope struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(msg, &envelope) != nil || envelope.Type != "deployment.ack" {
				continue
			}
			var ack DeploymentAckPayload
			if json.Unmarshal(envelope.Payload, &ack) == nil {
				h.acks <- ack
			}
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	templates, err := utils.NewLLMTemplateLoader(logger).LoadTemplatesFromDirectory("../../default-llm-provider-templates")
	require.NoError(t, err)
	defs := map[string]models.PolicyDefinition{}
	for name, version := range map[string]string{
		"api-key-auth": "v1.2.1", "set-headers": "v1.0.0", "model-round-robin": "v1.1.1",
		"wso2_apip_sys_model": "v1.0.0",
	} {
		defs[name+"|"+version] = models.PolicyDefinition{Name: name, Version: version}
	}

	store := storage.NewConfigStore()
	routerCfg := &config.RouterConfig{ListenerPort: 8080, VHosts: config.VHostsConfig{Main: config.VHostEntry{Default: "*"}}}
	apiSvc := utils.NewAPIDeploymentService(store, db, nil, nil, routerCfg, h.hub, modelEvtGatewayID, nil, nil)
	h.llm = utils.NewLLMDeploymentService(store, db, nil, nil, templates, apiSvc, routerCfg,
		utils.NewLoadedPolicyVersionResolver(defs), config.NewPolicyValidator(defs, nil))
	h.llm.SetModelsConfig(config.ModelsConfig{
		Endpoint: config.ModelEndpointConfig{Provision: true, Context: config.DefaultModelsContext}})
	require.NoError(t, h.llm.ProvisionModelEndpoint(logger))

	h.client = &Client{
		config:               config.ControlPlaneConfig{Host: "control-plane.test", Token: modelEvtToken},
		ctx:                  context.Background(),
		logger:               logger,
		store:                store,
		db:                   db,
		eventHub:             h.hub,
		gatewayID:            modelEvtGatewayID,
		state:                &ConnectionState{Current: Connected, Conn: conn},
		llmDeploymentService: h.llm,
		apiUtilsService: utils.NewAPIUtilsService(utils.PlatformAPIConfig{
			BaseURL: server.URL + "/api/internal/v1",
			Token:   modelEvtToken,
		}, testHTTPClient(false), logger),
	}

	// A Model targets a provider the gateway already holds.
	provider, err := json.Marshal(map[string]any{
		"apiVersion": "gateway.api-platform.wso2.com/v1",
		"kind":       "LlmProvider",
		"metadata":   map[string]any{"name": modelEvtProvider},
		"spec": map[string]any{
			"displayName": modelEvtProvider, "version": "v1.0", "template": "openai", "exposure": "none",
			"upstream": map[string]any{
				"url":  "https://api.openai.com/v1",
				"auth": map[string]any{"type": "api-key", "header": "Authorization", "value": "Bearer sk-direct"},
			},
		},
	})
	require.NoError(t, err)
	_, err = h.llm.CreateLLMProvider(utils.LLMDeploymentParams{
		Data: provider, ContentType: "application/json", Origin: models.OriginGatewayAPI, Logger: logger})
	require.NoError(t, err)
	return h
}

func (h *modelEventsHarness) serve(path string, body []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.artifacts["/api/internal/v1"+path] = body
}

func (h *modelEventsHarness) lastFetch(t *testing.T) *http.Request {
	h.mu.Lock()
	defer h.mu.Unlock()
	require.NotEmpty(t, h.fetches)
	return h.fetches[len(h.fetches)-1]
}

func (h *modelEventsHarness) nextAck(t *testing.T) DeploymentAckPayload {
	t.Helper()
	select {
	case ack := <-h.acks:
		return ack
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a deployment ack")
		return DeploymentAckPayload{}
	}
}

func (h *modelEventsHarness) eventsOf(eventType eventhub.EventType) []eventhub.Event {
	var out []eventhub.Event
	for _, e := range h.hub.publishedEvents {
		if e.event.EventType == eventType {
			out = append(out, e.event)
		}
	}
	return out
}

func modelEvt(t *testing.T, eventType string, payload map[string]any) map[string]any {
	return agentEvtEvent(t, eventType, payload, "corr-"+eventType)
}

// deployEndpoint deploys the "partners" endpoint through a modelendpoint.deployed
// event and consumes its success ack.
func (h *modelEventsHarness) deployEndpoint(t *testing.T) {
	t.Helper()
	h.serve("/model-endpoints/"+modelEvtEndpointID,
		modelEvtZip(t, "partners.yaml", modelEvtEndpointYAML("partners", "/partners/v1")))
	h.client.handleModelEndpointDeployedEvent(modelEvt(t, "modelendpoint.deployed", map[string]any{
		"endpointId": modelEvtEndpointID, "deploymentId": "ep-dep-1", "performedAt": time.Now().UTC(),
		"gatewayId": modelEvtGatewayID, "organizationId": "org-1", "status": "DEPLOYED",
	}))
	ack := h.nextAck(t)
	require.Equal(t, "success", ack.Status, "precondition: endpoint deploy succeeded")
}

// deployModel deploys the "gpt" Model through a model.deployed event and
// returns its ack.
func (h *modelEventsHarness) deployModel(t *testing.T, endpoint, deploymentID string, performedAt time.Time) DeploymentAckPayload {
	t.Helper()
	h.serve("/models/"+modelEvtModelID, modelEvtZip(t, "gpt.yaml", modelEvtModelYAML(endpoint)))
	h.client.handleModelDeployedEvent(modelEvt(t, "model.deployed", map[string]any{
		"modelId": modelEvtModelID, "deploymentId": deploymentID, "performedAt": performedAt,
		"gatewayId": modelEvtGatewayID, "organizationId": "org-1", "status": "DEPLOYED",
	}))
	return h.nextAck(t)
}

// --- modelendpoint.deployed / model.deployed -------------------------------

func TestHandleModelEndpointDeployedEvent_FetchesStoresUnderControlPlaneIDAndAcks(t *testing.T) {
	h := newModelEventsHarness(t)
	h.deployEndpoint(t)

	fetch := h.lastFetch(t)
	assert.Equal(t, http.MethodGet, fetch.Method)
	assert.Equal(t, "/api/internal/v1/model-endpoints/"+modelEvtEndpointID, fetch.URL.Path)
	assert.Equal(t, modelEvtToken, fetch.Header.Get("api-key"))
	assert.Equal(t, "application/zip", fetch.Header.Get("Accept"))

	stored, err := h.db.GetConfig(modelEvtEndpointID)
	require.NoError(t, err, "the endpoint is stored under the control plane's id")
	assert.Equal(t, models.KindModelEndpoint, stored.Kind)
	assert.Equal(t, "partners", stored.Handle)
	assert.Equal(t, models.OriginControlPlane, stored.Origin)
	assert.Equal(t, "ep-dep-1", stored.DeploymentID)
	assert.Equal(t, models.StateDeployed, stored.DesiredState)

	events := h.eventsOf(eventhub.EventTypeModelEndpoint)
	require.NotEmpty(t, events)
	assert.Equal(t, modelEvtEndpointID, events[len(events)-1].EntityID)
}

func TestHandleModelDeployedEvent_FetchesStoresAndAcks(t *testing.T) {
	h := newModelEventsHarness(t)
	h.deployEndpoint(t)
	performedAt := time.Now().UTC().Truncate(time.Millisecond)

	ack := h.deployModel(t, "partners", "dep-1", performedAt)

	assert.Equal(t, DeploymentAckPayload{
		DeploymentID: "dep-1",
		ArtifactID:   modelEvtModelID,
		ResourceType: "model",
		Action:       "deploy",
		Status:       "success",
		PerformedAt:  ack.PerformedAt,
	}, ack)
	assert.True(t, performedAt.Equal(ack.PerformedAt))

	fetch := h.lastFetch(t)
	assert.Equal(t, "/api/internal/v1/models/"+modelEvtModelID, fetch.URL.Path)
	assert.Equal(t, modelEvtToken, fetch.Header.Get("api-key"))

	stored, err := h.db.GetConfig(modelEvtModelID)
	require.NoError(t, err, "the Model is stored under the control plane's id")
	assert.Equal(t, models.KindModel, stored.Kind)
	assert.Equal(t, "gpt", stored.Handle)
	assert.Equal(t, models.OriginControlPlane, stored.Origin)
	assert.Equal(t, "dep-1", stored.DeploymentID)
	require.NotNil(t, stored.DeployedAt)
	assert.True(t, performedAt.Equal(*stored.DeployedAt))

	events := h.eventsOf(eventhub.EventTypeModel)
	require.Len(t, events, 1)
	assert.Equal(t, "CREATE", events[0].Action)
	assert.Equal(t, modelEvtModelID, events[0].EntityID)
}

func TestHandleModelDeployedEvent_FetchFailureAcksFailed(t *testing.T) {
	h := newModelEventsHarness(t)
	h.client.handleModelDeployedEvent(modelEvt(t, "model.deployed", map[string]any{
		"modelId": modelEvtModelID, "deploymentId": "dep-1", "performedAt": time.Now().UTC(),
	}))

	ack := h.nextAck(t)
	assert.Equal(t, "failed", ack.Status)
	assert.Equal(t, "model", ack.ResourceType)
	assert.Equal(t, "deploy", ack.Action)
	assert.Equal(t, modelEvtModelID, ack.ArtifactID)
	assert.Equal(t, ackCodeGatewayProcessingError, ack.ErrorCode)
	_, err := h.db.GetConfig(modelEvtModelID)
	assert.True(t, storage.IsNotFoundError(err), "nothing is stored")
}

// A Model naming an endpoint the gateway does not hold fails validation.
func TestHandleModelDeployedEvent_MissingEndpointAcksFailed(t *testing.T) {
	h := newModelEventsHarness(t)
	ack := h.deployModel(t, "partners", "dep-1", time.Now().UTC())

	assert.Equal(t, "failed", ack.Status)
	assert.Equal(t, ackCodeModelValidationFailed, ack.ErrorCode, "a refused definition is not a gateway fault")
	_, err := h.db.GetConfig(modelEvtModelID)
	assert.True(t, storage.IsNotFoundError(err))
}

// The provisioned default endpoint is the gateway's; the control plane cannot
// deploy over it.
func TestHandleModelEndpointDeployedEvent_ProvisionedDefaultIsRefused(t *testing.T) {
	h := newModelEventsHarness(t)
	h.serve("/model-endpoints/"+modelEvtEndpointID,
		modelEvtZip(t, "openai.yaml", modelEvtEndpointYAML("openai", config.DefaultModelsContext)))
	h.client.handleModelEndpointDeployedEvent(modelEvt(t, "modelendpoint.deployed", map[string]any{
		"endpointId": modelEvtEndpointID, "deploymentId": "ep-dep-1", "performedAt": time.Now().UTC(),
	}))

	ack := h.nextAck(t)
	assert.Equal(t, "failed", ack.Status)
	assert.Equal(t, "modelendpoint", ack.ResourceType)
	assert.Equal(t, ackCodeGatewayProcessingError, ack.ErrorCode)

	stored, err := h.db.GetConfigByKindAndHandle(models.KindModelEndpoint, "openai")
	require.NoError(t, err)
	assert.Equal(t, models.OriginGatewayAPI, stored.Origin, "the provisioned endpoint is untouched")
	assert.Equal(t, models.ModelEndpointUUID("openai"), stored.UUID)
}

// --- model.undeployed / model.deleted --------------------------------------

func TestHandleModelUndeployedEvent_KeepsConfigAndAcks(t *testing.T) {
	h := newModelEventsHarness(t)
	h.deployEndpoint(t)
	deployedAt := time.Now().UTC().Add(-time.Minute)
	require.Equal(t, "success", h.deployModel(t, "partners", "dep-1", deployedAt).Status)

	h.client.handleModelUndeployedEvent(modelEvt(t, "model.undeployed", map[string]any{
		"modelId": modelEvtModelID, "performedAt": time.Now().UTC(),
		"gatewayId": modelEvtGatewayID, "organizationId": "org-1",
	}))

	ack := h.nextAck(t)
	assert.Equal(t, "success", ack.Status)
	assert.Equal(t, "model", ack.ResourceType)
	assert.Equal(t, "undeploy", ack.Action)
	assert.Equal(t, modelEvtModelID, ack.ArtifactID)

	stored, err := h.db.GetConfig(modelEvtModelID)
	require.NoError(t, err, "undeploy keeps the Model")
	assert.Equal(t, models.StateUndeployed, stored.DesiredState)
	assert.Equal(t, "dep-1", stored.DeploymentID, "an undeploy without a deploymentId keeps the current one")

	events := h.eventsOf(eventhub.EventTypeModel)
	require.Len(t, events, 2)
	assert.Equal(t, "UPDATE", events[1].Action)
	assert.Equal(t, modelEvtModelID, events[1].EntityID)
}

func TestHandleModelUndeployedEvent_UnknownModelAcksSuccess(t *testing.T) {
	h := newModelEventsHarness(t)
	h.client.handleModelUndeployedEvent(modelEvt(t, "model.undeployed", map[string]any{
		"modelId": modelEvtModelID, "performedAt": time.Now().UTC(),
	}))
	ack := h.nextAck(t)
	assert.Equal(t, "success", ack.Status)
	assert.Equal(t, "undeploy", ack.Action)
}

func TestHandleModelDeletedEvent_DeletesModelAndKeys(t *testing.T) {
	h := newModelEventsHarness(t)
	h.deployEndpoint(t)
	require.Equal(t, "success", h.deployModel(t, "partners", "dep-1", time.Now().UTC()).Status)
	key := agentEvtAPIKey(modelEvtModelID)
	require.NoError(t, h.db.UpsertAPIKey(key))

	h.client.handleModelDeletedEvent(modelEvt(t, "model.deleted", map[string]any{
		"modelId": modelEvtModelID, "gatewayId": modelEvtGatewayID, "organizationId": "org-1",
	}))

	_, err := h.db.GetConfig(modelEvtModelID)
	assert.True(t, storage.IsNotFoundError(err), "the Model is deleted")
	got, err := h.db.GetAPIKeysByAPIAndName(modelEvtModelID, key.Name)
	if err == nil {
		assert.Nil(t, got, "the Model's keys are deleted with it")
	} else {
		assert.True(t, storage.IsNotFoundError(err))
	}
	events := h.eventsOf(eventhub.EventTypeModel)
	require.NotEmpty(t, events)
	assert.Equal(t, "DELETE", events[len(events)-1].Action)

	// The endpoint is free to go once no Model names it.
	h.client.handleModelEndpointDeletedEvent(modelEvt(t, "modelendpoint.deleted", map[string]any{
		"endpointId": modelEvtEndpointID,
	}))
	_, err = h.db.GetConfig(modelEvtEndpointID)
	assert.True(t, storage.IsNotFoundError(err), "the endpoint is deleted")
}

// --- API keys ---------------------------------------------------------------

// apikey.* events carry the Model's control-plane id as apiId; they resolve to a
// control-plane-deployed Model because it is stored under that id.
func TestHandleAPIKeyCreatedEvent_StoresKeyForControlPlaneModel(t *testing.T) {
	h := newModelEventsHarness(t)
	h.deployEndpoint(t)
	require.Equal(t, "success", h.deployModel(t, "partners", "dep-1", time.Now().UTC()).Status)
	h.client.apiKeyStore = storage.NewAPIKeyStore(h.logger)
	h.client.apiKeyService = utils.NewAPIKeyService(h.client.store, h.db, nil, &config.APIKeyConfig{
		APIKeysPerUserPerAPI: 10,
		Algorithm:            constants.HashingAlgorithmSHA256,
		MinKeyLength:         constants.DefaultMinAPIKeyLength,
		MaxKeyLength:         constants.DefaultMaxAPIKeyLength,
	}, h.hub, modelEvtGatewayID)

	h.client.handleAPIKeyCreatedEvent(apiKeyCreatedEvt(t, modelEvtModelID, nil))

	key, err := h.db.GetAPIKeysByAPIAndName(modelEvtModelID, agentKeyName)
	require.NoError(t, err)
	require.NotNil(t, key, "the key is stored against the Model")
	assert.Equal(t, models.APIKeyStatusActive, key.Status)

	h.client.handleAPIKeyRevokedEvent(agentEvtEvent(t, "apikey.revoked", map[string]any{
		"apiId": modelEvtModelID, "keyName": agentKeyName,
	}, "corr-key-revoked"))
	key, err = h.db.GetAPIKeysByAPIAndName(modelEvtModelID, agentKeyName)
	if err != nil {
		require.True(t, storage.IsNotFoundError(err), "unexpected error: %v", err)
	} else {
		assert.Nil(t, key, "a revoked key must be taken out of service")
	}
}

// Clients authenticate at the model endpoint they call, so its keys are synced and a Model's are not.
func TestAPIKeyBulkSync_IncludesEndpointsButNotModels(t *testing.T) {
	assert.True(t, isAPIKeyBulkSyncKind(models.KindModelEndpoint))
	assert.False(t, isAPIKeyBulkSyncKind(models.KindModel))
	assert.False(t, onPremSupportedAPIKeyKinds[models.KindModelEndpoint])

	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(srv.Close)
	svc := utils.NewAPIUtilsService(utils.PlatformAPIConfig{BaseURL: srv.URL, Token: modelEvtToken},
		srv.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	_, err := svc.FetchAPIKeysByKind(models.KindModelEndpoint, "")
	require.NoError(t, err)
	assert.Equal(t, "/model-endpoints/api-keys", gotPath)
}

// --- dispatch and full sync ---------------------------------------------------

func TestHandleMessage_DispatchesModelEvents(t *testing.T) {
	h := newModelEventsHarness(t)
	h.serve("/model-endpoints/"+modelEvtEndpointID,
		modelEvtZip(t, "partners.yaml", modelEvtEndpointYAML("partners", "/partners/v1")))
	raw, err := json.Marshal(map[string]any{
		"type": "modelendpoint.deployed",
		"payload": map[string]any{
			"endpointId": modelEvtEndpointID, "deploymentId": "ep-dep-1", "performedAt": time.Now().UTC(),
		},
		"timestamp": time.Now().Format(time.RFC3339), "correlationId": "corr-dispatch",
	})
	require.NoError(t, err)
	h.client.handleMessage(websocket.TextMessage, raw)
	ack := h.nextAck(t)
	assert.Equal(t, "modelendpoint", ack.ResourceType)
	assert.Equal(t, "success", ack.Status)
}

func modelEvtBatch(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}))
		_, err := tw.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

// A full sync deploys model endpoints before the Models naming them, whatever
// order the control plane lists them in, under the control plane's ids.
func TestProcessSyncFetches_DeploysModelEndpointsThenModels(t *testing.T) {
	h := newModelEventsHarness(t)
	h.mu.Lock()
	h.batch = modelEvtBatch(t, map[string]string{
		"model-dep/gpt.yaml":         modelEvtModelYAML("partners"),
		"endpoint-dep/partners.yaml": modelEvtEndpointYAML("partners", "/partners/v1"),
	})
	h.mu.Unlock()
	h.client.config.SyncBatchSize = 1 // one artifact per batch, so the order is observable

	now := time.Now().UTC().Truncate(time.Millisecond)
	h.client.processSyncFetches([]models.ControlPlaneDeployment{
		{ArtifactID: modelEvtModelID, DeploymentID: "model-dep", Kind: models.KindModel, State: "deployed", DeployedAt: now},
		{ArtifactID: modelEvtEndpointID, DeploymentID: "endpoint-dep", Kind: models.KindModelEndpoint, State: "deployed", DeployedAt: now},
	}, modelEvtGatewayID)

	endpoint, err := h.db.GetConfig(modelEvtEndpointID)
	require.NoError(t, err)
	assert.Equal(t, models.KindModelEndpoint, endpoint.Kind)
	assert.Equal(t, models.OriginControlPlane, endpoint.Origin)
	model, err := h.db.GetConfig(modelEvtModelID)
	require.NoError(t, err, "the Model deploys once its endpoint is on the gateway")
	assert.Equal(t, models.KindModel, model.Kind)
	assert.Equal(t, models.OriginControlPlane, model.Origin)
	assert.Equal(t, "model-dep", model.DeploymentID)

	// Both are control-plane configs the next diff accounts for.
	local, err := h.db.GetAllConfigsByOrigin(models.OriginControlPlane)
	require.NoError(t, err)
	diff := computeSyncDiff([]models.ControlPlaneDeployment{
		{ArtifactID: modelEvtModelID, DeploymentID: "model-dep", Kind: models.KindModel, State: "deployed", DeployedAt: now},
		{ArtifactID: modelEvtEndpointID, DeploymentID: "endpoint-dep", Kind: models.KindModelEndpoint, State: "deployed", DeployedAt: now},
	}, local)
	assert.Empty(t, diff.toFetch)
	assert.Empty(t, diff.toUpdateStatus)
	assert.Empty(t, diff.toDelete)
}

// Orphans are deleted Models first, so the endpoint they name can go too.
func TestProcessSyncDeletions_DeletesModelsBeforeEndpoints(t *testing.T) {
	h := newModelEventsHarness(t)
	h.deployEndpoint(t)
	require.Equal(t, "success", h.deployModel(t, "partners", "dep-1", time.Now().UTC()).Status)

	h.client.processSyncDeletions([]string{modelEvtEndpointID, modelEvtModelID}, modelEvtGatewayID)

	_, err := h.db.GetConfig(modelEvtModelID)
	assert.True(t, storage.IsNotFoundError(err))
	_, err = h.db.GetConfig(modelEvtEndpointID)
	assert.True(t, storage.IsNotFoundError(err))
}

func TestSyncEventType_ModelKinds(t *testing.T) {
	assert.Equal(t, eventhub.EventTypeModel, syncEventType(models.KindModel))
	assert.Equal(t, eventhub.EventTypeModelEndpoint, syncEventType(models.KindModelEndpoint))
}

// modelAckFailureCode tells an access-control refusal from the gateway's other
// refusals and from its own faults.
func TestModelAckFailureCode(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"none", nil, ""},
		{"route access denied", fmt.Errorf("%w: %w", utils.ErrModelRouteAccessDenied,
			fmt.Errorf("%w: 1 error(s)", utils.ErrModelValidation)), ackCodeModelRouteAccessDenied},
		{"other validation", fmt.Errorf("%w: 1 error(s)", utils.ErrModelValidation), ackCodeModelValidationFailed},
		{"duplicate model name", fmt.Errorf("%w: %w: Model 'a' already serves model name 'gpt'", utils.ErrModelValidation,
			storage.ErrConflict), ackCodeModelValidationFailed},
		{"gateway fault", errors.New("database is down"), ackCodeGatewayProcessingError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, modelAckFailureCode(tc.err))
		})
	}
}
