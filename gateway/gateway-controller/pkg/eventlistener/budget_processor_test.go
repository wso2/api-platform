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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
)

type fakeBudgetPublisher struct {
	calls []string
	err   error
}

func (f *fakeBudgetPublisher) Publish(correlationID string) error {
	f.calls = append(f.calls, "publish:"+correlationID)
	return f.err
}

func budgetsOn() *config.Config {
	cfg := &config.Config{}
	cfg.AICostManagement.Budgets.Enabled = true
	return cfg
}

func TestHandleEvent_Budget_Republishes(t *testing.T) {
	for _, action := range []string{"CREATE", "UPDATE", "DELETE"} {
		t.Run(action, func(t *testing.T) {
			budgets := &fakeBudgetPublisher{}
			listener := &EventListener{logger: newTestLogger(), budgets: budgets, systemConfig: budgetsOn()}

			listener.handleEvent(eventhub.Event{EventType: eventhub.EventTypeBudget, Action: action, EntityID: "research-monthly", EventID: "corr-1"})

			assert.Equal(t, []string{"publish:corr-1"}, budgets.calls)
		})
	}
}

// A restart replays recent events, so a switched-off gateway receives them too.
func TestHandleEvent_Budget_BudgetsOffPublishesNothing(t *testing.T) {
	for _, action := range []string{"CREATE", "UPDATE", "DELETE"} {
		t.Run(action, func(t *testing.T) {
			budgets := &fakeBudgetPublisher{}
			listener := &EventListener{logger: newTestLogger(), budgets: budgets, systemConfig: &config.Config{}}

			listener.handleEvent(eventhub.Event{EventType: eventhub.EventTypeBudget, Action: action, EntityID: "research-monthly", EventID: "corr-1"})

			assert.Empty(t, budgets.calls)
		})
	}
}

func TestHandleEvent_Budget_UnknownActionIsIgnored(t *testing.T) {
	budgets := &fakeBudgetPublisher{}
	listener := &EventListener{logger: newTestLogger(), budgets: budgets, systemConfig: budgetsOn()}

	listener.handleEvent(eventhub.Event{EventType: eventhub.EventTypeBudget, Action: "RENAME", EntityID: "research-monthly"})

	assert.Empty(t, budgets.calls)
}

func TestHandleEvent_Budget_PublishFailureIsLogged(t *testing.T) {
	budgets := &fakeBudgetPublisher{err: errors.New("snapshot failed")}
	listener := &EventListener{logger: newTestLogger(), budgets: budgets, systemConfig: budgetsOn()}

	assert.NotPanics(t, func() {
		listener.handleEvent(eventhub.Event{EventType: eventhub.EventTypeBudget, Action: "UPDATE", EntityID: "research-monthly", EventID: "corr-2"})
	})
	assert.Equal(t, []string{"publish:corr-2"}, budgets.calls)
}

// fakeBudgetResender records its calls among the publisher's, to show their order.
type fakeBudgetResender struct{ publisher *fakeBudgetPublisher }

func (f *fakeBudgetResender) Resend(budget string) {
	f.publisher.calls = append(f.publisher.calls, "resend:"+budget)
}

func TestHandleEvent_Budget_CreateSendsItsUsageAgainOnThisReplica(t *testing.T) {
	budgets := &fakeBudgetPublisher{}
	listener := &EventListener{logger: newTestLogger(), budgets: budgets, systemConfig: budgetsOn()}
	listener.SetBudgetResender(&fakeBudgetResender{publisher: budgets})

	for _, action := range []string{"CREATE", "UPDATE", "DELETE"} {
		listener.handleEvent(eventhub.Event{EventType: eventhub.EventTypeBudget, Action: action, EntityID: "research-monthly", EventID: "c-" + action})
	}

	// Sent again after the budgets are read: the report takes its name and key from them.
	assert.Equal(t, []string{"publish:c-CREATE", "resend:research-monthly", "publish:c-UPDATE", "publish:c-DELETE"}, budgets.calls)
}
