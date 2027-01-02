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
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wso2/api-platform/httpkit/netguard"
)

// TestNew_ManualCONNECT_Succeeds proves the ProxyEgressManualCONNECT path
// actually completes a real request through a plain CONNECT proxy once
// local SSRF validation passes.
func TestNew_ManualCONNECT_Succeeds(t *testing.T) {
	cert := newSelfSignedCert(t, "manual-connect-origin", nil, []net.IP{net.ParseIP("127.0.0.1")})

	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	origin.TLS = &tls.Config{Certificates: []tls.Certificate{cert.tlsCert}}
	origin.StartTLS()
	defer origin.Close()

	proxyAddr := startConnectProxy(t)

	cfg := DefaultConfig()
	cfg.TLS.RootCAs = cert.pool
	cfg.Proxy.Mode = "url"
	cfg.Proxy.URL = "http://" + proxyAddr
	cfg.Proxy.Egress = ProxyEgressManualCONNECT
	cfg.DestinationGuard.Enabled = true
	cfg.DestinationGuard.Policy = netguard.PermitPrivateBlockMetadata() // permits loopback

	client, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	resp, err := client.Get(origin.URL)
	if err != nil {
		t.Fatalf("client.Get via ProxyEgressManualCONNECT: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

// TestNew_ManualCONNECT_RejectsDisallowedOrigin proves local origin
// validation actually runs and blocks the request BEFORE any CONNECT is
// attempted, when the origin fails the configured SSRF policy.
func TestNew_ManualCONNECT_RejectsDisallowedOrigin(t *testing.T) {
	cert := newSelfSignedCert(t, "manual-connect-origin2", nil, []net.IP{net.ParseIP("127.0.0.1")})

	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	origin.TLS = &tls.Config{Certificates: []tls.Certificate{cert.tlsCert}}
	origin.StartTLS()
	defer origin.Close()

	proxyAddr := startConnectProxy(t)

	cfg := DefaultConfig()
	cfg.TLS.RootCAs = cert.pool
	cfg.Proxy.Mode = "url"
	cfg.Proxy.URL = "http://" + proxyAddr
	cfg.Proxy.Egress = ProxyEgressManualCONNECT
	cfg.DestinationGuard.Enabled = true
	cfg.DestinationGuard.Policy = netguard.PublicOnly() // blocks loopback -- origin must be rejected

	client, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := client.Get(origin.URL); err == nil {
		t.Fatal("expected a request to a loopback origin to be rejected under PublicOnly policy")
	}
}

func TestNewConnectRoundTripper_ValidatesConfig(t *testing.T) {
	baseTLS, err := buildTLSConfig(TLSConfig{})
	if err != nil {
		t.Fatalf("buildTLSConfig: %v", err)
	}

	t.Run("requires Mode url", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Proxy.Mode = "environment"
		cfg.DestinationGuard.Enabled = true
		cfg.DestinationGuard.Policy = netguard.PermitPrivateBlockMetadata()
		if _, err := newConnectRoundTripper(cfg, nil, baseTLS); err == nil {
			t.Fatal("expected an error when Proxy.Mode is not \"url\"")
		}
	})

	t.Run("requires SSRF enabled", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Proxy.Mode = "url"
		cfg.Proxy.URL = "http://proxy.example:3128"
		if _, err := newConnectRoundTripper(cfg, nil, baseTLS); err == nil {
			t.Fatal("expected an error when SSRF.Enabled is false")
		}
	})

	t.Run("requires Proxy.URL", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Proxy.Mode = "url"
		cfg.DestinationGuard.Enabled = true
		cfg.DestinationGuard.Policy = netguard.PermitPrivateBlockMetadata()
		if _, err := newConnectRoundTripper(cfg, nil, baseTLS); err == nil {
			t.Fatal("expected an error when Proxy.URL is empty")
		}
	})
}

// manualConnectClient is a client in ProxyEgressManualCONNECT mode, through proxyURL, that
// permits loopback origins.
func manualConnectClient(t *testing.T, proxyURL string, opts ...func(*Config)) *http.Client {
	t.Helper()
	cfg := DefaultConfig()
	for _, o := range opts {
		o(&cfg)
	}
	cfg.Proxy.Mode = "url"
	cfg.Proxy.URL = proxyURL
	cfg.Proxy.Egress = ProxyEgressManualCONNECT
	cfg.DestinationGuard.Enabled = true
	cfg.DestinationGuard.Policy = netguard.PermitPrivateBlockMetadata()
	client, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

// TestManualCONNECT_StalledProxyEndsWithTheContext: a proxy that accepts and never answers
// must not hold the call past its context.
func TestManualCONNECT_StalledProxyEndsWithTheContext(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close() // held open, never answered
		}
	}()
	client := manualConnectClient(t, "http://"+ln.Addr().String())

	for _, target := range []string{"https://127.0.0.1:1/", "http://127.0.0.1:1/"} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		done := make(chan error, 1)
		go func() {
			resp, err := client.Do(req)
			if err == nil {
				resp.Body.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: a stalled proxy answered", target)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the call outlived its context", target)
		}
		cancel()
	}
}

