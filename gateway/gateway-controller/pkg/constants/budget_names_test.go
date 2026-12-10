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

package constants

import "testing"

// The budget policy's name and the header its proxy route sets are part of the wire contract with the
// policy module (a separate Go module that repeats the header's name): changing either is a decision.
func TestBudgetNamesArePinned(t *testing.T) {
	if AI_COST_SYSTEM_POLICY_NAME != "choreolabs_apip_sys_ai_cost" {
		t.Errorf("budget system policy name = %q", AI_COST_SYSTEM_POLICY_NAME)
	}
	if BudgetAdmittedHeader != "x-choreolabs-budget-admitted" {
		t.Errorf("admitted header = %q", BudgetAdmittedHeader)
	}
}
