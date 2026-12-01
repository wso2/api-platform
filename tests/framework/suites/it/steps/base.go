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

package steps

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/catalog/shared"
	frameworkruntime "github.com/wso2/api-platform/tests/framework/core/runtime"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"github.com/wso2/api-platform/tests/framework/suites/it/steps/aiworkspacecli"
	"github.com/wso2/api-platform/tests/framework/suites/it/steps/apcli"
	"github.com/wso2/api-platform/tests/framework/suites/it/steps/apiportal"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
	"github.com/wso2/api-platform/tests/framework/suites/it/steps/platformapi"
	"github.com/wso2/api-platform/tests/framework/suites/it/steps/platformgateway"
)

const elapsedTolerance = 0.05

func parseSeconds(value string) (float64, error) {
	seconds, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return 0, fmt.Errorf("parsing expected seconds %q: %w", value, err)
	}
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 {
		return 0, fmt.Errorf("expected seconds must be finite and non-negative, got %q", value)
	}
	return seconds, nil
}

// Base holds shared state and request steps for one integration-test block.
type Base struct {
	topo   *frameworkruntime.Topology
	funnel *httpx.Funnel
	// gatewayTLSFunnel carries data-plane requests to the gateway's HTTPS listener. It is
	// separate from funnel because that client verifies peers as the Platform API; both
	// publish into the same scenario response slot.
	gatewayTLSFunnel *httpx.Funnel
	// portalFunnel carries requests to the API Portal, which serves its own certificate. It
	// publishes into the same scenario response slot as funnel.
	portalFunnel *httpx.Funnel
	featureRoot  string
}

// FeatureRoot returns the root directory containing suite feature assets.
func (b *Base) FeatureRoot() string { return b.featureRoot }

// GatewayURL resolves a path against the configured gateway.
func (b *Base) GatewayURL(path string) (string, error) { return b.gatewayURL(path) }

// GatewayURLAt resolves a path against a gateway selected by ordinal.
func (b *Base) GatewayURLAt(ordinalWord, path string) (string, error) {
	return b.gatewayURLAt(ordinalWord, path)
}

// ScenarioHeaders returns the headers accumulated by the current scenario.
func (b *Base) ScenarioHeaders(ctx context.Context) map[string]string { return b.scenarioHeaders(ctx) }

// InvokeWith sends a request through the suite HTTP funnel.
func (b *Base) InvokeWith(ctx context.Context, method, path string, headers map[string]string, body []byte) error {
	return b.invokeWith(ctx, method, path, headers, body)
}

// RequestHost returns the host override accumulated by the current scenario.
func (b *Base) RequestHost(ctx context.Context) string { return b.requestHost(ctx) }

// ResetRequest clears the current scenario request state.
func (b *Base) ResetRequest(ctx context.Context) error { return b.resetRequest(ctx) }

// SendUntilHeader retries a request until a response header has the expected value.
func (b *Base) SendUntilHeader(ctx context.Context, method, path, name, want string) error {
	return b.sendUntilHeader(ctx, method, path, name, want)
}

// Suite is the integration suite's step-binding entry point.
type Suite struct {
	*Base
}

// New creates isolated step bindings for one runner in a resolved block.
func New(topo *frameworkruntime.Topology, featureRoot ...string) (*Suite, error) {
	listenerPEM, err := gatewayListenerCertificate()
	if err != nil {
		return nil, err
	}
	return newSuite(topo, shared.ControlPlaneCrypto()["certs/cert.pem"], listenerPEM, featureRoot...)
}

func newSuite(
	topo *frameworkruntime.Topology, caPEM, gatewayListenerPEM []byte, featureRoot ...string,
) (*Suite, error) {
	tlsConfig, err := platformAPITLSConfig(caPEM)
	if err != nil {
		return nil, err
	}
	gatewayTLSConfig, err := gatewayListenerTLSConfig(gatewayListenerPEM)
	if err != nil {
		return nil, err
	}
	gatewayTLSClient := httpx.NewClient(httpx.Options{
		Timeout:         30 * time.Second,
		MaxRetries:      3,
		RetryDelay:      2 * time.Second,
		TLSClientConfig: gatewayTLSConfig,
	})
	client := httpx.NewClient(httpx.Options{
		Timeout:         30 * time.Second,
		MaxRetries:      3,
		RetryDelay:      2 * time.Second,
		TLSClientConfig: tlsConfig,
	})
	root := ""
	if len(featureRoot) > 0 {
		root = featureRoot[0]
	}
	portalClient := httpx.NewClient(httpx.Options{
		Timeout:         30 * time.Second,
		MaxRetries:      3,
		RetryDelay:      2 * time.Second,
		TLSClientConfig: shared.APIPortalClientTLS(),
	})
	base := &Base{
		topo:             topo,
		funnel:           httpx.NewFunnel(client, 3, 2*time.Second),
		gatewayTLSFunnel: httpx.NewFunnel(gatewayTLSClient, 3, 2*time.Second),
		portalFunnel:     httpx.NewFunnel(portalClient, 3, 2*time.Second),
		featureRoot:      root,
	}
	stepscommon.ConfigureExpansion()
	return &Suite{Base: base}, nil
}

// platformAPITLSConfig trusts the certificate generated for the Platform API component.
// The shared step client also serves control-plane steps, while remaining generic for
// gateway-only blocks where this configuration is simply unused.
func platformAPITLSConfig(caPEM []byte) (*tls.Config, error) {
	rootCAs, err := x509.SystemCertPool()
	if err != nil || rootCAs == nil {
		rootCAs = x509.NewCertPool()
	}
	if !rootCAs.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("loading the generated Platform API CA certificate")
	}
	return &tls.Config{RootCAs: rootCAs, ServerName: "platform-api"}, nil
}

// gatewayListenerCertificate returns the certificate the gateway serves on its default HTTPS
// listener. The framework generates it once per process and mounts the same one into every
// gateway stack, so the steps and the gateway always agree on it.
func gatewayListenerCertificate() ([]byte, error) {
	return shared.GatewayListenerTLS().CertPEM, nil
}

// gatewayListenerTLSConfig trusts only the gateway's listener certificate. The name is pinned
// to the certificate's own subject because the mapped address the suite dials varies by Docker
// host, while scenarios that override the Host header still verify the same certificate.
func gatewayListenerTLSConfig(pem []byte) (*tls.Config, error) {
	rootCAs := x509.NewCertPool()
	if !rootCAs.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("loading the gateway listener certificate")
	}
	return &tls.Config{RootCAs: rootCAs, ServerName: "localhost"}, nil
}

// Register binds shared and product-specific Gherkin steps.
func (s *Suite) Register(sc *godog.ScenarioContext) {
	s.registerBaseSteps(sc)
	s.registerHealthSteps(sc)
	platformgateway.Register(sc, s.Base, s.topo, s.funnel)
	trackPortalPlan := apiportal.Register(sc, s.topo, s.funnel.Client(), s.featureRoot)
	platformapi.Register(sc, s.topo, s.funnel, s.featureRoot, trackPortalPlan)
	aiworkspacecli.Register(sc, s.topo, s.funnel, s.featureRoot)
	apcli.Register(sc, s.topo, s.featureRoot)
}

// Request-shaping state is stored in the scenario context.
const (
	keyAuthHeader   = "authHeader"
	keyExtraHeaders = "extraHeaders"
	keyRequestHost  = "requestHost"
)

