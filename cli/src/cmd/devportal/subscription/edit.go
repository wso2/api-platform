/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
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

package subscription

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
	EditCmdLiteral = "edit"
	EditCmdExample = `# Update a platform subscription status
ap devportal subscription edit --sub-id sub_1 --status ACTIVE

# Rename a subscription
ap devportal subscription edit --sub-id sub_1 --subscription-name "Mobile app (production)"

# Remove a subscription's name
ap devportal subscription edit --sub-id sub_1 --clear-subscription-name

# Update using a specific devportal
ap devportal subscription edit --sub-id sub_1 --status ACTIVE --display-name my-portal --platform eu`
)

var (
	editSubscription string
	editStatus       string
	editSubName      string
	editClearSubName bool
	editName         string
	editPlatform     string
	editInsecure     bool
)

var editCmd = &cobra.Command{
	Use:     EditCmdLiteral,
	Short:   "Update a DevPortal platform subscription",
	Long:    "Updates a platform subscription's status, its name, or both in the selected DevPortal.",
	Example: EditCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		editNameGiven = cmd.Flags().Changed(utils.FlagSubscriptionName)
		if err := runEditCommand(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

func init() {
	utils.AddStringFlag(editCmd, utils.FlagSubID, &editSubscription, "", "Subscription ID")
	utils.AddStringFlag(editCmd, utils.FlagStatus, &editStatus, "", "Subscription status (ACTIVE or INACTIVE)")
	utils.AddStringFlag(editCmd, utils.FlagSubscriptionName, &editSubName, "", "New name for the subscription")
	utils.AddBoolFlag(editCmd, utils.FlagClearSubscriptionName, &editClearSubName, false, "Remove the subscription's name")
	utils.AddStringFlag(editCmd, utils.FlagName, &editName, "", "DevPortal display name")
	utils.AddStringFlag(editCmd, utils.FlagPlatform, &editPlatform, "", "Platform name")
	editCmd.Flags().BoolVar(&editInsecure, utils.FlagInsecure, false, "Skip TLS certificate verification")
	_ = editCmd.MarkFlagRequired(utils.FlagSubID)
}

func runEditCommand() error {
	subscriptionID := strings.TrimSpace(editSubscription)
	if subscriptionID == "" {
		return fmt.Errorf("subscription ID is required")
	}

	payload, err := buildEditPayload()
	if err != nil {
		return err
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	devPortal, resolvedPlatform, err := internaldevportal.ResolveDevPortal(cfg, editName, editPlatform)
	if err != nil {
		return err
	}

	client := internaldevportal.NewClientWithOptions(devPortal, editInsecure)
	path := internaldevportal.ResourcePath("subscriptions/" + url.PathEscape(subscriptionID))
	resp, err := client.PutJSON(path, payload)
	if err != nil {
		return internaldevportal.WrapRequestError("update platform subscription", err, editInsecure)
	}

	if resp.StatusCode != http.StatusOK {
		return utils.FormatHTTPError("update platform subscription", resp, "DevPortal")
	}
	fmt.Printf("Platform subscription updated using devportal %s (platform: %s)\n", devPortal.Name, resolvedPlatform)
	return internaldevportal.PrintJSONResponse(resp)
}

// editNameGiven is whether --subscription-name was given on edit, even as an empty string.
var editNameGiven bool

func buildEditPayload() ([]byte, error) {
	status := strings.TrimSpace(editStatus)
	name, err := subscriptionNameArg(editSubName, editNameGiven)
	if err != nil {
		return nil, fmt.Errorf("%w; to remove the name, use --%s", err, utils.FlagClearSubscriptionName)
	}

	if name != "" && editClearSubName {
		return nil, fmt.Errorf("--%s and --%s cannot be used together", utils.FlagSubscriptionName, utils.FlagClearSubscriptionName)
	}
	if status == "" && name == "" && !editClearSubName {
		return nil, fmt.Errorf("provide --%s, --%s or --%s", utils.FlagStatus, utils.FlagSubscriptionName, utils.FlagClearSubscriptionName)
	}

	payload := map[string]any{}
	if status != "" {
		payload["status"] = status
	}
	if name != "" {
		payload["name"] = name
	} else if editClearSubName {
		payload["name"] = nil
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to build subscription payload: %w", err)
	}

	return data, nil
}
