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
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
)

// TestMain initializes the metrics registry before any test runs. The sinks record
// counters on every write, and the metric variables are nil until Init() is called,
// so without this the first Write would panic on a nil interface.
func TestMain(m *testing.M) {
	// Enabled must be set BEFORE Init: Init is a sync.Once, and with Enabled
	// false it builds an empty registry and registers nothing, so any test that
	// inspects a metric would silently see no series at all.
	metrics.Enabled = true
	metrics.Init()
	os.Exit(m.Run())
}

// useWriterSink redirects a Log publisher's output to w, replacing whatever sinks
// its config produced. Tests use this to capture the emitted bytes instead of
// writing to the process's real stdout.
func useWriterSink(l *Log, w io.Writer) {
	l.sinks = []Sink{newWriterSink(w, "test", nil)}
}

// newLogToFile builds a Log publisher that writes to a temp file, returning the
// publisher and a function that reads back what was written.
func newLogToFile(t *testing.T, cfg *config.TrafficLoggingConfig) (*Log, func() string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "out.log")
	f, err := os.Create(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	l, err := NewLog(cfg, nil)
	require.NoError(t, err)
	useWriterSink(l, f)
	return l, func() string {
		require.NoError(t, f.Sync())
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(data)
	}
}

// bothFlowsConfig returns a TrafficLoggingConfig that opts in to logging both
// request and response headers and payloads — the "log everything captured" case.
// Callers needing additional fields (MaskedHeaders, MaxPayloadSize, ...) can set
// them on the returned pointer before passing it to newLogToFile/NewLog.
func bothFlowsConfig() *config.TrafficLoggingConfig {
	return &config.TrafficLoggingConfig{
		Enabled:         true,
		RequestHeaders:  true,
		RequestBody:     true,
		ResponseHeaders: true,
		ResponseBody:    true,
	}
}

// decodeLine parses the single JSON line emitted by the Log publisher.
func decodeLine(t *testing.T, out string) map[string]interface{} {
	t.Helper()
	var decoded map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(out), &decoded))
	return decoded
}

// headerMap returns the JSON-decoded header object as map[string]interface{} for
// easy key/value assertions. Fails the test if v is not the expected type.
func headerMap(t *testing.T, v interface{}) map[string]interface{} {
	t.Helper()
	m, ok := v.(map[string]interface{})
	require.True(t, ok, "expected header object (map[string]interface{}), got %T", v)
	return m
}

func TestNewLog_NilConfig(t *testing.T) {
	l, err := NewLog(nil, nil)
	require.NoError(t, err)
	require.NotNil(t, l)
	assert.Empty(t, l.maskedHeaders)
}

// Traffic logging disabled (the default) -> every event is skipped.
func TestLog_Publish_SkipsWhenGlobalDisabled(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{})
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"x-foo":"bar"}`

	l.Publish(event)

	assert.Empty(t, read(), "traffic logging disabled -> event must not be logged")
}

func TestLog_Publish_WritesJSONLineWithLatencies(t *testing.T) {
	l, read := newLogToFile(t, bothFlowsConfig())
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"x-foo":"bar"}`

	l.Publish(event)

	out := read()
	// Single line (one trailing newline).
	assert.Equal(t, 1, strings.Count(strings.TrimRight(out, "\n"), "\n")+1)

	decoded := decodeLine(t, out)
	api := decoded["api"].(map[string]interface{})
	assert.Equal(t, "test-api", api["name"])
	reqH := headerMap(t, decoded["requestHeaders"])
	assert.Equal(t, "bar", reqH["x-foo"])

	// ALS-derived latencies are always present in the line, including for
	// requests an auth policy short-circuited (denied) before any backend
	// response existed. The traffic log carries microsecond-precision timings,
	// separate from Moesif's ms fields.
	latencies := decoded["latencies"].(map[string]interface{})
	assert.Equal(t, float64(250000), latencies["durationUs"])
}

func TestLog_Publish_MasksHeaders(t *testing.T) {
	cfg := bothFlowsConfig()
	cfg.MaskedHeaders = []string{"Authorization"}
	l, read := newLogToFile(t, cfg)
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"Authorization":"Bearer secret","x-foo":"bar"}`
	event.Properties["responseHeaders"] = `{"authorization":"Bearer secret2"}`

	l.Publish(event)

	decoded := decodeLine(t, read())
	reqH := headerMap(t, decoded["requestHeaders"])
	assert.Equal(t, "****", reqH["Authorization"]) // masked
	assert.Equal(t, "bar", reqH["x-foo"])          // untouched

	resH := headerMap(t, decoded["responseHeaders"])
	assert.Equal(t, "****", resH["authorization"]) // case-insensitive match
}

// fields.exclude with a dotted path drops a specific header entirely (vs masking which redacts).
func TestLog_Publish_ExcludeHeadersDrops(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		MaskedHeaders:  []string{"authorization"},
		Enabled:        true,
		RequestHeaders: true,
		ExcludeFields:  []string{"requestHeaders.X-Secret"},
	})
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"Authorization":"Bearer s","X-Secret":"top","x-foo":"bar"}`

	l.Publish(event)

	decoded := decodeLine(t, read())
	reqH := headerMap(t, decoded["requestHeaders"])

	_, hasSecret := reqH["X-Secret"]
	assert.False(t, hasSecret, "excluded header must be dropped")
	assert.Equal(t, "****", reqH["Authorization"], "masked header still redacted")
	assert.Equal(t, "bar", reqH["x-foo"])
}