// BasicAuthHeader builds a basic-authentication header value.
func BasicAuthHeader(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

// scenarioLabel returns the current runner name for diagnostics.
func scenarioLabel(ctx context.Context) string {
	if local, ok := tcontext.LocalOf(ctx); ok {
		return local.Runner()
	}
	return "unknown runner"
}

func (b *Base) registerBaseSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the response status code should be (\d+)$`, b.statusCodeIs)
	sc.Step(`^the response status should be (\d+)$`, b.statusCodeIs)
	sc.Step(`^the response should be successful$`, b.responseSuccessful)
	sc.Step(`^the response should be a client error$`, b.responseClientError)
	sc.Step(`^the response should be (valid JSON|empty)$`, b.responseShapeIs)
	sc.Step(`^the response should match the expected error response "([^"]*)"$`, b.responseMatchesExpectedError)
	sc.Step(`^the response body should be empty$`, func(ctx context.Context) error { return b.responseShapeIs(ctx, "empty") })
	sc.Step(`^the response body should be:$`, b.responseBodyIs)
	sc.Step(`^the response body should contain "([^"]*)"$`, b.responseContains)
	sc.Step(`^the response body should not contain "([^"]*)"$`, b.responseNotContains)
	sc.Step(`^the response body should (have|not have) been cut off$`, b.responseCutOff)
	sc.Step(`^the request should have been abandoned$`, b.requestAbandoned)
	sc.Step(`^the response body should match pattern "([^"]*)"$`, b.responseMatchesPattern)
	sc.Step(`^the response should have arrived within (\d+(?:\.\d+)?) seconds$`, b.responseArrivedWithin)
	sc.Step(`^the response should contain Prometheus metrics$`, b.responseContainsPrometheusMetrics)
	sc.Step(`^the response should contain metric "([^"]*)"$`, b.responseContainsMetric)
	sc.Step(`^the response header "([^"]*)" should be "([^"]*)"$`, b.responseHeaderEquals)
	sc.Step(`^the response header "([^"]*)" should contain "([^"]*)"$`, b.responseHeaderContains)
	sc.Step(`^the response header "([^"]*)" should not contain "([^"]*)"$`, b.responseHeaderNotContains)
	sc.Step(`^the response header "([^"]*)" should not be "([^"]*)"$`, b.responseHeaderNotEquals)
	sc.Step(`^the response header "([^"]*)" should match pattern "([^"]*)"$`,
		b.responseHeaderMatchesPattern)
	sc.Step(`^the response header "([^"]*)" should (exist|not exist)$`, b.responseHeaderPresence)
	sc.Step(`^the response should contain echoed header "([^"]*)" with value "([^"]*)"$`,
		b.echoedHeaderEquals)
	sc.Step(`^the response should contain echoed header "([^"]*)" with exact value:$`,
		b.echoedHeaderEqualsDoc)
	sc.Step(`^the response should contain echoed header "([^"]*)" containing "([^"]*)"$`,
		b.echoedHeaderContains)
	sc.Step(`^the response should not contain echoed header "([^"]*)"$`, b.echoedHeaderAbsent)
	sc.Step(`^the JSON response should have field "([^"]*)"$`, b.jsonFieldExists)
	sc.Step(`^the JSON response field "([^"]*)" should not exist$`, b.jsonFieldAbsent)
	sc.Step(`^the JSON response field "([^"]*)" should be null$`, b.jsonFieldIsNull)
	sc.Step(`^the JSON response field "([^"]*)" should be (\d+)$`, b.jsonFieldIsNumber)
	sc.Step(`^the JSON response field "([^"]*)" should be (true|false)$`, b.jsonFieldIsBool)
	sc.Step(`^the JSON response field "([^"]*)" should be "([^"]*)"$`, b.jsonFieldIs)
	sc.Step(`^the JSON response field "([^"]*)" should not equal "([^"]*)"$`, b.jsonFieldNotEqual)
	sc.Step(`^the JSON response field "([^"]*)" should be:$`, b.jsonFieldIsDoc)
	sc.Step(`^the JSON response field "([^"]*)" should contain "([^"]*)"$`, b.jsonFieldContains)
	sc.Step(`^the JSON response field "([^"]*)" should match pattern "([^"]*)"$`, b.jsonFieldMatchesPattern)
	sc.Step(`^the JSON response field "([^"]*)" should contain "([^"]*)" before "([^"]*)"$`,
		b.jsonFieldContainsBefore)
	sc.Step(`^the JSON response field "([^"]*)" should be greater than (\d+)$`,
		b.jsonFieldGreaterThan)
	sc.Step(`^the JSON response array field "([^"]*)" should have (\d+) items?$`,
		b.jsonFieldArrayLength)
	sc.Step(`^the JSON response string field "([^"]*)" should have length less than (\d+)$`,
		func(ctx context.Context, field string, threshold int) error {
			return b.jsonFieldStringLength(ctx, field, "less than", threshold)
		})
	sc.Step(`^the JSON response string field "([^"]*)" should have length greater than (\d+)$`,
		func(ctx context.Context, field string, threshold int) error {
			return b.jsonFieldStringLength(ctx, field, "greater than", threshold)
		})
	sc.Step(`^I store the JSON response field "([^"]*)" as "([^"]*)"$`,
		b.storeJSONField)
	sc.Step(`^I store the response body as "([^"]*)"$`, b.storeResponseBody)
	sc.Step(`^I store the response header "([^"]*)" as "([^"]*)"$`, b.storeResponseHeader)
	sc.Step(`^the JSON response array "([^"]*)" should (contain|not contain) an item with "([^"]*)" equal to "([^"]*)"$`,
		b.jsonArrayItemPresence)
	sc.Step(`^the JSON response array "([^"]*)" item with "([^"]*)" equal to "([^"]*)" should have "([^"]*)" equal to "([^"]*)"$`,
		b.jsonArrayItemFieldIs)
	sc.Step(`^the JSON response array "([^"]*)" item with "([^"]*)" equal to "([^"]*)" should not have field "([^"]*)"$`,
		b.jsonArrayItemFieldAbsent)
	sc.Step(`^the JSON response array "([^"]*)" item with "([^"]*)" equal to "([^"]*)" should come before the item with "([^"]*)" equal to "([^"]*)"$`,
		b.jsonArrayItemOrder)
	sc.Step(`^I set header "([^"]*)" to "([^"]*)"$`, b.setHeader)
	sc.Step(`^I clear all headers$`, b.clearHeaders)
	sc.Step(`^I reset the request$`, b.resetRequest)
	sc.Step(`^I set request host to "([^"]*)"$`, b.setRequestHost)
	sc.Step(`^I generate a unique value from "([^"]*)" and store it as "([^"]*)"$`,
		b.generateUniqueValue)
	sc.Step(`^I generate a unique API version from "([^"]*)" and store it as "([^"]*)"$`,
		b.generateUniqueAPIVersion)
	sc.Step(`^I generate a unique resource name of (\d+) characters from "([^"]*)" and store it as "([^"]*)"$`,
		b.generateUniqueResourceNameOfLength)
	sc.Step(`^I generate a unique resource name from "([^"]*)" and store it as "([^"]*)"$`,
		b.generateUniqueResourceName)
	sc.Step(`^I generate a unique API context from "([^"]*)" and store it as "([^"]*)"$`,
		b.generateUniqueContext)
	sc.Step(`^I generate a UUID and store it as "([^"]*)"$`, b.generateUUID)
	sc.Step(`^I generate a string of (\d+) characters and store it as "([^"]*)"$`,
		stepscommon.GenerateStringAndStore)
	sc.Step(`^I send a "([^"]*)" request( over HTTPS)? to "([^"]*)"$`, b.sendRequestOnListener)
	sc.Step(`^I send (\d+) "([^"]*)" requests to "([^"]*)"$`, b.sendRepeated)
	sc.Step(`^I send (\d+) "([^"]*)" requests to "([^"]*)" with body:$`, b.sendRepeatedWithBody)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" with body:$`, b.sendRequestWithBody)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" allowing a cut-off body$`,
		b.sendCutOffTolerantRequest)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" allowing a cut-off body with body:$`,
		b.sendCutOffTolerantRequestWithBody)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until the response body is cut off with body:$`,
		b.sendUntilCutOff)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" and give up after (\d+)ms$`, b.sendAndGiveUp)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" with a JSON body of (\d+) bytes$`, b.sendSizedJSONBody)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until status (\d+)$`, b.sendUntilStatus)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until status (\d+) or (\d+)$`, b.sendUntilStatusOneOf)
	sc.Step(`^I send a "([^"]*)" request to the (first|second) gateway "([^"]*)" until status (\d+)$`,
		b.sendUntilStatusAt)
	sc.Step(`^I send a "([^"]*)" request to (?:the (first|second) gateway )?"([^"]*)" and it never returns status (\d+)$`,
		b.sendNeverStatusAt)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until status (\d+) with body:$`,
		b.sendUntilStatusWithBody)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until header "([^"]*)" is "([^"]*)"$`,
		b.sendUntilHeader)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until header "([^"]*)" is "([^"]*)" with body:$`,
		b.sendUntilHeaderWithBody)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until it times out after "([^"]*)" seconds with status (\d+)$`,
		b.sendUntilTimedOut)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until the JSON field "([^"]*)" has length less than (\d+) with body:$`,
		func(ctx context.Context, method, path, field string, threshold int, body *godog.DocString) error {
			return b.sendUntilJSONFieldStringLength(ctx, method, path, field, "less than", threshold, body)
		})
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until the JSON field "([^"]*)" has length greater than (\d+) with body:$`,
		func(ctx context.Context, method, path, field string, threshold int, body *godog.DocString) error {
			return b.sendUntilJSONFieldStringLength(ctx, method, path, field, "greater than", threshold, body)
		})
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until the response body contains "([^"]*)" with body:$`,
		b.sendUntilBodyContains)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until status (\d+) and the response body contains "([^"]*)" with body:$`,
		b.sendUntilStatusAndBodyContains)
}

func (b *Base) responseSuccessful(ctx context.Context) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("expected a successful response, got %s", resp.Describe())
	}
	return nil
}

func (b *Base) responseClientError(ctx context.Context) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if resp.StatusCode < 400 || resp.StatusCode >= 500 {
		return fmt.Errorf("expected a client error response, got %s", resp.Describe())
	}
	return nil
}

// responseArrivedWithin verifies that the published response, body included, took no longer
// than the given number of seconds.
func (b *Base) responseArrivedWithin(ctx context.Context, value string) error {
	seconds, err := parseSeconds(value)
	if err != nil {
		return err
	}
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	limit := time.Duration(seconds * float64(time.Second))
	if resp.Elapsed > limit {
		return fmt.Errorf("the response took %s, longer than %s: %s", resp.Elapsed, limit, resp.Describe())
	}
	return nil
}

// responseContainsPrometheusMetrics verifies that the response is a non-empty
// Prometheus exposition containing metadata and a sample.
func (b *Base) responseContainsPrometheusMetrics(ctx context.Context) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if !resp.HasBody() {
		return fmt.Errorf("Prometheus response is empty: %s", resp.Describe())
	}

	if !validPrometheusExposition(resp.Text()) {
		return fmt.Errorf("response is not a populated Prometheus exposition: %s", resp.Describe())
	}
	return nil
}

// responseContainsMetric verifies that a named Prometheus metric family is
// present rather than matching the name inside an unrelated label or value.
func (b *Base) responseContainsMetric(ctx context.Context, name string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	name, err = stepscommon.Expand(ctx, name)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("Prometheus metric name must not be empty")
	}
	if prometheusMetricPresent(resp.Text(), name) {
		return nil
	}
	return fmt.Errorf("Prometheus metric %q was not found: %s", name, resp.Describe())
}

func validPrometheusExposition(body string) bool {
	hasMetadata, hasSample := false, false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "# HELP ") || strings.HasPrefix(line, "# TYPE ") {
			hasMetadata = true
			continue
		}
		if !strings.HasPrefix(line, "#") {
			hasSample = true
		}
	}
	return hasMetadata && hasSample
}

func prometheusMetricPresent(body, name string) bool {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# HELP "+name+" ") ||
			strings.HasPrefix(line, "# TYPE "+name+" ") ||
			strings.HasPrefix(line, name+"{") ||
			strings.HasPrefix(line, name+" ") {
			return true
		}
	}
	return false
}

