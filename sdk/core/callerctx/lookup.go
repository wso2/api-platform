/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package callerctx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	sdkutils "github.com/wso2/api-platform/sdk/core/utils"
)

const (
	maxBodyBytes       = 64 << 10
	errorCacheTTL      = 5 * time.Second
	errorCacheEntries  = 1000
	maxInFlightPerKM   = 32
	maxInFlightProcess = 256
	breakerThreshold   = 5
	breakerOpenFor     = 5 * time.Second
	maxIDBytes         = 256
)

// PartyLookup is the lookup table for one party.
type PartyLookup struct {
	IDClaim       []string          // path from the token root, e.g. [sub] or [act sub]
	NotFoundMeans policy.CallerType // unknown | user | application
}

// LookupAuthType is how the gateway authenticates to the registry.
type LookupAuthType string

// Registry authentication types.
const (
	LookupAuthNone              LookupAuthType = "none"
	LookupAuthBearer            LookupAuthType = "bearer"
	LookupAuthClientCredentials LookupAuthType = "client_credentials"
)

// LookupAuth is how the gateway authenticates to the registry. Token and ClientSecret are
// secrets: String, GoString, LogValue and MarshalJSON print them as "[redacted]", so logging
// or dumping a compiled configuration does not leak them.
type LookupAuth struct {
	Type         LookupAuthType
	Token        string
	TokenURL     string
	ClientID     string
	ClientSecret string
	Scope        string
	// Resource (RFC 8707) and Audience (Auth0 and similar) name the API the lookup token is for.
	// Sent only when set. Some IdPs issue registry permissions only for a named resource.
	Resource string
	Audience string
}

// redactedText replaces a secret in every printed form of LookupAuth.
const redactedText = "[redacted]"

// lookupAuthFields has LookupAuth's fields and none of its methods, so printing it does not
// recurse into String, GoString or MarshalJSON.
type lookupAuthFields LookupAuth

func (a LookupAuth) redacted() lookupAuthFields {
	if a.Token != "" {
		a.Token = redactedText
	}
	if a.ClientSecret != "" {
		a.ClientSecret = redactedText
	}
	return lookupAuthFields(a)
}

// String prints the fields with the secrets redacted.
func (a LookupAuth) String() string { return fmt.Sprintf("%+v", a.redacted()) }

// GoString prints the %#v form with the secrets redacted.
func (a LookupAuth) GoString() string {
	return "callerctx.LookupAuth" + fmt.Sprintf("%#v", a.redacted())[len("callerctx.lookupAuthFields"):]
}

// LogValue logs the fields with the secrets redacted.
func (a LookupAuth) LogValue() slog.Value {
	r := a.redacted()
	return slog.GroupValue(
		slog.String("type", string(r.Type)), slog.String("token", r.Token),
		slog.String("tokenUrl", r.TokenURL), slog.String("clientId", r.ClientID),
		slog.String("clientSecret", r.ClientSecret), slog.String("scope", r.Scope),
		slog.String("resource", r.Resource), slog.String("audience", r.Audience),
	)
}

// MarshalJSON encodes the fields with the secrets redacted.
func (a LookupAuth) MarshalJSON() ([]byte, error) { return json.Marshal(a.redacted()) }

// LookupConfig is the compiled caller.lookup table plus its runtime state (caches, breaker).
// The runtime belongs to the compiled object, so two configs never share entries (S8).
type LookupConfig struct {
	Enabled          bool
	URL              string
	Subject          *PartyLookup
	Actor            *PartyLookup
	FoundMeans       policy.CallerType // the type every 200 gives: user | agent | application
	Auth             LookupAuth
	Timeout          time.Duration
	CacheTTL         time.Duration
	NegativeCacheTTL time.Duration
	MaxEntries       int

	rt *lookupRuntime
}

