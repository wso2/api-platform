/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package publishers

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
)

func TestToTrafficLogEvent_SubscriptionBlock(t *testing.T) {
	e := createBaseEvent()
	e.Subscription = &dto.Subscription{
		BillingCustomerID: "cus_9s6XKzkNRiz8i3", BillingSubscriptionID: "sub_1MowQVLkdIwHu7ix",
		Status: "ACTIVE", PlanName: "Gold",
	}
	_, line := auditLine(t, e)
	assert.Equal(t, map[string]interface{}{
		"billingCustomerId": "cus_9s6XKzkNRiz8i3", "billingSubscriptionId": "sub_1MowQVLkdIwHu7ix",
		"status": "ACTIVE", "planName": "Gold",
	}, obj(t, line["subscription"]))
}

// prepareAnalyticEvent sets an all-empty Subscription on every event; it must not
// produce a block. A partial one carries only what is present.
func TestToTrafficLogEvent_SubscriptionBlockOmittedWhenEmpty(t *testing.T) {
	e := createBaseEvent()
	e.Subscription = &dto.Subscription{}
	_, line := auditLine(t, e)
	assert.NotContains(t, line, "subscription")

	e.Subscription = &dto.Subscription{PlanName: "Bronze"}
	_, line = auditLine(t, e)
	assert.Equal(t, map[string]interface{}{"planName": "Bronze"}, obj(t, line["subscription"]))
}
