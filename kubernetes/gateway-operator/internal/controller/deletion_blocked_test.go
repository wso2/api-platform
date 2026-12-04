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
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
)

// The gateway's response when a deployed API still names a client authority.
const inUseRefusal = `{"status":"error","message":"client-CA authority 'partner-b' is named by a deployed API; remove those references first",` +
	`"errors":[{"field":"spec.policies[0].params.accept[0].ca","message":"referenced by API 'multi'"}]}`

func inUseError() error {
	return &gatewayclient.NonRetryableError{
		Err:        fmt.Errorf("gateway returned status 409: %s", inUseRefusal),
		StatusCode: http.StatusConflict,
		Body:       []byte(inUseRefusal),
	}
}

// deleteResultAdapter is the Certificate adapter with a fixed result for the gateway
// delete, so a refusal can be simulated without a gateway.
type deleteResultAdapter struct {
	certificateAdapter
	err error
}

func (a *deleteResultAdapter) Delete(context.Context, string, client.Object, gatewayclient.AuthHeaderFunc) error {
	return a.err
}

// terminatingCertificate is an uploaded Certificate on the test gateway whose delete
// was requested.
func terminatingCertificate() *apiv1.Certificate {
	cr := upstreamCertCR()
	cr.Generation = 1
	cr.Labels = map[string]string{"target": certRetryGateway}
	cr.Finalizers = []string{certificateFinalizer}
	cr.Status.Id = "existing-id"
	now := metav1.Now()
	cr.DeletionTimestamp = &now
	return cr
}

func newDeletionReconciler(t *testing.T, deleteErr error, objs ...client.Object) (*CertificateReconciler, client.Client, *record.FakeRecorder) {
	t.Helper()
	r, c := newCertRetryReconciler(t, objs...)
	r.Adapter = &deleteResultAdapter{err: deleteErr}
	rec := record.NewFakeRecorder(10)
	r.Recorder = rec
	return r, c, rec
}

func drainEvents(rec *record.FakeRecorder) []string {
	var out []string
	for {
		select {
		case e := <-rec.Events:
			out = append(out, e)
		default:
			return out
		}
	}
}

// A delete the gateway refuses because an API names the certificate keeps the
// finalizer and its backoff, and says which API holds it in status and an Event.
func TestBlockedDeleteSaysWhichAPIHoldsIt(t *testing.T) {
	cr := terminatingCertificate()
	r, c, rec := newDeletionReconciler(t, inUseError(), cr)

	_, err := reconcileCertificateResult(t, r, cr)
	require.Error(t, err, "the error is returned, so the delete keeps its backoff")

	var got apiv1.Certificate
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(cr), &got))
	assert.Contains(t, got.Finalizers, certificateFinalizer)
	cond := meta.FindStatusCondition(got.Status.Conditions, apiv1.ConditionDeletionBlocked)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionTrue, cond.Status)
	assert.Equal(t, apiv1.ReasonInUse, cond.Reason)
	assert.Contains(t, cond.Message, "client-CA authority 'partner-b' is named by a deployed API")
	assert.Contains(t, cond.Message, "referenced by API 'multi'")

	events := drainEvents(rec)
	require.Len(t, events, 1)
	assert.Contains(t, events[0], "Warning DeletionBlocked")
	assert.Contains(t, events[0], "referenced by API 'multi'")
}

// Positive control's counterpart: a delete that fails for another reason (here the
// gateway is unavailable) is not reported as blocked by references.
func TestOtherDeleteFailuresAreNotReportedAsInUse(t *testing.T) {
	cr := terminatingCertificate()
	r, c, rec := newDeletionReconciler(t, &gatewayclient.RetryableError{Err: fmt.Errorf("gateway returned status 503"), StatusCode: http.StatusServiceUnavailable}, cr)

	_, err := reconcileCertificateResult(t, r, cr)
	require.Error(t, err)
	var got apiv1.Certificate
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(cr), &got))
	assert.Nil(t, meta.FindStatusCondition(got.Status.Conditions, apiv1.ConditionDeletionBlocked))
	assert.Empty(t, drainEvents(rec))
}

