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

package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	choreolabsv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/choreolabs/v1"
	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/config"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
)

// fakeBackendGateway is a gateway-controller management API holding Backends by name. It
// records every request, and answers DELETE with deleteStatus when it is set.
type fakeBackendGateway struct {
	mu           sync.Mutex
	stored       map[string]bool
	requests     []string
	lastBody     string
	deleteStatus int
}

func (g *fakeBackendGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.requests = append(g.requests, r.Method+" "+r.URL.Path)
	name := r.URL.Path[len(gatewayclient.BackendsPath()):]
	if len(name) > 0 && name[0] == '/' {
		name = name[1:]
	}
	switch r.Method {
	case http.MethodGet:
		if g.stored[name] {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	case http.MethodPost, http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		g.lastBody = string(body)
		var envelope struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		_ = yaml.Unmarshal(body, &envelope)
		g.stored[envelope.Metadata.Name] = true
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		_, _ = w.Write([]byte("{}"))
	case http.MethodDelete:
		if g.deleteStatus != 0 {
			w.WriteHeader(g.deleteStatus)
			_, _ = w.Write([]byte(`{"status":"error","message":"in use"}`))
			return
		}
		if !g.stored[name] {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(g.stored, name)
		w.WriteHeader(http.StatusOK)
	}
}

func backendCR() *choreolabsv1.Backend {
	basePath := "/v1"
	weight := 70
	verify := true
	connect := "2s"
	return &choreolabsv1.Backend{
		ObjectMeta: metav1.ObjectMeta{Name: "orders-eu", Namespace: "default", Labels: map[string]string{"team": "orders"}},
		Spec: choreolabsv1.BackendSpec{
			DisplayName: "Orders (EU)",
			BasePath:    &basePath,
			Endpoints: []choreolabsv1.BackendEndpoint{
				{URL: "https://orders-eu-1:8443", Weight: &weight},
				{URL: "https://orders-eu-2:8443"},
			},
			Timeout: &apiv1.UpstreamTimeout{Connect: &connect},
			TLS:     &choreolabsv1.BackendTLS{TrustedCAs: []string{"orders-ca"}, VerifyHostName: &verify},
		},
	}
}

// A Backend CR becomes a Backend on the gateway: created with POST, then updated with PUT, in the
// gateway's own shape and with the apiVersion the gateway requires for the kind.
func TestBackendAdapter_DeploysTheBackendToTheGateway(t *testing.T) {
	gw := &fakeBackendGateway{stored: map[string]bool{}}
	srv := httptest.NewServer(gw)
	defer srv.Close()
	adapter := &backendAdapter{}
	cr := backendCR()

	_, err := adapter.Deploy(context.Background(), nil, srv.URL, cr, nil)
	require.NoError(t, err)
	_, err = adapter.Deploy(context.Background(), nil, srv.URL, cr, nil)
	require.NoError(t, err)

	path := gatewayclient.BackendsPath()
	require.Equal(t, []string{
		"GET " + path + "/orders-eu", "POST " + path,
		"GET " + path + "/orders-eu", "PUT " + path + "/orders-eu",
	}, gw.requests)

	var sent map[string]interface{}
	require.NoError(t, yaml.Unmarshal([]byte(gw.lastBody), &sent))
	require.Equal(t, "gateway.choreolabs.com/v1", sent["apiVersion"])
	require.Equal(t, "Backend", sent["kind"])
	metadata := sent["metadata"].(map[string]interface{})
	require.Equal(t, "orders-eu", metadata["name"])
	require.Equal(t, map[string]interface{}{"team": "orders"}, metadata["labels"])
	spec := sent["spec"].(map[string]interface{})
	require.Equal(t, "/v1", spec["basePath"])
	require.Equal(t, map[string]interface{}{"connect": "2s"}, spec["timeout"])
	require.Equal(t, []interface{}{
		map[string]interface{}{"url": "https://orders-eu-1:8443", "weight": float64(70)},
		map[string]interface{}{"url": "https://orders-eu-2:8443"},
	}, spec["endpoints"])
	require.Equal(t, map[string]interface{}{"trustedCAs": []interface{}{"orders-ca"}, "verifyHostName": true}, spec["tls"])
}

// Deleting a Backend that a deployed API still pins is refused by the gateway (409). The adapter
// reports the failure, so the finalizer stays and the delete is retried; a Backend already gone
// counts as deleted.
func TestBackendAdapter_DeleteFailsWhileTheGatewayRefusesIt(t *testing.T) {
	gw := &fakeBackendGateway{stored: map[string]bool{"orders-eu": true}, deleteStatus: http.StatusConflict}
	srv := httptest.NewServer(gw)
	defer srv.Close()
	adapter := &backendAdapter{}

	require.Error(t, adapter.Delete(context.Background(), srv.URL, backendCR(), nil))

	gw.deleteStatus = 0
	require.NoError(t, adapter.Delete(context.Background(), srv.URL, backendCR(), nil))
	require.NoError(t, adapter.Delete(context.Background(), srv.URL, backendCR(), nil), "a Backend already gone counts as deleted")
}

func TestBackendAdapter_Identity(t *testing.T) {
	adapter := &backendAdapter{}
	require.Equal(t, "Backend", adapter.Kind())
	require.Equal(t, "gateway.choreolabs.com/backend-finalizer", adapter.FinalizerName())
	require.False(t, adapter.IsUUIDKeyed())
	cr := backendCR()
	require.Equal(t, "orders-eu", adapter.Handle(cr))
	ns, labels := adapter.GatewaySelectionKey(cr)
	require.Equal(t, "default", ns)
	require.Equal(t, map[string]string{"team": "orders"}, labels)
}

// A label change does not bump metadata.generation, so the reconciler would skip it as already
// deployed. The labels choose the Backend's gateways and are stored with it on the gateway, so
// the adapter reports a label change as drift until the new labels are deployed.
func TestBackendAdapter_ALabelOnlyChangeRedeploys(t *testing.T) {
	gw := &fakeBackendGateway{stored: map[string]bool{}}
	srv := httptest.NewServer(gw)
	defer srv.Close()
	scheme := runtime.NewScheme()
	require.NoError(t, choreolabsv1.AddToScheme(scheme))
	cr := backendCR()
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr).Build()
	adapter := &backendAdapter{}
	ctx := context.Background()
	key := types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}
	latest := func() *choreolabsv1.Backend {
		var got choreolabsv1.Backend
		require.NoError(t, k8sClient.Get(ctx, key, &got))
		return &got
	}
	deploy := func() {
		obj := latest()
		result, err := adapter.Deploy(ctx, k8sClient, srv.URL, obj, nil)
		require.NoError(t, err)
		require.NoError(t, adapter.onExternalDepsApplied(ctx, k8sClient, obj, result.Fingerprint))
	}

	need, err := adapter.needsRedeployForExternalDeps(ctx, k8sClient, latest())
	require.NoError(t, err)
	require.True(t, need, "labels never deployed")

	deploy()
	need, err = adapter.needsRedeployForExternalDeps(ctx, k8sClient, latest())
	require.NoError(t, err)
	require.False(t, need, "recording the fingerprint is not itself a change")

	relabelled := latest()
	relabelled.Labels = map[string]string{"team": "payments"}
	require.NoError(t, k8sClient.Update(ctx, relabelled))
	need, err = adapter.needsRedeployForExternalDeps(ctx, k8sClient, latest())
	require.NoError(t, err)
	require.True(t, need, "a label-only change redeploys")

	deploy()
	var sent map[string]interface{}
	require.NoError(t, yaml.Unmarshal([]byte(gw.lastBody), &sent))
	require.Equal(t, map[string]interface{}{"team": "payments"}, sent["metadata"].(map[string]interface{})["labels"])
	need, err = adapter.needsRedeployForExternalDeps(ctx, k8sClient, latest())
	require.NoError(t, err)
	require.False(t, need)
}

