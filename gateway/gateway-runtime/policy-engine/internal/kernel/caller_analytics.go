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

package kernel

import (
	"encoding/json"
	"strconv"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// callerAnalyticsFields returns the caller-context analytics fields for a request, in the
// same shape the analytics system policy writes on a completed request
// (populateCallerAnalyticsMetadata in gateway/system-policies/analytics). It is used when a
// policy ends the request early: the system policy then never reaches its response phase,
// so without this a 401, 403 or challenge carries the decision but not who was refused.
// The decision itself is copied the same way (constants.AuthorizationAnalyticsKeys).
//
// The two copies must stay identical: TestCallerAnalyticsFields here and
// TestPopulateAuthAnalyticsMetadata_CallerKeys in the system policy assert the same
// expected fields for the same caller.
func callerAnalyticsFields(auth *policy.AuthContext) map[string]any {
	c, ok := policy.ResolveCaller(auth)
	if !ok {
		return nil
	}
	out := map[string]any{
		dto.PropKeyCallerSubjectType:     string(c.SubjectType.Known()),
		dto.PropKeyCallerDelegationDepth: strconv.Itoa(c.DelegationDepth),
		dto.PropKeyCallerExternalInChain: strconv.FormatBool(c.ExternalInChain),
		dto.PropKeyCallerDelegation:      string(c.Delegation()),
	}
	if c.TrustTier != "" {
		out[dto.PropKeyCallerTrustTier] = c.TrustTier
	}
	if c.KeyManager != "" {
		out[dto.PropKeyCallerKeyManager] = c.KeyManager
	}
	if c.Actor == nil {
		return out
	}
	if c.Actor.Subject != "" {
		out[dto.PropKeyCallerActorID] = c.Actor.Subject
	}
	out[dto.PropKeyCallerActorType] = string(c.Actor.Type.Known())
	out[dto.PropKeyCallerActorExternal] = strconv.FormatBool(c.Actor.External)
	out[dto.PropKeyCallerActorSynthesised] = strconv.FormatBool(c.Actor.Synthesised)
	type chainEntry struct {
		Sub string `json:"sub"`
		Iss string `json:"iss,omitempty"`
	}
	chain := make([]chainEntry, 0, 1+len(c.ActorChain))
	chain = append(chain, chainEntry{Sub: c.Actor.Subject, Iss: c.Actor.Issuer})
	for _, a := range c.ActorChain {
		chain = append(chain, chainEntry{Sub: a.Subject, Iss: a.Issuer})
	}
	if data, err := json.Marshal(chain); err == nil {
		out[dto.PropKeyCallerActorChain] = string(data)
	}
	return out
}

// fillCallerAnalytics adds the caller fields to the analytics of a request a policy ended
// early (a 401, 403 or challenge, in the header phase or the body phase). The analytics
// system policy writes them in its response phase, which such a request never reaches; the
// decision is copied for the same reason (buildAnalyticsStruct). Only keys nothing else set
// are filled, so a policy's own value wins; the ending policy's own metadata is applied after.
func fillCallerAnalytics(out map[string]any, execCtx *PolicyExecutionContext) {
	if execCtx == nil || execCtx.sharedCtx == nil {
		return
	}
	// Match the response-phase principal for a classified caller. Never borrow a
	// subject from another layer. Auth type also signals successful authentication
	// to traffic logs when the issuer omitted the subject.
	layer := policy.CallerLayer(execCtx.sharedCtx.AuthContext)
	if layer == nil {
		return
	}
	if _, set := out[dto.PropKeyAuthUserID]; !set && layer.Subject != "" {
		out[dto.PropKeyAuthUserID] = layer.Subject
	}
	if _, set := out[dto.PropKeyAuthType]; !set && layer.AuthType != "" {
		out[dto.PropKeyAuthType] = layer.AuthType
	}
	for k, v := range callerAnalyticsFields(layer) {
		if _, set := out[k]; !set {
			out[k] = v
		}
	}
}
