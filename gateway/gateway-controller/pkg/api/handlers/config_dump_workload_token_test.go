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

package handlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/policyxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/workload"
)

func TestConfigDump_NeverShowsWorkloadToken(t *testing.T) {
	const token = "wl-secret-token-value"
	server := createTestAPIServer()
	tokens := workload.NewTokenProvider()
	tokens.Set(token, time.Now().Add(15*time.Minute))
	publisher := policyxds.NewWorkloadTokenPublisher(slog.Default())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go publisher.Run(ctx, tokens)
	linear, ok := publisher.GetCache().(*cache.LinearCache)
	require.True(t, ok)
	require.Eventually(t, func() bool { return len(linear.GetResources()) == 1 }, 2*time.Second, 10*time.Millisecond)

	dump, err := server.ConfigDumpJSON(slog.Default())
	require.NoError(t, err)
	assert.NotContains(t, string(dump), token)

	status, err := json.Marshal(server.GetXDSSyncStatusResponse())
	require.NoError(t, err)
	assert.NotContains(t, string(status), token)
}
