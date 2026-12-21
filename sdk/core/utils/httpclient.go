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
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// sharedHTTPClient holds the process-wide outbound *http.Client that
// SharedHTTPClient retrieves. Guarded by sharedHTTPClientMu rather than an
// atomic.Pointer so SetSharedHTTPClient stays a plain, ordinary assignment —
// simplicity over micro-optimization, since this is set exactly once at
// startup and read (never written) from then on.
var (
	sharedHTTPClientMu sync.RWMutex
	sharedHTTPClient   *http.Client
)

// SetSharedHTTPClient installs the process-wide outbound *http.Client that
// SharedHTTPClient returns to every policy. Called exactly once by the
// policy engine at startup (see cmd/policy-engine/main.go), after building
// the client from its [policy_engine.http_client] configuration — mirrors
// the same startup-only contract as registry.PolicyRegistry.SetConfig.
//
// Not intended to be called by policies themselves.
func SetSharedHTTPClient(client *http.Client) {
	sharedHTTPClientMu.Lock()
	sharedHTTPClient = client
	sharedHTTPClientMu.Unlock()
	resetDerivedClients()
}

// SharedHTTPClient retrieves the single, process-wide outbound *http.Client
// built once at policy-engine startup from the [policy_engine.http_client]
// configuration section (pooling, timeouts, TLS, forward-proxy, and
// SSRF-guard settings — see httpkit/httpclient.Config). A policy issuing an
// outbound HTTP call — to a guardrail/moderation backend, an external
// validation service, an LLM provider — should call this to retrieve the
// client to use, instead of building or caching one of its own, so that:
//
//   - every policy gets the same hardened defaults — bounded timeouts,
//     bounded response size, and an optional dial-time SSRF guard — without
//     reimplementing them;
//   - connections are pooled across policies and requests rather than a
//     fresh *http.Transport per policy instance;
//   - the operator has exactly one place (the policy-engine config file) to
//     tune outbound HTTP behavior for every policy at once.
//
// It is safe for concurrent use across goroutines and across policy
// instances. Returns nil if the engine has not installed a client yet (e.g.
// a test calling this before SetSharedHTTPClient, or a policy retrieving it
// too early) — callers must nil-check; falling back to http.DefaultClient is
// NOT an acceptable substitute in production code, since that bypasses the
// configured timeouts/SSRF guard. Treat a nil return as a configuration
// error instead.
func SharedHTTPClient() *http.Client {
	sharedHTTPClientMu.RLock()
	defer sharedHTTPClientMu.RUnlock()
	return sharedHTTPClient
}

// HTTPClientOverrides are the per-policy settings a policy may still need on
// top of the engine's [policy_engine.http_client] configuration: a private CA
// for one backend, skip-verify for one backend, a forward proxy for one
// backend, or a connection cap. The zero value means "no overrides".
type HTTPClientOverrides struct {
	// CACertPEM is one or more PEM CA certificates. When set, the client
	// trusts only these CAs, not the system roots.
	CACertPEM []byte
	// InsecureSkipVerify disables server certificate verification.
	InsecureSkipVerify bool
	// ProxyURL routes requests through this forward proxy. It may carry
	// user:password credentials.
	ProxyURL string
	// MaxConnsPerHost caps connections per host. 0 keeps the engine's value.
	MaxConnsPerHost int
	// NoRedirects returns every 3xx as the response instead of following
	// it, for a call that carries a credential the redirect target must
	// never receive.
	NoRedirects bool
}

// IsZero reports whether o carries no overrides.
func (o HTTPClientOverrides) IsZero() bool {
	return len(o.CACertPEM) == 0 && !o.InsecureSkipVerify && o.ProxyURL == "" && o.MaxConnsPerHost == 0 && !o.NoRedirects
}

// HTTPClientFactory builds a client from the engine's configuration with o
// applied. See SetHTTPClientFactory.
type HTTPClientFactory func(o HTTPClientOverrides) (*http.Client, error)

type overridesKey struct {
	ca       [sha256.Size]byte
	skip     bool
	proxy    string
	maxConns int
	noRedir  bool
}

func keyOf(o HTTPClientOverrides) overridesKey {
	return overridesKey{ca: sha256.Sum256(o.CACertPEM), skip: o.InsecureSkipVerify, proxy: o.ProxyURL, maxConns: o.MaxConnsPerHost, noRedir: o.NoRedirects}
}

var (
	httpClientFactoryMu sync.Mutex
	httpClientFactory   HTTPClientFactory
	// derivedClients caches one client per distinct overrides, so policy
	// instances that share settings share a connection pool. Keys come from
	// deployed policy parameters, never from request data.
	derivedClients = map[overridesKey]*http.Client{}
)