// sendRequestOnListener invokes a data-plane path once on the gateway's HTTP listener, or on
// its HTTPS listener when overHTTPS is non-empty.
func (b *Base) sendRequestOnListener(ctx context.Context, method, overHTTPS, path string) error {
	if overHTTPS == "" {
		return b.sendRequest(ctx, method, path)
	}
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURLOn("https", resolved)
	if err != nil {
		return err
	}
	method = strings.ToUpper(method)
	if _, err := b.gatewayTLSFunnel.Send(ctx, httpx.Request{
		Method: method, URL: url,
		Headers: b.scenarioHeaders(ctx),
		Host:    b.requestHost(ctx),
	}); err != nil {
		return fmt.Errorf("invoking %s %s: %w", method, url, err)
	}
	return nil
}

// sendRequest invokes a data-plane path once, without retrying.
func (b *Base) sendRequest(ctx context.Context, method, path string) error {
	return b.sendRequestWithBody(ctx, method, path, nil)
}

// sendRequestWithBody invokes a data-plane path once, with a body when one is given.
func (b *Base) sendRequestWithBody(
	ctx context.Context, method, path string, body *godog.DocString,
) error {
	return b.sendRequestWithHeaders(ctx, method, path, body, nil)
}

// sendSizedJSONBody invokes a data-plane path once with a JSON body of exactly size bytes, for
// scenarios whose subject is the body's size - a multi-MiB payload no feature file can hold inline.
func (b *Base) sendSizedJSONBody(ctx context.Context, method, path string, size int) error {
	payload, err := sizedJSONBody(size)
	if err != nil {
		return err
	}
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}
	headers := b.scenarioHeaders(ctx)
	if headers["Content-Type"] == "" {
		headers["Content-Type"] = "application/json"
	}
	return b.invokeWith(ctx, strings.ToUpper(method), url, headers, payload)
}

// sizedJSONBody returns {"data":"aaa…"} padded to exactly size bytes.
func sizedJSONBody(size int) ([]byte, error) {
	const prefix, suffix = `{"data":"`, `"}`
	padding := size - len(prefix) - len(suffix)
	if padding < 0 {
		return nil, fmt.Errorf("a JSON body needs at least %d bytes, got %d", len(prefix)+len(suffix), size)
	}
	return []byte(prefix + strings.Repeat("a", padding) + suffix), nil
}

// sendRequestWithHeaders invokes a data-plane path with scenario and request-specific headers.
func (b *Base) sendRequestWithHeaders(
	ctx context.Context, method, path string, body *godog.DocString, extra map[string]string,
) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}

	headers := b.scenarioHeaders(ctx)
	for name, value := range extra {
		headers[name] = value
	}
	payload, err := b.expandBody(ctx, body, headers)
	if err != nil {
		return err
	}

	return b.invokeWith(ctx, strings.ToUpper(method), url, headers, payload)
}

// sendRepeated invokes a data-plane path n times, without retrying.
//
// Each call publishes, so the assertions that follow see the LAST response — which is what the
// counted rate-limit scenarios check: n requests to exhaust a quota, then the status of the nth.
// Any header the scenario set applies to every one of them, like a single send.
func (b *Base) sendRepeated(ctx context.Context, n int, method, path string) error {
	return b.sendRepeatedWithBody(ctx, n, method, path, nil)
}

// sendRepeatedWithBody sends the same request n times, with a body when one is given, and
// publishes the last response. A health rule that grades a target over a window of requests
// needs the window driven rather than one request sent, and the requests have to carry the
// body the policy reads the model from.
func (b *Base) sendRepeatedWithBody(
	ctx context.Context, n int, method, path string, body *godog.DocString,
) error {
	if n <= 0 {
		return fmt.Errorf("the request count must be positive, got %d", n)
	}
	for i := 0; i < n; i++ {
		if err := b.sendRequestWithBody(ctx, method, path, body); err != nil {
			return fmt.Errorf("request %d of %d: %w", i+1, n, err)
		}
	}
	return nil
}

// sendUntilStatus invokes a data-plane path until it answers with the wanted status.
func (b *Base) sendUntilStatus(ctx context.Context, method, path string, want int) error {
	return b.sendUntilStatusWithBody(ctx, method, path, want, nil)
}

func (b *Base) expandBody(ctx context.Context, body *godog.DocString, headers map[string]string) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	content, err := stepscommon.Expand(ctx, body.Content)
	if err != nil {
		return nil, err
	}
	if headers["Content-Type"] == "" {
		headers["Content-Type"] = "application/json"
	}
	return []byte(content), nil
}

// sendUntilStatusWithBody polls a data-plane path, with a body when one is given, until it answers with the wanted status.
func (b *Base) sendUntilStatusWithBody(
	ctx context.Context, method, path string, want int, body *godog.DocString,
) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}

	headers := b.scenarioHeaders(ctx)
	payload, err := b.expandBody(ctx, body, headers)
	if err != nil {
		return err
	}

	return stepscommon.AwaitResponse(ctx,
		func(ctx context.Context) (*httpx.Response, error) {
			response, sendErr := b.funnel.Send(ctx, httpx.Request{
				Method: strings.ToUpper(method), URL: url, Body: payload, Headers: headers,
				// Empty when the scenario set no host, and the client drops an empty value,
				// so this honours a sticky host without imposing one.
				Host: b.requestHost(ctx),
			})
			if sendErr != nil {
				return nil, retry.Transient(sendErr)
			}
			return response, nil
		},
		func(r *httpx.Response) bool { return r != nil && r.StatusCode == want },
		fmt.Sprintf("waiting for %s %s to return %d", strings.ToUpper(method), url, want))
}

func (b *Base) sendUntilStatusOneOf(ctx context.Context, method, path string, wantA, wantB int) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}
	headers := b.scenarioHeaders(ctx)
	return stepscommon.AwaitResponse(ctx, func(ctx context.Context) (*httpx.Response, error) {
		resp, sendErr := b.funnel.Send(ctx, httpx.Request{
			Method: strings.ToUpper(method), URL: url, Headers: headers, Host: b.requestHost(ctx),
		})
		if sendErr != nil {
			return nil, retry.Transient(sendErr)
		}
		return resp, nil
	}, func(resp *httpx.Response) bool {
		return resp != nil && (resp.StatusCode == wantA || resp.StatusCode == wantB)
	}, fmt.Sprintf("waiting for %s %s to return %d or %d", strings.ToUpper(method), url, wantA, wantB))
}

func (b *Base) sendUntilStatusAt(ctx context.Context, method, ordinalWord, path string, want int) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURLAt(ordinalWord, resolved)
	if err != nil {
		return err
	}
	headers := b.scenarioHeaders(ctx)
	return stepscommon.AwaitResponse(ctx, func(ctx context.Context) (*httpx.Response, error) {
		resp, sendErr := b.funnel.Send(ctx, httpx.Request{
			Method: strings.ToUpper(method), URL: url, Headers: headers, Host: b.requestHost(ctx),
		})
		if sendErr != nil {
			return nil, retry.Transient(sendErr)
		}
		return resp, nil
	}, func(resp *httpx.Response) bool {
		return resp != nil && resp.StatusCode == want
	}, fmt.Sprintf("waiting for %s %s to return %d", strings.ToUpper(method), url, want))
}

// neverStatusWindow is how long a gateway must keep refusing a status. Callers first prove
// a positive deployment reached a gateway, so the window only has to outlast a delayed one.
const neverStatusWindow = 15 * time.Second

// sendNeverStatusAt polls a gateway replica's data plane for the whole window and fails the
// moment it answers with the forbidden status.
func (b *Base) sendNeverStatusAt(ctx context.Context, method, ordinalWord, path string, forbidden int) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if ordinalWord != "" {
		url, err = b.gatewayURLAt(ordinalWord, resolved)
	}
	if err != nil {
		return err
	}
	headers := b.scenarioHeaders(ctx)
	_, err = retry.Never(ctx, retry.Options{Interval: time.Second}, neverStatusWindow,
		func(ctx context.Context) (*httpx.Response, error) {
			resp, sendErr := b.funnel.Send(ctx, httpx.Request{
				Method: strings.ToUpper(method), URL: url, Headers: headers, Host: b.requestHost(ctx),
			})
			if sendErr != nil {
				return nil, retry.Transient(sendErr)
			}
			return resp, nil
		}, func(resp *httpx.Response) bool {
			return resp != nil && resp.StatusCode == forbidden
		})
	if err != nil {
		return fmt.Errorf("checking that %s %s never returns %d: %w", strings.ToUpper(method), url, forbidden, err)
	}
	return nil
}

// sendUntilTimedOut polls a data-plane path until it fails with the wanted status AND its
// elapsed time proves the configured timeout value is what is actually being enforced, rather
// than accepting the first response with a matching status regardless of cause. A route whose
// cluster has not yet fully converged can answer with the right status well before the real
// timeout value elapses (e.g. still on a shorter default connect timeout, or not yet
// resolvable at all); retrying through that here means the assertion never depends on a
// separate, unrelated readiness signal to rule it out beforehand.
func (b *Base) sendUntilTimedOut(ctx context.Context, method, path, wantSeconds string, wantStatus int) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}
	want, err := parseSeconds(wantSeconds)
	if err != nil {
		return err
	}
	floor := time.Duration(want * (1 - elapsedTolerance) * float64(time.Second))
	headers := b.scenarioHeaders(ctx)

	return stepscommon.AwaitResponse(ctx,
		func(ctx context.Context) (*httpx.Response, error) {
			response, sendErr := b.funnel.Send(ctx, httpx.Request{
				Method: strings.ToUpper(method), URL: url, Headers: headers,
				Host: b.requestHost(ctx),
			})
			if sendErr != nil {
				return nil, retry.Transient(sendErr)
			}
			return response, nil
		},
		func(r *httpx.Response) bool {
			return r != nil && r.StatusCode == wantStatus && r.Elapsed >= floor
		},
		fmt.Sprintf("waiting for %s %s to time out after %ss with status %d",
			strings.ToUpper(method), url, wantSeconds, wantStatus))
}

