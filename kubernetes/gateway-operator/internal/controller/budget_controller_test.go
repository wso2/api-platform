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

package controller

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	choreolabsv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/choreolabs/v1"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/config"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
)

// onlineShopBudget builds the sample Budget: each Online Shop agent gets $25 a day on one
// provider, with an exempt agent and labels.
func onlineShopBudget() *choreolabsv1.Budget {
	return &choreolabsv1.Budget{
		ObjectMeta: metav1.ObjectMeta{
			Name: "online-shop-agent-daily", Namespace: "apigateway-demo",
			Labels: map[string]string{"gateway": "default"},
		},
		Spec: choreolabsv1.BudgetConfigData{
			Labels: []choreolabsv1.BudgetLabel{"finance", "agents"},
			Limit: choreolabsv1.BudgetLimit{
				Amount: "25.00", Period: "day", Action: "block", BlockAt: ptr(int32(90)),
				SplitBy: &choreolabsv1.BudgetSplit{Type: "agent"},
			},
			Filters: []choreolabsv1.BudgetFilter{{Type: "llmProvider", Id: ptr("mock-openai")}},
			Exemptions: []choreolabsv1.BudgetExemption{
				{Type: "agent", Project: ptr("online-shop"), Id: ptr("returns-bot")},
			},
		},
	}
}

func budgetEnvelope(t *testing.T, r capturedRequest) map[string]interface{} {
	t.Helper()
	var envelope map[string]interface{}
	require.NoError(t, yaml.Unmarshal([]byte(r.Body), &envelope))
	return envelope
}

// gatewayAnswering stands in for a gateway-controller that answers every request with the
// given status and body, after the GET existence probe answers probe.
func gatewayAnswering(t *testing.T, probe, status int, body string) (endpoint string, seen func() []capturedRequest) {
	t.Helper()
	var requests []capturedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		requests = append(requests, capturedRequest{Method: r.Method, Path: r.URL.Path, Body: string(b)})
		code := status
		if r.Method == http.MethodGet {
			code = probe
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []capturedRequest { return requests }
}

func TestBudgetDeploy_TargetsTheBudgetsPath(t *testing.T) {
	for _, tc := range []struct {
		name       string
		exists     bool
		wantMethod string
		wantPath   string
	}{
		{"create", false, http.MethodPost, gatewayclient.BudgetsPath()},
		{"update", true, http.MethodPut, gatewayclient.BudgetsPath() + "/online-shop-agent-daily"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, seen := fakeManagementAPI(t, tc.exists)
			_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, onlineShopBudget(), nil)
			require.NoError(t, err)

			requests := seen()
			require.Len(t, requests, 2, "expected an existence probe followed by the write")
			require.Equal(t, http.MethodGet, requests[0].Method)
			require.Equal(t, gatewayclient.BudgetsPath()+"/online-shop-agent-daily", requests[0].Path)
			require.Equal(t, tc.wantMethod, requests[1].Method)
			require.Equal(t, tc.wantPath, requests[1].Path)

			envelope := budgetEnvelope(t, requests[1])
			require.Equal(t, "Budget", envelope["kind"])
			require.Equal(t, gatewayclient.BudgetArtifactAPIVersion, envelope["apiVersion"])
		})
	}
}

func TestBudgetBudgetsPathIsTheManagementAPIs(t *testing.T) {
	require.Equal(t, "/api/management/v1/budgets", gatewayclient.BudgetsPath())
}

// The gateway's budget labels are a list of words; the CR's own labels are a map that only
// selects the gateway. Sending the map would be refused by the gateway.
func TestBudgetDeploy_SendsSpecLabelsAsAListAndNotTheGatewaySelector(t *testing.T) {
	endpoint, seen := fakeManagementAPI(t, false)
	_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, onlineShopBudget(), nil)
	require.NoError(t, err)

	envelope := budgetEnvelope(t, seen()[1])
	metadata := envelope["metadata"].(map[string]interface{})
	require.Equal(t, "online-shop-agent-daily", metadata["name"])
	require.Equal(t, []interface{}{"finance", "agents"}, metadata["labels"])
	spec := envelope["spec"].(map[string]interface{})
	require.NotContains(t, spec, "labels", "labels are the kind's metadata.labels, not part of its spec")
}

