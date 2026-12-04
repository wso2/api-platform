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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"

	"log/slog"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/config"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/secretsource"
)

const (
	certificateFinalizer = "gateway.api-platform.wso2.com/certificate-finalizer"
	// certificateContentUnresolved is the content fingerprint while a referenced
	// Secret or key does not exist.
	certificateContentUnresolved = "unresolved"
)

// CertificateReconciler reconciles Certificate CRs against the gateway-
// controller management API at /certificates. The gateway issues a UUID id
// on first POST that the controller persists to .status.id.
type CertificateReconciler struct {
	GenericReconciler
}

// NewCertificateReconciler constructs a fully wired Certificate reconciler.
func NewCertificateReconciler(c client.Client, cfg *config.OperatorConfig, logger *slog.Logger, tracker *ResourceTracker) *CertificateReconciler {
	r := &CertificateReconciler{}
	r.Client = c
	r.Config = cfg
	r.Logger = logger
	r.Tracker = tracker
	r.Adapter = &certificateAdapter{}
	return r
}

//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=certificates,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=certificates/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=gateway.api-platform.wso2.com,resources=certificates/finalizers,verbs=update

// SetupWithManager registers the controller with mgr.
func (r *CertificateReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.bindEventRecorder(mgr)
	opts := controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles(r.Config.Reconciliation.MaxConcurrentReconciles)}
	return ctrl.NewControllerManagedBy(mgr).
		Named("certificate").
		WithOptions(opts).
		For(&apiv1.Certificate{}).
		Watches(&apiv1.APIGateway{},
			handler.EnqueueRequestsFromMapFunc(enqueueAllOfKind(r.Client, &apiv1.CertificateList{})),
			builder.WithPredicates(gatewayWatchPredicate())).
		Watches(&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(enqueueCertificatesReferencingSecret(r.Client, r.Logger)),
			builder.WithPredicates(secretMutationPredicate())).
		// A delete the gateway refused while APIs referred to the certificate is retried
		// shortly after an API on the same gateway is removed or finishes redeploying.
		Watches(&apiv1.RestApi{},
			blockedCertificateDeletionHandler(r.Client, blockedDeleteRetryDelay),
			builder.WithPredicates(apiDeploymentSettledPredicate())).
		Watches(&apiv1.Agent{},
			blockedCertificateDeletionHandler(r.Client, blockedDeleteRetryDelay),
			builder.WithPredicates(apiDeploymentSettledPredicate())).
		Complete(r)
}

// enqueueCertificatesReferencingSecret maps a Secret event to the Certificates in
// the same namespace whose certificate or privateKey names that Secret. On list
// failure it fails open by enqueueing every Certificate, so a transient cache
// error cannot drop a Secret change.
func enqueueCertificatesReferencingSecret(c client.Client, log *slog.Logger) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		s, ok := obj.(*corev1.Secret)
		if !ok || s == nil || s.GetNamespace() == "" {
			return nil
		}
		var list apiv1.CertificateList
		if err := c.List(ctx, &list, client.InNamespace(s.GetNamespace())); err != nil {
			if log != nil {
				log.Error("Secret watch: listing Certificates in namespace failed, fail-open to full Certificate reconcile",
					slog.Any("error", err),
					slog.String("secretNamespace", s.GetNamespace()),
					slog.String("secretName", s.GetName()))
			}
			return enqueueAllOfKind(c, &apiv1.CertificateList{})(ctx, obj)
		}
		out := make([]reconcile.Request, 0)
		for i := range list.Items {
			cr := &list.Items[i]
			if secretRefName(&cr.Spec.Certificate) != s.GetName() && secretRefName(cr.Spec.PrivateKey) != s.GetName() {
				continue
			}
			out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}})
		}
		return out
	}
}

func secretRefName(src *apiv1.SecretValueSource) string {
	if src == nil || src.ValueFrom == nil {
		return ""
	}
	return src.ValueFrom.Name
}

