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
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonmodels "github.com/wso2/api-platform/common/models"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/audit"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/backend"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

func newBackendTestServer(t *testing.T) *APIServer {
	return newBackendTestServerWithValidator(t, nil)
}

// newBackendTestServerWithValidator builds the server with the validator newValidator returns for
// the test database, or the service's default when newValidator is nil.
func newBackendTestServerWithValidator(t *testing.T, newValidator func(storage.Storage) *config.BackendValidator) *APIServer {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	db, err := storage.NewStorage(storage.BackendConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "gw.db"), GatewayID: "gw"}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	es, _ := storage.AsBackendStorage(db)
	store := storage.NewBackendStore()
	syncer := backend.NewSyncer(es, store, nil, backend.NewPublisher(store, nil), logger)
	var validator *config.BackendValidator
	if newValidator != nil {
		validator = newValidator(db)
	}
	s := &APIServer{logger: logger}
	s.SetBackendService(backend.NewService(backend.ServiceConfig{DB: es, Validator: validator, Syncer: syncer, Logger: logger}))
	return s
}

const backendYAML = `apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: tenant-a
spec:
  endpoints:
    - url: http://orders-tenant-a:9080
`

func backendRequest(method, target, body string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/yaml")
	return r
}

func TestBackendHandlers_StatusCodes(t *testing.T) {
	s := newBackendTestServer(t)

	w := httptest.NewRecorder()
	s.CreateBackend(w, backendRequest(http.MethodPost, "/api/management/v1/backends", backendYAML))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.Backend
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	assert.Equal(t, "tenant-a", *created.Status.Id)
	assert.Equal(t, "/api/management/v1/backends/tenant-a", w.Header().Get("Location"))

	w = httptest.NewRecorder()
	s.CreateBackend(w, backendRequest(http.MethodPost, "/backends", backendYAML))
	assert.Equal(t, http.StatusConflict, w.Code)

	w = httptest.NewRecorder()
	s.CreateBackend(w, backendRequest(http.MethodPost, "/backends", strings.Replace(backendYAML, "tenant-a", "Bad_Name", 1)))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	var errResp api.ErrorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
	require.NotNil(t, errResp.Errors)
	assert.Equal(t, "metadata.name", *(*errResp.Errors)[0].Field)

	w = httptest.NewRecorder()
	s.GetBackendById(w, backendRequest(http.MethodGet, "/backends/nope", ""), "nope")
	assert.Equal(t, http.StatusNotFound, w.Code)

	w = httptest.NewRecorder()
	s.ListBackends(w, backendRequest(http.MethodGet, "/backends", ""))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"count":1`)

	w = httptest.NewRecorder()
	s.DeleteBackend(w, backendRequest(http.MethodDelete, "/backends/tenant-a", ""), "tenant-a")
	assert.Equal(t, http.StatusOK, w.Code)
}

func backendWarnings(t *testing.T, body []byte) []string {
	t.Helper()
	var resp api.Backend
	require.NoError(t, json.Unmarshal(body, &resp))
	require.NotNil(t, resp.Status)
	if resp.Status.Warnings == nil {
		return nil
	}
	var out []string
	for _, w := range *resp.Status.Warnings {
		out = append(out, string(*w.Code)+"@"+*w.Field)
	}
	return out
}

func TestBackendHandlers_CreateAndUpdateReturnTLSWarnings(t *testing.T) {
	s := newBackendTestServerWithValidator(t, func(db storage.Storage) *config.BackendValidator {
		return config.NewBackendValidator(config.NewUpstreamTLSValidator(db, false)).
			WithTrustBundleCheck(func() bool { return false })
	})
	httpsYAML := strings.Replace(backendYAML, "http://orders-tenant-a:9080", "https://orders-tenant-a:9443", 1)

	w := httptest.NewRecorder()
	s.CreateBackend(w, backendRequest(http.MethodPost, "/backends", httpsYAML))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, []string{"TLS_NO_TRUST_SOURCE@spec.endpoints"}, backendWarnings(t, w.Body.Bytes()))

	w = httptest.NewRecorder()
	s.UpdateBackend(w, backendRequest(http.MethodPut, "/backends/tenant-a",
		httpsYAML+"  tls:\n    verifyHostName: false\n"), "tenant-a")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{"TLS_VERIFY_HOSTNAME_DISABLED@spec.tls.verifyHostName", "TLS_NO_TRUST_SOURCE@spec.tls"},
		backendWarnings(t, w.Body.Bytes()))

	w = httptest.NewRecorder()
	s.GetBackendById(w, backendRequest(http.MethodGet, "/backends/tenant-a", ""), "tenant-a")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Nil(t, backendWarnings(t, w.Body.Bytes()), "warnings belong to the create and update responses")
}

func TestBackendHandlers_UnavailableWithoutAService(t *testing.T) {
	s := &APIServer{logger: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	w := httptest.NewRecorder()
	s.ListBackends(w, backendRequest(http.MethodGet, "/backends", ""))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// A Backend definition is read through a size bound: an oversized body gets 413 on create and
// update, before anything is parsed or stored.
func TestBackendHandlers_OversizedBodyIs413(t *testing.T) {
	s := newBackendTestServer(t)
	oversized := backendYAML + "# " + strings.Repeat("x", maxBackendRequestBodyBytes) + "\n"

	w := httptest.NewRecorder()
	s.CreateBackend(w, backendRequest(http.MethodPost, "/backends", oversized))
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)

	w = httptest.NewRecorder()
	s.UpdateBackend(w, backendRequest(http.MethodPut, "/backends/tenant-a", oversized), "tenant-a")
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)

	w = httptest.NewRecorder()
	s.GetBackendById(w, backendRequest(http.MethodGet, "/backends/tenant-a", ""), "tenant-a")
	assert.Equal(t, http.StatusNotFound, w.Code, "nothing was stored")
}

// A certificate delete is refused once, with every reference: the deployed APIs' and the global
// Backends' together, so removing everything the 409 lists is enough to delete it.
func TestMergeCertificateConflict_ListsAPIAndBackendReferencesTogether(t *testing.T) {
	field := func(path, msg string) api.ValidationError {
		return api.ValidationError{Field: stringPtr(path), Message: stringPtr(msg)}
	}
	apiErrs := []api.ValidationError{field("spec.upstreamDefinitions[0].tls.trustedCAs[0]", "referenced by API 'orders'")}
	apiConflict := api.ErrorResponse{
		Status:  "error",
		Message: "certificate 'billing-ca' is named by 1 deployed API" + certificateReferencesSuffix,
		Errors:  &apiErrs,
	}
	backendErrs := []api.ValidationError{field("spec.tls.trustedCAs[0]", "referenced by global backend 'billing-eu'")}

	t.Run("neither", func(t *testing.T) {
		_, _, blocked := mergeCertificateConflict("billing-ca", api.ErrorResponse{}, false, nil, nil)
		assert.False(t, blocked)
	})
	t.Run("deployed APIs only", func(t *testing.T) {
		resp, status, blocked := mergeCertificateConflict("billing-ca", apiConflict, true, nil, nil)
		require.True(t, blocked)
		assert.Equal(t, http.StatusConflict, status)
		assert.Equal(t, apiConflict, resp)
	})
	t.Run("global Backends only", func(t *testing.T) {
		resp, status, blocked := mergeCertificateConflict("billing-ca", api.ErrorResponse{}, false, []string{"billing-eu"}, backendErrs)
		require.True(t, blocked)
		assert.Equal(t, http.StatusConflict, status)
		assert.Equal(t, "certificate 'billing-ca' is named by global backends: billing-eu; remove those references first", resp.Message)
		assert.Equal(t, backendErrs, *resp.Errors)
	})
	t.Run("both", func(t *testing.T) {
		resp, status, blocked := mergeCertificateConflict("billing-ca", apiConflict, true, []string{"billing-eu"}, backendErrs)
		require.True(t, blocked)
		assert.Equal(t, http.StatusConflict, status)
		assert.Equal(t, "certificate 'billing-ca' is named by 1 deployed API and global backends: billing-eu; remove those references first", resp.Message)
		require.NotNil(t, resp.Errors)
		assert.Equal(t, append(append([]api.ValidationError(nil), apiErrs...), backendErrs...), *resp.Errors)
	})
}

// A deployed-API check that failed is answered as it is: the Backends are not read, and the
// delete is not allowed.
func TestCertificateDeleteConflict_PassesAFailedAPICheckThrough(t *testing.T) {
	s := newBackendTestServer(t)
	failed := api.ErrorResponse{Status: "error", Message: "Failed to verify certificate references"}
	resp, status, blocked := s.certificateDeleteConflict("billing-ca", false, failed, http.StatusInternalServerError, true)
	require.True(t, blocked)
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Equal(t, failed, resp)

	_, _, blocked = s.certificateDeleteConflict("billing-ca", false, api.ErrorResponse{}, 0, false)
	assert.False(t, blocked, "no API and no Backend names the certificate")
}

// Backend changes are recorded in the audit log with the authenticated user, as certificate
// changes are. A request refused for its content changed nothing and is not recorded; a change
// the gateway failed to make is recorded as failed.
func TestBackendHandlers_RecordChangesInTheAuditLog(t *testing.T) {
	s := newBackendTestServer(t)
	auditPath := filepath.Join(t.TempDir(), "audit.log")
	auditService, err := audit.NewAuditService("test-gateway", config.AuditConfig{
		Enabled: true,
		Outputs: []string{config.AuditOutputFile},
		File:    config.AuditFileConfig{Path: auditPath},
	}, s.logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = auditService.Close(context.Background()) })
	s.auditService = auditService
	asAlice := func(r *http.Request) *http.Request {
		return withAuthContext(r, commonmodels.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	}

	w := httptest.NewRecorder()
	s.CreateBackend(w, asAlice(backendRequest(http.MethodPost, "/backends", backendYAML)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = httptest.NewRecorder()
	s.UpdateBackend(w, asAlice(backendRequest(http.MethodPut, "/backends/tenant-a",
		strings.Replace(backendYAML, "orders-tenant-a", "orders-tenant-a2", 1))), "tenant-a")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Refused for their content: not recorded.
	w = httptest.NewRecorder()
	s.CreateBackend(w, asAlice(backendRequest(http.MethodPost, "/backends", backendYAML)))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	w = httptest.NewRecorder()
	s.CreateBackend(w, asAlice(backendRequest(http.MethodPost, "/backends", strings.Replace(backendYAML, "tenant-a", "Bad_Name", 1))))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = httptest.NewRecorder()
	s.DeleteBackend(w, asAlice(backendRequest(http.MethodDelete, "/backends/nope", "")), "nope")
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	w = httptest.NewRecorder()
	s.DeleteBackend(w, asAlice(backendRequest(http.MethodDelete, "/backends/tenant-a", "")), "tenant-a")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	rows := planAuditRows(t, auditPath)
	assert.Equal(t, [][]string{
		{"CREATE", "tenant-a", "backend", audit.OutcomeSucceeded, "alice"},
		{"UPDATE", "tenant-a", "backend", audit.OutcomeSucceeded, "alice"},
		{"DELETE", "tenant-a", "backend", audit.OutcomeSucceeded, "alice"},
	}, rows)
}

// A change the gateway failed to make (here, the database is gone) is recorded as failed.
func TestBackendHandlers_RecordAFailedChange(t *testing.T) {
	s, db := newBackendTestServerWithDB(t)
	logger := s.logger
	auditPath := filepath.Join(t.TempDir(), "audit.log")
	auditService, err := audit.NewAuditService("test-gateway", config.AuditConfig{
		Enabled: true,
		Outputs: []string{config.AuditOutputFile},
		File:    config.AuditFileConfig{Path: auditPath},
	}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = auditService.Close(context.Background()) })
	s.auditService = auditService
	require.NoError(t, db.Close())

	w := httptest.NewRecorder()
	s.DeleteBackend(w, withAuthContext(backendRequest(http.MethodDelete, "/backends/tenant-a", ""),
		commonmodels.AuthContext{UserID: "alice", Roles: []string{"admin"}}), "tenant-a")
	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Equal(t, [][]string{{"DELETE", "tenant-a", "backend", audit.OutcomeFailed, "alice"}}, planAuditRows(t, auditPath))
}

func TestBackendServiceStatus_MatchesTheResponseCode(t *testing.T) {
	cases := map[error]int{
		&backend.ValidationError{}:     http.StatusBadRequest,
		&backend.InUseError{Name: "b"}: http.StatusConflict,
		&backend.ReferenceCheckError{Name: "b", API: &backend.UnreadableAPIError{Kind: models.KindRestApi, Handle: "a",
			Cause: errors.New("its templates can't be rendered")}}: http.StatusConflict,
		storage.ErrConflict:      http.StatusConflict,
		backend.ErrNotFound:      http.StatusNotFound,
		context.DeadlineExceeded: http.StatusInternalServerError,
	}
	for err, want := range cases {
		w := httptest.NewRecorder()
		newBackendTestServer(t).writeBackendServiceError(w, slog.New(slog.NewTextHandler(io.Discard, nil)), "create", "b", err)
		assert.Equal(t, want, w.Code, "%v", err)
		assert.Equal(t, want, backendServiceStatus(err), "%v", err)
	}
}

// newBackendTestServerWithDB is newBackendTestServer that also returns the database, for tests
// that make it fail by closing it.
func newBackendTestServerWithDB(t *testing.T) (*APIServer, storage.Storage) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := storage.NewStorage(storage.BackendConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "gw.db"), GatewayID: "gw"}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	es, _ := storage.AsBackendStorage(db)
	store := storage.NewBackendStore()
	syncer := backend.NewSyncer(es, store, nil, backend.NewPublisher(store, nil), logger)
	s := &APIServer{logger: logger}
	s.SetBackendService(backend.NewService(backend.ServiceConfig{DB: es, Syncer: syncer, Logger: logger}))
	return s, db
}

func TestBackendHandlers_EveryOperationNeedsTheService(t *testing.T) {
	s := &APIServer{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for name, call := range map[string]func(w http.ResponseWriter){
		"create": func(w http.ResponseWriter) {
			s.CreateBackend(w, backendRequest(http.MethodPost, "/backends", backendYAML))
		},
		"get": func(w http.ResponseWriter) {
			s.GetBackendById(w, backendRequest(http.MethodGet, "/backends/a", ""), "a")
		},
		"update": func(w http.ResponseWriter) {
			s.UpdateBackend(w, backendRequest(http.MethodPut, "/backends/a", backendYAML), "a")
		},
		"delete": func(w http.ResponseWriter) {
			s.DeleteBackend(w, backendRequest(http.MethodDelete, "/backends/a", ""), "a")
		},
	} {
		w := httptest.NewRecorder()
		call(w)
		assert.Equal(t, http.StatusServiceUnavailable, w.Code, name)
	}
}

func TestBackendHandlers_UnreadableBodyIs400(t *testing.T) {
	s := newBackendTestServer(t)
	for _, update := range []bool{false, true} {
		r := httptest.NewRequest(http.MethodPost, "/backends", iotest.ErrReader(errors.New("connection reset")))
		r.Header.Set("Content-Type", "application/yaml")
		w := httptest.NewRecorder()
		if update {
			s.UpdateBackend(w, r, "tenant-a")
		} else {
			s.CreateBackend(w, r)
		}
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "Failed to read request body")
	}
}

func TestBackendHandlers_UpdateOfAMissingBackendIs404(t *testing.T) {
	s := newBackendTestServer(t)
	w := httptest.NewRecorder()
	s.UpdateBackend(w, backendRequest(http.MethodPut, "/backends/tenant-a", backendYAML), "tenant-a")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "Backend 'tenant-a' not found")
}

// A database failure answers 500 without exposing the error.
func TestBackendHandlers_DatabaseFailureIs500(t *testing.T) {
	s, db := newBackendTestServerWithDB(t)
	require.NoError(t, db.Close())

	w := httptest.NewRecorder()
	s.ListBackends(w, backendRequest(http.MethodGet, "/backends", ""))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "Failed to list backends")

	w = httptest.NewRecorder()
	s.UpdateBackend(w, backendRequest(http.MethodPut, "/backends/tenant-a", backendYAML), "tenant-a")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "Failed to update backend")
	assert.NotContains(t, w.Body.String(), "closed")

	// A certificate's delete check fails closed when the Backends cannot be read.
	resp, status, blocked := s.certificateDeleteConflict("billing-ca", false, api.ErrorResponse{}, 0, false)
	require.True(t, blocked)
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Equal(t, "Failed to verify certificate references", resp.Message)

	// A 409 the deployed-API check found still answers, with its references, when the Backends
	// cannot be read; for the identity check too.
	apiConflict := api.ErrorResponse{Status: "error", Message: "certificate 'billing-ca' is referenced by API 'orders'"}
	for _, identity := range []bool{false, true} {
		resp, status, blocked = s.certificateDeleteConflict("billing-ca", identity, apiConflict, http.StatusConflict, true)
		require.True(t, blocked)
		assert.Equal(t, http.StatusConflict, status)
		assert.Equal(t, apiConflict, resp)
	}
}

// A refused delete lists each referencing API, naming the kind when it is not a REST API and the
// field when known.
func TestBackendHandlers_InUseListsEachReference(t *testing.T) {
	s := newBackendTestServer(t)
	w := httptest.NewRecorder()
	s.writeBackendServiceError(w, s.logger, "delete", "billing-eu", &backend.InUseError{Name: "billing-eu", References: []backend.Reference{
		{APIHandle: "orders", Kind: models.KindRestApi, FieldPath: "spec.upstream.main.ref"},
		{APIHandle: "assistant", Kind: models.KindMcp},
	}})
	require.Equal(t, http.StatusConflict, w.Code)
	var resp api.ErrorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotNil(t, resp.Errors)
	require.Len(t, *resp.Errors, 2)
	assert.Equal(t, "spec.upstream.main.ref", *(*resp.Errors)[0].Field)
	assert.Equal(t, "referenced by API 'orders'", *(*resp.Errors)[0].Message)
	assert.Nil(t, (*resp.Errors)[1].Field)
	assert.Equal(t, "referenced by "+models.KindMcp+" 'assistant'", *(*resp.Errors)[1].Message)
}

// A deployed API that can't be read blocks the delete, because the gateway can't tell whether it
// names the Backend. The answer is a 409 that names the API to fix, not a 500, and it leaves out
// the cause, which can quote a template or a secret's name.
func TestBackendHandlers_AnUnreadableAPIIsNamedInTheConflict(t *testing.T) {
	s := newBackendTestServer(t)
	w := httptest.NewRecorder()
	s.writeBackendServiceError(w, s.logger, "delete", "billing-eu", &backend.ReferenceCheckError{Name: "billing-eu",
		API: &backend.UnreadableAPIError{Kind: models.KindRestApi, Handle: "orders",
			Cause: errors.New(`its templates can't be rendered: no secret named orders-backend`)}})
	require.Equal(t, http.StatusConflict, w.Code)
	var resp api.ErrorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Contains(t, resp.Message, "Can't verify that Backend 'billing-eu' is unused")
	assert.Contains(t, resp.Message, "RestApi 'orders'")
	require.NotNil(t, resp.Errors)
	require.Len(t, *resp.Errors, 1)
	assert.Equal(t, "RestApi 'orders' can't be read", *(*resp.Errors)[0].Message)
	assert.NotContains(t, w.Body.String(), "orders-backend")
}

