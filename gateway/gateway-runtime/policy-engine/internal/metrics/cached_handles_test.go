/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.org) All Rights Reserved.
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCachedMetricHandles_MatchDirectPrometheus(t *testing.T) {
	origEnabled := Enabled
	origPolicyExec := PolicyExecutionsTotal
	origPolicyDur := PolicyDurationSeconds
	origReqTotal := RequestsTotal
	origReqDur := RequestDurationSeconds
	defer func() {
		Enabled = origEnabled
		PolicyExecutionsTotal = origPolicyExec
		PolicyDurationSeconds = origPolicyDur
		RequestsTotal = origReqTotal
		RequestDurationSeconds = origReqDur
		ResetHandleCaches()
	}()

	Enabled = true
	ResetHandleCaches()
	pe := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_pe"}, []string{"n", "v", "a", "r", "s"})
	pd := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "test_pd"}, []string{"n", "v", "a", "r"})
	rt := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_rt"}, []string{"p", "r", "a", "v"})
	rd := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "test_rd"}, []string{"p", "r"})
	PolicyExecutionsTotal = &counterVecWrapper{pe}
	PolicyDurationSeconds = &histogramVecWrapper{pd}
	RequestsTotal = &counterVecWrapper{rt}
	RequestDurationSeconds = &histogramVecWrapper{rd}

	IncPolicyExecutions("rl", "v1", "api", "route", "executed")
	IncPolicyExecutions("rl", "v1", "api", "route", "executed")
	ObservePolicyDuration("rl", "v1", "api", "route", 0.002)
	IncRequestsTotal("request_headers", "route", "api", "v1")
	ObserveRequestDuration("request_headers", "route", 0.005)

	var m dto.Metric
	require.NoError(t, pe.WithLabelValues("rl", "v1", "api", "route", "executed").Write(&m))
	assert.Equal(t, float64(2), m.GetCounter().GetValue())

	m.Reset()
	require.NoError(t, rt.WithLabelValues("request_headers", "route", "api", "v1").Write(&m))
	assert.Equal(t, float64(1), m.GetCounter().GetValue())

	m.Reset()
	require.NoError(t, pd.WithLabelValues("rl", "v1", "api", "route").(prometheus.Histogram).Write(&m))
	assert.Equal(t, uint64(1), m.GetHistogram().GetSampleCount())

	m.Reset()
	require.NoError(t, rd.WithLabelValues("request_headers", "route").(prometheus.Histogram).Write(&m))
	assert.Equal(t, uint64(1), m.GetHistogram().GetSampleCount())
}

func BenchmarkCachedVsDirectMetrics(b *testing.B) {
	origEnabled := Enabled
	origPolicyExec := PolicyExecutionsTotal
	origPolicyDur := PolicyDurationSeconds
	defer func() {
		Enabled = origEnabled
		PolicyExecutionsTotal = origPolicyExec
		PolicyDurationSeconds = origPolicyDur
		ResetHandleCaches()
	}()
	Enabled = true
	ResetHandleCaches()
	PolicyExecutionsTotal = &counterVecWrapper{prometheus.NewCounterVec(prometheus.CounterOpts{Name: "bench_pe"}, []string{"n", "v", "a", "r", "s"})}
	PolicyDurationSeconds = &histogramVecWrapper{prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "bench_pd"}, []string{"n", "v", "a", "r"})}

	b.Run("cached", func(b *testing.B) {
		IncPolicyExecutions("basic-ratelimit", "v1", "perf-api", "GET|/api/r1|*", "executed")
		ObservePolicyDuration("basic-ratelimit", "v1", "perf-api", "GET|/api/r1|*", 0.0001)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			IncPolicyExecutions("basic-ratelimit", "v1", "perf-api", "GET|/api/r1|*", "executed")
			ObservePolicyDuration("basic-ratelimit", "v1", "perf-api", "GET|/api/r1|*", 0.0001)
		}
	})

	b.Run("direct_WithLabelValues", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			PolicyExecutionsTotal.WithLabelValues("basic-ratelimit", "v1", "perf-api", "GET|/api/r1|*", "executed").Inc()
			PolicyDurationSeconds.WithLabelValues("basic-ratelimit", "v1", "perf-api", "GET|/api/r1|*").Observe(0.0001)
		}
	})
}
