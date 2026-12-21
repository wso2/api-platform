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
	"net/http"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	choreolabsv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/choreolabs/v1"
	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
)

// The gateway refuses a RestApi whose upstream.main.ref or upstream.sandbox.ref names neither one
// of its upstream definitions nor a gateway-wide Backend (400). A RestApi applied before the
// Backend CR it names is therefore refused until that Backend is on the gateway. The operator
// records the refusal as BackendNotFound and deploys the RestApi again once the Backends it
// names are Programmed, so the order the CRs are applied in doesn't matter.

// restApiBackendRefs returns the names the RestApi's upstream.main.ref and upstream.sandbox.ref
// give that none of its upstream definitions has, sorted and without repeats: the names of
// gateway-wide Backends.
func restApiBackendRefs(api *apiv1.RestApi) []string {
	defined := make(map[string]bool, len(api.Spec.UpstreamDefinitions))
	for _, d := range api.Spec.UpstreamDefinitions {
		defined[d.Name] = true
	}
	seen := map[string]bool{}
	var names []string
	add := func(up *apiv1.Upstream) {
		if up == nil || up.Ref == nil {
			return
		}
		name := strings.TrimSpace(*up.Ref)
		if name == "" || defined[name] || seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	add(&api.Spec.Upstream.Main)
	add(api.Spec.Upstream.Sandbox)
	sort.Strings(names)
	return names
}

// isBackendNotFound reports whether the gateway refused the RestApi because a Backend its own
// upstream names does not exist: a 400 on spec.upstream.main.ref or spec.upstream.sandbox.ref
// that says no Backend of that name exists.
func isBackendNotFound(api *apiv1.RestApi, err *gatewayclient.NonRetryableError) bool {
	if err == nil || err.StatusCode != http.StatusBadRequest || len(restApiBackendRefs(api)) == 0 {
		return false
	}
	msg := err.Error()
	if !strings.Contains(msg, "spec.upstream.main.ref") && !strings.Contains(msg, "spec.upstream.sandbox.ref") {
		return false
	}
	return strings.Contains(msg, "no Backend named")
}

// retryBackendLookupFailure makes the gateway's refusal of a RestApi retryable when the gateway
// could not check whether the Backend its upstream names exists (its database was briefly
// unavailable). The gateway answers that with a 400 like any other validation error, which would
// otherwise leave the RestApi Invalid until it is edited. The text matched is the gateway's
// (pkg/config/api_validator.go).
func retryBackendLookupFailure(err error) error {
	refused, ok := err.(*gatewayclient.NonRetryableError)
	if !ok || refused.StatusCode != http.StatusBadRequest || refused.Err == nil {
		return err
	}
	if strings.Contains(refused.Err.Error(), "could not check for a Backend named") {
		return &gatewayclient.RetryableError{Err: refused.Err, StatusCode: refused.StatusCode}
	}
	return err
}

// backendsObservation is the Programmed state of the Backends a RestApi's upstream names, seen
// when a deployment attempt called the gateway. It is kept in the in-memory tracker entry of the
// attempt, like gatewayObservation.
type backendsObservation struct {
	// Recorded is false when no attempt recorded an observation, for example after an operator
	// restart cleared the tracker.
	Recorded bool
	// State lists each Backend CR of a named Backend that is Programmed, with the time it became
	// so and the labels it was last deployed with. It is empty when none is.
	State string
}

// backendsProgrammedState returns the Programmed state of the named Backends, and whether any
// of them has a Programmed Backend CR. A Backend's name is gateway-wide, so a CR of that name in
// any namespace counts.
//
// The state includes the fingerprint of the labels each Backend was last deployed with. A
// relabel redeploys a Backend, possibly to another gateway, without bumping its generation or
// changing its Programmed condition, so the fingerprint is what shows a RestApi refused on that
// gateway that the Backend may be there now. It is written only after a successful deploy.
func backendsProgrammedState(ctx context.Context, c client.Client, names []string) (string, bool) {
	if len(names) == 0 {
		return "", false
	}
	var list choreolabsv1.BackendList
	if err := c.List(ctx, &list); err != nil {
		return "", false
	}
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[name] = true
	}
	var entries []string
	for i := range list.Items {
		b := &list.Items[i]
		if !wanted[b.Name] || !b.DeletionTimestamp.IsZero() {
			continue
		}
		cond := meta.FindStatusCondition(b.Status.Conditions, apiv1.ConditionProgrammed)
		if cond == nil || cond.Status != metav1.ConditionTrue || cond.ObservedGeneration != b.Generation {
			continue
		}
		entry := b.Namespace + "/" + b.Name + "@" + cond.LastTransitionTime.UTC().Format(time.RFC3339Nano)
		if fp := b.Annotations[annBackendLabelsFingerprint]; fp != "" {
			entry += "#" + fp
		}
		entries = append(entries, entry)
	}
	sort.Strings(entries)
	return strings.Join(entries, ","), len(entries) > 0
}

