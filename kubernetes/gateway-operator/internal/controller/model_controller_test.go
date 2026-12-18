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
	"errors"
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

func modelSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "apigateway-demo", Name: "model-secrets"},
		Data: map[string][]byte{
			"policy":  []byte("policy-value"),
			"fault":   []byte("fault-value"),
			"routing": []byte("routing-value"),
			"route":   []byte("Bearer route-key"),
		},
	}
}

func secretKeyAuth(secretName, key string) *apiv1.LLMUpstreamAuth {
	return &apiv1.LLMUpstreamAuth{
		Type:   "api-key",
		Header: ptr("Authorization"),
		Value: apiv1.SecretValueSource{ValueFrom: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
			Key:                  key,
		}},
	}
}

// modelWithEveryParamsScope builds a Model with a secret-backed value in each of
// its params scopes, and two targets, the second authenticated from a Secret.
func modelWithEveryParamsScope(t *testing.T) *apiv1.Model {
	t.Helper()
	return &apiv1.Model{
		ObjectMeta: metav1.ObjectMeta{Name: "claude-haiku", Namespace: "apigateway-demo"},
		Spec: apiv1.ModelConfigData{
			DisplayName: "Claude Haiku",
			Version:     "v1.0",
			ModelName:   "claude-haiku",
			Endpoints:   []string{"openai", "partners"},
			Targets: []apiv1.ModelTarget{
				{Name: "claude-haiku-5-5", Provider: "acme-anthropic", Alias: ptr("anthropic")},
				{Name: "claude-haiku-5-5", Provider: "acme-bedrock", Alias: ptr("bedrock"), Auth: secretKeyAuth("model-secrets", "route")},
			},
			Routing: &apiv1.ModelRouting{
				Policy: apiv1.ModelRoutingPolicy{Name: "model-round-robin", Version: "v1"},
				Params: secretRefParams(t, "model-secrets", "routing"),
			},
			Policies:      []apiv1.Policy{{Name: "header-mod", Version: "v1", Params: secretRefParams(t, "model-secrets", "policy")}},
			FaultPolicies: []apiv1.Policy{{Name: "error-response-formatter", Version: "v1", Params: secretRefParams(t, "model-secrets", "fault")}},
		},
	}
}

// TestModelParamsRefs_CoversEveryScope pins the scope-coverage invariant:
// valueFrom resolution, fingerprinting and the Secret/ConfigMap watches all read
// modelParamsRefs, so a scope missing here is missed by all three.
func TestModelParamsRefs_CoversEveryScope(t *testing.T) {
	cr := modelWithEveryParamsScope(t)

	refs := modelParamsRefs(&cr.Spec)
	scopes := make([]string, 0, len(refs))
	for _, ref := range refs {
		scopes = append(scopes, ref.Scope+" "+ref.Policy)
	}
	require.Equal(t, []string{
		"policies[0] header-mod",
		"faultPolicies[0] error-response-formatter",
		"routing model-round-robin",
	}, scopes)

	// The refs point into the caller's spec, so a resolver rewrites it in place.
	refs[2].Params.Raw = []byte(`{"rewritten":true}`)
	require.JSONEq(t, `{"rewritten":true}`, string(cr.Spec.Routing.Params.Raw))

	require.Empty(t, modelParamsRefs(nil))
	require.Empty(t, modelParamsRefs(&apiv1.ModelConfigData{Routing: &apiv1.ModelRouting{}}))
}

