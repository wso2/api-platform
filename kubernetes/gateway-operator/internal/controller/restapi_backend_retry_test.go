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
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	choreolabsv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/choreolabs/v1"
	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
)

// The gateway's answer for an API whose own upstream names a Backend that does not exist.
const backendNotFoundBody = `gateway returned status 400: {"status":"error","message":"Configuration validation failed",` +
	`"errors":[{"field":"spec.upstream.main.ref","message":"Referenced upstream definition 'orders-eu' not found in ` +
	`upstreamDefinitions, and no Backend named 'orders-eu' exists"}]}`

func backendRetryClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, apiv1.AddToScheme(scheme))
	require.NoError(t, choreolabsv1.AddToScheme(scheme))
	require.NoError(t, gatewayv1.Install(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&apiv1.RestApi{}, &apiv1.APIGateway{}, &choreolabsv1.Backend{}).Build()
}

func ptrTo(s string) *string { return &s }

// restApiNamingBackend is a RestApi whose own upstream names the Backend orders-eu.
func restApiNamingBackend(target string) *apiv1.RestApi {
	return &apiv1.RestApi{
		ObjectMeta: metav1.ObjectMeta{
			Name: "api-backend", Namespace: retryTestNS, Generation: 2,
			Labels: map[string]string{"target": target},
		},
		Spec: apiv1.APIConfigData{
			DisplayName: "api-backend", Version: "v1", Context: "/orders",
			Upstream: apiv1.UpstreamConfig{Main: apiv1.Upstream{Ref: ptrTo("orders-eu")}},
		},
	}
}

// refusedForBackend is restApiNamingBackend after the gateway refused it as BackendNotFound.
func refusedForBackend(target string, failedAt metav1.Time) *apiv1.RestApi {
	api := restApiNamingBackend(target)
	api.Status = apiv1.RestApiStatus{
		Conditions: []metav1.Condition{{
			Type: apiv1.APIConditionProgrammed, Status: metav1.ConditionFalse, ObservedGeneration: 2,
			Reason: apiv1.APIProgrammedReasonBackendNotFound, Message: "Deployment failed: " + backendNotFoundBody,
			LastTransitionTime: failedAt,
		}},
		LastUpdateTime: &failedAt,
	}
	return api
}

func namedBackendCR(namespace, name string, programmedAt *time.Time) *choreolabsv1.Backend {
	b := &choreolabsv1.Backend{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Generation: 1},
		Spec:       choreolabsv1.BackendSpec{Endpoints: []choreolabsv1.BackendEndpoint{{URL: "http://orders-eu:8080"}}},
	}
	if programmedAt != nil {
		b.Status.Conditions = []metav1.Condition{{
			Type: apiv1.ConditionProgrammed, Status: metav1.ConditionTrue, Reason: apiv1.ReasonProgrammed,
			ObservedGeneration: 1, LastTransitionTime: metav1.NewTime(*programmedAt),
		}}
	}
	return b
}

func programmedCondition(api *apiv1.RestApi) *metav1.Condition {
	return meta.FindStatusCondition(api.Status.Conditions, apiv1.APIConditionProgrammed)
}

func TestRestApiBackendRefs(t *testing.T) {
	api := restApiNamingBackend("gw")
	api.Spec.Upstream.Sandbox = &apiv1.Upstream{Ref: ptrTo("orders-eu")}
	assert.Equal(t, []string{"orders-eu"}, restApiBackendRefs(api), "a name the API repeats is listed once")

	api.Spec.Upstream.Sandbox = &apiv1.Upstream{Ref: ptrTo("orders-sandbox")}
	assert.Equal(t, []string{"orders-eu", "orders-sandbox"}, restApiBackendRefs(api))

	api.Spec.UpstreamDefinitions = []apiv1.UpstreamDefinition{{Name: "orders-sandbox"}}
	assert.Equal(t, []string{"orders-eu"}, restApiBackendRefs(api), "an upstream definition of that name is not a Backend")

	api.Spec.Upstream = apiv1.UpstreamConfig{Main: apiv1.Upstream{Url: ptrTo("http://orders:8080")}}
	assert.Empty(t, restApiBackendRefs(api), "a URL names no Backend")
}

