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

package policyengine

import (
	"strings"
	"testing"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"

	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/types"
)

func TestExternalRef(t *testing.T) {
	local := map[string]interface{}{"$ref": "#/$defs/p", "$defs": map[string]interface{}{"p": map[string]interface{}{}}}
	if got := externalRef(local, 0); got != "" {
		t.Errorf("local ref reported: %q", got)
	}
	nested := map[string]interface{}{"allOf": []interface{}{map[string]interface{}{"$ref": "common.yaml#/params"}}}
	if got := externalRef(nested, 0); got != "common.yaml#/params" {
		t.Errorf("got %q", got)
	}
	if got := externalRef(nil, 0); got != "" {
		t.Errorf("nil schema: %q", got)
	}
}

// A parameter schema whose names can't all be read fails the build, naming the policy,
// instead of generating a short list that would drop declared parameters at runtime.
func TestGeneratePluginRegistryRefusesUnreadableSchema(t *testing.T) {
	scoped := map[string]interface{}{"allOf": []interface{}{map[string]interface{}{
		"$id":   "https://schemas.example/branch.json",
		"$defs": map[string]interface{}{"p": map[string]interface{}{"properties": map[string]interface{}{"quota": map[string]interface{}{}}}},
		"$ref":  "#/$defs/p",
	}}}
	for _, runtime := range []string{"go", "python"} {
		policies := []*types.DiscoveredPolicy{{
			Name: "quota-guard", Version: "v1.0.0", Runtime: runtime,
			GoModulePath: "example.com/quota-guard",
			Definition:   &policy.PolicyDefinition{Name: "quota-guard", Version: "v1.0.0", Parameters: scoped},
		}}
		_, err := GeneratePluginRegistry(policies, "/src")
		if err == nil || !strings.Contains(err.Error(), "quota-guard v1.0.0: parameters:") || !strings.Contains(err.Error(), "$id") {
			t.Errorf("%s: want an error naming the policy and the schema, got %v", runtime, err)
		}
	}
}
