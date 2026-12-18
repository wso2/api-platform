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
package subscription

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/wso2/api-platform/cli/internal/config"
	"github.com/wso2/api-platform/cli/test/testutil"
	"github.com/wso2/api-platform/cli/utils"
)

func TestRunCreateCommand_SendsJSONPayload(t *testing.T) {
	testutil.WithTempHome(t)

	var gotBody string
	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/subscriptions" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("failed to read request body: %v", err)
		}
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"subscriptionId":"sub-1"}`))
	})

	writeSubscriptionConfig(t, server.URL)

	createAPIID = "api-1"
	createSubscriptionPlan = "gold"
	createSubscriptionName = ""
	createName = ""
	createPlatform = ""
	createInsecure = false

	if err := runCreateCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotBody != `{"artifactId":"api-1","subscriptionPlanId":"gold"}` {
		t.Fatalf("unexpected request body %q", gotBody)
	}
}

func TestRunEditCommand_SendsJSONPayload(t *testing.T) {
	testutil.WithTempHome(t)

	var gotBody string
	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPut {
			t.Fatalf("expected PUT request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/subscriptions/sub-1" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("failed to read request body: %v", err)
		}
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ACTIVE"}`))
	})

	writeSubscriptionConfig(t, server.URL)

	editSubscription = "sub-1"
	editStatus = "ACTIVE"
	editSubName = ""
	editClearSubName = false
	editName = ""
	editPlatform = ""
	editInsecure = false

	if err := runEditCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotBody != `{"status":"ACTIVE"}` {
		t.Fatalf("unexpected request body %q", gotBody)
	}
}

