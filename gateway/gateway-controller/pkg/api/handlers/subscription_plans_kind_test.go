/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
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

package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// A SoapApi restricts its subscriptions to spec.subscriptionPlans the same way a RestApi does;
// a kind without the field places no restriction.
func TestAPISubscriptionPlans(t *testing.T) {
	plans := []string{"Gold"}
	var rest api.RestAPI
	rest.Spec.SubscriptionPlans = &plans
	var soap api.SoapAPI
	soap.Spec.SubscriptionPlans = &plans

	assert.Equal(t, plans, apiSubscriptionPlans(&models.StoredConfig{Kind: models.KindRestApi, Configuration: rest}))
	assert.Equal(t, plans, apiSubscriptionPlans(&models.StoredConfig{Kind: models.KindSoapApi, Configuration: soap}))
	assert.Empty(t, apiSubscriptionPlans(&models.StoredConfig{Kind: models.KindSoapApi, Configuration: api.SoapAPI{}}))
	assert.Empty(t, apiSubscriptionPlans(&models.StoredConfig{Kind: models.KindGraphQLApi, Configuration: api.GraphQLAPI{}}))
}
