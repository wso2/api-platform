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
	"strings"
	"testing"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
)

func warnUpstream(url string) []struct {
	Url    string `json:"url" yaml:"url"`
	Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
} {
	if url == "" {
		return nil
	}
	return []struct {
		Url    string `json:"url" yaml:"url"`
		Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
	}{{Url: url}}
}

// failoverNamingProvider is a chain whose FALLBACK names a provider, which is the member the
// warning is about: the leading target naming nothing is the ordinary case.
func failoverNamingProvider(provider string) api.Policy {
	fallback := map[string]interface{}{"model": "claude-sonnet-4"}
	if provider != "" {
		fallback["provider"] = provider
	}
	return api.Policy{Name: FailoverPolicyName, Version: "v0", Params: &map[string]interface{}{
		"targets": []interface{}{map[string]interface{}{
			"model":     "gpt-4o",
			"fallbacks": []interface{}{fallback},
		}},
	}}
}

func warnAPI(defs []api.UpstreamDefinition, apiPolicies, opPolicies *[]api.Policy) api.RestAPI {
	spec := api.APIConfigData{
		Policies:   apiPolicies,
		Operations: []api.Operation{{Policies: opPolicies}},
	}
	if defs != nil {
		spec.UpstreamDefinitions = &defs
	}
	return api.RestAPI{Spec: spec}
}

// The whole point: a target naming a provider this API cannot route to is dropped, and the
// operator is told rather than left with a silently shorter chain (FR-006c).
func TestResolveFailoverWarnings_ReportsAnUnroutableProvider(t *testing.T) {
	cfg := warnAPI(nil, nil, &[]api.Policy{failoverNamingProvider("anthropic-prod")})

	warnings := ResolveFailoverWarnings(cfg)
	if len(warnings) != 1 {
		t.Fatalf("got %d warnings, want 1: %+v", len(warnings), warnings)
	}
	if warnings[0].Code != WarningCodeFailoverTargetDropped {
		t.Errorf("code = %q, want %q", warnings[0].Code, WarningCodeFailoverTargetDropped)
	}
	if !strings.Contains(warnings[0].Message, "anthropic-prod") {
		t.Errorf("message does not name the offending provider: %q", warnings[0].Message)
	}
	if warnings[0].Field != "spec.operations[0].policies" {
		t.Errorf("field = %q, want the operation that attached it", warnings[0].Field)
	}
}

// A provider that DOES name an upstream of this API is the regional-failover case and must stay
// silent. Without this, warning on every `provider` entry would pass the test above.
func TestResolveFailoverWarnings_SilentWhenTheProviderResolves(t *testing.T) {
	defs := []api.UpstreamDefinition{{Name: "openai-eu", Upstreams: warnUpstream("https://eu.example")}}
	cfg := warnAPI(defs, nil, &[]api.Policy{failoverNamingProvider("openai-eu")})

	if warnings := ResolveFailoverWarnings(cfg); len(warnings) != 0 {
		t.Fatalf("got %d warnings for a resolvable provider, want 0: %+v", len(warnings), warnings)
	}
}

// An empty provider means the API's own main upstream, which always exists.
func TestResolveFailoverWarnings_SilentWhenNoProviderIsNamed(t *testing.T) {
	cfg := warnAPI(nil, nil, &[]api.Policy{failoverNamingProvider("")})

	if warnings := ResolveFailoverWarnings(cfg); len(warnings) != 0 {
		t.Fatalf("got %d warnings for an unnamed provider, want 0: %+v", len(warnings), warnings)
	}
}

// A definition carrying no usable URL resolves to no cluster, so naming it is the same as naming
// nothing at all. This is the half of the predicate a name-only check would miss.
func TestResolveFailoverWarnings_ReportsADefinitionWithNoURL(t *testing.T) {
	defs := []api.UpstreamDefinition{{Name: "half-built", Upstreams: warnUpstream("")}}
	cfg := warnAPI(defs, nil, &[]api.Policy{failoverNamingProvider("half-built")})

	if warnings := ResolveFailoverWarnings(cfg); len(warnings) != 1 {
		t.Fatalf("got %d warnings, want 1: a definition with no URL resolves to no cluster", len(warnings))
	}
}

// An API-level chain governs every operation that does not override it. Reporting it once per
// operation would bury the signal under its own repetition.
func TestResolveFailoverWarnings_APILevelChainIsReportedOnce(t *testing.T) {
	cfg := api.RestAPI{Spec: api.APIConfigData{
		Policies: &[]api.Policy{failoverNamingProvider("anthropic-prod")},
		Operations: []api.Operation{
			{}, {}, {},
		},
	}}

	warnings := ResolveFailoverWarnings(cfg)
	if len(warnings) != 1 {
		t.Fatalf("got %d warnings across 3 operations, want 1: %+v", len(warnings), warnings)
	}
	if warnings[0].Field != "spec.policies" {
		t.Errorf("field = %q, want spec.policies for an API-level attachment", warnings[0].Field)
	}
}

// An operation attaching its own model-failover overrides the API-level one WHOLE, so the
// API-level chain's bad target never applies there and must not be reported for it.
func TestResolveFailoverWarnings_OverriddenAPIChainIsNotReported(t *testing.T) {
	defs := []api.UpstreamDefinition{{Name: "openai-eu", Upstreams: warnUpstream("https://eu.example")}}
	cfg := warnAPI(defs,
		&[]api.Policy{failoverNamingProvider("anthropic-prod")}, // API level: unroutable
		&[]api.Policy{failoverNamingProvider("openai-eu")})      // operation overrides it

	if warnings := ResolveFailoverWarnings(cfg); len(warnings) != 0 {
		t.Fatalf("got %d warnings, want 0: the operation overrides the API-level chain, so that "+
			"chain's target is never used here: %+v", len(warnings), warnings)
	}
}
