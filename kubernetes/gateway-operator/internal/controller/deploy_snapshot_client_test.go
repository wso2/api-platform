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
	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func snapshotTestScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	utilruntime.Must(corev1.AddToScheme(scheme))
	utilruntime.Must(apiv1.AddToScheme(scheme))
	return scheme
}

// setSecretValue overwrites one key of a Secret in the store, giving it a new
// ResourceVersion.
func setSecretValue(t *testing.T, c client.Client, ns, name, key, value string) {
	t.Helper()
	var s corev1.Secret
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &s))
	s.Data[key] = []byte(value)
	require.NoError(t, c.Update(context.Background(), &s))
}

// changeSecretAfterFirstRead wraps base so that, right after the first read of
// the named Secret returns, the Secret is changed in the store. It stands in
// for a change landing between the fingerprint read and the value read.
func changeSecretAfterFirstRead(t *testing.T, base client.WithWatch, ns, name, key, value string) client.Client {
	t.Helper()
	var once sync.Once
	return interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, k client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := c.Get(ctx, k, obj, opts...); err != nil {
				return err
			}
			if _, ok := obj.(*corev1.Secret); ok && k.Namespace == ns && k.Name == name {
				once.Do(func() { setSecretValue(t, c, ns, name, key, value) })
			}
			return nil
		},
	})
}

func TestDeploySnapshotClient_ReadsEachSecretAndConfigMapOnce(t *testing.T) {
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "s1"},
		Data:       map[string][]byte{"k": []byte("v1")},
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "cm1"},
		Data:       map[string]string{"k": "v1"},
	}
	base := fake.NewClientBuilder().WithScheme(snapshotTestScheme()).WithObjects(sec, cm).Build()
	snap := newDeploySnapshotClient(base)
	ctx := context.Background()

	var first corev1.Secret
	require.NoError(t, snap.Get(ctx, client.ObjectKeyFromObject(sec), &first))
	var firstCM corev1.ConfigMap
	require.NoError(t, snap.Get(ctx, client.ObjectKeyFromObject(cm), &firstCM))

	setSecretValue(t, base, "demo", "s1", "k", "v2")
	firstCM.Data["k"] = "changed-by-caller"
	var latestCM corev1.ConfigMap
	require.NoError(t, base.Get(ctx, client.ObjectKeyFromObject(cm), &latestCM))
	latestCM.Data["k"] = "v2"
	require.NoError(t, base.Update(ctx, &latestCM))

	var second corev1.Secret
	require.NoError(t, snap.Get(ctx, client.ObjectKeyFromObject(sec), &second))
	require.Equal(t, "v1", string(second.Data["k"]), "a second read returns the first read's data")
	require.Equal(t, first.ResourceVersion, second.ResourceVersion, "a second read returns the first read's revision")

	var secondCM corev1.ConfigMap
	require.NoError(t, snap.Get(ctx, client.ObjectKeyFromObject(cm), &secondCM))
	require.Equal(t, "v1", secondCM.Data["k"], "the snapshot is a copy: neither the store change nor the caller's edit reaches it")

	// A new snapshot reads the current state.
	var fresh corev1.Secret
	require.NoError(t, newDeploySnapshotClient(base).Get(ctx, client.ObjectKeyFromObject(sec), &fresh))
	require.Equal(t, "v2", string(fresh.Data["k"]))
}

func TestDeploySnapshotClient_DoesNotRememberFailedReads(t *testing.T) {
	base := fake.NewClientBuilder().WithScheme(snapshotTestScheme()).Build()
	snap := newDeploySnapshotClient(base)
	ctx := context.Background()
	key := types.NamespacedName{Namespace: "demo", Name: "late"}

	var s corev1.Secret
	require.True(t, apierrors.IsNotFound(snap.Get(ctx, key, &s)))

	require.NoError(t, base.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "late"},
		Data:       map[string][]byte{"k": []byte("v1")},
	}))
	require.NoError(t, snap.Get(ctx, key, &s))
	require.Equal(t, "v1", string(s.Data["k"]))
}

