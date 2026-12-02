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
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/config"
)

// These tests run the Certificate reconciler against a registered gateway whose admin
// Secret does not exist, so an attempt that reaches the gateway fails in the auth step
// (Programmed reason Retrying) without any network call. A usage upstream or downstream
// certificate that is already uploaded never calls the gateway.

const certRetryGateway = "gw-cert"

var renewedCertPEM = "-----BEGIN CERTIFICATE-----\nrenewed\n-----END CERTIFICATE-----\n"

func newCertRetryReconciler(t *testing.T, objs ...client.Object) (*CertificateReconciler, client.Client) {
	t.Helper()
	gw := programmedGateway(certRetryGateway, time.Now().Add(-time.Hour))
	registerRetryGateway(t, gw)
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, apiv1.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(objs, gw)...).
		WithStatusSubresource(&apiv1.Certificate{}, &apiv1.APIGateway{}).Build()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewCertificateReconciler(c, &config.OperatorConfig{}, logger, NewResourceTracker()), c
}

// atGeneration1 puts cr on the test gateway with its finalizer and, at generation 1,
// the given Programmed state as of at.
func atGeneration1(cr *apiv1.Certificate, at metav1.Time, programmed metav1.ConditionStatus, reason, message string) *apiv1.Certificate {
	cr.Generation = 1
	cr.Labels = map[string]string{"target": certRetryGateway}
	cr.Finalizers = []string{certificateFinalizer}
	cr.Status.LastUpdateTime = &at
	cr.Status.Conditions = []metav1.Condition{
		{Type: apiv1.ConditionAccepted, Status: metav1.ConditionTrue, ObservedGeneration: 1, Reason: apiv1.ReasonAccepted, LastTransitionTime: at},
		{Type: apiv1.ConditionProgrammed, Status: programmed, ObservedGeneration: 1, Reason: reason, Message: message, LastTransitionTime: at},
	}
	return cr
}

func certTrackingKey(cr *apiv1.Certificate) string {
	return "Certificate|" + types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}.String()
}

func reconcileCertificate(t *testing.T, r *CertificateReconciler, c client.Client, cr *apiv1.Certificate) *apiv1.Certificate {
	t.Helper()
	key := types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	require.NoError(t, err)
	var got apiv1.Certificate
	require.NoError(t, c.Get(context.Background(), key, &got))
	return &got
}

func programmedCondition(t *testing.T, cr *apiv1.Certificate) *metav1.Condition {
	t.Helper()
	cond := meta.FindStatusCondition(cr.Status.Conditions, apiv1.ConditionProgrammed)
	require.NotNil(t, cond)
	return cond
}

func failedAtMinuteAgo() metav1.Time {
	return metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
}

// An identity Certificate applied together with the cert-manager Certificate that
// issues its Secret fails first, because the Secret does not exist yet. Once it does,
// the deployment is retried without the Certificate being edited.
func TestCertificateRetriesOnceItsSecretExists(t *testing.T) {
	failedAt := failedAtMinuteAgo()
	cr := atGeneration1(identityCertCR(), failedAt, metav1.ConditionFalse, apiv1.ReasonDeploymentFailed,
		`Deployment failed: secrets "gateway-billing-tls" not found`)
	r, c := newCertRetryReconciler(t, cr, tlsSecret("gateway-billing-tls", "1"))
	r.Tracker.Set(certTrackingKey(cr), &ResourceTrackingEntry{Generation: 1, Status: ResourceStatusDeployed,
		ExternalDepsObserved: externalDepsObservation{Recorded: true, Fingerprint: certificateContentUnresolved}})

	after := reconcileCertificate(t, r, c, cr)
	assert.Equal(t, apiv1.ReasonRetrying, programmedCondition(t, after).Reason, "a new deployment attempt must have run")
	entry, ok := r.Tracker.Get(certTrackingKey(cr))
	require.True(t, ok)
	assert.Equal(t, externalDepsObservation{Recorded: true, Fingerprint: certificateContentFingerprint(testCertPEM, testKeyPEM)},
		entry.ExternalDepsObserved, "the attempt records what it saw, so the same Secret cannot retrigger it")
}

