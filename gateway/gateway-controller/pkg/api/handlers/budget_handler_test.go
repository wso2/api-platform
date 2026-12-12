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

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/budgetspend"
	commonmodels "github.com/wso2/api-platform/common/models"
	"github.com/wso2/api-platform/gateway/common/counterproto"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/audit"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/counters"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/budget"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

const testBudgetBody = `{
  "apiVersion": "gateway.choreolabs.com/v1",
  "kind": "Budget",
  "metadata": {"name": "research-team-monthly"},
  "spec": {
    "limit": {"amount": "500.00", "period": "month", "action": "block"},
    "filters": [{"type": "attribute", "expression": "'research' in request.Auth.Claims[\"groups\"]"}]
  }
}`

func newBudgetTestServer(t *testing.T) *APIServer {
	t.Helper()
	metrics.Init()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := storage.NewStorage(storage.BackendConfig{
		Type:       "sqlite",
		SQLitePath: filepath.Join(t.TempDir(), "gateway.db"),
		GatewayID:  "test-gateway",
	}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	publisher := utils.NewBudgetPublisher(db.(storage.BudgetStore), newTestLazyResourceManager())
	return &APIServer{
		db: db, logger: logger, store: storage.NewConfigStore(),
		budgetPublisher: publisher, budgetsEnabled: true,
		budgetService: budget.NewService(db.(budget.Store), publisher, &mockEventHub{}, "test-gateway", logger),
	}
}

// With budgets off (ai_cost.budgets.enabled), the budget API is not there: every
// operation answers 404 and nothing is stored.
func TestBudgetAPIAnswers404WhenBudgetsAreDisabled(t *testing.T) {
	server := newBudgetTestServer(t)
	server.budgetsEnabled = false
	rec := postBudget(server, `{"apiVersion":"gateway.choreolabs.com/v1","kind":"Budget","metadata":{"name":"x"},"spec":{"limit":{"amount":"1","period":"day","action":"allow"}}}`)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), budget.MsgNotEnabled)

	list := httptest.NewRecorder()
	server.ListBudgets(list, httptest.NewRequest(http.MethodGet, "/budgets", nil))
	assert.Equal(t, http.StatusNotFound, list.Code)
	stored, err := server.budgetService.List()
	require.NoError(t, err)
	assert.Empty(t, stored)
}

func postBudget(server *APIServer, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/budgets", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	server.CreateBudget(rec, req)
	return rec
}

// An oversized body is refused with 413 before it is read whole, as the other write
// handlers do, and changes nothing.
func TestBudgetWrites_RefuseAnOversizedBody(t *testing.T) {
	oversized := `{"padding": "` + strings.Repeat("x", maxBudgetRequestBodyBytes) + `"}`

	t.Run("create", func(t *testing.T) {
		server := newBudgetTestServer(t)

		rec := postBudget(server, oversized)

		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
		stored, err := server.budgetService.List()
		require.NoError(t, err)
		assert.Empty(t, stored)
	})

	t.Run("update", func(t *testing.T) {
		server := newBudgetTestServer(t)
		require.Equal(t, http.StatusCreated, postBudget(server, testBudgetBody).Code)

		rec := budgetRequest(server, http.MethodPut, "research-team-monthly", oversized)

		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
		got := budgetRequest(server, http.MethodGet, "research-team-monthly", "")
		assert.Equal(t, http.StatusOK, got.Code, "the stored budget is untouched")
	})
}

func TestCreateBudget_Created(t *testing.T) {
	server := newBudgetTestServer(t)

	rec := postBudget(server, testBudgetBody)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var got api.Budget
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "research-team-monthly", got.Metadata.Name)
	assert.Equal(t, api.BudgetKindBudget, got.Kind)
	assert.Equal(t, 100, *got.Spec.Limit.BlockAt)
	require.NotNil(t, got.Status)
	assert.Equal(t, "research-team-monthly", *got.Status.Id)
	assert.NotNil(t, got.Status.CreatedAt)
	assert.NotContains(t, rec.Body.String(), `"deployedAt"`, "a budget is not deployed or undeployed")
	assert.NotContains(t, rec.Body.String(), `"state"`, "spec.status says whether it is enforced")
}