// observeBackends records the Programmed state of the Backends a RestApi's upstream names, right
// before a deployment attempt calls the gateway.
func observeBackends(ctx context.Context, c client.Client, api *apiv1.RestApi) backendsObservation {
	state, _ := backendsProgrammedState(ctx, c, restApiBackendRefs(api))
	return backendsObservation{Recorded: true, State: state}
}

// backendsProgrammedSinceFailure reports whether a RestApi refused as BackendNotFound should be
// deployed again: a Backend its upstream names is Programmed, and that is news to the attempt
// that failed. observed is what that attempt saw when it called the gateway, so a Backend
// programmed after the attempt but before the failure status was written still triggers a retry.
// The retried attempt records what it saw, so the same state triggers at most one retry. Without
// an observation (the tracker was cleared) the RestApi is retried once.
//
// One Programmed Backend is enough, not all of them: the other name may belong to a Backend that
// has no CR (created through the gateway's management API), which the operator cannot see. If
// the gateway still refuses the RestApi, the attempt costs one call and the next Backend to
// become Programmed triggers another.
func backendsProgrammedSinceFailure(ctx context.Context, c client.Client, api *apiv1.RestApi, observed backendsObservation) bool {
	state, found := backendsProgrammedState(ctx, c, restApiBackendRefs(api))
	if !found {
		return false
	}
	return !observed.Recorded || state != observed.State
}

// enqueueRestApisForBackend enqueues the RestApis whose own upstream names the Backend, so one
// refused before the Backend existed is deployed once it is Programmed.
func (r *RestApiReconciler) enqueueRestApisForBackend(ctx context.Context, obj client.Object) []reconcile.Request {
	backend, ok := obj.(*choreolabsv1.Backend)
	if !ok {
		return nil
	}
	apiList := &apiv1.RestApiList{}
	if err := r.List(ctx, apiList); err != nil {
		log.FromContext(ctx).Error(err, "failed to list RestApis for Backend event", "backend", backend.Name)
		return nil
	}
	var requests []reconcile.Request
	for i := range apiList.Items {
		api := &apiList.Items[i]
		for _, name := range restApiBackendRefs(api) {
			if name == backend.Name {
				requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: api.Namespace, Name: api.Name}})
				break
			}
		}
	}
	return requests
}

// backendProgrammedPredicate passes a Backend's creation, any change to its Programmed condition
// (when it becomes Programmed), and a change to the fingerprint of the labels it was last deployed
// with (when a relabel redeployed it, possibly to another gateway).
func backendProgrammedPredicate() predicate.Funcs {
	return predicate.Funcs{
		CreateFunc: func(event.CreateEvent) bool { return true },
		UpdateFunc: func(evt event.UpdateEvent) bool {
			oldB, okOld := evt.ObjectOld.(*choreolabsv1.Backend)
			newB, okNew := evt.ObjectNew.(*choreolabsv1.Backend)
			if !okOld || !okNew {
				return false
			}
			if oldB.Annotations[annBackendLabelsFingerprint] != newB.Annotations[annBackendLabelsFingerprint] {
				return true
			}
			oldCond := meta.FindStatusCondition(oldB.Status.Conditions, apiv1.ConditionProgrammed)
			newCond := meta.FindStatusCondition(newB.Status.Conditions, apiv1.ConditionProgrammed)
			if oldCond == nil || newCond == nil {
				return oldCond != newCond
			}
			return oldCond.Status != newCond.Status || !oldCond.LastTransitionTime.Equal(&newCond.LastTransitionTime) ||
				oldCond.ObservedGeneration != newCond.ObservedGeneration
		},
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
}
