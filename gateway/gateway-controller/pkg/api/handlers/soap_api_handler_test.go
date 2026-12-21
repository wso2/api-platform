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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonconstants "github.com/wso2/api-platform/common/constants"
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

// A caller who neither created a SOAP API key nor holds the admin role is refused with 403,
// not 500, on update, regenerate and revoke; the creator still succeeds (positive control).
// A body naming a different key than the path is an invalid request (400).
func TestSoapAPIKeyHandlers_MapOwnershipAndNameErrors(t *testing.T) {
	server, _ := newSubscriptionTestServer(t)
	seedSoapAPI(t, server, "0199a1b2-0000-7000-8000-00000000d040", "soap-keys", nil)
	as := func(r *http.Request, user string) *http.Request {
		return withAuthContext(r, commonmodels.AuthContext{UserID: user, Roles: []string{"consumer"}})
	}
	jsonHdr := map[string]string{"Content-Type": "application/json"}
	const keyValue = "external-key-123456789012345678901234567890123456"

	body := createTestAPIKeyRequestBody(t, "key-one", "Key One", keyValue)
	w, r := createTestContextWithHeader("POST", "/soap-apis/soap-keys/api-keys", body, jsonHdr)
	server.CreateSoapAPIKey(w, as(r, "alice"), "soap-keys")
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	update := []byte(`{"apiKey": "` + keyValue + `-rotated"}`)
	w, r = createTestContextWithHeader("PUT", "/soap-apis/soap-keys/api-keys/key-one", update, jsonHdr)
	server.UpdateSoapAPIKey(w, as(r, "bob"), "soap-keys", "key-one")
	assert.Equal(t, http.StatusForbidden, w.Code, "update by another user: %s", w.Body.String())

	w, r = createTestContextWithHeader("POST", "/soap-apis/soap-keys/api-keys/key-one/regenerate", []byte(`{}`), jsonHdr)
	server.RegenerateSoapAPIKey(w, as(r, "bob"), "soap-keys", "key-one")
	assert.Equal(t, http.StatusForbidden, w.Code, "regenerate by another user: %s", w.Body.String())

	w, r = createTestContext("DELETE", "/soap-apis/soap-keys/api-keys/key-one", nil)
	server.RevokeSoapAPIKey(w, as(r, "bob"), "soap-keys", "key-one")
	assert.Equal(t, http.StatusForbidden, w.Code, "revoke by another user: %s", w.Body.String())
	assert.NotContains(t, w.Body.String(), "alice", "the refusal must not name the key's creator")

	mismatch := []byte(`{"name": "key-two", "apiKey": "` + keyValue + `-rotated"}`)
	w, r = createTestContextWithHeader("PUT", "/soap-apis/soap-keys/api-keys/key-one", mismatch, jsonHdr)
	server.UpdateSoapAPIKey(w, as(r, "alice"), "soap-keys", "key-one")
	assert.Equal(t, http.StatusBadRequest, w.Code, "name mismatch: %s", w.Body.String())

	w, r = createTestContextWithHeader("PUT", "/soap-apis/soap-keys/api-keys/key-one", update, jsonHdr)
	server.UpdateSoapAPIKey(w, as(r, "alice"), "soap-keys", "key-one")
	assert.Equal(t, http.StatusOK, w.Code, "update by the creator: %s", w.Body.String())

	w, r = createTestContext("DELETE", "/soap-apis/soap-keys/api-keys/key-one", nil)
	server.RevokeSoapAPIKey(w, as(r, "alice"), "soap-keys", "key-one")
	assert.Equal(t, http.StatusOK, w.Code, "revoke by the creator: %s", w.Body.String())
}

