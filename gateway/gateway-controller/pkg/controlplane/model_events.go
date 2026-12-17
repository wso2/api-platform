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
	"time"

	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// The resourceType the Model and model endpoint handlers acknowledge with.
const (
	ackResourceTypeModel         = "model"
	ackResourceTypeModelEndpoint = "modelendpoint"
)

// modelLane is what differs between the Model and the model endpoint event
// handlers; the flow — fetch, deploy, ack; soft undeploy; delete — is shared and
// mirrors the LLM provider handlers.
type modelLane struct {
	kind           string
	label          string // for log messages
	idAttr         string // log attribute naming the control-plane id
	ackType        string
	eventType      eventhub.EventType
	fetch          func(c *Client, id string) ([]byte, error)
	createFromYAML func(c *Client, yamlData []byte, id, deploymentID string, deployedAt *time.Time,
		correlationID string) (*utils.APIDeploymentResult, error)
	delete func(c *Client, handle, correlationID string) (*models.StoredConfig, error)
	// classify maps a createFromYAML failure to the ack's error code; nil reports
	// every failure as a gateway processing error.
	classify func(err error) string
}

func (l modelLane) failureCode(err error) string {
	if l.classify == nil {
		return ackCodeGatewayProcessingError
	}
	return l.classify(err)
}

var modelEventLane = modelLane{
	kind:      models.KindModel,
	label:     "Model",
	idAttr:    "model_id",
	ackType:   ackResourceTypeModel,
	eventType: eventhub.EventTypeModel,
	fetch: func(c *Client, id string) ([]byte, error) {
		return c.apiUtilsService.FetchModelDefinition(id)
	},
	createFromYAML: func(c *Client, yamlData []byte, id, deploymentID string, deployedAt *time.Time,
		correlationID string) (*utils.APIDeploymentResult, error) {
		return c.apiUtilsService.CreateModelFromYAML(yamlData, id, deploymentID, deployedAt, models.StateDeployed, correlationID,
			c.llmDeploymentService)
	},
	delete: func(c *Client, handle, correlationID string) (*models.StoredConfig, error) {
		return c.llmDeploymentService.DeleteModel(handle, correlationID, "", c.logger)
	},
	classify: modelAckFailureCode,
}

var modelEndpointEventLane = modelLane{
	kind:      models.KindModelEndpoint,
	label:     "model endpoint",
	idAttr:    "endpoint_id",
	ackType:   ackResourceTypeModelEndpoint,
	eventType: eventhub.EventTypeModelEndpoint,
	fetch: func(c *Client, id string) ([]byte, error) {
		return c.apiUtilsService.FetchModelEndpointDefinition(id)
	},
	createFromYAML: func(c *Client, yamlData []byte, id, deploymentID string, deployedAt *time.Time,
		correlationID string) (*utils.APIDeploymentResult, error) {
		return c.apiUtilsService.CreateModelEndpointFromYAML(yamlData, id, deploymentID, deployedAt, models.StateDeployed, correlationID,
			c.llmDeploymentService)
	},
	delete: func(c *Client, handle, correlationID string) (*models.StoredConfig, error) {
		return c.llmDeploymentService.DeleteModelEndpoint(handle, correlationID, "", c.logger)
	},
}

// parseModelEvent re-decodes a generic event into its typed form.
func (c *Client) parseModelEvent(event map[string]interface{}, what string, out any) bool {
	eventBytes, err := json.Marshal(event)
	if err != nil {
		c.logger.Error("Failed to marshal "+what+" event for parsing", slog.Any("error", err))
		return false
	}
	if err := json.Unmarshal(eventBytes, out); err != nil {
		c.logger.Error("Failed to parse "+what+" event", slog.Any("error", err))
		return false
	}
	return true
}

func logModelEvent(c *Client, title string, event map[string]interface{}) {
	c.logger.Info(title,
		slog.Any("payload", event["payload"]),
		slog.Any("timestamp", event["timestamp"]),
		slog.Any("correlationId", event["correlationId"]),
	)
}

// handleModelDeployedEvent handles model.deployed: fetch the Model from the
// control plane, deploy it with origin control_plane under the control plane's
// Model UUID, and ack.
func (c *Client) handleModelDeployedEvent(event map[string]interface{}) {
	logModelEvent(c, "Model Deployment Event", event)
	var evt ModelDeployedEvent
	if !c.parseModelEvent(event, "Model deployment", &evt) {
		return
	}
	c.deployModelKind(modelEventLane, evt.Payload.ModelID, evt.Payload.DeploymentID, evt.Payload.PerformedAt,
		evt.CorrelationID)
}

