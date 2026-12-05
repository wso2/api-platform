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

package tracing

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

type tokenState int

const (
	tokenUnknown tokenState = iota
	tokenMissing
	tokenValid
	tokenExpired
)

// WorkloadToken holds the newest workload token, in memory only, and sends it as
// gRPC per-RPC credentials on every span export.
type WorkloadToken struct {
	mu        sync.Mutex
	token     string
	expiresAt time.Time
	logged    tokenState
	now       func() time.Time
}

// NewWorkloadToken returns credentials that send no header until Set is called.
func NewWorkloadToken() *WorkloadToken {
	return &WorkloadToken{now: time.Now}
}

// Set replaces the token with a newer one.
func (w *WorkloadToken) Set(token string, expiresAt time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.token, w.expiresAt = token, expiresAt
}

// Clear drops the token.
func (w *WorkloadToken) Clear() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.token, w.expiresAt = "", time.Time{}
}

// GetRequestMetadata returns the bearer header, or none without an unexpired token; it logs once per change of state.
func (w *WorkloadToken) GetRequestMetadata(ctx context.Context, _ ...string) (map[string]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	state := tokenValid
	switch {
	case w.token == "":
		state = tokenMissing
	case !w.now().Before(w.expiresAt):
		state = tokenExpired
	}
	if state != w.logged {
		w.logged = state
		switch state {
		case tokenValid:
			slog.InfoContext(ctx, "Exporting spans with the workload token", "expires_at", w.expiresAt)
		case tokenMissing:
			slog.WarnContext(ctx, "Exporting spans without a workload token: none received from gateway-controller")
		case tokenExpired:
			slog.WarnContext(ctx, "Exporting spans without a workload token: the newest one expired", "expired_at", w.expiresAt)
		}
	}
	if state != tokenValid {
		return map[string]string{}, nil
	}
	return map[string]string{"authorization": "Bearer " + w.token}, nil
}

// RequireTransportSecurity is false so the token also goes over a plaintext
// connection to a collector on a private network.
func (w *WorkloadToken) RequireTransportSecurity() bool {
	return false
}

// String never reveals the token.
func (w *WorkloadToken) String() string {
	return "tracing.WorkloadToken{token: [REDACTED]}"
}
