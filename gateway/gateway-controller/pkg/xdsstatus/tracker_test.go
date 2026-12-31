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

package xdsstatus

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discovery "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
)

const (
	clusters = "type.googleapis.com/envoy.config.cluster.v3.Cluster"
	routes   = "type.googleapis.com/envoy.config.route.v3.RouteConfiguration"
)

func TestMain(m *testing.M) {
	metrics.SetEnabled(true)
	metrics.Init()
	m.Run()
}

// lockedBuffer collects the log, which the behind timer writes from its own goroutine.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) count(s string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Count(b.buf.String(), s)
}

type fixture struct {
	*Tracker
	t     *testing.T
	log   *lockedBuffer
	clock time.Time
}

func newFixture(t *testing.T) *fixture {
	metrics.XDSReplicaBehindSince.Reset()
	f := &fixture{t: t, log: &lockedBuffer{}, clock: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	f.Tracker = NewTracker(slog.New(slog.NewTextHandler(f.log, nil)))
	f.now = func() time.Time { return f.clock }
	return f
}

func (f *fixture) open(server Server, id int64, ip string) {
	f.StreamOpened(peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000}}), server, id)
}

func node(name string) *core.Node {
	n := &core.Node{Id: "router-node"}
	if name != "" {
		n.Metadata = &structpb.Struct{Fields: map[string]*structpb.Value{ReplicaNameMetadataKey: structpb.NewStringValue(name)}}
	}
	return n
}

func subscribe(n *core.Node, typeURL string, names ...string) *discovery.DiscoveryRequest {
	return &discovery.DiscoveryRequest{Node: n, TypeUrl: typeURL, ResourceNames: names}
}

func answer(typeURL, version, nonce string, names ...string) *discovery.DiscoveryRequest {
	return &discovery.DiscoveryRequest{TypeUrl: typeURL, VersionInfo: version, ResponseNonce: nonce, ResourceNames: names}
}

func sent(typeURL, version, nonce string) *discovery.DiscoveryResponse {
	return &discovery.DiscoveryResponse{TypeUrl: typeURL, VersionInfo: version, Nonce: nonce}
}

func (f *fixture) replica(name string) ReplicaStatus {
	f.t.Helper()
	for _, r := range f.Replicas() {
		if r.Name == name {
			return r
		}
	}
	f.t.Fatalf("no replica %q in %+v", name, f.Replicas())
	return ReplicaStatus{}
}

// gauge returns the behind-since series by "replica type".
func gauge(t *testing.T) map[string]float64 {
	t.Helper()
	collector, ok := metrics.XDSReplicaBehindSince.(prometheus.Collector)
	require.True(t, ok)
	reg := prometheus.NewRegistry()
	require.NoError(t, reg.Register(collector))
	families, err := reg.Gather()
	require.NoError(t, err)
	out := map[string]float64{}
	for _, fam := range families {
		for _, m := range fam.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			out[labels["replica"]+" "+labels["type_url"]] = m.GetGauge().GetValue()
		}
	}
	return out
}

func TestSlowReplicaIsUpdatingThenBehindThenInSync(t *testing.T) {
	f := newFixture(t)
	for id, name := range []string{"pod-a", "pod-b"} {
		f.open(ServerMain, int64(id), "10.0.0.1")
		f.Request(ServerMain, int64(id), subscribe(node(name), clusters))
		f.Response(ServerMain, int64(id), sent(clusters, "7", "1"))
	}
	f.Request(ServerMain, 0, answer(clusters, "7", "1"))
	since := f.clock

	assert.Equal(t, StateInSync, f.replica("pod-a").State)
	assert.Equal(t, StateUpdating, f.replica("pod-b").State)

	f.clock = f.clock.Add(behindThreshold)
	assert.Equal(t, StateInSync, f.replica("pod-a").State)
	b := f.replica("pod-b")
	assert.Equal(t, StateBehind, b.State)
	assert.Equal(t, since, b.BehindSince)
	assert.Equal(t, "7", b.Resources[0].SentVersion)
	assert.Empty(t, b.Resources[0].AcceptedVersion)
	assert.Equal(t, map[string]float64{"pod-a " + clusters: 0, "pod-b " + clusters: float64(since.Unix())}, gauge(t))

	f.Request(ServerMain, 1, answer(clusters, "7", "1"))
	b = f.replica("pod-b")
	assert.Equal(t, StateInSync, b.State)
	assert.Zero(t, b.BehindSince)
	assert.Equal(t, "7", b.Resources[0].AcceptedVersion)
	assert.Zero(t, gauge(t)["pod-b "+clusters])
}

