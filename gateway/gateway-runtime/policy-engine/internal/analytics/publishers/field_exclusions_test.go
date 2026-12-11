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
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
)

// projectedReferenceLine renders the line the way Publish did before
// fieldExclusions existed: marshal the full event, then apply every exclusion
// through the JSON projection.
func projectedReferenceLine(t *testing.T, l *Log, event *dto.Event, exclude []string) []byte {
	t.Helper()
	// Log holds an atomic line counter, so it is not copied: the exclusions are
	// switched off for the reference render and restored afterwards.
	saved := l.exclusions
	l.exclusions = nil
	defer func() { l.exclusions = saved }()
	data, err := json.Marshal(l.toTrafficLogEvent(event, l.resolveGlobalDirective(event)))
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &m))
	applyFieldsProjection(m, &dto.TrafficLogFields{Exclude: exclude})
	out, err := json.Marshal(m)
	require.NoError(t, err)
	return out
}

func TestLog_Publish_StructExclusionsMatchJSONProjection(t *testing.T) {
	cases := map[string][]string{
		"customer config": {"api", "target", "client", "requestHeaders.:authority", "requestHeaders.:method",
			"requestHeaders.:path", "requestHeaders.:scheme", "responseHeaders.:status"},
		"header casing":           {"requestHeaders.X-Foo", "responseHeaders.SET-COOKIE"},
		"every request header":    {"requestHeaders.x-foo", "requestHeaders.authorization", "requestHeaders.:path"},
		"whole header maps":       {"requestHeaders", "responseHeaders"},
		"scalars and bodies":      {"component", "timestamp", "correlationId", "status", "requestBody", "responseBody"},
		"nested residual":         {"latencies.durationUs", "api.name", "operation"},
		"residual collapses":      {"target.statusCode", "target.destination"},
		"unknown and past leaves": {"nope", "requestHeaders.x-foo.deeper", "requestBody.x"},
		"mixed":                   {"api", "latencies.durationUs", "requestHeaders.authorization", "properties"},
	}
	for name, exclude := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := bothFlowsConfig()
			cfg.MaskedHeaders = []string{"authorization"}
			cfg.ExcludeFields = exclude
			l, err := NewLog(cfg)
			require.NoError(t, err)
			var buf bytes.Buffer
			useWriterSink(l, &buf)

			event := createBaseEvent()
			event.Properties["requestHeaders"] = `{":path":"/books","X-Foo":"bar","authorization":"Bearer t"}`
			event.Properties["responseHeaders"] = `{":status":"201","Set-Cookie":"a=b","content-type":"application/json"}`
			event.Properties["request_payload"] = "req-body"
			event.Properties["response_payload"] = "resp-body"

			want := projectedReferenceLine(t, l, event, exclude)
			l.Publish(event)
			// eventId and seq are stamped per published line (stampLineIdentity), so the
			// reference render cannot reproduce them; compare everything else.
			assert.JSONEq(t, string(want), withoutLineIdentity(t, strings.TrimSpace(buf.String())))
		})
	}
}

func TestCompileFieldExclusions_SplitsStructAndResidual(t *testing.T) {
	fe := compileFieldExclusions([]string{"api", "requestHeaders.X-Foo", "responseHeaders.:status",
		"latencies.durationUs", "properties.claims.internal", "nope"})
	require.NotNil(t, fe)
	assert.Equal(t, map[string]bool{"api": true}, fe.topLevel)
	assert.Equal(t, map[string]bool{"x-foo": true}, fe.requestHeaders)
	assert.Equal(t, map[string]bool{":status": true}, fe.responseHeaders)
	require.NotNil(t, fe.residualFields())
	assert.Equal(t, []string{"latencies.durationUs", "properties.claims.internal", "nope"}, fe.residualFields().Exclude)

	assert.Nil(t, compileFieldExclusions(nil))
	assert.Nil(t, compileFieldExclusions([]string{"api"}).residualFields(), "no residual when every entry is struct-level")
}