// headers:false omits the headers property; disabled response flags omit the whole side.
func TestLog_Publish_DisabledFieldsOmitted(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled:        true,
		RequestHeaders: false,
		RequestBody:    true,
		// ResponseHeaders/ResponseBody left false -> both response props dropped.
	})
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"x-foo":"bar"}`
	event.Properties["request_payload"] = "req-body"
	event.Properties["responseHeaders"] = `{"x-bar":"baz"}`
	event.Properties["response_payload"] = "resp-body"

	l.Publish(event)

	decoded := decodeLine(t, read())
	_, hasReqHeaders := decoded["requestHeaders"]
	assert.False(t, hasReqHeaders, "request headers disabled -> omitted")
	assert.Equal(t, "req-body", decoded["requestBody"], "request payload enabled -> kept")

	_, hasRespHeaders := decoded["responseHeaders"]
	_, hasRespPayload := decoded["responseBody"]
	assert.False(t, hasRespHeaders, "response headers disabled -> omitted")
	assert.False(t, hasRespPayload, "response payload disabled -> omitted")
}

func TestLog_Publish_DoesNotMutateSharedEvent(t *testing.T) {
	cfg := bothFlowsConfig()
	cfg.MaskedHeaders = []string{"authorization"}
	l, _ := newLogToFile(t, cfg)
	event := createBaseEvent()
	original := `{"authorization":"Bearer secret"}`
	event.Properties["requestHeaders"] = original

	l.Publish(event)

	// The shared event (read by other publishers) must be untouched.
	assert.Equal(t, original, event.Properties["requestHeaders"])
}

func TestLog_Publish_NilEvent(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{})
	assert.NotPanics(t, func() { l.Publish(nil) })
	assert.Empty(t, read())
}

// Field selection (exclude): named keys are dropped, everything else remains,
// even a key ("requestBody") that would otherwise be present.
func TestLog_Publish_FieldsExclude(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled:        true,
		RequestHeaders: true,
		RequestBody:    true,
		ExcludeFields:  []string{"operation", "requestBody"},
	})
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"x-foo":"bar"}`
	event.Properties["request_payload"] = "secret-body"

	l.Publish(event)
	decoded := decodeLine(t, read())

	_, hasOp := decoded["operation"]
	assert.False(t, hasOp, "operation excluded")
	assert.Contains(t, decoded, "api", "api kept")
	assert.Contains(t, decoded, "latencies", "latencies kept")
	_, hasPayload := decoded["requestBody"]
	assert.False(t, hasPayload, "requestBody excluded even though request_body:true")
	assert.Contains(t, decoded, "requestHeaders", "requestHeaders kept (not excluded)")
}

// An unrelated fields.exclude entry (dropping one header sub-key) must not defeat
// an explicitly configured flow's payload:false/headers:true booleans. Regression
// test for a bug where any fields.exclude entry made the per-flow booleans
// globally inert, silently re-enabling payload logging that request_body:false
// was supposed to suppress.
func TestLog_Publish_FieldsExcludeDoesNotOverrideExplicitFlowBooleans(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled:         true,
		RequestHeaders:  true,
		RequestBody:     false,
		ResponseHeaders: true,
		ResponseBody:    false,
		ExcludeFields:   []string{"requestHeaders.Cookie"},
	})
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"Cookie":"sid=1","x-foo":"bar"}`
	event.Properties["request_payload"] = "secret-request-body"
	event.Properties["responseHeaders"] = `{"x-bar":"baz"}`
	event.Properties["response_payload"] = "secret-response-body"

	l.Publish(event)
	decoded := decodeLine(t, read())

	_, hasReqBody := decoded["requestBody"]
	assert.False(t, hasReqBody, "request_body:false must still suppress the request body")
	_, hasRespBody := decoded["responseBody"]
	assert.False(t, hasRespBody, "response_body:false must still suppress the response body")

	reqH := headerMap(t, decoded["requestHeaders"])
	_, hasCookie := reqH["Cookie"]
	assert.False(t, hasCookie, "excluded header sub-key still dropped")
	assert.Equal(t, "bar", reqH["x-foo"], "other request headers still present")

	respH := headerMap(t, decoded["responseHeaders"])
	assert.Equal(t, "baz", respH["x-bar"], "response headers still present per response_headers:true")
}

// A fields.exclude header sub-key must match regardless of casing on either side
// (config or the header the upstream actually returned), since HTTP header names
// are case-insensitive and an upstream may return e.g. "Set-Cookie" while the
// operator wrote "responseHeaders.set-cookie" in config.
func TestLog_Publish_FieldsExcludeHeaderSubKeyCaseInsensitive(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled:         true,
		ResponseHeaders: true,
		ExcludeFields:   []string{"responseHeaders.set-cookie"},
	})
	event := createBaseEvent()
	event.Properties["responseHeaders"] = `{"Set-Cookie":"sid=1","x-bar":"baz"}`

	l.Publish(event)
	decoded := decodeLine(t, read())

	respH := headerMap(t, decoded["responseHeaders"])
	_, hasCookie := respH["Set-Cookie"]
	assert.False(t, hasCookie, "excluded header sub-key dropped despite case mismatch")
	assert.Equal(t, "baz", respH["x-bar"], "other response headers still present")
}

// A properties $ctx: expression can expose a whole CEL map wholesale (e.g.
// "$ctx:auth.property" for a token's full, dynamically-shaped claim set) rather
// than flattening it into one property per claim. exclude_fields must be able to
// reach one specific key inside that nested object via a multi-level dotted path.
func TestLog_Publish_FieldsExcludeMultiLevelPath(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled: true,
		Properties: map[string]string{
			"claims": "$ctx:auth.property",
		},
		ExcludeFields: []string{"properties.claims.internal_debug"},
	})
	event := createBaseEvent()
	event.Properties[dto.PropKeyAuthProperties] = `{"tenant":"acme","internal_debug":"xyz"}`

	l.Publish(event)
	decoded := decodeLine(t, read())

	props, ok := decoded["properties"].(map[string]interface{})
	require.True(t, ok, "properties present")
	claims, ok := props["claims"].(map[string]interface{})
	require.True(t, ok, "nested claims object still present")
	_, hasDebug := claims["internal_debug"]
	assert.False(t, hasDebug, "excluded nested key dropped")
	assert.Equal(t, "acme", claims["tenant"], "sibling key under the nested object still present")
}

// Emptying a nested object via a multi-level exclude must collapse every level
// that becomes empty as a result, all the way up — not leave "claims": {} or
// "properties": {} lingering in the output.
func TestLog_Publish_FieldsExcludeMultiLevelPath_CollapsesEmptyParents(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled: true,
		Properties: map[string]string{
			"claims": "$ctx:auth.property",
		},
		ExcludeFields: []string{"properties.claims.internal_debug"},
	})
	event := createBaseEvent()
	// The only claim present is the one being excluded.
	event.Properties[dto.PropKeyAuthProperties] = `{"internal_debug":"xyz"}`

	l.Publish(event)
	decoded := decodeLine(t, read())

	_, hasProperties := decoded["properties"]
	assert.False(t, hasProperties, "emptied properties object removed entirely, not left as {}")
}

// A dotted path that reaches past a header's value (always a string, never an
// object) must be a graceful no-op, not a panic or data corruption.
func TestLog_Publish_FieldsExcludePastHeaderValueIsNoOp(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled:        true,
		RequestHeaders: true,
		ExcludeFields:  []string{"requestHeaders.x-foo.bar"},
	})
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"x-foo":"bar-value"}`

	l.Publish(event)
	decoded := decodeLine(t, read())

	reqH := headerMap(t, decoded["requestHeaders"])
	assert.Equal(t, "bar-value", reqH["x-foo"], "path deeper than a header's string value is a no-op")
}