func TestBudgetDeploy_SendsTheLimitFiltersAndExemptions(t *testing.T) {
	endpoint, seen := fakeManagementAPI(t, false)
	_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, onlineShopBudget(), nil)
	require.NoError(t, err)

	spec := budgetEnvelope(t, seen()[1])["spec"].(map[string]interface{})
	limit := spec["limit"].(map[string]interface{})
	require.Equal(t, "25.00", limit["amount"], "the amount stays a string, as written")
	require.Equal(t, "day", limit["period"])
	require.Equal(t, "block", limit["action"])
	require.EqualValues(t, 90, limit["blockAt"])
	require.Equal(t, map[string]interface{}{"type": "agent"}, limit["splitBy"])
	require.NotContains(t, limit, "currency", "amounts are USD; there is no currency")
	require.Equal(t, []interface{}{map[string]interface{}{"type": "llmProvider", "id": "mock-openai"}}, spec["filters"])
	require.Equal(t, []interface{}{map[string]interface{}{"type": "agent", "project": "online-shop", "id": "returns-bot"}}, spec["exemptions"])
}

func TestBudgetDeploy_OmitsWhatTheCRLeavesOut(t *testing.T) {
	cr := onlineShopBudget()
	cr.Spec = choreolabsv1.BudgetConfigData{Limit: choreolabsv1.BudgetLimit{Amount: "0.50", Period: "month", Action: "allow"}}
	endpoint, seen := fakeManagementAPI(t, false)
	_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, cr, nil)
	require.NoError(t, err)

	envelope := budgetEnvelope(t, seen()[1])
	require.NotContains(t, envelope["metadata"].(map[string]interface{}), "labels")
	spec := envelope["spec"].(map[string]interface{})
	require.Equal(t, map[string]interface{}{"amount": "0.50", "period": "month", "action": "allow"}, spec["limit"])
	for _, field := range []string{"budgetKey", "filters", "exemptions", "status"} {
		require.NotContains(t, spec, field)
	}
}

func TestBudgetDeploy_SendsTheBudgetKey(t *testing.T) {
	cr := onlineShopBudget()
	cr.Spec.BudgetKey = ptr("research-team-2027")
	endpoint, seen := fakeManagementAPI(t, false)
	_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, cr, nil)
	require.NoError(t, err)
	require.Equal(t, "research-team-2027", budgetEnvelope(t, seen()[1])["spec"].(map[string]interface{})["budgetKey"])
}

func TestBudgetDeploy_SendsAnInactiveStatus(t *testing.T) {
	cr := onlineShopBudget()
	cr.Spec.Status = ptr("inactive")
	endpoint, seen := fakeManagementAPI(t, false)
	_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, cr, nil)
	require.NoError(t, err)
	require.Equal(t, "inactive", budgetEnvelope(t, seen()[1])["spec"].(map[string]interface{})["status"])
}

// Annotations go with the budget, as on the other kinds: the gateway reads
// gateway.api-platform.wso2.com/artifact-id and project-id from them.
func TestBudgetDeploy_SendsTheCRsAnnotations(t *testing.T) {
	cr := onlineShopBudget()
	cr.Annotations = map[string]string{"gateway.api-platform.wso2.com/artifact-id": "5f0c6f0e-1d1b-4c7e-9d63-0a6c2f6a9b11"}
	endpoint, seen := fakeManagementAPI(t, false)
	_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, cr, nil)
	require.NoError(t, err)

	metadata := budgetEnvelope(t, seen()[1])["metadata"].(map[string]interface{})
	require.Equal(t, map[string]interface{}{"gateway.api-platform.wso2.com/artifact-id": "5f0c6f0e-1d1b-4c7e-9d63-0a6c2f6a9b11"}, metadata["annotations"])
}

func TestBudgetDeploy_DoesNotMutateTheCR(t *testing.T) {
	cr := onlineShopBudget()
	before := cr.DeepCopy()
	endpoint, _ := fakeManagementAPI(t, false)
	_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, cr, nil)
	require.NoError(t, err)
	require.Equal(t, before, cr)
}

