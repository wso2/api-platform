/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package publishers

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
)

// certThumbprint stands in for mtls-auth's CredentialID: sha256Hex(leaf.Raw), 64 lower-case
// hex characters (gateway-controllers policies/mtls-auth/mtlsauth.go).
const certThumbprint = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"

// mtlsEvent carries the auth-context keys the collector stamps for the AuthContext
// mtls-auth sets on success: AuthType "mtls", Subject (a SAN or the subject DN), Issuer
// (the accepted CA pool entry), CredentialID (the certificate thumbprint) and string
// Properties describing the leaf. It sets no TokenId, Audience or Scopes, and no PEM.
func mtlsEvent(t *testing.T) *dto.Event {
	t.Helper()
	props, err := json.Marshal(map[string]string{
		"subjectDN":    "CN=billing-service,O=Acme",
		"issuerDN":     "CN=Acme Client CA",
		"serialNumber": "4096",
		"notAfter":     "2027-01-01T00:00:00Z",
		"matchedEntry": "0",
		"source":       "connection",
	})
	require.NoError(t, err)
	e := createBaseEvent()
	e.Properties[dto.PropKeyAuthUserID] = "spiffe://acme/billing"
	e.Properties[dto.PropKeyAuthType] = "mtls"
	e.Properties[dto.PropKeyAuthIssuer] = "acme-client-ca"
	e.Properties[dto.PropKeyAuthCredentialID] = certThumbprint
	e.Properties[dto.PropKeyAuthProperties] = string(props)
	e.Properties[dto.PropKeyAuthAuthorized] = "false"
	return e
}

func TestLog_Publish_MTLSAuth(t *testing.T) {
	t.Run("no key: certificate fingerprint omitted, type and subject reported", func(t *testing.T) {
		line := publishLines(t, &config.TrafficLoggingConfig{Enabled: true}, mtlsEvent(t))[0]
		auth := obj(t, line["auth"])
		assert.Equal(t, "mtls", auth["type"])
		assert.Equal(t, "spiffe://acme/billing", auth["subject"])
		assert.Equal(t, "acme-client-ca", auth["issuer"])
		assert.Equal(t, true, auth["authenticated"])
		assert.NotContains(t, auth, "clientId", "a certificate thumbprint is never logged as-is")
		assert.NotContains(t, auth, "tokenId")
		assert.NotContains(t, auth, "claims", "certificate details are not in the default audit claims")
		assert.NotContains(t, fmt.Sprint(line), certThumbprint)
		assert.NotContains(t, fmt.Sprint(line), "BEGIN CERTIFICATE")
	})

	t.Run("with key: HMAC fingerprint", func(t *testing.T) {
		key := "0123456789abcdef0123456789abcdef"
		line := publishLines(t, &config.TrafficLoggingConfig{Enabled: true, TokenFingerprintKey: key}, mtlsEvent(t))[0]
		auth := obj(t, line["auth"])
		assert.Equal(t, protectTokenID(certThumbprint, []byte(key)), auth["clientId"])
		assert.NotContains(t, fmt.Sprint(line), certThumbprint)
	})

	t.Run("allowlisted certificate claims are emitted", func(t *testing.T) {
		line := publishLines(t, &config.TrafficLoggingConfig{Enabled: true, AuditClaims: []string{"subjectDN"}}, mtlsEvent(t))[0]
		assert.Equal(t, map[string]interface{}{"subjectDN": "CN=billing-service,O=Acme"}, obj(t, line["auth"])["claims"])
	})
}

// A client id that is not a fingerprint (a JWT client_id / azp) is unchanged.
func TestToTrafficLogEvent_NonFingerprintClientIDPasses(t *testing.T) {
	e := createBaseEvent()
	e.Properties[dto.PropKeyAuthType] = "jwt"
	e.Properties[dto.PropKeyAuthCredentialID] = "client-123"
	e.Properties[dto.PropKeyAuthAuthorized] = "true"
	_, line := auditLine(t, e)
	assert.Equal(t, "client-123", obj(t, line["auth"])["clientId"])
}

// "$ctx:auth.credential_id" cannot re-expose the thumbprint the auth block withholds.
func TestGlobalPropertyEvaluator_CredentialIDFingerprintProtected(t *testing.T) {
	e := newGlobalPropertyEvaluator(map[string]string{"credentialId": "$ctx:auth.credential_id"}, nil)

	resolved := e.resolve(mtlsEvent(t))
	assert.Equal(t, "", resolved["credentialId"], "without a key the fingerprint resolves to empty")

	key := []byte("0123456789abcdef0123456789abcdef")
	e.tokenFingerprintKey = key
	resolved = e.resolve(mtlsEvent(t))
	assert.Equal(t, protectTokenID(certThumbprint, key), resolved["credentialId"])
}

// Only mtls-auth's credential id is a certificate fingerprint. A 64-hex OAuth client_id
// (some identity providers issue them) is the client's identity and is logged as-is, in
// the auth block and in "$ctx:auth.credential_id", as upstream did.
func TestNonMTLS64HexClientIDIsNotProtected(t *testing.T) {
	const clientID = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	e := createBaseEvent()
	e.Properties[dto.PropKeyAuthType] = "jwt"
	e.Properties[dto.PropKeyAuthUserID] = "alice"
	e.Properties[dto.PropKeyAuthCredentialID] = clientID
	e.Properties[dto.PropKeyAuthAuthorized] = "true"
	_, line := auditLine(t, e)
	assert.Equal(t, clientID, obj(t, line["auth"])["clientId"])

	ev := newGlobalPropertyEvaluator(map[string]string{"credentialId": "$ctx:auth.credential_id"}, nil)
	ev.tokenFingerprintKey = []byte("0123456789abcdef0123456789abcdef")
	assert.Equal(t, clientID, ev.resolve(e)["credentialId"])
}
