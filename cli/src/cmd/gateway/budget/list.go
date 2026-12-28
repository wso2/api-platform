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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/gateway"
	"github.com/wso2/api-platform/cli/utils"
)

const (
	ListCmdLiteral = "list"
	ListCmdExample = `# List all budgets
ap gateway budget list`
)

var listCmd = &cobra.Command{
	Use:     ListCmdLiteral,
	Short:   "List all budgets on the gateway",
	Long:    "Retrieves and displays the budgets of the currently active gateway, with the spend of each current period.",
	Example: ListCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		if err := runListCommand(cmd); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

// budgetListResponse is a list-view projection of GET /budgets.
type budgetListResponse struct {
	Budgets []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Spec struct {
			Status string `json:"status"`
			Limit  struct {
				Amount  string `json:"amount"`
				Period  string `json:"period"`
				Action  string `json:"action"`
				SplitBy *struct {
					Type string `json:"type"`
				} `json:"splitBy"`
			} `json:"limit"`
		} `json:"spec"`
		Status struct {
			CurrentPeriod struct {
				Spent string `json:"spent"`
			} `json:"currentPeriod"`
		} `json:"status"`
	} `json:"budgets"`
}

func init() {
	gateway.AddSelectionFlags(listCmd)
}

func runListCommand(cmd *cobra.Command) error {
	client, err := gateway.NewClientFromCommand(cmd)
	if err != nil {
		return err
	}

	resp, err := client.Get(utils.GatewayBudgetsPath)
	if err != nil {
		return fmt.Errorf("failed to list budgets: %w", err)
	}

	// A gateway with budgets turned off answers 404, which is not an empty list.
	if resp.StatusCode != http.StatusOK {
		return utils.FormatHTTPError("list budgets", resp, "Gateway Controller")
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}

	var listResp budgetListResponse
	if err := json.Unmarshal(body, &listResp); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	if len(listResp.Budgets) == 0 {
		fmt.Println("No budgets found on the gateway.")
		return nil
	}

	headers := []string{"ID", "AMOUNT_USD", "PERIOD", "ACTION", "SPLIT_BY", "STATUS", "SPENT_USD"}
	rows := make([][]string, 0, len(listResp.Budgets))
	for _, b := range listResp.Budgets {
		// The amount of a split budget is for each value; the spend is that of all of them.
		splitBy := "-"
		if b.Spec.Limit.SplitBy != nil {
			splitBy = b.Spec.Limit.SplitBy.Type
		}
		rows = append(rows, []string{b.Metadata.Name, b.Spec.Limit.Amount, b.Spec.Limit.Period,
			b.Spec.Limit.Action, splitBy, b.Spec.Status, b.Status.CurrentPeriod.Spent})
	}
	utils.PrintTable(headers, rows)

	return nil
}
