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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestLlmProviderExternalDepsDrift_SecretRotation(t *testing.T) {
	scheme := runtime.NewScheme()
	utilruntime.Must(corev1.AddToScheme(scheme))
	utilruntime.Must(apiv1.AddToScheme(scheme))

	params, err := json.Marshal(map[string]any{
		"k": map[string]any{"valueFrom": map[string]any{
			"secretKeyRef": map[string]any{"name": "pol-secret", "key": "x"},
		}},
	})
	require.NoError(t, err)

	hdr := "Authorization"
	authType := "api-key"
	key := "provider-token"

	cr := func(ann map[string]string) *apiv1.LlmProvider {
		return &apiv1.LlmProvider{
			ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "demo", Annotations: ann},
			Spec: apiv1.LLMProviderConfigData{
				DisplayName: "p1",
				Version:     "v1.0",
				Template:    "t1",
				AccessControl: apiv1.LLMAccessControl{
					Mode: "allow_all",
				},
				Upstream: apiv1.LLMProviderUpstream{
					Auth: &apiv1.LLMUpstreamAuth{
						Type:   authType,
						Header: &hdr,
						Value: apiv1.SecretValueSource{
							ValueFrom: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "upstream-secret"},
								Key:                  key,
							},
						},
					},
				},
				Policies: []apiv1.LLMPolicy{{
					Name:    "policy-a",
					Version: "v1",
					Paths: []apiv1.LLMPolicyPath{{
						Path:    "/x",
						Methods: []apiv1.HTTPMethod{"GET"},
						Params:  &runtime.RawExtension{Raw: params},
					}},
				}},
			},
		}
	}

	sec1 := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "upstream-secret", ResourceVersion: "10"}}
	sec2 := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "pol-secret", ResourceVersion: "11"}}
	c1 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sec1, sec2).Build()

	ad := &llmProviderAdapter{}
	fp1, err := llmProviderExternalDepsFingerprint(context.Background(), c1, cr(nil))
	require.NoError(t, err)
	require.NotEmpty(t, fp1)

	need1, err := ad.needsRedeployForExternalDeps(context.Background(), c1, cr(map[string]string{
		annLlmProviderPolicyValueFromFingerprint: fp1,
	}))
	require.NoError(t, err)
	require.False(t, need1)

	sec1b := sec1.DeepCopy()
	sec1b.ResourceVersion = "12"
	c2 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sec1b, sec2).Build()
	need2, err := ad.needsRedeployForExternalDeps(context.Background(), c2, cr(map[string]string{
		annLlmProviderPolicyValueFromFingerprint: fp1,
	}))
	require.NoError(t, err)
	require.True(t, need2)
}

func TestMcpExternalDepsDrift_ConfigMapRotation(t *testing.T) {
	scheme := runtime.NewScheme()
	utilruntime.Must(corev1.AddToScheme(scheme))
	utilruntime.Must(apiv1.AddToScheme(scheme))

	raw, err := json.Marshal(map[string]any{
		"region": map[string]any{"valueFrom": map[string]any{
			"configMapKeyRef": map[string]any{"name": "cm1", "key": "k"},
		}},
	})
	require.NoError(t, err)

	cr := func(ann map[string]string) *apiv1.Mcp {
		return &apiv1.Mcp{
			ObjectMeta: metav1.ObjectMeta{Name: "m1", Namespace: "demo", Annotations: ann},
			Spec: apiv1.MCPProxyConfigData{
				DisplayName: "m1",
				Version:     "v1.0",
				Upstream:    apiv1.MCPUpstream{Url: ptr("http://x")},
				Policies: []apiv1.Policy{{
					Name:    "p",
					Version: "v1",
					Params:  &runtime.RawExtension{Raw: raw},
				}},
			},
		}
	}

	cm1 := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "cm1", ResourceVersion: "20"}}
	c1 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cm1).Build()
	ad := &mcpAdapter{}

	fp1, err := mcpExternalDepsFingerprint(context.Background(), c1, cr(nil))
	require.NoError(t, err)
	require.Equal(t, "configmap:demo/cm1@20", fp1)

	need1, err := ad.needsRedeployForExternalDeps(context.Background(), c1, cr(map[string]string{
		annMcpPolicyValueFromFingerprint: fp1,
	}))
	require.NoError(t, err)
	require.False(t, need1)

	cm2 := cm1.DeepCopy()
	cm2.ResourceVersion = "21"
	c2 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cm2).Build()
	need2, err := ad.needsRedeployForExternalDeps(context.Background(), c2, cr(map[string]string{
		annMcpPolicyValueFromFingerprint: fp1,
	}))
	require.NoError(t, err)
	require.True(t, need2)
}

func ptr[T any](v T) *T { return &v }

// rotatingManagementAPI is a fake gateway-controller management API that runs
// rotate once, when the deploy (POST/PUT) arrives -- i.e. after the adapter has
// resolved every valueFrom but before Deploy returns.
func rotatingManagementAPI(t *testing.T, rotate func()) string {
	t.Helper()
	rotated := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPost, http.MethodPut:
			if !rotated {
				rotated = true
				rotate()
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// bumpObject rewrites obj so the fake client assigns it a new ResourceVersion,
// standing in for a Secret/ConfigMap rotation.
func bumpObject(t *testing.T, c client.Client, obj client.Object) {
	t.Helper()
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}, obj))
	ann := obj.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}
	ann["rotated"] = "true"
	obj.SetAnnotations(ann)
	require.NoError(t, c.Update(context.Background(), obj))
}

