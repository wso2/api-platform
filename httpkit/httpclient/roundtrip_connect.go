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

package httpclient

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/wso2/api-platform/httpkit/netguard"
)

// connectRoundTripper implements http.RoundTripper by hand for
// ProxyEgressManualCONNECT. It validates the origin hostname locally
// against the configured SSRF policy BEFORE ever issuing a CONNECT request
// or writing any bytes intended for the origin, then performs the proxy
// dial, CONNECT handshake, and (for an https target) the TLS handshake over
// the resulting tunnel itself.
//
// This intentionally bypasses http.Transport's connection pooling — each
// RoundTrip dials a fresh connection to the proxy. That's an accepted
// tradeoff for this advanced, comparatively rare mode; the common case
// (ProxyEgressDelegated, or no SSRF guard at all) uses the pooling
// *http.Transport from transport.go instead.
type connectRoundTripper struct {
	proxyURL            *url.URL
	dialProxy           func(ctx context.Context, network, addr string) (net.Conn, error)
	originPolicy        netguard.Policy
	originTLS           *tls.Config
	connectHeader       func(ctx context.Context, proxyURL *url.URL, target string) (http.Header, error)
	tlsHandshakeTimeout time.Duration
	// responseHeaderTimeout and conns apply Timeouts.ResponseHeader and
	// Pooling.MaxConnsPerHost, as http.Transport does on the other paths.
	responseHeaderTimeout time.Duration
	conns                 *connLimiter
}

// connLimiter caps the open connections per origin. Every request on this path has a
// connection of its own until its body closes, so this caps concurrent requests.
type connLimiter struct {
	max   int
	mu    sync.Mutex
	hosts map[string]*hostConns
}

type hostConns struct {
	slots chan struct{}
	users int // holders and waiters; the entry goes when it reaches 0
}

// acquire waits for a free connection to host, or for ctx to end. release frees it; it
// may be called more than once.
func (l *connLimiter) acquire(ctx context.Context, host string) (release func(), err error) {
	if l == nil || l.max <= 0 {
		return func() {}, nil
	}
	l.mu.Lock()
	h := l.hosts[host]
	if h == nil {
		h = &hostConns{slots: make(chan struct{}, l.max)}
		l.hosts[host] = h
	}
	h.users++
	l.mu.Unlock()
	done := func() {
		l.mu.Lock()
		if h.users--; h.users == 0 {
			delete(l.hosts, host)
		}
		l.mu.Unlock()
	}
	select {
	case h.slots <- struct{}{}:
		return sync.OnceFunc(func() { <-h.slots; done() }), nil
	case <-ctx.Done():
		done()
		return nil, ctx.Err()
	}
}

// newConnectRoundTripper builds the RoundTripper used for
// ProxyEgressManualCONNECT. It requires an explicit Proxy.URL (Mode
// "environment" resolves per-request and doesn't fit this mode's
// dial-before-you-know-the-target-is-safe model) and requires SSRF.Enabled,
// since this mode exists specifically to validate the origin against
// SSRF.Policy before it's ever handed to the proxy.
func newConnectRoundTripper(cfg Config, dialFn func(context.Context, string, string) (net.Conn, error), originTLS *tls.Config) (http.RoundTripper, error) {
	if cfg.Proxy.Mode != "url" {
		return nil, fmt.Errorf("httpclient: Proxy.Egress == ProxyEgressManualCONNECT requires Proxy.Mode \"url\" (an explicit, fixed proxy target)")
	}
	if cfg.Proxy.URL == "" {
		return nil, fmt.Errorf("httpclient: Proxy.Mode \"url\" requires Proxy.URL to be set")
	}
	if !cfg.DestinationGuard.Enabled {
		return nil, fmt.Errorf("httpclient: Proxy.Egress == ProxyEgressManualCONNECT requires SSRF.Enabled (this mode exists to validate the origin against SSRF.Policy)")
	}

	proxyURL, err := url.Parse(cfg.Proxy.URL)
	if err != nil {
		return nil, fmt.Errorf("httpclient: invalid Proxy.URL: %w", err)
	}
	if cfg.Proxy.Username != "" {
		proxyURL.User = url.UserPassword(cfg.Proxy.Username, cfg.Proxy.Password)
	}

	return &connectRoundTripper{
		proxyURL:            proxyURL,
		dialProxy:           dialFn,
		originPolicy:        cfg.DestinationGuard.Policy,
		originTLS:           originTLS,
		connectHeader:       cfg.Proxy.ConnectHeader,
		tlsHandshakeTimeout: cfg.Timeouts.TLSHandshake,

		responseHeaderTimeout: cfg.Timeouts.ResponseHeader,
		conns:                 &connLimiter{max: cfg.Pooling.MaxConnsPerHost, hosts: map[string]*hostConns{}},
	}, nil
}

