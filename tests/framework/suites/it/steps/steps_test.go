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

package steps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/wso2/api-platform/tests/framework/core/catalog/shared"
	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/components"
	frameworkruntime "github.com/wso2/api-platform/tests/framework/core/runtime"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

func TestPadToLength(t *testing.T) {
	padded, err := padToLength("name", 6)
	require.NoError(t, err)
	require.Equal(t, "nameaa", padded)
	padded, err = padToLength("name", 4)
	require.NoError(t, err)
	require.Equal(t, "name", padded)
	_, err = padToLength("name", 3)
	require.ErrorContains(t, err, "longer than")
	_, err = padToLength("", -1)
	require.ErrorContains(t, err, "longer than")
}

func TestGenerateUniqueResourceNameOfLengthNeedsRunnerContext(t *testing.T) {
	err := (&Base{}).generateUniqueResourceNameOfLength(context.Background(), 40, "name", "key")
	require.Error(t, err)
}

func TestSetRequestHostExpandsContextValues(t *testing.T) {
	local := tcontext.NewLocal("runner")
	local.Set("host", "main-unique.local")
	ctx := tcontext.WithLocal(context.Background(), local)
	base := &Base{}

	require.NoError(t, base.setRequestHost(ctx, "${CTX:host}"))
	value, ok := tcontext.Get(ctx, keyRequestHost)
	require.True(t, ok)
	require.Equal(t, "main-unique.local", value)

	err := base.setRequestHost(ctx, "${CTX:missing}")
	require.ErrorContains(t, err, `no value in context for key "missing"`)
}

func TestJSONStringField(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		field   string
		want    string
		wantErr bool
	}{
		{name: "nested string", body: `{"apiKey":{"apiKey":"secret"}}`, field: "apiKey.apiKey", want: "secret"},
		{name: "missing field", body: `{"status":"success"}`, field: "apiKey.apiKey", wantErr: true},
		{name: "non-string field", body: `{"totalCount":1}`, field: "totalCount", wantErr: true},
		{name: "empty string", body: `{"apiKey":" "}`, field: "apiKey", wantErr: true},
		{name: "invalid JSON", body: `{`, field: "apiKey", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := jsonStringField([]byte(tt.body), tt.field)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestSizedJSONBody(t *testing.T) {
	for _, size := range []int{11, 12, 6 << 20} {
		body, err := sizedJSONBody(size)
		require.NoError(t, err)
		require.Len(t, body, size)
		var decoded map[string]string
		require.NoError(t, json.Unmarshal(body, &decoded))
		require.Len(t, decoded["data"], size-11)
	}
	_, err := sizedJSONBody(10)
	require.ErrorContains(t, err, "at least 11 bytes")
}

func TestNewRejectsInvalidPlatformAPICA(t *testing.T) {
	_, err := newSuite(nil, []byte("not a PEM certificate"), nil)
	require.ErrorContains(t, err, "loading the generated Platform API CA certificate")
}

func TestGatewayListenerTLSConfig(t *testing.T) {
	t.Run("trusts the checked-in listener certificate under its own name", func(t *testing.T) {
		pem, err := gatewayListenerCertificate()
		require.NoError(t, err)

		cfg, err := gatewayListenerTLSConfig(pem)
		require.NoError(t, err)
		require.Equal(t, "localhost", cfg.ServerName)
		require.NotNil(t, cfg.RootCAs)
	})
	t.Run("rejects malformed PEM", func(t *testing.T) {
		_, err := gatewayListenerTLSConfig([]byte("not a PEM certificate"))
		require.ErrorContains(t, err, "loading the gateway listener certificate")
	})
	t.Run("rejects empty input", func(t *testing.T) {
		_, err := gatewayListenerTLSConfig(nil)
		require.ErrorContains(t, err, "loading the gateway listener certificate")
	})
	t.Run("newSuite fails on an invalid listener certificate", func(t *testing.T) {
		_, err := newSuite(nil, shared.ControlPlaneCrypto()["certs/cert.pem"], []byte("bad"))
		require.ErrorContains(t, err, "loading the gateway listener certificate")
	})
}

func TestSendRequestOnListenerRejectsUnknownContextValue(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	base := &Base{}

	err := base.sendRequestOnListener(ctx, "GET", " over HTTPS", "${CTX:missing}/card")
	require.Error(t, err)
}

func TestJSONFieldNotEqual(t *testing.T) {
	const oldToken = "previous-subscription-token"
	tests := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "regenerated token", body: `{"subscriptionToken":"new-subscription-token"}`},
		{name: "unchanged token", body: `{"subscriptionToken":"previous-subscription-token"}`, wantErr: true},
		{name: "empty token", body: `{"subscriptionToken":""}`, wantErr: true},
		{name: "non-string token", body: `{"subscriptionToken":1}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			local := tcontext.NewLocal("runner")
			local.Set("oldToken", oldToken)
			ctx := tcontext.WithLocal(context.Background(), local)
			require.NoError(t, tcontext.Set(ctx, httpx.ResponseKey, &httpx.Response{Body: []byte(tt.body)}))

			err := (&Base{}).jsonFieldNotEqual(ctx, "subscriptionToken", "${CTX:oldToken}")
			if tt.wantErr {
				require.Error(t, err)
				require.NotContains(t, err.Error(), oldToken)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestJSONFieldContainsBefore(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		first   string
		second  string
		wantErr bool
	}{
		{name: "ordered values", body: `{"prompt":"instruction original prompt"}`, first: "instruction", second: "original"},
		{name: "reversed values", body: `{"prompt":"original prompt instruction"}`, first: "instruction", second: "original", wantErr: true},
		{name: "missing first value", body: `{"prompt":"original prompt"}`, first: "instruction", second: "original", wantErr: true},
		{name: "missing second value", body: `{"prompt":"instruction"}`, first: "instruction", second: "original", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
			require.NoError(t, tcontext.Set(ctx, httpx.ResponseKey, &httpx.Response{Body: []byte(tt.body)}))

			err := (&Base{}).jsonFieldContainsBefore(ctx, "prompt", tt.first, tt.second)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestResponseMatchesPattern(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		pattern string
		wantErr string
	}{
		{name: "match found", mode: "match", pattern: `id=.agentCard-${CTX:agentId}.`},
		{name: "match missing", mode: "match", pattern: `id=.other.`, wantErr: "expected the body to match"},
		{name: "not match absent", mode: "not match", pattern: `id=.other.`},
		{name: "not match present", mode: "not match", pattern: `id=.agentCard-${CTX:agentId}.`, wantErr: "expected the body NOT to match"},
		{name: "invalid pattern", mode: "match", pattern: `[`, wantErr: "not a valid regular expression"},
		// "not match" would pass on the unexpanded text, so only an expansion error fails it.
		{name: "unknown context value", mode: "not match", pattern: `${CTX:missing}`, wantErr: "missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := tcontext.WithLocal(
				tcontext.WithShared(context.Background(), tcontext.NewShared("block")),
				tcontext.NewLocal("runner"),
			)
			require.NoError(t, stepscommon.GenerateAndStore(ctx, "agent", "agentId"))
			id, err := stepscommon.StoredValue(ctx, "agentId")
			require.NoError(t, err)
			require.NoError(t, tcontext.Set(ctx, httpx.ResponseKey,
				&httpx.Response{Body: []byte(`<div id="agentCard-` + id + `"></div>`)}))

			err = (&Base{}).responseMatchesPattern(ctx, tt.mode, tt.pattern)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestResponseHeaderPattern(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		value   string
		want    bool
	}{
		{name: "exact dynamic redirect", pattern: `^http://example\.org:[0-9]+/api-[^/]+/v1\.0/go$`, value: "http://example.org:39859/api-abc/v1.0/go", want: true},
		{name: "wrong path", pattern: `^http://example\.org:[0-9]+/api-[^/]+/v1\.0/go$`, value: "http://example.org:39859/api-abc/v1.0/other", want: false},
		{name: "invalid pattern", pattern: `[`, value: "anything", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			re, err := regexp.Compile(tt.pattern)
			if err != nil {
				require.False(t, tt.want)
				return
			}
			require.Equal(t, tt.want, re.MatchString(tt.value))
		})
	}
}

func TestPrometheusAssertions(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		valid      bool
		metric     string
		metricSeen bool
	}{
		{
			name:       "metadata and sample",
			body:       "# HELP requests_total Requests\n# TYPE requests_total counter\nrequests_total 2\n",
			valid:      true,
			metric:     "requests_total",
			metricSeen: true,
		},
		{
			name:       "labelled sample",
			body:       "# TYPE requests_total counter\nrequests_total{method=\"GET\"} 1\n",
			valid:      true,
			metric:     "requests_total",
			metricSeen: true,
		},
		{
			name:       "comments without sample",
			body:       "# HELP requests_total Requests\n# TYPE requests_total counter\n",
			valid:      false,
			metric:     "requests_total",
			metricSeen: true,
		},
		{
			name:       "name only appears in another metric",
			body:       "# TYPE other_requests_total counter\nother_requests_total 1\n",
			valid:      true,
			metric:     "requests_total",
			metricSeen: false,
		},
		{
			name:       "empty",
			body:       "",
			valid:      false,
			metric:     "requests_total",
			metricSeen: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.valid, validPrometheusExposition(tt.body))
			require.Equal(t, tt.metricSeen, prometheusMetricPresent(tt.body, tt.metric))
		})
	}
}

