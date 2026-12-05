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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// loadTracingConfig loads a config file holding only the given [tracing] body.
func loadTracingConfig(t *testing.T, body string) (*Config, error) {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(configPath, []byte("[tracing]\n"+body+"\n"), 0o644))
	return LoadConfig(configPath)
}

func TestLoadConfig_SpanAnnotationsDefaultEmpty(t *testing.T) {
	cfg, err := loadTracingConfig(t, "")
	require.NoError(t, err)
	assert.Empty(t, cfg.TracingConfig.SpanAnnotations)
}

func TestLoadConfig_SpanAnnotationsParse(t *testing.T) {
	cfg, err := loadTracingConfig(t,
		`span_annotations = ["agent-manager/project-uid", "agent-manager/agent-uid"]`)
	require.NoError(t, err)
	assert.Equal(t, []string{"agent-manager/project-uid", "agent-manager/agent-uid"},
		cfg.TracingConfig.SpanAnnotations)
}

func TestLoadConfig_SpanAnnotationsRefusesBadLists(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name:    "empty key",
			body:    `span_annotations = ["agent-manager/agent-uid", ""]`,
			wantErr: "tracing.span_annotations[1] must not be empty",
		},
		{
			name:    "whitespace only",
			body:    `span_annotations = [" "]`,
			wantErr: `tracing.span_annotations[0] " " must not contain whitespace`,
		},
		{
			name:    "inner whitespace",
			body:    `span_annotations = ["agent manager/agent-uid"]`,
			wantErr: `tracing.span_annotations[0] "agent manager/agent-uid" must not contain whitespace`,
		},
		{
			name:    "trailing tab",
			body:    `span_annotations = ["agent-manager/agent-uid\t"]`,
			wantErr: "must not contain whitespace",
		},
		{
			name:    "duplicate key",
			body:    `span_annotations = ["agent-manager/agent-uid", "agent-manager/agent-uid"]`,
			wantErr: `tracing.span_annotations lists "agent-manager/agent-uid" more than once`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := loadTracingConfig(t, tt.body)
			require.Error(t, err)
			assert.Nil(t, cfg)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}
