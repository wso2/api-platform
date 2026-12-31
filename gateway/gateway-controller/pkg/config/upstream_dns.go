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

package config

import (
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
)

// DNSLookupFamilyV4Preferred looks up IPv4 addresses, then IPv6 ones if there are none.
const DNSLookupFamilyV4Preferred = "V4_PREFERRED"

// dnsLookupFamilies are the accepted router.upstream.dns.lookup_family values, spelled as
// Envoy spells them.
var dnsLookupFamilies = []string{DNSLookupFamilyV4Preferred, "V4_ONLY", "V6_ONLY", "AUTO", "ALL"}

const (
	// minDNSRefreshMs keeps a mistyped interval from flooding the DNS servers. Envoy also
	// requires at least this much for the TTL lower bound.
	minDNSRefreshMs = 1000
	defaultDNSPort  = 53
)

// validate rejects any value Envoy would refuse. All backend clusters share these
// settings, so a bad one must stop the controller at startup instead of making Envoy
// reject the configuration of every API.
func (d UpstreamDNS) validate() error {
	const prefix = "router.upstream.dns."

	if !slices.Contains(dnsLookupFamilies, d.LookupFamily) {
		return fmt.Errorf("%slookup_family must be one of %s, got: %q",
			prefix, strings.Join(dnsLookupFamilies, ", "), d.LookupFamily)
	}

	for _, f := range []struct {
		key      string
		value    uint32
		optional bool // 0 turns the setting off
	}{
		{"refresh_rate_ms", d.RefreshRateMs, false},
		{"failure_refresh_rate_ms", d.FailureRefreshRateMs, true},
		{"failure_refresh_max_ms", d.FailureRefreshMaxMs, true},
		{"min_ttl_refresh_rate_ms", d.MinTTLRefreshRateMs, true},
	} {
		if f.optional && f.value == 0 {
			continue
		}
		if f.value < minDNSRefreshMs || f.value > constants.MaxReasonableTimeoutMs {
			return fmt.Errorf("%s%s must be between %d and %d, got: %d",
				prefix, f.key, minDNSRefreshMs, constants.MaxReasonableTimeoutMs, f.value)
		}
	}

	if d.FailureRefreshMaxMs != 0 {
		if d.FailureRefreshRateMs == 0 {
			return fmt.Errorf("%sfailure_refresh_max_ms needs failure_refresh_rate_ms to be set", prefix)
		}
		if d.FailureRefreshMaxMs < d.FailureRefreshRateMs {
			return fmt.Errorf("%sfailure_refresh_max_ms (%d) must not be below failure_refresh_rate_ms (%d)",
				prefix, d.FailureRefreshMaxMs, d.FailureRefreshRateMs)
		}
	}
	if d.JitterMs > constants.MaxReasonableTimeoutMs {
		return fmt.Errorf("%sjitter_ms must not exceed %d, got: %d",
			prefix, constants.MaxReasonableTimeoutMs, d.JitterMs)
	}
	if d.MinTTLRefreshRateMs != 0 && !d.RespectTTL {
		return fmt.Errorf("%smin_ttl_refresh_rate_ms needs respect_ttl = true", prefix)
	}

	// Envoy's DNS client reads the limit as a signed 32-bit number and ignores a negative
	// one, so a larger value would silently mean "no limit".
	if d.Resolver.MaxQueriesPerSocket > math.MaxInt32 {
		return fmt.Errorf("%sresolver.max_queries_per_socket must not exceed %d, got: %d",
			prefix, math.MaxInt32, d.Resolver.MaxQueriesPerSocket)
	}
	if _, err := d.Resolver.ServerAddresses(); err != nil {
		return fmt.Errorf("%sresolver.servers: %w", prefix, err)
	}
	return nil
}

// ServerAddresses parses Servers, giving port 53 to an entry that names none.
func (r UpstreamDNSResolver) ServerAddresses() ([]netip.AddrPort, error) {
	addresses := make([]netip.AddrPort, 0, len(r.Servers))
	for _, server := range r.Servers {
		server = strings.TrimSpace(server)
		address, err := netip.ParseAddrPort(server)
		if err != nil {
			ip, ipErr := netip.ParseAddr(server)
			if ipErr != nil {
				return nil, fmt.Errorf("%q is not an IP address or IP:port", server)
			}
			address = netip.AddrPortFrom(ip, defaultDNSPort)
		}
		if address.Port() == 0 || address.Addr().IsUnspecified() || address.Addr().Zone() != "" {
			return nil, fmt.Errorf("%q is not a usable DNS server address", server)
		}
		addresses = append(addresses, address)
	}
	return addresses, nil
}
