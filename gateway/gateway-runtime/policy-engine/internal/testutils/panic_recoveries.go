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

package testutils

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
)

// PanicRecoveries counts panic_recoveries_total increments per component, so a
// test can read the metric whether or not metrics.Init enabled it.
type PanicRecoveries struct {
	mu     sync.Mutex
	counts map[string]float64
}

// CountPanicRecoveries swaps metrics.PanicRecoveriesTotal for a counter the test
// can read, and restores it when the test ends.
func CountPanicRecoveries(t *testing.T) *PanicRecoveries {
	t.Helper()
	counter := &PanicRecoveries{counts: map[string]float64{}}
	original := metrics.PanicRecoveriesTotal
	metrics.PanicRecoveriesTotal = counter
	t.Cleanup(func() { metrics.PanicRecoveriesTotal = original })
	return counter
}

// Count returns the increments recorded for component.
func (p *PanicRecoveries) Count(component string) float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counts[component]
}

func (p *PanicRecoveries) WithLabelValues(labels ...string) metrics.Counter {
	return panicRecoveryCounter{recoveries: p, component: labels[0]}
}

func (p *PanicRecoveries) With(labels prometheus.Labels) metrics.Counter {
	return panicRecoveryCounter{recoveries: p, component: labels["component"]}
}

type panicRecoveryCounter struct {
	recoveries *PanicRecoveries
	component  string
}

func (c panicRecoveryCounter) Inc() { c.Add(1) }

func (c panicRecoveryCounter) Add(n float64) {
	c.recoveries.mu.Lock()
	defer c.recoveries.mu.Unlock()
	c.recoveries.counts[c.component] += n
}
