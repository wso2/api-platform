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
	"regexp"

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

const modelFinalizer = "gateway.api-platform.wso2.com/model-finalizer"

// ModelReconciler reconciles Model CRs against the gateway-controller
// management API at /models.
type ModelReconciler struct {
	GenericReconciler
}

// NewModelReconciler constructs a fully wired Model reconciler.
func NewModelReconciler(c client.Client, cfg *config.OperatorConfig, logger *slog.Logger, tracker *ResourceTracker) *ModelReconciler {
	r := &ModelReconciler{}
	r.Client = c
	r.Config = cfg
	r.Logger = logger
	r.Tracker = tracker
	r.Adapter = &modelAdapter{}
	return r
}

//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=models,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=models/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=models/finalizers,verbs=update
//+kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
//+kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch

// SetupWithManager registers the controller with mgr.
func (r *ModelReconciler) SetupWithManager(mgr ctrl.Manager) error {
	opts := controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles(r.Config.Reconciliation.MaxConcurrentReconciles)}
	return ctrl.NewControllerManagedBy(mgr).
		Named("model").
		WithOptions(opts).
		For(&apiv1.Model{}).
		Watches(&apiv1.APIGateway{},
			handler.EnqueueRequestsFromMapFunc(enqueueAllOfKind(r.Client, &apiv1.ModelList{})),
			builder.WithPredicates(gatewayWatchPredicate())).
		Watches(&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(enqueueModelsForSecret(r.Client)),
			builder.WithPredicates(secretMutationPredicate())).
		Watches(&corev1.ConfigMap{},
			handler.EnqueueRequestsFromMapFunc(enqueueModelsForConfigMap(r.Client)),
			builder.WithPredicates(configMapMutationPredicate())).
		Complete(r)
}

type modelAdapter struct{}

func (a *modelAdapter) Kind() string             { return "Model" }
func (a *modelAdapter) FinalizerName() string    { return modelFinalizer }
func (a *modelAdapter) NewObject() client.Object { return &apiv1.Model{} }
func (a *modelAdapter) IsUUIDKeyed() bool        { return false }

func (a *modelAdapter) Handle(obj client.Object) string {
	return obj.GetName()
}

func (a *modelAdapter) GetStatus(obj client.Object) *apiv1.ResourceStatus {
	return &obj.(*apiv1.Model).Status
}

func (a *modelAdapter) SetStatusId(obj client.Object, id string) {
	obj.(*apiv1.Model).Status.Id = id
}

func (a *modelAdapter) GatewaySelectionKey(obj client.Object) (string, map[string]string) {
	cr := obj.(*apiv1.Model)
	return cr.Namespace, cr.Labels
}

func (a *modelAdapter) needsRedeployForExternalDeps(ctx context.Context, c client.Client, obj client.Object) (bool, error) {
	fp, err := modelExternalDepsFingerprint(ctx, c, obj.(*apiv1.Model))
	if err != nil {
		return false, err
	}
	return externalDepsFingerprintChanged(obj, annModelPolicyValueFromFingerprint, fp), nil
}

func (a *modelAdapter) onExternalDepsApplied(ctx context.Context, c client.Client, obj client.Object, fingerprint string) error {
	return patchExternalDepsFingerprint(ctx, c, obj, &apiv1.Model{}, annModelPolicyValueFromFingerprint, fingerprint)
}

func (a *modelAdapter) Deploy(ctx context.Context, k8sClient client.Client, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) (DeployResult, error) {
	cr := obj.(*apiv1.Model)

	// Fingerprinted before anything below reads a Secret or ConfigMap, so the
	// recorded revision is never newer than what was deployed (see Agent).
	fp, err := modelExternalDepsFingerprint(ctx, k8sClient, cr)
	if err != nil {
		return DeployResult{}, err
	}

	// Resolve against a copy: the resolved plaintext must reach the gateway
	// payload only, never be written back onto the CR.
	spec := *cr.Spec.DeepCopy()
	if err := resolveParamsRefsValueFrom(ctx, k8sClient, cr.Namespace, modelParamsRefs(&spec)); err != nil {
		return DeployResult{}, err
	}

	specPayload := interface{}(spec)
	if modelHasTargetAuth(&spec) {
		m, err := specToJSONMap(spec)
		if err != nil {
			return DeployResult{}, &gatewayclient.NonRetryableError{Err: err}
		}
		for i := range spec.Targets {
			if spec.Targets[i].Auth == nil {
				continue
			}
			fieldPath := fmt.Sprintf("spec.targets[%d].auth.value", i)
			resolved, err := resolveLLMProviderUpstreamAuth(ctx, k8sClient, cr.Namespace, spec.Targets[i].Auth, fieldPath)
			if err != nil {
				return DeployResult{}, err
			}
			if resolved == nil {
				return DeployResult{}, &gatewayclient.NonRetryableError{Err: fmt.Errorf("internal: targets[%d].auth resolution produced nil", i)}
			}
			// The management API takes auth.value as a plain string; the CR
			// carries the richer SecretValueSource shape.
			if err := flattenListItemAuthCredentialValue(m, "targets", i, *resolved); err != nil {
				return DeployResult{}, &gatewayclient.NonRetryableError{Err: err}
			}
		}
		specPayload = m
	}

	body, err := gatewayclient.BuildEnvelopeYAML(gatewayclient.ManagementArtifactAPIVersion, "Model",
		gatewayclient.EnvelopeMetadata{
			Name:        cr.Name,
			Labels:      cr.Labels,
			Annotations: cr.Annotations,
		}, specPayload)
	if err != nil {
		return DeployResult{}, &gatewayclient.NonRetryableError{Err: fmt.Errorf("build payload: %w", err)}
	}
	if err := deployEnvelopeResource(ctx, gatewayEndpoint, gatewayclient.ModelsPath(), cr.Name, body, authFn); err != nil {
		return DeployResult{}, rewriteModelDeployDependencyErrors(err)
	}
	return DeployResult{Fingerprint: fp}, nil
}

func (a *modelAdapter) Delete(ctx context.Context, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) error {
	cr := obj.(*apiv1.Model)
	return gatewayclient.DeleteResource(ctx, gatewayEndpoint, gatewayclient.ModelsPath(), cr.Name, authFn)
}

func modelHasTargetAuth(spec *apiv1.ModelConfigData) bool {
	for i := range spec.Targets {
		if spec.Targets[i].Auth != nil {
			return true
		}
	}
	return false
}

// modelDependencyNotFound matches the gateway's validation messages for a
// Model that names a model endpoint or an LLM provider the gateway does not
// have yet: "model endpoint 'partners' not found", "provider 'openai' not found".
var modelDependencyNotFound = regexp.MustCompile(`(model endpoint|provider) '[^']+' not found`)

// rewriteModelDeployDependencyErrors turns the gateway's 400 for a missing
// model endpoint or provider into a RetryableError: with resources applied
// together, a Model often reaches the gateway before the ModelEndpoint or
// LlmProvider it names.
func rewriteModelDeployDependencyErrors(err error) error {
	var nr *gatewayclient.NonRetryableError
	if !errors.As(err, &nr) {
		return err
	}
	if nr.StatusCode == http.StatusBadRequest && modelDependencyNotFound.MatchString(nr.Err.Error()) {
		return &gatewayclient.RetryableError{Err: nr.Err, StatusCode: nr.StatusCode}
	}
	return err
}
