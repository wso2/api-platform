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

package utils

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

func soapRouteYAML(name, context, extraSpec string) []byte {
	return []byte(fmt.Sprintf(`apiVersion: gateway.api-platform.wso2.com/v1
kind: SoapApi
metadata:
  name: %s
spec:
  displayName: %s
  version: v1.0
  context: %s
  upstream:
    main:
      url: http://backend:8080/ws
%s`, name, name, context, extraSpec))
}

func restRouteYAML(name, context, method, path string) []byte {
	return []byte(fmt.Sprintf(`apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: %s
spec:
  displayName: %s
  version: v1.0
  context: %s
  upstream:
    main:
      url: http://backend:8080
  operations:
    - method: %s
      path: %s
`, name, name, context, method, path))
}

type routeCheckHarness struct {
	t       *testing.T
	service *APIDeploymentService
}

func routeCheckRouterConfig() *config.RouterConfig {
	return &config.RouterConfig{VHosts: config.VHostsConfig{
		Main:    config.VHostEntry{Default: "gw.example.com"},
		Sandbox: config.VHostEntry{Default: "sandbox.example.com"},
	}}
}

func newRouteCheckHarness(t *testing.T) *routeCheckHarness {
	return newRouteCheckHarnessWithDB(t, newTestMockDB())
}

func newRouteCheckHarnessWithDB(t *testing.T, db storage.Storage) *routeCheckHarness {
	return &routeCheckHarness{t: t, service: newTestAPIDeploymentService(
		storage.NewConfigStore(), db, nil, config.NewAPIValidator(), routeCheckRouterConfig())}
}

func (h *routeCheckHarness) deploy(kind string, body []byte, apiID string, state models.DesiredState) (*APIDeploymentResult, error) {
	return h.service.DeployAPIConfiguration(APIDeploymentParams{
		APIID:         apiID,
		Data:          body,
		ContentType:   "application/yaml",
		Kind:          kind,
		Origin:        models.OriginGatewayAPI,
		DesiredState:  state,
		CorrelationID: "test-corr",
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// Two SoapApis with distinct handles and names on the same context and vhost would publish
// the same route keys, so the second is refused; on another vhost it is not.
func TestCheckSoapAPIRoutes_RefusesASecondSoapAPIOnTheSameRoutes(t *testing.T) {
	h := newRouteCheckHarness(t)
	first, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), "", "")
	require.NoError(t, err)

	_, err = h.deploy(models.KindSoapApi, soapRouteYAML("calc-b", "/calc", ""), "", "")
	require.Error(t, err)
	assert.True(t, storage.IsConflictError(err), "expected a conflict, got %v", err)
	assert.Contains(t, err.Error(), "calc-a")

	// Positive controls: another vhost, and an update of the first API itself.
	_, err = h.deploy(models.KindSoapApi, soapRouteYAML("calc-c", "/calc", "  vhosts:\n    main: other.example.com\n"), "", "")
	require.NoError(t, err)
	_, err = h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), first.StoredConfig.UUID, "")
	require.NoError(t, err)
}

// An undeployed SoapApi publishes no routes, so neither side of the check counts it.
func TestCheckSoapAPIRoutes_IgnoresUndeployedAPIs(t *testing.T) {
	h := newRouteCheckHarness(t)
	_, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), "", models.StateUndeployed)
	require.NoError(t, err)
	second, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-b", "/calc", ""), "", "")
	require.NoError(t, err)
	assert.Equal(t, models.StateDeployed, second.StoredConfig.DesiredState)
}