// Once the gateway accepts the delete, the finalizer is removed and the Certificate goes.
func TestUnblockedDeleteRemovesTheCertificate(t *testing.T) {
	cr := terminatingCertificate()
	r, c, rec := newDeletionReconciler(t, nil, cr)

	_, err := reconcileCertificateResult(t, r, cr)
	require.NoError(t, err)
	err = c.Get(context.Background(), client.ObjectKeyFromObject(cr), &apiv1.Certificate{})
	assert.True(t, apierrors.IsNotFound(err), "got %v", err)
	assert.Empty(t, drainEvents(rec))
}

func TestGatewayRefusalMessage(t *testing.T) {
	withBody := func(body string) *gatewayclient.NonRetryableError {
		return &gatewayclient.NonRetryableError{Err: fmt.Errorf("gateway returned status 409: %s", body), StatusCode: http.StatusConflict, Body: []byte(body)}
	}
	cases := map[string]struct {
		err  *gatewayclient.NonRetryableError
		want string
	}{
		"message and references": {withBody(inUseRefusal),
			"client-CA authority 'partner-b' is named by a deployed API; remove those references first (referenced by API 'multi')"},
		"message only":   {withBody(`{"message":"in use"}`), "in use"},
		"not JSON":       {withBody("busy"), "gateway returned status 409: busy"},
		"no body at all": {&gatewayclient.NonRetryableError{Err: fmt.Errorf("refused"), StatusCode: http.StatusConflict}, "refused"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, gatewayRefusalMessage(tc.err))
		})
	}
}

func restAPIWithProgrammed(gen int64, status metav1.ConditionStatus, reason string, observed int64) *apiv1.RestApi {
	api := &apiv1.RestApi{ObjectMeta: metav1.ObjectMeta{Name: "billing", Namespace: "demo", Generation: gen}}
	api.Status.Conditions = []metav1.Condition{{Type: apiv1.ConditionProgrammed, Status: status, Reason: reason, ObservedGeneration: observed}}
	return api
}

// TestAPIDeploymentSettledPredicate covers which API events can unblock a delete:
// removal and a finished deployment, never a spec edit or an in-progress status.
func TestAPIDeploymentSettledPredicate(t *testing.T) {
	p := apiDeploymentSettledPredicate()
	deployed := restAPIWithProgrammed(1, metav1.ConditionTrue, apiv1.ReasonProgrammed, 1)

	assert.False(t, p.Create(event.CreateEvent{Object: deployed}), "a new API only adds references")
	assert.True(t, p.Delete(event.DeleteEvent{Object: deployed}), "a deleted API is gone from the gateway")
	assert.False(t, p.Generic(event.GenericEvent{Object: deployed}))

	updates := map[string]struct {
		old, new client.Object
		want     bool
	}{
		"redeploy finished": {restAPIWithProgrammed(2, metav1.ConditionFalse, apiv1.ReasonProgrammedPending, 0),
			restAPIWithProgrammed(2, metav1.ConditionTrue, apiv1.ReasonProgrammed, 2), true},
		"redeploy rejected": {restAPIWithProgrammed(2, metav1.ConditionFalse, apiv1.ReasonProgrammedPending, 0),
			restAPIWithProgrammed(2, metav1.ConditionFalse, apiv1.ReasonDeploymentFailed, 2), true},
		"spec edit, not redeployed yet": {deployed,
			restAPIWithProgrammed(2, metav1.ConditionTrue, apiv1.ReasonProgrammed, 1), false},
		"redeploy in progress": {restAPIWithProgrammed(2, metav1.ConditionTrue, apiv1.ReasonProgrammed, 1),
			restAPIWithProgrammed(2, metav1.ConditionFalse, apiv1.ReasonProgrammedPending, 0), false},
		"labels or annotations only": {deployed, restAPIWithProgrammed(1, metav1.ConditionTrue, apiv1.ReasonProgrammed, 1), false},
		"agent redeploy finished": {
			&apiv1.Agent{ObjectMeta: metav1.ObjectMeta{Generation: 3}},
			&apiv1.Agent{ObjectMeta: metav1.ObjectMeta{Generation: 3}, Status: apiv1.ResourceStatus{Conditions: []metav1.Condition{
				{Type: apiv1.ConditionProgrammed, Status: metav1.ConditionTrue, Reason: apiv1.ReasonProgrammed, ObservedGeneration: 3}}}},
			true},
	}
	for name, tc := range updates {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, p.Update(event.UpdateEvent{ObjectOld: tc.old, ObjectNew: tc.new}))
		})
	}
}

