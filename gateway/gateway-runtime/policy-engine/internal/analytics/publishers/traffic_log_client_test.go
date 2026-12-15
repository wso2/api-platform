/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package publishers

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToTrafficLogEvent_ClientPeerIP(t *testing.T) {
	e := createBaseEvent()
	e.UserIP = "203.0.113.9" // from a caller-set X-Forwarded-For
	e.DownstreamPeerIP = "198.51.100.4"
	_, line := auditLine(t, e)
	assert.Equal(t, map[string]interface{}{
		"ip": "203.0.113.9", "peerIp": "198.51.100.4", "userAgent": "test-agent",
	}, obj(t, line["client"]))
}

func TestToTrafficLogEvent_ClientPeerIPOmittedWhenUnreported(t *testing.T) {
	_, line := auditLine(t, createBaseEvent())
	assert.NotContains(t, obj(t, line["client"]), "peerIp")
}

func TestToTrafficLogEvent_ClientBlockFromPeerIPAlone(t *testing.T) {
	e := createBaseEvent()
	e.UserIP, e.UserAgentHeader, e.DownstreamPeerIP = "", "", "198.51.100.4"
	_, line := auditLine(t, e)
	assert.Equal(t, map[string]interface{}{"peerIp": "198.51.100.4"}, obj(t, line["client"]))
}

// The peer address is a traffic-log field only: the shared event never serializes it.
func TestDownstreamPeerIPNotSerializedOnTheEvent(t *testing.T) {
	e := createBaseEvent()
	e.DownstreamPeerIP = "198.51.100.4"
	data, err := json.Marshal(e)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "198.51.100.4")
}
