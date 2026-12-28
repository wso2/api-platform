/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	corev1 "k8s.io/api/core/v1"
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

const modelEndpointFinalizer = "gateway.api-platform.wso2.com/modelendpoint-finalizer"

// ModelEndpointReconciler reconciles ModelEndpoint CRs against the
// gateway-controller management API at /model-endpoints.
type ModelEndpointReconciler struct {
	GenericReconciler
}

// NewModelEndpointReconciler constructs a fully wired ModelEndpoint reconciler.
func NewModelEndpointReconciler(c client.Client, cfg *config.OperatorConfig, logger *slog.Logger, tracker *ResourceTracker) *ModelEndpointReconciler {
	r := &ModelEndpointReconciler{}
	r.Client = c
	r.Config = cfg
	r.Logger = logger
	r.Tracker = tracker
	r.Adapter = &modelEndpointAdapter{}
	return r
}

//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=modelendpoints,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=modelendpoints/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=modelendpoints/finalizers,verbs=update
//+kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
//+kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch

// SetupWithManager registers the controller with mgr.
func (r *ModelEndpointReconciler) SetupWithManager(mgr ctrl.Manager) error {
	opts := controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles(r.Config.Reconciliation.MaxConcurrentReconciles)}
	return ctrl.NewControllerManagedBy(mgr).
		Named("modelendpoint").
		WithOptions(opts).
		For(&apiv1.ModelEndpoint{}).
		Watches(&apiv1.APIGateway{},
			handler.EnqueueRequestsFromMapFunc(enqueueAllOfKind(r.Client, &apiv1.ModelEndpointList{})),
			builder.WithPredicates(gatewayWatchPredicate())).
		Watches(&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(enqueueModelEndpointsForSecret(r.Client)),
			builder.WithPredicates(secretMutationPredicate())).
		Watches(&corev1.ConfigMap{},
			handler.EnqueueRequestsFromMapFunc(enqueueModelEndpointsForConfigMap(r.Client)),
			builder.WithPredicates(configMapMutationPredicate())).
		Complete(r)
}

type modelEndpointAdapter struct{}

func (a *modelEndpointAdapter) Kind() string             { return "ModelEndpoint" }
func (a *modelEndpointAdapter) FinalizerName() string    { return modelEndpointFinalizer }
func (a *modelEndpointAdapter) NewObject() client.Object { return &apiv1.ModelEndpoint{} }
func (a *modelEndpointAdapter) IsUUIDKeyed() bool        { return false }

func (a *modelEndpointAdapter) Handle(obj client.Object) string {
	return obj.GetName()
}

func (a *modelEndpointAdapter) GetStatus(obj client.Object) *apiv1.ResourceStatus {
	return &obj.(*apiv1.ModelEndpoint).Status
}

func (a *modelEndpointAdapter) SetStatusId(obj client.Object, id string) {
	obj.(*apiv1.ModelEndpoint).Status.Id = id
}

func (a *modelEndpointAdapter) GatewaySelectionKey(obj client.Object) (string, map[string]string) {
	cr := obj.(*apiv1.ModelEndpoint)
	return cr.Namespace, cr.Labels
}

func (a *modelEndpointAdapter) needsRedeployForExternalDeps(ctx context.Context, c client.Client, obj client.Object) (bool, error) {
	fp, err := modelEndpointExternalDepsFingerprint(ctx, c, obj.(*apiv1.ModelEndpoint))
	if err != nil {
		return false, err
	}
	return externalDepsFingerprintChanged(obj, annModelEndpointPolicyValueFromFingerprint, fp), nil
}

func (a *modelEndpointAdapter) onExternalDepsApplied(ctx context.Context, c client.Client, obj client.Object, fingerprint string) error {
	return patchExternalDepsFingerprint(ctx, c, obj, &apiv1.ModelEndpoint{}, annModelEndpointPolicyValueFromFingerprint, fingerprint)
}

func (a *modelEndpointAdapter) Deploy(ctx context.Context, k8sClient client.Client, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) (DeployResult, error) {
	cr := obj.(*apiv1.ModelEndpoint)

	// Fingerprinted before anything below reads a Secret or ConfigMap, so the
	// recorded revision is never newer than what was deployed (see Agent).
	fp, err := modelEndpointExternalDepsFingerprint(ctx, k8sClient, cr)
	if err != nil {
		return DeployResult{}, err
	}

	// Resolve against a copy: the resolved plaintext must reach the gateway
	// payload only, never be written back onto the CR.
	spec := *cr.Spec.DeepCopy()
	if err := resolveParamsRefsValueFrom(ctx, k8sClient, cr.Namespace, modelEndpointParamsRefs(&spec)); err != nil {
		return DeployResult{}, err
	}

	body, err := gatewayclient.BuildEnvelopeYAML(gatewayclient.ManagementArtifactAPIVersion, "ModelEndpoint",
		gatewayclient.EnvelopeMetadata{
			Name:        cr.Name,
			Labels:      cr.Labels,
			Annotations: cr.Annotations,
		}, spec)
	if err != nil {
		return DeployResult{}, &gatewayclient.NonRetryableError{Err: fmt.Errorf("build payload: %w", err)}
	}
	if err := deployEnvelopeResource(ctx, gatewayEndpoint, gatewayclient.ModelEndpointsPath(), cr.Name, body, authFn); err != nil {
		return DeployResult{}, err
	}
	return DeployResult{Fingerprint: fp}, nil
}

// Delete removes the endpoint from the gateway. The gateway refuses to delete
// an endpoint a deployed Model still names (409); that error is returned, so
// the finalizer retries until those Models are gone.
//
// The gateway also refuses, for as long as controller.models.endpoint.provision
// is set, to delete the endpoint it provisions itself (openai). A ModelEndpoint
// CR of that name only edited the endpoint, so its deletion succeeds and leaves
// the endpoint on the gateway with the configuration it last had; retrying
// would hold the CR in Terminating forever.
func (a *modelEndpointAdapter) Delete(ctx context.Context, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) error {
	cr := obj.(*apiv1.ModelEndpoint)
	err := gatewayclient.DeleteResource(ctx, gatewayEndpoint, gatewayclient.ModelEndpointsPath(), cr.Name, authFn)
	if isProvisionedModelEndpointRefusal(err) {
		return nil
	}
	return err
}

// isProvisionedModelEndpointRefusal reports whether err is the gateway's 409 for
// deleting the model endpoint it provisions.
func isProvisionedModelEndpointRefusal(err error) bool {
	var nr *gatewayclient.NonRetryableError
	if !errors.As(err, &nr) || nr.StatusCode != http.StatusConflict {
		return false
	}
	return strings.Contains(nr.Err.Error(), "it is provisioned by the gateway")
}
