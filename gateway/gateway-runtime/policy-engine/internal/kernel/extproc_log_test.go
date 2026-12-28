/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/types/known/structpb"
)

// What the engine answers is logged by names and sizes only: a header's value can be a secret a caller
// sent (an API key, a token) or one the gateway holds (the budget policy's admitted token), a body is a
// caller's prompt, and metadata values are what policies worked out from both.
func TestDebugLogOfAResponseShowsNamesAndSizesOnly(t *testing.T) {
	const secret = "caller-secret-value"
	headers := func(key string, raw bool) *corev3.HeaderValueOption {
		h := &corev3.HeaderValue{Key: key}
		if raw {
			h.RawValue = []byte(secret)
		} else {
			h.Value = secret
		}
		return &corev3.HeaderValueOption{Header: h}
	}
	mutation := &extprocv3.CommonResponse{
		HeaderMutation: &extprocv3.HeaderMutation{
			SetHeaders:    []*corev3.HeaderValueOption{headers("x-choreolabs-budget-admitted", true), headers("authorization", false), headers("x-api-key", true)},
			RemoveHeaders: []string{"x-removed"},
		},
		BodyMutation: &extprocv3.BodyMutation{Mutation: &extprocv3.BodyMutation_Body{Body: []byte(secret + secret)}},
	}
	meta, err := structpb.NewStruct(map[string]any{"prompt": secret})
	if err != nil {
		t.Fatal(err)
	}
	responses := map[string]*extprocv3.ProcessingResponse{
		"request headers":  {Response: &extprocv3.ProcessingResponse_RequestHeaders{RequestHeaders: &extprocv3.HeadersResponse{Response: mutation}}, DynamicMetadata: meta},
		"response headers": {Response: &extprocv3.ProcessingResponse_ResponseHeaders{ResponseHeaders: &extprocv3.HeadersResponse{Response: mutation}}},
		"request body":     {Response: &extprocv3.ProcessingResponse_RequestBody{RequestBody: &extprocv3.BodyResponse{Response: mutation}}},
		"refusal": {Response: &extprocv3.ProcessingResponse_ImmediateResponse{ImmediateResponse: &extprocv3.ImmediateResponse{
			Headers: mutation.HeaderMutation, Body: []byte(secret)}}},
	}
	for phase, resp := range responses {
		logged := responseForLog(resp)

		assert.NotContains(t, logged, secret, phase)
		for _, name := range []string{"x-choreolabs-budget-admitted", "authorization", "x-api-key"} {
			assert.Contains(t, logged, name, "%s: a header is named", phase)
		}
		assert.Contains(t, logged, "x-removed", phase)
		assert.Equal(t, secret, string(mutation.HeaderMutation.SetHeaders[0].Header.RawValue), "%s: the response sent to Envoy is not changed", phase)
	}
	assert.Contains(t, responseForLog(responses["request body"]), "<38 bytes>", "a body shows its size")
}