// A sandbox that resolves to the main vhost is refused before it is stored, rather than
// stored as deployed with no routes.
func TestCheckSoapAPIRoutes_RefusesASandboxOnTheMainVhost(t *testing.T) {
	h := newRouteCheckHarness(t)
	sandbox := "    sandbox:\n      url: http://sandbox:8080/ws\n  vhosts:\n    main: soap.example.com\n    sandbox: soap.example.com\n"
	body := soapRouteYAML("calc-sb", "/calc", "")
	body = append(body[:len(body)], []byte(sandbox)...)

	_, err := h.deploy(models.KindSoapApi, body, "", "")
	var listErr *ValidationErrorListError
	require.True(t, errors.As(err, &listErr), "expected a validation error, got %v", err)
	require.Len(t, listErr.Errors, 1)
	assert.Equal(t, "spec.vhosts.sandbox", listErr.Errors[0].Field)

	// Positive control: distinct vhosts deploy.
	ok := soapRouteYAML("calc-sb2", "/calc2", "")
	ok = append(ok, []byte("    sandbox:\n      url: http://sandbox:8080/ws\n")...)
	_, err = h.deploy(models.KindSoapApi, ok, "", "")
	require.NoError(t, err)
}

// A RestApi with a wildcard POST operation on a SoapApi's context and vhost publishes one of
// its route keys: whichever is deployed second is refused. A RestApi on another path is not.
func TestCheckSoapAPIRoutes_RefusesCollisionsWithRestAPIs(t *testing.T) {
	t.Run("SoapApi after RestApi", func(t *testing.T) {
		h := newRouteCheckHarness(t)
		_, err := h.deploy(models.KindRestApi, restRouteYAML("rest-calc", "/calc", "POST", "/*"), "", "")
		require.NoError(t, err)
		_, err = h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), "", "")
		require.Error(t, err)
		assert.True(t, storage.IsConflictError(err), "expected a conflict, got %v", err)
	})
	t.Run("RestApi after SoapApi", func(t *testing.T) {
		h := newRouteCheckHarness(t)
		_, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), "", "")
		require.NoError(t, err)
		_, err = h.deploy(models.KindRestApi, restRouteYAML("rest-calc", "/calc", "POST", "/*"), "", "")
		require.Error(t, err)
		assert.True(t, storage.IsConflictError(err), "expected a conflict, got %v", err)

		// Positive control: a REST operation that is not the wildcard route deploys.
		_, err = h.deploy(models.KindRestApi, restRouteYAML("rest-calc-2", "/calc", "POST", "/add"), "", "")
		require.NoError(t, err)
	})
}

// An undeployed SoapApi publishes no routes, but it is still transformed at startup, which
// refuses a sandbox on the main vhost; so that is refused in either state.
func TestCheckSoapAPIRoutes_RefusesASandboxOnTheMainVhostWhenUndeployed(t *testing.T) {
	h := newRouteCheckHarness(t)
	body := append(soapRouteYAML("calc-sb", "/calc", ""),
		[]byte("    sandbox:\n      url: http://sandbox:8080/ws\n  vhosts:\n    main: soap.example.com\n    sandbox: soap.example.com\n")...)

	_, err := h.deploy(models.KindSoapApi, body, "", models.StateUndeployed)
	var listErr *ValidationErrorListError
	require.True(t, errors.As(err, &listErr), "expected a validation error, got %v", err)
	assert.Equal(t, "spec.vhosts.sandbox", listErr.Errors[0].Field)
}

// Routes are compared as they are published, rendered: a stored SoapApi whose context is a
// template that renders to /calc collides with a new one whose context is /calc.
// Real storage, which keeps only the source configuration: that is where the template stays.
func TestCheckSoapAPIRoutes_ComparesRenderedRoutes(t *testing.T) {
	h := newRouteCheckHarnessWithDB(t, newSQLiteRouteDB(t))
	_, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-tpl", `'{{ lower "/CALC" }}'`, ""), "", "")
	require.NoError(t, err)

	_, err = h.deploy(models.KindSoapApi, soapRouteYAML("calc-lit", "/calc", ""), "", "")
	require.Error(t, err)
	assert.True(t, storage.IsConflictError(err), "expected a conflict, got %v", err)
}

