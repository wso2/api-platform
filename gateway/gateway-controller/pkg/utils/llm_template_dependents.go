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

package utils

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/wso2/api-platform/common/eventhub"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
)

// LLMArtifactsUsingTemplate returns the LLM providers and proxies whose derived configuration is built from the
// template with this handle: providers that name it as spec.template, and proxies that declare it as their inbound
// template or, declaring none, whose primary provider uses it. A reference written as a template expression
// ({{ env "..." }}, {{ secret "..." }}) is matched on the value a deploy renders it to; when one cannot be rendered
// the dependents are unknown and an error is returned. The stored sources are not changed.
func (s *LLMDeploymentService) LLMArtifactsUsingTemplate(handle string) ([]*models.StoredConfig, error) {
	dependents, unresolved, err := s.llmArtifactsUsingTemplate(handle)
	if err != nil {
		return nil, err
	}
	if len(unresolved) > 0 {
		return nil, errors.Join(unresolved...)
	}
	return dependents, nil
}

// llmArtifactsUsingTemplate is LLMArtifactsUsingTemplate that also returns the artifacts it found and, separately,
// one error for each artifact whose reference could not be rendered, so a caller can act on the known matches.
func (s *LLMDeploymentService) llmArtifactsUsingTemplate(handle string) ([]*models.StoredConfig, []error, error) {
	handle = strings.TrimSpace(handle)
	if handle == "" {
		return nil, nil, nil
	}

	providers, err := s.db.GetAllConfigsByKind(string(api.LLMProviderConfigurationKindLlmProvider))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to list LLM providers: %w", err)
	}
	var (
		dependents []*models.StoredConfig
		unresolved []error
	)
	providerHandles := map[string]struct{}{}
	unresolvedProviders := map[string]struct{}{}
	for _, cfg := range providers {
		provider, ok := cfg.SourceConfiguration.(api.LLMProviderConfiguration)
		if !ok {
			continue
		}
		template, err := s.renderTemplateReference(provider.Spec.Template)
		if err != nil {
			unresolved = append(unresolved, fmt.Errorf("failed to resolve the template of LLM provider '%s': %w", cfg.Handle, err))
			unresolvedProviders[cfg.Handle] = struct{}{}
			continue
		}
		if template != handle {
			continue
		}
		dependents = append(dependents, cfg)
		providerHandles[cfg.Handle] = struct{}{}
	}

	proxies, err := s.db.GetAllConfigsByKind(string(api.LLMProxyConfigurationKindLlmProxy))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to list LLM proxies: %w", err)
	}
	for _, cfg := range proxies {
		proxy, ok := cfg.SourceConfiguration.(api.LLMProxyConfiguration)
		if !ok {
			continue
		}
		if proxy.Spec.InboundTemplate != nil {
			inbound, err := s.renderTemplateReference(*proxy.Spec.InboundTemplate)
			if err != nil {
				unresolved = append(unresolved, fmt.Errorf("failed to resolve the inbound template of LLM proxy '%s': %w", cfg.Handle, err))
				continue
			}
			if inbound != "" {
				if inbound == handle {
					dependents = append(dependents, cfg)
				}
				continue
			}
		}
		attachments, err := models.NormaliseLLMProxyAttachments(proxy.Spec)
		if err != nil || len(attachments) == 0 {
			continue
		}
		primary, err := s.renderTemplateReference(attachments[0].Id)
		if err != nil {
			unresolved = append(unresolved, fmt.Errorf("failed to resolve the provider of LLM proxy '%s': %w", cfg.Handle, err))
			continue
		}
		if _, unknown := unresolvedProviders[primary]; unknown {
			unresolved = append(unresolved, fmt.Errorf("the template of LLM proxy '%s' is unknown: its provider '%s' could not be resolved", cfg.Handle, primary))
			continue
		}
		if _, uses := providerHandles[primary]; uses {
			dependents = append(dependents, cfg)
		}
	}
	return dependents, unresolved, nil
}

// renderTemplateReference resolves a reference field of an LLM provider or proxy source the way a deploy does, on a
// copy of its value.
func (s *LLMDeploymentService) renderTemplateReference(value string) (string, error) {
	var resolver funcs.SecretResolver
	if s.deploymentService != nil {
		resolver = s.deploymentService.secretResolver
	}
	rendered, err := templateengine.RenderString(value, resolver, nil)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(rendered), nil
}

// ReapplyLLMArtifactsUsingTemplate publishes an UPDATE event for every LLM provider and proxy built from the template
// with this handle, and returns how many the event hub took. It re-applies every artifact it knows uses the template
// even when the reference of another cannot be rendered or another publish fails, and then returns an error, so the
// caller keeps the template pending and retries.
func (s *LLMDeploymentService) ReapplyLLMArtifactsUsingTemplate(handle, correlationID string, logger *slog.Logger) (int, error) {
	if logger == nil {
		logger = slog.Default()
	}
	dependents, unresolved, err := s.llmArtifactsUsingTemplate(handle)
	if err != nil {
		return 0, err
	}
	failures := unresolved
	reapplied := 0
	for _, cfg := range dependents {
		var eventType eventhub.EventType
		switch cfg.Kind {
		case string(api.LLMProviderConfigurationKindLlmProvider):
			eventType = eventhub.EventTypeLLMProvider
		case string(api.LLMProxyConfigurationKindLlmProxy):
			eventType = eventhub.EventTypeLLMProxy
		default:
			continue
		}
		// Each artifact gets its own event ID: the event hub drops a second event with an ID it has already seen.
		eventID, err := GenerateUUID()
		if err != nil {
			failures = append(failures, fmt.Errorf("failed to generate an event ID to re-apply %s %s: %w", cfg.Kind, cfg.Handle, err))
			continue
		}
		if err := s.deploymentService.tryPublishEvent(eventType, "UPDATE", cfg.UUID, eventID, logger); err != nil {
			failures = append(failures, fmt.Errorf("failed to re-apply %s %s: %w", cfg.Kind, cfg.Handle, err))
			continue
		}
		reapplied++
		logger.Info("Re-applying LLM artifact after its template changed",
			slog.String("kind", cfg.Kind),
			slog.String("handle", cfg.Handle),
			slog.String("template_handle", handle),
			slog.String("correlation_id", correlationID),
			slog.String("event_id", eventID),
		)
	}
	return reapplied, errors.Join(failures...)
}
