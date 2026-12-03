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

package restapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/config"
	internaldevportal "github.com/wso2/api-platform/cli/internal/devportal"
	"github.com/wso2/api-platform/cli/utils"
)

const (
	ListCmdLiteral = "list"
	ListCmdExample = `# List all APIs in an organization using the active devportal
ap devportal rest-api list

# List all APIs using a specific devportal
ap devportal rest-api list --display-name my-portal --platform eu

# List APIs from a specific view (defaults to "default")
ap devportal rest-api list --view internal`
)

var (
	listName     string
	listPlatform string
	listView     string
	listInsecure bool
)

const defaultView = "default"

// listPageSize is the largest page the API Portal returns.
const listPageSize = 100

type apiListRow struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Type    string `json:"type"`
	Status  string `json:"status"`
}

// apiListPage is the API Portal's paginated list response.
type apiListPage struct {
	Count      int          `json:"count"`
	List       []apiListRow `json:"list"`
	Pagination struct {
		Total int `json:"total"`
	} `json:"pagination"`
}

var listCmd = &cobra.Command{
	Use:     ListCmdLiteral,
	Short:   "List all APIs in a DevPortal organization",
	Long:    "Retrieves all API artifacts for a given DevPortal organization.",
	Example: ListCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		if err := runListCommand(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

func init() {
	utils.AddStringFlag(listCmd, utils.FlagName, &listName, "", "DevPortal display name")
	utils.AddStringFlag(listCmd, utils.FlagPlatform, &listPlatform, "", "Platform name")
	utils.AddStringFlag(listCmd, utils.FlagView, &listView, defaultView, "View to list APIs from")
	listCmd.Flags().BoolVar(&listInsecure, "insecure", false, "Skip TLS certificate verification")
}

func runListCommand() error {
	cfg, err := config.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	devPortal, _, err := internaldevportal.ResolveDevPortal(cfg, listName, listPlatform)
	if err != nil {
		return err
	}

	view := strings.TrimSpace(listView)
	if view == "" {
		view = defaultView
	}

	client := internaldevportal.NewClientWithOptions(devPortal, listInsecure)
	apiRows, err := fetchAllAPIs(client, view)
	if err != nil {
		return err
	}
	printAPIList(apiRows)
	return nil
}

// fetchAllAPIs pages through GET /apis until every API in the view is read.
func fetchAllAPIs(client *internaldevportal.Client, view string) ([]apiListRow, error) {
	rows := []apiListRow{}
	for offset := 0; ; {
		query := url.Values{}
		query.Set("view", view)
		query.Set("limit", strconv.Itoa(listPageSize))
		query.Set("offset", strconv.Itoa(offset))
		resp, err := client.Get(internaldevportal.ResourcePath("apis?" + query.Encode()))
		if err != nil {
			return nil, internaldevportal.WrapRequestError("list api artifacts", err, listInsecure)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, utils.FormatHTTPError("list api artifacts", resp, "DevPortal")
		}
		page, err := decodeAPIListPage(resp)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page.List...)
		offset += len(page.List)
		if len(page.List) == 0 || offset >= page.Pagination.Total {
			return rows, nil
		}
	}
}

func decodeAPIListPage(resp *http.Response) (*apiListPage, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	var page apiListPage
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, fmt.Errorf("failed to parse API list response: %w", err)
	}
	return &page, nil
}

func printAPIList(apiRows []apiListRow) {
	if len(apiRows) == 0 {
		fmt.Println("No APIs found in the organization.")
		return
	}

	headers := []string{"ID", "NAME", "VERSION", "TYPE", "STATUS"}
	rows := make([][]string, 0, len(apiRows))
	for _, api := range apiRows {
		rows = append(rows, []string{api.ID, api.Name, api.Version, api.Type, api.Status})
	}
	utils.PrintTable(headers, rows)
}