func TestBehindIsLoggedOnceWhenItStartsAndEnds(t *testing.T) {
	f := newFixture(t)
	f.now, f.threshold = time.Now, 20*time.Millisecond
	f.open(ServerPolicy, 1, "10.0.0.1")
	f.Request(ServerPolicy, 1, subscribe(node("pod-a"), "chains"))
	f.Response(ServerPolicy, 1, sent("chains", "3", "1"))

	require.Eventually(t, func() bool { return f.log.count("replica is behind") == 1 }, 5*time.Second, 5*time.Millisecond)
	f.Request(ServerPolicy, 1, answer("chains", "3", "1"))
	assert.Equal(t, 1, f.log.count("up to date again"))
	assert.Equal(t, 1, f.log.count("replica is behind"))
	assert.Positive(t, f.log.count("replica=pod-a"))
}

func TestFastReplicaIsNeverLoggedAsBehind(t *testing.T) {
	f := newFixture(t)
	f.now, f.threshold = time.Now, 30*time.Millisecond
	f.open(ServerPolicy, 1, "10.0.0.1")
	f.Request(ServerPolicy, 1, subscribe(node("pod-a"), "chains"))
	for i := range 20 {
		v := fmt.Sprint(i)
		f.Response(ServerPolicy, 1, sent("chains", v, v))
		f.Request(ServerPolicy, 1, answer("chains", v, v))
		time.Sleep(4 * time.Millisecond)
	}
	assert.Zero(t, f.log.count("behind"))
	assert.Zero(t, f.log.count("up to date again"), "nothing was behind, so nothing recovered")
}

func TestRejection(t *testing.T) {
	withDetail := func(req *discovery.DiscoveryRequest) *discovery.DiscoveryRequest {
		req.ErrorDetail = status.New(codes.Internal, "bad regex "+strings.Repeat("é", maxErrorLength)).Proto()
		return req
	}
	for name, reject := range map[string]func(version, nonce string) *discovery.DiscoveryRequest{
		"with error detail": func(v, n string) *discovery.DiscoveryRequest { return withDetail(answer(routes, v, n)) },
		// Runtimes before this field was sent answer with the version they kept.
		"old runtime without error detail": func(v, n string) *discovery.DiscoveryRequest { return answer(routes, v, n) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.open(ServerPolicy, 1, "10.0.0.1")
			f.Request(ServerPolicy, 1, subscribe(node("pod-a"), routes))
			f.Response(ServerPolicy, 1, sent(routes, "1", "1"))
			f.Request(ServerPolicy, 1, answer(routes, "1", "1"))

			since := f.clock
			// The snapshot cache sends a rejected snapshot again at once, so this repeats.
			for i := 2; i < 50; i++ {
				f.Response(ServerPolicy, 1, sent(routes, "2", fmt.Sprint(i)))
				f.Request(ServerPolicy, 1, reject("1", fmt.Sprint(i)))
				f.clock = f.clock.Add(time.Second)
			}
			r := f.replica("pod-a")
			assert.Equal(t, StateRejected, r.State)
			assert.Equal(t, since, r.BehindSince, "behind since the first rejected update, not the latest")
			assert.Equal(t, "1", r.Resources[0].AcceptedVersion)
			assert.Equal(t, "2", r.Resources[0].RejectedVersion)
			assert.LessOrEqual(t, len(r.Resources[0].LastError), maxErrorLength+3)
			assert.Equal(t, 1, f.log.count("rejected a configuration update"), "one log line for a version")
			assert.Equal(t, float64(since.Unix()), gauge(t)["pod-a "+routes])

			// While the fixed update is on its way the replica still runs the old one.
			f.Response(ServerPolicy, 1, sent(routes, "3", "50"))
			assert.Equal(t, StateRejected, f.replica("pod-a").State)
			f.Request(ServerPolicy, 1, answer(routes, "3", "50"))
			assert.Equal(t, StateInSync, f.replica("pod-a").State)
			assert.Equal(t, 1, f.log.count("up to date again"))
		})
	}
}