func TestRunGetCommand_ListAllAndSingle(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/v0.9/subscriptions":
			if req.Method != http.MethodGet {
				t.Fatalf("expected GET request, got %s", req.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"subscriptionId":"sub-1"}]`))
		case "/api/v0.9/subscriptions/sub-1":
			if req.Method != http.MethodGet {
				t.Fatalf("expected GET request, got %s", req.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"subscriptionId":"sub-1","status":"ACTIVE"}`))
		default:
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
	})

	writeSubscriptionConfig(t, server.URL)

	getSubscription = ""
	getName = ""
	getPlatform = ""
	getInsecure = false

	out := testutil.CaptureStdout(t, func() {
		if err := runGetCommand(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	if !strings.Contains(out, `"subscriptionId": "sub-1"`) {
		t.Fatalf("expected list output, got %q", out)
	}

	getSubscription = "sub-1"
	out = testutil.CaptureStdout(t, func() {
		if err := runGetCommand(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	if !strings.Contains(out, `"status": "ACTIVE"`) {
		t.Fatalf("expected single output, got %q", out)
	}
}

func TestRunDeleteCommand_SendsDelete(t *testing.T) {
	testutil.WithTempHome(t)

	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodDelete {
			t.Fatalf("expected DELETE request, got %s", req.Method)
		}
		if req.URL.Path != "/api/v0.9/subscriptions/sub-1" {
			t.Fatalf("unexpected request path %s", req.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"deleted":true}`))
	})

	writeSubscriptionConfig(t, server.URL)

	deleteSubscription = "sub-1"
	deleteName = ""
	deletePlatform = ""
	deleteInsecure = false

	out := testutil.CaptureStdout(t, func() {
		if err := runDeleteCommand(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	if !strings.Contains(out, `"deleted": true`) {
		t.Fatalf("expected delete output, got %q", out)
	}
}

func TestRunCreateCommand_OmitsSubscriptionPlanWhenEmpty(t *testing.T) {
	testutil.WithTempHome(t)

	var gotBody string
	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("failed to read request body: %v", err)
		}
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"subscriptionId":"sub-1"}`))
	})

	writeSubscriptionConfig(t, server.URL)

	createAPIID = "api-1"
	createSubscriptionPlan = ""
	createSubscriptionName = ""
	createName = ""
	createPlatform = ""
	createInsecure = false

	if err := runCreateCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotBody != `{"artifactId":"api-1"}` {
		t.Fatalf("unexpected request body %q", gotBody)
	}
}

func TestRunCreateCommand_MissingRequiredFlags(t *testing.T) {
	testutil.WithTempHome(t)
	writeSubscriptionConfig(t, "http://example.com")

	createAPIID = ""
	createSubscriptionPlan = "gold"
	createSubscriptionName = ""
	createName = ""
	createPlatform = ""
	createInsecure = false

	err := runCreateCommand()
	if err == nil || !strings.Contains(err.Error(), "api ID is required") {
		t.Fatalf("expected api ID validation error, got %v", err)
	}
}

func TestRunEditCommand_NothingToUpdate(t *testing.T) {
	testutil.WithTempHome(t)
	writeSubscriptionConfig(t, "http://example.com")

	editSubscription = "sub-1"
	editStatus = ""
	editSubName = ""
	editClearSubName = false
	editName = ""
	editPlatform = ""
	editInsecure = false

	err := runEditCommand()
	if err == nil || !strings.Contains(err.Error(), "provide --status, --subscription-name or --clear-subscription-name") {
		t.Fatalf("expected nothing-to-update validation error, got %v", err)
	}
}

// A blank --subscription-name is refused before any request, on create and on edit, even with a
// status to change.
func TestRunCommands_RefuseABlankSubscriptionName(t *testing.T) {
	testutil.WithTempHome(t)
	writeSubscriptionConfig(t, "http://example.com")

	createAPIID = "api-1"
	createSubscriptionPlan = "gold"
	createSubscriptionName = "   "
	createName = ""
	createPlatform = ""
	createInsecure = false
	if err := runCreateCommand(); err == nil || !strings.Contains(err.Error(), "--subscription-name cannot be blank") {
		t.Fatalf("create: expected blank-name error, got %v", err)
	}
	// --subscription-name "" is given, though empty.
	createSubscriptionName = ""
	createNameGiven = true
	t.Cleanup(func() { createNameGiven = false })
	if err := runCreateCommand(); err == nil || !strings.Contains(err.Error(), "--subscription-name cannot be blank") {
		t.Fatalf("create with an empty name: expected blank-name error, got %v", err)
	}

	editSubscription = "sub-1"
	editStatus = "INACTIVE"
	editSubName = "   "
	editClearSubName = false
	editName = ""
	editPlatform = ""
	editInsecure = false
	err := runEditCommand()
	if err == nil || !strings.Contains(err.Error(), "--subscription-name cannot be blank; to remove the name, use --clear-subscription-name") {
		t.Fatalf("edit: expected blank-name error, got %v", err)
	}
}

func TestRunEditCommand_NameAndClearConflict(t *testing.T) {
	testutil.WithTempHome(t)
	writeSubscriptionConfig(t, "http://example.com")

	editSubscription = "sub-1"
	editStatus = ""
	editSubName = "Mobile app"
	editClearSubName = true
	editName = ""
	editPlatform = ""
	editInsecure = false

	err := runEditCommand()
	if err == nil || !strings.Contains(err.Error(), "cannot be used together") {
		t.Fatalf("expected conflict validation error, got %v", err)
	}
}

func TestRunCreateCommand_SendsSubscriptionName(t *testing.T) {
	testutil.WithTempHome(t)

	var gotBody string
	server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("failed to read request body: %v", err)
		}
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"subscriptionId":"sub-1","name":"Mobile app"}`))
	})

	writeSubscriptionConfig(t, server.URL)

	createAPIID = "api-1"
	createSubscriptionPlan = "gold"
	createSubscriptionName = "  Mobile app "
	createName = ""
	createPlatform = ""
	createInsecure = false

	if err := runCreateCommand(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotBody != `{"artifactId":"api-1","name":"Mobile app","subscriptionPlanId":"gold"}` {
		t.Fatalf("unexpected request body %q", gotBody)
	}
}

func TestRunEditCommand_NamePayloads(t *testing.T) {
	cases := []struct {
		name     string
		status   string
		subName  string
		clear    bool
		wantBody string
	}{
		{"rename only", "", "Mobile app", false, `{"name":"Mobile app"}`},
		{"clear name", "", "", true, `{"name":null}`},
		{"status and name", "INACTIVE", "Mobile app", false, `{"name":"Mobile app","status":"INACTIVE"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			testutil.WithTempHome(t)

			var gotBody string
			server := testutil.NewDevPortalServer(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodPut || req.URL.Path != "/api/v0.9/subscriptions/sub-1" {
					t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
				}
				body, err := io.ReadAll(req.Body)
				if err != nil {
					t.Fatalf("failed to read request body: %v", err)
				}
				gotBody = string(body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"subscriptionId":"sub-1"}`))
			})

			writeSubscriptionConfig(t, server.URL)

			editSubscription = "sub-1"
			editStatus = tc.status
			editSubName = tc.subName
			editClearSubName = tc.clear
			editName = ""
			editPlatform = ""
			editInsecure = false

			if err := runEditCommand(); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotBody != tc.wantBody {
				t.Fatalf("unexpected request body %q, want %q", gotBody, tc.wantBody)
			}
		})
	}
}

func writeSubscriptionConfig(t *testing.T, serverURL string) {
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
