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

package cloudconsole

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/cucumber/godog"
	"github.com/stretchr/testify/require"
)

func scopedToken(t *testing.T, scope string) string {
	t.Helper()
	return jwtFor(t, map[string]any{"alg": "RS256", "typ": "JWT"}, map[string]any{"scope": scope, "exp": 4102444800})
}

func TestRestrictedCallerScopesAreChecked(t *testing.T) {
	require.NoError(t, checkCallerScopes(callerReadOnly, scopedToken(t, "openid profile ap:rest_api:read")))
	require.ErrorContains(t, checkCallerScopes(callerReadOnly, scopedToken(t, "openid profile")), "does not hold ap:rest_api:read")
	require.ErrorContains(t, checkCallerScopes(callerReadOnly, scopedToken(t, "ap:rest_api:read ap:rest_api:update")),
		"holds ap:rest_api:update, so it is not read-only")
	require.ErrorContains(t, checkCallerScopes(callerReadOnly, scopedToken(t, "ap:rest_api:read ap:rest_api:manage")), "manage")
	require.NoError(t, checkCallerScopes(callerNoScope, scopedToken(t, "openid profile email")))
	require.ErrorContains(t, checkCallerScopes(callerNoScope, scopedToken(t, "openid ap:project:read")), "holds ap:project:read")
	require.ErrorContains(t, checkCallerScopes(callerNoScope, "not-a-jwt"), "not a readable JWT")
}

func TestRestrictedCallerIsSkippedWithoutItsToken(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	t.Setenv(cloudConsoleReadOnlyTokenEnv, "")
	t.Setenv(cloudConsoleReadOnlyTokenFileEnv, "")
	require.ErrorIs(t, steps.holdCallerToken(ctx, callerReadOnly), godog.ErrSkip)
	called := false
	err := steps.asCaller(ctx, callerReadOnly, func(context.Context) error { called = true; return nil })
	require.ErrorIs(t, err, godog.ErrSkip)
	require.False(t, called, "no request is sent without the caller's token")
}

// The caller's token is sent by the one step that names the caller; the console token is back for
// every step and cleanup after it, even when the step fails.
func TestRestrictedCallerTokenLastsOneStep(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	t.Setenv(cloudConsoleAccessTokenFileEnv, "")
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	reader := scopedToken(t, "openid ap:rest_api:read")
	file := filepath.Join(t.TempDir(), "reader")
	require.NoError(t, os.WriteFile(file, []byte(reader+"\n"), 0o600))
	t.Setenv(cloudConsoleReadOnlyTokenFileEnv, file)

	var during string
	require.NoError(t, steps.asCaller(ctx, callerReadOnly, func(ctx context.Context) error {
		var err error
		during, err = bearerToken(ctx)
		return err
	}))
	require.Equal(t, reader, during, "the step sends the caller's token, read from its file")
	after, err := bearerToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "console-token", after)

	require.Error(t, steps.asCaller(ctx, callerReadOnly, func(context.Context) error { return os.ErrNotExist }))
	after, err = bearerToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "console-token", after, "a failed step does not leave the caller's token behind")

	t.Setenv(cloudConsoleReadOnlyTokenFileEnv, "")
	t.Setenv(cloudConsoleReadOnlyTokenEnv, scopedToken(t, "openid ap:rest_api:read ap:rest_api:create"))
	require.ErrorContains(t, steps.asCaller(ctx, callerReadOnly, func(context.Context) error { return nil }), "not read-only")
}

func TestRestrictedCallerRequestCarriesItsToken(t *testing.T) {
	var seen []string
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusForbidden)
	})
	t.Setenv(cloudConsoleAccessTokenFileEnv, "")
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	reader := scopedToken(t, "openid ap:rest_api:read")
	t.Setenv(cloudConsoleReadOnlyTokenFileEnv, "")
	t.Setenv(cloudConsoleReadOnlyTokenEnv, reader)
	local.Set(keyAPIID, "syn-api-1")

	require.NoError(t, steps.asCaller(ctx, callerReadOnly, func(ctx context.Context) error {
		return steps.sendAuthenticatedRequest(ctx, http.MethodDelete, "/rest-apis/syn-api-1")
	}))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusForbidden))
	require.NoError(t, steps.sendAuthenticatedRequest(ctx, http.MethodGet, "/rest-apis"))
	require.Len(t, seen, 2)
	require.Contains(t, seen[0], "DELETE")
	require.Contains(t, seen[0], "Bearer "+reader, "the caller's request carries the caller's token")
	require.Contains(t, seen[1], "Bearer console-token", "the next request carries the console token again")
}