func TestIdentityComesFromTheFirstMessageOnly(t *testing.T) {
	f := newFixture(t)
	f.open(ServerMain, 1, "10.0.0.1")
	f.Request(ServerMain, 1, subscribe(node("pod-a"), clusters))
	f.Request(ServerMain, 1, subscribe(nil, routes, "shared"))
	r := f.replica("pod-a")
	assert.Len(t, r.Resources, 2)
	assert.Equal(t, ComponentRouter, r.Component)
}

func TestReplicaWithoutAUsableNameGoesByItsAddress(t *testing.T) {
	for _, name := range []string{"", "bad name", "x\nforged log line", strings.Repeat("a", 254)} {
		f := newFixture(t)
		f.open(ServerMain, 1, "10.0.0.7")
		f.Request(ServerMain, 1, subscribe(node(name), clusters))
		assert.Equal(t, "10.0.0.7", f.replica("10.0.0.7").Name, "%q", name)
	}
}

func TestStaleAndForeignAnswersAreIgnored(t *testing.T) {
	f := newFixture(t)
	f.open(ServerMain, 1, "10.0.0.1")
	// After a reconnect the first request names the version another controller sent.
	first := subscribe(node("pod-a"), clusters)
	first.VersionInfo = "9"
	f.Request(ServerMain, 1, first)
	f.Response(ServerMain, 1, sent(clusters, "9", "5"))
	assert.Empty(t, f.replica("pod-a").Resources[0].AcceptedVersion)
	f.Request(ServerMain, 1, answer(clusters, "9", "4"))
	assert.Equal(t, StateUpdating, f.replica("pod-a").State, "a stale nonce answers nothing")
	// Nonces are per type: another type's answer must not count for this one.
	f.Request(ServerMain, 1, subscribe(nil, routes, "shared"))
	f.Request(ServerMain, 1, answer(routes, "9", "5", "shared"))
	assert.Equal(t, StateUpdating, f.replica("pod-a").State)
}

// Envoy drops a route update that arrives while it is replacing the listener that uses it,
// then subscribes again with the latest nonce and the version it still has.
func TestEnvoyAskingAgainWithoutAnErrorIsNotARejection(t *testing.T) {
	f := newFixture(t)
	f.open(ServerMain, 1, "10.0.0.1")
	f.Request(ServerMain, 1, subscribe(node("pod-a"), routes, "shared"))
	f.Response(ServerMain, 1, sent(routes, "2", "1"))
	since := f.clock
	f.clock = f.clock.Add(time.Second)
	f.Request(ServerMain, 1, answer(routes, "", "1", "shared"))
	f.Response(ServerMain, 1, sent(routes, "2", "2"))

	r := f.replica("pod-a")
	assert.Equal(t, StateUpdating, r.State)
	assert.Equal(t, since, r.BehindSince)
	assert.Zero(t, f.log.count("rejected"))
	f.Request(ServerMain, 1, answer(routes, "2", "2", "shared"))
	assert.Equal(t, StateInSync, f.replica("pod-a").State)
}

func TestUnsubscribedTypeIsNotBehind(t *testing.T) {
	f := newFixture(t)
	f.open(ServerMain, 1, "10.0.0.1")
	f.Request(ServerMain, 1, subscribe(node("pod-a"), clusters))
	f.Request(ServerMain, 1, subscribe(nil, routes, "shared"))
	f.Response(ServerMain, 1, sent(routes, "2", "1"))
	// Envoy drops the subscription without answering the response in flight.
	f.Request(ServerMain, 1, answer(routes, "1", "0"))
	f.Response(ServerMain, 1, sent(routes, "3", "2"))
	f.clock = f.clock.Add(time.Hour)
	r := f.replica("pod-a")
	assert.Equal(t, StateInSync, r.State)
	assert.Len(t, r.Resources, 1)
	assert.NotContains(t, gauge(t), "pod-a "+routes)

	// Subscribed again, it still has to accept what it left unanswered.
	f.Request(ServerMain, 1, answer(routes, "1", "0", "shared"))
	r = f.replica("pod-a")
	assert.Equal(t, StateUpdating, r.State)
	assert.Equal(t, f.clock, r.BehindSince, "not since before it stopped using the type")
	f.Request(ServerMain, 1, answer(routes, "3", "2", "shared"))
	assert.Equal(t, StateInSync, f.replica("pod-a").State)
}

