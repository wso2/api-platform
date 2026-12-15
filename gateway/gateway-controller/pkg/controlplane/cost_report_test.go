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

type stubReceipt struct {
	rows []CostRow
	body string
}

type stubRowKey struct{ source, month, costKey string }

type stubTotal struct {
	micros  int64
	missing uint64
}

// stubCP keeps cost the way the control plane must: the higher total of each (source,
// month, cost key), added up over the sources.
type stubCP struct {
	srv *httptest.Server

	mu       sync.Mutex
	totals   map[stubRowKey]stubTotal
	received []stubReceipt
	// lose says whether the n-th message is lost: received, but not kept.
	lose func(n int) bool
}

func newStubCP(t *testing.T) *stubCP {
	t.Helper()
	cp := &stubCP{totals: map[stubRowKey]stubTotal{}}
	up := websocket.Upgrader{}
	cp.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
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
			cp.handle(m, string(data))
		}
	}))
	t.Cleanup(cp.srv.Close)
	return cp
}

func (cp *stubCP) url() string { return "ws" + strings.TrimPrefix(cp.srv.URL, "http") }

func (cp *stubCP) handle(m CostReportMessage, body string) {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.received = append(cp.received, stubReceipt{m.Payload.Rows, body})
	if cp.lose != nil && cp.lose(len(cp.received)) {
		return
	}
	for _, row := range m.Payload.Rows {
		k := stubRowKey{row.Source, row.Month, row.CostKey}
		t := cp.totals[k]
		t.micros = max(t.micros, parseMicros(row.Cost))
		t.missing = max(t.missing, row.MissingPriceRequests)
		cp.totals[k] = t
	}
}

// sum adds up every source's total of the cost a test calls id.
func (cp *stubCP) sum(id string) (sum stubTotal, sources int) {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	for k, t := range cp.totals {
		if k.costKey == costKeyOf(id) {
			sum.micros += t.micros
			sum.missing += t.missing
			sources++
		}
	}
	return sum, sources
}

func (cp *stubCP) total(id string) int64 {
	sum, _ := cp.sum(id)
	return sum.micros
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

// connect connects and tells the reporter, as the client does on every (re)connect.
func (l *testLink) connect(t *testing.T) {
	t.Helper()
	c, _, err := websocket.DefaultDialer.Dial(l.url, nil)
	require.NoError(t, err)
	l.mu.Lock()
	l.conn = c
	l.mu.Unlock()
	l.r.Resync()
}

func (l *testLink) drop() {
	l.mu.Lock()
	c := l.conn
	l.conn = nil
	l.mu.Unlock()
	if c != nil {
		// A close frame lets the control plane read what was written first.
		l.wmu.Lock()
		_ = c.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		l.wmu.Unlock()
		_ = c.Close()
	}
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
}

// newCostRig connects (unless offline) a reporter with fast timing to a stub control plane.
func newCostRig(t *testing.T, cp *stubCP, connect bool, opts ...func(*CostReporter)) *costRig {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := counters.NewCostStore(logger)
	link := &testLink{url: cp.url()}
	r := NewCostReporter(store, link.send, link.connected, func() bool { return true }, logger)
	r.interval, r.retryInterval = 10*time.Millisecond, 50*time.Millisecond
	r.settleWait = 0 // the shutdown tests that need it set it
	for _, opt := range opts {
		opt(r)
	}
	link.r = r
	if connect {
		link.connect(t)
		// Handle the connect's wake-up here, as Run would, so its send is over before the
		// test starts: a late one would carry the test's first totals.
		<-r.wake
		if r.active() {
			r.step()
		}
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() { defer close(stopped); r.Run(stop) }()
	t.Cleanup(func() { close(stop); <-stopped; link.drop() })
	return &costRig{store: store, r: r, link: link, cp: cp}
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	require.Eventually(t, ok, 5*time.Second, 5*time.Millisecond)
}

// ---- sending ----

// Changed totals are sent as totals, from one source; nothing is sent while nothing
// changes.
func TestCostReport_SendsRunningTotalsWhenTheyChange(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, true)
	addCost(t, rig.store, "k1", 1_500_000, 2)
	eventually(t, func() bool { return cp.total("k1") == 1_500_000 })
	eventually(t, func() bool { return rig.store.Waiting() == 0 })
	time.Sleep(50 * time.Millisecond)
	require.Len(t, cp.receipts(), 1)

	addCost(t, rig.store, "k1", 250_000, 1)
	eventually(t, func() bool { return cp.total("k1") == 1_750_000 })
	sum, sources := cp.sum("k1")
	assert.Equal(t, stubTotal{micros: 1_750_000, missing: 3}, sum)
	assert.Equal(t, 1, sources)
	assert.Equal(t, "1.75", cp.receipts()[1].rows[0].Cost, "the total, not the increment")
}

// A message the control plane loses is made up by the totals sent on the next connect, and
// totals sent again change nothing.
func TestCostReport_EveryTotalIsSentAgainOnReconnect(t *testing.T) {
	cp := newStubCP(t)
	cp.lose = func(n int) bool { return n == 1 }
	rig := newCostRig(t, cp, true)
	addCost(t, rig.store, "k1", 1_000_000, 1)
	eventually(t, func() bool { return len(cp.receipts()) == 1 })
	assert.Zero(t, cp.total("k1"))

	for n := 2; n <= 3; n++ {
		rig.link.drop()
		rig.link.connect(t)
		eventually(t, func() bool { return len(cp.receipts()) == n })
		sum, _ := cp.sum("k1")
		assert.Equal(t, stubTotal{micros: 1_000_000, missing: 1}, sum, "message %d", n)
	}
}

// Nothing is sent without a connection; what was counted meanwhile arrives after it.
func TestCostReport_OutageKeepsTotalsAndSendsThemAfterReconnect(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, false)
	for range 20 {
		addCost(t, rig.store, "k1", 100_000, 0)
	}
	time.Sleep(60 * time.Millisecond)
	assert.Zero(t, rig.link.sent.Load())

	rig.link.connect(t)
	eventually(t, func() bool { return cp.total("k1") == 2_000_000 })
}

