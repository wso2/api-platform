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
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPolicyEventsDefaults(t *testing.T) {
	pe := defaultConfig().PolicyEngine.PolicyEvents
	assert.True(t, pe.Enabled, "policy events are on by default, including on upgrade")
	assert.False(t, pe.IncludePasses, "an upgrade must add no line per passed request")
	assert.Equal(t, []string{TrafficLogSinkFile}, pe.Outputs)
	assert.Equal(t, DefaultPolicyEventsFilePath, pe.File.Path)
	assert.Equal(t, 100, pe.File.MaxSizeMB)
}

func TestNormalizePolicyEventsOutputs(t *testing.T) {
	got, err := NormalizePolicyEventsOutputs([]string{" File ", "OTEL", "http", "stdout"})
	require.NoError(t, err)
	assert.Equal(t, []string{"file", "otel", "http", "stdout"}, got)

	for name, in := range map[string][]string{
		"unknown":   {"flie"},
		"duplicate": {"file", "FILE"},
		"empty":     {},
	} {
		_, err := NormalizePolicyEventsOutputs(in)
		assert.Error(t, err, name)
	}
}

func TestValidate_PolicyEvents(t *testing.T) {
	cases := map[string]struct {
		mutate  func(*PolicyEventsConfig)
		wantErr string
	}{
		"defaults are valid without touching the disk": {mutate: func(*PolicyEventsConfig) {}},
		"disabled skips output checks": {mutate: func(pe *PolicyEventsConfig) {
			pe.Enabled = false
			pe.Outputs = []string{"nonsense"}
		}},
		"relative file path": {mutate: func(pe *PolicyEventsConfig) {
			pe.File.Path = "policy-events.log"
		}, wantErr: "policy_engine.policy_events.file"},
		"traversal in file path": {mutate: func(pe *PolicyEventsConfig) {
			pe.File.Path = "/var/log/wso2/../../etc/x.log"
		}, wantErr: "policy_engine.policy_events.file"},
		"http without endpoint": {mutate: func(pe *PolicyEventsConfig) {
			pe.Outputs = []string{"http"}
		}, wantErr: "policy_engine.policy_events.http"},
		"otel without endpoint": {mutate: func(pe *PolicyEventsConfig) {
			pe.Outputs = []string{"otel"}
			pe.OTel.Endpoint = ""
		}, wantErr: "policy_engine.policy_events.otel"},
		"unknown output": {mutate: func(pe *PolicyEventsConfig) {
			pe.Outputs = []string{"kafka"}
		}, wantErr: "kafka"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := defaultConfig()
			tc.mutate(&cfg.PolicyEngine.PolicyEvents)
			err := cfg.Validate()
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// Every key loaded from real TOML, so a mistyped koanf tag shows up as a default.
func TestLoad_PolicyEvents_KeysBindFromTOML(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "pe.log")
	path := writeOTelTOML(t, `
[policy_engine.policy_events]
enabled = true
include_passes = true
outputs = ["file", "stdout"]

[policy_engine.policy_events.file]
path = "`+logPath+`"
max_size_mb = 7
`)
	cfg, err := Load(path)
	require.NoError(t, err)
	pe := cfg.PolicyEngine.PolicyEvents
	assert.True(t, pe.IncludePasses)
	assert.Equal(t, []string{"file", "stdout"}, pe.Outputs)
	assert.Equal(t, logPath, pe.File.Path)
	assert.Equal(t, 7, pe.File.MaxSizeMB)
}