// A connection that died silently is closed only after its keepalive times out, by when the
// replica is back on a new one.
func TestOldConnectionClosingAfterTheNewOneIsUp(t *testing.T) {
	f := newFixture(t)
	for id := range int64(2) {
		f.open(ServerMain, id, "10.0.0.1")
		f.Request(ServerMain, id, subscribe(node("pod-a"), clusters))
		f.Response(ServerMain, id, sent(clusters, fmt.Sprint(id), "1"))
	}
	f.Request(ServerMain, 1, answer(clusters, "1", "1"))
	f.StreamClosed(ServerMain, 0)
	r := f.replica("pod-a")
	assert.Equal(t, StateInSync, r.State)
	assert.Equal(t, "1", r.Resources[0].AcceptedVersion)
	assert.Equal(t, map[string]float64{"pod-a " + clusters: 0}, gauge(t))

	f.StreamClosed(ServerMain, 1)
	assert.Equal(t, StateDisconnected, f.replica("pod-a").State, "the newest connection is not replaced by an older one")
}

func TestReplicasSharingAnAddressDoNotReplaceEachOther(t *testing.T) {
	f := newFixture(t)
	connect := func(id int64) {
		f.open(ServerMain, id, "127.0.0.6")
		f.Request(ServerMain, id, subscribe(node(""), clusters))
	}
	connect(0)
	connect(1)
	f.StreamClosed(ServerMain, 0)
	assert.Equal(t, StateDisconnected, f.replica("127.0.0.6").State, "it can be another replica that is still connected")

	f.clock = f.clock.Add(time.Second)
	f.StreamClosed(ServerMain, 1)
	connect(2)
	assert.Equal(t, StateDisconnected, f.replica("127.0.0.6").State, "two left and one came back")
	connect(3)
	assert.Equal(t, StateInSync, f.replica("127.0.0.6").State, "both are back")
}

// A Router asks for several types on its one stream; together they are still one replica.
func TestReconnectWithSeveralTypesTakesOverFromOneReplica(t *testing.T) {
	f := newFixture(t)
	connect := func(id int64) {
		f.open(ServerMain, id, "127.0.0.6")
		f.Request(ServerMain, id, subscribe(node(""), clusters))
		f.Request(ServerMain, id, subscribe(nil, routes, "shared"))
	}
	connect(0)
	connect(1)
	f.StreamClosed(ServerMain, 0)
	f.StreamClosed(ServerMain, 1)
	connect(2)
	assert.Equal(t, StateDisconnected, f.replica("127.0.0.6").State, "two left and one came back")
	connect(3)
	assert.Equal(t, StateInSync, f.replica("127.0.0.6").State)
}

// A type that the replica no longer uses after reconnecting must not keep it disconnected.
func TestReconnectWithFewerTypesIsInSync(t *testing.T) {
	for _, oldClosesFirst := range []bool{true, false} {
		f := newFixture(t)
		f.open(ServerMain, 0, "10.0.0.1")
		f.Request(ServerMain, 0, subscribe(node("pod-a"), clusters))
		f.Request(ServerMain, 0, subscribe(nil, routes, "shared"))
		if oldClosesFirst {
			f.StreamClosed(ServerMain, 0)
		}
		f.open(ServerMain, 1, "10.0.0.1")
		f.Request(ServerMain, 1, subscribe(node("pod-a"), clusters))
		if !oldClosesFirst {
			f.StreamClosed(ServerMain, 0)
		}
		r := f.replica("pod-a")
		assert.Equal(t, StateInSync, r.State, "old closes first: %t", oldClosesFirst)
		assert.Len(t, r.Resources, 1)
	}
}

// Runtimes that predate replica names must not stay disconnected after a short network cut.
func TestReplicaKnownByAddressReconnects(t *testing.T) {
	f := newFixture(t)
	f.open(ServerMain, 0, "10.0.0.7")
	f.Request(ServerMain, 0, subscribe(node(""), clusters))
	f.StreamClosed(ServerMain, 0)
	f.open(ServerMain, 1, "10.0.0.7")
	f.Request(ServerMain, 1, subscribe(node(""), clusters))
	assert.Equal(t, StateInSync, f.replica("10.0.0.7").State)
}

func TestEquallyStaleStreamsShowTheOldestUpdate(t *testing.T) {
	f := newFixture(t)
	first := f.clock
	for id := range int64(8) {
		f.open(ServerMain, 8-id, "127.0.0.6")
		f.Request(ServerMain, 8-id, subscribe(node(""), clusters))
		f.Response(ServerMain, 8-id, sent(clusters, "1", "1"))
		f.clock = f.clock.Add(time.Minute)
	}
	for range 50 {
		require.Equal(t, first, f.replica("127.0.0.6").Resources[0].BehindSince)
	}
}