// ---- what the gateway can refuse with ----

// 409: a name held by a budget the control plane owns, or another conflict.
func TestBudgetDeploy_KeepsTheGatewaysWordsOnAConflict(t *testing.T) {
	const conflict = `{"status":"error","message":"budget 'online-shop-agent-daily' is owned by the control plane and cannot be changed here"}`
	endpoint, _ := gatewayAnswering(t, http.StatusNotFound, http.StatusConflict, conflict)

	_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, onlineShopBudget(), nil)

	var nr *gatewayclient.NonRetryableError
	require.ErrorAs(t, err, &nr)
	require.Equal(t, http.StatusConflict, nr.StatusCode)
	require.Contains(t, nr.Error(), "owned by the control plane")
}

// 400: the gateway's validation, which the CRD's structural schema cannot do (CEL that does
// not compile, ...).
func TestBudgetDeploy_KeepsTheGatewaysWordsOnValidationErrors(t *testing.T) {
	const invalid = `{"status":"error","message":"Budget validation failed","errors":[{"field":"spec.filters[0].expression","message":"does not compile"}]}`
	endpoint, _ := gatewayAnswering(t, http.StatusNotFound, http.StatusBadRequest, invalid)

	_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, onlineShopBudget(), nil)

	var nr *gatewayclient.NonRetryableError
	require.ErrorAs(t, err, &nr)
	require.Equal(t, http.StatusBadRequest, nr.StatusCode)
	require.Contains(t, nr.Error(), "does not compile")
}

// A gateway that is down or restarting is retried, as for every kind.
func TestBudgetDeploy_RetriesAGatewayThatIsUnavailable(t *testing.T) {
	endpoint, _ := gatewayAnswering(t, http.StatusNotFound, http.StatusServiceUnavailable, "unavailable")

	_, err := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, onlineShopBudget(), nil)

	var re *gatewayclient.RetryableError
	require.ErrorAs(t, err, &re)
}

// ---- delete ----

func TestBudgetDelete_TargetsTheBudgetsPath(t *testing.T) {
	endpoint, seen := fakeManagementAPI(t, true)
	require.NoError(t, (&budgetAdapter{}).Delete(context.Background(), endpoint, onlineShopBudget(), nil))

	requests := seen()
	require.Len(t, requests, 1)
	require.Equal(t, http.MethodDelete, requests[0].Method)
	require.Equal(t, gatewayclient.BudgetsPath()+"/online-shop-agent-daily", requests[0].Path)
}

// Delete behaves as for the other kinds: a 404 means already gone, any refusal (405 on an
// immutable gateway included) surfaces as the gateway words it.
func TestBudgetDelete_ErrorHandlingMatchesTheOtherKinds(t *testing.T) {
	endpoint, _ := gatewayAnswering(t, http.StatusOK, http.StatusNotFound, "not found")
	require.NoError(t, (&budgetAdapter{}).Delete(context.Background(), endpoint, onlineShopBudget(), nil))

	endpoint, _ = gatewayAnswering(t, http.StatusOK, http.StatusMethodNotAllowed, "immutable")
	require.Error(t, (&budgetAdapter{}).Delete(context.Background(), endpoint, onlineShopBudget(), nil))
}

// ---- adapter contract ----

func TestBudgetAdapterIdentity(t *testing.T) {
	a := &budgetAdapter{}
	cr := onlineShopBudget()

	require.Equal(t, "Budget", a.Kind())
	require.False(t, a.IsUUIDKeyed(), "a budget is addressed by its name, not a gateway-issued UUID")
	require.Equal(t, "online-shop-agent-daily", a.Handle(cr))
	require.Equal(t, budgetFinalizer, a.FinalizerName())
	require.IsType(t, &choreolabsv1.Budget{}, a.NewObject())
	require.Same(t, &cr.Status, a.GetStatus(cr))

	a.SetStatusId(cr, "x")
	require.Equal(t, "x", cr.Status.Id)

	ns, labels := a.GatewaySelectionKey(cr)
	require.Equal(t, "apigateway-demo", ns)
	require.Equal(t, map[string]string{"gateway": "default"}, labels, "the CR's labels select the gateway, as for every kind")
}

