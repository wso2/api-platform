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

package workload

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func notified(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestTokenProvider_CurrentAndExpiry(t *testing.T) {
	p := NewTokenProvider()
	token, exp := p.Current()
	assert.Empty(t, token)
	assert.True(t, exp.IsZero())

	expiresAt := time.Now().Add(time.Minute)
	p.Set("tok-1", expiresAt)
	token, exp = p.Current()
	assert.Equal(t, "tok-1", token)
	assert.Equal(t, expiresAt, exp)

	p.Set("tok-2", time.Now().Add(-time.Second))
	token, _ = p.Current()
	assert.Empty(t, token, "an expired token is not handed out")
}

func TestTokenProvider_NotifiesSubscribers(t *testing.T) {
	p := NewTokenProvider()
	a, b := p.Subscribe(), p.Subscribe()

	p.Set("tok-1", time.Now().Add(time.Minute))
	p.Set("tok-2", time.Now().Add(time.Minute))
	assert.True(t, notified(a))
	assert.False(t, notified(a), "signals coalesce")
	assert.True(t, notified(b))

	p.Clear()
	assert.True(t, notified(a))
	token, _ := p.Current()
	assert.Empty(t, token)

	p.Clear()
	assert.False(t, notified(a), "clearing an empty provider is not a change")
}

func TestTokenProvider_NeverPrintsToken(t *testing.T) {
	p := NewTokenProvider()
	p.Set("secret-token", time.Now().Add(time.Minute))
	assert.NotContains(t, fmt.Sprintf("%v %+v %s", p, p, p), "secret-token")
}