// TestManualCONNECT_PlaintextUsesAbsoluteForm: without a tunnel the proxy forwards an http
// request itself, so it must get the absolute-form target and the proxy credentials.
func TestManualCONNECT_PlaintextUsesAbsoluteForm(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan *http.Request, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			return
		}
		got <- req
		_, _ = conn.Write([]byte("HTTP/1.1 204 No Content\r\n\r\n"))
	}()
	client := manualConnectClient(t, "http://user:pa55@"+ln.Addr().String())

	resp, err := client.Get("http://127.0.0.1:9/path?q=1")
	if err != nil {
		t.Fatalf("plaintext request through the proxy: %v", err)
	}
	resp.Body.Close()
	req := <-got
	if req.RequestURI != "http://127.0.0.1:9/path?q=1" {
		t.Errorf("request target = %q, want the absolute form", req.RequestURI)
	}
	if user, pass, ok := parseProxyBasic(req.Header.Get("Proxy-Authorization")); !ok || user != "user" || pass != "pa55" {
		t.Errorf("Proxy-Authorization = %q, want the proxy URL's credentials", req.Header.Get("Proxy-Authorization"))
	}
}

func parseProxyBasic(h string) (string, string, bool) {
	r := &http.Request{Header: http.Header{"Authorization": {h}}}
	return r.BasicAuth()
}

// TestManualCONNECT_StalledBodyCloseReturns: closing a response body with unread bytes must
// not wait on a peer that has stalled.
func TestManualCONNECT_StalledBodyCloseReturns(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, err := http.ReadRequest(bufio.NewReader(conn)); err != nil {
			return
		}
		// Promise 100 bytes, send 5, then stall with the connection open.
		_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhello"))
		time.Sleep(10 * time.Second)
	}()
	client := manualConnectClient(t, "http://"+ln.Addr().String())

	resp, err := client.Get("http://127.0.0.1:9/")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		resp.Body.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("closing the body waited on the stalled peer")
	}
}

// TestManualCONNECT_FailedOriginHandshakeReturnsAnError: an origin whose certificate is not
// trusted fails the call cleanly.
func TestManualCONNECT_FailedOriginHandshakeReturnsAnError(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer origin.Close()
	client := manualConnectClient(t, "http://"+startConnectProxy(t))

	if _, err := client.Get(origin.URL); err == nil {
		t.Fatal("an untrusted origin certificate was accepted")
	}
}

// TestManualCONNECT_ResponseHeaderTimeout: a response whose headers come later than
// Timeouts.ResponseHeader fails, as it does on the pooled transport.
func TestManualCONNECT_ResponseHeaderTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, err := http.ReadRequest(bufio.NewReader(conn)); err != nil {
			return
		}
		time.Sleep(2 * time.Second)
		_, _ = conn.Write([]byte("HTTP/1.1 204 No Content\r\n\r\n"))
	}()
	client := manualConnectClient(t, "http://"+ln.Addr().String(), func(c *Config) {
		c.Timeouts.ResponseHeader = 200 * time.Millisecond
		c.Timeouts.Overall = 30 * time.Second
	})

	start := time.Now()
	resp, err := client.Get("http://127.0.0.1:9/")
	if err == nil {
		resp.Body.Close()
		t.Fatal("a response after the header timeout was accepted")
	}
	var ue *url.Error
	if !errors.As(err, &ue) || !ue.Timeout() {
		t.Errorf("error = %v, want a url.Error whose Timeout is true", err)
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("the call took %v, want it to end at the header timeout", elapsed)
	}
}