// Output-side payload truncation (0 = no limit).
func TestLog_Publish_TruncatesPayload(t *testing.T) {
	cfg := bothFlowsConfig()
	cfg.MaxPayloadSize = 5
	l, read := newLogToFile(t, cfg)
	event := createBaseEvent()
	event.Properties["request_payload"] = "hello world"
	event.Properties["response_payload"] = "goodbye world"

	l.Publish(event)
	decoded := decodeLine(t, read())
	assert.Equal(t, "hello", decoded["requestBody"])
	assert.Equal(t, "goodb", decoded["responseBody"])
}

func TestLog_Publish_NoTruncationWhenZero(t *testing.T) {
	cfg := bothFlowsConfig()
	cfg.MaxPayloadSize = 0
	l, read := newLogToFile(t, cfg)
	event := createBaseEvent()
	event.Properties["request_payload"] = "hello world"

	l.Publish(event)
	decoded := decodeLine(t, read())
	assert.Equal(t, "hello world", decoded["requestBody"])
}

func TestLog_Publish_UnparseableHeadersDropped(t *testing.T) {
	cfg := bothFlowsConfig()
	cfg.MaskedHeaders = []string{"authorization"}
	l, read := newLogToFile(t, cfg)
	event := createBaseEvent()
	event.Properties["requestHeaders"] = "not-json"

	l.Publish(event)

	decoded := decodeLine(t, read())
	_, hasHeaders := decoded["requestHeaders"]
	assert.False(t, hasHeaders, "unparseable header value must be silently dropped")
}

// TestLog_Publish_GoldenLine_HeaderSourceIndependent is the "Step 4" safety net:
// event.Properties[dto.PropKeyRequestHeaders/PropKeyResponseHeaders] can now
// arrive as EITHER an already-typed map[string]string (a correlation-store hit —
// see internal/analytics/correlation) or a JSON string (the metadata-decode
// fallback path, used exactly as it always has been on a store miss). Both must
// produce byte-identical output for the same logical header content: this locks
// that in so the store-hit fast path can never silently diverge from the
// fallback path's behavior.
func TestLog_Publish_GoldenLine_HeaderSourceIndependent(t *testing.T) {
	cfg := bothFlowsConfig()
	cfg.MaskedHeaders = []string{"authorization"}

	stringEvent := createBaseEvent()
	// Both events must share one fixed timestamp: createBaseEvent stamps
	// RequestTimestamp from time.Now() independently per call, and the two
	// Publish calls below are otherwise close enough together to usually land in
	// the same millisecond -- but "usually" isn't good enough for a byte-equality
	// assertion, and this did flake under -race's slower scheduling.
	fixedTimestamp := stringEvent.RequestTimestamp
	stringEvent.Properties[dto.PropKeyRequestHeaders] = `{"Authorization":"Bearer secret","X-Foo":"bar"}`
	stringEvent.Properties[dto.PropKeyResponseHeaders] = `{"Content-Type":"application/json"}`

	typedEvent := createBaseEvent()
	typedEvent.RequestTimestamp = fixedTimestamp
	typedEvent.Properties[dto.PropKeyRequestHeaders] = map[string]string{"Authorization": "Bearer secret", "X-Foo": "bar"}
	typedEvent.Properties[dto.PropKeyResponseHeaders] = map[string]string{"Content-Type": "application/json"}

	lString, readString := newLogToFile(t, cfg)
	lString.Publish(stringEvent)

	lTyped, readTyped := newLogToFile(t, cfg)
	lTyped.Publish(typedEvent)

	stringOut := readString()
	typedOut := readTyped()
	require.NotEmpty(t, stringOut)
	assert.Equal(t, stringOut, typedOut, "store-hit (typed) and fallback (string) header sources must produce byte-identical log lines")

	// Sanity-check the golden line actually captured masking and both headers,
	// so an empty/degenerate line couldn't trivially satisfy the equality above.
	decoded := decodeLine(t, stringOut)
	reqH := headerMap(t, decoded["requestHeaders"])
	assert.Equal(t, "****", reqH["Authorization"])
	assert.Equal(t, "bar", reqH["X-Foo"])
	resH := headerMap(t, decoded["responseHeaders"])
	assert.Equal(t, "application/json", resH["Content-Type"])
}

