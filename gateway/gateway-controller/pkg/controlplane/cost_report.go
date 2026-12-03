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
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/counters"
)

// AI cost reaches the control plane as exactly-once increments over the control-plane
// WebSocket. Cost that policy engines reported to this gateway-controller is kept only in
// process memory, in a pending accumulator (counters.CostStore), until the control plane
// acknowledges it. Cost they wrote to Redis themselves waits there and follows the same
// rules, with the batch, its source and number kept in Redis (cost_report_store.go). In
// memory:
//
//   - Every second, when no batch is in flight and something is pending, up to 500 keys are
//     moved out of pending into one batch: {"type":"cost.report","payload":{"source","seq","rows"}}.
//     Rows are increments since the previous acknowledged batch of this source, never totals.
//   - At most one batch is in flight, and it is immutable until acknowledged. Cost counted
//     meanwhile goes to pending, never into the batch.
//   - The control plane answers on the same connection with {"type":"cost.ack","payload":
//     {"source","seq","status","applied","skipped","reason"}}. "applied" is sent only after its
//     database transaction commits; "duplicate" when it had already applied that (source, seq).
//     Both release the batch. "rejected" is a permanent problem with the whole batch: the
//     batch is dropped and an error logged. On a transient failure the control plane sends no
//     ack and the gateway retries.
//   - No ack within 10 seconds, or a lost connection: the identical batch (same seq, same
//     content) is sent again after the timeout with backoff 1 s, 2 s, 4 s ... 30 s, or at once
//     after the next connect, until acknowledged. While disconnected nothing is sent and
//     pending keeps accumulating (bounded by the number of distinct keys).
//   - source is a random UUID made at process start and seq starts at 1 for it. A crash or
//     restart loses what was not acknowledged and starts a new source; the control plane
//     keeps its de-duplication per source.
//   - Without a control plane token, or against a control plane that never acknowledges,
//     nothing is released: the data stays in memory.

// Message types of the cost reporting protocol.
const (
	costReportType = "cost.report"
	costAckType    = "cost.ack"
)

// Statuses of a cost.ack.
const (
	costAckApplied   = "applied"
	costAckDuplicate = "duplicate"
	costAckRejected  = "rejected"
)

const (
	// costReportInterval is how often pending is looked at for a new batch.
	costReportInterval = time.Second
	// costAckTimeout is how long a sent batch waits for its ack before it is sent again.
	costAckTimeout = 10 * time.Second
	// costBackoffMin and costBackoffMax bound the delay before a resend after a timeout or
	// a failed send: 1 s, 2 s, 4 s ... 30 s.
	costBackoffMin = time.Second
	costBackoffMax = 30 * time.Second
	// costMaxRows bounds one batch.
	costMaxRows = 500
	// costBacklogWarnKeys and costBacklogWarnEvery: a warning, once a minute, while this
	// many keys or more wait in pending.
	costBacklogWarnKeys  = 100000
	costBacklogWarnEvery = time.Minute
	// costFlushTimeout is the whole budget of the shutdown flush: waiting for the policy
	// engines' last report, sending, and waiting for the ack.
	costFlushTimeout = 3 * time.Second
	// costFlushSettleWait: the policy engines sync once a second, so requests of the last
	// second are still in them when shutdown starts; once this process has had cost traffic,
	// the flush first waits up to this long for one more engine report.
	costFlushSettleWait = 1200 * time.Millisecond
)

// CostReportMessage is the cost.report message.
type CostReportMessage struct {
	Type    string            `json:"type"`
	Payload CostReportPayload `json:"payload"`
}

// CostReportPayload is one batch of increments.
type CostReportPayload struct {
	Source string    `json:"source"`
	Seq    uint64    `json:"seq"`
	Rows   []CostRow `json:"rows"`
}