func TestIsBackendNotFound(t *testing.T) {
	api := restApiNamingBackend("gw")
	refused := func(status int, body string) *gatewayclient.NonRetryableError {
		return &gatewayclient.NonRetryableError{Err: errors.New(body), StatusCode: status}
	}
	assert.True(t, isBackendNotFound(api, refused(http.StatusBadRequest, backendNotFoundBody)))

	assert.False(t, isBackendNotFound(api, refused(http.StatusConflict, backendNotFoundBody)), "only a 400")
	assert.False(t, isBackendNotFound(api, refused(http.StatusBadRequest,
		`gateway returned status 400: {"errors":[{"field":"spec.context","message":"invalid"}]}`)), "another field")
	assert.False(t, isBackendNotFound(api, refused(http.StatusBadRequest,
		`gateway returned status 400: {"errors":[{"field":"spec.upstream.main.ref","message":"Referenced upstream definition 'orders-eu' not found in upstreamDefinitions"}]}`)),
		"a gateway that doesn't know Backends says nothing about one, so the refusal stays Invalid")

	defined := restApiNamingBackend("gw")
	defined.Spec.UpstreamDefinitions = []apiv1.UpstreamDefinition{{Name: "orders-eu"}}
	assert.False(t, isBackendNotFound(defined, refused(http.StatusBadRequest, backendNotFoundBody)), "the API names no Backend")
}

// A refusal for a missing Backend is recorded as BackendNotFound, not Invalid, so it can be
// retried when the Backend appears.
func TestRestApiRefusalForAMissingBackendIsBackendNotFound(t *testing.T) {
	api := restApiNamingBackend("gw")
	r := newRetryRestApiReconciler(backendRetryClient(t, api))
	trackingKey := types.NamespacedName{Namespace: api.Namespace, Name: api.Name}.String()

	_, err := r.handleNonRetryableError(context.Background(), api, trackingKey, &APITrackingEntry{Generation: 2},
		&gatewayclient.NonRetryableError{Err: errors.New(backendNotFoundBody), StatusCode: http.StatusBadRequest})
	require.NoError(t, err)

	after := &apiv1.RestApi{}
	require.NoError(t, r.Get(context.Background(), types.NamespacedName{Namespace: api.Namespace, Name: api.Name}, after))
	cond := programmedCondition(after)
	require.NotNil(t, cond)
	assert.Equal(t, apiv1.APIProgrammedReasonBackendNotFound, cond.Reason)
	assert.Contains(t, cond.Message, "no Backend named 'orders-eu' exists")
}

// A RestApi applied before its Backend is deployed once the Backend is Programmed (here the
// attempt fails again in the auth step, which moves it out of BackendNotFound into Retrying and
// proves a new attempt ran).
func TestRestApiRetriesWhenTheBackendItNamesIsProgrammed(t *testing.T) {
	failedAt := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
	gw := programmedGateway("gw-backend", failedAt.Add(-time.Hour))
	registerRetryGateway(t, gw)
	programmedAt := failedAt.Add(30 * time.Second)
	r := newRetryRestApiReconciler(backendRetryClient(t, gw, refusedForBackend("gw-backend", failedAt),
		namedBackendCR("team-a", "orders-eu", &programmedAt)))
	trackingKey := types.NamespacedName{Namespace: retryTestNS, Name: "api-backend"}.String()
	r.apiTracker.Set(trackingKey, &APITrackingEntry{
		Generation: 2, Status: TrackingStatusDeployed,
		BackendsObserved: backendsObservation{Recorded: true}, // no Backend was Programmed when the attempt ran
	})

	after := decideRestApi(t, r, "api-backend")
	assert.Equal(t, apiv1.APIProgrammedReasonRetrying, programmedCondition(after).Reason, "a new deployment attempt must have run")
	entry, ok := r.apiTracker.Get(trackingKey)
	require.True(t, ok)
	assert.Equal(t, backendsObservation{Recorded: true, State: "team-a/orders-eu@" + programmedAt.UTC().Format(time.RFC3339Nano)},
		entry.BackendsObserved, "the retried attempt records what it saw, so the same Backend state cannot retrigger it")
}

// A relabel redeploys a Programmed Backend, possibly to the gateway that refused the RestApi,
// without changing its generation or its Programmed condition. The fingerprint of the labels it
// was deployed with changes, and that is worth one attempt.
func TestRestApiRetriesWhenARelabelRedeploysTheBackend(t *testing.T) {
	failedAt := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
	gw := programmedGateway("gw-relabel", failedAt.Add(-time.Hour))
	registerRetryGateway(t, gw)
	programmedAt := failedAt.Add(-time.Hour)
	backend := namedBackendCR(retryTestNS, "orders-eu", &programmedAt)
	backend.Annotations = map[string]string{annBackendLabelsFingerprint: "relabelled"}
	r := newRetryRestApiReconciler(backendRetryClient(t, gw, refusedForBackend("gw-relabel", failedAt), backend))
	trackingKey := types.NamespacedName{Namespace: retryTestNS, Name: "api-backend"}.String()
	before := retryTestNS + "/orders-eu@" + programmedAt.UTC().Format(time.RFC3339Nano)
	r.apiTracker.Set(trackingKey, &APITrackingEntry{
		Generation: 2, Status: TrackingStatusDeployed,
		BackendsObserved: backendsObservation{Recorded: true, State: before + "#original"},
	})

	after := decideRestApi(t, r, "api-backend")
	assert.Equal(t, apiv1.APIProgrammedReasonRetrying, programmedCondition(after).Reason, "a new deployment attempt must have run")
	entry, ok := r.apiTracker.Get(trackingKey)
	require.True(t, ok)
	assert.Equal(t, backendsObservation{Recorded: true, State: before + "#relabelled"}, entry.BackendsObserved,
		"the retried attempt records the new labels, so the same state cannot retrigger it")
}

