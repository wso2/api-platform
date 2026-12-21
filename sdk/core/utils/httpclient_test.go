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

package utils

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSharedHTTPClientNilBeforeSet(t *testing.T) {
	t.Cleanup(func() { SetSharedHTTPClient(nil) })

	SetSharedHTTPClient(nil)
	if got := SharedHTTPClient(); got != nil {
		t.Fatalf("expected nil before SetSharedHTTPClient, got %v", got)
	}
}

func TestSetSharedHTTPClientThenRetrieve(t *testing.T) {
	t.Cleanup(func() { SetSharedHTTPClient(nil) })

	client := &http.Client{}
	SetSharedHTTPClient(client)

	if got := SharedHTTPClient(); got != client {
		t.Fatalf("expected SharedHTTPClient to return the installed client, got %v", got)
	}
}

func TestSetSharedHTTPClientOverwritesPrevious(t *testing.T) {
	t.Cleanup(func() { SetSharedHTTPClient(nil) })

	first := &http.Client{}
	second := &http.Client{}

	SetSharedHTTPClient(first)
	SetSharedHTTPClient(second)

	if got := SharedHTTPClient(); got != second {
		t.Fatalf("expected the most recently installed client, got %v want %v", got, second)
	}
}

func TestSharedHTTPClientConcurrentAccess(t *testing.T) {
	t.Cleanup(func() { SetSharedHTTPClient(nil) })

	client := &http.Client{}
	SetSharedHTTPClient(client)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := SharedHTTPClient(); got != client {
				t.Errorf("expected consistent client under concurrent reads, got %v", got)
			}
		}()
	}
	wg.Wait()
}

func resetHTTPClients(t *testing.T) {
	t.Helper()
	SetSharedHTTPClient(nil)
	SetHTTPClientFactory(nil)
	t.Cleanup(func() {
		SetSharedHTTPClient(nil)
		SetHTTPClientFactory(nil)
	})
}

func TestHTTPClientForZeroOverridesReturnsShared(t *testing.T) {
	resetHTTPClients(t)
	shared := &http.Client{}
	SetSharedHTTPClient(shared)
	SetHTTPClientFactory(func(HTTPClientOverrides) (*http.Client, error) {
		t.Fatal("factory must not be used without overrides")
		return nil, nil
	})

	got, err := HTTPClientFor(HTTPClientOverrides{})
	if err != nil || got != shared {
		t.Fatalf("got %v, %v; want the shared client", got, err)
	}
}

func TestHTTPClientForUsesFactoryAndCaches(t *testing.T) {
	resetHTTPClients(t)
	SetSharedHTTPClient(&http.Client{})
	var calls []HTTPClientOverrides
	SetHTTPClientFactory(func(o HTTPClientOverrides) (*http.Client, error) {
		calls = append(calls, o)
		return &http.Client{}, nil
	})

	o := HTTPClientOverrides{ProxyURL: "http://proxy:3128", MaxConnsPerHost: 4}
	first, err := HTTPClientFor(o)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := HTTPClientFor(o)
	other, _ := HTTPClientFor(HTTPClientOverrides{MaxConnsPerHost: 8})

	if first != second {
		t.Fatal("same overrides must return the same cached client")
	}
	if first == other {
		t.Fatal("different overrides must return different clients")
	}
	if len(calls) != 2 || calls[0].ProxyURL != "http://proxy:3128" || calls[0].MaxConnsPerHost != 4 {
		t.Fatalf("factory calls = %+v", calls)
	}
}

func TestHTTPClientForFallbackWithoutEngine(t *testing.T) {
	resetHTTPClients(t)

	c, err := HTTPClientFor(HTTPClientOverrides{})
	if err != nil || c == nil || c == http.DefaultClient {
		t.Fatalf("got %v, %v; want a bounded fallback client", c, err)
	}
	if c.Timeout == 0 {
		t.Fatal("fallback client must have an overall timeout")
	}
	tr := c.Transport.(*http.Transport)
	if tr.Proxy != nil {
		t.Fatal("fallback must not honour environment proxies")
	}
}

func TestHTTPClientForFallbackDoesNotFollowRedirects(t *testing.T) {
	resetHTTPClients(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/", http.StatusFound)
	}))
	defer srv.Close()

	c, _ := HTTPClientFor(HTTPClientOverrides{})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want the redirect itself", resp.StatusCode)
	}
}

func TestHTTPClientForFallbackHonoursCA(t *testing.T) {
	resetHTTPClients(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})

	withCA, err := HTTPClientFor(HTTPClientOverrides{CACertPEM: caPEM})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := withCA.Get(srv.URL)
	if err != nil {
		t.Fatalf("call with the server's CA failed: %v", err)
	}
	resp.Body.Close()

	// Positive control for the negative case: without the CA the same call fails.
	plain, _ := HTTPClientFor(HTTPClientOverrides{MaxConnsPerHost: 1})
	if _, err := plain.Get(srv.URL); err == nil {
		t.Fatal("call without the CA must fail verification")
	}

	skip, _ := HTTPClientFor(HTTPClientOverrides{InsecureSkipVerify: true})
	resp, err = skip.Get(srv.URL)
	if err != nil {
		t.Fatalf("skip-verify call failed: %v", err)
	}
	resp.Body.Close()
}

func TestHTTPClientForFallbackHonoursProxy(t *testing.T) {
	resetHTTPClients(t)
	var proxied string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied = r.URL.String()
	}))
	defer proxy.Close()

	c, err := HTTPClientFor(HTTPClientOverrides{ProxyURL: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Get("http://backend.example/token")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if proxied != "http://backend.example/token" {
		t.Fatalf("proxy saw %q", proxied)
	}
}

func TestHTTPClientForRejectsBadOverrides(t *testing.T) {
	resetHTTPClients(t)
	if _, err := HTTPClientFor(HTTPClientOverrides{CACertPEM: []byte("not a cert")}); err == nil {
		t.Fatal("want an error for a CA without PEM certificates")
	}
	_, err := HTTPClientFor(HTTPClientOverrides{ProxyURL: "ftp://user:secret@proxy"})
	if err == nil {
		t.Fatal("want an error for a non-http proxy URL")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("error leaks proxy credentials: %v", err)
	}
}

func TestHTTPClientForNoRedirectsSharesTheTransport(t *testing.T) {
	resetHTTPClients(t)
	shared := &http.Client{Transport: &http.Transport{}}
	SetSharedHTTPClient(shared)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/next", http.StatusFound)
		}
	}))
	defer srv.Close()

	c, err := HTTPClientFor(HTTPClientOverrides{NoRedirects: true})
	if err != nil {
		t.Fatal(err)
	}
	if c == shared || c.Transport != shared.Transport {
		t.Fatal("want a copy of the shared client with the same transport")
	}
	if shared.CheckRedirect != nil {
		t.Fatal("the shared client itself must not change")
	}
	for client, want := range map[*http.Client]int{c: http.StatusFound, shared: http.StatusOK} {
		resp, err := client.Get(srv.URL + "/start")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("status = %d, want %d", resp.StatusCode, want)
		}
	}

	// Installing a new shared client drops the copy made from the old one.
	next := &http.Client{Transport: &http.Transport{}}
	SetSharedHTTPClient(next)
	if c2, _ := HTTPClientFor(HTTPClientOverrides{NoRedirects: true}); c2.Transport != next.Transport {
		t.Fatal("want a copy of the newly installed shared client")
	}
}
