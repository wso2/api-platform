/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

package counters

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestWithJitter_AddsUpToAQuarter(t *testing.T) {
	for _, d := range []time.Duration{time.Second, 2 * time.Second, 30 * time.Second} {
		varied := false
		for range 200 {
			got := withJitter(d)
			assert.GreaterOrEqual(t, got, d, "never shorter than the backoff")
			assert.Less(t, got, d+d/4, "less than a quarter more")
			varied = varied || got != d
		}
		assert.True(t, varied, "the wait is spread, not constant")
	}
}

func TestWithJitter_LeavesATinyWaitAlone(t *testing.T) {
	assert.Equal(t, time.Duration(0), withJitter(0))
	assert.Equal(t, 3*time.Nanosecond, withJitter(3*time.Nanosecond), "a quarter of it is zero")
}
