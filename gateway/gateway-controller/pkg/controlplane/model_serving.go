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
	"encoding/json"
	"log/slog"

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

// ReportModelServing sends the serving of each named Model: it is the compiler's observer, called when a Model
// starts or stops being served on an endpoint. Without a connection nothing is sent; the connect resends it all.
func (c *Client) ReportModelServing(handles []string) {
	if c.modelServing == nil || c.config.Host == "" || !c.IsConnected() {
		return
	}
	for _, h := range handles {
		cfg, err := c.store.GetByKindAndHandle(models.KindModel, h)
		if err != nil || cfg == nil {
			continue
		}
		c.sendModelServing(cfg)
	}
}

// resendModelServing sends the serving of every deployed Model, after a connect: what changed while disconnected,
// and what the control plane may have missed, is then current again.
func (c *Client) resendModelServing() {
	if c.modelServing == nil {
		return
	}
	for _, cfg := range c.store.GetAllByKind(models.KindModel) {
		if cfg.DesiredState == models.StateDeployed {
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
