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

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

type deniedCall struct{ method, route, user string }

func recordDenials(calls *[]deniedCall) AccessDeniedFunc {
	return func(r *http.Request, route string) {
		user, _ := GetActorIdentityFromRequest(r)
		*calls = append(*calls, deniedCall{r.Method, route, user})
	}
}

func serveScopeEnforcerAs(t *testing.T, onDenied AccessDeniedFunc, user, scope, method, path string) int {
	t.Helper()
	var reached bool
	mux := newTestMux(&reached)
	cfg := enabledConfig()
	cfg.Routes = mux
	cfg.SkipPaths = testSkipPaths
	cfg.OnAccessDenied = onDenied
	enforcer, err := ScopeEnforcer(newTestRegistry(t), cfg)
	if err != nil {
		t.Fatalf("ScopeEnforcer: %v", err)
	}
	req := httptest.NewRequest(method, path, nil)
	req = req.WithContext(context.WithValue(req.Context(), keyScope, scope))
	if user != "" {
		req = WithUserID(req, user)
	}
	rec := httptest.NewRecorder()
	enforcer(mux).ServeHTTP(rec, req)
	return rec.Code
}

func TestScopeEnforcerReportsEachDenial(t *testing.T) {
	for _, tc := range []struct {
		name, user, scope, method, path string
		wantStatus                      int
		want                            []deniedCall
	}{
		{"insufficient scopes", "alice", "ap:gateway:read", http.MethodDelete, "/api/v0.9/gateways/gw-1?force=true",
			http.StatusForbidden, []deniedCall{{http.MethodDelete, "/api/v0.9/gateways/{gatewayId}", "alice"}}},
		{"no scope requirement declared", "alice", "ap:secret:manage", http.MethodDelete, "/api/v0.9/secrets",
			http.StatusForbidden, []deniedCall{{http.MethodDelete, "/api/v0.9/secrets", "alice"}}},
		{"allowed request", "alice", "ap:gateway:manage", http.MethodDelete, "/api/v0.9/gateways/gw-1",
			http.StatusOK, nil},
		{"no authenticated user", "", "ap:gateway:read", http.MethodDelete, "/api/v0.9/gateways/gw-1",
			http.StatusForbidden, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []deniedCall
			if code := serveScopeEnforcerAs(t, recordDenials(&calls), tc.user, tc.scope, tc.method, tc.path); code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", code, tc.wantStatus)
			}
			if len(calls) != len(tc.want) || (len(calls) == 1 && calls[0] != tc.want[0]) {
				t.Fatalf("denials = %+v, want %+v", calls, tc.want)
			}
		})
	}
}

func TestScopeEnforcerWithoutADenialCallback(t *testing.T) {
	if code := serveScopeEnforcerAs(t, nil, "alice", "ap:gateway:read", http.MethodDelete, "/api/v0.9/gateways/gw-1"); code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", code)
	}
}
