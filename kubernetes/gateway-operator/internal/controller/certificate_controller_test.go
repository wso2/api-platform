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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
)

const (
	testCertPEM = "-----BEGIN CERTIFICATE-----\nchain\n-----END CERTIFICATE-----\n"
	testKeyPEM  = "-----BEGIN PRIVATE KEY-----\nkey\n-----END PRIVATE KEY-----\n"
)

func certTestClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, apiv1.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func tlsSecret(name, rv string) *corev1.Secret {
	return tlsSecretWith(name, rv, testCertPEM, testKeyPEM)
}

func tlsSecretWith(name, rv, cert, key string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "demo", ResourceVersion: rv},
		Data:       map[string][]byte{"tls.crt": []byte(cert), "tls.key": []byte(key)},
	}
}

func secretRef(name, key string) *apiv1.SecretValueSource {
	return &apiv1.SecretValueSource{ValueFrom: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: name},
		Key:                  key,
	}}
}

func upstreamCertCR() *apiv1.Certificate {
	pem := testCertPEM
	return &apiv1.Certificate{
		ObjectMeta: metav1.ObjectMeta{Name: "backend-ca", Namespace: "demo"},
		Spec: apiv1.CertificateSpec{
			DisplayName: "Billing Backend Root CA",
			Certificate: apiv1.SecretValueSource{Value: &pem},
		},
	}
}

func identityCertCR() *apiv1.Certificate {
	return &apiv1.Certificate{
		ObjectMeta: metav1.ObjectMeta{Name: "gateway-billing", Namespace: "demo"},
		Spec: apiv1.CertificateSpec{
			DisplayName: "Gateway identity for billing",
			Usage:       apiv1.CertificateUsageIdentity,
			Certificate: *secretRef("gateway-billing-tls", "tls.crt"),
			PrivateKey:  secretRef("gateway-billing-tls", "tls.key"),
		},
	}
}

// TestCertificateUploadPayload checks the POST /certificates body: the gateway
// name is metadata.name (never displayName), an upstream certificate is sent
// exactly as before usage existed, and the other usages carry their fields.
func TestCertificateUploadPayload(t *testing.T) {
	relay := &apiv1.Certificate{
		ObjectMeta: metav1.ObjectMeta{Name: "partner-lb-ca", Namespace: "demo"},
		Spec: apiv1.CertificateSpec{
			DisplayName: "Partner load balancer CA",
			Usage:       apiv1.CertificateUsageDownstream,
			Role:        apiv1.CertificateRoleRelay,
			Match:       &apiv1.CertificateMatch{DNSSANs: []string{"lb.partner.example"}},
		},
	}
	explicitUpstream := upstreamCertCR()
	explicitUpstream.Spec.Usage = apiv1.CertificateUsageUpstream

	cases := map[string]struct {
		cr         *apiv1.Certificate
		privateKey string
		want       string
	}{
		"legacy upstream":   {cr: upstreamCertCR(), want: `{"name":"backend-ca","certificate":"PEM"}`},
		"explicit upstream": {cr: explicitUpstream, want: `{"name":"backend-ca","certificate":"PEM"}`},
		"downstream relay": {cr: relay,
			want: `{"name":"partner-lb-ca","certificate":"PEM","usage":"downstream","role":"relay","match":{"dnsSANs":["lb.partner.example"]}}`},
		"identity": {cr: identityCertCR(), privateKey: "KEY",
			want: `{"name":"gateway-billing","certificate":"PEM","usage":"identity","privateKey":"KEY"}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := json.Marshal(certificateUploadPayload(tc.cr, "PEM", tc.privateKey))
			require.NoError(t, err)
			require.JSONEq(t, tc.want, string(got))
		})
	}
}

type recordedRequest struct {
	method string
	path   string
	body   map[string]interface{}
}

// fakeCertificateGateway records every request and answers with the given
// status for PUT and 201 with id "new-id" for POST.
func fakeCertificateGateway(t *testing.T, putStatus int) (*httptest.Server, *[]recordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var reqs []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := map[string]interface{}{}
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		reqs = append(reqs, recordedRequest{method: r.Method, path: r.URL.Path, body: body})
		mu.Unlock()
		switch r.Method {
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"new-id","status":"success"}`))
		case http.MethodPut:
			w.WriteHeader(putStatus)
			_, _ = w.Write([]byte(`{"status":"done"}`))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs
}

