/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What a server chose to send must not come back inside our errors: the HTTP client quotes a
// redirect's Location and target, and the response line it could not read; encoding/json
// names a character or a number of the payload.

const serverText = "TEXT-THE-SERVER-CHOSE"

// closedPort is an address nothing listens on.
func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	return addr
}

// rawServer answers every connection with the given bytes and closes it.
func rawServer(t *testing.T, answer string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("local listener unavailable: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil || strings.TrimSpace(line) == "" {
						break
					}
				}
				_, _ = c.Write([]byte(answer))
			}()
		}
	}()
	return "http://" + l.Addr().String()
}

// misbehavingServers are servers whose answers make the client's error quote what they sent,
// by name, each with the base URL to call.
func misbehavingServers(t *testing.T) map[string]string {
	t.Helper()
	redirect := func(location string) string {
		server := newHTTPTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusTemporaryRedirect)
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	servers := map[string]string{
		"a Location that does not parse":      redirect("/next/%zz?" + serverText),
		"a redirect loop":                     redirect("/loop?" + serverText),
		"a redirect to an address that fails": redirect("http://" + closedPort(t) + "/" + serverText),
		"a status line that is not HTTP":      rawServer(t, "HTTP/1.1 "+serverText+" nope\r\n\r\n"),
		"a response that is not HTTP":         rawServer(t, serverText+"\r\n\r\n"),
	}
	return servers
}

func TestSendFailure_NeverQuotesWhatTheServerChose(t *testing.T) {
	for name, base := range misbehavingServers(t) {
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, base+"/gateways/gw-1/pricing", strings.NewReader("{}"))
			require.NoError(t, err)

			_, err = testHTTPClient().Do(req)
			require.Error(t, err)
			got := SendFailure(req, err)

			require.Error(t, got)
			assert.NotContains(t, got.Error(), serverText)
			assert.NotContains(t, got.Error(), "Location", "the client's own wording about a redirect is dropped too")
		})
	}
}

func TestSendFailure_KeepsWhatTheNetworkReportsOnItsOwn(t *testing.T) {
	t.Run("a refused connection", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+closedPort(t)+"/budgets", nil)
		_, err := testHTTPClient().Do(req)
		got := SendFailure(req, err)
		require.Error(t, got)
		assert.Contains(t, got.Error(), "connection refused")
	})
	t.Run("a timeout", func(t *testing.T) {
		server := newHTTPTestServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}))
		defer server.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/budgets", nil)
		_, err := testHTTPClient().Do(req)
		got := SendFailure(req, err)
		require.Error(t, got)
		assert.True(t, errors.Is(got, context.DeadlineExceeded), "callers can still tell it was a timeout: %v", got)
	})
	t.Run("a connection closed without an answer", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, rawServer(t, "")+"/budgets", nil)
		_, err := testHTTPClient().Do(req)
		got := SendFailure(req, err)
		require.Error(t, got)
		assert.Contains(t, got.Error(), "EOF")
	})
	t.Run("no error", func(t *testing.T) {
		assert.NoError(t, SendFailure(&http.Request{}, nil))
	})
}

// certMarker is a DNS name and a subject the server's certificate carries.
const certMarker = "text-the-server-chose.example"

// certificateServer is a TLS server whose certificate names certMarker, valid until notAfter
// and for 127.0.0.1 too when forIP is set; it returns the server and a pool that trusts it.
func certificateServer(t *testing.T, notAfter time.Time, forIP bool) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: certMarker},
		DNSNames:              []string{certMarker},
		NotBefore:             time.Now().Add(-48 * time.Hour),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	if forIP {
		template.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return server, pool
}

