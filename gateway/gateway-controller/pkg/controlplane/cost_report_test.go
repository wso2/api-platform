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

package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/counters"
)

// ---- a stub control plane over a real WebSocket ----

type stubAction struct {
	drop    bool          // close the connection after applying, without an ack
	swallow bool          // apply, send no ack
	delay   time.Duration // send the ack this much later
	dup     bool          // send the ack twice
	reject  string        // answer rejected with this reason, apply nothing
}

type stubReceipt struct {
	source string
	seq    uint64
	rows   int
	body   string
}

type stubConn struct {
	c  *websocket.Conn
	mu sync.Mutex
}

func (s *stubConn) write(v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.c.WriteJSON(v)
}

// stubCP applies cost batches the way the control plane must: de-duplicated by
// (source, seq), one total per cost key.
type stubCP struct {
	srv *httptest.Server

	mu        sync.Mutex
	applied   map[string]map[uint64]bool
	micros    map[string]int64
	missing   map[string]uint64
	received  []stubReceipt
	unacked   map[uint64]bool
	overlap   int // receipts that arrived while another batch was unacknowledged
	acksSent  int
	rule      func(n int, m CostReportMessage) stubAction
	connCount int
}

func newStubCP(t *testing.T) *stubCP {
	t.Helper()
	cp := &stubCP{
		applied: map[string]map[uint64]bool{}, micros: map[string]int64{}, missing: map[string]uint64{},
		unacked: map[uint64]bool{},
	}
	up := websocket.Upgrader{}
	cp.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		cp.mu.Lock()
		cp.connCount++
		cp.mu.Unlock()
		sc := &stubConn{c: c}
		defer c.Close()
		for {
			_, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			var m CostReportMessage
			if json.Unmarshal(data, &m) != nil || m.Type != costReportType {
				continue
			}
			if !cp.handle(sc, m, string(data)) {
				return
			}
		}
	}))
	t.Cleanup(cp.srv.Close)
	return cp
}

func (cp *stubCP) url() string { return "ws" + strings.TrimPrefix(cp.srv.URL, "http") }

func (cp *stubCP) handle(sc *stubConn, m CostReportMessage, body string) bool {
	p := m.Payload
	cp.mu.Lock()
	cp.received = append(cp.received, stubReceipt{p.Source, p.Seq, len(p.Rows), body})
	n := len(cp.received)
	cp.unacked[p.Seq] = true
	if len(cp.unacked) > 1 {
		cp.overlap++
	}
	var act stubAction
	if cp.rule != nil {
		act = cp.rule(n, m)
	}
	status := costAckApplied
	switch {
	case act.reject != "":
		status = costAckRejected
	case cp.applied[p.Source][p.Seq]:
		status = costAckDuplicate
	default:
		if cp.applied[p.Source] == nil {
			cp.applied[p.Source] = map[uint64]bool{}
		}
		cp.applied[p.Source][p.Seq] = true
		for _, row := range p.Rows {
			cp.micros[row.CostKey] += parseMicros(row.Cost)
			cp.missing[row.CostKey] += row.MissingPriceRequests
		}
	}
	cp.mu.Unlock()

	if act.drop {
		return false
	}
	if act.swallow {
		return true
	}
	ack := CostAckMessage{Type: costAckType, Payload: CostAckPayload{
		Source: p.Source, Seq: p.Seq, Status: status, Applied: len(p.Rows), Reason: act.reject,
	}}
	send := func() {
		sc.write(ack)
		cp.mu.Lock()
		cp.acksSent++
		delete(cp.unacked, p.Seq)
		cp.mu.Unlock()
		if act.dup {
			sc.write(ack)
		}
	}
	if act.delay > 0 {
		go func() { time.Sleep(act.delay); send() }()
	} else {
		send()
	}
	return true
}

func (cp *stubCP) total(key string) int64 {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return cp.micros[costKeyOf(key)]
}

func (cp *stubCP) receipts() []stubReceipt {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return append([]stubReceipt(nil), cp.received...)
}