// CostRow is the increment of one combination of values in one month; empty dimension
// strings mean unknown. CostKey is the UUIDv5 of the values.
type CostRow struct {
	Month                    string `json:"month"`
	CostKey                  string `json:"costKey"`
	Project                  string `json:"project"`
	Agent                    string `json:"agent"`
	APIKey                   string `json:"apiKey"`
	User                     string `json:"user"`
	LLMProvider              string `json:"llmProvider"`
	Model                    string `json:"model"`
	Environment              string `json:"environment"`
	Cost                     string `json:"cost"`
	MissingPriceRequests     uint64 `json:"missingPriceRequests"`
	UsageUnavailableRequests uint64 `json:"usageUnavailableRequests"`
}

// CostAckMessage is the cost.ack message.
type CostAckMessage struct {
	Type    string         `json:"type"`
	Payload CostAckPayload `json:"payload"`
}

// CostAckPayload answers one batch.
type CostAckPayload struct {
	Source  string `json:"source"`
	Seq     uint64 `json:"seq"`
	Status  string `json:"status"`
	Applied int    `json:"applied"`
	Skipped int    `json:"skipped"`
	Reason  string `json:"reason,omitempty"`
}

// costPending is the accumulator the reporter takes batches from.
type costPending interface {
	Take(max int) []counters.CostRow
	Len() int
	Reports() uint64
}

// costBatch is the batch in flight: built once, resent unchanged until acknowledged.
type costBatch struct {
	source string
	seq    uint64
	data   []byte
	rows   int
	// nextAt is when it may be sent (again); zero means now.
	nextAt time.Time
	// awaiting is set while a successful send waits for its ack, until nextAt.
	awaiting bool
	// fails counts consecutive failed sends and timeouts, for the backoff.
	fails int
}

// costOutbox is where batches are kept when that is not this process (cost_report_store.go).
type costOutbox interface {
	// mine reports whether this controller is the one to send now.
	mine() bool
	// next is the batch to send: the one still kept, or a new one; nil when there is none.
	next() *costBatch
	// release forgets a batch the control plane has or has refused; false to try again.
	release(b *costBatch) bool
	// close lets another controller send at once.
	close()
}

// CostReporter sends the pending AI cost as exactly-once batches (see above).
type CostReporter struct {
	// source and store are the cost counted in this process; outbox, when set, replaces
	// them.
	source  string
	store   costPending
	outbox  costOutbox
	send    func([]byte) error
	connect func() bool // whether a connection is up
	active  func() bool // false when the control plane does not take cost (on-prem)
	logger  *slog.Logger

	interval, ackTimeout, backoffMin, backoffMax time.Duration
	settleWait                                   time.Duration // see costFlushSettleWait
	now                                          func() time.Time
	// jitter spreads a resend delay, so gateways that failed together do not resend together;
	// nil adds nothing.
	jitter func(time.Duration) time.Duration

	// stepMu serializes building and sending, so there is one batch in flight.
	stepMu sync.Mutex
	mu     sync.Mutex // guards seq, batch, finished
	seq    uint64
	batch  *costBatch
	// finished is an acknowledged batch the outbox has not forgotten yet.
	finished *costBatch
	lastWarn time.Time
	wake     chan struct{}
	acked    chan struct{}
}

// NewCostReporter returns a reporter of store's pending cost under source. send writes one
// message to the control-plane connection and fails when there is none.
func NewCostReporter(source string, store costPending, send func([]byte) error, connected, active func() bool, logger *slog.Logger) *CostReporter {
	return &CostReporter{
		source: source, store: store, send: send, connect: connected, active: active, logger: logger,
		interval: costReportInterval, ackTimeout: costAckTimeout, backoffMin: costBackoffMin, backoffMax: costBackoffMax,
		settleWait: costFlushSettleWait,
		now:        time.Now, jitter: addQuarterJitter, wake: make(chan struct{}, 1), acked: make(chan struct{}, 1),
	}
}