// Routes another kind publishes are worked out by the registered ArtifactRouteKeysFunc: an
// LLM provider in allow-all mode publishes catch-all routes a SoapApi on its context shares.
func TestCheckSoapAPIRoutes_UsesTheArtifactRouteKeysOfOtherKinds(t *testing.T) {
	db := newTestMockDB()
	provider := &models.StoredConfig{
		UUID: "0199a1b2-0000-7000-8000-00000000e001", Kind: models.KindLlmProvider, Handle: "openai",
		DisplayName: "openai", Version: "v1.0", DesiredState: models.StateDeployed, Origin: models.OriginGatewayAPI,
	}
	require.NoError(t, db.SaveConfig(provider))
	SetArtifactRouteKeys(func(cfg *models.StoredConfig, _ bool) (map[string]bool, error) {
		if cfg.Kind == models.KindLlmProvider {
			return map[string]bool{"POST|/calc/*|gw.example.com": true, "GET|/calc/*|gw.example.com": true}, nil
		}
		return nil, nil
	})
	t.Cleanup(func() { SetArtifactRouteKeys(nil) })
	h := newRouteCheckHarnessWithDB(t, db)

	_, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), "", "")
	require.Error(t, err)
	assert.True(t, storage.IsConflictError(err), "expected a conflict, got %v", err)
	assert.Contains(t, err.Error(), "openai")

	// Positive control: another context does not collide with the provider.
	_, err = h.deploy(models.KindSoapApi, soapRouteYAML("calc-b", "/other", ""), "", "")
	require.NoError(t, err)
}

// The check and the write it guards happen under the route lock, so of two colliding
// deployments made at the same moment exactly one is stored.
func TestCheckSoapAPIRoutes_ConcurrentDeploymentsClaimARouteOnce(t *testing.T) {
	db := newSQLiteRouteDB(t)
	h := newRouteCheckHarnessWithDB(t, db)

	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = h.deploy(models.KindSoapApi, soapRouteYAML(fmt.Sprintf("calc-%d", i), "/calc", ""), "", "")
		}(i)
	}
	wg.Wait()

	stored := 0
	for _, err := range errs {
		if err == nil {
			stored++
			continue
		}
		assert.True(t, storage.IsConflictError(err), "expected a conflict, got %v", err)
	}
	assert.Equal(t, 1, stored)
	all, err := db.GetAllConfigsByKind(models.KindSoapApi)
	require.NoError(t, err)
	assert.Len(t, all, 1)
}

// newSQLiteRouteDB is a real SQLite store, for checks that depend on what storage keeps.
func newSQLiteRouteDB(t *testing.T) storage.Storage {
	t.Helper()
	metrics.Init()
	db, err := storage.NewStorage(storage.BackendConfig{
		Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "routes.db"), GatewayID: "test-gateway",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func (h *routeCheckHarness) deployParams(p APIDeploymentParams) (*APIDeploymentResult, error) {
	p.ContentType = "application/yaml"
	p.Origin = models.OriginGatewayAPI
	p.CorrelationID = "test-corr"
	p.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	return h.service.DeployAPIConfiguration(p)
}

func withArtifactID(body []byte, id string) []byte {
	return []byte(strings.Replace(string(body), "metadata:\n", "metadata:\n  annotations:\n    gateway.api-platform.wso2.com/artifact-id: "+id+"\n", 1))
}

// A create never overwrites. An artifact-id annotation naming a stored SoapApi is refused when
// the caller asks for create-only, and one naming an artifact of another kind is refused on
// every path, since saving it would retype that artifact.
func TestDeployAPIConfiguration_IDOwnership(t *testing.T) {
	h := newRouteCheckHarness(t)
	soap, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), "", "")
	require.NoError(t, err)
	rest, err := h.deploy(models.KindRestApi, restRouteYAML("rest-a", "/rest", "GET", "/items"), "", "")
	require.NoError(t, err)

	_, err = h.deployParams(APIDeploymentParams{Kind: models.KindSoapApi, CreateOnly: true,
		Data: withArtifactID(soapRouteYAML("calc-a", "/calc", ""), soap.StoredConfig.UUID)})
	require.Error(t, err)
	assert.True(t, storage.IsConflictError(err), "create-only over a stored SoapApi: %v", err)

	_, err = h.deployParams(APIDeploymentParams{Kind: models.KindSoapApi,
		Data: withArtifactID(soapRouteYAML("calc-b", "/calc-b", ""), rest.StoredConfig.UUID)})
	require.Error(t, err)
	assert.True(t, storage.IsConflictError(err), "a RestApi's ID: %v", err)
	stillRest, err := h.service.db.GetConfig(rest.StoredConfig.UUID)
	require.NoError(t, err)
	assert.Equal(t, models.KindRestApi, stillRest.Kind)

	// Positive controls: an update of the stored SoapApi by its own ID, and a create-only
	// deployment with a fresh ID.
	_, err = h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), soap.StoredConfig.UUID, "")
	require.NoError(t, err)
	_, err = h.deployParams(APIDeploymentParams{Kind: models.KindSoapApi, CreateOnly: true, Data: soapRouteYAML("calc-c", "/calc-c", "")})
	require.NoError(t, err)
}

