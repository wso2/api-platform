/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package policyxds

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discoverygrpc "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/apikeyxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/lazyresourcexds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/subscriptionxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/workload"
)

// fakeClock is a settable clock for the publisher.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestPublisher(logs *bytes.Buffer) (*WorkloadTokenPublisher, *fakeClock) {
	clock := &fakeClock{t: time.Now()}
	p := NewWorkloadTokenPublisher(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	p.now = clock.now
	return p, clock
}

// tokenOf reads the token from a cached Struct or from an Any sent on the wire.
func tokenOf(t *testing.T, res types.Resource) string {
	t.Helper()
	st, ok := res.(*structpb.Struct)
	if !ok {
		a, isAny := res.(*anypb.Any)
		require.True(t, isAny)
		require.Equal(t, WorkloadTokenTypeURL, a.GetTypeUrl())
		st = &structpb.Struct{}
		require.NoError(t, proto.Unmarshal(a.GetValue(), st))
	}
	return st.GetFields()["token"].GetStringValue()
}

func publishedToken(t *testing.T, p *WorkloadTokenPublisher) string {
	t.Helper()
	res, ok := p.cache.GetResources()[workloadTokenName]
	if !ok {
		return ""
	}
	return tokenOf(t, res)
}

func TestWorkloadTokenPublisher_SendsAgainOnlyPastHalfLife(t *testing.T) {
	var logs bytes.Buffer
	p, clock := newTestPublisher(&logs)
	start := clock.t
	src := workload.NewTokenProvider()

	// Sixteen minutes of 10-second heartbeats, each bringing a new 15-minute token.
	var sent []string
	for i := 0; i <= 96; i++ {
		clock.t = start.Add(time.Duration(i) * 10 * time.Second)
		src.Set(fmt.Sprintf("token-%d", i), clock.t.Add(15*time.Minute))
		p.refresh(src)
		if got := publishedToken(t, p); len(sent) == 0 || sent[len(sent)-1] != got {
			sent = append(sent, got)
		}
	}

	assert.Equal(t, []string{"token-0", "token-45", "token-90"}, sent)
	assert.NotContains(t, logs.String(), "token-")
}

func TestWorkloadTokenPublisher_WithdrawsWhenSourceHasNone(t *testing.T) {
	var logs bytes.Buffer
	p, clock := newTestPublisher(&logs)
	src := workload.NewTokenProvider()

	src.Set("secret-token", clock.t.Add(15*time.Minute))
	p.refresh(src)
	require.Equal(t, "secret-token", publishedToken(t, p))

	src.Clear()
	p.refresh(src)
	assert.Empty(t, publishedToken(t, p))
	assert.Len(t, p.cache.GetResources(), 1, "withdrawn as an empty token, which SotW can deliver")

	src.Set("next-token", clock.t.Add(15*time.Minute))
	p.refresh(src)
	assert.Equal(t, "next-token", publishedToken(t, p))
	assert.NotContains(t, logs.String(), "secret-token")
	assert.NotContains(t, logs.String(), "next-token")
}

func TestWorkloadTokenPublisher_RunFollowsSource(t *testing.T) {
	var logs bytes.Buffer
	p, _ := newTestPublisher(&logs)
	src := workload.NewTokenProvider()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		p.Run(ctx, src)
		close(done)
	}()

	src.Set("first-token", time.Now().Add(15*time.Minute))
	require.Eventually(t, func() bool { return publishedToken(t, p) == "first-token" }, 2*time.Second, 10*time.Millisecond)
	src.Clear()
	require.Eventually(t, func() bool { return publishedToken(t, p) == "" }, 2*time.Second, 10*time.Millisecond)

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after its context ended")
	}
}

func TestWorkloadTokenPublisher_StringRedactsToken(t *testing.T) {
	var logs bytes.Buffer
	p, clock := newTestPublisher(&logs)
	src := workload.NewTokenProvider()
	src.Set("secret-token", clock.t.Add(15*time.Minute))
	p.refresh(src)

	assert.NotContains(t, fmt.Sprint(p), "secret-token")
	assert.NotContains(t, fmt.Sprintf("%v %s", p, p), "secret-token")
}

