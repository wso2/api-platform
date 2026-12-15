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

package openbao

import (
	"context"
	"net/http/httptest"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

// appRoleKV builds a resolver that logs in with AppRole against f and runs on
// a test clock. Advance the clock by setting *clock.
func appRoleKV(t *testing.T, f *fakeKV) (*KV, *appRoleAuth, *time.Time, string) {
	t.Helper()
	f.put("a", map[string]any{"value": "sk"})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	secretFile := writeFile(t, "secret-id", "sid\n")
	kv := newTestKV(t, srv, Config{AppRole: &AppRoleAuthConfig{RoleID: "gw-role", SecretIDFile: secretFile}})
	auth := kv.auth.(*appRoleAuth)
	clock := time.Now()
	auth.now = func() time.Time { return clock }
	return kv, auth, &clock, secretFile
}

func get(t *testing.T, kv *KV) (string, error) {
	t.Helper()
	return kv.Get(context.Background(), ref("a", "value", ""))
}

func TestAppRole_LogsInOnceAndCachesToken(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, _, _, _ := appRoleKV(t, f)

	for i := 0; i < 3; i++ {
		got, err := get(t, kv)
		require.NoError(t, err)
		assert.Equal(t, "sk", got)
	}
	assert.Equal(t, int32(1), f.logins.Load())
	assert.Equal(t, 1, f.countRequests("/v1/auth/approle/login"))
	assert.Equal(t, "approle", kv.auth.method())
	assert.Equal(t, DefaultAppRoleMountPath, kv.auth.(*appRoleAuth).cfg.MountPath)
}

func TestAppRole_RenewsBeforeTheLeaseEnds(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, _, clock, _ := appRoleKV(t, f)
	start := *clock

	_, err := get(t, kv)
	require.NoError(t, err)

	*clock = start.Add(79 * time.Second)
	_, err = get(t, kv)
	require.NoError(t, err)
	assert.Equal(t, int32(0), f.renewals.Load(), "no renewal before 80% of the lease")

	*clock = start.Add(81 * time.Second)
	_, err = get(t, kv)
	require.NoError(t, err)
	assert.Equal(t, int32(1), f.renewals.Load())
	assert.Equal(t, int32(1), f.logins.Load(), "a renewal replaces the login")

	// The renewal restarted the lease, so the next refresh is 80s later.
	*clock = start.Add(160 * time.Second)
	_, err = get(t, kv)
	require.NoError(t, err)
	assert.Equal(t, int32(1), f.renewals.Load())
}

func TestAppRole_LogsInAgainNearMaxTTL(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, _, clock, _ := appRoleKV(t, f)
	start := *clock
	_, err := get(t, kv)
	require.NoError(t, err)

	// The token is capped by its max TTL: renewal grants 10s of a 100s lease.
	f.set(func(f *fakeKV) { f.renewLease = 10 })
	*clock = start.Add(81 * time.Second)
	_, err = get(t, kv)
	require.NoError(t, err)
	assert.Equal(t, int32(1), f.renewals.Load())
	assert.Equal(t, int32(2), f.logins.Load(), "a short renewal is replaced by a new login")
}

func TestAppRole_RereadsSecretIDOnLogin(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, auth, _, secretFile := appRoleKV(t, f)
	_, err := get(t, kv)
	require.NoError(t, err)

	// Rotate the secret ID on the server and on disk, and revoke the token.
	f.set(func(f *fakeKV) { f.secretID = "sid-2"; f.token = "ar-token-2" })
	require.NoError(t, os.WriteFile(secretFile, []byte("sid-2"), 0o600))

	got, err := get(t, kv)
	require.NoError(t, err, "a revoked token logs in again with the new secret ID")
	assert.Equal(t, "sk", got)
	assert.Equal(t, int32(2), f.logins.Load())
	assert.Equal(t, "ar-token-2", auth.cached)
}

func TestAppRole_LoginSendsRoleAndSecretID(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, _, _, _ := appRoleKV(t, f)
	_, err := get(t, kv)
	require.NoError(t, err)

	f.mu.Lock()
	defer f.mu.Unlock()
	login := f.requests[0]
	assert.Equal(t, "/v1/auth/approle/login", login.URL.Path)
	assert.Empty(t, login.Header.Get("X-Vault-Token"), "login carries no token")
}

func TestAppRole_KeepsValidTokenWhenRefreshFails(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, _, clock, _ := appRoleKV(t, f)
	start := *clock
	_, err := get(t, kv)
	require.NoError(t, err)

	f.renewDown.Store(true)
	f.loginDown.Store(true)
	*clock = start.Add(81 * time.Second)
	got, err := get(t, kv)
	require.NoError(t, err, "a still-valid token keeps serving while renewal and login are down")
	assert.Equal(t, "sk", got)
	assert.Equal(t, int32(1), f.renewals.Load())
	assert.Equal(t, int32(2), f.logins.Load())

	// The refresh is not retried on every read.
	*clock = start.Add(85 * time.Second)
	_, err = get(t, kv)
	require.NoError(t, err)
	assert.Equal(t, int32(2), f.logins.Load(), "no retry inside the backoff")

	*clock = start.Add(92 * time.Second)
	_, err = get(t, kv)
	require.NoError(t, err)
	assert.Equal(t, int32(3), f.logins.Load(), "retried after the backoff")

	// Once the lease has ended there is no valid token to fall back to.
	*clock = start.Add(101 * time.Second)
	_, err = get(t, kv)
	assert.ErrorIs(t, err, vault.ErrUnavailable)

	f.renewDown.Store(false)
	f.loginDown.Store(false)
	_, err = get(t, kv)
	require.NoError(t, err, "login recovers")
}

func TestAppRole_PolicyDenialDoesNotLogIn(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, _, _, _ := appRoleKV(t, f)
	f.set(func(f *fakeKV) { f.denied["a"] = true })

	for i := 0; i < 3; i++ {
		_, err := get(t, kv)
		require.ErrorIs(t, err, vault.ErrAccessDenied)
	}
	assert.Equal(t, int32(1), f.logins.Load(), "a denied read with a valid token costs no login")
	assert.Equal(t, int32(3), f.lookups.Load())
}

// A login the server rejects is a configuration error: it is reported as
// vault.ErrAuthRejected and not as an outage, so callers do not retry it.
func TestAppRole_RejectedLoginIsAuthRejected(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, _, _, secretFile := appRoleKV(t, f)
	require.NoError(t, os.WriteFile(secretFile, []byte("wrong"), 0o600))

	_, err := get(t, kv)
	require.ErrorIs(t, err, vault.ErrAuthRejected)
	require.ErrorIs(t, err, vault.ErrAccessDenied)
	assert.NotErrorIs(t, err, vault.ErrUnavailable, "rejected credentials are not retried as an outage")
	assert.Contains(t, err.Error(), "HTTP 400")
	assert.NotContains(t, err.Error(), "wrong", "the secret ID is never put into errors")
}

func TestAppRole_LoginFailureIsUnavailable(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, _, _, secretFile := appRoleKV(t, f)

	f.loginDown.Store(true)
	_, err := get(t, kv)
	require.ErrorIs(t, err, vault.ErrUnavailable, "a login the server could not serve may pass")
	assert.NotErrorIs(t, err, vault.ErrAuthRejected)
	f.loginDown.Store(false)

	require.NoError(t, os.Remove(secretFile))
	_, err = get(t, kv)
	require.ErrorIs(t, err, vault.ErrUnavailable, "a missing secret ID file may be written later")
	assert.Contains(t, err.Error(), "secret_id_file")
}

func TestKubernetes_RejectedLoginIsAuthRejected(t *testing.T) {
	f := newFakeKV("k8s-token")
	f.put("a", map[string]any{"value": "sk"})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{Kubernetes: &KubernetesAuthConfig{Role: "typo", JWTFile: writeFile(t, "jwt", "sa-jwt")}})

	_, err := get(t, kv)
	require.ErrorIs(t, err, vault.ErrAuthRejected)
	assert.NotErrorIs(t, err, vault.ErrUnavailable)
}