func parseMicros(s string) int64 {
	whole, frac, _ := strings.Cut(s, ".")
	w, _ := strconv.ParseInt(whole, 10, 64)
	frac = (frac + "000000")[:6]
	f, _ := strconv.ParseInt(frac, 10, 64)
	return w*1_000_000 + f
}

// ---- the gateway side of the connection ----

type testLink struct {
	url  string
	r    *CostReporter
	mu   sync.Mutex
	conn *websocket.Conn
	wmu  sync.Mutex
	sent atomic.Int64
}

func (l *testLink) send(b []byte) error {
	l.mu.Lock()
	c := l.conn
	l.mu.Unlock()
	if c == nil {
		return errors.New("no active WebSocket connection")
	}
	l.sent.Add(1)
	l.wmu.Lock()
	defer l.wmu.Unlock()
	return c.WriteMessage(websocket.TextMessage, b)
}

func (l *testLink) connected() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.conn != nil
}

func (l *testLink) connect(t *testing.T) {
	t.Helper()
	c, _, err := websocket.DefaultDialer.Dial(l.url, nil)
	require.NoError(t, err)
	l.mu.Lock()
	l.conn = c
	l.mu.Unlock()
	go func() {
		for {
			_, msg, err := c.ReadMessage()
			if err != nil {
				l.mu.Lock()
				if l.conn == c {
					l.conn = nil
				}
				l.mu.Unlock()
				return
			}
			l.r.HandleAck(msg)
		}
	}()
	l.r.Reconnected()
}

func (l *testLink) drop() {
	l.mu.Lock()
	c := l.conn
	l.conn = nil
	l.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

// keepConnected reconnects after delay whenever the connection is gone, until stop.
func (l *testLink) keepConnected(t *testing.T, delay time.Duration, stop <-chan struct{}) {
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(delay):
			}
			if !l.connected() {
				c, _, err := websocket.DefaultDialer.Dial(l.url, nil)
				if err != nil {
					continue
				}
				l.mu.Lock()
				l.conn = c
				l.mu.Unlock()
				go func() {
					for {
						_, msg, err := c.ReadMessage()
						if err != nil {
							l.mu.Lock()
							if l.conn == c {
								l.conn = nil
							}
							l.mu.Unlock()
							return
						}
						l.r.HandleAck(msg)
					}
				}()
				l.r.Reconnected()
			}
		}
	}()
}

// ---- helpers ----

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var costMonth = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

var costReportCounter atomic.Int64

// costValuesOf is what is known about the cost a test calls id.
func costValuesOf(id string) []budgetspend.Value {
	return []budgetspend.Value{{Type: "agent", Value: "support-" + id}, {Type: "llmProvider", Value: "openai"}, {Type: "model", Value: "gpt-4o"}}
}

// costKeyOf is the key the control plane knows that cost by.
func costKeyOf(id string) string { return budgetspend.CostID(budgetspend.Labels(costValuesOf(id))) }

// addCost adds micros of cost, and optionally missing-price requests, for the cost id the way
// the engine's report does.
func addCost(t testing.TB, s *counters.CostStore, id string, micros int64, missing int) {
	t.Helper()
	counter := budgetspend.Who(costValuesOf(id))
	adds := []counterproto.Add{{
		Key:   counterproto.KeyFor(budgetspend.NamespaceCost, counter, costMonth),
		Delta: float64(micros) / 1e6,
	}}
	if missing > 0 {
		adds = append(adds, counterproto.Add{
			Key:   counterproto.KeyFor(budgetspend.NamespaceCostMissingPrice, counter, costMonth),
			Delta: float64(missing),
		})
	}
	_, err := s.Sync(context.Background(), "engine", fmt.Sprintf("r%d", costReportCounter.Add(1)), adds, nil)
	require.NoError(t, err)
}

type costRig struct {
	store *counters.CostStore
	r     *CostReporter
	link  *testLink
	cp    *stubCP
	logs  *logBuffer
	stop  chan struct{}
}

