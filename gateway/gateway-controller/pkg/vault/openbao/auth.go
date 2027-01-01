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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

// renewFraction is how far into a login lease the token is replaced, so a
// request never goes out with a token about to expire.
const renewFraction = 0.8

// authenticator supplies the token for each request.
type authenticator interface {
	// token returns a cached token, obtaining a new one when none is cached.
	token(ctx context.Context) (string, error)
	// invalidate drops tok if it is still the cached token. It gives up
	// without dropping anything when ctx ends first.
	invalidate(ctx context.Context, tok string)
	method() string
	// logsIn reports whether a fresh token costs a login to the server. A 403
	// then triggers a new token only when the current one is no longer valid.
	logsIn() bool
}

var errObsoleteRead = errors.New("obsolete credential read")

// tokenFileAuth caches the token until OpenBao denies a read. The pointer
// distinguishes the token used for that read from a concurrent refresh.
type tokenFileAuth struct {
	credentialReader
	cached atomic.Pointer[string]
}

func newTokenFileAuth(read func() (string, error)) *tokenFileAuth {
	return &tokenFileAuth{credentialReader: credentialReader{readToken: read}}
}

type credentialReader struct {
	readToken func() (string, error)
	mu        sync.Mutex
	pending   *tokenRead
}

func (a *tokenFileAuth) token(ctx context.Context) (string, error) {
	for {
		cached := a.cached.Load()
		if cached != nil && *cached != "" {
			return *cached, nil
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		tok, err := a.readWithContext(ctx, cached)
		if err == errObsoleteRead {
			continue
		}
		if err != nil {
			return "", err
		}
		if a.cached.CompareAndSwap(cached, &tok) {
			return tok, nil
		}
	}
}

func (a *tokenFileAuth) invalidate(_ context.Context, tok string) {
	if current := a.cached.Load(); current != nil && *current == tok {
		// Preserve an invalidation generation even when the cache is empty.
		empty := ""
		a.cached.CompareAndSwap(current, &empty)
	}
}

func (a *tokenFileAuth) method() string { return "token_file" }
func (a *tokenFileAuth) logsIn() bool   { return false }

// kubernetesAuth logs in through auth/{mount_path}/login with the pod's
// service account JWT, caches the client token and logs in again once
// renewFraction of the lease has passed or after a 403. If that early login
// fails while the cached token is still within its lease, the cached token
// keeps serving reads and the next read tries again.
type kubernetesAuth struct {
	credential credentialReader
	cfg        KubernetesAuthConfig
	kv         *KV
	now        func() time.Time

	// lock serializes logins. It is a channel so a caller waiting behind
	// another caller's login can give up when its own context ends.
	lock      chan struct{}
	cached    string
	refreshAt time.Time // zero when the token has no lease expiry
	expiresAt time.Time // zero when the token has no lease expiry
}

func newKubernetesAuth(cfg KubernetesAuthConfig, kv *KV) *kubernetesAuth {
	return &kubernetesAuth{
		cfg: cfg, kv: kv, now: time.Now, lock: make(chan struct{}, 1),
		credential: credentialReader{readToken: func() (string, error) { return readCredentialFile(cfg.JWTFile) }},
	}
}

func (a *kubernetesAuth) method() string { return "kubernetes" }
func (a *kubernetesAuth) logsIn() bool   { return true }

func (a *kubernetesAuth) token(ctx context.Context) (string, error) {
	select {
	case a.lock <- struct{}{}:
	case <-ctx.Done():
		return "", fmt.Errorf("waiting for kubernetes login: %w", ctx.Err())
	}
	defer func() { <-a.lock }()

	now := a.now()
	if a.cached != "" && (a.refreshAt.IsZero() || now.Before(a.refreshAt)) {
		return a.cached, nil
	}
	stillValid := a.cached != "" && now.Before(a.expiresAt)
	loginCtx := ctx
	if stillValid {
		var cancel context.CancelFunc
		loginCtx, cancel = refreshContext(ctx)
		defer cancel()
	}
	tok, err := a.login(loginCtx)
	if err != nil && stillValid {
		// The login may have taken a while, so check the lease against the
		// current time.
		now = a.now()
		if now.Before(a.expiresAt) {
			a.kv.logger.Warn("OpenBao kubernetes login failed; using the cached token until its lease ends",
				slog.String("resolver", a.kv.name),
				slog.Time("lease_ends", a.expiresAt),
				slog.Any("error", err))
			// Wait before the next attempt, so a store that is down is not
			// asked to log in again on every read.
			a.refreshAt = now.Add(min(retryAfterFailedRefresh, a.expiresAt.Sub(now)/2))
			return a.cached, nil
		}
	}
	return tok, err
}

func (a *kubernetesAuth) invalidate(ctx context.Context, tok string) {
	select {
	case a.lock <- struct{}{}:
	case <-ctx.Done():
		return
	}
	defer func() { <-a.lock }()
	if a.cached == tok {
		a.cached = ""
	}
}

// login must be called with a.lock held.
func (a *kubernetesAuth) login(ctx context.Context) (string, error) {
	// The projected service account token rotates, so read it on every login.
	jwt, err := a.credential.readWithContext(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("reading kubernetes jwt_file: %w", err)
	}
	body, err := json.Marshal(map[string]string{"role": a.cfg.Role, "jwt": jwt})
	if err != nil {
		return "", fmt.Errorf("encoding kubernetes login: %w", err)
	}
	var resp struct {
		Auth struct {
			ClientToken   string `json:"client_token"`
			LeaseDuration int64  `json:"lease_duration"`
		} `json:"auth"`
	}
	status, err := a.kv.do(ctx, http.MethodPost, "auth/"+a.cfg.MountPath+"/login", nil, bytes.NewReader(body), "", &resp)
	if err != nil {
		return "", fmt.Errorf("kubernetes login: %w", err)
	}
	if status != http.StatusOK {
		return "", loginStatusError("kubernetes", status)
	}
	if resp.Auth.ClientToken == "" {
		return "", errors.New("kubernetes login: openbao returned no client token")
	}

	a.cached = resp.Auth.ClientToken
	a.refreshAt, a.expiresAt = time.Time{}, time.Time{}
	if resp.Auth.LeaseDuration > 0 {
		lease := time.Duration(resp.Auth.LeaseDuration) * time.Second
		now := a.now()
		a.refreshAt = now.Add(time.Duration(float64(lease) * renewFraction))
		a.expiresAt = now.Add(lease)
	}
	a.kv.logger.Debug("Logged in to OpenBao with kubernetes auth",
		slog.String("resolver", a.kv.name),
		slog.String("role", a.cfg.Role),
		slog.Int64("lease_seconds", resp.Auth.LeaseDuration),
	)
	return a.cached, nil
}

// loginStatusError describes a login that did not return 200. OpenBao answers
// a wrong role, role ID, secret ID or JWT with 400 (or 401/403 behind some
// proxies) and 404 for a wrong mount, which is a configuration error the caller
// reports as vault.ErrAuthRejected. Any other status, such as 429 or a server
// error, may pass and is left for the caller to treat as an outage.
func loginStatusError(method string, status int) error {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return fmt.Errorf("%w: %s login: openbao returned HTTP %d", vault.ErrAuthRejected, method, status)
	default:
		return fmt.Errorf("%s login: openbao returned HTTP %d", method, status)
	}
}

