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
	"sync"
	"time"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// Budget spend reaches the control plane the way deployment acknowledgements do: a
// usage message on the control-plane connection. A usage counter's ID names the budget key
// and the allocated values; it is sent under the name of the budget counting under that
// key (SetBudgets). With Redis, totals are read there (budget_usage_store.go).
// Otherwise the counter stream tells BudgetUsageReporter of every applied report, and it
// sends the changed totals at once. Totals that change while a message is being sent go in the
// next one, so messages never pile up. On every (re)connect it sends every current total
// again (a snapshot), so totals lost with a connection or a control-plane replica reach
// the control plane. Totals are running totals: a repeated or lost message is harmless.

// Counter namespaces the budget system policy charges for budget spend. AI cost counters
// are not reported here: they have their own message (cost_report.go).
const (
	usageNamespaceSpend    = budgetspend.NamespaceSpend
	usageNamespaceUnpriced = budgetspend.NamespaceUnpriced
)

// usageMessageType is the type of the usage message, as the control plane takes it.
const usageMessageType = "budget.usage"

const (
	// usageRetryInterval is how soon totals a failed send left unsent are tried again.
	usageRetryInterval = 5 * time.Second
	// usageMaxPerMessage bounds one usage message.
	usageMaxPerMessage = 500
)

// BudgetUsageMessage is the usage message.
type BudgetUsageMessage struct {
	Type    string             `json:"type"`
	Payload BudgetUsagePayload `json:"payload"`
}

// BudgetUsagePayload carries usage totals.
type BudgetUsagePayload struct {
	Usages []UsageEntry `json:"usages,omitempty"`
}

// UsageEntry is one usage's total in one period, across every gateway sharing
// the counter store. The control plane keeps the higher total.
type UsageEntry struct {
	// Budget is the name of the budget counting under the spend's key.
	Budget string `json:"budget"`
	// PeriodStart is the period's first day, UTC.
	PeriodStart string `json:"periodStart"`
	// UsageUUID keys the usage; Usage holds the values it is separated by.
	UsageUUID string `json:"usageUuid"`
	// Source tells the counter this total is of apart from others counting the same usage
	// (another store, or this one before it lost its data): the control plane keeps the highest
	// total of each source and adds the sources up. Empty for a counter that has none.
	Source string            `json:"source,omitempty"`
	Usage  map[string]string `json:"usage"`
	Spent  string            `json:"spent"`
	// UnpricedRequests counts the usage's requests charged $0, for any reason.
	UnpricedRequests int64 `json:"unpricedRequests"`
}

// usageKey names one usage in one period.
type usageKey struct {
	usage  string
	window int64
}

type usageEntry struct {
	budgetKey string
	source    string
	values    []budgetspend.Value // the values the usage is separated by
	spent     float64
	unpriced  float64
	writtenAt time.Time
	dirty     bool
}

// isUsageNamespace reports whether a counter namespace feeds a usage entry.
func isUsageNamespace(namespace string) bool {
	return namespace == usageNamespaceSpend || namespace == usageNamespaceUnpriced
}

// BudgetUsageReporter collects usage totals from the counter stream and sends them
// to the control plane. It implements counters.Observer.
type BudgetUsageReporter struct {
	mu      sync.Mutex
	entries map[usageKey]*usageEntry
	// sending is set once run starts: without a control plane nothing is sent, so no
	// entries are kept for it.
	sending bool
	// lastEntryPrune is when old totals were last forgotten.
	lastEntryPrune time.Time
	// resyncs counts Resync calls: a send that started before one must not clear what it
	// marked, since the snapshot is meant for the new connection.
	resyncs uint64
	// redis returns the store spend is sent from while Redis can be reached; nil when
	// none is set up. snapshot asks for all of it to be sent again, and nothing is read
	// from it before retryAt.
	redis    func() *counterstore.Redis
	snapshot bool
	retryAt  time.Time
	// connected reports whether the control plane can be reached: while it cannot, the
	// changed list in Redis is left alone. nil: taken as reachable.
	connected func() bool
	// budgets holds the gateway's budgets; nil reports every usage under its key. resend
	// names the budgets whose current period's totals are to be sent again.
	budgets PublishedBudgets
	resend  map[string]bool
	// sources tells the source of a counter kept in this controller's memory; nil when the
	// counters are in Redis, which tells it with each total.
	sources func(counterproto.Key) string
	// wake tells run that totals changed; one pending signal is enough.
	wake   chan struct{}
	now    func() time.Time
	logger *slog.Logger
}

// totalsKeptFor is how long after its window starts a sent total is kept, as policy
// engines keep an idle counter's total.
const totalsKeptFor = 32 * 24 * time.Hour

