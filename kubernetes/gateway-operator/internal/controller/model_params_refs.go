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
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
)

// paramsRef is one free-form params object embedded in a Model or
// ModelEndpoint spec, with the policy it configures and a scope label used in
// error messages.
type paramsRef struct {
	// Scope names the spec location, e.g. "policies[0]".
	Scope string
	// Policy is the name of the policy, routing policy or transformer.
	Policy string
	// Params points into the caller's spec so a resolver can rewrite it in place.
	Params *runtime.RawExtension
}

// modelParamsRefs returns every params object in a Model spec: its policies,
// its fault policies and its routing policy. valueFrom resolution at deploy
// time, the external-dependency fingerprint and the Secret/ConfigMap watch
// predicates all go through this one function, so a params field added later
// cannot be wired into some of them and missed by the rest.
func modelParamsRefs(spec *apiv1.ModelConfigData) []paramsRef {
	if spec == nil {
		return nil
	}
	var refs []paramsRef
	refs = appendPolicyParamsRefs(refs, "policies", spec.Policies)
	refs = appendPolicyParamsRefs(refs, "faultPolicies", spec.FaultPolicies)
	if spec.Routing != nil && spec.Routing.Params != nil {
		refs = append(refs, paramsRef{Scope: "routing", Policy: spec.Routing.Policy.Name, Params: spec.Routing.Params})
	}
	return refs
}

// modelEndpointParamsRefs returns every params object in a ModelEndpoint spec:
// its policies, its fault policies and its transformers.
func modelEndpointParamsRefs(spec *apiv1.ModelEndpointConfigData) []paramsRef {
	if spec == nil {
		return nil
	}
	var refs []paramsRef
	if spec.Policies != nil {
		refs = appendPolicyParamsRefs(refs, "policies", *spec.Policies)
	}
	refs = appendPolicyParamsRefs(refs, "faultPolicies", spec.FaultPolicies)
	for i := range spec.Transformers {
		if spec.Transformers[i].Params == nil {
			continue
		}
		refs = append(refs, paramsRef{
			Scope:  fmt.Sprintf("transformers[%d]", i),
			Policy: spec.Transformers[i].Type,
			Params: spec.Transformers[i].Params,
		})
	}
	return refs
}

func appendPolicyParamsRefs(refs []paramsRef, field string, policies []apiv1.Policy) []paramsRef {
	for i := range policies {
		if policies[i].Params == nil {
			continue
		}
		refs = append(refs, paramsRef{
			Scope:  fmt.Sprintf("%s[%d]", field, i),
			Policy: policies[i].Name,
			Params: policies[i].Params,
		})
	}
	return refs
}

// resolveParamsRefsValueFrom replaces every valueFrom in refs with the value it
// names. refs must point into a copy of the spec: the resolved plaintext goes to
// the gateway payload only, never back onto the CR.
func resolveParamsRefsValueFrom(ctx context.Context, c client.Client, namespace string, refs []paramsRef) error {
	for _, ref := range refs {
		if err := resolveRawExtensionValueFrom(ctx, c, namespace, ref.Params, ref.Policy, ref.Scope); err != nil {
			return err
		}
	}
	return nil
}

// paramsRefsReferenceValueFromKind reports whether any params object in refs
// reads a valueFrom of kind (Secret or ConfigMap) named targetName.
func paramsRefsReferenceValueFromKind(refs []paramsRef, kind, defaultNS, targetNS, targetName string) bool {
	for _, ref := range refs {
		if len(ref.Params.Raw) == 0 {
			continue
		}
		var root interface{}
		if err := json.Unmarshal(ref.Params.Raw, &root); err != nil {
			continue
		}
		if jsonTreeReferencesValueFrom(root, kind, targetNS, targetName, defaultNS) {
			return true
		}
	}
	return false
}