// A Secret/ConfigMap changed while Deploy is in flight was not part of the
// deployed payload, so the fingerprint Deploy returns must predate it; otherwise
// the change is recorded as applied and never seen as drift.
func TestDeploy_FingerprintPredatesMidDeployRotation(t *testing.T) {
	scheme := runtime.NewScheme()
	utilruntime.Must(corev1.AddToScheme(scheme))
	utilruntime.Must(apiv1.AddToScheme(scheme))

	secretParams, err := json.Marshal(map[string]any{
		"k": map[string]any{"valueFrom": map[string]any{
			"secretKeyRef": map[string]any{"name": "pol-secret", "key": "x"},
		}},
	})
	require.NoError(t, err)
	cmParams, err := json.Marshal(map[string]any{
		"region": map[string]any{"valueFrom": map[string]any{
			"configMapKeyRef": map[string]any{"name": "cm1", "key": "k"},
		}},
	})
	require.NoError(t, err)

	hdr := "Authorization"
	auth := func() *apiv1.LLMUpstreamAuth {
		return &apiv1.LLMUpstreamAuth{
			Type:   "api-key",
			Header: &hdr,
			Value: apiv1.SecretValueSource{ValueFrom: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "upstream-secret"},
				Key:                  "token",
			}},
		}
	}
	llmPolicies := []apiv1.LLMPolicy{{
		Name:    "policy-a",
		Version: "v1",
		Paths: []apiv1.LLMPolicyPath{{
			Path:    "/x",
			Methods: []apiv1.HTTPMethod{"GET"},
			Params:  &runtime.RawExtension{Raw: secretParams},
		}},
	}}

	cases := []struct {
		name    string
		adapter interface {
			Deploy(context.Context, client.Client, string, client.Object, gatewayclient.AuthHeaderFunc) (DeployResult, error)
		}
		cr       client.Object
		fp       func(client.Client, client.Object) (string, error)
		rotateCM bool
	}{
		{
			name:    "LlmProvider",
			adapter: &llmProviderAdapter{},
			cr: &apiv1.LlmProvider{
				ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "demo"},
				Spec: apiv1.LLMProviderConfigData{
					DisplayName:   "p1",
					Version:       "v1.0",
					Template:      "t1",
					AccessControl: apiv1.LLMAccessControl{Mode: "allow_all"},
					Upstream:      apiv1.LLMProviderUpstream{Auth: auth()},
					Policies:      llmPolicies,
				},
			},
			fp: func(c client.Client, o client.Object) (string, error) {
				return llmProviderExternalDepsFingerprint(context.Background(), c, o.(*apiv1.LlmProvider))
			},
		},
		{
			name:    "LlmProxy",
			adapter: &llmProxyAdapter{},
			cr: &apiv1.LlmProxy{
				ObjectMeta: metav1.ObjectMeta{Name: "px1", Namespace: "demo"},
				Spec: apiv1.LLMProxyConfigData{
					DisplayName: "px1",
					Version:     "v1.0",
					Provider:    apiv1.LLMProxyProvider{Id: "p1", Auth: auth()},
					Policies:    llmPolicies,
				},
			},
			fp: func(c client.Client, o client.Object) (string, error) {
				return llmProxyExternalDepsFingerprint(context.Background(), c, o.(*apiv1.LlmProxy))
			},
		},
		{
			name:    "Mcp",
			adapter: &mcpAdapter{},
			cr: &apiv1.Mcp{
				ObjectMeta: metav1.ObjectMeta{Name: "m1", Namespace: "demo"},
				Spec: apiv1.MCPProxyConfigData{
					DisplayName: "m1",
					Version:     "v1.0",
					Upstream:    apiv1.MCPUpstream{Url: ptr("http://x")},
					Policies: []apiv1.Policy{{
						Name:    "p",
						Version: "v1",
						Params:  &runtime.RawExtension{Raw: cmParams},
					}},
				},
			},
			fp: func(c client.Client, o client.Object) (string, error) {
				return mcpExternalDepsFingerprint(context.Background(), c, o.(*apiv1.Mcp))
			},
			rotateCM: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "upstream-secret"},
				Data:       map[string][]byte{"token": []byte("upstream-v1")},
			}
			pol := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "pol-secret"},
				Data:       map[string][]byte{"x": []byte("policy-v1")},
			}
			cm := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "cm1"},
				Data:       map[string]string{"k": "eu-west-1"},
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(upstream, pol, cm).Build()

			before, err := tc.fp(c, tc.cr)
			require.NoError(t, err)
			require.NotEmpty(t, before)

			endpoint := rotatingManagementAPI(t, func() {
				if tc.rotateCM {
					bumpObject(t, c, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "cm1"}})
				} else {
					bumpObject(t, c, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "upstream-secret"}})
				}
			})

			res, err := tc.adapter.Deploy(context.Background(), c, endpoint, tc.cr, nil)
			require.NoError(t, err)

			after, err := tc.fp(c, tc.cr)
			require.NoError(t, err)
			require.NotEqual(t, before, after, "precondition: the rotation changed the fingerprint")
			require.Equal(t, before, res.Fingerprint,
				"Deploy must return the fingerprint taken before resolving, so the mid-deploy rotation is seen as drift")
		})
	}
}