// TestCanonicalResourceTemplates keeps every referenced template within the supported catalogue.
func TestCanonicalResourceTemplates(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)

	root := filepath.Join(filepath.Dir(source), "..", "resources", "templates")
	// Platform Gateway templates and the API Portal organization manifest own the
	// apiVersion, kind, metadata and spec resource envelope.
	gatewayKinds := map[string]string{
		"agent.yaml":                   "Agent",
		"api-portal-agent.yaml":        "Agent",
		"api-portal-organization.yaml": "Organization",
		"budget.yaml":                  "Budget",
		"graphql-api.yaml":             "GraphQLApi",
		"llm-provider-template.yaml":   "LlmProviderTemplate",
		"llm-provider.yaml":            "LlmProvider",
		"llm-proxy.yaml":               "LlmProxy",
		"mcp.yaml":                     "Mcp",
		"model-endpoint.yaml":          "ModelEndpoint",
		"model.yaml":                   "Model",
		"rest-api.yaml":                "RestApi",
		"soap-api.yaml":                "SoapApi",
		"subscription.yaml":            "Subscription",
	}
	// Control-plane and API Portal templates are publisher-API payloads, which carry no gateway
	// envelope. Each names the payload block that identifies the resource.
	controlPlaneBlocks := map[string]string{
		"agent-proxy.yaml":              "a2a",
		"api-portal-api.yaml":           "endPoints",
		"llm-provider-cp.yaml":          "upstream",
		"llm-provider-template-cp.yaml": "metadata",
		"rest-api-cp.yaml":              "upstream",
	}
	// Control-plane payloads without a protocol block name the fields every request carries.
	controlPlaneFields := map[string][]string{
		"service-account.yaml": {"displayName", "roles"},
	}

	paths, err := filepath.Glob(filepath.Join(root, "*.yaml"))
	require.NoError(t, err)
	require.Len(t, paths, len(gatewayKinds)+len(controlPlaneBlocks)+len(controlPlaneFields))
	for _, path := range paths {
		name := filepath.Base(path)
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		var document map[string]any
		require.NoError(t, yaml.Unmarshal(content, &document))

		if fields, isControlPlane := controlPlaneFields[name]; isControlPlane {
			for _, envelope := range []string{"apiVersion", "kind", "metadata", "spec"} {
				require.NotContains(t, document, envelope, "control-plane template %q must not carry a gateway envelope", name)
			}
			require.Len(t, document, len(fields), "template %q", name)
			for _, field := range fields {
				require.Contains(t, document, field, "template %q", name)
			}
			continue
		}

		if blockName, isControlPlane := controlPlaneBlocks[name]; isControlPlane {
			if name == "agent-proxy.yaml" {
				require.Equal(t, "a2a", document["protocol"], "template %q", name)
			}
			for _, envelope := range []string{"apiVersion", "kind", "metadata", "spec"} {
				if envelope == blockName {
					// The payload's own block, such as an LLM provider template's metadata.
					continue
				}
				require.NotContains(t, document, envelope, "control-plane template %q must not carry a gateway envelope", name)
			}
			block, ok := document[blockName].(map[string]any)
			require.True(t, ok, "template %q must define its %q block", name, blockName)
			require.NotEmpty(t, block, "template %q", name)
			continue
		}

		expectedKind, expected := gatewayKinds[name]
		require.Truef(t, expected, "unexpected canonical template %q", name)
		require.Equal(t, expectedKind, document["kind"], "template %q", name)
		require.NotEmpty(t, document["apiVersion"], "template %q", name)
		require.NotEmpty(t, document["metadata"], "template %q", name)
		spec, ok := document["spec"].(map[string]any)
		require.True(t, ok, "template %q must define a spec mapping", name)
		require.NotNil(t, spec, "template %q", name)
	}
}

