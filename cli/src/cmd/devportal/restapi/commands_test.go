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
package restapi

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wso2/api-platform/cli/internal/config"
	"github.com/wso2/api-platform/cli/test/testutil"
	"github.com/wso2/api-platform/cli/utils"
)

func TestRunListCommand_PrintsTable(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/apis" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		if req.URL.RawQuery != "limit=100&offset=0&view=default" {
			t.Fatalf("unexpected query %q", req.URL.RawQuery)
		}
		if got := req.Header.Get(utils.DevPortalAPIHeader); got != "api-key" {
			t.Fatalf("expected api key header, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"count":1,"list":[{"id":"foo-1.0.0","name":"Foo","version":"1.0.0","type":"RestApi","status":"PUBLISHED"}],"pagination":{"limit":100,"offset":0,"total":1}}`))
	})

	writeRestAPIConfig(t, &config.Config{
		CurrentPlatform: "eu",
		Platforms: map[string]*config.Platform{
			"eu": {
				DevPortals: map[string]*config.DevPortal{
					"portal-eu": {
						URL: server.URL,
						Auth: config.AuthConfig{
							Type:   utils.AuthTypeAPIKey,
							APIKey: "api-key",
						},
					},
				},
				ActiveDevPortal: "portal-eu",
			},
		},
	})

	listName = ""
	listPlatform = ""
	listInsecure = false

	out := testutil.CaptureStdout(t, func() {
		if err := runListCommand(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	for _, value := range []string{"ID", "NAME", "VERSION", "TYPE", "STATUS", "foo-1.0.0", "Foo", "1.0.0", "RestApi", "PUBLISHED"} {
		if !strings.Contains(out, value) {
			t.Fatalf("expected output to contain %q, got %q", value, out)
		}
	}
}

func TestRunListCommand_UsesNamedPortalInDefaultPlatform(t *testing.T) {
	testutil.WithTempHome(t)

	defaultHit := false
	defaultServer := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		defaultHit = true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"count":0,"list":[],"pagination":{"limit":100,"offset":0,"total":0}}`))
	})
	euServer := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		t.Fatalf("did not expect eu server to be called")
	})

	writeRestAPIConfig(t, &config.Config{
		CurrentPlatform: "eu",
		Platforms: map[string]*config.Platform{
			"default": {
				DevPortals: map[string]*config.DevPortal{
					"shared": {URL: defaultServer.URL, Auth: config.AuthConfig{Type: utils.AuthTypeAPIKey, APIKey: "key"}},
				},
				ActiveDevPortal: "shared",
			},
			"eu": {
				DevPortals: map[string]*config.DevPortal{
					"shared": {URL: euServer.URL, Auth: config.AuthConfig{Type: utils.AuthTypeAPIKey, APIKey: "key"}},
				},
				ActiveDevPortal: "shared",
			},
		},
	})

	listName = "shared"
	listPlatform = ""
	listInsecure = false

	if err := runListCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !defaultHit {
		t.Fatalf("expected named portal without platform to resolve in default platform")
	}
}

func TestRunListCommand_ReadsEveryPage(t *testing.T) {
	testutil.WithTempHome(t)

	var offsets []string
	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		offset := req.URL.Query().Get("offset")
		offsets = append(offsets, offset)
		w.Header().Set("Content-Type", "application/json")
		rows := make([]string, 0, 100)
		count := 100
		if offset == "100" {
			count = 1
		}
		for i := 0; i < count; i++ {
			rows = append(rows, fmt.Sprintf(`{"id":"api-%s-%d","name":"n","version":"v1"}`, offset, i))
		}
		_, _ = fmt.Fprintf(w, `{"count":%d,"list":[%s],"pagination":{"limit":100,"offset":%s,"total":101}}`,
			count, strings.Join(rows, ","), offset)
	})
	writeSingleActivePortalConfig(t, server.URL)

	listName, listPlatform, listView, listInsecure = "", "", defaultView, false
	out := testutil.CaptureStdout(t, func() {
		if err := runListCommand(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	if strings.Join(offsets, ",") != "0,100" {
		t.Fatalf("offsets = %v, want 0,100", offsets)
	}
	if !strings.Contains(out, "api-0-0") || !strings.Contains(out, "api-100-0") {
		t.Fatalf("expected rows from both pages, got %q", out)
	}
}

func TestRunListCommand_FailsOnErrorStatus(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Organization not found"}`))
	})
	writeSingleActivePortalConfig(t, server.URL)

	listName, listPlatform, listView, listInsecure = "", "", defaultView, false
	if err := runListCommand(); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected a 404 error, got %v", err)
	}
}