// TestModelDeploy_TargetsTheModelsPath asserts a deploy POSTs a Model envelope
// to /models when the Model is absent and PUTs it when present.
func TestModelDeploy_TargetsTheModelsPath(t *testing.T) {
	for _, tc := range []struct {
		name       string
		exists     bool
		wantMethod string
		wantPath   string
	}{
		{"create", false, http.MethodPost, gatewayclient.ModelsPath()},
		{"update", true, http.MethodPut, gatewayclient.ModelsPath() + "/claude-haiku"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).WithObjects(modelSecret()).Build()
			endpoint, seen := fakeManagementAPI(t, tc.exists)
			_, err := (&modelAdapter{}).Deploy(context.Background(), k8sClient, endpoint, modelWithEveryParamsScope(t), nil)
			require.NoError(t, err)

			requests := seen()
			require.Len(t, requests, 2, "expected an existence probe followed by the write")
			require.Equal(t, http.MethodGet, requests[0].Method)
			require.Equal(t, gatewayclient.ModelsPath()+"/claude-haiku", requests[0].Path)
			require.Equal(t, tc.wantMethod, requests[1].Method)
			require.Equal(t, tc.wantPath, requests[1].Path)

			var envelope map[string]interface{}
			require.NoError(t, yaml.Unmarshal([]byte(requests[1].Body), &envelope))
			require.Equal(t, "Model", envelope["kind"])
			require.Equal(t, gatewayclient.ManagementArtifactAPIVersion, envelope["apiVersion"])
			require.Equal(t, "claude-haiku", envelope["metadata"].(map[string]interface{})["name"])
		})
	}
}

// TestModelDeploy_ResolvesSecretsIntoThePayloadOnly asserts every params scope
// and the target credential reach the gateway resolved, as the plain strings the
// management API takes, while the CR keeps its references.
func TestModelDeploy_ResolvesSecretsIntoThePayloadOnly(t *testing.T) {
	k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).WithObjects(modelSecret()).Build()
	cr := modelWithEveryParamsScope(t)
	before := cr.DeepCopy()

	endpoint, seen := fakeManagementAPI(t, false)
	_, err := (&modelAdapter{}).Deploy(context.Background(), k8sClient, endpoint, cr, nil)
	require.NoError(t, err)

	payload := deployBody(t, seen())
	require.NotContains(t, payload, "secretKeyRef")
	require.NotContains(t, payload, "valueFrom")

	spec := deploySpec(t, seen())
	require.Equal(t, "policy-value", spec["policies"].([]interface{})[0].(map[string]interface{})["params"].(map[string]interface{})["key"])
	require.Equal(t, "fault-value", spec["faultPolicies"].([]interface{})[0].(map[string]interface{})["params"].(map[string]interface{})["key"])
	require.Equal(t, "routing-value", spec["routing"].(map[string]interface{})["params"].(map[string]interface{})["key"])

	targets := spec["targets"].([]interface{})
	require.NotContains(t, targets[0].(map[string]interface{}), "auth")
	auth := targets[1].(map[string]interface{})["auth"].(map[string]interface{})
	require.Equal(t, "Bearer route-key", auth["value"])
	require.Equal(t, "api-key", auth["type"])
	require.Equal(t, "Authorization", auth["header"])
	require.Equal(t, []interface{}{"openai", "partners"}, spec["endpoints"])
	require.Equal(t, "claude-haiku", spec["modelName"])

	require.Equal(t, before, cr, "the CR must keep its references; resolution happens on a copy")
}

// TestModelDeploy_InlineTargetCredential covers a target credential written
// inline rather than read from a Secret.
func TestModelDeploy_InlineTargetCredential(t *testing.T) {
	k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).Build()
	cr := modelWithEveryParamsScope(t)
	cr.Spec.Policies, cr.Spec.FaultPolicies, cr.Spec.Routing.Params = nil, nil, nil
	cr.Spec.Targets[1].Auth.Value = apiv1.SecretValueSource{Value: ptr("Bearer inline-key")}

	endpoint, seen := fakeManagementAPI(t, false)
	_, err := (&modelAdapter{}).Deploy(context.Background(), k8sClient, endpoint, cr, nil)
	require.NoError(t, err)

	auth := deploySpec(t, seen())["targets"].([]interface{})[1].(map[string]interface{})["auth"].(map[string]interface{})
	require.Equal(t, "Bearer inline-key", auth["value"])
}

