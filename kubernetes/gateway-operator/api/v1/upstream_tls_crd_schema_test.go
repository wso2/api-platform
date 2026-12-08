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
	"strings"
	"testing"
)

// A RestApi whose upstream definition presents a gateway identity and trusts one
// upstream CA, the same shape as the management API's upstreamDefinitions[].tls.
const restAPIWithUpstreamTLS = `
apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: billing-api
spec:
  displayName: billing-api
  version: v1.0
  context: /billing
  upstreamDefinitions:
    - name: billing-backend
      upstreams:
        - url: https://billing.internal:8443
      tls:
        identity: gateway-billing
        trustedCAs: [backend-ca]
        verifyHostName: false
  upstream:
    main:
      ref: billing-backend
  operations:
    - method: GET
      path: /invoices
`

func upstreamTLS(obj map[string]interface{}) map[string]interface{} {
	defs := spec(obj)["upstreamDefinitions"].([]interface{})
	return defs[0].(map[string]interface{})["tls"].(map[string]interface{})
}

func TestRestApiCRDAcceptsUpstreamTLS(t *testing.T) {
	adm := loadCRDAdmission(t, "gateway.api-platform.wso2.com_restapis.yaml")
	cases := map[string]func(map[string]interface{}){
		"identity, trustedCAs and verifyHostName": nil,
		"identity only": func(o map[string]interface{}) {
			delete(upstreamTLS(o), "trustedCAs")
			delete(upstreamTLS(o), "verifyHostName")
		},
		"trustedCAs only": func(o map[string]interface{}) { delete(upstreamTLS(o), "identity") },
		"empty tls block": func(o map[string]interface{}) {
			spec(o)["upstreamDefinitions"].([]interface{})[0].(map[string]interface{})["tls"] = map[string]interface{}{}
		},
	}
	for name, mutate := range cases {
		for version := range adm.versions {
			t.Run(name+"/"+version, func(t *testing.T) {
				obj := objFromYAML(t, restAPIWithUpstreamTLS)
				if mutate != nil {
					mutate(obj)
				}
				if errs := adm.admit(version, obj, nil); len(errs) > 0 {
					t.Fatalf("rejected: %v", errs.ToAggregate())
				}
			})
		}
	}
}

func TestRestApiCRDRejectsInvalidUpstreamTLS(t *testing.T) {
	adm := loadCRDAdmission(t, "gateway.api-platform.wso2.com_restapis.yaml")
	cases := map[string]struct {
		mutate  func(map[string]interface{})
		wantErr string
	}{
		"empty trustedCAs list": {
			mutate:  func(o map[string]interface{}) { upstreamTLS(o)["trustedCAs"] = []interface{}{} },
			wantErr: "trustedCAs",
		},
		"certificate name with a space": {
			mutate:  func(o map[string]interface{}) { upstreamTLS(o)["trustedCAs"] = []interface{}{"backend ca"} },
			wantErr: "trustedCAs",
		},
		"empty identity": {
			mutate:  func(o map[string]interface{}) { upstreamTLS(o)["identity"] = "" },
			wantErr: "identity",
		},
		"identity longer than the gateway allows": {
			mutate:  func(o map[string]interface{}) { upstreamTLS(o)["identity"] = strings.Repeat("a", 101) },
			wantErr: "identity",
		},
		"verifyHostName not a boolean": {
			mutate:  func(o map[string]interface{}) { upstreamTLS(o)["verifyHostName"] = "no" },
			wantErr: "verifyHostName",
		},
	}
	for name, tc := range cases {
		for version := range adm.versions {
			t.Run(name+"/"+version, func(t *testing.T) {
				obj := objFromYAML(t, restAPIWithUpstreamTLS)
				tc.mutate(obj)
				errs := adm.admit(version, obj, nil)
				if len(errs) == 0 || !strings.Contains(errs.ToAggregate().Error(), tc.wantErr) {
					t.Fatalf("got %v, want an error containing %q", errs.ToAggregate(), tc.wantErr)
				}
			})
		}
	}
}

func TestAgentCRDAcceptsUpstreamTLS(t *testing.T) {
	adm := loadCRDAdmission(t, "gateway.api-platform.wso2.com_agents.yaml")
	obj := objFromYAML(t, agentWorkedExample)
	s := spec(obj)
	s["upstream"] = map[string]interface{}{"ref": "weather-pool"}
	s["upstreamDefinitions"] = []interface{}{map[string]interface{}{
		"name":      "weather-pool",
		"upstreams": []interface{}{map[string]interface{}{"url": "https://weather-pool.internal"}},
		"tls":       map[string]interface{}{"identity": "gateway-weather", "trustedCAs": []interface{}{"weather-ca"}},
	}}
	for version := range adm.versions {
		if errs := adm.admit(version, obj, nil); len(errs) > 0 {
			t.Errorf("%s rejected an upstream definition with tls: %v", version, errs.ToAggregate())
		}
	}
}

// TestUpstreamTLSOnlyOnKindsTheGatewayApplies keeps tls off the LLM provider and
// MCP upstream definitions: the gateway validates and protects upstream tls
// certificate references only for RestApi and Agent.
func TestUpstreamTLSOnlyOnKindsTheGatewayApplies(t *testing.T) {
	for file, want := range map[string]bool{
		"gateway.api-platform.wso2.com_restapis.yaml":     true,
		"gateway.api-platform.wso2.com_agents.yaml":       true,
		"gateway.api-platform.wso2.com_llmproviders.yaml": false,
		"gateway.api-platform.wso2.com_mcps.yaml":         false,
	} {
		crd := readGeneratedCRD(t, file)
		for _, v := range crd.Spec.Versions {
			defs := v.Schema.OpenAPIV3Schema.Properties["spec"].Properties["upstreamDefinitions"]
			if defs.Items == nil || defs.Items.Schema == nil {
				t.Fatalf("%s %s has no upstreamDefinitions items schema", file, v.Name)
			}
			if _, got := defs.Items.Schema.Properties["tls"]; got != want {
				t.Errorf("%s %s: upstreamDefinitions[].tls present = %v, want %v", file, v.Name, got, want)
			}
		}
	}
}
