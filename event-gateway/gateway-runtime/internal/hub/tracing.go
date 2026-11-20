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

package hub

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors"
)

const tracerName = "github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/hub"

// Attribute names match the API gateway's policy engine, so both products'
// policy spans read the same way.
const (
	attrAPIName        = "api_name"
	attrAPIVersion     = "api_version"
	attrAPIContext     = "api_context"
	attrPolicyChainKey = "policy_chain_key"
	attrShortCircuit   = "policy.short_circuit"
)

type chainRunner func(ctx context.Context, bindingName string, msg *connectors.Message) (*connectors.Message, bool, error)

// ProcessSubscribe applies subscribe policies to a subscription request at the hub.
// Returns the (possibly mutated) message and whether it was short-circuited.
func (h *Hub) ProcessSubscribe(ctx context.Context, bindingName string, msg *connectors.Message) (*connectors.Message, bool, error) {
	return h.traceChain(ctx, "subscribe", bindingName, msg, h.processSubscribe)
}

// ProcessUnsubscribe applies unsubscribe policies to an unsubscription request at the hub.
// Returns the (possibly mutated) message and whether it was short-circuited.
func (h *Hub) ProcessUnsubscribe(ctx context.Context, bindingName string, msg *connectors.Message) (*connectors.Message, bool, error) {
	return h.traceChain(ctx, "unsubscribe", bindingName, msg, h.processUnsubscribe)
}

// ProcessInbound applies inbound policies to a message flowing from entrypoint to endpoint.
// Returns the (possibly mutated) message and whether it was short-circuited.
func (h *Hub) ProcessInbound(ctx context.Context, bindingName string, msg *connectors.Message) (*connectors.Message, bool, error) {
	return h.traceChain(ctx, "inbound", bindingName, msg, h.processInbound)
}

// ProcessOutbound applies outbound policies to a message flowing from endpoint to entrypoint.
// Returns the (possibly mutated) message and whether it was short-circuited.
func (h *Hub) ProcessOutbound(ctx context.Context, bindingName string, msg *connectors.Message) (*connectors.Message, bool, error) {
	return h.traceChain(ctx, "outbound", bindingName, msg, h.processOutbound)
}

// traceChain wraps one phase's policy chains in a span; the engine's per-policy
// spans nest under it because they start from the same context.
func (h *Hub) traceChain(ctx context.Context, phase, bindingName string, msg *connectors.Message, run chainRunner) (*connectors.Message, bool, error) {
	b := h.GetBinding(bindingName)
	if b == nil || !h.hasChain(b, phase) {
		return run(ctx, bindingName, msg)
	}

	ctx, span := otel.Tracer(tracerName).Start(ctx, "policy_chain."+phase,
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(
			attribute.String(attrAPIName, bindingName),
			attribute.String(attrAPIVersion, b.Version),
			attribute.String(attrAPIContext, b.Context),
			attribute.String(attrPolicyChainKey, chainKeyFor(b, phase)),
		))
	defer span.End()

	out, shortCircuited, err := run(ctx, bindingName, msg)
	span.SetAttributes(attribute.Bool(attrShortCircuit, shortCircuited))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return out, shortCircuited, err
}

// hasChain reports whether a phase runs any policy chain, at API or channel
// level, so an API without policies gets no empty span.
func (h *Hub) hasChain(b *ChannelBinding, phase string) bool {
	if key := chainKeyFor(b, phase); key != "" && h.engine.GetChain(key) != nil {
		return true
	}
	for _, keys := range b.ChannelChainKeys {
		if key := channelChainKeyFor(keys, phase); key != "" && h.engine.GetChain(key) != nil {
			return true
		}
	}
	return false
}

func channelChainKeyFor(keys ChannelChainKeySet, phase string) string {
	switch phase {
	case "subscribe":
		return keys.SubscribeChainKey
	case "unsubscribe":
		return keys.UnsubscribeChainKey
	case "inbound":
		return keys.InboundChainKey
	case "outbound":
		return keys.OutboundChainKey
	}
	return ""
}

func chainKeyFor(b *ChannelBinding, phase string) string {
	switch phase {
	case "subscribe":
		return b.SubscribeChainKey
	case "unsubscribe":
		return b.UnsubscribeChainKey
	case "inbound":
		return b.InboundChainKey
	case "outbound":
		return b.OutboundChainKey
	}
	return ""
}
