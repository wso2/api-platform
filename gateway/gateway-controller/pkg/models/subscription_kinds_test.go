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

package models

import (
	"reflect"
	"testing"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
)

func TestTakesSubscriptions(t *testing.T) {
	for kind, want := range map[string]bool{
		KindRestApi: true, KindMcp: true, KindAgent: true, KindGraphQLApi: false, KindLlmProxy: false, KindLlmProvider: false, "": false,
	} {
		if got := TakesSubscriptions(kind); got != want {
			t.Errorf("TakesSubscriptions(%q) = %v, want %v", kind, got, want)
		}
	}
}

func TestSubscriptionPlanNames(t *testing.T) {
	plans := &[]string{"Gold", "Silver"}
	rest := api.RestAPI{Spec: api.APIConfigData{SubscriptionPlans: plans}}
	mcp := api.MCPProxyConfiguration{Spec: api.MCPProxyConfigData{SubscriptionPlans: plans}}
	agent := api.AgentConfiguration{Spec: api.AgentConfigData{SubscriptionPlans: plans}}
	var nilMCP *api.MCPProxyConfiguration
	var nilAgent *api.AgentConfiguration
	var nilREST *api.RestAPI

	for name, tc := range map[string]struct {
		cfg  *StoredConfig
		want []string
	}{
		"rest value":          {&StoredConfig{Kind: KindRestApi, Configuration: rest}, []string{"Gold", "Silver"}},
		"rest pointer":        {&StoredConfig{Kind: KindRestApi, Configuration: &rest}, []string{"Gold", "Silver"}},
		"rest nil pointer":    {&StoredConfig{Kind: KindRestApi, Configuration: nilREST}, nil},
		"mcp value":           {&StoredConfig{Kind: KindMcp, SourceConfiguration: mcp}, []string{"Gold", "Silver"}},
		"mcp pointer":         {&StoredConfig{Kind: KindMcp, SourceConfiguration: &mcp}, []string{"Gold", "Silver"}},
		"mcp nil pointer":     {&StoredConfig{Kind: KindMcp, SourceConfiguration: nilMCP}, nil},
		"mcp without plans":   {&StoredConfig{Kind: KindMcp, SourceConfiguration: api.MCPProxyConfiguration{}}, nil},
		"agent value":         {&StoredConfig{Kind: KindAgent, Configuration: agent}, []string{"Gold", "Silver"}},
		"agent pointer":       {&StoredConfig{Kind: KindAgent, Configuration: &agent}, []string{"Gold", "Silver"}},
		"agent nil pointer":   {&StoredConfig{Kind: KindAgent, Configuration: nilAgent}, nil},
		"agent without plans": {&StoredConfig{Kind: KindAgent, Configuration: api.AgentConfiguration{}}, nil},
		"other kind":          {&StoredConfig{Kind: KindLlmProxy, Configuration: rest}, nil},
		"nil config":          {nil, nil},
	} {
		if got := SubscriptionPlanNames(tc.cfg); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: SubscriptionPlanNames = %v, want %v", name, got, tc.want)
		}
	}
}