// The client's certificate errors print what the peer's certificate says (its DNS names, the
// dates it is valid between), so a certificate that fails verification is reported by the
// kind of failure only.
func TestSendFailure_NeverQuotesThePeerCertificate(t *testing.T) {
	for name, tc := range map[string]struct {
		notAfter time.Time
		forIP    bool
		trusted  bool
		host     string // what the URL names: a DNS name makes the client print the certificate's names
		leaks    string // in the client's own error, to be gone from ours; "" when it prints nothing of the peer's
		want     string
	}{
		"a certificate for another name": {
			notAfter: time.Now().Add(time.Hour), trusted: true, host: "localhost",
			leaks: certMarker, want: "not valid for the control plane's address",
		},
		"a certificate no trusted authority signed": {
			notAfter: time.Now().Add(time.Hour), forIP: true, host: "127.0.0.1",
			want: "not signed by a trusted authority",
		},
		"an expired certificate": {
			notAfter: time.Now().Add(-time.Hour), forIP: true, trusted: true, host: "127.0.0.1",
			leaks: "current time", want: "expired or is not yet valid",
		},
	} {
		t.Run(name, func(t *testing.T) {
			server, pool := certificateServer(t, tc.notAfter, tc.forIP)
			tlsConfig := &tls.Config{}
			if tc.trusted {
				tlsConfig.RootCAs = pool
			}
			client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig}}
			target := strings.Replace(server.URL, "127.0.0.1", tc.host, 1)
			req, err := http.NewRequest(http.MethodPost, target+"/gateways/gw-1/pricing", strings.NewReader("{}"))
			require.NoError(t, err)

			_, err = client.Do(req)
			require.Error(t, err)
			if tc.leaks != "" {
				require.Contains(t, err.Error(), tc.leaks, "the client's own error carries the peer's text")
			}
			got := SendFailure(req, err)

			require.Error(t, got)
			assert.NotContains(t, got.Error(), certMarker)
			if tc.leaks != "" {
				assert.NotContains(t, got.Error(), tc.leaks)
			}
			assert.Contains(t, got.Error(), tc.want)
		})
	}
}

func TestDecodeFailure_NamesTheFieldAndNeverThePayload(t *testing.T) {
	type limit struct {
		Amount string `json:"amount"`
	}
	var doc struct {
		Limit limit `json:"limit"`
	}
	for name, tc := range map[string]struct {
		payload string
		want    string
	}{
		"a number where text belongs": {`{"limit": {"amount": 424242.5}}`, "limit.amount"},
		"text that is not JSON":       {`{"limit": {"amount": ` + serverText + `}}`, "byte"},
	} {
		t.Run(name, func(t *testing.T) {
			err := json.Unmarshal([]byte(tc.payload), &doc)
			require.Error(t, err)
			got := DecodeFailure(err)
			require.Error(t, got)
			assert.Contains(t, got.Error(), tc.want)
			for _, leaked := range []string{"424242", serverText, "invalid character", "'T'"} {
				assert.NotContains(t, got.Error(), leaked)
			}
		})
	}
	t.Run("an empty body", func(t *testing.T) {
		got := DecodeFailure(json.Unmarshal(nil, &doc))
		require.Error(t, got)
	})
	t.Run("no error", func(t *testing.T) {
		assert.NoError(t, DecodeFailure(nil))
	})
}

// The budget list the controller reads from the control plane keeps the same rule.
func TestControlPlaneAnswers_NeverQuoteWhatTheServerChose(t *testing.T) {
	svcFor := func(base string) *APIUtilsService {
		return NewAPIUtilsService(PlatformAPIConfig{BaseURL: base, Token: "test-token"}, testHTTPClient(),
			slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	for name, base := range misbehavingServers(t) {
		t.Run("budgets, "+name, func(t *testing.T) {
			_, err := svcFor(base).FetchBudgets()
			require.Error(t, err)
			assert.NotContains(t, err.Error(), serverText)
		})
	}
	answer := func(body string) string {
		server := newHTTPTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, body)
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	t.Run("a budgets answer with a wrong type", func(t *testing.T) {
		_, err := svcFor(answer(`[{"budgetId": 987654}]`)).FetchBudgets()
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "987654")
		assert.Contains(t, err.Error(), "budgetId", "the field is named")
	})
	t.Run("a budgets answer that is not JSON", func(t *testing.T) {
		_, err := svcFor(answer(`[{"budgetId": ` + serverText + `}]`)).FetchBudgets()
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "invalid character")
	})
}
