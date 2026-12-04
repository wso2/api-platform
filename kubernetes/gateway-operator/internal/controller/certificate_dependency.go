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

// A RestApi or Agent names gateway certificates by their gateway name (a Certificate
// CR's metadata.name): mtls-auth accept[].ca and upstreamDefinitions[].tls. When it
// reaches the gateway before such a certificate is uploaded, the gateway rejects the
// deploy and the operator does not retry it on its own. The helpers here let the
// reconcilers retry that failure once a named Certificate is uploaded or replaced.

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
)

const mtlsAuthPolicyName = "mtls-auth"

// certificateObservation is the state of the certificates a resource names, taken
// when a deployment attempt calls the gateway.
type certificateObservation struct {
	// Recorded is false until an attempt has been observed.
	Recorded bool
	// Fingerprint lists each named certificate with the status.id of every
	// Programmed Certificate CR of that name.
	Fingerprint string
}

// certificateDependent is implemented by adapters whose resource names gateway
// certificates.
type certificateDependent interface {
	certificateRefs(obj client.Object) []string
}

// restAPICertificateRefs returns the certificate names a RestApi spec uses.
func restAPICertificateRefs(spec *apiv1.APIConfigData) []string {
	refs := map[string]struct{}{}
	addMTLSAuthCARefs(refs, spec.Policies)
	for i := range spec.Operations {
		addMTLSAuthCARefs(refs, spec.Operations[i].Policies)
	}
	for i := range spec.UpstreamDefinitions {
		addUpstreamTLSRefs(refs, spec.UpstreamDefinitions[i].TLS)
	}
	return sortedKeys(refs)
}

// agentCertificateRefs returns the certificate names an Agent spec uses.
func agentCertificateRefs(spec *apiv1.AgentConfigData) []string {
	refs := map[string]struct{}{}
	addMTLSAuthCARefs(refs, spec.A2A.OperationConfigs.Policies)
	for i := range spec.A2A.OperationConfigs.Operations {
		addMTLSAuthCARefs(refs, spec.A2A.OperationConfigs.Operations[i].Policies)
	}
	for i := range spec.UpstreamDefinitions {
		addUpstreamTLSRefs(refs, spec.UpstreamDefinitions[i].TLS)
	}
	return sortedKeys(refs)
}

func addMTLSAuthCARefs(refs map[string]struct{}, policies []apiv1.Policy) {
	for i := range policies {
		p := policies[i]
		if p.Name != mtlsAuthPolicyName || p.Params == nil || len(p.Params.Raw) == 0 {
			continue
		}
		var params struct {
			Accept []struct {
				CA string `json:"ca"`
			} `json:"accept"`
		}
		if err := json.Unmarshal(p.Params.Raw, &params); err != nil {
			continue
		}
		for _, a := range params.Accept {
			if ca := strings.TrimSpace(a.CA); ca != "" {
				refs[ca] = struct{}{}
			}
		}
	}
}

func addUpstreamTLSRefs(refs map[string]struct{}, tls *apiv1.UpstreamTLS) {
	if tls == nil {
		return
	}
	if tls.Identity != "" {
		refs[tls.Identity] = struct{}{}
	}
	for _, ca := range tls.TrustedCAs {
		if ca != "" {
			refs[ca] = struct{}{}
		}
	}
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// observeCertificates fingerprints the Certificate CRs carrying the given names. Names
// are gateway-wide, so CRs in every watched namespace count.
func observeCertificates(ctx context.Context, c client.Client, names []string) certificateObservation {
	if len(names) == 0 {
		return certificateObservation{Recorded: true}
	}
	var list apiv1.CertificateList
	if err := c.List(ctx, &list); err != nil {
		return certificateObservation{}
	}
	ids := map[string][]string{}
	for _, n := range names {
		ids[n] = nil
	}
	for i := range list.Items {
		cert := &list.Items[i]
		if _, ok := ids[cert.Name]; !ok || cert.Status.Id == "" {
			continue
		}
		if cond := meta.FindStatusCondition(cert.Status.Conditions, apiv1.ConditionProgrammed); cond == nil || cond.Status != metav1.ConditionTrue {
			continue
		}
		ids[cert.Name] = append(ids[cert.Name], cert.Namespace+"/"+cert.Status.Id)
	}
	parts := make([]string, 0, len(names))
	for _, n := range names {
		sort.Strings(ids[n])
		parts = append(parts, n+"="+strings.Join(ids[n], "+"))
	}
	return certificateObservation{Recorded: true, Fingerprint: strings.Join(parts, ",")}
}

// certificatesChangedSinceFailure reports whether a certificate the resource names was
// uploaded or replaced after its failed deployment. With an observation from that
// attempt it compares fingerprints; without one (for example after an operator
// restart) it falls back to a named Certificate becoming Programmed after failedAt.
func certificatesChangedSinceFailure(ctx context.Context, c client.Client, names []string, observed certificateObservation, failedAt *metav1.Time) bool {
	if len(names) == 0 {
		return false
	}
	if observed.Recorded {
		now := observeCertificates(ctx, c, names)
		return now.Recorded && now.Fingerprint != observed.Fingerprint
	}
	if failedAt == nil {
		return false
	}
	var list apiv1.CertificateList
	if err := c.List(ctx, &list); err != nil {
		return false
	}
	for i := range list.Items {
		cert := &list.Items[i]
		if !containsString(names, cert.Name) {
			continue
		}
		cond := meta.FindStatusCondition(cert.Status.Conditions, apiv1.ConditionProgrammed)
		if cond != nil && cond.Status == metav1.ConditionTrue && cond.LastTransitionTime.After(failedAt.Time) {
			return true
		}
	}
	return false
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// deployRejectedAt reports whether conds hold a terminal deployment failure
// (rejected or failed) at generation: the state a certificate upload may resolve.
func deployRejectedAt(conds []metav1.Condition, generation int64) bool {
	cond := meta.FindStatusCondition(conds, apiv1.ConditionProgrammed)
	return cond != nil && cond.Status == metav1.ConditionFalse && cond.ObservedGeneration == generation &&
		(cond.Reason == apiv1.ReasonInvalid || cond.Reason == apiv1.ReasonDeploymentFailed)
}

// enqueueRestApisForCertificate maps a Certificate event to the RestApis whose
// deployment failed and that name the certificate.
func enqueueRestApisForCertificate(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		cert, ok := obj.(*apiv1.Certificate)
		if !ok {
			return nil
		}
		var list apiv1.RestApiList
		if err := c.List(ctx, &list); err != nil {
			return nil
		}
		var out []reconcile.Request
		for i := range list.Items {
			api := &list.Items[i]
			if deployRejectedAt(api.Status.Conditions, api.Generation) && containsString(restAPICertificateRefs(&api.Spec), cert.Name) {
				out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: api.Namespace, Name: api.Name}})
			}
		}
		return out
	}
}

// enqueueAgentsForCertificate maps a Certificate event to the Agents whose deployment
// failed and that name the certificate.
func enqueueAgentsForCertificate(c client.Client) handlerMapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		cert, ok := obj.(*apiv1.Certificate)
		if !ok {
			return nil
		}
		var list apiv1.AgentList
		if err := c.List(ctx, &list); err != nil {
			return nil
		}
		var out []reconcile.Request
		for i := range list.Items {
			agent := &list.Items[i]
			if deployRejectedAt(agent.Status.Conditions, agent.Generation) && containsString(agentCertificateRefs(&agent.Spec), cert.Name) {
				out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: agent.Namespace, Name: agent.Name}})
			}
		}
		return out
	}
}