// retryAfterFailedRefresh is how long a token keeps serving after an
// early renewal and login both failed, before they are tried again.
const retryAfterFailedRefresh = 10 * time.Second

// appRoleAuth logs in through auth/{mount_path}/login with a role ID and a
// secret ID read from a file, renews the token through renew-self as its lease
// runs down, and logs in again when renewal fails or the token nears its
// maximum TTL. If both fail while the cached token is still within its lease,
// the cached token keeps serving reads and the refresh is retried shortly.
type appRoleAuth struct {
	credential credentialReader
	cfg        AppRoleAuthConfig
	kv         *KV
	now        func() time.Time

	// lock serializes logins and renewals. It is a channel so a caller waiting
	// behind another caller's login can give up when its own context ends.
	lock      chan struct{}
	cached    string
	renewable bool
	// loginLease is the lease of the last login. A renewal that returns much
	// less means the token is close to its maximum TTL.
	loginLease time.Duration
	refreshAt  time.Time // zero when the token has no lease expiry
	expiresAt  time.Time // zero when the token has no lease expiry
}

func newAppRoleAuth(cfg AppRoleAuthConfig, kv *KV) *appRoleAuth {
	return &appRoleAuth{
		cfg: cfg, kv: kv, now: time.Now, lock: make(chan struct{}, 1),
		credential: credentialReader{readToken: func() (string, error) { return readCredentialFile(cfg.SecretIDFile) }},
	}
}