func TestWorkloadTokenRouter_RefusesTokenOutsideSotW(t *testing.T) {
	r := workloadTokenRouter{rest: NewSnapshotManager(slog.Default()).GetPolicyCache(), tokens: NewWorkloadTokenPublisher(nil).GetCache()}

	_, err := r.CreateDeltaWatch(&discoverygrpc.DeltaDiscoveryRequest{TypeUrl: WorkloadTokenTypeURL}, nil, make(chan cache.DeltaResponse, 1))
	assert.ErrorIs(t, err, errWorkloadTokenSotWOnly)
	_, err = r.Fetch(context.Background(), &discoverygrpc.DiscoveryRequest{TypeUrl: WorkloadTokenTypeURL})
	assert.ErrorIs(t, err, errWorkloadTokenSotWOnly)
}

// testPKI holds a CA and PEM certificates it signed, for mutual TLS tests.
type testPKI struct {
	ca    *x509.Certificate
	caKey *ecdsa.PrivateKey
	caPEM []byte
}

func newTestPKI(t *testing.T) *testPKI {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "policy xds test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	ca, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &testPKI{ca: ca, caKey: key, caPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// issue returns a PEM certificate and key for 127.0.0.1 with the given CommonName.
func (p *testPKI) issue(t *testing.T, cn string) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.caKey)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

// startTestServer serves a policy xDS server, with mutual TLS allowing only "policy-engine" when pki is set.
func startTestServer(t *testing.T, pki *testPKI) (*Server, string) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	var opts []ServerOption
	if pki != nil {
		dir := t.TempDir()
		write := func(name string, data []byte) string {
			path := filepath.Join(dir, name)
			require.NoError(t, os.WriteFile(path, data, 0o600))
			return path
		}
		certPEM, keyPEM := pki.issue(t, "gateway-controller")
		tlsCfg, err := config.BuildXDSServerTLSConfig(config.XDSServerTLSConfig{
			Enabled: true, CertFile: write("server.crt", certPEM), KeyFile: write("server.key", keyPEM),
			ClientCAFile: write("ca.crt", pki.caPEM), AllowedClientIdentities: []string{"policy-engine"},
			MinimumProtocolVersion: "TLS1_2", MaximumProtocolVersion: "TLS1_3", EcdhCurves: "X25519,P-256",
		})
		require.NoError(t, err)
		opts = append(opts, WithMTLS(tlsCfg, []string{"policy-engine"}))
	}
	s := NewServer(NewSnapshotManager(log), apikeyxds.NewAPIKeySnapshotManager(nil, log),
		lazyresourcexds.NewLazyResourceSnapshotManager(nil, log), subscriptionxds.NewSnapshotManager(nil, log), nil, 0, log, opts...)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = s.grpcServer.Serve(lis) }()
	t.Cleanup(s.grpcServer.Stop)
	return s, lis.Addr().String()
}

// dialADS opens an ADS client, over mutual TLS as cn when pki is set.
func dialADS(t *testing.T, addr string, pki *testPKI, cn string) discoverygrpc.AggregatedDiscoveryServiceClient {
	t.Helper()
	creds := insecure.NewCredentials()
	if pki != nil {
		certPEM, keyPEM := pki.issue(t, cn)
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		require.NoError(t, err)
		roots := x509.NewCertPool()
		require.True(t, roots.AppendCertsFromPEM(pki.caPEM))
		creds = credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{pair}, RootCAs: roots, MinVersion: tls.VersionTLS12})
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(creds))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return discoverygrpc.NewAggregatedDiscoveryServiceClient(conn)
}