// newCostRig connects (unless offline) a reporter with fast timing to a stub control plane:
// 10 ms ticks, 150 ms ack timeout, 10 ms .. 80 ms backoff.
func newCostRig(t *testing.T, cp *stubCP, connect bool, opts ...func(*CostReporter)) *costRig {
	t.Helper()
	logs := &logBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	store := counters.NewCostStore(logger)
	link := &testLink{url: cp.url()}
	r := NewCostReporter(store.Source(), store, link.send, link.connected, func() bool { return true }, logger)
	r.interval, r.ackTimeout, r.backoffMin, r.backoffMax = 10*time.Millisecond, 150*time.Millisecond, 10*time.Millisecond, 80*time.Millisecond
	r.settleWait = 0 // the shutdown tests that need it set it
	for _, opt := range opts {
		opt(r)
	}
	link.r = r
	rig := &costRig{store: store, r: r, link: link, cp: cp, logs: logs, stop: make(chan struct{})}
	if connect {
		link.connect(t)
	}
	go r.Run(rig.stop)
	time.Sleep(20 * time.Millisecond) // let the wake-up of the connect pass
	t.Cleanup(func() { close(rig.stop); link.drop() })
	return rig
}

func (rig *costRig) batchInFlight() bool {
	rig.r.mu.Lock()
	defer rig.r.mu.Unlock()
	return rig.r.batch != nil
}

func (rig *costRig) seqNow() uint64 {
	rig.r.mu.Lock()
	defer rig.r.mu.Unlock()
	return rig.r.seq
}

func (rig *costRig) drained() bool { return !rig.batchInFlight() && rig.store.Len() == 0 }

// ---- failure table ----

// (a) The connection drops after the send, before any ack: the same batch goes out again after
// the reconnect and the control plane, which de-duplicates, applies it once.
func TestCostReport_ConnectionDroppedAfterSendResendsTheSameBatch(t *testing.T) {
	cp := newStubCP(t)
	cp.rule = func(n int, _ CostReportMessage) stubAction { return stubAction{drop: n == 1} }
	rig := newCostRig(t, cp, true)
	stop := make(chan struct{})
	defer close(stop)
	rig.link.keepConnected(t, 20*time.Millisecond, stop)

	addCost(t, rig.store, "k1", 1_500_000, 0)
	require.Eventually(t, rig.drained, 5*time.Second, 10*time.Millisecond)

	got := cp.receipts()
	require.Len(t, got, 2)
	assert.Equal(t, got[0].body, got[1].body, "the resend is identical: same seq, same rows")
	assert.Equal(t, int64(1_500_000), cp.total("k1"), "applied once")
}

// (b) The ack is lost although the control plane applied: the resend gets a duplicate ack,
// which releases the batch; the total is right.
func TestCostReport_LostAckResendGetsDuplicate(t *testing.T) {
	cp := newStubCP(t)
	cp.rule = func(n int, _ CostReportMessage) stubAction { return stubAction{swallow: n == 1} }
	rig := newCostRig(t, cp, true)

	addCost(t, rig.store, "k1", 2_000_000, 1)
	require.Eventually(t, rig.drained, 5*time.Second, 10*time.Millisecond)

	got := cp.receipts()
	require.Len(t, got, 2)
	assert.Equal(t, got[0].seq, got[1].seq)
	assert.Equal(t, int64(2_000_000), cp.total("k1"))
	assert.Equal(t, uint64(1), cp.missing[costKeyOf("k1")])
	assert.Contains(t, rig.logs.String(), "status=duplicate")
}

