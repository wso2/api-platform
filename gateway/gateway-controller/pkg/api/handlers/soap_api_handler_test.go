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
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonmodels "github.com/wso2/api-platform/common/models"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/audit"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// A SOAP API create or update body larger than maxSoapAPIRequestBodyBytes is refused with 413
// before it is read, and the message does not state the limit.
func TestSoapAPIHandlers_RefuseOversizedBodies(t *testing.T) {
	server := createTestAPIServer()
	big := bytes.Repeat([]byte("a"), maxSoapAPIRequestBodyBytes+1)

	w, r := createTestContextWithHeader("POST", "/soap-apis", big, map[string]string{"Content-Type": "application/yaml"})
	server.CreateSoapAPI(w, r)
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	assert.NotContains(t, w.Body.String(), "1048576")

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

// Only the plan names are rendered for the plan check: a template elsewhere in the spec that no
// longer renders (a deleted secret) does not fail the subscription, with or without plans.
func TestCreateSubscription_UnrelatedBrokenTemplateDoesNotFailThePlanCheck(t *testing.T) {
	server, _ := newSubscriptionTestServer(t)
	broken := func(id, handle string, plans []string) *models.StoredConfig {
		cfg := seedSoapAPI(t, server, id, handle, plans)
		soap := cfg.Configuration.(api.SoapAPI)
		params := map[string]interface{}{"header": `{{ nosuchfunc }}`}
		soap.Spec.Policies = &[]api.Policy{{Name: "set-headers", Version: "v1", Params: &params}}
		cfg.Configuration, cfg.SourceConfiguration = soap, soap
		require.NoError(t, server.db.UpdateConfig(cfg))
		return cfg
	}
	seedNamedSubscriptionPlan(t, server, "plan-gold-x", "Gold", models.SubscriptionPlanStatusActive)

	noPlans := broken("0199a1b2-0000-7000-8000-00000000d020", "soap-broken-a", nil)
	code, _ := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{ApiId: noPlans.UUID, SubscriptionToken: "tok-a"})
	assert.Equal(t, http.StatusCreated, code, "no plan list")

	gold := broken("0199a1b2-0000-7000-8000-00000000d021", "soap-broken-b", []string{"Gold"})
	code, _ = createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{
		ApiId: gold.UUID, SubscriptionToken: "tok-b", SubscriptionPlanId: api.Ptr("plan-gold-x")})
	assert.Equal(t, http.StatusCreated, code, "an enabled plan")
}

// Deleting a SOAP API records the deletion in the audit log under the soap_api resource type,
// with the authenticated user; a handle that does not exist records nothing.
func TestDeleteSoapAPI_IsAudited(t *testing.T) {
	server, _ := newSubscriptionTestServer(t)
	auditPath := filepath.Join(t.TempDir(), "audit.log")
	auditService, err := audit.NewAuditService("test-gateway", config.AuditConfig{
		Enabled: true,
		Outputs: []string{config.AuditOutputFile},
		File:    config.AuditFileConfig{Path: auditPath},
	}, server.logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = auditService.Close(context.Background()) })
	server.SetAuditService(auditService)
	asAlice := func(r *http.Request) *http.Request {
		return withAuthContext(r, commonmodels.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	}
	seedSoapAPI(t, server, "0199a1b2-0000-7000-8000-00000000d030", "soap-audit", nil)

	w, r := createTestContext("DELETE", "/soap-apis/soap-missing", nil)
	server.DeleteSoapAPI(w, asAlice(r), "soap-missing")
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	w, r = createTestContext("DELETE", "/soap-apis/soap-audit", nil)
	server.DeleteSoapAPI(w, asAlice(r), "soap-audit")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	assert.Equal(t, [][]string{
		{"DELETE", "soap-audit", "soap_api", audit.OutcomeSucceeded, "alice"},
	}, planAuditRows(t, auditPath))
}
