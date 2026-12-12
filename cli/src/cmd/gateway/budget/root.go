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

package budget

import (
	"github.com/spf13/cobra"
)

const (
	BudgetCmdLiteral = "budget"
	BudgetCmdExample = `# Create or update a budget
ap gateway apply --file budget.yaml

# List all budgets
ap gateway budget list

# See what a budget has spent in its current period
ap gateway budget usage --id openai-daily`
)

// BudgetCmd represents the gateway budget command group. Budgets are created and
// updated with "ap gateway apply".
var BudgetCmd = &cobra.Command{
	Use:     BudgetCmdLiteral,
	Short:   "Manage AI cost budgets on the gateway",
	Long:    "List, inspect and delete the AI cost budgets of the WSO2 API Platform Gateway.",
	Example: BudgetCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		cmd.Help()
	},
}

func init() {
	BudgetCmd.AddCommand(listCmd)
	BudgetCmd.AddCommand(getCmd)
	BudgetCmd.AddCommand(usageCmd)
	BudgetCmd.AddCommand(deleteCmd)
}
