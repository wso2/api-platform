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

package constants

import "testing"

// The policy engine sets this header and the router's dynamic forward proxy reads it, so its
// name must agree with the policy engine's
// (gateway-runtime/policy-engine/internal/constants). Each module pins the same literal, so
// renaming one side fails a test.
func TestTargetUpstreamHostHeader_WireName(t *testing.T) {
	if TargetUpstreamHostHeader != "x-target-upstream-host" {
		t.Fatalf("TargetUpstreamHostHeader = %q; the other module still uses x-target-upstream-host", TargetUpstreamHostHeader)
	}
}
