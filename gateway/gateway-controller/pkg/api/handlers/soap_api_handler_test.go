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
	"bytes"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// A SOAP API create or update body larger than controller.server.max_api_body_bytes is refused
// with 413 before it is read, and the message does not state the limit.
func TestSoapAPIHandlers_RefuseOversizedBodies(t *testing.T) {
	server := createTestAPIServer()
	server.systemConfig.Controller.Server.MaxAPIBodyBytes = 64
	big := bytes.Repeat([]byte("a"), 1024)

	w, r := createTestContextWithHeader("POST", "/soap-apis", big, map[string]string{"Content-Type": "application/yaml"})
	server.CreateSoapAPI(w, r)
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	assert.NotContains(t, w.Body.String(), "64")

	w, r = createTestContextWithHeader("PUT", "/soap-apis/calc", big, map[string]string{"Content-Type": "application/yaml"})
	server.UpdateSoapAPI(w, r, "calc")
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
}

// A subscription plan restriction written as a template is compared as it renders.
func TestCreateSubscription_SoapAPIPlanTemplateIsRendered(t *testing.T) {
	server, _ := newSubscriptionTestServer(t)
	cfg := seedSoapAPI(t, server, "0199a1b2-0000-7000-8000-00000000d010", "soap-tpl-plan", []string{`{{ "Gold" }}`})
	seedNamedSubscriptionPlan(t, server, "plan-gold-tpl", "Gold", models.SubscriptionPlanStatusActive)

	code, _ := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{
		ApiId: cfg.UUID, SubscriptionToken: "soap-tpl-token", SubscriptionPlanId: api.Ptr("plan-gold-tpl")})
	require.Equal(t, http.StatusCreated, code)
}
