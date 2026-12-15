//go:build integration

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

package openbao_test

// Runs against a real OpenBao (or Vault) dev server:
//
//	docker run --rm -d --name openbao -p 8200:8200 \
//	  -e BAO_DEV_ROOT_TOKEN_ID=root openbao/openbao server -dev -dev-listen-address=0.0.0.0:8200
//	OPENBAO_ADDR=http://127.0.0.1:8200 OPENBAO_ROOT_TOKEN=root \
//	  go test -tags integration ./pkg/vault/openbao/ -run Integration -v
//
// The root token only sets up the entries and a policy. The gateway reads with
// a token that holds "read" on its own assigned paths and nothing else.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault/openbao"
)

func bao(t *testing.T, addr, token, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, strings.TrimRight(addr, "/")+"/v1/"+path, reader)
	require.NoError(t, err)
	req.Header.Set("X-Vault-Token", token)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestIntegration_KVResolverWithScopedToken(t *testing.T) {
	addr := os.Getenv("OPENBAO_ADDR")
	root := os.Getenv("OPENBAO_ROOT_TOKEN")
	if addr == "" || root == "" {
		t.Skip("OPENBAO_ADDR and OPENBAO_ROOT_TOKEN are not set")
	}
	run := time.Now().Format("150405.000")
	base := "gateways/it-" + strings.ReplaceAll(run, ".", "")

	// The secret owner writes two versions of gw1's credential and one for gw2.
	write := func(path string, data map[string]any) {
		status, _ := bao(t, addr, root, http.MethodPost, "secret/data/"+path, map[string]any{"data": data})
		require.Equal(t, http.StatusOK, status, "write %s", path)
	}
	write(base+"/gw1/openai", map[string]any{"api_key": "sk-v1"})
	write(base+"/gw1/openai", map[string]any{"api_key": "sk-v2"})
	write(base+"/gw2/openai", map[string]any{"api_key": "sk-other"})

	// An entry with delete_version_after set carries a future deletion time on
	// every live version and must still read until then.
	write(base+"/gw1/expiring", map[string]any{"api_key": "sk-expiring"})
	status, _ := bao(t, addr, root, http.MethodPost, "secret/metadata/"+base+"/gw1/expiring",
		map[string]any{"delete_version_after": "1h"})
	require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, status)
	write(base+"/gw1/expiring", map[string]any{"api_key": "sk-expiring-v2"})

	// gw1's identity can read only its own entries.
	policy := `path "secret/data/` + base + `/gw1/*" { capabilities = ["read"] }`
	status, _ = bao(t, addr, root, http.MethodPut, "sys/policies/acl/gw1-read-"+strings.ReplaceAll(run, ".", ""), map[string]any{"policy": policy})
	require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, status)
	status, tok := bao(t, addr, root, http.MethodPost, "auth/token/create", map[string]any{
		"policies": []string{"gw1-read-" + strings.ReplaceAll(run, ".", "")}, "ttl": "10m", "no_default_policy": true,
	})
	require.Equal(t, http.StatusOK, status)
	gwToken := tok["auth"].(map[string]any)["client_token"].(string)

	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte(gwToken), 0o600))

	kv, err := openbao.New(openbao.Config{Name: "shared-vault", Address: addr, TokenFile: tokenFile}, nil)
	require.NoError(t, err)
	v := vault.New(nil, map[string]vault.Adapter{"shared-vault": kv}, nil)

	ref := func(s string) string { return "vault://shared-vault/" + base + s }

	got, err := v.Resolve(ref("/gw1/openai?field=api_key"))
	require.NoError(t, err)
	assert.Equal(t, "sk-v2", got, "latest version")

	got, err = v.Resolve(ref("/gw1/openai?version=1&field=api_key"))
	require.NoError(t, err)
	assert.Equal(t, "sk-v1", got, "pinned version")

	got, err = v.Resolve(ref("/gw1/expiring?field=api_key"))
	require.NoError(t, err, "a version scheduled for deletion is still live")
	assert.Equal(t, "sk-expiring-v2", got)

	_, err = v.Resolve(ref("/gw2/openai?field=api_key"))
	assert.ErrorIs(t, err, vault.ErrAccessDenied, "another gateway's entry")

	_, err = v.Resolve(ref("/gw1/openai?field=missing"))
	assert.ErrorIs(t, err, vault.ErrNotFound, "missing field")

	_, err = v.Resolve(ref("/gw1/openai?version=7&field=api_key"))
	assert.ErrorIs(t, err, vault.ErrNotFound, "missing version")

	// A token scoped to data can also detect rotations, including a write
	// between the initial render and the first poll.
	_, key, before, err := v.ResolveTracked(ref("/gw1/expiring?field=api_key"))
	require.NoError(t, err)
	require.Equal(t, ref("/gw1/expiring"), key)
	write(base+"/gw1/expiring", map[string]any{"api_key": "rotated"})
	current, err := v.Revision(t.Context(), key)
	require.NoError(t, err)
	require.NotEqual(t, before, current)
	got, _, after, err := v.ResolveTracked(ref("/gw1/expiring?field=api_key"))
	require.NoError(t, err)
	require.Equal(t, "rotated", got)
	require.Equal(t, current, after)

	// The owner soft-deletes the latest version; the pinned older one still reads.
	status, _ = bao(t, addr, root, http.MethodPost, "secret/delete/"+base+"/gw1/openai", map[string]any{"versions": []int{2}})
	require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, status)
	_, err = v.Resolve(ref("/gw1/openai?version=2&field=api_key"))
	assert.ErrorIs(t, err, vault.ErrNotFound, "deleted version")
	got, err = v.Resolve(ref("/gw1/openai?version=1&field=api_key"))
	require.NoError(t, err)
	assert.Equal(t, "sk-v1", got)

	// Revoking the gateway's token cuts off access.
	status, _ = bao(t, addr, root, http.MethodPost, "auth/token/revoke", map[string]any{"token": gwToken})
	require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, status)
	_, err = v.Resolve(ref("/gw1/openai?version=1&field=api_key"))
	assert.ErrorIs(t, err, vault.ErrAccessDenied, "revoked token")
}

