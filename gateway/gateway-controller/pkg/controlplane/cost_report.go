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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/counters"
)

// AI cost reaches the control plane as running totals over the control-plane WebSocket, as
// budget spend does (budget_usage.go): {"type":"cost.report","payload":{"rows":[...]}}. A
// row is what one combination of values reached in one month, as one source counted it:
// the totals of what policy engines reported to this gateway-controller are kept in its
// memory (counters.CostStore), those they wrote to Redis themselves are read there
// (cost_report_store.go). The control plane keeps the higher total of each source and adds
// the sources up, so a repeated, late or lower row changes nothing and nothing is
// acknowledged:
//
//   - Every second the totals that changed are sent, at most 500 rows a message.
//   - On every (re)connect all totals are sent again, so totals lost with a connection or
//     a control-plane replica reach the control plane.
//   - What cannot be sent stays marked and is tried again.
//   - Without Redis, totals live only in this process: what was not sent when it stops is
//     lost. A graceful shutdown sends what changed first.

// costReportType is the type of the cost message, as the control plane takes it.
const costReportType = "cost.report"

const (
	// costReportInterval is how often changed totals are looked for.
	costReportInterval = time.Second
	// costRetryInterval is how soon totals a failed send left unsent are tried again.
	costRetryInterval = 5 * time.Second
	// costMaxRows bounds one message.
	costMaxRows = 500
	// costBacklogWarnKeys and costBacklogWarnEvery: a warning, once a minute, while this
	// many totals or more wait in memory.
	costBacklogWarnKeys  = 100000
	costBacklogWarnEvery = time.Minute
	// costFlushTimeout is the budget of the shutdown flush.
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

// CostReportPayload carries cost totals.
type CostReportPayload struct {
	Rows []CostRow `json:"rows"`
}

// CostRow is the total of one combination of values in one month, as counted by Source;
// empty dimension strings mean unknown. CostKey is the UUIDv5 of the values.
type CostRow struct {
	Source                   string `json:"source"`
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

// CostReporter sends the AI cost totals to the control plane.
type CostReporter struct {
	// store holds the totals counted in this process; redis, when set, returns the store
	// of those the policy engines count themselves, nil while Redis cannot be reached.
	store     *counters.CostStore
	redis     func() *counterstore.Redis
	send      func([]byte) error
	connected func() bool
	active    func() bool // false when the control plane does not take cost (on-prem)
	logger    *slog.Logger

	interval, retryInterval, settleWait time.Duration
	now                                 func() time.Time

	stepMu sync.Mutex // one send at a time

	mu sync.Mutex
	// resyncs counts Resync calls: a send that started before one must not mark what it
	// sent, since all totals are meant for the new connection.
	resyncs uint64
	// snapshot asks for all of Redis's totals to be sent again; nothing is sent before
	// retryAt.
	snapshot bool
	retryAt  time.Time
	lastWarn time.Time
	wake     chan struct{}
}

// NewCostReporter returns a reporter of store's totals. send writes one message to the
// control-plane connection and fails when there is none.
func NewCostReporter(store *counters.CostStore, send func([]byte) error, connected, active func() bool, logger *slog.Logger) *CostReporter {
	return &CostReporter{
		store: store, send: send, connected: connected, active: active, logger: logger,
		interval: costReportInterval, retryInterval: costRetryInterval, settleWait: costFlushSettleWait,
		now: time.Now, wake: make(chan struct{}, 1),
	}
}

// Run sends changed totals every interval until done is closed.
func (r *CostReporter) Run(done <-chan struct{}) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
		case <-r.wake:
		}
		if r.active() {
			r.step()
		}
	}
}

