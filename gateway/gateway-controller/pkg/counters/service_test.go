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
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/wso2/api-platform/gateway/common/counterproto"
)

// failingStore always fails.
type failingStore struct{}

func (failingStore) Sync(context.Context, string, string, []counterproto.Add, []counterproto.Key) ([]counterproto.Total, error) {
	return nil, errors.New("store down")
}
func (failingStore) Totals(context.Context, string, string) ([]counterproto.Total, error) {
	return nil, errors.New("store down")
}
func (failingStore) Delete(context.Context, string, string) error { return errors.New("store down") }
func (failingStore) Close() error                                 { return nil }

// openStream serves store and opens a client stream to it.
func openStream(t *testing.T, store Store) grpc.ClientStream {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	Register(server, store, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.CallContentSubtype(counterproto.CodecName)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	stream, err := conn.NewStream(context.Background(),
		&grpc.StreamDesc{StreamName: counterproto.SyncMethod, ServerStreams: true, ClientStreams: true},
		counterproto.FullSyncMethod)
	require.NoError(t, err)
	return stream
}

func TestServiceAcknowledgesReportsAndReturnsTotals(t *testing.T) {
	stream := openStream(t, NewMemory(0))
	key := counterproto.KeyFor("budget", "team:all", november).Text()

	for i, want := range []float64{2, 2} { // the second send is the same request again
		require.NoError(t, stream.SendMsg(&counterproto.SyncRequest{ID: "engine-1/1",
			Counters: map[string]counterproto.Counter{key: {Add: 2}}}))
		resp := &counterproto.SyncResponse{}
		require.NoError(t, stream.RecvMsg(resp), "round %d", i)
		assert.True(t, resp.OK)
		assert.Equal(t, "engine-1/1", resp.ID)
		assert.Equal(t, map[string]float64{key: want}, resp.Totals)
	}
}

func TestServiceDoesNotAcknowledgeWhenTheStoreFails(t *testing.T) {
	stream := openStream(t, failingStore{})

	require.NoError(t, stream.SendMsg(&counterproto.SyncRequest{ID: "engine-1/1",
		Counters: map[string]counterproto.Counter{"budget:team:all:2026-11-01": {Add: 1}}}))
	resp := &counterproto.SyncResponse{}
	require.NoError(t, stream.RecvMsg(resp))

	assert.False(t, resp.OK, "the engine must send the request again")
	assert.Equal(t, "engine-1/1", resp.ID)
	assert.Empty(t, resp.Totals)
}

func TestServiceAnswersAnEmptySyncWithoutTheStore(t *testing.T) {
	stream := openStream(t, failingStore{}) // any store call would fail

	require.NoError(t, stream.SendMsg(&counterproto.SyncRequest{ID: "engine-1/1"}))
	resp := &counterproto.SyncResponse{}
	require.NoError(t, stream.RecvMsg(resp))

	assert.True(t, resp.OK, "nothing to count: the store is not called")
	assert.Empty(t, resp.Totals)
}

// The contract's example: budget counters come back with their totals, cost counters are
// counted and not read back.
func TestServiceCountsTheContractExample(t *testing.T) {
	const (
		monthly  = "budget:online-shop-monthly:agent=online-shop/support-assistant|apiKey=support-key|llmProvider=openai:2026-12-01"
		unpriced = "budget-unpriced:online-shop-team:all:2026-12-01"
		idle     = "budget:online-shop-monthly:agent=online-shop/order-tracker|apiKey=tracker-key|llmProvider=openai:2026-12-01"
		cost     = "cost:agent=support-assistant|apiKey=support-key|llmProvider=openai|model=gpt-4o|project=online-shop:2026-12-01"
		missing  = "cost-missing-price:agent=support-assistant|apiKey=support-key|llmProvider=openai|model=ft%3Agpt-4o%3Awso2%3Asupport|project=online-shop:2026-12-01"
	)
	pending := NewCostStore(quiet)
	stream := openStream(t, NewRouting(NewMemory(0), pending))

	require.NoError(t, stream.SendMsg(&counterproto.SyncRequest{ID: "6c1e0a52-5b0e-4a8e-9a7b-2f4f0f1d9c33/1841",
		Counters: map[string]counterproto.Counter{
			monthly: {Add: 0.0135}, unpriced: {Add: 1}, idle: {}, cost: {Add: 0.0135}, missing: {Add: 1},
			"nonsense": {Add: 5},
		}}))
	resp := &counterproto.SyncResponse{}
	require.NoError(t, stream.RecvMsg(resp))

	assert.True(t, resp.OK, "a key that cannot be read is left out, not sent again for ever")
	assert.Equal(t, map[string]float64{monthly: 0.0135, unpriced: 1, idle: 0}, resp.Totals)
	rows := pending.Take(500)
	require.Len(t, rows, 2)
	byModel := map[string]CostRow{}
	for _, r := range rows {
		byModel[r.Model] = r
	}
	assert.Equal(t, int64(13_500), byModel["gpt-4o"].Micros)
	assert.Equal(t, uint64(1), byModel["ft:gpt-4o:wso2:support"].MissingPriceRequests)
	assert.Equal(t, "online-shop", byModel["gpt-4o"].Project)
}