// A SOAP API-key body larger than maxSoapAPIKeyRequestBodyBytes is refused with 413 on create,
// update and regenerate, before it is read, and the message does not state the limit. A key
// value outside the configured length is a client error (400), not a server error.
func TestSoapAPIKeyHandlers_RefuseOversizedBodiesAndInvalidKeys(t *testing.T) {
	server, _ := newSubscriptionTestServer(t)
	seedSoapAPI(t, server, "0199a1b2-0000-7000-8000-00000000d041", "soap-limits", nil)
	as := func(r *http.Request) *http.Request {
		return withAuthContext(r, commonmodels.AuthContext{UserID: "alice", Roles: []string{"consumer"}})
	}
	jsonHdr := map[string]string{"Content-Type": "application/json"}
	big := append([]byte(`{"name":"`), bytes.Repeat([]byte("a"), maxSoapAPIKeyRequestBodyBytes)...)

	w, r := createTestContextWithHeader("POST", "/soap-apis/soap-limits/api-keys", big, jsonHdr)
	server.CreateSoapAPIKey(w, as(r), "soap-limits")
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	assert.NotContains(t, w.Body.String(), "65536")

	w, r = createTestContextWithHeader("PUT", "/soap-apis/soap-limits/api-keys/k", big, jsonHdr)
	server.UpdateSoapAPIKey(w, as(r), "soap-limits", "k")
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)

	w, r = createTestContextWithHeader("POST", "/soap-apis/soap-limits/api-keys/k/regenerate", big, jsonHdr)
	server.RegenerateSoapAPIKey(w, as(r), "soap-limits", "k")
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)

	tooLong := createTestAPIKeyRequestBody(t, "key-long", "Key Long", strings.Repeat("k", 4096))
	w, r = createTestContextWithHeader("POST", "/soap-apis/soap-limits/api-keys", tooLong, jsonHdr)
	server.CreateSoapAPIKey(w, as(r), "soap-limits")
	assert.Equal(t, http.StatusBadRequest, w.Code, "a key value that is too long: %s", w.Body.String())

	ok := createTestAPIKeyRequestBody(t, "key-ok", "Key OK", "external-key-123456789012345678901234567890123456")
	w, r = createTestContextWithHeader("POST", "/soap-apis/soap-limits/api-keys", ok, jsonHdr)
	server.CreateSoapAPIKey(w, as(r), "soap-limits")
	assert.Equal(t, http.StatusCreated, w.Code, "positive control: %s", w.Body.String())
}

// An artifact-id annotation that is not a UUID is a client error (400), not a server error.
func TestCreateSoapAPI_InvalidArtifactIDAnnotationIsABadRequest(t *testing.T) {
	assert.True(t, isSoapAPICreateBadRequest(fmt.Errorf("invalid %s annotation: %w",
		commonconstants.AnnotationArtifactID, errors.New("not a UUID"))))
	assert.False(t, isSoapAPICreateBadRequest(errors.New("failed to save configuration: disk full")),
		"a storage failure stays a server error")
}

// soapAPIUpdateBody is a valid update for the SOAP API seedSoapAPI stores under handle.
func soapAPIUpdateBody(handle string) []byte {
	return []byte(`apiVersion: gateway.api-platform.wso2.com/v1alpha1
kind: SoapApi
metadata:
  name: ` + handle + `
spec:
  displayName: ` + handle + `
  version: v1.0
  context: /` + handle + `
  upstream:
    main:
      url: http://backend-updated:8080/ws
`)
}

// An update reports the creation time storage keeps, so the PUT response agrees with the
// next GET instead of showing the time of the update.
func TestUpdateSoapAPI_KeepsTheStoredCreationTime(t *testing.T) {
	server := createTestAPIServer()
	cfg := seedSoapAPI(t, server, "0199a1b2-0000-7000-8000-00000000d050", "soap-created", nil)
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	deployed := created.Add(time.Minute)
	cfg.CreatedAt, cfg.UpdatedAt, cfg.DeployedAt = created, created, &deployed
	require.NoError(t, server.db.UpdateConfig(cfg))

	w, r := createTestContextWithHeader("PUT", "/soap-apis/soap-created", soapAPIUpdateBody("soap-created"),
		map[string]string{"Content-Type": "application/yaml"})
	server.UpdateSoapAPI(w, r, "soap-created")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Status struct {
			CreatedAt time.Time `json:"createdAt"`
			UpdatedAt time.Time `json:"updatedAt"`
		} `json:"status"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.True(t, resp.Status.CreatedAt.Equal(created), "createdAt = %s, want %s", resp.Status.CreatedAt, created)
	assert.True(t, resp.Status.UpdatedAt.After(created), "updatedAt still moves with the update")
}

// An update that loses to a concurrent one (storage already holds a newer deployment, so
// nothing is written) is reported as a conflict, not as an applied 200.
func TestUpdateSoapAPI_StaleUpdateIsAConflict(t *testing.T) {
	server := createTestAPIServer()
	cfg := seedSoapAPI(t, server, "0199a1b2-0000-7000-8000-00000000d051", "soap-stale", nil)
	newer := time.Now().Add(time.Hour)
	cfg.DeployedAt = &newer
	require.NoError(t, server.db.UpdateConfig(cfg))

	w, r := createTestContextWithHeader("PUT", "/soap-apis/soap-stale", soapAPIUpdateBody("soap-stale"),
		map[string]string{"Content-Type": "application/yaml"})
	server.UpdateSoapAPI(w, r, "soap-stale")
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	stored, err := server.db.GetConfig(cfg.UUID)
	require.NoError(t, err)
	soap := stored.Configuration.(api.SoapAPI)
	assert.Equal(t, "http://backend:8080/ws", *soap.Spec.Upstream.Main.Url, "the newer configuration is kept")
}