// A non-nil Target/API/Operation whose fields are all zero must not surface as
// an empty "{}" object in the log line — it should be omitted entirely, same as
// if the pointer itself were nil.
func TestLog_Publish_EmptyStructFieldsOmitted(t *testing.T) {
	l, read := newLogToFile(t, bothFlowsConfig())
	event := createBaseEvent()
	event.API = &dto.ExtendedAPI{}
	event.Operation = &dto.Operation{}
	event.Target = &dto.Target{}

	l.Publish(event)

	decoded := decodeLine(t, read())
	_, hasAPI := decoded["api"]
	_, hasOperation := decoded["operation"]
	_, hasTarget := decoded["target"]
	assert.False(t, hasAPI, "all-zero api must be omitted, not emitted as {}")
	assert.False(t, hasOperation, "all-zero operation must be omitted, not emitted as {}")
	assert.False(t, hasTarget, "all-zero target must be omitted, not emitted as {}")
}

// The matched operation path template is emitted under operation.pathTemplate,
// relative to the API context, next to the concrete operation.path.
func TestLog_Publish_OperationPathTemplate(t *testing.T) {
	l, read := newLogToFile(t, bothFlowsConfig())
	event := createBaseEvent()
	event.Operation.APIResourceTemplate = "/test/student/123"
	event.Properties[dto.PropKeyOperationPath] = "/student/{ID}"

	l.Publish(event)

	decoded := decodeLine(t, read())
	op, ok := decoded["operation"].(map[string]interface{})
	require.True(t, ok, "operation object must be present")
	assert.Equal(t, "GET", op["method"])
	assert.Equal(t, "/test/student/123", op["path"])
	assert.Equal(t, "/student/{ID}", op["pathTemplate"])
}

// With no matched operation template, pathTemplate is omitted rather than emitted as "".
func TestLog_Publish_OperationPathTemplateOmittedWhenAbsent(t *testing.T) {
	l, read := newLogToFile(t, bothFlowsConfig())
	event := createBaseEvent()

	l.Publish(event)

	decoded := decodeLine(t, read())
	op, ok := decoded["operation"].(map[string]interface{})
	require.True(t, ok, "operation object must be present")
	_, hasTemplate := op["pathTemplate"]
	assert.False(t, hasTemplate, "pathTemplate must be absent when no template was matched")
}

// operation.pathTemplate alone can be dropped with a dotted exclude_fields path.
func TestLog_Publish_FieldsExcludeOperationPathTemplate(t *testing.T) {
	cfg := bothFlowsConfig()
	cfg.ExcludeFields = []string{"operation.pathTemplate"}
	l, read := newLogToFile(t, cfg)
	event := createBaseEvent()
	event.Properties[dto.PropKeyOperationPath] = "/student/{ID}"

	l.Publish(event)

	decoded := decodeLine(t, read())
	op, ok := decoded["operation"].(map[string]interface{})
	require.True(t, ok, "operation object must be present")
	assert.Equal(t, "/resource", op["path"])
	_, hasTemplate := op["pathTemplate"]
	assert.False(t, hasTemplate, "excluded operation.pathTemplate must be absent")
}

// A Target with at least one non-zero field must still be emitted in full.
func TestLog_Publish_NonEmptyTargetKept(t *testing.T) {
	l, read := newLogToFile(t, bothFlowsConfig())
	event := createBaseEvent()
	event.Target = &dto.Target{Destination: "backend-1"}

	l.Publish(event)

	decoded := decodeLine(t, read())
	target, ok := decoded["target"].(map[string]interface{})
	require.True(t, ok, "target with a non-zero field must be present")
	assert.Equal(t, "backend-1", target["destination"])
}

// Application is omitted entirely for unauthenticated requests (all fields empty).
func TestLog_Publish_UnauthenticatedRequestOmitsApplication(t *testing.T) {
	l, read := newLogToFile(t, bothFlowsConfig())
	event := createBaseEvent()
	event.Application = &dto.Application{} // all fields are ""

	l.Publish(event)

	decoded := decodeLine(t, read())
	_, hasApp := decoded["application"]
	assert.False(t, hasApp, "application with all-empty fields must be absent")
}

