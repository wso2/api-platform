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

package publishers

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
)

// captureWarnings swaps the default slog logger for one writing WARN and above to a
// buffer for the duration of the test.
func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// enabledLogConfig enables traffic logging on stdout (nothing is published, so nothing is
// written) — a file sink would add its own directory-permission warning.
func enabledLogConfig(exclude ...string) *config.TrafficLoggingConfig {
	return &config.TrafficLoggingConfig{
		Enabled:       true,
		Outputs:       []string{config.TrafficLogSinkStdout},
		ExcludeFields: exclude,
	}
}

func TestNewLog_WarnsWhenExcludeFieldsDropsAuditFields(t *testing.T) {
	buf := captureWarnings(t)

	l, err := NewLog(enabledLogConfig("requestHeaders.cookie", "auth", "decision.deniedBy", "latencies", "eventId"))
	require.NoError(t, err)
	require.NotNil(t, l)

	out := buf.String()
	assert.Equal(t, 1, strings.Count(out, "level=WARN"), "one warning, not one per field: %s", out)
	assert.Contains(t, out, "audit trail is degraded")
	assert.Contains(t, out, "excluded=\"[auth decision.deniedBy eventId]\"")
	assert.NotContains(t, out, "latencies")
	assert.NotContains(t, out, "requestHeaders.cookie")
}

func TestNewLog_NoWarningWithoutAuditExclusions(t *testing.T) {
	buf := captureWarnings(t)

	_, err := NewLog(enabledLogConfig("requestHeaders.cookie", "latencies", "properties.env"))
	require.NoError(t, err)
	assert.Empty(t, buf.String())

	// Disabled traffic logging writes no line, so there is no trail to degrade.
	_, err = NewLog(&config.TrafficLoggingConfig{ExcludeFields: []string{"auth"}})
	require.NoError(t, err)
	assert.Empty(t, buf.String())
}

func TestExcludedAuditFields(t *testing.T) {
	for _, name := range []string{"eventId", "seq", "gateway", "auth", "decision", "guardrail", "ai", "mcp", "a2a", "graphql", "subscription", "error", "errorType"} {
		assert.Equal(t, []string{name}, excludedAuditFields([]string{name}), name)
		assert.Contains(t, trafficLogFieldClearers, name, "audit field %q is not a TrafficLogEvent key", name)
	}
	assert.Equal(t, []string{"auth.tokenId", "error.summary"}, excludedAuditFields([]string{"auth.tokenId", "authx", "error.summary"}))
	assert.Equal(t, []string{"client", "client.peerIp"}, excludedAuditFields([]string{"client", "client.ip", "client.peerIp", "client.userAgent"}))
	assert.Nil(t, excludedAuditFields(nil))
}