// TestModelDeploy_MissingTargetSecretFailsTheDeploy asserts nothing reaches the
// gateway when a referenced Secret does not exist.
func TestModelDeploy_MissingTargetSecretFailsTheDeploy(t *testing.T) {
	k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).Build()
	cr := modelWithEveryParamsScope(t)
	cr.Spec.Policies, cr.Spec.FaultPolicies, cr.Spec.Routing.Params = nil, nil, nil

	endpoint, seen := fakeManagementAPI(t, false)
	_, err := (&modelAdapter{}).Deploy(context.Background(), k8sClient, endpoint, cr, nil)
	require.Error(t, err)
	for _, r := range seen() {
		require.NotEqual(t, http.MethodPost, r.Method, "no write may reach the gateway")
	}
}

// managementAPIAnsweringWrites is a management API that reports the artifact
// absent and answers every write with status and body.
func managementAPIAnsweringWrites(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestModelDeploy_RetriesWhileADependencyIsMissing asserts the gateway's 400 for
// an endpoint or provider it does not have yet is retried, since resources
// applied together reach the gateway in any order, while every other 400 stays
// terminal.
func TestModelDeploy_RetriesWhileADependencyIsMissing(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		message   string
		retryable bool
	}{
		{"missing endpoint", http.StatusBadRequest,
			"Model validation failed: spec.endpoints[1]: model endpoint 'partners' not found", true},
		{"missing provider", http.StatusBadRequest,
			"Model validation failed: spec.targets[0].provider: provider 'acme-anthropic' not found", true},
		{"undeployed provider", http.StatusBadRequest,
			"Model validation failed: spec.targets[0].provider: provider 'acme-anthropic' is not deployed", false},
		{"provider template missing", http.StatusBadRequest,
			"Model validation failed: spec.targets[0].provider: provider 'acme-anthropic' uses template 'anthropic', which could not be found", false},
		{"model name taken", http.StatusConflict,
			"model name 'claude-haiku' is already used by Model 'other'; model endpoint 'partners' not found", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).WithObjects(modelSecret()).Build()
			body, err := json.Marshal(map[string]string{"status": "error", "message": tc.message})
			require.NoError(t, err)
			endpoint := managementAPIAnsweringWrites(t, tc.status, string(body))

			_, err = (&modelAdapter{}).Deploy(context.Background(), k8sClient, endpoint, modelWithEveryParamsScope(t), nil)
			require.Error(t, err)
			var retryable *gatewayclient.RetryableError
			var terminal *gatewayclient.NonRetryableError
			if tc.retryable {
				require.True(t, errors.As(err, &retryable), "want a retryable error, got %T: %v", err, err)
				require.Equal(t, tc.status, retryable.StatusCode)
			} else {
				require.True(t, errors.As(err, &terminal), "want a terminal error, got %T: %v", err, err)
			}
		})
	}
}

// TestModelApiKeyDeploy_RetriesWhileTheModelIsMissing asserts a key created
// before its Model reaches the gateway is retried, since the two are applied
// together, while other refusals, and a 404 for a key that already exists, stay
// terminal.
func TestModelApiKeyDeploy_RetriesWhileTheModelIsMissing(t *testing.T) {
	for _, tc := range []struct {
		name      string
		keyExists bool
		status    int
		message   string
		retryable bool
	}{
		{"model missing on create", false, http.StatusNotFound, "Model 'demo-model' not found", true},
		{"create refused", false, http.StatusBadRequest, "expiration time is in the past", false},
		{"model missing on update", true, http.StatusNotFound, "Model 'demo-model' not found", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					if !tc.keyExists {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					_, _ = w.Write([]byte(`{"apiKeys":[{"name":"demo-model-apikey"}]}`))
					return
				}
				body, _ := json.Marshal(map[string]string{"status": "error", "message": tc.message})
				w.WriteHeader(tc.status)
				_, _ = w.Write(body)
			}))
			t.Cleanup(srv.Close)
			cr := &apiv1.ApiKey{
				ObjectMeta: metav1.ObjectMeta{Name: "demo-model-apikey", Namespace: "apigateway-demo"},
				Spec:       apiv1.ApiKeySpec{ParentRef: apiv1.ApiKeyParentRef{Kind: "Model", Name: "demo-model"}},
			}
			k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).Build()

			_, err := (&apiKeyAdapter{}).Deploy(context.Background(), k8sClient, srv.URL, cr, nil)
			require.Error(t, err)
			var retryable *gatewayclient.RetryableError
			var terminal *gatewayclient.NonRetryableError
			if tc.retryable {
				require.True(t, errors.As(err, &retryable), "want a retryable error, got %T: %v", err, err)
				require.Equal(t, tc.status, retryable.StatusCode)
			} else {
				require.True(t, errors.As(err, &terminal), "want a terminal error, got %T: %v", err, err)
			}
		})
	}
}

