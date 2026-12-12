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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package registry

import (
	"fmt"
	"testing"
)

// A chain rebuild reports a dropped parameter once, and the tracking set stays bounded.
func TestFirstDropOnceAndBounded(t *testing.T) {
	if !firstDrop("r|p|x") || firstDrop("r|p|x") {
		t.Fatal("a drop must be reported exactly once")
	}
	for i := 0; i < maxDroppedParamsTracked+10; i++ {
		firstDrop(fmt.Sprintf("r%d|p|x", i))
	}
	droppedParams.Lock()
	n := len(droppedParams.seen)
	droppedParams.Unlock()
	if n > maxDroppedParamsTracked {
		t.Fatalf("tracking set grew to %d", n)
	}
}
