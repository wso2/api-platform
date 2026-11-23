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

package hub

import (
	"context"
	"os"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/pkg/engine"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// One recorder for the whole package: otel.Tracer() keeps the first provider
// installed, so swapping providers per test would misroute spans.
var spanRecorder = tracetest.NewSpanRecorder()

func TestMain(m *testing.M) {
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder)))
	os.Exit(m.Run())
}

func TestProcessInbound_PolicySpansNestUnderTheChainSpan(t *testing.T) {
	eng, err := engine.New(nil)
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}
	if err := eng.RegisterPolicy(&policy.PolicyDefinition{Name: "trace-noop", Version: "v1.0.0"}, newTraceNoopPolicy); err != nil {
		t.Fatalf("failed to register policy: %v", err)
	}
	chain, err := eng.BuildChain("orders-inbound", []engine.PolicySpec{{Name: "trace-noop", Version: "v1", Enabled: true}})
	if err != nil {
		t.Fatalf("failed to build chain: %v", err)
	}
	eng.RegisterChain("orders-inbound", chain)

	h := NewHub(eng)
	h.RegisterBinding(ChannelBinding{Name: "orders", Mode: "websub", Context: "/orders", Version: "v1", InboundChainKey: "orders-inbound"})
	msg := &connectors.Message{Value: []byte("x"), Headers: map[string][]string{}}
	if _, _, err := h.ProcessInbound(context.Background(), "orders", msg); err != nil {
		t.Fatalf("ProcessInbound: %v", err)
	}

	var chainSpan, policySpan sdktrace.ReadOnlySpan
	for _, s := range spanRecorder.Ended() {
		switch s.Name() {
		case "policy_chain.inbound":
			chainSpan = s
		case "policy.request.trace-noop":
			policySpan = s
		}
	}
	if chainSpan == nil || policySpan == nil {
		t.Fatalf("chain span found: %v, policy span found: %v; want both", chainSpan != nil, policySpan != nil)
	}
	if policySpan.Parent().SpanID() != chainSpan.SpanContext().SpanID() {
		t.Errorf("policy span's parent = %s, want the chain span %s", policySpan.Parent().SpanID(), chainSpan.SpanContext().SpanID())
	}
	for _, kv := range chainSpan.Attributes() {
		if kv.Key == attrPolicyChainKey && kv.Value.AsString() != "orders-inbound" {
			t.Errorf("policy_chain_key = %q, want orders-inbound", kv.Value.AsString())
		}
	}
	gotType := ""
	for _, kv := range chainSpan.Attributes() {
		if kv.Key == "api_type" {
			gotType = kv.Value.AsString()
		}
	}
	if gotType != "WebSubApi" {
		t.Errorf("api_type = %q, want WebSubApi", gotType)
	}
}

func TestProcessOutbound_NoSpanWhenTheAPIHasNoPolicies(t *testing.T) {
	eng, err := engine.New(nil)
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}
	h := NewHub(eng)
	h.RegisterBinding(ChannelBinding{Name: "no-policies", Context: "/no-policies", Version: "v1"})

	before := len(spanRecorder.Ended())
	if _, _, err := h.ProcessOutbound(context.Background(), "no-policies", &connectors.Message{}); err != nil {
		t.Fatalf("ProcessOutbound: %v", err)
	}
	if got := len(spanRecorder.Ended()) - before; got != 0 {
		t.Errorf("an API with no policies produced %d spans, want 0", got)
	}
}

type traceNoopPolicy struct{}

func newTraceNoopPolicy(policy.PolicyMetadata, map[string]interface{}) (policy.Policy, error) {
	return traceNoopPolicy{}, nil
}

func (traceNoopPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{RequestHeaderMode: policy.HeaderModeProcess}
}

func (traceNoopPolicy) OnRequestHeaders(context.Context, *policy.RequestHeaderContext, map[string]interface{}) policy.RequestHeaderAction {
	return policy.UpstreamRequestHeaderModifications{}
}
