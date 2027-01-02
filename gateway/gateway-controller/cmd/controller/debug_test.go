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

package main

import (
	"bytes"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/common/debugapi"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/logger"
)

// debugSocketPath returns a path short enough for a unix socket on every platform.
func debugSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dbg")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "debug.sock")
}

func debugSocketConfig(enabled bool) *config.Config {
	cfg := &config.Config{}
	cfg.Controller.DebugSocket.Enabled = enabled
	return cfg
}

func runDebug(path string, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	command := debugapi.Command{Program: "controller", SocketPath: path, Stdout: &out, Stderr: &errOut}
	code = command.Run(append([]string{"debug"}, args...))
	return code, out.String(), errOut.String()
}

func TestStartDebugServer(t *testing.T) {
	path := debugSocketPath(t)
	level := debugapi.NewLogLevel(slog.LevelInfo)
	t.Cleanup(func() { level.Reset() })
	server := startDebugServer(debugSocketConfig(true), level, path)
	require.NotNil(t, server)
	t.Cleanup(func() { server.Close() })

	// A logger made before the change follows it.
	logger := logger.NewLogger(logger.Config{Leveler: level})
	require.False(t, logger.Enabled(t.Context(), slog.LevelDebug))
	code, stdout, stderr := runDebug(path, "log-level", "set", "debug", "--for", "5m")
	require.Zero(t, code, stderr)
	assert.Contains(t, stdout, "Log level: debug until ")
	assert.True(t, logger.Enabled(t.Context(), slog.LevelDebug))
	code, _, stderr = runDebug(path, "log-level", "reset")
	require.Zero(t, code, stderr)
	assert.False(t, logger.Enabled(t.Context(), slog.LevelDebug))

	// The configuration is not loaded until the process sets the dump.
	code, _, stderr = runDebug(path, "config", "dump")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "not loaded yet")
	server.SetConfigDump(func(showValues bool) ([]byte, error) { return []byte(`{"apis":[]}`), nil })
	code, stdout, stderr = runDebug(path, "config", "dump")
	require.Zero(t, code, stderr)
	assert.JSONEq(t, `{"apis":[]}`, stdout)
}

func TestStartDebugServer_Disabled(t *testing.T) {
	path := debugSocketPath(t)
	assert.Nil(t, startDebugServer(debugSocketConfig(false), debugapi.NewLogLevel(slog.LevelInfo), path))
	_, err := os.Lstat(path)
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// A read-only file system, for example. The process runs without the socket.
func TestStartDebugServer_CannotCreateTheSocket(t *testing.T) {
	path := filepath.Join(debugSocketPath(t), "missing", "debug.sock")
	server := startDebugServer(debugSocketConfig(true), debugapi.NewLogLevel(slog.LevelInfo), path)
	require.Nil(t, server)
	server.SetConfigDump(nil)
	assert.NoError(t, server.Close())
}
