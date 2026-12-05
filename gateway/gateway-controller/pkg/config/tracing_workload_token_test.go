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

func TestTracingSendWorkloadToken_OffByDefault(t *testing.T) {
	assert.False(t, defaultConfig().TracingConfig.SendWorkloadToken)
}

func TestTracingSendWorkloadToken_OnlyInWorkloadMode(t *testing.T) {
	apiKeyMode := validConfig()
	apiKeyMode.TracingConfig.SendWorkloadToken = true
	err := apiKeyMode.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tracing.send_workload_token")

	workloadMode := validConfig()
	workloadMode.TracingConfig.Enabled = false
	workloadMode.TracingConfig.SendWorkloadToken = true
	cp := &workloadMode.Controller.ControlPlane
	cp.AuthMode = ControlPlaneAuthWorkload
	cp.Host, cp.Token = "", ""
	cp.HeartbeatURL = "https://amp-api:9243/api/internal/v1/workloads/heartbeat"
	cp.CredentialFile = "/secrets/gateway-controller/workload-credential"
	cp.HeartbeatInterval = 10 * time.Second
	cp.ReconnectInitial = time.Second
	cp.ReconnectMax = 5 * time.Minute
	cp.PollingInterval = 15 * time.Minute
	cp.SyncBatchSize = 50
	assert.NoError(t, workloadMode.Validate(), "the controller's own tracing may stay off")
}
