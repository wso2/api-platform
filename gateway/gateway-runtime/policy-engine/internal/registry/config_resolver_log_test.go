/*
 * Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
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

package registry

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The debug level can be switched on in a running engine, and a policy's system parameters
// include passwords and keys from config.toml.
func TestConfigResolver_LogsNoValues(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	resolver, err := NewConfigResolver(map[string]interface{}{
		"redis": map[string]interface{}{"host": "redis.local", "password": "s3cret"},
	})
	require.NoError(t, err)
	for input, want := range map[string]string{
		"${config.redis.password}":                                 "s3cret",
		"redis://:${config.redis.password}@${config.redis.host}/0": "redis://:s3cret@redis.local/0",
	} {
		got, err := resolver.ResolveValue(input)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}

	assert.Contains(t, log.String(), "config.redis.password", "the reference is logged")
	assert.NotContains(t, log.String(), "s3cret")
}
