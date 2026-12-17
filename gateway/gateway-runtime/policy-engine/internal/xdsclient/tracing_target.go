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

package xdsclient

import (
	"context"
	"fmt"
	"log/slog"

	discoveryv3 "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
)

// TracingTargetSink takes where gateway-controller says to send spans, and with which key.
type TracingTargetSink interface {
	// Set sends spans to endpoint, http(s)://host:port, with token as a bearer token.
	Set(endpoint, token string)
	// Clear goes back to the tracing settings of the config file.
	Clear()
}

// startTracingTarget asks for the tracing target on its own stream over conn until the
// returned func is called. A controller that doesn't serve it ends only that stream, and
// the target is asked for again on the next connection.
func (c *Client) startTracingTarget(conn grpc.ClientConnInterface) (stop func()) {
	ctx, cancel := context.WithCancel(c.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		stream, err := discoveryv3.NewAggregatedDiscoveryServiceClient(conn).StreamAggregatedResources(ctx)
		if err == nil {
			err = c.processTracingTargetStream(stream)
		}
		if ctx.Err() == nil {
			slog.InfoContext(c.ctx, "Tracing target stream ended; asking again on the next connection", "error", err)
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// processTracingTargetStream asks for the tracing target with no version, so the controller
// sends it on every connect, then hands each response to the sink and ACKs or NACKs it.
func (c *Client) processTracingTargetStream(stream discoveryv3.AggregatedDiscoveryService_StreamAggregatedResourcesClient) error {
	version := ""
	ask := func(nonce string) error {
		return stream.Send(&discoveryv3.DiscoveryRequest{
			TypeUrl:       TracingTargetTypeURL,
			VersionInfo:   version,
			ResponseNonce: nonce,
			Node:          c.discoveryNode(),
		})
	}
	if err := ask(""); err != nil {
		return err
	}
	for {
		resp, err := stream.Recv()
		if err != nil {
			return err
		}
		if err := c.handleTracingTarget(resp.GetResources()); err != nil {
			slog.ErrorContext(c.ctx, "Rejected the tracing target", "version", resp.GetVersionInfo(), "error", err)
		} else {
			version = resp.GetVersionInfo()
		}
		if err := ask(resp.GetNonce()); err != nil {
			return err
		}
	}
}

// handleTracingTarget hands the controller's tracing target to the sink; no resource, or
// one with no endpoint, clears it. Errors never carry the token.
func (c *Client) handleTracingTarget(resources []*anypb.Any) error {
	sink := c.config.TracingTarget
	switch len(resources) {
	case 0:
		sink.Clear()
		return nil
	case 1:
	default:
		return fmt.Errorf("expected at most one tracing target, got %d", len(resources))
	}

	res := resources[0]
	if res.GetTypeUrl() != TracingTargetTypeURL {
		return fmt.Errorf("tracing target resource has type %s", res.GetTypeUrl())
	}
	st := &structpb.Struct{}
	if err := proto.Unmarshal(res.GetValue(), st); err != nil {
		return fmt.Errorf("failed to decode the tracing target resource")
	}
	endpoint := st.GetFields()["endpoint"].GetStringValue()
	if endpoint == "" {
		sink.Clear()
		return nil
	}
	sink.Set(endpoint, st.GetFields()["token"].GetStringValue())
	return nil
}
