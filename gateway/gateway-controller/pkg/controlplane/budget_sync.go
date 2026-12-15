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
	"errors"
	"log/slog"
	"time"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// Budgets created in the control plane reach the gateway the way subscription plans do:
// budget.created, budget.updated and budget.deleted events carry them on the control-plane
// connection, and on every connect the gateway fetches the full list (GET /budgets), saves
// the newer ones and drops the control-plane budgets no longer listed.

// SetBudgetApplier sets what stores the budgets the control plane sends: the budget service.
//
// The client starts before the budget service exists, so a connection can be up before the
// applier is registered: its sync found none and did nothing, and would not run again until the
// next connect. Registering an applier on a connected client therefore runs the sync.
func (c *Client) SetBudgetApplier(applier utils.ControlPlaneBudgetApplier) {
	c.budgetApplierMu.Lock()
	c.budgetApplier = applier
	c.budgetApplierMu.Unlock()
	if applier != nil && c.IsConnected() {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.syncBudgets()
		}()
	}
}

func (c *Client) getBudgetApplier() utils.ControlPlaneBudgetApplier {
	c.budgetApplierMu.RLock()
	defer c.budgetApplierMu.RUnlock()
	return c.budgetApplier
}

// handleBudgetEvent processes budget.created and budget.updated events.
func (c *Client) handleBudgetEvent(event map[string]interface{}) {
	applier := c.getBudgetApplier()
	if applier == nil {
		c.logger.Debug("Ignoring a budget event: budgets are not enabled on this gateway")
		return
	}
	var evt BudgetEvent
	if err := utils.MapToStruct(event, &evt); err != nil {
		c.logger.Error("Failed to parse budget event", slog.Any("error", utils.DecodeFailure(err)))
		return
	}
	log := c.logger.With(slog.String("correlation_id", evt.CorrelationID), slog.String("event", evt.Type))
	c.eventChanges(evt.Payload.BudgetID, false, func() {
		if err := applier.ApplyControlPlaneBudget(evt.Payload, evt.CorrelationID, log); err != nil {
			log.Error("Failed to apply control-plane budget", slog.String("budget_id", evt.Payload.BudgetID), slog.Any("error", err))
		}
	})
}

// handleBudgetDeletedEvent processes budget.deleted events.
func (c *Client) handleBudgetDeletedEvent(event map[string]interface{}) {
	applier := c.getBudgetApplier()
	if applier == nil {
		c.logger.Debug("Ignoring a budget event: budgets are not enabled on this gateway")
		return
	}
	var evt BudgetDeletedEvent
	if err := utils.MapToStruct(event, &evt); err != nil || evt.Payload.BudgetID == "" {
		c.logger.Error("Failed to parse budget.deleted event", slog.Any("error", utils.DecodeFailure(err)))
		return
	}
	log := c.logger.With(slog.String("correlation_id", evt.CorrelationID), slog.String("event", evt.Type))
	c.eventChanges(evt.Payload.BudgetID, true, func() {
		if err := applier.DeleteControlPlaneBudget(evt.Payload.BudgetID, evt.CorrelationID, log); err != nil {
			log.Error("Failed to delete control-plane budget", slog.String("budget_id", evt.Payload.BudgetID), slog.Any("error", err))
		}
	})
}

// eventChanges runs op, an event's change to budget id, under the lock the sync takes for
// each of its own changes, so the two never interleave on one budget.
//
// While a sync runs, a delete is noted, even one that failed: the budget may not be stored,
// and the list fetched before the event must not bring it back. A create or update needs no
// note: the sync saves only a copy newer than the stored one, and deletes only budgets that
// were stored before it asked for the list.
func (c *Client) eventChanges(id string, deletes bool, op func()) {
	c.budgetSyncMu.Lock()
	defer c.budgetSyncMu.Unlock()
	op()
	if deletes && c.budgetSyncs > 0 {
		if c.budgetDeleted == nil {
			c.budgetDeleted = make(map[string]struct{})
		}
		c.budgetDeleted[id] = struct{}{}
	}
}