func TestBackendLabelsFingerprint(t *testing.T) {
	require.Equal(t, backendLabelsFingerprint(map[string]string{"a": "1", "b": "2"}),
		backendLabelsFingerprint(map[string]string{"b": "2", "a": "1"}))
	require.NotEqual(t, backendLabelsFingerprint(map[string]string{"a": "1b"}),
		backendLabelsFingerprint(map[string]string{"a1": "b"}))
	require.NotEmpty(t, backendLabelsFingerprint(nil), "a Backend without labels still records its deploy")
	require.Equal(t, backendLabelsFingerprint(nil), backendLabelsFingerprint(map[string]string{}))
}

// The Backend controller watches APIGateways, so a Backend whose deployment failed is tried again
// when its gateway is programmed. The watch maps a gateway event to every Backend.
func TestBackendsAreEnqueuedOnAGatewayEvent(t *testing.T) {
	now := time.Now()
	c := backendRetryClient(t, namedBackendCR(retryTestNS, "orders-eu", &now), namedBackendCR("other-ns", "payments", nil))

	requests := enqueueAllOfKind(c, &choreolabsv1.BackendList{})(context.Background(), programmedGateway("gw-any", now))

	require.ElementsMatch(t, []reconcile.Request{
		{NamespacedName: types.NamespacedName{Namespace: retryTestNS, Name: "orders-eu"}},
		{NamespacedName: types.NamespacedName{Namespace: "other-ns", Name: "payments"}},
	}, requests)
}

