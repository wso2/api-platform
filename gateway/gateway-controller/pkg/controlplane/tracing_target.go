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

package controlplane

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// TracingUpdatedEvent is the control plane's event saying where the gateway sends its
// spans, and with which key. An empty endpoint means the control plane names no collector,
// and the gateway uses its config file's tracing settings.
const TracingUpdatedEvent = "tracing.updated"

// AcceptEventsHeader lists, on the WebSocket connect, the optional events this gateway
// handles. A control plane sends such an event only to a gateway that lists it.
const AcceptEventsHeader = "accept-events"

// TracingUpdatedEventPayload is where to send spans: endpoint is http(s)://host:port, and
// token is sent as a bearer token with each export.
type TracingUpdatedEventPayload struct {
	Endpoint string `json:"endpoint"`
	Token    string `json:"token,omitempty"`
}

// TracingUpdatedEventMessage is the tracing.updated event.
type TracingUpdatedEventMessage struct {
	Type          string                     `json:"type"`
	Payload       TracingUpdatedEventPayload `json:"payload"`
	Timestamp     string                     `json:"timestamp"`
	CorrelationID string                     `json:"correlationId"`
}

// TracingTargetSink takes where the policy engine sends its spans;
// *policyxds.TracingTargetPublisher is one.
type TracingTargetSink interface {
	Set(endpoint, token string) error
}

// SetTracingTargets makes the client accept tracing.updated events and hand them to sink.
// With [tracing] off it does nothing, so the control plane isn't asked for the event. Call it
// before Start.
func (c *Client) SetTracingTargets(sink TracingTargetSink) {
	if !c.systemConfig.TracingConfig.Enabled {
		return
	}
	c.tracingTargets = sink
}

// connectHeaders are the headers of the WebSocket connect request.
func (c *Client) connectHeaders() http.Header {
	headers := http.Header{}
	headers.Add("api-key", c.config.Token)
	if c.tracingTargets != nil {
		headers.Add(AcceptEventsHeader, TracingUpdatedEvent)
	}
	return headers
}

// handleTracingUpdatedEvent hands where to send spans to the policy engine. The token is
// never logged.
func (c *Client) handleTracingUpdatedEvent(event map[string]interface{}) {
	if c.tracingTargets == nil {
		c.logger.Debug("Ignoring a tracing.updated event: this gateway does not take it")
		return
	}
	var evt TracingUpdatedEventMessage
	if err := utils.MapToStruct(event, &evt); err != nil {
		c.logger.Error("Failed to parse tracing.updated event", slog.Any("error", utils.DecodeFailure(err)))
		return
	}
	log := c.logger.With(slog.String("correlation_id", evt.CorrelationID))
	if err := validTracingEndpoint(evt.Payload.Endpoint); err != nil {
		log.Error("Ignoring a tracing.updated event", slog.Any("error", err))
		return
	}
	if err := c.tracingTargets.Set(evt.Payload.Endpoint, evt.Payload.Token); err != nil {
		log.Error("Failed to hand the tracing target to the policy engine", slog.Any("error", err))
	}
}

// validTracingEndpoint accepts "" (no collector named) or http(s)://host:port with nothing else.
// Its errors never name the address.
func validTracingEndpoint(endpoint string) error {
	if endpoint == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Port() == "" ||
		u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("the endpoint is not an http(s)://host:port address")
	}
	return nil
}
