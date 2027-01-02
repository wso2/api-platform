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
	"strconv"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

const keyShutdownTraffic = "gatewayShutdownTraffic"

// backendRequestsPath reads how many requests the gateway is waiting for, per API backend. The
// gateway's own upstreams, such as the policy engine, have other cluster names.
const backendRequestsPath = `/stats?filter=^cluster\.upstream_.*\.upstream_rq_active$`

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
	sc.Step(`^I stop the gateway service "([^"]*)" while a GET request to "([^"]*)" for "([^"]*)" is running$`,
		func(ctx context.Context, service, path, host string) error {
			return g.stopDuringRequest(ctx, stop, service, path, host)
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

// stopDuringRequest sends a GET request that the backend answers late, stops the service once the
// gateway is running that request, and publishes its response.
func (g *Gateway) stopDuringRequest(ctx context.Context, stop serviceStopper, service, pathExpr, hostExpr string) error {
	host, err := stepscommon.Expand(ctx, hostExpr)
	if err != nil {
		return err
	}
	path, err := stepscommon.Expand(ctx, pathExpr)
	if err != nil {
		return err
	}
	httpx.ClearPublished(ctx)
	kept, err := g.dialKeptAlive(ctx, host)
	if err != nil {
		return err
	}
	defer func() { _ = kept.conn.Close() }()

	// The runners of the block take turns, so no one else sends requests. Starting from none makes
	// the one seen below this step's own.
	err = retry.Await(ctx, retry.Options{Fast: true, Interval: retry.FastInterval}, g.backendRequests,
		func(running int) bool { return running == 0 }, "waiting for earlier backend requests to end")
	if err != nil {
		return err
	}

	type outcome struct {
		resp *httpx.Response
		err  error
	}
	answered := make(chan outcome, 1)
	go func() {
		resp, err := kept.get(path)
		answered <- outcome{resp, err}
	}()
	// The stop has to find the request running, so it waits until the backend has it. The answer is
	// checked after each count, because the request can end while the count is read.
	err = retry.Await(ctx, retry.Options{Fast: true, Interval: retry.FastInterval},
		func(ctx context.Context) (int, error) {
			running, err := g.backendRequests(ctx)
			select {
			case early := <-answered:
				if early.err != nil {
					return 0, early.err
				}
				return 0, fmt.Errorf("the request ended before the stop: %s", early.resp.Describe())
			default:
				return running, err
			}
		},
		func(running int) bool { return running > 0 },
		"waiting for the request to reach the backend")
	if err != nil {
		return err
	}
	if err := stop(ctx, service); err != nil {
		return err
	}
	result := <-answered
	if result.err != nil {
		return fmt.Errorf("the gateway stopped without answering the running request: %w", result.err)
	}
	return g.funnel.Publish(ctx, result.resp)
}

// backendRequests returns how many requests the gateway is waiting for an API backend to answer.
func (g *Gateway) backendRequests(ctx context.Context) (int, error) {
	base, err := g.topo.URL("platform-gateway", "envoy-admin")
	if err != nil {
		return 0, err
	}
	resp, err := g.funnel.Client().Do(ctx, httpx.Request{Method: http.MethodGet, URL: base + backendRequestsPath}, 0, 0)
	if err != nil {
		return 0, retry.Transient(err)
	}
	if resp.StatusCode != http.StatusOK {
		return 0, retry.Transient(fmt.Errorf("reading the backend requests: %s", resp.Describe()))
	}
	return sumStats(resp.Text())
}

// sumStats adds up the values of Envoy's text stats, one "name: value" per line.
func sumStats(stats string) (int, error) {
	total := 0
	for line := range strings.Lines(stats) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		_, value, ok := strings.Cut(line, ": ")
		count, err := strconv.Atoi(value)
		if !ok || err != nil {
			return 0, fmt.Errorf("unexpected stats line %q", line)
		}
		total += count
	}
	return total, nil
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
