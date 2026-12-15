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

package xds

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"net"
	"testing"

	discoverygrpc "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
)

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

// Every stream/fetch entry point (SotW, delta and REST fetch, which SDS also
// uses) must enforce the identity allowlist, not only OnStreamOpen.
func TestServerCallbacks_AllEntryPoints_EnforcePeerIdentity(t *testing.T) {
	const allowed = "spiffe://cluster.local/ns/gw/sa/router"
	cb := NewServerCallbacks(createTestLogger(), nil, map[string]bool{allowed: true})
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

func TestServerCallbacks_NoAllowlist_SkipsPeerCheck(t *testing.T) {
	cb := NewServerCallbacks(createTestLogger(), nil, nil)
	ctx := context.Background()

	assert.NoError(t, cb.OnStreamOpen(ctx, 1, "test-type-url"))
	assert.NoError(t, cb.OnDeltaStreamOpen(ctx, 2, "test-type-url"))
	assert.NoError(t, cb.OnFetchRequest(ctx, &discoverygrpc.DiscoveryRequest{TypeUrl: "test-type-url"}))
}