// Positive control's counterpart: the Secret is still missing, so nothing has changed
// since the failure and the terminal state is left alone.
func TestCertificateKeepsFailureWhileItsSecretIsMissing(t *testing.T) {
	failedAt := failedAtMinuteAgo()
	cr := atGeneration1(identityCertCR(), failedAt, metav1.ConditionFalse, apiv1.ReasonDeploymentFailed,
		`Deployment failed: secrets "gateway-billing-tls" not found`)
	r, c := newCertRetryReconciler(t, cr)
	r.Tracker.Set(certTrackingKey(cr), &ResourceTrackingEntry{Generation: 1, Status: ResourceStatusDeployed,
		ExternalDepsObserved: externalDepsObservation{Recorded: true, Fingerprint: certificateContentUnresolved}})

	after := reconcileCertificate(t, r, c, cr)
	assert.Equal(t, apiv1.ReasonDeploymentFailed, programmedCondition(t, after).Reason)
	assert.True(t, after.Status.LastUpdateTime.Equal(&failedAt), "no attempt ran")
}

// After an operator restart there is no record of the failed attempt, so it is retried
// once to take one, and not again while nothing changes.
func TestCertificateRetriesOnceAfterRestart(t *testing.T) {
	failedAt := failedAtMinuteAgo()
	cr := atGeneration1(identityCertCR(), failedAt, metav1.ConditionFalse, apiv1.ReasonDeploymentFailed,
		`Deployment failed: secrets "gateway-billing-tls" not found`)
	r, c := newCertRetryReconciler(t, cr)

	first := reconcileCertificate(t, r, c, cr)
	assert.Equal(t, apiv1.ReasonDeploymentFailed, programmedCondition(t, first).Reason)
	require.True(t, first.Status.LastUpdateTime.After(failedAt.Time), "one attempt ran")

	second := reconcileCertificate(t, r, c, cr)
	assert.True(t, second.Status.LastUpdateTime.Equal(first.Status.LastUpdateTime), "no second attempt while nothing changed")
}

// A renewal that updates the certificate and key Secrets one after the other: the first
// write is rotated with the old key and rejected, and the second write retries it.
func TestCertificateRetriesRotationOnceBothSecretsAreRenewed(t *testing.T) {
	failedAt := failedAtMinuteAgo()
	cr := identityCertCR()
	cr.Spec.Certificate = *secretRef("id-crt", "tls.crt")
	cr.Spec.PrivateKey = secretRef("id-key", "tls.key")
	cr.Status.Id = "existing-id"
	cr = atGeneration1(cr, failedAt, metav1.ConditionFalse, apiv1.ReasonInvalid,
		"Deployment failed: private key does not match the leaf certificate")
	renewedKey := "-----BEGIN PRIVATE KEY-----\nrenewed\n-----END PRIVATE KEY-----\n"
	r, c := newCertRetryReconciler(t, cr,
		tlsSecretWith("id-crt", "2", renewedCertPEM, ""), tlsSecretWith("id-key", "2", "", renewedKey))
	r.Tracker.Set(certTrackingKey(cr), &ResourceTrackingEntry{Generation: 1, Status: ResourceStatusDeployed,
		ExternalDepsObserved: externalDepsObservation{Recorded: true, Fingerprint: certificateContentFingerprint(renewedCertPEM, testKeyPEM)}})

	after := reconcileCertificate(t, r, c, cr)
	assert.Equal(t, apiv1.ReasonRetrying, programmedCondition(t, after).Reason, "a new rotation attempt must have run")
}

// A client authority whose Secret changes after upload is reported as not programmed,
// since the gateway keeps the first upload. Restoring the Secret makes it Programmed again.
func TestCertificateReportsClientAuthorityChangedAfterUpload(t *testing.T) {
	at := failedAtMinuteAgo()
	cr := upstreamCertCR()
	cr.Spec.Usage = apiv1.CertificateUsageDownstream
	cr.Spec.Certificate = *secretRef("partner-ca", "tls.crt")
	cr.Status.Id = "existing-id"
	cr.Annotations = map[string]string{certificateContentAnn: certificateContentFingerprint(testCertPEM, "")}
	cr = atGeneration1(cr, at, metav1.ConditionTrue, apiv1.ReasonProgrammed, "Successfully deployed to gateway gw-retry/gw-cert")
	secret := tlsSecretWith("partner-ca", "2", renewedCertPEM, "")
	r, c := newCertRetryReconciler(t, cr, secret)

	changed := reconcileCertificate(t, r, c, cr)
	cond := programmedCondition(t, changed)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, apiv1.ReasonDeploymentFailed, cond.Reason)
	assert.Contains(t, cond.Message, "changed after it was uploaded")
	assert.Equal(t, "existing-id", changed.Status.Id, "the gateway still has the first upload")

	var restored corev1.Secret
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(secret), &restored))
	restored.Data["tls.crt"] = []byte(testCertPEM)
	require.NoError(t, c.Update(context.Background(), &restored))

	after := reconcileCertificate(t, r, c, cr)
	cond = programmedCondition(t, after)
	assert.Equal(t, metav1.ConditionTrue, cond.Status)
	assert.Equal(t, apiv1.ReasonProgrammed, cond.Reason)
}

