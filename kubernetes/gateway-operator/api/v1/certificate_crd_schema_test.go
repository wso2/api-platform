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

const certificatesCRDFile = "gateway.api-platform.wso2.com_certificates.yaml"

// A Certificate CR as it was written before usage, role, match and privateKey
// existed. Existing CRs must keep being accepted, and default to usage upstream.
const legacyUpstreamCertificate = `
apiVersion: gateway.api-platform.wso2.com/v1
kind: Certificate
metadata:
  name: backend-ca
spec:
  displayName: Billing Backend Root CA
  certificate:
    valueFrom: {name: backend-ca-pem, key: ca.crt}
`

const downstreamCertificate = `
apiVersion: gateway.api-platform.wso2.com/v1
kind: Certificate
metadata:
  name: partner-ca
spec:
  displayName: Partner client CA
  usage: downstream
  certificate:
    valueFrom: {name: partner-ca, key: ca.crt}
`

const downstreamRelayCertificate = `
apiVersion: gateway.api-platform.wso2.com/v1
kind: Certificate
metadata:
  name: partner-lb-ca
spec:
  displayName: Partner load balancer CA
  usage: downstream
  role: relay
  match:
    dnsSANs: [lb.partner.example]
    uriSANs: ["urn:partner:edge-lb"]
  certificate:
    valueFrom: {name: partner-lb-ca, key: ca.crt}
`

const identityCertificate = `
apiVersion: gateway.api-platform.wso2.com/v1
kind: Certificate
metadata:
  name: gateway-billing
spec:
  displayName: Gateway identity for billing
  usage: identity
  certificate:
    valueFrom: {name: gateway-billing-tls, key: tls.crt}
  privateKey:
    valueFrom: {name: gateway-billing-tls, key: tls.key}
`

func spec(obj map[string]interface{}) map[string]interface{} {
	return obj["spec"].(map[string]interface{})
}

func TestCertificateCRDAcceptsEachUsage(t *testing.T) {
	adm := loadCRDAdmission(t, certificatesCRDFile)
	cases := map[string]struct {
		doc    string
		mutate func(map[string]interface{})
	}{
		"legacy upstream without usage": {doc: legacyUpstreamCertificate},
		"explicit upstream":             {doc: legacyUpstreamCertificate, mutate: func(s map[string]interface{}) { s["usage"] = "upstream" }},
		"inline upstream certificate": {doc: legacyUpstreamCertificate, mutate: func(s map[string]interface{}) {
			s["certificate"] = map[string]interface{}{"value": "-----BEGIN CERTIFICATE-----"}
		}},
		"downstream without role":        {doc: downstreamCertificate},
		"downstream client":              {doc: downstreamCertificate, mutate: func(s map[string]interface{}) { s["role"] = "client" }},
		"downstream relay with match":    {doc: downstreamRelayCertificate},
		"downstream relay without match": {doc: downstreamRelayCertificate, mutate: func(s map[string]interface{}) { delete(s, "match") }},
		"identity":                       {doc: identityCertificate},
		"identity with role default":     {doc: identityCertificate, mutate: func(s map[string]interface{}) { s["role"] = "default" }},
	}
	for name, tc := range cases {
		for version := range adm.versions {
			t.Run(name+"/"+version, func(t *testing.T) {
				obj := objFromYAML(t, tc.doc)
				if tc.mutate != nil {
					tc.mutate(spec(obj))
				}
				if errs := adm.admit(version, obj, nil); len(errs) > 0 {
					t.Fatalf("rejected: %v", errs.ToAggregate())
				}
			})
		}
	}
}

func TestCertificateCRDDefaultsUsageToUpstream(t *testing.T) {
	adm := loadCRDAdmission(t, certificatesCRDFile)
	for version := range adm.versions {
		obj := objFromYAML(t, legacyUpstreamCertificate)
		if errs := adm.admit(version, obj, nil); len(errs) > 0 {
			t.Fatalf("%s rejected: %v", version, errs.ToAggregate())
		}
		if got := spec(obj)["usage"]; got != "upstream" {
			t.Errorf("%s: usage defaulted to %v, want upstream", version, got)
		}
		if _, ok := spec(obj)["role"]; ok {
			t.Errorf("%s: role must have no default", version)
		}
	}
}