func TestEchoedHeaderAssertions(t *testing.T) {
	tests := []struct {
		name         string
		body         string
		wantExact    bool
		wantContains bool
	}{
		{name: "string value", body: `{"headers":{"X-Forwarded-Client-Cert":"Subject=\"CN=client\";URI=urn:a"}}`, wantContains: true},
		{name: "single element array", body: `{"headers":{"x-forwarded-client-cert":["URI=urn:a"]}}`, wantExact: true, wantContains: true},
		{name: "expected value first of several", body: `{"headers":{"x-forwarded-client-cert":["URI=urn:a","other"]}}`, wantContains: true},
		{name: "expected value after a forged one", body: `{"headers":{"x-forwarded-client-cert":["forged","URI=urn:a"]}}`, wantContains: true},
		{name: "expected value in no element", body: `{"headers":{"x-forwarded-client-cert":["forged","other"]}}`},
		{name: "other value", body: `{"headers":{"x-forwarded-client-cert":"URI=urn:b"}}`},
		{name: "absent header", body: `{"headers":{}}`},
		{name: "empty array", body: `{"headers":{"x-forwarded-client-cert":[]}}`},
		{name: "not an echo", body: `{"other":{}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			local := tcontext.NewLocal("runner")
			local.Set("uri", "URI=urn:a")
			ctx := tcontext.WithLocal(context.Background(), local)
			require.NoError(t, tcontext.Set(ctx, httpx.ResponseKey, &httpx.Response{Body: []byte(tt.body)}))

			exactErr := (&Base{}).echoedHeaderEquals(ctx, "X-Forwarded-Client-Cert", "${CTX:uri}")
			containsErr := (&Base{}).echoedHeaderContains(ctx, "X-Forwarded-Client-Cert", "${CTX:uri}")
			require.Equal(t, tt.wantExact, exactErr == nil, "exact: %v", exactErr)
			require.Equal(t, tt.wantContains, containsErr == nil, "contains: %v", containsErr)
		})
	}
}

func TestJSONFieldIsBool(t *testing.T) {
	tests := []struct {
		name, body, field, want string
		ok                      bool
	}{
		{name: "true", body: `{"isLeaf":true}`, field: "isLeaf", want: "true", ok: true},
		{name: "nested false", body: `{"a":{"isLeaf":false}}`, field: "a.isLeaf", want: "false", ok: true},
		{name: "other value", body: `{"isLeaf":true}`, field: "isLeaf", want: "false"},
		{name: "string spelling", body: `{"isLeaf":"true"}`, field: "isLeaf", want: "true"},
		{name: "absent", body: `{}`, field: "isLeaf", want: "true"},
		{name: "not JSON", body: `nope`, field: "isLeaf", want: "true"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
			require.NoError(t, tcontext.Set(ctx, httpx.ResponseKey, &httpx.Response{Body: []byte(tt.body)}))
			err := (&Base{}).jsonFieldIsBool(ctx, tt.field, tt.want)
			require.Equal(t, tt.ok, err == nil, "%v", err)
		})
	}
}

// mtlsFeatureFiles lists every feature that exercises mutual TLS: each feature in
// gateway/mtls and certificates.feature.
func mtlsFeatureFiles(t *testing.T, featureRoot string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(featureRoot, "features", "gateway", "mtls", "*.feature"))
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	certificates := filepath.Join(featureRoot, "features", "gateway", "security", "certificates.feature")
	_, err = os.Stat(certificates)
	require.NoError(t, err)
	return append(paths, certificates)
}

// unresolvedSteps reads godog's event stream of a run and returns the location of every step
// that started without a matching definition. godog announces the definition it resolved
// before it runs a step, and announces none for a step that is undefined or, in strict mode,
// matches two patterns. Counting per location keeps the rows of a scenario outline apart from
// the step they share.
func unresolvedSteps(t *testing.T, events []byte) []string {
	t.Helper()
	started := map[string]int{}
	found := map[string]int{}
	decoder := json.NewDecoder(bytes.NewReader(events))
	for decoder.More() {
		var event struct {
			Event    string `json:"event"`
			Location string `json:"location"`
		}
		require.NoError(t, decoder.Decode(&event))
		switch event.Event {
		case "TestStepStarted":
			started[event.Location]++
		case "StepDefinitionFound":
			found[event.Location]++
		}
	}
	var unresolved []string
	for location, count := range started {
		if found[location] < count {
			unresolved = append(unresolved, location)
		}
	}
	sort.Strings(unresolved)
	return unresolved
}

// TestMTLSFeatureStepsAreDefined matches every step of every mutual TLS feature against the
// registered steps without running one: a hook that fails every scenario skips the steps, and
// godog still resolves each one first. A step that matches no pattern, or two, is reported.
func TestMTLSFeatureStepsAreDefined(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)
	featureRoot := filepath.Join(filepath.Dir(source), "..")
	for _, path := range mtlsFeatureFiles(t, featureRoot) {
		t.Run(filepath.Base(path), func(t *testing.T) {
			suite, err := New(&frameworkruntime.Topology{}, featureRoot)
			require.NoError(t, err)

			var events bytes.Buffer
			godog.TestSuite{
				ScenarioInitializer: func(sc *godog.ScenarioContext) {
					suite.Register(sc)
					sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
						return ctx, errors.New("steps are matched, not run")
					})
				},
				Options: &godog.Options{Format: "events", Output: &events, NoColors: true, Strict: true, Paths: []string{path}},
			}.Run()

			require.NotZero(t, events.Len(), "godog wrote no events")
			require.Empty(t, unresolvedSteps(t, events.Bytes()), "steps that match no pattern or more than one")
		})
	}
}

func TestJSONArrayItemSteps(t *testing.T) {
	base := &Base{}
	publish := func(t *testing.T, body string) context.Context {
		t.Helper()
		ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
		require.NoError(t, tcontext.Set(ctx, httpx.ResponseKey, &httpx.Response{Body: []byte(body)}))
		return ctx
	}
	const listBody = `{"list":[{"id":"a","status":"active","nested":{"kind":"x"}},{"id":"b","status":"revoked"},"not-an-object",{"id":7}]}`

	t.Run("presence", func(t *testing.T) {
		ctx := publish(t, listBody)
		require.NoError(t, base.jsonArrayItemPresence(ctx, "list", "contain", "id", "a"))
		require.NoError(t, base.jsonArrayItemPresence(ctx, "list", "contain", "id", "7"), "numbers match their rendered value")
		require.NoError(t, base.jsonArrayItemPresence(ctx, "list", "not contain", "id", "c"))
		require.Error(t, base.jsonArrayItemPresence(ctx, "list", "contain", "id", "c"))
		require.Error(t, base.jsonArrayItemPresence(ctx, "list", "not contain", "id", "b"))
		require.Error(t, base.jsonArrayItemPresence(ctx, "list", "sometimes contain", "id", "a"))
	})
	t.Run("root array", func(t *testing.T) {
		ctx := publish(t, `[{"name":"k1","artifactUuid":"u1"},{"name":"k2"}]`)
		require.NoError(t, base.jsonArrayItemPresence(ctx, "", "contain", "name", "k2"))
		require.NoError(t, base.jsonArrayItemFieldIs(ctx, "", "name", "k1", "artifactUuid", "u1"))
	})
	t.Run("selected item field", func(t *testing.T) {
		ctx := publish(t, listBody)
		require.NoError(t, base.jsonArrayItemFieldIs(ctx, "list", "id", "a", "status", "active"))
		require.NoError(t, base.jsonArrayItemFieldIs(ctx, "list", "id", "a", "nested.kind", "x"))
		require.ErrorContains(t, base.jsonArrayItemFieldIs(ctx, "list", "id", "a", "status", "revoked"), `expected "revoked"`)
		require.ErrorContains(t, base.jsonArrayItemFieldIs(ctx, "list", "id", "b", "nested", "x"), "has no field")
		require.ErrorContains(t, base.jsonArrayItemFieldIs(ctx, "list", "id", "z", "status", "active"), "has 0 items")
		require.NoError(t, base.jsonArrayItemFieldAbsent(ctx, "list", "id", "b", "nested"))
		require.ErrorContains(t, base.jsonArrayItemFieldAbsent(ctx, "list", "id", "a", "nested"), "should not have field")
	})
	t.Run("item order", func(t *testing.T) {
		ctx := publish(t, listBody)
		require.NoError(t, base.jsonArrayItemOrder(ctx, "list", "id", "a", "id", "b"))
		require.ErrorContains(t, base.jsonArrayItemOrder(ctx, "list", "id", "b", "id", "a"), "not before")
		require.ErrorContains(t, base.jsonArrayItemOrder(ctx, "list", "id", "a", "id", "a"), "not before")
		require.ErrorContains(t, base.jsonArrayItemOrder(ctx, "list", "id", "a", "id", "z"), "no item")
		dup := publish(t, `{"list":[{"id":"x"},{"id":"x"},{"id":"y"}]}`)
		require.ErrorContains(t, base.jsonArrayItemOrder(dup, "list", "id", "x", "id", "y"), "several items")
		require.Error(t, base.jsonArrayItemOrder(publish(t, `{"list":3}`), "list", "id", "a", "id", "b"))
	})
	t.Run("item order expands context values", func(t *testing.T) {
		ctx := publish(t, listBody)
		local, ok := tcontext.LocalOf(ctx)
		require.True(t, ok)
		local.Set("firstKey", "a")
		local.Set("secondKey", "b")
		require.NoError(t, base.jsonArrayItemOrder(ctx, "list", "id", "${CTX:firstKey}", "id", "${CTX:secondKey}"))
		require.ErrorContains(t, base.jsonArrayItemOrder(ctx, "list", "id", "${CTX:secondKey}", "id", "${CTX:firstKey}"), "not before")
	})
	t.Run("ambiguous selection", func(t *testing.T) {
		ctx := publish(t, `{"list":[{"id":"dup","v":1},{"id":"dup","v":2}]}`)
		require.ErrorContains(t, base.jsonArrayItemFieldIs(ctx, "list", "id", "dup", "v", "1"), "want exactly one")
	})
	t.Run("expands context values", func(t *testing.T) {
		ctx := publish(t, listBody)
		local, ok := tcontext.LocalOf(ctx)
		require.True(t, ok)
		local.Set("keyId", "a")
		require.NoError(t, base.jsonArrayItemFieldIs(ctx, "list", "id", "${CTX:keyId}", "status", "active"))
	})
	t.Run("malformed input", func(t *testing.T) {
		require.ErrorContains(t, base.jsonArrayItemPresence(publish(t, `{`), "list", "contain", "id", "a"), "not JSON")
		require.ErrorContains(t, base.jsonArrayItemPresence(publish(t, `{"list":{}}`), "list", "contain", "id", "a"), "not an array")
		require.ErrorContains(t, base.jsonArrayItemPresence(publish(t, `{}`), "list", "contain", "id", "a"), "absent")
	})
}

func publishedContext(t *testing.T, resp *httpx.Response) context.Context {
	t.Helper()
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	require.NoError(t, tcontext.Set(ctx, httpx.ResponseKey, resp))
	return ctx
}

func TestStoreResponseBodyKeepsTheExactBytes(t *testing.T) {
	base := &Base{}
	body := "{\"name\": \"Trip Planner\"}\n"
	ctx := publishedContext(t, &httpx.Response{StatusCode: 200, Body: []byte(body)})

	require.NoError(t, base.storeResponseBody(ctx, "card"))
	value, ok := tcontext.Get(ctx, "card")
	require.True(t, ok)
	require.Equal(t, body, value, "the stored body must keep its whitespace for a byte comparison")

	require.ErrorContains(t, base.storeResponseBody(ctx, " "), "empty key")
	empty := publishedContext(t, &httpx.Response{StatusCode: 304})
	require.ErrorContains(t, base.storeResponseBody(empty, "card"), "empty response body")
	require.Error(t, base.storeResponseBody(tcontext.WithLocal(context.Background(), tcontext.NewLocal("r")), "card"),
		"nothing published")
	noLocal := context.Background()
	require.Error(t, base.storeResponseBody(noLocal, "card"))
}

func TestStoreResponseHeaderRequiresTheHeader(t *testing.T) {
	base := &Base{}
	ctx := publishedContext(t, &httpx.Response{StatusCode: 200, Headers: map[string][]string{"Etag": {`"abc"`}}})

	require.NoError(t, base.storeResponseHeader(ctx, "ETag", "etag"))
	value, ok := tcontext.Get(ctx, "etag")
	require.True(t, ok)
	require.Equal(t, `"abc"`, value)

	require.ErrorContains(t, base.storeResponseHeader(ctx, "X-Missing", "missing"), "did not send it")
	require.ErrorContains(t, base.storeResponseHeader(ctx, "ETag", ""), "empty key")
}

func TestResponseHeaderNotEquals(t *testing.T) {
	base := &Base{}
	ctx := publishedContext(t, &httpx.Response{StatusCode: 200, Headers: map[string][]string{"Etag": {`"new"`}}})
	require.NoError(t, tcontext.Set(ctx, "old", `"old"`))
	require.NoError(t, tcontext.Set(ctx, "same", `"new"`))

	require.NoError(t, base.responseHeaderNotEquals(ctx, "ETag", "${CTX:old}"))
	require.ErrorContains(t, base.responseHeaderNotEquals(ctx, "etag", "${CTX:same}"), "not to be")
	require.NoError(t, base.responseHeaderNotEquals(ctx, "X-Absent", "anything"), "an absent header is not the value")
	require.Error(t, base.responseHeaderNotEquals(ctx, "ETag", "${CTX:unknown}"))
}

func TestExpectedErrorPathRejectsUnsafeSegments(t *testing.T) {
	path, err := expectedErrorPath("root", "1.2.0", "jwt-auth-missing-token")
	require.NoError(t, err)
	require.Equal(t, filepath.Join("root", "resources", "expected-error-responses", "jwt-auth-missing-token.json"), path)

	for _, id := range []string{"", "../escape", "Upper", "with space", "trailing-", "a/b"} {
		_, err := expectedErrorPath("root", "1.2.0", id)
		require.Error(t, err, "id %q", id)
	}
	for _, version := range []string{"", "..", "../x", "a/b", ".hidden"} {
		_, err := expectedErrorPath("root", version, "ok")
		require.Error(t, err, "version %q", version)
	}
	_, err = expectedErrorPath("", "1.2.0", "ok")
	require.Error(t, err)
}

func TestExpectedErrorPathPrefersAVersionOverride(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "resources", "expected-error-responses")
	shared := filepath.Join(dir, "jwt-auth-missing-token.json")
	override := filepath.Join(dir, "1.1.0", "jwt-auth-missing-token.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(override), 0o755))
	require.NoError(t, os.WriteFile(override, []byte("{}"), 0o644))

	path, err := expectedErrorPath(root, "1.1.0", "jwt-auth-missing-token")
	require.NoError(t, err)
	require.Equal(t, override, path, "the version's own file wins")

	path, err = expectedErrorPath(root, "1.2.0", "jwt-auth-missing-token")
	require.NoError(t, err)
	require.Equal(t, shared, path, "a version without an override uses the shared file")
}

func TestNormalizeErrorResponseKeepsOnlyPinnedHeadersAndMasksVolatileValues(t *testing.T) {
	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	headers.Set("WWW-Authenticate", `Bearer realm="api"`)
	headers.Set("Date", "Mon, 05 Oct 2026 04:59:35 GMT")
	headers.Set("X-Request-Id", "3f2a1c9e-1b2c-4d5e-8f90-123456789abc")
	body := []byte(`{"message":"API orders_abcde_7 rejected at 2026-10-05T04:59:35Z",` +
		`"id":"3f2a1c9e-1b2c-4d5e-8f90-123456789abc","nested":[{"ctx":"/orders-abcde-12"}],"n":3}`)

	got, err := normalizeErrorResponse(401, headers, body, "abcde")
	require.NoError(t, err)

	require.Equal(t, 401, got.Status)
	require.Equal(t, map[string]string{
		"content-type":     "application/json",
		"www-authenticate": `Bearer realm="api"`,
	}, got.Headers)
	require.JSONEq(t, `{"message":"API orders<unique> rejected at <timestamp>","id":"<uuid>",`+
		`"nested":[{"ctx":"/orders<unique>"}],"n":3}`, string(got.Body))
	require.Nil(t, got.BodyText)
}

func TestNormalizeErrorResponseHandlesTextAndEmptyBodies(t *testing.T) {
	text, err := normalizeErrorResponse(503, http.Header{}, []byte("no healthy upstream"), "")
	require.NoError(t, err)
	require.NotNil(t, text.BodyText)
	require.Equal(t, "no healthy upstream", *text.BodyText)
	require.Nil(t, text.Body)
	require.Nil(t, text.Headers)

	empty, err := normalizeErrorResponse(204, nil, nil, "")
	require.NoError(t, err)
	require.Equal(t, normalizedErrorResponse{Status: 204}, empty)

	blank, err := normalizeErrorResponse(200, nil, []byte("  \n"), "")
	require.NoError(t, err)
	require.Nil(t, blank.Body)
	require.Nil(t, blank.BodyText)
}

func TestMatchExpectedErrorRecordsThenComparesStructurally(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resources", "expected-error-responses", "1.2.0", "case.json")
	first, err := normalizeErrorResponse(422, http.Header{"Content-Type": {"application/json"}},
		[]byte(`{"b":2,"a":1}`), "")
	require.NoError(t, err)

	require.Error(t, matchExpectedError(path, first, expectedErrorCompare), "a missing expected error response must fail, not record")
	require.NoError(t, matchExpectedError(path, first, expectedErrorRecord))
	recorded, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(recorded), `"a": 1`)

	reordered, err := normalizeErrorResponse(422, http.Header{"Content-Type": {"application/json"}},
		[]byte(`{ "a": 1, "b": 2 }`), "")
	require.NoError(t, err)
	require.NoError(t, matchExpectedError(path, reordered, expectedErrorCompare), "key order and whitespace are not a change")

	changed, err := normalizeErrorResponse(422, http.Header{"Content-Type": {"application/json"}},
		[]byte(`{"a":1,"b":3}`), "")
	require.NoError(t, err)
	require.ErrorContains(t, matchExpectedError(path, changed, expectedErrorCompare), "differs")

	status, err := normalizeErrorResponse(400, http.Header{"Content-Type": {"application/json"}},
		[]byte(`{"a":1,"b":2}`), "")
	require.NoError(t, err)
	require.Error(t, matchExpectedError(path, status, expectedErrorCompare), "a different status is a change")

	require.NoError(t, os.WriteFile(path, []byte("not json"), 0o644))
	require.ErrorContains(t, matchExpectedError(path, first, expectedErrorCompare), "not an expected error response")
}

func TestExpectedErrorModeRequested(t *testing.T) {
	cases := []struct {
		update, accept string
		want           expectedErrorMode
	}{
		{"", "", expectedErrorCompare},
		{"0", "no", expectedErrorCompare},
		{"1", "", expectedErrorRecord},
		{"TRUE", "1", expectedErrorRecord},
		{"", "true", expectedErrorAccept},
	}
	for _, c := range cases {
		t.Setenv(EnvRecordExpectedErrors, c.update)
		t.Setenv(EnvAcceptErrorChanges, c.accept)
		require.Equal(t, c.want, expectedErrorModeRequested(), "update %q accept %q", c.update, c.accept)
	}
}

func TestMatchExpectedErrorAcceptsARecordedChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "expected error response", "case.json")
	accepted := strings.TrimSuffix(path, ".json") + acceptedSuffix
	released, err := normalizeErrorResponse(401, nil, []byte(`{"error":"Unauthorized"}`), "")
	require.NoError(t, err)
	changed, err := normalizeErrorResponse(401, nil, []byte(`{"jsonrpc":"2.0","error":{"code":-32600}}`), "")
	require.NoError(t, err)
	other, err := normalizeErrorResponse(401, nil, []byte(`{"error":"something else"}`), "")
	require.NoError(t, err)

	require.Error(t, matchExpectedError(path, changed, expectedErrorAccept), "accepting needs an expected error response first")
	require.NoError(t, matchExpectedError(path, released, expectedErrorRecord))
	require.ErrorContains(t, matchExpectedError(path, changed, expectedErrorCompare), "differs")

	require.NoError(t, matchExpectedError(path, changed, expectedErrorAccept))
	require.FileExists(t, accepted)
	require.NoError(t, matchExpectedError(path, changed, expectedErrorCompare), "the accepted change passes")
	require.NoError(t, matchExpectedError(path, released, expectedErrorCompare), "and so does the expected error response")
	require.ErrorContains(t, matchExpectedError(path, other, expectedErrorCompare), "matches neither")

	require.NoError(t, matchExpectedError(path, released, expectedErrorAccept))
	_, statErr := os.Stat(accepted)
	require.NoError(t, statErr, "a response matching the expected error response leaves the accepted change alone")
}

func TestNormalizeErrorResponseMasksStreamIdentifiers(t *testing.T) {
	stream := "data: {\"created\":1791279593,\"id\":\"chatcmpl-388035d47928447293f25cb81cba71ef\"}\n\n"
	got, err := normalizeErrorResponse(200, nil, []byte(stream), "")
	require.NoError(t, err)
	require.NotNil(t, got.BodyText)
	require.Equal(t, "data: {\"created\":\"<unix-time>\",\"id\":\"chatcmpl-<hex-id>\"}\n\n", *got.BodyText)

	body, err := normalizeErrorResponse(200, nil, []byte(`{"created":1791279593,"count":3}`), "")
	require.NoError(t, err)
	require.JSONEq(t, `{"created":"<unix-time>","count":3}`, string(body.Body),
		"only the created time is masked; other numbers are compared")
}

func TestNormalizeErrorResponsePinsRateLimitHeaders(t *testing.T) {
	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	headers.Set("X-RateLimit-Limit", "1")
	headers.Set("X-RateLimit-Remaining", "0")
	headers.Set("X-RateLimit-Quota", "default")
	headers.Set("RateLimit-Policy", `"default";q=1;w=3600`)
	headers.Set("RateLimit", `"default";r=0;t=1712, "burst";r=4;t=58`)
	headers.Set("X-RateLimit-Reset", "1791212400")
	headers.Set("Retry-After", "1712")
	headers.Set("Location", "https://example.test/moved")
	headers.Set("X-Envoy-Upstream-Service-Time", "12")

	got, err := normalizeErrorResponse(429, headers, nil, "")
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"content-type":          "application/json",
		"x-ratelimit-limit":     "1",
		"x-ratelimit-remaining": "0",
		"x-ratelimit-quota":     "default",
		"ratelimit-policy":      `"default";q=1;w=3600`,
		"ratelimit":             `"default";r=0;t=<seconds>, "burst";r=4;t=<seconds>`,
		"x-ratelimit-reset":     "<present>",
		"retry-after":           "<present>",
		"location":              "https://example.test/moved",
	}, got.Headers)

	later := headers.Clone()
	later.Set("RateLimit", `"default";r=0;t=9, "burst";r=4;t=3`)
	later.Set("X-RateLimit-Reset", "1791216000")
	later.Set("Retry-After", "9")
	again, err := normalizeErrorResponse(429, later, nil, "")
	require.NoError(t, err)
	require.Equal(t, got, again, "clock-dependent values must not change the expected error response")

	missing := headers.Clone()
	missing.Del("Retry-After")
	without, err := normalizeErrorResponse(429, missing, nil, "")
	require.NoError(t, err)
	require.NotEqual(t, got, without, "a dropped Retry-After must change the expected error response")
}

// TestRESTAPIVersionsFeatureStepsAreDefined resolves the feature's steps without running them,
// as TestMTLSFeatureStepsAreDefined does, so a typo is caught before a block is provisioned.
func TestRESTAPIVersionsFeatureStepsAreDefined(t *testing.T) {
	requireFeatureStepsDefined(t, "features", "apiportal", "core", "rest_api_versions.feature")
}

// TestSoapFeatureStepsAreDefined resolves the SOAP API features' steps without running them, so
// a step that matches no pattern, or more than one, is caught before a block is provisioned.
func TestSoapFeatureStepsAreDefined(t *testing.T) {
	for _, feature := range []string{"deploy.feature", "policies.feature", "wsdl.feature"} {
		requireFeatureStepsDefined(t, "features", "gateway", "soap", feature)
	}
}

// TestServiceAccountsFeatureStepsAreDefined proves every service-account step matches exactly
// one pattern, so the new steps neither match nothing nor overlap an existing one.
func TestServiceAccountsFeatureStepsAreDefined(t *testing.T) {
	requireFeatureStepsDefined(t, "features", "management-portal", "resources", "service_accounts.feature")
}

// requireFeatureStepsDefined resolves a feature file, named by path elements under the suite
// root, without running it.
func requireFeatureStepsDefined(t *testing.T, relative ...string) {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)
	featureRoot := filepath.Join(filepath.Dir(source), "..")
	path := filepath.Join(append([]string{featureRoot}, relative...)...)
	_, err := os.Stat(path)
	require.NoError(t, err)

	suite, err := New(&frameworkruntime.Topology{}, featureRoot)
	require.NoError(t, err)

	var events bytes.Buffer
	godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			suite.Register(sc)
			sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
				return ctx, errors.New("steps are matched, not run")
			})
		},
		Options: &godog.Options{Format: "events", Output: &events, NoColors: true, Strict: true, Paths: []string{path}},
	}.Run()

	require.NotZero(t, events.Len(), "godog wrote no events")
	require.Empty(t, unresolvedSteps(t, events.Bytes()), "steps that match no pattern or more than one")
}

// healthTopology runs the components whose listeners serve health endpoints, each on a
// distinct host port.
func healthTopology(t *testing.T) *frameworkruntime.Topology {
	t.Helper()
	set := components.NewSet()
	for _, c := range []struct {
		name     string
		endpoint components.Endpoint
		extra    []components.Endpoint
		hostPort int
	}{
		{name: "platform-api", endpoint: components.Endpoint{Name: "https", Port: 9243, Scheme: "https"}, hostPort: 19243},
		{name: "api-portal", endpoint: components.Endpoint{Name: "https", Port: 9543, Scheme: "https"}, hostPort: 19543},
		{name: "platform-gateway", endpoint: components.Endpoint{Name: "admin", Port: 9092, Scheme: "http"},
			extra: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"},
				{Name: "rest", Port: 9090, Scheme: "http"}}, hostPort: 19092},
	} {
		def := &components.Definition{Name: c.name, Image: components.ImageRef{Ref: "example/" + c.name}}
		def.Endpoints = append([]components.Endpoint{c.endpoint}, c.extra...)
		mapped := map[int]int{c.endpoint.Port: c.hostPort}
		for _, e := range c.extra {
			mapped[e.Port] = 10000 + e.Port
		}
		inst, err := components.NewInstance(def, 0, 1, "127.0.0.1", mapped)
		require.NoError(t, err)
		require.NoError(t, set.Add(inst))
	}
	return &frameworkruntime.Topology{Instances: set}
}

func TestHealthRequestTargetsEachComponentListener(t *testing.T) {
	base := &Base{topo: healthTopology(t)}
	tests := []struct {
		component string
		path      string
		wantURL   string
		wantHost  string
	}{
		{component: "platform-api", path: "/ready", wantURL: "https://127.0.0.1:19243/ready"},
		{component: "API Portal", path: "/api-portal/ready", wantURL: "https://127.0.0.1:19543/api-portal/ready"},
		{component: "gateway controller", path: "/api/admin/v1/ready", wantURL: "http://127.0.0.1:19092/api/admin/v1/ready"},
		{component: "gateway runtime", path: "/_gateway-health/ready",
			wantURL: "http://127.0.0.1:18080/_gateway-health/ready", wantHost: "health.example"},
		{component: "gateway controller management API", path: "/api/management/v1/ready",
			wantURL: "http://127.0.0.1:19090/api/management/v1/ready"},
	}
	for _, tt := range tests {
		t.Run(tt.component, func(t *testing.T) {
			ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
			require.NoError(t, base.setRequestHost(ctx, "health.example"))
			require.NoError(t, tcontext.Set(ctx, keyExtraHeaders, map[string]string{"X-Scenario": "kept"}))

			req, err := base.healthRequest(ctx, " head ", tt.component, tt.path, "X-Forwarded-For", "127.0.0.1")
			require.NoError(t, err)
			require.Equal(t, "HEAD", req.Method)
			require.Equal(t, tt.wantURL, req.URL)
			require.Equal(t, tt.wantHost, req.Host, "only the runtime answers on a scenario's virtual host")
			require.Equal(t, map[string]string{"X-Scenario": "kept", "X-Forwarded-For": "127.0.0.1"}, req.Headers)
		})
	}
}

func TestHealthRequestRejectsInvalidInput(t *testing.T) {
	base := &Base{topo: healthTopology(t)}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	tests := []struct {
		name, method, component, path, header, value, wantErr string
	}{
		{name: "empty method", method: " ", component: "platform-api", path: "/ready",
			wantErr: "a health request needs a method"},
		{name: "relative path", method: "GET", component: "platform-api", path: "ready",
			wantErr: `health path "ready" must start with /`},
		{name: "unknown component", method: "GET", component: "policy engine", path: "/health",
			wantErr: `unknown health component "policy engine"`},
		{name: "unknown context value in path", method: "GET", component: "platform-api", path: "/${CTX:missing}",
			wantErr: `no value in context for key "missing"`},
		{name: "unknown context value in header", method: "GET", component: "platform-api", path: "/ready",
			header: "X-Forwarded-For", value: "${CTX:missing}", wantErr: `no value in context for key "missing"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := base.healthRequest(ctx, tt.method, tt.component, tt.path, tt.header, tt.value)
			require.ErrorContains(t, err, tt.wantErr)
		})
	}

	_, err := (&Base{topo: &frameworkruntime.Topology{Instances: components.NewSet()}}).
		healthRequest(ctx, "GET", "API Portal", "/ready", "", "")
	require.Error(t, err, "a block without the component has no health URL for it")
}

