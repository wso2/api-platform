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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"log/slog"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/config"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
)

const subscriptionPlanFinalizer = "gateway.api-platform.wso2.com/subscriptionplan-finalizer"

// SubscriptionPlanReconciler reconciles SubscriptionPlan CRs against
// /subscription-plans. The gateway issues a UUID id on first POST that the
// controller persists to .status.id.
type SubscriptionPlanReconciler struct {
	GenericReconciler
}

// NewSubscriptionPlanReconciler constructs a fully wired reconciler.
func NewSubscriptionPlanReconciler(c client.Client, cfg *config.OperatorConfig, logger *slog.Logger, tracker *ResourceTracker) *SubscriptionPlanReconciler {
	r := &SubscriptionPlanReconciler{}
	r.Client = c
	r.Config = cfg
	r.Logger = logger
	r.Tracker = tracker
	r.Adapter = &subscriptionPlanAdapter{}
	return r
}

//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=subscriptionplans,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=subscriptionplans/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=subscriptionplans/finalizers,verbs=update

// SetupWithManager registers the controller with mgr.
func (r *SubscriptionPlanReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.bindEventRecorder(mgr)
	opts := controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles(r.Config.Reconciliation.MaxConcurrentReconciles)}
	return ctrl.NewControllerManagedBy(mgr).
		Named("subscriptionplan").
		WithOptions(opts).
		For(&apiv1.SubscriptionPlan{}).
		Watches(&apiv1.APIGateway{},
			handler.EnqueueRequestsFromMapFunc(enqueueAllOfKind(r.Client, &apiv1.SubscriptionPlanList{})),
			builder.WithPredicates(gatewayWatchPredicate())).
		Complete(r)
}

type subscriptionPlanAdapter struct{}

func (a *subscriptionPlanAdapter) Kind() string             { return "SubscriptionPlan" }
func (a *subscriptionPlanAdapter) FinalizerName() string    { return subscriptionPlanFinalizer }
func (a *subscriptionPlanAdapter) NewObject() client.Object { return &apiv1.SubscriptionPlan{} }
func (a *subscriptionPlanAdapter) IsUUIDKeyed() bool        { return true }

func (a *subscriptionPlanAdapter) Handle(obj client.Object) string {
	return obj.(*apiv1.SubscriptionPlan).Status.Id
}

func (a *subscriptionPlanAdapter) GetStatus(obj client.Object) *apiv1.ResourceStatus {
	return &obj.(*apiv1.SubscriptionPlan).Status
}

func (a *subscriptionPlanAdapter) SetStatusId(obj client.Object, id string) {
	obj.(*apiv1.SubscriptionPlan).Status.Id = id
}

func (a *subscriptionPlanAdapter) GatewaySelectionKey(obj client.Object) (string, map[string]string) {
	cr := obj.(*apiv1.SubscriptionPlan)
	return cr.Namespace, cr.Labels
}