func BenchmarkLog_Publish_CustomerExcludeFields(b *testing.B) {
	cfg := &config.TrafficLoggingConfig{
		Enabled: true, RequestHeaders: true, RequestBody: true, ResponseHeaders: true,
		MaskedHeaders: []string{"authorization", "x-api-key", "x-jwt-assertion"},
		ExcludeFields: []string{"api", "target", "client", "requestHeaders.:authority", "requestHeaders.:method",
			"requestHeaders.:path", "requestHeaders.:scheme", "responseHeaders.:status"},
	}
	l, err := NewLog(cfg)
	require.NoError(b, err)
	l.sinks = []Sink{newWriterSink(discard{}, "bench", nil)}
	event := createBaseEvent()
	event.Properties["requestHeaders"] = map[string]string{":authority": "api.wso2.com", ":method": "POST",
		":path": "/readinglistapi/1.0/books", ":scheme": "https", "content-type": "application/json",
		"user-agent": "Apache-HttpClient/4.5.14", "x-request-id": "45f34f0b-06bc-41fb-adc5-1fcbf26a2139",
		"x-forwarded-proto": "https", "content-length": "187"}
	event.Properties["responseHeaders"] = map[string]string{":status": "201", "content-type": "application/json",
		"server": "nginx", "date": "Thu, 01 Oct 2026 06:24:08 GMT", "content-length": "124"}
	event.Properties["request_payload"] = `{"uuid":"00f1e4a4-abb2-4be7-b390-5b05ea4d74fe","title":"The Lord of the Rings"}`
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.Publish(event)
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// Every top-level JSON key of TrafficLogEvent must have a clearer, so a top-level
// exclusion is applied on the struct; and every clearer must name a real key.
func TestTrafficLogFieldClearersMatchJSONTags(t *testing.T) {
	typ := reflect.TypeOf(TrafficLogEvent{})
	tags := map[string]bool{}
	for i := 0; i < typ.NumField(); i++ {
		name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		tags[name] = true
		assert.Contains(t, trafficLogFieldClearers, name, "TrafficLogEvent.%s has no clearer", typ.Field(i).Name)
	}
	for name := range trafficLogFieldClearers {
		assert.True(t, tags[name], "clearer %q matches no JSON key of TrafficLogEvent", name)
	}
}

// Each clearer actually empties its field in the marshalled line.
func TestTrafficLogFieldClearersClearTheirField(t *testing.T) {
	for name, clear := range trafficLogFieldClearers {
		tl := &TrafficLogEvent{
			Component: "c", Timestamp: "t", CorrelationID: "id", Status: 200,
			API: &TrafficLogAPI{Name: "a"}, Operation: &TrafficLogOperation{Path: "/p"},
			Target: &TrafficLogTarget{StatusCode: 200}, Application: &TrafficLogApplication{ID: "app"},
			Client: &TrafficLogClient{IP: "1.2.3.4"}, Latencies: &dto.TrafficLogLatencies{},
			RequestHeaders: map[string]string{"a": "b"}, ResponseHeaders: map[string]string{"c": "d"},
			RequestBody: "rq", ResponseBody: "rs", Properties: map[string]interface{}{"k": "v"},
			ErrorType: "upstream", Error: &dto.Error{},
			GraphQL:      &TrafficLogGraphQL{OperationName: "GetBooks"},
			Subscription: &TrafficLogSubscription{PlanName: "Gold"},
		}
		clear(tl)
		out, err := json.Marshal(tl)
		require.NoError(t, err)
		var line map[string]interface{}
		require.NoError(t, json.Unmarshal(out, &line))
		assert.NotContains(t, line, name)
	}
}

// withoutLineIdentity drops the per-line eventId (a fresh UUIDv7) and seq from a
// serialized traffic-log line, after checking the line carries an eventId, so two
// renders of the same request can be compared.
func withoutLineIdentity(t *testing.T, line string) string {
	t.Helper()
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(line), &m))
	require.NotEmpty(t, m["eventId"], "every published line carries an eventId")
	delete(m, "eventId")
	delete(m, "seq")
	out, err := json.Marshal(m)
	require.NoError(t, err)
	return string(out)
}
