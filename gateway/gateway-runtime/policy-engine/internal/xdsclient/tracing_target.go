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
	"fmt"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
)

// TracingTargetSink takes where gateway-controller says to send spans, and with which key.
type TracingTargetSink interface {
	// Set sends spans to endpoint, http(s)://host:port, with token as a bearer token; an
	// empty endpoint means tracing off.
	Set(endpoint, token string)
	// Clear goes back to the tracing settings of the config file.
	Clear()
}

// handleTracingTarget hands the controller's tracing target to the sink; no resource clears
// it. Errors never carry the token.
func (c *Client) handleTracingTarget(resources []*anypb.Any) error {
	sink := c.config.TracingTarget
	if sink == nil {
		return fmt.Errorf("unexpected type URL: %s", TracingTargetTypeURL)
	}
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
	sink.Set(st.GetFields()["endpoint"].GetStringValue(), st.GetFields()["token"].GetStringValue())
	return nil
}
