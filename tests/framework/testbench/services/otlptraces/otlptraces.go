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

// Package otlptraces provides a partitioned OTLP/gRPC trace receiver for integration tests.
//
// A gateway exports its spans to testbench:3030 over plaintext gRPC. The export path carries no
// block segment, so each resource's spans are stored under the block named by its
// testbench.block resource attribute, which a block's gateway overlay sets to ${BLOCK}. Spans
// without that attribute are dropped.
//
//   - GET /<block>/test/spans?name=<span name> returns the block's spans as JSON, only those
//     with that name when it is given.
//   - POST /<block>/test/reset clears the block's spans.
package otlptraces

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/grpc"

	"github.com/wso2/api-platform/tests/framework/testbench"
)

// Port is the container port used by the testbench.
const Port = 3030

// BlockAttribute is the resource attribute naming the block a span belongs to.
const BlockAttribute = "testbench.block"

// maxRetainedSpans bounds each block's buffer; the oldest spans are dropped first.
const maxRetainedSpans = 4096

// maxExportBytes bounds one export request.
const maxExportBytes = 4 << 20

// Span is a received span with its string attributes.
type Span struct {
	Name       string            `json:"name"`
	TraceID    string            `json:"traceId"`
	Attributes map[string]string `json:"attributes"`
}

// Service receives OTLP trace exports and keeps them per block.
type Service struct {
	coltracepb.UnimplementedTraceServiceServer

	mu    sync.Mutex
	spans map[string][]Span
	grpc  *grpc.Server
}

// New returns a receiver with no spans.
func New() *Service {
	s := &Service{spans: map[string][]Span{}}
	s.grpc = grpc.NewServer(grpc.MaxRecvMsgSize(maxExportBytes))
	coltracepb.RegisterTraceServiceServer(s.grpc, s)
	return s
}

func (s *Service) Name() string { return "otlp-traces" }

func (s *Service) Port() int { return Port }

func (s *Service) Stateful() bool { return true }

func (s *Service) PartitionKey() string { return testbench.PartitionByBlock }

// UnencryptedHTTP2 makes the testbench accept the plaintext HTTP/2 a gRPC exporter sends.
func (s *Service) UnencryptedHTTP2() bool { return true }

// Handler serves gRPC exports, and the block-partitioned test routes over HTTP/1.
func (s *Service) Handler() http.Handler {
	routes := http.NewServeMux()
	routes.HandleFunc("GET /test/spans", s.readSpans)
	routes.HandleFunc("POST /test/reset", s.reset)
	partitioned := testbench.NormalizeMethod(testbench.PartitionRouter(routes))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor == 2 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
			s.grpc.ServeHTTP(w, r)
			return
		}
		partitioned.ServeHTTP(w, r)
	})
}

// Export stores each span under the block its resource names.
func (s *Service) Export(_ context.Context, req *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	for _, resourceSpans := range req.GetResourceSpans() {
		block := stringAttributes(resourceSpans.GetResource().GetAttributes())[BlockAttribute]
		if block == "" {
			continue
		}
		for _, scopeSpans := range resourceSpans.GetScopeSpans() {
			for _, span := range scopeSpans.GetSpans() {
				s.store(block, Span{
					Name:       span.GetName(),
					TraceID:    hex.EncodeToString(span.GetTraceId()),
					Attributes: stringAttributes(span.GetAttributes()),
				})
			}
		}
	}
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

func (s *Service) store(block string, span Span) {
	s.mu.Lock()
	defer s.mu.Unlock()
	spans := append(s.spans[block], span)
	if len(spans) > maxRetainedSpans {
		spans = spans[len(spans)-maxRetainedSpans:]
	}
	s.spans[block] = spans
}

func (s *Service) readSpans(w http.ResponseWriter, r *http.Request) {
	block, _ := testbench.PartitionKeyFromContext(r.Context())
	name := r.URL.Query().Get("name")
	s.mu.Lock()
	matched := make([]Span, 0, len(s.spans[block]))
	for _, span := range s.spans[block] {
		if name == "" || span.Name == name {
			matched = append(matched, span)
		}
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(matched); err != nil {
		testbench.ServiceLogger(r.Context()).Warn("otlp-traces response failed", "error", err)
	}
}

func (s *Service) reset(w http.ResponseWriter, r *http.Request) {
	block, _ := testbench.PartitionKeyFromContext(r.Context())
	s.mu.Lock()
	delete(s.spans, block)
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// stringAttributes returns the string-valued attributes as a map.
func stringAttributes(attributes []*commonpb.KeyValue) map[string]string {
	out := make(map[string]string, len(attributes))
	for _, kv := range attributes {
		if value, ok := kv.GetValue().GetValue().(*commonpb.AnyValue_StringValue); ok {
			out[kv.GetKey()] = value.StringValue
		}
	}
	return out
}
