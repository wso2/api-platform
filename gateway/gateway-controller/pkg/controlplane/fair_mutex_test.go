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
package controlplane

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFairMutex_ExcludesAndIsReusable(t *testing.T) {
	var m fairMutex
	var counter, inside int
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				m.Lock()
				inside++
				require.Equal(t, 1, inside, "two goroutines inside the lock")
				counter++
				inside--
				m.Unlock()
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, 5000, counter)
}

// A goroutine that releases and asks again must not overtake one that was already waiting.
func TestFairMutex_HandsOverInArrivalOrder(t *testing.T) {
	var m fairMutex
	m.Lock()
	var order []int
	var omu sync.Mutex
	var wg sync.WaitGroup
	for i := 1; i <= 3; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			m.Lock()
			omu.Lock()
			order = append(order, id)
			omu.Unlock()
			m.Unlock()
		}(i)
		// Start the next one only once this one is in the queue: a sleep would not order them.
		require.Eventually(t, func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			return len(m.waiters) == i
		}, 10*time.Second, time.Millisecond, "waiter %d never queued", i)
	}
	m.Unlock()
	// The releasing goroutine asks again at once: it must queue behind the three waiters.
	m.Lock()
	omu.Lock()
	assert.Equal(t, []int{1, 2, 3}, order, "the waiters went first")
	omu.Unlock()
	m.Unlock()
	wg.Wait()
}

func TestFairMutex_UnlockWithoutLockPanics(t *testing.T) {
	var m fairMutex
	assert.Panics(t, m.Unlock)
}
