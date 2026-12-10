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

package controlplane

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// The budget system policy is internal: the manifest filter is what keeps it from being
// published to the control plane as a policy an author can attach.
func TestPushGatewayManifestOnConnect_FiltersBudgetSystemPolicy(t *testing.T) {
	var capturedBody []byte
	client := newManifestTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
		capturedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	})
	client.policyDefinitions = map[string]models.PolicyDefinition{
		constants.AI_COST_SYSTEM_POLICY_NAME: makePolicyDef(constants.AI_COST_SYSTEM_POLICY_NAME, "v1.0.0", "wso2"),
		"rate-limit":                         makePolicyDef("rate-limit", "v1.0.0", "wso2"),
	}

	client.pushGatewayManifestOnConnect(testGatewayID)

	var payload manifestPayload
	if err := json.Unmarshal(capturedBody, &payload); err != nil {
		t.Fatalf("failed to unmarshal request body: %v", err)
	}
	if len(payload.Policies) != 1 || payload.Policies[0].Name != "rate-limit" {
		t.Errorf("only the user-attachable policy should be published, got %+v", payload.Policies)
	}
}
