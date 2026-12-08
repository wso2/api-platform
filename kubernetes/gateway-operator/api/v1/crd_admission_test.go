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

package v1

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	structuraldefaulting "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"
)

// crdAdmission runs, for every served version of a generated CRD, the steps the
// API server applies to a create or update: structural defaulting, OpenAPI schema
// validation and the CEL x-kubernetes-validations rules (transition rules too,
// when an old object is given).
type crdAdmission struct {
	crd      apiextensionsv1.CustomResourceDefinition
	versions map[string]versionAdmission
}

type versionAdmission struct {
	structural *structuralschema.Structural
	schema     validation.SchemaValidator
	cel        *cel.Validator
}

func loadCRDAdmission(t *testing.T, file string) *crdAdmission {
	t.Helper()
	crd := readGeneratedCRD(t, file)
	out := &crdAdmission{crd: crd, versions: map[string]versionAdmission{}}
	for _, v := range crd.Spec.Versions {
		internal := &apiextensions.JSONSchemaProps{}
		if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(
			v.Schema.OpenAPIV3Schema, internal, nil); err != nil {
			t.Fatalf("convert %q schema: %v", v.Name, err)
		}
		structural, err := structuralschema.NewStructural(internal)
		if err != nil {
			t.Fatalf("build structural schema for %q: %v", v.Name, err)
		}
		schema, _, err := validation.NewSchemaValidator(internal)
		if err != nil {
			t.Fatalf("build validator for %q: %v", v.Name, err)
		}
		out.versions[v.Name] = versionAdmission{
			structural: structural,
			schema:     schema,
			cel:        cel.NewValidator(structural, true, celconfig.PerCallLimit),
		}
	}
	return out
}

// admit defaults obj (and old, as the API server does when reading the stored
// object) and returns every schema and CEL error. old is nil for a create.
func (a *crdAdmission) admit(version string, obj, old map[string]interface{}) field.ErrorList {
	va := a.versions[version]
	structuraldefaulting.Default(obj, va.structural)
	// A nil map in an interface is not a nil interface: pass old only when set, or
	// the CEL transition rules would run against an empty old object.
	var oldObj interface{}
	if old != nil {
		structuraldefaulting.Default(old, va.structural)
		oldObj = old
	}
	errs := validation.ValidateCustomResource(nil, obj, va.schema)
	celErrs, _ := va.cel.Validate(context.Background(), nil, va.structural, obj, oldObj, celconfig.RuntimeCELCostBudget)
	return append(errs, celErrs...)
}

func readGeneratedCRD(t *testing.T, file string) apiextensionsv1.CustomResourceDefinition {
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
	return crd
}

func objFromYAML(t *testing.T, doc string) map[string]interface{} {
	t.Helper()
	obj := map[string]interface{}{}
	if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return obj
}