func (c *connectRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	// The body must be closed on every path, and both the write and the end of ctx close
	// it too, so it is wrapped to be closed only once.
	if req.Body != nil && req.Body != http.NoBody {
		req = req.WithContext(ctx) // a copy: the caller's request must not change
		req.Body = &closeOnceBody{Reader: req.Body, close: sync.OnceValue(req.Body.Close)}
		defer closeRequestBody(req)
	}

	// Validate the origin BEFORE any network activity aimed at it — this is
	// the entire point of this mode. A generic error is returned; the
	// resolved address/reason is not, so as not to leak internal topology.
	if err := netguard.Validate(ctx, c.originPolicy, req.URL.Hostname()); err != nil {
		if errors.Is(err, netguard.ErrDestinationNotAllowed) {
			return nil, fmt.Errorf("httpclient: origin destination rejected: %w", netguard.ErrDestinationNotAllowed)
		}
		return nil, fmt.Errorf("httpclient: origin destination rejected")
	}
	// Without a tunnel the proxy routes by the request line, which names req.Host when it
	// is set, so req.Host must be the authority validated above.
	if req.URL.Scheme != "https" && req.Host != "" &&
		!strings.EqualFold(canonicalAddr(&url.URL{Scheme: req.URL.Scheme, Host: req.Host}), canonicalAddr(req.URL)) {
		return nil, fmt.Errorf("httpclient: origin destination rejected: %w", netguard.ErrDestinationNotAllowed)
	}

	release, err := c.conns.acquire(ctx, canonicalAddr(req.URL))
	if err != nil {
		return nil, err
	}
	conn, err := c.dialProxy(ctx, "tcp", canonicalAddr(c.proxyURL))
	if err != nil {
		release()
		return nil, fmt.Errorf("httpclient: failed to connect to proxy")
	}
	// The proxy and origin writes and reads below take no context, so closing the
	// connection when ctx ends is what stops them on a stalled proxy or origin.
	rawConn := conn
	stopWatch := context.AfterFunc(ctx, func() { rawConn.Close() })
	ok := false
	defer func() {
		if !ok {
			stopWatch()
			rawConn.Close() // conn is nil after a failed TLS handshake
			release()
		}
	}()

	if c.proxyURL.Scheme == "https" {
		conn, err = c.handshake(ctx, conn, c.proxyURL.Hostname(), &tls.Config{})
		if err != nil {
			return nil, fmt.Errorf("httpclient: proxy TLS handshake failed")
		}
	}

	target := canonicalAddr(req.URL)
	write := req.Write
	if req.URL.Scheme == "https" {
		if err := c.writeConnect(ctx, conn, target); err != nil {
			return nil, err
		}
		conn, err = c.handshake(ctx, conn, req.URL.Hostname(), c.originTLS)
		if err != nil {
			return nil, fmt.Errorf("httpclient: origin TLS handshake failed")
		}
	} else {
		// No tunnel: the proxy forwards the request itself, so it needs the absolute-form
		// target and, if the proxy URL carries them, the proxy credentials.
		if u := c.proxyURL.User; u != nil {
			password, _ := u.Password()
			req = req.Clone(ctx)
			req.Header.Set("Proxy-Authorization", basicAuth(u.Username(), password))
		}
		write = req.WriteProxy
	}

	// Closing the connection does not end a body Read that blocks on its own source, so
	// the body is closed too if ctx ends during the write.
	stopBody := context.AfterFunc(ctx, func() { closeRequestBody(req) })
	err = write(conn)
	stopBody()
	if err != nil {
		return nil, fmt.Errorf("httpclient: failed to write request")
	}

	if c.responseHeaderTimeout > 0 {
		_ = rawConn.SetReadDeadline(time.Now().Add(c.responseHeaderTimeout))
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil, errResponseHeaderTimeout
		}
		return nil, fmt.Errorf("httpclient: failed to read response")
	}
	_ = rawConn.SetReadDeadline(time.Time{})
	ok = true // resp.Body now owns closing the connection
	resp.Body = &connOwningBody{ReadCloser: resp.Body, conn: rawConn, stopWatch: stopWatch, release: release}
	return resp, nil
}

