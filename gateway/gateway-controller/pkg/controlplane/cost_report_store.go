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
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/counters"
)

// With Redis set up, policy engines add AI cost to counters there, where it waits until the
// control plane has it. One gateway-controller at a time sends it, the holder of a lease in
// Redis. A batch is moved out of the counters into Redis in one step, under a source and
// number kept there too, so a restarted controller, or the next to hold the lease, sends
// the same batch again and the control plane adds it once. Nothing of it is kept here but
// the batch being sent.

const (
	// costLeaseTTL is how long the right to send lasts without being renewed, which the
	// sender does every costReportInterval.
	costLeaseTTL = 30 * time.Second
	// costStoreTimeout bounds one look at, or change of, the cost kept in Redis.
	costStoreTimeout = 5 * time.Second
)

// redisCostOutbox keeps cost batches in Redis. Its methods are called one at a time.
type redisCostOutbox struct {
	redis  func() *counterstore.Redis // nil while Redis cannot be reached
	holder string
	logger *slog.Logger
	// store is Redis as of the last turn taken.
	store *counterstore.Redis
}

// NewStoredCostReporter returns a reporter of the cost kept in the store redis returns.
// send writes one message to the control-plane connection and fails when there is none.
func NewStoredCostReporter(redis func() *counterstore.Redis, send func([]byte) error, connected, active func() bool, logger *slog.Logger) *CostReporter {
	r := NewCostReporter("", nil, send, connected, active, logger)
	r.outbox = &redisCostOutbox{redis: redis, holder: uuid.NewString(), logger: logger}
	return r
}

// mine takes or renews the lease. Without a connection to Redis there is no turn.
func (o *redisCostOutbox) mine() bool {
	if o.store = o.redis(); o.store == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), costStoreTimeout)
	defer cancel()
	held, err := o.store.HoldCostLease(ctx, o.holder, costLeaseTTL)
	if err != nil {
		o.logger.Debug("AI cost in Redis not sent; will retry", slog.Any("error", err))
		return false
	}
	return held
}

// next returns the batch Redis keeps, or else moves what waits in the counters into a new
// one.
func (o *redisCostOutbox) next() *costBatch {
	ctx, cancel := context.WithTimeout(context.Background(), costStoreTimeout)
	defer cancel()
	b, err := o.batch(ctx)
	if err != nil {
		o.logger.Warn("AI cost could not be read from Redis; will retry", slog.Any("error", err))
		return nil
	}
	return b
}

func (o *redisCostOutbox) batch(ctx context.Context) (*costBatch, error) {
	kept, err := o.store.CostBatch(ctx)
	if err != nil {
		return nil, err
	}
	if kept != nil {
		var m CostReportMessage
		if err := json.Unmarshal(kept, &m); err != nil {
			// It can never be sent, and would block every batch after it.
			o.logger.Error("The cost batch kept in Redis cannot be read; it is dropped", slog.Any("error", err))
			return nil, o.store.ReleaseCostBatch(ctx, kept)
		}
		return &costBatch{source: m.Payload.Source, seq: m.Payload.Seq, data: kept, rows: len(m.Payload.Rows)}, nil
	}
	unsent, err := o.store.UnsentCost(ctx)
	if err != nil {
		return nil, err
	}
	rows, taken := counters.CostIncrements(unsent, costMaxRows, o.logger)
	if len(rows) == 0 {
		return nil, nil
	}
	source, last, err := o.store.CostSender(ctx, uuid.NewString())
	if err != nil {
		return nil, err
	}
	b, err := newCostBatch(source, last+1, rows)
	if err != nil {
		return nil, err
	}
	ok, err := o.store.TakeCostBatch(ctx, o.holder, b.seq, taken, b.data)
	if err != nil || !ok {
		return nil, err // not ours any more, or taken meanwhile
	}
	return b, nil
}

func (o *redisCostOutbox) release(b *costBatch) bool {
	ctx, cancel := context.WithTimeout(context.Background(), costStoreTimeout)
	defer cancel()
	if err := o.store.ReleaseCostBatch(ctx, b.data); err != nil {
		o.logger.Debug("Acknowledged cost batch not removed from Redis; will retry", slog.Any("error", err))
		return false
	}
	return true
}

// close gives up the lease.
func (o *redisCostOutbox) close() {
	if o.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), costStoreTimeout)
	defer cancel()
	if err := o.store.DropCostLease(ctx, o.holder); err != nil {
		o.logger.Debug("The cost sender lease was not given up; it runs out by itself", slog.Any("error", err))
	}
}

// ReportStoredCost makes the client send the AI cost kept in Redis to the control plane as
// acknowledged increments. Call before Start.
func (c *Client) ReportStoredCost(redis func() *counterstore.Redis) {
	c.storedCostReporter = NewStoredCostReporter(redis, c.sendMessage, c.IsConnected,
		func() bool { return !c.IsOnPrem() }, c.logger)
}

// costReporters are the cost senders in use.
func (c *Client) costReporters() []*CostReporter {
	var reporters []*CostReporter
	for _, r := range []*CostReporter{c.costReporter, c.storedCostReporter} {
		if r != nil {
			reporters = append(reporters, r)
		}
	}
	return reporters
}