// TrafficLogAPI uses clean field names (id/name/kind) not the Moesif apiId/apiName/apiType.
func TestLog_Publish_APIFieldNames(t *testing.T) {
	l, read := newLogToFile(t, bothFlowsConfig())
	event := createBaseEvent()

	l.Publish(event)

	decoded := decodeLine(t, read())
	api, ok := decoded["api"].(map[string]interface{})
	require.True(t, ok, "api object must be present")
	assert.Equal(t, "api-123", api["id"])
	assert.Equal(t, "test-api", api["name"])
	assert.Equal(t, "v1.0", api["version"])
	assert.Equal(t, "Rest", api["kind"])
	assert.Equal(t, "/test", api["context"])
	assert.Equal(t, "project-123", api["projectId"])
	// Moesif-specific keys must not bleed into traffic logs.
	for _, moesifKey := range []string{"apiId", "apiName", "apiCreator", "apiCreatorTenantDomain", "organizationId"} {
		_, present := api[moesifKey]
		assert.False(t, present, "Moesif field %q must not appear in traffic log", moesifKey)
	}
}

// Traffic logging emits a line for every request, including ones an auth policy
// short-circuited (denied) before any backend response existed — the key win of
// the config-only, no-policy design.
func TestLog_Publish_GlobalFallback_UsedWhenNoDirective(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled:        true,
		RequestHeaders: true,
	})
	event := createBaseEvent() // e.g. a denied/401 request
	event.ProxyResponseCode = 401
	event.Properties["requestHeaders"] = `{"x-foo":"bar"}`

	l.Publish(event)

	decoded := decodeLine(t, read())
	assert.Equal(t, float64(401), decoded["status"])
	reqH := headerMap(t, decoded["requestHeaders"])
	assert.Equal(t, "bar", reqH["x-foo"])
}

// When traffic logging is disabled (the default), every event is skipped —
// regression guard for the base case.
func TestLog_Publish_GlobalFallbackDisabled_StillSkipsWhenNoDirective(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{})
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"x-foo":"bar"}`

	l.Publish(event)

	assert.Empty(t, read(), "traffic logging disabled -> skip")
}

// The directive's request/response body and header toggles select fields
// exactly like an explicit flow configuration.
func TestLog_Publish_GlobalFallback_FlowToggles(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled:         true,
		RequestHeaders:  true,
		RequestBody:     false,
		ResponseHeaders: false,
		ResponseBody:    true,
	})
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"x-foo":"bar"}`
	event.Properties["request_payload"] = "req-body"
	event.Properties["responseHeaders"] = `{"x-bar":"baz"}`
	event.Properties["response_payload"] = "resp-body"

	l.Publish(event)

	decoded := decodeLine(t, read())
	_, hasReqHeaders := decoded["requestHeaders"]
	assert.True(t, hasReqHeaders, "request_headers:true -> included")
	_, hasReqBody := decoded["requestBody"]
	assert.False(t, hasReqBody, "request_body:false -> omitted")
	_, hasRespHeaders := decoded["responseHeaders"]
	assert.False(t, hasRespHeaders, "response_headers:false -> omitted")
	assert.Equal(t, "resp-body", decoded["responseBody"], "response_body:true -> included")
}

