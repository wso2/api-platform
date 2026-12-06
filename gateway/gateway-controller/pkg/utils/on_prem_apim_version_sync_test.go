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
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	management "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"gopkg.in/yaml.v3"
)

// --- fake APIM ---

type recordedCall struct{ Method, Path, Query string }

type fakeAPIMServer struct {
	srv      *httptest.Server
	mu       sync.Mutex
	calls    []recordedCall
	handlers map[string]http.HandlerFunc // key: "METHOD path"
}

func newFakeAPIMServer(t *testing.T) *fakeAPIMServer {
	t.Helper()
	f := &fakeAPIMServer{handlers: map[string]http.HandlerFunc{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"test-token","expires_in":3600}`)
			return
		}
		f.mu.Lock()
		f.calls = append(f.calls, recordedCall{r.Method, r.URL.Path, r.URL.RawQuery})
		h := f.handlers[r.Method+" "+r.URL.Path]
		f.mu.Unlock()
		if h == nil {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPIMServer) handle(method, path string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[method+" "+path] = h
}

func (f *fakeAPIMServer) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.Method+" "+c.Path)
	}
	return out
}

// client is the shared HTTP client the production code receives from the controller; the
// test server certificate is trusted through it.
func (f *fakeAPIMServer) client() *http.Client { return f.srv.Client() }

func (f *fakeAPIMServer) config() APIMConfig {
	return APIMConfig{
		Host:               strings.TrimPrefix(f.srv.URL, "https://"),
		TokenURL:           f.srv.URL + "/oauth2/token",
		ClientID:           "client",
		ClientSecret:       "secret",
		InsecureSkipVerify: true,
		Timeout:            5 * time.Second,
		GatewayName:        "test-gw",
	}
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// --- R1: context template ---

func exportedAPIYAMLData(t *testing.T, api *models.StoredConfig) map[string]interface{} {
	t.Helper()
	buf, err := ExportAPIAsZip(api, "gw", "")
	require.NoError(t, err)
	entries := readZipEntries(t, buf)
	name, version, err := extractAPIMetadata(api.Configuration)
	require.NoError(t, err)
	var doc map[string]interface{}
	require.NoError(t, yaml.Unmarshal([]byte(entries[fmt.Sprintf("%s-%s/api.yaml", name, version)]), &doc))
	return doc["data"].(map[string]interface{})
}

func TestBuildAPIData_ExportsContextTemplate(t *testing.T) {
	tests := []struct {
		name, specContext, version, want string
	}{
		{"$version placeholder stays a placeholder", "/synctest/$version", "v2", "/synctest/{version}"},
		{"plain context with the version in it is untouched", "/synctest/v2", "v2.0.0", "/synctest/v2"},
		{"plain context without a version is untouched", "/synctest", "v3", "/synctest"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api := buildStoredConfig("TestAPI", tc.version, tc.specContext, "https://backend.example.com", nil)
			api.SourceConfiguration = api.Configuration // the sync reads the context from the source configuration
			data := exportedAPIYAMLData(t, api)
			assert.Equal(t, tc.want, data["context"])
		})
	}
}

// --- R5: error classification ---

func TestIsPermanentAPIMError(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		permanent bool
	}{
		{"nil", nil, false},
		{"400", &APIMHTTPError{StatusCode: 400}, true},
		{"409", &APIMHTTPError{StatusCode: 409}, true},
		{"422", &APIMHTTPError{StatusCode: 422}, true},
		{"401", &APIMHTTPError{StatusCode: 401}, false},
		{"403", &APIMHTTPError{StatusCode: 403}, false},
		{"404", &APIMHTTPError{StatusCode: 404}, false},
		{"408", &APIMHTTPError{StatusCode: 408}, false},
		{"429", &APIMHTTPError{StatusCode: 429}, false},
		{"500", &APIMHTTPError{StatusCode: 500}, false},
		{"503", &APIMHTTPError{StatusCode: 503}, false},
		{"network error", fmt.Errorf("failed to send import request: connection refused"), false},
		{"wrapped 409", fmt.Errorf("outer: %w", &APIMHTTPError{StatusCode: 409}), true},
		{"wrapped 503", fmt.Errorf("outer: %w", &APIMHTTPError{StatusCode: 503}), false},
		{"local export error", &LocalExportError{Err: fmt.Errorf("no upstream")}, true},
		{"permanent sync error", &PermanentSyncError{Err: fmt.Errorf("second version change")}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.permanent, IsPermanentAPIMError(tc.err))
		})
	}
}

func TestAPIMCallsReturnTypedErrors(t *testing.T) {
	f := newFakeAPIMServer(t)
	cfg := f.config()
	f.handle(http.MethodPost, "/api/am/publisher/v4/apis/import", reply(409, `{"code":900251}`))
	f.handle(http.MethodPost, "/api/am/publisher/v4/apis/a1/undeploy-revision", reply(400, "bad revision"))
	f.handle(http.MethodGet, "/api/am/publisher/v4/apis/a1/swagger", reply(503, "down"))
	f.handle(http.MethodGet, "/api/am/publisher/v4/apis/a1", reply(404, "gone"))

	_, err := ImportAPIToAPIMWithConfig(cfg, f.client(), discardLogger(), "x.zip", bytes.NewBufferString("zip"))
	var httpErr *APIMHTTPError
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, 409, httpErr.StatusCode)
	assert.True(t, IsPermanentAPIMError(err))

	err = UndeployRevisionFromAPIM(cfg, f.client(), "a1", "r1", discardLogger())
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, 400, httpErr.StatusCode, "undeploy errors are typed now, so a 400 can be classified")
	assert.True(t, IsPermanentAPIMError(err))

	_, err = FetchSwaggerFromAPIM(cfg, f.client(), "a1", discardLogger())
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, 503, httpErr.StatusCode)
	assert.False(t, IsPermanentAPIMError(err))

	_, err = FetchAPIInfoFromAPIM(cfg, f.client(), "a1", discardLogger())
	assert.True(t, IsAPIMStatus(err, 404))
}

// --- FetchAPIInfoFromAPIM ---

func TestFetchAPIInfoFromAPIM_ParsesVersionAndLifecycle(t *testing.T) {
	f := newFakeAPIMServer(t)
	f.handle(http.MethodGet, "/api/am/publisher/v4/apis/a1", reply(200, `{"id":"a1","name":"TestAPI","version":"v2","lifeCycleStatus":"PUBLISHED"}`))
	info, err := FetchAPIInfoFromAPIM(f.config(), f.client(), "a1", discardLogger())
	require.NoError(t, err)
	assert.Equal(t, &APIMAPIInfo{ID: "a1", Name: "TestAPI", Version: "v2", LifeCycleStatus: "PUBLISHED"}, info)
}

func TestFetchAPIInfoFromAPIM_InvalidJSONIsAnError(t *testing.T) {
	f := newFakeAPIMServer(t)
	f.handle(http.MethodGet, "/api/am/publisher/v4/apis/a1", reply(200, "not json"))
	_, err := FetchAPIInfoFromAPIM(f.config(), f.client(), "a1", discardLogger())
	assert.Error(t, err)
}

func TestFetchAPIInfoFromAPIM_OversizedErrorBodyKeepsTheHTTPStatus(t *testing.T) {
	huge := strings.Repeat("x", apimMaxResponseBytes+10)
	for _, status := range []int{503, 400} {
		f := newFakeAPIMServer(t)
		f.handle(http.MethodGet, "/api/am/publisher/v4/apis/a1", reply(status, huge))
		_, err := FetchAPIInfoFromAPIM(f.config(), f.client(), "a1", discardLogger())
		require.Error(t, err)
		assert.True(t, IsAPIMStatus(err, status), "the status survives an oversized body")
		assert.Equal(t, status == 400, IsPermanentAPIMError(err), "a 503 stays retryable, a 400 stays permanent")
	}

	f := newFakeAPIMServer(t)
	f.handle(http.MethodGet, "/api/am/publisher/v4/apis/a1", reply(200, huge))
	_, err := FetchAPIInfoFromAPIM(f.config(), f.client(), "a1", discardLogger())
	require.Error(t, err)
	assert.True(t, IsPermanentAPIMError(err), "an oversized document that should be read in full is still rejected")
}

// --- RetireAPIVersionInAPIM ---

const (
	undeployPath  = "/api/am/publisher/v4/apis/old/undeploy-revision"
	infoPath      = "/api/am/publisher/v4/apis/old"
	lifecyclePath = "/api/am/publisher/v4/apis/change-lifecycle"
)

func TestRetireAPIVersionInAPIM(t *testing.T) {
	published := reply(200, `{"id":"old","version":"v2","lifeCycleStatus":"PUBLISHED"}`)
	created := reply(200, `{"id":"old","version":"v2","lifeCycleStatus":"CREATED"}`)

	tests := []struct {
		name      string
		revision  string
		undeploy  http.HandlerFunc
		info      http.HandlerFunc
		lifecycle http.HandlerFunc
		wantCalls []string
		wantErr   func(error) bool // nil = no error expected
	}{
		{
			name: "published: undeploy then deprecate", revision: "rev1",
			undeploy: reply(200, "{}"), info: published, lifecycle: reply(200, "{}"),
			wantCalls: []string{"POST " + undeployPath, "GET " + infoPath, "POST " + lifecyclePath},
		},
		{
			name: "not published: undeploy only, lifecycle untouched", revision: "rev1",
			undeploy: reply(200, "{}"), info: created,
			wantCalls: []string{"POST " + undeployPath, "GET " + infoPath},
		},
		{
			name: "undeploy 404 means already done, deprecation still happens", revision: "rev1",
			undeploy: reply(404, "gone"), info: published, lifecycle: reply(200, "{}"),
			wantCalls: []string{"POST " + undeployPath, "GET " + infoPath, "POST " + lifecyclePath},
		},
		{
			name: "info 404 means the API is gone, done", revision: "rev1",
			undeploy: reply(200, "{}"), info: reply(404, "gone"),
			wantCalls: []string{"POST " + undeployPath, "GET " + infoPath},
		},
		{
			name: "lifecycle 404 means done", revision: "rev1",
			undeploy: reply(200, "{}"), info: published, lifecycle: reply(404, "gone"),
			wantCalls: []string{"POST " + undeployPath, "GET " + infoPath, "POST " + lifecyclePath},
		},
		{
			name: "empty revision skips the undeploy call", revision: "",
			info: published, lifecycle: reply(200, "{}"),
			wantCalls: []string{"GET " + infoPath, "POST " + lifecyclePath},
		},
		{
			name: "undeploy 500 is returned as a transient error and stops", revision: "rev1",
			undeploy:  reply(500, "boom"),
			wantCalls: []string{"POST " + undeployPath},
			wantErr:   func(err error) bool { return err != nil && !IsPermanentAPIMError(err) },
		},
		{
			name: "undeploy 400 is returned as a permanent error", revision: "rev1",
			undeploy:  reply(400, "bad"),
			wantCalls: []string{"POST " + undeployPath},
			wantErr:   IsPermanentAPIMError,
		},
		{
			name: "lifecycle 409 is a permanent error", revision: "rev1",
			undeploy: reply(200, "{}"), info: published, lifecycle: reply(409, "state"),
			wantCalls: []string{"POST " + undeployPath, "GET " + infoPath, "POST " + lifecyclePath},
			wantErr:   IsPermanentAPIMError,
		},
		{
			name: "info 503 is a transient error", revision: "rev1",
			undeploy: reply(200, "{}"), info: reply(503, "down"),
			wantCalls: []string{"POST " + undeployPath, "GET " + infoPath},
			wantErr:   func(err error) bool { return err != nil && !IsPermanentAPIMError(err) },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAPIMServer(t)
			if tc.undeploy != nil {
				f.handle(http.MethodPost, undeployPath, tc.undeploy)
			}
			if tc.info != nil {
				f.handle(http.MethodGet, infoPath, tc.info)
			}
			if tc.lifecycle != nil {
				f.handle(http.MethodPost, lifecyclePath, tc.lifecycle)
			}

			err := RetireAPIVersionInAPIM(f.config(), f.client(), "old", tc.revision, discardLogger())

			if tc.wantErr == nil {
				assert.NoError(t, err)
			} else {
				assert.True(t, tc.wantErr(err), "unexpected error: %v", err)
			}
			assert.Equal(t, tc.wantCalls, f.callLog())
		})
	}
}

func TestRetireAPIVersionInAPIM_DeprecateCallCarriesAPIIDAndAction(t *testing.T) {
	f := newFakeAPIMServer(t)
	f.handle(http.MethodPost, undeployPath, reply(200, "{}"))
	f.handle(http.MethodGet, infoPath, reply(200, `{"lifeCycleStatus":"Published"}`)) // case-insensitive
	f.handle(http.MethodPost, lifecyclePath, reply(200, "{}"))

	require.NoError(t, RetireAPIVersionInAPIM(f.config(), f.client(), "old", "rev1", discardLogger()))

	f.mu.Lock()
	defer f.mu.Unlock()
	last := f.calls[len(f.calls)-1]
	assert.Equal(t, "apiId=old&action=Deprecate", last.Query)
}

// --- local validation ---

func TestValidateExportable(t *testing.T) {
	good := buildStoredConfig("TestAPI", "v1", "/test", "https://backend.example.com", nil)
	assert.NoError(t, ValidateExportable(good))

	noUpstream := buildStoredConfig("TestAPI", "v1", "/test", "", nil)
	err := ValidateExportable(noUpstream)
	require.Error(t, err)
	assert.True(t, IsPermanentAPIMError(err), "a local export failure is permanent")
	assert.Contains(t, err.Error(), "no upstream URL")

	noVersion := buildStoredConfig("TestAPI", "", "/test", "https://backend.example.com", nil)
	err = ValidateExportable(noVersion)
	require.Error(t, err)
	assert.True(t, IsPermanentAPIMError(err))

	noName := buildStoredConfig("", "v1", "/test", "https://backend.example.com", nil)
	assert.True(t, IsPermanentAPIMError(ValidateExportable(noName)))

	assert.True(t, IsPermanentAPIMError(ValidateExportable(&models.StoredConfig{Configuration: "not a rest api"})))
	assert.True(t, IsPermanentAPIMError(ValidateExportable(nil)))
}

func TestExportAPIAsZip_FailureIsLocalExportError(t *testing.T) {
	noUpstream := buildStoredConfig("TestAPI", "v1", "/test", "", nil)
	_, err := ExportAPIAsZip(noUpstream, "gw", "")
	var local *LocalExportError
	assert.ErrorAs(t, err, &local)
}

// --- R4: swagger merge ---

func opsFor(pairs ...string) []management.Operation {
	var ops []management.Operation
	for i := 0; i+1 < len(pairs); i += 2 {
		method := management.OperationMethod(pairs[i])
		path := pairs[i+1]
		ops = append(ops, management.Operation{Method: &method, Path: &path})
	}
	return ops
}

func mergeAndParse(t *testing.T, stored string, ops []management.Operation) map[string]interface{} {
	t.Helper()
	api := buildStoredConfig("TestAPI", "v1", "/test", "https://backend.example.com", ops)
	out := mergeSwaggerWithManifest(stored, api.Configuration)
	var doc map[string]interface{}
	require.NoError(t, yaml.Unmarshal([]byte(out), &doc))
	return doc
}

const storedOAS3 = `openapi: 3.0.1
info:
  title: TestAPI
  version: v1
  description: edited in APIM
servers:
  - url: https://old-backend.example.com
x-custom: keep-me
components:
  securitySchemes:
    default: {type: oauth2}
paths:
  /items:
    parameters:
      - {name: limit, in: query, schema: {type: integer}}
    get:
      summary: List items (edited in APIM)
      responses:
        "200": {description: OK}
    delete:
      summary: removed on the gateway
      responses:
        "200": {description: OK}
  /gone:
    get:
      responses:
        "200": {description: OK}
`

func TestMergeSwagger_AddsNewKeepsExistingDropsRemoved(t *testing.T) {
	doc := mergeAndParse(t, storedOAS3, opsFor("GET", "/items", "POST", "/items", "GET", "/extra"))

	paths := doc["paths"].(map[string]interface{})
	assert.Len(t, paths, 2, "/gone is no longer in the manifest")

	items := paths["/items"].(map[string]interface{})
	get := items["get"].(map[string]interface{})
	assert.Equal(t, "List items (edited in APIM)", get["summary"], "an operation still in the manifest keeps APIM's definition")
	assert.Contains(t, items, "post", "a new operation is added")
	assert.NotContains(t, items, "delete", "an operation no longer in the manifest is dropped")
	assert.Contains(t, items, "parameters", "path-level parameters of a kept path survive")

	assert.Contains(t, paths, "/extra")
	assert.Contains(t, paths["/extra"].(map[string]interface{}), "get")
	assert.NotContains(t, paths, "/gone")
}

func TestMergeSwagger_KeepsEverythingOutsidePaths(t *testing.T) {
	doc := mergeAndParse(t, storedOAS3, opsFor("GET", "/items"))

	assert.Equal(t, "3.0.1", doc["openapi"])
	assert.Equal(t, "keep-me", doc["x-custom"])
	assert.Contains(t, doc, "components")
	info := doc["info"].(map[string]interface{})
	assert.Equal(t, "edited in APIM", info["description"])
	servers := doc["servers"].([]interface{})
	assert.Equal(t, "https://old-backend.example.com", servers[0].(map[string]interface{})["url"], "servers are not refreshed by the merge")
}

func TestMergeSwagger_MethodMatchIsCaseInsensitive(t *testing.T) {
	doc := mergeAndParse(t, storedOAS3, opsFor("get", "/items"))
	get := doc["paths"].(map[string]interface{})["/items"].(map[string]interface{})["get"].(map[string]interface{})
	assert.Equal(t, "List items (edited in APIM)", get["summary"])
}

func TestMergeSwagger_PathParametersGeneratedForNewOperation(t *testing.T) {
	doc := mergeAndParse(t, storedOAS3, opsFor("GET", "/items/{itemId}"))
	op := doc["paths"].(map[string]interface{})["/items/{itemId}"].(map[string]interface{})["get"].(map[string]interface{})
	params := op["parameters"].([]interface{})
	assert.Equal(t, "itemId", params[0].(map[string]interface{})["name"])
}

func TestMergeSwagger_LeftUnchanged(t *testing.T) {
	oas2 := "swagger: \"2.0\"\ninfo:\n  title: TestAPI\n  version: v1\npaths:\n  /old:\n    get:\n      responses:\n        \"200\": {description: OK}\n"

	tests := []struct {
		name   string
		stored string
		ops    []management.Operation
	}{
		{"manifest without operations", storedOAS3, nil},
		{"OpenAPI 2.0 document", oas2, opsFor("GET", "/items")},
		{"not parseable as YAML or JSON", "{{{ not yaml", opsFor("GET", "/items")},
		{"empty document", "", opsFor("GET", "/items")},
		{"yaml that is not a mapping", "- a\n- b\n", opsFor("GET", "/items")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api := buildStoredConfig("TestAPI", "v1", "/test", "https://backend.example.com", tc.ops)
			assert.Equal(t, tc.stored, mergeSwaggerWithManifest(tc.stored, api.Configuration))
		})
	}
}

func TestMergeSwagger_AcceptsJSONFromAPIM(t *testing.T) {
	stored := `{"openapi":"3.0.1","info":{"title":"TestAPI","version":"v1"},"paths":{"/items":{"get":{"summary":"kept","responses":{"200":{"description":"OK"}}}}}}`
	doc := mergeAndParse(t, stored, opsFor("GET", "/items", "POST", "/items"))
	items := doc["paths"].(map[string]interface{})["/items"].(map[string]interface{})
	assert.Equal(t, "kept", items["get"].(map[string]interface{})["summary"])
	assert.Contains(t, items, "post")
}

func TestExportAPIAsZip_MergesAPIMSwaggerWithManifest(t *testing.T) {
	api := buildStoredConfig("TestAPI", "v1", "/test", "https://backend.example.com", opsFor("GET", "/items", "GET", "/extra"))
	buf, err := ExportAPIAsZip(api, "gw", storedOAS3)
	require.NoError(t, err)

	swagger := readZipEntries(t, buf)["TestAPI-v1/Definitions/swagger.yaml"]
	assert.Contains(t, swagger, "/extra", "operations added on the gateway reach APIM's swagger")
	assert.Contains(t, swagger, "List items (edited in APIM)")
	assert.NotContains(t, swagger, "/gone")
}

func TestReadAPIMResponse_LimitIsAnErrorNotATruncation(t *testing.T) {
	atLimit := strings.Repeat("a", apimMaxResponseBytes)
	body, err := readAPIMResponse(strings.NewReader(atLimit))
	require.NoError(t, err)
	assert.Len(t, body, apimMaxResponseBytes)

	_, err = readAPIMResponse(strings.NewReader(atLimit + "b"))
	require.Error(t, err)
	assert.True(t, IsPermanentAPIMError(err), "a larger response cannot shrink by retrying")
}

func TestMergeSwagger_FallbackLogsAWarning(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	api := buildStoredConfig("TestAPI", "v1", "/test", "https://backend.example.com", opsFor("GET", "/items"))
	stored := "swagger: '2.0'\npaths: {}\n"
	assert.Equal(t, stored, mergeSwaggerWithManifest(stored, api.Configuration))
	assert.Contains(t, buf.String(), "not an OpenAPI 3.x document")
}

// --- error paths ---

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestLocalExportError_UnwrapsToTheCause(t *testing.T) {
	cause := errors.New("cause")
	assert.ErrorIs(t, &LocalExportError{Err: cause}, cause)
	assert.Equal(t, "cause", (&LocalExportError{Err: cause}).Error())
}

func TestReadAPIMResponse_ReadErrorIsReturned(t *testing.T) {
	_, err := readAPIMResponse(failingReader{})
	require.Error(t, err)
	assert.False(t, IsPermanentAPIMError(err), "a broken connection is worth retrying")
}

func TestExportedNameAndVersion(t *testing.T) {
	name, version, err := ExportedNameAndVersion(buildStoredConfig("TestAPI", "v1", "/test", "https://backend.example.com", nil))
	require.NoError(t, err)
	assert.Equal(t, "TestAPI", name)
	assert.Equal(t, "v1", version)

	_, _, err = ExportedNameAndVersion(&models.StoredConfig{Configuration: "not a rest api"})
	assert.Error(t, err)
}

func TestImportAPIToAPIM_ServiceUnavailableIsATransientTypedError(t *testing.T) {
	f := newFakeAPIMServer(t)
	f.handle(http.MethodPost, "/api/am/publisher/v4/apis/import", reply(503, "maintenance"))

	_, err := ImportAPIToAPIMWithConfig(f.config(), f.client(), discardLogger(), "x.zip", bytes.NewBufferString("zip"))

	var httpErr *APIMHTTPError
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, 503, httpErr.StatusCode)
	assert.False(t, IsPermanentAPIMError(err))
}

func TestAPIMRequest_FailuresBeforeAResponse(t *testing.T) {
	t.Run("no access token", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()
		cfg := APIMConfig{Host: strings.TrimPrefix(srv.URL, "https://"), TokenURL: srv.URL + "/oauth2/token",
			ClientID: "c", ClientSecret: "s", InsecureSkipVerify: true, Timeout: time.Second}

		_, err := FetchAPIInfoFromAPIM(cfg, srv.Client(), "a1", discardLogger())

		require.Error(t, err)
		assert.Contains(t, err.Error(), "access token")
	})

	t.Run("request cannot be built", func(t *testing.T) {
		f := newFakeAPIMServer(t)
		_, _, err := apimRequest(f.config(), f.client(), "BAD METHOD", f.srv.URL, "api info")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to create api info request")
	})

	t.Run("APIM cannot be reached", func(t *testing.T) {
		f := newFakeAPIMServer(t)
		cfg := f.config()
		cfg.Host = "127.0.0.1:1" // the token comes from the fake, the API call goes nowhere
		_, err := FetchAPIInfoFromAPIM(cfg, f.client(), "a1", discardLogger())
		require.Error(t, err)
		assert.False(t, IsPermanentAPIMError(err))
	})
}

func TestRetireAPIVersionInAPIM_DeprecateTransportFailureIsReturned(t *testing.T) {
	f := newFakeAPIMServer(t)
	f.handle(http.MethodPost, undeployPath, reply(200, "{}"))
	f.handle(http.MethodGet, infoPath, reply(200, `{"lifeCycleStatus":"PUBLISHED"}`))
	f.handle(http.MethodPost, lifecyclePath, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })

	err := RetireAPIVersionInAPIM(f.config(), f.client(), "old", "rev1", discardLogger())

	require.Error(t, err)
	assert.False(t, IsPermanentAPIMError(err), "a dropped connection is retried")
}