// NewBudgetUsageReporter returns an empty reporter.
func NewBudgetUsageReporter(logger *slog.Logger) *BudgetUsageReporter {
	return &BudgetUsageReporter{
		entries: map[usageKey]*usageEntry{}, resend: map[string]bool{},
		wake: make(chan struct{}, 1), now: time.Now, logger: logger,
	}
}

// PublishedBudgets holds the gateway's budgets in memory, as last read to publish them to
// the policy engine (utils.BudgetPublisher).
type PublishedBudgets interface {
	Budgets() []*models.StoredConfig
}

// SetBudgets makes the reporter send the spend of a budget's key under the budget's name.
// Call before Start.
func (r *BudgetUsageReporter) SetBudgets(budgets PublishedBudgets) {
	r.budgets = budgets
}

// SetSources makes the reporter send each usage with the source of its counter, as kept in
// the store the counters are in. Call before Start.
func (r *BudgetUsageReporter) SetSources(sources func(counterproto.Key) string) {
	r.sources = sources
}

// sourceOf is the source of the counter key is of, or none. Callers hold mu.
func (r *BudgetUsageReporter) sourceOf(key counterproto.Key) string {
	if r.sources == nil {
		return ""
	}
	return r.sources(key)
}

// Resend sends the named budget's totals of its current period again: called when the
// budget is made, as its key may already hold spend.
func (r *BudgetUsageReporter) Resend(budget string) {
	r.mu.Lock()
	if r.sending {
		r.resend[budget] = true
	}
	r.mu.Unlock()
	r.signal()
}

// gatewayBudget is where one of the gateway's budgets counts now.
type gatewayBudget struct {
	key    string
	window int64 // the start of its current period
}

// readBudgets returns the gateway's budgets by name, and their names by budget key.
func (r *BudgetUsageReporter) readBudgets() (map[string]gatewayBudget, map[string]string) {
	if r.budgets == nil {
		return nil, nil
	}
	byName, nameOf := map[string]gatewayBudget{}, map[string]string{}
	for _, cfg := range r.budgets.Budgets() {
		req, ok := cfg.SourceConfiguration.(api.BudgetRequest)
		if !ok {
			continue
		}
		b := gatewayBudget{key: utils.BudgetKey(req.Metadata),
			window: budgetspend.PeriodStart(string(req.Spec.Limit.Period), r.now()).Unix()}
		byName[cfg.Handle], nameOf[b.key] = b, cfg.Handle
	}
	return byName, nameOf
}

