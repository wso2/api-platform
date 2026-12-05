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
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
)

// WorkloadTokenSink keeps the newest workload token from gateway-controller, in memory only.
type WorkloadTokenSink interface {
	Set(token string, expiresAt time.Time)
	Clear()
}

// handleWorkloadToken hands the controller's token to the sink; no resource or an empty token clears it.
// Errors never carry the token.
func (c *Client) handleWorkloadToken(resources []*anypb.Any) error {
	sink := c.config.WorkloadToken
	if sink == nil {
		return fmt.Errorf("unexpected type URL: %s", WorkloadTokenTypeURL)
	}
	switch len(resources) {
	case 0:
		sink.Clear()
		return nil
	case 1:
	default:
		return fmt.Errorf("expected at most one workload token, got %d", len(resources))
	}

	res := resources[0]
	if res.GetTypeUrl() != WorkloadTokenTypeURL {
		return fmt.Errorf("workload token resource has type %s", res.GetTypeUrl())
	}
	st := &structpb.Struct{}
	if err := proto.Unmarshal(res.GetValue(), st); err != nil {
		return fmt.Errorf("failed to decode the workload token resource: %w", err)
	}
	token := st.GetFields()["token"].GetStringValue()
	if token == "" {
		sink.Clear()
		return nil
	}
	expiresAt, err := time.Parse(time.RFC3339, st.GetFields()["expiresAt"].GetStringValue())
	if err != nil {
		return fmt.Errorf("workload token resource has no valid expiry")
	}
	sink.Set(token, expiresAt)
	return nil
}
