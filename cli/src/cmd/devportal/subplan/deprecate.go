/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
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

package subplan

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/config"
	internaldevportal "github.com/wso2/api-platform/cli/internal/devportal"
	"github.com/wso2/api-platform/cli/utils"
)

const (
	DeprecateCmdLiteral = "deprecate"
	DeprecateCmdExample = `# Deprecate a subscription plan by policy ID
ap devportal sub-plan deprecate --policy-id plan_1

# Deprecate using a specific devportal
ap devportal sub-plan deprecate --policy-id plan_1 --display-name my-portal --platform eu`
)

var (
	deprecatePolicyID string
	deprecateName     string
	deprecatePlatform string
	deprecateInsecure bool
)

var deprecateCmd = &cobra.Command{
	Use:   DeprecateCmdLiteral,
	Short: "Deprecate a DevPortal subscription plan",
	Long: "Deprecates a subscription plan in the WSO2 API Platform DevPortal by its policy ID. A deprecated plan keeps " +
		"its subscriptions, which keep working, but it can no longer be edited, subscribed to or newly offered by an " +
		"API. Deprecating a deprecated plan changes nothing, and there is no undo. Its name stays taken: applying a plan " +
		"with the same metadata.name again is refused (409 PLAN_DEPRECATED). To remove a plan nothing uses, use " +
		"`ap devportal sub-plan delete` instead.",
	Example: DeprecateCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		if err := runDeprecateCommand(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

func init() {
	utils.AddStringFlag(deprecateCmd, utils.FlagPolicyId, &deprecatePolicyID, "", "Subscription plan policy ID")
	utils.AddStringFlag(deprecateCmd, utils.FlagName, &deprecateName, "", "DevPortal display name")
	utils.AddStringFlag(deprecateCmd, utils.FlagPlatform, &deprecatePlatform, "", "Platform name")
	utils.AddBoolFlag(deprecateCmd, utils.FlagInsecure, &deprecateInsecure, false, "Skip TLS certificate verification")
	_ = deprecateCmd.MarkFlagRequired(utils.FlagPolicyId)
}

func runDeprecateCommand() error {
	policyID := strings.TrimSpace(deprecatePolicyID)
	if policyID == "" {
		return fmt.Errorf("policy ID is required")
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	devPortal, resolvedPlatform, err := internaldevportal.ResolveDevPortal(cfg, deprecateName, deprecatePlatform)
	if err != nil {
		return err
	}

	client := internaldevportal.NewClientWithOptions(devPortal, deprecateInsecure)
	body, err := json.Marshal(map[string]string{"id": policyID})
	if err != nil {
		return fmt.Errorf("failed to build the deprecate request: %w", err)
	}
	resp, err := client.PostJSON(internaldevportal.ResourcePath("subscription-plans/deprecate"), body)
	if err != nil {
		return internaldevportal.WrapRequestError("deprecate subscription plan", err, deprecateInsecure)
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		// A DevPortal from before plan deprecation has no deprecate endpoint; an unknown plan is also 404.
		return utils.FormatHTTPError("deprecate subscription plan (a DevPortal from before plan deprecation can't deprecate plans)", resp, "DevPortal")
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return utils.FormatHTTPError("deprecate subscription plan", resp, "DevPortal")
	}
	if err := internaldevportal.PrintJSONResponse(resp); err != nil {
		return err
	}
	fmt.Printf("Subscription plan deprecated in devportal %s (platform: %s); its subscriptions keep working\n", devPortal.Name, resolvedPlatform)
	return nil
}
