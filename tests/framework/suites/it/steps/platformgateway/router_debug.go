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

// keyEnvoyDebugOutput holds what the latest envoy-debug command printed.
const keyEnvoyDebugOutput = "envoyDebug.output"

// routerLogLevelKind puts back the log level of the Router a scenario changed.
var routerLogLevelKind = cleanup.Kind{Name: "router-log-level", Order: 1}

func (g *Gateway) registerRouterDebugSteps(sc *godog.ScenarioContext) {
	sc.Step(`^I run envoy-debug "([^"]*)"$`, g.runEnvoyDebug)
	sc.Step(`^envoy-debug "([^"]*)" should fail with "([^"]*)"$`, g.envoyDebugFails)
	sc.Step(`^envoy-debug "([^"]*)" should return a complete gzip file$`, g.envoyDebugReturnsGzip)
	sc.Step(`^envoy-debug should print "([^"]*)"$`, envoyDebugPrinted)
	sc.Step(`^the Router should go back to the log level it started with by itself$`, g.routerLogLevelGoesBack)
	sc.Step(`^the Router's config dump should contain "([^"]*)" and mask "([^"]*)"$`, g.routerConfigDumpMasks)
}

// envoyDebug runs envoy-debug in the gateway-runtime container, as kubectl exec would. A level it
// sets is put back at cleanup, also one that should have been refused.
func (g *Gateway) envoyDebug(ctx context.Context, arguments string) (string, error) {
	if strings.HasPrefix(arguments, "log-level set ") {
		if err := g.resetRouterLogLevelAtCleanup(ctx); err != nil {
			return "", err
		}
	}
	stack, service, err := g.topo.ServiceControl("gateway-runtime")
	if err != nil {
		return "", err
	}
	return stack.Exec(ctx, service, append([]string{"/app/envoy-debug"}, strings.Fields(arguments)...))
}

func (g *Gateway) runEnvoyDebug(ctx context.Context, arguments string) error {
	out, err := g.envoyDebug(ctx, arguments)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyEnvoyDebugOutput, out)
}

// resetRouterLogLevelAtCleanup keeps a failing scenario from leaving the Router at debug.
func (g *Gateway) resetRouterLogLevelAtCleanup(ctx context.Context) error {
	reg, err := cleanup.Of(ctx)
	if err != nil {
		return err
	}
	if err := reg.RegisterDeleter(routerLogLevelKind, func(ctx context.Context, _ cleanup.Resource) error {
		_, err := g.envoyDebug(ctx, "log-level reset")
		return err
	}); err != nil {
		return err
	}
	return reg.Register(cleanup.Resource{
		Kind: routerLogLevelKind, ID: "router", Actor: "admin", Description: "log level changed by the scenario",
	})
}

func (g *Gateway) envoyDebugFails(ctx context.Context, arguments, message string) error {
	out, err := g.envoyDebug(ctx, arguments)
	if err == nil {
		return fmt.Errorf("envoy-debug %s worked and printed %q", arguments, out)
	}
	if !strings.Contains(out, message) {
		return fmt.Errorf("envoy-debug %s failed without %q: %w", arguments, message, err)
	}
	return nil
}

func envoyDebugPrinted(ctx context.Context, text string) error {
	value, _ := tcontext.Get(ctx, keyEnvoyDebugOutput)
	if out, _ := value.(string); !strings.Contains(out, text) {
		return fmt.Errorf("envoy-debug printed %q, not %q", out, text)
	}
	return nil
}

// envoyDebugReturnsGzip checks that the output is a complete gzip file and nothing else: a message
// in front of it, or a part that is missing, would break the file a user saves.
func (g *Gateway) envoyDebugReturnsGzip(ctx context.Context, arguments string) error {
	out, err := g.envoyDebug(ctx, arguments)
	if err != nil {
		return err
	}
	reader, err := gzip.NewReader(strings.NewReader(out))
	if err == nil {
		_, err = io.Copy(io.Discard, reader) // checks the length and the checksum at the end
	}
	if err != nil {
		return fmt.Errorf("the output of envoy-debug %s is not a complete gzip file: %w", arguments, err)
	}
	return nil
}

func (g *Gateway) routerLogLevelGoesBack(ctx context.Context) error {
	return retry.Await(ctx, retry.Options{},
		func(ctx context.Context) (string, error) { return g.envoyDebug(ctx, "log-level get") },
		func(out string) bool { return strings.Contains(out, "(as Envoy started)") },
		"waiting for the Router to go back to the log level it started with")
}

// routerConfigDumpMasks checks that value shows in the dump only when it is asked for. The text
// proves that the dump already has the route that holds the value.
func (g *Gateway) routerConfigDumpMasks(ctx context.Context, text, value string) error {
	text, err := stepscommon.Expand(ctx, text)
	if err != nil {
		return err
	}
	value, err = stepscommon.Expand(ctx, value)
	if err != nil {
		return err
	}
	masked, err := g.envoyDebug(ctx, "config dump")
	if err != nil {
		return err
	}
	if !strings.Contains(masked, text) {
		return fmt.Errorf("the Router's config dump does not contain %q", text)
	}
	if strings.Contains(masked, value) {
		return fmt.Errorf("the Router's config dump shows %q", value)
	}
	shown, err := g.envoyDebug(ctx, "config dump --show-values")
	if err != nil {
		return err
	}
	if !strings.Contains(shown, value) {
		return fmt.Errorf("the Router's config dump does not show %q with --show-values", value)
	}
	return nil
}