// sendUntilHeader polls a data-plane path until a response header carries the wanted value.
//
// The companion to sendUntilStatus, for a fact a status cannot express. A status poll sees 200
// both before and after a policy update, so it cannot tell which configuration is serving; a
// header can. X-RateLimit-Limit reports the CONFIGURED limit and X-RateLimit-Remaining the
// consumption, so polling either distinguishes "the engine is still on the pre-update config"
// from "the new one is live".
//
// Costs exactly one request against whatever bucket is live once the condition holds. Polls
// taken before that are charged to the OLD bucket, so they spend nothing the scenario counts.
func (b *Base) sendUntilHeader(ctx context.Context, method, path, name, want string) error {
	return b.sendUntilHeaderWithBody(ctx, method, path, name, want, nil)
}

// sendUntilHeaderWithBody polls a data-plane path, with a body when one is given, until a
// response header carries the wanted value. See sendUntilHeader for why a header (rather than a
// status) is the right condition for this class of wait.
func (b *Base) sendUntilHeaderWithBody(
	ctx context.Context, method, path, name, want string, body *godog.DocString,
) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}
	wantValue, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	headers := b.scenarioHeaders(ctx)
	payload, err := b.expandBody(ctx, body, headers)
	if err != nil {
		return err
	}

	return stepscommon.AwaitResponse(ctx,
		func(ctx context.Context) (*httpx.Response, error) {
			response, sendErr := b.funnel.Send(ctx, httpx.Request{
				Method: strings.ToUpper(method), URL: url, Body: payload, Headers: headers,
				Host: b.requestHost(ctx),
			})
			if sendErr != nil {
				return nil, retry.Transient(sendErr)
			}
			return response, nil
		},
		// Get is case-insensitive per RFC 7230, matching responseHeaderEquals.
		func(r *httpx.Response) bool { return r != nil && r.Headers.Get(name) == wantValue },
		fmt.Sprintf("waiting for %s %s to answer with header %s: %q",
			strings.ToUpper(method), url, name, wantValue))
}

// sendUntilJSONFieldStringLength polls a data-plane path, with a body, until a JSON response
// field's string length compares to a threshold as directed ("less than" or "greater than").
//
// The companion to sendUntilHeader for a body-mutating policy (compression, decoration) that has
// no distinguishing response header: a status poll sees 200 both before and after the policy
// takes effect on a route, and the un-mutated body is itself valid JSON, so only the field's
// actual length tells "the engine is still on the pre-update config" from "the new one is live".
func (b *Base) sendUntilJSONFieldStringLength(
	ctx context.Context, method, path, field, comparison string, threshold int, body *godog.DocString,
) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}
	headers := b.scenarioHeaders(ctx)
	payload, err := b.expandBody(ctx, body, headers)
	if err != nil {
		return err
	}

	return stepscommon.AwaitResponse(ctx,
		func(ctx context.Context) (*httpx.Response, error) {
			response, sendErr := b.funnel.Send(ctx, httpx.Request{
				Method: strings.ToUpper(method), URL: url, Body: payload, Headers: headers,
				Host: b.requestHost(ctx),
			})
			if sendErr != nil {
				return nil, retry.Transient(sendErr)
			}
			return response, nil
		},
		func(r *httpx.Response) bool {
			if r == nil || r.StatusCode != 200 {
				return false
			}
			var doc map[string]interface{}
			if json.Unmarshal(r.Body, &doc) != nil {
				return false
			}
			got, ok := traverseJSON(doc, field)
			if !ok {
				return false
			}
			str, ok := got.(string)
			if !ok {
				return false
			}
			switch comparison {
			case "less than":
				return len(str) < threshold
			case "greater than":
				return len(str) > threshold
			default:
				return false
			}
		},
		fmt.Sprintf("waiting for %s %s to answer with JSON field %q length %s %d",
			strings.ToUpper(method), url, field, comparison, threshold))
}

// sendUntilBodyContains polls a data-plane path, with a body, until the response body contains
// the wanted substring.
//
// A length-based wait (sendUntilJSONFieldStringLength) cannot distinguish every stale-config
// state from a live one: a light-touch transform can drop a few words while barely moving the
// overall length, leaving a length check satisfied against wording that has not actually
// changed to what the scenario expects next. A substring check catches that case.
func (b *Base) sendUntilBodyContains(ctx context.Context, method, path, want string, body *godog.DocString) error {
	return b.sendUntilStatusAndBodyContains(ctx, method, path, 200, want, body)
}

// sendUntilStatusAndBodyContains polls until a response has the given status and carries
// want, telling apart two answers that share a status — e.g. an upstream's 401 from the
// gateway's own while a new consumer key is still propagating.
func (b *Base) sendUntilStatusAndBodyContains(
	ctx context.Context, method, path string, status int, want string, body *godog.DocString,
) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}
	wantValue, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	headers := b.scenarioHeaders(ctx)
	payload, err := b.expandBody(ctx, body, headers)
	if err != nil {
		return err
	}

	return stepscommon.AwaitResponse(ctx,
		func(ctx context.Context) (*httpx.Response, error) {
			response, sendErr := b.funnel.Send(ctx, httpx.Request{
				Method: strings.ToUpper(method), URL: url, Body: payload, Headers: headers,
				Host: b.requestHost(ctx),
			})
			if sendErr != nil {
				return nil, retry.Transient(sendErr)
			}
			return response, nil
		},
		func(r *httpx.Response) bool {
			return r != nil && r.StatusCode == status && strings.Contains(string(r.Body), wantValue)
		},
		fmt.Sprintf("waiting for %s %s to answer %d with a body containing %q",
			strings.ToUpper(method), url, status, wantValue))
}

func (b *Base) statusCodeIs(ctx context.Context, want int) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if resp.StatusCode != want {
		// The exact value, never a widened range: a permissive check swallows a regression
		// that returns a different code in the same class.
		return fmt.Errorf("expected status %d, got %s", want, resp.Describe())
	}
	return nil
}

// responseShapeIs asserts the body has the named shape. The regex enumerates the shapes, so an
// unknown one is an undefined step rather than a silent pass.
func (b *Base) responseShapeIs(ctx context.Context, shape string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	switch shape {
	case "valid JSON":
		// Not gated on success: a negative scenario asserts the ERROR body is well-formed JSON.
		if !resp.HasBody() {
			return fmt.Errorf("expected a JSON body, got none: %s", resp.Describe())
		}
		var parsed any
		if err := json.Unmarshal(resp.Body, &parsed); err != nil {
			return fmt.Errorf("response is not valid JSON: %w (%s)", err, resp.Describe())
		}
	case "empty":
		// Distinct from containing the empty string, which every response satisfies.
		if len(resp.Body) != 0 {
			return fmt.Errorf("expected an empty body, got %d bytes: %s", len(resp.Body), resp.Describe())
		}
	default:
		return fmt.Errorf("unknown response shape %q", shape)
	}
	return nil
}

// responseBodyIs asserts the whole body equals the given text, byte for byte.
func (b *Base) responseBodyIs(ctx context.Context, want *godog.DocString) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	expected, err := stepscommon.Expand(ctx, want.Content)
	if err != nil {
		return err
	}
	// No trimming: a body that gained or lost surrounding whitespace changed, and this step
	// exists precisely to catch what a substring match cannot.
	if got := resp.Text(); got != expected {
		return fmt.Errorf("expected the body to be %q, got %q (%s)", expected, got, resp.Describe())
	}
	return nil
}

// responseContains asserts the value appears somewhere in the body.
//
// Deliberately whole-body, and kept for the cases a field path cannot state: presence of a
// resource in a collection whose element order is not stable — /config_dump reorders its apis[]
// between runs, and /rest-apis is shared by every runner in the block. Prefer
// `the JSON response field "..." should be` wherever the path is stable.
func (b *Base) responseContains(ctx context.Context, want string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	resolved, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	if !strings.Contains(resp.Text(), resolved) {
		return fmt.Errorf("expected the body to contain %q, got %s", resolved, resp.Describe())
	}
	return nil
}

// responseNotContains asserts the value appears NOWHERE in the body.
//
// Whole-body by necessity, not convenience: the scenarios using it check that a masked PII value
// or a resolved secret never surfaces, and the whole risk is it appearing in a field nobody
// thought to name. A field-path equivalent would only prove the one place checked is clean.
func (b *Base) responseNotContains(ctx context.Context, unwanted string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	resolved, err := stepscommon.Expand(ctx, unwanted)
	if err != nil {
		return err
	}
	if strings.Contains(resp.Text(), resolved) {
		return fmt.Errorf("expected the body NOT to contain %q, got %s", resolved, resp.Describe())
	}
	return nil
}

func (b *Base) jsonFieldExists(ctx context.Context, field string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var data map[string]any
	if err := json.Unmarshal(resp.Body, &data); err != nil {
		return fmt.Errorf("parsing the response as JSON: %w (%s)", err, resp.Describe())
	}
	if _, ok := traverseJSON(data, field); !ok {
		// Name the places that key DOES occur. A path is easy to get wrong by a level, and
		// "it does not exist" sends you reading the whole body to find out it was nested.
		if where := keyPaths(data, "", field); len(where) > 0 {
			return fmt.Errorf("expected field %q to exist; the response carries that key at %v (%s)",
				field, where, resp.Describe())
		}
		return fmt.Errorf("expected field %q to exist, got %s", field, resp.Describe())
	}
	return nil
}

