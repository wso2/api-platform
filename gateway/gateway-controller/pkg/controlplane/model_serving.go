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
package controlplane

import (
	"encoding/json"
	"log/slog"
	"sort"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/transform"
)

// ModelServingSource is what the compiler knows about where Models are served.
type ModelServingSource interface {
	NotServed(modelHandle string, endpoints []string) []transform.ModelNotServed
}

// ModelServingPayload is a Model's serving on this gateway: the endpoints it names but is not served on, with why.
// An empty list means it is served on every endpoint it names. It reports what a deploy ack cannot: a Model
// accepted (acked success) and later left off an endpoint by a change that was not its own deploy, such as a
// provider's access control or the policies installed on the gateway.
type ModelServingPayload struct {
	ArtifactID string                     `json:"artifactId"`
	Handle     string                     `json:"handle"`
	NotServed  []transform.ModelNotServed `json:"notServed"`
}

// ModelServingMessage is sent to the control plane as "model.serving".
type ModelServingMessage struct {
	Type    string              `json:"type"`
	Payload ModelServingPayload `json:"payload"`
}

// SetModelServingSource sets where the client reads Models' serving from.
func (c *Client) SetModelServingSource(src ModelServingSource) { c.modelServing = src }

// ReportModelServing queues the serving of each named Model for sending: it is the compiler's observer, called
// when a Model is compiled on an endpoint for the first time or its serving there changes. It never writes to the
// connection itself, so a slow control plane can't hold up applying configuration; runModelServingReports sends
// what is queued. Without a connection nothing is queued; the connect resends it all.
func (c *Client) ReportModelServing(handles []string) {
	if c.modelServing == nil || c.config.Host == "" || !c.IsConnected() {
		return
	}
	c.queueModelServing(handles)
}

// resendModelServing queues the serving of every deployed Model, after a connect: what changed while disconnected,
// and what the control plane may have missed, is then current again. A Model the event listener has not applied
// yet is reported when the compiler first compiles it.
func (c *Client) resendModelServing() {
	if c.modelServing == nil {
		return
	}
	var handles []string
	for _, cfg := range c.store.GetAllByKind(models.KindModel) {
		if cfg.DesiredState == models.StateDeployed {
			handles = append(handles, cfg.Handle)
		}
	}
	c.queueModelServing(handles)
}

// queueModelServing adds the handles to the reports waiting to be sent, once each however often they are queued,
// and wakes the sender.
func (c *Client) queueModelServing(handles []string) {
	if len(handles) == 0 {
		return
	}
	c.servingMu.Lock()
	if c.servingPending == nil {
		c.servingPending = make(map[string]struct{})
	}
	for _, h := range handles {
		c.servingPending[h] = struct{}{}
	}
	wake := c.servingWakeLocked()
	c.servingMu.Unlock()
	select {
	case wake <- struct{}{}:
	default: // already woken; the sender takes everything pending
	}
}

// servingWakeLocked is the channel that wakes the sender; servingMu must be held.
func (c *Client) servingWakeLocked() chan struct{} {
	if c.servingWake == nil {
		c.servingWake = make(chan struct{}, 1)
	}
	return c.servingWake
}

// runModelServingReports sends the queued serving reports until stop is closed.
func (c *Client) runModelServingReports(stop <-chan struct{}) {
	c.servingMu.Lock()
	wake := c.servingWakeLocked()
	c.servingMu.Unlock()
	for {
		select {
		case <-stop:
			return
		case <-wake:
		}
		c.servingMu.Lock()
		pending := c.servingPending
		c.servingPending = nil
		c.servingMu.Unlock()
		if !c.IsConnected() {
			continue // the connect resends it all
		}
		handles := make([]string, 0, len(pending))
		for h := range pending {
			handles = append(handles, h)
		}
		sort.Strings(handles)
		for _, h := range handles {
			cfg, err := c.store.GetByKindAndHandle(models.KindModel, h)
			if err != nil || cfg == nil {
				continue
			}
			c.sendModelServing(cfg)
		}
	}
}

func (c *Client) sendModelServing(cfg *models.StoredConfig) {
	var endpoints []string
	switch m := cfg.SourceConfiguration.(type) {
	case api.ModelConfiguration:
		endpoints = models.ModelEndpointHandles(m.Spec)
	case *api.ModelConfiguration:
		if m != nil {
			endpoints = models.ModelEndpointHandles(m.Spec)
		}
	}
	msg := ModelServingMessage{Type: "model.serving", Payload: ModelServingPayload{
		ArtifactID: cfg.UUID, Handle: cfg.Handle, NotServed: c.modelServing.NotServed(cfg.Handle, endpoints),
	}}
	data, err := json.Marshal(msg)
	if err != nil {
		c.logger.Error("Failed to marshal model serving", slog.String("model", cfg.Handle), slog.Any("error", err))
		return
	}
	if err := c.sendMessage(data); err != nil {
		c.logger.Warn("Failed to send model serving", slog.String("model", cfg.Handle), slog.Any("error", err))
		return
	}
	c.logger.Info("Model serving sent", slog.String("model", cfg.Handle), slog.Int("not_served", len(msg.Payload.NotServed)))
}
