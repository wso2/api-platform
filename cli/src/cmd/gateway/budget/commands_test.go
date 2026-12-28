/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

package budget

import (
	"net/http"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/config"
	"github.com/wso2/api-platform/cli/internal/gateway"
	"github.com/wso2/api-platform/cli/test/testutil"
)

const budgetBody = `{"apiVersion":"gateway.choreolabs.com/v1","kind":"Budget","metadata":{"name":"openai-daily"},` +
	`"spec":{"status":"active","limit":{"amount":"50.00","period":"day","action":"block"}},` +
	`"status":{"currentPeriod":{"spent":"1.25"}}}`

// serve points the active gateway at a server that answers every request the same way,
// and returns the "METHOD path?query" of each request it receives.
func serve(t *testing.T, status int, body string) *[]string {
	t.Helper()
	testutil.WithTempHome(t)
	var requests []string
	server := testutil.NewGatewayServer(t, func(w http.ResponseWriter, req *http.Request) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	testutil.WriteCLIConfig(t, &config.Config{
		CurrentPlatform: "default",
		Platforms: map[string]*config.Platform{"default": {
			Gateways:      map[string]*config.Gateway{"test-gateway": {Server: server.URL, Auth: config.AuthConfig{Type: "none"}}},
			ActiveGateway: "test-gateway",
		}},
	})
	return &requests
}

func newTestCommand() *cobra.Command {
	cmd := &cobra.Command{}
	gateway.AddSelectionFlags(cmd)
	return cmd
}

// run calls a command's run function and returns what it printed.
func run(t *testing.T, fn func(*cobra.Command) error) (string, error) {
	t.Helper()
	var err error
	out := testutil.CaptureStdout(t, func() { err = fn(newTestCommand()) })
	return out, err
}

func onlyRequest(t *testing.T, requests *[]string, want string) {
	t.Helper()
	if len(*requests) != 1 || (*requests)[0] != want {
		t.Fatalf("expected the request %q, got %v", want, *requests)
	}
}

func TestRunListCommand_PrintsEachBudget(t *testing.T) {
	requests := serve(t, http.StatusOK, `{"status":"success","count":1,"budgets":[`+budgetBody+`]}`)

	out, err := run(t, runListCommand)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	onlyRequest(t, requests, "GET /budgets")
	for _, want := range []string{"openai-daily", "50.00", "day", "block", "active", "1.25"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in the table, got:\n%s", want, out)
		}
	}
}

// A gateway with budgets turned off answers 404: that is an error, not an empty list.
func TestRunListCommand_BudgetsOffIsAnError(t *testing.T) {
	serve(t, http.StatusNotFound, `{"status":"error","message":"Budgets are not enabled"}`)

	out, err := run(t, runListCommand)
	if err == nil || !strings.Contains(err.Error(), "Budgets are not enabled") {
		t.Fatalf("expected the gateway's message, got error %v and output %q", err, out)
	}
}

func TestRunGetCommand_LeavesOutTheStatus(t *testing.T) {
	requests := serve(t, http.StatusOK, budgetBody)
	getBudgetID, getBudgetFormat = "openai-daily", "yaml"

	out, err := run(t, runGetCommand)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	onlyRequest(t, requests, "GET /budgets/openai-daily")
	if !strings.Contains(out, "kind: Budget") || strings.Contains(out, "currentPeriod") {
		t.Fatalf("expected the budget without its status block, got:\n%s", out)
	}
}

func TestRunGetCommand_RejectsInvalidFormat(t *testing.T) {
	requests := serve(t, http.StatusOK, budgetBody)
	getBudgetID, getBudgetFormat = "openai-daily", "xml"

	if _, err := run(t, runGetCommand); err == nil {
		t.Fatal("expected an invalid-format error, got nil")
	}
	if len(*requests) != 0 {
		t.Fatalf("expected no request, got %v", *requests)
	}
}

func TestRunUsageCommand_SendsLimitAndOffset(t *testing.T) {
	requests := serve(t, http.StatusOK, `{"total":0,"usages":[]}`)
	usageBudgetID, usageLimit, usageOffset = "openai-daily", "5", "10"

	if _, err := run(t, runUsageCommand); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	onlyRequest(t, requests, "GET /budgets/openai-daily/usage?limit=5&offset=10")
}

func TestRunUsageCommand_SendsNoQueryByDefault(t *testing.T) {
	requests := serve(t, http.StatusOK, `{"total":0,"usages":[]}`)
	usageBudgetID, usageLimit, usageOffset = "openai-daily", "", ""

	if _, err := run(t, runUsageCommand); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	onlyRequest(t, requests, "GET /budgets/openai-daily/usage")
}

func TestRunDeleteCommand_CallsDeleteByID(t *testing.T) {
	requests := serve(t, http.StatusOK, `{"status":"success"}`)
	deleteBudgetID = "openai-daily"

	if _, err := run(t, runDeleteCommand); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	onlyRequest(t, requests, "DELETE /budgets/openai-daily")
}

func TestRunDeleteCommand_UnknownBudgetIsAnError(t *testing.T) {
	serve(t, http.StatusNotFound, `{"status":"error","message":"Budget not found"}`)
	deleteBudgetID = "missing"

	out, err := run(t, runDeleteCommand)
	if err == nil || !strings.Contains(err.Error(), "Budget not found") {
		t.Fatalf("expected the gateway's message, got error %v and output %q", err, out)
	}
}

// A split budget's amount is for each value, so the table says what it is split by.
func TestRunListCommand_ShowsWhatABudgetIsSplitBy(t *testing.T) {
	split := strings.Replace(budgetBody, `"action":"block"`, `"action":"block","splitBy":{"type":"apiKey"}`, 1)
	serve(t, http.StatusOK, `{"status":"success","count":2,"budgets":[`+budgetBody+`,`+split+`]}`)

	out, err := run(t, runListCommand)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	rows := strings.Split(strings.TrimSpace(out), "\n")
	if len(rows) != 3 || !strings.Contains(rows[0], "SPLIT_BY") ||
		strings.Fields(rows[1])[4] != "-" || strings.Fields(rows[2])[4] != "apiKey" {
		t.Fatalf("expected a SPLIT_BY column holding - and apiKey, got:\n%s", out)
	}
}