// TestManualCONNECT_MaxConnsPerHost: with Pooling.MaxConnsPerHost 1, a second request to
// the same origin waits until the first one's body closes.
func TestManualCONNECT_MaxConnsPerHost(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var serving, most atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				if _, err := http.ReadRequest(r); err != nil {
					return
				}
				// Count requests being served, and stop counting before answering: with the
				// cap held, the next request cannot arrive before this one's body closes.
				n := serving.Add(1)
				for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
				}
				time.Sleep(100 * time.Millisecond)
				serving.Add(-1)
				_, _ = conn.Write([]byte("HTTP/1.1 204 No Content\r\n\r\n"))
				_, _ = r.ReadByte() // until the client closes the connection
			}()
		}
	}()
	client := manualConnectClient(t, "http://"+ln.Addr().String(), func(c *Config) { c.Pooling.MaxConnsPerHost = 1 })

	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := client.Get("http://127.0.0.1:9/")
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
		}()
	}
	wg.Wait()
	if got := most.Load(); got != 1 {
		t.Errorf("most requests served at once = %d, want 1", got)
	}
}

// TestConnLimiter: a waiter gives up when its context ends, and an origin is no longer
// tracked once nothing holds or waits for a connection to it.
func TestConnLimiter(t *testing.T) {
	l := &connLimiter{max: 1, hosts: map[string]*hostConns{}}
	release, err := l.acquire(context.Background(), "a:80")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := l.acquire(ctx, "a:80"); err == nil {
		t.Fatal("a second connection was granted past the cap")
	}
	release()
	release() // a second call is harmless
	if n := len(l.hosts); n != 0 {
		t.Fatalf("%d origins still tracked, want 0", n)
	}
	again, err := l.acquire(context.Background(), "a:80")
	if err != nil {
		t.Fatal(err)
	}
	again()
}

// stalledBody is a request body whose Read blocks until Close, and whose Close panics when
// called twice, as a body that closes a channel does.
type stalledBody chan struct{}

func (b stalledBody) Read([]byte) (int, error) {
	<-b
	return 0, io.ErrClosedPipe
}

func (b stalledBody) Close() error {
	close(b)
	return nil
}

// closeRecorder is a request body that records whether it was closed.
type closeRecorder struct {
	io.Reader
	closed atomic.Bool
}

func (b *closeRecorder) Close() error {
	b.closed.Store(true)
	return nil
}

// TestManualCONNECT_PlaintextHostMustMatchTheURL: without a tunnel the proxy routes by
// req.Host when it is set, so a Host naming another authority is refused before anything
// is dialed, and a Host that matches the URL is sent.
func TestManualCONNECT_PlaintextHostMustMatchTheURL(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var dialed atomic.Int32
	got := make(chan *http.Request, 1)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			dialed.Add(1)
			go func() {
				defer conn.Close()
				req, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				got <- req
				_, _ = conn.Write([]byte("HTTP/1.1 204 No Content\r\n\r\n"))
			}()
		}
	}()
	client := manualConnectClient(t, "http://"+ln.Addr().String())

	for _, host := range []string{"169.254.169.254", "127.0.0.1"} { // a metadata address; the URL's host on another port
		body := &closeRecorder{Reader: strings.NewReader("x")}
		req, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:9/", body)
		req.Host = host
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			t.Errorf("Host %q: the request was sent", host)
		} else if !errors.Is(err, netguard.ErrDestinationNotAllowed) {
			t.Errorf("Host %q: error = %v, want ErrDestinationNotAllowed", host, err)
		}
		if !body.closed.Load() {
			t.Errorf("Host %q: the request body was left open", host)
		}
	}
	if n := dialed.Load(); n != 0 {
		t.Fatalf("the proxy was dialed %d times for refused requests", n)
	}

	req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:9/", nil)
	req.Host = "127.0.0.1:9"
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("a Host matching the URL: %v", err)
	}
	resp.Body.Close()
	if r := <-got; r.RequestURI != "http://127.0.0.1:9/" {
		t.Errorf("request target = %q, want http://127.0.0.1:9/", r.RequestURI)
	}
}

// TestManualCONNECT_FailedDialClosesTheBody: a request that fails before it is written
// still has its body closed, as the RoundTripper contract requires.
func TestManualCONNECT_FailedDialClosesTheBody(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens: the proxy dial fails
	client := manualConnectClient(t, "http://"+addr)

	body := &closeRecorder{Reader: strings.NewReader("x")}
	req, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:9/", body)
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("a request through an unreachable proxy succeeded")
	}
	if !body.closed.Load() {
		t.Error("the request body was left open")
	}
}

// TestManualCONNECT_StalledBodyEndsWithTheContext: a request body whose Read blocks on its
// own source must not hold the call, and with it the origin's connection slot, past the
// request's context, and is closed only once.
func TestManualCONNECT_StalledBodyEndsWithTheContext(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()
	client := manualConnectClient(t, "http://"+ln.Addr().String())

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:9/", make(stalledBody))
	done := make(chan error, 1)
	go func() {
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a request whose body never ended succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call outlived its context")
	}
}
