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
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/gateway"
	"github.com/wso2/api-platform/cli/utils"
)

const (
	SubscriptionPlanCmdLiteral = "subscription-plan"
	SubscriptionPlanCmdExample = `# List all subscription plans
ap gateway subscription-plan list

# Create a subscription plan from a CR file
ap gateway subscription-plan create --file subscription-plan.yaml`
)

// SubscriptionPlanCmd represents the gateway subscription-plan command group.
// It surfaces the Subscription Plan operations of the gateway management API.
var SubscriptionPlanCmd = &cobra.Command{
	Use:     SubscriptionPlanCmdLiteral,
	Short:   "Manage subscription plans on the gateway",
	Long:    "This command allows you to manage subscription plans on the WSO2 API Platform Gateway.",
	Example: SubscriptionPlanCmdExample,
	Run: func(cmd *cobra.Command, args []string) {
		cmd.Help()
	},
}

func init() {
	SubscriptionPlanCmd.AddCommand(createCmd)
	SubscriptionPlanCmd.AddCommand(listCmd)
	SubscriptionPlanCmd.AddCommand(getCmd)
	SubscriptionPlanCmd.AddCommand(updateCmd)
	SubscriptionPlanCmd.AddCommand(deleteCmd)
}

// readPlanResponse reads a successful plan response, so it can be checked before it is printed.
func readPlanResponse(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	return body, nil
}

// printPlanResponse prints a plan response as indented JSON, or as it came if it is not JSON.
func printPlanResponse(body []byte) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return
	}
	var out bytes.Buffer
	if err := json.Indent(&out, trimmed, "", "  "); err == nil {
		fmt.Println(out.String())
		return
	}
	fmt.Println(string(trimmed))
}

// conditionsIgnored reports whether a gateway answered a request that set conditions with a
// plan that has no conditions field. A gateway controller from before plan conditions does
// that: it reads only the throttle limit fields and drops conditions without an error, while
// a current one always returns the field, [] for a plan without conditions.
func conditionsIgnored(body []byte) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return false
	}
	_, ok := fields["conditions"]
	return !ok
}

// checkConditionsAlone refuses conditions together with the throttle limit fields or
// stopOnQuotaReach, as the gateway does, with a message that says why.
func checkConditionsAlone(payload map[string]interface{}) error {
	if _, ok := payload["conditions"]; !ok {
		return nil
	}
	for _, field := range []string{"throttleLimitCount", "throttleLimitUnit", "stopOnQuotaReach"} {
		if _, set := payload[field]; set {
			return fmt.Errorf("send conditions or %s, not both: a plan with conditions sets its request limit "+
				"and what happens when it is reached (onExceed) in its request-count condition", field)
		}
	}
	return nil
}

// sendsConditions reports whether a payload sets conditions. [] (no conditions) is the same as
// what a gateway controller without plan conditions keeps, so it is not checked. Any other
// non-null value counts, a list or not: a current gateway refuses a value that isn't a list, and
// one from before plan conditions would ignore it and report success.
func sendsConditions(payload map[string]interface{}) bool {
	value, ok := payload["conditions"]
	if !ok || value == nil {
		return false
	}
	if list, isList := value.([]interface{}); isList {
		return len(list) > 0
	}
	return true
}

type conditionsSupport int

const (
	conditionsSupportUnknown conditionsSupport = iota
	conditionsSupported
	conditionsUnsupported
)

// supportsConditions asks the gateway, with a GET of a plan or of the plan list, whether it
// knows plan conditions: a current gateway controller returns a conditions field on every plan,
// one from before plan conditions never does. An empty list, or a read that fails, can't tell.
func supportsConditions(client *gateway.Client, path string) conditionsSupport {
	resp, err := client.Get(path)
	if err != nil {
		return conditionsSupportUnknown
	}
	body, err := readPlanResponse(resp)
	if err != nil || resp.StatusCode != http.StatusOK {
		return conditionsSupportUnknown
	}
	var list struct {
		SubscriptionPlans []json.RawMessage `json:"subscriptionPlans"`
	}
	if json.Unmarshal(body, &list) == nil && list.SubscriptionPlans != nil {
		if len(list.SubscriptionPlans) == 0 {
			return conditionsSupportUnknown
		}
		body = list.SubscriptionPlans[0]
	}
	var plan map[string]json.RawMessage
	if json.Unmarshal(body, &plan) != nil || plan["id"] == nil {
		return conditionsSupportUnknown
	}
	if conditionsIgnored(body) {
		return conditionsUnsupported
	}
	return conditionsSupported
}

func errUnsupportedBeforeSending() error {
	return fmt.Errorf("this gateway controller does not support plan conditions, so nothing was sent. Upgrade the "+
		"gateway controller, or set the request limit with throttleLimitCount and throttleLimitUnit (--%s and --%s on update)",
		utils.FlagThrottleLimitCount, utils.FlagThrottleLimitUnit)
}

// removeCreatedPlan deletes a plan this create made without its conditions, and says so.
func removeCreatedPlan(client *gateway.Client, body []byte) error {
	var plan struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &plan)
	cause := "this gateway controller does not support plan conditions: it created the plan without them"
	if plan.ID == "" {
		return fmt.Errorf("%s, and the plan's id was not returned, so it was not removed. Delete it with "+
			"`ap gateway subscription-plan delete`, and upgrade the gateway controller to use conditions", cause)
	}
	resp, err := client.Delete(fmt.Sprintf(utils.GatewaySubscriptionPlanByIDPath, url.PathEscape(plan.ID)))
	if err == nil {
		resp.Body.Close()
	}
	if err != nil || resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		printPlanResponse(body)
		return fmt.Errorf("%s, and removing it again failed, so plan %q exists without its conditions. Delete it with "+
			"`ap gateway subscription-plan delete --id %s`, or set its request limit with --%s and --%s on update",
			cause, plan.ID, plan.ID, utils.FlagThrottleLimitCount, utils.FlagThrottleLimitUnit)
	}
	return fmt.Errorf("%s, so the plan was removed again and nothing was created. Upgrade the gateway controller, "+
		"or set the request limit with throttleLimitCount and throttleLimitUnit", cause)
}

func errUpdateConditionsIgnored() error {
	return fmt.Errorf("the plan was updated, but this gateway controller does not support plan conditions, so its "+
		"conditions are unchanged. Upgrade the gateway controller, or set the request limit with --%s and --%s",
		utils.FlagThrottleLimitCount, utils.FlagThrottleLimitUnit)
}