func TestLoginStatusError(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404} {
		assert.ErrorIs(t, loginStatusError("approle", status), vault.ErrAuthRejected, "HTTP %d", status)
	}
	for _, status := range []int{429, 500, 503} {
		assert.NotErrorIs(t, loginStatusError("approle", status), vault.ErrAuthRejected, "HTTP %d", status)
	}
}

func TestAppRole_LoginWaitHonorsDeadline(t *testing.T) {
	f := newFakeKV("ar-token")
	_, auth, _, _ := appRoleKV(t, f)

	auth.lock <- struct{}{} // another caller is mid-login
	defer func() { <-auth.lock }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := auth.token(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestAppRole_StalledRefreshLeavesTimeForTheRead(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, _, clock, _ := appRoleKV(t, f)
	start := *clock
	_, err := get(t, kv)
	require.NoError(t, err)

	f.renewDown.Store(true)
	f.stallLogin.Store(true)
	*clock = start.Add(81 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	got, err := kv.Get(ctx, ref("a", "value", ""))
	require.NoError(t, err, "a stalled refresh must not use up the deadline of the read")
	assert.Equal(t, "sk", got)
}

func TestAppRole_ShortRenewalMovesTheLeaseEnd(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, auth, clock, _ := appRoleKV(t, f)
	start := *clock
	_, err := get(t, kv)
	require.NoError(t, err)

	// Renewal grants 40s, under half the 100s login lease, and login is down.
	f.set(func(f *fakeKV) { f.renewLease = 40 })
	f.loginDown.Store(true)
	*clock = start.Add(81 * time.Second)
	_, err = get(t, kv)
	require.NoError(t, err)
	assert.Equal(t, start.Add(121*time.Second), auth.expiresAt, "the renewed lease sets the fallback expiry")

	// Past the login lease but inside the renewed one, the token still serves.
	*clock = start.Add(115 * time.Second)
	got, err := get(t, kv)
	require.NoError(t, err)
	assert.Equal(t, "sk", got)
}

func TestAppRole_InvalidateWaitHonorsDeadline(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, auth, _, _ := appRoleKV(t, f)
	_, err := get(t, kv)
	require.NoError(t, err)

	auth.lock <- struct{}{} // another caller is mid-login
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	auth.invalidate(ctx, "ar-token")
	<-auth.lock
	assert.Equal(t, "ar-token", auth.cached, "a canceled invalidation drops nothing")

	auth.invalidate(context.Background(), "ar-token")
	assert.Empty(t, auth.cached)
}

func TestAppRole_FailedLookupKeepsTheToken(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, auth, _, _ := appRoleKV(t, f)
	_, err := get(t, kv)
	require.NoError(t, err)

	f.set(func(f *fakeKV) { f.denied["a"] = true })
	f.lookupDown.Store(true)
	_, err = get(t, kv)
	require.ErrorIs(t, err, vault.ErrUnavailable)
	assert.Equal(t, int32(1), f.logins.Load(), "an inconclusive lookup does not log in again")
	assert.Equal(t, "ar-token", auth.cached, "an inconclusive lookup keeps the token")

	// A confirmed rejection still drops the token.
	f.lookupDown.Store(false)
	f.set(func(f *fakeKV) { f.token = "ar-token-2"; delete(f.denied, "a") })
	got, err := get(t, kv)
	require.NoError(t, err)
	assert.Equal(t, "sk", got)
	assert.Equal(t, int32(2), f.logins.Load())
}

func TestKubernetes_PolicyDenialDoesNotLogIn(t *testing.T) {
	f := newFakeKV("k8s-token")
	f.put("a", map[string]any{"value": "sk"})
	f.denied["a"] = true
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{Kubernetes: &KubernetesAuthConfig{Role: "gw", JWTFile: writeFile(t, "jwt", "sa-jwt")}})

	for i := 0; i < 2; i++ {
		_, err := get(t, kv)
		require.ErrorIs(t, err, vault.ErrAccessDenied)
	}
	assert.Equal(t, int32(1), f.logins.Load())
}

// A login that fails after the lease ended must not hand out the expired token,
// even though the lease was still valid when the refresh began.
func TestAppRole_FailedLoginPastLeaseEndIsUnavailable(t *testing.T) {
	f := newFakeKV("ar-token")
	kv, _, clock, _ := appRoleKV(t, f)
	start := *clock
	_, err := get(t, kv)
	require.NoError(t, err)

	f.renewDown.Store(true)
	f.loginDown.Store(true)
	auth := kv.auth.(*appRoleAuth)
	calls := 0
	auth.now = func() time.Time {
		calls++
		if calls == 1 {
			return start.Add(81 * time.Second)
		}
		return start.Add(101 * time.Second)
	}
	tok, err := auth.token(context.Background())
	assert.Error(t, err, "the expired token is not handed out")
	assert.Empty(t, tok)
}

func TestLoginCredentialReadRespectsDeadline(t *testing.T) {
	for _, method := range []string{"approle", "kubernetes"} {
		t.Run(method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer close(release)
				reads := 0
				read := func() (string, error) {
					reads++
					<-release
					return "late", nil
				}
				var token func(context.Context) (string, error)
				if method == "approle" {
					a := newAppRoleAuth(AppRoleAuthConfig{}, nil)
					a.credential.readToken = read
					token = a.token
				} else {
					a := newKubernetesAuth(KubernetesAuthConfig{}, nil)
					a.credential.readToken = read
					token = a.token
				}
				for range 2 {
					ctx, cancel := context.WithTimeout(t.Context(), time.Second)
					_, err := token(ctx)
					cancel()
					require.ErrorIs(t, err, context.DeadlineExceeded)
				}
				synctest.Wait()
				require.Equal(t, 1, reads, "retries must share a stalled file read")
			})
		})
	}
}