func TestCertificateCRDRejectsInvalidSpecs(t *testing.T) {
	adm := loadCRDAdmission(t, certificatesCRDFile)
	cases := map[string]struct {
		doc     string
		mutate  func(obj map[string]interface{})
		wantErr string
	}{
		"identity without privateKey": {
			doc:     identityCertificate,
			mutate:  func(o map[string]interface{}) { delete(spec(o), "privateKey") },
			wantErr: "privateKey is required for usage identity and not allowed for any other usage",
		},
		"upstream with privateKey": {
			doc: legacyUpstreamCertificate,
			mutate: func(o map[string]interface{}) {
				spec(o)["privateKey"] = map[string]interface{}{"valueFrom": map[string]interface{}{"name": "s", "key": "tls.key"}}
			},
			wantErr: "privateKey is required for usage identity and not allowed for any other usage",
		},
		"downstream with privateKey": {
			doc: downstreamRelayCertificate,
			mutate: func(o map[string]interface{}) {
				spec(o)["privateKey"] = map[string]interface{}{"valueFrom": map[string]interface{}{"name": "s", "key": "tls.key"}}
			},
			wantErr: "privateKey is required for usage identity and not allowed for any other usage",
		},
		"inline privateKey": {
			doc: identityCertificate,
			mutate: func(o map[string]interface{}) {
				spec(o)["privateKey"] = map[string]interface{}{"value": "-----BEGIN PRIVATE KEY-----"}
			},
			wantErr: "privateKey must come from a Secret (valueFrom); an inline value is not allowed",
		},
		"optional privateKey Secret": {
			doc: identityCertificate,
			mutate: func(o map[string]interface{}) {
				spec(o)["privateKey"].(map[string]interface{})["valueFrom"].(map[string]interface{})["optional"] = true
			},
			wantErr: "privateKey.valueFrom.optional must not be true",
		},
		"unknown usage": {
			doc:     legacyUpstreamCertificate,
			mutate:  func(o map[string]interface{}) { spec(o)["usage"] = "ca" },
			wantErr: "usage",
		},
		"role client with usage upstream": {
			doc:     legacyUpstreamCertificate,
			mutate:  func(o map[string]interface{}) { spec(o)["role"] = "client" },
			wantErr: "role client and relay apply only to usage downstream",
		},
		"role relay with usage identity": {
			doc:     identityCertificate,
			mutate:  func(o map[string]interface{}) { spec(o)["role"] = "relay" },
			wantErr: "role client and relay apply only to usage downstream",
		},
		"role default with usage downstream": {
			doc:     downstreamRelayCertificate,
			mutate:  func(o map[string]interface{}) { spec(o)["role"] = "default"; delete(spec(o), "match") },
			wantErr: "role default applies only to usage identity",
		},
		"match with role client": {
			doc:     downstreamRelayCertificate,
			mutate:  func(o map[string]interface{}) { spec(o)["role"] = "client" },
			wantErr: "match applies only to role relay",
		},
		"match without role": {
			doc:     downstreamRelayCertificate,
			mutate:  func(o map[string]interface{}) { delete(spec(o), "role") },
			wantErr: "match applies only to role relay",
		},
		"empty match list": {
			doc: downstreamRelayCertificate,
			mutate: func(o map[string]interface{}) {
				spec(o)["match"] = map[string]interface{}{"dnsSANs": []interface{}{}}
			},
			wantErr: "dnsSANs",
		},
		"blank SAN": {
			doc: downstreamRelayCertificate,
			mutate: func(o map[string]interface{}) {
				spec(o)["match"] = map[string]interface{}{"uriSANs": []interface{}{"  "}}
			},
			wantErr: "uriSANs",
		},
		"empty match": {
			doc: downstreamRelayCertificate,
			mutate: func(o map[string]interface{}) {
				spec(o)["match"] = map[string]interface{}{}
			},
			wantErr: "spec.match in body should have at least 1 properties",
		},
		"name longer than the gateway allows": {
			doc: legacyUpstreamCertificate,
			mutate: func(o map[string]interface{}) {
				o["metadata"].(map[string]interface{})["name"] = strings.Repeat("a", 101)
			},
			wantErr: "metadata.name must be at most 100 characters",
		},
	}
	for name, tc := range cases {
		for version := range adm.versions {
			t.Run(name+"/"+version, func(t *testing.T) {
				obj := objFromYAML(t, tc.doc)
				tc.mutate(obj)
				errs := adm.admit(version, obj, nil)
				if len(errs) == 0 {
					t.Fatalf("accepted, want an error containing %q", tc.wantErr)
				}
				if !strings.Contains(errs.ToAggregate().Error(), tc.wantErr) {
					t.Fatalf("got %v, want an error containing %q", errs.ToAggregate(), tc.wantErr)
				}
			})
		}
	}
}

