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

package embeddings

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wso2/api-platform/sdk/core/utils"
)

// countingTransport counts requests that go through it, standing in for the engine's clients.
type countingTransport struct{ n atomic.Int32 }

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return http.DefaultTransport.RoundTrip(r)
}

// installEngine stands in for an engine with apply_to_all_policies on. With
// on=false it installs only the shared client, as an engine with it off does.
func installEngine(t *testing.T, on bool) (*countingTransport, *time.Duration) {
	t.Helper()
	tr := &countingTransport{}
	var timeout time.Duration
	utils.SetSharedHTTPClient(&http.Client{Transport: tr}) // follows redirects, as the shared client does
	if on {
		utils.SetHTTPClientFactory(func(o utils.HTTPClientOverrides) (*http.Client, error) {
			timeout = o.Timeout
			return &http.Client{Transport: tr, Timeout: o.Timeout}, nil
		})
	}
	t.Cleanup(func() {
		utils.SetSharedHTTPClient(nil)
		utils.SetHTTPClientFactory(nil)
	})
	return tr, &timeout
}

var (
	_ ContextEmbeddingProvider = (*OpenAIEmbeddingProvider)(nil)
	_ ContextEmbeddingProvider = (*MistralEmbeddingProvider)(nil)
	_ ContextEmbeddingProvider = (*AzureOpenAIEmbeddingProvider)(nil)
)

func providers(endpoint string) map[string]EmbeddingProvider {
	out := map[string]EmbeddingProvider{}
	for name, p := range map[string]EmbeddingProvider{
		"OPENAI":       &OpenAIEmbeddingProvider{},
		"MISTRAL":      &MistralEmbeddingProvider{},
		"AZURE_OPENAI": &AzureOpenAIEmbeddingProvider{},
	} {
		if err := p.Init(EmbeddingProviderConfig{
			EmbeddingProvider: name, EmbeddingEndpoint: endpoint, EmbeddingModel: "m",
			AuthHeaderName: "Authorization", APIKey: "k", TimeOut: "5",
		}); err != nil {
			panic(err)
		}
		out[name] = p
	}
	return out
}

// With the setting off, a provider sends with its own client and ignores the
// context, exactly as before.
func TestProvidersKeepTheirOwnClientByDefault(t *testing.T) {
	tr, _ := installEngine(t, false)
	srv := newAzureServer(t) // answers {"data":[{"embedding":[...]}]}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, p := range providers(srv.URL) {
		if _, err := GetEmbedding(ctx, p, "x"); err != nil {
			t.Fatalf("%s GetEmbedding: %v", name, err)
		}
		if _, err := GetEmbeddings(ctx, p, []string{"x"}); err != nil {
			t.Fatalf("%s GetEmbeddings: %v", name, err)
		}
	}
	if n := tr.n.Load(); n != 0 {
		t.Fatalf("%d requests went through the engine's client, want none", n)
	}
	if n := srv.hits.Load(); n != 6 {
		t.Fatalf("server hits = %d, want 6", n)
	}
}

func TestProvidersUseTheEngineClientWhenApplied(t *testing.T) {
	tr, timeout := installEngine(t, true)
	srv := newAzureServer(t)
	for name, p := range providers(srv.URL) {
		before := tr.n.Load()
		if _, err := GetEmbedding(context.Background(), p, "x"); err != nil {
			t.Fatalf("%s GetEmbedding: %v", name, err)
		}
		if _, err := GetEmbeddings(context.Background(), p, []string{"x"}); err != nil {
			t.Fatalf("%s GetEmbeddings: %v", name, err)
		}
		if got := tr.n.Load() - before; got != 2 {
			t.Fatalf("%s sent %d requests through the engine's client, want 2", name, got)
		}
	}
	if *timeout != 5*time.Second {
		t.Fatalf("engine client built with timeout %v, want the provider's 5s", *timeout)
	}
}

func TestProvidersHonourTheContextWhenApplied(t *testing.T) {
	installEngine(t, true)
	srv := newAzureServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, p := range providers(srv.URL) {
		if _, err := GetEmbedding(ctx, p, "x"); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s err = %v, want context.Canceled", name, err)
		}
		if _, err := GetEmbeddings(ctx, p, []string{"x"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s err = %v, want context.Canceled", name, err)
		}
	}
	if n := srv.hits.Load(); n != 0 {
		t.Fatalf("server hits = %d, want none for a cancelled context", n)
	}
}

// Each provider keeps its redirect handling on the engine's client: Azure
// refuses redirects, as its own client always did; OpenAI and Mistral follow.
func TestProvidersKeepTheirRedirectHandlingWhenApplied(t *testing.T) {
	installEngine(t, true)
	elsewhere := newAzureServer(t)
	listed := redirectingAzureServer(t, elsewhere.URL)
	for name, p := range providers(listed.URL) {
		_, err := p.GetEmbedding("x")
		if follows := name != "AZURE_OPENAI"; (err == nil) != follows {
			t.Fatalf("%s: err = %v, want following=%v", name, err, follows)
		}
	}
	if n := elsewhere.hits.Load(); n != 2 {
		t.Fatalf("the redirect target was hit %d times, want 2 (OpenAI and Mistral)", n)
	}
}

// legacyProvider implements only EmbeddingProvider, as a provider written before
// ContextEmbeddingProvider does.
type legacyProvider struct{ EmbeddingProvider }

func (legacyProvider) GetEmbedding(string) ([]float32, error)      { return []float32{1}, nil }
func (legacyProvider) GetEmbeddings([]string) ([][]float32, error) { return [][]float32{{1}}, nil }

func TestGetEmbeddingFallsBackForAProviderWithoutContext(t *testing.T) {
	if v, err := GetEmbedding(context.Background(), legacyProvider{}, "x"); err != nil || len(v) != 1 {
		t.Fatalf("GetEmbedding = %v, %v", v, err)
	}
	if v, err := GetEmbeddings(context.Background(), legacyProvider{}, []string{"x"}); err != nil || len(v) != 1 {
		t.Fatalf("GetEmbeddings = %v, %v", v, err)
	}
}
