/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestControlPlaneAuthMode_DefaultsToAPIKey(t *testing.T) {
	cp := defaultConfig().Controller.ControlPlane
	assert.Equal(t, ControlPlaneAuthAPIKey, cp.AuthMode)
	assert.False(t, cp.WorkloadMode())
	assert.Equal(t, 10*time.Second, cp.HeartbeatInterval)
	assert.Empty(t, cp.HeartbeatURL)
	assert.Empty(t, cp.CredentialFile)
	assert.Empty(t, cp.InstanceName)
}

func TestConfig_ValidateControlPlaneWorkloadMode(t *testing.T) {
	workload := func(edit func(cp *ControlPlaneConfig)) *Config {
		cfg := validConfig()
		cp := &cfg.Controller.ControlPlane
		cp.AuthMode = ControlPlaneAuthWorkload
		cp.Host, cp.Token = "", ""
		cp.HeartbeatURL = "https://amp-api:9243/api/internal/v1/workloads/heartbeat"
		cp.CredentialFile = "/secrets/gateway-controller/workload-credential"
		cp.HeartbeatInterval = 10 * time.Second
		cp.ReconnectInitial = time.Second
		cp.ReconnectMax = 5 * time.Minute
		cp.PollingInterval = 15 * time.Minute
		cp.SyncBatchSize = 50
		if edit != nil {
			edit(cp)
		}
		return cfg
	}

	require.NoError(t, workload(nil).Validate())

	tests := []struct {
		name        string
		edit        func(cp *ControlPlaneConfig)
		errContains string
	}{
		{"unknown mode", func(cp *ControlPlaneConfig) { cp.AuthMode = "oauth" }, "controlplane.auth_mode must be"},
		{"host set", func(cp *ControlPlaneConfig) { cp.Host = "cp.example.com" }, "must be empty"},
		{"token set", func(cp *ControlPlaneConfig) { cp.Token = "static" }, "must be empty"},
		{"no heartbeat url", func(cp *ControlPlaneConfig) { cp.HeartbeatURL = "" }, "controlplane.heartbeat_url"},
		{"plain http", func(cp *ControlPlaneConfig) { cp.HeartbeatURL = "http://amp-api:9243/hb" }, "controlplane.heartbeat_url"},
		{"credentials in url", func(cp *ControlPlaneConfig) { cp.HeartbeatURL = "https://u:p@amp-api:9243/hb" }, "controlplane.heartbeat_url"},
		{"no credential file", func(cp *ControlPlaneConfig) { cp.CredentialFile = " " }, "controlplane.credential_file"},
		{"interval too short", func(cp *ControlPlaneConfig) { cp.HeartbeatInterval = 0 }, "controlplane.heartbeat_interval"},
		{"instance with space", func(cp *ControlPlaneConfig) { cp.InstanceName = "gw 0" }, "controlplane.instance_name"},
		{"backoff still validated", func(cp *ControlPlaneConfig) { cp.ReconnectMax = 0 }, "controlplane.reconnect_max"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := workload(tt.edit).Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errContains)
		})
	}
}
