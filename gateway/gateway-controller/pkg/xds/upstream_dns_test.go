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
	"net/url"
	"testing"
	"time"

	cluster "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	commondnsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/clusters/common/dns/v3"
	dnsclusterv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/clusters/dns/v3"
	caresv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/network/dns_resolver/cares/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// dnsTestClusters builds one cluster through each backend cluster builder.
func dnsTestClusters(t *testing.T, dns config.UpstreamDNS) map[string]*cluster.Cluster {
	t.Helper()
	routerConfig := testRouterConfig()
	routerConfig.Upstream.DNS = dns
	translator, err := NewTranslator(createTestLogger(), routerConfig, nil, testConfig())
	require.NoError(t, err)

	upstream, err := url.Parse("http://backend.example.com:8080")
	require.NoError(t, err)
	single, err := translator.createCluster("single", upstream, nil, nil, nil, "")
	require.NoError(t, err)
	weight := 50
	weighted, err := translator.createWeightedCluster("weighted", []models.Endpoint{
		{Host: "a.example.com", Port: 80, Weight: &weight},
		{Host: "b.example.com", Port: 80, Weight: &weight},
	}, nil, nil, "")
	require.NoError(t, err)

	for _, c := range []*cluster.Cluster{single, weighted} {
		require.NoError(t, c.ValidateAll(), "Envoy would reject the cluster")
	}
	return map[string]*cluster.Cluster{"single": single, "weighted": weighted}
}

// resolverOf unpacks the resolver config, wherever the cluster shape keeps it.
func resolverOf(t *testing.T, typed *core.TypedExtensionConfig) *caresv3.CaresDnsResolverConfig {
	t.Helper()
	require.NotNil(t, typed)
	assert.Equal(t, "envoy.network.dns_resolver.cares", typed.GetName())
	cares := &caresv3.CaresDnsResolverConfig{}
	require.NoError(t, typed.GetTypedConfig().UnmarshalTo(cares))
	require.NoError(t, cares.ValidateAll())
	return cares
}

// At default config a backend cluster is what it was before the settings existed, plus the
// limit on lookups per socket.
func TestApplyUpstreamDNS_Defaults(t *testing.T) {
	for name, c := range dnsTestClusters(t, config.UpstreamDNS{
		LookupFamily:  "V4_PREFERRED",
		RefreshRateMs: 5000,
		Resolver:      config.UpstreamDNSResolver{EnableSearchDomains: true, MaxQueriesPerSocket: 100},
	}) {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, cluster.Cluster_STRICT_DNS, c.GetType())
			assert.Equal(t, cluster.Cluster_V4_PREFERRED, c.GetDnsLookupFamily())
			assert.True(t, proto.Equal(
				&caresv3.CaresDnsResolverConfig{UdpMaxQueries: wrapperspb.UInt32(100)},
				resolverOf(t, c.GetTypedDnsResolverConfig())))
		})
	}
}

func TestApplyUpstreamDNS_NothingSetLeavesEnvoysResolver(t *testing.T) {
	for name, c := range dnsTestClusters(t, config.UpstreamDNS{
		Resolver: config.UpstreamDNSResolver{EnableSearchDomains: true},
	}) {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, cluster.Cluster_STRICT_DNS, c.GetType())
			assert.Equal(t, cluster.Cluster_V4_PREFERRED, c.GetDnsLookupFamily())
			assert.Nil(t, c.GetTypedDnsResolverConfig())
		})
	}
}

func TestApplyUpstreamDNS_LookupFamily(t *testing.T) {
	for _, family := range []string{"V4_PREFERRED", "V4_ONLY", "V6_ONLY", "AUTO", "ALL"} {
		t.Run(family, func(t *testing.T) {
			for _, c := range dnsTestClusters(t, config.UpstreamDNS{LookupFamily: family}) {
				assert.Equal(t, family, c.GetDnsLookupFamily().String())
			}
			for _, c := range dnsTestClusters(t, config.UpstreamDNS{LookupFamily: family, JitterMs: 100}) {
				assert.Equal(t, family, dnsClusterOf(t, c).GetDnsLookupFamily().String())
			}
		})
	}
}

func dnsClusterOf(t *testing.T, c *cluster.Cluster) *dnsclusterv3.DnsCluster {
	t.Helper()
	require.Equal(t, "envoy.cluster.dns", c.GetClusterType().GetName())
	dnsCluster := &dnsclusterv3.DnsCluster{}
	require.NoError(t, c.GetClusterType().GetTypedConfig().UnmarshalTo(dnsCluster))
	require.NoError(t, dnsCluster.ValidateAll())
	return dnsCluster
}

func TestApplyUpstreamDNS_AllSettings(t *testing.T) {
	for name, c := range dnsTestClusters(t, config.UpstreamDNS{
		LookupFamily: "V4_ONLY", RefreshRateMs: 10000, FailureRefreshRateMs: 2000, FailureRefreshMaxMs: 20000,
		JitterMs: 500, RespectTTL: true, MinTTLRefreshRateMs: 5000,
		Resolver: config.UpstreamDNSResolver{
			Servers: []string{"10.0.0.10", "[fd00::1]:5353"}, UseTCP: true, EnableSearchDomains: false, MaxQueriesPerSocket: 50,
		},
	}) {
		t.Run(name, func(t *testing.T) {
			got := dnsClusterOf(t, c)
			address := func(ip string, port uint32) *core.Address {
				return &core.Address{Address: &core.Address_SocketAddress{SocketAddress: &core.SocketAddress{
					Address: ip, PortSpecifier: &core.SocketAddress_PortValue{PortValue: port}}}}
			}
			assert.True(t, proto.Equal(&caresv3.CaresDnsResolverConfig{
				Resolvers:          []*core.Address{address("10.0.0.10", 53), address("fd00::1", 5353)},
				DnsResolverOptions: &core.DnsResolverOptions{UseTcpForDnsLookups: true, NoDefaultSearchDomain: true},
				UdpMaxQueries:      wrapperspb.UInt32(50),
			}, resolverOf(t, got.GetTypedDnsResolverConfig())))

			got.TypedDnsResolverConfig = nil
			assert.True(t, proto.Equal(&dnsclusterv3.DnsCluster{
				DnsLookupFamily: commondnsv3.DnsLookupFamily_V4_ONLY,
				DnsRefreshRate:  durationpb.New(10 * time.Second),
				DnsFailureRefreshRate: &dnsclusterv3.DnsCluster_RefreshRate{
					BaseInterval: durationpb.New(2 * time.Second), MaxInterval: durationpb.New(20 * time.Second)},
				DnsJitter:         durationpb.New(500 * time.Millisecond),
				RespectDnsTtl:     true,
				DnsMinRefreshRate: durationpb.New(5 * time.Second),
			}, got), "got %v", got)
		})
	}
}

// Envoy ignores the lookup settings of the plain cluster fields once the extension is used,
// so each refresh setting alone has to switch the cluster over.
func TestApplyUpstreamDNS_EachRefreshSettingUsesTheExtension(t *testing.T) {
	for name, dns := range map[string]config.UpstreamDNS{
		"refresh rate":         {RefreshRateMs: 10000},
		"failure refresh rate": {FailureRefreshRateMs: 2000},
		"jitter":               {JitterMs: 100},
		"TTL":                  {RespectTTL: true},
	} {
		t.Run(name, func(t *testing.T) {
			for _, c := range dnsTestClusters(t, dns) {
				assert.Equal(t, commondnsv3.DnsLookupFamily_V4_PREFERRED, dnsClusterOf(t, c).GetDnsLookupFamily())
			}
		})
	}
}
