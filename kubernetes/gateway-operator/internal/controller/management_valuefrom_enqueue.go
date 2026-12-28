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
	"strings"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func enqueueLlmProvidersForSecret(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		sec, ok := obj.(*corev1.Secret)
		if !ok {
			return nil
		}
		list := &apiv1.LlmProviderList{}
		if err := c.List(ctx, list, client.InNamespace(sec.Namespace)); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for i := range list.Items {
			cr := &list.Items[i]
			if llmProviderReferencesSecret(cr, sec.Name) {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}})
			}
		}
		return reqs
	}
}

func enqueueLlmProvidersForConfigMap(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		cm, ok := obj.(*corev1.ConfigMap)
		if !ok {
			return nil
		}
		list := &apiv1.LlmProviderList{}
		if err := c.List(ctx, list); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for i := range list.Items {
			cr := &list.Items[i]
			if llmProviderReferencesValueFromKind(cr, configMapKeyRefKey, cm.Namespace, cm.Name) {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}})
			}
		}
		return reqs
	}
}

func enqueueMcpsForSecret(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		sec, ok := obj.(*corev1.Secret)
		if !ok {
			return nil
		}
		list := &apiv1.McpList{}
		if err := c.List(ctx, list); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for i := range list.Items {
			cr := &list.Items[i]
			if mcpReferencesSecret(cr, sec.Namespace, sec.Name) {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}})
			}
		}
		return reqs
	}
}

func enqueueMcpsForConfigMap(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		cm, ok := obj.(*corev1.ConfigMap)
		if !ok {
			return nil
		}
		list := &apiv1.McpList{}
		if err := c.List(ctx, list); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for i := range list.Items {
			cr := &list.Items[i]
			if mcpReferencesValueFromKind(cr, configMapKeyRefKey, cm.Namespace, cm.Name) {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}})
			}
		}
		return reqs
	}
}

func enqueueAgentsForSecret(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		sec, ok := obj.(*corev1.Secret)
		if !ok {
			return nil
		}
		list := &apiv1.AgentList{}
		if err := c.List(ctx, list); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for i := range list.Items {
			cr := &list.Items[i]
			if agentReferencesSecret(cr, sec.Namespace, sec.Name) {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}})
			}
		}
		return reqs
	}
}

func enqueueAgentsForConfigMap(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		cm, ok := obj.(*corev1.ConfigMap)
		if !ok {
			return nil
		}
		list := &apiv1.AgentList{}
		if err := c.List(ctx, list); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for i := range list.Items {
			cr := &list.Items[i]
			if agentReferencesValueFromKind(cr, configMapKeyRefKey, cm.Namespace, cm.Name) {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}})
			}
		}
		return reqs
	}
}

func enqueueLlmProxiesForSecret(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		sec, ok := obj.(*corev1.Secret)
		if !ok {
			return nil
		}
		list := &apiv1.LlmProxyList{}
		if err := c.List(ctx, list); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for i := range list.Items {
			cr := &list.Items[i]
			if llmProxyReferencesSecret(cr, sec.Namespace, sec.Name) {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}})
			}
		}
		return reqs
	}
}

func enqueueLlmProxiesForConfigMap(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		cm, ok := obj.(*corev1.ConfigMap)
		if !ok {
			return nil
		}
		list := &apiv1.LlmProxyList{}
		if err := c.List(ctx, list); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for i := range list.Items {
			cr := &list.Items[i]
			if llmProxyReferencesValueFromKind(cr, configMapKeyRefKey, cm.Namespace, cm.Name) {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}})
			}
		}
		return reqs
	}
}

func llmProviderReferencesSecret(cr *apiv1.LlmProvider, secretName string) bool {
	if cr.Spec.Upstream.Auth != nil && cr.Spec.Upstream.Auth.Value.ValueFrom != nil {
		if strings.TrimSpace(cr.Spec.Upstream.Auth.Value.ValueFrom.Name) == secretName {
			return true
		}
	}
	// valueFrom.secretKeyRef inside policy params can optionally set a namespace, so
	// a Secret event in this namespace can still be referenced explicitly.
	return llmProviderReferencesValueFromKind(cr, secretKeyRefKey, cr.Namespace, secretName)
}

func llmProviderReferencesValueFromKind(cr *apiv1.LlmProvider, kind, targetNS, targetName string) bool {
	defaultNS := cr.Namespace
	for i := range cr.Spec.Policies {
		pol := &cr.Spec.Policies[i]
		for j := range pol.Paths {
			if pol.Paths[j].Params == nil || len(pol.Paths[j].Params.Raw) == 0 {
				continue
			}
			var root interface{}
			if err := json.Unmarshal(pol.Paths[j].Params.Raw, &root); err != nil {
				continue
			}
			if jsonTreeReferencesValueFrom(root, kind, targetNS, targetName, defaultNS) {
				return true
			}
		}
	}
	return false
}

func mcpReferencesSecret(cr *apiv1.Mcp, secretNS, secretName string) bool {
	if cr.Spec.Upstream.Auth != nil && cr.Spec.Upstream.Auth.Value.ValueFrom != nil {
		if cr.Namespace == secretNS && strings.TrimSpace(cr.Spec.Upstream.Auth.Value.ValueFrom.Name) == secretName {
			return true
		}
	}
	return mcpReferencesValueFromKind(cr, secretKeyRefKey, secretNS, secretName)
}

func mcpReferencesValueFromKind(cr *apiv1.Mcp, kind, targetNS, targetName string) bool {
	defaultNS := cr.Namespace
	for i := range cr.Spec.Policies {
		p := &cr.Spec.Policies[i]
		if p.Params == nil || len(p.Params.Raw) == 0 {
			continue
		}
		var root interface{}
		if err := json.Unmarshal(p.Params.Raw, &root); err != nil {
			continue
		}
		if jsonTreeReferencesValueFrom(root, kind, targetNS, targetName, defaultNS) {
			return true
		}
	}
	return false
}