const certificatesAPIPath = gatewayclient.ManagementAPIBasePath + "/certificates"

func TestCertificateDeployUploadsIdentityWithKeyFromSecret(t *testing.T) {
	srv, reqs := fakeCertificateGateway(t, http.StatusOK)
	cr := identityCertCR()
	c := certTestClient(t, tlsSecret("gateway-billing-tls", "7"), cr)

	res, err := (&certificateAdapter{}).Deploy(context.Background(), c, srv.URL, cr, nil)
	require.NoError(t, err)
	require.Equal(t, "new-id", res.Id)
	require.Equal(t, certificateContentFingerprint(testCertPEM, testKeyPEM), res.Fingerprint)

	require.Len(t, *reqs, 1)
	got := (*reqs)[0]
	require.Equal(t, http.MethodPost, got.method)
	require.Equal(t, certificatesAPIPath, got.path)
	require.Equal(t, "gateway-billing", got.body["name"])
	require.Equal(t, "identity", got.body["usage"])
	require.Equal(t, testCertPEM, got.body["certificate"])
	require.Equal(t, testKeyPEM, got.body["privateKey"])
}

func TestCertificateDeployRotatesUploadedIdentityInPlace(t *testing.T) {
	srv, reqs := fakeCertificateGateway(t, http.StatusOK)
	cr := identityCertCR()
	cr.Status.Id = "existing-id"
	c := certTestClient(t, tlsSecret("gateway-billing-tls", "8"), cr)

	res, err := (&certificateAdapter{}).Deploy(context.Background(), c, srv.URL, cr, nil)
	require.NoError(t, err)
	require.Equal(t, "existing-id", res.Id)

	require.Len(t, *reqs, 1)
	got := (*reqs)[0]
	require.Equal(t, http.MethodPut, got.method)
	require.Equal(t, certificatesAPIPath+"/existing-id", got.path)
	require.Equal(t, map[string]interface{}{"certificate": testCertPEM, "privateKey": testKeyPEM}, got.body,
		"a rotation sends only the chain and key; name, usage, role and match stay as stored")
}

func TestCertificateDeployReuploadsIdentityTheGatewayLost(t *testing.T) {
	srv, reqs := fakeCertificateGateway(t, http.StatusNotFound)
	cr := identityCertCR()
	cr.Status.Id = "gone-id"
	c := certTestClient(t, tlsSecret("gateway-billing-tls", "8"), cr)

	res, err := (&certificateAdapter{}).Deploy(context.Background(), c, srv.URL, cr, nil)
	require.NoError(t, err)
	require.Equal(t, "new-id", res.Id)
	require.Len(t, *reqs, 2)
	require.Equal(t, http.MethodPut, (*reqs)[0].method)
	require.Equal(t, http.MethodPost, (*reqs)[1].method)
}

func TestCertificateDeployReportsOtherRotationFailures(t *testing.T) {
	srv, reqs := fakeCertificateGateway(t, http.StatusBadRequest)
	cr := identityCertCR()
	cr.Status.Id = "existing-id"
	c := certTestClient(t, tlsSecret("gateway-billing-tls", "8"), cr)

	_, err := (&certificateAdapter{}).Deploy(context.Background(), c, srv.URL, cr, nil)
	require.Error(t, err)
	require.Len(t, *reqs, 1, "only a 404 falls back to a new upload")
}

func TestCertificateDeployLeavesUploadedUpstreamCertificateAlone(t *testing.T) {
	for name, recorded := range map[string]string{
		"content unchanged since upload":  certificateContentFingerprint(testCertPEM, ""),
		"uploaded by an earlier operator": "",
	} {
		t.Run(name, func(t *testing.T) {
			srv, reqs := fakeCertificateGateway(t, http.StatusOK)
			cr := upstreamCertCR()
			cr.Status.Id = "existing-id"
			cr.Status.UploadedSHA256 = recorded
			c := certTestClient(t, cr)

			res, err := (&certificateAdapter{}).Deploy(context.Background(), c, srv.URL, cr, nil)
			require.NoError(t, err)
			require.Equal(t, "existing-id", res.Id)
			require.Equal(t, certificateContentFingerprint(testCertPEM, ""), res.Fingerprint,
				"the content is recorded, so a later change to it can be told apart")
			require.Empty(t, *reqs, "the gateway cannot update a usage upstream certificate")
		})
	}
}