// A SoapApi body with a field the kind does not define is refused rather than the field being
// dropped: a misspelt deploymentState would otherwise publish routes it meant to withdraw.
func TestDeployAPIConfiguration_RefusesUnknownSoapAPIFields(t *testing.T) {
	h := newRouteCheckHarness(t)
	_, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-typo", "/calc", "  deploymentSate: undeployed\n"), "", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deploymentSate")

	// Free-form policy params stay open.
	_, err = h.deploy(models.KindSoapApi, soapRouteYAML("calc-ok", "/calc", "  policies:\n    - name: set-headers\n      version: v1\n      params:\n        anything: goes\n"), "", "")
	if err != nil {
		assert.NotContains(t, err.Error(), "unknown field")
	}
}

// A templated deploymentState counts as what it renders to.
func TestDeployAPIConfiguration_ReadsTheRenderedDeploymentState(t *testing.T) {
	h := newRouteCheckHarness(t)
	res, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-tpl-state", "/calc", "  deploymentState: '{{ lower \"UNDEPLOYED\" }}'\n"), "", "")
	require.NoError(t, err)
	assert.Equal(t, models.StateUndeployed, res.StoredConfig.DesiredState)
}

// Envoy compares domains case-insensitively, so a sandbox vhost that differs from the main one
// only in case is the same vhost, and is refused; a SoapApi on a case variant of a deployed
// SoapApi's vhost collides with it.
func TestCheckSoapAPIRoutes_VhostsAreCaseInsensitive(t *testing.T) {
	h := newRouteCheckHarness(t)
	body := append(soapRouteYAML("calc-case", "/calc-case", ""),
		[]byte("    sandbox:\n      url: http://sandbox:8080/ws\n  vhosts:\n    main: soap.example.com\n    sandbox: SOAP.example.com\n")...)
	_, err := h.deploy(models.KindSoapApi, body, "", "")
	var listErr *ValidationErrorListError
	require.True(t, errors.As(err, &listErr), "expected a validation error, got %v", err)

	_, err = h.deploy(models.KindSoapApi, soapRouteYAML("calc-lower", "/calc", "  vhosts:\n    main: soap.example.com\n"), "", "")
	require.NoError(t, err)
	_, err = h.deploy(models.KindSoapApi, soapRouteYAML("calc-upper", "/calc", "  vhosts:\n    main: SOAP.Example.com\n"), "", "")
	require.Error(t, err)
	assert.True(t, storage.IsConflictError(err), "expected a conflict, got %v", err)
}