func TestCostReport_MoreThan500TotalsGoInSeveralMessages(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, false)
	for i := range 1200 {
		addCost(t, rig.store, fmt.Sprintf("many-%d", i), 10, 0)
	}
	rig.link.connect(t)
	eventually(t, func() bool {
		return rig.store.Waiting() == 0 && cp.total("many-1199") == 10 && cp.total("many-0") == 10
	})
	eventually(t, func() bool { return len(cp.receipts()) >= 3 })
	var sizes []int
	for _, r := range cp.receipts() {
		sizes = append(sizes, len(r.rows))
	}
	assert.Equal(t, []int{500, 500, 200}, sizes)
}

// Cost added while totals are being sent, across reconnects, is neither lost nor counted
// twice. Run with -race.
func TestCostReport_CostAddedWhileSendingIsNotLostOrDoubled(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, true, func(r *CostReporter) { r.interval = time.Millisecond })
	var want int64
	for i := range 400 {
		addCost(t, rig.store, "k1", int64(1000+i), 0)
		want += int64(1000 + i)
		if i%100 == 99 {
			rig.link.drop()
			rig.link.connect(t)
		}
		time.Sleep(200 * time.Microsecond)
	}
	eventually(t, func() bool { return cp.total("k1") == want })
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, want, cp.total("k1"))
}

// A failed send leaves the totals marked and is tried again after the retry interval, not
// in a tight loop.
func TestCostReport_FailedSendsAreRetriedAfterAWait(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := counters.NewCostStore(logger)
	var attempts atomic.Int64
	var fail atomic.Bool
	fail.Store(true)
	r := NewCostReporter(store, func([]byte) error {
		attempts.Add(1)
		if fail.Load() {
			return errors.New("write failed")
		}
		return nil
	}, func() bool { return true }, func() bool { return true }, logger)
	r.interval, r.retryInterval = time.Millisecond, 60*time.Millisecond
	addCost(t, store, "k1", 1_000_000, 0)
	stop := make(chan struct{})
	defer close(stop)
	go r.Run(stop)

	time.Sleep(150 * time.Millisecond)
	assert.LessOrEqual(t, attempts.Load(), int64(4))
	assert.Equal(t, 1, store.Waiting())

	fail.Store(false)
	eventually(t, func() bool { return store.Waiting() == 0 })
}

// Two controllers count under their own sources, so the control plane adds them up.
func TestCostReport_TwoControllersAreAddedUp(t *testing.T) {
	cp := newStubCP(t)
	a, b := newCostRig(t, cp, true), newCostRig(t, cp, true)
	addCost(t, a.store, "k1", 1_000_000, 0)
	addCost(t, b.store, "k1", 2_000_000, 0)
	eventually(t, func() bool { return cp.total("k1") == 3_000_000 })
	_, sources := cp.sum("k1")
	assert.Equal(t, 2, sources)
}

// ---- shutdown ----