// keyPaths lists every dotted path whose final segment is name.
func keyPaths(node any, path, name string) []string {
	var out []string
	switch v := node.(type) {
	case map[string]any:
		for k, child := range v {
			p := k
			if path != "" {
				p = path + "." + k
			}
			if k == name {
				out = append(out, p)
			}
			out = append(out, keyPaths(child, p, name)...)
		}
	case []any:
		for i, child := range v {
			out = append(out, keyPaths(child, fmt.Sprintf("%s[%d]", path, i), name)...)
		}
	}
	return out
}

// jsonFieldExists asserts a field is present, whatever its value.
// jsonFieldAbsent asserts a dotted path is NOT present in the response.
//
// Absent, not merely empty. The scenarios using this check that a secret's resolved value never
// appears in a management-API response at all — a field present with an empty string would mean
// the product knows about the value and chose to blank it, which is a different and weaker
// guarantee than never exposing the field.
func (b *Base) jsonFieldAbsent(ctx context.Context, field string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var data map[string]any
	if err := json.Unmarshal(resp.Body, &data); err != nil {
		return fmt.Errorf("parsing the response as JSON: %w (%s)", err, resp.Describe())
	}
	if v, ok := traverseJSON(data, field); ok {
		return fmt.Errorf("expected field %q to be absent, but it is present with value %v (%s)",
			field, v, resp.Describe())
	}
	return nil
}

// jsonFieldIsNull asserts the field is present and holds JSON null, which the text "null" does not.
func (b *Base) jsonFieldIsNull(ctx context.Context, field string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return fmt.Errorf("response is not a JSON object: %w (%s)", err, resp.Describe())
	}
	got, present := traverseJSON(doc, field)
	if !present {
		return fmt.Errorf("JSON field %q is absent from %s", field, resp.Describe())
	}
	if got != nil {
		return fmt.Errorf("JSON field %q is %v (%T), want null", field, got, got)
	}
	return nil
}

// responseMatchesPattern asserts the body matches a regular expression.
//
// Kept for SET MEMBERSHIP, which no other step expresses: the failover scenarios assert the
// request landed on one of several backups, and which one is genuinely non-deterministic. A
// prefix substring would accept any name sharing the stem, so it is weaker, not equivalent.
func (b *Base) responseMatchesPattern(ctx context.Context, pattern string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return fmt.Errorf("the expected pattern %q is not a valid regular expression: %w", pattern, err)
	}
	if !re.MatchString(resp.Text()) {
		return fmt.Errorf("expected the body to match %q, got %s", pattern, resp.Describe())
	}
	return nil
}

// responseHeaderEquals asserts an exact header value.
func (b *Base) responseHeaderEquals(ctx context.Context, name, want string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	resolved, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	// http.Header.Get is case-insensitive per RFC 7230, which is what a test asserting on a
	// gateway-set header wants: the product may legitimately vary the casing.
	got := resp.Headers.Get(name)
	if got != resolved {
		return fmt.Errorf("expected header %q to be %q, got %q (%s)",
			name, resolved, got, resp.Describe())
	}
	return nil
}

// responseHeaderContains asserts a header value contains a substring.
//
// Separate from an exact match because several headers are compound — a Content-Type with a
// charset, a Location with a generated path — and asserting the whole value would make the
// test brittle against parts the scenario is not about.
func (b *Base) responseHeaderContains(ctx context.Context, name, want string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	resolved, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	got := resp.Headers.Get(name)
	if !strings.Contains(got, resolved) {
		return fmt.Errorf("expected header %q to contain %q, got %q (%s)",
			name, resolved, got, resp.Describe())
	}
	return nil
}

// responseHeaderNotContains asserts that a header does not carry a sensitive or disallowed
// marker while allowing unrelated response metadata to vary.
func (b *Base) responseHeaderNotContains(ctx context.Context, name, want string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	resolved, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	got := resp.Headers.Get(name)
	if strings.Contains(got, resolved) {
		return fmt.Errorf("expected header %q not to contain %q, got %q (%s)",
			name, resolved, got, resp.Describe())
	}
	return nil
}

// responseHeaderNotEquals asserts a header does not carry one exact value, such as a validator
// that must have changed. An absent header passes; pair it with a presence assertion when the
// header must also be sent.
func (b *Base) responseHeaderNotEquals(ctx context.Context, name, unwanted string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	resolved, err := stepscommon.Expand(ctx, unwanted)
	if err != nil {
		return err
	}
	if got := resp.Headers.Get(name); got == resolved {
		return fmt.Errorf("expected header %q not to be %q, but it is (%s)", name, resolved, resp.Describe())
	}
	return nil
}

// responseHeaderMatchesPattern asserts a response header against an expanded regular expression.
func (b *Base) responseHeaderMatchesPattern(ctx context.Context, name, pattern string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	resolved, err := stepscommon.Expand(ctx, pattern)
	if err != nil {
		return err
	}
	re, err := regexp.Compile(resolved)
	if err != nil {
		return fmt.Errorf("expected header %q pattern %q is invalid: %w", name, resolved, err)
	}
	got := resp.Headers.Get(name)
	if !re.MatchString(got) {
		return fmt.Errorf("expected header %q to match %q, got %q (%s)",
			name, resolved, got, resp.Describe())
	}
	return nil
}

// responseHeaderPresence asserts a header was or was not sent. The regex enumerates the two
// spellings, so a typo is an undefined step rather than a silent pass.
//
// Raw map lookup with textproto canonicalisation rather than Header.Get, which cannot express
// this: Get returns "" both for a header that is absent and for one sent with an empty value, so
// a header sent as "X-Foo:" must still count as present. Canonicalising matches Get's
// case-insensitivity, because the product may legitimately vary casing and neither branch may
// pass merely because it did.
func (b *Base) responseHeaderPresence(ctx context.Context, name, presence string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	values, present := resp.Headers[textproto.CanonicalMIMEHeaderKey(name)]
	switch presence {
	case "exist":
		if !present {
			return fmt.Errorf("expected header %q to be present, and it was not sent (%s)",
				name, resp.Describe())
		}
	case "not exist":
		if present {
			return fmt.Errorf("expected header %q to be absent, but it was sent as %q (%s)",
				name, strings.Join(values, ", "), resp.Describe())
		}
	default:
		return fmt.Errorf("unknown header presence %q", presence)
	}
	return nil
}

// jsonFieldContains asserts a field's rendered value contains a substring.
func (b *Base) jsonFieldContains(ctx context.Context, field, want string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	resolved, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	var data map[string]any
	if err := json.Unmarshal(resp.Body, &data); err != nil {
		return fmt.Errorf("parsing the response as JSON: %w (%s)", err, resp.Describe())
	}
	value, ok := traverseJSON(data, field)
	if !ok {
		return fmt.Errorf("expected field %q to exist, got %s", field, resp.Describe())
	}
	if got := fmt.Sprintf("%v", value); !strings.Contains(got, resolved) {
		return fmt.Errorf("expected field %q to contain %q, got %q", field, resolved, got)
	}
	return nil
}

// jsonFieldMatchesPattern asserts a JSON string field matches a regular expression.
func (b *Base) jsonFieldMatchesPattern(ctx context.Context, field, pattern string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	resolved, err := stepscommon.Expand(ctx, pattern)
	if err != nil {
		return err
	}
	re, err := regexp.Compile(resolved)
	if err != nil {
		return fmt.Errorf("the expected pattern %q is not a valid regular expression: %w", resolved, err)
	}
	value, err := jsonStringField(resp.Body, field)
	if err != nil {
		return err
	}
	if !re.MatchString(value) {
		return fmt.Errorf("expected JSON field %q to match %q, got %q", field, resolved, value)
	}
	return nil
}

// jsonFieldContainsBefore asserts both strings occur in a JSON string field in the stated order.
func (b *Base) jsonFieldContainsBefore(ctx context.Context, field, first, second string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	first, err = stepscommon.Expand(ctx, first)
	if err != nil {
		return err
	}
	second, err = stepscommon.Expand(ctx, second)
	if err != nil {
		return err
	}
	value, err := jsonStringField(resp.Body, field)
	if err != nil {
		return err
	}
	// Search for the second value only beyond the first match: indexing both from the start
	// reports "out of order" for a field that repeats the second value on either side of the
	// first, even though an in-order occurrence exists.
	firstIndex := strings.Index(value, first)
	if firstIndex < 0 || !strings.Contains(value[firstIndex+len(first):], second) {
		return fmt.Errorf("JSON field %q does not contain the requested values in order", field)
	}
	return nil
}

// jsonFieldGreaterThan asserts a numeric field exceeds a threshold.
//
// A LOWER bound rather than an equality check, deliberately: these counts are totals across
// everything the engine currently holds, and runners share a gateway, so an exact number would
// depend on what another runner deployed a moment earlier.
func (b *Base) jsonFieldGreaterThan(ctx context.Context, path string, threshold int) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var doc map[string]interface{}
	if err := json.Unmarshal([]byte(resp.Body), &doc); err != nil {
		return fmt.Errorf("response is not valid JSON: %w", err)
	}
	got, ok := traverseJSON(doc, path)
	if !ok {
		return fmt.Errorf("no field %q in the response", path)
	}
	num, ok := got.(float64)
	if !ok {
		return fmt.Errorf("field %q is %v, which is not a number", path, got)
	}
	if int(num) <= threshold {
		return fmt.Errorf("expected %q to be greater than %d, got %v", path, threshold, num)
	}
	return nil
}

// jsonFieldArrayLength asserts an array field contains exactly the given number of items.
func (b *Base) jsonFieldArrayLength(ctx context.Context, path string, want int) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var doc map[string]interface{}
	if err := json.Unmarshal([]byte(resp.Body), &doc); err != nil {
		return fmt.Errorf("response is not valid JSON: %w", err)
	}
	got, ok := traverseJSON(doc, path)
	if !ok {
		return fmt.Errorf("no field %q in the response", path)
	}
	arr, ok := got.([]interface{})
	if !ok {
		return fmt.Errorf("field %q is %v, which is not an array", path, got)
	}
	if len(arr) != want {
		return fmt.Errorf("expected %q to have %d items, got %d", path, want, len(arr))
	}
	return nil
}

