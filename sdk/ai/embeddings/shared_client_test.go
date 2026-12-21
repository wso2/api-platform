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

	"github.com/wso2/api-platform/sdk/core/utils"
)

// countingTransport counts requests that go through it, standing in for the engine's shared client.
type countingTransport struct{ n atomic.Int32 }

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return http.DefaultTransport.RoundTrip(r)
}

func installSharedClient(t *testing.T) *countingTransport {
	t.Helper()
	tr := &countingTransport{}
	utils.SetSharedHTTPClient(&http.Client{Transport: tr}) // follows redirects, as a shared client may
	t.Cleanup(func() { utils.SetSharedHTTPClient(nil) })
	return tr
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

func TestProvidersUseTheSharedClient(t *testing.T) {
	tr := installSharedClient(t)
	srv := newAzureServer(t) // answers {"data":[{"embedding":[...]}]}
	for name, p := range providers(srv.URL) {
		before := tr.n.Load()
		if _, err := GetEmbedding(context.Background(), p, "x"); err != nil {
			t.Fatalf("%s GetEmbeddingWithContext: %v", name, err)
		}
		if _, err := GetEmbeddings(context.Background(), p, []string{"x"}); err != nil {
			t.Fatalf("%s GetEmbeddingsWithContext: %v", name, err)
		}
		if got := tr.n.Load() - before; got != 2 {
			t.Fatalf("%s sent %d requests through the shared client, want 2", name, got)
		}
	}
}

func TestProvidersHonourTheContext(t *testing.T) {
	installSharedClient(t)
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

func TestProvidersRefuseRedirectsOnTheSharedClient(t *testing.T) {
	installSharedClient(t)
	elsewhere := newAzureServer(t)
	listed := redirectingAzureServer(t, elsewhere.URL)
	for name, p := range providers(listed.URL) {
		if _, err := p.GetEmbedding("x"); err == nil {
			t.Fatalf("%s followed a redirect", name)
		}
	}
	if n := elsewhere.hits.Load(); n != 0 {
		t.Fatalf("the redirect target was hit %d times", n)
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