func TestCreateBudget_ValidationErrorsListFields(t *testing.T) {
	server := newBudgetTestServer(t)
	body := strings.Replace(testBudgetBody, `"type": "attribute"`, `"type": "team"`, 1)

	rec := postBudget(server, body)

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	var got api.ErrorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.NotNil(t, got.Errors)
	require.NotEmpty(t, *got.Errors)
	assert.Equal(t, "spec.filters[0].type", *(*got.Errors)[0].Field)
	assert.Equal(t, budget.MsgFilter, *(*got.Errors)[0].Message)
}

func budgetRequest(server *APIServer, method, id, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/budgets/"+id, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	switch method {
	case http.MethodGet:
		server.GetBudget(rec, req, id)
	case http.MethodPut:
		server.UpdateBudget(rec, req, id)
	case http.MethodDelete:
		server.DeleteBudget(rec, req, id)
	}
	return rec
}

func TestBudgetCRUD(t *testing.T) {
	server := newBudgetTestServer(t)
	require.Equal(t, http.StatusCreated, postBudget(server, testBudgetBody).Code)

	// List
	req := httptest.NewRequest(http.MethodGet, "/budgets", nil)
	rec := httptest.NewRecorder()
	server.ListBudgets(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list struct {
		Count   int          `json:"count"`
		Budgets []api.Budget `json:"budgets"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.Equal(t, 1, list.Count)

	// Get
	rec = budgetRequest(server, http.MethodGet, "research-team-monthly", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusNotFound, budgetRequest(server, http.MethodGet, "missing", "").Code)

	// Update: an editable field changes, a fixed one is refused.
	rec = budgetRequest(server, http.MethodPut, "research-team-monthly", strings.Replace(testBudgetBody, `"500.00"`, `"600.00"`, 1))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got api.Budget
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "600.00", got.Spec.Limit.Amount)

	rec = budgetRequest(server, http.MethodPut, "research-team-monthly", strings.Replace(testBudgetBody, `"period": "month"`, `"period": "day"`, 1))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "spec.limit.period")

	// Delete
	assert.Equal(t, http.StatusOK, budgetRequest(server, http.MethodDelete, "research-team-monthly", "").Code)
	assert.Equal(t, http.StatusNotFound, budgetRequest(server, http.MethodDelete, "research-team-monthly", "").Code)
}

func TestCreateBudget_DuplicateNameConflicts(t *testing.T) {
	server := newBudgetTestServer(t)
	require.Equal(t, http.StatusCreated, postBudget(server, testBudgetBody).Code)

	rec := postBudget(server, testBudgetBody)

	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
}

// failingBudgetPublisher stands in for a policy-engine update that cannot be made.
type failingBudgetPublisher struct{}

func (failingBudgetPublisher) Publish(string) error { return errors.New("snapshot failed") }

// A budget is saved before it is published, so one whose publish fails is stored although the
// answer is an error, and the publisher's own text is not shown.
func TestCreateBudget_PublishFailureAnswers500AfterTheBudgetIsSaved(t *testing.T) {
	server := newBudgetTestServer(t)
	server.budgetService = budget.NewService(server.db.(budget.Store), failingBudgetPublisher{}, &mockEventHub{}, "test-gateway", server.logger)

	rec := postBudget(server, testBudgetBody)

	assert.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), budget.ErrPublish.Error())
	assert.NotContains(t, rec.Body.String(), "snapshot failed")
	stored, err := server.budgetService.List()
	require.NoError(t, err)
	assert.Len(t, stored, 1)
}

func TestConfigDumpListsBudgets(t *testing.T) {
	server := newBudgetTestServer(t)
	require.Equal(t, http.StatusCreated, postBudget(server, testBudgetBody).Code)
	paused := strings.NewReplacer(`"research-team-monthly"`, `"paused-daily"`, `"limit":`, `"status": "inactive", "limit":`).Replace(testBudgetBody)
	require.Equal(t, http.StatusCreated, postBudget(server, paused).Code)

	dump, err := server.BuildConfigDumpResponse(server.logger)

	require.NoError(t, err)
	require.NotNil(t, dump.Budgets)
	budgets := *dump.Budgets
	require.Len(t, budgets, 2)
	assert.Equal(t, 2, *dump.Statistics.TotalBudgets)
	// Name order; only the active budget is enforced.
	assert.Equal(t, "paused-daily", (*budgets[0].Configuration)["metadata"].(map[string]interface{})["name"])
	assert.False(t, *budgets[0].Metadata.Enforced)
	assert.Equal(t, "research-team-monthly", (*budgets[1].Configuration)["metadata"].(map[string]interface{})["name"])
	assert.True(t, *budgets[1].Metadata.Enforced)
	assert.Equal(t, "gateway_api", *budgets[1].Metadata.Origin)
	assert.Equal(t, "500.00", (*budgets[1].Configuration)["spec"].(map[string]interface{})["limit"].(map[string]interface{})["amount"])
	assert.NotNil(t, budgets[1].Id)
}

// With budgets off, the config dump has no budgets list and no budget count.
func TestConfigDumpHasNoBudgetsWhenBudgetsAreOff(t *testing.T) {
	server := newBudgetTestServer(t)
	server.budgetsEnabled = false

	dump, err := server.BuildConfigDumpResponse(server.logger)

	require.NoError(t, err)
	assert.Nil(t, dump.Budgets)
	assert.Nil(t, dump.Statistics.TotalBudgets)
}

// budgetReadSpy counts the reads of budgets from the database.
type budgetReadSpy struct {
	storage.Storage
	storage.BudgetStore
	reads atomic.Int32
}

func (s *budgetReadSpy) GetAllBudgets() ([]*models.StoredConfig, error) {
	s.reads.Add(1)
	return s.BudgetStore.GetAllBudgets()
}

func (s *budgetReadSpy) GetBudgetByHandle(handle string) (*models.StoredConfig, error) {
	s.reads.Add(1)
	return s.BudgetStore.GetBudgetByHandle(handle)
}

// With budgets off nothing reads a budget from the database: not the list, the create, nor the
// config dump. The same calls with budgets on do, which is the positive control.
func TestNoBudgetIsReadFromTheDatabaseWhenBudgetsAreOff(t *testing.T) {
	server := newBudgetTestServer(t)
	spy := &budgetReadSpy{Storage: server.db, BudgetStore: server.db.(storage.BudgetStore)}
	publisher := utils.NewBudgetPublisher(spy, newTestLazyResourceManager())
	server.db = spy
	server.budgetPublisher = publisher
	server.budgetService = budget.NewService(spy, publisher, &mockEventHub{}, "test-gateway", server.logger)
	callEverything := func() {
		server.ListBudgets(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/budgets", nil))
		postBudget(server, testBudgetBody)
		_, err := server.BuildConfigDumpResponse(server.logger)
		require.NoError(t, err)
	}

	server.budgetsEnabled = false
	callEverything()
	assert.Zero(t, spy.reads.Load(), "budgets off: no budget is read")

	server.budgetsEnabled = true
	callEverything()
	assert.Positive(t, spy.reads.Load(), "budgets on: the same calls read them")
}

// fakeReported records the budgets whose usage the reporter is told to send again.
type fakeReported struct {
	mu     sync.Mutex
	resent []string
}

func (f *fakeReported) Resend(b string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resent = append(f.resent, b)
}

// A budget with no spend yet shows "0", as the control planes do.
func TestBudgetWithoutSpendShowsZero(t *testing.T) {
	server := newBudgetTestServer(t)
	server.SetBudgetSpend(counters.NewMemory(0), &fakeReported{})
	require.Equal(t, http.StatusCreated, postBudget(server, testBudgetBody).Code)

	rec := httptest.NewRecorder()
	server.GetBudget(rec, httptest.NewRequest(http.MethodGet, "/budgets/research-team-monthly", nil), "research-team-monthly")
	require.Equal(t, http.StatusOK, rec.Code)
	var got api.Budget
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.NotNil(t, got.Status.CurrentPeriod)
	assert.Equal(t, "0", got.Status.CurrentPeriod.Spent)
}

// The budget shows its spend this period, its usage lists each usage highest first,
// and deleting it keeps its spend, so a budget made again under its name continues it.
func TestBudgetSpendIsShownAndKeptOnDelete(t *testing.T) {
	server := newBudgetTestServer(t)
	store := counters.NewMemory(0)
	prefix := budgetspend.CounterIDPrefix("research-team-monthly")
	alice, bob := prefix+"attribute=alice@choreolabs.com", prefix+"attribute=bob@choreolabs.com"
	reported := &fakeReported{}
	server.SetBudgetSpend(store, reported)
	require.Equal(t, http.StatusCreated, postBudget(server, testBudgetBody).Code)

	month := budgetspend.PeriodStart("month", time.Now())
	adds := []counterproto.Add{
		{Key: counterproto.KeyFor("budget", alice, month), Delta: 1.5},
		{Key: counterproto.KeyFor("budget", bob, month), Delta: 2.25},
		{Key: counterproto.KeyFor("budget-unpriced", bob, month), Delta: 3},
		{Key: counterproto.KeyFor("budget", alice, month.AddDate(0, -1, 0)), Delta: 100}, // last month
	}
	_, err := store.Sync(context.Background(), "engine-1", "r1", adds, nil)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	server.GetBudget(rec, httptest.NewRequest(http.MethodGet, "/budgets/research-team-monthly", nil), "research-team-monthly")
	require.Equal(t, http.StatusOK, rec.Code)
	var got api.Budget
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.NotNil(t, got.Status.CurrentPeriod)
	assert.Equal(t, "3.75", got.Status.CurrentPeriod.Spent)
	assert.Equal(t, int64(3), got.Status.CurrentPeriod.UnpricedRequests)
	assert.Equal(t, month.Format(time.DateOnly), got.Status.CurrentPeriod.PeriodStart.Format(time.DateOnly))

	limit := 1
	rec = httptest.NewRecorder()
	server.GetBudgetUsage(rec, httptest.NewRequest(http.MethodGet, "/budgets/research-team-monthly/usage", nil), "research-team-monthly", api.GetBudgetUsageParams{Limit: &limit})
	require.Equal(t, http.StatusOK, rec.Code)
	var page api.BudgetUsageListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	assert.Equal(t, 2, page.Total)
	require.Len(t, page.Usages, 1)
	assert.Equal(t, "2.25", page.Usages[0].Spent, "highest spend first")
	assert.Equal(t, map[string]string{"attribute": "bob@choreolabs.com"}, page.Usages[0].Usage, "named from its counter")

	// Amounts read as the control planes write them: two decimals at least.
	offset := 1
	rec = httptest.NewRecorder()
	server.GetBudgetUsage(rec, httptest.NewRequest(http.MethodGet, "/budgets/research-team-monthly/usage", nil), "research-team-monthly", api.GetBudgetUsageParams{Limit: &limit, Offset: &offset})
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	require.Len(t, page.Usages, 1)
	assert.Equal(t, "1.50", page.Usages[0].Spent)

	huge := math.MaxInt
	rec = httptest.NewRecorder()
	server.GetBudgetUsage(rec, httptest.NewRequest(http.MethodGet, "/", nil), "research-team-monthly", api.GetBudgetUsageParams{Limit: &limit, Offset: &huge})
	require.Equal(t, http.StatusOK, rec.Code, "an offset past the end is an empty page")
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	assert.Empty(t, page.Usages)

	bad := 101
	rec = httptest.NewRecorder()
	server.GetBudgetUsage(rec, httptest.NewRequest(http.MethodGet, "/", nil), "research-team-monthly", api.GetBudgetUsageParams{Limit: &bad})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = httptest.NewRecorder()
	server.DeleteBudget(rec, httptest.NewRequest(http.MethodDelete, "/budgets/research-team-monthly", nil), "research-team-monthly")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	left, err := store.Totals(context.Background(), "budget", prefix)
	require.NoError(t, err)
	assert.Len(t, left, 3, "deleting a budget removes no spend")

	require.Equal(t, http.StatusCreated, postBudget(server, testBudgetBody).Code)
	rec = httptest.NewRecorder()
	server.GetBudget(rec, httptest.NewRequest(http.MethodGet, "/budgets/research-team-monthly", nil), "research-team-monthly")
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "3.75", got.Status.CurrentPeriod.Spent, "made again: the spend continues")
	reported.mu.Lock()
	defer reported.mu.Unlock()
	assert.Equal(t, []string{"research-team-monthly", "research-team-monthly"}, reported.resent,
		"each time it is made, its usage is sent again")
}

// The gateway has no use for the control plane's displayName, description and warnings, so a
// Budget carrying one is refused like any unknown field, JSON or YAML, and nothing is stored.
func TestCreateBudget_RefusesControlPlaneFields(t *testing.T) {
	server := newBudgetTestServer(t)
	const limit = `"limit": {"amount": "500.00", "period": "month", "action": "block"}`
	jsonBody := func(field, value string) string {
		return `{"apiVersion": "gateway.choreolabs.com/v1", "kind": "Budget", "metadata": {"name": "cp-fields"}, ` +
			`"spec": {"` + field + `": ` + value + `, ` + limit + `}}`
	}
	yamlBody := `apiVersion: gateway.choreolabs.com/v1
kind: Budget
metadata:
  name: cp-fields
spec:
  warnings:
    thresholds: [80]
  limit:
    amount: "500.00"
    period: month
    action: block
`
	for name, tc := range map[string]struct{ body, contentType string }{
		"displayName": {jsonBody("displayName", `"Research monthly"`), "application/json"},
		"description": {jsonBody("description", `"Research spend"`), "application/json"},
		"warnings":    {jsonBody("warnings", `{"thresholds": [80]}`), "application/json"},
		"yaml":        {yamlBody, "application/yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/budgets", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			rec := httptest.NewRecorder()
			server.CreateBudget(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			message, fields, details := errorBody(t, rec)
			assert.Equal(t, []string{"spec"}, fields, "%s %v", message, details)

			get := httptest.NewRecorder()
			server.GetBudget(get, httptest.NewRequest(http.MethodGet, "/budgets/cp-fields", nil), "cp-fields")
			assert.Equal(t, http.StatusNotFound, get.Code, "nothing is stored")
		})
	}
}

func TestCreateBudget_RefusesAnotherAPIVersion(t *testing.T) {
	server := newBudgetTestServer(t)
	for _, version := range []string{"gateway.api-platform.wso2.com/v1", "ai-control-plane.choreolabs.com/v1"} {
		req := httptest.NewRequest(http.MethodPost, "/budgets", strings.NewReader(`{"apiVersion": "`+version+
			`", "kind": "Budget", "metadata": {"name": "other-version"}, "spec": {"limit": {"amount": "1.00", "period": "day", "action": "block"}}}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		server.CreateBudget(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		_, fields, _ := errorBody(t, rec)
		assert.Equal(t, []string{"apiVersion"}, fields, version)
	}
}

// errorBody reads a response as the management API's error: the top-level message and the
// errors list's fields and messages.
func errorBody(t *testing.T, rec *httptest.ResponseRecorder) (message string, fields, details []string) {
	t.Helper()
	var got api.ErrorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got), rec.Body.String())
	if got.Errors != nil {
		for _, e := range *got.Errors {
			fields = append(fields, *e.Field)
			details = append(details, *e.Message)
		}
	}
	return got.Message, fields, details
}

// Every error the budget API answers with is a short generic text, with where it is in
// errors[].field: no values, names, parser or schema-library wording, config keys or field paths.
func TestBudgetAPIErrorsAreGeneric(t *testing.T) {
	server := newBudgetTestServer(t)
	require.Equal(t, http.StatusCreated, postBudget(server, testBudgetBody).Code)

	// The words these texts may be made of (the service's, and the API's own).
	allowed := map[string]bool{
		budget.MsgBudget: true, budget.MsgName: true, budget.MsgNotFound: true, budget.MsgExists: true,
		budget.MsgReadOnly: true, budget.MsgQuery: true, budget.MsgNotEnabled: true,
		budget.MsgNameInUse: true, budget.MsgIDInUse: true, "Budget validation failed": true,
		budget.MsgKey: true, budget.MsgKeyInUse: true,
		"Page size is invalid": true, "Offset is invalid": true,
	}
	noWording := regexp.MustCompile(`\d|["'` + "`" + `]|\b(?:spec|metadata|limit|offset)\.|ai_cost|\bparse|\bCEL\b`)
	check := func(label string, rec *httptest.ResponseRecorder, status int) (fields []string) {
		t.Helper()
		require.Equal(t, status, rec.Code, label+": "+rec.Body.String())
		message, fields, details := errorBody(t, rec)
		for _, text := range append([]string{message}, details...) {
			assert.True(t, allowed[text], "%s: not a generic text: %q", label, text)
			assert.NotRegexp(t, noWording, text, label)
		}
		return fields
	}

	check("unknown budget", budgetRequest(server, http.MethodGet, "missing", ""), http.StatusNotFound)
	assert.Equal(t, []string{"metadata.name"}, check("taken name", postBudget(server, testBudgetBody), http.StatusConflict))
	check("not a document", postBudget(server, "{not json"), http.StatusBadRequest)
	const keyField = "spec.budgetKey"
	keyed := strings.Replace(strings.Replace(testBudgetBody, `"research-team-monthly"`, `"keyed"`, 1),
		`"spec": {`, `"spec": {"budgetKey": "research-team-monthly", `, 1)
	taken := postBudget(server, keyed)
	assert.Equal(t, []string{keyField}, check("taken key", taken, http.StatusConflict))
	_, _, details := errorBody(t, taken)
	assert.Equal(t, []string{budget.MsgKeyInUse}, details)
	assert.Equal(t, []string{keyField}, check("bad key",
		postBudget(server, strings.Replace(keyed, `"budgetKey": "research-team-monthly"`, `"budgetKey": "a b"`, 1)), http.StatusBadRequest))
	assert.Equal(t, []string{"metadata.name"}, check("name is not the path's",
		budgetRequest(server, http.MethodPut, "other-name", testBudgetBody), http.StatusBadRequest))

	limit := 500
	rec := httptest.NewRecorder()
	server.GetBudgetUsage(rec, httptest.NewRequest(http.MethodGet, "/", nil), "research-team-monthly", api.GetBudgetUsageParams{Limit: &limit})
	assert.Equal(t, []string{"limit"}, check("page size", rec, http.StatusBadRequest))

	rec = httptest.NewRecorder()
	writeBudgetError(rec, slog.New(slog.NewTextHandler(io.Discard, nil)), "update", budget.ErrReadOnly)
	check("read-only", rec, http.StatusConflict)

	server.budgetsEnabled = false
	check("budgets off", postBudget(server, testBudgetBody), http.StatusNotFound)
}

// A body that cannot be read is refused without the parser's text, which can name a character of the
// body: the log says so and does not repeat it.
func TestCreateBudget_ParserTextIsNotLogged(t *testing.T) {
	server := newBudgetTestServer(t)
	var logged bytes.Buffer
	server.logger = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))

	rec := postBudget(server, `{not json at all`)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, logged.String(), "Budget request could not be read")
	assert.NotContains(t, logged.String(), "invalid character")
}

// The budget handlers record the authenticated user through the audit service that
// SetAuditService wires in.
func TestBudgetHandlersRecordTheAuthenticatedUser(t *testing.T) {
	server := newBudgetTestServer(t)
	// SetAuditService wires every service, so the server needs them all.
	full := createTestAPIServer()
	server.deploymentService, server.apiKeyService = full.deploymentService, full.apiKeyService
	server.mcpDeploymentService, server.llmDeploymentService = full.mcpDeploymentService, full.llmDeploymentService
	server.subscriptionResourceService = full.subscriptionResourceService

	auditPath := filepath.Join(t.TempDir(), "audit.log")
	auditService, err := audit.NewAuditService("test-gateway", config.AuditConfig{
		Enabled: true,
		Outputs: []string{config.AuditOutputFile},
		File:    config.AuditFileConfig{Path: auditPath},
	}, server.logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = auditService.Close(context.Background()) })
	server.SetAuditService(auditService)

	asAlice := func(method, path, body string) *http.Request {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		return withAuthContext(req, commonmodels.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	}
	rec := httptest.NewRecorder()
	server.CreateBudget(rec, asAlice(http.MethodPost, "/budgets", testBudgetBody))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = httptest.NewRecorder()
	server.UpdateBudget(rec, asAlice(http.MethodPut, "/budgets/research-team-monthly", testBudgetBody), "research-team-monthly")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = httptest.NewRecorder()
	server.DeleteBudget(rec, asAlice(http.MethodDelete, "/budgets/research-team-monthly", ""), "research-team-monthly")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	assert.Equal(t, [][]string{
		{"CREATE", "research-team-monthly", "budget", "succeeded", "alice"},
		{"UPDATE", "research-team-monthly", "budget", "succeeded", "alice"},
		{"DELETE", "research-team-monthly", "budget", "succeeded", "alice"},
	}, planAuditRows(t, auditPath))
}