type fakeDatabaseServer struct {
	calls []string
	err   error
}

func (f *fakeDatabaseServer) Resume(context.Context) error {
	f.calls = append(f.calls, "resume")
	return f.err
}

func (f *fakeDatabaseServer) Unpause(context.Context) error {
	f.calls = append(f.calls, "unpause")
	return f.err
}

func TestRestoreDatabaseServerUndoesTheRecordedOutage(t *testing.T) {
	lookupErr := errors.New("no such server")
	tests := []struct {
		name      string
		id        string
		serverErr error
		lookupErr error
		wantCalls []string
		wantErr   string
	}{
		{name: "stopped server is resumed", id: "postgres/stop", wantCalls: []string{"resume"}},
		{name: "paused server is unpaused", id: "postgres/pause", wantCalls: []string{"unpause"}},
		{name: "restore failure is reported", id: "postgres/stop", serverErr: errors.New("boom"),
			wantCalls: []string{"resume"}, wantErr: "boom"},
		{name: "unknown server", id: "postgres/stop", lookupErr: lookupErr, wantErr: "no such server"},
		{name: "unknown outage", id: "postgres/drop", wantErr: `database outage id "postgres/drop" names no known outage`},
		{name: "missing outage", id: "postgres", wantErr: `malformed database outage id "postgres"`},
		{name: "missing engine", id: "/stop", wantErr: `malformed database outage id "/stop"`},
		{name: "empty id", id: "", wantErr: `malformed database outage id ""`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := &fakeDatabaseServer{err: tt.serverErr}
			var asked components.DBType
			lookup := func(engine components.DBType) (databaseServer, error) {
				asked = engine
				if tt.lookupErr != nil {
					return nil, tt.lookupErr
				}
				return server, nil
			}
			err := restoreDatabaseServer(context.Background(), lookup, tt.id)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
				require.Equal(t, components.Postgres, asked)
			}
			require.Equal(t, tt.wantCalls, server.calls)
		})
	}
}