// Source is the identity this reporter's batches carry.
func (r *CostReporter) Source() string { return r.source }

// Run looks for work every interval until done is closed.
func (r *CostReporter) Run(done <-chan struct{}) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			if r.outbox != nil {
				r.stepMu.Lock()
				r.outbox.close()
				r.stepMu.Unlock()
			}
			return
		case <-ticker.C:
		case <-r.wake:
		}
		if r.active() {
			r.step()
		}
	}
}

// Reconnected makes the batch in flight go out again at once on the new connection.
func (r *CostReporter) Reconnected() {
	r.mu.Lock()
	if b := r.batch; b != nil {
		b.nextAt, b.awaiting, b.fails = time.Time{}, false, 0
	}
	r.mu.Unlock()
	r.signal()
}

func (r *CostReporter) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// backoff is the delay after the n-th consecutive failure: 1 s, 2 s, 4 s ... capped. The
// resend adds a jitter to it (see retryIn).
func (r *CostReporter) backoff(n int) time.Duration {
	d := r.backoffMin
	for i := 1; i < n && d < r.backoffMax; i++ {
		d *= 2
	}
	return min(d, r.backoffMax)
}

// retryIn is the wait before the n-th resend: the backoff, plus the jitter.
func (r *CostReporter) retryIn(n int) time.Duration {
	d := r.backoff(n)
	if r.jitter != nil {
		d = r.jitter(d)
	}
	return d
}

// addQuarterJitter adds up to a quarter to d.
func addQuarterJitter(d time.Duration) time.Duration {
	if quarter := d / 4; quarter > 0 {
		return d + rand.N(quarter)
	}
	return d
}

// step sends the batch in flight when it is due, or builds and sends the next one. It
// reports whether a batch is in flight afterwards and whether it built one.
func (r *CostReporter) step() (inflight, built bool) {
	r.stepMu.Lock()
	defer r.stepMu.Unlock()
	now := r.now()
	if r.outbox == nil {
		r.warnBacklog(now)
	} else if !r.takeTurn() {
		return false, false
	}

	r.mu.Lock()
	b := r.batch
	if b != nil && b.awaiting && !b.nextAt.After(now) {
		// Sent, and no ack in time: send it again after a backoff.
		b.fails++
		b.awaiting = false
		b.nextAt = b.nextAt.Add(r.retryIn(b.fails))
		r.logger.Warn("Cost batch not acknowledged in time; will send it again",
			slog.Uint64("seq", b.seq), slog.Int("rows", b.rows), slog.Duration("retry_in", b.nextAt.Sub(now)))
	}
	r.mu.Unlock()

	if b == nil {
		if !r.connect() {
			return false, false
		}
		if r.outbox != nil {
			if b = r.outbox.next(); b == nil {
				return false, false
			}
			r.mu.Lock()
			r.batch = b
			r.mu.Unlock()
		} else if b, built = r.take(); b == nil {
			return false, built
		}
		built = true
	}

	r.mu.Lock()
	due := !b.awaiting && !b.nextAt.After(now)
	r.mu.Unlock()
	if due {
		r.attempt(b)
	}
	r.mu.Lock()
	inflight = r.batch == b
	r.mu.Unlock()
	return inflight, built
}

// take moves rows out of this process's pending cost into a new batch. dropped is true
// when rows were taken but could not be made into one.
func (r *CostReporter) take() (b *costBatch, dropped bool) {
	// Taking the rows and publishing the batch happen under mu, so no observer sees the
	// rows neither pending nor in flight.
	r.mu.Lock()
	defer r.mu.Unlock()
	rows := r.store.Take(costMaxRows)
	if len(rows) == 0 {
		return nil, false
	}
	r.seq++
	b, err := newCostBatch(r.source, r.seq, rows)
	if err != nil {
		r.logger.Error("Failed to encode cost batch; its rows are dropped", slog.Any("error", err))
		return nil, true
	}
	r.batch = b
	return b, false
}