// A deployed artifact whose routes cannot be worked out refuses the check: what it serves
// cannot be ruled out.
func TestCheckSoapAPIRoutes_RefusesWhenAnotherArtifactsRoutesAreUnknown(t *testing.T) {
	db := newTestMockDB()
	other := &models.StoredConfig{
		UUID: "0199a1b2-0000-7000-8000-00000000f001", Kind: models.KindRestApi, Handle: "unknown-routes",
		DisplayName: "unknown-routes", Version: "v1.0", DesiredState: models.StateDeployed, Origin: models.OriginGatewayAPI,
	}
	require.NoError(t, db.SaveConfig(other))
	SetArtifactRouteKeys(func(cfg *models.StoredConfig, _ bool) (map[string]bool, error) {
		if cfg.Handle == "unknown-routes" {
			return nil, errors.New("secret not found")
		}
		return nil, nil
	})
	t.Cleanup(func() { SetArtifactRouteKeys(nil) })
	h := newRouteCheckHarnessWithDB(t, db)

	_, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), "", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be determined")
	assert.NotContains(t, err.Error(), "secret not found", "the reason stays in the log")
}

// The other route-publishing kinds are checked against deployed SoapApis too: an MCP proxy (in
// its RestApi form) on a SoapApi's routes is refused, and one elsewhere is not.
func TestCheckRoutes_OtherKindsAreCheckedAgainstSoapAPIs(t *testing.T) {
	h := newRouteCheckHarness(t)
	_, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), "", "")
	require.NoError(t, err)

	mcpRoutes := func(context string) *models.StoredConfig {
		var rest api.RestAPI
		rest.Spec.Context = context
		rest.Spec.Version = "v1.0"
		rest.Spec.Operations = []api.Operation{{Method: api.Ptr(api.OperationMethod("POST")), Path: api.Ptr("/*")}}
		return &models.StoredConfig{UUID: "mcp-1", Kind: models.KindMcp, Handle: "mcp", Configuration: rest}
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	err = CheckRoutes(h.service.db, routeCheckRouterConfig(), nil, models.KindMcp, mcpRoutes("/calc"), "mcp-1", true, logger)
	require.Error(t, err)
	assert.True(t, storage.IsConflictError(err), "expected a conflict, got %v", err)
	require.NoError(t, CheckRoutes(h.service.db, routeCheckRouterConfig(), nil, models.KindMcp, mcpRoutes("/mcp"), "mcp-1", true, logger))
	// Undeployed, it claims nothing.
	require.NoError(t, CheckRoutes(h.service.db, routeCheckRouterConfig(), nil, models.KindMcp, mcpRoutes("/calc"), "mcp-1", false, logger))
}

// The strict field check uses the same YAML scalar rules as the typed parse: an unquoted number
// in a string-valued field is accepted, and only an unknown key is refused.
func TestDeployAPIConfiguration_StrictCheckAcceptsUnquotedScalars(t *testing.T) {
	h := newRouteCheckHarness(t)
	body := []byte(strings.Replace(string(soapRouteYAML("calc-labels", "/calc-labels", "")),
		"metadata:\n", "metadata:\n  labels:\n    build: 123\n    beta: true\n", 1))
	_, err := h.deploy(models.KindSoapApi, body, "", "")
	require.NoError(t, err)
}

