/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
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

package policyv1alpha2

// AuthContext contains structured authentication information populated by auth policies.
// It replaces the unstructured map[string]string previously used for inter-policy
// communication about authentication results.
type AuthContext struct {
	// Authenticated indicates whether the request was successfully authenticated.
	Authenticated bool

	// Authorized indicates the request passed an authorization check.
	// Set by authorization policies (e.g., mcp-authz); always false for authentication-only policies.
	Authorized bool

	// AuthType identifies the authentication mechanism used.
	// Common values: "jwt", "basic", "apikey".
	// MCP convention: "mcp/oauth" for MCP OAuth authentication; "mcp/oauth+authz" after MCP authorization passes.
	AuthType string

	// Subject is the principal identity — JWT "sub" claim, basic-auth username,
	// or API key owner.
	Subject string

	// Issuer is the JWT "iss" claim. Empty for basic auth and API key auth.
	Issuer string

	// Audience holds the JWT "aud" claim values. Nil for basic auth and API key auth.
	Audience []string

	// Scopes holds the granted OAuth2/JWT scopes. The map key is the scope name
	// and the value is always true. Nil for basic auth and API key auth.
	Scopes map[string]bool

	// CredentialID is an opaque identifier for the credential used — for example,
	// an API key application ID or an OAuth2 client_id. Empty if not applicable.
	CredentialID string

	// Properties holds additional claims or data that do not fit into the typed
	// fields above (e.g., custom JWT claims). Values are flattened to a single string,
	// so a multi-valued (array) claim is serialized (e.g., JSON) into one entry.
	Properties map[string]string

	// TypedProperties stores additional properties which has complex structures which
	// needs to be preserved in their original typed form (e.g. arrays or objects)
	// preserving structure that Properties flattens to strings.
	TypedProperties map[string]interface{}

	// TokenId holds the unique identifier of a token (e.g. for a jwt it can be jti)
	TokenId string

	// Previous points to the AuthContext set by an earlier auth policy in a
	// multi-layer auth chain. Nil if this is the only auth layer.
	Previous *AuthContext

	// Caller describes the caller: the subject, and the actor if someone acts for it, with their
	// types. Set by jwt-auth, opaque-token-auth and mcp-auth on every layer they authenticate;
	// nil on layers written by other policies. Read it through ResolveCaller.
	Caller *CallerContext
}
