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
package transform

import (
	"reflect"
	"sort"
	"testing"
)

// The compiler tells its observer only about Models whose serving on an endpoint changed, and NotServed reports
// what the last compile of each endpoint left out.
func TestServingObserverReportsChangesOnly(t *testing.T) {
	c := &ModelGatewayCompiler{lastStatus: map[string]map[string]ModelCompileStatus{}}
	var got [][]string
	c.SetServingObserver(func(h []string) {
		sort.Strings(h)
		got = append(got, h)
	})
	served := func(m string) ModelCompileStatus { return ModelCompileStatus{Endpoint: "partners", Handle: m, Served: true} }
	left := func(m, why string) ModelCompileStatus {
		return ModelCompileStatus{Endpoint: "partners", Handle: m, Reason: why}
	}

	// First compile: a served Model is the normal case; only the one left out is reported.
	c.logStatusChanges("partners", []ModelCompileStatus{served("a"), left("b", "no transformer for anthropic-prod")})
	// The same outcome again reports nothing.
	c.logStatusChanges("partners", []ModelCompileStatus{served("a"), left("b", "no transformer for anthropic-prod")})
	// a is dropped (a provider change); b is served again.
	c.logStatusChanges("partners", []ModelCompileStatus{left("a", "accessControl refuses POST /v1/messages"), served("b")})
	// a stops naming the endpoint: no longer left out there.
	c.logStatusChanges("partners", []ModelCompileStatus{served("b")})

	want := [][]string{{"b"}, {"a", "b"}, {"a"}}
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
