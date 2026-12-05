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

// Package workload holds the controller's Agent Manager workload token, kept in memory only.
package workload

import (
	"sync"
	"time"
)

// TokenProvider holds the current workload token and tells subscribers when it changes.
type TokenProvider struct {
	mu        sync.RWMutex
	token     string
	expiresAt time.Time
	subs      []chan struct{}
}

// NewTokenProvider returns a provider with no token.
func NewTokenProvider() *TokenProvider {
	return &TokenProvider{}
}

// Current returns the token and its expiry, or an empty token once it expired or was cleared.
func (p *TokenProvider) Current() (string, time.Time) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.token == "" || !time.Now().Before(p.expiresAt) {
		return "", time.Time{}
	}
	return p.token, p.expiresAt
}

// Subscribe returns a channel that receives a signal after each change; signals coalesce.
func (p *TokenProvider) Subscribe() <-chan struct{} {
	ch := make(chan struct{}, 1)
	p.mu.Lock()
	p.subs = append(p.subs, ch)
	p.mu.Unlock()
	return ch
}

// Set replaces the token and notifies subscribers.
func (p *TokenProvider) Set(token string, expiresAt time.Time) {
	p.mu.Lock()
	p.token, p.expiresAt = token, expiresAt
	p.notifyLocked()
	p.mu.Unlock()
}

// Clear drops the token and notifies subscribers if there was one.
func (p *TokenProvider) Clear() {
	p.mu.Lock()
	if p.token != "" {
		p.token, p.expiresAt = "", time.Time{}
		p.notifyLocked()
	}
	p.mu.Unlock()
}

func (p *TokenProvider) notifyLocked() {
	for _, ch := range p.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// String never reveals the token.
func (p *TokenProvider) String() string {
	return "workload.TokenProvider{token: [REDACTED]}"
}
