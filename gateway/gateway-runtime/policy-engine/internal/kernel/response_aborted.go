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
	"log/slog"
	"runtime/debug"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// responseAbortedPolicy is an optional method of a policy: the engine calls it when a request's
// stream ends before its response did (the client left, or the stream was cancelled), so a policy
// that settles a request when the response ends, such as counting its cost, can settle it anyway.
// responseStatus is the response's HTTP status, 0 when it had not started. A policy settles only
// what it started: calling the method for a request it did nothing for, or one it already settled,
// changes nothing. It is not part of the SDK's policy contract.
type responseAbortedPolicy interface {
	OnResponseAborted(shared *policy.SharedContext, responseStatus int)
}

// notifyResponseAborted calls OnResponseAborted on the chain's policies that have it, in reverse
// chain order as the response phases run, when the stream ended before the response did.
func (ec *PolicyExecutionContext) notifyResponseAborted() {
	if ec.responseFinished || ec.policyChain == nil || ec.sharedCtx == nil {
		return
	}
	policies, specs := ec.responsePolicies()
	status := ec.finalResponseStatus()
	for i := len(policies) - 1; i >= 0; i-- {
		aborted, ok := policies[i].(responseAbortedPolicy)
		if !ok || (i < len(specs) && !specs[i].Enabled) {
			continue
		}
		ec.callResponseAborted(aborted, status)
	}
}

// callResponseAborted calls one policy; a panic in it is recovered, so the other policies are
// still told and the stream ends as it would have.
func (ec *PolicyExecutionContext) callResponseAborted(aborted responseAbortedPolicy, status int) {
	defer func() {
		if r := recover(); r != nil {
			metrics.PanicRecoveriesTotal.WithLabelValues("ext_proc").Inc()
			slog.Error("Recovered a panic in a policy's end-of-response handler",
				"route", ec.routeKey,
				"panic", r,
				"stack", string(debug.Stack()),
			)
		}
	}()
	aborted.OnResponseAborted(ec.sharedCtx, status)
}
