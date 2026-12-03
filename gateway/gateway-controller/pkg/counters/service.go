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

package counters

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/encoding"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/tlsauth"
)

func init() {
	// The messages are JSON on the wire (see counterproto); the codec is chosen by the
	// content subtype the engine sends.
	encoding.RegisterCodec(counterproto.Codec{})
}

// Observer is told of every counted request: its adds and the totals returned. Budgets use it to report spend per usage to the
// control plane. It must not block.
type Observer interface {
	Observe(adds []counterproto.Add, totals []counterproto.Total)
}

// outageStore is a Store that, while it cannot reach Redis, counts from the totals last
// read there, by itself or by an engine.
type outageStore interface {
	StartFrom(inRedis []counterproto.Total)
}

// service serves the counter stream.
type service struct {
	store    Store
	allowed  map[string]bool // nil: no mTLS identity check
	observer Observer        // nil: none
	logger   *slog.Logger
}

// Register adds the counter stream to the policy server. allowed restricts the peers
// as the policy xDS stream does; nil when mTLS is not configured. observer, when not
// nil, is told of every applied report.
func Register(server *grpc.Server, store Store, allowed map[string]bool, observer Observer, logger *slog.Logger) {
	s := &service{store: store, allowed: allowed, observer: observer, logger: logger}
	server.RegisterService(&grpc.ServiceDesc{
		ServiceName: counterproto.ServiceName,
		HandlerType: (*any)(nil),
		Streams: []grpc.StreamDesc{{
			StreamName:    counterproto.SyncMethod,
			Handler:       s.sync,
			ServerStreams: true,
			ClientStreams: true,
		}},
	}, s)
}

// sync answers each SyncRequest with the totals of its counters, after counting its adds.
// When the store fails, the response is not OK, so the engine sends the request again.
func (s *service) sync(_ any, stream grpc.ServerStream) error {
	ctx := stream.Context()
	if s.allowed != nil {
		if err := tlsauth.VerifyStreamPeer(ctx, s.allowed); err != nil {
			return err
		}
	}
	for {
		req := &counterproto.SyncRequest{}
		if err := stream.RecvMsg(req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if err := stream.SendMsg(s.count(ctx, req)); err != nil {
			return err
		}
	}
}

// count counts a request in the store and answers it.
func (s *service) count(ctx context.Context, req *counterproto.SyncRequest) *counterproto.SyncResponse {
	resp := &counterproto.SyncResponse{ID: req.ID}
	if len(req.Counters) == 0 {
		// Nothing to count or read, so the store is not called.
		resp.OK = true
		return resp
	}
	adds, keys, unreadable := req.Parts(readBack)
	for _, text := range unreadable {
		// Sending it again would not help, so the rest is counted without it.
		s.logger.Error("Counter ignored: its key cannot be read", slog.String("key", text))
	}
	source, number := counterproto.SplitID(req.ID)
	if store, ok := s.store.(outageStore); ok {
		if inRedis := req.InRedis(); len(inRedis) > 0 {
			store.StartFrom(inRedis)
		}
	}
	totals, err := s.store.Sync(ctx, source, number, adds, keys)
	if err != nil {
		s.logger.Error("Failed to sync counters", slog.String("request", req.ID), slog.Any("error", err))
		return resp
	}
	if s.observer != nil {
		s.observer.Observe(adds, totals)
	}
	return counterproto.Counted(req.ID, totals)
}

// readBack reports whether an engine reads a counter's total: AI cost counters are only
// added to.
func readBack(key counterproto.Key) bool { return !budgetspend.IsCostNamespace(key.Namespace) }