// newCostBatch is the batch numbered seq of source.
func newCostBatch(source string, seq uint64, rows []counters.CostRow) (*costBatch, error) {
	data, err := json.Marshal(CostReportMessage{Type: costReportType, Payload: CostReportPayload{
		Source: source, Seq: seq, Rows: wireRows(rows),
	}})
	if err != nil {
		return nil, err
	}
	return &costBatch{source: source, seq: seq, data: data, rows: len(rows)}, nil
}

// takeTurn reports whether this controller may send from the outbox now: it is its turn,
// and an acknowledged batch has been forgotten. A batch in hand is let go otherwise; the
// outbox keeps it.
func (r *CostReporter) takeTurn() bool {
	if !r.outbox.mine() {
		r.mu.Lock()
		r.batch, r.finished = nil, nil
		r.mu.Unlock()
		return false
	}
	r.mu.Lock()
	finished := r.finished
	r.mu.Unlock()
	if finished == nil {
		return true
	}
	if !r.outbox.release(finished) {
		return false
	}
	r.mu.Lock()
	r.finished = nil
	r.mu.Unlock()
	return true
}

// attempt writes the batch; the ack timeout or the backoff starts from now.
func (r *CostReporter) attempt(b *costBatch) {
	err := r.send(b.data)
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.batch != b {
		return // acknowledged meanwhile
	}
	if err != nil {
		b.fails++
		b.nextAt = now.Add(r.retryIn(b.fails))
		r.logger.Debug("Cost batch not sent; will retry", slog.Uint64("seq", b.seq),
			slog.Any("error", err), slog.Duration("retry_in", b.nextAt.Sub(now)))
		return
	}
	b.awaiting, b.nextAt = true, now.Add(r.ackTimeout)
	r.logger.Debug("Cost batch sent", slog.Uint64("seq", b.seq), slog.Int("rows", b.rows))
}

// HandleAck takes a cost.ack message. Only the ack of the batch in flight counts.
func (r *CostReporter) HandleAck(message []byte) {
	var ack CostAckMessage
	if err := json.Unmarshal(message, &ack); err != nil {
		r.logger.Warn("Malformed cost.ack ignored", slog.Any("error", err))
		return
	}
	p := ack.Payload
	r.mu.Lock()
	b := r.batch
	if b == nil || p.Source != b.source || p.Seq != b.seq {
		r.mu.Unlock()
		r.logger.Debug("Stale or unknown cost.ack ignored", slog.String("source", p.Source),
			slog.Uint64("seq", p.Seq), slog.String("status", p.Status))
		return
	}
	switch p.Status {
	case costAckApplied, costAckDuplicate, costAckRejected:
		r.batch = nil
		if r.outbox != nil {
			r.finished = b // forgotten there by the next step
		}
	default:
		r.mu.Unlock()
		r.logger.Warn("cost.ack with an unknown status ignored", slog.Uint64("seq", p.Seq), slog.String("status", p.Status))
		return
	}
	r.mu.Unlock()

	switch p.Status {
	case costAckRejected:
		r.logger.Error("Control plane rejected a cost batch; it is dropped", slog.Uint64("seq", p.Seq),
			slog.Int("rows", b.rows), slog.String("reason", p.Reason))
	default:
		if p.Skipped > 0 {
			r.logger.Warn("Control plane skipped rows of a cost batch", slog.Uint64("seq", p.Seq),
				slog.Int("applied", p.Applied), slog.Int("skipped", p.Skipped))
		}
		if r.outbox != nil {
			r.logger.Debug("Cost batch acknowledged; it is removed from Redis", slog.Uint64("seq", p.Seq),
				slog.String("status", p.Status), slog.Int("rows", b.rows))
			break
		}
		r.logger.Debug("Cost batch acknowledged and released from memory", slog.Uint64("seq", p.Seq),
			slog.String("status", p.Status), slog.Int("rows", b.rows), slog.Int("pending_keys", r.store.Len()))
	}
	select {
	case r.acked <- struct{}{}:
	default:
	}
	if (r.store != nil && r.store.Len() >= costMaxRows) || (r.outbox != nil && b.rows == costMaxRows) {
		r.signal() // a backlog: the next batch follows at once
	}
}

