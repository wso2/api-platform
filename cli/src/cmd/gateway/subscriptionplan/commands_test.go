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

package subscriptionplan

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/config"
	"github.com/wso2/api-platform/cli/internal/gateway"
	"github.com/wso2/api-platform/cli/test/testutil"
	"github.com/wso2/api-platform/cli/utils"
)

var requestCount = []interface{}{map[string]interface{}{"type": "request-count"}}

func TestBuildUpdatePayload(t *testing.T) {
	tests := []struct {
		name    string
		spec    map[string]interface{}
		flags   map[string]interface{}
		want    map[string]interface{}
		wantErr string
	}{
		{
			name: "the file's spec is sent",
			spec: map[string]interface{}{"planName": "Gold", "conditions": requestCount},
			want: map[string]interface{}{"planName": "Gold", "conditions": requestCount},
		},
		{
			name:  "a flag overrides the file",
			spec:  map[string]interface{}{"planName": "Gold", "status": "ACTIVE"},
			flags: map[string]interface{}{"status": "INACTIVE"},
			want:  map[string]interface{}{"planName": "Gold", "status": "INACTIVE"},
		},
		{
			name:  "flags alone, as before",
			flags: map[string]interface{}{"throttleLimitCount": 2000, "throttleLimitUnit": "Hour"},
			want:  map[string]interface{}{"throttleLimitCount": 2000, "throttleLimitUnit": "Hour"},
		},
		{
			name: "an empty conditions list is sent, to remove every condition",
			spec: map[string]interface{}{"conditions": []interface{}{}},
			want: map[string]interface{}{"conditions": []interface{}{}},
		},
		{
			name:    "conditions with a throttle limit flag",
			spec:    map[string]interface{}{"conditions": requestCount},
			flags:   map[string]interface{}{"throttleLimitCount": 2000},
			wantErr: "send conditions or throttleLimitCount, not both",
		},
		{
			name:    "conditions with throttle limit fields in the file",
			spec:    map[string]interface{}{"conditions": requestCount, "throttleLimitUnit": "Min"},
			wantErr: "send conditions or throttleLimitUnit, not both",
		},
		{
			name:    "conditions with stopOnQuotaReach",
			spec:    map[string]interface{}{"conditions": requestCount},
			flags:   map[string]interface{}{"stopOnQuotaReach": false},
			wantErr: "send conditions or stopOnQuotaReach, not both",
		},
		{
			name:    "nothing to update",
			wantErr: "no fields to update",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildUpdatePayload(tt.spec, tt.flags)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("expected an error containing %q, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("unexpected payload: got %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestPlanConditions(t *testing.T) {
	conditions := func(js string) []PlanCondition {
		var c []PlanCondition
		if err := json.Unmarshal([]byte(js), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	tests := []struct {
		name string
		plan SubscriptionPlan
		want string
	}{
		{
			name: "every condition is shown, with all its windows",
			plan: SubscriptionPlan{Conditions: conditions(`[
				{"id":"requests","type":"request-count","params":{"limits":[{"count":1000,"timeAmount":1,"timeUnit":"HOUR"},{"count":20000,"timeAmount":1,"timeUnit":"DAY"}],"onExceed":"reject"}},
				{"id":"tool-calls","type":"tool-call-count","params":{"limits":[{"count":50,"timeAmount":5,"timeUnit":"MINUTE"}],"onExceed":"allow"}},
				{"id":"tokens","type":"token-count","params":{"limits":[{"count":100000,"timeAmount":1,"timeUnit":"MONTH"}],"tokenType":"total"}},
				{"id":"quota","type":"custom","params":{"limits":"not the built-in shape"}}]`)},
			want: "requests 1000/hour, 20000/day; tool-calls 50/5 minutes (allow); tokens (total) 100000/month; quota (custom)",
		},
		{
			name: "a plan from a gateway controller without conditions shows none",
			plan: SubscriptionPlan{ThrottleLimitCount: 1000, ThrottleLimitUnit: "Min"},
			want: "",
		},
		{
			name: "an unlimited plan shows nothing",
			plan: SubscriptionPlan{Conditions: []PlanCondition{}},
			want: "",
		},
		{
			name: "a built-in condition without limits shows its name",
			plan: SubscriptionPlan{Conditions: conditions(`[{"type":"request-count","params":{}}]`)},
			want: "request-count",
		},
		{
			name: "a condition whose params are not an object shows its name",
			plan: SubscriptionPlan{Conditions: conditions(`[{"id":"requests","type":"request-count","params":null}]`)},
			want: "requests",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := planConditions(tt.plan); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// The THROTTLE_LIMIT column is unchanged: the same text as before for every plan.
func TestThrottleLimit_Unchanged(t *testing.T) {
	for _, tt := range []struct {
		plan SubscriptionPlan
		want string
	}{
		{SubscriptionPlan{ThrottleLimitCount: 1000, ThrottleLimitUnit: "Min"}, "1000/Min"},
		{SubscriptionPlan{ThrottleLimitUnit: "Hour"}, "0/Hour"},
		{SubscriptionPlan{}, ""},
	} {
		if got := throttleLimit(tt.plan); got != tt.want {
			t.Fatalf("throttleLimit(%+v) = %q, want %q", tt.plan, got, tt.want)
		}
	}
}

func TestRunList_ColumnsStayInPlaceWithConditionsLast(t *testing.T) {
	for _, tt := range []struct {
		name, response string
		wantRow        []string
	}{
		{
			name:     "a gateway controller from before plan conditions",
			response: `{"count":1,"subscriptionPlans":[{"id":"p1","planName":"Bronze","billingPlan":"FREE","throttleLimitCount":1000,"throttleLimitUnit":"Min","status":"ACTIVE","createdAt":"2026-01-01T00:00:00Z"}]}`,
			wantRow:  []string{"p1", "Bronze", "FREE", "1000/Min", "ACTIVE", "2026-01-01T00:00:00Z"},
		},
		{
			name:     "a current gateway controller",
			response: `{"count":1,"subscriptionPlans":[{"id":"p1","planName":"Gold","billingPlan":"FREE","throttleLimitCount":1000,"throttleLimitUnit":"Hour","status":"ACTIVE","createdAt":"2026-01-01T00:00:00Z","conditions":[{"id":"requests","type":"request-count","params":{"limits":[{"count":1000,"timeAmount":1,"timeUnit":"HOUR"}]}},{"id":"tool-calls","type":"tool-call-count","params":{"limits":[{"count":50,"timeAmount":1,"timeUnit":"DAY"}]}}]}]}`,
			wantRow:  []string{"p1", "Gold", "FREE", "1000/Hour", "ACTIVE", "2026-01-01T00:00:00Z", "requests", "1000/hour;", "tool-calls", "50/day"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			testutil.WithTempHome(t)
			server := testutil.NewGatewayServer(t, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tt.response))
			})
			writeGatewayConfig(t, server.URL)
			cmd := &cobra.Command{}
			gateway.AddSelectionFlags(cmd)
			out := captureStdout(t, func() {
				if err := runListCommand(cmd); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) != 2 {
				t.Fatalf("expected a header and one row, got %q", out)
			}
			if got := strings.Fields(lines[0]); !reflect.DeepEqual(got, []string{"ID", "PLAN_NAME", "BILLING_PLAN", "THROTTLE_LIMIT", "STATUS", "CREATED_AT", "CONDITIONS"}) {
				t.Fatalf("unexpected header %q", got)
			}
			if got := strings.Fields(lines[1]); !reflect.DeepEqual(got, tt.wantRow) {
				t.Fatalf("unexpected row %q, want %q", got, tt.wantRow)
			}
		})
	}
}

// Every flag the update command had keeps its name, so existing scripts keep working.
func TestUpdateCommand_KeepsItsFlags(t *testing.T) {
	for _, name := range []string{utils.FlagID, utils.FlagPlanName, utils.FlagBillingPlan, utils.FlagStopOnQuotaReach,
		utils.FlagThrottleLimitCount, utils.FlagThrottleLimitUnit, utils.FlagExpiryTime, utils.FlagStatus} {
		if updateCmd.Flags().Lookup(name) == nil {
			t.Fatalf("update lost its --%s flag", name)
		}
	}
	if createCmd.Flags().Lookup(utils.FlagFile) == nil {
		t.Fatal("create lost its --file flag")
	}
}

// fakeGateway is a gateway controller for one test: POST and PUT answer status and write, a GET
// of the plan list answers list and a GET of one plan answers get, DELETE answers deleteStatus.
// It keeps the last POST or PUT body and every call made.
type fakeGateway struct {
	status       int
	write        string
	list         string
	get          string
	deleteStatus int

	body  map[string]interface{}
	calls []string
}

func (g *fakeGateway) serve(t *testing.T) *fakeGateway {
	t.Helper()
	if g.list == "" {
		g.list = `{"count":1,"subscriptionPlans":[` + g.write + `]}`
	}
	if g.get == "" {
		g.get = g.write
	}
	if g.deleteStatus == 0 {
		g.deleteStatus = http.StatusNoContent
	}
	server := testutil.NewGatewayServer(t, func(w http.ResponseWriter, req *http.Request) {
		g.calls = append(g.calls, req.Method+" "+req.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodPost || req.Method == http.MethodPut:
			raw, _ := io.ReadAll(req.Body)
			g.body = map[string]interface{}{}
			_ = json.Unmarshal(raw, &g.body)
			w.WriteHeader(g.status)
			_, _ = w.Write([]byte(g.write))
		case req.Method == http.MethodDelete:
			w.WriteHeader(g.deleteStatus)
		case strings.HasSuffix(req.URL.Path, "/subscription-plans"):
			_, _ = w.Write([]byte(g.list))
		default:
			_, _ = w.Write([]byte(g.get))
		}
	})
	writeGatewayConfig(t, server.URL)
	return g
}

func (g *fakeGateway) called(method string) bool {
	for _, c := range g.calls {
		if strings.HasPrefix(c, method+" ") {
			return true
		}
	}
	return false
}

// planServer is a fakeGateway whose writes answer status and response, and whose reads answer
// response too.
func planServer(t *testing.T, status int, response string) *fakeGateway {
	return (&fakeGateway{status: status, write: response}).serve(t)
}

const (
	oldGatewayPlan     = `{"id":"gold-plan","planName":"Gold","throttleLimitCount":2000,"throttleLimitUnit":"Hour","status":"ACTIVE"}`
	currentGatewayPlan = `{"id":"gold-plan","planName":"Gold","throttleLimitCount":2000,"throttleLimitUnit":"Hour","status":"ACTIVE","conditions":[]}`
	conditionsCR       = `apiVersion: gateway.api-platform.wso2.com/v1
kind: SubscriptionPlan
metadata:
  name: gold
spec:
  planName: Gold
  conditions:
    - type: tool-call-count
      params:
        limits:
          - { count: 50, timeAmount: 1, timeUnit: DAY }
`
	legacyCR = `apiVersion: gateway.api-platform.wso2.com/v1
kind: SubscriptionPlan
metadata:
  name: gold
spec:
  planName: Gold
  stopOnQuotaReach: true
  throttleLimitCount: 2000
  throttleLimitUnit: Hour
`
)

// An update with the old flags sends exactly the body it sent before, and works against a
// gateway controller from before plan conditions as well as a current one.
func TestRunUpdate_OldFlagsSendTheSameBody(t *testing.T) {
	for _, response := range []string{oldGatewayPlan, currentGatewayPlan} {
		testutil.WithTempHome(t)
		body := planServer(t, http.StatusOK, response)
		cmd := newPlanUpdateTestCommand(t, "gold-plan", "")
		for flag, value := range map[string]string{utils.FlagThrottleLimitCount: "2000", utils.FlagThrottleLimitUnit: " Hour ", utils.FlagStopOnQuotaReach: "true"} {
			if err := cmd.Flags().Set(flag, value); err != nil {
				t.Fatal(err)
			}
		}
		if err := runUpdateCommand(cmd); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := map[string]interface{}{"throttleLimitCount": 2000.0, "throttleLimitUnit": "Hour", "stopOnQuotaReach": true}
		if !reflect.DeepEqual(body.body, want) {
			t.Fatalf("got body %#v, want %#v", body.body, want)
		}
	}
}

// A gateway controller from before plan conditions is asked first, and nothing is sent to it.
func TestRunUpdate_ConditionsOnAGatewayWithoutThem(t *testing.T) {
	testutil.WithTempHome(t)
	g := planServer(t, http.StatusOK, oldGatewayPlan)
	err := runUpdateCommand(newPlanUpdateTestCommand(t, "gold-plan", writePlanFile(t, conditionsCR)))
	if err == nil || !strings.Contains(err.Error(), "does not support plan conditions, so nothing was sent") {
		t.Fatalf("expected the update to be refused before sending, got %v", err)
	}
	if g.called(http.MethodPut) {
		t.Fatalf("nothing should have been sent, got %v", g.calls)
	}
}

// conditions that aren't a list still count as sent: a gateway from before plan conditions would
// ignore them and report success, so it is asked first.
func TestRunUpdate_MappingConditionsOnAGatewayWithoutThem(t *testing.T) {
	testutil.WithTempHome(t)
	g := planServer(t, http.StatusOK, oldGatewayPlan)
	file := writePlanFile(t, "apiVersion: gateway.api-platform.wso2.com/v1\nkind: SubscriptionPlan\nmetadata:\n  name: gold\nspec:\n  conditions:\n    type: request-count\n")
	err := runUpdateCommand(newPlanUpdateTestCommand(t, "gold-plan", file))
	if err == nil || !strings.Contains(err.Error(), "does not support plan conditions, so nothing was sent") {
		t.Fatalf("expected the update to be refused before sending, got %v", err)
	}
	if g.called(http.MethodPut) {
		t.Fatalf("nothing should have been sent, got %v", g.calls)
	}
}

func TestSendsConditions(t *testing.T) {
	for name, tc := range map[string]struct {
		payload map[string]interface{}
		want    bool
	}{
		"absent":  {map[string]interface{}{"planName": "Gold"}, false},
		"null":    {map[string]interface{}{"conditions": nil}, false},
		"empty":   {map[string]interface{}{"conditions": []interface{}{}}, false},
		"list":    {map[string]interface{}{"conditions": []interface{}{map[string]interface{}{"type": "request-count"}}}, true},
		"mapping": {map[string]interface{}{"conditions": map[string]interface{}{"type": "request-count"}}, true},
		"string":  {map[string]interface{}{"conditions": "request-count"}, true},
	} {
		if got := sendsConditions(tc.payload); got != tc.want {
			t.Errorf("%s: sendsConditions = %v, want %v", name, got, tc.want)
		}
	}
}

// When the plan can't be read first, the update is sent, and dropped conditions are still reported.
func TestRunUpdate_ConditionsDroppedAfterAFailedCheck(t *testing.T) {
	testutil.WithTempHome(t)
	g := (&fakeGateway{status: http.StatusOK, write: oldGatewayPlan, get: `{"status":"error"}`}).serve(t)
	err := runUpdateCommand(newPlanUpdateTestCommand(t, "gold-plan", writePlanFile(t, conditionsCR)))
	if err == nil || !strings.Contains(err.Error(), "its conditions are unchanged") {
		t.Fatalf("expected the dropped conditions to be reported, got %v", err)
	}
	if !g.called(http.MethodPut) {
		t.Fatalf("expected the update to be sent, got %v", g.calls)
	}
}

// conditions: [] asks for no conditions, which a gateway without conditions already has.
func TestRunUpdate_EmptyConditionsOnAGatewayWithoutThem(t *testing.T) {
	testutil.WithTempHome(t)
	planServer(t, http.StatusOK, oldGatewayPlan)
	file := writePlanFile(t, "apiVersion: gateway.api-platform.wso2.com/v1\nkind: SubscriptionPlan\nmetadata:\n  name: gold\nspec:\n  conditions: []\n")
	if err := runUpdateCommand(newPlanUpdateTestCommand(t, "gold-plan", file)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunUpdate_ConditionsOnACurrentGateway(t *testing.T) {
	testutil.WithTempHome(t)
	planServer(t, http.StatusOK, currentGatewayPlan)
	if err := runUpdateCommand(newPlanUpdateTestCommand(t, "gold-plan", writePlanFile(t, conditionsCR))); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// A legacy CR file is sent as it is, and is fine on either gateway controller.
func TestRunUpdate_LegacyFileOnEitherGateway(t *testing.T) {
	for _, response := range []string{oldGatewayPlan, currentGatewayPlan} {
		testutil.WithTempHome(t)
		body := planServer(t, http.StatusOK, response)
		if err := runUpdateCommand(newPlanUpdateTestCommand(t, "gold-plan", writePlanFile(t, legacyCR))); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := map[string]interface{}{"planName": "Gold", "stopOnQuotaReach": true, "throttleLimitCount": 2000.0, "throttleLimitUnit": "Hour"}
		if !reflect.DeepEqual(body.body, want) {
			t.Fatalf("got body %#v, want %#v", body.body, want)
		}
	}
}

func TestRunCreate_OnEitherGateway(t *testing.T) {
	for _, tt := range []struct {
		name, cr, response string
	}{
		{name: "legacy CR, old gateway", cr: legacyCR, response: oldGatewayPlan},
		{name: "legacy CR, current gateway", cr: legacyCR, response: currentGatewayPlan},
		{name: "conditions, current gateway", cr: conditionsCR, response: currentGatewayPlan},
	} {
		t.Run(tt.name, func(t *testing.T) {
			testutil.WithTempHome(t)
			g := planServer(t, http.StatusCreated, tt.response)
			createFilePath = writePlanFile(t, tt.cr)
			t.Cleanup(func() { createFilePath = "" })
			if err := runCreateCommand(newCreateTestCommand()); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if g.body["planName"] != "Gold" {
				t.Fatalf("the CR spec was not sent: %#v", g.body)
			}
			if g.called(http.MethodDelete) {
				t.Fatalf("nothing should be deleted, got %v", g.calls)
			}
		})
	}
}

// A gateway controller from before plan conditions that has plans is asked first, and nothing is created.
func TestRunCreate_ConditionsOnAGatewayWithoutThem(t *testing.T) {
	testutil.WithTempHome(t)
	g := planServer(t, http.StatusCreated, oldGatewayPlan)
	createFilePath = writePlanFile(t, conditionsCR)
	t.Cleanup(func() { createFilePath = "" })
	err := runCreateCommand(newCreateTestCommand())
	if err == nil || !strings.Contains(err.Error(), "nothing was sent") {
		t.Fatalf("expected the create to be refused before sending, got %v", err)
	}
	if g.called(http.MethodPost) {
		t.Fatalf("nothing should have been created, got %v", g.calls)
	}
}

// One without plans can't be asked: the plan it creates without its conditions is removed again.
func TestRunCreate_ConditionsDroppedByAnEmptyOldGateway(t *testing.T) {
	for _, tt := range []struct {
		name         string
		deleteStatus int
		wantErr      string
	}{
		{"removed again", http.StatusNoContent, "so the plan was removed again and nothing was created"},
		{"removing it fails", http.StatusInternalServerError, `plan "gold-plan" exists without its conditions`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			testutil.WithTempHome(t)
			g := (&fakeGateway{status: http.StatusCreated, write: oldGatewayPlan, list: `{"count":0,"subscriptionPlans":[]}`, deleteStatus: tt.deleteStatus}).serve(t)
			createFilePath = writePlanFile(t, conditionsCR)
			t.Cleanup(func() { createFilePath = "" })
			err := runCreateCommand(newCreateTestCommand())
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected an error containing %q, got %v", tt.wantErr, err)
			}
			if len(g.calls) != 3 || !strings.HasPrefix(g.calls[0], "GET ") || !strings.HasSuffix(g.calls[0], "/subscription-plans") ||
				!strings.HasPrefix(g.calls[1], "POST ") || g.calls[2] != "DELETE "+strings.TrimPrefix(strings.TrimPrefix(g.calls[1], "POST "), "")+"/gold-plan" {
				t.Fatalf("expected GET list, POST, DELETE of the new plan; got %v", g.calls)
			}
		})
	}
}

func TestRunCreate_RefusesConditionsWithThrottleFields(t *testing.T) {
	testutil.WithTempHome(t)
	g := planServer(t, http.StatusCreated, currentGatewayPlan)
	createFilePath = writePlanFile(t, conditionsCR+"  throttleLimitCount: 5\n  throttleLimitUnit: Min\n")
	t.Cleanup(func() { createFilePath = "" })
	if err := runCreateCommand(newCreateTestCommand()); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("expected conditions with throttle fields to be refused, got %v", err)
	}
	if len(g.calls) != 0 {
		t.Fatalf("nothing should have been sent, got %v", g.calls)
	}
}

func newCreateTestCommand() *cobra.Command {
	cmd := &cobra.Command{}
	gateway.AddSelectionFlags(cmd)
	return cmd
}

// The CR's conditions reach the gateway as written: numbers stay integers and params stay objects,
// from a YAML file and from a JSON one.
func TestConditionsAreSentAsWritten(t *testing.T) {
	want := []interface{}{map[string]interface{}{
		"type": "tool-call-count",
		"params": map[string]interface{}{
			"limits":   []interface{}{map[string]interface{}{"count": json.Number("50"), "timeAmount": json.Number("1"), "timeUnit": "DAY"}},
			"onExceed": "reject",
		},
	}}
	yamlCR := conditionsCR + "        onExceed: reject\n"
	jsonCR := `{"apiVersion":"gateway.api-platform.wso2.com/v1","kind":"SubscriptionPlan","metadata":{"name":"gold"},` +
		`"spec":{"planName":"Gold","conditions":[{"type":"tool-call-count","params":{"limits":[{"count":50,"timeAmount":1,"timeUnit":"DAY"}],"onExceed":"reject"}}]}}`
	for name, file := range map[string]func(t *testing.T) string{
		"yaml": func(t *testing.T) string { return writePlanFile(t, yamlCR) },
		"json": func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "subscription-plan.json")
			if err := os.WriteFile(path, []byte(jsonCR), 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.WithTempHome(t)
			var raw []byte
			server := testutil.NewGatewayServer(t, func(w http.ResponseWriter, req *http.Request) {
				raw, _ = io.ReadAll(req.Body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(currentGatewayPlan))
			})
			writeGatewayConfig(t, server.URL)
			if err := runUpdateCommand(newPlanUpdateTestCommand(t, "gold-plan", file(t))); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if strings.Contains(string(raw), "50.0") || strings.Contains(string(raw), "e+") {
				t.Fatalf("a count was not sent as an integer: %s", raw)
			}
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.UseNumber()
			var body map[string]interface{}
			if err := dec.Decode(&body); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(body["conditions"], want) {
				t.Fatalf("got conditions %#v, want %#v", body["conditions"], want)
			}
		})
	}
}

// conditions: null in a file is sent as null: a current gateway refuses it with its own
// message, which the CLI shows, and the throttle limit flags still cannot go with it.
func TestRunUpdate_NullConditions(t *testing.T) {
	testutil.WithTempHome(t)
	body := planServer(t, http.StatusBadRequest, `{"status":"error","message":"conditions must be an array; send [] for a plan with no conditions"}`)
	file := writePlanFile(t, "apiVersion: gateway.api-platform.wso2.com/v1\nkind: SubscriptionPlan\nmetadata:\n  name: gold\nspec:\n  conditions:\n")
	err := runUpdateCommand(newPlanUpdateTestCommand(t, "gold-plan", file))
	if err == nil || !strings.Contains(err.Error(), "send [] for a plan with no conditions") {
		t.Fatalf("expected the gateway's message, got %v", err)
	}
	if v, ok := body.body["conditions"]; !ok || v != nil {
		t.Fatalf("expected conditions to be sent as null, got %#v", body.body)
	}
	cmd := newPlanUpdateTestCommand(t, "gold-plan", file)
	if err := cmd.Flags().Set(utils.FlagThrottleLimitCount, "5"); err != nil {
		t.Fatal(err)
	}
	if err := runUpdateCommand(cmd); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("expected conditions: null with a throttle flag to be refused, got %v", err)
	}
}

func TestConditionsIgnored(t *testing.T) {
	for body, want := range map[string]bool{
		oldGatewayPlan:        true,
		currentGatewayPlan:    false,
		`{"conditions":null}`: false,
		``:                    false,
		`not json`:            false,
	} {
		if got := conditionsIgnored([]byte(body)); got != want {
			t.Fatalf("conditionsIgnored(%q) = %v, want %v", body, got, want)
		}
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

func TestRunUpdate_SendsTheFileSpecWithFlagsOnTop(t *testing.T) {
	testutil.WithTempHome(t)
	var method, path string
	var body map[string]interface{}
	server := testutil.NewGatewayServer(t, func(w http.ResponseWriter, req *http.Request) {
		method, path = req.Method, req.URL.Path
		raw, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(currentGatewayPlan))
	})
	writeGatewayConfig(t, server.URL)
	file := writePlanFile(t, `apiVersion: gateway.api-platform.wso2.com/v1
kind: SubscriptionPlan
metadata:
  name: gold
spec:
  planName: Gold
  conditions:
    - type: tool-call-count
      params:
        limits:
          - { count: 50, timeAmount: 1, timeUnit: DAY }
`)
	cmd := newPlanUpdateTestCommand(t, "gold-plan", file)
	if err := cmd.Flags().Set(utils.FlagStatus, "INACTIVE"); err != nil {
		t.Fatal(err)
	}
	if err := runUpdateCommand(cmd); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if method != http.MethodPut || !strings.HasSuffix(path, "/subscription-plans/gold-plan") {
		t.Fatalf("unexpected request %s %s", method, path)
	}
	conditions, _ := body["conditions"].([]interface{})
	if body["planName"] != "Gold" || body["status"] != "INACTIVE" || len(conditions) != 1 {
		t.Fatalf("unexpected body %#v", body)
	}
}

func TestRunUpdate_ShowsTheGatewayMessage(t *testing.T) {
	testutil.WithTempHome(t)
	server := testutil.NewGatewayServer(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":"error","message":"a plan has at most one request-count condition"}`))
	})
	writeGatewayConfig(t, server.URL)
	cmd := newPlanUpdateTestCommand(t, "gold-plan", "")
	if err := cmd.Flags().Set(utils.FlagStatus, "ACTIVE"); err != nil {
		t.Fatal(err)
	}
	err := runUpdateCommand(cmd)
	if err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "at most one request-count condition") {
		t.Fatalf("expected the 400 status and the gateway's message, got %v", err)
	}
}

func TestRunCreate_ShowsTheGatewayMessage(t *testing.T) {
	testutil.WithTempHome(t)
	server := testutil.NewGatewayServer(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":"error","message":"unknown condition type"}`))
	})
	writeGatewayConfig(t, server.URL)
	createFilePath = writePlanFile(t, `apiVersion: gateway.api-platform.wso2.com/v1
kind: SubscriptionPlan
metadata:
  name: gold
spec:
  planName: Gold
`)
	t.Cleanup(func() { createFilePath = "" })
	cmd := &cobra.Command{}
	gateway.AddSelectionFlags(cmd)
	err := runCreateCommand(cmd)
	if err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "unknown condition type") {
		t.Fatalf("expected the 400 status and the gateway's message, got %v", err)
	}
}

// newPlanUpdateTestCommand registers the update flags on a fresh command, bound to the
// package variables runUpdateCommand reads, so each test starts from their defaults.
func newPlanUpdateTestCommand(t *testing.T, id, file string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{}
	gateway.AddSelectionFlags(cmd)
	utils.AddStringFlag(cmd, utils.FlagID, &updatePlanID, "", "")
	utils.AddStringFlag(cmd, utils.FlagFile, &updateFilePath, "", "")
	utils.AddStringFlag(cmd, utils.FlagPlanName, &updatePlanName, "", "")
	utils.AddStringFlag(cmd, utils.FlagBillingPlan, &updateBillingPlan, "", "")
	utils.AddBoolFlag(cmd, utils.FlagStopOnQuotaReach, &updateStopOnQuotaReach, false, "")
	utils.AddIntFlag(cmd, utils.FlagThrottleLimitCount, &updateThrottleLimitCount, 0, "")
	utils.AddStringFlag(cmd, utils.FlagThrottleLimitUnit, &updateThrottleLimitUnit, "", "")
	utils.AddStringFlag(cmd, utils.FlagExpiryTime, &updateExpiryTime, "", "")
	utils.AddStringFlag(cmd, utils.FlagStatus, &updateStatus, "", "")
	if err := cmd.Flags().Set(utils.FlagID, id); err != nil {
		t.Fatal(err)
	}
	if file != "" {
		if err := cmd.Flags().Set(utils.FlagFile, file); err != nil {
			t.Fatal(err)
		}
	}
	return cmd
}

func writePlanFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "subscription-plan.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeGatewayConfig(t *testing.T, serverURL string) {
	t.Helper()
	testutil.WriteCLIConfig(t, &config.Config{
		CurrentPlatform: "default",
		Platforms: map[string]*config.Platform{
			"default": {
				Gateways: map[string]*config.Gateway{
					"test-gateway": {
						Server: serverURL,
						Auth:   config.AuthConfig{Type: "none"},
					},
				},
				ActiveGateway: "test-gateway",
			},
		},
	})
}
