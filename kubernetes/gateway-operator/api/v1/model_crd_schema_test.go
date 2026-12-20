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

package v1

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"
)

const modelExample = `
apiVersion: gateway.api-platform.wso2.com/v1
kind: Model
metadata:
  name: claude-haiku
spec:
  displayName: Claude Haiku
  version: v1.0
  modelName: claude-haiku
  endpoints: [openai, partners]
  targets:
    - name: claude-haiku-5-5
      provider: acme-anthropic
      alias: anthropic
    - name: claude-haiku-5-5
      provider: acme-bedrock
      alias: bedrock
      auth:
        type: api-key
        header: Authorization
        value:
          valueFrom:
            name: acme-bedrock-route-key
            key: value
  routing:
    policy:
      name: model-round-robin
      version: v1
  policies:
    - name: token-based-ratelimit
      version: v1
      params:
        totalTokenLimits:
          - count: 1000
            duration: 1m
`

const modelEndpointExample = `
apiVersion: gateway.api-platform.wso2.com/v1
kind: ModelEndpoint
metadata:
  name: partners
spec:
  displayName: Partner Model Endpoint
  version: v1.0
  context: /partners/v1
  policies:
    - name: api-key-auth
      version: v1
      params:
        key: Authorization
        in: header
        valuePrefix: Bearer
  transformers:
    - template: anthropic
      type: openai-to-anthropic-transformer
      version: v1
      upstreamPaths: [/v1/messages]
    - provider: acme-openai-compatible
      type: none
`

const llmProviderExample = `
apiVersion: gateway.api-platform.wso2.com/v1
kind: LlmProvider
metadata:
  name: acme-anthropic
spec:
  displayName: Acme Anthropic
  version: v1.0
  template: anthropic
  context: /anthropic
  accessControl:
    mode: allow_all
  upstream:
    url: https://api.anthropic.com
    apiVersion: "2023-06-01"
`