// A graceful shutdown sends what changed, even when the periodic timer never fired.
func TestCostReport_FlushOnShutdown(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, true, func(r *CostReporter) { r.interval = time.Hour })
	addCost(t, rig.store, "k1", 4_000_000, 1)

	start := time.Now()
	rig.r.Flush(costFlushTimeout)
	assert.Less(t, time.Since(start), time.Second)
	assert.Zero(t, rig.store.Waiting())
	eventually(t, func() bool { return cp.total("k1") == 4_000_000 })

	// Disconnected: Flush gives up at once and keeps the data.
	rig.link.drop()
	addCost(t, rig.store, "k2", 1_000_000, 0)
	start = time.Now()
	rig.r.Flush(costFlushTimeout)
	assert.Less(t, time.Since(start), 100*time.Millisecond)
	assert.Equal(t, 1, rig.store.Waiting())
}

// A send already under way does not make the shutdown flush outlast its budget.
func TestCostReport_FlushStopsWaitingForASendUnderWay(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, true, func(r *CostReporter) { r.interval = time.Hour })
	rig.r.stepMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		rig.r.Flush(100 * time.Millisecond)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("Flush waited past its budget")
	}
	rig.r.stepMu.Unlock()
	<-done
}

// Cost the policy engines report just before shutdown (they sync once a second) is waited
// for and goes out in the final send.
func TestCostReport_StopWaitsForTheEnginesLastReport(t *testing.T) {
	cp := newStubCP(t)
	rig := newCostRig(t, cp, true, func(r *CostReporter) {
		r.interval = time.Hour
		r.settleWait = 300 * time.Millisecond
	})
	addCost(t, rig.store, "k1", 1_000_000, 0)
	go func() { time.Sleep(100 * time.Millisecond); addCost(t, rig.store, "k1", 2_000_000, 0) }()

	rig.r.Flush(costFlushTimeout)
	eventually(t, func() bool { return cp.total("k1") == 3_000_000 })
	assert.Len(t, cp.receipts(), 1, "one message carried both")
}

// An on-prem control plane takes no cost: nothing is sent.
func TestCostReport_InactiveSendsNothing(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := counters.NewCostStore(logger)
	var attempts atomic.Int64
	r := NewCostReporter(store, func([]byte) error { attempts.Add(1); return nil },
		func() bool { return true }, func() bool { return false }, logger)
	r.interval = time.Millisecond
	addCost(t, store, "k1", 1_000_000, 0)
	stop := make(chan struct{})
	go r.Run(stop)
	time.Sleep(50 * time.Millisecond)
	close(stop)
	r.Flush(costFlushTimeout)
	assert.Zero(t, attempts.Load())
	assert.Equal(t, 1, store.Waiting())
}

// A very large backlog is warned about once a minute.
func TestCostReport_BacklogWarnsOncePerMinute(t *testing.T) {
	logs := &logBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	store := counters.NewCostStore(slog.New(slog.NewTextHandler(io.Discard, nil)))
	adds := make([]counterproto.Add, costBacklogWarnKeys-1)
	for i := range adds {
		adds[i] = counterproto.Add{Key: counterproto.KeyFor(budgetspend.NamespaceCost, "model="+strconv.Itoa(i), costMonth), Delta: 1}
	}
	_, err := store.Sync(context.Background(), "engine", "1", adds, nil)
	require.NoError(t, err)
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	r := NewCostReporter(store, nil, func() bool { return false }, func() bool { return true }, logger)
	r.now = func() time.Time { return now }

	r.step()
	assert.Empty(t, logs.String(), "below the threshold")
	addCost(t, store, "k1", 1, 0)
	r.step()
	r.step()
	assert.Equal(t, 1, strings.Count(logs.String(), "waiting for the control plane"))
	now = now.Add(61 * time.Second)
	r.step()
	assert.Equal(t, 2, strings.Count(logs.String(), "waiting for the control plane"))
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
	eventually(t, func() bool { return len(cp.receipts()) == 1 })

	var raw map[string]any
	require.NoError(t, json.Unmarshal([]byte(cp.receipts()[0].body), &raw))
	assert.Equal(t, "cost.report", raw["type"])
	payload := raw["payload"].(map[string]any)
	assert.Len(t, payload, 1, "rows only: nothing is numbered")
	row := payload["rows"].([]any)[0].(map[string]any)
	for _, field := range []string{"source", "month", "costKey", "project", "agent", "apiKey", "user", "llmProvider", "model", "environment", "cost", "missingPriceRequests", "usageUnavailableRequests"} {
		assert.Contains(t, row, field, "every field is present, empty when unknown")
	}
	assert.Len(t, row["source"], 36)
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
