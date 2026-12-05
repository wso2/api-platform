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

package utils

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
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

func newRouteCheckHarness(t *testing.T) *routeCheckHarness {
	routerCfg := &config.RouterConfig{VHosts: config.VHostsConfig{
		Main:    config.VHostEntry{Default: "gw.example.com"},
		Sandbox: config.VHostEntry{Default: "sandbox.example.com"},
	}}
	return &routeCheckHarness{t: t, service: newTestAPIDeploymentService(
		storage.NewConfigStore(), newTestMockDB(), nil, config.NewAPIValidator(), routerCfg)}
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