// Observe records the totals of budget usages: an usage is known once an add names it,
// and its totals are taken from every later report, including spend from other gateways
// sharing the store.
func (r *BudgetUsageReporter) Observe(adds []counterproto.Add, totals []counterproto.Total) {
	if r.redis != nil {
		return // it is in Redis and sent from there
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, add := range adds {
		if !r.sending || !isUsageNamespace(add.Key.Namespace) {
			continue
		}
		budgetKey, values, ok := budgetspend.ParseCounterID(add.Key.ID)
		if !ok {
			continue
		}
		key := usageKey{add.Key.ID, add.Key.Window}
		if r.entries[key] == nil {
			r.entries[key] = &usageEntry{budgetKey: budgetKey, values: values, source: r.sourceOf(add.Key)}
		}
	}
	now, changed := r.now(), false
	for _, t := range totals {
		if !isUsageNamespace(t.Key.Namespace) {
			continue
		}
		e := r.entries[usageKey{t.Key.ID, t.Key.Window}]
		if e == nil {
			continue
		}
		// A counter made again is a new source: it is sent also when its totals equal the old
		// one's, and nothing of the old one's is carried into it.
		if source := r.sourceOf(t.Key); source != "" && source != e.source {
			e.source, e.spent, e.unpriced = source, 0, 0
			e.dirty, e.writtenAt = true, now
			changed = true
		}
		field := &e.spent
		if t.Key.Namespace == usageNamespaceUnpriced {
			field = &e.unpriced
		}
		if t.Total != *field {
			*field = t.Total
			e.dirty, e.writtenAt = true, now
			changed = true
		}
	}
	r.pruneEntries(now)
	if changed {
		r.signal()
	}
}

// signal wakes run without blocking; a signal already pending covers this one.
func (r *BudgetUsageReporter) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Resync marks every total for sending, so the next send is a snapshot of them.
// The client calls it on every (re)connect.
func (r *BudgetUsageReporter) Resync() {
	r.mu.Lock()
	for _, e := range r.entries {
		e.dirty = true
	}
	r.resyncs++
	r.snapshot, r.retryAt = true, time.Time{}
	r.mu.Unlock()
	r.signal()
}

// pruneEntries forgets, once an hour, sent totals whose window started longer ago than a
// period can last. Callers hold mu.
func (r *BudgetUsageReporter) pruneEntries(now time.Time) {
	if now.Sub(r.lastEntryPrune) < time.Hour {
		return
	}
	r.lastEntryPrune = now
	for key, e := range r.entries {
		if !e.dirty && now.Sub(time.Unix(key.window, 0)) > totalsKeptFor {
			delete(r.entries, key)
		}
	}
}

// run sends changed totals as soon as they change, until done is closed. One send at a
// time: totals that change meanwhile go in the next message. send fails while the
// control plane is not connected; the totals stay marked, are retried every few seconds
// and are sent in full on the next connect.
func (r *BudgetUsageReporter) run(done <-chan struct{}, send func([]byte) error) {
	r.mu.Lock()
	r.sending = true
	r.mu.Unlock()
	interval := usageRetryInterval
	if r.redis != nil {
		interval = usagePollInterval // engines write to Redis without telling
	}
	retry := time.NewTicker(interval)
	defer retry.Stop()
	for {
		select {
		case <-done:
			return
		case <-r.wake:
		case <-retry.C:
		}
		r.flush(send)
	}
}

// flush sends the changed totals; on failure they stay marked and are sent later.
func (r *BudgetUsageReporter) flush(send func([]byte) error) {
	if r.redis != nil {
		if store := r.redis(); store != nil {
			r.sendStored(store, send)
		}
		return
	}
	type pending struct {
		key  usageKey
		sent usageEntry
	}
	r.mu.Lock()
	byName, nameOf := r.readBudgets() // under the lock: no older than the resends taken here
	for name := range r.resend {
		b := byName[name] // none for a budget gone meanwhile: nothing matches
		for key, e := range r.entries {
			if e.budgetKey == b.key && key.window == b.window {
				e.dirty = true
			}
		}
	}
	clear(r.resend)
	resyncs := r.resyncs
	var batch []pending
	for key, e := range r.entries {
		if e.dirty {
			batch = append(batch, pending{key: key, sent: *e})
		}
	}
	r.mu.Unlock()

	for start := 0; start < len(batch); start += usageMaxPerMessage {
		end := min(start+usageMaxPerMessage, len(batch))
		var entries []UsageEntry
		for _, p := range batch[start:end] {
			e := p.sent
			entries = append(entries, newUsageEntry(nameOf, e.budgetKey, e.source, e.values, p.key.window, e.spent, e.unpriced))
		}
		if err := r.sendEntries(entries, send); err != nil {
			r.logger.Debug("Usage not sent; will retry", slog.Any("error", err))
			return
		}
		r.mu.Lock()
		if r.resyncs != resyncs {
			// A (re)connect happened while sending: what was sent may be lost with the old
			// connection, so everything stays marked for the snapshot.
			r.mu.Unlock()
			return
		}
		for _, p := range batch[start:end] {
			// A total or a source that changed while sending is still marked.
			if e := r.entries[p.key]; e != nil && e.spent == p.sent.spent && e.unpriced == p.sent.unpriced &&
				e.source == p.sent.source {
				e.dirty = false
			}
		}
		r.mu.Unlock()
	}
}

// newUsageEntry is one usage's totals in the period starting at window, as the message
// carries them: under the name of the budget counting under the key, or under the key
// when none of this gateway's does.
func newUsageEntry(nameOf map[string]string, budgetKey, source string, values []budgetspend.Value, window int64, spent, unpriced float64) UsageEntry {
	name, ok := nameOf[budgetKey]
	if !ok {
		name = budgetKey
	}
	return UsageEntry{
		Budget: name, PeriodStart: time.Unix(window, 0).UTC().Format(time.DateOnly),
		UsageUUID: budgetspend.UsageUUID(name, values), Source: source, Usage: budgetspend.Labels(values),
		Spent: budgetspend.FormatUSD(spent), UnpricedRequests: int64(unpriced),
	}
}

// sendEntries sends one usage message.
func (r *BudgetUsageReporter) sendEntries(entries []UsageEntry, send func([]byte) error) error {
	data, err := json.Marshal(BudgetUsageMessage{Type: usageMessageType, Payload: BudgetUsagePayload{Usages: entries}})
	if err != nil {
		return fmt.Errorf("encoding usage: %w", err)
	}
	return send(data)
}

// SetBudgetUsageReporter makes the client send budget spend to the control plane. Call
// before Start.
func (c *Client) SetBudgetUsageReporter(r *BudgetUsageReporter) {
	c.budgetUsage = r
}

// sendBudgetUsage sends a usage message; only Agent Manager control planes take it.
func (c *Client) sendBudgetUsage(data []byte) error {
	if c.IsOnPrem() {
		return nil
	}
	return c.sendMessage(data)
}
