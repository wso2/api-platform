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
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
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

// HTTPClientOverrides are the per-policy settings a policy keeps on top of the
// engine's [policy_engine.http_client] configuration: a private CA, skip-verify
// or a forward proxy for one backend, a connection cap, the policy's own
// timeout, or refusing redirects. The zero value means "no overrides".
type HTTPClientOverrides struct {
	// CACertPEM is one or more PEM CA certificates. When set, the client
	// trusts only these CAs, not the system roots.
	CACertPEM []byte
	// InsecureSkipVerify disables server certificate verification.
	InsecureSkipVerify bool
	// ProxyURL routes requests through this http(s) forward proxy. It may
	// carry user:password credentials.
	ProxyURL string
	// MaxConnsPerHost caps connections per host. 0 keeps the engine's value.
	MaxConnsPerHost int
	// Timeout is the policy's own limit for one call. When positive it
	// replaces the engine's overall and response-header timeouts, so a
	// policy configured to wait longer than those is not cut short.
	Timeout time.Duration
	// NoRedirects returns every 3xx as the response instead of following
	// it, for a call that carries a credential the redirect target must
	// never receive.
	NoRedirects bool
}

// IsZero reports whether o carries no overrides.
func (o HTTPClientOverrides) IsZero() bool {
	return len(o.CACertPEM) == 0 && !o.InsecureSkipVerify && o.ProxyURL == "" && o.MaxConnsPerHost == 0 && o.Timeout == 0 && !o.NoRedirects
}

// HTTPClientFactory builds a client from the engine's configuration with o
// applied. See SetHTTPClientFactory.
type HTTPClientFactory func(o HTTPClientOverrides) (*http.Client, error)

type overridesKey struct {
	ca       [sha256.Size]byte
	skip     bool
	proxy    string
	maxConns int
	timeout  time.Duration
	noRedir  bool
}

func keyOf(o HTTPClientOverrides) overridesKey {
	return overridesKey{ca: sha256.Sum256(o.CACertPEM), skip: o.InsecureSkipVerify, proxy: o.ProxyURL, maxConns: o.MaxConnsPerHost, timeout: o.Timeout, noRedir: o.NoRedirects}
}

// refusingTransport fails every request with err.
type refusingTransport struct{ err error }

func (t refusingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
	return nil, t.err
}

var (
	httpClientFactoryMu sync.Mutex
	httpClientFactory   HTTPClientFactory
	// derivedClients caches one client per distinct overrides, so policy
	// instances that share settings share a connection pool, and a bad
	// override is reported once. Keys come from deployed policy parameters,
	// never from request data.
	derivedClients = map[overridesKey]*http.Client{}
)

// SetHTTPClientFactory installs the function PolicyHTTPClient uses to build
// the engine's clients for policies. The policy engine installs it at startup
// only when the operator sets [policy_engine.http_client] apply_to_all_policies;
// without it every policy keeps its own client. Installing a factory drops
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

// PolicyHTTPClient returns the client for one outbound call of a policy.
//
// When the operator has set [policy_engine.http_client] apply_to_all_policies,
// it is the engine's client with o applied, so the operator's proxy, TLS,
// limits, destination guard and tracing reach the call; engine is true, and
// the policy should then build the request with its request context, so the
// call is cancelled with the request and traced as its child.
//
// Otherwise, and on an engine that predates the setting, it returns own, the
// client the policy has always used, and engine is false: the policy then
// sends the request exactly as it did before. own may be nil when the policy
// has nothing to replace.
//
// If the engine cannot build a client for o (an invalid CA, or a proxy that is
// not http(s)), every call on the returned client fails. Returning own instead
// would let a policy parameter take the call around the operator's destination
// guard.
func PolicyHTTPClient(own *http.Client, o HTTPClientOverrides) (client *http.Client, engine bool) {
	httpClientFactoryMu.Lock()
	defer httpClientFactoryMu.Unlock()
	if httpClientFactory == nil {
		return own, false
	}
	key := keyOf(o)
	c, ok := derivedClients[key]
	if !ok {
		var err error
		if c, err = buildDerivedClient(o); err != nil {
			slog.Error("The engine could not apply a policy's HTTP client parameters; its outbound calls will fail", "error", err)
			c = &http.Client{Transport: refusingTransport{fmt.Errorf("HTTP client parameters not supported by the engine: %w", err)}}
		}
		derivedClients[key] = c
	}
	return c, true
}

// buildDerivedClient is called with httpClientFactoryMu held.
func buildDerivedClient(o HTTPClientOverrides) (*http.Client, error) {
	rest := o
	rest.NoRedirects = false
	var c *http.Client
	if rest.IsZero() {
		c = SharedHTTPClient()
	}
	if c == nil {
		var err error
		if c, err = httpClientFactory(rest); err != nil {
			return nil, err
		}
	}
	if o.NoRedirects {
		noRedirects := *c // same transport: same connection pool, guard and tracing
		noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		c = &noRedirects
	}
	return c, nil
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