// effectiveCertificateUsage applies the CRD default, for objects that reach the
// controller without API-server defaulting (tests, older stored objects).
func effectiveCertificateUsage(cr *apiv1.Certificate) apiv1.CertificateUsage {
	if cr.Spec.Usage == "" {
		return apiv1.CertificateUsageUpstream
	}
	return cr.Spec.Usage
}

type certificateAdapter struct{}

func (a *certificateAdapter) Kind() string             { return "Certificate" }
func (a *certificateAdapter) FinalizerName() string    { return certificateFinalizer }
func (a *certificateAdapter) NewObject() client.Object { return &apiv1.Certificate{} }
func (a *certificateAdapter) IsUUIDKeyed() bool        { return true }

func (a *certificateAdapter) Handle(obj client.Object) string {
	return obj.(*apiv1.Certificate).Status.Id
}

func (a *certificateAdapter) GetStatus(obj client.Object) *apiv1.ResourceStatus {
	return &obj.(*apiv1.Certificate).Status.ResourceStatus
}

func (a *certificateAdapter) SetStatusId(obj client.Object, id string) {
	obj.(*apiv1.Certificate).Status.Id = id
}

func (a *certificateAdapter) GatewaySelectionKey(obj client.Object) (string, map[string]string) {
	cr := obj.(*apiv1.Certificate)
	return cr.Namespace, cr.Labels
}

// Deploy uploads the certificate on first deploy. Once status.id is set, a usage
// identity certificate is rotated in place with PUT (which keeps its name, usage,
// role and match). The gateway cannot update any other usage, so for those Deploy
// only checks that the certificate still matches what was uploaded.
func (a *certificateAdapter) Deploy(ctx context.Context, k8sClient client.Client, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) (DeployResult, error) {
	cr := obj.(*apiv1.Certificate)
	usage := effectiveCertificateUsage(cr)

	pem, privateKey, err := resolveCertificateContent(ctx, k8sClient, cr)
	if err != nil {
		return DeployResult{}, classifySecretSourceResolveError(err)
	}
	fingerprint := certificateContentFingerprint(pem, privateKey)

	if cr.Status.Id != "" && usage != apiv1.CertificateUsageIdentity {
		// The record is written with status.id, so an id without one means an earlier
		// operator uploaded it: what it resolves to now is taken as what the gateway has.
		if uploaded := cr.Status.UploadedSHA256; uploaded != "" && uploaded != fingerprint {
			return DeployResult{}, &gatewayclient.NonRetryableError{Err: fmt.Errorf(
				"the certificate changed after it was uploaded, and the gateway cannot replace a usage %s certificate in place, so it still has the one first uploaded; "+
					"add a Certificate under a new name for the new certificate, move any API that names this one to it, and delete this one", usage)}
		}
		return DeployResult{Id: cr.Status.Id, Fingerprint: fingerprint}, nil
	}
	if usage == apiv1.CertificateUsageIdentity && privateKey == "" {
		return DeployResult{}, &gatewayclient.NonRetryableError{Err: fmt.Errorf("spec.privateKey is required for usage identity")}
	}

	if cr.Status.Id != "" {
		err := gatewayclient.RotateCertificate(ctx, gatewayEndpoint, cr.Status.Id, gatewayclient.CertificateRotatePayload{
			Certificate: pem,
			PrivateKey:  privateKey,
		}, authFn)
		if err == nil {
			return DeployResult{Id: cr.Status.Id, Fingerprint: fingerprint}, nil
		}
		// The gateway no longer has this id (deleted out of band, or its store was
		// reset): upload it again below and record the new id.
		var nonRetryable *gatewayclient.NonRetryableError
		if !errors.As(err, &nonRetryable) || nonRetryable.StatusCode != http.StatusNotFound {
			return DeployResult{}, err
		}
	}

	resp, err := gatewayclient.UploadCertificate(ctx, gatewayEndpoint, certificateUploadPayload(cr, pem, privateKey), authFn)
	if err != nil {
		return DeployResult{}, err
	}
	return DeployResult{Id: resp.Id, Fingerprint: fingerprint}, nil
}

