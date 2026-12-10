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

import "testing"

// The controller repeats headerAdmitted (pkg/constants.BudgetAdmittedHeader) because the two are separate Go
// modules: its route config strips this header before a provider sees it, so the two spellings must agree.
func TestWireNamesArePinned(t *testing.T) {
	for name, got := range map[string]string{
		"headerAdmitted":     headerAdmitted,
		"metadataUsages":     metadataUsages,
		"metadataCostCaller": metadataCostCaller,
	} {
		want := map[string]string{
			"headerAdmitted":     "x-choreolabs-budget-admitted",
			"metadataUsages":     "x-choreolabs-budget-usages",
			"metadataCostCaller": "x-choreolabs-cost-caller",
		}[name]
		if got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}