func TestDeploySnapshotClient_PassesOtherKindsThrough(t *testing.T) {
	cr := &apiv1.LlmProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "p1", Labels: map[string]string{"rev": "1"}}}
	base := fake.NewClientBuilder().WithScheme(snapshotTestScheme()).WithObjects(cr).Build()
	snap := newDeploySnapshotClient(base)
	ctx := context.Background()

	var got apiv1.LlmProvider
	require.NoError(t, snap.Get(ctx, client.ObjectKeyFromObject(cr), &got))
	got.Labels["rev"] = "2"
	require.NoError(t, base.Update(ctx, &got))

	var again apiv1.LlmProvider
	require.NoError(t, snap.Get(ctx, client.ObjectKeyFromObject(cr), &again))
	require.Equal(t, "2", again.Labels["rev"], "only Secrets and ConfigMaps are snapshotted")
}

// capturingManagementAPI records the body of the deploy request.
func capturingManagementAPI(t *testing.T) (string, func() string) {
	t.Helper()
	var mu sync.Mutex
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPost, http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			body = string(b)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() string { mu.Lock(); defer mu.Unlock(); return body }
}

// A Secret changed between the fingerprint read and the value read: the value
// deployed and the fingerprint returned must name the same revision.
func TestDeploy_FingerprintAndDeployedValueComeFromOneRead(t *testing.T) {
	upstream := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "upstream-secret"},
		Data:       map[string][]byte{"token": []byte("upstream-v1")},
	}
	base := fake.NewClientBuilder().WithScheme(snapshotTestScheme()).WithObjects(upstream).Build()
	c := changeSecretAfterFirstRead(t, base, "demo", "upstream-secret", "token", "upstream-v2")

	hdr := "Authorization"
	cr := &apiv1.LlmProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "demo"},
		Spec: apiv1.LLMProviderConfigData{
			DisplayName:   "p1",
			Version:       "v1.0",
			Template:      "t1",
			AccessControl: apiv1.LLMAccessControl{Mode: "allow_all"},
			Upstream: apiv1.LLMProviderUpstream{Auth: &apiv1.LLMUpstreamAuth{
				Type:   "api-key",
				Header: &hdr,
				Value: apiv1.SecretValueSource{ValueFrom: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "upstream-secret"},
					Key:                  "token",
				}},
			}},
		},
	}

	endpoint, deployedBody := capturingManagementAPI(t)
	res, err := (&llmProviderAdapter{}).Deploy(context.Background(), c, endpoint, cr, nil)
	require.NoError(t, err)

	require.Contains(t, deployedBody(), "upstream-v1", "the value read must come from the same read as the fingerprint")
	require.NotContains(t, deployedBody(), "upstream-v2")

	var current corev1.Secret
	require.NoError(t, base.Get(context.Background(), client.ObjectKeyFromObject(upstream), &current))
	require.Equal(t, "upstream-v2", string(current.Data["token"]), "precondition: the Secret changed during the deploy")
	require.NotContains(t, res.Fingerprint, "@"+current.ResourceVersion,
		"the fingerprint names the deployed revision, so the change is seen as drift")
}

// Same check for the RestApi path, which resolves and fingerprints in
// resolveAPIConfigPolicyParamsValueFrom.
func TestResolveAPIConfigPolicyParams_FingerprintAndValueComeFromOneRead(t *testing.T) {
	pol := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "pol-secret"},
		Data:       map[string][]byte{"x": []byte("policy-v1")},
	}
	base := fake.NewClientBuilder().WithScheme(snapshotTestScheme()).WithObjects(pol).Build()
	c := changeSecretAfterFirstRead(t, base, "demo", "pol-secret", "x", "policy-v2")

	params, err := json.Marshal(map[string]any{
		"k": map[string]any{"valueFrom": map[string]any{
			"secretKeyRef": map[string]any{"name": "pol-secret", "key": "x"},
		}},
	})
	require.NoError(t, err)
	spec := &apiv1.APIConfigData{
		Policies: []apiv1.Policy{{Name: "p", Version: "v1", Params: &runtime.RawExtension{Raw: params}}},
	}

	fp, err := resolveAPIConfigPolicyParamsValueFrom(context.Background(), c, "demo", spec, nil)
	require.NoError(t, err)

	resolved := string(spec.Policies[0].Params.Raw)
	require.True(t, strings.Contains(resolved, "policy-v1"), "resolved params = %s", resolved)

	var current corev1.Secret
	require.NoError(t, base.Get(context.Background(), client.ObjectKeyFromObject(pol), &current))
	require.Equal(t, "policy-v2", string(current.Data["x"]), "precondition: the Secret changed during resolution")
	require.NotContains(t, fp, "@"+current.ResourceVersion)
}
