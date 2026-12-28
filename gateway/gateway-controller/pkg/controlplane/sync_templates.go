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
	"errors"
	"log/slog"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// ensureLLMProviderTemplateFromYAML refreshes the template an LLM provider YAML references before a full sync applies
// the provider. refreshed, when not nil, holds the handles already refreshed in this batch so each is fetched once.
func (c *Client) ensureLLMProviderTemplateFromYAML(yamlData []byte, correlationID string, refreshed map[string]struct{}) {
	if c.apiUtilsService == nil || c.llmDeploymentService == nil {
		return
	}

	handle := llmProviderTemplateHandle(yamlData)
	if handle == "" {
		return
	}
	if refreshed != nil {
		if _, done := refreshed[handle]; done {
			return
		}
		refreshed[handle] = struct{}{}
	}

	c.refreshLLMProviderTemplate(handle, correlationID)
}

// refreshLLMProviderTemplate fetches the template with this handle from the control plane and applies it, unless the
// gateway holds a template of that handle from another origin
func (c *Client) refreshLLMProviderTemplate(handle, correlationID string) {
	if c.apiUtilsService == nil || c.llmDeploymentService == nil {
		return
	}
	unlock := c.lockTemplateRefresh(handle)
	defer unlock()

	existing, err := c.llmDeploymentService.GetLLMProviderTemplateByHandle(handle)
	if err != nil && !storage.IsNotFoundError(err) {
		c.logger.Warn("Failed to look up the LLM provider template referenced by a provider",
			slog.String("template_handle", handle),
			slog.String("correlation_id", correlationID),
			slog.Any("error", err),
		)
		return
	}
	held := err == nil
	if held && !existing.IsFromControlPlane() {
		return
	}

	templateYAML, err := c.apiUtilsService.FetchLLMProviderTemplateDefinition(handle)
	if err != nil {
		switch {
		case errors.Is(err, utils.ErrControlPlaneNotFound) && held:
			c.logger.Warn("The control plane no longer has this LLM provider template; keeping the copy the gateway holds",
				slog.String("template_handle", handle),
				slog.String("correlation_id", correlationID),
			)
		case errors.Is(err, utils.ErrControlPlaneNotFound):
			c.logger.Warn("The control plane has no LLM provider template for this handle",
				slog.String("template_handle", handle),
				slog.String("correlation_id", correlationID),
			)
		default:
			c.logger.Error("Failed to fetch LLM provider template from the control plane",
				slog.String("template_handle", handle),
				slog.String("correlation_id", correlationID),
				slog.Bool("keeping_held_copy", held),
				slog.Any("error", err),
			)
		}
		return
	}

	// Make any {{ secret "handle" }} references in the template available
	// locally before it is rendered and validated, exactly as the provider's
	// own YAML is handled: secrets created since the last sync are not cached.
	c.syncSecretRefsFromYAML(templateYAML, correlationID)

	// The template gets its own event ID: the event hub drops a second event
	// with an ID it has already seen for this gateway, and the provider's own
	// event carries correlationID.
	templateEventID, err := utils.GenerateUUID()
	if err != nil {
		c.logger.Error("Failed to generate an event ID for the fetched LLM provider template",
			slog.String("template_handle", handle),
			slog.String("correlation_id", correlationID),
			slog.Any("error", err),
		)
		return
	}

	stored, result, err := c.llmDeploymentService.ApplyControlPlaneLLMProviderTemplate(utils.LLMTemplateParams{
		Spec:          templateYAML,
		ContentType:   "application/yaml",
		CorrelationID: templateEventID,
		Logger:        c.logger,
	})
	if err != nil {
		if storage.IsConflictError(err) {
			// Another deploy saved the same template between the lookup and here.
			c.logger.Debug("LLM provider template was saved concurrently",
				slog.String("template_handle", handle),
				slog.String("correlation_id", correlationID),
			)
			return
		}
		c.logger.Error("Failed to save LLM provider template fetched from the control plane",
			slog.String("template_handle", handle),
			slog.String("correlation_id", correlationID),
			slog.Bool("keeping_held_copy", held),
			slog.Any("error", err),
		)
		return
	}

	switch result {
	case utils.ControlPlaneTemplateCreated, utils.ControlPlaneTemplateUpdated:
		c.logger.Info("Applied LLM provider template fetched from the control plane",
			slog.String("template_handle", handle),
			slog.String("template_id", stored.UUID),
			slog.String("result", string(result)),
			slog.String("correlation_id", correlationID),
			slog.String("template_event_id", templateEventID),
		)
		if result == utils.ControlPlaneTemplateUpdated {
			c.reapplyLLMArtifactsUsingTemplate(handle, correlationID)
		}
	case utils.ControlPlaneTemplateUnchanged:
		if _, pending := c.pendingTemplateReapply.Load(handle); !pending {
			c.logger.Debug("LLM provider template from the control plane needed no change",
				slog.String("template_handle", handle),
				slog.String("result", string(result)),
				slog.String("correlation_id", correlationID),
			)
			return
		}
		c.logger.Info("Retrying the re-apply of LLM artifacts built from an unchanged template",
			slog.String("template_handle", handle),
			slog.String("correlation_id", correlationID),
		)
		c.reapplyLLMArtifactsUsingTemplate(handle, correlationID)
	default:
		c.logger.Debug("LLM provider template from the control plane needed no change",
			slog.String("template_handle", handle),
			slog.String("result", string(result)),
			slog.String("correlation_id", correlationID),
		)
	}
}

