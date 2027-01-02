/*
 * Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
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

package admin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/kernel"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	"github.com/wso2/api-platform/sdk/core/policyengine"
)

const marker = "s3cret"

// dumpHandlerWithCredentials returns the handler of an engine that has a credential in every
// field that can hold one, and the live objects behind them.
func dumpHandlerWithCredentials(t *testing.T) (*ConfigDumpHandler, *registry.PolicyChain, *kernel.RouteConfig) {
	t.Helper()
	condition := `request.headers["x-key"] == "` + marker + `"`
	chain := &registry.PolicyChain{PolicySpecs: []policy.PolicySpec{{
		Name: "set-headers", Version: "v1.0.0", Enabled: true,
		ExecutionCondition: &condition,
		Parameters: policy.PolicyParameters{Raw: map[string]interface{}{
			"headers": []interface{}{map[string]interface{}{"name": "authorization", "value": marker}},
		}},
	}}}
	route := prepareRoute(t, "orders-route", &kernel.RouteConfig{Metadata: kernel.RouteMetadata{
		APIName:                "Orders",
		UpstreamDefinitionURLs: map[string]string{"blue": "https://user:" + marker + "@blue.example.com/v1"},
		DefaultUpstream:        &policyengine.UpstreamInfo{ClusterName: "orders", URL: "https://example.com/v1?key=" + marker},
	}})
	k := kernel.NewKernel()
	k.ApplyWholeRoutesAndSensitiveValues(map[string]*registry.PolicyChain{"orders-route": chain}, []string{"from-a-secret"})
	k.ApplyWholeRouteConfigs(map[string]*kernel.RouteConfig{"orders-route": route})

	store := policy.GetLazyResourceStoreInstance()
	require.NoError(t, store.StoreResource(&policy.LazyResource{
		ID: "debug-dump-test", ResourceType: "DebugDumpTest",
		Resource: map[string]interface{}{"expression": marker},
	}))
	t.Cleanup(func() { _ = store.RemoveResourceByIDAndType("debug-dump-test", "DebugDumpTest") })

	return NewConfigDumpHandler(k, &registry.PolicyRegistry{}, nil), chain, route
}

func TestConfigDumpHandler_JSONMasksValues(t *testing.T) {
	handler, chain, route := dumpHandlerWithCredentials(t)

	masked, err := handler.JSON(false)
	require.NoError(t, err)
	assert.NotContains(t, string(masked), marker)
	for _, readable := range []string{"set-headers", "headers", "orders-route", "Orders", "https://blue.example.com/v1", "https://example.com/v1", "debug-dump-test"} {
		assert.Contains(t, string(masked), readable, "what is configured stays readable")
	}

	// The engine shares these with the dump: masking them in place would change live traffic.
	spec := chain.PolicySpecs[0]
	assert.Contains(t, *spec.ExecutionCondition, marker)
	assert.Equal(t, marker, spec.Parameters.Raw["headers"].([]interface{})[0].(map[string]interface{})["value"])
	assert.Contains(t, route.Metadata.UpstreamDefinitionURLs["blue"], marker)
	assert.Contains(t, route.Metadata.DefaultUpstream.URL, marker)
	resource, err := policy.GetLazyResourceStoreInstance().GetResourceByIDAndType("debug-dump-test", "DebugDumpTest")
	require.NoError(t, err)
	assert.Equal(t, marker, resource.Resource["expression"])

	shown, err := handler.JSON(true)
	require.NoError(t, err)
	assert.Contains(t, string(shown), marker, "showValues shows them")
}

func TestConfigDumpHandler_JSONAlwaysRedactsSecrets(t *testing.T) {
	handler, chain, _ := dumpHandlerWithCredentials(t)
	chain.PolicySpecs[0].Parameters.Raw["token"] = "from-a-secret"

	for _, showValues := range []bool{false, true} {
		dump, err := handler.JSON(showValues)
		require.NoError(t, err)
		assert.NotContains(t, string(dump), "from-a-secret")
	}
}
