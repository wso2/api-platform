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
	"fmt"
	"net/http"
	"net/url"
	"os"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/gateway"
	"github.com/wso2/api-platform/cli/utils"
)

const (
	UsageCmdLiteral = "usage"
	UsageCmdExample = `# See what a budget has spent in its current period
ap gateway budget usage --id openai-daily

# Page through a budget that splits its limit
ap gateway budget usage --id per-key-daily --limit 100 --offset 100`
)

var (
	usageBudgetID string
	usageLimit    string
	usageOffset   string
)

var usageCmd = &cobra.Command{
	Use:     UsageCmdLiteral,
	Short:   "Show what a budget has spent",
	Long:    "Retrieves the spend of a budget's current period, one entry for each value its limit is split by.",
	Example: UsageCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		if err := runUsageCommand(cmd); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

func init() {
	gateway.AddSelectionFlags(usageCmd)
	utils.AddStringFlag(usageCmd, utils.FlagID, &usageBudgetID, "", "Budget ID (required)")
	utils.AddStringFlag(usageCmd, utils.FlagLimit, &usageLimit, "", "Maximum number of entries to return")
	utils.AddStringFlag(usageCmd, utils.FlagOffset, &usageOffset, "", "Number of entries to skip")
	usageCmd.MarkFlagRequired(utils.FlagID)
}

func runUsageCommand(cmd *cobra.Command) error {
	client, err := gateway.NewClientFromCommand(cmd)
	if err != nil {
		return err
	}

	path := fmt.Sprintf(utils.GatewayBudgetUsagePath, url.PathEscape(usageBudgetID))
	query := url.Values{}
	if usageLimit != "" {
		query.Set("limit", usageLimit)
	}
	if usageOffset != "" {
		query.Set("offset", usageOffset)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}

	resp, err := client.Get(path)
	if err != nil {
		return fmt.Errorf("failed to get budget usage: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return utils.FormatHTTPError("get budget usage", resp, "Gateway Controller")
	}

	return gateway.PrintJSONResponse(resp)
}
