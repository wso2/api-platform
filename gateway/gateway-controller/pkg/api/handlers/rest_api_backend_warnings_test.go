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

package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/clientca"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
)

// The Backend check and warnings read upstream.main.ref after rendering, as the translator does:
// a template that renders to an existing Backend's name is looked up under that name.
func TestRestAPI_BackendWarningsReadTheRenderedUpstreamRef(t *testing.T) {
	allowTemplateEnv(t, "BACKEND_WARNINGS_TEST_NAME")
	t.Setenv("BACKEND_WARNINGS_TEST_NAME", "orders-eu")

	server := createTestAPIServer()
	attachTestEventHub(server, &mockEventHub{}, "test-gateway")
	var looked []string
	server.validator.(*config.APIValidator).SetBackendLookup(func(name string) (bool, error) {
		looked = append(looked, name)
		return name == "orders-eu", nil
	})
	var seen []string
	server.RestAPIHandler.backendWarnings = func(spec api.APIConfigData) []clientca.Warning {
		if spec.Upstream.Main.Ref != nil {
			seen = append(seen, *spec.Upstream.Main.Ref)
		}
		return nil
	}

	var cfg api.RestAPI
	require.NoError(t, json.Unmarshal(createTestRestAPIRequestBody(t, "orders", "orders", "v1.0.0", "/orders"), &cfg))
	ref := `{{ env "BACKEND_WARNINGS_TEST_NAME" }}`
	cfg.Spec.Upstream.Main = api.Upstream{Ref: &ref}
	body, err := json.Marshal(cfg)
	require.NoError(t, err)

	w, r := createTestContextWithHeader("POST", "/rest-apis", body, map[string]string{"Content-Type": "application/json"})
	server.CreateRestAPI(w, r)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, []string{"orders-eu"}, looked)
	assert.Equal(t, []string{"orders-eu"}, seen)
}

// An API whose upstream.main.ref names neither one of its upstream definitions nor an existing
// Backend is refused with 400, as a ref to an unknown upstream definition always was.
func TestRestAPI_UpstreamRefToMissingBackendIsRefused(t *testing.T) {
	server := createTestAPIServer()
	attachTestEventHub(server, &mockEventHub{}, "test-gateway")
	server.validator.(*config.APIValidator).SetBackendLookup(func(string) (bool, error) { return false, nil })

	var cfg api.RestAPI
	require.NoError(t, json.Unmarshal(createTestRestAPIRequestBody(t, "orders", "orders", "v1.0.0", "/orders"), &cfg))
	cfg.Spec.Upstream.Main = api.Upstream{Ref: api.Ptr("orders-eu")}
	body, err := json.Marshal(cfg)
	require.NoError(t, err)

	w, r := createTestContextWithHeader("POST", "/rest-apis", body, map[string]string{"Content-Type": "application/json"})
	server.CreateRestAPI(w, r)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "spec.upstream.main.ref")
	assert.Contains(t, w.Body.String(), "no Backend named 'orders-eu' exists")
}
