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

package subscriptionplan

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/gateway"
	"github.com/wso2/api-platform/cli/utils"
)

const (
	ListCmdLiteral = "list"
	ListCmdExample = `# List all subscription plans
ap gateway subscription-plan list`
)

var listCmd = &cobra.Command{
	Use:     ListCmdLiteral,
	Short:   "List all subscription plans on the gateway",
	Long:    "Retrieves and displays all subscription plans available on the currently active gateway.",
	Example: ListCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		if err := runListCommand(cmd); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	},
}

// SubscriptionPlan is a list-view projection of a subscription plan.
type SubscriptionPlan struct {
	ID                 string          `json:"id"`
	PlanName           string          `json:"planName"`
	BillingPlan        string          `json:"billingPlan"`
	ThrottleLimitCount int             `json:"throttleLimitCount"`
	ThrottleLimitUnit  string          `json:"throttleLimitUnit"`
	Conditions         []PlanCondition `json:"conditions"`
	Status             string          `json:"status"`
	CreatedAt          string          `json:"createdAt"`
}

// PlanCondition is one condition of a plan. Params stay raw: a custom condition's params are
// key-value pairs of its own, which the list does not show.
type PlanCondition struct {
	ID     string          `json:"id"`
	Type   string          `json:"type"`
	Params json.RawMessage `json:"params"`
}

// conditionLimits is the params shape of a built-in condition.
type conditionLimits struct {
	Limits []struct {
		Count      json.Number `json:"count"`
		TimeAmount json.Number `json:"timeAmount"`
		TimeUnit   string      `json:"timeUnit"`
	} `json:"limits"`
	TokenType string `json:"tokenType"`
	OnExceed  string `json:"onExceed"`
}

// throttleLimit is the THROTTLE_LIMIT column: the plan's legacy request limit, as before.
func throttleLimit(p SubscriptionPlan) string {
	if p.ThrottleLimitCount > 0 || p.ThrottleLimitUnit != "" {
		return fmt.Sprintf("%d/%s", p.ThrottleLimitCount, p.ThrottleLimitUnit)
	}
	return ""
}

// planConditions summarises a plan's conditions for the CONDITIONS column, e.g.
// "requests 1000/hour; tool-calls 50/day (allow); quota (custom)", where (allow) marks a limit
// that lets requests over it through. It is empty for a plan without
// conditions, and for every plan on a gateway controller from before plan conditions.
func planConditions(p SubscriptionPlan) string {
	parts := make([]string, 0, len(p.Conditions))
	for _, c := range p.Conditions {
		name := c.ID
		if name == "" {
			name = c.Type
		}
		if c.Type == "custom" {
			parts = append(parts, name+" (custom)")
			continue
		}
		var params conditionLimits
		if err := json.Unmarshal(c.Params, &params); err != nil || len(params.Limits) == 0 {
			parts = append(parts, name)
			continue
		}
		if params.TokenType != "" {
			name += " (" + strings.ToLower(params.TokenType) + ")"
		}
		windows := make([]string, 0, len(params.Limits))
		for _, l := range params.Limits {
			unit := strings.ToLower(l.TimeUnit)
			if amount := l.TimeAmount.String(); amount != "" && amount != "1" {
				unit = amount + " " + unit + "s"
			}
			windows = append(windows, l.Count.String()+"/"+unit)
		}
		part := name + " " + strings.Join(windows, ", ")
		if params.OnExceed == "allow" {
			// A soft limit: requests over it are let through, not rejected.
			part += " (allow)"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

// SubscriptionPlanListResponse represents the response from GET /subscription-plans.
type SubscriptionPlanListResponse struct {
	SubscriptionPlans []SubscriptionPlan `json:"subscriptionPlans"`
	Count             int                `json:"count"`
}

func init() {
	gateway.AddSelectionFlags(listCmd)
}

func runListCommand(cmd *cobra.Command) error {
	client, err := gateway.NewClientFromCommand(cmd)
	if err != nil {
		return err
	}

	resp, err := client.Get(utils.GatewaySubscriptionPlansPath)
	if err != nil {
		return fmt.Errorf("failed to call %s endpoint: %w", utils.GatewaySubscriptionPlansPath, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode == http.StatusNotFound {
		fmt.Println("No subscription plans found on the gateway.")
		return nil
	}

	var listResp SubscriptionPlanListResponse
	if err := json.Unmarshal(body, &listResp); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	if len(listResp.SubscriptionPlans) == 0 {
		fmt.Println("No subscription plans found on the gateway.")
		return nil
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("failed to list subscription plans: received status code %d: %s", resp.StatusCode, string(body))
	}

	// CONDITIONS is added last, so scripts that read the earlier columns by position keep working.
	headers := []string{"ID", "PLAN_NAME", "BILLING_PLAN", "THROTTLE_LIMIT", "STATUS", "CREATED_AT", "CONDITIONS"}
	rows := make([][]string, 0, len(listResp.SubscriptionPlans))
	for _, p := range listResp.SubscriptionPlans {
		rows = append(rows, []string{p.ID, p.PlanName, p.BillingPlan, throttleLimit(p), p.Status, p.CreatedAt, planConditions(p)})
	}
	utils.PrintTable(headers, rows)

	return nil
}