// Resync marks every total for sending. The client calls it on every (re)connect.
func (r *CostReporter) Resync() {
	r.mu.Lock()
	r.store.ResendAll()
	r.resyncs++
	r.snapshot, r.retryAt = true, time.Time{}
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// step sends the totals that changed, in memory and then in Redis.
func (r *CostReporter) step() {
	r.stepMu.Lock()
	defer r.stepMu.Unlock()
	now := r.now()
	r.warnBacklog(now)
	r.mu.Lock()
	waiting := now.Before(r.retryAt)
	r.mu.Unlock()
	if waiting || !r.connected() || !r.sendMemory() {
		return
	}
	if r.redis != nil {
		if store := r.redis(); store != nil {
			r.sendStored(store)
		}
	}
}

// sendMemory sends the changed totals of this process; what is not sent stays marked.
// It reports whether all of them were sent.
func (r *CostReporter) sendMemory() bool {
	r.mu.Lock()
	resyncs := r.resyncs
	r.mu.Unlock()
	for rows := range slices.Chunk(r.store.Changed(), costMaxRows) {
		if err := r.sendRows(rows); err != nil {
			r.logger.Debug("AI cost not sent; will retry", slog.Any("error", err))
			r.retryLater()
			return false
		}
		r.mu.Lock()
		if r.resyncs != resyncs {
			// A (re)connect happened while sending: what was sent may be lost with the old
			// connection, so everything stays marked.
			r.mu.Unlock()
			return false
		}
		r.store.Sent(rows)
		r.mu.Unlock()
	}
	return true
}

// sendRows sends one cost message.
func (r *CostReporter) sendRows(rows []counters.CostRow) error {
	data, err := json.Marshal(CostReportMessage{Type: costReportType, Payload: CostReportPayload{Rows: wireRows(rows)}})
	if err != nil {
		return fmt.Errorf("encoding cost: %w", err)
	}
	return r.send(data)
}

func (r *CostReporter) retryLater() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.retryAt = r.now().Add(r.retryInterval)
}

// Flush is the graceful-shutdown send of the totals in memory: once this process has had
// cost traffic it waits up to costFlushSettleWait (and at most half of timeout) for the
// policy engines' next report, then sends what changed. Call it while the connection is
// up. It returns at once without one. What is in Redis stays there.
func (r *CostReporter) Flush(timeout time.Duration) {
	if !r.active() || !r.connected() {
		return
	}
	deadline := time.Now().Add(timeout)
	if seen := r.store.Reports(); seen > 0 {
		until := time.Now().Add(min(r.settleWait, timeout/2))
		for time.Now().Before(until) && r.store.Reports() == seen {
			time.Sleep(10 * time.Millisecond)
		}
	}
	// A send under way holds the lock; timeout covers waiting for it too.
	for !r.stepMu.TryLock() {
		if !time.Now().Before(deadline) {
			r.logger.Warn("AI cost could not be sent before shutdown; what was not sent is lost with the process")
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer r.stepMu.Unlock()
	if !r.sendMemory() {
		r.logger.Warn("AI cost could not be sent before shutdown; what was not sent is lost with the process")
	}
}

// warnBacklog warns, at most once a minute, while a very large backlog waits in memory.
func (r *CostReporter) warnBacklog(now time.Time) {
	if now.Sub(r.lastWarn) < costBacklogWarnEvery {
		return
	}
	if n := r.store.Waiting(); n >= costBacklogWarnKeys {
		r.lastWarn = now
		r.logger.Warn("AI cost data is waiting for the control plane; it stays in memory until sent",
			slog.Int("pending_keys", n))
	}
}

func wireRows(rows []counters.CostRow) []CostRow {
	out := make([]CostRow, len(rows))
	for i, r := range rows {
		out[i] = CostRow{
			Source: r.Source,
			Month:  r.Month, CostKey: r.CostKey, Project: r.Project, Agent: r.Agent, APIKey: r.APIKey,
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

// ReportCost makes the client send store's AI cost totals to the control plane. Call
// before Start.
func (c *Client) ReportCost(store *counters.CostStore) {
	c.costReporter = NewCostReporter(store, c.sendMessage, c.IsConnected,
		func() bool { return !c.IsOnPrem() }, c.logger)
}
