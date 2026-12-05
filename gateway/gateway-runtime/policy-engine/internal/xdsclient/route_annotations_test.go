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

package xdsclient

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
)

func TestRouteConfigUpdate_ParsesAnnotations(t *testing.T) {
	h, k := newRouteHandler(t, resolver.DefaultRegistry())

	err := h.HandleRouteConfigUpdate(context.Background(), []*anypb.Any{
		routeConfigResource(t, map[string]interface{}{
			"route_key": "GET|/pets|example.com",
			"metadata": map[string]interface{}{
				"project_id": "proj-1",
				"annotations": map[string]interface{}{
					"agent-manager/agent-uid": "a-1",
					"not-a-string":            float64(7),
				},
			},
		}),
		routeConfigResource(t, map[string]interface{}{
			"route_key": "GET|/plain|example.com",
			"metadata":  map[string]interface{}{"project_id": "proj-1"},
		}),
	}, "v1")
	require.NoError(t, err)

	rc := k.GetRouteConfig("GET|/pets|example.com")
	require.NotNil(t, rc)
	assert.Equal(t, "proj-1", rc.Metadata.ProjectID)
	assert.Equal(t, map[string]string{"agent-manager/agent-uid": "a-1"}, rc.Metadata.Annotations)

	plain := k.GetRouteConfig("GET|/plain|example.com")
	require.NotNil(t, plain)
	assert.Nil(t, plain.Metadata.Annotations)
}