// TestModelDelete_TargetsTheModelsPath asserts undeploy addresses the same path.
func TestModelDelete_TargetsTheModelsPath(t *testing.T) {
	cr := &apiv1.Model{ObjectMeta: metav1.ObjectMeta{Name: "claude-haiku", Namespace: "apigateway-demo"}}

	endpoint, seen := fakeManagementAPI(t, true)
	require.NoError(t, (&modelAdapter{}).Delete(context.Background(), endpoint, cr, nil))

	requests := seen()
	require.Len(t, requests, 1)
	require.Equal(t, http.MethodDelete, requests[0].Method)
	require.Equal(t, gatewayclient.ModelsPath()+"/claude-haiku", requests[0].Path)
}

// TestModelAdapterIdentity pins the adapter contract the generic reconciler
// depends on: a Model is addressed by CR name, not by a gateway-issued UUID.
func TestModelAdapterIdentity(t *testing.T) {
	a := &modelAdapter{}
	cr := &apiv1.Model{ObjectMeta: metav1.ObjectMeta{Name: "claude-haiku"}}

	require.Equal(t, "Model", a.Kind())
	require.False(t, a.IsUUIDKeyed())
	require.Equal(t, "claude-haiku", a.Handle(cr))
	require.Equal(t, modelFinalizer, a.FinalizerName())
	require.IsType(t, &apiv1.Model{}, a.NewObject())
	require.Same(t, &cr.Status, a.GetStatus(cr))
}

// TestModelExternalDeps asserts a Secret rotation behind any params scope or a
// target credential asks for a redeploy, and that a Model reading nothing
// external never does.
func TestModelExternalDeps(t *testing.T) {
	sec := modelSecret()
	sec.ResourceVersion = "3"
	k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).WithObjects(sec).Build()
	a := &modelAdapter{}

	cr := modelWithEveryParamsScope(t)
	fp, err := modelExternalDepsFingerprint(context.Background(), k8sClient, cr)
	require.NoError(t, err)
	require.Equal(t, "secret:apigateway-demo/model-secrets@3", fp)

	needs, err := a.needsRedeployForExternalDeps(context.Background(), k8sClient, cr)
	require.NoError(t, err)
	require.True(t, needs, "no annotation yet, so the deployed state is unknown")

	cr.Annotations = map[string]string{annModelPolicyValueFromFingerprint: fp}
	needs, err = a.needsRedeployForExternalDeps(context.Background(), k8sClient, cr)
	require.NoError(t, err)
	require.False(t, needs, "annotation matches the current backing state")

	// The target credential alone is a dependency.
	authOnly := modelWithEveryParamsScope(t)
	authOnly.Spec.Policies, authOnly.Spec.FaultPolicies, authOnly.Spec.Routing.Params = nil, nil, nil
	fp, err = modelExternalDepsFingerprint(context.Background(), k8sClient, authOnly)
	require.NoError(t, err)
	require.Equal(t, "secret:apigateway-demo/model-secrets@3", fp)

	plain := modelWithEveryParamsScope(t)
	plain.Spec.Policies, plain.Spec.FaultPolicies, plain.Spec.Routing.Params = nil, nil, nil
	plain.Spec.Targets[1].Auth = nil
	needs, err = a.needsRedeployForExternalDeps(context.Background(), k8sClient, plain)
	require.NoError(t, err)
	require.False(t, needs)
}

