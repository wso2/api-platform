/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

package kernel

import (
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/faultformat"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// skippableResponseHeaderPolicy is an optional capability implemented by policies
// that declare ResponseHeaderMode=PROCESS (so they still run on responses when
// another policy in the chain requires response headers) but can safely skip the
// Envoy response_headers round-trip when nothing else in the chain needs it.
//
// Using structural typing mirrors responseAbortedPolicy and avoids bumping the
// versioned sdk/core module.
type skippableResponseHeaderPolicy interface {
	CanSkipResponseHeaders() bool
	CollectPostRequestAnalytics(shared *policy.SharedContext) map[string]any
}

// ApplyResponseHeaderSkipCapability computes chain.ResponseHeadersSkippable in a
// fail-closed manner. It must be called after chain.Policies, chain.PolicySpecs,
// and chain.RequiresResponseBody are populated.
func ApplyResponseHeaderSkipCapability(chain *registry.PolicyChain) {
	if chain == nil {
		return
	}
	chain.ResponseHeadersSkippable = false
	if chain.RequiresResponseBody {
		return
	}

	for i, pol := range chain.Policies {
		var hasCondition bool
		if i < len(chain.PolicySpecs) {
			spec := chain.PolicySpecs[i]
			if !spec.Enabled {
				continue
			}
			hasCondition = spec.ExecutionCondition != nil && *spec.ExecutionCondition != ""
		}

		// A policy that settles state on stream abort must stay on the response path.
		if _, ok := pol.(responseAbortedPolicy); ok {
			return
		}

		if pol.Mode().ResponseHeaderMode == policy.HeaderModeProcess {
			if _, ok := pol.(policy.ResponseHeaderPolicy); ok {
				skipper, ok := pol.(skippableResponseHeaderPolicy)
				if !ok || !skipper.CanSkipResponseHeaders() {
					return
				}
				if hasCondition {
					return
				}
			}
		}
	}

	chain.ResponseHeadersSkippable = true
}

// shouldSkipResponseHeaders reports whether Envoy may safely skip the
// response_headers ext_proc callback for this execution context. Fails closed
// to false whenever any runtime or configuration consumer might need response
// headers, response status, or upstream error handling.
func (ec *PolicyExecutionContext) shouldSkipResponseHeaders() bool {
	if ec == nil || ec.policyChain == nil || !ec.policyChain.ResponseHeadersSkippable {
		return false
	}
	if ec.pending != nil || ec.boundAtBodyPhase {
		return false
	}
	if ec.sharedCtx == nil || ec.sharedCtx.APIKind != policy.APIKindRestApi {
		return false
	}
	if ec.policyChain.RequiresResponseBody {
		return false
	}
	if ec.handlesUpstreamFaults() && ec.policyChain.HasFaultPolicies {
		return false
	}
	if ec.errorFormatterEnabled() || faultformat.IsRouteFormat(ec.errorFormat) || ec.llmOpenAIErrors() {
		return false
	}
	if ec.genai.kind != "" {
		return false
	}
	if ec.rootSpan != nil && ec.rootSpan.IsRecording() {
		return false
	}
	return true
}

// collectPostRequestAnalytics invokes CollectPostRequestAnalytics on every enabled
// skippable response-header policy after all request phases have executed, copying
// any emitted keys into both analyticsData (for the outgoing ext_proc response) and
// ec.analyticsMetadata. Returns true if at least one key was added.
func (ec *PolicyExecutionContext) collectPostRequestAnalytics(analyticsData map[string]any) bool {
	if ec == nil || ec.policyChain == nil || ec.sharedCtx == nil {
		return false
	}
	added := false
	for i, pol := range ec.policyChain.Policies {
		if i < len(ec.policyChain.PolicySpecs) && !ec.policyChain.PolicySpecs[i].Enabled {
			continue
		}
		skipper, ok := pol.(skippableResponseHeaderPolicy)
		if !ok || !skipper.CanSkipResponseHeaders() {
			continue
		}
		extra := skipper.CollectPostRequestAnalytics(ec.sharedCtx)
		if len(extra) == 0 {
			continue
		}
		for k, v := range extra {
			analyticsData[k] = v
			ec.analyticsMetadata[k] = v
		}
		added = true
	}
	return added
}
