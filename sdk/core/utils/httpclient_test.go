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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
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

func TestPolicyHTTPClientKeepsOwnClientWhenNotApplied(t *testing.T) {
	resetHTTPClients(t)
	own := &http.Client{}
	for _, shared := range []*http.Client{nil, {}} { // an older engine, and one with apply_to_all_policies off
		SetSharedHTTPClient(shared)
		for _, o := range []HTTPClientOverrides{{}, {NoRedirects: true}, {Timeout: time.Second, ProxyURL: "http://p:3128"}} {
			if got, engine := PolicyHTTPClient(own, o); got != own || engine {
				t.Fatalf("overrides %+v: got %p engine=%v; want the policy's own client", o, got, engine)
			}
		}
	}
}

func TestPolicyHTTPClientZeroOverridesReturnsShared(t *testing.T) {
	resetHTTPClients(t)
	shared := &http.Client{}
	SetSharedHTTPClient(shared)
	SetHTTPClientFactory(func(HTTPClientOverrides) (*http.Client, error) {
		t.Fatal("factory must not be used without overrides")
		return nil, nil
	})

	if got, engine := PolicyHTTPClient(&http.Client{}, HTTPClientOverrides{}); got != shared || !engine {
		t.Fatalf("got %p engine=%v; want the shared client", got, engine)
	}
}

func TestPolicyHTTPClientUsesFactoryAndCaches(t *testing.T) {
	resetHTTPClients(t)
	SetSharedHTTPClient(&http.Client{})
	var calls int
	var gotTimeout time.Duration
	SetHTTPClientFactory(func(o HTTPClientOverrides) (*http.Client, error) {
		calls++
		gotTimeout = o.Timeout
		return &http.Client{}, nil
	})

	o := HTTPClientOverrides{ProxyURL: "http://proxy:3128", Timeout: 45 * time.Second}
	first, engine := PolicyHTTPClient(nil, o)
	second, _ := PolicyHTTPClient(nil, o)
	if !engine || first == nil || first != second || calls != 1 {
		t.Fatalf("want one cached engine client from one factory call, got engine=%v calls=%d", engine, calls)
	}
	if gotTimeout != 45*time.Second {
		t.Fatalf("factory got timeout %v, want the policy's 45s", gotTimeout)
	}
	if other, _ := PolicyHTTPClient(nil, HTTPClientOverrides{ProxyURL: "http://proxy:3128", Timeout: time.Second}); other == first || calls != 2 {
		t.Fatal("a different timeout must get its own client")
	}
}

// A parameter the engine cannot apply must not take the call around the
// operator's destination guard on the policy's own client.
func TestPolicyHTTPClientFailsClosedOnFactoryError(t *testing.T) {
	resetHTTPClients(t)
	SetSharedHTTPClient(&http.Client{})
	wantErr := errors.New("invalid proxy URL")
	var calls, hits int
	SetHTTPClientFactory(func(HTTPClientOverrides) (*http.Client, error) {
		calls++
		return nil, wantErr
	})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()

	own := &http.Client{}
	for range 2 {
		c, engine := PolicyHTTPClient(own, HTTPClientOverrides{ProxyURL: "socks5://p:1080"})
		if c == own || !engine {
			t.Fatal("got the policy's own client, which bypasses the engine's settings")
		}
		if _, err := c.Post(srv.URL, "text/plain", strings.NewReader("x")); !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want the factory's error", err)
		}
	}
	if calls != 1 || hits != 0 {
		t.Fatalf("factory calls = %d, server hits = %d; want 1 and 0", calls, hits)
	}
}

func TestPolicyHTTPClientNoRedirectsSharesTheTransport(t *testing.T) {
	resetHTTPClients(t)
	shared := &http.Client{Transport: &http.Transport{}}
	SetSharedHTTPClient(shared)
	SetHTTPClientFactory(func(HTTPClientOverrides) (*http.Client, error) {
		t.Fatal("factory must not be used for NoRedirects alone")
		return nil, nil
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/next", http.StatusFound)
		}
	}))
	defer srv.Close()

	c, engine := PolicyHTTPClient(nil, HTTPClientOverrides{NoRedirects: true})
	if !engine || c == shared || c.Transport != shared.Transport {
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
	if c2, _ := PolicyHTTPClient(nil, HTTPClientOverrides{NoRedirects: true}); c2.Transport != next.Transport {
		t.Fatal("want a copy of the newly installed shared client")
	}
}

func TestParseProxyURLHidesCredentials(t *testing.T) {
	for _, raw := range []string{"socks5://user:secret@p:1080", "http://", "::bad"} {
		_, err := ParseProxyURL(raw)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("%q: err = %v; want an error without the URL", raw, err)
		}
	}
	if _, err := CACertPool([]byte("not a cert")); err == nil {
		t.Fatal("want an error for a CA without certificates")
	}
}
