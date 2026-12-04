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
	"fmt"
	"strings"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/clientca"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// WarningCodeProxyProviderNeedsTransformer is raised for a proxy provider whose wire format
// differs from the one clients speak, with no transformer to bridge the two.
const WarningCodeProxyProviderNeedsTransformer = "PROXY_PROVIDER_NEEDS_TRANSFORMER"

// ResolveProxyTransformerWarnings reports every attached provider that will be sent a request in
// a wire format it does not speak.
//
// WHAT MAKES THIS CHECKABLE, where the same mistake on an LlmProvider is not. A proxy DECLARES
// each vendor: every attachment names an LlmProvider, and that provider carries a `template`
// naming its wire format. So two values the controller already holds can be compared. On an
// LlmProvider the fallback is an upstreamDefinition carrying only a URL, and no amount of
// validation can tell a second OpenAI region from Anthropic.
//
// The baseline is the proxy's INBOUND template, not the primary's. `inboundTemplate` describes
// the format clients send and is a property of the proxy; it falls back to the primary provider's
// own template only when the proxy declares none. Comparing against the primary instead would
// exempt the primary from ever needing a transformer, which is wrong for a proxy that declares an
// inbound interface none of its providers speak.
//
// A WARNING, NOT A REJECTION. The transformer is optional in the schema and always has been, and
// a proxy whose providers all speak one format legitimately carries none. Refusing the deployment
// would also break the FR-006b posture this feature committed to. What was wrong was the silence:
// the request reaches the provider in the wrong shape, the provider answers 4xx, and the
// grading path banks that as a success because a 4xx "is the client's problem" — so the chain
// quietly stops using the fallback while reporting itself healthy.
func (s *LLMDeploymentService) ResolveProxyTransformerWarnings(proxy api.LLMProxyConfiguration) []clientca.Warning {
	attachments, err := models.NormaliseLLMProxyAttachments(proxy.Spec)
	if err != nil || len(attachments) == 0 {
		// A shape this malformed is reported by the shape validator; a second, vaguer warning
		// about templates read off a half-understood shape would only add noise.
		return nil
	}

	templateOf := func(providerID string) string {
		stored, err := s.db.GetConfigByKindAndHandle(
			string(api.LLMProviderConfigurationKindLlmProvider), providerID)
		if err != nil || stored == nil {
			return ""
		}
		cfg, ok := stored.SourceConfiguration.(api.LLMProviderConfiguration)
		if !ok {
			return ""
		}
		return strings.TrimSpace(cfg.Spec.Template)
	}

	// The format clients speak. Declared on the proxy, else inherited from the primary.
	inbound := ""
	if proxy.Spec.InboundTemplate != nil {
		inbound = strings.TrimSpace(*proxy.Spec.InboundTemplate)
	}
	if inbound == "" {
		inbound = templateOf(attachments[0].Id)
	}
	if inbound == "" {
		// Nothing to compare against: the primary could not be resolved, which the
		// deployment path reports as an error of its own.
		return nil
	}

	var warnings []clientca.Warning
	for _, attachment := range attachments {
		if attachment.Transformer != nil {
			continue
		}
		template := templateOf(attachment.Id)
		if template == "" || template == inbound {
			// Unresolvable providers are someone else's error, and a provider already
			// speaking the inbound format needs no translation — the ordinary case.
			continue
		}
		field := fmt.Sprintf("spec.providers[%d].transformer", attachment.SourceIndex)
		if proxy.Spec.Providers == nil {
			field = fmt.Sprintf("spec.additionalProviders[%d].transformer", attachment.SourceIndex-1)
		}
		warnings = append(warnings, clientca.Warning{
			Code:  WarningCodeProxyProviderNeedsTransformer,
			Field: field,
			Message: fmt.Sprintf("Provider %q speaks the %q format but this proxy receives %q, and "+
				"no transformer is configured for it. Requests routed here — including failover "+
				"attempts — arrive in the wrong wire format and are rejected by the provider. "+
				"That rejection is not counted as a target failure, so the provider is never "+
				"suspended and the chain keeps selecting it. Add a transformer for this provider.",
				attachment.EffectiveName(), template, inbound),
		})
	}
	return warnings
}
