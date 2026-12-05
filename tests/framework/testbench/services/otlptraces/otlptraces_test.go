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

package otlptraces

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func stringKV(key, value string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}}}
}

func resourceSpans(block string, spans ...*tracepb.Span) *tracepb.ResourceSpans {
	resource := &resourcepb.Resource{Attributes: []*commonpb.KeyValue{stringKV("service.name", "policy-engine")}}
	if block != "" {
		resource.Attributes = append(resource.Attributes, stringKV(BlockAttribute, block))
	}
	return &tracepb.ResourceSpans{Resource: resource, ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}}}
}

// serve starts the service the way the testbench does, with plaintext HTTP/2 enabled.
func serve(t *testing.T, s *Service) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(s.Handler())
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetHTTP1(true)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.Start()
	t.Cleanup(server.Close)
	return server
}

func readSpans(t *testing.T, base, block, name string) []Span {
	t.Helper()
	response, err := http.Get(base + "/" + block + "/test/spans?name=" + name)
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	var spans []Span
	require.NoError(t, json.NewDecoder(response.Body).Decode(&spans))
	return spans
}

func TestExportOverGRPCIsReadBackPerBlock(t *testing.T) {
	server := serve(t, New())
	conn, err := grpc.NewClient("passthrough:///"+strings.TrimPrefix(server.URL, "http://"),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	_, err = coltracepb.NewTraceServiceClient(conn).Export(context.Background(), &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{
			resourceSpans("block-a",
				&tracepb.Span{Name: "external_processing.process", TraceId: []byte{0xab, 0xcd},
					Attributes: []*commonpb.KeyValue{stringKV("agent-manager/agent-uid", "a-1")}},
				&tracepb.Span{Name: "policy.execute"}),
			resourceSpans("", &tracepb.Span{Name: "external_processing.process"}),
		},
	})
	require.NoError(t, err)

	spans := readSpans(t, server.URL, "block-a", "external_processing.process")
	require.Len(t, spans, 1)
	require.Equal(t, "abcd", spans[0].TraceID)
	require.Equal(t, map[string]string{"agent-manager/agent-uid": "a-1"}, spans[0].Attributes)
	require.Len(t, readSpans(t, server.URL, "block-a", ""), 2)
	require.Empty(t, readSpans(t, server.URL, "block-b", ""), "another block sees none")

	response, err := http.Post(server.URL+"/block-a/test/reset", "", nil)
	require.NoError(t, err)
	_ = response.Body.Close()
	require.Equal(t, http.StatusNoContent, response.StatusCode)
	require.Empty(t, readSpans(t, server.URL, "block-a", ""))
}