func TestDatabaseOutageIsRestoredByCleanupUntilTheScenarioRestoresIt(t *testing.T) {
	newContext := func(t *testing.T) (context.Context, *cleanup.Registry) {
		t.Helper()
		ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
		reg := cleanup.NewRegistry(slog.Default())
		require.NoError(t, cleanup.Install(ctx, reg))
		return ctx, reg
	}
	server := &fakeDatabaseServer{}
	lookup := func(components.DBType) (databaseServer, error) { return server, nil }

	t.Run("a failed scenario's outage is undone by cleanup", func(t *testing.T) {
		ctx, reg := newContext(t)
		require.NoError(t, registerDatabaseOutage(ctx, lookup, "postgres", outageStopped))
		require.NoError(t, registerDatabaseOutage(ctx, lookup, "postgres", outagePaused))
		pending := reg.Pending()
		require.Len(t, pending, 2)
		require.Equal(t, databaseOutageKind, pending[0].Kind)

		server.calls = nil
		require.NoError(t, reg.Sweep(ctx))
		require.ElementsMatch(t, []string{"resume", "unpause"}, server.calls)
		require.Zero(t, reg.Count())
	})

	t.Run("a restored outage is not undone again", func(t *testing.T) {
		ctx, reg := newContext(t)
		require.NoError(t, registerDatabaseOutage(ctx, lookup, " postgres ", outageStopped))
		require.NoError(t, deregisterDatabaseOutage(ctx, "postgres", outageStopped))
		require.Zero(t, reg.Count())

		server.calls = nil
		require.NoError(t, reg.Sweep(ctx))
		require.Empty(t, server.calls)
	})

	t.Run("registration needs a cleanup registry", func(t *testing.T) {
		ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
		require.ErrorContains(t, registerDatabaseOutage(ctx, lookup, "postgres", outageStopped), "no registry in context")
		require.ErrorContains(t, deregisterDatabaseOutage(ctx, "postgres", outageStopped), "no registry in context")
	})
}

