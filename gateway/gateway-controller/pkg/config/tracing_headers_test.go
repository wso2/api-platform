/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseTracingHeaders(t *testing.T) {
	bearer := []TracingHeader{{Name: "authorization", Value: "Bearer x"}}
	cases := map[string]struct {
		raw  string
		want []TracingHeader
	}{
		"space in value":       {"Authorization=Bearer x", bearer},
		"escaped space":        {"Authorization=Bearer%20x", bearer},
		"spaces trimmed":       {" Authorization = Bearer x ", bearer},
		"two pairs":            {"x-tenant=acme,Authorization=Bearer x", []TracingHeader{{"authorization", "Bearer x"}, {"x-tenant", "acme"}}},
		"missing equals":       {"garbage,Authorization=Bearer x", bearer},
		"bad name":             {"bad name=v,Authorization=Bearer x", bearer},
		"bad escape":           {"x-bad=%zz,Authorization=Bearer x", bearer},
		"newline in name":      {"x-\nbad=v,Authorization=Bearer x", bearer},
		"empty name":           {"=v,Authorization=Bearer x", bearer},
		"non-ASCII name":       {"x-tenänt=v,Authorization=Bearer x", bearer},
		"value with equals":    {"Authorization=Bearer a=b", []TracingHeader{{"authorization", "Bearer a=b"}}},
		"later duplicate wins": {"Authorization=Bearer old,authorization=Bearer x", bearer},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := parseTracingHeaders(tc.raw)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseTracingHeaders_RefusesCRLF(t *testing.T) {
	for _, raw := range []string{"Authorization=Bearer%0D%0Ax", "Authorization=Bearer\nx", "Authorization=a%0Ab"} {
		_, err := parseTracingHeaders(raw)
		require.Error(t, err, raw)
		assert.NotContains(t, err.Error(), "Bearer", "the value must not appear in the error")
	}
}

func TestTracingHeadersFromEnv(t *testing.T) {
	t.Run("traces variable wins", func(t *testing.T) {
		t.Setenv(EnvOTLPTracesHeaders, "Authorization=Bearer traces")
		t.Setenv(EnvOTLPHeaders, "Authorization=Bearer general,x-other=1")
		got, err := tracingHeadersFromEnv()
		require.NoError(t, err)
		assert.Equal(t, []TracingHeader{{"authorization", "Bearer traces"}}, got)
	})
	t.Run("general variable as fallback", func(t *testing.T) {
		t.Setenv(EnvOTLPTracesHeaders, " ")
		t.Setenv(EnvOTLPHeaders, "Authorization=Bearer general")
		got, err := tracingHeadersFromEnv()
		require.NoError(t, err)
		assert.Equal(t, []TracingHeader{{"authorization", "Bearer general"}}, got)
	})
	t.Run("neither set", func(t *testing.T) {
		t.Setenv(EnvOTLPTracesHeaders, "")
		t.Setenv(EnvOTLPHeaders, "")
		got, err := tracingHeadersFromEnv()
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func TestLoadConfig_TracingHeaders(t *testing.T) {
	load := func(t *testing.T, enabled string) (*Config, error) {
		configPath := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte("[tracing]\nenabled = "+enabled+"\n"), 0o644))
		return LoadConfig(configPath)
	}
	t.Setenv(EnvOTLPTracesHeaders, "Authorization=Bearer%20x")

	cfg, err := load(t, "true")
	require.NoError(t, err)
	assert.Equal(t, []TracingHeader{{"authorization", "Bearer x"}}, cfg.TracingConfig.Headers)

	cfg, err = load(t, "false")
	require.NoError(t, err)
	assert.Empty(t, cfg.TracingConfig.Headers, "headers are read only when tracing is on")

	t.Setenv(EnvOTLPTracesHeaders, "Authorization=Bearer%0Ax")
	_, err = load(t, "true")
	require.Error(t, err)
}
