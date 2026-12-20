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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
)

func modelEndpointSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "apigateway-demo", Name: "endpoint-secrets"},
		Data: map[string][]byte{
			"policy":      []byte("policy-value"),
			"fault":       []byte("fault-value"),
			"transformer": []byte("transformer-value"),
		},
	}
}

// modelEndpointWithEveryParamsScope builds a ModelEndpoint with a secret-backed
// value in each of its params scopes.
func modelEndpointWithEveryParamsScope(t *testing.T) *apiv1.ModelEndpoint {
	t.Helper()
	return &apiv1.ModelEndpoint{
		ObjectMeta: metav1.ObjectMeta{Name: "partners", Namespace: "apigateway-demo"},
		Spec: apiv1.ModelEndpointConfigData{
			DisplayName:   "Partner Model Endpoint",
			Version:       "v1.0",
			Context:       ptr("/partners/v1"),
			Policies:      &[]apiv1.Policy{{Name: "api-key-auth", Version: "v1", Params: secretRefParams(t, "endpoint-secrets", "policy")}},
			FaultPolicies: []apiv1.Policy{{Name: "error-response-formatter", Version: "v1", Params: secretRefParams(t, "endpoint-secrets", "fault")}},
			Transformers: []apiv1.ModelEndpointTransformer{
				{Provider: ptr("acme-openai-compatible"), Type: "none"},
				{Template: ptr("anthropic"), Type: "openai-to-anthropic-transformer", Version: ptr("v1"),
					Params: secretRefParams(t, "endpoint-secrets", "transformer")},
			},
		},
	}
}

// TestModelEndpointParamsRefs_CoversEveryScope pins the scope-coverage invariant,
// as TestModelParamsRefs_CoversEveryScope does for a Model.
func TestModelEndpointParamsRefs_CoversEveryScope(t *testing.T) {
	cr := modelEndpointWithEveryParamsScope(t)

	refs := modelEndpointParamsRefs(&cr.Spec)
	scopes := make([]string, 0, len(refs))
	for _, ref := range refs {
		scopes = append(scopes, ref.Scope+" "+ref.Policy)
	}
	require.Equal(t, []string{
		"policies[0] api-key-auth",
		"faultPolicies[0] error-response-formatter",
		"transformers[1] openai-to-anthropic-transformer",
	}, scopes)

	require.Empty(t, modelEndpointParamsRefs(nil))
	require.Empty(t, modelEndpointParamsRefs(&apiv1.ModelEndpointConfigData{Policies: &[]apiv1.Policy{}}))
}

// TestModelEndpointDeploy_TargetsTheModelEndpointsPath asserts a deploy POSTs a
// ModelEndpoint envelope to /model-endpoints when absent and PUTs it when present.
func TestModelEndpointDeploy_TargetsTheModelEndpointsPath(t *testing.T) {
	for _, tc := range []struct {
		name       string
		exists     bool
		wantMethod string
		wantPath   string
	}{
		{"create", false, http.MethodPost, gatewayclient.ModelEndpointsPath()},
		{"update", true, http.MethodPut, gatewayclient.ModelEndpointsPath() + "/partners"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).WithObjects(modelEndpointSecret()).Build()
			endpoint, seen := fakeManagementAPI(t, tc.exists)
			_, err := (&modelEndpointAdapter{}).Deploy(context.Background(), k8sClient, endpoint, modelEndpointWithEveryParamsScope(t), nil)
			require.NoError(t, err)

			requests := seen()
			require.Len(t, requests, 2, "expected an existence probe followed by the write")
			require.Equal(t, gatewayclient.ModelEndpointsPath()+"/partners", requests[0].Path)
			require.Equal(t, tc.wantMethod, requests[1].Method)
			require.Equal(t, tc.wantPath, requests[1].Path)

			var envelope map[string]interface{}
			require.NoError(t, yaml.Unmarshal([]byte(requests[1].Body), &envelope))
			require.Equal(t, "ModelEndpoint", envelope["kind"])
			require.Equal(t, gatewayclient.ManagementArtifactAPIVersion, envelope["apiVersion"])
			require.Equal(t, "partners", envelope["metadata"].(map[string]interface{})["name"])
		})
	}
}