func TestControlDatabaseServerNeedsTheBlockServer(t *testing.T) {
	base := &Base{topo: &frameworkruntime.Topology{Storage: &frameworkruntime.Provisioned{}}}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	reg := cleanup.NewRegistry(slog.Default())
	require.NoError(t, cleanup.Install(ctx, reg))

	err := base.controlDatabaseServer(ctx, "stop", "postgres")
	require.ErrorContains(t, err, `no "postgres" database server is running`)
	require.Zero(t, reg.Count(), "nothing is registered for a server that was never taken down")
}

func TestResponseArrivedWithin(t *testing.T) {
	base := &Base{}
	fast := publishedContext(t, &httpx.Response{StatusCode: 503, Elapsed: 1500 * time.Millisecond})
	require.NoError(t, base.responseArrivedWithin(fast, "2"))
	require.NoError(t, base.responseArrivedWithin(fast, "1.5"), "the limit is inclusive")
	require.ErrorContains(t, base.responseArrivedWithin(fast, "1"), "the response took 1.5s, longer than 1s")
	require.ErrorContains(t, base.responseArrivedWithin(fast, "-1"), "non-negative")
	require.ErrorContains(t, base.responseArrivedWithin(fast, "soon"), "parsing expected seconds")

	empty := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	require.ErrorContains(t, base.responseArrivedWithin(empty, "2"), "no response has been published")
}

