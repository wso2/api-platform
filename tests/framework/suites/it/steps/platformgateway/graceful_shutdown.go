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
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

const keyShutdownTraffic = "gatewayShutdownTraffic"

// serviceStopper stops a gateway service and returns once it has stopped.
type serviceStopper func(ctx context.Context, service string) error

// shutdownTraffic is how the kept-alive connections open during a stop ended: cut holds one error
// for each connection that ended without the gateway asking the client to close it.
type shutdownTraffic struct {
	connections int
	cut         []error
}

func (g *Gateway) registerShutdownSteps(sc *godog.ScenarioContext, stop serviceStopper) {
	sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
		tcontext.Remove(ctx, keyShutdownTraffic)
		return ctx, nil
	})
	sc.Step(`^I stop the gateway service "([^"]*)" while (\d+) kept-alive HTTPS connections for "([^"]*)" keep sending GET requests to "([^"]*)"$`,
		func(ctx context.Context, service string, connections int, host, path string) error {
			return g.stopUnderTraffic(ctx, stop, service, connections, host, path)
		})
	sc.Step(`^the gateway should have asked every one of those connections to close$`, connectionsAskedToClose)
}

// stopUnderTraffic opens the connections, requires each to answer 200 and stay open, then stops
// the service while every connection keeps sending a GET request to the path.
func (g *Gateway) stopUnderTraffic(
	ctx context.Context, stop serviceStopper, service string, connections int, hostExpr, pathExpr string,
) error {
	if connections < 1 {
		return fmt.Errorf("at least one kept-alive connection is needed, got %d", connections)
	}
	host, err := stepscommon.Expand(ctx, hostExpr)
	if err != nil {
		return err
	}
	path, err := stepscommon.Expand(ctx, pathExpr)
	if err != nil {
		return err
	}

	open := make([]*keptAliveConnection, 0, connections)
	defer func() {
		for _, kept := range open {
			_ = kept.conn.Close()
		}
	}()
	for range connections {
		kept, err := g.dialKeptAlive(ctx, host)
		if err != nil {
			return err
		}
		open = append(open, kept)
		if _, err := kept.getOK(path); err != nil {
			return fmt.Errorf("before the stop: %w", err)
		}
		if kept.closing {
			return fmt.Errorf("the gateway asked a kept-alive connection to close (Connection: close) before the stop")
		}
	}

	trafficCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ended := make([]error, connections)
	var traffic sync.WaitGroup
	for i, kept := range open {
		traffic.Go(func() { ended[i] = kept.sendUntilAskedToClose(trafficCtx, path) })
	}
	stopErr := stop(ctx, service)
	if stopErr != nil {
		// The service may still be running, so nothing else would end the traffic.
		cancel()
	}
	traffic.Wait()
	if stopErr != nil {
		return stopErr
	}

	result := shutdownTraffic{connections: connections}
	for _, err := range ended {
		if err != nil {
			result.cut = append(result.cut, err)
		}
	}
	return tcontext.Set(ctx, keyShutdownTraffic, result)
}

// getOK sends one GET request and requires status 200.
func (kept *keptAliveConnection) getOK(path string) (*httpx.Response, error) {
	resp, err := kept.get(path)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("a kept-alive HTTPS connection was not answered with status 200: %s", resp.Describe())
	}
	return resp, nil
}

// sendUntilAskedToClose sends a request about every 100 ms until an answer carries
// Connection: close, and fails when the connection ends before one does. The low rate matters: a
// gateway that asks only a small share of its answers to close reaches a busy connection by chance.
func (kept *keptAliveConnection) sendUntilAskedToClose(ctx context.Context, path string) error {
	return retry.Await(ctx, retry.Options{Fast: true, Interval: retry.FastInterval},
		func(context.Context) (*httpx.Response, error) { return kept.getOK(path) },
		func(*httpx.Response) bool { return kept.closing },
		"waiting for the gateway to ask a kept-alive connection to close")
}

// connectionsAskedToClose requires that the last answer on every connection of the preceding stop
// carried Connection: close, so that no client sent a request on a connection the gateway had cut.
func connectionsAskedToClose(ctx context.Context) error {
	v, ok := tcontext.Get(ctx, keyShutdownTraffic)
	if !ok {
		return errors.New("no gateway service was stopped while kept-alive connections sent requests")
	}
	result, ok := v.(shutdownTraffic)
	if !ok {
		return fmt.Errorf("the shutdown traffic is stored as %T", v)
	}
	if len(result.cut) > 0 {
		return fmt.Errorf("the gateway cut %d of %d kept-alive connections without asking the client to close them, the first: %w",
			len(result.cut), result.connections, result.cut[0])
	}
	return nil
}