func TestCertificateCRDAcceptsNameAtGatewayLimit(t *testing.T) {
	adm := loadCRDAdmission(t, certificatesCRDFile)
	for version := range adm.versions {
		obj := objFromYAML(t, legacyUpstreamCertificate)
		obj["metadata"].(map[string]interface{})["name"] = strings.Repeat("a", 100)
		if errs := adm.admit(version, obj, nil); len(errs) > 0 {
			t.Errorf("%s rejected a 100-character name: %v", version, errs.ToAggregate())
		}
	}
}

// TestCertificateCRDUpdates covers the transition rules: usage, role and match
// cannot change after upload, while the label and the certificate source can.
func TestCertificateCRDUpdates(t *testing.T) {
	adm := loadCRDAdmission(t, certificatesCRDFile)
	cases := map[string]struct {
		oldDoc  string
		mutate  func(obj map[string]interface{})
		wantErr string // empty: the update is accepted
	}{
		// An object stored before usage existed is defaulted on read, so writing
		// usage: upstream (or leaving it out) is not a change.
		"legacy object gets explicit upstream": {
			oldDoc: legacyUpstreamCertificate,
			mutate: func(o map[string]interface{}) { spec(o)["usage"] = "upstream" },
		},
		"displayName change": {
			oldDoc: identityCertificate,
			mutate: func(o map[string]interface{}) { spec(o)["displayName"] = "renamed" },
		},
		"identity switches to a renewed Secret": {
			oldDoc: identityCertificate,
			mutate: func(o map[string]interface{}) {
				spec(o)["certificate"] = map[string]interface{}{"valueFrom": map[string]interface{}{"name": "renewed", "key": "tls.crt"}}
				spec(o)["privateKey"] = map[string]interface{}{"valueFrom": map[string]interface{}{"name": "renewed", "key": "tls.key"}}
			},
		},
		"downstream writes the default role explicitly": {
			oldDoc: downstreamCertificate,
			mutate: func(o map[string]interface{}) { spec(o)["role"] = "client" },
		},
		"usage upstream to identity": {
			oldDoc: legacyUpstreamCertificate,
			mutate: func(o map[string]interface{}) {
				spec(o)["usage"] = "identity"
				spec(o)["privateKey"] = map[string]interface{}{"valueFrom": map[string]interface{}{"name": "s", "key": "tls.key"}}
			},
			wantErr: "usage is immutable",
		},
		"usage downstream to upstream": {
			oldDoc: downstreamRelayCertificate,
			mutate: func(o map[string]interface{}) {
				s := spec(o)
				delete(s, "usage")
				delete(s, "role")
				delete(s, "match")
			},
			wantErr: "usage is immutable",
		},
		"role relay to client": {
			oldDoc:  downstreamRelayCertificate,
			mutate:  func(o map[string]interface{}) { spec(o)["role"] = "client"; delete(spec(o), "match") },
			wantErr: "role is immutable",
		},
		"identity gains role default": {
			oldDoc:  identityCertificate,
			mutate:  func(o map[string]interface{}) { spec(o)["role"] = "default" },
			wantErr: "role is immutable",
		},
		"match narrowed": {
			oldDoc: downstreamRelayCertificate,
			mutate: func(o map[string]interface{}) {
				spec(o)["match"] = map[string]interface{}{"dnsSANs": []interface{}{"other.partner.example"}}
			},
			wantErr: "match is immutable",
		},
		"match removed": {
			oldDoc:  downstreamRelayCertificate,
			mutate:  func(o map[string]interface{}) { delete(spec(o), "match") },
			wantErr: "match is immutable",
		},
	}
	for name, tc := range cases {
		for version := range adm.versions {
			t.Run(name+"/"+version, func(t *testing.T) {
				old := objFromYAML(t, tc.oldDoc)
				obj := objFromYAML(t, tc.oldDoc)
				tc.mutate(obj)
				errs := adm.admit(version, obj, old)
				switch {
				case tc.wantErr == "" && len(errs) > 0:
					t.Fatalf("rejected: %v", errs.ToAggregate())
				case tc.wantErr != "" && len(errs) == 0:
					t.Fatalf("accepted, want an error containing %q", tc.wantErr)
				case tc.wantErr != "" && !strings.Contains(errs.ToAggregate().Error(), tc.wantErr):
					t.Fatalf("got %v, want an error containing %q", errs.ToAggregate(), tc.wantErr)
				}
			})
		}
	}
}

// withStatusID sets status.id, as the operator does after uploading the certificate.
func withStatusID(obj map[string]interface{}) map[string]interface{} {
	obj["status"] = map[string]interface{}{"id": "550e8400-e29b-41d4-a716-446655440000"}
	return obj
}

