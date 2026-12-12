/*
 * Copyright (c) 2025, WSO2 LLC. (https://www.wso2.com).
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

package executor

import (
	"context"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// The auth policy's span carries the caller's types, depth, tier and lookup outcome, never an
// id; nothing is recorded when the policy left the caller unchanged.
func TestCountCallerIfSetAnnotatesSpan(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	_, span := tp.Tracer("t").Start(context.Background(), "jwt-auth")

	shared := &policy.SharedContext{}
	authBefore, callerBefore := authSnapshot(shared)
	shared.AuthContext = &policy.AuthContext{Authenticated: true, Subject: "u-alice", Caller: &policy.CallerContext{
		SubjectType: "user", SubjectTypeSource: "claim", Delegated: true, DelegationDepth: 1, TrustTier: "trusted",
		Actor: &policy.ActorInfo{Subject: "ag-travel", Type: "agent", TypeSource: "lookup", Lookup: policy.LookupFetched},
	}}
	countCallerIfSet("jwt-auth", span, shared, authBefore, callerBefore)
	span.End()

	require.Len(t, sr.Ended(), 1)
	got := map[attribute.Key]attribute.Value{}
	for _, kv := range sr.Ended()[0].Attributes() {
		got[kv.Key] = kv.Value
	}
	assert.Equal(t, "user", got[attrCallerSubjectType].AsString())
	assert.Equal(t, "claim", got[attrCallerSubjectSource].AsString())
	assert.Equal(t, "agent", got[attrCallerActorType].AsString())
	assert.Equal(t, int64(1), got[attrCallerDelegationDepth].AsInt64())
	assert.False(t, got[attrCallerExternalInChain].AsBool())
	assert.Equal(t, "trusted", got[attrCallerTrustTier].AsString())
	assert.Equal(t, "fetched", got[attrCallerLookupOutcome].AsString())
	for _, v := range got {
		assert.NotContains(t, []string{"u-alice", "ag-travel"}, v.Emit(), "ids are never span attributes (S12)")
	}

	// Unchanged caller: no attributes.
	_, span2 := tp.Tracer("t").Start(context.Background(), "later")
	a, c := authSnapshot(shared)
	countCallerIfSet("later", span2, shared, a, c)
	span2.End()
	assert.Empty(t, sr.Ended()[1].Attributes())
}

// A later auth policy that fails pushes an unauthenticated head over the authenticated node;
// the caller it still resolves to was already counted, so it is not counted again.
func TestCountCallerIgnoresFailedLaterAuth(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	jwtNode := &policy.AuthContext{Authenticated: true, Subject: "u-alice",
		Caller: &policy.CallerContext{SubjectType: "user", SubjectTypeSource: "claim"}}
	shared := &policy.SharedContext{AuthContext: jwtNode}

	a, c := authSnapshot(shared)
	shared.AuthContext = &policy.AuthContext{Authenticated: false, AuthType: "api-key", Previous: jwtNode}
	_, span := tp.Tracer("t").Start(context.Background(), "api-key-auth")
	countCallerIfSet("api-key-auth", span, shared, a, c)
	span.End()
	assert.Empty(t, sr.Ended()[0].Attributes(), "the failed policy must not re-count the earlier caller")
}

// labelRecorder is a CounterVec that keeps the label values of every increment.
type labelRecorder struct{ got [][]string }

func (r *labelRecorder) WithLabelValues(labels ...string) metrics.Counter {
	r.got = append(r.got, labels)
	return noopCounter{}
}
func (r *labelRecorder) With(prometheus.Labels) metrics.Counter { return noopCounter{} }

type noopCounter struct{}

func (noopCounter) Inc()        {}
func (noopCounter) Add(float64) {}

// Traffic from agents another IdP issued is counted apart: external_in_chain is a label, and
// delegation is the SDK's classification.
func TestCountCallerClassificationLabels(t *testing.T) {
	rec := &labelRecorder{}
	prevClass, prevLookups := metrics.CallerClassificationsTotal, metrics.CallerLookupsTotal
	metrics.CallerClassificationsTotal, metrics.CallerLookupsTotal = rec, &labelRecorder{}
	t.Cleanup(func() { metrics.CallerClassificationsTotal, metrics.CallerLookupsTotal = prevClass, prevLookups })

	shared := &policy.SharedContext{}
	a, c := authSnapshot(shared)
	shared.AuthContext = &policy.AuthContext{Authenticated: true, Subject: "u", Caller: &policy.CallerContext{
		SubjectType: "user", SubjectTypeSource: "claim", Delegated: true, DelegationDepth: 1, ExternalInChain: true,
		Actor: &policy.ActorInfo{Subject: "ag", Type: "agent", TypeSource: "claim", External: true, Synthesised: true},
	}}
	countCallerIfSet("jwt-auth", nil, shared, a, c)
	require.Len(t, rec.got, 1)
	assert.Equal(t, []string{"jwt-auth", "user", "claim", "agent", "claim", "none", "synthesised", "true"}, rec.got[0])
}
