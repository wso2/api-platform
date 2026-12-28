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
	"io"
	"os"
	"testing"

	discoveryv3 "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
)

func TestDiscoveryNode_NamesTheReplicaButKeepsTheSharedID(t *testing.T) {
	hostname, err := os.Hostname()
	require.NoError(t, err)
	name := func() string {
		k, reg := createTestKernelAndRegistry(t)
		c, err := NewClient(createValidTestConfig(), k, reg, resolver.DefaultRegistry())
		require.NoError(t, err)
		node := c.discoveryNode()
		assert.Equal(t, constants.XDSNodeID, node.Id)
		return node.Metadata.Fields["replica_name"].GetStringValue()
	}

	t.Setenv(constants.ReplicaNameEnv, "") // restores the caller's value afterwards
	require.NoError(t, os.Unsetenv(constants.ReplicaNameEnv))
	assert.Equal(t, hostname, name(), "the hostname unless a name is given")
	t.Setenv(constants.ReplicaNameEnv, "gateway-runtime-abc")
	assert.Equal(t, "gateway-runtime-abc", name())
	t.Setenv(constants.ReplicaNameEnv, "")
	assert.Empty(t, name(), "a name the entrypoint refused is not replaced, so the Router matches")
}

func TestProcessStream_RejectionCarriesAnErrorAndTheVersionKept(t *testing.T) {
	k, reg := createTestKernelAndRegistry(t)
	c, err := NewClient(createValidTestConfig(), k, reg, resolver.DefaultRegistry())
	require.NoError(t, err)
	stream := &mockADSStream{recvResponses: []*discoveryv3.DiscoveryResponse{
		{TypeUrl: PolicyChainTypeURL, VersionInfo: "1", Nonce: "1"},
		{TypeUrl: PolicyChainTypeURL, VersionInfo: "2", Nonce: "2", Resources: []*anypb.Any{{TypeUrl: PolicyChainTypeURL, Value: []byte("s3cret-not-a-proto")}}},
	}}
	c.stream = stream
	require.ErrorIs(t, c.processStream(stream, nil), io.EOF)

	require.Len(t, stream.sentRequests, 2)
	assert.Equal(t, "1", stream.sentRequests[0].VersionInfo)
	assert.Nil(t, stream.sentRequests[0].ErrorDetail)
	rejection := stream.sentRequests[1]
	assert.Equal(t, "1", rejection.VersionInfo)
	assert.Equal(t, "2", rejection.ResponseNonce)
	require.NotNil(t, rejection.ErrorDetail)
	assert.NotContains(t, rejection.ErrorDetail.Message, "s3cret")
}
