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

// The gateway refuses to delete a certificate (or another resource) while deployed
// APIs still refer to it. The finalizer then keeps the resource Terminating and the
// delete is retried with the controller's backoff. The helpers here say why, and
// retry a blocked Certificate shortly after an API on its gateway changes, instead of
// waiting out a backoff that can reach minutes.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/registry"
)

const (
	deletionBlockedEventReason = "DeletionBlocked"
	// blockedDeleteRetryDelay is how long after an API change a blocked delete is
	// retried. The gateway's delete check reads state it updates on its next event-hub
	// poll (every 3 s by default), so a retry made at once is still refused.
	blockedDeleteRetryDelay = 5 * time.Second
	// maxDeletionBlockedMessage keeps the condition and Event readable when many APIs
	// refer to the resource.
	maxDeletionBlockedMessage = 1024
)

// reportDeletionBlocked explains a delete the gateway refused because deployed APIs
// still refer to the resource: a DeletionBlocked condition and a Warning Event with
// the gateway's reason. Any other failure is left to the returned error and backoff.
func (r *GenericReconciler) reportDeletionBlocked(ctx context.Context, obj client.Object, err error) {
	var refused *gatewayclient.NonRetryableError
	if !errors.As(err, &refused) || refused.StatusCode != http.StatusConflict {
		return
	}
	msg := truncateMessage("the gateway refuses to delete it: "+gatewayRefusalMessage(refused), maxDeletionBlockedMessage)
	if r.Recorder != nil {
		r.Recorder.Event(obj, corev1.EventTypeWarning, deletionBlockedEventReason, msg)
	}
	if werr := r.updateProgrammed(ctx, obj, metav1.Condition{
		Type:               apiv1.ConditionDeletionBlocked,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: obj.GetGeneration(),
		Reason:             apiv1.ReasonInUse,
		Message:            msg,
		LastTransitionTime: metav1.Now(),
	}); werr != nil {
		r.Logger.Warn("failed to record the blocked delete in status",
			slog.String("kind", r.Adapter.Kind()), slog.String("name", obj.GetName()), slog.Any("error", werr))
	}
}

// gatewayRefusalMessage is the gateway's own explanation: its message, followed by
// each reference it lists (for example "referenced by API 'billing'").
func gatewayRefusalMessage(e *gatewayclient.NonRetryableError) string {
	var body struct {
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if len(e.Body) == 0 || json.Unmarshal(e.Body, &body) != nil || body.Message == "" {
		return e.Error()
	}
	refs := make([]string, 0, len(body.Errors))
	for _, d := range body.Errors {
		if d.Message != "" {
			refs = append(refs, d.Message)
		}
	}
	if len(refs) == 0 {
		return body.Message
	}
	return body.Message + " (" + strings.Join(refs, "; ") + ")"
}

func truncateMessage(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}

// apiDeploymentSettledPredicate passes the API events that can unblock a Certificate
// delete: an API removed from the gateway (deleted) or a deployment that finished at
// its current generation. A spec edit alone does not pass, since the gateway keeps the
// previous version until the redeploy finishes.
func apiDeploymentSettledPredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return true },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			now := settledProgrammed(e.ObjectNew)
			if now == nil {
				return false
			}
			before := settledProgrammed(e.ObjectOld)
			return before == nil || before.ObservedGeneration != now.ObservedGeneration ||
				before.Status != now.Status || before.Reason != now.Reason
		},
	}
}

// settledProgrammed returns the Programmed condition of a RestApi or Agent when it
// records a deployment outcome at the object's current generation. Pending, Retrying
// and GatewayNotReady carry observedGeneration 0, so they never count.
func settledProgrammed(obj client.Object) *metav1.Condition {
	var conds []metav1.Condition
	switch o := obj.(type) {
	case *apiv1.RestApi:
		conds = o.Status.Conditions
	case *apiv1.Agent:
		conds = o.Status.Conditions
	default:
		return nil
	}
	c := meta.FindStatusCondition(conds, apiv1.ConditionProgrammed)
	if c == nil || c.ObservedGeneration == 0 || c.ObservedGeneration != obj.GetGeneration() {
		return nil
	}
	return c
}

// blockedCertificateDeletionHandler retries, delay after a settled API event, the
// Certificate deletes the gateway refused on that API's gateway. A retry still refused
// falls back to the controller's backoff. Each event gets its own timer: the work
// queue keeps only the earliest pending AddAfter per item, so a later API change would
// otherwise be absorbed by a retry scheduled for an earlier one.
func blockedCertificateDeletionHandler(c client.Client, delay time.Duration) handler.EventHandler {
	blocked := enqueueBlockedCertificateDeletions(c)
	schedule := func(ctx context.Context, obj client.Object, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
		for _, req := range blocked(ctx, obj) {
			time.AfterFunc(delay, func() { q.Add(req) })
		}
	}
	return handler.Funcs{
		UpdateFunc: func(ctx context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			schedule(ctx, e.ObjectNew, q)
		},
		DeleteFunc: func(ctx context.Context, e event.DeleteEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			schedule(ctx, e.Object, q)
		},
	}
}

// enqueueBlockedCertificateDeletions maps a settled API event to the Certificates on
// the same gateway whose delete the gateway refused while APIs referred to them. On a
// list failure it returns none: the backoff retries those deletes anyway.
func enqueueBlockedCertificateDeletions(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		apiGateways := matchingGatewayKeys(obj.GetNamespace(), obj.GetLabels())
		if len(apiGateways) == 0 {
			return nil
		}
		var list apiv1.CertificateList
		if err := c.List(ctx, &list); err != nil {
			return nil
		}
		var out []reconcile.Request
		for i := range list.Items {
			cert := &list.Items[i]
			if cert.DeletionTimestamp.IsZero() ||
				!meta.IsStatusConditionTrue(cert.Status.Conditions, apiv1.ConditionDeletionBlocked) {
				continue
			}
			for key := range matchingGatewayKeys(cert.Namespace, cert.Labels) {
				if _, ok := apiGateways[key]; ok {
					out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cert.Namespace, Name: cert.Name}})
					break
				}
			}
		}
		return out
	}
}

func matchingGatewayKeys(namespace string, labels map[string]string) map[string]struct{} {
	keys := map[string]struct{}{}
	for _, gw := range registry.GetGatewayRegistry().FindMatchingGateways(namespace, labels) {
		keys[gw.Namespace+"/"+gw.Name] = struct{}{}
	}
	return keys
}
