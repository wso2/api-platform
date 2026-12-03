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

package apikey

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/config"
	internaldevportal "github.com/wso2/api-platform/cli/internal/devportal"
	"github.com/wso2/api-platform/cli/utils"
)

const (
	RevokeCmdLiteral = "revoke"
	RevokeCmdExample = `# Revoke an API key
ap devportal api-key revoke --api-id api_1 --api-key-id key_1

# Revoke using a specific devportal
ap devportal api-key revoke --api-id api_1 --api-key-id key_1 --display-name my-portal --platform eu`
)

var (
	revokeAPIID       string
	revokeAPIKeyID    string
	revokeDisplayName string
	revokePlatform    string
	revokeInsecure    bool
)

var revokeCmd = &cobra.Command{
	Use:   RevokeCmdLiteral,
	Short: "Revoke a DevPortal API key",
	Long: "Revokes an existing API key. Connected gateways immediately reject requests carrying the " +
		"revoked key.",
	Example: RevokeCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		if err := runRevokeCommand(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

func init() {
	utils.AddStringFlag(revokeCmd, utils.FlagAPIID, &revokeAPIID, "", "Developer Portal API ID")
	utils.AddStringFlag(revokeCmd, utils.FlagAPIKeyID, &revokeAPIKeyID, "", "API key ID")
	utils.AddStringFlag(revokeCmd, utils.FlagName, &revokeDisplayName, "", "DevPortal display name")
	utils.AddStringFlag(revokeCmd, utils.FlagPlatform, &revokePlatform, "", "Platform name")
	utils.AddBoolFlag(revokeCmd, utils.FlagInsecure, &revokeInsecure, false, "Skip TLS certificate verification")
	_ = revokeCmd.MarkFlagRequired(utils.FlagAPIID)
	_ = revokeCmd.MarkFlagRequired(utils.FlagAPIKeyID)
}

func runRevokeCommand() error {
	apiID := strings.TrimSpace(revokeAPIID)
	if apiID == "" {
		return fmt.Errorf("api ID is required")
	}
	apiKeyID := strings.TrimSpace(revokeAPIKeyID)
	if apiKeyID == "" {
		return fmt.Errorf("api key ID is required")
	}
	payload, err := keyIDPayload(apiKeyID)
	if err != nil {
		return err
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	devPortal, resolvedPlatform, err := internaldevportal.ResolveDevPortal(cfg, revokeDisplayName, revokePlatform)
	if err != nil {
		return err
	}

	client := internaldevportal.NewClientWithOptions(devPortal, revokeInsecure)
	resp, err := client.PostJSON(apiKeysPath(apiID, "revoke"), payload)
	if err != nil {
		return internaldevportal.WrapRequestError("revoke API key", err, revokeInsecure)
	}
	if !isHTTPSuccess(resp.StatusCode) {
		return utils.FormatHTTPError("revoke API key", resp, "DevPortal")
	}

	fmt.Printf("API key revoked using devportal %s (platform: %s)\n", devPortal.Name, resolvedPlatform)
	return internaldevportal.PrintJSONResponse(resp)
}
