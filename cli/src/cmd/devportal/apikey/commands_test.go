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

package apikey

import (
	"io"
	"net/http"
	"testing"

	"github.com/wso2/api-platform/cli/internal/config"
	"github.com/wso2/api-platform/cli/test/testutil"
	"github.com/wso2/api-platform/cli/utils"
)

func TestRunGenerateCommand_SendsPayload(t *testing.T) {
	testutil.WithTempHome(t)

	var gotBody string
	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/apis/api-1/api-keys/generate" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("failed to read request body: %v", err)
		}
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"keyId":"key-1","secret":"plaintext"}`))
	})

	writeAPIKeyConfig(t, server.URL)

	generateAPIID = "api-1"
	generateName = "weather_prod_key"
	generateExpiresAt = "2026-12-31T23:59:59Z"
	generateDisplayName = ""
	generatePlatform = ""
	generateInsecure = false
	generateNoInteractive = true

	if err := runGenerateCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotBody != `{"id":"weather_prod_key","expiresAt":"2026-12-31T23:59:59Z"}` {
		t.Fatalf("unexpected request body %q", gotBody)
	}
}

func TestRunGetCommand_ListsAPIKeys(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/apis/api-1/api-keys" || req.URL.RawQuery != "" {
			t.Fatalf("unexpected request %s?%s", req.URL.Path, req.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"count":1,"list":[{"id":"key-1"}],"pagination":{"limit":20,"offset":0,"total":1}}`))
	})

	writeAPIKeyConfig(t, server.URL)

	getAPIID = "api-1"
	getDisplayName = ""
	getPlatform = ""
	getInsecure = false

	if err := runGetCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunRegenerateCommand_PostsToRegenerate(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/apis/api-1/api-keys/regenerate" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		assertKeyIDBody(t, req, "key-1")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"keyId":"key-1","secret":"plaintext"}`))
	})

	writeAPIKeyConfig(t, server.URL)

	regenerateAPIID = "api-1"
	regenerateAPIKeyID = "key-1"
	regenerateDisplayName = ""
	regeneratePlatform = ""
	regenerateInsecure = false

	if err := runRegenerateCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunRevokeCommand_PostsToRevoke(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/apis/api-1/api-keys/revoke" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		assertKeyIDBody(t, req, "key-1")
		w.WriteHeader(http.StatusNoContent)
	})

	writeAPIKeyConfig(t, server.URL)

	revokeAPIID = "api-1"
	revokeAPIKeyID = "key-1"
	revokeDisplayName = ""
	revokePlatform = ""
	revokeInsecure = false

	if err := runRevokeCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunGenerateCommand_RequiresAPIID(t *testing.T) {
	generateAPIID, generateName, generateNoInteractive = "", "weather_prod_key", true
	if err := runGenerateCommand(); err == nil || err.Error() != "api ID is required" {
		t.Fatalf("expected api ID validation error, got %v", err)
	}
}

func TestRegenerateAndRevoke_RequireAPIID(t *testing.T) {
	regenerateAPIID, regenerateAPIKeyID = "", "key-1"
	if err := runRegenerateCommand(); err == nil || err.Error() != "api ID is required" {
		t.Fatalf("regenerate: expected api ID validation error, got %v", err)
	}
	revokeAPIID, revokeAPIKeyID = "", "key-1"
	if err := runRevokeCommand(); err == nil || err.Error() != "api ID is required" {
		t.Fatalf("revoke: expected api ID validation error, got %v", err)
	}
}

func TestBuildAPIKeyPayload_SendsEpochExpiryAsNumber(t *testing.T) {
	data, err := buildAPIKeyPayload("weather_prod_key", "1798761599")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(data) != `{"id":"weather_prod_key","expiresAt":1798761599}` {
		t.Fatalf("unexpected payload %q", string(data))
	}
}

func assertKeyIDBody(t *testing.T, req *http.Request, want string) {
	t.Helper()
	body, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("failed to read request body: %v", err)
	}
	if string(body) != `{"keyId":"`+want+`"}` {
		t.Fatalf("unexpected request body %q", body)
	}
}

func TestBuildAPIKeyPayload_InvalidName(t *testing.T) {
	_, err := buildAPIKeyPayload("Invalid Name", "")
	if err == nil {
		t.Fatalf("expected name validation error, got nil")
	}
}

func TestBuildAPIKeyPayload_OmitsEmptyExpiry(t *testing.T) {
	data, err := buildAPIKeyPayload("weather_prod_key", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(data) != `{"id":"weather_prod_key"}` {
		t.Fatalf("unexpected payload %q", string(data))
	}
}

func writeAPIKeyConfig(t *testing.T, serverURL string) {
	t.Helper()
	testutil.WriteCLIConfig(t, &config.Config{
		CurrentPlatform: "default",
		Platforms: map[string]*config.Platform{
			"default": {
				DevPortals: map[string]*config.DevPortal{
					"portal": {
						URL: serverURL,
						Auth: config.AuthConfig{
							Type:   utils.AuthTypeAPIKey,
							APIKey: "api-key",
						},
					},
				},
				ActiveDevPortal: "portal",
			},
		},
	})
}
