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
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/gateway"
	"github.com/wso2/api-platform/cli/utils"
	"gopkg.in/yaml.v3"
)

const (
	GetCmdLiteral = "get"
	GetCmdExample = `# Get a budget by ID
ap gateway budget get --id openai-daily

# Get it as JSON
ap gateway budget get --id openai-daily --format json`
)

var (
	getBudgetID     string
	getBudgetFormat string
)

var getCmd = &cobra.Command{
	Use:     GetCmdLiteral,
	Short:   "Get a specific budget from the gateway",
	Long:    "Retrieves a specific budget by ID, with optional output formatting.",
	Example: GetCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		if err := runGetCommand(cmd); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

func init() {
	gateway.AddSelectionFlags(getCmd)
	utils.AddStringFlag(getCmd, utils.FlagID, &getBudgetID, "", "Budget ID (required)")
	utils.AddStringFlag(getCmd, utils.FlagFormat, &getBudgetFormat, "yaml", "Output format (json or yaml)")
	getCmd.MarkFlagRequired(utils.FlagID)
}

func runGetCommand(cmd *cobra.Command) error {
	format := strings.ToLower(getBudgetFormat)
	if format != "json" && format != "yaml" {
		return fmt.Errorf("invalid format: %s (must be 'json' or 'yaml')", format)
	}

	client, err := gateway.NewClientFromCommand(cmd)
	if err != nil {
		return err
	}

	resp, err := client.Get(fmt.Sprintf(utils.GatewayBudgetByIDPath, url.PathEscape(getBudgetID)))
	if err != nil {
		return fmt.Errorf("failed to get budget: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return utils.FormatHTTPError("get budget", resp, "Gateway Controller")
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}

	var budget map[string]interface{}
	if err := json.Unmarshal(body, &budget); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}
	// Drop the server-managed status block so the output can be applied again;
	// "ap gateway budget usage" shows the spend.
	delete(budget, "status")

	var output []byte
	if format == "json" {
		output, err = json.MarshalIndent(budget, "", "  ")
	} else {
		output, err = yaml.Marshal(budget)
	}
	if err != nil {
		return fmt.Errorf("failed to format as %s: %w", format, err)
	}

	fmt.Println(string(output))
	return nil
}