func (a *subscriptionPlanAdapter) Deploy(ctx context.Context, _ client.Client, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) (DeployResult, error) {
	cr := obj.(*apiv1.SubscriptionPlan)

	planID := cr.Status.Id
	if planID == "" {
		// Recover when the plan exists in the gateway but status.id was never
		// persisted (optimistic-lock / ordering races). Listing by planName
		// avoids skipping forever in the "already Programmed" reconcile path.
		// A recovered plan is updated below like any other, so it gets the CR's
		// spec and its conditions are checked before the plan counts as deployed.
		recoverID, err := gatewayclient.FindSubscriptionPlanIDByPlanName(ctx, gatewayEndpoint, cr.Spec.PlanName, authFn)
		if err != nil {
			return DeployResult{}, err
		}
		planID = recoverID
	}

	if planID == "" {
		payload := gatewayclient.SubscriptionPlanCreatePayload{
			PlanName:           cr.Spec.PlanName,
			BillingPlan:        cr.Spec.BillingPlan,
			Status:             cr.Spec.Status,
			StopOnQuotaReach:   cr.Spec.StopOnQuotaReach,
			ThrottleLimitCount: cr.Spec.ThrottleLimitCount,
			ThrottleLimitUnit:  cr.Spec.ThrottleLimitUnit,
			Conditions:         planConditions(cr.Spec.Conditions),
		}
		if payload.Conditions != nil {
			// The gateway refuses stopOnQuotaReach next to conditions: onExceed on the
			// request-count condition says what happens at the limit.
			payload.StopOnQuotaReach = nil
		}
		if cr.Spec.ExpiryTime != nil {
			t := cr.Spec.ExpiryTime.Time
			payload.ExpiryTime = (*time.Time)(&t)
		}
		resp, err := gatewayclient.CreateSubscriptionPlan(ctx, gatewayEndpoint, payload, authFn)
		if err != nil {
			return DeployResult{}, err
		}
		if err := checkConditionsStored(payload.Conditions, resp); err != nil {
			// Remove the plan the gateway made without its conditions. If that fails, a later
			// reconcile finds it by name and updates it, which runs this check again.
			if delErr := gatewayclient.DeleteSubscriptionPlan(ctx, gatewayEndpoint, resp.Id, authFn); delErr != nil {
				return DeployResult{}, fmt.Errorf("%w; removing the plan it created also failed: %v", err, delErr)
			}
			return DeployResult{}, err
		}
		return DeployResult{Id: resp.Id}, nil
	}

	updatePayload := gatewayclient.SubscriptionPlanUpdatePayload{
		PlanName:           &cr.Spec.PlanName,
		BillingPlan:        cr.Spec.BillingPlan,
		Status:             cr.Spec.Status,
		StopOnQuotaReach:   cr.Spec.StopOnQuotaReach,
		ThrottleLimitCount: cr.Spec.ThrottleLimitCount,
		ThrottleLimitUnit:  cr.Spec.ThrottleLimitUnit,
	}
	// The gateway keeps conditions a PUT leaves out, so send [] when the CR has
	// no conditions and no legacy throttle limit to clear removed ones.
	if conditions := planConditions(cr.Spec.Conditions); len(conditions) > 0 || !hasLegacyThrottleLimit(cr.Spec) {
		if conditions == nil {
			conditions = []gatewayclient.SubscriptionPlanCondition{}
		}
		updatePayload.Conditions = &conditions
		// The gateway refuses stopOnQuotaReach next to conditions, [] included. With conditions,
		// onExceed decides what happens at the limit; without a limit, stopOnQuotaReach does nothing.
		updatePayload.StopOnQuotaReach = nil
	}
	if cr.Spec.ExpiryTime != nil {
		t := cr.Spec.ExpiryTime.Time
		updatePayload.ExpiryTime = (*time.Time)(&t)
	}
	resp, err := gatewayclient.UpdateSubscriptionPlan(ctx, gatewayEndpoint, planID, updatePayload, authFn)
	if err != nil && updatePayload.Conditions == nil && isBadRequest(err) {
		// A legacy update adds the request-count condition before clearUndefinedConditions can
		// remove the others, so a plan already holding the most conditions the gateway allows is
		// refused. Clear the conditions the resource no longer defines first, then send it again.
		empty := []gatewayclient.SubscriptionPlanCondition{}
		if _, clearErr := gatewayclient.UpdateSubscriptionPlan(ctx, gatewayEndpoint, planID,
			gatewayclient.SubscriptionPlanUpdatePayload{Conditions: &empty}, authFn); clearErr == nil {
			resp, err = gatewayclient.UpdateSubscriptionPlan(ctx, gatewayEndpoint, planID, updatePayload, authFn)
		}
	}
	if err != nil {
		return DeployResult{}, err
	}
	if updatePayload.Conditions != nil {
		if err := checkConditionsStored(*updatePayload.Conditions, resp); err != nil {
			return DeployResult{}, err
		}
		return DeployResult{Id: planID}, nil
	}
	if err := clearUndefinedConditions(ctx, gatewayEndpoint, planID, resp, authFn); err != nil {
		return DeployResult{}, err
	}
	return DeployResult{Id: planID}, nil
}

