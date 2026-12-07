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

package soapapi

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
	ListCmdExample = `# List all SOAP APIs
ap gateway soap-api list`
)

var listCmd = &cobra.Command{
	Use:     ListCmdLiteral,
	Short:   "List all SOAP APIs on the gateway",
	Long:    "Retrieves and displays all SOAP APIs deployed on the currently active gateway.",
	Example: ListCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		if err := runListCommand(cmd); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

// APIListItem is a list-view projection of a SoapAPI. The management API list
// response returns each item as a full k8s-shaped resource body — we flatten
// the fields we care about out of `metadata`, `spec` and `status` here.
type APIListItem struct {
	// Full resource body as returned by the server. Kept for display/debugging.
	Metadata map[string]interface{} `json:"metadata"`
	Spec     map[string]interface{} `json:"spec"`
	Status   map[string]interface{} `json:"status"`
}

// ID returns the server-assigned id (status.id) falling back to metadata.name.
func (i APIListItem) ID() string {
	if v, ok := i.Status["id"].(string); ok && v != "" {
		return v
	}
	if v, ok := i.Metadata["name"].(string); ok {
		return v
	}
	return ""
}

// DisplayName returns spec.displayName.
func (i APIListItem) DisplayName() string {
	if v, ok := i.Spec["displayName"].(string); ok {
		return v
	}
	return ""
}

// Version returns spec.version.
func (i APIListItem) Version() string {
	if v, ok := i.Spec["version"].(string); ok {
		return v
	}
	return ""
}

// Context returns spec.context.
func (i APIListItem) Context() string {
	if v, ok := i.Spec["context"].(string); ok {
		return v
	}
	return ""
}

// State returns status.state (the declarative desired state).
func (i APIListItem) State() string {
	if v, ok := i.Status["state"].(string); ok {
		return v
	}
	return ""
}

// CreatedAt returns status.createdAt as a string.
func (i APIListItem) CreatedAt() string {
	if v, ok := i.Status["createdAt"].(string); ok {
		return v
	}
	return ""
}

// APIListResponse represents the response from GET /soap-apis
type APIListResponse struct {
	Status   string        `json:"status"`
	Count    int           `json:"count"`
	SoapAPIs []APIListItem `json:"soapApis"`
}

func init() {
	gateway.AddSelectionFlags(listCmd)
}

func runListCommand(cmd *cobra.Command) error {
	// Create a client for the active gateway
	client, err := gateway.NewClientFromCommand(cmd)
	if err != nil {
		return err
	}

	// Call the /soap-apis endpoint
	resp, err := client.Get(utils.GatewaySoapAPIsPath)
	if err != nil {
		return fmt.Errorf("failed to call %s endpoint: %w", utils.GatewaySoapAPIsPath, err)
	}
	defer resp.Body.Close()

	// Read the response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}

	// A gateway that serves SOAP APIs answers the collection with 200 and an empty list,
	// never 404; a 404 means the gateway has no /soap-apis endpoint at all, i.e. it is a
	// release without SOAP API support.
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("the gateway does not support SOAP APIs (GET %s returned 404); upgrade it to a release that includes them", utils.GatewaySoapAPIsPath)
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to list SOAP APIs (status %d): %s", resp.StatusCode, string(body))
	}

	// Parse the response
	var listResp APIListResponse
	if err := json.Unmarshal(body, &listResp); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	// Display the APIs as a table when present
	if listResp.Count == 0 {
		fmt.Println("No SOAP APIs found on the gateway.")
		return nil
	}

	headers := []string{"ID", "DISPLAY_NAME", "VERSION", "CONTEXT", "STATE", "CREATED_AT"}
	rows := make([][]string, 0, len(listResp.SoapAPIs))
	for _, api := range listResp.SoapAPIs {
		rows = append(rows, []string{api.ID(), api.DisplayName(), api.Version(), api.Context(), api.State(), api.CreatedAt()})
	}
	utils.PrintTable(headers, rows)

	return nil
}
