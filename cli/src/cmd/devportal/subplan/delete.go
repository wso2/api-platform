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
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/config"
	internaldevportal "github.com/wso2/api-platform/cli/internal/devportal"
	"github.com/wso2/api-platform/cli/utils"
)

const (
	DeleteCmdLiteral = "delete"
	DeleteCmdExample = `# Deprecate a subscription plan by policy ID
ap devportal sub-plan delete --policy-id plan_1

# Deprecate using a specific devportal
ap devportal sub-plan delete --policy-id plan_1 --display-name my-portal --platform eu`
)

var (
	deletePolicyID string
	deleteName     string
	deletePlatform string
	deleteInsecure bool
)

var deleteCmd = &cobra.Command{
	Use:   DeleteCmdLiteral,
	Short: "Deprecate a DevPortal subscription plan",
	Long: "Deprecates a subscription plan in the WSO2 API Platform DevPortal by its policy ID. Plans are not deleted: " +
		"a deprecated plan keeps its subscriptions, which keep working, but it can no longer be edited, subscribed to " +
		"or newly offered by an API. Deprecating a deprecated plan changes nothing, and there is no undo. Its name " +
		"stays taken: applying a plan with the same metadata.name again is refused (409 PLAN_DEPRECATED). An API " +
		"Portal from before plan deprecation deletes the plan instead; the command reads the plan back and says which happened.",
	Example: DeleteCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		if err := runDeleteCommand(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

func init() {
	utils.AddStringFlag(deleteCmd, utils.FlagPolicyId, &deletePolicyID, "", "Subscription plan policy ID")
	utils.AddStringFlag(deleteCmd, utils.FlagName, &deleteName, "", "DevPortal display name")
	utils.AddStringFlag(deleteCmd, utils.FlagPlatform, &deletePlatform, "", "Platform name")
	utils.AddBoolFlag(deleteCmd, utils.FlagInsecure, &deleteInsecure, false, "Skip TLS certificate verification")
	_ = deleteCmd.MarkFlagRequired(utils.FlagPolicyId)
}

func runDeleteCommand() error {
	policyID := strings.TrimSpace(deletePolicyID)
	if policyID == "" {
		return fmt.Errorf("policy ID is required")
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	devPortal, resolvedPlatform, err := internaldevportal.ResolveDevPortal(cfg, deleteName, deletePlatform)
	if err != nil {
		return err
	}

	client := internaldevportal.NewClientWithOptions(devPortal, deleteInsecure)
	path := internaldevportal.ResourcePath("subscription-plans/" + url.PathEscape(policyID))
	resp, err := client.Delete(path)
	if err != nil {
		return internaldevportal.WrapRequestError("delete subscription plan", err, deleteInsecure)
	}
	// The DevPortal returns 204 No Content.
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return utils.FormatHTTPError("delete subscription plan", resp, "DevPortal")
	}
	if err := internaldevportal.PrintJSONResponse(resp); err != nil {
		return err
	}

	switch planOutcome(client, path) {
	case planDeprecated:
		fmt.Printf("Subscription plan deprecated in devportal %s (platform: %s); its subscriptions keep working\n", devPortal.Name, resolvedPlatform)
		fmt.Println("Its name stays taken: to offer a changed plan, apply it under a new metadata.name.")
	case planDeleted:
		fmt.Printf("Subscription plan deleted from devportal %s (platform: %s)\n", devPortal.Name, resolvedPlatform)
	case planStillActive:
		fmt.Printf("Subscription plan delete accepted by devportal %s (platform: %s), but the plan still reads back as not deprecated\n", devPortal.Name, resolvedPlatform)
	default:
		// The line an API Portal that deletes plans always got, so scripts that look for it still find it.
		fmt.Printf("Subscription plan deleted from devportal %s (platform: %s); an API Portal that deprecates plans keeps it, deprecated\n", devPortal.Name, resolvedPlatform)
	}
	return nil
}

type deleteOutcome int

const (
	planOutcomeUnknown deleteOutcome = iota
	planDeprecated
	planDeleted
	planStillActive
)

// planOutcome reads the plan back to tell what the DELETE did: a current API Portal keeps the
// plan, deprecated, while one from before plan deprecation deleted it. A read that fails leaves
// it unknown; the DELETE itself has succeeded either way.
func planOutcome(client *internaldevportal.Client, path string) deleteOutcome {
	resp, err := client.Get(path)
	if err != nil {
		return planOutcomeUnknown
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return planDeleted
	}
	if resp.StatusCode != http.StatusOK {
		return planOutcomeUnknown
	}
	var plan struct {
		Deprecated bool `json:"deprecated"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&plan); err != nil {
		return planOutcomeUnknown
	}
	if !plan.Deprecated {
		return planStillActive
	}
	return planDeprecated
}
