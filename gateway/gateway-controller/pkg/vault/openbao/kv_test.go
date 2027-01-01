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
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

// fakeKV serves a minimal KV v2 read API with versioned entries and one valid token.
type fakeKV struct {
	mu        sync.Mutex
	token     string
	namespace string
	jwt       string
	// entries[path][version] = data; version 0 is never used.
	entries map[string]map[int]map[string]any
	deleted map[string]bool // "path@version"
	// scheduled marks live versions that carry a future deletion time, as
	// with delete_version_after set.
	scheduled map[string]bool // "path@version"
	requests  []*http.Request
	logins    atomic.Int32
	// loginDown makes kubernetes and approle login answer 503.
	loginDown atomic.Bool
	// renewDown makes renew-self answer 503.
	renewDown atomic.Bool
	renewals  atomic.Int32
	lookups   atomic.Int32
	// lookupDown makes lookup-self answer 503.
	lookupDown atomic.Bool
	// stallLogin makes login hang until the request is canceled.
	stallLogin atomic.Bool
	// secretID is the AppRole secret ID login accepts for role ID "gw-role".
	secretID string
	// lease is the lease login gives; renewLease, when set, the one renewal gives.
	lease      int
	renewLease int
	// denied paths answer 403 even to the valid token, like a policy denial.
	denied map[string]bool
}

func newFakeKV(token string) *fakeKV {
	return &fakeKV{token: token, jwt: "sa-jwt", entries: map[string]map[int]map[string]any{}, deleted: map[string]bool{},
		scheduled: map[string]bool{}, secretID: "sid", lease: 100, denied: map[string]bool{}}
}

// set changes the fake's state under its lock.
func (f *fakeKV) set(change func(f *fakeKV)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeKV) countRequests(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r.URL.Path == path {
			n++
		}
	}
	return n
}

func (f *fakeKV) put(path string, data map[string]any) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.entries[path] == nil {
		f.entries[path] = map[int]map[string]any{}
	}
	v := len(f.entries[path]) + 1
	f.entries[path][v] = data
	return v
}

func (f *fakeKV) setToken(tok string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.token = tok
}

