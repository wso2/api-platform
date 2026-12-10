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

package aicost

import (
	"reflect"
	"time"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/sdk/core/counters"
)

// Counter namespaces of the AI cost stats (what every LLM request cost, with or without
// a budget, counted on the route the request enters when paramCostStats asks for it):
// USD, and requests charged $0 by reason.
const (
	namespaceCost                 = budgetspend.NamespaceCost
	namespaceCostMissingPrice     = budgetspend.NamespaceCostMissingPrice
	namespaceCostUsageUnavailable = budgetspend.NamespaceCostUsageUnavailable
	metadataCostCaller            = "x-choreolabs-cost-caller"
	metadataUsage                 = "llm:usage:v1"
	maxModelLabel                 = 128 // characters of a model name kept in a cost counter's name
	costLabelProject              = "project"
	costLabelAgent                = "agent"
	costLabelAPIKey               = "apiKey"
	costLabelUser                 = "user"
	costLabelLLMProvider          = "llmProvider"
	costLabelModel                = "model"
	costLabelEnvironment          = "environment"
	usageModelField               = "Model"
)

// costCaller is who sent a request and to which provider, taken when it is admitted.
type costCaller struct {
	project, agent, apiKey, user, provider, environment string
}

// costValues are what is known about a request's cost: they name its counters, so the same
// combination is counted under the same one on every gateway. Empty values are left out.
func (c costCaller) costValues(model string) []budgetspend.Value {
	values := []budgetspend.Value{{Type: costLabelLLMProvider, Value: c.provider}}
	for _, v := range []budgetspend.Value{
		{Type: costLabelProject, Value: c.project}, {Type: costLabelAgent, Value: c.agent},
		{Type: costLabelAPIKey, Value: c.apiKey}, {Type: costLabelUser, Value: c.user},
		{Type: costLabelModel, Value: model}, {Type: costLabelEnvironment, Value: c.environment},
	} {
		if v.Value != "" {
			values = append(values, v)
		}
	}
	return values
}

// monthStart is the first of the UTC month that holds now.
func monthStart(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// usageModel returns the model the response's token usage names (sdk/ai/llmusage's
// Usage, published by llm-cost's usage extraction), or "" when there is none. Read by
// field name so the policy does not depend on a particular sdk/ai version.
func usageModel(usage any) string {
	v := reflect.ValueOf(usage)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return ""
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return ""
	}
	f := v.FieldByName(usageModelField)
	if !f.IsValid() || f.Kind() != reflect.String {
		return ""
	}
	return f.String()
}

// costModel is the model a cost counter is labelled with: the one the usage extraction found,
// cut to maxModelLabel characters. It is only asked for a response the backend service answered
// without an error (charge stores nothing for an error status), so the name is one the provider
// accepted, never one only a failed request named.
func costModel(metadata map[string]any) string {
	model := usageModel(metadata[metadataUsage])
	if r := []rune(model); len(r) > maxModelLabel {
		model = string(r[:maxModelLabel])
	}
	return model
}

// recordCost counts one request's cost for its month: its USD when priced, else one
// request under the reason it was not (status is costStatusMissingPrice or
// costStatusUsageUnavailable).
func (t *tracker) recordCost(caller costCaller, model string, month time.Time, cost float64, status string) {
	namespace, delta := namespaceCost, cost
	switch status {
	case costStatusMissingPrice:
		namespace, delta = namespaceCostMissingPrice, 1
	case costStatusUsageUnavailable:
		namespace, delta = namespaceCostUsageUnavailable, 1
	}
	t.counters.Add(counters.Key{Namespace: namespace, ID: budgetspend.Who(caller.costValues(model)), Window: month}, delta)
}
