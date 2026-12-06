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

package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/policyxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/workload"
)

func TestStartWorkloadTokenPublisher_RunsWithControllerTracingOff(t *testing.T) {
	cfg := &config.Config{TracingConfig: config.TracingConfig{Enabled: false, SendWorkloadToken: true}}
	cfg.Controller.PolicyServer.TLS.Enabled = true
	tokens := workload.NewTokenProvider()
	tokens.Set("workload-token", time.Now().Add(15*time.Minute))
	publisher := policyxds.NewWorkloadTokenPublisher(slog.Default())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	require.True(t, startWorkloadTokenPublisher(ctx, cfg, publisher, tokens))
	linear, ok := publisher.GetCache().(*cache.LinearCache)
	require.True(t, ok)
	assert.Eventually(t, func() bool { return len(linear.GetResources()) == 1 }, 2*time.Second, 10*time.Millisecond)
}

func TestStartWorkloadTokenPublisher_StaysOffWithoutSettingOrProvider(t *testing.T) {
	publisher := policyxds.NewWorkloadTokenPublisher(slog.Default())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	off := &config.Config{TracingConfig: config.TracingConfig{Enabled: true, SendWorkloadToken: false}}
	assert.False(t, startWorkloadTokenPublisher(ctx, off, publisher, workload.NewTokenProvider()))

	apiKeyMode := &config.Config{TracingConfig: config.TracingConfig{SendWorkloadToken: true}}
	assert.False(t, startWorkloadTokenPublisher(ctx, apiKeyMode, publisher, nil))
}
