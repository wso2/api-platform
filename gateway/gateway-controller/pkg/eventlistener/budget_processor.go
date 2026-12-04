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

package eventlistener

import (
	"log/slog"

	"github.com/wso2/api-platform/common/eventhub"
)

// BudgetPublisher republishes the active budgets to the policy engine from the database.
type BudgetPublisher interface {
	Publish(correlationID string) error
}

// processBudgetEvent brings this replica's policy engine in line with a budget written on
// any replica. The event names the budget but carries no budget, so every action
// republishes the whole set from the database.
func (l *EventListener) processBudgetEvent(event eventhub.Event) {
	switch event.Action {
	case "CREATE", "UPDATE", "DELETE":
	default:
		l.logger.Warn("Unknown budget event action",
			slog.String("action", event.Action),
			slog.String("entity_id", event.EntityID))
		return
	}

	log := l.logger.With(
		slog.String("budget", event.EntityID),
		slog.String("action", event.Action),
		slog.String("event_id", event.EventID))

	// With budgets off the policy engine gets none, here as at startup: a restart replays
	// recent events, which must not bring the stored budgets back.
	if !l.systemConfig.AICostManagement.Budgets.Enabled {
		return
	}
	err := l.budgets.Publish(event.EventID)
	// The replica that made it has its usage sent again; every other one does too, as
	// with counters in memory each holds its own totals. After Publish, which reads the
	// budgets the usage is reported with.
	if event.Action == "CREATE" && l.budgetResender != nil {
		l.budgetResender.Resend(event.EntityID)
	}
	if err != nil {
		log.Error("Failed to publish budgets for replica sync", slog.Any("error", err))
		return
	}
	log.Info("Budget change applied from replica sync")
}
