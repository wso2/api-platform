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

import "sync"

const maxCachedMetricHandles = 16384

type policyExecKey struct {
	name, version, api, route, status string
}

type policyDurKey struct {
	name, version, api, route string
}

type reqDurKey struct {
	phase, route string
}

type reqTotalKey struct {
	phase, route, api, apiVersion string
}

type boundedCounterCache[K comparable] struct {
	mu  sync.RWMutex
	vec CounterVec
	m   map[K]Counter
}

func (c *boundedCounterCache[K]) getSlow(vec CounterVec, key K, labels ...string) Counter {
	h := vec.WithLabelValues(labels...)
	c.mu.Lock()
	if c.vec != vec || c.m == nil {
		c.vec = vec
		c.m = make(map[K]Counter, 64)
	}
	if existing, ok := c.m[key]; ok {
		h = existing
	} else if len(c.m) < maxCachedMetricHandles {
		c.m[key] = h
	}
	c.mu.Unlock()
	return h
}

func (c *boundedCounterCache[K]) reset() {
	c.mu.Lock()
	c.vec = nil
	c.m = nil
	c.mu.Unlock()
}

type boundedHistogramCache[K comparable] struct {
	mu  sync.RWMutex
	vec HistogramVec
	m   map[K]Histogram
}

func (c *boundedHistogramCache[K]) getSlow(vec HistogramVec, key K, labels ...string) Histogram {
	h := vec.WithLabelValues(labels...)
	c.mu.Lock()
	if c.vec != vec || c.m == nil {
		c.vec = vec
		c.m = make(map[K]Histogram, 64)
	}
	if existing, ok := c.m[key]; ok {
		h = existing
	} else if len(c.m) < maxCachedMetricHandles {
		c.m[key] = h
	}
	c.mu.Unlock()
	return h
}

func (c *boundedHistogramCache[K]) reset() {
	c.mu.Lock()
	c.vec = nil
	c.m = nil
	c.mu.Unlock()
}

var (
	policyExecCounterCache boundedCounterCache[policyExecKey]
	policyDurHistCache     boundedHistogramCache[policyDurKey]
	reqDurHistCache        boundedHistogramCache[reqDurKey]
	reqTotalCounterCache   boundedCounterCache[reqTotalKey]
)

// ResetHandleCaches clears cached Prometheus Counter/Histogram handles.
// Intended for tests that swap metric vectors or re-initialize metrics.
func ResetHandleCaches() {
	policyExecCounterCache.reset()
	policyDurHistCache.reset()
	reqDurHistCache.reset()
	reqTotalCounterCache.reset()
}

// IncPolicyExecutions increments PolicyExecutionsTotal using a cached Counter handle
// to avoid per-request label slice allocation and Prometheus hashAdd.
func IncPolicyExecutions(name, version, api, route, status string) {
	vec := PolicyExecutionsTotal
	if vec == nil {
		return
	}
	k := policyExecKey{name: name, version: version, api: api, route: route, status: status}
	policyExecCounterCache.mu.RLock()
	if policyExecCounterCache.vec == vec {
		if h, ok := policyExecCounterCache.m[k]; ok {
			policyExecCounterCache.mu.RUnlock()
			h.Inc()
			return
		}
	}
	policyExecCounterCache.mu.RUnlock()
	policyExecCounterCache.getSlow(vec, k, name, version, api, route, status).Inc()
}

// ObservePolicyDuration observes PolicyDurationSeconds using a cached Histogram handle.
func ObservePolicyDuration(name, version, api, route string, seconds float64) {
	vec := PolicyDurationSeconds
	if vec == nil {
		return
	}
	k := policyDurKey{name: name, version: version, api: api, route: route}
	policyDurHistCache.mu.RLock()
	if policyDurHistCache.vec == vec {
		if h, ok := policyDurHistCache.m[k]; ok {
			policyDurHistCache.mu.RUnlock()
			h.Observe(seconds)
			return
		}
	}
	policyDurHistCache.mu.RUnlock()
	policyDurHistCache.getSlow(vec, k, name, version, api, route).Observe(seconds)
}

// ObserveRequestDuration observes RequestDurationSeconds using a cached Histogram handle.
func ObserveRequestDuration(phase, route string, seconds float64) {
	vec := RequestDurationSeconds
	if vec == nil {
		return
	}
	k := reqDurKey{phase: phase, route: route}
	reqDurHistCache.mu.RLock()
	if reqDurHistCache.vec == vec {
		if h, ok := reqDurHistCache.m[k]; ok {
			reqDurHistCache.mu.RUnlock()
			h.Observe(seconds)
			return
		}
	}
	reqDurHistCache.mu.RUnlock()
	reqDurHistCache.getSlow(vec, k, phase, route).Observe(seconds)
}

// IncRequestsTotal increments RequestsTotal using a cached Counter handle.
func IncRequestsTotal(phase, route, api, apiVersion string) {
	vec := RequestsTotal
	if vec == nil {
		return
	}
	k := reqTotalKey{phase: phase, route: route, api: api, apiVersion: apiVersion}
	reqTotalCounterCache.mu.RLock()
	if reqTotalCounterCache.vec == vec {
		if h, ok := reqTotalCounterCache.m[k]; ok {
			reqTotalCounterCache.mu.RUnlock()
			h.Inc()
			return
		}
	}
	reqTotalCounterCache.mu.RUnlock()
	reqTotalCounterCache.getSlow(vec, k, phase, route, api, apiVersion).Inc()
}