func (f *fakeKV) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.stallLogin.Load() && strings.HasSuffix(r.URL.Path, "/login") {
		// Drain the body so the server notices when the client gives up.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Clone(context.Background()))

	if r.Method == http.MethodPost && r.URL.Path == "/v1/auth/kubernetes/login" {
		f.logins.Add(1)
		if f.loginDown.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["role"] != "gw" || body["jwt"] != f.jwt {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"auth": map[string]any{"client_token": f.token, "lease_duration": 100}})
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/v1/auth/approle/login" {
		f.logins.Add(1)
		if f.loginDown.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["role_id"] != "gw-role" || body["secret_id"] != f.secretID {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"auth": map[string]any{
			"client_token": f.token, "lease_duration": f.lease, "renewable": true}})
		return
	}

	if r.Header.Get("X-Vault-Token") != f.token {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errors":["permission denied"]}`))
		return
	}
	if f.namespace != "" && r.Header.Get("X-Vault-Namespace") != f.namespace {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/token/lookup-self":
		f.lookups.Add(1)
		if f.lookupDown.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"ttl": f.lease}})
		return
	case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/token/renew-self":
		f.renewals.Add(1)
		if f.renewDown.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		lease := f.lease
		if f.renewLease > 0 {
			lease = f.renewLease
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"auth": map[string]any{
			"client_token": f.token, "lease_duration": lease, "renewable": true}})
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/v1/secret/data/")
	if !ok || r.Method != http.MethodGet {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if f.denied[path] {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errors":["permission denied"]}`))
		return
	}
	versions := f.entries[path]
	if len(versions) == 0 {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[]}`))
		return
	}
	version := len(versions)
	if q := r.URL.Query().Get("version"); q != "" {
		version, _ = strconv.Atoi(q)
	}
	data, ok := versions[version]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	meta := map[string]any{"version": version, "deletion_time": "", "destroyed": false}
	if f.deleted[path+"@"+strconv.Itoa(version)] {
		// KV v2 answers a soft-deleted version with 404 and null data.
		meta["deletion_time"] = "2026-11-28T00:00:00Z"
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"data": nil, "metadata": meta}})
		return
	}
	if f.scheduled[path+"@"+strconv.Itoa(version)] {
		meta["deletion_time"] = "2999-01-01T00:00:00Z"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"data": data, "metadata": meta}})
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

func newTestKV(t *testing.T, srv *httptest.Server, cfg Config) *KV {
	t.Helper()
	if cfg.Name == "" {
		cfg.Name = "shared"
	}
	cfg.Address = srv.URL
	cfg.HTTPClient = srv.Client()
	kv, err := New(cfg, nil)
	require.NoError(t, err)
	return kv
}

func ref(path, field, version string) vault.Ref {
	return vault.Ref{Resolver: "shared", Identifier: path, Field: field, Version: version}
}

func TestKV_ReadsLatestAndPinnedVersion(t *testing.T) {
	f := newFakeKV("tok-1")
	f.put("gateways/gw1/openai", map[string]any{"api_key": "sk-v1"})
	f.put("gateways/gw1/openai", map[string]any{"api_key": "sk-v2"})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{TokenFile: writeFile(t, "token", "tok-1\n")})

	got, err := kv.Get(context.Background(), ref("gateways/gw1/openai", "api_key", ""))
	require.NoError(t, err)
	assert.Equal(t, "sk-v2", got)

	got, err = kv.Get(context.Background(), ref("gateways/gw1/openai", "api_key", "1"))
	require.NoError(t, err)
	assert.Equal(t, "sk-v1", got, "a pinned version stays readable after a newer write")

	last := f.requests[len(f.requests)-1]
	assert.Equal(t, "/v1/secret/data/gateways/gw1/openai", last.URL.Path)
	assert.Equal(t, "1", last.URL.Query().Get("version"))
	assert.Equal(t, http.MethodGet, last.Method)
}

func TestKV_NotFoundCases(t *testing.T) {
	f := newFakeKV("tok")
	f.put("a", map[string]any{"value": "x"})
	f.put("deleted", map[string]any{"value": "x"})
	f.deleted["deleted@1"] = true
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{TokenFile: writeFile(t, "token", "tok")})

	for name, r := range map[string]vault.Ref{
		"missing path":    ref("nope", "value", ""),
		"missing version": ref("a", "value", "9"),
		"missing field":   ref("a", "other", ""),
		"deleted version": ref("deleted", "value", "1"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := kv.Get(context.Background(), r)
			assert.ErrorIs(t, err, vault.ErrNotFound)
		})
	}
}

func TestKV_ReadsVersionScheduledForDeletion(t *testing.T) {
	f := newFakeKV("tok")
	f.put("expiring", map[string]any{"value": "still-live"})
	f.scheduled["expiring@1"] = true
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{TokenFile: writeFile(t, "token", "tok")})

	got, err := kv.Get(context.Background(), ref("expiring", "", ""))
	require.NoError(t, err, "a future deletion time does not make a live version unreadable")
	assert.Equal(t, "still-live", got)
}

func TestKV_NonStringField(t *testing.T) {
	f := newFakeKV("tok")
	f.put("a", map[string]any{"value": map[string]any{"nested": true}})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{TokenFile: writeFile(t, "token", "tok")})

	_, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a string")
}

func TestKV_RereadsRotatedTokenFileAfter403(t *testing.T) {
	f := newFakeKV("tok-old")
	f.put("a", map[string]any{"value": "sk"})
	srv := httptest.NewServer(f)
	defer srv.Close()
	tokenPath := writeFile(t, "token", "tok-old")
	kv := newTestKV(t, srv, Config{TokenFile: tokenPath})

	_, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)

	// Rotate the token on the server and on disk; the cached token now fails once.
	f.setToken("tok-new")
	require.NoError(t, os.WriteFile(tokenPath, []byte("tok-new"), 0o600))

	got, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)
	assert.Equal(t, "sk", got)
}

func TestKV_AccessDenied(t *testing.T) {
	f := newFakeKV("right")
	f.put("a", map[string]any{"value": "sk"})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{TokenFile: writeFile(t, "token", "wrong")})

	_, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.ErrorIs(t, err, vault.ErrAccessDenied)
	assert.NotContains(t, err.Error(), "permission denied", "response bodies are never put into errors")
	assert.Len(t, f.requests, 2, "one retry after re-reading the token")
}

func TestKV_KubernetesAuthCachesToken(t *testing.T) {
	f := newFakeKV("k8s-token")
	f.put("a", map[string]any{"value": "sk"})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{Kubernetes: &KubernetesAuthConfig{Role: "gw", JWTFile: writeFile(t, "jwt", "sa-jwt")}})

	for i := 0; i < 3; i++ {
		got, err := kv.Get(context.Background(), ref("a", "value", ""))
		require.NoError(t, err)
		assert.Equal(t, "sk", got)
	}
	assert.Equal(t, int32(1), f.logins.Load())
}

func TestKV_KubernetesRereadsRotatedJWTOnLogin(t *testing.T) {
	f := newFakeKV("old-token")
	f.put("a", map[string]any{"value": "example"})
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	jwtFile := writeFile(t, "jwt", "sa-jwt")
	kv := newTestKV(t, server, Config{Kubernetes: &KubernetesAuthConfig{Role: "gw", JWTFile: jwtFile}})

	_, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(jwtFile, []byte("rotated-jwt"), 0o600))
	f.set(func(f *fakeKV) {
		f.jwt = "rotated-jwt"
		f.token = "new-token"
	})

	value, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)
	assert.Equal(t, "example", value)
	assert.Equal(t, int32(2), f.logins.Load())
}

func TestKV_KubernetesKeepsValidTokenWhenRefreshFails(t *testing.T) {
	f := newFakeKV("k8s-token")
	f.put("a", map[string]any{"value": "sk"})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{Kubernetes: &KubernetesAuthConfig{Role: "gw", JWTFile: writeFile(t, "jwt", "sa-jwt")}})
	auth := kv.auth.(*kubernetesAuth)
	start := time.Now()
	clock := start
	auth.now = func() time.Time { return clock }

	_, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)

	// Second 81 of a 100-second lease: the early refresh fails, the token is still valid.
	f.loginDown.Store(true)
	clock = start.Add(81 * time.Second)
	got, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err, "a still-valid token keeps serving while login is down")
	assert.Equal(t, "sk", got)
	assert.Equal(t, int32(2), f.logins.Load(), "the refresh was attempted")

	// The refresh is not retried on every read.
	clock = start.Add(85 * time.Second)
	_, err = kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)
	assert.Equal(t, int32(2), f.logins.Load(), "no retry inside the backoff")

	clock = start.Add(92 * time.Second)
	_, err = kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)
	assert.Equal(t, int32(3), f.logins.Load(), "retried after the backoff")

	// Once the lease has ended there is no valid token to fall back to.
	clock = start.Add(101 * time.Second)
	_, err = kv.Get(context.Background(), ref("a", "value", ""))
	assert.ErrorIs(t, err, vault.ErrUnavailable)

	// Login recovers.
	f.loginDown.Store(false)
	_, err = kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)
}

func TestKV_KubernetesStalledRefreshLeavesTimeForTheRead(t *testing.T) {
	f := newFakeKV("k8s-token")
	f.put("a", map[string]any{"value": "sk"})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{Kubernetes: &KubernetesAuthConfig{Role: "gw", JWTFile: writeFile(t, "jwt", "sa-jwt")}})
	auth := kv.auth.(*kubernetesAuth)
	start := time.Now()
	clock := start
	auth.now = func() time.Time { return clock }

	_, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)

	f.stallLogin.Store(true)
	clock = start.Add(81 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	got, err := kv.Get(ctx, ref("a", "value", ""))
	require.NoError(t, err, "a stalled refresh must not use up the deadline of the read")
	assert.Equal(t, "sk", got)
}

func TestKV_KubernetesInvalidateWaitHonorsDeadline(t *testing.T) {
	f := newFakeKV("k8s-token")
	f.put("a", map[string]any{"value": "sk"})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{Kubernetes: &KubernetesAuthConfig{Role: "gw", JWTFile: writeFile(t, "jwt", "sa-jwt")}})
	auth := kv.auth.(*kubernetesAuth)
	_, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)

	auth.lock <- struct{}{} // another caller is mid-login
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	auth.invalidate(ctx, "k8s-token")
	<-auth.lock
	assert.Equal(t, "k8s-token", auth.cached, "a canceled invalidation drops nothing")
}

func TestKV_KubernetesLoginWaitHonorsDeadline(t *testing.T) {
	f := newFakeKV("k8s-token")
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{Kubernetes: &KubernetesAuthConfig{Role: "gw", JWTFile: writeFile(t, "jwt", "sa-jwt")}})
	auth := kv.auth.(*kubernetesAuth)

	auth.lock <- struct{}{} // another caller is mid-login
	defer func() { <-auth.lock }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := auth.token(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 500*time.Millisecond, "a waiter gives up at its own deadline")
}

func TestKV_SendsNamespaceAndCustomMount(t *testing.T) {
	f := newFakeKV("tok")
	f.namespace = "team-a"
	f.put("a", map[string]any{"value": "sk"})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{TokenFile: writeFile(t, "token", "tok"), Namespace: "team-a", Mount: "/secret/"})

	got, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)
	assert.Equal(t, "sk", got)
}

func TestKV_RejectsWrongResolverAndBadPath(t *testing.T) {
	f := newFakeKV("tok")
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{TokenFile: writeFile(t, "token", "tok")})

	_, err := kv.Get(context.Background(), vault.Ref{Resolver: "other", Identifier: "a", Field: "value"})
	assert.Error(t, err)
	_, err = kv.Get(context.Background(), vault.Ref{Resolver: "shared", Identifier: "../sys/seal", Field: "value"})
	assert.Error(t, err)
	assert.Empty(t, f.requests, "invalid references never reach the server")
}

func TestKV_DoesNotFollowRedirects(t *testing.T) {
	var redirected atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Store(true)
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()

	kv, err := New(Config{Name: "shared", Address: srv.URL, TokenFile: writeFile(t, "token", "tok")}, nil)
	require.NoError(t, err)
	_, err = kv.Get(context.Background(), ref("a", "value", ""))
	assert.Error(t, err)
	assert.False(t, redirected.Load(), "the token must never be sent to a redirect target")
}

func TestKV_Timeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	kv := newTestKV(t, srv, Config{TokenFile: writeFile(t, "token", "tok"), RequestTimeout: 50 * time.Millisecond})

	start := time.Now()
	_, err := kv.Get(context.Background(), ref("a", "value", ""))
	assert.ErrorIs(t, err, vault.ErrUnavailable, "a timeout is retryable")
	assert.Less(t, time.Since(start), time.Second)
}

func TestKV_UnavailableOnlyForTransientFailures(t *testing.T) {
	for _, tc := range []struct {
		status    int
		retryable bool
	}{
		{http.StatusServiceUnavailable, true},
		{http.StatusInternalServerError, true},
		{http.StatusTooManyRequests, true},
		{http.StatusBadRequest, false},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			kv := newTestKV(t, srv, Config{TokenFile: writeFile(t, "token", "tok")})

			_, err := kv.Get(context.Background(), ref("a", "value", ""))
			require.Error(t, err)
			assert.Equal(t, tc.retryable, errors.Is(err, vault.ErrUnavailable))
		})
	}

	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close()
	kv, err := New(Config{Name: "shared", Address: addr, TokenFile: writeFile(t, "token", "tok")}, nil)
	require.NoError(t, err)
	_, err = kv.Get(context.Background(), ref("a", "value", ""))
	assert.ErrorIs(t, err, vault.ErrUnavailable, "a refused connection is retryable")
}

func TestNew_ValidatesConfig(t *testing.T) {
	tok := writeFile(t, "token", "tok")
	jwt := writeFile(t, "jwt", "j")
	tests := map[string]Config{
		"bad name":           {Name: "Bad", Address: "http://x:8200", TokenFile: tok},
		"no address":         {Name: "shared", TokenFile: tok},
		"bad scheme":         {Name: "shared", Address: "ftp://x", TokenFile: tok},
		"credentials in url": {Name: "shared", Address: "http://u:p@x:8200", TokenFile: tok},
		"bad mount":          {Name: "shared", Address: "http://x:8200", Mount: "a/../b", TokenFile: tok},
		"no auth":            {Name: "shared", Address: "http://x:8200"},
		"both auths": {Name: "shared", Address: "http://x:8200", TokenFile: tok,
			Kubernetes: &KubernetesAuthConfig{Role: "r", JWTFile: jwt}},
		"missing ca file": {Name: "shared", Address: "https://x:8200", TokenFile: tok, CAFile: "/nonexistent.pem"},
		"token and approle": {Name: "shared", Address: "http://x:8200", TokenFile: tok,
			AppRole: &AppRoleAuthConfig{RoleID: "r", SecretIDFile: tok}},
		"kubernetes and approle": {Name: "shared", Address: "http://x:8200",
			Kubernetes: &KubernetesAuthConfig{Role: "r", JWTFile: jwt},
			AppRole:    &AppRoleAuthConfig{RoleID: "r", SecretIDFile: tok}},
		"approle without secret id file": {Name: "shared", Address: "http://x:8200",
			AppRole: &AppRoleAuthConfig{RoleID: "r"}},
		"approle multi-line role id": {Name: "shared", Address: "http://x:8200",
			AppRole: &AppRoleAuthConfig{RoleID: "r\nx", SecretIDFile: tok}},
		"approle bad mount path": {Name: "shared", Address: "http://x:8200",
			AppRole: &AppRoleAuthConfig{RoleID: "r", SecretIDFile: tok, MountPath: "a/../b"}},
	}
	for name, cfg := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := New(cfg, nil)
			assert.Error(t, err)
		})
	}

	kv, err := New(Config{Name: "shared", Address: "https://openbao:8200", TokenFile: tok}, nil)
	require.NoError(t, err)
	assert.Equal(t, Type, kv.Type())
	assert.Equal(t, DefaultMount, kv.mount)
	assert.Equal(t, DefaultRequestTimeout, kv.timeout)
}

// A login that fails after the lease ended must not hand out the expired token,
// even though the lease was still valid when the refresh began.
func TestKV_KubernetesFailedLoginPastLeaseEndIsUnavailable(t *testing.T) {
	f := newFakeKV("k8s-token")
	f.put("a", map[string]any{"value": "sk"})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kv := newTestKV(t, srv, Config{Kubernetes: &KubernetesAuthConfig{Role: "gw", JWTFile: writeFile(t, "jwt", "sa-jwt")}})
	auth := kv.auth.(*kubernetesAuth)
	start := time.Now()
	auth.now = func() time.Time { return start }
	_, err := kv.Get(context.Background(), ref("a", "value", ""))
	require.NoError(t, err)

	// The refresh starts at second 81 and fails at second 101, after the lease.
	f.loginDown.Store(true)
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

func TestTokenFileAuth_DiscardsReadStartedBeforeInvalidation(t *testing.T) {
	var reads atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	auth := newTokenFileAuth(func() (string, error) {
		switch reads.Add(1) {
		case 1:
			close(started)
			<-release
			return "old", nil
		case 2:
			return "old", nil
		default:
			return "new", nil
		}
	})
	type result struct {
		token string
		err   error
	}
	first := make(chan result, 1)
	go func() {
		token, err := auth.token(context.Background())
		first <- result{token, err}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first token read did not start")
	}
	previous, err := auth.token(context.Background())
	require.NoError(t, err)
	require.Equal(t, "old", previous)
	auth.invalidate(context.Background(), previous)
	close(release)

	select {
	case got := <-first:
		require.NoError(t, got.err)
		require.Equal(t, "new", got.token)
	case <-time.After(time.Second):
		t.Fatal("first token read did not finish")
	}
}

func TestKV_RejectsInvalidProviderNeutralReferenceBeforeReading(t *testing.T) {
	kv := &KV{name: "shared"}
	for _, input := range []string{
		"vault://shared/team/openai?version=opaque-version",
		"vault://shared/team/openai?version=0",
		"vault://shared/team/%2e%2e/openai",
	} {
		t.Run(input, func(t *testing.T) {
			ref, err := vault.ParseRef(input)
			require.NoError(t, err)
			_, err = kv.Get(context.Background(), ref)
			require.Error(t, err)
		})
	}
}

func TestCredentialReadCancellation(t *testing.T) {
	_, err := readCredentialFile(t.TempDir())
	require.ErrorContains(t, err, "regular")
	release := make(chan struct{})
	defer close(release)
	auth := newTokenFileAuth(func() (string, error) { <-release; return "late", nil })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err = auth.token(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, auth.cached.Load())
}

func TestPendingReadCannotCrossInvalidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var reads atomic.Int32
		auth := newTokenFileAuth(func() (string, error) {
			if reads.Add(1) == 1 {
				close(started)
				<-release
				return "stale", nil
			}
			return "current", nil
		})
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		first := make(chan error, 1)
		go func() { _, err := auth.readWithContext(ctx, nil); first <- err }()
		<-started
		previous := "stale"
		auth.cached.Store(&previous)
		auth.invalidate(ctx, previous)
		var tok string
		var err error
		go func() { tok, err = auth.token(ctx) }()
		// Both callers must be waiting on the same pending read before it returns.
		synctest.Wait()
		close(release)
		synctest.Wait()
		require.NoError(t, err)
		require.Equal(t, "current", tok)
		require.NoError(t, <-first)
		require.EqualValues(t, 2, reads.Load())
	})
}

func TestKVInvalidResponseIsUnavailable(t *testing.T) {
	for _, body := range []string{"invalid JSON", strings.Repeat("x", maxResponseBytes+1)} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
		kv := newTestKV(t, srv, Config{TokenFile: writeFile(t, "token", "test-token")})
		_, err := kv.Get(t.Context(), ref("a", "value", ""))
		srv.Close()
		require.ErrorIs(t, err, vault.ErrUnavailable)
	}
}
