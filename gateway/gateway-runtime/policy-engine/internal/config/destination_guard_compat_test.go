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
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/configcompat"
)

func loadPEWithDestinationGuard(t *testing.T, names ...string) (*Config, error) {
	t.Helper()
	body := ""
	for _, name := range names {
		body += fmt.Sprintf("\n[policy_engine.http_client.%s]\nenabled = true\npreset = \"public_only\"\n", name)
	}
	return Load(writePEInterpConfig(t, body))
}

func TestLoad_DestinationGuard(t *testing.T) {
	cfg, err := loadPEWithDestinationGuard(t, configcompat.DestinationGuardKey)
	require.NoError(t, err)
	assert.Equal(t, "public_only", cfg.PolicyEngine.HTTPClient.DestinationGuard.Preset)
}

// A config written before the rename keeps loading, under the new name.
func TestLoad_DestinationGuardUnderItsPreviousName(t *testing.T) {
	cfg, err := loadPEWithDestinationGuard(t, configcompat.LegacyDestinationGuardKey)
	require.NoError(t, err)
	assert.True(t, cfg.PolicyEngine.HTTPClient.DestinationGuard.Enabled)
	assert.Equal(t, "public_only", cfg.PolicyEngine.HTTPClient.DestinationGuard.Preset)
}

func TestLoad_DestinationGuardUnderBothNamesFails(t *testing.T) {
	_, err := loadPEWithDestinationGuard(t, configcompat.LegacyDestinationGuardKey, configcompat.DestinationGuardKey)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "both set")
}

// A policy parameter written against the previous name (for example
// ${config.policy_engine.http_client.ssrf.preset}) keeps resolving: the ${config}
// map holds the table under both names, whichever one the file used.
func TestLoad_DestinationGuardStaysResolvableUnderItsPreviousName(t *testing.T) {
	for _, name := range []string{configcompat.LegacyDestinationGuardKey, configcompat.DestinationGuardKey} {
		t.Run(name, func(t *testing.T) {
			cfg, err := loadPEWithDestinationGuard(t, name)
			require.NoError(t, err)
			hc, ok := cfg.PolicyEngine.RawConfig["policy_engine"].(map[string]interface{})["http_client"].(map[string]interface{})
			require.True(t, ok, "RawConfig has no policy_engine.http_client table")
			for _, key := range []string{configcompat.LegacyDestinationGuardKey, configcompat.DestinationGuardKey} {
				guard, ok := hc[key].(map[string]interface{})
				require.True(t, ok, "RawConfig has no policy_engine.http_client.%s table", key)
				assert.Equal(t, "public_only", guard["preset"], "policy_engine.http_client.%s.preset", key)
			}
		})
	}
}

// Policies keep their own outbound clients unless the operator opts in: an
// upgraded gateway's policy calls must not change by default.
func TestApplyToAllPoliciesIsOffByDefault(t *testing.T) {
	cfg, err := Load(writePEInterpConfig(t, ""))
	require.NoError(t, err)
	assert.False(t, cfg.PolicyEngine.HTTPClient.ApplyToAllPolicies)

	tmpl, err := Load(filepath.Join("..", "..", "..", "..", "configs", "config-template.toml"))
	require.NoError(t, err)
	assert.False(t, tmpl.PolicyEngine.HTTPClient.ApplyToAllPolicies, "the template must document the code default")

	on, err := Load(writePEInterpConfig(t, "\n[policy_engine.http_client]\napply_to_all_policies = true\n"))
	require.NoError(t, err)
	assert.True(t, on.PolicyEngine.HTTPClient.ApplyToAllPolicies)
}
