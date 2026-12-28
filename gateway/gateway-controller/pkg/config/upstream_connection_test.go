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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/knadh/koanf/parsers/toml/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadUpstreamConnectionConfig(t *testing.T, contents string) (RouterUpstream, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	cfg, err := LoadConfig(path)
	if err != nil {
		return RouterUpstream{}, err
	}
	return cfg.Router.Upstream, nil
}

func TestDefaultConfig_UpstreamConnection(t *testing.T) {
	upstream := defaultConfig().Router.Upstream
	assert.Equal(t, UpstreamTCPKeepalive{Enabled: true, Time: 60 * time.Second, Interval: 10 * time.Second, Probes: 3}, upstream.TCPKeepalive)
	assert.Equal(t, UpstreamConnectionPool{IdleTimeout: time.Hour}, upstream.ConnectionPool)
}

func TestLoadConfig_UpstreamConnection(t *testing.T) {
	off := defaultConfig().Router.Upstream.TCPKeepalive
	off.Enabled = false

	tests := []struct {
		name          string
		toml          string
		wantKeepalive UpstreamTCPKeepalive
		wantIdle      time.Duration
	}{
		{
			name:          "tables present but empty stay on",
			toml:          "[router.upstream.tcp_keepalive]\n[router.upstream.connection_pool]\n",
			wantKeepalive: defaultConfig().Router.Upstream.TCPKeepalive,
			wantIdle:      time.Hour,
		},
		{
			name:          "explicit off",
			toml:          "[router.upstream.tcp_keepalive]\nenabled = false\n",
			wantKeepalive: off,
			wantIdle:      time.Hour,
		},
		{
			name: "custom values",
			toml: `
[router.upstream.tcp_keepalive]
enabled = true
time = "2m"
interval = "15s"
probes = 5

[router.upstream.connection_pool]
idle_timeout = "90s"
`,
			wantKeepalive: UpstreamTCPKeepalive{Enabled: true, Time: 2 * time.Minute, Interval: 15 * time.Second, Probes: 5},
			wantIdle:      90 * time.Second,
		},
		{
			name: "bad keepalive numbers are accepted when off",
			toml: `
[router.upstream.tcp_keepalive]
enabled = false
time = "0s"
interval = "500ms"
probes = 0
`,
			wantKeepalive: UpstreamTCPKeepalive{Interval: 500 * time.Millisecond},
			wantIdle:      time.Hour,
		},
		{
			name: "largest values",
			toml: `
[router.upstream.tcp_keepalive]
time = "32767s"
interval = "32767s"
probes = 127

[router.upstream.connection_pool]
idle_timeout = "24h"
`,
			wantKeepalive: UpstreamTCPKeepalive{Enabled: true, Time: 32767 * time.Second, Interval: 32767 * time.Second, Probes: 127},
			wantIdle:      24 * time.Hour,
		},
		{
			name: "smallest values",
			toml: `
[router.upstream.tcp_keepalive]
time = "1s"
interval = "1s"
probes = 1

[router.upstream.connection_pool]
idle_timeout = "1s"
`,
			wantKeepalive: UpstreamTCPKeepalive{Enabled: true, Time: time.Second, Interval: time.Second, Probes: 1},
			wantIdle:      time.Second,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream, err := loadUpstreamConnectionConfig(t, tt.toml)
			require.NoError(t, err)
			assert.Equal(t, tt.wantKeepalive, upstream.TCPKeepalive)
			assert.Equal(t, tt.wantIdle, upstream.ConnectionPool.IdleTimeout)
		})
	}
}

func TestLoadConfig_UpstreamConnectionInvalid(t *testing.T) {
	const keepalive, pool = "router.upstream.tcp_keepalive", "router.upstream.connection_pool"
	tests := []struct {
		table, key, value string
	}{
		{keepalive, "time", `"0s"`},
		{keepalive, "time", `"-60s"`},
		{keepalive, "time", `"500ms"`},
		{keepalive, "time", `"1.5s"`},
		{keepalive, "time", `60`},
		{keepalive, "time", `"32768s"`},
		{keepalive, "interval", `"0s"`},
		{keepalive, "interval", `"-10s"`},
		{keepalive, "interval", `"500ms"`},
		{keepalive, "interval", `"1.5s"`},
		{keepalive, "interval", `10`},
		{keepalive, "interval", `"32768s"`},
		{keepalive, "probes", `0`},
		{keepalive, "probes", `-1`},
		{keepalive, "probes", `128`},
		{pool, "idle_timeout", `"0s"`},
		{pool, "idle_timeout", `"-1h"`},
		{pool, "idle_timeout", `3600`},
		{pool, "idle_timeout", `"25h"`},
	}
	for _, tt := range tests {
		t.Run(tt.key+" "+tt.value, func(t *testing.T) {
			_, err := loadUpstreamConnectionConfig(t, "["+tt.table+"]\n"+tt.key+" = "+tt.value+"\n")
			require.ErrorContains(t, err, tt.table+"."+tt.key+" must be ")
		})
	}
}

func TestLoadConfig_IdleTimeoutIsCheckedWithKeepaliveOff(t *testing.T) {
	_, err := loadUpstreamConnectionConfig(t, "[router.upstream.tcp_keepalive]\nenabled = false\n[router.upstream.connection_pool]\nidle_timeout = \"0s\"\n")
	require.ErrorContains(t, err, "router.upstream.connection_pool.idle_timeout must be ")
}

// The shipped config template states the defaults the code has. The tables are decoded into
// empty structs, not through LoadConfig, which would fill in the default for a key the
// template leaves out or misspells.
func TestConfigTemplate_UpstreamConnectionMatchesDefaults(t *testing.T) {
	k := koanf.New(".")
	require.NoError(t, k.Load(file.Provider(filepath.Join("..", "..", "..", "configs", "config-template.toml")), toml.Parser()))

	var got struct {
		TCPKeepalive   UpstreamTCPKeepalive   `koanf:"tcp_keepalive"`
		ConnectionPool UpstreamConnectionPool `koanf:"connection_pool"`
	}
	require.NoError(t, k.UnmarshalWithConf("router.upstream", &got, koanf.UnmarshalConf{
		DecoderConfig: &mapstructure.DecoderConfig{
			TagName:    "koanf",
			Result:     &got,
			DecodeHook: mapstructure.StringToTimeDurationHookFunc(),
		},
	}))

	want := defaultConfig().Router.Upstream
	assert.Equal(t, want.TCPKeepalive, got.TCPKeepalive)
	assert.Equal(t, want.ConnectionPool, got.ConnectionPool)
}