// syncChanges runs op, the sync's change to budget id, unless an event deleted the budget
// since the sync started. It reports whether op ran.
func (c *Client) syncChanges(id string, op func()) bool {
	c.budgetSyncMu.Lock()
	defer c.budgetSyncMu.Unlock()
	if _, deleted := c.budgetDeleted[id]; deleted {
		c.logger.Debug("A live event deleted the budget during the sync; leaving it deleted",
			slog.String("budget_id", id))
		return false
	}
	op()
	return true
}

func (c *Client) beginBudgetSync() {
	c.budgetSyncMu.Lock()
	defer c.budgetSyncMu.Unlock()
	c.budgetSyncs++
}

// endBudgetSync forgets what events deleted once no sync is running.
func (c *Client) endBudgetSync() {
	c.budgetSyncMu.Lock()
	defer c.budgetSyncMu.Unlock()
	if c.budgetSyncs--; c.budgetSyncs == 0 {
		c.budgetDeleted = nil
	}
}

// syncBudgets fetches the control-plane budgets this gateway enforces, deletes the stored
// control-plane budgets not listed and saves the newer ones. It runs on every connect.
func (c *Client) syncBudgets() {
	if c.isOnPrem() || c.apiUtilsService == nil {
		return
	}
	applier := c.getBudgetApplier()
	if applier == nil {
		return
	}
	// A sync that starts while another runs waits: its list may be older than what the other
	// saved, and would delete it.
	c.budgetReconcileMu.Lock()
	defer c.budgetReconcileMu.Unlock()
	select {
	case <-c.ctx.Done():
		return // stopped while waiting: Stop waits for every sync, and a fetch can take its whole timeout
	default:
	}
	// From here until the end, a budget a live event deletes is not saved from the list.
	c.beginBudgetSync()
	defer c.endBudgetSync()
	// Read before the list is asked for: a budget stored by then and not listed is gone,
	// while one an event creates from now on is not in it.
	stored, storedErr := applier.ControlPlaneBudgetIDs()
	budgets, err := c.apiUtilsService.FetchBudgets()
	if errors.Is(err, utils.ErrBudgetsNotSupported) {
		c.logger.Debug("The control plane does not support budgets; keeping the stored ones")
		return
	}
	if err != nil {
		c.logger.Warn("Failed to sync control-plane budgets", slog.Any("error", err))
		return
	}
	listed := make(map[string]bool, len(budgets))
	for _, b := range budgets {
		listed[b.BudgetID] = true
	}
	if storedErr != nil {
		c.logger.Warn("Failed to list control-plane budgets for reconciliation", slog.Any("error", storedErr))
	}
	// Deletes go first: a budget made again under its name while the gateway was away has a
	// new ID, and can only be saved once the old one has freed the name.
	removed := 0
	for _, id := range stored {
		if listed[id] {
			continue
		}
		var err error
		if !c.syncChanges(id, func() {
			err = applier.DeleteControlPlaneBudget(id, utils.GenerateDeterministicUUIDv7(id, time.Now()), c.logger)
		}) {
			continue
		}
		if err != nil {
			c.logger.Warn("Failed to delete a control-plane budget no longer listed",
				slog.String("budget_id", id), slog.Any("error", err))
			continue
		}
		removed++
	}
	saved := 0
	for _, b := range budgets {
		select {
		case <-c.ctx.Done():
			return
		default:
		}
		correlationID := utils.GenerateDeterministicUUIDv7(b.BudgetID, b.UpdatedAt)
		var err error
		if !c.syncChanges(b.BudgetID, func() { err = applier.ApplyControlPlaneBudget(b, correlationID, c.logger) }) {
			continue
		}
		if err != nil {
			c.logger.Warn("Failed to save control-plane budget during sync",
				slog.String("budget_id", b.BudgetID), slog.Any("error", err))
			continue
		}
		saved++
	}
	c.logger.Info("Control-plane budget sync complete",
		slog.Int("listed", len(budgets)), slog.Int("saved", saved), slog.Int("removed", removed))
}