// SetHTTPClientFactory installs the function HTTPClientFor uses to build a
// client with overrides. Called once by the policy engine at startup, next to
// SetSharedHTTPClient, so a derived client keeps the engine's timeouts,
// response cap, destination guard and tracing. Installing a factory drops
// clients cached from an earlier one.
//
// Not intended to be called by policies themselves.
func SetHTTPClientFactory(f HTTPClientFactory) {
	httpClientFactoryMu.Lock()
	httpClientFactory = f
	httpClientFactoryMu.Unlock()
	resetDerivedClients()
}

func resetDerivedClients() {
	httpClientFactoryMu.Lock()
	defer httpClientFactoryMu.Unlock()
	derivedClients = map[overridesKey]*http.Client{}
}

// HTTPClientFor returns the client a policy uses for an outbound call. With
// no overrides it is SharedHTTPClient(). With overrides it is a client the
// engine derives from the same configuration (see SetHTTPClientFactory),
// cached per distinct overrides. NoRedirects is applied on top of whichever
// of these it picks, on a copy that shares its transport.
//
// When the engine has installed neither (a policy built into an engine that
// predates these functions, or a unit test), it returns a bounded fallback
// client that honours the overrides: no proxy from the environment, no
// redirects followed, and dial, TLS handshake and overall timeouts. It never
// returns http.DefaultClient.
//
// Callers still build every request with http.NewRequestWithContext and the
// policy's request context, so the call is cancelled with the request and is
// traced as its child.
func HTTPClientFor(o HTTPClientOverrides) (*http.Client, error) {
	if o.IsZero() {
		if c := SharedHTTPClient(); c != nil {
			return c, nil
		}
	}
	key := keyOf(o)
	httpClientFactoryMu.Lock()
	defer httpClientFactoryMu.Unlock()
	if c, ok := derivedClients[key]; ok {
		return c, nil
	}
	rest := o
	rest.NoRedirects = false
	var (
		c   *http.Client
		err error
	)
	switch {
	case rest.IsZero() && SharedHTTPClient() != nil:
		c = SharedHTTPClient()
	case httpClientFactory != nil:
		c, err = httpClientFactory(rest)
	default:
		c, err = newFallbackHTTPClient(rest)
	}
	if err != nil {
		return nil, err
	}
	if o.NoRedirects {
		noRedirects := *c // same transport: same connection pool, guard and tracing
		noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		c = &noRedirects
	}
	derivedClients[key] = c
	return c, nil
}

// Fallback limits, used only when the engine installed no client.
const (
	fallbackDialTimeout         = 5 * time.Second
	fallbackTLSHandshakeTimeout = 5 * time.Second
	fallbackOverallTimeout      = 30 * time.Second
)

func newFallbackHTTPClient(o HTTPClientOverrides) (*http.Client, error) {
	tlsCfg, err := OverridesTLSConfig(o)
	if err != nil {
		return nil, err
	}
	var proxy func(*http.Request) (*url.URL, error) // nil: never honour environment proxies
	if o.ProxyURL != "" {
		u, err := ParseProxyURL(o.ProxyURL)
		if err != nil {
			return nil, err
		}
		proxy = http.ProxyURL(u)
	}
	dialer := &net.Dialer{Timeout: fallbackDialTimeout}
	return &http.Client{
		Timeout: fallbackOverallTimeout,
		Transport: &http.Transport{
			Proxy:               proxy,
			DialContext:         dialer.DialContext,
			TLSClientConfig:     tlsCfg,
			TLSHandshakeTimeout: fallbackTLSHandshakeTimeout,
			MaxIdleConns:        100,
			MaxConnsPerHost:     o.MaxConnsPerHost,
			IdleConnTimeout:     90 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

// OverridesTLSConfig returns the TLS settings o asks for, or nil when o sets
// neither a CA nor skip-verify.
func OverridesTLSConfig(o HTTPClientOverrides) (*tls.Config, error) {
	if len(o.CACertPEM) == 0 && !o.InsecureSkipVerify {
		return nil, nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: o.InsecureSkipVerify} //nolint:gosec // per-policy opt-in
	if len(o.CACertPEM) > 0 {
		pool, err := CACertPool(o.CACertPEM)
		if err != nil {
			return nil, err
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

// CACertPool parses PEM CA certificates into a pool holding only them.
func CACertPool(pem []byte) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("no valid PEM certificates found in the CA certificate")
	}
	return pool, nil
}

// ParseProxyURL parses a forward proxy URL. Its error never contains the
// URL, which may carry credentials.
func ParseProxyURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("invalid proxy URL: want http(s)://host[:port]")
	}
	return u, nil
}
