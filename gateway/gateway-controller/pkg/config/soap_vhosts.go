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

package config

import (
	"strings"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
)

// SoapWildcardPath is the operation path of every SOAP route. "/*" makes a SOAP API a
// single wildcard resource under its context: all SOAP traffic for the service is
// proxied to the backend without per-operation (SOAPAction) awareness.
const SoapWildcardPath = "/*"

// SoapRouteMethods are the methods a SOAP API serves: POST carries SOAP envelopes and
// GET serves ?wsdl / ?xsd retrieval from the backend.
var SoapRouteMethods = []string{"POST", "GET"}

// SoapAPIVhosts returns the vhosts a SoapApi's routes are published on: main is
// vhosts.main, or the main default when it is blank; sandbox is vhosts.sandbox, or the
// sandbox default when it is blank, and applies only when hasSandbox is true — a sandbox
// upstream with a url is configured. The transformer and the deploy-time route checks
// both read it, so the routes checked are the routes published.
func SoapAPIVhosts(spec api.SoapAPIData, vhosts VHostsConfig) (main, sandbox string, hasSandbox bool) {
	main = vhosts.Main.Default
	sandbox = vhosts.Sandbox.Default
	if spec.Vhosts != nil {
		if strings.TrimSpace(spec.Vhosts.Main) != "" {
			main = spec.Vhosts.Main
		}
		if spec.Vhosts.Sandbox != nil && strings.TrimSpace(*spec.Vhosts.Sandbox) != "" {
			sandbox = *spec.Vhosts.Sandbox
		}
	}
	hasSandbox = spec.Upstream.Sandbox != nil &&
		spec.Upstream.Sandbox.Url != nil && strings.TrimSpace(*spec.Upstream.Sandbox.Url) != ""
	return main, sandbox, hasSandbox
}