func TestRunGetAndDeleteCommands_FailOnNotFound(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"API not found"}`))
	})
	writeSingleActivePortalConfig(t, server.URL)

	getAPIID, getName, getPlatform, getInsecure = "missing", "", "", false
	if err := runGetCommand(); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("get: expected a 404 error, got %v", err)
	}
	deleteAPIID, deleteName, deletePlatform, deleteInsecure = "missing", "", "", false
	if err := runDeleteCommand(); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("delete: expected a 404 error, got %v", err)
	}
}

func TestRunGetCommand_PrintsJSON(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/apis/api-1" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"api-1","name":"foo"}`))
	})

	writeSingleActivePortalConfig(t, server.URL)

	getAPIID = "api-1"
	getName = ""
	getPlatform = ""
	getInsecure = false

	out := testutil.CaptureStdout(t, func() {
		if err := runGetCommand(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	if !strings.Contains(out, `"id": "api-1"`) {
		t.Fatalf("expected json output, got %q", out)
	}
}

func TestRunEditCommand_UploadsArtifact(t *testing.T) {
	testutil.WithTempHome(t)

	workDir := t.TempDir()
	testutil.WriteZipFixture(t, workDir, "artifact.zip")
	writeSingleActivePortalConfig(t, testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPut {
			t.Fatalf("expected PUT request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/apis/api-1" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		assertMultipartArtifact(t, req, "artifact.zip")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"updated":true}`))
	}).URL)

	editFilePath = filepath.Join(workDir, "artifact.zip")
	editAPIID = "api-1"
	editName = ""
	editPlatform = ""
	editInsecure = false

	if err := runEditCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunDeleteCommand_SendsDelete(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodDelete {
			t.Fatalf("expected DELETE request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/apis/api-1" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"deleted":true}`))
	})

	writeSingleActivePortalConfig(t, server.URL)

	deleteAPIID = "api-1"
	deleteName = ""
	deletePlatform = ""
	deleteInsecure = false

	out := testutil.CaptureStdout(t, func() {
		if err := runDeleteCommand(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	if !strings.Contains(out, `"deleted": true`) {
		t.Fatalf("expected delete response output, got %q", out)
	}
}

func writeSingleActivePortalConfig(t *testing.T, serverURL string) {
	t.Helper()

	writeRestAPIConfig(t, &config.Config{
		CurrentPlatform: "eu",
		Platforms: map[string]*config.Platform{
			"eu": {
				DevPortals: map[string]*config.DevPortal{
					"portal-eu": {
						URL: serverURL,
						Auth: config.AuthConfig{
							Type:   utils.AuthTypeAPIKey,
							APIKey: "api-key",
						},
					},
				},
				ActiveDevPortal: "portal-eu",
			},
		},
	})
}

func writeRestAPIConfig(t *testing.T, cfg *config.Config) {
	t.Helper()
	testutil.WriteCLIConfig(t, cfg)
}

func assertMultipartArtifact(t *testing.T, req *http.Request, wantFile string) {
	t.Helper()

	reader, err := req.MultipartReader()
	if err != nil {
		t.Fatalf("failed to create multipart reader: %v", err)
	}
	part, err := reader.NextPart()
	if err != nil {
		t.Fatalf("failed to read multipart part: %v", err)
	}
	defer func() { _ = part.Close() }()

	if part.FormName() != "artifact" {
		t.Fatalf("expected multipart field artifact, got %q", part.FormName())
	}
	if part.FileName() != wantFile {
		t.Fatalf("expected multipart filename %q, got %q", wantFile, part.FileName())
	}
	body, err := io.ReadAll(part)
	if err != nil {
		t.Fatalf("failed to read multipart payload: %v", err)
	}
	if string(body) != "zip-fixture" {
		t.Fatalf("unexpected multipart payload %q", string(body))
	}
}

func TestRestAPIImports(t *testing.T) {
	_ = multipart.ErrMessageTooLarge
	_ = os.ErrNotExist
}