// closeOnceBody is a request body whose Close reaches the caller's body only once: a body
// need not tolerate a second Close.
type closeOnceBody struct {
	io.Reader
	close func() error
}

func (b *closeOnceBody) Close() error { return b.close() }

// errResponseHeaderTimeout reports that Timeouts.ResponseHeader passed. Like
// http.Transport's own error it is a net.Error whose Timeout is true, and it names no
// address.
var errResponseHeaderTimeout error = timeoutError("httpclient: timeout awaiting response headers")

type timeoutError string

func (e timeoutError) Error() string   { return string(e) }
func (e timeoutError) Timeout() bool   { return true }
func (e timeoutError) Temporary() bool { return true }

// handshake wraps conn in a TLS client connection for host, using
// cloneTLSConfigForHost so ServerName always comes from the intended
// hostname rather than the dialed address.
func (c *connectRoundTripper) handshake(ctx context.Context, conn net.Conn, host string, base *tls.Config) (net.Conn, error) {
	hctx := ctx
	if c.tlsHandshakeTimeout > 0 {
		var cancel context.CancelFunc
		hctx, cancel = context.WithTimeout(ctx, c.tlsHandshakeTimeout)
		defer cancel()
	}
	tlsConn := tls.Client(conn, cloneTLSConfigForHost(base, host))
	if err := tlsConn.HandshakeContext(hctx); err != nil {
		return nil, err
	}
	return tlsConn, nil
}

// writeConnect issues a CONNECT request for target over conn and consumes
// the proxy's response, returning an error unless it reports success.
func (c *connectRoundTripper) writeConnect(ctx context.Context, conn net.Conn, target string) error {
	header := make(http.Header)
	if c.connectHeader != nil {
		h, err := c.connectHeader(ctx, c.proxyURL, target)
		if err != nil {
			return fmt.Errorf("httpclient: failed to build CONNECT headers")
		}
		if h != nil {
			header = h
		}
	}
	if u := c.proxyURL.User; u != nil {
		password, _ := u.Password()
		header.Set("Proxy-Authorization", basicAuth(u.Username(), password))
	}

	connectReq := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: target},
		Host:   target,
		Header: header,
	}
	if err := connectReq.Write(conn); err != nil {
		return fmt.Errorf("httpclient: failed to write CONNECT request")
	}

	resp, err := http.ReadResponse(bufio.NewReader(conn), connectReq)
	if err != nil {
		return fmt.Errorf("httpclient: failed to read CONNECT response")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("httpclient: proxy refused CONNECT")
	}
	return nil
}

// canonicalAddr returns u's host:port, defaulting the port from the scheme
// when absent.
func canonicalAddr(u *url.URL) string {
	if u.Port() != "" {
		return u.Host
	}
	port := "80"
	if u.Scheme == "https" {
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func basicAuth(username, password string) string {
	auth := username + ":" + password
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(auth))
}

// connOwningBody closes the underlying connection when the response body is
// closed — http.ReadResponse's own Body, built over a bufio.Reader wrapping
// a raw net.Conn, does not take ownership of closing that conn itself.
type connOwningBody struct {
	io.ReadCloser
	conn      net.Conn
	stopWatch func() bool
	release   func()
}

func (b *connOwningBody) Close() error {
	// The connection is never reused, so close it first: the body's Close would
	// otherwise drain unread bytes from a peer that may have stalled. The body's
	// own error is then only that closed connection's.
	connErr := b.conn.Close()
	_ = b.ReadCloser.Close()
	b.stopWatch()
	b.release()
	return connErr
}
