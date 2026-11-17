/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package testbench

import (
	"regexp"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/wso2/api-platform/tests/framework/core/catalog/shared"
	"github.com/wso2/api-platform/tests/framework/core/components"
	"github.com/wso2/api-platform/tests/framework/testbench/services/agentcard"
	"github.com/wso2/api-platform/tests/framework/testbench/services/analytics"
	"github.com/wso2/api-platform/tests/framework/testbench/services/aws"
	"github.com/wso2/api-platform/tests/framework/testbench/services/backend"
	"github.com/wso2/api-platform/tests/framework/testbench/services/capture"
	"github.com/wso2/api-platform/tests/framework/testbench/services/contentsafety"
	"github.com/wso2/api-platform/tests/framework/testbench/services/echo"
	"github.com/wso2/api-platform/tests/framework/testbench/services/embeddings"
	"github.com/wso2/api-platform/tests/framework/testbench/services/entra"
	"github.com/wso2/api-platform/tests/framework/testbench/services/faultinjection"
	"github.com/wso2/api-platform/tests/framework/testbench/services/graphqlbackend"
	"github.com/wso2/api-platform/tests/framework/testbench/services/guardian"
	"github.com/wso2/api-platform/tests/framework/testbench/services/interceptor"
	"github.com/wso2/api-platform/tests/framework/testbench/services/jev"
	"github.com/wso2/api-platform/tests/framework/testbench/services/jwks"
	"github.com/wso2/api-platform/tests/framework/testbench/services/mcp"
	"github.com/wso2/api-platform/tests/framework/testbench/services/mcpscripted"
	"github.com/wso2/api-platform/tests/framework/testbench/services/moesif"
	"github.com/wso2/api-platform/tests/framework/testbench/services/oauth2"
	"github.com/wso2/api-platform/tests/framework/testbench/services/oidc"
	"github.com/wso2/api-platform/tests/framework/testbench/services/opa"
	"github.com/wso2/api-platform/tests/framework/testbench/services/openai"
	"github.com/wso2/api-platform/tests/framework/testbench/services/specs"
	"github.com/wso2/api-platform/tests/framework/testbench/services/stripe"
	"github.com/wso2/api-platform/tests/framework/testbench/services/webhook"
)

// EnvImageTestbench overrides the testbench image, for CI to pin a build.
const EnvImageTestbench = "APIP_IT_IMAGE_TESTBENCH"

const (
	// imgTestbenchRepository is where framework releases publish the testbench image.
	imgTestbenchRepository = "ghcr.io/wso2/api-platform/testbench"
	// imgTestbench is the image a checkout builds locally with `make testbench`.
	imgTestbench = imgTestbenchRepository + ":test"
	// frameworkModule is the module path the framework is published under.
	frameworkModule = "github.com/wso2/api-platform/tests/framework"
)

// releaseVersion matches the tag of a framework release, which is also the tag of the testbench
// image published with it.
var releaseVersion = regexp.MustCompile(`^v(\d+\.\d+\.\d+)$`)

// defaultImage returns the testbench image that matches the framework in this binary. A
// project that imports a released framework gets the image published with that release, so the
// mock services always match the steps and features compiled against them. A framework built
// from a checkout, a replaced module or an untagged revision uses the locally built image.
func defaultImage() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return imgTestbench
	}
	return imageForModule(info)
}

func imageForModule(info *debug.BuildInfo) string {
	for _, dep := range info.Deps {
		if dep.Path != frameworkModule || dep.Replace != nil {
			continue
		}
		if match := releaseVersion.FindStringSubmatch(dep.Version); match != nil {
			return imgTestbenchRepository + ":" + match[1]
		}
	}
	return imgTestbench
}

// OIDCIssuer is the issuer the testbench identity provider signs tokens with, as a component
// reaches it over the docker network.
var OIDCIssuer = "https://" + shared.IdentityProviderHost + ":" + strconv.Itoa(oidc.Port) + "/oauth2/token"

// TemplatedHosts are the extra testbench host names a templated Backend's key expands to in a
// test: env-{env}.testbench with the keys dev and prod.
var TemplatedHosts = []string{"env-dev.testbench", "env-prod.testbench"}

