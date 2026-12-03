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
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/encoding"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
)

func init() {
	encoding.RegisterCodec(counterproto.Codec{})
}

// Syncer keeps a Service in step with the shared store: every Interval it syncs the
// counters in use, a batch at a time. With Redis set up and reachable it writes and reads
// Redis itself (redis.go); otherwise it sends them to the controller, a request and its
// response per batch, on a long-lived stream, reconnecting with backoff when it breaks.
type Syncer struct {
	Service       *Service
	ServerAddress string
	// Credentials returns the transport credentials for each new stream, so certificate
	// files rotated on disk are picked up on reconnect, as the xDS stream does.
	Credentials func() (credentials.TransportCredentials, error)
	Interval    time.Duration
	// Redis connects to the Redis counters are synced with while it can be reached; nil
	// when none is set up ([counters.redis]).
	Redis func(ctx context.Context) (RedisStore, error)
	// RedisRetry is the wait between attempts to get back to Redis.
	RedisRetry counterstore.RetryConfig
	// ConnectTimeout bounds opening the connection; 0 does not wait for it.
	ConnectTimeout time.Duration
	// Timeout bounds one request and its response.
	Timeout time.Duration
	// InitialBackoff is the first wait after a failure, doubled after each one up to
	// MaxBackoff; 0 means Interval.
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	Logger         *slog.Logger
	// dialer replaces the network connection in tests.
	dialer func(context.Context, string) (net.Conn, error)
}

// Run syncs until ctx is done.
func (s *Syncer) Run(ctx context.Context) {
	// No connection until a policy uses a counter: an engine whose policies count
	// nothing never connects to anything.
	select {
	case <-s.Service.Used():
	case <-ctx.Done():
		return
	}
	if s.Redis == nil {
		s.runStream(ctx)
		return
	}
	// Redis first: the controller is only connected to while Redis cannot be used.
	s.Service.setDirect(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runStream(ctx)
	}()
	s.runRedis(ctx)
	<-done
}

// runStream syncs through the controller whenever something is to go that way.
func (s *Syncer) runStream(ctx context.Context) {
	initial := s.InitialBackoff
	if initial <= 0 {
		initial = s.Interval
	}
	backoff := initial
	for ctx.Err() == nil {
		if !s.Service.controllerNeeded() {
			backoff = initial
			select {
			case <-ctx.Done():
			case <-time.After(s.Interval):
			}
			continue
		}
		synced, err := s.stream(ctx)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			continue // nothing left for the controller
		}
		if synced {
			// The stream worked before it broke: reconnect quickly, not after the
			// backoff earlier failures built up.
			backoff = initial
		}
		s.Logger.Warn("Counter sync with the gateway-controller stopped; retrying",
			slog.Any("error", err), slog.String("retry_in", backoff.String()))
		select {
		case <-ctx.Done():
			return
		case <-time.After(withJitter(backoff)):
		}
		backoff *= 2
		if backoff > s.MaxBackoff {
			backoff = s.MaxBackoff
		}
	}
}

// withJitter adds up to a quarter to a retry wait, so engines that lost the controller
// together do not reconnect together.
func withJitter(d time.Duration) time.Duration {
	if quarter := d / 4; quarter > 0 {
		return d + rand.N(quarter)
	}
	return d
}

// stream opens one stream and syncs on it until it fails, or until nothing is left for
// the controller (err is then nil). synced reports whether at least one sync succeeded on
// it.
func (s *Syncer) stream(ctx context.Context) (synced bool, err error) {
	creds, err := s.Credentials()
	if err != nil {
		return false, fmt.Errorf("loading TLS credentials: %w", err)
	}
	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(creds),
		grpc.WithDefaultCallOptions(grpc.CallContentSubtype(counterproto.CodecName)),
	}
	if s.dialer != nil {
		opts = append(opts, grpc.WithContextDialer(s.dialer))
	}
	conn, err := grpc.NewClient(s.ServerAddress, opts...)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if err := s.connect(ctx, conn); err != nil {
		return false, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := conn.NewStream(streamCtx,
		&grpc.StreamDesc{StreamName: counterproto.SyncMethod, ServerStreams: true, ClientStreams: true},
		counterproto.FullSyncMethod)
	if err != nil {
		return false, err
	}
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()
	for {
		if err := s.syncOnce(stream); err != nil {
			return synced, err
		}
		synced = true
		if !s.Service.controllerNeeded() {
			return synced, nil
		}
		select {
		case <-ctx.Done():
			return synced, ctx.Err()
		case <-ticker.C:
		}
	}
}

// connect waits until conn is ready, for at most ConnectTimeout.
func (s *Syncer) connect(ctx context.Context, conn *grpc.ClientConn) error {
	if s.ConnectTimeout <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.ConnectTimeout)
	defer cancel()
	conn.Connect()
	for state := conn.GetState(); state != connectivity.Ready; state = conn.GetState() {
		if !conn.WaitForStateChange(ctx, state) {
			return fmt.Errorf("not connected within %s", s.ConnectTimeout)
		}
	}
	return nil
}

// syncOnce syncs the counters in use, one batch after another. A policy engine whose
// routes use no counters (no budgets) sends nothing.
func (s *Syncer) syncOnce(stream grpc.ClientStream) error {
	for _, keys := range s.Service.batches(viaController) {
		req := s.Service.request(viaController, keys)
		if len(req.Counters) == 0 {
			continue // every counter of the batch was forgotten meanwhile
		}
		resp, err := s.exchange(stream, req)
		if err != nil {
			return err
		}
		if !s.Service.apply(viaController, resp) {
			return nil // the rest waits for the next sync
		}
	}
	return nil
}

// exchange sends one request and waits for its response.
func (s *Syncer) exchange(stream grpc.ClientStream, req *counterproto.SyncRequest) (*counterproto.SyncResponse, error) {
	if err := stream.SendMsg(req); err != nil {
		return nil, fmt.Errorf("sending counters: %w", err)
	}
	resp := &counterproto.SyncResponse{}
	done := make(chan error, 1)
	go func() { done <- stream.RecvMsg(resp) }()
	select {
	case err := <-done:
		if err != nil {
			return nil, fmt.Errorf("receiving counter totals: %w", err)
		}
	case <-time.After(s.Timeout):
		return nil, fmt.Errorf("no counter totals within %s", s.Timeout)
	}
	return resp, nil
}
