/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the
 * License at http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-workspace-bff/internal/config"
)

func cookieTestServer() *Server {
	return &Server{cfg: &config.Config{
		Cookie: config.CookieConfig{
			SessionPrefix: "_ai_workspace_session_",
			StatePrefix:   "_ai_workspace_state_",
			Secure:        true,
			SameSite:      "lax",
		},
	}}
}

// A small token is written as two chunks, the same split the pre-chunking reader
// expects; every other chunk index is expired so a shrinking token leaves no stale
// trailing chunk. All cookies are scoped to the app's base path, so a host serving
// several portals under different prefixes never forwards this session to the others.
func TestSetSessionCookieScopedToBasePath(t *testing.T) {
	s := cookieTestServer()
	rec := httptest.NewRecorder()
	if err := s.setSessionCookie(rec, "jwt-value", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	cookies := rec.Result().Cookies()
	if len(cookies) != sessionMaxChunks {
		t.Fatalf("got %d cookies, want %d (2 chunks + expiries)", len(cookies), sessionMaxChunks)
	}
	for _, c := range cookies {
		if c.Path != "/ai-workspace/" {
			t.Errorf("cookie %q Path = %q, want %q", c.Name, c.Path, "/ai-workspace/")
		}
		if !c.HttpOnly || !c.Secure {
			t.Errorf("cookie %q must stay HttpOnly and Secure, got HttpOnly=%v Secure=%v",
				c.Name, c.HttpOnly, c.Secure)
		}
	}
	first, second := cookies[0], cookies[1]
	if first.Name != sessionChunkName(s.cfg.Cookie.SessionPrefix, 1) ||
		second.Name != sessionChunkName(s.cfg.Cookie.SessionPrefix, 2) {
		t.Fatalf("chunk names = %q, %q; want chunks 1 and 2", first.Name, second.Name)
	}
	if first.Value+second.Value != "jwt-value" || first.Value == "" || second.Value == "" {
		t.Fatalf("chunks = %q + %q, want two non-empty parts of the token", first.Value, second.Value)
	}
	for _, c := range cookies[2:] {
		if c.MaxAge >= 0 || c.Value != "" {
			t.Errorf("unused chunk %q not expired: MaxAge=%d Value=%q", c.Name, c.MaxAge, c.Value)
		}
	}
}

// A token that fits in two chunks is split at the same midpoint as the pre-chunking
// writer, so the old reader (which joins chunk 1 and chunk 2) reads it unchanged.
func TestSetSessionCookieTwoChunkSplitMatchesLegacyMidpoint(t *testing.T) {
	s := cookieTestServer()
	token := strings.Repeat("b", 4001) // odd length: the legacy split puts the extra byte first
	rec := httptest.NewRecorder()
	if err := s.setSessionCookie(rec, token, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	mid := (len(token) + 1) / 2
	if cookies[0].Value != token[:mid] || cookies[1].Value != token[mid:] {
		t.Fatalf("split = %d/%d bytes, want legacy %d/%d", len(cookies[0].Value), len(cookies[1].Value), mid, len(token)-mid)
	}
}

// A token larger than one chunk is split into consecutive chunks, each under the
// per-cookie limit, and reassembled exactly.
func TestSetSessionCookieRoundTripsMultiChunk(t *testing.T) {
	s := cookieTestServer()
	want := strings.Repeat("a", 2*sessionChunkSize+123) + ".payload.signature"
	rec := httptest.NewRecorder()
	if err := s.setSessionCookie(rec, want, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/", nil)
	written := 0
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge >= 0 && c.Value != "" {
			if len(c.Name)+len(c.Value) > 4096 {
				t.Fatalf("cookie %q is %d bytes, above the browser limit", c.Name, len(c.Name)+len(c.Value))
			}
			req.AddCookie(c)
			written++
		}
	}
	if written != 3 {
		t.Fatalf("token of %d bytes used %d chunks, want 3", len(want), written)
	}
	got, ok := s.tokenFromCookie(req)
	if !ok || got != want {
		t.Fatalf("tokenFromCookie() did not reassemble the token: ok=%v len=%d want len=%d", ok, len(got), len(want))
	}
}

// A token that needs more chunks than sessionMaxChunks fails with an error and writes
// no session cookie, instead of storing half a JWT.
func TestSetSessionCookieRejectsOversizedToken(t *testing.T) {
	s := cookieTestServer()
	rec := httptest.NewRecorder()
	tooBig := strings.Repeat("a", sessionChunkSize*sessionMaxChunks+1)
	if err := s.setSessionCookie(rec, tooBig, time.Now().Add(time.Hour)); err == nil {
		t.Fatal("setSessionCookie() = nil, want an error for a token above the chunk budget")
	}
	if n := len(rec.Result().Cookies()); n != 0 {
		t.Fatalf("oversized token wrote %d cookies, want none", n)
	}
}

// Without any session chunk cookie there is no token. Chunks are read in order and the
// first missing or empty index ends the token, so a gap cannot splice two tokens.
func TestTokenFromCookieWithoutChunks(t *testing.T) {
	s := cookieTestServer()
	if _, ok := s.tokenFromCookie(httptest.NewRequest("GET", "/", nil)); ok {
		t.Fatal("tokenFromCookie() = ok, want false with no session cookies")
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionChunkName(s.cfg.Cookie.SessionPrefix, 2), Value: "orphan"})
	if _, ok := s.tokenFromCookie(req); ok {
		t.Fatal("tokenFromCookie() = ok, want false when chunk 1 is missing")
	}
}

// Regression test for a login loop: a session cookie set at the origin root before the
// app moved under a base path can only be removed by expiring it at that same Path,
// because a browser keys a cookie by (name, domain, path). Clearing just the current
// Path left the old cookie alive, so /api/session kept reporting the stale session as
// authenticated while every proxied call 401'd — and logout could never break out of it.
func TestClearSessionCookieAlsoClearsLegacyRootPath(t *testing.T) {
	s := cookieTestServer()
	rec := httptest.NewRecorder()
	s.clearSessionCookie(rec)

	wantNames := map[string]bool{config.LegacyCookieName: true}
	for i := 1; i <= sessionMaxChunks; i++ {
		wantNames[sessionChunkName(s.cfg.Cookie.SessionPrefix, i)] = true
	}
	byPath := map[string]map[string]bool{"/ai-workspace/": {}, "/": {}}
	for _, c := range rec.Result().Cookies() {
		// This server has no state codec, so clearSessionCookie also sweeps any
		// sealed state cookies orphaned by a switch to store = "memory". They are
		// not part of what this test is about — see TestDeleteClearsTheStateCookies.
		if strings.HasPrefix(c.Name, s.cfg.Cookie.StatePrefix) {
			if c.MaxAge >= 0 {
				t.Errorf("orphan state cookie %q not expired: MaxAge=%d", c.Name, c.MaxAge)
			}
			continue
		}
		if !wantNames[c.Name] {
			t.Fatalf("unexpected cookie %q", c.Name)
		}
		if c.MaxAge >= 0 || c.Value != "" {
			t.Errorf("cookie %q at Path %q not expired: MaxAge=%d Value=%q", c.Name, c.Path, c.MaxAge, c.Value)
		}
		if _, ok := byPath[c.Path]; !ok {
			t.Fatalf("unexpected Path %q", c.Path)
		}
		byPath[c.Path][c.Name] = true
	}
	for _, path := range []string{"/ai-workspace/", "/"} {
		for name := range wantNames {
			if !byPath[path][name] {
				t.Errorf("missing expiry for cookie %q at Path %q (all Set-Cookie: %v)",
					name, path, rec.Result().Header["Set-Cookie"])
			}
		}
	}
}

// TestTxCookieReachesTheCallback pins the invariant whose violation fails every
// login with "oidc state mismatch": a browser sends a cookie only to paths at or
// below its Path attribute, so the login-transaction cookie's Path MUST cover the
// callback route. When it does not, the callback receives no transaction id at all —
// which looks exactly like a forged state, and the error names neither cookies nor
// paths.
func TestTxCookieReachesTheCallback(t *testing.T) {
	s := oidcRoutesTestServer(t, "https://localhost:9643/ai-workspace/api/auth/callback")

	callbackPath := s.path("/api/auth/callback")
	if !strings.HasPrefix(callbackPath, s.txCookiePath()) {
		t.Errorf("cookie Path %q does not cover callback path %q — the browser would not send it",
			s.txCookiePath(), callbackPath)
	}

	// set and clear must agree, or the deletion silently misses and the next login
	// reads a stale transaction id.
	recSet := httptest.NewRecorder()
	s.setTxCookie(recSet, "tx-123")
	recClear := httptest.NewRecorder()
	s.clearTxCookie(recClear)
	setCookie := recSet.Result().Cookies()[0]
	clearCookie := recClear.Result().Cookies()[0]
	if setCookie.Path != clearCookie.Path {
		t.Errorf("set Path %q != clear Path %q — the cookie would survive the clear",
			setCookie.Path, clearCookie.Path)
	}
	if !setCookie.HttpOnly || setCookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("tx cookie lost its HttpOnly/SameSite=Lax protection: %+v", setCookie)
	}
}
