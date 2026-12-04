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

package cloudconsole

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func decodePlan(t *testing.T, raw string) map[string]any {
	t.Helper()
	var plan map[string]any
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	return plan
}

func TestPlanLimitsProblem(t *testing.T) {
	cases := []struct {
		name, plan, want string
	}{
		{"windows match, custom condition ignored",
			`{"conditions":[{"type":"custom","params":{"a":1}},{"type":"request-count","params":{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"},{"count":5000,"timeUnit":"DAY"}]}}],
			  "limits":[{"limitCount":100,"timeAmount":1,"timeUnit":"MINUTE"},{"limitCount":5000,"timeAmount":1,"timeUnit":"DAY"}]}`, ""},
		{"unlimited plan", `{"conditions":[],"limits":[]}`, ""},
		{"no request-count condition and no limits", `{"conditions":[{"type":"token-count","params":{"limits":[{"count":9,"timeUnit":"HOUR"}]}}]}`, ""},
		{"missing conditions", `{"limits":[]}`, "no conditions array"},
		{"null conditions", `{"conditions":null,"limits":[]}`, "no conditions array"},
		{"limits without a request-count condition",
			`{"conditions":[],"limits":[{"limitCount":10,"timeAmount":1,"timeUnit":"MINUTE"}]}`, "limits are [10/1/MINUTE]"},
		{"different count",
			`{"conditions":[{"type":"request-count","params":{"limits":[{"count":20,"timeAmount":1,"timeUnit":"MINUTE"}]}}],
			  "limits":[{"limitCount":10,"timeAmount":1,"timeUnit":"MINUTE"}]}`, "the request-count windows are [20/1/MINUTE]"},
		{"different order",
			`{"conditions":[{"type":"request-count","params":{"limits":[{"count":1,"timeUnit":"MINUTE"},{"count":2,"timeUnit":"DAY"}]}}],
			  "limits":[{"limitCount":2,"timeUnit":"DAY"},{"limitCount":1,"timeUnit":"MINUTE"}]}`, "limits are [2/1/DAY,1/1/MINUTE]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := planLimitsProblem(decodePlan(t, tc.plan))
			if tc.want == "" && got != "" {
				t.Fatalf("got %q, want no problem", got)
			}
			if tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want it to contain %q", got, tc.want)
			}
		})
	}
}

func TestPlanBodyWith(t *testing.T) {
	ctx := context.Background()
	body, err := planBodyWith(ctx, "syn-plan-1", valuesTable(t,
		[]string{"description", "Requests and regions"},
		[]string{"conditions", `[{"type":"request-count","params":{"limits":[{"count":5,"timeUnit":"MINUTE"}]}}]`},
	))
	if err != nil {
		t.Fatal(err)
	}
	if body["id"] != "syn-plan-1" || body["status"] != "ACTIVE" || body["displayName"] != publicationTitle+"syn-plan-1" {
		t.Fatalf("unexpected identity fields: %v", body)
	}
	if body["description"] != "Requests and regions" {
		t.Fatalf("description = %v", body["description"])
	}
	if conditions, ok := body["conditions"].([]any); !ok || len(conditions) != 1 {
		t.Fatalf("conditions = %v", body["conditions"])
	}
	if _, present := body["limits"]; present {
		t.Fatalf("limits sent though the table left them out: %v", body)
	}

	if _, err := planBodyWith(ctx, "syn-plan-1", valuesTable(t, []string{"status", "INACTIVE"})); err == nil {
		t.Fatal("a table setting status was accepted")
	}
	if _, err := planBodyWith(ctx, "syn-plan-1", valuesTable(t, []string{"limits", `{"count":1}`})); err == nil {
		t.Fatal("limits that are not an array were accepted")
	}
}