func (a *appRoleAuth) method() string { return "approle" }
func (a *appRoleAuth) logsIn() bool   { return true }

func (a *appRoleAuth) token(ctx context.Context) (string, error) {
	select {
	case a.lock <- struct{}{}:
	case <-ctx.Done():
		return "", fmt.Errorf("waiting for approle login: %w", ctx.Err())
	}
	defer func() { <-a.lock }()

	now := a.now()
	if a.cached != "" && (a.refreshAt.IsZero() || now.Before(a.refreshAt)) {
		return a.cached, nil
	}
	stillValid := a.cached != "" && now.Before(a.expiresAt)
	refreshCtx := ctx
	if stillValid {
		var cancel context.CancelFunc
		refreshCtx, cancel = refreshContext(ctx)
		defer cancel()
	}
	if stillValid && a.renewable {
		err := a.renew(refreshCtx)
		if err == nil {
			return a.cached, nil
		}
		a.kv.logger.Debug("OpenBao token renewal failed; logging in again",
			slog.String("resolver", a.kv.name), slog.Any("error", err))
	}
	err := a.login(refreshCtx)
	if err == nil {
		return a.cached, nil
	}
	// A short renewal may have moved the lease end, and the attempts may have
	// taken a while, so check the lease again against the current time.
	now = a.now()
	stillValid = a.cached != "" && now.Before(a.expiresAt)
	if stillValid {
		a.kv.logger.Warn("OpenBao approle login failed; using the cached token until its lease ends",
			slog.String("resolver", a.kv.name),
			slog.Time("lease_ends", a.expiresAt),
			slog.Any("error", err))
		a.refreshAt = now.Add(min(retryAfterFailedRefresh, a.expiresAt.Sub(now)/2))
		return a.cached, nil
	}
	a.cached = ""
	return "", err
}

func (a *appRoleAuth) invalidate(ctx context.Context, tok string) {
	select {
	case a.lock <- struct{}{}:
	case <-ctx.Done():
		return
	}
	defer func() { <-a.lock }()
	if a.cached == tok {
		a.cached = ""
	}
}

type authResponse struct {
	Auth struct {
		ClientToken   string `json:"client_token"`
		LeaseDuration int64  `json:"lease_duration"`
		Renewable     bool   `json:"renewable"`
	} `json:"auth"`
}