// jsonFieldStringLength asserts a string field's length compares to a threshold as directed
// ("less than" or "greater than"). Used to assert a transformation shortened or left alone a
// field's content without pinning the exact output, which would be brittle against a
// non-deterministic compressor/tokenizer.
func (b *Base) jsonFieldStringLength(ctx context.Context, path, comparison string, threshold int) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return fmt.Errorf("response is not valid JSON: %w (%s)", err, resp.Describe())
	}
	got, ok := traverseJSON(doc, path)
	if !ok {
		return fmt.Errorf("no field %q in the response: %s", path, resp.Describe())
	}
	str, ok := got.(string)
	if !ok {
		return fmt.Errorf("field %q is %v, which is not a string", path, got)
	}
	length := len(str)
	switch comparison {
	case "less than":
		if length >= threshold {
			return fmt.Errorf("expected %q length to be less than %d, got %d", path, threshold, length)
		}
	case "greater than":
		if length <= threshold {
			return fmt.Errorf("expected %q length to be greater than %d, got %d", path, threshold, length)
		}
	default:
		return fmt.Errorf("unknown length comparison %q", comparison)
	}
	return nil
}

// echoedHeaderEquals asserts the gateway forwarded a header upstream with a given value.
func (b *Base) echoedHeaderEquals(ctx context.Context, name, want string) error {
	return b.assertEchoedHeader(ctx, name, want)
}

// echoedHeaderEqualsDoc is echoedHeaderEquals with the expected value in a docstring.
//
// Exists because a quoted capture cannot carry a double quote, and the value that most needs
// asserting here is precisely one full of awkward characters: the scenario feeding a secret
// containing a backslash and embedded quotes through to an upstream Authorization header. The
// quoted form would force that expectation to be trimmed to something the regex tolerates,
// which would retire the injection case while appearing to keep it.
//
// The docstring is compared verbatim apart from a trailing newline, which the Gherkin parser
// adds and no header ever carries.
func (b *Base) echoedHeaderEqualsDoc(ctx context.Context, name string, want *godog.DocString) error {
	return b.assertEchoedHeader(ctx, name, strings.TrimRight(want.Content, "\n"))
}

// echoedHeaderAbsent asserts the gateway did NOT forward a header upstream.
func (b *Base) echoedHeaderAbsent(ctx context.Context, name string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	headers, err := echoedHeaders(resp)
	if err != nil {
		return err
	}
	if value, found := lookupEchoed(headers, name); found {
		return fmt.Errorf("expected echoed header %q to be absent, got %v", name, value)
	}
	return nil
}

func (b *Base) assertEchoedHeader(ctx context.Context, name, want string) error {
	values, resolved, err := b.echoedHeaderValues(ctx, name, want)
	if err != nil {
		return err
	}
	if len(values) != 1 || values[0] != resolved {
		return fmt.Errorf("expected echoed header %q to be exactly %q, got %q", name, resolved, values)
	}
	return nil
}

// echoedHeaderContains asserts the gateway forwarded a header upstream with a value that
// contains the given text.
func (b *Base) echoedHeaderContains(ctx context.Context, name, want string) error {
	values, resolved, err := b.echoedHeaderValues(ctx, name, want)
	if err != nil {
		return err
	}
	for _, value := range values {
		if strings.Contains(value, resolved) {
			return nil
		}
	}
	return fmt.Errorf("expected echoed header %q to contain %q, got %q", name, resolved, values)
}

// echoedHeaderValues returns every value of an echoed header and the expanded expectation.
func (b *Base) echoedHeaderValues(ctx context.Context, name, want string) ([]string, string, error) {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return nil, "", err
	}
	resolved, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return nil, "", err
	}
	headers, err := echoedHeaders(resp)
	if err != nil {
		return nil, "", err
	}
	value, found := lookupEchoed(headers, name)
	if !found {
		return nil, "", fmt.Errorf("expected echoed header %q to exist in response", name)
	}

	// A JSON echo may render a header as a string or an array of values.
	switch v := value.(type) {
	case string:
		return []string{v}, resolved, nil
	case []any:
		if len(v) == 0 {
			return nil, "", fmt.Errorf("expected echoed header %q to hold %q, got empty array", name, resolved)
		}
		values := make([]string, len(v))
		for i, item := range v {
			values[i] = fmt.Sprintf("%v", item)
		}
		return values, resolved, nil
	default:
		return nil, "", fmt.Errorf("expected echoed header %q to be string or array, got %T", name, value)
	}
}

// echoedHeaders pulls the request headers the backend reflected back in its JSON body.
//
// These assert on what the GATEWAY SENT UPSTREAM, not on what it returned downstream — which
// is the only way to test a policy that adds or removes a request header. Two response shapes
// are supported because the backend may nest them under
// Request.Header, other echo backends use a top-level "headers".
func echoedHeaders(resp *httpx.Response) (map[string]any, error) {
	var data map[string]any
	if err := json.Unmarshal(resp.Body, &data); err != nil {
		return nil, fmt.Errorf("parsing the echoed response as JSON: %w (%s)", err, resp.Describe())
	}
	if request, ok := data["Request"].(map[string]any); ok {
		if header, ok := request["Header"].(map[string]any); ok {
			return header, nil
		}
	}
	if headers, ok := data["headers"].(map[string]any); ok {
		return headers, nil
	}
	return nil, fmt.Errorf("the response carries no echoed headers: %s", resp.Describe())
}

// lookupEchoed finds a header case-insensitively, as HTTP requires.
func lookupEchoed(headers map[string]any, name string) (any, bool) {
	want := strings.ToLower(name)
	for k, v := range headers {
		if strings.ToLower(k) == want {
			return v, true
		}
	}
	return nil, false
}

// jsonFieldIs asserts the field at a dotted path holds exactly the given value.
func (b *Base) jsonFieldIs(ctx context.Context, field, want string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if !resp.HasBody() {
		return fmt.Errorf("reading JSON field %s: response has no body: %s", field, resp.Describe())
	}
	var doc map[string]any
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return fmt.Errorf("response is not a JSON object: %w (%s)", err, resp.Describe())
	}
	expected, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	got, present := traverseJSON(doc, field)
	if !present {
		return fmt.Errorf("JSON field %q is absent from %s", field, resp.Describe())
	}
	gotText := fmt.Sprintf("%v", got)
	if got == nil {
		gotText = "null"
	}
	if gotText != expected {
		return fmt.Errorf("JSON field %q: expected %q, got %q: %s",
			field, expected, gotText, resp.Describe())
	}
	return nil
}

// jsonFieldNotEqual asserts a non-empty string field differs from a context-expanded value.
// Its errors intentionally omit both values because callers commonly compare credentials.
func (b *Base) jsonFieldNotEqual(ctx context.Context, field, want string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if !resp.HasBody() {
		return fmt.Errorf("reading JSON field %s: response has no body", field)
	}
	expected, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return fmt.Errorf("response is not a JSON object while reading field %q: %w", field, err)
	}
	got, present := traverseJSON(doc, field)
	if !present {
		return fmt.Errorf("JSON field %q is absent", field)
	}
	gotText, ok := got.(string)
	if !ok || strings.TrimSpace(gotText) == "" {
		return fmt.Errorf("JSON field %q is not a non-empty string", field)
	}
	if gotText == expected {
		return fmt.Errorf("JSON field %q did not change", field)
	}
	return nil
}

// jsonFieldIsDoc is jsonFieldIs for a value a Gherkin string cannot hold.
//
// The quoted form stops at the first `"`, so any field carrying JSON — an echoed request body,
// for instance — or spanning lines is only expressible as a DocString.
func (b *Base) jsonFieldIsDoc(ctx context.Context, field string, want *godog.DocString) error {
	return b.jsonFieldIs(ctx, field, want.Content)
}

// jsonFieldIsNumber asserts the field at a dotted path holds exactly the given number.
func (b *Base) jsonFieldIsNumber(ctx context.Context, field string, want int) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if !resp.HasBody() {
		return fmt.Errorf("reading JSON field %s: response has no body: %s", field, resp.Describe())
	}
	var doc map[string]any
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return fmt.Errorf("response is not a JSON object: %w (%s)", err, resp.Describe())
	}
	got, present := traverseJSON(doc, field)
	if !present {
		return fmt.Errorf("JSON field %q is absent from %s", field, resp.Describe())
	}
	// encoding/json decodes every JSON number to float64, so anything else is a TYPE mismatch,
	// not a value mismatch. Saying which one it is matters: a count that became the string "1"
	// is a contract change, and stringifying both sides would hide it.
	num, ok := got.(float64)
	if !ok {
		return fmt.Errorf("JSON field %q holds %v (%T), not a number: %s",
			field, got, got, resp.Describe())
	}
	if num != float64(want) {
		return fmt.Errorf("JSON field %q: expected %d, got %v: %s", field, want, num, resp.Describe())
	}
	return nil
}

// jsonFieldIsBool asserts the field at a dotted path holds the given JSON boolean, not a
// string spelling it.
func (b *Base) jsonFieldIsBool(ctx context.Context, field, want string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return fmt.Errorf("response is not a JSON object: %w (%s)", err, resp.Describe())
	}
	got, present := traverseJSON(doc, field)
	if !present {
		return fmt.Errorf("JSON field %q is absent from %s", field, resp.Describe())
	}
	value, ok := got.(bool)
	if !ok {
		return fmt.Errorf("JSON field %q holds %v (%T), not a boolean: %s", field, got, got, resp.Describe())
	}
	if value != (want == "true") {
		return fmt.Errorf("JSON field %q: expected %s, got %t: %s", field, want, value, resp.Describe())
	}
	return nil
}

