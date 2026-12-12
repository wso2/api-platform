/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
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
 *
 */

package executor

import (
	"context"
	"log/slog"
	"strconv"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// Span attributes for the caller context (spec §3.7). Subject and actor ids are never span
// attributes (S12).
const (
	attrCallerSubjectType     = "gateway.caller.subject_type"
	attrCallerSubjectSource   = "gateway.caller.subject_source"
	attrCallerActorType       = "gateway.caller.actor_type"
	attrCallerDelegationDepth = "gateway.caller.delegation_depth"
	attrCallerExternalInChain = "gateway.caller.external_in_chain"
	attrCallerTrustTier       = "gateway.caller.trust_tier"
	attrCallerLookupOutcome   = "gateway.caller.lookup.outcome"
	attrCallerDelegation      = "gateway.caller.delegation"
	attrCallerActorSource     = "gateway.caller.actor_source"
	attrCallerKeyManager      = "gateway.caller.key_manager"
	// Opt-in ([tracing] enable_caller_ids): the subject when it is a user, and the acting agent.
	attrUserID        = "user.id"
	attrCallerActorID = "gateway.caller.actor_id"
)

// callerIDsOnSpans is [tracing] enable_caller_ids. Off by default (S12): spans are sampled,
// rarely access-controlled and widely shared, so ids belong in analytics and the traffic log.
var callerIDsOnSpans atomic.Bool

// SetCallerIDsOnSpans applies [tracing] enable_caller_ids.
func SetCallerIDsOnSpans(on bool) { callerIDsOnSpans.Store(on) }

// authSnapshot records the layer the caller comes from (policy.CallerLayer), and its caller,
// before a policy runs (D16). It is that layer, not the head: a later policy that pushes a layer
// without a caller (a failure, an API key, a backend credential) leaves the same caller layer,
// and that must not count the caller again.
func authSnapshot(shared *policy.SharedContext) (*policy.AuthContext, *policy.CallerContext) {
	if shared == nil {
		return nil, nil
	}
	n := policy.CallerLayer(shared.AuthContext)
	if n == nil {
		return nil, nil
	}
	return n, n.Caller
}

// countCallerIfSet records the classification once when the policy changed the caller layer
// or its caller and a caller now resolves: the metrics (every label from a closed set), the
// attributes on the policy's own span, and one debug line without ids or tokens.
func countCallerIfSet(policyName string, span trace.Span, shared *policy.SharedContext, authBefore *policy.AuthContext, callerBefore *policy.CallerContext) {
	node, caller := authSnapshot(shared)
	if node == nil || (node == authBefore && caller == callerBefore) {
		return
	}
	c, ok := policy.ResolveCaller(shared.AuthContext)
	if !ok {
		return
	}
	annotateCallerSpan(span, c)
	if callerIDsOnSpans.Load() && span != nil && span.IsRecording() {
		if user := c.User(); user != "" {
			span.SetAttributes(attribute.String(attrUserID, user))
		}
		if c.Actor != nil && c.Actor.Subject != "" {
			span.SetAttributes(attribute.String(attrCallerActorID, c.Actor.Subject))
		}
	}
	if slog.Default().Enabled(context.Background(), slog.LevelDebug) {
		actor := "none"
		if c.Actor != nil {
			actor = closedType(c.Actor.Type)
		}
		slog.Debug("caller classified", "policy", policyName, "subject_type", c.SubjectType,
			"subject_source", c.SubjectTypeSource, "actor_type", actor, "delegation", c.Delegation(),
			"depth", c.DelegationDepth, "trust_tier", c.TrustTier, "key_manager", c.KeyManager)
	}
	if metrics.CallerClassificationsTotal == nil {
		return
	}
	actorType, actorSource := "none", "n/a"
	if c.Actor != nil {
		actorType, actorSource = closedType(c.Actor.Type), closedSource(c.Actor.TypeSource)
	}
	tier := c.TrustTier
	if tier == "" {
		tier = "none"
	}
	metrics.CallerClassificationsTotal.WithLabelValues(policyName, closedType(c.SubjectType),
		closedSource(c.SubjectTypeSource), actorType, actorSource, tier, string(c.Delegation()),
		strconv.FormatBool(c.ExternalInChain)).Inc()

	keyManager := c.KeyManager
	if c.SubjectLookup != policy.LookupNone {
		metrics.CallerLookupsTotal.WithLabelValues(policyName, keyManager, "subject", string(c.SubjectLookup)).Inc()
	}
	if c.Actor != nil && c.Actor.Lookup != policy.LookupNone {
		metrics.CallerLookupsTotal.WithLabelValues(policyName, keyManager, "actor", string(c.Actor.Lookup)).Inc()
	}
}

// closedType is the metric and span label for a type: one of the four values, never free text.
func closedType(t policy.CallerType) string {
	switch t {
	case policy.CallerTypeUser, policy.CallerTypeAgent, policy.CallerTypeApplication:
		return string(t)
	}
	return string(policy.CallerTypeUnknown)
}

// closedSource is the metric and span label for a type source.
func closedSource(s policy.TypeSource) string {
	switch s {
	case policy.TypeSourceClaim, policy.TypeSourceLookup, policy.TypeSourceLookupNotFound:
		return string(s)
	}
	return string(policy.TypeSourceNone)
}

func annotateCallerSpan(span trace.Span, c policy.CallerContext) {
	if span == nil || !span.IsRecording() {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.String(attrCallerSubjectType, closedType(c.SubjectType)),
		attribute.String(attrCallerSubjectSource, closedSource(c.SubjectTypeSource)),
		attribute.Int(attrCallerDelegationDepth, c.DelegationDepth),
		attribute.Bool(attrCallerExternalInChain, c.ExternalInChain),
		attribute.String(attrCallerDelegation, string(c.Delegation())),
	}
	if c.Actor != nil {
		attrs = append(attrs, attribute.String(attrCallerActorType, closedType(c.Actor.Type)),
			attribute.String(attrCallerActorSource, closedSource(c.Actor.TypeSource)))
	}
	if c.KeyManager != "" {
		attrs = append(attrs, attribute.String(attrCallerKeyManager, c.KeyManager))
	}
	if c.TrustTier != "" {
		attrs = append(attrs, attribute.String(attrCallerTrustTier, c.TrustTier))
	}
	outcome := c.SubjectLookup
	if c.Actor != nil && c.Actor.Lookup != policy.LookupNone {
		outcome = c.Actor.Lookup
	}
	if outcome != policy.LookupNone {
		attrs = append(attrs, attribute.String(attrCallerLookupOutcome, string(outcome)))
	}
	span.SetAttributes(attrs...)
}
