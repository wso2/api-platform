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
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
)

// A gateway that sets nothing must keep looking names up as it did before the settings
// existed. The socket limit is the one deliberate difference.
func TestUpstreamDNS_Defaults(t *testing.T) {
	assert.Equal(t, UpstreamDNS{
		LookupFamily:  "V4_PREFERRED",
		RefreshRateMs: 5000,
		Resolver:      UpstreamDNSResolver{EnableSearchDomains: true, MaxQueriesPerSocket: 100},
	}, defaultConfig().Router.Upstream.DNS)
	require.NoError(t, defaultConfig().Router.Upstream.DNS.validate())
}

// The config template states the same defaults the code has: it is what an operator reads.
func TestUpstreamDNS_TemplateMatchesTheDefaults(t *testing.T) {
	template, err := os.ReadFile(filepath.Join("..", "..", "..", "configs", "config-template.toml"))
	require.NoError(t, err)
	_, tables, found := strings.Cut(string(template), "\n[router.upstream.dns]\n")
	require.True(t, found)
	tables, _, found = strings.Cut(tables, "\n[router.http_listener]\n")
	require.True(t, found)

	file := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(file, []byte("[router.upstream.dns]\n"+tables), 0o600))
	cfg, err := LoadConfig(file)
	require.NoError(t, err)
	want := defaultConfig().Router.Upstream.DNS
	want.Resolver.Servers = []string{}
	assert.Equal(t, want, cfg.Router.Upstream.DNS)
}

func TestUpstreamDNS_LoadFromFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(file, []byte(`
[router.upstream.dns]
lookup_family = "V4_ONLY"
refresh_rate_ms = 10000
failure_refresh_rate_ms = 2000
failure_refresh_max_ms = 20000
jitter_ms = 500
respect_ttl = true
min_ttl_refresh_rate_ms = 5000

[router.upstream.dns.resolver]
servers = ["10.0.0.10", "[fd00::1]:5353"]
use_tcp = true
enable_search_domains = false
max_queries_per_socket = 0
`), 0o600))
	cfg, err := LoadConfig(file)
	require.NoError(t, err)
	assert.Equal(t, UpstreamDNS{
		LookupFamily: "V4_ONLY", RefreshRateMs: 10000, FailureRefreshRateMs: 2000, FailureRefreshMaxMs: 20000,
		JitterMs: 500, RespectTTL: true, MinTTLRefreshRateMs: 5000,
		Resolver: UpstreamDNSResolver{Servers: []string{"10.0.0.10", "[fd00::1]:5353"}, UseTCP: true},
	}, cfg.Router.Upstream.DNS)
}

// Search domains are on unless turned off, whether the key or the whole table is missing.
func TestUpstreamDNS_SearchDomainsStayOnWhenNotSet(t *testing.T) {
	for name, content := range map[string]string{
		"missing table": "[router.upstream.tls]\nverify_host_name = true\n",
		"empty table":   "[router.upstream.dns.resolver]\n",
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "config.toml")
			require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
			cfg, err := LoadConfig(file)
			require.NoError(t, err)
			assert.True(t, cfg.Router.Upstream.DNS.Resolver.EnableSearchDomains)
		})
	}
}

func TestConfig_ValidateUpstreamDNS(t *testing.T) {
	tooLong := constants.MaxReasonableTimeoutMs + 1
	tests := []struct {
		name        string
		change      func(*UpstreamDNS)
		errContains string // empty = valid
	}{
		{"every lookup family", func(d *UpstreamDNS) { d.LookupFamily = "ALL" }, ""},
		{"unknown lookup family", func(d *UpstreamDNS) { d.LookupFamily = "v4_only" }, "lookup_family must be one of"},
		{"empty lookup family", func(d *UpstreamDNS) { d.LookupFamily = "" }, "lookup_family must be one of"},
		{"shortest refresh", func(d *UpstreamDNS) { d.RefreshRateMs = 1000 }, ""},
		{"zero refresh", func(d *UpstreamDNS) { d.RefreshRateMs = 0 }, "refresh_rate_ms must be between"},
		{"refresh too short", func(d *UpstreamDNS) { d.RefreshRateMs = 999 }, "refresh_rate_ms must be between"},
		{"refresh too long", func(d *UpstreamDNS) { d.RefreshRateMs = tooLong }, "refresh_rate_ms must be between"},
		{"failure refresh without maximum", func(d *UpstreamDNS) { d.FailureRefreshRateMs = 2000 }, ""},
		{"failure refresh too short", func(d *UpstreamDNS) { d.FailureRefreshRateMs = 1 }, "failure_refresh_rate_ms must be between"},
		{"failure maximum alone", func(d *UpstreamDNS) { d.FailureRefreshMaxMs = 2000 }, "needs failure_refresh_rate_ms"},
		{"failure maximum below first interval", func(d *UpstreamDNS) { d.FailureRefreshRateMs, d.FailureRefreshMaxMs = 3000, 2000 }, "must not be below"},
		{"jitter too long", func(d *UpstreamDNS) { d.JitterMs = tooLong }, "jitter_ms must not exceed"},
		{"TTL lower bound", func(d *UpstreamDNS) { d.RespectTTL, d.MinTTLRefreshRateMs = true, 1000 }, ""},
		{"TTL lower bound too short", func(d *UpstreamDNS) { d.RespectTTL, d.MinTTLRefreshRateMs = true, 500 }, "min_ttl_refresh_rate_ms must be between"},
		{"TTL lower bound without TTL", func(d *UpstreamDNS) { d.MinTTLRefreshRateMs = 5000 }, "needs respect_ttl"},
		{"no socket limit", func(d *UpstreamDNS) { d.Resolver.MaxQueriesPerSocket = 0 }, ""},
		{"largest socket limit", func(d *UpstreamDNS) { d.Resolver.MaxQueriesPerSocket = math.MaxInt32 }, ""},
		{"socket limit too large", func(d *UpstreamDNS) { d.Resolver.MaxQueriesPerSocket = math.MaxInt32 + 1 }, "max_queries_per_socket must not exceed"},
		{"servers", func(d *UpstreamDNS) {
			d.Resolver.Servers = []string{"10.0.0.10", "10.0.0.11:5353", "fd00::1", "[fd00::1]:53"}
		}, ""},
		{"host name as server", func(d *UpstreamDNS) { d.Resolver.Servers = []string{"dns.example.com"} }, "resolver.servers"},
		{"empty server", func(d *UpstreamDNS) { d.Resolver.Servers = []string{""} }, "resolver.servers"},
		{"server port 0", func(d *UpstreamDNS) { d.Resolver.Servers = []string{"10.0.0.10:0"} }, "resolver.servers"},
		{"unspecified server", func(d *UpstreamDNS) { d.Resolver.Servers = []string{"0.0.0.0"} }, "resolver.servers"},
		{"server with a zone", func(d *UpstreamDNS) { d.Resolver.Servers = []string{"fe80::1%eth0"} }, "resolver.servers"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.change(&cfg.Router.Upstream.DNS)
			err := cfg.Validate()
			if tt.errContains == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tt.errContains)
			}
		})
	}
}