// llmProviderTemplateHandle returns the spec.template an LLM provider YAML
// references, or "" when it names none or does not parse.
func llmProviderTemplateHandle(yamlData []byte) string {
	var provider struct {
		Spec struct {
			Template string `yaml:"template"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal(yamlData, &provider); err != nil {
		return ""
	}
	return strings.TrimSpace(provider.Spec.Template)
}

// lockTemplateRefresh takes the refresh lock of one template handle and returns its unlock.
func (c *Client) lockTemplateRefresh(handle string) func() {
	lock, _ := c.templateRefreshLocks.LoadOrStore(handle, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// reapplyLLMArtifactsUsingTemplate re-applies the LLM providers and proxies built from a template that just changed.
// When that fails the handle stays pending, so the next delivery of the template retries it; re-applying an artifact
// again is harmless, so a retry re-applies all of them.
func (c *Client) reapplyLLMArtifactsUsingTemplate(handle, correlationID string) {
	reapplied, err := c.llmDeploymentService.ReapplyLLMArtifactsUsingTemplate(handle, correlationID, c.logger)
	if err != nil {
		c.pendingTemplateReapply.Store(handle, struct{}{})
		c.logger.Error("Failed to re-apply the LLM artifacts built from a changed template; the next delivery of the template retries",
			slog.String("template_handle", handle),
			slog.String("correlation_id", correlationID),
			slog.Int("reapplied", reapplied),
			slog.Any("error", err),
		)
		return
	}
	c.pendingTemplateReapply.Delete(handle)
	if reapplied > 0 {
		c.logger.Info("Re-applied the LLM artifacts built from a changed template",
			slog.String("template_handle", handle),
			slog.Int("reapplied", reapplied),
			slog.String("correlation_id", correlationID),
		)
	}
}

// isTemplateFromControlPlane reports whether cfg is an LLM provider template the gateway fetched from the control
// plane. Its tracking row is gateway-origin like every template's, so the connect/reconnect push must skip it, or the
// control plane would be sent its own template back.
func isTemplateFromControlPlane(cfg *models.StoredConfig) bool {
	if cfg == nil || cfg.Kind != models.KindLlmProviderTemplate {
		return false
	}
	tmpl, ok := cfg.Configuration.(api.LLMProviderTemplate)
	if !ok {
		return false
	}
	return (&models.StoredLLMProviderTemplate{Configuration: tmpl}).IsFromControlPlane()
}