// deployedBackendCR is a Backend CR as the controller leaves it after a successful deploy to the
// gateway its "target" label selects.
func deployedBackendCR(gateway string, programmedAt time.Time) *choreolabsv1.Backend {
	b := namedBackendCR(retryTestNS, "orders-eu", &programmedAt)
	b.Labels = map[string]string{"target": gateway}
	b.Finalizers = []string{backendFinalizer}
	b.Annotations = map[string]string{annBackendLabelsFingerprint: backendLabelsFingerprint(b.Labels)}
	b.Status.Conditions = append(b.Status.Conditions, metav1.Condition{
		Type: apiv1.ConditionAccepted, Status: metav1.ConditionTrue, Reason: apiv1.ReasonAccepted,
		ObservedGeneration: 1, LastTransitionTime: metav1.NewTime(programmedAt),
	})
	return b
}

func newTestBackendReconciler(c client.Client) *BackendReconciler {
	return NewBackendReconciler(c, &config.OperatorConfig{}, slog.New(slog.NewTextHandler(io.Discard, nil)), NewResourceTracker())
}

// A relabel that leaves a deployed Backend selected by no gateway reports that, and keeps
// reporting it. The status must not go back to Programmed=True on the next reconcile, which
// would make it alternate on every reconcile and wake the RestApis that name the Backend each
// time.
func TestBackendRelabelledAwayFromEveryGatewayStaysNotProgrammed(t *testing.T) {
	ctx := context.Background()
	programmedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	gw := programmedGateway("gw-relabel", programmedAt.Add(-time.Hour))
	registerRetryGateway(t, gw)
	c := backendRetryClient(t, gw, deployedBackendCR("gw-relabel", programmedAt))
	r := newTestBackendReconciler(c)
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: retryTestNS, Name: "orders-eu"}}
	programmed := func() *metav1.Condition {
		var got choreolabsv1.Backend
		require.NoError(t, c.Get(ctx, req.NamespacedName, &got))
		return meta.FindStatusCondition(got.Status.Conditions, apiv1.ConditionProgrammed)
	}

	_, err := r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, metav1.ConditionTrue, programmed().Status, "deployed and unchanged")

	var relabelled choreolabsv1.Backend
	require.NoError(t, c.Get(ctx, req.NamespacedName, &relabelled))
	relabelled.Labels = map[string]string{"target": "no-such-gateway"}
	require.NoError(t, c.Update(ctx, &relabelled))

	var transition metav1.Time
	for attempt := 1; attempt <= 5; attempt++ {
		result, err := r.Reconcile(ctx, req)
		require.NoError(t, err)
		cond := programmed()
		require.Equal(t, metav1.ConditionFalse, cond.Status, "reconcile %d", attempt)
		require.Equal(t, apiv1.ReasonGatewayNotReady, cond.Reason, "reconcile %d", attempt)
		require.NotZero(t, result.RequeueAfter, "keeps looking for a gateway")
		if attempt == 1 {
			transition = cond.LastTransitionTime
		}
		require.True(t, transition.Equal(&cond.LastTransitionTime), "the status is written once, not on every reconcile")
	}
}

// refusingDeleteAdapter is the Backend adapter in front of a gateway that refuses the delete.
type refusingDeleteAdapter struct {
	backendAdapter
	err     error
	deletes int
}

func (a *refusingDeleteAdapter) Delete(context.Context, string, client.Object, gatewayclient.AuthHeaderFunc) error {
	a.deletes++
	return a.err
}

