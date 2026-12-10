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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
)

// operation.clientPath is for the stdout traffic log only. The other publishers
// (OTel, Moesif, ...) must produce byte-identical output whether or not the event
// carries the client-path property, so enabling the fix changes nothing they send.

func TestOTel_IgnoresClientPathProperty(t *testing.T) {
	o := &OTel{cfg: testOTelConfig("http://collector/v1/logs")}

	without := restEvent()
	with := restEvent()
	with.Properties[dto.PropKeyClientPath] = "/orders/v1/items"

	a, err := json.Marshal(o.buildRecord(without).Attributes)
	require.NoError(t, err)
	b, err := json.Marshal(o.buildRecord(with).Attributes)
	require.NoError(t, err)

	assert.JSONEq(t, string(a), string(b), "client path must not become an OTel attribute")
	assert.NotContains(t, string(b), "/orders/v1/items")
}

func TestMoesif_IgnoresClientPathProperty(t *testing.T) {
	m1 := createTestMoesifWithoutAPI()
	m1.Publish(createBaseEvent())

	withProp := createBaseEvent()
	withProp.Properties[dto.PropKeyClientPath] = "/orders/v1/items"
	m2 := createTestMoesifWithoutAPI()
	m2.Publish(withProp)

	require.Len(t, m1.events, 1)
	require.Len(t, m2.events, 1)
	a, err := json.Marshal(m1.events[0].Metadata)
	require.NoError(t, err)
	b, err := json.Marshal(m2.events[0].Metadata)
	require.NoError(t, err)

	assert.JSONEq(t, string(a), string(b), "client path must not reach Moesif metadata")
	assert.NotContains(t, string(b), "/orders/v1/items")
}

// An event with the property but no operation must not panic or invent an operation.
func TestTrafficLog_ClientPathWithoutOperationIsHarmless(t *testing.T) {
	cfg := bothFlowsConfig()
	l, err := NewLog(cfg)
	require.NoError(t, err)

	event := createBaseEvent()
	event.Operation = nil
	event.Properties[dto.PropKeyClientPath] = "/orders/v1/items"

	assert.NotPanics(t, func() {
		tl := l.toTrafficLogEvent(event, l.resolveGlobalDirective(event))
		assert.Nil(t, tl.Operation)
	})
}