// masked_headers and max_payload_size apply to every line.
func TestLog_Publish_GlobalFallback_MaskingAndTruncationApply(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		MaskedHeaders:  []string{"authorization"},
		MaxPayloadSize: 5,
		Enabled:        true,
		RequestHeaders: true,
		RequestBody:    true,
	})
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"Authorization":"Bearer secret","x-foo":"bar"}`
	event.Properties["request_payload"] = "hello world"

	l.Publish(event)

	decoded := decodeLine(t, read())
	reqH := headerMap(t, decoded["requestHeaders"])
	assert.Equal(t, "****", reqH["Authorization"])
	assert.Equal(t, "hello", decoded["requestBody"])
}

// The directive's exclude_fields projection layers on top of the flow toggles.
func TestLog_Publish_GlobalFallback_FieldsProjection(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled:        true,
		RequestHeaders: true,
		RequestBody:    true,
		ExcludeFields:  []string{"requestBody"},
	})
	event := createBaseEvent()
	event.Properties["requestHeaders"] = `{"x-foo":"bar"}`
	event.Properties["request_payload"] = "secret-body"

	l.Publish(event)

	decoded := decodeLine(t, read())
	_, hasBody := decoded["requestBody"]
	assert.False(t, hasBody, "fields.exclude=[requestBody] must drop it from the line")
	assert.Contains(t, decoded, "requestHeaders")
}

func TestBuildGlobalDirective_DisabledReturnsNil(t *testing.T) {
	dir := buildGlobalDirective(config.TrafficLoggingConfig{Enabled: false})
	assert.Nil(t, dir)
}

// End-to-end: traffic_logging.properties resolves "$ctx:" expressions against
// the event and emits them under the top-level "properties" object.
func TestLog_Publish_GlobalFallback_PropertiesResolveCtx(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled: true,
		Properties: map[string]string{
			"env":     "prod",
			"apiName": "$ctx:api.name",
			"status":  "$ctx:response.status",
		},
	})
	event := createBaseEvent()
	event.ProxyResponseCode = 201

	l.Publish(event)

	decoded := decodeLine(t, read())
	props, ok := decoded["properties"].(map[string]interface{})
	require.True(t, ok, "expected top-level properties object")
	assert.Equal(t, "prod", props["env"])
	assert.Equal(t, "test-api", props["apiName"])
	assert.Equal(t, float64(201), props["status"])
}

// No properties configured -> no "properties" key on the line.
func TestLog_Publish_GlobalFallback_NoPropertiesConfiguredOmitsKey(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{Enabled: true})
	event := createBaseEvent()

	l.Publish(event)

	decoded := decodeLine(t, read())
	_, present := decoded["properties"]
	assert.False(t, present)
}

// resolveGlobalDirective must never mutate the shared l.globalDir: successive
// requests for different APIs must not leak each other's resolved properties.
// Each Publish call is directed to its own temp file so the two lines can be
// decoded independently.
func TestLog_Publish_GlobalFallback_PropertiesDoNotLeakAcrossRequests(t *testing.T) {
	l, err := NewLog(&config.TrafficLoggingConfig{
		Enabled:    true,
		Outputs:    []string{config.TrafficLogSinkStdout},
		Properties: map[string]string{"apiName": "$ctx:api.name"},
	}, nil)
	require.NoError(t, err)
	require.Nil(t, l.globalDir.Properties, "globalDir must never carry baked-in properties")

	readOnce := func(event *dto.Event) map[string]interface{} {
		path := filepath.Join(t.TempDir(), "out.log")
		f, err := os.Create(path)
		require.NoError(t, err)
		// Assert on Close: an error here would mean a write never reached the
		// file, which would otherwise surface as a confusing decode failure
		// rather than as the write problem it actually is.
		defer func() { require.NoError(t, f.Close()) }()
		useWriterSink(l, f)

		l.Publish(event)

		require.NoError(t, f.Sync())
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return decodeLine(t, string(data))
	}

	first := createBaseEvent()
	first.API.APIName = "api-one"
	firstLine := readOnce(first)
	assert.Equal(t, "api-one", firstLine["properties"].(map[string]interface{})["apiName"])

	require.Nil(t, l.globalDir.Properties, "globalDir must remain unmutated after a Publish call")

	second := createBaseEvent()
	second.API.APIName = "api-two"
	secondLine := readOnce(second)
	assert.Equal(t, "api-two", secondLine["properties"].(map[string]interface{})["apiName"])
}

// Stress the concurrency-safety claim in resolveGlobalDirective's doc comment:
// many goroutines (standing in for concurrent ALS streams) calling Publish at
// once, each with a different API name, must never race on the shared
// l.globalDir. Run with -race to make this meaningful.
func TestLog_Publish_GlobalFallback_ConcurrentPropertiesNoRace(t *testing.T) {
	l, err := NewLog(&config.TrafficLoggingConfig{
		Enabled:    true,
		Outputs:    []string{config.TrafficLogSinkStdout},
		Properties: map[string]string{"apiName": "$ctx:api.name"},
	}, nil)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "out.log")
	f, err := os.Create(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	useWriterSink(l, f)

	const n = 50
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			event := createBaseEvent()
			event.API.APIName = fmt.Sprintf("api-%d", i)
			l.Publish(event)
		}(i)
	}
	wg.Wait()

	require.Nil(t, l.globalDir.Properties, "globalDir must remain unmutated after concurrent Publish calls")
}

// Top-level fields — status, correlationId, client — are always present when set.
func TestLog_Publish_TopLevelFieldsPresent(t *testing.T) {
	l, read := newLogToFile(t, bothFlowsConfig())
	event := createBaseEvent()

	l.Publish(event)

	decoded := decodeLine(t, read())
	assert.Equal(t, float64(200), decoded["status"], "proxy response code must appear as status")
	assert.Equal(t, "corr-123", decoded["correlationId"])
	client, ok := decoded["client"].(map[string]interface{})
	require.True(t, ok, "client object must be present")
	assert.Equal(t, "192.168.1.1", client["ip"])
	assert.Equal(t, "test-agent", client["userAgent"])
}

func TestLog_Publish_CarriesComponentField(t *testing.T) {
	l, read := newLogToFile(t, bothFlowsConfig())

	l.Publish(createBaseEvent())

	out := read()
	assert.True(t, strings.HasPrefix(out, "{"), "traffic-log line must start with '{', got: %q", out)

	decoded := decodeLine(t, out)
	assert.Equal(t, "pol", decoded["component"])
}

// The traffic log must actually EMIT the failure classification. This is the test whose
// absence let the gap ship: prepareAnalyticEvent built Event.Error, and the publisher —
// which projects Event into its own struct rather than serialising it — silently dropped it,
// so a fault line said only "status 401" while the code, class and failing policy were sat
// on an event field nothing read.
func TestLog_Publish_CarriesTheFailureClassification(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{Enabled: true})
	event := createBaseEvent()
	event.ErrorType = "AUTH"
	event.Error = &dto.Error{
		ErrorCode:    900902,
		ErrorMessage: dto.AuthenticationFailure,
		Type:         "authentication",
		Direction:    "request",
		Summary:      "Valid credentials required",
		Policy:       "jwt-auth",
		PolicyPhase:  "request_headers",
		Source:       "gateway",
	}

	l.Publish(event)
	decoded := decodeLine(t, read())

	assert.Equal(t, "AUTH", decoded["errorType"])
	errObj, ok := decoded["error"].(map[string]interface{})
	require.True(t, ok, "expected an error object, got %T", decoded["error"])
	assert.Equal(t, float64(900902), errObj["errorCode"])
	assert.Equal(t, "AUTHENTICATION_FAILURE", errObj["errorMessage"])
	assert.Equal(t, "jwt-auth", errObj["policy"], "which policy failed is the point of this")
	assert.Equal(t, "gateway", errObj["source"], "a status alone cannot say this")
	assert.Equal(t, "request_headers", errObj["policyPhase"])
}

// A successful request must not acquire an error object. Both fields are omitempty, so a
// success line has to be byte-identical to what it was before the fault flow existed.
func TestLog_Publish_SuccessLineHasNoErrorObject(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{Enabled: true})

	l.Publish(createBaseEvent())
	decoded := decodeLine(t, read())

	assert.NotContains(t, decoded, "error")
	assert.NotContains(t, decoded, "errorType")
}

// The error object is a structural field — always on, like api/operation/target — so the
// off-switch has to be fields.exclude rather than a new config flag. This pins that it
// works, including on a nested path, since that is the whole reason no new flag was added.
func TestLog_Publish_FieldsExcludeDropsTheError(t *testing.T) {
	t.Run("whole object", func(t *testing.T) {
		l, read := newLogToFile(t, &config.TrafficLoggingConfig{
			Enabled:       true,
			ExcludeFields: []string{"error"},
		})
		event := createBaseEvent()
		event.ErrorType = "AUTH"
		event.Error = &dto.Error{ErrorCode: 900902, Policy: "jwt-auth"}

		l.Publish(event)
		decoded := decodeLine(t, read())

		assert.NotContains(t, decoded, "error", "excluded wholesale")
		assert.Equal(t, "AUTH", decoded["errorType"], "the sibling category is a separate key")
	})

	t.Run("one nested field", func(t *testing.T) {
		l, read := newLogToFile(t, &config.TrafficLoggingConfig{
			Enabled:       true,
			ExcludeFields: []string{"error.summary"},
		})
		event := createBaseEvent()
		event.Error = &dto.Error{
			ErrorCode: 900902,
			Summary:   "Valid credentials required",
			Policy:    "jwt-auth",
		}

		l.Publish(event)
		decoded := decodeLine(t, read())

		errObj, ok := decoded["error"].(map[string]interface{})
		require.True(t, ok)
		assert.NotContains(t, errObj, "summary", "the client-facing text can be dropped alone")
		assert.Equal(t, "jwt-auth", errObj["policy"], "without losing the attribution")
	})
}

// The publisher shares dto.Error by pointer rather than copying it, so this pins that
// publishing does not mutate the event other publishers also receive.
func TestLog_Publish_DoesNotMutateSharedError(t *testing.T) {
	l, read := newLogToFile(t, &config.TrafficLoggingConfig{
		Enabled:       true,
		ExcludeFields: []string{"error.summary"},
	})
	event := createBaseEvent()
	event.Error = &dto.Error{ErrorCode: 900902, Summary: "Valid credentials required"}

	l.Publish(event)
	_ = read()

	assert.Equal(t, "Valid credentials required", event.Error.Summary,
		"exclusion is a projection of the emitted JSON, never an edit to the shared event")
}

// fixedRequestTime is the request time used where a test compares whole lines.
var fixedRequestTime = time.Date(2026, 10, 30, 10, 15, 30, 123_000_000, time.UTC)

// defaultLineEvents returns a successful request, an authentication failure and a backend
// error, each with a fixed request time, captured headers and a captured request body.
func defaultLineEvents() map[string]*dto.Event {
	withCapture := func(event *dto.Event) *dto.Event {
		event.RequestTimestamp = fixedRequestTime
		event.Properties[dto.PropKeyRequestHeaders] = `{"authorization":"Bearer secret","x-foo":"bar"}`
		event.Properties[dto.PropKeyResponseHeaders] = `{"content-type":"application/json"}`
		event.Properties[dto.PropKeyRequestPayload] = `{"order":1}`
		return event
	}

	authFailure := withCapture(createBaseEvent())
	authFailure.ProxyResponseCode = 401
	authFailure.TrafficLogLatencies = nil
	authFailure.ErrorType = "AUTH"
	authFailure.Error = &dto.Error{
		ErrorCode:    900902,
		ErrorMessage: dto.AuthenticationFailure,
		Type:         "authentication",
		Direction:    "request",
		Summary:      "Valid credentials required",
		Policy:       "jwt-auth",
		PolicyPhase:  "request_headers",
		Source:       "gateway",
	}

	backendError := withCapture(createBaseEvent())
	backendError.ProxyResponseCode = 503
	backendError.Target = &dto.Target{TargetResponseCode: 503, Destination: "backend.internal:8080/resource"}
	backendError.ErrorType = "TARGET_CONNECTIVITY"
	backendError.Error = &dto.Error{
		ErrorCode:      101503,
		ErrorMessage:   dto.TargetConnectivityConnectionTimeout,
		Type:           "upstream",
		Direction:      "response",
		Source:         "upstream",
		OriginalStatus: 503,
	}

	return map[string]*dto.Event{
		"success":       withCapture(createBaseEvent()),
		"auth failure":  authFailure,
		"backend error": backendError,
	}
}

// defaultLineConfigs returns a config that logs headers and the request body, and the same
// config with exclude_fields and properties set.
func defaultLineConfigs() map[string]*config.TrafficLoggingConfig {
	plain := func() *config.TrafficLoggingConfig {
		return &config.TrafficLoggingConfig{
			Enabled:         true,
			Outputs:         []string{config.TrafficLogSinkStdout},
			MaskedHeaders:   []string{"authorization", "x-api-key", "x-jwt-assertion"},
			RequestHeaders:  true,
			RequestBody:     true,
			ResponseHeaders: true,
		}
	}
	shaped := plain()
	shaped.ExcludeFields = []string{"operation", "requestHeaders.x-foo", "error.summary"}
	shaped.Properties = map[string]string{"env": "prod", "api": "$ctx:api.name"}
	return map[string]*config.TrafficLoggingConfig{"plain": plain(), "shaped": shaped}
}

// With neither template setting, the default line is byte-identical to what the code wrote
// before templates existed, for successes and failures, with and without exclude_fields and
// properties, and NewLog logs nothing new.
func TestLog_DefaultLineUnchanged(t *testing.T) {
	want := map[string]string{
		"plain/auth failure":   `{"component":"pol","timestamp":"2026-10-30T10:15:30.123Z","correlationId":"corr-123","status":401,"api":{"id":"api-123","name":"test-api","version":"v1.0","context":"/test","kind":"Rest","projectId":"project-123"},"operation":{"method":"GET","path":"/resource"},"client":{"ip":"192.168.1.1","userAgent":"test-agent"},"errorType":"AUTH","error":{"errorCode":900902,"errorMessage":"AUTHENTICATION_FAILURE","type":"authentication","direction":"request","summary":"Valid credentials required","policy":"jwt-auth","policyPhase":"request_headers","source":"gateway"},"requestHeaders":{"authorization":"****","x-foo":"bar"},"responseHeaders":{"content-type":"application/json"},"requestBody":"{\"order\":1}"}`,
		"plain/backend error":  `{"component":"pol","timestamp":"2026-10-30T10:15:30.123Z","correlationId":"corr-123","status":503,"api":{"id":"api-123","name":"test-api","version":"v1.0","context":"/test","kind":"Rest","projectId":"project-123"},"operation":{"method":"GET","path":"/resource"},"target":{"statusCode":503,"destination":"backend.internal:8080/resource"},"client":{"ip":"192.168.1.1","userAgent":"test-agent"},"latencies":{"durationUs":250000,"requestMediationLatencyUs":50000,"responseMediationLatencyUs":30000,"backendLatencyUs":40000},"errorType":"TARGET_CONNECTIVITY","error":{"errorCode":101503,"errorMessage":"CONNECTION_TIMEOUT","type":"upstream","direction":"response","source":"upstream","originalStatus":503},"requestHeaders":{"authorization":"****","x-foo":"bar"},"responseHeaders":{"content-type":"application/json"},"requestBody":"{\"order\":1}"}`,
		"plain/success":        `{"component":"pol","timestamp":"2026-10-30T10:15:30.123Z","correlationId":"corr-123","status":200,"api":{"id":"api-123","name":"test-api","version":"v1.0","context":"/test","kind":"Rest","projectId":"project-123"},"operation":{"method":"GET","path":"/resource"},"client":{"ip":"192.168.1.1","userAgent":"test-agent"},"latencies":{"durationUs":250000,"requestMediationLatencyUs":50000,"responseMediationLatencyUs":30000,"backendLatencyUs":40000},"requestHeaders":{"authorization":"****","x-foo":"bar"},"responseHeaders":{"content-type":"application/json"},"requestBody":"{\"order\":1}"}`,
		"shaped/auth failure":  `{"api":{"id":"api-123","name":"test-api","version":"v1.0","context":"/test","kind":"Rest","projectId":"project-123"},"client":{"ip":"192.168.1.1","userAgent":"test-agent"},"component":"pol","correlationId":"corr-123","error":{"direction":"request","errorCode":900902,"errorMessage":"AUTHENTICATION_FAILURE","policy":"jwt-auth","policyPhase":"request_headers","source":"gateway","type":"authentication"},"errorType":"AUTH","properties":{"api":"test-api","env":"prod"},"requestBody":"{\"order\":1}","requestHeaders":{"authorization":"****"},"responseHeaders":{"content-type":"application/json"},"status":401,"timestamp":"2026-10-30T10:15:30.123Z"}`,
		"shaped/backend error": `{"api":{"id":"api-123","name":"test-api","version":"v1.0","context":"/test","kind":"Rest","projectId":"project-123"},"client":{"ip":"192.168.1.1","userAgent":"test-agent"},"component":"pol","correlationId":"corr-123","error":{"direction":"response","errorCode":101503,"errorMessage":"CONNECTION_TIMEOUT","originalStatus":503,"source":"upstream","type":"upstream"},"errorType":"TARGET_CONNECTIVITY","latencies":{"durationUs":250000,"requestMediationLatencyUs":50000,"responseMediationLatencyUs":30000,"backendLatencyUs":40000},"properties":{"api":"test-api","env":"prod"},"requestBody":"{\"order\":1}","requestHeaders":{"authorization":"****"},"responseHeaders":{"content-type":"application/json"},"status":503,"target":{"statusCode":503,"destination":"backend.internal:8080/resource"},"timestamp":"2026-10-30T10:15:30.123Z"}`,
		"shaped/success":       `{"api":{"id":"api-123","name":"test-api","version":"v1.0","context":"/test","kind":"Rest","projectId":"project-123"},"client":{"ip":"192.168.1.1","userAgent":"test-agent"},"component":"pol","correlationId":"corr-123","latencies":{"durationUs":250000,"requestMediationLatencyUs":50000,"responseMediationLatencyUs":30000,"backendLatencyUs":40000},"properties":{"api":"test-api","env":"prod"},"requestBody":"{\"order\":1}","requestHeaders":{"authorization":"****"},"responseHeaders":{"content-type":"application/json"},"status":200,"timestamp":"2026-10-30T10:15:30.123Z"}`,
	}

	events := defaultLineEvents()
	for configName, cfg := range defaultLineConfigs() {
		for eventName, event := range events {
			t.Run(configName+"/"+eventName, func(t *testing.T) {
				logs := captureLogs(t)
				l, err := NewLog(cfg, nil)
				require.NoError(t, err)
				assert.Empty(t, logs.String(), "NewLog must log nothing for a config without a template")

				var buf bytes.Buffer
				useWriterSink(l, &buf)
				l.Publish(event)

				assert.Equal(t, want[configName+"/"+eventName]+"\n", buf.String())
			})
		}
	}
}