func (c *compiler) lookup(raw any) (*LookupConfig, error) {
	const f = "caller.lookup"
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, c.fail(f, "must be a table")
	}
	if err := c.onlyKeys(f, m, "enabled", "url", "subject", "actor", "foundMeans",
		"auth", "timeout", "cacheTtl", "negativeCacheTtl", "maxEntries"); err != nil {
		return nil, err
	}
	lc := &LookupConfig{}
	if v, present := m["enabled"]; present {
		b, ok := v.(bool)
		if !ok {
			return nil, c.fail(f+".enabled", "must be a boolean")
		}
		lc.Enabled = b
	}
	var err error
	if lc.Subject, err = c.partyLookup(f+".subject", m["subject"], []string{"sub"}); err != nil {
		return nil, err
	}
	if lc.Actor, err = c.partyLookup(f+".actor", m["actor"], []string{"act", "sub"}); err != nil {
		return nil, err
	}
	if lc.Enabled && lc.Subject == nil && lc.Actor == nil {
		return nil, c.fail(f, "enabled with neither subject nor actor")
	}
	// The whole table is validated even when disabled, so a mistake does not surface only when
	// the lookup is switched on. A disabled lookup may omit url and auth; what is present must
	// still be valid.
	if u, present := m["url"]; present || lc.Enabled {
		s, _ := u.(string)
		if err := c.validateEndpoint(f+".url", s, true); err != nil {
			return nil, err
		}
		lc.URL = s
	}

	// foundMeans is required when enabled and, like every other key, checked when present.
	if fm, present := m["foundMeans"]; present || lc.Enabled {
		s, _ := fm.(string)
		t := policy.CallerType(s)
		if t != policy.CallerTypeUser && t != policy.CallerTypeAgent && t != policy.CallerTypeApplication {
			return nil, c.fail(f+".foundMeans", "must be one of user, agent, application")
		}
		lc.FoundMeans = t
	}
	if lc.Auth, err = c.lookupAuth(m["auth"]); err != nil {
		return nil, err
	}
	if lc.Timeout, err = c.duration(f+".timeout", m["timeout"], defaultTimeout, 50*time.Millisecond, 2*time.Second); err != nil {
		return nil, err
	}
	if lc.CacheTTL, err = c.duration(f+".cacheTtl", m["cacheTtl"], 10*time.Minute, 10*time.Second, 24*time.Hour); err != nil {
		return nil, err
	}
	if lc.NegativeCacheTTL, err = c.duration(f+".negativeCacheTtl", m["negativeCacheTtl"], time.Minute, 0, 24*time.Hour); err != nil {
		return nil, err
	}
	lc.MaxEntries = 10000
	if v, present := m["maxEntries"]; present {
		n, ok := asInt(v)
		if !ok || n < 100 || n > 1_000_000 {
			return nil, c.fail(f+".maxEntries", "must be an integer between 100 and 1000000")
		}
		lc.MaxEntries = int(n)
	}
	if lc.Enabled {
		lc.rt = newLookupRuntime(c.km, lc)
	}
	return lc, nil
}

// partyLookup compiles a subject or actor lookup table. defaultID is the idClaim used when the
// table sets none: $.sub for the subject, $.act.sub for the actor.
func (c *compiler) partyLookup(field string, raw any, defaultID []string) (*PartyLookup, error) {
	if raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, c.fail(field, "must be a table")
	}
	if err := c.onlyKeys(field, m, "idClaim", "notFoundMeans"); err != nil {
		return nil, err
	}
	p := &PartyLookup{IDClaim: defaultID, NotFoundMeans: policy.CallerTypeUnknown}
	if v, present := m["idClaim"]; present {
		path, err := c.path(field+".idClaim", v)
		if err != nil {
			return nil, err
		}
		p.IDClaim = path
	}
	if v, present := m["notFoundMeans"]; present {
		s, _ := v.(string)
		t := policy.CallerType(s)
		if t != policy.CallerTypeUnknown && t != policy.CallerTypeUser && t != policy.CallerTypeApplication {
			return nil, c.fail(field+".notFoundMeans", "must be one of unknown, user, application")
		}
		p.NotFoundMeans = t
	}
	return p, nil
}