// TestModelEndpointDeploy_ResolvesSecretsIntoThePayloadOnly asserts every params
// scope reaches the gateway resolved while the CR keeps its references.
func TestModelEndpointDeploy_ResolvesSecretsIntoThePayloadOnly(t *testing.T) {
	k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).WithObjects(modelEndpointSecret()).Build()
	cr := modelEndpointWithEveryParamsScope(t)
	before := cr.DeepCopy()

	endpoint, seen := fakeManagementAPI(t, false)
	_, err := (&modelEndpointAdapter{}).Deploy(context.Background(), k8sClient, endpoint, cr, nil)
	require.NoError(t, err)

	require.NotContains(t, deployBody(t, seen()), "valueFrom")
	spec := deploySpec(t, seen())
	param := func(list string, i int) interface{} {
		return spec[list].([]interface{})[i].(map[string]interface{})["params"].(map[string]interface{})["key"]
	}
	require.Equal(t, "policy-value", param("policies", 0))
	require.Equal(t, "fault-value", param("faultPolicies", 0))
	require.Equal(t, "transformer-value", param("transformers", 1))
	require.Equal(t, "none", spec["transformers"].([]interface{})[0].(map[string]interface{})["type"])
	require.Equal(t, "/partners/v1", spec["context"])

	require.Equal(t, before, cr, "the CR must keep its references; resolution happens on a copy")
}

// TestModelEndpointDeploy_PolicyList asserts the payload tells "no policies
// given" (the gateway then applies api-key-auth) from "an empty list" (no
// authentication). Dropping the empty list would silently turn an endpoint the
// operator declared open into one that demands an API key.
func TestModelEndpointDeploy_PolicyList(t *testing.T) {
	for _, tc := range []struct {
		name       string
		policies   *[]apiv1.Policy
		wantKey    bool
		wantLength int
	}{
		{name: "omitted", policies: nil, wantKey: false},
		{name: "empty", policies: &[]apiv1.Policy{}, wantKey: true, wantLength: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).Build()
			cr := modelEndpointWithEveryParamsScope(t)
			cr.Spec.Policies = tc.policies
			cr.Spec.FaultPolicies, cr.Spec.Transformers = nil, nil

			endpoint, seen := fakeManagementAPI(t, false)
			_, err := (&modelEndpointAdapter{}).Deploy(context.Background(), k8sClient, endpoint, cr, nil)
			require.NoError(t, err)

			spec := deploySpec(t, seen())
			got, ok := spec["policies"]
			require.Equal(t, tc.wantKey, ok, "policies key in %v", spec)
			if tc.wantKey {
				require.Len(t, got, tc.wantLength)
			}
		})
	}
}