func TestDisconnectAndReconnect(t *testing.T) {
	f := newFixture(t)
	f.open(ServerMain, 1, "10.0.0.1")
	f.Request(ServerMain, 1, subscribe(node("pod-a"), clusters))
	f.Response(ServerMain, 1, sent(clusters, "1", "1"))
	f.StreamClosed(ServerMain, 1)

	r := f.replica("pod-a")
	assert.Equal(t, StateDisconnected, r.State)
	assert.Equal(t, f.clock, r.DisconnectedAt)
	assert.Empty(t, gauge(t), "a replica that left has no series")

	f.clock = f.clock.Add(time.Minute)
	f.open(ServerMain, 2, "10.0.0.2")
	f.Request(ServerMain, 2, subscribe(node("pod-a"), clusters))
	require.Len(t, f.Replicas(), 1)
	r = f.replica("pod-a")
	assert.Equal(t, StateInSync, r.State)
	assert.Equal(t, "10.0.0.2", r.Address)
	assert.Zero(t, r.DisconnectedAt)

	// A late answer on the closed stream changes nothing.
	f.Request(ServerMain, 1, answer(clusters, "1", "1"))
	f.Response(ServerMain, 1, sent(clusters, "2", "2"))
	require.Len(t, f.Replicas(), 1)
}

func TestDisconnectedReplicasAreForgotten(t *testing.T) {
	f := newFixture(t)
	for i := range int64(maxDisconnected + 20) {
		f.open(ServerMain, i, "10.0.0.1")
		f.Request(ServerMain, i, subscribe(node(fmt.Sprintf("pod-%d", i)), clusters))
		f.clock = f.clock.Add(time.Millisecond)
		f.StreamClosed(ServerMain, i)
	}
	replicas := f.Replicas()
	require.Len(t, replicas, maxDisconnected)
	for _, r := range replicas {
		assert.NotEqual(t, "pod-0", r.Name, "the oldest go first")
	}
	f.clock = f.clock.Add(disconnectedRetention + time.Second)
	assert.Empty(t, f.Replicas())
}

func TestReplicasSharingANameShowTheWorst(t *testing.T) {
	f := newFixture(t)
	for id := range int64(2) {
		f.open(ServerMain, id, "127.0.0.6") // as through a sidecar proxy
		f.Request(ServerMain, id, subscribe(node(""), clusters))
		f.Response(ServerMain, id, sent(clusters, "1", "1"))
	}
	f.Request(ServerMain, 1, answer(clusters, "1", "1"))
	since := f.clock
	f.clock = f.clock.Add(time.Hour)
	require.Len(t, f.Replicas(), 1)
	assert.Equal(t, StateBehind, f.replica("127.0.0.6").State)

	f.StreamClosed(ServerMain, 1)
	assert.Equal(t, float64(since.Unix()), gauge(t)["127.0.0.6 "+clusters], "the series stays for the stream that is left")
}

func TestEventGatewayStreamsFormOneReplica(t *testing.T) {
	f := newFixture(t)
	n := node("eg-a")
	n.Cluster = "event-gateway"
	for id, typeURL := range []string{"channels", "keys", "secrets"} {
		f.open(ServerPolicy, int64(id), "10.0.0.1")
		f.Request(ServerPolicy, int64(id), subscribe(n, typeURL))
	}
	f.StreamClosed(ServerPolicy, 1)
	r := f.replica("eg-a")
	assert.Equal(t, ComponentEventGateway, r.Component)
	assert.Len(t, r.Resources, 3)
	assert.Equal(t, StateDisconnected, r.State, "one lost stream is enough to go stale")

	f.open(ServerPolicy, 9, "10.0.0.1")
	f.Request(ServerPolicy, 9, subscribe(n, "keys"))
	assert.Equal(t, StateInSync, f.replica("eg-a").State)
}

func TestNilTrackerRecordsNothing(t *testing.T) {
	var tr *Tracker
	tr.StreamOpened(context.Background(), ServerMain, 1)
	tr.Request(ServerMain, 1, subscribe(node("a"), clusters))
	tr.Response(ServerMain, 1, sent(clusters, "1", "1"))
	tr.StreamClosed(ServerMain, 1)
	assert.Empty(t, tr.Replicas())
}
