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

package policyxds

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// Carried annotations travel as one map beside project_id in every route's metadata.
func TestRouteConfigCarriesAnnotations(t *testing.T) {
	rdc := restRDC()
	rdc.Metadata.Annotations = map[string]string{
		"agent-manager/agent-uid":   "a-1",
		"agent-manager/project-uid": "p-1",
	}

	resources, err := testTranslator().TranslateRuntimeConfigs([]*models.RuntimeDeployConfig{rdc})
	require.NoError(t, err)
	require.Len(t, resources[RouteConfigTypeURL], 2)

	for routeKey, res := range resources[RouteConfigTypeURL] {
		metadata, ok := decodeRouteConfig(t, res)["metadata"].(map[string]interface{})
		require.True(t, ok, "route %q must carry metadata", routeKey)
		assert.Equal(t, "proj-1", metadata["project_id"])
		assert.Equal(t, map[string]interface{}{
			"agent-manager/agent-uid":   "a-1",
			"agent-manager/project-uid": "p-1",
		}, metadata["annotations"], "route %q", routeKey)
	}
}

// With nothing carried the field is absent, so the resource is what it was before.
func TestRouteConfigOmitsEmptyAnnotations(t *testing.T) {
	for name, annotations := range map[string]map[string]string{"nil": nil, "empty": {}} {
		rdc := restRDC()
		rdc.Metadata.Annotations = annotations

		resources, err := testTranslator().TranslateRuntimeConfigs([]*models.RuntimeDeployConfig{rdc})
		require.NoError(t, err)

		for routeKey, res := range resources[RouteConfigTypeURL] {
			metadata, ok := decodeRouteConfig(t, res)["metadata"].(map[string]interface{})
			require.True(t, ok)
			_, present := metadata["annotations"]
			assert.False(t, present, "%s: route %q must omit annotations", name, routeKey)
		}
	}
}
