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

package executor

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

type noopRequestHeaderPolicy struct{}

func (p *noopRequestHeaderPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess,
		RequestBodyMode:    policy.BodyModeSkip,
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *noopRequestHeaderPolicy) OnRequestHeaders(_ context.Context, _ *policy.RequestHeaderContext, _ map[string]interface{}) policy.RequestHeaderAction {
	return nil
}

type spyCounter struct {
	incs int
}

func (s *spyCounter) Inc()        { s.incs++ }
func (s *spyCounter) Add(float64) { s.incs++ }

type spyCounterVec struct {
	calls   [][]string
	counter spyCounter
}

func (s *spyCounterVec) WithLabelValues(labels ...string) metrics.Counter {
	cp := append([]string(nil), labels...)
	s.calls = append(s.calls, cp)
	return &s.counter
}

func (s *spyCounterVec) With(prometheus.Labels) metrics.Counter {
	return &s.counter
}

type spyHistogram struct {
	observations int
}

func (s *spyHistogram) Observe(float64) { s.observations++ }

type spyHistogramVec struct {
	calls     [][]string
	histogram spyHistogram
}

func (s *spyHistogramVec) WithLabelValues(labels ...string) metrics.Histogram {
	cp := append([]string(nil), labels...)
	s.calls = append(s.calls, cp)
	return &s.histogram
}

func (s *spyHistogramVec) With(prometheus.Labels) metrics.Histogram {
	return &s.histogram
}

func TestExecuteRequestHeaderPolicies_MetricsRecording(t *testing.T) {
	prevEnabled := metrics.IsEnabled()
	prevExecTotal := metrics.PolicyExecutionsTotal
	prevDuration := metrics.PolicyDurationSeconds
	t.Cleanup(func() {
		metrics.SetEnabled(prevEnabled)
		metrics.PolicyExecutionsTotal = prevExecTotal
		metrics.PolicyDurationSeconds = prevDuration
	})

	exec := NewChainExecutor(nil, nil, trace.NewNoopTracerProvider().Tracer("test"))
	policies := []policy.Policy{&noopRequestHeaderPolicy{}}
	specs := []policy.PolicySpec{
		{
			Name:    "test-metrics-policy",
			Version: "v1.0.0",
			Enabled: true,
		},
	}
	reqCtx := &policy.RequestHeaderContext{
		SharedContext: &policy.SharedContext{
			RequestID: "req-metrics-test",
			Metadata:  make(map[string]interface{}),
		},
		Headers: policy.NewHeaders(map[string][]string{}),
		Path:    "/test",
		Method:  "GET",
	}

	t.Run("skips metric calls when disabled", func(t *testing.T) {
		counterSpy := &spyCounterVec{}
		histSpy := &spyHistogramVec{}
		metrics.PolicyExecutionsTotal = counterSpy
		metrics.PolicyDurationSeconds = histSpy
		metrics.SetEnabled(false)

		if _, err := exec.ExecuteRequestHeaderPolicies(
			context.Background(), policies, reqCtx, specs, "test-api", "test-route", false,
		); err != nil {
			t.Fatalf("ExecuteRequestHeaderPolicies failed: %v", err)
		}

		if len(counterSpy.calls) != 0 {
			t.Errorf("expected 0 PolicyExecutionsTotal calls when disabled, got %d", len(counterSpy.calls))
		}
		if len(histSpy.calls) != 0 {
			t.Errorf("expected 0 PolicyDurationSeconds calls when disabled, got %d", len(histSpy.calls))
		}
	})

	t.Run("records expected labels when enabled", func(t *testing.T) {
		counterSpy := &spyCounterVec{}
		histSpy := &spyHistogramVec{}
		metrics.PolicyExecutionsTotal = counterSpy
		metrics.PolicyDurationSeconds = histSpy
		metrics.SetEnabled(true)

		if _, err := exec.ExecuteRequestHeaderPolicies(
			context.Background(), policies, reqCtx, specs, "test-api", "test-route", false,
		); err != nil {
			t.Fatalf("ExecuteRequestHeaderPolicies failed: %v", err)
		}

		wantCounterLabels := [][]string{{"test-metrics-policy", "v1.0.0", "test-api", "test-route", "executed"}}
		if !reflect.DeepEqual(counterSpy.calls, wantCounterLabels) || counterSpy.counter.incs != 1 {
			t.Errorf("unexpected counter calls=%v incs=%d, want labels=%v incs=1",
				counterSpy.calls, counterSpy.counter.incs, wantCounterLabels)
		}

		wantHistLabels := [][]string{{"test-metrics-policy", "v1.0.0", "test-api", "test-route"}}
		if !reflect.DeepEqual(histSpy.calls, wantHistLabels) || histSpy.histogram.observations != 1 {
			t.Errorf("unexpected histogram calls=%v obs=%d, want labels=%v obs=1",
				histSpy.calls, histSpy.histogram.observations, wantHistLabels)
		}
	})
}

func BenchmarkExecuteRequestHeaderPolicies_MetricsDisabled(b *testing.B) {
	metrics.SetEnabled(false)
	metrics.Init()

	for _, numPolicies := range []int{1, 5, 8} {
		b.Run(fmt.Sprintf("%dPolicies", numPolicies), func(b *testing.B) {
			exec := NewChainExecutor(nil, nil, trace.NewNoopTracerProvider().Tracer("bench"))
			policies := make([]policy.Policy, numPolicies)
			specs := make([]policy.PolicySpec, numPolicies)
			for i := 0; i < numPolicies; i++ {
				policies[i] = &noopRequestHeaderPolicy{}
				specs[i] = policy.PolicySpec{
					Name:    fmt.Sprintf("p%d", i),
					Version: "v1.0",
					Enabled: true,
				}
			}
			reqCtx := &policy.RequestHeaderContext{
				SharedContext: &policy.SharedContext{
					RequestID: "req-bench",
					Metadata:  make(map[string]interface{}),
				},
				Headers: policy.NewHeaders(map[string][]string{}),
				Path:    "/bench",
				Method:  "GET",
			}
			ctx := context.Background()

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_, err := exec.ExecuteRequestHeaderPolicies(ctx, policies, reqCtx, specs, "bench-api", "bench-route", false)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
