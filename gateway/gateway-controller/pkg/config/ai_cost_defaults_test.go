/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shippedAICostTables returns the [ai_cost.tracking], [ai_cost.budgets], [redis] and
// [redis.tls] tables of the shipped config template, as an operator who copies them gets them.
func shippedAICostTables(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "configs", "config-template.toml"))
	require.NoError(t, err)
	var out []string
	for _, header := range []string{"[ai_cost.tracking]", "[ai_cost.budgets]", "[redis]", "[redis.tls]"} {
		var lines []string
		inBlock := false
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.TrimSpace(line) == header {
				inBlock = true
			}
			if !inBlock {
				continue
			}
			if strings.TrimSpace(line) == "" {
				break
			}
			lines = append(lines, line)
		}
		require.NotEmpty(t, lines, "the config template must carry the %s table", header)
		out = append(out, lines...)
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}

// A gateway that sets nothing counts no cost, enforces no budget and keeps its counters in
// memory: the new keys default to what gateways did before they existed.
func TestDefaultConfig_AICostAndCountersAreOff(t *testing.T) {
	cfg := defaultConfig()
	assert.False(t, cfg.AICost.Tracking.Enabled)
	assert.False(t, cfg.AICost.Budgets.Enabled)
	assert.False(t, cfg.AICost.AnyEnabled())
	assert.False(t, cfg.Redis.Enabled)
	assert.Equal(t, "localhost:6379", cfg.Redis.Address)
	assert.Equal(t, "{apip}:", cfg.Redis.KeyPrefix)
}

// The config template states the same defaults the code has (it is what an operator reads),
// and a config file that leaves these tables out gets them too.
func TestLoadConfig_AICostAndCountersTemplateMatchesTheDefaults(t *testing.T) {
	for _, name := range []string{
		"APIP_GW_AI_COST_TRACKING_ENABLED", "APIP_GW_AI_COST_BUDGETS_ENABLED",
		"APIP_GW_REDIS_ENABLED", "APIP_GW_REDIS_ADDRESS", "APIP_GW_REDIS_USERNAME", "APIP_GW_REDIS_PASSWORD",
	} {
		t.Setenv(name, "") // empty takes the template's default, whatever the shell exports
	}
	configPath := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(configPath, []byte(shippedAICostTables(t)), 0o644))
	fromTemplate, err := LoadConfig(configPath)
	require.NoError(t, err)

	omitted := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(omitted, []byte("[router.upstream.tls]\nverify_host_name = true\n"), 0o644))
	fromNothing, err := LoadConfig(omitted)
	require.NoError(t, err)

	want := defaultConfig()
	for name, got := range map[string]*Config{"template": fromTemplate, "omitted": fromNothing} {
		assert.Equal(t, want.AICost, got.AICost, name)
		assert.Equal(t, want.Redis, got.Redis, name)
	}
}
