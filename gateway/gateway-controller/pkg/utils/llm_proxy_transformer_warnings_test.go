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
	"strings"
	"testing"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

// templateStubDB answers only the one lookup these warnings need. The interface is embedded
// rather than implemented, so any OTHER call this code starts making panics loudly in the test
// instead of silently returning a zero value.
type templateStubDB struct {
	storage.Storage
	templates map[string]string // provider id -> template handle
}

func (d templateStubDB) GetConfigByKindAndHandle(kind, handle string) (*models.StoredConfig, error) {
	template, ok := d.templates[handle]
	if !ok {
		return nil, nil
	}
	return &models.StoredConfig{
		SourceConfiguration: api.LLMProviderConfiguration{
			Spec: api.LLMProviderConfigData{Template: template},
		},
	}, nil
}

func proxyWith(inbound string, entries ...api.LLMProxyProviderEntry) api.LLMProxyConfiguration {
	spec := api.LLMProxyConfigData{Providers: &entries}
	if inbound != "" {
		spec.InboundTemplate = &inbound
	}
	return api.LLMProxyConfiguration{Spec: spec}
}

func providerEntry(id string, primary bool, transformer *api.LLMProxyTransformer) api.LLMProxyProviderEntry {
	return api.LLMProxyProviderEntry{Id: id, IsPrimary: primary, Transformer: transformer}
}

func warnService(templates map[string]string) *LLMDeploymentService {
	return &LLMDeploymentService{db: templateStubDB{templates: templates}}
}

// The case this exists for: a declared cross-vendor provider with nothing to translate for it.
func TestResolveProxyTransformerWarnings_ReportsCrossVendorWithoutTransformer(t *testing.T) {
	svc := warnService(map[string]string{"openai-prod": "openai", "anthropic-prod": "anthropic"})
	proxy := proxyWith("",
		providerEntry("openai-prod", true, nil),
		providerEntry("anthropic-prod", false, nil))

	warnings := svc.ResolveProxyTransformerWarnings(proxy)
	if len(warnings) != 1 {
		t.Fatalf("got %d warnings, want 1: %+v", len(warnings), warnings)
	}
	if warnings[0].Code != WarningCodeProxyProviderNeedsTransformer {
		t.Errorf("code = %q, want %q", warnings[0].Code, WarningCodeProxyProviderNeedsTransformer)
	}
	for _, want := range []string{"anthropic-prod", "anthropic", "openai"} {
		if !strings.Contains(warnings[0].Message, want) {
			t.Errorf("message missing %q: %s", want, warnings[0].Message)
		}
	}
}

// Same wire format everywhere is the ordinary multi-region proxy and needs no transformer.
// Without this, warning on every non-primary provider would pass the test above.
func TestResolveProxyTransformerWarnings_SilentWhenTemplatesMatch(t *testing.T) {
	svc := warnService(map[string]string{"openai-prod": "openai", "openai-eu": "openai"})
	proxy := proxyWith("",
		providerEntry("openai-prod", true, nil),
		providerEntry("openai-eu", false, nil))

	if w := svc.ResolveProxyTransformerWarnings(proxy); len(w) != 0 {
		t.Fatalf("got %d warnings for a same-vendor proxy, want 0: %+v", len(w), w)
	}
}

// A cross-vendor provider that HAS a transformer is correctly configured.
func TestResolveProxyTransformerWarnings_SilentWhenATransformerIsConfigured(t *testing.T) {
	svc := warnService(map[string]string{"openai-prod": "openai", "anthropic-prod": "anthropic"})
	proxy := proxyWith("",
		providerEntry("openai-prod", true, nil),
		providerEntry("anthropic-prod", false,
			&api.LLMProxyTransformer{Type: "openai-anthropic", Version: "v1"}))

	if w := svc.ResolveProxyTransformerWarnings(proxy); len(w) != 0 {
		t.Fatalf("got %d warnings, want 0: a transformer is configured: %+v", len(w), w)
	}
}

// The baseline is the proxy's INBOUND template, not the primary's — so the PRIMARY is warned too
// when it does not speak what clients send. Comparing against the primary instead would exempt it
// permanently, and this is the only test that can tell the two baselines apart.
func TestResolveProxyTransformerWarnings_PrimaryIsWarnedAgainstTheInboundTemplate(t *testing.T) {
	svc := warnService(map[string]string{"anthropic-prod": "anthropic"})
	proxy := proxyWith("openai", providerEntry("anthropic-prod", true, nil))

	warnings := svc.ResolveProxyTransformerWarnings(proxy)
	if len(warnings) != 1 {
		t.Fatalf("got %d warnings, want 1: the primary does not speak the inbound format: %+v",
			len(warnings), warnings)
	}
	if !strings.Contains(warnings[0].Message, "openai") {
		t.Errorf("message does not name the inbound format: %s", warnings[0].Message)
	}
}

// A provider that cannot be resolved is reported as an error by the deployment path itself. A
// second, vaguer warning about a template that was never read would only add noise.
func TestResolveProxyTransformerWarnings_SilentWhenAProviderCannotBeResolved(t *testing.T) {
	svc := warnService(map[string]string{"openai-prod": "openai"})
	proxy := proxyWith("",
		providerEntry("openai-prod", true, nil),
		providerEntry("ghost", false, nil))

	if w := svc.ResolveProxyTransformerWarnings(proxy); len(w) != 0 {
		t.Fatalf("got %d warnings for an unresolvable provider, want 0: %+v", len(w), w)
	}
}