func (c *compiler) lookupAuth(raw any) (LookupAuth, error) {
	const f = "caller.lookup.auth"
	a := LookupAuth{Type: LookupAuthNone}
	if raw == nil {
		return a, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return a, c.fail(f, "must be a table")
	}
	if v, present := m["type"]; present {
		t, ok := v.(string)
		if !ok {
			return a, c.fail(f+".type", "must be one of none, bearer, client_credentials")
		}
		if t != "" {
			a.Type = LookupAuthType(t)
		}
	}
	// Each type takes only its own keys: a key of another type would be accepted and ignored.
	var keys []string
	switch a.Type {
	case LookupAuthNone:
		keys = []string{"type"}
	case LookupAuthBearer:
		keys = []string{"type", "token"}
	case LookupAuthClientCredentials:
		keys = []string{"type", "tokenUrl", "clientId", "clientSecret", "scope", "resource", "audience"}
	default:
		return a, c.fail(f+".type", "must be one of none, bearer, client_credentials")
	}
	if err := c.onlyKeys(f, m, keys...); err != nil {
		return a, err
	}
	for _, k := range keys {
		if v, present := m[k]; present {
			if _, ok := v.(string); !ok {
				return a, c.fail(f+"."+k, "must be a string")
			}
		}
	}
	str := func(k string) string { s, _ := m[k].(string); return s }
	switch a.Type {
	case LookupAuthNone:
	case LookupAuthBearer:
		a.Token = str("token")
		if strings.TrimSpace(a.Token) == "" {
			return a, c.fail(f+".token", "required for bearer")
		}
	case LookupAuthClientCredentials:
		a.TokenURL, a.ClientID, a.ClientSecret, a.Scope = str("tokenUrl"), str("clientId"), str("clientSecret"), str("scope")
		if a.ClientID == "" || a.ClientSecret == "" {
			return a, c.fail(f, "client_credentials requires tokenUrl, clientId and clientSecret")
		}
		if err := c.validateEndpoint(f+".tokenUrl", a.TokenURL, false); err != nil {
			return a, err
		}
		a.Resource, a.Audience = str("resource"), str("audience")
		if a.Resource != "" {
			if u, err := url.Parse(a.Resource); err != nil || !u.IsAbs() || u.Fragment != "" {
				return a, c.fail(f+".resource", "must be an absolute URI without a fragment")
			}
		}
		if len(a.Audience) > 512 || strings.ContainsAny(a.Audience, "\r\n") {
			return a, c.fail(f+".audience", "must be a single line of at most 512 characters")
		}
	default:
		return a, c.fail(f+".type", "must be one of none, bearer, client_credentials")
	}
	return a, nil
}

// ---- runtime ----

var processInFlight atomic.Int32

// paramIsolationActive is policy.ParamIsolationActive; a test replaces it to exercise S17,
// because the engine's own flag can be set only once per process.
var paramIsolationActive = policy.ParamIsolationActive

// Observer receives the signals the engine turns into metrics (D16). Every field is optional.
// Labels are key-manager and policy names from operator configuration, and closed outcome sets.
type Observer struct {
	// LookupDuration is called once per remote registry call; outcome is LookupFetched,
	// LookupNotFound, LookupError or LookupTimeout.
	LookupDuration func(keyManager string, outcome policy.LookupOutcome, d time.Duration)
	// BreakerChanged is called when a key manager's lookup breaker opens or closes.
	BreakerChanged func(keyManager string, open bool)
	// ConfigInvalid is called when a policy compiles a key manager's caller block, with
	// invalid=true when the key manager is refused (D14, D18).
	ConfigInvalid func(policyName, keyManager string, invalid bool)
	// CacheEvicted is called when the lookup cache drops n unexpired answers to make room:
	// lookup.maxEntries is too small for the number of distinct callers.
	CacheEvicted func(keyManager string, n int)
}

var observer atomic.Pointer[Observer]

// SetObserver installs the engine's observer. The first call wins; later calls are ignored
// and logged.
func SetObserver(o Observer) {
	if !observer.CompareAndSwap(nil, &o) {
		slog.Warn("callerctx: SetObserver called more than once; ignored")
	}
}

func observe(km string, outcome policy.LookupOutcome, d time.Duration) {
	if p := observer.Load(); p != nil && p.LookupDuration != nil {
		p.LookupDuration(km, outcome, d)
	}
}