// (c) An ack later than the timeout: the batch is sent again with the same seq; the late first
// ack releases it once, the duplicate ack that follows is stale and changes nothing.
func TestCostReport_AckAfterTimeoutReleasesOnceAndLaterAcksAreStale(t *testing.T) {
	cp := newStubCP(t)
	cp.rule = func(n int, _ CostReportMessage) stubAction {
		if n == 1 {
			return stubAction{delay: 400 * time.Millisecond}
		}
		return stubAction{delay: 600 * time.Millisecond}
	}
	rig := newCostRig(t, cp, true)

	addCost(t, rig.store, "k1", 1_000_000, 0)
	require.Eventually(t, func() bool { return len(cp.receipts()) >= 2 }, 5*time.Second, 10*time.Millisecond)
	got := cp.receipts()
	assert.Equal(t, got[0].body, got[1].body)
	require.Eventually(t, rig.drained, 5*time.Second, 10*time.Millisecond, "the late first ack releases the batch")

	// New cost gets seq 2; the stale duplicate ack of seq 1 arriving now must not release it.
	addCost(t, rig.store, "k1", 3_000_000, 0)
	require.Eventually(t, func() bool { return rig.seqNow() == 2 }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(700 * time.Millisecond) // the second ack of seq 1 arrives in this window
	require.Eventually(t, rig.drained, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, int64(4_000_000), cp.total("k1"))
	assert.Contains(t, rig.logs.String(), "Stale or unknown cost.ack ignored")
}

// (d) The control plane is away for a long time while traffic continues: pending accumulates,
// nothing is sent, and after the reconnect everything arrives, in batch order, exactly.
func TestCostReport_OutageKeepsPendingAndDeliversAfterReconnect(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, false)

	var want int64
	for i := 0; i < 300; i++ {
		addCost(t, rig.store, fmt.Sprintf("k%d", i%7), 1_000+int64(i), 0)
		want += 1_000 + int64(i)
		time.Sleep(time.Millisecond)
	}
	assert.Empty(t, cp.receipts(), "nothing is sent while disconnected")
	assert.Equal(t, 7, rig.store.Len(), "pending keeps accumulating, bounded by distinct keys")
	assert.Equal(t, int64(0), rig.link.sent.Load())

	rig.link.connect(t)
	require.Eventually(t, rig.drained, 5*time.Second, 10*time.Millisecond)
	var sum int64
	for i := 0; i < 7; i++ {
		sum += cp.total(fmt.Sprintf("k%d", i))
	}
	assert.Equal(t, want, sum)
	var last uint64
	for _, r := range cp.receipts() {
		assert.Greater(t, r.seq, last, "batches arrive in order")
		last = r.seq
	}
}

// (e) More than 500 pending keys go in several batches, one after another, one in flight.
func TestCostReport_MoreThan500KeysGoInSequentialBatches(t *testing.T) {
	cp := newStubCP(t)
	cp.rule = func(int, CostReportMessage) stubAction { return stubAction{delay: 20 * time.Millisecond} }
	rig := newCostRig(t, cp, false)
	for i := 0; i < 1200; i++ {
		addCost(t, rig.store, fmt.Sprintf("key-%04d", i), 1_000_000, 0)
	}
	rig.link.connect(t)
	require.Eventually(t, rig.drained, 10*time.Second, 10*time.Millisecond)

	got := cp.receipts()
	require.Len(t, got, 3)
	assert.Equal(t, []int{500, 500, 200}, []int{got[0].rows, got[1].rows, got[2].rows})
	assert.Equal(t, []uint64{1, 2, 3}, []uint64{got[0].seq, got[1].seq, got[2].seq})
	cp.mu.Lock()
	assert.Zero(t, cp.overlap, "a batch is sent only after the previous one was acknowledged")
	assert.Len(t, cp.micros, 1200)
	cp.mu.Unlock()
}

// (f) Cost added while a batch is in flight lands in pending: neither lost nor counted twice.
// Run with -race.
func TestCostReport_CostAddedWhileInFlightIsNotLostOrDoubled(t *testing.T) {
	cp := newStubCP(t)
	cp.rule = func(int, CostReportMessage) stubAction { return stubAction{delay: 30 * time.Millisecond} }
	rig := newCostRig(t, cp, true)

	var want atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				addCost(t, rig.store, "shared", 7_000, 1)
				want.Add(7_000)
				time.Sleep(time.Millisecond)
			}
		}(w)
	}
	wg.Wait()
	require.Eventually(t, rig.drained, 10*time.Second, 10*time.Millisecond)
	assert.Equal(t, want.Load(), cp.total("shared"))
	cp.mu.Lock()
	assert.Equal(t, uint64(600), cp.missing[costKeyOf("shared")])
	assert.Zero(t, cp.overlap)
	cp.mu.Unlock()
}