func agentReferencesSecret(cr *apiv1.Agent, secretNS, secretName string) bool {
	auth := cr.Spec.Upstream.Auth
	if auth != nil && auth.Value != nil && auth.Value.ValueFrom != nil {
		if cr.Namespace == secretNS && strings.TrimSpace(auth.Value.ValueFrom.Name) == secretName {
			return true
		}
	}
	return agentReferencesValueFromKind(cr, secretKeyRefKey, secretNS, secretName)
}

func agentReferencesValueFromKind(cr *apiv1.Agent, kind, targetNS, targetName string) bool {
	defaultNS := cr.Namespace
	for _, ref := range agentPolicyRefs(&cr.Spec) {
		p := ref.Policy
		if p.Params == nil || len(p.Params.Raw) == 0 {
			continue
		}
		var root interface{}
		if err := json.Unmarshal(p.Params.Raw, &root); err != nil {
			continue
		}
		if jsonTreeReferencesValueFrom(root, kind, targetNS, targetName, defaultNS) {
			return true
		}
	}
	return false
}

func llmProxyReferencesSecret(cr *apiv1.LlmProxy, secretNS, secretName string) bool {
	if cr.Spec.Provider.Auth != nil && cr.Spec.Provider.Auth.Value.ValueFrom != nil {
		if cr.Namespace == secretNS && strings.TrimSpace(cr.Spec.Provider.Auth.Value.ValueFrom.Name) == secretName {
			return true
		}
	}
	for i := range cr.Spec.AdditionalProviders {
		auth := cr.Spec.AdditionalProviders[i].Auth
		if auth != nil && auth.Value.ValueFrom != nil {
			if cr.Namespace == secretNS && strings.TrimSpace(auth.Value.ValueFrom.Name) == secretName {
				return true
			}
		}
	}
	return llmProxyReferencesValueFromKind(cr, secretKeyRefKey, secretNS, secretName)
}

func llmProxyReferencesValueFromKind(cr *apiv1.LlmProxy, kind, targetNS, targetName string) bool {
	defaultNS := cr.Namespace
	for i := range cr.Spec.Policies {
		pol := &cr.Spec.Policies[i]
		for j := range pol.Paths {
			if pol.Paths[j].Params == nil || len(pol.Paths[j].Params.Raw) == 0 {
				continue
			}
			var root interface{}
			if err := json.Unmarshal(pol.Paths[j].Params.Raw, &root); err != nil {
				continue
			}
			if jsonTreeReferencesValueFrom(root, kind, targetNS, targetName, defaultNS) {
				return true
			}
		}
	}
	return false
}

// enqueueReferencingObjects returns a mapper for a Secret or ConfigMap watch: it
// lists every object of template's kind and enqueues those references reports
// as reading the mutated object.
func enqueueReferencingObjects(c client.Client, template client.ObjectList, references func(cr client.Object, targetNS, targetName string) bool) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		list := newObjectListSameType(template)
		if list == nil {
			return nil
		}
		if err := c.List(ctx, list); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for _, cr := range extractItems(list) {
			if references(cr, obj.GetNamespace(), obj.GetName()) {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: cr.GetNamespace(), Name: cr.GetName()}})
			}
		}
		return reqs
	}
}

func enqueueModelsForSecret(c client.Client) handlerMapFunc {
	return enqueueReferencingObjects(c, &apiv1.ModelList{}, func(cr client.Object, ns, name string) bool {
		return modelReferencesSecret(cr.(*apiv1.Model), ns, name)
	})
}

func enqueueModelsForConfigMap(c client.Client) handlerMapFunc {
	return enqueueReferencingObjects(c, &apiv1.ModelList{}, func(cr client.Object, ns, name string) bool {
		m := cr.(*apiv1.Model)
		return paramsRefsReferenceValueFromKind(modelParamsRefs(&m.Spec), configMapKeyRefKey, m.Namespace, ns, name)
	})
}

func enqueueModelEndpointsForSecret(c client.Client) handlerMapFunc {
	return enqueueReferencingObjects(c, &apiv1.ModelEndpointList{}, func(cr client.Object, ns, name string) bool {
		e := cr.(*apiv1.ModelEndpoint)
		return paramsRefsReferenceValueFromKind(modelEndpointParamsRefs(&e.Spec), secretKeyRefKey, e.Namespace, ns, name)
	})
}

func enqueueModelEndpointsForConfigMap(c client.Client) handlerMapFunc {
	return enqueueReferencingObjects(c, &apiv1.ModelEndpointList{}, func(cr client.Object, ns, name string) bool {
		e := cr.(*apiv1.ModelEndpoint)
		return paramsRefsReferenceValueFromKind(modelEndpointParamsRefs(&e.Spec), configMapKeyRefKey, e.Namespace, ns, name)
	})
}

// modelReferencesSecret reports whether a Model reads the Secret: through a
// target's auth credential or a valueFrom in any params object.
func modelReferencesSecret(cr *apiv1.Model, secretNS, secretName string) bool {
	if cr.Namespace == secretNS {
		for i := range cr.Spec.Targets {
			auth := cr.Spec.Targets[i].Auth
			if auth != nil && auth.Value.ValueFrom != nil && strings.TrimSpace(auth.Value.ValueFrom.Name) == secretName {
				return true
			}
		}
	}
	return paramsRefsReferenceValueFromKind(modelParamsRefs(&cr.Spec), secretKeyRefKey, cr.Namespace, secretNS, secretName)
}
