/*
 * Copyright (c) 2025, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateExecutionCondition(t *testing.T) {
	ok := []string{
		"caller.Agent != ''",
		"caller.ActingType != 'user' || caller.Delegated",
		"caller.ActorType == 'agent' && caller.Depth <= 2",
		"!('selected_provider' in request.Metadata) || request.Metadata['selected_provider'] == 'openai'",
		"fault.Source == 'gateway'",
		"request.Method == 'POST' && processing.phase == 'request_headers'",
		"response.ResponseStatus >= 500",
		"caller.Tier == 'first-party'",
	}
	for _, expr := range ok {
		e := expr
		assert.Empty(t, validateExecutionCondition(&e, "spec.policies[0].executionCondition"), expr)
	}
	bad := []string{
		"caller.Agent",       // string, not bool
		"caller.Agnet != ''", // unknown variable
		"request.Method ==",  // syntax
		"caller.Depth + 1",   // int
	}
	for _, expr := range bad {
		e := expr
		errs := validateExecutionCondition(&e, "spec.policies[0].executionCondition")
		if assert.Len(t, errs, 1, expr) {
			assert.Equal(t, "spec.policies[0].executionCondition", errs[0].Field)
		}
	}
	assert.Empty(t, validateExecutionCondition(nil, "f"))
}