// (g) A rejected batch is dropped, an error is logged with the reason, and only that batch is lost.
func TestCostReport_RejectedAckDropsOnlyThatBatch(t *testing.T) {
	cp := newStubCP(t)
	cp.rule = func(n int, _ CostReportMessage) stubAction {
		if n == 1 {
			return stubAction{reject: "unknown schema"}
		}
		return stubAction{}
	}
	rig := newCostRig(t, cp, true)

	addCost(t, rig.store, "bad", 1_000_000, 0)
	require.Eventually(t, rig.drained, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, int64(0), cp.total("bad"))
	assert.Len(t, cp.receipts(), 1, "a rejected batch is not sent again")
	assert.Regexp(t, `level=ERROR msg="Control plane rejected a cost batch; it is dropped".*reason="unknown schema"`, rig.logs.String())

	addCost(t, rig.store, "good", 2_000_000, 0)
	require.Eventually(t, rig.drained, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, int64(2_000_000), cp.total("good"))
	assert.Equal(t, uint64(2), cp.receipts()[1].seq)
}

// (h) An ack for another seq or another source is ignored.
func TestCostReport_StaleOrUnknownAckIsIgnored(t *testing.T) {
	logs := &logBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	store := counters.NewCostStore(logger)
	// Connected by its own account but every send fails: the batch stays in flight.
	rig := &costRig{store: store, logs: logs}
	rig.r = NewCostReporter(store.Source(), store, func([]byte) error { return errors.New("down") },
		func() bool { return true }, func() bool { return true }, logger)
	addCost(t, store, "k1", 1_000_000, 0)
	inflight, built := rig.r.step()
	require.True(t, inflight && built)
	seq := rig.r.batch.seq

	ack := func(source string, seq uint64) []byte {
		b, _ := json.Marshal(CostAckMessage{Type: costAckType, Payload: CostAckPayload{Source: source, Seq: seq, Status: costAckApplied}})
		return b
	}
	rig.r.HandleAck(ack(rig.r.source, seq+1))
	rig.r.HandleAck(ack("another-source", seq))
	rig.r.HandleAck([]byte("{not json"))
	assert.True(t, rig.batchInFlight(), "the batch stays until its own ack")
	assert.Contains(t, rig.logs.String(), "Stale or unknown cost.ack ignored")

	rig.r.HandleAck(ack(rig.r.source, seq))
	assert.False(t, rig.batchInFlight())
}

// (j) After the ack nothing is kept: no batch, and pending is empty.
func TestCostReport_MemoryIsReleasedAfterAck(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, true)
	for i := 0; i < 50; i++ {
		addCost(t, rig.store, fmt.Sprintf("k%d", i), 1_250_000, 1)
	}
	require.Eventually(t, rig.drained, 5*time.Second, 10*time.Millisecond)
	rig.r.mu.Lock()
	assert.Nil(t, rig.r.batch)
	rig.r.mu.Unlock()
	assert.Zero(t, rig.store.Len())
	assert.Contains(t, rig.logs.String(), "released from memory")
}

// (k) A graceful shutdown makes one last attempt: Flush sends what is pending and returns
// once acknowledged, even though the periodic timer never fired.
func TestCostReport_FlushOnShutdown(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, true, func(r *CostReporter) { r.interval = time.Hour })
	addCost(t, rig.store, "k1", 4_000_000, 0)

	start := time.Now()
	rig.r.Flush(2 * time.Second)
	assert.Less(t, time.Since(start), 2*time.Second)
	assert.True(t, rig.drained())
	assert.Equal(t, int64(4_000_000), cp.total("k1"))

	// Disconnected: Flush gives up at once and keeps the data.
	rig.link.drop()
	addCost(t, rig.store, "k2", 1_000_000, 0)
	start = time.Now()
	rig.r.Flush(2 * time.Second)
	assert.Less(t, time.Since(start), time.Second)
	assert.Equal(t, 1, rig.store.Len())
}

