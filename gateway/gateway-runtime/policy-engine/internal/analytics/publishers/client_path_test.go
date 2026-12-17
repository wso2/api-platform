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

func publishedOperation(t *testing.T, props map[string]interface{}) map[string]any {
	t.Helper()
	l, err := NewLog(bothFlowsConfig(), nil)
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

// operation.path is the path the client sent, even though the access log reports the
// path after a rewrite.
func TestTrafficLog_OperationPathIsClientPath(t *testing.T) {
	op := publishedOperation(t, map[string]interface{}{dto.PropKeyClientPath: "/orders/v1/items"})

	assert.Equal(t, "/orders/v1/items", op["path"])
	assert.NotContains(t, op, "clientPath", "there is no separate client path field")
}

// A request the policy engine never saw has no captured client path; operation.path
// keeps reporting what the access log has, as before.
func TestTrafficLog_OperationPathFallsBackWhenClientPathNotCaptured(t *testing.T) {
	op := publishedOperation(t, nil)

	assert.Equal(t, "/orders/v1/products", op["path"])
	assert.NotContains(t, op, "clientPath")
}

func TestTrafficLog_OperationPathFallsBackWhenClientPathEmpty(t *testing.T) {
	op := publishedOperation(t, map[string]interface{}{dto.PropKeyClientPath: ""})

	assert.Equal(t, "/orders/v1/products", op["path"], "an empty capture must not blank the path")
}

func TestTrafficLog_OperationPathFallsBackWhenClientPathIsNotAString(t *testing.T) {
	op := publishedOperation(t, map[string]interface{}{dto.PropKeyClientPath: 123})

	assert.Equal(t, "/orders/v1/products", op["path"])
}