// The gateway refuses to delete a Backend that an API's upstream or a policy still names (409).
// The CR then stays, with its finalizer, and says why; the delete is tried again at a steady
// pace and goes through once the gateway accepts it.
func TestBackendDeletionRefusedByTheGatewayIsReportedAndRetried(t *testing.T) {
	ctx := context.Background()
	programmedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	gw := programmedGateway("gw-delete", programmedAt.Add(-time.Hour))
	registerRetryGateway(t, gw)
	deleting := deployedBackendCR("gw-delete", programmedAt)
	deletedAt := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
	deleting.DeletionTimestamp = &deletedAt
	c := backendRetryClient(t, gw, deleting)
	r := newTestBackendReconciler(c)
	adapter := &refusingDeleteAdapter{err: &gatewayclient.NonRetryableError{
		StatusCode: http.StatusConflict,
		Err:        errors.New(`gateway returned status 409: {"status":"error","message":"Backend 'orders-eu' is the fixed target of deployed APIs: orders-api"}`),
	}}
	r.Adapter = adapter
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: retryTestNS, Name: "orders-eu"}}

	for attempt := 1; attempt <= 2; attempt++ {
		result, err := r.Reconcile(ctx, req)
		require.NoError(t, err, "a refusal is not an error to back off from")
		require.Equal(t, deletionRefusedRequeue, result.RequeueAfter)
		var got choreolabsv1.Backend
		require.NoError(t, c.Get(ctx, req.NamespacedName, &got), "the CR stays while the gateway refuses")
		require.Contains(t, got.Finalizers, backendFinalizer)
		cond := meta.FindStatusCondition(got.Status.Conditions, apiv1.ConditionProgrammed)
		require.Equal(t, metav1.ConditionTrue, cond.Status, "the Backend is still on the gateway")
		require.Contains(t, cond.Message, "Deletion refused by the gateway")
		require.Contains(t, cond.Message, "orders-api")
	}
	require.Equal(t, 2, adapter.deletes)

	adapter.err = nil
	result, err := r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Zero(t, result.RequeueAfter)
	var gone choreolabsv1.Backend
	require.True(t, client.IgnoreNotFound(c.Get(ctx, req.NamespacedName, &gone)) == nil && gone.Name == "",
		"the CR goes once the gateway accepts the delete")
}

// Any other delete failure keeps the default error backoff.
func TestBackendDeletionFailureOtherThanARefusalIsAnError(t *testing.T) {
	ctx := context.Background()
	programmedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	gw := programmedGateway("gw-delete-err", programmedAt.Add(-time.Hour))
	registerRetryGateway(t, gw)
	deleting := deployedBackendCR("gw-delete-err", programmedAt)
	deletedAt := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
	deleting.DeletionTimestamp = &deletedAt
	c := backendRetryClient(t, gw, deleting)
	r := newTestBackendReconciler(c)
	r.Adapter = &refusingDeleteAdapter{err: &gatewayclient.RetryableError{StatusCode: http.StatusServiceUnavailable, Err: errors.New("gateway returned status 503")}}

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: retryTestNS, Name: "orders-eu"}})
	require.Error(t, err)
}

// A Backend whose tls names a certificate that is not on the gateway yet is refused with 400.
// The certificate's own CR may simply not have been deployed yet, so that refusal is retried;
// every other 400 stays final.
func TestRetryBackendDependencyErrors(t *testing.T) {
	refusal := func(status int, message string) error {
		return &gatewayclient.NonRetryableError{StatusCode: status, Err: fmt.Errorf(
			`gateway returned status %d: {"status":"error","message":"Backend configuration validation failed","errors":[{"field":"spec.tls","message":"%s"}]}`,
			status, message)}
	}
	isRetryable := func(err error) bool {
		var retryable *gatewayclient.RetryableError
		return errors.As(retryBackendDependencyErrors(err), &retryable)
	}

	require.True(t, isRetryable(refusal(http.StatusBadRequest, "no certificate named orders-ca exists on this gateway")))
	require.True(t, isRetryable(refusal(http.StatusBadRequest, "no gateway identity named gateway-orders exists on this gateway")))

	require.False(t, isRetryable(refusal(http.StatusBadRequest, "orders-ca is not a gateway identity (usage: identity)")))
	require.False(t, isRetryable(refusal(http.StatusBadRequest, "Endpoint URL must use http or https")))
	require.False(t, isRetryable(refusal(http.StatusConflict, "no certificate named orders-ca exists on this gateway")))
	plain := errors.New("connection refused")
	require.Same(t, plain, retryBackendDependencyErrors(plain))
	require.NoError(t, retryBackendDependencyErrors(nil))
}