// storeJSONField stores a string field from the published JSON response in runner-local context.
func (b *Base) storeJSONField(ctx context.Context, field, key string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("cannot store a JSON field with an empty key")
	}
	textValue, err := jsonStringField(resp.Body, field)
	if err != nil {
		return fmt.Errorf("reading JSON field %q: %w (%s)", field, err, resp.Describe())
	}
	local, ok := tcontext.LocalOf(ctx)
	if !ok || local == nil {
		return fmt.Errorf("cannot store JSON field %q without runner context", field)
	}
	local.Set(key, textValue)
	return nil
}

// storeResponseBody stores the published response body, byte for byte, in runner-local context,
// so a later response can be compared with it exactly through "the response body should be:".
func (b *Base) storeResponseBody(ctx context.Context, key string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("cannot store a response body with an empty key")
	}
	if !resp.HasBody() {
		return fmt.Errorf("cannot store an empty response body as %q: %s", key, resp.Describe())
	}
	local, ok := tcontext.LocalOf(ctx)
	if !ok || local == nil {
		return fmt.Errorf("cannot store a response body without runner context")
	}
	local.Set(key, resp.Text())
	return nil
}

// storeResponseHeader stores one response header value in runner-local context. An absent or
// empty header is an error: storing nothing would make a later comparison against it vacuous.
func (b *Base) storeResponseHeader(ctx context.Context, name, key string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("cannot store a response header with an empty key")
	}
	value := resp.Headers.Get(name)
	if value == "" {
		return fmt.Errorf("cannot store header %q: the response did not send it (%s)", name, resp.Describe())
	}
	local, ok := tcontext.LocalOf(ctx)
	if !ok || local == nil {
		return fmt.Errorf("cannot store a response header without runner context")
	}
	local.Set(key, value)
	return nil
}

// jsonArrayItems decodes the published response and returns the array at a dotted path. An
// empty path names the document itself, for an endpoint whose body is a bare JSON array.
func jsonArrayItems(ctx context.Context, field string) ([]any, *httpx.Response, error) {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return nil, nil, err
	}
	var doc any
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return nil, resp, fmt.Errorf("response is not JSON: %w (%s)", err, resp.Describe())
	}
	value, ok := traverseJSON(doc, field)
	if !ok {
		return nil, resp, fmt.Errorf("JSON field %q is absent from %s", field, resp.Describe())
	}
	items, ok := value.([]any)
	if !ok {
		return nil, resp, fmt.Errorf("JSON field %q holds %T, not an array: %s", field, value, resp.Describe())
	}
	return items, resp, nil
}

// jsonArrayItemsMatching returns the objects in an array whose key field renders as want.
//
// A shared collection — another runner's keys in a user listing, another scenario's deployments —
// has no stable element order, so the item is selected by an identifying field rather than an
// index. Matching compares the rendered value exactly, as jsonFieldIs does.
func jsonArrayItemsMatching(items []any, key, want string) []map[string]any {
	var matched []map[string]any
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		value, ok := traverseJSON(object, key)
		if ok && fmt.Sprintf("%v", value) == want {
			matched = append(matched, object)
		}
	}
	return matched
}

func (b *Base) jsonArrayItemPresence(ctx context.Context, field, presence, key, want string) error {
	expected, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	items, resp, err := jsonArrayItems(ctx, field)
	if err != nil {
		return err
	}
	matched := jsonArrayItemsMatching(items, key, expected)
	switch presence {
	case "contain":
		if len(matched) == 0 {
			return fmt.Errorf("JSON array %q has no item with %q equal to %q: %s", field, key, expected, resp.Describe())
		}
	case "not contain":
		if len(matched) != 0 {
			return fmt.Errorf("JSON array %q has %d item(s) with %q equal to %q: %s", field, len(matched), key, expected, resp.Describe())
		}
	default:
		return fmt.Errorf("unknown array presence %q", presence)
	}
	return nil
}

// jsonArrayItemOrder asserts two items of a JSON array appear in the stated order. It
// compares positions within one response, so items other runners add in between do not
// affect it.
func (b *Base) jsonArrayItemOrder(ctx context.Context, field, firstKey, firstWant, secondKey, secondWant string) error {
	items, resp, err := jsonArrayItems(ctx, field)
	if err != nil {
		return err
	}
	position := func(key, want string) (int, error) {
		expected, err := stepscommon.Expand(ctx, want)
		if err != nil {
			return 0, err
		}
		found := -1
		for i, item := range items {
			if len(jsonArrayItemsMatching([]any{item}, key, expected)) == 1 {
				if found >= 0 {
					return 0, fmt.Errorf("JSON array %q has several items with %q equal to %q: %s", field, key, expected, resp.Describe())
				}
				found = i
			}
		}
		if found < 0 {
			return 0, fmt.Errorf("JSON array %q has no item with %q equal to %q: %s", field, key, expected, resp.Describe())
		}
		return found, nil
	}
	first, err := position(firstKey, firstWant)
	if err != nil {
		return err
	}
	second, err := position(secondKey, secondWant)
	if err != nil {
		return err
	}
	if first >= second {
		return fmt.Errorf("JSON array %q has the %q=%q item at %d, not before the %q=%q item at %d",
			field, firstKey, firstWant, first, secondKey, secondWant, second)
	}
	return nil
}

// jsonArrayItem returns the single array item selected by key; zero or several matches are an
// error, since an assertion against an ambiguous item proves nothing about the intended one.
func jsonArrayItem(ctx context.Context, field, key, want string) (map[string]any, *httpx.Response, error) {
	expected, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return nil, nil, err
	}
	items, resp, err := jsonArrayItems(ctx, field)
	if err != nil {
		return nil, resp, err
	}
	matched := jsonArrayItemsMatching(items, key, expected)
	if len(matched) != 1 {
		return nil, resp, fmt.Errorf("JSON array %q has %d items with %q equal to %q, want exactly one: %s",
			field, len(matched), key, expected, resp.Describe())
	}
	return matched[0], resp, nil
}

func (b *Base) jsonArrayItemFieldIs(ctx context.Context, field, key, keyValue, itemField, want string) error {
	item, resp, err := jsonArrayItem(ctx, field, key, keyValue)
	if err != nil {
		return err
	}
	expected, err := stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	got, ok := traverseJSON(item, itemField)
	if !ok {
		return fmt.Errorf("the selected item of %q has no field %q: %s", field, itemField, resp.Describe())
	}
	gotText := fmt.Sprintf("%v", got)
	if got == nil {
		gotText = "null"
	}
	if gotText != expected {
		return fmt.Errorf("the selected item of %q field %q: expected %q, got %q: %s",
			field, itemField, expected, gotText, resp.Describe())
	}
	return nil
}

func (b *Base) jsonArrayItemFieldAbsent(ctx context.Context, field, key, keyValue, itemField string) error {
	item, resp, err := jsonArrayItem(ctx, field, key, keyValue)
	if err != nil {
		return err
	}
	if got, ok := traverseJSON(item, itemField); ok {
		return fmt.Errorf("the selected item of %q should not have field %q, but it holds %v: %s",
			field, itemField, got, resp.Describe())
	}
	return nil
}

func jsonStringField(body []byte, field string) (string, error) {
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", fmt.Errorf("response is not a JSON object: %w", err)
	}
	value, present := traverseJSON(doc, field)
	if !present {
		return "", fmt.Errorf("JSON field %q is absent", field)
	}
	textValue, ok := value.(string)
	if !ok || strings.TrimSpace(textValue) == "" {
		return "", fmt.Errorf("JSON field %q is not a non-empty string: %v", field, value)
	}
	return textValue, nil
}

// gatewayURL builds a data-plane URL, where deployed APIs are invoked.
func (b *Base) gatewayURL(path string) (string, error) { return b.gatewayURLOn("http", path) }

// gatewayURLOn resolves a path against the named gateway listener endpoint.
func (b *Base) gatewayURLOn(endpoint, path string) (string, error) {
	base, err := b.topo.URL("platform-gateway", endpoint)
	if err != nil {
		return "", err
	}
	if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return base + path, nil
}

func gatewayOrdinal(word string) (int, error) {
	switch word {
	case "first":
		return 0, nil
	case "second":
		return 1, nil
	default:
		return 0, fmt.Errorf("unknown gateway ordinal %q", word)
	}
}

func (b *Base) gatewayURLAt(ordinalWord, path string) (string, error) {
	ordinal, err := gatewayOrdinal(ordinalWord)
	if err != nil {
		return "", err
	}
	base, err := b.topo.URLAt("platform-gateway", ordinal, "http")
	if err != nil {
		return "", err
	}
	if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return base + path, nil
}

func (b *Base) scenarioHeaders(ctx context.Context) map[string]string {
	h := map[string]string{}
	if v, ok := tcontext.Get(ctx, keyAuthHeader); ok {
		if s, ok := v.(string); ok {
			h["Authorization"] = s
		}
	}
	if v, ok := tcontext.Get(ctx, keyExtraHeaders); ok {
		if extra, ok := v.(map[string]string); ok {
			for k, val := range extra {
				h[k] = val
			}
		}
	}
	return h
}

func (b *Base) invokeWith(
	ctx context.Context, method, url string, headers map[string]string, body []byte,
) error {
	_, err := b.funnel.Send(ctx, httpx.Request{
		Method: method, URL: url,
		Headers: headers, Body: body,
		Host: b.requestHost(ctx),
	})
	if err != nil {
		return fmt.Errorf("invoking %s %s: %w", method, url, err)
	}
	return nil
}

// sendCutOffTolerantRequest sends a request that keeps a response whose body ends early
// instead of failing on it. An upstream that commits a 200 and then dies mid-body is a real
// failure shape a proxy cannot rescue, and the partial response is the only evidence of it;
// every other step treats a short body as the transport error it normally is.
func (b *Base) sendCutOffTolerantRequest(ctx context.Context, method, path string) error {
	return b.sendCutOffTolerantRequestWithBody(ctx, method, path, nil)
}

