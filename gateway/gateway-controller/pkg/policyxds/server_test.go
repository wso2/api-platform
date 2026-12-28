/*
 * Copyright (c) 2025-2026, Choreo Labs LLC. (https://choreolabs.com).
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

package policyxds

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log/slog"
	"net"
	"testing"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discoverygrpc "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/protobuf/types/known/anypb"
)

func TestServerCallbacks_OnStreamOpen(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{logger: logger}

	err := cb.OnStreamOpen(context.Background(), 123, "test-type-url")
	assert.NoError(t, err)
}

func TestServerCallbacks_OnStreamClosed(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{logger: logger, activeStreams: make(map[int64]bool)}

	node := &core.Node{Id: "test-node-id"}

	// Should not panic
	cb.OnStreamClosed(123, node)
}

func TestServerCallbacks_OnStreamRequest(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{logger: logger, activeStreams: make(map[int64]bool)}

	req := &discoverygrpc.DiscoveryRequest{
		TypeUrl:       "test-type-url",
		VersionInfo:   "v1",
		ResourceNames: []string{"resource1", "resource2"},
		Node:          &core.Node{Id: "test-node"},
	}

	err := cb.OnStreamRequest(123, req)
	assert.NoError(t, err)
}

func TestServerCallbacks_OnStreamResponse(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{logger: logger}

	req := &discoverygrpc.DiscoveryRequest{
		TypeUrl: "test-type-url",
		Node:    &core.Node{Id: "test-node"},
	}

	resp := &discoverygrpc.DiscoveryResponse{
		TypeUrl:     "test-type-url",
		VersionInfo: "v1",
		Resources:   []*anypb.Any{{TypeUrl: "test"}},
	}

	// Should not panic
	cb.OnStreamResponse(context.Background(), 123, req, resp)
}

func TestServerCallbacks_OnFetchRequest(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{logger: logger}

	req := &discoverygrpc.DiscoveryRequest{
		TypeUrl:       "test-type-url",
		ResourceNames: []string{"resource1"},
		Node:          &core.Node{Id: "test-node"},
	}

	err := cb.OnFetchRequest(context.Background(), req)
	assert.NoError(t, err)
}

func TestServerCallbacks_OnFetchResponse(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{logger: logger}

	req := &discoverygrpc.DiscoveryRequest{
		TypeUrl: "test-type-url",
		Node:    &core.Node{Id: "test-node"},
	}

	resp := &discoverygrpc.DiscoveryResponse{
		TypeUrl:     "test-type-url",
		VersionInfo: "v1",
		Resources:   []*anypb.Any{{TypeUrl: "test1"}, {TypeUrl: "test2"}},
	}

	// Should not panic
	cb.OnFetchResponse(req, resp)
}

func TestServerCallbacks_OnDeltaStreamOpen(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{logger: logger}

	err := cb.OnDeltaStreamOpen(context.Background(), 456, "delta-type-url")
	assert.NoError(t, err)
}

func TestServerCallbacks_OnDeltaStreamClosed(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{logger: logger}

	node := &core.Node{Id: "delta-test-node"}

	// Should not panic
	cb.OnDeltaStreamClosed(456, node)
}

func TestServerCallbacks_OnStreamDeltaRequest(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{logger: logger}

	req := &discoverygrpc.DeltaDiscoveryRequest{
		TypeUrl: "delta-type-url",
		Node:    &core.Node{Id: "delta-test-node"},
	}

	err := cb.OnStreamDeltaRequest(789, req)
	assert.NoError(t, err)
}

func TestServerCallbacks_OnStreamDeltaResponse(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{logger: logger}

	req := &discoverygrpc.DeltaDiscoveryRequest{
		TypeUrl: "delta-type-url",
		Node:    &core.Node{Id: "delta-test-node"},
	}

	resp := &discoverygrpc.DeltaDiscoveryResponse{
		TypeUrl:   "delta-type-url",
		Resources: []*discoverygrpc.Resource{{Name: "resource1"}, {Name: "resource2"}},
	}

	// Should not panic
	cb.OnStreamDeltaResponse(789, req, resp)
}

func TestWithMTLS(t *testing.T) {
	t.Run("enables mTLS configuration", func(t *testing.T) {
		s := &Server{}
		tlsConfig := &tls.Config{}
		opt := WithMTLS(tlsConfig, []string{"spiffe://cluster.local/ns/gw/sa/policy-engine"})
		opt(s)

		require.NotNil(t, s.mtls)
		assert.Same(t, tlsConfig, s.mtls.tlsConfig)
		assert.True(t, s.mtls.allowedIdentities["spiffe://cluster.local/ns/gw/sa/policy-engine"])
	})
}

func TestServerCallbacks_OnStreamOpen_RejectsUnauthorizedPeer(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{
		logger:            logger,
		allowedIdentities: map[string]bool{"spiffe://cluster.local/ns/gw/sa/policy-engine": true},
	}

	// No peer/TLS info in a bare background context -- must be rejected,
	// not silently allowed through, once an identity allowlist is configured.
	err := cb.OnStreamOpen(context.Background(), 999, "test-type-url")
	assert.Error(t, err)
}

// peerContext returns a context carrying a verified TLS peer whose client
// certificate presents the given identity (Subject CommonName).
func peerContext(identity string) context.Context {
	cert := &x509.Certificate{Subject: pkix.Name{CommonName: identity}}
	return peer.NewContext(context.Background(), &peer.Peer{
		Addr: &net.TCPAddr{},
		AuthInfo: credentials.TLSInfo{
			State: tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}},
		},
	})
}

// Every stream/fetch entry point (SotW, delta and REST fetch) must enforce
// the identity allowlist, not only OnStreamOpen.
func TestServerCallbacks_AllEntryPoints_EnforcePeerIdentity(t *testing.T) {
	const allowed = "spiffe://cluster.local/ns/gw/sa/policy-engine"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cb := &serverCallbacks{
		logger:            logger,
		allowedIdentities: map[string]bool{allowed: true},
	}
	req := &discoverygrpc.DiscoveryRequest{TypeUrl: "test-type-url"}

	entryPoints := map[string]func(ctx context.Context) error{
		"OnStreamOpen": func(ctx context.Context) error {
			return cb.OnStreamOpen(ctx, 1, "test-type-url")
		},
		"OnDeltaStreamOpen": func(ctx context.Context) error {
			return cb.OnDeltaStreamOpen(ctx, 2, "test-type-url")
		},
		"OnFetchRequest": func(ctx context.Context) error {
			return cb.OnFetchRequest(ctx, req)
		},
	}

	for name, call := range entryPoints {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, call(context.Background()), "no peer info must be rejected")
			assert.Error(t, call(peerContext("spiffe://cluster.local/ns/other/sa/intruder")), "unlisted identity must be rejected")
			assert.NoError(t, call(peerContext(allowed)), "allowlisted identity must be accepted")
		})
	}
}