// TestHealthFeatureStepsAreDefined resolves every health feature's steps without running them,
// so a step that matches no pattern, or two, fails before a block is provisioned.
func TestHealthFeatureStepsAreDefined(t *testing.T) {
	for _, relative := range [][]string{
		{"features", "gateway", "core", "health_endpoints.feature"},
		{"features", "gateway", "core", "health_controller_outage.feature"},
		{"features", "gateway", "security", "health_access.feature"},
		{"features", "apiportal", "core", "health.feature"},
		{"features", "apiportal", "security", "health_access.feature"},
		{"features", "management-portal", "core", "health.feature"},
		{"features", "health", "database_outage.feature"},
	} {
		t.Run(strings.Join(relative[1:], "/"), func(t *testing.T) {
			requireFeatureStepsDefined(t, relative...)
		})
	}
}

// healthAnswers serves a health endpoint whose nth answer (from 1) is delays[n-1] late with
// statuses[n-1]; requests past the end repeat the last entry.
func healthAnswers(t *testing.T, delays []time.Duration, statuses []int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		i := min(n, len(statuses)) - 1
		select {
		case <-time.After(delays[min(n, len(delays))-1]):
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(statuses[i])
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func TestPollHealthWithABoundFailsOnTheFirstLateAnswer(t *testing.T) {
	server, calls := healthAnswers(t, []time.Duration{2 * time.Second, 0}, []int{503, 503})
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)
	req := httpx.Request{Method: http.MethodGet, URL: server.URL + "/ready"}

	err := pollHealth(ctx, funnel, req, "platform-api", "/ready", 503, 300*time.Millisecond)
	require.ErrorContains(t, err, "GET platform-api health path /ready did not answer within 300ms")
	require.Equal(t, int32(1), calls.Load(), "a late answer is not retried")
}

func TestPollHealthWithABoundKeepsPollingFastAnswersUntilTheWantedStatus(t *testing.T) {
	server, calls := healthAnswers(t, []time.Duration{0}, []int{200, 200, 503})
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)
	req := httpx.Request{Method: http.MethodGet, URL: server.URL + "/ready"}

	require.NoError(t, pollHealth(ctx, funnel, req, "platform-api", "/ready", 503, 2*time.Second))
	require.Equal(t, int32(3), calls.Load())
	resp, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, 503, resp.StatusCode, "the wanted answer is the one published")
}

func TestPollHealthWithoutABoundRetriesALateAnswer(t *testing.T) {
	server, calls := healthAnswers(t, []time.Duration{600 * time.Millisecond, 0}, []int{200, 503})
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)
	req := httpx.Request{Method: http.MethodGet, URL: server.URL + "/ready"}

	require.NoError(t, pollHealth(ctx, funnel, req, "platform-api", "/ready", 503, 0))
	require.Equal(t, int32(2), calls.Load())
}

func TestSendHealthUntilStatusRejectsAnInvalidAnswerBound(t *testing.T) {
	base := &Base{topo: healthTopology(t)}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	for _, within := range []string{"0", "0.0", "1.2.3"} {
		require.Error(t, base.sendHealthUntilStatus(ctx, "GET", "platform-api", "/ready", 503, within), within)
	}
}

func TestHoldHealthPassesWhenEveryAnswerKeepsTheStatus(t *testing.T) {
	server, calls := healthAnswers(t, []time.Duration{0}, []int{200})
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)
	req := httpx.Request{Method: http.MethodGet, URL: server.URL + "/ready"}

	start := time.Now()
	require.NoError(t, holdHealth(ctx, funnel, req, "gateway runtime", "/ready", 200,
		500*time.Millisecond, 100*time.Millisecond))
	require.GreaterOrEqual(t, time.Since(start), 500*time.Millisecond, "the status is held for the whole period")
	require.GreaterOrEqual(t, calls.Load(), int32(5), "the path is polled throughout the period")
	resp, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, 200, resp.StatusCode)
}