// sendCutOffTolerantRequestWithBody is sendCutOffTolerantRequest with a request body.
func (b *Base) sendCutOffTolerantRequestWithBody(
	ctx context.Context, method, path string, body *godog.DocString,
) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}
	headers := b.scenarioHeaders(ctx)
	payload, err := b.expandBody(ctx, body, headers)
	if err != nil {
		return err
	}
	if _, err := b.funnel.Send(ctx, httpx.Request{
		Method: strings.ToUpper(method), URL: url,
		Headers: headers, Body: payload,
		Host:               b.requestHost(ctx),
		AllowTruncatedBody: true,
	}); err != nil {
		return fmt.Errorf("invoking %s %s: %w", strings.ToUpper(method), url, err)
	}
	return nil
}

// sendUntilCutOff polls a data-plane path, tolerating a short body, until one arrives cut
// off. The companion to sendUntilStatus for an upstream that commits a 200 and then dies: the
// status is 200 whether the route is live yet or not, so only the cut-off says the request
// reached the target rather than a not-found or a cold-start error on the way there.
func (b *Base) sendUntilCutOff(ctx context.Context, method, path string, body *godog.DocString) error {
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}
	headers := b.scenarioHeaders(ctx)
	payload, err := b.expandBody(ctx, body, headers)
	if err != nil {
		return err
	}

	return stepscommon.AwaitResponse(ctx,
		func(ctx context.Context) (*httpx.Response, error) {
			response, sendErr := b.funnel.Send(ctx, httpx.Request{
				Method: strings.ToUpper(method), URL: url, Body: payload, Headers: headers,
				Host:               b.requestHost(ctx),
				AllowTruncatedBody: true,
			})
			if sendErr != nil {
				return nil, retry.Transient(sendErr)
			}
			return response, nil
		},
		func(r *httpx.Response) bool { return r != nil && r.BodyTruncated },
		fmt.Sprintf("waiting for %s %s to answer with a cut-off body", strings.ToUpper(method), url))
}

// abandonedKey records, per scenario, whether the last give-up request was abandoned.
const abandonedKey = "requestAbandoned"

// sendAndGiveUp issues a request and walks away after the given number of milliseconds,
// recording whether the caller left before a response arrived. A scenario about what the
// gateway does once its caller has gone cannot read a response, because by construction there
// is none; this step establishes that the caller really did leave, so the evidence gathered
// afterwards is about an abandoned request rather than a completed one.
func (b *Base) sendAndGiveUp(ctx context.Context, method, path string, afterMs int) error {
	if afterMs <= 0 {
		return fmt.Errorf("the give-up delay must be positive, got %dms", afterMs)
	}
	resolved, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	url, err := b.gatewayURL(resolved)
	if err != nil {
		return err
	}
	headers := b.scenarioHeaders(ctx)

	deadline, cancel := context.WithTimeout(ctx, time.Duration(afterMs)*time.Millisecond)
	defer cancel()
	_, sendErr := b.funnel.Send(deadline, httpx.Request{
		Method: strings.ToUpper(method), URL: url, Headers: headers,
		Host: b.requestHost(ctx),
	})
	// The deadline is the caller leaving, so only a deadline counts as abandonment: any
	// other error is a real failure and must not be read as the scenario's premise holding.
	abandoned := sendErr != nil && errors.Is(deadline.Err(), context.DeadlineExceeded)
	if sendErr != nil && !abandoned {
		return fmt.Errorf("giving up on %s %s after %dms: %w", strings.ToUpper(method), url, afterMs, sendErr)
	}
	tcontext.Remove(ctx, abandonedKey)
	return tcontext.Set(ctx, abandonedKey, abandoned)
}

// requestAbandoned asserts that the last give-up request really did leave before an answer.
func (b *Base) requestAbandoned(ctx context.Context) error {
	v, ok := tcontext.Get(ctx, abandonedKey)
	if !ok {
		return fmt.Errorf("no give-up request has been sent in this scenario")
	}
	if abandoned, _ := v.(bool); !abandoned {
		return fmt.Errorf("expected the caller to give up before an answer, but the request completed")
	}
	return nil
}

// responseCutOff asserts whether the published response's body ended before the upstream
// said it would. Only a request sent with the cut-off-tolerant step can report true, so a
// "should have been cut off" assertion on an ordinary request fails rather than misleading.
func (b *Base) responseCutOff(ctx context.Context, expectation string) error {
	resp, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	want := expectation == "have"
	if resp.BodyTruncated != want {
		if want {
			return fmt.Errorf("expected the body to have been cut off, but it arrived whole (%s %s -> %d, %d bytes)",
				resp.Method, resp.URL, resp.StatusCode, len(resp.Body))
		}
		return fmt.Errorf("expected a whole body, but it was cut off (%s %s -> %d, %d bytes)",
			resp.Method, resp.URL, resp.StatusCode, len(resp.Body))
	}
	return nil
}

// requestHost returns the Host override for this scenario, or "" when none is set.
func (b *Base) requestHost(ctx context.Context) string {
	if v, ok := tcontext.Get(ctx, keyRequestHost); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// resetRequest drops the request-shaping state accumulated so far in this scenario.
func (b *Base) resetRequest(ctx context.Context) error {
	if err := tcontext.Set(ctx, keyExtraHeaders, map[string]string{}); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyRequestHost, "")
}

// setHeader adds one header to every subsequent request in this scenario.
func (b *Base) setHeader(ctx context.Context, name, value string) error {
	resolved, err := stepscommon.Expand(ctx, value)
	if err != nil {
		return err
	}
	extra := map[string]string{}
	if v, ok := tcontext.Get(ctx, keyExtraHeaders); ok {
		if existing, ok := v.(map[string]string); ok {
			for k, val := range existing {
				extra[k] = val
			}
		}
	}
	extra[name] = resolved
	return tcontext.Set(ctx, keyExtraHeaders, extra)
}

// setRequestHost overrides the HTTP Host header for subsequent requests.
func (b *Base) setRequestHost(ctx context.Context, host string) error {
	resolved, err := stepscommon.Expand(ctx, host)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyRequestHost, strings.TrimSpace(resolved))
}

func (b *Base) clearHeaders(ctx context.Context) error {
	tcontext.Remove(ctx, keyAuthHeader)
	tcontext.Remove(ctx, keyExtraHeaders)
	return nil
}

func (b *Base) generateUniqueValue(ctx context.Context, base, key string) error {
	return stepscommon.GenerateAndStore(ctx, base, key)
}

func (b *Base) generateUniqueAPIVersion(ctx context.Context, base, key string) error {
	return stepscommon.GenerateAPIVersionAndStore(ctx, base, key)
}

func (b *Base) generateUniqueResourceName(ctx context.Context, base, key string) error {
	return stepscommon.GenerateResourceAndStore(ctx, base, key)
}

// generateUniqueResourceNameOfLength stores a unique DNS-style name padded to exactly length
// characters, for boundary cases where the length is what is under test.
func (b *Base) generateUniqueResourceNameOfLength(ctx context.Context, length int, base, key string) error {
	local, ok := tcontext.LocalOf(ctx)
	if !ok || local == nil {
		return fmt.Errorf("cannot store generated value %q without runner context", key)
	}
	if err := stepscommon.GenerateResourceAndStore(ctx, base, key); err != nil {
		return err
	}
	value, err := stepscommon.StoredValue(ctx, key)
	if err != nil {
		return err
	}
	padded, err := padToLength(value, length)
	if err != nil {
		return err
	}
	local.Set(strings.TrimSpace(key), padded)
	return nil
}

// padToLength extends value with 'a' to exactly length characters. A value already longer is an
// error rather than a truncation, which would lose its uniqueness.
func padToLength(value string, length int) (string, error) {
	if len(value) > length {
		return "", fmt.Errorf("unique name %q is longer than the %d characters requested", value, length)
	}
	return value + strings.Repeat("a", length-len(value)), nil
}

func (b *Base) generateUniqueContext(ctx context.Context, base, key string) error {
	return stepscommon.GenerateContextAndStore(ctx, base, key)
}

func (b *Base) generateUUID(ctx context.Context, key string) error {
	return stepscommon.GenerateUUIDAndStore(ctx, key)
}

// traverseJSON walks a dotted path, honouring [n] array indices.
func traverseJSON(doc any, path string) (any, bool) {
	current := doc
	for _, segment := range strings.Split(path, ".") {
		if segment == "" {
			continue
		}
		name, indices := splitIndices(segment)
		if name != "" {
			asMap, ok := current.(map[string]any)
			if !ok {
				return nil, false
			}
			if current, ok = asMap[name]; !ok {
				return nil, false
			}
		}
		for _, i := range indices {
			asSlice, ok := current.([]any)
			if !ok || i < 0 || i >= len(asSlice) {
				return nil, false
			}
			current = asSlice[i]
		}
	}
	return current, true
}

// splitIndices separates "policies[0][1]" into its name and its indices.
func splitIndices(segment string) (string, []int) {
	if n, err := strconv.Atoi(segment); err == nil {
		return "", []int{n}
	}
	open := strings.Index(segment, "[")
	if open < 0 {
		return segment, nil
	}
	name := segment[:open]
	var indices []int
	for rest := segment[open:]; strings.HasPrefix(rest, "["); {
		end := strings.Index(rest, "]")
		if end < 0 {
			// Unbalanced: treat the whole segment as a key so the caller reports a missing
			// path rather than silently dropping the malformed part.
			return segment, nil
		}
		n, err := strconv.Atoi(rest[1:end])
		if err != nil {
			return segment, nil
		}
		indices = append(indices, n)
		rest = rest[end+1:]
	}
	return name, indices
}