// certificateUploadPayload builds the POST /certificates body. The gateway names
// the certificate after metadata.name; displayName is a control-plane label only.
// Usage upstream is left out so an upstream certificate is sent as it was before
// usage existed.
func certificateUploadPayload(cr *apiv1.Certificate, pem, privateKey string) gatewayclient.CertificateUploadPayload {
	payload := gatewayclient.CertificateUploadPayload{
		Name:        cr.Name,
		Certificate: pem,
		Role:        string(cr.Spec.Role),
		PrivateKey:  privateKey,
	}
	if usage := effectiveCertificateUsage(cr); usage != apiv1.CertificateUsageUpstream {
		payload.Usage = string(usage)
	}
	if m := cr.Spec.Match; m != nil {
		payload.Match = &gatewayclient.CertificateMatchPayload{DNSSANs: m.DNSSANs, URISANs: m.URISANs}
	}
	return payload
}

func (a *certificateAdapter) Delete(ctx context.Context, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) error {
	cr := obj.(*apiv1.Certificate)
	if cr.Status.Id == "" {
		return nil
	}
	return gatewayclient.DeleteCertificate(ctx, gatewayEndpoint, cr.Status.Id, authFn)
}

// resolveCertificateContent resolves the PEM a Certificate sends to the gateway: the
// certificate, and the private key (empty for any usage but identity).
func resolveCertificateContent(ctx context.Context, c client.Client, cr *apiv1.Certificate) (string, string, error) {
	pem, err := secretsource.Resolve(ctx, c, "spec.certificate", cr.Spec.Certificate, cr.Namespace)
	if err != nil {
		return "", "", err
	}
	privateKey, _, err := secretsource.ResolveOptional(ctx, c, "spec.privateKey", cr.Spec.PrivateKey, cr.Namespace)
	if err != nil {
		return "", "", err
	}
	return pem, privateKey, nil
}

// certificateContentFingerprint is a SHA-256 over the PEM sent to the gateway. Only
// the digest is stored, never the material.
func certificateContentFingerprint(pem, privateKey string) string {
	h := sha256.New()
	h.Write([]byte(pem))
	h.Write([]byte{0})
	h.Write([]byte(privateKey))
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// observeExternalDeps fingerprints the content the Certificate resolves to. A Secret
// or key that does not exist is a state of its own rather than an error, so a deploy
// that failed on it is retried once it is created.
func (a *certificateAdapter) observeExternalDeps(ctx context.Context, c client.Client, obj client.Object) (string, error) {
	pem, privateKey, err := resolveCertificateContent(ctx, c, obj.(*apiv1.Certificate))
	if err != nil {
		var nonRetryable *gatewayclient.NonRetryableError
		if errors.As(classifySecretSourceResolveError(err), &nonRetryable) {
			return certificateContentUnresolved, nil
		}
		return "", err
	}
	return certificateContentFingerprint(pem, privateKey), nil
}

// needsRedeployForExternalDeps reports a Secret whose content differs from what the
// gateway accepted (status.uploadedSHA256). A Secret change does not bump
// metadata.generation, so this is how one is found. Deploy then rotates a usage
// identity certificate, and reports any other usage as changed after upload.
func (a *certificateAdapter) needsRedeployForExternalDeps(ctx context.Context, c client.Client, obj client.Object) (bool, error) {
	fp, err := a.observeExternalDeps(ctx, c, obj)
	if err != nil {
		return false, err
	}
	if fp == certificateContentUnresolved {
		return false, nil
	}
	return obj.(*apiv1.Certificate).Status.UploadedSHA256 != fp, nil
}

// onExternalDepsApplied has nothing to do: the fingerprint is written with status.id
// (recordDeployedContent), not in a separate update that could be lost.
func (a *certificateAdapter) onExternalDepsApplied(context.Context, client.Client, client.Object, string) error {
	return nil
}

func (a *certificateAdapter) recordDeployedContent(obj client.Object, fingerprint string) bool {
	st := &obj.(*apiv1.Certificate).Status
	if st.UploadedSHA256 == fingerprint {
		return false
	}
	st.UploadedSHA256 = fingerprint
	return true
}
