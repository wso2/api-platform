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

package publishers

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
)

func publishedOperation(t *testing.T, excludeFields []string, props map[string]interface{}) map[string]any {
	t.Helper()
	cfg := bothFlowsConfig()
	cfg.ExcludeFields = excludeFields
	l, err := NewLog(cfg)
	require.NoError(t, err)
	var buf bytes.Buffer
	useWriterSink(l, &buf)

	event := createBaseEvent()
	event.Operation.APIResourceTemplate = "/orders/v1/products" // path after a rewrite
	for k, v := range props {
		event.Properties[k] = v
	}
	l.Publish(event)

	var line map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(buf.String())), &line))
	op, _ := line["operation"].(map[string]any)
	return op
}

func TestTrafficLog_OperationClientPath(t *testing.T) {
	op := publishedOperation(t, nil, map[string]interface{}{dto.PropKeyClientPath: "/orders/v1/items"})

	assert.Equal(t, "/orders/v1/items", op["clientPath"])
	assert.Equal(t, "/orders/v1/products", op["path"], "path keeps its existing meaning")
}

func TestTrafficLog_OperationClientPathOmittedWhenAbsent(t *testing.T) {
	op := publishedOperation(t, nil, nil)

	assert.NotContains(t, op, "clientPath")
	assert.Equal(t, "/orders/v1/products", op["path"])
}

func TestTrafficLog_OperationClientPathCanBeExcluded(t *testing.T) {
	op := publishedOperation(t, []string{"operation.clientPath"},
		map[string]interface{}{dto.PropKeyClientPath: "/orders/v1/items"})

	assert.NotContains(t, op, "clientPath")
	assert.Contains(t, op, "path")
}
