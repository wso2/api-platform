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
	"errors"
	"log/slog"
	"strings"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// parseLLMProviderTemplateEvent returns the template handle an llmprovidertemplate.* event names, or "" when the
// event does not parse or names none.
func (c *Client) parseLLMProviderTemplateEvent(event map[string]interface{}) (string, string) {
	eventBytes, err := json.Marshal(event)
	if err != nil {
		c.logger.Error("Failed to marshal LLM provider template event for parsing", slog.Any("error", err))
		return "", ""
	}
	var templateEvent LLMProviderTemplateEvent
	if err := json.Unmarshal(eventBytes, &templateEvent); err != nil {
		c.logger.Error("Failed to parse LLM provider template event", slog.Any("error", err))
		return "", ""
	}
	handle := strings.TrimSpace(templateEvent.Payload.TemplateHandle)
	if handle == "" {
		c.logger.Error("Template handle is empty in LLM provider template event",
			slog.String("type", templateEvent.Type),
			slog.String("correlation_id", templateEvent.CorrelationID),
		)
	}
	return handle, templateEvent.CorrelationID
}

// handleLLMProviderTemplateChangedEvent handles llmprovidertemplate.created and .updated: the gateway fetches the
// template from the control plane and applies it, and re-applies the LLM providers and proxies built from it when the
// copy it held changed.
func (c *Client) handleLLMProviderTemplateChangedEvent(event map[string]interface{}) {
	handle, correlationID := c.parseLLMProviderTemplateEvent(event)
	if handle == "" {
		return
	}
	c.refreshLLMProviderTemplate(handle, correlationID)
}

// handleLLMProviderTemplateDeletedEvent handles llmprovidertemplate.deleted: the gateway drops its control-plane copy
// of the template. It keeps the copy while an LLM provider or proxy on the gateway is built from it, since removing it
// would break them, and it never removes a template it holds from another origin.
func (c *Client) handleLLMProviderTemplateDeletedEvent(event map[string]interface{}) {
	handle, correlationID := c.parseLLMProviderTemplateEvent(event)
	if handle == "" || c.llmDeploymentService == nil {
		return
	}

	held, err := c.llmDeploymentService.GetLLMProviderTemplateByHandle(handle)
	if err != nil {
		if storage.IsNotFoundError(err) {
			c.logger.Debug("Deleted LLM provider template is not held by this gateway",
				slog.String("template_handle", handle),
				slog.String("correlation_id", correlationID),
			)
			return
		}
		c.logger.Error("Failed to look up the deleted LLM provider template",
			slog.String("template_handle", handle),
			slog.String("correlation_id", correlationID),
			slog.Any("error", err),
		)
		return
	}
	if !held.IsFromControlPlane() {
		c.logger.Info("Keeping an LLM provider template that did not come from the control plane",
			slog.String("template_handle", handle),
			slog.String("correlation_id", correlationID),
		)
		return
	}

	dependents, err := c.llmDeploymentService.LLMArtifactsUsingTemplate(handle)
	if err != nil {
		c.logger.Error("Failed to check whether the deleted LLM provider template is in use; keeping it",
			slog.String("template_handle", handle),
			slog.String("correlation_id", correlationID),
			slog.Any("error", err),
		)
		return
	}
	if len(dependents) > 0 {
		names := make([]string, 0, len(dependents))
		for _, cfg := range dependents {
			names = append(names, cfg.Kind+"/"+cfg.Handle)
		}
		c.logger.Warn("Keeping a deleted LLM provider template that artifacts on this gateway are built from",
			slog.String("template_handle", handle),
			slog.Any("used_by", names),
			slog.String("correlation_id", correlationID),
		)
		return
	}

	if _, err := c.llmDeploymentService.DeleteControlPlaneLLMProviderTemplate(handle, correlationID, c.logger); err != nil {
		if errors.Is(err, utils.ErrLLMTemplateNotFound) || errors.Is(err, utils.ErrLLMTemplateNotOwned) {
			return
		}
		c.logger.Error("Failed to delete LLM provider template",
			slog.String("template_handle", handle),
			slog.String("correlation_id", correlationID),
			slog.Any("error", err),
		)
		return
	}
	c.logger.Info("Deleted LLM provider template removed from the control plane",
		slog.String("template_handle", handle),
		slog.String("correlation_id", correlationID),
	)
}