// Without a tracker entry (the operator restarted) a Programmed Backend is worth one attempt.
func TestRestApiRetriesOnceAfterRestartWhenTheBackendIsProgrammed(t *testing.T) {
	failedAt := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
	gw := programmedGateway("gw-restart", failedAt.Add(-time.Hour))
	registerRetryGateway(t, gw)
	programmedAt := failedAt.Add(-30 * time.Second)
	r := newRetryRestApiReconciler(backendRetryClient(t, gw, refusedForBackend("gw-restart", failedAt),
		namedBackendCR(retryTestNS, "orders-eu", &programmedAt)))

	after := decideRestApi(t, r, "api-backend")
	assert.Equal(t, apiv1.APIProgrammedReasonRetrying, programmedCondition(after).Reason)
}

func TestRestApiKeepsBackendNotFound(t *testing.T) {
	failedAt := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
	programmedAt := failedAt.Add(30 * time.Second)
	seen := backendsObservation{Recorded: true, State: retryTestNS + "/orders-eu@" + programmedAt.UTC().Format(time.RFC3339Nano)}
	seenRelabelled := namedBackendCR(retryTestNS, "orders-eu", &programmedAt)
	seenRelabelled.Annotations = map[string]string{annBackendLabelsFingerprint: "relabelled"}
	seenWithLabels := backendsObservation{Recorded: true, State: seen.State + "#relabelled"}
	stale := namedBackendCR(retryTestNS, "orders-eu", &programmedAt)
	stale.Generation = 2 // changed since it was Programmed, and not deployed again yet

	for name, tc := range map[string]struct {
		backend  *choreolabsv1.Backend
		observed backendsObservation
	}{
		"no Backend of that name":            {nil, backendsObservation{Recorded: true}},
		"the Backend is not Programmed yet":  {namedBackendCR(retryTestNS, "orders-eu", nil), backendsObservation{Recorded: true}},
		"another Backend is Programmed":      {namedBackendCR(retryTestNS, "orders-us", &programmedAt), backendsObservation{Recorded: true}},
		"the attempt already saw it":         {namedBackendCR(retryTestNS, "orders-eu", &programmedAt), seen},
		"the attempt already saw its labels": {seenRelabelled, seenWithLabels},
		"the Backend changed since":          {stale, backendsObservation{Recorded: true}},
	} {
		t.Run(name, func(t *testing.T) {
			gw := programmedGateway("gw-keep", failedAt.Add(-time.Hour))
			registerRetryGateway(t, gw)
			objs := []client.Object{gw, refusedForBackend("gw-keep", failedAt)}
			if tc.backend != nil {
				objs = append(objs, tc.backend)
			}
			r := newRetryRestApiReconciler(backendRetryClient(t, objs...))
			r.apiTracker.Set(types.NamespacedName{Namespace: retryTestNS, Name: "api-backend"}.String(),
				&APITrackingEntry{Generation: 2, Status: TrackingStatusDeployed, BackendsObserved: tc.observed})

			after := decideRestApi(t, r, "api-backend")
			assert.Equal(t, apiv1.APIProgrammedReasonBackendNotFound, programmedCondition(after).Reason)
			assert.True(t, after.Status.LastUpdateTime.Equal(&failedAt), "no new attempt ran")
		})
	}
}

// A Backend's events reach exactly the RestApis whose own upstream names it, in any namespace.
func TestEnqueueRestApisForBackend(t *testing.T) {
	naming := restApiNamingBackend("gw")
	elsewhere := restApiNamingBackend("gw")
	elsewhere.Name, elsewhere.Namespace = "api-elsewhere", "team-b"
	shadowed := restApiNamingBackend("gw")
	shadowed.Name = "api-shadowed"
	shadowed.Spec.UpstreamDefinitions = []apiv1.UpstreamDefinition{{Name: "orders-eu"}}
	unrelated := restApiNamingBackend("gw")
	unrelated.Name = "api-unrelated"
	unrelated.Spec.Upstream.Main.Ref = ptrTo("orders-us")
	r := newRetryRestApiReconciler(backendRetryClient(t, naming, elsewhere, shadowed, unrelated))

	got := r.enqueueRestApisForBackend(context.Background(), namedBackendCR("team-a", "orders-eu", nil))
	var names []string
	for _, req := range got {
		names = append(names, req.String())
	}
	assert.ElementsMatch(t, []string{retryTestNS + "/api-backend", "team-b/api-elsewhere"}, names)
}

