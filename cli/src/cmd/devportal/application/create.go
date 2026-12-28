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

package application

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
	CreateCmdLiteral = "create"
	CreateCmdExample = `# Create an application
ap devportal application create --name "Weather App"

# Create an application with a description
ap devportal application create --name "Weather App" --description "Calls the Weather APIs"

# Create using a specific devportal
ap devportal application create --name "Weather App" --display-name my-portal --platform eu`
)

var (
	createAppName     string
	createType        string
	createDescription string
	createName        string
	createPlatform    string
	createInsecure    bool
)

// applicationRequest is the ApplicationRequest payload defined in
// docs/devportal-openapi-spec-v1.yaml.
// applicationRequest is the API Portal's application body; description is required there.
type applicationRequest struct {
	DisplayName string `json:"displayName"`
	Description string `json:"description"`
}

var createCmd = &cobra.Command{
	Use:     CreateCmdLiteral,
	Short:   "Create a DevPortal application",
	Long:    "Creates an application in the selected DevPortal. Only --name is required.",
	Example: CreateCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		if err := runCreateCommand(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

func init() {
	utils.AddStringFlag(createCmd, utils.FlagPropertyName, &createAppName, "", "Application name")
	utils.AddStringFlag(createCmd, utils.FlagType, &createType, "", "Unused; the API Portal has no application type")
	utils.AddStringFlag(createCmd, utils.FlagDescription, &createDescription, "", "Application description (optional)")
	utils.AddStringFlag(createCmd, utils.FlagName, &createName, "", "DevPortal display name")
	utils.AddStringFlag(createCmd, utils.FlagPlatform, &createPlatform, "", "Platform name")
	utils.AddBoolFlag(createCmd, utils.FlagInsecure, &createInsecure, false, "Skip TLS certificate verification")
	_ = createCmd.MarkFlagRequired(utils.FlagPropertyName)
	_ = createCmd.Flags().MarkDeprecated(utils.FlagType, "the API Portal has no application type; the flag is ignored")
}

func runCreateCommand() error {
	payload, err := buildApplicationPayload(createAppName, createDescription)
	if err != nil {
		return err
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	devPortal, resolvedPlatform, err := internaldevportal.ResolveDevPortal(cfg, createName, createPlatform)
	if err != nil {
		return err
	}

	client := internaldevportal.NewClientWithOptions(devPortal, createInsecure)
	path := internaldevportal.ResourcePath("applications")
	resp, err := client.PostJSON(path, payload)
	if err != nil {
		return internaldevportal.WrapRequestError("create application", err, createInsecure)
	}
	if resp.StatusCode != http.StatusCreated {
		return utils.FormatHTTPError("create application", resp, "DevPortal")
	}

	fmt.Printf("Application created using devportal %s (platform: %s)\n", devPortal.Name, resolvedPlatform)
	return internaldevportal.PrintJSONResponse(resp)
}

// buildApplicationPayload builds the API Portal application body from the name
// (sent as displayName) and description.
func buildApplicationPayload(name, description string) ([]byte, error) {
	request := applicationRequest{
		DisplayName: strings.TrimSpace(name),
		Description: strings.TrimSpace(description),
	}
	if request.DisplayName == "" {
		return nil, fmt.Errorf("application name is required")
	}

	data, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("failed to build application payload: %w", err)
	}
	return data, nil
}
