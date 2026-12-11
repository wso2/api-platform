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

package counterstore_test

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wso2/api-platform/gateway/common/counterstore"
)

// pki is a private CA, a Redis server certificate it issued for redis.test and 127.0.0.1, a
// client certificate it issued, and a CA and key that have nothing to do with them. The
// file fields are PEM files.
type pki struct {
	ca, otherCA, clientCert, clientKey, otherKey string
	pool                                         *x509.CertPool
	server                                       tls.Certificate
}

func newPKI(t *testing.T) pki {
	t.Helper()
	dir := t.TempDir()
	caCert, caKey, caPEM := issue(t, nil, nil, func(c *x509.Certificate) {
		c.IsCA = true
		c.KeyUsage = x509.KeyUsageCertSign
		c.BasicConstraintsValid = true
	})
	_, _, otherCAPEM := issue(t, nil, nil, func(c *x509.Certificate) {
		c.IsCA = true
		c.KeyUsage = x509.KeyUsageCertSign
		c.BasicConstraintsValid = true
	})
	_, serverKey, serverPEM := issue(t, caCert, caKey, func(c *x509.Certificate) {
		c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		c.DNSNames = []string{"redis.test"}
		c.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	})
	_, clientKey, clientPEM := issue(t, caCert, caKey, func(c *x509.Certificate) {
		c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	})
	_, otherKey, _ := issue(t, caCert, caKey, func(*x509.Certificate) {})

	server, err := tls.X509KeyPair(serverPEM, keyPEM(t, serverKey))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return pki{
		ca:         write(t, dir, "ca.pem", caPEM),
		otherCA:    write(t, dir, "other-ca.pem", otherCAPEM),
		clientCert: write(t, dir, "client.pem", clientPEM),
		clientKey:  write(t, dir, "client-key.pem", keyPEM(t, clientKey)),
		otherKey:   write(t, dir, "other-key.pem", keyPEM(t, otherKey)),
		pool:       pool,
		server:     server,
	}
}

// issue makes a certificate, self-signed when parent is nil.
func issue(t *testing.T, parent *x509.Certificate, parentKey *ecdsa.PrivateKey, shape func(*x509.Certificate)) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: fmt.Sprintf("counterstore test %d", serial)},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	shape(tmpl)
	signer, signerKey := tmpl, key
	if parent != nil {
		signer, signerKey = parent, parentKey
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signer, &key.PublicKey, signerKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func keyPEM(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func write(t *testing.T, dir, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// fakeRedis serves the commands a Redis client sends while it connects, over TLS when
// config is set: enough for NewRedis, so these tests need no Redis. HELLO is refused (the
// client goes on with RESP2), PING answers PONG and anything else OK.
func fakeRedis(t *testing.T, config *tls.Config) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if config != nil {
		ln = tls.NewListener(ln, config)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveCommands(conn)
		}
	}()
	return ln.Addr().String()
}

func serveCommands(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		name, err := readCommand(r)
		if err != nil {
			return // a failed handshake ends here too
		}
		reply := "+OK\r\n"
		switch strings.ToUpper(name) {
		case "HELLO":
			reply = "-ERR unknown command 'HELLO'\r\n"
		case "PING":
			reply = "+PONG\r\n"
		}
		if _, err := io.WriteString(conn, reply); err != nil {
			return
		}
	}
}

// readCommand reads one RESP array of bulk strings and returns its first element.
func readCommand(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "*")))
	if err != nil || n < 1 {
		return "", fmt.Errorf("not a command: %q", line)
	}
	var name string
	for i := 0; i < n; i++ {
		head, err := r.ReadString('\n')
		if err != nil {
			return "", err
		}
		size, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(head, "$")))
		if err != nil {
			return "", err
		}
		arg := make([]byte, size+2)
		if _, err := io.ReadFull(r, arg); err != nil {
			return "", err
		}
		if i == 0 {
			name = string(arg[:size])
		}
	}
	return name, nil
}