// handleModelUndeployedEvent handles model.undeployed: a soft undeploy that keeps
// the Model, its keys and its configuration for a later redeploy.
func (c *Client) handleModelUndeployedEvent(event map[string]interface{}) {
	logModelEvent(c, "Model Undeployment Event", event)
	var evt ModelUndeployedEvent
	if !c.parseModelEvent(event, "Model undeployment", &evt) {
		return
	}
	c.undeployModelKind(modelEventLane, evt.Payload.ModelID, evt.Payload.DeploymentID, evt.Payload.PerformedAt,
		evt.CorrelationID)
}

// handleModelDeletedEvent handles model.deleted: the Model and its API keys are
// removed.
func (c *Client) handleModelDeletedEvent(event map[string]interface{}) {
	logModelEvent(c, "Model Deletion Event", event)
	var evt ModelDeletedEvent
	if !c.parseModelEvent(event, "Model deletion", &evt) {
		return
	}
	c.deleteModelKind(modelEventLane, evt.Payload.ModelID, evt.CorrelationID)
}

// handleModelEndpointDeployedEvent handles modelendpoint.deployed.
func (c *Client) handleModelEndpointDeployedEvent(event map[string]interface{}) {
	logModelEvent(c, "Model Endpoint Deployment Event", event)
	var evt ModelEndpointDeployedEvent
	if !c.parseModelEvent(event, "model endpoint deployment", &evt) {
		return
	}
	c.deployModelKind(modelEndpointEventLane, evt.Payload.EndpointID, evt.Payload.DeploymentID,
		evt.Payload.PerformedAt, evt.CorrelationID)
}

// handleModelEndpointUndeployedEvent handles modelendpoint.undeployed.
func (c *Client) handleModelEndpointUndeployedEvent(event map[string]interface{}) {
	logModelEvent(c, "Model Endpoint Undeployment Event", event)
	var evt ModelEndpointUndeployedEvent
	if !c.parseModelEvent(event, "model endpoint undeployment", &evt) {
		return
	}
	c.undeployModelKind(modelEndpointEventLane, evt.Payload.EndpointID, evt.Payload.DeploymentID,
		evt.Payload.PerformedAt, evt.CorrelationID)
}

// handleModelEndpointDeletedEvent handles modelendpoint.deleted.
func (c *Client) handleModelEndpointDeletedEvent(event map[string]interface{}) {
	logModelEvent(c, "Model Endpoint Deletion Event", event)
	var evt ModelEndpointDeletedEvent
	if !c.parseModelEvent(event, "model endpoint deletion", &evt) {
		return
	}
	c.deleteModelKind(modelEndpointEventLane, evt.Payload.EndpointID, evt.CorrelationID)
}

// resolveLocalModelID maps a control-plane id to the local row it addresses (see
// resolveLocalArtifactID), refusing a row of another kind: applying the event
// through this lane would overwrite or take down another kind's artifact.
// ok is false when the event must be refused.
func (c *Client) resolveLocalModelID(lane modelLane, id string) (string, bool) {
	existing, err := c.findAPIConfig(id)
	if err != nil {
		if storage.IsNotFoundError(err) {
			return id, true
		}
		c.logger.Error("Failed to resolve local "+lane.label,
			slog.String(lane.idAttr, id), slog.Any("error", err))
		return "", false
	}
	if existing.Kind != lane.kind {
		c.logger.Error("Refusing "+lane.label+" event for an artifact stored under another kind",
			slog.String(lane.idAttr, id), slog.String("kind", existing.Kind))
		return "", false
	}
	return existing.UUID, true
}

