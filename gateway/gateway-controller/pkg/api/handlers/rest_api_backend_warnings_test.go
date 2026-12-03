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
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/clientca"
)

// The Backend warnings read upstream.main.ref after rendering, as the translator does: a
// template that renders to an existing Backend's name is looked up under that name.
func TestRestAPI_BackendWarningsReadTheRenderedUpstreamRef(t *testing.T) {
	allowTemplateEnv(t, "BACKEND_WARNINGS_TEST_NAME")
	t.Setenv("BACKEND_WARNINGS_TEST_NAME", "orders-eu")

	server := createTestAPIServer()
	attachTestEventHub(server, &mockEventHub{}, "test-gateway")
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
	assert.Equal(t, []string{"orders-eu"}, seen)
}
