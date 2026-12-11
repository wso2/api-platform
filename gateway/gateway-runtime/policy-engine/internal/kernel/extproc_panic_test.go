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

package kernel

import (
	"testing"

	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/testutils"
)

// panickingStream panics while the request is being processed, standing in for
// any panic outside a policy call (a kernel bug, or a streaming policy's
// NeedsMoreRequestData).
type panickingStream struct {
	*mockExtProcStream
}

func (panickingStream) Recv() (*extprocv3.ProcessingRequest, error) {
	panic("kernel boom")
}

// A panic while processing one request ends that stream with an Internal error,
// which Envoy's fail-closed ext_proc filter turns into a refused request,
// instead of stopping the engine for every API.
func TestProcess_RecoversPanic(t *testing.T) {
	recoveries := testutils.CountPanicRecoveries(t)
	server := NewExternalProcessorServer(NewKernel(), executor.NewChainExecutor(nil, nil, nil),
		config.TracingConfig{}, "", testMaxDecompressedBytes, testMaxDecompressedBytes, nil)

	var err error
	require.NotPanics(t, func() {
		err = server.Process(panickingStream{newMockStream(nil)})
	})

	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
	assert.Equal(t, "internal error", status.Convert(err).Message())
	assert.Equal(t, 1.0, recoveries.Count("ext_proc"))

	// The server keeps serving: a normal stream on the same server ends cleanly.
	require.NoError(t, server.Process(newMockStream(nil)))
}