func observeBreaker(km string, open bool) {
	if p := observer.Load(); p != nil && p.BreakerChanged != nil {
		p.BreakerChanged(km, open)
	}
}

// ReportConfig is called by an auth policy after it decides whether a key manager's caller
// block is usable, so the engine can expose policy_engine_caller_config_invalid.
func ReportConfig(policyName, keyManager string, invalid bool) {
	if p := observer.Load(); p != nil && p.ConfigInvalid != nil {
		p.ConfigInvalid(policyName, keyManager, invalid)
	}
}

type answer struct {
	typ     policy.CallerType // for fetched: the mapped type; for not_found: "" (notFoundMeans applies)
	outcome policy.LookupOutcome
}

type lookupRuntime struct {
	km  string
	cfg *LookupConfig

	good *ttlLRU[answer] // fetched and not_found
	bad  *ttlLRU[answer] // error and timeout, 5 s

	inFlight atomic.Int32
	flights  flightGroup[answer]

	// Breaker: closed -> open (breakerUntil) -> half-open (one probe) -> closed or open again.
	mu           sync.Mutex
	failures     int       // consecutive error/timeout outcomes while closed
	breakerOpen  bool      // open or half-open (reported open)
	breakerUntil time.Time // end of the open window
	probing      atomic.Bool
	lastWarn     time.Time

	tokenMu      sync.Mutex
	token        string
	tokenExpires time.Time
	tokenFailAt  time.Time
	tokenFlights flightGroup[string]
}

func newLookupRuntime(km string, cfg *LookupConfig) *lookupRuntime {
	good := newTTLLRU[answer](cfg.MaxEntries)
	good.onEvict = func(n int) {
		if p := observer.Load(); p != nil && p.CacheEvicted != nil {
			p.CacheEvicted(km, n)
		}
	}
	return &lookupRuntime{
		km:   km,
		cfg:  cfg,
		good: good,
		bad:  newTTLLRU[answer](errorCacheEntries),
	}
}

// Finish clones the derived caller and runs step 7 (the lookup). It is called on every request
// after every token check has passed. cfg may be nil.
func Finish(ctx context.Context, d *Derived, cfg *Config) *policy.CallerContext {
	if d == nil || d.Caller == nil {
		u := policy.UnknownCaller()
		return &u
	}
	c := d.Caller.Clone()
	if cfg == nil || cfg.Lookup == nil || !cfg.Lookup.Enabled {
		return c
	}
	lc := cfg.Lookup
	wantSubject := lc.Subject != nil && c.SubjectType == policy.CallerTypeUnknown
	wantActor := lc.Actor != nil && c.Actor != nil && !c.Actor.Malformed &&
		c.Actor.Type == policy.CallerTypeUnknown && c.Actor.Lookup == policy.LookupNone
	if !wantSubject && !wantActor {
		return c
	}
	if !paramIsolationActive() {
		if wantSubject {
			c.SubjectLookup = policy.LookupDisabled
		}
		if wantActor {
			c.Actor.Lookup = policy.LookupDisabled
		}
		return c
	}

	ctx, cancel := context.WithTimeout(ctx, lc.Timeout)
	defer cancel()
	var wg sync.WaitGroup
	var subj, act answer
	if wantSubject {
		if validID(d.subjectID) {
			wg.Add(1)
			go func() { defer wg.Done(); subj = lc.rt.resolve(ctx, d.subjectID) }()
		} else {
			subj = answer{outcome: policy.LookupError}
		}
	}
	if wantActor {
		if validID(d.actorID) {
			wg.Add(1)
			go func() { defer wg.Done(); act = lc.rt.resolve(ctx, d.actorID) }()
		} else {
			act = answer{outcome: policy.LookupError}
		}
	}
	wg.Wait()
	if wantSubject {
		c.SubjectLookup = subj.outcome
		c.SubjectType, c.SubjectTypeSource = applyAnswer(subj, lc.Subject.NotFoundMeans)
	}
	if wantActor {
		c.Actor.Lookup = act.outcome
		c.Actor.Type, c.Actor.TypeSource = applyAnswer(act, lc.Actor.NotFoundMeans)
	}
	return c
}