// A certificate an earlier operator uploaded has no record of its content. The content
// it resolves to is recorded as the baseline, without a call to the gateway.
func TestCertificateRecordsBaselineForEarlierUpload(t *testing.T) {
	at := failedAtMinuteAgo()
	cr := upstreamCertCR()
	cr.Spec.Usage = apiv1.CertificateUsageDownstream
	cr.Status.Id = "existing-id"
	cr = atGeneration1(cr, at, metav1.ConditionTrue, apiv1.ReasonProgrammed, "Successfully deployed to gateway gw-retry/gw-cert")
	r, c := newCertRetryReconciler(t, cr)

	after := reconcileCertificate(t, r, c, cr)
	assert.Equal(t, apiv1.ReasonProgrammed, programmedCondition(t, after).Reason)
	assert.Equal(t, certificateContentFingerprint(testCertPEM, ""), after.Annotations[certificateContentAnn])
}

// staleProgrammedPending replays a reconcile reading a cache that still shows the
// attempt's Pending status (observedGeneration 0), as the status event of that write
// can arrive after the attempt has already finished.
func staleProgrammedPending(t *testing.T, c client.Client, cr *apiv1.Certificate) {
	t.Helper()
	stale := cr.DeepCopy()
	meta.SetStatusCondition(&stale.Status.Conditions, metav1.Condition{
		Type: apiv1.ConditionProgrammed, Status: metav1.ConditionFalse, ObservedGeneration: 0,
		Reason: apiv1.ReasonProgrammedPending, Message: "Deployment in progress",
	})
	require.NoError(t, c.Status().Update(context.Background(), stale))
}

// A deploy the gateway rejected must not be reported as Programmed when a reconcile
// reads the attempt's Pending status from a cache that has not caught up yet.
func TestFailedDeployIsNotReportedAsSuccessFromAStaleStatus(t *testing.T) {
	cr := identityCertCR() // its Secret does not exist, so the deploy fails
	cr.Generation = 1
	cr.Labels = map[string]string{"target": certRetryGateway}
	cr.Finalizers = []string{certificateFinalizer}
	r, c := newCertRetryReconciler(t, cr)

	failed := reconcileCertificate(t, r, c, cr)
	require.Equal(t, apiv1.ReasonDeploymentFailed, programmedCondition(t, failed).Reason)
	staleProgrammedPending(t, c, failed)

	after := reconcileCertificate(t, r, c, cr)
	cond := programmedCondition(t, after)
	assert.Equal(t, metav1.ConditionFalse, cond.Status, "a rejected deploy must not be reported as Programmed")
	assert.NotEqual(t, apiv1.ReasonProgrammed, cond.Reason)
}

// Positive control's counterpart: after a successful deploy, a status that has not
// caught up is still written as Programmed.
func TestSuccessfulDeployIsRewrittenFromAStaleStatus(t *testing.T) {
	cr := upstreamCertCR()
	cr.Generation = 1
	cr.Labels = map[string]string{"target": certRetryGateway}
	cr.Finalizers = []string{certificateFinalizer}
	cr.Status.Id = "existing-id"
	r, c := newCertRetryReconciler(t, cr)
	var stored apiv1.Certificate
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(cr), &stored))
	staleProgrammedPending(t, c, &stored)
	r.Tracker.Set(certTrackingKey(cr), &ResourceTrackingEntry{Generation: 1, Status: ResourceStatusDeployed, GatewayKey: retryTestNS + "/" + certRetryGateway})

	after := reconcileCertificate(t, r, c, cr)
	cond := programmedCondition(t, after)
	assert.Equal(t, metav1.ConditionTrue, cond.Status)
	assert.Equal(t, apiv1.ReasonProgrammed, cond.Reason)
}
