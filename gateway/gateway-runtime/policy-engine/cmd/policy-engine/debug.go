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
	"log/slog"
	"os"

	"github.com/wso2/api-platform/gateway/common/debugapi"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
)

// isDebugCommand reports whether this process is "policy-engine debug ...": a helper that calls
// the running engine over its debug socket and exits. The generated plugin_registry.go asks too.
func isDebugCommand() bool { return debugapi.IsCommand(os.Args[1:]) }

func runDebugCommand() int {
	return debugapi.Command{
		Program:    "policy-engine",
		SocketPath: constants.DefaultDebugSocketPath,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
	}.Run(os.Args[1:])
}

// startDebugServer serves the debug API on its unix socket. It returns nil, which is safe to use,
// when the socket is turned off or cannot be created: a debug aid never keeps the engine from
// handling traffic.
func startDebugServer(cfg *config.Config, level *debugapi.LogLevel, socketPath string) *debugapi.Server {
	if !cfg.PolicyEngine.DebugSocket.Enabled {
		return nil
	}
	settings := debugapi.Config{SocketPath: socketPath, LogLevel: level}
	if pprof := cfg.PolicyEngine.Admin.Pprof; pprof.Enabled {
		settings.BlockProfileRate = pprof.BlockProfileRate
		settings.MutexProfileFraction = pprof.MutexProfileFraction
	}
	server, err := debugapi.Start(settings)
	if err != nil {
		slog.Warn("The debug socket is not available; the policy engine runs without it", "path", socketPath, "error", err)
		return nil
	}
	return server
}