// Flush is the graceful-shutdown flush: within timeout it waits up to costFlushSettleWait for the policy engines' next
// report once this process has had cost traffic, then sends the batch in flight again
// (or builds one from pending) and waits for its cost.ack, one batch after another, until
// everything is acknowledged or the deadline passes. Call it while the connection and its ack
// reader are still up. What is not acknowledged by the deadline stays in memory and is lost
// with the process. It returns at once when nothing is pending, or when no connection is up.
func (r *CostReporter) Flush(timeout time.Duration) {
	if !r.active() {
		return
	}
	deadline := time.Now().Add(timeout)
	if seen := r.store.Reports(); seen > 0 && r.connect() {
		until := time.Now().Add(min(r.settleWait, timeout/2))
		for time.Now().Before(until) && r.store.Reports() == seen {
			time.Sleep(10 * time.Millisecond)
		}
	}
	// A batch already sent but not acknowledged goes out again now: the ack may have been lost.
	r.mu.Lock()
	if b := r.batch; b != nil {
		b.nextAt, b.awaiting, b.fails = time.Time{}, false, 0
	}
	r.mu.Unlock()
wait:
	for time.Now().Before(deadline) {
		inflight, built := r.step()
		if !inflight && !built {
			return
		}
		if !r.connect() {
			return
		}
		select {
		case <-r.acked:
		case <-time.After(20 * time.Millisecond):
		case <-time.After(time.Until(deadline)):
			break wait
		}
	}
	r.logger.Warn("Shutdown flush of AI cost ended before the control plane acknowledged everything; the rest is lost with the process")
}

// warnBacklog warns, at most once a minute, while a very large backlog is pending.
func (r *CostReporter) warnBacklog(now time.Time) {
	if n := r.store.Len(); n >= costBacklogWarnKeys && now.Sub(r.lastWarn) >= costBacklogWarnEvery {
		r.lastWarn = now
		r.logger.Warn("AI cost data is waiting for the control plane; it stays in memory until acknowledged",
			slog.Int("pending_keys", n))
	}
}

func wireRows(rows []counters.CostRow) []CostRow {
	out := make([]CostRow, len(rows))
	for i, r := range rows {
		out[i] = CostRow{
			Month: r.Month, CostKey: r.CostKey, Project: r.Project, Agent: r.Agent, APIKey: r.APIKey,
			User: r.User, LLMProvider: r.LLMProvider, Model: r.Model, Environment: r.Environment, Cost: formatMicros(r.Micros),
			MissingPriceRequests: r.MissingPriceRequests, UsageUnavailableRequests: r.UsageUnavailableRequests,
		}
	}
	return out
}

// formatMicros writes millionths of a dollar as a canonical decimal: no leading zeros, no
// trailing zeros, at most six decimals ("0", "12", "0.000001", "1.5").
func formatMicros(micros int64) string {
	if micros <= 0 {
		return "0"
	}
	whole, frac := micros/1_000_000, micros%1_000_000
	if frac == 0 {
		return strconv.FormatInt(whole, 10)
	}
	return fmt.Sprintf("%d.%s", whole, strings.TrimRight(fmt.Sprintf("%06d", frac), "0"))
}

// ReportCost makes the client send store's pending AI cost to the control plane as
// acknowledged increments under the store's source. Call before Start.
func (c *Client) ReportCost(store *counters.CostStore) {
	c.costReporter = NewCostReporter(store.Source(), store, c.sendMessage, c.IsConnected,
		func() bool { return !c.IsOnPrem() }, c.logger)
}