func TestBackendProgrammedPredicate(t *testing.T) {
	p := backendProgrammedPredicate()
	now := time.Now()
	notYet := namedBackendCR(retryTestNS, "orders-eu", nil)
	programmed := namedBackendCR(retryTestNS, "orders-eu", &now)
	relabelled := programmed.DeepCopy()
	relabelled.Labels = map[string]string{"team": "orders"}

	assert.True(t, p.Create(event.CreateEvent{Object: notYet}))
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: notYet, ObjectNew: programmed}), "it became Programmed")
	assert.False(t, p.Update(event.UpdateEvent{ObjectOld: programmed, ObjectNew: relabelled}), "its Programmed state didn't change")
	redeployed := relabelled.DeepCopy()
	redeployed.Annotations = map[string]string{annBackendLabelsFingerprint: backendLabelsFingerprint(relabelled.Labels)}
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: relabelled, ObjectNew: redeployed}), "the relabel was deployed")
	assert.False(t, p.Delete(event.DeleteEvent{Object: programmed}))
}

// One of the names is a Backend that has no CR, created through the gateway's management API. The
// operator cannot see it, so it must not wait for it: the RestApi is retried when the Backend
// that does have a CR is Programmed.
func TestRestApiRetriesWhenOnlyOneNamedBackendHasACR(t *testing.T) {
	failedAt := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
	gw := programmedGateway("gw-mixed", failedAt.Add(-time.Hour))
	registerRetryGateway(t, gw)
	programmedAt := failedAt.Add(30 * time.Second)
	api := refusedForBackend("gw-mixed", failedAt)
	api.Spec.Upstream.Sandbox = &apiv1.Upstream{Ref: ptrTo("made-with-the-rest-api")}
	r := newRetryRestApiReconciler(backendRetryClient(t, gw, api, namedBackendCR(retryTestNS, "orders-eu", &programmedAt)))
	trackingKey := types.NamespacedName{Namespace: retryTestNS, Name: "api-backend"}.String()
	r.apiTracker.Set(trackingKey, &APITrackingEntry{
		Generation: 2, Status: TrackingStatusDeployed, BackendsObserved: backendsObservation{Recorded: true},
	})

	after := decideRestApi(t, r, "api-backend")

	assert.Equal(t, apiv1.APIProgrammedReasonRetrying, programmedCondition(after).Reason)

	// The retried attempt saw the same Backends, so it is not retried again until that changes.
	entry, _ := r.apiTracker.Get(trackingKey)
	assert.False(t, backendsProgrammedSinceFailure(context.Background(), r.Client, after, entry.BackendsObserved))
}

// The gateway could not check whether the Backend exists (its database was briefly unavailable).
// It answers 400 like a validation error, but nothing is wrong with the RestApi, so the operator
// retries instead of leaving it Invalid.
func TestRetryBackendLookupFailure(t *testing.T) {
	lookupFailed := &gatewayclient.NonRetryableError{StatusCode: http.StatusBadRequest, Err: errors.New(
		`gateway returned status 400: {"errors":[{"field":"spec.upstream.main.ref","message":"Referenced upstream definition 'orders-eu' ` +
			`not found in upstreamDefinitions, and the gateway could not check for a Backend named 'orders-eu'; try again"}]}`)}
	var retryable *gatewayclient.RetryableError
	require.True(t, errors.As(retryBackendLookupFailure(lookupFailed), &retryable))
	assert.Equal(t, http.StatusBadRequest, retryable.StatusCode)

	notFound := &gatewayclient.NonRetryableError{StatusCode: http.StatusBadRequest, Err: errors.New(backendNotFoundBody)}
	assert.Same(t, error(notFound), retryBackendLookupFailure(notFound), "a missing Backend stays BackendNotFound")
	otherStatus := &gatewayclient.NonRetryableError{StatusCode: http.StatusConflict, Err: lookupFailed.Err}
	assert.Same(t, error(otherStatus), retryBackendLookupFailure(otherStatus))
	plain := errors.New("connection refused")
	assert.Same(t, plain, retryBackendLookupFailure(plain))
}
