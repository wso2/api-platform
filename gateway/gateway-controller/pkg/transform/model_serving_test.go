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
package transform

import (
	"reflect"
	"sort"
	"testing"
)

// The compiler tells its observer about a Model compiled on an endpoint for the first time and then only when its
// serving there changes, and NotServed reports what the last compile of each endpoint left out.
func TestServingObserverReportsChangesOnly(t *testing.T) {
	c := &ModelGatewayCompiler{lastStatus: map[string]map[string]ModelCompileStatus{}}
	var got [][]string
	c.SetServingObserver(func(h []string) {
		sort.Strings(h)
		got = append(got, h)
	})
	served := func(m string) ModelCompileStatus {
		return ModelCompileStatus{Endpoint: "partners", Handle: m, Served: true}
	}
	left := func(m, why string) ModelCompileStatus {
		return ModelCompileStatus{Endpoint: "partners", Handle: m, Reason: why}
	}

	// First compile: both are reported, so the control plane hears of each Model after a restart.
	c.logStatusChanges("partners", []ModelCompileStatus{served("a"), left("b", "no transformer for anthropic-prod")})
	// The same outcome again reports nothing.
	c.logStatusChanges("partners", []ModelCompileStatus{served("a"), left("b", "no transformer for anthropic-prod")})
	// a is dropped (a provider change); b is served again.
	c.logStatusChanges("partners", []ModelCompileStatus{left("a", "accessControl refuses POST /v1/messages"), served("b")})
	// a stops naming the endpoint: no longer left out there.
	c.logStatusChanges("partners", []ModelCompileStatus{served("b")})

	want := [][]string{{"a", "b"}, {"a", "b"}, {"a"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("observer calls %v, want %v", got, want)
	}
	c.logStatusChanges("partners", []ModelCompileStatus{left("a", "x")})
	if ns := c.NotServed("a", []string{"openai", "partners"}); len(ns) != 1 || ns[0].Endpoint != "partners" || ns[0].Reason != "x" {
		t.Fatalf("NotServed: %+v", ns)
	}
	if ns := c.NotServed("b", []string{"partners"}); len(ns) != 0 {
		t.Fatalf("b is not compiled on partners any more: %+v", ns)
	}
}

// An undeployed endpoint leaves the Models naming it unserved there, and its next compile reports them served again.
func TestEndpointUnavailableReportsItsModels(t *testing.T) {
	c := &ModelGatewayCompiler{lastStatus: map[string]map[string]ModelCompileStatus{}}
	var got [][]string
	c.SetServingObserver(func(h []string) {
		sort.Strings(h)
		got = append(got, h)
	})
	served := func(m string) ModelCompileStatus {
		return ModelCompileStatus{Endpoint: "openai", Handle: m, Served: true}
	}
	c.logStatusChanges("openai", []ModelCompileStatus{served("a"), served("b")})

	c.EndpointUnavailable("openai", []string{"a", "b"})
	ns := c.NotServed("a", []string{"openai"})
	if len(ns) != 1 || ns[0].Endpoint != "openai" || ns[0].Reason != "model endpoint 'openai' is not deployed on this gateway" {
		t.Fatalf("NotServed after undeploy: %+v", ns)
	}
	// Reported once: the same again changes nothing.
	c.EndpointUnavailable("openai", []string{"a", "b"})

	c.logStatusChanges("openai", []ModelCompileStatus{served("a"), served("b")})
	if ns := c.NotServed("a", []string{"openai"}); len(ns) != 0 {
		t.Fatalf("NotServed after redeploy: %+v", ns)
	}
	want := [][]string{{"a", "b"}, {"a", "b"}, {"a", "b"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("observer calls %v, want %v", got, want)
	}
}