func (c *Client) deployModelKind(lane modelLane, id, deploymentID string, performedAt time.Time, correlationID string) {
	if id == "" {
		c.logger.Error(lane.label + " ID is empty in " + lane.label + " deployment event")
		return
	}

	c.logger.Info("Processing "+lane.label+" deployment",
		slog.String(lane.idAttr, id),
		slog.String("deployment_id", deploymentID),
		slog.String("correlation_id", correlationID),
	)

	failWithMessage := func(code, message string) {
		c.sendDeploymentAckWithMessage(deploymentID, id, lane.ackType, "deploy", "failed", performedAt, code, message)
	}
	failWith := func(code string) { failWithMessage(code, "") }
	fail := func() { failWith(ackCodeGatewayProcessingError) }

	if c.llmDeploymentService == nil || c.apiUtilsService == nil {
		c.logger.Error("LLM deployment service not available",
			slog.String(lane.idAttr, id),
			slog.String("correlation_id", correlationID),
		)
		fail()
		return
	}

	// Resolved before fetching: an id naming another kind's artifact is refused
	// without a round trip.
	localID, ok := c.resolveLocalModelID(lane, id)
	if !ok {
		fail()
		return
	}

	zipData, err := lane.fetch(c, id)
	if err != nil {
		c.logger.Error("Failed to fetch "+lane.label+" definition",
			slog.String(lane.idAttr, id),
			slog.Any("error", err),
		)
		fail()
		return
	}

	yamlData, err := c.apiUtilsService.ExtractYAMLFromZip(zipData)
	if err != nil {
		c.logger.Error("Failed to extract YAML from "+lane.label+" ZIP",
			slog.String(lane.idAttr, id),
			slog.Any("error", err),
		)
		fail()
		return
	}

	// Ensure any {{ secret "handle" }} references (a Model target's credential)
	// are in local storage before rendering.
	c.syncSecretRefsFromYAML(yamlData, correlationID)

	deployedAt := performedAt.Truncate(time.Millisecond)
	if deployedAt.IsZero() {
		deployedAt = time.Now().Truncate(time.Millisecond)
	}
	result, err := lane.createFromYAML(c, yamlData, localID, deploymentID, &deployedAt, correlationID)
	if err != nil {
		// Validation failures — among them a Model naming an endpoint or provider
		// not yet on the gateway — are acked failed like any other deploy failure.
		c.logger.Error("Failed to create "+lane.label+" from YAML",
			slog.String(lane.idAttr, id),
			slog.Any("error", err),
		)
		// The ack carries the validation errors, which name the endpoint, target and provider, so the control
		// plane can say what to fix without the gateway's log.
		failWithMessage(lane.failureCode(err), err.Error())
		return
	}

	if result.IsStale {
		c.logger.Debug("Skipped stale "+lane.label+" deploy event (newer version exists in DB)",
			slog.String(lane.idAttr, id),
			slog.String("deployment_id", deploymentID),
		)
		return
	}

	c.sendDeploymentAck(deploymentID, id, lane.ackType, "deploy", "success", performedAt, "")

	c.logger.Info("Successfully processed "+lane.label+" deployment event",
		slog.String(lane.idAttr, id),
		slog.String("correlation_id", correlationID),
	)
}

func (c *Client) undeployModelKind(lane modelLane, id, deploymentID string, performedAt time.Time, correlationID string) {
	if id == "" {
		c.logger.Error(lane.label + " ID is empty in " + lane.label + " undeployment event")
		return
	}

	c.logger.Info("Processing "+lane.label+" undeployment",
		slog.String(lane.idAttr, id),
		slog.String("deployment_id", deploymentID),
		slog.String("correlation_id", correlationID),
	)

	cfg, err := c.findAPIConfig(id)
	if err != nil {
		if storage.IsNotFoundError(err) {
			c.logger.Warn(lane.label+" configuration not found for undeployment",
				slog.String(lane.idAttr, id),
			)
			// Still ack success - it is already gone
			c.sendDeploymentAck(deploymentID, id, lane.ackType, "undeploy", "success", performedAt, "")
			return
		}
		c.logger.Error("Failed to fetch "+lane.label+" configuration for undeployment",
			slog.String(lane.idAttr, id),
			slog.Any("error", err),
		)
		c.sendDeploymentAck(deploymentID, id, lane.ackType, "undeploy", "failed", performedAt,
			ackCodeGatewayProcessingError)
		return
	}
	if cfg.Kind != lane.kind {
		c.logger.Error("Refusing "+lane.label+" undeployment for an artifact stored under another kind",
			slog.String(lane.idAttr, id), slog.String("kind", cfg.Kind))
		c.sendDeploymentAck(deploymentID, id, lane.ackType, "undeploy", "failed", performedAt,
			ackCodeGatewayProcessingError)
		return
	}

	// Only process undeploy if the event's DeploymentID matches the current one.
	if cfg.DeploymentID != "" && deploymentID != "" && cfg.DeploymentID != deploymentID {
		c.logger.Warn("Ignoring stale "+lane.label+" undeploy event: deployment ID mismatch",
			slog.String(lane.idAttr, id),
			slog.String("event_deployment_id", deploymentID),
			slog.String("current_deployment_id", cfg.DeploymentID),
		)
		c.sendDeploymentAck(deploymentID, id, lane.ackType, "undeploy", "failed", performedAt,
			ackCodeDeploymentIDMismatch)
		return
	}

	// Soft undeploy: set desired_state to undeployed (preserve config and keys).
	undeployedAt := performedAt.Truncate(time.Millisecond)
	if undeployedAt.IsZero() {
		undeployedAt = time.Now().Truncate(time.Millisecond)
	}
	cfg.DesiredState = models.StateUndeployed
	if deploymentID != "" {
		cfg.DeploymentID = deploymentID
	}
	cfg.DeployedAt = &undeployedAt
	cfg.UpdatedAt = time.Now()

	// Timestamp-guarded upsert: only writes if deployed_at is newer than what's in DB.
	affected, err := c.db.UpsertConfig(cfg)
	if err != nil {
		c.logger.Error("Failed to upsert config for "+lane.label+" undeployment",
			slog.String(lane.idAttr, id),
			slog.Any("error", err),
		)
		c.sendDeploymentAck(deploymentID, id, lane.ackType, "undeploy", "failed", performedAt,
			ackCodeGatewayProcessingError)
		return
	}
	if !affected {
		c.logger.Debug("Skipped stale "+lane.label+" undeploy event (newer version exists in DB)",
			slog.String(lane.idAttr, id),
			slog.String("deployment_id", deploymentID),
		)
		return
	}

	evt := eventhub.Event{
		EventType: lane.eventType,
		Action:    "UPDATE",
		EntityID:  cfg.UUID,
		EventID:   correlationID,
	}
	if err := c.eventHub.PublishEvent(c.gatewayID, evt); err != nil {
		c.logger.Error("Failed to publish "+lane.label+" undeployment event", slog.Any("error", err))
	}

	c.sendDeploymentAck(deploymentID, id, lane.ackType, "undeploy", "success", performedAt, "")

	c.logger.Info("Successfully processed "+lane.label+" undeployment event",
		slog.String(lane.idAttr, id),
		slog.String("correlation_id", correlationID),
	)
}