// A certificate a Backend's tls block names cannot be deleted: as a trusted CA or as the identity,
// each Backend listed once with the field that names it.
func TestBackendHandlers_CertificateNamedByABackendIsInUse(t *testing.T) {
	s := newBackendTestServer(t)
	for _, doc := range []string{
		strings.NewReplacer("tenant-a", "billing-eu", "http://orders-tenant-a:9080", "https://billing-eu:9443").Replace(backendYAML) +
			"  tls:\n    trustedCAs: [other-ca, billing-ca, billing-ca]\n    identity: billing-client\n",
		strings.NewReplacer("tenant-a", "billing-us", "http://orders-tenant-a:9080", "https://billing-us:9443").Replace(backendYAML) +
			"  tls:\n    trustedCAs: [other-ca]\n",
	} {
		w := httptest.NewRecorder()
		s.CreateBackend(w, backendRequest(http.MethodPost, "/backends", doc))
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	}

	resp, status, blocked := s.certificateDeleteConflict("billing-ca", false, api.ErrorResponse{}, 0, false)
	require.True(t, blocked)
	assert.Equal(t, http.StatusConflict, status)
	require.NotNil(t, resp.Errors)
	require.Len(t, *resp.Errors, 1)
	assert.Equal(t, "spec.tls.trustedCAs[1]", *(*resp.Errors)[0].Field)
	assert.Equal(t, "referenced by global backend 'billing-eu'", *(*resp.Errors)[0].Message)

	resp, status, blocked = s.certificateDeleteConflict("billing-client", true, api.ErrorResponse{}, 0, false)
	require.True(t, blocked)
	assert.Equal(t, http.StatusConflict, status)
	require.Len(t, *resp.Errors, 1)
	assert.Equal(t, "spec.tls.identity", *(*resp.Errors)[0].Field)

	_, _, blocked = s.certificateDeleteConflict("billing-client", false, api.ErrorResponse{}, 0, false)
	assert.False(t, blocked, "an identity is not a trusted CA")
	_, _, blocked = s.certificateDeleteConflict("other-ca", true, api.ErrorResponse{}, 0, false)
	assert.False(t, blocked, "a trusted CA is not an identity")
}
