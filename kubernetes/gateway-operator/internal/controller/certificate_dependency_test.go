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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
)

func rawParams(s string) *runtime.RawExtension { return &runtime.RawExtension{Raw: []byte(s)} }

func TestRestAPICertificateRefs(t *testing.T) {
	spec := &apiv1.APIConfigData{
		Policies: []apiv1.Policy{
			{Name: "mtls-auth", Version: "v0", Params: rawParams(`{"accept":[{"ca":"partner-a"},{"ca":"partner-b","match":{"dnsSANs":["x"]}}]}`)},
			{Name: "basic-auth", Version: "v1", Params: rawParams(`{"accept":[{"ca":"not-a-certificate"}]}`)},
			{Name: "mtls-auth", Version: "v0"}, // accept omitted: inherits the pool, names nothing
		},
		Operations: []apiv1.Operation{{Policies: []apiv1.Policy{
			{Name: "mtls-auth", Version: "v0", Params: rawParams(`{"accept":[{"ca":"partner-a"},{"ca":"partner-c"}]}`)},
			{Name: "mtls-auth", Version: "v0", Params: rawParams(`not json`)},
		}}},
		UpstreamDefinitions: []apiv1.UpstreamDefinitionWithTLS{
			{TLS: &apiv1.UpstreamTLS{Identity: "gw-id", TrustedCAs: []string{"backend-ca", "partner-a"}}},
			{},
		},
	}
	require.Equal(t, []string{"backend-ca", "gw-id", "partner-a", "partner-b", "partner-c"}, restAPICertificateRefs(spec))
	require.Empty(t, restAPICertificateRefs(&apiv1.APIConfigData{}))
}

func TestAgentCertificateRefs(t *testing.T) {
	spec := &apiv1.AgentConfigData{
		A2A: apiv1.A2AConfig{OperationConfigs: apiv1.A2AOperationConfigs{
			Policies:   []apiv1.Policy{{Name: "mtls-auth", Version: "v0", Params: rawParams(`{"accept":[{"ca":"partner-a"}]}`)}},
			Operations: []apiv1.A2AOperationConfig{{Policies: []apiv1.Policy{{Name: "mtls-auth", Version: "v0", Params: rawParams(`{"accept":[{"ca":"partner-b"}]}`)}}}},
		}},
		UpstreamDefinitions: []apiv1.UpstreamDefinitionWithTLS{{TLS: &apiv1.UpstreamTLS{Identity: "gw-id"}}},
	}
	require.Equal(t, []string{"gw-id", "partner-a", "partner-b"}, agentCertificateRefs(spec))
}

func programmedCert(ns, name, id string, at time.Time) *apiv1.Certificate {
	return &apiv1.Certificate{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Status: apiv1.CertificateStatus{ResourceStatus: apiv1.ResourceStatus{Id: id, Conditions: []metav1.Condition{{
			Type: apiv1.ConditionProgrammed, Status: metav1.ConditionTrue, Reason: apiv1.ReasonProgrammed,
			LastTransitionTime: metav1.NewTime(at),
		}}}},
	}
}

// TestCertificatesChangedSinceFailure covers the decision behind the retry: a deploy
// observed while a named certificate was missing is retried once it is uploaded, and
// not again while nothing changes.
func TestCertificatesChangedSinceFailure(t *testing.T) {
	ctx := context.Background()
	names := []string{"partner-a", "race-ca"}
	failedAt := metav1.NewTime(time.Now().Add(-time.Minute))

	before := certTestClient(t, programmedCert("apps", "partner-a", "id-a", failedAt.Add(-time.Hour)))
	observed := observeCertificates(ctx, before, names)
	require.True(t, observed.Recorded)
	require.Equal(t, "partner-a=apps/id-a,race-ca=", observed.Fingerprint)
	require.False(t, certificatesChangedSinceFailure(ctx, before, names, observed, &failedAt), "nothing changed")

	after := certTestClient(t,
		programmedCert("apps", "partner-a", "id-a", failedAt.Add(-time.Hour)),
		programmedCert("apps", "race-ca", "id-race", time.Now()))
	require.True(t, certificatesChangedSinceFailure(ctx, after, names, observed, &failedAt), "race-ca was uploaded")

	pending := &apiv1.Certificate{ObjectMeta: metav1.ObjectMeta{Name: "race-ca", Namespace: "apps"}}
	notYet := certTestClient(t, programmedCert("apps", "partner-a", "id-a", failedAt.Add(-time.Hour)), pending)
	require.False(t, certificatesChangedSinceFailure(ctx, notYet, names, observed, &failedAt), "a Certificate that is not Programmed does not count")

	// No observation (after an operator restart): a named Certificate that became
	// Programmed after the failure counts, one programmed before it does not.
	require.True(t, certificatesChangedSinceFailure(ctx, after, names, certificateObservation{}, &failedAt))
	require.False(t, certificatesChangedSinceFailure(ctx, before, names, certificateObservation{}, &failedAt))
	require.False(t, certificatesChangedSinceFailure(ctx, after, nil, observed, &failedAt), "names nothing")
}

func TestEnqueueRestApisForCertificate(t *testing.T) {
	failed := func(name, ca string, reason string) *apiv1.RestApi {
		return &apiv1.RestApi{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", Generation: 1},
			Spec: apiv1.APIConfigData{Policies: []apiv1.Policy{
				{Name: "mtls-auth", Version: "v0", Params: rawParams(`{"accept":[{"ca":"` + ca + `"}]}`)},
			}},
			Status: apiv1.RestApiStatus{Conditions: []metav1.Condition{{
				Type: apiv1.APIConditionProgrammed, Status: metav1.ConditionFalse, Reason: reason, ObservedGeneration: 1,
			}}},
		}
	}
	healthy := failed("healthy", "race-ca", apiv1.APIProgrammedReasonProgrammed)
	healthy.Status.Conditions[0].Status = metav1.ConditionTrue
	c := certTestClient(t,
		failed("rejected", "race-ca", apiv1.APIProgrammedReasonInvalid),
		failed("failed", "race-ca", apiv1.APIProgrammedReasonDeploymentFailed),
		failed("other-cert", "partner-b", apiv1.APIProgrammedReasonInvalid),
		healthy,
	)
	reqs := enqueueRestApisForCertificate(c)(context.Background(), &apiv1.Certificate{ObjectMeta: metav1.ObjectMeta{Name: "race-ca", Namespace: "certs"}})
	var got []string
	for _, r := range reqs {
		got = append(got, r.Name)
	}
	require.ElementsMatch(t, []string{"rejected", "failed"}, got, "only failed RestApis that name the certificate, from any namespace")
}