// Shutdown, as Client.Stop does it before closing the connection: pending cost is sent and the
// flush waits for the ack, then returns at once.
func TestCostReport_StopFlushesPendingAndWaitsForTheAck(t *testing.T) {
	cp := newStubCP(t)
	cp.rule = func(int, CostReportMessage) stubAction { return stubAction{delay: 150 * time.Millisecond} }
	rig := newCostRig(t, cp, true, func(r *CostReporter) { r.interval = time.Hour })
	addCost(t, rig.store, "k1", 4_000_000, 1)

	start := time.Now()
	rig.r.Flush(costFlushTimeout)
	took := time.Since(start)
	assert.GreaterOrEqual(t, took, 150*time.Millisecond, "it waited for the ack")
	assert.Less(t, took, time.Second, "and left as soon as it came")
	assert.True(t, rig.drained())
	assert.Equal(t, int64(4_000_000), cp.total("k1"))
}

// An unacknowledged batch in flight is sent again at shutdown, and the flush waits for that ack.
func TestCostReport_StopResendsTheBatchInFlight(t *testing.T) {
	cp := newStubCP(t)
	cp.rule = func(n int, _ CostReportMessage) stubAction { return stubAction{swallow: n == 1} }
	rig := newCostRig(t, cp, true, func(r *CostReporter) { r.ackTimeout = time.Hour })
	addCost(t, rig.store, "k1", 2_000_000, 0)
	require.Eventually(t, func() bool { return len(cp.receipts()) == 1 }, 2*time.Second, 5*time.Millisecond)
	require.True(t, rig.batchInFlight())

	rig.r.Flush(costFlushTimeout)
	assert.True(t, rig.drained())
	got := cp.receipts()
	require.Len(t, got, 2)
	assert.Equal(t, got[0].body, got[1].body, "the same batch")
	assert.Equal(t, int64(2_000_000), cp.total("k1"))
}

// With a control plane that never acknowledges, the flush ends at its deadline, not later, and the
// data stays in memory.
func TestCostReport_StopReturnsAtTheDeadlineWhenNothingIsAcknowledged(t *testing.T) {
	cp := newStubCP(t)
	cp.rule = func(int, CostReportMessage) stubAction { return stubAction{swallow: true} }
	rig := newCostRig(t, cp, true, func(r *CostReporter) { r.interval = time.Hour })
	addCost(t, rig.store, "k1", 1_000_000, 0)

	start := time.Now()
	rig.r.Flush(costFlushTimeout)
	took := time.Since(start)
	assert.GreaterOrEqual(t, took, costFlushTimeout-100*time.Millisecond)
	assert.LessOrEqual(t, took, 3500*time.Millisecond)
	assert.True(t, rig.batchInFlight(), "kept in memory")
	assert.Contains(t, rig.logs.String(), "Shutdown flush of AI cost ended before")
}

// Nothing pending, or no connection: Stop does not wait.
func TestCostReport_StopWithNothingToSendReturnsAtOnce(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, true)
	start := time.Now()
	rig.r.Flush(costFlushTimeout)
	assert.Less(t, time.Since(start), 100*time.Millisecond)

	rig.link.drop()
	addCost(t, rig.store, "k1", 1_000_000, 0)
	start = time.Now()
	rig.r.Flush(costFlushTimeout)
	assert.Less(t, time.Since(start), 100*time.Millisecond)
	assert.Equal(t, 1, rig.store.Len(), "kept in memory")
}

// Cost the policy engines report just before shutdown (they sync once a second) is waited for
// and goes out in the final batch.
func TestCostReport_StopWaitsForTheEnginesLastReport(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, true, func(r *CostReporter) {
		r.interval = time.Hour
		r.settleWait = 300 * time.Millisecond
	})
	addCost(t, rig.store, "k1", 1_000_000, 0)
	go func() { time.Sleep(100 * time.Millisecond); addCost(t, rig.store, "k1", 2_000_000, 0) }()

	rig.r.Flush(costFlushTimeout)
	assert.True(t, rig.drained())
	assert.Equal(t, int64(3_000_000), cp.total("k1"))
	assert.Len(t, cp.receipts(), 1, "one batch carried both")
}

