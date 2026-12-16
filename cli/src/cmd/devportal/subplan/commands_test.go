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

package subplan

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/wso2/api-platform/cli/internal/config"
	"github.com/wso2/api-platform/cli/test/testutil"
	"github.com/wso2/api-platform/cli/utils"
)

// Subscription plan create/publish moved to the unified `ap devportal apply`
// command; its kind detection and CR validation are covered in the devportal
// package's apply tests. Get/list/delete remain under this group.

func TestRunGetCommand_GetsPlanByPolicyID(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/subscription-plans/plan-1" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"policyId":"plan-1","policyName":"Gold"}`))
	})

	writeSubPlanConfig(t, server.URL)

	getPolicyID = "plan-1"
	getName = ""
	getPlatform = ""
	getInsecure = false

	if err := runGetCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunGetCommand_MissingPolicyID(t *testing.T) {
	testutil.WithTempHome(t)

	getPolicyID = ""

	if err := runGetCommand(); err == nil || !strings.Contains(err.Error(), "policy ID is required") {
		t.Fatalf("expected policy ID validation error, got %v", err)
	}
}

func TestRunListCommand_ListsPlans(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/subscription-plans" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"policyId":"plan-1","policyName":"Gold"}]`))
	})

	writeSubPlanConfig(t, server.URL)

	listName = ""
	listPlatform = ""
	listInsecure = false

	if err := runListCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// The DELETE is sent as before; the plan is then read back to say what the API Portal did.
func TestRunDeleteCommand_SaysWhatThePortalDid(t *testing.T) {
	for _, tt := range []struct {
		name       string
		getStatus  int
		getBody    string
		wantOutput string
	}{
		{"a current API Portal deprecates the plan", http.StatusOK, `{"id":"plan-1","deprecated":true}`, "Subscription plan deprecated in devportal"},
		{"an API Portal from before plan deprecation deletes it", http.StatusNotFound, `{"code":"404"}`, "Subscription plan deleted from devportal"},
		{"a plan that reads back as not deprecated", http.StatusOK, `{"id":"plan-1"}`, "but the plan still reads back as not deprecated"},
		{"a read back that fails keeps the old line", http.StatusInternalServerError, `{}`, "Subscription plan deleted from devportal"},
		{"a read back that is not JSON keeps the old line", http.StatusOK, `<html>`, "Subscription plan deleted from devportal"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			testutil.WithTempHome(t)
			var calls []string
			server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
				calls = append(calls, req.Method+" "+req.URL.Path)
				if req.URL.Path != "/api/v0.9/subscription-plans/plan-1" {
					t.Fatalf("unexpected request path %s", req.URL.Path)
				}
				switch req.Method {
				case http.MethodDelete:
					w.WriteHeader(http.StatusNoContent)
				case http.MethodGet:
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tt.getStatus)
					_, _ = w.Write([]byte(tt.getBody))
				default:
					t.Fatalf("unexpected method %s", req.Method)
				}
			})
			writeSubPlanConfig(t, server.URL)
			deletePolicyID, deleteName, deletePlatform, deleteInsecure = "plan-1", "", "", false

			out := captureStdout(t, func() {
				if err := runDeleteCommand(); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})
			if !strings.Contains(out, tt.wantOutput) {
				t.Fatalf("expected %q in output, got %q", tt.wantOutput, out)
			}
			if len(calls) != 2 || calls[0] != "DELETE /api/v0.9/subscription-plans/plan-1" || calls[1] != "GET /api/v0.9/subscription-plans/plan-1" {
				t.Fatalf("unexpected calls %v", calls)
			}
		})
	}
}

// A refused DELETE is reported as before, and the plan is not read back.
func TestRunDeleteCommand_RefusedShowsThePortalMessage(t *testing.T) {
	testutil.WithTempHome(t)
	gets := 0
	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			gets++
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"message":"apply this release's database migration steps to deprecate plans"}`))
	})
	writeSubPlanConfig(t, server.URL)
	deletePolicyID, deleteName, deletePlatform, deleteInsecure = "plan-1", "", "", false

	err := runDeleteCommand()
	if err == nil || !strings.Contains(err.Error(), "delete subscription plan") || !strings.Contains(err.Error(), "migration steps") {
		t.Fatalf("expected the portal's message, got %v", err)
	}
	if gets != 0 {
		t.Fatalf("a refused delete must not read the plan back, got %d reads", gets)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()
	done := make(chan string)
	go func() {
		out, _ := io.ReadAll(r)
		done <- string(out)
	}()
	fn()
	_ = w.Close()
	return <-done
}

func TestRunDeleteCommand_MissingPolicyID(t *testing.T) {
	testutil.WithTempHome(t)

	deletePolicyID = ""

	if err := runDeleteCommand(); err == nil || !strings.Contains(err.Error(), "policy ID is required") {
		t.Fatalf("expected policy ID validation error, got %v", err)
	}
}

func writeSubPlanConfig(t *testing.T, serverURL string) {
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