// [redis.tls] has the keys of the rate-limit policies' Redis: the CA file replaces the
// system trust store, server_name is checked instead of the host, a client certificate
// answers mutual TLS, insecure_skip_verify trusts any certificate, and with TLS off none
// of them is read.
func TestNewRedis_TLS(t *testing.T) {
	p := newPKI(t)
	server := fakeRedis(t, &tls.Config{Certificates: []tls.Certificate{p.server}, MinVersion: tls.VersionTLS12})
	mutual := fakeRedis(t, &tls.Config{
		Certificates: []tls.Certificate{p.server}, MinVersion: tls.VersionTLS12,
		ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: p.pool,
	})
	plain := fakeRedis(t, nil)

	for name, tc := range map[string]struct {
		address string
		tls     counterstore.TLSConfig
		wantErr string
	}{
		"the CA file is trusted": {
			address: server, tls: counterstore.TLSConfig{Enabled: true, CAFile: p.ca},
		},
		"the system trust store does not know a private CA": {
			address: server, tls: counterstore.TLSConfig{Enabled: true}, wantErr: "x509",
		},
		"a CA file of another CA is not trusted": {
			address: server, tls: counterstore.TLSConfig{Enabled: true, CAFile: p.otherCA}, wantErr: "x509",
		},
		"server_name is checked instead of the host": {
			address: server, tls: counterstore.TLSConfig{Enabled: true, CAFile: p.ca, ServerName: "redis.test"},
		},
		"a server_name the certificate is not for": {
			address: server, tls: counterstore.TLSConfig{Enabled: true, CAFile: p.ca, ServerName: "other.test"}, wantErr: "other.test",
		},
		"insecure_skip_verify trusts any certificate": {
			address: server, tls: counterstore.TLSConfig{Enabled: true, InsecureSkipVerify: true},
		},
		"a client certificate answers mutual TLS": {
			address: mutual, tls: counterstore.TLSConfig{Enabled: true, CAFile: p.ca, CertFile: p.clientCert, KeyFile: p.clientKey},
		},
		"mutual TLS refuses a client without a certificate": {
			address: mutual, tls: counterstore.TLSConfig{Enabled: true, CAFile: p.ca}, wantErr: "certificate",
		},
		"with TLS off the tls keys are not read": {
			address: plain, tls: counterstore.TLSConfig{CAFile: filepath.Join(t.TempDir(), "missing.pem")},
		},
	} {
		t.Run(name, func(t *testing.T) {
			store, err := counterstore.NewRedis(counterstore.Config{Address: tc.address, KeyPrefix: "{apip}:", TLS: tc.tls}, time.Hour)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("want a connection, got %v", err)
				}
				_ = store.Close()
				return
			}
			if err == nil {
				_ = store.Close()
				t.Fatalf("want an error containing %q, got a connection", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want an error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// Skipping the certificate check is for testing only, and says so in the log.
func TestNewRedis_WarnsWhenTheCertificateIsNotVerified(t *testing.T) {
	p := newPKI(t)
	server := fakeRedis(t, &tls.Config{Certificates: []tls.Certificate{p.server}, MinVersion: tls.VersionTLS12})
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	store, err := counterstore.NewRedis(counterstore.Config{
		Address: server, KeyPrefix: "{apip}:", TLS: counterstore.TLSConfig{Enabled: true, InsecureSkipVerify: true},
	}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "redis.tls.insecure_skip_verify") {
		t.Fatalf("want a warning naming redis.tls.insecure_skip_verify, got %q", logs.String())
	}
}

// A wrong TLS file stops the gateway when it loads its configuration, naming the key,
// rather than looking like a Redis it cannot reach; with Redis or TLS off nothing is read.
func TestValidateSettings_TLSFiles(t *testing.T) {
	p := newPKI(t)
	missing := filepath.Join(t.TempDir(), "missing.pem")
	notPEM := write(t, t.TempDir(), "not-pem.txt", []byte("not a certificate"))
	on := func(c counterstore.TLSConfig) counterstore.Config {
		cfg := counterstore.DefaultConfig()
		cfg.Enabled = true
		c.Enabled = true
		cfg.TLS = c
		return cfg
	}
	for name, tc := range map[string]struct {
		cfg     counterstore.Config
		wantErr string
	}{
		"files that load":                  {cfg: on(counterstore.TLSConfig{CAFile: p.ca, CertFile: p.clientCert, KeyFile: p.clientKey})},
		"no files: the system trust store": {cfg: on(counterstore.TLSConfig{})},
		"a ca_file that does not exist":    {cfg: on(counterstore.TLSConfig{CAFile: missing}), wantErr: "redis.tls.ca_file"},
		"a ca_file with no certificate":    {cfg: on(counterstore.TLSConfig{CAFile: notPEM}), wantErr: "redis.tls.ca_file"},
		"cert_file without key_file":       {cfg: on(counterstore.TLSConfig{CertFile: p.clientCert}), wantErr: "must be set together"},
		"key_file without cert_file":       {cfg: on(counterstore.TLSConfig{KeyFile: p.clientKey}), wantErr: "must be set together"},
		"a key_file that does not match":   {cfg: on(counterstore.TLSConfig{CertFile: p.clientCert, KeyFile: p.otherKey}), wantErr: "redis.tls.cert_file"},
		"TLS off":                          {cfg: counterstore.Config{Enabled: true, Address: "redis:6379", TLS: counterstore.TLSConfig{CAFile: missing}}},
		"Redis off":                        {cfg: counterstore.Config{TLS: counterstore.TLSConfig{Enabled: true, CAFile: missing}}},
	} {
		t.Run(name, func(t *testing.T) {
			err := counterstore.ValidateSettings(tc.cfg)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("want no error, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want an error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}