// Testbench is every mock service the suites need, in ONE container.
//
// It replaces a set of separately built images — one per mock, each its own Go module — with a
// single codebase a test developer can extend. Adding a service there costs a package; adding
// one here costs a port in the endpoint list below.
//
// ONE alias, one port per service. The port identifies the service, exactly as product-apim's
// node-app-server does with 3000-3020. An earlier design gave each service its own network
// alias so feature hostnames would not change; that was dropped because the port already
// identifies the service and per-service aliases imply separately restartable containers,
// which is the illusion this consolidation exists to remove.
//
// The PORTS BELOW ARE THE CONTAINER PORTS, and they are what a feature writes into an upstream
// URL (http://testbench:3001) for the gateway to resolve over docker DNS. Host ports are
// ephemeral and reached through the instance accessors instead.
func Testbench() *components.Definition {
	d := &components.Definition{
		Name:  "testbench",
		Image: shared.Image(EnvImageTestbench, defaultImage()),
		Alias: "testbench",
		// Hosts a templated Backend (http://env-{env}.testbench:<port>) reaches per request
		// key. They name the same container: the echoed Host header tells them apart. These
		// are not per-service aliases; the port still identifies the service.
		ExtraAliases: TemplatedHosts,
		Endpoints: []components.Endpoint{
			{Name: "backend", Port: backend.Port, Scheme: "http", AwaitListening: true},
			{Name: "jwks", Port: jwks.Port, Scheme: "http", AwaitListening: true},
			{Name: "echo", Port: echo.Port, Scheme: "http", AwaitListening: true},
			{Name: "interceptor", Port: interceptor.Port, Scheme: "http", AwaitListening: true},
			// The same interceptor service over HTTPS with shared.JevTLS, which the gateway runtime
			// trusts, at https://testbench:3027.
			{Name: "interceptor-tls", Port: interceptor.TLSPort, Scheme: "https", AwaitListening: true},
			{Name: "bedrock", Port: aws.BedrockPort, Scheme: "http", AwaitListening: true},
			{Name: "openai", Port: openai.Port, Scheme: "http", AwaitListening: true},
			{Name: "mcp", Port: mcp.Port, Scheme: "http", AwaitListening: true},
			// A handshake-era MCP server, for the behaviour the one above cannot show:
			// it is STATEFUL, since a session is the thing being exercised.
			{Name: "mcp-legacy", Port: mcp.LegacyPort, Scheme: "http", AwaitListening: true},
			{Name: "embeddings", Port: embeddings.Port, Scheme: "http", AwaitListening: true},
			{Name: "content-safety", Port: contentsafety.Port, Scheme: "http", AwaitListening: true},
			// The analytics collector is STATEFUL and shared anyway, which every other entry
			// here is not: it partitions its buffers by block key, so the address a caller
			// uses is http://testbench:3007/<block> rather than the bare port. See
			// testbench/services/analytics and testbench.Partitioned.
			{Name: "analytics", Port: analytics.Port, Scheme: "http", AwaitListening: true},
			// capture is also STATEFUL and block-partitioned, for the same reason as analytics:
			// it remembers what it actually received per path, addressed as
			// http://testbench:3010/<block>/... See testbench/services/capture.
			{Name: "capture", Port: capture.Port, Scheme: "http", AwaitListening: true},
			{Name: "oauth2", Port: oauth2.Port, Scheme: "http", AwaitListening: true},
			{Name: "webhook", Port: webhook.Port, Scheme: "http", AwaitListening: true},
			// agentcard is STATEFUL and block-partitioned: it counts the Agent Card fetches each
			// scenario scope receives, addressed as http://testbench:3013/<block>/<scope>/<mode>.
			// See testbench/services/agentcard.
			{Name: "agentcard", Port: agentcard.Port, Scheme: "http", AwaitListening: true},
			// The OIDC identity provider serves HTTPS with shared.IdentityProviderTLS, the
			// certificate components that sign in through it are given to trust.
			{Name: "oidc", Port: oidc.Port, Scheme: "https", AwaitListening: true},
			{Name: "guardian", Port: guardian.Port, Scheme: "http", AwaitListening: true},
			{Name: "graphql-backend", Port: graphqlbackend.Port, Scheme: "http", AwaitListening: true},
			{Name: "opa", Port: opa.Port, Scheme: "http", AwaitListening: true},
			// jev is STATEFUL and partitioned per scenario: it records the TypeSafe Jev calls a
			// policy makes, addressed as http://testbench:3019/<partition>/<mode>. See
			// testbench/services/jev.
			{Name: "jev", Port: jev.Port, Scheme: "http", AwaitListening: true},
			// The same jev service over HTTPS with shared.JevTLS, which the gateway runtime
			// trusts, at https://testbench:3020/<partition>/<mode>.
			{Name: "jev-tls", Port: jev.TLSPort, Scheme: "https", AwaitListening: true},
			// mcp-scripted is STATEFUL and partitioned per scenario: an MCP server whose tool results
			// a scenario scripts, at http://testbench:3021/<partition>/mcp. See
			// testbench/services/mcpscripted.
			{Name: "mcp-scripted", Port: mcpscripted.Port, Scheme: "http", AwaitListening: true},
			// stripe and moesif are STATEFUL and block-partitioned: the API Portal bills through
			// them, addressed as http://testbench:3022/<block> and http://testbench:3023/<block>.
			// See testbench/services/stripe and testbench/services/moesif.
			{Name: "stripe", Port: stripe.Port, Scheme: "http", AwaitListening: true},
			{Name: "moesif", Port: moesif.Port, Scheme: "http", AwaitListening: true},
			// specs serves OpenAPI documents for the control plane to import by URL, at
			// http://testbench:3024/specs/<name> and, with shared.SpecsTLS, which platform-api
			// is given to trust, at https://testbench:3025/specs/<name>. See
			// testbench/services/specs.
			{Name: "specs", Port: specs.Port, Scheme: "http", AwaitListening: true},
			{Name: "specs-tls", Port: specs.TLSPort, Scheme: "https", AwaitListening: true},
			// The AWS endpoints the gateway's AWS Authentication policy reaches, verifying SigV4
			// signatures: an AWS-hosted upstream at http://testbench/<service>/<region>, and STS,
			// which the gateway runtime reaches through AWS_ENDPOINT_URL_STS. See
			// testbench/services/aws.
			{Name: "aws", Port: aws.Port, Scheme: "http", AwaitListening: true},
			// fault-injection is STATEFUL and block-partitioned: it answers a scenario's scripted
			// faults, then forwards to another service on this testbench, addressed as
			// http://testbench:3026/<block>/<id>. See testbench/services/faultinjection.
			{Name: "fault-injection", Port: faultinjection.Port, Scheme: "http", AwaitListening: true},
			// entra is STATEFUL: a Microsoft Entra ID token endpoint and two token-protected
			// resources, addressed as http://testbench:3028/<tenant>/..., where the tenant a
			// scenario names is its partition, and a managed identity endpoint, as Azure Container
			// Apps serves one, under the block's partition, /<block>/msi/token. See
			// testbench/services/entra.
			{Name: "entra", Port: entra.Port, Scheme: "http", AwaitListening: true},
			// The same entra service over HTTPS with shared.JevTLS, which the gateway runtime
			// trusts: the authority host the runtime is given, https://testbench:3029/.
			{Name: "entra-tls", Port: entra.TLSPort, Scheme: "https", AwaitListening: true},
		},
		Env: map[string]string{
			oidc.EnvTLSCert:  string(shared.IdentityProviderTLS().CertPEM),
			oidc.EnvTLSKey:   string(shared.IdentityProviderTLS().PrivateKeyPEM),
			oidc.EnvIssuer:   OIDCIssuer,
			jev.EnvTLSCert:   string(shared.JevTLS().CertPEM),
			jev.EnvTLSKey:    string(shared.JevTLS().PrivateKeyPEM),
			specs.EnvTLSCert: string(shared.SpecsTLS().CertPEM),
			specs.EnvTLSKey:  string(shared.SpecsTLS().PrivateKeyPEM),
			// The Entra mock serves the certificate the gateway runtime already trusts for the
			// host testbench, so the azure-authentication policy's https authority is trusted.
			entra.EnvTLSCert: string(shared.JevTLS().CertPEM),
			entra.EnvTLSKey:  string(shared.JevTLS().PrivateKeyPEM),
		},
		// Every service answers the same health path on its own port, so gating on one is
		// gating on the process. AwaitListening above already proves each port is bound.
		Health: &components.HealthCheck{
			Endpoint: "jwks", Path: "/testbench/health", ExpectStatus: 200,
			Timeout: 60 * time.Second, Interval: time.Second,
		},
		Limits: components.ResourceLimits{CPUs: 1.5, MemoryMB: 512},
	}

	// Shared across blocks. Every hosted service either derives its response from the request or
	// partitions what it retains by block key — the registry REFUSES to register a stateful
	// service that does neither — so no block can observe another through it.
	d.Shared = true
	return d
}