// login must be called with a.lock held.
func (a *appRoleAuth) login(ctx context.Context) error {
	// Read the secret ID on every login, so replacing the file rotates it
	// without a restart.
	secretID, err := a.credential.readWithContext(ctx, nil)
	if err != nil {
		return fmt.Errorf("reading approle secret_id_file: %w", err)
	}
	body, err := json.Marshal(map[string]string{"role_id": a.cfg.RoleID, "secret_id": secretID})
	if err != nil {
		return fmt.Errorf("encoding approle login: %w", err)
	}
	var resp authResponse
	status, err := a.kv.do(ctx, http.MethodPost, "auth/"+a.cfg.MountPath+"/login", nil, bytes.NewReader(body), "", &resp)
	if err != nil {
		return fmt.Errorf("approle login: %w", err)
	}
	if status != http.StatusOK {
		return loginStatusError("approle", status)
	}
	if resp.Auth.ClientToken == "" {
		return errors.New("approle login: openbao returned no client token")
	}
	a.store(resp.Auth.ClientToken, resp.Auth.LeaseDuration, resp.Auth.Renewable)
	a.loginLease = time.Duration(resp.Auth.LeaseDuration) * time.Second
	a.kv.logger.Debug("Logged in to OpenBao with approle auth",
		slog.String("resolver", a.kv.name),
		slog.Int64("lease_seconds", resp.Auth.LeaseDuration),
	)
	return nil
}

// renew extends the cached token. A token near its maximum TTL comes back with
// less than half the lease a login gives, so renew records the shorter lease
// and reports an error, and the caller logs in for a fresh token instead of
// renewing ever shorter leases. If that login fails, the cached token serves
// until the renewed lease ends.
// It must be called with a.lock held.
func (a *appRoleAuth) renew(ctx context.Context) error {
	var resp authResponse
	status, err := a.kv.do(ctx, http.MethodPost, "auth/token/renew-self", nil, strings.NewReader("{}"), a.cached, &resp)
	if err != nil {
		return fmt.Errorf("token renewal: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("token renewal: openbao returned HTTP %d", status)
	}
	if resp.Auth.LeaseDuration <= 0 {
		return errors.New("token renewal: openbao returned no lease")
	}
	tok := a.cached
	if resp.Auth.ClientToken != "" {
		tok = resp.Auth.ClientToken
	}
	a.store(tok, resp.Auth.LeaseDuration, resp.Auth.Renewable)
	if lease := time.Duration(resp.Auth.LeaseDuration) * time.Second; lease < a.loginLease/2 {
		return fmt.Errorf("token is near its maximum TTL (%s left)", lease)
	}
	a.kv.logger.Debug("Renewed the OpenBao token",
		slog.String("resolver", a.kv.name),
		slog.Int64("lease_seconds", resp.Auth.LeaseDuration),
	)
	return nil
}

func (a *appRoleAuth) store(tok string, leaseSeconds int64, renewable bool) {
	a.cached = tok
	a.renewable = renewable
	a.refreshAt, a.expiresAt = time.Time{}, time.Time{}
	if leaseSeconds > 0 {
		lease := time.Duration(leaseSeconds) * time.Second
		now := a.now()
		a.refreshAt = now.Add(time.Duration(float64(lease) * renewFraction))
		a.expiresAt = now.Add(lease)
	}
}

// refreshContext bounds an early refresh, made while the cached token is still
// valid, to half of the caller's remaining time. A stalled refresh then leaves
// time for the request the cached token serves.
func refreshContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Until(deadline)/2)
}

type tokenRead struct {
	generation *string
	done       chan struct{}
	token      string
	err        error
}

// Even a regular file can live on a stalled mount. Share the pending read
// so repeated timeouts cannot accumulate blocked workers. Only a live caller
// can publish the result to the current cache generation.
func (a *credentialReader) readWithContext(ctx context.Context, generation *string) (string, error) {
	if ctx.Done() == nil {
		return a.readToken()
	}
	a.mu.Lock()
	read := a.pending
	if read == nil {
		read = &tokenRead{generation: generation, done: make(chan struct{})}
		a.pending = read
		go func() {
			read.token, read.err = a.readToken()
			a.mu.Lock()
			a.pending = nil
			close(read.done)
			a.mu.Unlock()
		}()
	}
	a.mu.Unlock()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-read.done:
		if read.generation != generation {
			// A caller that raced invalidation may wait for an older read,
			// but must never install that read in the new generation.
			return "", errObsoleteRead
		}
		return read.token, read.err
	}
}