// TestModelOnExternalDepsApplied asserts the deployed fingerprint is recorded on
// the live object without dropping its other annotations.
func TestModelOnExternalDepsApplied(t *testing.T) {
	cr := modelWithEveryParamsScope(t)
	cr.Annotations = map[string]string{"team": "ai"}
	k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).WithObjects(cr).Build()

	require.NoError(t, (&modelAdapter{}).onExternalDepsApplied(context.Background(), k8sClient, cr, "secret:apigateway-demo/model-secrets@3"))

	var live apiv1.Model
	require.NoError(t, k8sClient.Get(context.Background(), client.ObjectKeyFromObject(cr), &live))
	require.Equal(t, "ai", live.Annotations["team"])
	require.Equal(t, "secret:apigateway-demo/model-secrets@3", live.Annotations[annModelPolicyValueFromFingerprint])
}

// TestModelEnqueueForSecretAndConfigMap asserts a Model is enqueued when a
// Secret or ConfigMap it reads changes, and not for an unrelated one or one in
// another namespace.
func TestModelEnqueueForSecretAndConfigMap(t *testing.T) {
	cr := modelWithEveryParamsScope(t)
	cmParams, err := json.Marshal(map[string]any{
		"key": map[string]any{"valueFrom": map[string]any{
			"configMapKeyRef": map[string]any{"name": "model-config", "key": "header"},
		}},
	})
	require.NoError(t, err)
	cr.Spec.FaultPolicies[0].Params = &runtime.RawExtension{Raw: cmParams}
	k8sClient := fake.NewClientBuilder().WithScheme(agentTestScheme(t)).WithObjects(cr).Build()

	for _, tc := range []struct {
		name   string
		mapper handlerMapFunc
		obj    client.Object
		want   int
	}{
		{"secret", enqueueModelsForSecret(k8sClient), namedSecret("apigateway-demo", "model-secrets"), 1},
		{"configmap", enqueueModelsForConfigMap(k8sClient), namedConfigMap("apigateway-demo", "model-config"), 1},
		{"unrelated secret", enqueueModelsForSecret(k8sClient), namedSecret("apigateway-demo", "other"), 0},
		{"secret in another namespace", enqueueModelsForSecret(k8sClient), namedSecret("other", "model-secrets"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Len(t, tc.mapper(context.Background(), tc.obj), tc.want)
		})
	}

	// The target credential alone is enough for the Secret watch.
	authOnly := modelWithEveryParamsScope(t)
	authOnly.Spec.Policies, authOnly.Spec.FaultPolicies, authOnly.Spec.Routing.Params = nil, nil, nil
	require.True(t, modelReferencesSecret(authOnly, "apigateway-demo", "model-secrets"))
	require.False(t, modelReferencesSecret(authOnly, "other", "model-secrets"))
}

// TestModelListHelpersWired asserts ModelList and ModelEndpointList are handled
// by the generic list helpers. Both switches default to nil/empty for an
// unknown list type, so a missing case is a silent no-op: a Model would never
// redeploy when its gateway becomes ready.
func TestModelListHelpersWired(t *testing.T) {
	require.IsType(t, &apiv1.ModelList{}, newObjectListSameType(&apiv1.ModelList{}))
	require.IsType(t, &apiv1.ModelEndpointList{}, newObjectListSameType(&apiv1.ModelEndpointList{}))

	models := extractItems(&apiv1.ModelList{Items: []apiv1.Model{
		{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "ns"}},
	}})
	require.Len(t, models, 2)
	require.Equal(t, "b", models[1].GetName())

	endpoints := extractItems(&apiv1.ModelEndpointList{Items: []apiv1.ModelEndpoint{
		{ObjectMeta: metav1.ObjectMeta{Name: "partners", Namespace: "ns"}},
	}})
	require.Len(t, endpoints, 1)
	require.Equal(t, "partners", endpoints[0].GetName())
}

func namedSecret(namespace, name string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

func namedConfigMap(namespace, name string) *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}