// TestCertificateDeployReportsChangeAfterUpload covers a client authority or upstream
// certificate whose Secret changed after upload: the gateway cannot take the new one,
// so the deploy fails with what to do instead of reporting the old upload as current.
func TestCertificateDeployReportsChangeAfterUpload(t *testing.T) {
	for name, usage := range map[string]apiv1.CertificateUsage{
		"upstream":   apiv1.CertificateUsageUpstream,
		"downstream": apiv1.CertificateUsageDownstream,
	} {
		t.Run(name, func(t *testing.T) {
			srv, reqs := fakeCertificateGateway(t, http.StatusOK)
			cr := upstreamCertCR()
			cr.Spec.Usage = usage
			cr.Spec.Certificate = *secretRef("ca-pem", "tls.crt")
			cr.Status.Id = "existing-id"
			cr.Status.UploadedSHA256 = certificateContentFingerprint(testCertPEM, "")
			c := certTestClient(t, cr, tlsSecretWith("ca-pem", "4", "-----BEGIN CERTIFICATE-----\nnew\n-----END CERTIFICATE-----\n", ""))

			_, err := (&certificateAdapter{}).Deploy(context.Background(), c, srv.URL, cr, nil)
			var nonRetryable *gatewayclient.NonRetryableError
			require.ErrorAs(t, err, &nonRetryable)
			require.Contains(t, err.Error(), "changed after it was uploaded")
			require.Contains(t, err.Error(), "usage "+string(usage))
			require.Empty(t, *reqs, "nothing is sent to the gateway")
		})
	}
}

func TestCertificateDeployUploadsUpstreamUnderMetadataName(t *testing.T) {
	srv, reqs := fakeCertificateGateway(t, http.StatusOK)
	cr := upstreamCertCR()
	c := certTestClient(t, cr)

	res, err := (&certificateAdapter{}).Deploy(context.Background(), c, srv.URL, cr, nil)
	require.NoError(t, err)
	require.Equal(t, "new-id", res.Id)
	require.Equal(t, certificateContentFingerprint(testCertPEM, ""), res.Fingerprint)
	require.Len(t, *reqs, 1)
	require.Equal(t, map[string]interface{}{"name": "backend-ca", "certificate": testCertPEM}, (*reqs)[0].body)
}

func TestCertificateNeedsRedeployWhenContentChanges(t *testing.T) {
	ctx := context.Background()
	ad := &certificateAdapter{}
	deployed := certificateContentFingerprint(testCertPEM, testKeyPEM)
	uploaded := func(cr *apiv1.Certificate, fp string) *apiv1.Certificate {
		cr.Status.UploadedSHA256 = fp
		return cr
	}
	renewedSecret := tlsSecretWith("gateway-billing-tls", "9", "-----BEGIN CERTIFICATE-----\nrenewed\n-----END CERTIFICATE-----\n", testKeyPEM)

	cases := map[string]struct {
		cr     *apiv1.Certificate
		secret *corev1.Secret
		want   bool
	}{
		"content unchanged":          {uploaded(identityCertCR(), deployed), tlsSecret("gateway-billing-tls", "7"), false},
		"only Secret metadata moved": {uploaded(identityCertCR(), deployed), tlsSecret("gateway-billing-tls", "8"), false},
		"identity renewed":           {uploaded(identityCertCR(), deployed), renewedSecret, true},
		"nothing recorded yet":       {identityCertCR(), tlsSecret("gateway-billing-tls", "7"), true},
		"Secret missing":             {uploaded(identityCertCR(), deployed), nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			objs := []client.Object{tc.cr}
			if tc.secret != nil {
				objs = append(objs, tc.secret)
			}
			need, err := ad.needsRedeployForExternalDeps(ctx, certTestClient(t, objs...), tc.cr)
			require.NoError(t, err)
			require.Equal(t, tc.want, need)
		})
	}

	// An upstream certificate's change is reported too: Deploy then fails it as changed
	// after upload rather than leaving Programmed True for content the gateway lacks.
	up := upstreamCertCR()
	up.Spec.Certificate = *secretRef("backend-ca-pem", "tls.crt")
	uploaded(up, certificateContentFingerprint(testCertPEM, ""))
	need, err := ad.needsRedeployForExternalDeps(ctx, certTestClient(t, up,
		tlsSecretWith("backend-ca-pem", "3", "-----BEGIN CERTIFICATE-----\nnew\n-----END CERTIFICATE-----\n", "")), up)
	require.NoError(t, err)
	require.True(t, need)
}