func TestHoldHealthFailsOnTheFirstOtherStatus(t *testing.T) {
	server, calls := healthAnswers(t, []time.Duration{0}, []int{200, 200, 503, 200})
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)
	req := httpx.Request{Method: http.MethodGet, URL: server.URL + "/ready"}

	err := holdHealth(ctx, funnel, req, "gateway runtime", "/ready", 200, 5*time.Second, 50*time.Millisecond)
	require.ErrorContains(t, err, "GET gateway runtime health path /ready answered 503")
	require.Equal(t, int32(3), calls.Load(), "the hold stops at the first other status")
}

func TestHoldHealthFailsOnALateAnswer(t *testing.T) {
	server, calls := healthAnswers(t, []time.Duration{0, 500 * time.Millisecond, 0}, []int{200})
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)
	req := httpx.Request{Method: http.MethodGet, URL: server.URL + "/ready"}

	err := holdHealth(ctx, funnel, req, "gateway runtime", "/ready", 200, 5*time.Second, 100*time.Millisecond)
	require.ErrorContains(t, err, "GET gateway runtime health path /ready failed after")
	require.Equal(t, int32(2), calls.Load())
}

func TestSendHealthKeepingStatusRejectsAnInvalidPeriod(t *testing.T) {
	base := &Base{topo: healthTopology(t)}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	for _, seconds := range []string{"0", "0.0", "1.2.3"} {
		require.Error(t, base.sendHealthKeepingStatus(ctx, "GET", "platform-api", "/ready", 200, seconds), seconds)
	}
}

func TestHealthFunnelTrustsEachComponentsCertificate(t *testing.T) {
	suite, err := New(&frameworkruntime.Topology{})
	require.NoError(t, err)
	require.Same(t, suite.portalFunnel, suite.healthFunnel("API Portal"))
	for _, component := range []string{"platform-api", "gateway controller", "gateway runtime"} {
		require.Same(t, suite.funnel, suite.healthFunnel(component), component)
	}
	require.NotSame(t, suite.funnel, suite.portalFunnel)
}

func TestStoredJSONFieldSteps(t *testing.T) {
	base := &Base{}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	publish := func(body string) {
		require.NoError(t, tcontext.Set(ctx, httpx.ResponseKey, &httpx.Response{Body: []byte(body)}))
	}
	publish(`{"name":"a","doc":{"spec":{"ids":[1,2]}},"empty":"","flag":false}`)

	require.NoError(t, base.storeJSONField(ctx, "name", "name"))
	require.NoError(t, base.storeJSONField(ctx, "doc", "doc"))
	require.NoError(t, base.storeJSONField(ctx, "flag", "flag"))
	stored, err := tcontext.ResolveString(ctx, "name")
	require.NoError(t, err)
	require.Equal(t, "a", stored)
	require.Error(t, base.storeJSONField(ctx, "empty", "empty"))
	require.Error(t, base.storeJSONField(ctx, "missing", "missing"))
	require.Error(t, base.storeJSONField(ctx, "name", " "))

	publish(`{"name":"a","doc":{"spec":{"ids":[1,2]}},"flag":false}`)
	require.NoError(t, base.jsonFieldEqualsStored(ctx, "name", "name"))
	require.NoError(t, base.jsonFieldEqualsStored(ctx, "doc", "doc"))
	require.NoError(t, base.jsonFieldEqualsStored(ctx, "flag", "flag"))

	publish(`{"name":"b","doc":{"spec":{"ids":[2,1]}},"flag":"false"}`)
	require.Error(t, base.jsonFieldEqualsStored(ctx, "name", "name"))
	require.Error(t, base.jsonFieldEqualsStored(ctx, "doc", "doc"))
	require.Error(t, base.jsonFieldEqualsStored(ctx, "flag", "flag"))
	require.Error(t, base.jsonFieldEqualsStored(ctx, "flag", "name"))
	require.Error(t, base.jsonFieldEqualsStored(ctx, "missing", "doc"))
	require.Error(t, base.jsonFieldEqualsStored(ctx, "doc", "unknown"))

	publish(`not json`)
	require.Error(t, base.jsonFieldEqualsStored(ctx, "doc", "doc"))
	require.Error(t, base.storeJSONField(ctx, "doc", "doc"))
}

func TestStoredJSONFieldMarkerResetByOtherStores(t *testing.T) {
	base := &Base{}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	publish := func(body string, headers map[string]string) {
		resp := &httpx.Response{Body: []byte(body), Headers: http.Header{}}
		for name, value := range headers {
			resp.Headers.Set(name, value)
		}
		require.NoError(t, tcontext.Set(ctx, httpx.ResponseKey, resp))
	}

	// A body stored over a JSON value is a string again.
	publish(`{"ids":[1,2]}`, nil)
	require.NoError(t, base.storeJSONField(ctx, "ids", "value"))
	publish(`[1,2]`, nil)
	require.NoError(t, base.storeResponseBody(ctx, "value"))
	publish(`{"ids":[1,2],"text":"[1,2]"}`, nil)
	require.Error(t, base.jsonFieldEqualsStored(ctx, "ids", "value"))
	require.NoError(t, base.jsonFieldEqualsStored(ctx, "text", "value"))

	// So is a header.
	publish(`{"ids":[1,2]}`, map[string]string{"X-Ids": "[1,2]"})
	require.NoError(t, base.storeJSONField(ctx, "ids", "value"))
	require.NoError(t, base.jsonFieldEqualsStored(ctx, "ids", "value"))
	require.NoError(t, base.storeResponseHeader(ctx, "X-Ids", "value"))
	publish(`{"ids":[1,2],"text":"[1,2]"}`, nil)
	require.Error(t, base.jsonFieldEqualsStored(ctx, "ids", "value"))
	require.NoError(t, base.jsonFieldEqualsStored(ctx, "text", "value"))

	// And a value another step sets directly.
	publish(`{"ids":[1,2]}`, nil)
	require.NoError(t, base.storeJSONField(ctx, "ids", "value"))
	require.NoError(t, tcontext.Set(ctx, "value", "[2,1]"))
	publish(`{"ids":[2,1]}`, nil)
	require.Error(t, base.jsonFieldEqualsStored(ctx, "ids", "value"))

	// A stored JSON value is found through the bracketed key form too.
	publish(`{"ids":[1,2]}`, nil)
	require.NoError(t, base.storeJSONField(ctx, "ids", "value"))
	require.NoError(t, base.jsonFieldEqualsStored(ctx, "ids", "<value>"))
	publish(`{"ids":[1,2],"text":"[1,2]"}`, nil)
	require.Error(t, base.jsonFieldEqualsStored(ctx, "text", "<value>"))
}

func TestStoredJSONFieldKeepsLargeIntegers(t *testing.T) {
	base := &Base{}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	publish := func(body string) {
		require.NoError(t, tcontext.Set(ctx, httpx.ResponseKey, &httpx.Response{Body: []byte(body)}))
	}
	publish(`{"n":{"id":9007199254740993}}`)
	require.NoError(t, base.storeJSONField(ctx, "n", "n"))
	stored, err := tcontext.ResolveString(ctx, "n")
	require.NoError(t, err)
	require.Equal(t, `{"id":9007199254740993}`, stored)
	require.NoError(t, base.jsonFieldEqualsStored(ctx, "n", "n"))

	// Float64 decoding would make these equal.
	publish(`{"n":{"id":9007199254740992}}`)
	require.Error(t, base.jsonFieldEqualsStored(ctx, "n", "n"))

	// Key order and spacing do not matter.
	publish(`{"m":{"b":1,"a":[1, 2]}}`)
	require.NoError(t, base.storeJSONField(ctx, "m", "m"))
	publish(`{"m":{"a":[1,2],"b":1}}`)
	require.NoError(t, base.jsonFieldEqualsStored(ctx, "m", "m"))
}