func TestNewBudgetReconcilerWiresTheAdapter(t *testing.T) {
	r := NewBudgetReconciler(fake.NewClientBuilder().Build(), &config.OperatorConfig{}, slog.Default(), NewResourceTracker())
	require.IsType(t, &budgetAdapter{}, r.Adapter)
}

// ---- what the CR says ----

// budgetFailureCondition runs a deploy failure through the generic reconciler's error
// handling and returns the Programmed condition it leaves on the CR.
func budgetFailureCondition(t *testing.T, deployErr error) *metav1.Condition {
	t.Helper()
	cr := onlineShopBudget()
	cr.Generation = 1
	scheme := agentTestScheme(t)
	require.NoError(t, choreolabsv1.AddToScheme(scheme))
	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(cr).
		WithStatusSubresource(&choreolabsv1.Budget{}).
		Build()
	r := NewBudgetReconciler(k8sClient, &config.OperatorConfig{}, slog.Default(), NewResourceTracker())

	entry := &ResourceTrackingEntry{Generation: 1, Status: ResourceStatusProcessing}
	_, err := r.handleDeploymentError(context.Background(), cr, "Budget|key", entry, deployErr)
	require.NoError(t, err)

	var latest choreolabsv1.Budget
	require.NoError(t, k8sClient.Get(context.Background(), types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}, &latest))
	return meta.FindStatusCondition(latest.Status.Conditions, apiv1.ConditionProgrammed)
}

func TestBudgetCondition_ValidationErrorsAreInvalid(t *testing.T) {
	endpoint, _ := gatewayAnswering(t, http.StatusNotFound, http.StatusBadRequest,
		`{"status":"error","message":"Budget validation failed","errors":[{"field":"spec.limit.amount","message":"must be above zero"}]}`)
	_, deployErr := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, onlineShopBudget(), nil)

	cond := budgetFailureCondition(t, deployErr)

	require.Equal(t, apiv1.ReasonInvalid, cond.Reason)
	require.Contains(t, cond.Message, "must be above zero")
}

func TestBudgetCondition_ConflictsAreDeploymentFailures(t *testing.T) {
	endpoint, _ := gatewayAnswering(t, http.StatusNotFound, http.StatusConflict,
		`{"status":"error","message":"budget is owned by the control plane"}`)
	_, deployErr := (&budgetAdapter{}).Deploy(context.Background(), nil, endpoint, onlineShopBudget(), nil)

	cond := budgetFailureCondition(t, deployErr)

	require.Equal(t, apiv1.ReasonDeploymentFailed, cond.Reason)
	require.Contains(t, cond.Message, "owned by the control plane")
}

// TestBudgetListHelpersWired asserts BudgetList is handled by the generic APIGateway-event
// mapper. Both switches answer nil for a list type they do not know, so a missing case is a
// silent no-op: a Budget made before its gateway would never be reconciled once the gateway
// appears.
func TestBudgetListHelpersWired(t *testing.T) {
	require.IsType(t, &choreolabsv1.BudgetList{}, newObjectListSameType(&choreolabsv1.BudgetList{}))

	list := &choreolabsv1.BudgetList{Items: []choreolabsv1.Budget{
		{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "ns"}},
	}}
	items := extractItems(list)
	require.Len(t, items, 2)
	require.Equal(t, "a", items[0].GetName())
	require.Equal(t, "b", items[1].GetName())
}

// TestGatewayEventEnqueuesEveryBudget runs the mapper the Budget controller registers for
// APIGateway events against a client that holds two Budgets.
func TestGatewayEventEnqueuesEveryBudget(t *testing.T) {
	scheme := runtime.NewScheme()
	utilruntime.Must(apiv1.AddToScheme(scheme))
	utilruntime.Must(choreolabsv1.AddToScheme(scheme))
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&choreolabsv1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"}},
		&choreolabsv1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "ns"}},
	).Build()

	requests := enqueueAllOfKind(k8sClient, &choreolabsv1.BudgetList{})(context.Background(),
		&apiv1.APIGateway{ObjectMeta: metav1.ObjectMeta{Name: "gw", Namespace: "ns"}})

	require.Len(t, requests, 2)
}
