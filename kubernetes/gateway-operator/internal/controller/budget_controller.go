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
	"fmt"

	"log/slog"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	choreolabsv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/choreolabs/v1"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/config"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
)

const budgetFinalizer = "gateway.choreolabs.com/budget-finalizer"

// BudgetReconciler reconciles Budget CRs against the gateway-controller management API
// at /budgets.
type BudgetReconciler struct {
	GenericReconciler
}

// NewBudgetReconciler constructs a fully wired Budget reconciler.
func NewBudgetReconciler(c client.Client, cfg *config.OperatorConfig, logger *slog.Logger, tracker *ResourceTracker) *BudgetReconciler {
	r := &BudgetReconciler{}
	r.Client = c
	r.Config = cfg
	r.Logger = logger
	r.Tracker = tracker
	r.Adapter = &budgetAdapter{}
	return r
}

//+kubebuilder:rbac:groups=gateway.choreolabs.com,resources=budgets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=gateway.choreolabs.com,resources=budgets/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=gateway.choreolabs.com,resources=budgets/finalizers,verbs=update

// SetupWithManager registers the controller with mgr.
func (r *BudgetReconciler) SetupWithManager(mgr ctrl.Manager) error {
	opts := controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles(r.Config.Reconciliation.MaxConcurrentReconciles)}
	return ctrl.NewControllerManagedBy(mgr).
		Named("budget").
		WithOptions(opts).
		For(&choreolabsv1.Budget{}).
		Watches(&apiv1.APIGateway{},
			handler.EnqueueRequestsFromMapFunc(enqueueAllOfKind(r.Client, &choreolabsv1.BudgetList{})),
			builder.WithPredicates(gatewayWatchPredicate())).
		Complete(r)
}

// budgetAdapter implements ResourceAdapter for Budget.
type budgetAdapter struct{}

func (a *budgetAdapter) Kind() string             { return "Budget" }
func (a *budgetAdapter) FinalizerName() string    { return budgetFinalizer }
func (a *budgetAdapter) NewObject() client.Object { return &choreolabsv1.Budget{} }
func (a *budgetAdapter) IsUUIDKeyed() bool        { return false }

func (a *budgetAdapter) Handle(obj client.Object) string {
	return obj.GetName()
}

func (a *budgetAdapter) GetStatus(obj client.Object) *apiv1.ResourceStatus {
	return &obj.(*choreolabsv1.Budget).Status
}

func (a *budgetAdapter) SetStatusId(obj client.Object, id string) {
	obj.(*choreolabsv1.Budget).Status.Id = id
}

func (a *budgetAdapter) GatewaySelectionKey(obj client.Object) (string, map[string]string) {
	cr := obj.(*choreolabsv1.Budget)
	return cr.Namespace, cr.Labels
}

// buildBudgetPayload builds the Budget kind sent to the gateway: the CR's spec, and
// spec.labels as the kind's metadata.labels (a list; the CR's own metadata.labels are a
// map and only select the gateway).
func buildBudgetPayload(cr *choreolabsv1.Budget) ([]byte, error) {
	spec, err := specToJSONMap(cr.Spec)
	if err != nil {
		return nil, err
	}
	delete(spec, "labels")
	labels := make([]string, 0, len(cr.Spec.Labels))
	for _, l := range cr.Spec.Labels {
		labels = append(labels, string(l))
	}
	return gatewayclient.BuildBudgetYAML(gatewayclient.BudgetArtifactAPIVersion,
		gatewayclient.BudgetPayloadMetadata{Name: cr.Name, Labels: labels, Annotations: cr.Annotations}, spec)
}

func (a *budgetAdapter) Deploy(ctx context.Context, _ client.Client, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) (DeployResult, error) {
	cr := obj.(*choreolabsv1.Budget)
	body, err := buildBudgetPayload(cr)
	if err != nil {
		return DeployResult{}, &gatewayclient.NonRetryableError{Err: fmt.Errorf("build payload: %w", err)}
	}
	if err := deployEnvelopeResource(ctx, gatewayEndpoint, gatewayclient.BudgetsPath(), cr.Name, body, authFn); err != nil {
		return DeployResult{}, err
	}
	return DeployResult{}, nil
}

func (a *budgetAdapter) Delete(ctx context.Context, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) error {
	cr := obj.(*choreolabsv1.Budget)
	return gatewayclient.DeleteResource(ctx, gatewayEndpoint, gatewayclient.BudgetsPath(), cr.Name, authFn)
}