// clearUndefinedConditions removes the conditions a legacy throttle update left on the gateway.
// Such an update replaces only the plan's request-count condition and keeps the others, but a
// resource with the throttle fields defines no other conditions: its conditions were removed in an
// edit the operator did not reconcile on its own, such as one followed by setting the throttle
// fields before the next reconcile. The plan is sent again with only its request-count conditions,
// which replaces the stored list, so it is not reported as deployed with conditions it no longer
// has. A gateway that predates conditions reports none, and nothing is sent.
func clearUndefinedConditions(ctx context.Context, gatewayEndpoint, planID string,
	resp *gatewayclient.SubscriptionPlanResponse, authFn gatewayclient.AuthHeaderFunc) error {
	if resp == nil || resp.ConditionCount == 0 {
		return nil
	}
	kept := []gatewayclient.SubscriptionPlanCondition{}
	for _, c := range resp.Conditions {
		if c.Type == requestCountConditionType {
			kept = append(kept, c)
		}
	}
	if len(kept) == resp.ConditionCount {
		return nil
	}
	cleared, err := gatewayclient.UpdateSubscriptionPlan(ctx, gatewayEndpoint, planID,
		gatewayclient.SubscriptionPlanUpdatePayload{Conditions: &kept}, authFn)
	if err != nil {
		return fmt.Errorf("removing conditions the resource no longer defines: %w", err)
	}
	if cleared == nil || cleared.ConditionCount != len(kept) {
		return fmt.Errorf("the gateway still holds conditions the resource no longer defines")
	}
	return nil
}

// isBadRequest reports whether the gateway refused a request as invalid (HTTP 400).
func isBadRequest(err error) bool {
	var nr *gatewayclient.NonRetryableError
	return errors.As(err, &nr) && nr.StatusCode == http.StatusBadRequest
}

// requestCountConditionType is the condition the legacy throttle fields map to.
const requestCountConditionType = "request-count"

func (a *subscriptionPlanAdapter) Delete(ctx context.Context, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) error {
	cr := obj.(*apiv1.SubscriptionPlan)
	planID := cr.Status.Id
	if planID == "" {
		// The gateway can hold the plan without status.id ever being saved, such as when a
		// create's rollback failed. Find it by name, as Deploy does, so it is not left behind.
		recovered, err := gatewayclient.FindSubscriptionPlanIDByPlanName(ctx, gatewayEndpoint, cr.Spec.PlanName, authFn)
		if err != nil {
			return err
		}
		if recovered == "" {
			return nil
		}
		planID = recovered
	}
	return gatewayclient.DeleteSubscriptionPlan(ctx, gatewayEndpoint, planID, authFn)
}

// checkConditionsStored refuses a plan whose conditions the gateway did not keep. A gateway that
// predates subscription plan conditions ignores the field and answers without them, which would
// otherwise leave the resource Programmed with conditions that are neither stored nor enforced.
func checkConditionsStored(sent []gatewayclient.SubscriptionPlanCondition, resp *gatewayclient.SubscriptionPlanResponse) error {
	if len(sent) == 0 || resp == nil || resp.ConditionCount >= len(sent) {
		return nil
	}
	return fmt.Errorf("the gateway did not store the plan's conditions (sent %d, stored %d): "+
		"it needs a gateway release that supports subscription plan conditions", len(sent), resp.ConditionCount)
}

// hasLegacyThrottleLimit reports whether the spec sets the legacy throttle
// fields, which the gateway does not accept together with conditions.
func hasLegacyThrottleLimit(spec apiv1.SubscriptionPlanSpec) bool {
	return spec.ThrottleLimitCount != nil || spec.ThrottleLimitUnit != nil
}

// planConditions maps the CR conditions to the management-API shape.
func planConditions(in []apiv1.SubscriptionPlanCondition) []gatewayclient.SubscriptionPlanCondition {
	if len(in) == 0 {
		return nil
	}
	out := make([]gatewayclient.SubscriptionPlanCondition, 0, len(in))
	for _, c := range in {
		params := json.RawMessage("{}")
		if c.Params != nil && len(c.Params.Raw) > 0 {
			params = json.RawMessage(c.Params.Raw)
		}
		out = append(out, gatewayclient.SubscriptionPlanCondition{Id: c.Id, Type: c.Type, Params: params})
	}
	return out
}
