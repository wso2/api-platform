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
	"fmt"
	"time"

	cluster "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	commondnsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/clusters/common/dns/v3"
	dnsclusterv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/clusters/dns/v3"
	caresv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/network/dns_resolver/cares/v3"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
)

const (
	// Extension names as registered in Envoy.
	dnsClusterExtensionName  = "envoy.cluster.dns"
	caresResolverExtension   = "envoy.network.dns_resolver.cares"
	envoyDefaultDNSRefreshMs = 5000
)

// applyUpstreamDNS sets how Envoy looks up the host names of a backend cluster, from
// router.upstream.dns.
//
// The cluster stays a plain STRICT_DNS one until a refresh setting differs from Envoy's
// default. The refresh fields of that type are deprecated and log a warning per cluster,
// so from then on it is the equivalent envoy.cluster.dns extension, which is also the only
// one that can bound the TTL.
func (t *Translator) applyUpstreamDNS(c *cluster.Cluster) error {
	dns := t.routerConfig.Upstream.DNS

	// The default includes AAAA so IPv6-only host names resolve (otherwise 503 UH).
	family := dns.LookupFamily
	if family == "" {
		family = config.DNSLookupFamilyV4Preferred
	}
	resolver, err := upstreamDNSResolver(dns.Resolver)
	if err != nil {
		return err
	}

	if !customDNSRefresh(dns) {
		c.ClusterDiscoveryType = &cluster.Cluster_Type{Type: cluster.Cluster_STRICT_DNS}
		c.DnsLookupFamily = cluster.Cluster_DnsLookupFamily(cluster.Cluster_DnsLookupFamily_value[family])
		c.TypedDnsResolverConfig = resolver
		return nil
	}

	dnsCluster := &dnsclusterv3.DnsCluster{
		DnsLookupFamily:        commondnsv3.DnsLookupFamily(commondnsv3.DnsLookupFamily_value[family]),
		RespectDnsTtl:          dns.RespectTTL,
		DnsRefreshRate:         optionalMs(dns.RefreshRateMs),
		DnsJitter:              optionalMs(dns.JitterMs),
		DnsMinRefreshRate:      optionalMs(dns.MinTTLRefreshRateMs),
		TypedDnsResolverConfig: resolver,
	}
	if dns.FailureRefreshRateMs != 0 {
		dnsCluster.DnsFailureRefreshRate = &dnsclusterv3.DnsCluster_RefreshRate{
			BaseInterval: optionalMs(dns.FailureRefreshRateMs),
			MaxInterval:  optionalMs(dns.FailureRefreshMaxMs),
		}
	}
	typed, err := anypb.New(dnsCluster)
	if err != nil {
		return fmt.Errorf("failed to marshal the DNS cluster config: %w", err)
	}
	c.DnsLookupFamily = cluster.Cluster_AUTO // Unset: the extension carries it.
	c.ClusterDiscoveryType = &cluster.Cluster_ClusterType{
		ClusterType: &cluster.Cluster_CustomClusterType{Name: dnsClusterExtensionName, TypedConfig: typed},
	}
	return nil
}

// customDNSRefresh reports whether any setting changes when Envoy repeats a lookup.
func customDNSRefresh(dns config.UpstreamDNS) bool {
	return (dns.RefreshRateMs != 0 && dns.RefreshRateMs != envoyDefaultDNSRefreshMs) ||
		dns.FailureRefreshRateMs != 0 || dns.JitterMs != 0 || dns.RespectTTL
}

// upstreamDNSResolver builds the resolver config, or nil for Envoy's default resolver when
// nothing is set. Envoy shares one resolver between clusters whose config is identical, so
// setting it on every cluster costs no extra memory.
func upstreamDNSResolver(cfg config.UpstreamDNSResolver) (*core.TypedExtensionConfig, error) {
	if len(cfg.Servers) == 0 && !cfg.UseTCP && cfg.EnableSearchDomains && cfg.MaxQueriesPerSocket == 0 {
		return nil, nil
	}

	cares := &caresv3.CaresDnsResolverConfig{}
	if cfg.UseTCP || !cfg.EnableSearchDomains {
		cares.DnsResolverOptions = &core.DnsResolverOptions{
			UseTcpForDnsLookups:   cfg.UseTCP,
			NoDefaultSearchDomain: !cfg.EnableSearchDomains,
		}
	}
	if cfg.MaxQueriesPerSocket != 0 {
		cares.UdpMaxQueries = wrapperspb.UInt32(cfg.MaxQueriesPerSocket)
	}
	servers, err := cfg.ServerAddresses()
	if err != nil {
		return nil, fmt.Errorf("invalid upstream DNS server: %w", err)
	}
	for _, server := range servers {
		cares.Resolvers = append(cares.Resolvers, &core.Address{
			Address: &core.Address_SocketAddress{SocketAddress: &core.SocketAddress{
				Address:       server.Addr().String(),
				PortSpecifier: &core.SocketAddress_PortValue{PortValue: uint32(server.Port())},
			}},
		})
	}

	typed, err := anypb.New(cares)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal the DNS resolver config: %w", err)
	}
	return &core.TypedExtensionConfig{Name: caresResolverExtension, TypedConfig: typed}, nil
}

// optionalMs converts milliseconds to a duration, leaving the field unset for 0.
func optionalMs(ms uint32) *durationpb.Duration {
	if ms == 0 {
		return nil
	}
	return durationpb.New(time.Duration(ms) * time.Millisecond)
}
