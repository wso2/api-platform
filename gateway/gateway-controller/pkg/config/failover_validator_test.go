/*
 *  Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 */

package config

import (
	"testing"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
)

// model-failover belongs in operationPolicies, once. Attaching it per upstream looks reasonable
// — "fail over from this provider" — and would appear to deploy fine, which is exactly why it
// has to be rejected rather than ignored: each provider would carry its own health view and its
// own chain, so a target suspended while serving provider A would still be selected on an
// attempt routed to provider B.
func TestValidateUpstreamPolicies_RejectsFailoverOnAnUpstream(t *testing.T) {
	policies := []api.Policy{
		{Name: "set-headers"},
		{Name: FailoverPolicyName},
	}
	errs := ValidateUpstreamPolicies(&policies, "spec.additionalProviders[0].policies")
	if len(errs) != 1 {
		t.Fatalf("expected exactly one error, got %v", errs)
	}
	if errs[0].Field != "spec.additionalProviders[0].policies[1].name" {
		t.Fatalf("field = %q, want the offending index", errs[0].Field)
	}
}

func TestValidateUpstreamPolicies_AllowsOrdinaryPolicies(t *testing.T) {
	policies := []api.Policy{{Name: "set-headers"}, {Name: "pii-masking-regex"}}
	if errs := ValidateUpstreamPolicies(&policies, "p"); len(errs) != 0 {
		t.Fatalf("ordinary per-attempt policies must be allowed: %v", errs)
	}
	if errs := ValidateUpstreamPolicies(nil, "p"); len(errs) != 0 {
		t.Fatalf("an upstream with no policies is valid: %v", errs)
	}
}
