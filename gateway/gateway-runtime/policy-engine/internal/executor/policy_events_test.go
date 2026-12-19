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

package executor

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/policyevents"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/testutils"
)

// eventingPolicy is any policy reporting a decision through the shared
// mechanism: it supplies only its own fields.
type eventingPolicy struct{}

func (eventingPolicy) Mode() policy.ProcessingMode { return policy.ProcessingMode{} }

func (eventingPolicy) OnRequestBody(ctx context.Context, _ *policy.RequestContext, _ map[string]interface{}) policy.RequestAction {
	policy.RecordEvent(ctx, policy.Event{
		Name:    "test.decision",
		Attrs:   []slog.Attr{slog.String("test.reason", "x"), slog.String("request_id", "spoofed")},
		Content: []slog.Attr{slog.String("test.body", "secret-content")},
	})
	return nil
}

// US5 / SC-006: a policy other than the Bedrock guardrail gets the same envelope,
// on the log record and on its span, with its content withheld.
func TestPolicyEvents_AnyPolicyGetsTheEnvelope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy-events.log")
	rec, err := policyevents.New(config.PolicyEventsConfig{Enabled: true, Outputs: []string{"file"},
		File: config.TrafficLogFileConfig{Path: path, MaxSizeMB: 1}})
	require.NoError(t, err)

	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	executor := NewChainExecutor(nil, nil, tp.Tracer("test"))
	executor.SetPolicyEventRecorder(rec)

	reqCtx := testutils.NewTestRequestContext()
	reqCtx.SharedContext.RequestID = "req-42"
	specs := []policy.PolicySpec{newPolicySpec("test-policy", "v0.1.0", true, nil)}
	_, err = executor.ExecuteRequestPolicies(context.Background(), []policy.Policy{eventingPolicy{}}, reqCtx, specs, "api", "route", false)
	require.NoError(t, err)
	require.NoError(t, rec.Close(context.Background()))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, 1)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &m))
	assert.Equal(t, "policy_event", m["log_type"])
	assert.Equal(t, "test.decision", m["event"])
	assert.Equal(t, "req-42", m["request_id"], "the envelope wins over a policy's colliding key")
	assert.Equal(t, "test-policy", m["policy_name"])
	assert.Equal(t, "v0.1.0", m["policy_version"])
	assert.Equal(t, "request", m["direction"])
	assert.NotEmpty(t, m["trace_id"])
	assert.Equal(t, map[string]any{"reason": "x"}, m["test"])
	assert.NotContains(t, lines[0], "secret-content")

	var events []sdktrace.Event
	for _, s := range sr.Ended() {
		events = append(events, s.Events()...)
	}
	require.Len(t, events, 1)
	assert.Equal(t, "test.decision", events[0].Name)
	for _, kv := range events[0].Attributes {
		assert.NotEqual(t, "secret-content", kv.Value.Emit())
	}
}