// TestEnqueueBlockedCertificateDeletions covers which Certificates a settled API wakes:
// only blocked deletes on the API's own gateway.
func TestEnqueueBlockedCertificateDeletions(t *testing.T) {
	registerRetryGateway(t, programmedGateway("gw-a", time.Now()))
	registerRetryGateway(t, programmedGateway("gw-b", time.Now()))
	blocked := metav1.Condition{Type: apiv1.ConditionDeletionBlocked, Status: metav1.ConditionTrue, Reason: apiv1.ReasonInUse}
	cert := func(name, gw string, terminating, isBlocked bool) *apiv1.Certificate {
		cr := upstreamCertCR()
		cr.Name = name
		cr.Labels = map[string]string{"target": gw}
		cr.Finalizers = []string{certificateFinalizer}
		if terminating {
			now := metav1.Now()
			cr.DeletionTimestamp = &now
		}
		if isBlocked {
			cr.Status.Conditions = []metav1.Condition{blocked}
		}
		return cr
	}
	c := certTestClient(t,
		cert("blocked-on-a", "gw-a", true, true),
		cert("terminating-unblocked-on-a", "gw-a", true, false),
		cert("blocked-on-b", "gw-b", true, true),
		cert("live-on-a", "gw-a", false, true),
	)
	api := &apiv1.RestApi{ObjectMeta: metav1.ObjectMeta{Name: "multi", Namespace: "apps", Labels: map[string]string{"target": "gw-a"}}}

	reqs := enqueueBlockedCertificateDeletions(c)(context.Background(), api)
	require.Len(t, reqs, 1)
	assert.Equal(t, "blocked-on-a", reqs[0].Name)
}

// recordingQueue records the requests added to it, with when they were added.
type recordingQueue struct {
	workqueue.TypedRateLimitingInterface[reconcile.Request]
	mu    sync.Mutex
	added []time.Time
}

func (q *recordingQueue) Add(reconcile.Request) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.added = append(q.added, time.Now())
}

func (q *recordingQueue) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.added)
}

// A settled API event retries a blocked delete only after the delay (the gateway
// applies the change on its next event-hub poll), and every event gets its own retry:
// a second API removed a moment later is not absorbed by the first one's retry.
func TestBlockedDeletionIsRetriedAfterEachAPIChange(t *testing.T) {
	registerRetryGateway(t, programmedGateway("gw-a", time.Now()))
	cr := upstreamCertCR()
	cr.Labels = map[string]string{"target": "gw-a"}
	cr.Finalizers = []string{certificateFinalizer}
	now := metav1.Now()
	cr.DeletionTimestamp = &now
	cr.Status.Conditions = []metav1.Condition{{Type: apiv1.ConditionDeletionBlocked, Status: metav1.ConditionTrue, Reason: apiv1.ReasonInUse}}
	c := certTestClient(t, cr)
	api := func(name string) *apiv1.RestApi {
		return &apiv1.RestApi{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", Labels: map[string]string{"target": "gw-a"}}}
	}
	const delay = 150 * time.Millisecond
	h := blockedCertificateDeletionHandler(c, delay)
	q := &recordingQueue{}

	start := time.Now()
	h.Delete(context.Background(), event.DeleteEvent{Object: api("first")}, q)
	time.Sleep(delay / 3)
	h.Delete(context.Background(), event.DeleteEvent{Object: api("second")}, q)
	assert.Equal(t, 0, q.count(), "nothing is retried at once: the gateway has not applied the change yet")

	require.Eventually(t, func() bool { return q.count() == 2 }, 2*time.Second, 10*time.Millisecond,
		"each API change gets its own retry")
	q.mu.Lock()
	defer q.mu.Unlock()
	assert.GreaterOrEqual(t, q.added[0].Sub(start), delay)
	assert.GreaterOrEqual(t, q.added[1].Sub(start), delay+delay/3)
}
