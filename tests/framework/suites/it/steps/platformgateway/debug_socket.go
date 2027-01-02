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

package platformgateway

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

// keyDebugOutput holds what the latest debug command printed.
const keyDebugOutput = "debugSocket.output"

// debugProcess is a gateway process with a debug socket, and the command in its container that
// calls it.
type debugProcess struct{ service, binary, socket string }

var debugProcesses = map[string]debugProcess{
	"policy engine": {
		service: "gateway-runtime", binary: "/app/policy-engine",
		socket: "/var/run/api-platform/policy-engine-debug.sock",
	},
	"gateway controller": {
		service: "gateway-controller", binary: "/app/controller",
		socket: "/var/run/api-platform/controller-debug.sock",
	},
}

// debugLogLevelKind puts back the log level of a gateway process a scenario changed.
var debugLogLevelKind = cleanup.Kind{Name: "gateway-log-level", Order: 1}

func (g *Gateway) registerDebugSocketSteps(sc *godog.ScenarioContext) {
	const process = `(policy engine|gateway controller)`
	sc.Step(`^I run the debug command "([^"]*)" in the `+process+`$`, g.runDebugCommand)
	sc.Step(`^the debug command "([^"]*)" in the `+process+` should fail with "([^"]*)"$`, g.debugCommandFails)
	sc.Step(`^the debug command should print "([^"]*)"$`, debugCommandPrinted)
	sc.Step(`^the `+process+` should go back to its configured log level by itself$`, g.logLevelGoesBack)
	sc.Step(`^the `+process+` should return a (heap|goroutine) profile$`, g.debugProfile)
	sc.Step(`^the config dump of the `+process+` should contain "([^"]*)" and mask "([^"]*)"$`, g.debugConfigDumpMasks)
	sc.Step(`^only the user of the `+process+` should be able to open its debug socket$`, g.debugSocketIsPrivate)
}

// runInProcess runs a shell command in the container of a gateway process, with $0 standing for
// the process's binary.
func (g *Gateway) runInProcess(ctx context.Context, name, script string) (string, error) {
	process, known := debugProcesses[name]
	if !known {
		return "", fmt.Errorf("the %s has no debug socket", name)
	}
	stack, service, err := g.topo.ServiceControl(process.service)
	if err != nil {
		return "", err
	}
	return stack.Exec(ctx, service, []string{"sh", "-c", script, process.binary})
}

func (g *Gateway) runDebugCommand(ctx context.Context, command, process string) error {
	if strings.HasPrefix(command, "log-level set ") {
		if err := g.restoreLogLevelAtCleanup(ctx, process); err != nil {
			return err
		}
	}
	out, err := g.runInProcess(ctx, process, `"$0" debug `+command)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyDebugOutput, out)
}

// restoreLogLevelAtCleanup keeps a failing scenario from leaving the process at debug.
func (g *Gateway) restoreLogLevelAtCleanup(ctx context.Context, process string) error {
	reg, err := cleanup.Of(ctx)
	if err != nil {
		return err
	}
	if err := reg.RegisterDeleter(debugLogLevelKind, func(ctx context.Context, res cleanup.Resource) error {
		_, err := g.runInProcess(ctx, res.ID, `"$0" debug log-level reset`)
		return err
	}); err != nil {
		return err
	}
	return reg.Register(cleanup.Resource{
		Kind: debugLogLevelKind, ID: process, Actor: "admin", Description: "log level changed by the scenario",
	})
}

func (g *Gateway) debugCommandFails(ctx context.Context, command, process, message string) error {
	out, err := g.runInProcess(ctx, process, `"$0" debug `+command)
	if err == nil {
		return fmt.Errorf("the debug command %q worked and printed %q", command, out)
	}
	if !strings.Contains(out, message) {
		return fmt.Errorf("the debug command %q failed without %q: %w", command, message, err)
	}
	return nil
}

func debugCommandPrinted(ctx context.Context, text string) error {
	value, _ := tcontext.Get(ctx, keyDebugOutput)
	if out, _ := value.(string); !strings.Contains(out, text) {
		return fmt.Errorf("the debug command printed %q, not %q", out, text)
	}
	return nil
}

func (g *Gateway) logLevelGoesBack(ctx context.Context, process string) error {
	return retry.Await(ctx, retry.Options{},
		func(ctx context.Context) (string, error) {
			return g.runInProcess(ctx, process, `"$0" debug log-level get`)
		},
		func(out string) bool { return strings.Contains(out, "(as configured)") },
		fmt.Sprintf("waiting for the %s to go back to its configured log level", process))
}

// debugProfile checks that standard output is a complete gzip file and nothing else: a log line in
// front of it, or a part that is missing, would break the file a user saves.
func (g *Gateway) debugProfile(ctx context.Context, process, profile string) error {
	out, err := g.runInProcess(ctx, process, `"$0" debug profile get `+profile+` 2>/dev/null`)
	if err != nil {
		return err
	}
	reader, err := gzip.NewReader(strings.NewReader(out))
	if err == nil {
		_, err = io.Copy(io.Discard, reader) // checks the length and the checksum at the end
	}
	if err != nil {
		return fmt.Errorf("the %s profile of the %s is not a valid gzip file: %w", profile, process, err)
	}
	return nil
}

// debugConfigDumpMasks waits for the dump to hold text, then checks that value shows only when it
// is asked for.
func (g *Gateway) debugConfigDumpMasks(ctx context.Context, process, text, value string) error {
	text, err := stepscommon.Expand(ctx, text)
	if err != nil {
		return err
	}
	value, err = stepscommon.Expand(ctx, value)
	if err != nil {
		return err
	}
	var masked string
	err = retry.Await(ctx, retry.Options{},
		func(ctx context.Context) (string, error) {
			masked, err = g.runInProcess(ctx, process, `"$0" debug config dump`)
			return masked, err
		},
		func(dump string) bool { return strings.Contains(dump, text) },
		fmt.Sprintf("waiting for the config dump of the %s to contain %q", process, text))
	if err != nil {
		return err
	}
	if strings.Contains(masked, value) {
		return fmt.Errorf("the config dump of the %s shows %q", process, value)
	}
	shown, err := g.runInProcess(ctx, process, `"$0" debug config dump --show-values`)
	if err != nil {
		return err
	}
	if !strings.Contains(shown, value) {
		return fmt.Errorf("the config dump of the %s does not show %q with --show-values", process, value)
	}
	return nil
}

func (g *Gateway) debugSocketIsPrivate(ctx context.Context, process string) error {
	out, err := g.runInProcess(ctx, process, `stat -c "%a %u $(id -u)" `+debugProcesses[process].socket)
	if err != nil {
		return err
	}
	fields := strings.Fields(out)
	if len(fields) != 3 || fields[0] != "600" || fields[1] != fields[2] {
		return fmt.Errorf("the debug socket has mode and owner %q, not 600 and the process's user", strings.TrimSpace(out))
	}
	return nil
}
