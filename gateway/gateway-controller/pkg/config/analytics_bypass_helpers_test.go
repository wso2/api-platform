/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestConfig_CorrelationStoreDisabled(t *testing.T) {
	var nilCfg *Config
	assert.True(t, nilCfg.CorrelationStoreDisabled())
	assert.False(t, (&Config{}).CorrelationStoreDisabled())
	assert.False(t, (&Config{Collector: CollectorConfig{CorrelationStore: CollectorCorrelationStoreConfig{Mode: "auto"}}}).CorrelationStoreDisabled())
	assert.False(t, (&Config{Collector: CollectorConfig{CorrelationStore: CollectorCorrelationStoreConfig{Mode: "on"}}}).CorrelationStoreDisabled())
	assert.True(t, (&Config{Collector: CollectorConfig{CorrelationStore: CollectorCorrelationStoreConfig{Mode: " OFF "}}}).CorrelationStoreDisabled())
}

func TestConfig_PolicyEngineServerMode(t *testing.T) {
	var nilCfg *Config
	assert.Equal(t, "", nilCfg.PolicyEngineServerMode())
	assert.Equal(t, "", (&Config{}).PolicyEngineServerMode())
	assert.Equal(t, "tcp", (&Config{PolicyEngine: map[string]interface{}{"server": map[string]interface{}{"mode": " TCP "}}}).PolicyEngineServerMode())
	assert.Equal(t, "uds", (&Config{PolicyEngine: map[string]interface{}{"server": map[string]interface{}{"mode": "uds"}}}).PolicyEngineServerMode())
}

func TestConfig_HandleUpstreamFaultsEnabled(t *testing.T) {
	var nilCfg *Config
	assert.False(t, nilCfg.HandleUpstreamFaultsEnabled())
	assert.False(t, (&Config{}).HandleUpstreamFaultsEnabled())
	assert.False(t, (&Config{PolicyEngine: map[string]interface{}{"fault_policies": map[string]interface{}{"handle_upstream_faults": false}}}).HandleUpstreamFaultsEnabled())
	assert.True(t, (&Config{PolicyEngine: map[string]interface{}{"fault_policies": map[string]interface{}{"handle_upstream_faults": true}}}).HandleUpstreamFaultsEnabled())
	assert.True(t, (&Config{PolicyEngine: map[string]interface{}{"fault_policies": map[string]interface{}{"handle_upstream_faults": "true"}}}).HandleUpstreamFaultsEnabled())
	assert.False(t, (&Config{PolicyEngine: map[string]interface{}{"fault_policies": map[string]interface{}{"handle_upstream_faults": "false"}}}).HandleUpstreamFaultsEnabled())
	assert.True(t, (&Config{PolicyEngine: map[string]interface{}{"fault_policies": "invalid"}}).HandleUpstreamFaultsEnabled())
	assert.True(t, (&Config{PolicyEngine: map[string]interface{}{"fault_policies": map[string]interface{}{"handle_upstream_faults": 123}}}).HandleUpstreamFaultsEnabled())
}
