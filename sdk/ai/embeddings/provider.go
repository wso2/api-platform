/*
 * Copyright (c) 2025-2026, Choreo Labs LLC. (https://choreolabs.com).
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

package embeddings

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/wso2/api-platform/sdk/ai/azureauthentication"
	"github.com/wso2/api-platform/sdk/core/utils"
)

const (
	DefaultRequestTimeout = 30 // DefaultRequestTimeout is the default timeout for requests in seconds (30 seconds)

	// AuthenticationTypeAPIKey authenticates with a key sent in the auth header. It is the default.
	AuthenticationTypeAPIKey = "api-key"

	// DefaultTokenScope is the scope requested for Azure OpenAI access tokens.
	DefaultTokenScope = "https://cognitiveservices.azure.com/.default"
)

// EmbeddingProvider defines the interface for services that provide text embedding
type EmbeddingProvider interface {
	Init(config EmbeddingProviderConfig) error
	GetType() string
	GetEmbedding(input string) ([]float32, error)
	GetEmbeddings(inputs []string) ([][]float32, error)
}

// ContextEmbeddingProvider is an EmbeddingProvider whose calls take a context, so a call is
// cancelled with the request that needs it and traced as its child. The providers in this
// package implement it; call them through GetEmbedding and GetEmbeddings.
type ContextEmbeddingProvider interface {
	EmbeddingProvider
	GetEmbeddingWithContext(ctx context.Context, input string) ([]float32, error)
	GetEmbeddingsWithContext(ctx context.Context, inputs []string) ([][]float32, error)
}

// GetEmbedding embeds input with p, bound to ctx when p is a ContextEmbeddingProvider.
func GetEmbedding(ctx context.Context, p EmbeddingProvider, input string) ([]float32, error) {
	if cp, ok := p.(ContextEmbeddingProvider); ok {
		return cp.GetEmbeddingWithContext(ctx, input)
	}
	return p.GetEmbedding(input)
}

// GetEmbeddings embeds inputs with p, bound to ctx when p is a ContextEmbeddingProvider.
func GetEmbeddings(ctx context.Context, p EmbeddingProvider, inputs []string) ([][]float32, error) {
	if cp, ok := p.(ContextEmbeddingProvider); ok {
		return cp.GetEmbeddingsWithContext(ctx, inputs)
	}
	return p.GetEmbeddings(inputs)
}

// do sends req with the provider's own client, exactly as before, unless the operator applies
// the engine's HTTP client settings to all policies (utils.PolicyHTTPClient). Then it uses the
// engine's client with ctx, keeping the provider's timeout and its redirect handling: a provider
// that refused redirects, because Go keeps custom headers such as api-key on a redirect to another
// host, still refuses them.
func do(ctx context.Context, own *http.Client, noRedirects bool, req *http.Request) (*http.Response, error) {
	client, ctx := clientFor(ctx, own, noRedirects)
	return client.Do(req.WithContext(ctx))
}

// clientFor returns the client for one call and the context to make it with: ctx when the
// engine's client applies, otherwise context.Background(), so a provider's own client
// behaves exactly as before.
func clientFor(ctx context.Context, own *http.Client, noRedirects bool) (*http.Client, context.Context) {
	client, engine := utils.PolicyHTTPClient(own, utils.HTTPClientOverrides{Timeout: own.Timeout, NoRedirects: noRedirects})
	if !engine {
		ctx = context.Background()
	}
	return client, ctx
}

// EmbeddingProviderConfig defines the properties required for initializing an embedding provider
type EmbeddingProviderConfig struct {
	AuthHeaderName    string
	EmbeddingProvider string
	EmbeddingEndpoint string
	APIKey            string
	EmbeddingModel    string
	TimeOut           string

	// AuthenticationType is "api-key" (or empty) to send APIKey in AuthHeaderName, or one of
	// azureauthentication.Types() to send a Microsoft Entra ID token for the gateway's Azure
	// identity. Identity types are supported for AZURE_OPENAI only.
	AuthenticationType string

	// ClientID names a user-assigned identity (an application client ID GUID). Empty means the
	// host's default identity. Used with identity types only.
	ClientID string

	// TokenScope is the token scope. Empty means DefaultTokenScope. Used with identity types only.
	TokenScope string
}

// UsesIdentity reports whether the provider authenticates with an Azure identity token rather than
// an API key.
func (c EmbeddingProviderConfig) UsesIdentity() bool {
	return c.AuthenticationType != "" && c.AuthenticationType != AuthenticationTypeAPIKey
}

// ValidateEmbeddingProviderConfigProps validates the properties of the embedding provider configuration.
func ValidateEmbeddingProviderConfigProps(config EmbeddingProviderConfig) error {
	if config.UsesIdentity() {
		if !slices.Contains(azureauthentication.Types(), config.AuthenticationType) {
			return fmt.Errorf("authentication type %q is not supported: use %q or one of %v",
				config.AuthenticationType, AuthenticationTypeAPIKey, azureauthentication.Types())
		}
		if config.EmbeddingProvider != "AZURE_OPENAI" {
			return fmt.Errorf("%s authentication is only supported for the AZURE_OPENAI embedding provider", config.AuthenticationType)
		}
		id := azureauthentication.Identity{Type: config.AuthenticationType, ClientID: config.ClientID}
		if err := id.Validate(); err != nil {
			return fmt.Errorf("invalid client ID: %w", err)
		}
		if config.TokenScope != "" {
			if err := azureauthentication.ValidateScope(config.TokenScope); err != nil {
				return fmt.Errorf("invalid token scope: %w", err)
			}
		}
	} else {
		if config.AuthHeaderName == "" {
			return fmt.Errorf("missing auth header name in the embedding provider configuration")
		}
		if config.APIKey == "" {
			return fmt.Errorf("missing API key in the embedding provider configuration")
		}
	}
	if config.EmbeddingEndpoint == "" {
		return fmt.Errorf("missing embedding endpoint in the embedding provider configuration")
	}
	if config.EmbeddingProvider != "MISTRAL" && config.EmbeddingProvider != "AZURE_OPENAI" && config.EmbeddingProvider != "OPENAI" {
		return fmt.Errorf("missing/Invalid embedding provider found in the embedding provider configuration")
	}
	if config.EmbeddingModel == "" && config.EmbeddingProvider != "AZURE_OPENAI" {
		return fmt.Errorf("missing embedding model in the embedding provider configuration")
	}
	return nil
}