func (c *Client) deleteModelKind(lane modelLane, id, correlationID string) {
	if id == "" {
		c.logger.Error(lane.label + " ID is empty in " + lane.label + " deletion event")
		return
	}

	if c.llmDeploymentService == nil {
		c.logger.Error("LLM deployment service not available",
			slog.String(lane.idAttr, id),
			slog.String("correlation_id", correlationID),
		)
		return
	}

	cfg, err := c.findAPIConfig(id)
	if err != nil {
		if storage.IsNotFoundError(err) {
			c.logger.Info(lane.label+" configuration not found, cleaning up orphaned API keys",
				slog.String(lane.idAttr, id),
				slog.String("correlation_id", correlationID),
			)
			if dbErr := c.db.RemoveAPIKeysAPI(id); dbErr != nil {
				c.logger.Warn("Failed to remove orphaned API keys for "+lane.label,
					slog.String(lane.idAttr, id),
					slog.Any("error", dbErr),
				)
			}
			// Publish DELETE so every replica drops anything it still holds.
			evt := eventhub.Event{
				EventType: lane.eventType,
				Action:    "DELETE",
				EntityID:  id,
				EventID:   correlationID,
			}
			if pubErr := c.eventHub.PublishEvent(c.gatewayID, evt); pubErr != nil {
				c.logger.Error("Failed to publish orphan cleanup event for "+lane.label, slog.Any("error", pubErr))
			}
			return
		}
		c.logger.Error("Failed to fetch "+lane.label+" configuration for deletion, aborting",
			slog.String(lane.idAttr, id),
			slog.String("correlation_id", correlationID),
			slog.Any("error", err),
		)
		return
	}

	// Delete is addressed by handle within the kind, so a row of another kind
	// sharing this id must stop here.
	if cfg.Kind != lane.kind {
		c.logger.Warn("Ignoring "+lane.label+" deletion event for an artifact of another kind",
			slog.String(lane.idAttr, id),
			slog.String("kind", cfg.Kind),
			slog.String("correlation_id", correlationID),
		)
		return
	}

	// The delete removes the row and its API keys in one transaction, then
	// publishes the DELETE event every replica applies.
	if _, err := lane.delete(c, cfg.Handle, correlationID); err != nil {
		c.logger.Error("Failed to delete "+lane.label+" configuration",
			slog.String(lane.idAttr, id),
			slog.Any("error", err),
		)
		return
	}

	c.logger.Info("Successfully processed "+lane.label+" deletion event",
		slog.String(lane.idAttr, id),
		slog.String("correlation_id", correlationID),
	)
}