// TestModelCRDs asserts the generated Model, ModelEndpoint and LlmProvider CRDs
// accept the documented shapes and carry the constraints mirrored from the
// management-API schema. A marker dropped in generation would otherwise let
// `kubectl apply` accept an artifact the gateway-controller then rejects, moving
// the error to a status condition.
func TestModelCRDs(t *testing.T) {
	cases := []struct {
		name    string
		crdFile string
		example string
		mutate  func(spec map[string]interface{})
		wantErr string // empty: the spec must be accepted
	}{
		{name: "model example", crdFile: "models", example: modelExample},
		{
			name: "model with one target needs no routing", crdFile: "models", example: modelExample,
			mutate: func(spec map[string]interface{}) {
				spec["targets"] = spec["targets"].([]interface{})[:1]
				delete(spec, "routing")
			},
		},
		{
			name: "model with two targets and no routing", crdFile: "models", example: modelExample,
			mutate:  func(spec map[string]interface{}) { delete(spec, "routing") },
			wantErr: "routing is required when a Model has more than one target",
		},
		{
			name: "model without endpoints", crdFile: "models", example: modelExample,
			mutate:  func(spec map[string]interface{}) { spec["endpoints"] = []interface{}{} },
			wantErr: "endpoints",
		},
		{
			name: "model version without minor", crdFile: "models", example: modelExample,
			mutate:  func(spec map[string]interface{}) { spec["version"] = "v1" },
			wantErr: "version",
		},
		{
			name: "model target alias with a space", crdFile: "models", example: modelExample,
			mutate: func(spec map[string]interface{}) {
				spec["targets"].([]interface{})[0].(map[string]interface{})["alias"] = "an alias"
			},
			wantErr: "alias",
		},
		{
			name: "model target auth with neither value nor valueFrom", crdFile: "models", example: modelExample,
			mutate: func(spec map[string]interface{}) {
				auth := spec["targets"].([]interface{})[1].(map[string]interface{})["auth"].(map[string]interface{})
				auth["value"] = map[string]interface{}{}
			},
			wantErr: "exactly one of value or valueFrom must be set",
		},
		{name: "model endpoint example", crdFile: "modelendpoints", example: modelEndpointExample},
		{
			// An empty list means "no authentication"; it must not be refused.
			name: "model endpoint with an empty policy list", crdFile: "modelendpoints", example: modelEndpointExample,
			mutate: func(spec map[string]interface{}) { spec["policies"] = []interface{}{} },
		},
		{
			name: "transformer with provider and template", crdFile: "modelendpoints", example: modelEndpointExample,
			mutate: func(spec map[string]interface{}) {
				spec["transformers"].([]interface{})[0].(map[string]interface{})["provider"] = "acme-anthropic"
			},
			wantErr: "exactly one of provider or template must be set",
		},
		{
			name: "transformer with neither provider nor template", crdFile: "modelendpoints", example: modelEndpointExample,
			mutate: func(spec map[string]interface{}) {
				delete(spec["transformers"].([]interface{})[0].(map[string]interface{}), "template")
			},
			wantErr: "exactly one of provider or template must be set",
		},
		{
			name: "transformer without a version", crdFile: "modelendpoints", example: modelEndpointExample,
			mutate: func(spec map[string]interface{}) {
				delete(spec["transformers"].([]interface{})[0].(map[string]interface{}), "version")
			},
			wantErr: "version is required unless type is none",
		},
		{
			name: "model endpoint context with a trailing slash", crdFile: "modelendpoints", example: modelEndpointExample,
			mutate:  func(spec map[string]interface{}) { spec["context"] = "/partners/" },
			wantErr: "context",
		},
		{name: "llm provider with its own route", crdFile: "llmproviders", example: llmProviderExample},
		{
			name: "llm provider with exposure none", crdFile: "llmproviders", example: llmProviderExample,
			mutate: func(spec map[string]interface{}) {
				spec["exposure"] = "none"
				delete(spec, "accessControl")
				delete(spec, "context")
			},
		},
		{
			name: "llm provider with exposure none and access control", crdFile: "llmproviders", example: llmProviderExample,
			mutate:  func(spec map[string]interface{}) { spec["exposure"] = "none" },
			wantErr: "accessControl is required, except when exposure is none, which does not allow it",
		},
		{
			name: "llm provider route without access control", crdFile: "llmproviders", example: llmProviderExample,
			mutate:  func(spec map[string]interface{}) { delete(spec, "accessControl") },
			wantErr: "accessControl is required, except when exposure is none, which does not allow it",
		},
		{
			name: "llm provider with an unknown exposure", crdFile: "llmproviders", example: llmProviderExample,
			mutate:  func(spec map[string]interface{}) { spec["exposure"] = "public" },
			wantErr: "exposure",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obj := map[string]interface{}{}
			if err := yaml.Unmarshal([]byte(tc.example), &obj); err != nil {
				t.Fatalf("unmarshal example: %v", err)
			}
			if tc.mutate != nil {
				tc.mutate(obj["spec"].(map[string]interface{}))
			}
			crd := generatedCRD(t, "gateway.api-platform.wso2.com_"+tc.crdFile+".yaml")
			for _, v := range crd.Spec.Versions {
				errs := validateAgainstVersion(t, v, obj)
				switch {
				case tc.wantErr == "" && len(errs) > 0:
					t.Errorf("%s schema rejected a valid spec: %v", v.Name, errs.ToAggregate())
				case tc.wantErr != "" && len(errs) == 0:
					t.Errorf("%s schema accepted an invalid spec", v.Name)
				case tc.wantErr != "" && !strings.Contains(errs.ToAggregate().Error(), tc.wantErr):
					t.Errorf("%s schema rejected the spec but not for %q: %v", v.Name, tc.wantErr, errs.ToAggregate())
				}
			}
		})
	}
}

// generatedCRD loads a CRD from config/crd/bases.
func generatedCRD(t *testing.T, file string) apiextensionsv1.CustomResourceDefinition {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot determine test file location")
	}
	path := filepath.Join(filepath.Dir(thisFile), "..", "..", "config", "crd", "bases", file)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s (run `make manifests`?): %v", path, err)
	}
	var crd apiextensionsv1.CustomResourceDefinition
	if err := yaml.Unmarshal(data, &crd); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	if len(crd.Spec.Versions) == 0 {
		t.Fatalf("%s serves no versions", crd.Name)
	}
	return crd
}

// validateAgainstVersion runs the OpenAPI schema and the CEL rules of one served
// version over obj, as the API server does on create.
func validateAgainstVersion(t *testing.T, v apiextensionsv1.CustomResourceDefinitionVersion, obj map[string]interface{}) field.ErrorList {
	t.Helper()
	internal := &apiextensions.JSONSchemaProps{}
	if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(
		v.Schema.OpenAPIV3Schema, internal, nil); err != nil {
		t.Fatalf("convert %q schema: %v", v.Name, err)
	}
	validator, _, err := validation.NewSchemaValidator(internal)
	if err != nil {
		t.Fatalf("build validator for %q: %v", v.Name, err)
	}
	errs := validation.ValidateCustomResource(nil, obj, validator)

	structural, err := structuralschema.NewStructural(internal)
	if err != nil {
		t.Fatalf("build structural schema for %q: %v", v.Name, err)
	}
	celErrs, _ := cel.NewValidator(structural, true, celconfig.PerCallLimit).
		Validate(t.Context(), nil, nil, obj, nil, celconfig.RuntimeCELCostBudget)
	return append(errs, celErrs...)
}