// A stale write that would collide is reported as ErrStaleRouteClaim, not a conflict, so its
// caller completes it as stale without writing it: the upsert's own stale decision can differ,
// or a delete can remove the stored row first and let the upsert insert. A stale write that does
// not collide passes, and a newer write on the same routes is refused as a conflict.
func TestGuardRoutesForUpsert_StaleWritesClaimNoRoutes(t *testing.T) {
	h := newRouteCheckHarness(t)
	_, err := h.deploy(models.KindSoapApi, soapRouteYAML("calc-a", "/calc", ""), "", "")
	require.NoError(t, err)

	now := time.Now().Truncate(time.Millisecond)
	older, newer := now.Add(-time.Hour), now.Add(time.Hour)
	var rest api.RestAPI
	rest.Spec.Context = "/mcp"
	rest.Spec.Version = "v1.0"
	rest.Spec.Operations = []api.Operation{{Method: api.Ptr(api.OperationMethod("POST")), Path: api.Ptr("/*")}}
	stored := &models.StoredConfig{UUID: "0199a1b2-0000-7000-8000-00000000f101", Kind: models.KindMcp, Handle: "mcp-a",
		DisplayName: "mcp-a", Version: "v1.0", DesiredState: models.StateDeployed, Origin: models.OriginControlPlane,
		Configuration: rest, DeployedAt: &now}
	require.NoError(t, h.service.db.SaveConfig(stored))

	// The stale candidate moves back onto the SoapApi's routes.
	moved := rest
	moved.Spec.Context = "/calc"
	candidate := *stored
	candidate.Configuration = moved
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	candidate.DeployedAt = &older
	_, err = GuardRoutesForUpsert(h.service.db, routeCheckRouterConfig(), nil, &candidate, logger)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrStaleRouteClaim, "a stale colliding write is completed as stale, never written")

	// Deleting the stored row does not let the stale write through: it is now checked as new.
	require.NoError(t, h.service.db.DeleteConfig(stored.UUID))
	_, err = GuardRoutesForUpsert(h.service.db, routeCheckRouterConfig(), nil, &candidate, logger)
	require.Error(t, err)
	assert.True(t, storage.IsConflictError(err), "with the row gone it is a conflict: %v", err)
	require.NoError(t, h.service.db.SaveConfig(stored))

	elsewhere := candidate
	elsewhere.Configuration = rest
	release, err := GuardRoutesForUpsert(h.service.db, routeCheckRouterConfig(), nil, &elsewhere, logger)
	require.NoError(t, err, "a stale write that does not collide passes")
	release()

	candidate.DeployedAt = &newer
	_, err = GuardRoutesForUpsert(h.service.db, routeCheckRouterConfig(), nil, &candidate, logger)
	require.Error(t, err)
	assert.True(t, storage.IsConflictError(err), "a newer write is checked: %v", err)
}

// Unknown fields are refused inside both upstream entries too, in YAML and JSON bodies; a
// misspelt hostRewrite would otherwise be dropped and the default host rewrite applied.
func TestDeployAPIConfiguration_RefusesUnknownUpstreamFields(t *testing.T) {
	h := newRouteCheckHarness(t)
	yamlBody := []byte(strings.Replace(string(soapRouteYAML("calc-up", "/calc-up", "")),
		"      url: http://backend:8080/ws\n", "      url: http://backend:8080/ws\n      hostRewite: manual\n", 1))
	_, err := h.deploy(models.KindSoapApi, yamlBody, "", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hostRewite")

	jsonBody := []byte(`{"apiVersion":"gateway.api-platform.wso2.com/v1","kind":"SoapApi","metadata":{"name":"calc-up-json"},` +
		`"spec":{"displayName":"calc-up-json","version":"v1.0","context":"/calc-up-json","upstream":{` +
		`"main":{"url":"http://backend:8080/ws"},"sandbox":{"url":"http://sandbox:8080/ws","hostRewite":"manual"}}}}`)
	_, err = h.service.DeployAPIConfiguration(APIDeploymentParams{
		Data: jsonBody, ContentType: "application/json", Kind: models.KindSoapApi, Origin: models.OriginGatewayAPI,
		CorrelationID: "test-corr", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hostRewite")

	// Positive control: the correctly spelt field deploys.
	ok := []byte(strings.Replace(string(soapRouteYAML("calc-up-ok", "/calc-up-ok", "")),
		"      url: http://backend:8080/ws\n", "      url: http://backend:8080/ws\n      hostRewrite: manual\n", 1))
	_, err = h.deploy(models.KindSoapApi, ok, "", "")
	require.NoError(t, err)
}