// The gateway logs in with AppRole, renews its token and logs in again past the
// token's max TTL, picks up a rotated secret ID from disk, and recovers from a
// revoked token. The run takes about 25 seconds.
func TestIntegration_KVResolverWithAppRole(t *testing.T) {
	addr := os.Getenv("OPENBAO_ADDR")
	root := os.Getenv("OPENBAO_ROOT_TOKEN")
	if addr == "" || root == "" {
		t.Skip("OPENBAO_ADDR and OPENBAO_ROOT_TOKEN are not set")
	}
	run := strings.ReplaceAll(time.Now().Format("150405.000"), ".", "")
	base := "gateways/ar-" + run
	mount := "approle-" + run
	role := "gw1"
	ok := func(status int, what string) {
		t.Helper()
		require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, status, what)
	}

	status, _ := bao(t, addr, root, http.MethodPost, "secret/data/"+base+"/gw1/openai", map[string]any{"data": map[string]any{"api_key": "sk-1"}})
	ok(status, "write gw1")
	status, _ = bao(t, addr, root, http.MethodPost, "secret/data/"+base+"/gw2/openai", map[string]any{"data": map[string]any{"api_key": "sk-2"}})
	ok(status, "write gw2")
	policy := `path "secret/data/` + base + `/gw1/*" { capabilities = ["read"] }`
	status, _ = bao(t, addr, root, http.MethodPut, "sys/policies/acl/ar-"+run, map[string]any{"policy": policy})
	ok(status, "policy")

	status, _ = bao(t, addr, root, http.MethodPost, "sys/auth/"+mount, map[string]any{"type": "approle"})
	ok(status, "enable approle")
	t.Cleanup(func() { bao(t, addr, root, http.MethodDelete, "sys/auth/"+mount, nil) })
	// Short TTLs so renewal and the max-TTL re-login happen within the test.
	status, _ = bao(t, addr, root, http.MethodPost, "auth/"+mount+"/role/"+role, map[string]any{
		"token_policies": []string{"ar-" + run}, "token_ttl": "4s", "token_max_ttl": "10s",
	})
	ok(status, "create role")
	_, out := bao(t, addr, root, http.MethodGet, "auth/"+mount+"/role/"+role+"/role-id", nil)
	roleID := out["data"].(map[string]any)["role_id"].(string)
	newSecretID := func() string {
		t.Helper()
		status, out := bao(t, addr, root, http.MethodPost, "auth/"+mount+"/role/"+role+"/secret-id", map[string]any{})
		ok(status, "secret id")
		return out["data"].(map[string]any)["secret_id"].(string)
	}
	firstSecretID := newSecretID()
	secretFile := filepath.Join(t.TempDir(), "secret-id")
	require.NoError(t, os.WriteFile(secretFile, []byte(firstSecretID+"\n"), 0o600))

	kv, err := openbao.New(openbao.Config{Name: "shared-vault", Address: addr,
		AppRole: &openbao.AppRoleAuthConfig{RoleID: roleID, SecretIDFile: secretFile, MountPath: mount}}, nil)
	require.NoError(t, err)
	v := vault.New(nil, map[string]vault.Adapter{"shared-vault": kv}, nil)
	own := "vault://shared-vault/" + base + "/gw1/openai?field=api_key"

	got, err := v.Resolve(own)
	require.NoError(t, err)
	assert.Equal(t, "sk-1", got)
	_, err = v.Resolve("vault://shared-vault/" + base + "/gw2/openai?field=api_key")
	assert.ErrorIs(t, err, vault.ErrAccessDenied, "another gateway's entry")

	// Rotate the secret ID: write the new one and destroy the old one, so any
	// login from here on must use the file's new contents.
	second := newSecretID()
	require.NoError(t, os.WriteFile(secretFile, []byte(second), 0o600))
	status, _ = bao(t, addr, root, http.MethodPost, "auth/"+mount+"/role/"+role+"/secret-id/destroy", map[string]any{"secret_id": firstSecretID})
	ok(status, "destroy old secret id")

	// Read across more than the 10s max TTL: the token is renewed, then
	// replaced by a login with the rotated secret ID.
	deadline := time.Now().Add(14 * time.Second)
	for time.Now().Before(deadline) {
		got, err := v.Resolve(own)
		require.NoError(t, err)
		require.Equal(t, "sk-1", got)
		time.Sleep(500 * time.Millisecond)
	}

	// Revoke every token the role issued; the next read logs in again.
	status, _ = bao(t, addr, root, http.MethodPut, "sys/leases/revoke-prefix/auth/"+mount+"/login", nil)
	ok(status, "revoke tokens")
	got, err = v.Resolve(own)
	require.NoError(t, err, "a revoked token is replaced by a new login")
	assert.Equal(t, "sk-1", got)

	// With no valid secret ID and a revoked token, OpenBao rejects the login:
	// reads fail as a configuration error, not as an outage to retry.
	status, _ = bao(t, addr, root, http.MethodPost, "auth/"+mount+"/role/"+role+"/secret-id/destroy", map[string]any{"secret_id": second})
	ok(status, "destroy secret id")
	status, _ = bao(t, addr, root, http.MethodPut, "sys/leases/revoke-prefix/auth/"+mount+"/login", nil)
	ok(status, "revoke tokens")
	_, err = v.Resolve(own)
	assert.ErrorIs(t, err, vault.ErrAuthRejected)
	assert.NotErrorIs(t, err, vault.ErrUnavailable)
}
