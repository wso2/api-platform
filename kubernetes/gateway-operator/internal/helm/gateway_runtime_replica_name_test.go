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

package helm

import "testing"

// The controller names a stale replica by GATEWAY_REPLICA_NAME, so it must be the pod name.
func TestGatewayRuntimeSendsThePodNameAsReplicaName(t *testing.T) {
	deployment := renderGatewayRuntimeDeployment(t, routerOverrides{})
	spec := deployment["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})
	container := spec["containers"].([]interface{})[0].(map[string]interface{})
	for _, e := range container["env"].([]interface{}) {
		env := e.(map[string]interface{})
		if env["name"] != "GATEWAY_REPLICA_NAME" {
			continue
		}
		valueFrom, _ := env["valueFrom"].(map[string]interface{})
		fieldRef, _ := valueFrom["fieldRef"].(map[string]interface{})
		if fieldRef["fieldPath"] != "metadata.name" {
			t.Fatalf("GATEWAY_REPLICA_NAME comes from %v, want the pod name", env)
		}
		return
	}
	t.Fatal("GATEWAY_REPLICA_NAME is not set on the gateway-runtime container")
}