// TestCertificateCRDNameRuleSparesStoredObjects covers a Certificate stored before
// the 100-character rule existed: once the operator has written its status it stays
// writable, so its finalizer can be removed. On create the API server drops status,
// so a new long name is still rejected (TestCertificateCRDRejectsInvalidSpecs).
func TestCertificateCRDNameRuleSparesStoredObjects(t *testing.T) {
	adm := loadCRDAdmission(t, certificatesCRDFile)
	for version := range adm.versions {
		old := withStatusID(objFromYAML(t, legacyUpstreamCertificate))
		old["metadata"].(map[string]interface{})["name"] = strings.Repeat("a", 120)
		obj := withStatusID(objFromYAML(t, legacyUpstreamCertificate))
		obj["metadata"].(map[string]interface{})["name"] = strings.Repeat("a", 120)
		obj["metadata"].(map[string]interface{})["labels"] = map[string]interface{}{"team": "billing"}
		if errs := adm.admit(version, obj, old); len(errs) > 0 {
			t.Errorf("%s rejected an update to a stored long-named Certificate: %v", version, errs.ToAggregate())
		}
	}
}

// TestCertificateCRDCertificateIsFixedAfterUpload covers the rule that only a usage
// identity certificate can change once uploaded: the gateway cannot replace the others.
func TestCertificateCRDCertificateIsFixedAfterUpload(t *testing.T) {
	adm := loadCRDAdmission(t, certificatesCRDFile)
	renewed := map[string]interface{}{"valueFrom": map[string]interface{}{"name": "renewed", "key": "tls.crt"}}
	cases := map[string]struct {
		doc      string
		uploaded bool
		mutate   func(obj map[string]interface{})
		wantErr  string // empty: the update is accepted
	}{
		"upstream certificate after upload": {
			doc: legacyUpstreamCertificate, uploaded: true,
			mutate:  func(o map[string]interface{}) { spec(o)["certificate"] = renewed },
			wantErr: "certificate cannot change after upload except for usage identity",
		},
		"downstream certificate after upload": {
			doc: downstreamCertificate, uploaded: true,
			mutate:  func(o map[string]interface{}) { spec(o)["certificate"] = map[string]interface{}{"value": "pem"} },
			wantErr: "certificate cannot change after upload except for usage identity",
		},
		"relay certificate after upload": {
			doc: downstreamRelayCertificate, uploaded: true,
			mutate:  func(o map[string]interface{}) { spec(o)["certificate"] = renewed },
			wantErr: "certificate cannot change after upload except for usage identity",
		},
		"upstream certificate before upload": {
			doc:    legacyUpstreamCertificate,
			mutate: func(o map[string]interface{}) { spec(o)["certificate"] = renewed },
		},
		"identity certificate after upload": {
			doc: identityCertificate, uploaded: true,
			mutate: func(o map[string]interface{}) {
				spec(o)["certificate"] = renewed
				spec(o)["privateKey"] = map[string]interface{}{"valueFrom": map[string]interface{}{"name": "renewed", "key": "tls.key"}}
			},
		},
		"displayName after upload": {
			doc: downstreamCertificate, uploaded: true,
			mutate: func(o map[string]interface{}) { spec(o)["displayName"] = "renamed" },
		},
	}
	for name, tc := range cases {
		for version := range adm.versions {
			t.Run(name+"/"+version, func(t *testing.T) {
				old := objFromYAML(t, tc.doc)
				obj := objFromYAML(t, tc.doc)
				if tc.uploaded {
					withStatusID(old)
					withStatusID(obj)
				}
				tc.mutate(obj)
				errs := adm.admit(version, obj, old)
				switch {
				case tc.wantErr == "" && len(errs) > 0:
					t.Fatalf("rejected: %v", errs.ToAggregate())
				case tc.wantErr != "" && len(errs) == 0:
					t.Fatalf("accepted, want an error containing %q", tc.wantErr)
				case tc.wantErr != "" && !strings.Contains(errs.ToAggregate().Error(), tc.wantErr):
					t.Fatalf("got %v, want an error containing %q", errs.ToAggregate(), tc.wantErr)
				}
			})
		}
	}
}

// TestCertificateCRDPrintsProgrammed checks that kubectl get shows whether each
// Certificate is programmed, on every served version.
func TestCertificateCRDPrintsProgrammed(t *testing.T) {
	crd := readGeneratedCRD(t, certificatesCRDFile)
	for _, v := range crd.Spec.Versions {
		found := false
		for _, col := range v.AdditionalPrinterColumns {
			if col.Name == "Programmed" {
				found = true
				if col.JSONPath != `.status.conditions[?(@.type=="Programmed")].status` {
					t.Errorf("%s: Programmed column reads %s", v.Name, col.JSONPath)
				}
			}
		}
		if !found {
			t.Errorf("%s has no Programmed column", v.Name)
		}
	}
}