func TestCertificateObserveTreatsMissingSecretAsAState(t *testing.T) {
	ctx := context.Background()
	cr := identityCertCR()
	fp, err := (&certificateAdapter{}).observeExternalDeps(ctx, certTestClient(t, cr), cr)
	require.NoError(t, err)
	require.Equal(t, certificateContentUnresolved, fp)

	fp, err = (&certificateAdapter{}).observeExternalDeps(ctx, certTestClient(t, cr, tlsSecret("gateway-billing-tls", "1")), cr)
	require.NoError(t, err)
	require.Equal(t, certificateContentFingerprint(testCertPEM, testKeyPEM), fp)
}

func TestCertificateRecordsDeployedContent(t *testing.T) {
	cr := identityCertCR()
	ad := &certificateAdapter{}
	require.True(t, ad.recordDeployedContent(cr, "sha256:1"))
	require.Equal(t, "sha256:1", cr.Status.UploadedSHA256)
	require.False(t, ad.recordDeployedContent(cr, "sha256:1"), "an unchanged record is no status change")
}

func TestEnqueueCertificatesReferencingSecret(t *testing.T) {
	identity := identityCertCR()
	other := upstreamCertCR()
	otherNS := identityCertCR()
	otherNS.Namespace = "elsewhere"
	c := certTestClient(t, identity, other, otherNS)

	reqs := enqueueCertificatesReferencingSecret(c, nil)(context.Background(), tlsSecret("gateway-billing-tls", "1"))
	require.Len(t, reqs, 1)
	require.Equal(t, "demo", reqs[0].Namespace)
	require.Equal(t, "gateway-billing", reqs[0].Name)
}

// TestFinalizerPatchSendsOnlyMetadata guards the reason finalizers are patched: a
// full Update from an operator whose Go types predate a CRD field would drop it.
func TestFinalizerPatchSendsOnlyMetadata(t *testing.T) {
	cr := identityCertCR()
	cr.ResourceVersion = "42"
	base := cr.DeepCopy()
	cr.Finalizers = append(cr.Finalizers, certificateFinalizer)

	data, err := finalizerPatch(base).Data(cr)
	require.NoError(t, err)
	patch := string(data)
	require.Contains(t, patch, certificateFinalizer)
	require.Contains(t, patch, `"resourceVersion":"42"`)
	require.False(t, strings.Contains(patch, "spec"), "patch must not carry spec: %s", patch)
}

// TestCertificateSecretWatchPredicate covers the Secret events the Certificate watch
// takes: every change to a Secret that can hold a certificate, and none from service
// account token Secrets or generic events.
func TestCertificateSecretWatchPredicate(t *testing.T) {
	p := secretMutationPredicate()
	tlsSec := tlsSecret("gateway-billing-tls", "1")
	tlsSec.Type = corev1.SecretTypeTLS
	opaque := tlsSecret("backend-ca-pem", "1")
	token := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sa-token", Namespace: "demo"}, Type: corev1.SecretTypeServiceAccountToken}

	for _, s := range []*corev1.Secret{tlsSec, opaque} {
		renewed := s.DeepCopy()
		renewed.ResourceVersion = "2"
		require.True(t, p.Create(event.CreateEvent{Object: s}), "%s create", s.Type)
		require.True(t, p.Update(event.UpdateEvent{ObjectOld: s, ObjectNew: renewed}), "%s update", s.Type)
		require.True(t, p.Delete(event.DeleteEvent{Object: s}), "%s delete", s.Type)
		require.False(t, p.Generic(event.GenericEvent{Object: s}), "%s generic", s.Type)
	}
	require.False(t, p.Create(event.CreateEvent{Object: token}))
	require.False(t, p.Update(event.UpdateEvent{ObjectOld: token, ObjectNew: token.DeepCopy()}))
}
