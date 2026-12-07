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

package types

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHasPythonPolicies(t *testing.T) {
	tests := []struct {
		name     string
		policies []*DiscoveredPolicy
		expected bool
	}{
		{name: "nil slice", policies: nil, expected: false},
		{name: "empty slice", policies: []*DiscoveredPolicy{}, expected: false},
		{
			name:     "go policies only",
			policies: []*DiscoveredPolicy{{Name: "a", Runtime: "go"}, {Name: "b", Runtime: "go"}},
			expected: false,
		},
		{
			name:     "one python policy among go policies",
			policies: []*DiscoveredPolicy{{Name: "a", Runtime: "go"}, {Name: "b", Runtime: "python"}},
			expected: true,
		},
		{
			name:     "python policies only",
			policies: []*DiscoveredPolicy{{Name: "a", Runtime: "python"}},
			expected: true,
		},
		{
			name:     "nil entry is ignored",
			policies: []*DiscoveredPolicy{nil, {Name: "a", Runtime: "go"}},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, HasPythonPolicies(tt.policies))
		})
	}
}