func applyAnswer(a answer, notFoundMeans policy.CallerType) (policy.CallerType, policy.TypeSource) {
	switch a.outcome {
	case policy.LookupFetched, policy.LookupHit:
		if a.typ == "" || a.typ == policy.CallerTypeUnknown {
			return policy.CallerTypeUnknown, policy.TypeSourceNone
		}
		return a.typ, policy.TypeSourceLookup
	case policy.LookupNotFound:
		if notFoundMeans == policy.CallerTypeUnknown || notFoundMeans == "" {
			return policy.CallerTypeUnknown, policy.TypeSourceNone
		}
		return notFoundMeans, policy.TypeSourceLookupNotFound
	}
	return policy.CallerTypeUnknown, policy.TypeSourceNone
}

// validID enforces S6.
func validID(id string) bool {
	if id == "" || len(id) > maxIDBytes || !utf8.ValidString(id) {
		return false
	}
	if strings.Trim(id, ". \t") == "" {
		return false
	}
	for _, r := range id {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func (rt *lookupRuntime) resolve(ctx context.Context, id string) answer {
	if a, ok := rt.good.get(id); ok {
		if a.outcome == policy.LookupFetched {
			a.outcome = policy.LookupHit
		}
		return a
	}
	if a, ok := rt.bad.get(id); ok {
		return a
	}
	admitted, probe := rt.breakerAdmit()
	if !admitted {
		return answer{outcome: policy.LookupBreakerOpen}
	}
	ch := rt.flights.do(id, func() answer {
		if rt.inFlight.Add(1) > maxInFlightPerKM {
			rt.inFlight.Add(-1)
			return answer{outcome: policy.LookupShed}
		}
		defer rt.inFlight.Add(-1)
		if processInFlight.Add(1) > maxInFlightProcess {
			processInFlight.Add(-1)
			return answer{outcome: policy.LookupShed}
		}
		defer processInFlight.Add(-1)
		// Detached from the requesting client so its disconnect does not fail the waiters.
		fctx, cancel := context.WithTimeout(context.Background(), rt.cfg.Timeout)
		defer cancel()
		a := rt.fetch(fctx, id)
		rt.record(id, a)
		return a
	})
	if probe {
		// The probe's outcome decides the breaker even if this request stops waiting: the
		// shared call always completes (it has its own deadline), so the probe always settles.
		shared, settled := ch, make(chan answer, 1)
		go func() {
			a := <-shared
			rt.probeDone(a.outcome)
			settled <- a
		}()
		ch = settled
	}
	select {
	case a := <-ch:
		return a
	case <-ctx.Done():
		return answer{outcome: policy.LookupTimeout}
	}
}

func (rt *lookupRuntime) record(id string, a answer) {
	switch a.outcome {
	case policy.LookupFetched:
		rt.good.set(id, a, rt.cfg.CacheTTL)
		rt.breakerSuccess()
	case policy.LookupNotFound:
		if rt.cfg.NegativeCacheTTL > 0 {
			rt.good.set(id, a, rt.cfg.NegativeCacheTTL)
		}
		rt.breakerSuccess()
	case policy.LookupError, policy.LookupTimeout:
		rt.bad.set(id, a, errorCacheTTL)
		rt.breakerFailure(string(a.outcome))
	}
}

// breakerAdmit decides whether a remote call may start. While the breaker is closed every call
// may. During the open window none may. After it, exactly one caller is admitted as the probe
// (half-open); the rest keep getting breaker_open until the probe settles.
func (rt *lookupRuntime) breakerAdmit() (admitted, probe bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !rt.breakerOpen {
		return true, false
	}
	if time.Now().Before(rt.breakerUntil) {
		return false, false
	}
	if rt.probing.CompareAndSwap(false, true) {
		return true, true
	}
	return false, false
}

// probeDone settles the half-open probe: fetched or not_found closes the breaker; any other
// outcome opens it for another window.
func (rt *lookupRuntime) probeDone(outcome policy.LookupOutcome) {
	ok := outcome == policy.LookupFetched || outcome == policy.LookupNotFound
	rt.mu.Lock()
	if ok {
		rt.breakerOpen, rt.failures = false, 0
	} else {
		rt.breakerUntil = time.Now().Add(breakerOpenFor)
	}
	rt.probing.Store(false)
	rt.mu.Unlock()
	if ok {
		slog.Info("callerctx: registry lookup breaker closed", "key_manager", rt.km)
		observeBreaker(rt.km, false)
	} else {
		slog.Warn("callerctx: registry lookup probe failed; breaker stays open", "key_manager", rt.km, "outcome", string(outcome), "open_for", breakerOpenFor)
	}
}

func (rt *lookupRuntime) breakerSuccess() {
	rt.mu.Lock()
	if !rt.breakerOpen {
		rt.failures = 0
	}
	rt.mu.Unlock()
}

func (rt *lookupRuntime) breakerFailure(outcome string) {
	rt.mu.Lock()
	now := time.Now()
	opened := false
	if !rt.breakerOpen { // while open, only the probe moves the breaker
		rt.failures++
		if rt.failures >= breakerThreshold {
			rt.breakerOpen, rt.breakerUntil, rt.failures = true, now.Add(breakerOpenFor), 0
			opened = true
		}
	}
	warn := now.Sub(rt.lastWarn) >= 30*time.Second
	if warn || opened {
		rt.lastWarn = now
	}
	rt.mu.Unlock()
	if opened {
		slog.Warn("callerctx: registry lookup breaker open", "key_manager", rt.km, "outcome", outcome, "open_for", breakerOpenFor)
		observeBreaker(rt.km, true)
	} else if warn {
		slog.Warn("callerctx: registry lookup failed", "key_manager", rt.km, "outcome", outcome)
	}
}

func lookupClient() *http.Client {
	base := sdkutils.SharedHTTPClient()
	if base == nil {
		return nil
	}
	c := *base
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func (rt *lookupRuntime) fetch(ctx context.Context, id string) answer {
	start := time.Now()
	a := rt.doFetch(ctx, id)
	outcome := a.outcome
	if outcome != policy.LookupFetched && outcome != policy.LookupNotFound && outcome != policy.LookupTimeout {
		outcome = policy.LookupError
	}
	observe(rt.km, outcome, time.Since(start))
	return a
}

func (rt *lookupRuntime) doFetch(ctx context.Context, id string) answer {
	client := lookupClient()
	if client == nil {
		return answer{outcome: policy.LookupError}
	}
	target := strings.Replace(rt.cfg.URL, "{id}", url.PathEscape(id), 1)
	if !strings.HasPrefix(target, "https://") {
		return answer{outcome: policy.LookupError}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return answer{outcome: policy.LookupError}
	}
	req.Header.Set("Accept", "application/json")
	var usedToken string
	switch rt.cfg.Auth.Type {
	case LookupAuthBearer:
		req.Header.Set("Authorization", "Bearer "+rt.cfg.Auth.Token)
	case LookupAuthClientCredentials:
		tok, err := rt.credentialToken(ctx, client)
		if err != nil {
			return timeoutOr(ctx, policy.LookupError)
		}
		usedToken = tok
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := client.Do(req)
	if err != nil {
		return timeoutOr(ctx, policy.LookupError)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized && usedToken != "" {
		// The registry rejected the cached token (revoked or rotated): drop it so the next
		// lookup fetches a fresh one instead of failing until the old one would have expired.
		rt.dropToken(usedToken)
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
		return answer{outcome: policy.LookupNotFound}
	case http.StatusOK:
	default:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
		return answer{outcome: policy.LookupError}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return timeoutOr(ctx, policy.LookupError)
	}
	if len(body) > maxBodyBytes {
		return answer{outcome: policy.LookupError}
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return answer{outcome: policy.LookupError}
	}
	return answer{typ: rt.cfg.FoundMeans, outcome: policy.LookupFetched}
}

func timeoutOr(ctx context.Context, o policy.LookupOutcome) answer {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return answer{outcome: policy.LookupTimeout}
	}
	return answer{outcome: o}
}

var errTokenFetch = errors.New("lookup credential fetch failed")

// tokenFetchTimeout bounds one client_credentials token request, independent of the
// lookup timeout of the request that triggered it.
const tokenFetchTimeout = 5 * time.Second

// maxTokenTTL caps how long a fetched lookup token is reused, whatever expires_in says.
const maxTokenTTL = 24 * time.Hour

// dropToken forgets the cached lookup token if it is still the one the registry rejected.
func (rt *lookupRuntime) dropToken(rejected string) {
	rt.tokenMu.Lock()
	defer rt.tokenMu.Unlock()
	if rt.token == rejected {
		rt.token, rt.tokenExpires = "", time.Time{}
	}
}

func (rt *lookupRuntime) credentialToken(ctx context.Context, client *http.Client) (string, error) {
	rt.tokenMu.Lock()
	if rt.token != "" && time.Now().Before(rt.tokenExpires) {
		t := rt.token
		rt.tokenMu.Unlock()
		return t, nil
	}
	if time.Since(rt.tokenFailAt) < errorCacheTTL {
		rt.tokenMu.Unlock()
		return "", errTokenFetch
	}
	rt.tokenMu.Unlock()
	ch := rt.tokenFlights.do("token", func() string {
		// Detached from the first lookup's deadline: a token endpoint slower than
		// lookup.timeout must not fail every fetch. Each waiter still gives up at its own
		// deadline (below), and the token is cached for the lookups that follow.
		tctx, cancel := context.WithTimeout(context.Background(), tokenFetchTimeout)
		defer cancel()
		tok, ttl, err := fetchClientCredentials(tctx, client, rt.cfg.Auth)
		rt.tokenMu.Lock()
		defer rt.tokenMu.Unlock()
		if err != nil {
			rt.tokenFailAt = time.Now()
			slog.Warn("callerctx: lookup auth token fetch failed", "key_manager", rt.km)
			return ""
		}
		rt.token, rt.tokenExpires = tok, time.Now().Add(ttl)
		return tok
	})
	select {
	case t := <-ch:
		if t == "" {
			return "", errTokenFetch
		}
		return t, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func fetchClientCredentials(ctx context.Context, client *http.Client, a LookupAuth) (string, time.Duration, error) {
	form := url.Values{"grant_type": {"client_credentials"}}
	if a.Scope != "" {
		form.Set("scope", a.Scope)
	}
	if a.Resource != "" {
		form.Set("resource", a.Resource)
	}
	if a.Audience != "" {
		form.Set("audience", a.Audience)
	}
	// S5: https only, independent of the destination guard and of compile-time validation.
	if !strings.HasPrefix(a.TokenURL, "https://") {
		return "", 0, errTokenFetch
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(url.QueryEscape(a.ClientID), url.QueryEscape(a.ClientSecret))
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil || len(body) > maxBodyBytes || resp.StatusCode != http.StatusOK {
		return "", 0, errTokenFetch
	}
	var tr struct {
		AccessToken string          `json:"access_token"`
		ExpiresIn   json.RawMessage `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tr); err != nil || tr.AccessToken == "" {
		return "", 0, errTokenFetch
	}
	return tr.AccessToken, tokenTTL(tr.ExpiresIn), nil
}

// tokenTTL turns a token response's expires_in (a number, or a numeric string as some
// servers send) into how long to reuse the token: half the lifetime early, at most 30 s
// early, and never longer than maxTokenTTL. A missing or malformed value means 60 s.
func tokenTTL(raw json.RawMessage) time.Duration {
	ttl := 60 * time.Second
	var num json.Number
	if len(raw) > 0 && raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			num = json.Number(strings.TrimSpace(s))
		}
	} else if len(raw) > 0 {
		_ = json.Unmarshal(raw, &num)
	}
	if n, err := num.Int64(); err == nil && n > 0 {
		if n > int64(maxTokenTTL/time.Second) {
			n = int64(maxTokenTTL / time.Second)
		}
		exp := time.Duration(n) * time.Second
		skew := exp / 2
		if skew > 30*time.Second {
			skew = 30 * time.Second
		}
		ttl = exp - skew
	}
	return ttl
}
