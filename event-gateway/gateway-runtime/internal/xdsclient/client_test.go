/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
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

package xdsclient

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	discoveryv3 "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"google.golang.org/grpc"
)

// scriptedStream hands out its responses, then ends.
type scriptedStream struct {
	grpc.ClientStream
	responses []*discoveryv3.DiscoveryResponse
	sent      []*discoveryv3.DiscoveryRequest
}

func (s *scriptedStream) Send(req *discoveryv3.DiscoveryRequest) error {
	s.sent = append(s.sent, req)
	return nil
}

func (s *scriptedStream) Recv() (*discoveryv3.DiscoveryResponse, error) {
	if len(s.responses) == 0 {
		return nil, io.EOF
	}
	resp := s.responses[0]
	s.responses = s.responses[1:]
	return resp, nil
}

func TestAnswersNameTheReplicaAndSayWhenAnUpdateWasRejected(t *testing.T) {
	t.Setenv("GATEWAY_REPLICA_NAME", "event-gateway-abc")
	c := NewClient("unused:1", "", "", func(_ context.Context, _ []*discoveryv3.Resource, version string) error {
		if version == "2" {
			return errors.New("bad value s3cret")
		}
		return nil
	})
	stream := &scriptedStream{responses: []*discoveryv3.DiscoveryResponse{
		{TypeUrl: EventChannelConfigTypeURL, VersionInfo: "1", Nonce: "1"},
		{TypeUrl: EventChannelConfigTypeURL, VersionInfo: "2", Nonce: "2"},
	}}
	c.stream = stream
	if err := c.processStream(stream); !errors.Is(err, io.EOF) {
		t.Fatalf("processStream: %v", err)
	}
	if len(stream.sent) != 2 {
		t.Fatalf("sent %d answers, want 2", len(stream.sent))
	}
	for _, req := range stream.sent {
		if got := req.Node.Metadata.Fields["replica_name"].GetStringValue(); got != "event-gateway-abc" {
			t.Errorf("replica_name = %q", got)
		}
		if req.Node.Id != defaultNodeID {
			t.Errorf("node ID = %q, want %q", req.Node.Id, defaultNodeID)
		}
	}
	accepted, rejected := stream.sent[0], stream.sent[1]
	if accepted.ErrorDetail != nil || accepted.VersionInfo != "1" {
		t.Errorf("accepted answer = %v", accepted)
	}
	if rejected.VersionInfo != "1" || rejected.ResponseNonce != "2" || rejected.ErrorDetail == nil {
		t.Fatalf("rejection = %v", rejected)
	}
	if msg := rejected.ErrorDetail.Message; msg == "" || strings.Contains(msg, "s3cret") {
		t.Errorf("rejection message = %q, want a generic one", msg)
	}
}