// managementAPIAnsweringDelete is a management API that answers a DELETE with
// status and body.
func managementAPIAnsweringDelete(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestModelEndpointDelete asserts which refusals hold the CR's finalizer. An
// endpoint deployed Models still name is retried until they are gone; the
// endpoint the gateway provisions itself is released, since the gateway keeps it
// whatever the operator does.
func TestModelEndpointDelete(t *testing.T) {
	refusal := func(message string) string {
		b, err := json.Marshal(map[string]string{"status": "error", "message": message})
		require.NoError(t, err)
		return string(b)
	}
	for _, tc := range []struct {
		name    string
		handle  string
		status  int
		body    string
		wantErr bool
	}{
		{"deleted", "partners", http.StatusOK, `{"status":"success"}`, false},
		{"already gone", "partners", http.StatusNotFound, `{"status":"error"}`, false},
		{"named by a deployed Model", "partners", http.StatusConflict,
			refusal("cannot delete model endpoint 'partners': deployed Model(s) claude-haiku name it in spec.endpoints; remove it from those Models first"), true},
		{"provisioned by the gateway", "openai", http.StatusConflict,
			refusal("cannot delete model endpoint 'openai': it is provisioned by the gateway while controller.models.endpoint.provision is set"), false},
		{"gateway unavailable", "openai", http.StatusServiceUnavailable, "unavailable", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cr := &apiv1.ModelEndpoint{ObjectMeta: metav1.ObjectMeta{Name: tc.handle, Namespace: "apigateway-demo"}}
			endpoint := managementAPIAnsweringDelete(t, tc.status, tc.body)
			err := (&modelEndpointAdapter{}).Delete(context.Background(), endpoint, cr, nil)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}

	cr := &apiv1.ModelEndpoint{ObjectMeta: metav1.ObjectMeta{Name: "partners", Namespace: "apigateway-demo"}}
	endpoint, seen := fakeManagementAPI(t, true)
	require.NoError(t, (&modelEndpointAdapter{}).Delete(context.Background(), endpoint, cr, nil))
	require.Equal(t, []capturedRequest{{Method: http.MethodDelete, Path: gatewayclient.ModelEndpointsPath() + "/partners"}}, seen())
}

// TestModelEndpointAdapterIdentity pins the adapter contract the generic
// reconciler depends on.
func TestModelEndpointAdapterIdentity(t *testing.T) {
	a := &modelEndpointAdapter{}
	cr := &apiv1.ModelEndpoint{ObjectMeta: metav1.ObjectMeta{Name: "partners"}}

	require.Equal(t, "ModelEndpoint", a.Kind())
	require.False(t, a.IsUUIDKeyed())
	require.Equal(t, "partners", a.Handle(cr))
	require.Equal(t, modelEndpointFinalizer, a.FinalizerName())
	require.IsType(t, &apiv1.ModelEndpoint{}, a.NewObject())
	require.Same(t, &cr.Status, a.GetStatus(cr))
}

// TestModelEndpointExternalDeps asserts a Secret rotation behind a params scope
// asks for a redeploy, and that the deployed fingerprint is recorded.
func TestModelEndpointExternalDeps(t *testing.T) {
	sec := modelEndpointSecret()
	sec.ResourceVersion = "5"
	cr := modelEndpointWithEveryParamsScope(t)
	k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).WithObjects(sec, cr).Build()
	a := &modelEndpointAdapter{}

	fp, err := modelEndpointExternalDepsFingerprint(context.Background(), k8sClient, cr)
	require.NoError(t, err)
	require.Equal(t, "secret:apigateway-demo/endpoint-secrets@5", fp)

	needs, err := a.needsRedeployForExternalDeps(context.Background(), k8sClient, cr)
	require.NoError(t, err)
	require.True(t, needs)

	require.NoError(t, a.onExternalDepsApplied(context.Background(), k8sClient, cr, fp))
	var live apiv1.ModelEndpoint
	require.NoError(t, k8sClient.Get(context.Background(), client.ObjectKeyFromObject(cr), &live))
	needs, err = a.needsRedeployForExternalDeps(context.Background(), k8sClient, &live)
	require.NoError(t, err)
	require.False(t, needs, "annotation matches the current backing state")

	plain := modelEndpointWithEveryParamsScope(t)
	plain.Spec.Policies, plain.Spec.FaultPolicies, plain.Spec.Transformers = nil, nil, nil
	needs, err = a.needsRedeployForExternalDeps(context.Background(), k8sClient, plain)
	require.NoError(t, err)
	require.False(t, needs, "an endpoint reading nothing external never redeploys for it")
}

// TestModelEndpointEnqueueForSecretAndConfigMap asserts a ModelEndpoint is
// enqueued when a Secret or ConfigMap it reads changes.
func TestModelEndpointEnqueueForSecretAndConfigMap(t *testing.T) {
	cr := modelEndpointWithEveryParamsScope(t)
	cmParams, err := json.Marshal(map[string]any{
		"key": map[string]any{"valueFrom": map[string]any{
			"configMapKeyRef": map[string]any{"name": "endpoint-config", "key": "header"},
		}},
	})
	require.NoError(t, err)
	cr.Spec.Transformers[1].Params = &runtime.RawExtension{Raw: cmParams}
	k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).WithObjects(cr).Build()

	for _, tc := range []struct {
		name   string
		mapper handlerMapFunc
		obj    client.Object
		want   int
	}{
		{"secret", enqueueModelEndpointsForSecret(k8sClient), namedSecret("apigateway-demo", "endpoint-secrets"), 1},
		{"configmap", enqueueModelEndpointsForConfigMap(k8sClient), namedConfigMap("apigateway-demo", "endpoint-config"), 1},
		{"unrelated configmap", enqueueModelEndpointsForConfigMap(k8sClient), namedConfigMap("apigateway-demo", "other"), 0},
		{"secret in another namespace", enqueueModelEndpointsForSecret(k8sClient), namedSecret("other", "endpoint-secrets"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Len(t, tc.mapper(context.Background(), tc.obj), tc.want)
		})
	}
}