// TestServer_SendsWorkloadTokenOnConnectAndPastHalfLife drives the real policy xDS server over mutual TLS.
func TestServer_SendsWorkloadTokenOnConnectAndPastHalfLife(t *testing.T) {
	pki := newTestPKI(t)
	s, addr := startTestServer(t, pki)
	clock := &fakeClock{t: time.Now()}
	start := clock.t
	s.WorkloadTokens().now = clock.now

	src := workload.NewTokenProvider()
	src.Set("token-a", start.Add(15*time.Minute))
	s.WorkloadTokens().refresh(src)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := dialADS(t, addr, pki, "policy-engine").StreamAggregatedResources(ctx)
	require.NoError(t, err)

	responses := make(chan *discoverygrpc.DiscoveryResponse, 8)
	go func() {
		for {
			resp, err := stream.Recv()
			if err != nil {
				close(responses)
				return
			}
			responses <- resp
		}
	}()
	node := &core.Node{Id: "policy-engine"}
	next := func() *discoverygrpc.DiscoveryResponse {
		t.Helper()
		select {
		case resp, ok := <-responses:
			require.True(t, ok, "stream ended")
			return resp
		case <-time.After(5 * time.Second):
			t.Fatal("no response from the policy xDS server")
			return nil
		}
	}
	ack := func(resp *discoverygrpc.DiscoveryResponse) {
		require.NoError(t, stream.Send(&discoverygrpc.DiscoveryRequest{
			TypeUrl: WorkloadTokenTypeURL, VersionInfo: resp.GetVersionInfo(), ResponseNonce: resp.GetNonce(), Node: node,
		}))
	}

	// On connect the engine gets the token already held.
	require.NoError(t, stream.Send(&discoverygrpc.DiscoveryRequest{TypeUrl: WorkloadTokenTypeURL, Node: node}))
	resp := next()
	require.Len(t, resp.GetResources(), 1)
	assert.Equal(t, "token-a", tokenOf(t, resp.GetResources()[0]))
	ack(resp)

	// Heartbeats before half-life bring new tokens but send nothing.
	for i := 1; i <= 5; i++ {
		clock.t = start.Add(time.Duration(i) * 10 * time.Second)
		src.Set(fmt.Sprintf("token-hb-%d", i), clock.t.Add(15*time.Minute))
		s.WorkloadTokens().refresh(src)
	}
	select {
	case resp := <-responses:
		t.Fatalf("unexpected response before half-life: %d resources", len(resp.GetResources()))
	case <-time.After(300 * time.Millisecond):
	}

	// Past half-life the newest token is sent.
	clock.t = start.Add(8 * time.Minute)
	src.Set("token-b", clock.t.Add(15*time.Minute))
	s.WorkloadTokens().refresh(src)
	resp = next()
	require.Len(t, resp.GetResources(), 1)
	assert.Equal(t, "token-b", tokenOf(t, resp.GetResources()[0]))
	ack(resp)

	// A cleared token reaches the engine as an empty one.
	src.Clear()
	s.WorkloadTokens().refresh(src)
	resp = next()
	require.Len(t, resp.GetResources(), 1)
	assert.Empty(t, tokenOf(t, resp.GetResources()[0]))
}

// askToken opens a state-of-the-world stream, asks for the token type and returns the first answer.
func askToken(t *testing.T, client discoverygrpc.AggregatedDiscoveryServiceClient) (*discoverygrpc.DiscoveryResponse, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	stream, err := client.StreamAggregatedResources(ctx)
	if err != nil {
		return nil, err
	}
	if err := stream.Send(&discoverygrpc.DiscoveryRequest{TypeUrl: WorkloadTokenTypeURL, Node: &core.Node{Id: "policy-engine"}}); err != nil {
		return nil, err
	}
	return stream.Recv()
}

func TestServer_NeverSendsWorkloadTokenToUnverifiedPeer(t *testing.T) {
	src := workload.NewTokenProvider()
	src.Set("secret-token", time.Now().Add(15*time.Minute))

	t.Run("peer not in allowed_client_identities", func(t *testing.T) {
		pki := newTestPKI(t)
		s, addr := startTestServer(t, pki)
		s.WorkloadTokens().refresh(src)

		resp, err := askToken(t, dialADS(t, addr, pki, "intruder"))
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.Nil(t, resp)
	})

	t.Run("server without mutual TLS", func(t *testing.T) {
		s, addr := startTestServer(t, nil)
		s.WorkloadTokens().refresh(src)

		resp, err := askToken(t, dialADS(t, addr, nil, ""))
		require.NoError(t, err, "the type is served, so the stream stays open")
		assert.Equal(t, WorkloadTokenTypeURL, resp.GetTypeUrl())
		assert.Empty(t, resp.GetResources())
	})

	t.Run("delta stream from an allowed peer", func(t *testing.T) {
		pki := newTestPKI(t)
		s, addr := startTestServer(t, pki)
		s.WorkloadTokens().refresh(src)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		stream, err := dialADS(t, addr, pki, "policy-engine").DeltaAggregatedResources(ctx)
		require.NoError(t, err)
		require.NoError(t, stream.Send(&discoverygrpc.DeltaDiscoveryRequest{TypeUrl: WorkloadTokenTypeURL, Node: &core.Node{Id: "policy-engine"}}))
		resp, err := stream.Recv()
		require.Error(t, err)
		assert.Nil(t, resp)
	})
}