// (m) Backoff schedule, and no tight loop while the connection is down or flapping.
func TestCostReport_BackoffSchedule(t *testing.T) {
	r := NewCostReporter("s", &fakePending{}, nil, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	var got []time.Duration
	for n := 1; n <= 8; n++ {
		got = append(got, r.backoff(n))
	}
	s := time.Second
	assert.Equal(t, []time.Duration{s, 2 * s, 4 * s, 8 * s, 16 * s, 30 * s, 30 * s, 30 * s}, got)
	assert.Equal(t, 10*time.Second, costAckTimeout)
	assert.Equal(t, time.Second, costReportInterval)
}

func TestCostReport_ResendDelayIsJittered(t *testing.T) {
	r := NewCostReporter("s", &fakePending{}, nil, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for n := 1; n <= 8; n++ {
		base := r.backoff(n)
		varied := false
		for range 200 {
			got := r.retryIn(n)
			assert.GreaterOrEqual(t, got, base, "never earlier than the backoff")
			assert.Less(t, got, base+base/4, "less than a quarter later")
			varied = varied || got != base
		}
		assert.True(t, varied, "failure %d: the resend time is spread, not fixed", n)
	}
	r.jitter = nil
	assert.Equal(t, r.backoff(3), r.retryIn(3), "without jitter it is the backoff itself")
}

func TestCostReport_NoTightLoopWhileSendsFail(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := counters.NewCostStore(logger)
	var attempts atomic.Int64
	r := NewCostReporter(store.Source(), store, func([]byte) error { attempts.Add(1); return errors.New("flapping") },
		func() bool { return true }, func() bool { return true }, logger)
	r.interval, r.ackTimeout, r.backoffMin, r.backoffMax = time.Millisecond, 100*time.Millisecond, 50*time.Millisecond, 200*time.Millisecond
	addCost(t, store, "k1", 1_000_000, 0)
	stop := make(chan struct{})
	go r.Run(stop)
	time.Sleep(1100 * time.Millisecond)
	close(stop)
	// 1 ms ticks would be ~1000 attempts; the backoff 50, 100, 200, 200 ... allows about 7.
	assert.LessOrEqual(t, attempts.Load(), int64(9))
	assert.GreaterOrEqual(t, attempts.Load(), int64(3))
}

// A reconnect sends the waiting batch at once, resetting the backoff, but only once per connect.
func TestCostReport_ReconnectResendsAtOnce(t *testing.T) {
	cp := newStubCP(t)
	cp.rule = func(n int, _ CostReportMessage) stubAction { return stubAction{swallow: n == 1} }
	rig := newCostRig(t, cp, true, func(r *CostReporter) { r.ackTimeout = time.Hour }) // only a reconnect resends
	addCost(t, rig.store, "k1", 1_000_000, 0)
	require.Eventually(t, func() bool { return len(cp.receipts()) == 1 }, 2*time.Second, 5*time.Millisecond)
	rig.link.drop()
	rig.link.connect(t)
	require.Eventually(t, rig.drained, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, int64(1_000_000), cp.total("k1"))
}

// (n) Two controller instances have different sources, and the control plane de-duplicates
// per source: both seq 1 are applied.
func TestCostReport_TwoControllersUseDifferentSources(t *testing.T) {
	cp := newStubCP(t)
	a, b := newCostRig(t, cp, true), newCostRig(t, cp, true)
	assert.NotEqual(t, a.r.Source(), b.r.Source())
	addCost(t, a.store, "k1", 1_000_000, 0)
	addCost(t, b.store, "k1", 2_000_000, 0)
	require.Eventually(t, func() bool { return a.drained() && b.drained() }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, int64(3_000_000), cp.total("k1"), "the sources add up")
	got := cp.receipts()
	require.Len(t, got, 2)
	assert.Equal(t, uint64(1), got[0].seq)
	assert.Equal(t, uint64(1), got[1].seq)
	assert.NotEqual(t, got[0].source, got[1].source)
}

// An on-prem control plane takes no cost: nothing is sent and nothing is released.
func TestCostReport_InactiveSendsNothing(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := counters.NewCostStore(logger)
	var attempts atomic.Int64
	r := NewCostReporter(store.Source(), store, func([]byte) error { attempts.Add(1); return nil },
		func() bool { return true }, func() bool { return false }, logger)
	r.interval = time.Millisecond
	addCost(t, store, "k1", 1_000_000, 0)
	stop := make(chan struct{})
	go r.Run(stop)
	time.Sleep(50 * time.Millisecond)
	close(stop)
	assert.Zero(t, attempts.Load())
	assert.Equal(t, 1, store.Len())
}

// A very large backlog is warned about once a minute and never dropped.
type fakePending struct{ n int }

func (f *fakePending) Take(int) []counters.CostRow { return nil }
func (f *fakePending) Len() int                    { return f.n }
func (f *fakePending) Reports() uint64             { return 0 }

func TestCostReport_BacklogWarnsOncePerMinute(t *testing.T) {
	logs := &logBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	r := NewCostReporter("s", &fakePending{n: costBacklogWarnKeys}, nil, func() bool { return false }, func() bool { return true }, logger)
	r.now = func() time.Time { return now }
	r.step()
	r.step()
	assert.Equal(t, 1, strings.Count(logs.String(), "waiting for the control plane"))
	now = now.Add(61 * time.Second)
	r.step()
	assert.Equal(t, 2, strings.Count(logs.String(), "waiting for the control plane"))

	small := &fakePending{n: costBacklogWarnKeys - 1}
	logs2 := &logBuffer{}
	r2 := NewCostReporter("s", small, nil, func() bool { return false }, func() bool { return true }, slog.New(slog.NewTextHandler(logs2, nil)))
	r2.step()
	assert.Empty(t, logs2.String())
}

// ---- wire shape ----

var canonicalCost = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]{1,12})?$`)

func TestCostReport_WireShape(t *testing.T) {
	for micros, want := range map[int64]string{0: "0", 1: "0.000001", 1_500_000: "1.5", 12_000_000: "12", 123_456_789_000: "123456.789", 100_000: "0.1"} {
		got := formatMicros(micros)
		assert.Equal(t, want, got)
		assert.Regexp(t, canonicalCost, got)
		assert.LessOrEqual(t, len(got), 32)
	}

	cp := newStubCP(t)
	rig := newCostRig(t, cp, true)
	addCost(t, rig.store, "6f1b1c2e-0000-5000-8000-000000000001", 1_500_000, 2)
	require.Eventually(t, rig.drained, 5*time.Second, 10*time.Millisecond)
	body := cp.receipts()[0].body

	var raw map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &raw))
	assert.Equal(t, "cost.report", raw["type"])
	payload := raw["payload"].(map[string]any)
	assert.Equal(t, rig.r.Source(), payload["source"])
	assert.Equal(t, float64(1), payload["seq"])
	row := payload["rows"].([]any)[0].(map[string]any)
	for _, field := range []string{"month", "costKey", "project", "agent", "apiKey", "user", "llmProvider", "model", "environment", "cost", "missingPriceRequests", "usageUnavailableRequests"} {
		assert.Contains(t, row, field, "every field is present, empty when unknown")
	}
	assert.Equal(t, "2026-11-01", row["month"])
	assert.Equal(t, "1.5", row["cost"])
	assert.Equal(t, float64(2), row["missingPriceRequests"])
	assert.Equal(t, "", row["project"])
	assert.Equal(t, "openai", row["llmProvider"])
}

// budget.usage no longer carries cost rows.
func TestBudgetUsage_MessageHasNoCosts(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	r := usageReporter(&now)
	spend := counterproto.KeyFor("budget", "daily:all", costMonth)
	cost := counterproto.KeyFor(budgetspend.NamespaceCost, "llmProvider=openai", costMonth)
	r.Observe([]counterproto.Add{{Key: spend, Delta: 1}, {Key: cost, Delta: 1}},
		[]counterproto.Total{{Key: spend, Total: 1}, {Key: cost, Total: 9}})
	var raw []byte
	r.flush(func(b []byte) error { raw = b; return nil })
	require.NotEmpty(t, raw)
	assert.NotContains(t, string(raw), "costs")
	assert.NotContains(t, string(raw), "source")
	assert.Len(t, r.entries, 1, "cost counters are not usage entries")
}
