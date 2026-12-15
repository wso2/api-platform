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

// Package callerctx builds the caller context (user / agent / application, the act chain and
// the trust tier) from verified token claims and per-IdP operator rules. It is shared by
// jwt-auth, opaque-token-auth and mcp-auth.
// Design: gateway/spec/impls/4-agent-identity-delegation/spec.md.
package callerctx

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// Limits (S11).
const (
	maxRules       = 32
	maxConditions  = 8
	maxPathLen     = 8
	maxValues      = 64
	maxPatternLen  = 256
	defaultTimeout = 500 * time.Millisecond
)

var tierNamePattern = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// reservedTierName is what metrics and decisions report when no tier matched, so no tier may use it:
// a tier with this name would be counted together with "no tier".
const reservedTierName = "none"

// Condition is one test on one claim path, or a structural test (tiers only).
type Condition struct {
	Path            []string // from the token root
	Values          []string
	Pattern         *regexp.Regexp
	Present         bool
	ExternalActor   bool
	ExternalInChain bool
	Negate          bool // An explicitly false boolean test. Omission selects no test.
}

// Rule types a party when all its conditions hold. Paths are read from the token root.
type Rule struct {
	Type  policy.CallerType
	Match []Condition
}

// TypeMap types a party from one claim whose value names the type: subjectTypeMap and actorTypeMap.
type TypeMap struct {
	Path   []string                     // from the token root
	Values map[string]policy.CallerType // claim value -> type
}

// Tier names a trust tier when all its conditions hold.
type Tier struct {
	Name  string
	Match []Condition
}

// ActorFromClaims builds an actor from a claim when the token has no act (D19).
type ActorFromClaims struct {
	Claim []string // from the token root
	Match []Condition
}

// Config is one key manager's compiled caller block. Immutable after Compile.
type Config struct {
	KeyManager       string
	Digest           string
	SubjectTypeMap   *TypeMap // tried before SubjectTypeRules
	SubjectTypeRules []Rule
	ActorTypeMap     *TypeMap // tried before ActorTypeRules
	ActorTypeRules   []Rule
	Tiers            []Tier
	ActorFromClaims  *ActorFromClaims
}

// ConfigError reports a refused caller block. Field is a path such as
// "caller.subjectTypeRules[2].match[0].pattern"; the message never carries a configured value.
type ConfigError struct {
	KeyManager string
	Field      string
	Reason     string
}

func (e *ConfigError) Error() string {
	return fmt.Sprintf("key manager %q: invalid %s: %s", e.KeyManager, e.Field, e.Reason)
}

type compiler struct {
	km string
}

func (c *compiler) fail(field, format string, args ...any) error {
	return &ConfigError{KeyManager: c.km, Field: field, Reason: fmt.Sprintf(format, args...)}
}

// Digest returns a stable digest of a raw caller block, used to key caches and compiled objects.
// Two different blocks never share a digest: a block encoding/json cannot marshal (a NaN or
// infinite number) is digested from its Go-syntax form instead, which also sorts map keys.
// Compile refuses such a block anyway, so its digest only has to be distinct.
func Digest(raw any) string {
	b, err := json.Marshal(raw) // map keys are sorted by encoding/json
	if err != nil {
		b = []byte("unmarshalable:" + fmt.Sprintf("%#v", raw))
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// checkFinite refuses a NaN or infinite number anywhere in a raw block. TOML allows nan and
// inf; no caller setting means anything with them, and they would break the block's digest.
func (c *compiler) checkFinite(field string, v any) error {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return c.fail(field, "must be a finite number")
		}
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return c.fail(field, "must be a finite number")
		}
	case map[string]any:
		for k, e := range x {
			if err := c.checkFinite(field+"."+k, e); err != nil {
				return err
			}
		}
	case []any:
		for i, e := range x {
			if err := c.checkFinite(fmt.Sprintf("%s[%d]", field, i), e); err != nil {
				return err
			}
		}
	}
	return nil
}

// Compile validates and compiles a raw caller block (a map from config). A nil raw block
// returns (nil, nil): the key manager has no caller rules.
func Compile(keyManager string, raw any) (*Config, error) {
	if raw == nil {
		return nil, nil
	}
	c := &compiler{km: keyManager}
	if err := c.checkFinite("caller", raw); err != nil {
		return nil, err
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, c.fail("caller", "must be a table")
	}
	if err := c.onlyKeys("caller", m, "subjectTypeMap", "subjectTypeRules", "actorTypeMap", "actorTypeRules", "trustTiers", "actorFromClaims"); err != nil {
		return nil, err
	}
	cfg := &Config{KeyManager: keyManager, Digest: Digest(raw)}
	var err error
	if cfg.SubjectTypeMap, err = c.typeMap("caller.subjectTypeMap", m["subjectTypeMap"]); err != nil {
		return nil, err
	}
	if cfg.SubjectTypeRules, err = c.rules("caller.subjectTypeRules", m["subjectTypeRules"]); err != nil {
		return nil, err
	}
	if cfg.ActorTypeMap, err = c.typeMap("caller.actorTypeMap", m["actorTypeMap"]); err != nil {
		return nil, err
	}
	if cfg.ActorTypeRules, err = c.rules("caller.actorTypeRules", m["actorTypeRules"]); err != nil {
		return nil, err
	}
	if cfg.Tiers, err = c.tiers("caller.trustTiers", m["trustTiers"]); err != nil {
		return nil, err
	}
	if v, present := m["actorFromClaims"]; present {
		if cfg.ActorFromClaims, err = c.actorFromClaims(v); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

func (c *compiler) onlyKeys(field string, m map[string]any, allowed ...string) error {
	ok := map[string]bool{}
	for _, a := range allowed {
		ok[a] = true
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !ok[k] {
			return c.fail(field+"."+k, "unknown key")
		}
	}
	return nil
}

func asList(v any) ([]any, bool) {
	switch l := v.(type) {
	case []any:
		return l, true
	case []map[string]any:
		out := make([]any, len(l))
		for i := range l {
			out[i] = l[i]
		}
		return out, true
	case []string:
		out := make([]any, len(l))
		for i := range l {
			out[i] = l[i]
		}
		return out, true
	}
	return nil, false
}

func (c *compiler) rules(field string, raw any) ([]Rule, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := asList(raw)
	if !ok {
		return nil, c.fail(field, "must be a list")
	}
	if len(list) > maxRules {
		return nil, c.fail(field, "more than %d rules", maxRules)
	}
	out := make([]Rule, 0, len(list))
	for i, item := range list {
		f := fmt.Sprintf("%s[%d]", field, i)
		m, ok := item.(map[string]any)
		if !ok {
			return nil, c.fail(f, "must be a table")
		}
		if err := c.onlyKeys(f, m, "type", "match"); err != nil {
			return nil, err
		}
		s, _ := m["type"].(string)
		t := policy.CallerType(s)
		if t != policy.CallerTypeUser && t != policy.CallerTypeAgent && t != policy.CallerTypeApplication {
			return nil, c.fail(f+".type", "must be one of user, agent, application")
		}
		r := Rule{Type: t}
		conds, err := c.conditions(f+".match", m["match"], false)
		if err != nil {
			return nil, err
		}
		r.Match = conds
		out = append(out, r)
	}
	return out, nil
}

// typeMap compiles subjectTypeMap or actorTypeMap: a claim path and, for each type, the claim values
// that mean it. A value may mean only one type, and at least one list is required.
func (c *compiler) typeMap(field string, raw any) (*TypeMap, error) {
	if raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, c.fail(field, "must be a table")
	}
	if err := c.onlyKeys(field, m, "claim", "agent", "application", "user"); err != nil {
		return nil, err
	}
	if m["claim"] == nil {
		return nil, c.fail(field+".claim", "is required")
	}
	path, err := c.path(field+".claim", m["claim"])
	if err != nil {
		return nil, err
	}
	tm := &TypeMap{Path: path, Values: map[string]policy.CallerType{}}
	for _, typ := range []policy.CallerType{policy.CallerTypeAgent, policy.CallerTypeApplication, policy.CallerTypeUser} {
		raw, present := m[string(typ)]
		if !present {
			continue
		}
		vals, ok := asList(raw)
		if !ok || len(vals) == 0 || len(vals) > maxValues {
			return nil, c.fail(field+"."+string(typ), "must be a list of 1 to %d strings", maxValues)
		}
		for _, v := range vals {
			s, ok := v.(string)
			if !ok || s == "" {
				return nil, c.fail(field+"."+string(typ), "must be non-empty strings")
			}
			if _, dup := tm.Values[s]; dup {
				return nil, c.fail(field+"."+string(typ), "a value is listed under two types, or twice")
			}
			tm.Values[s] = typ
		}
	}
	if len(tm.Values) == 0 {
		return nil, c.fail(field, "needs at least one of agent, application, user")
	}
	return tm, nil
}

func (c *compiler) tiers(field string, raw any) ([]Tier, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := asList(raw)
	if !ok {
		return nil, c.fail(field, "must be a list")
	}
	if len(list) > maxRules {
		return nil, c.fail(field, "more than %d tiers", maxRules)
	}
	seen := map[string]bool{}
	out := make([]Tier, 0, len(list))
	for i, item := range list {
		f := fmt.Sprintf("%s[%d]", field, i)
		m, ok := item.(map[string]any)
		if !ok {
			return nil, c.fail(f, "must be a table")
		}
		if err := c.onlyKeys(f, m, "name", "match"); err != nil {
			return nil, err
		}
		name, _ := m["name"].(string)
		if !tierNamePattern.MatchString(name) {
			return nil, c.fail(f+".name", "must match %s", tierNamePattern)
		}
		if name == reservedTierName {
			return nil, c.fail(f+".name", "%q is reserved: metrics and decisions use it for a caller that matched no tier", reservedTierName)
		}
		if seen[name] {
			return nil, c.fail(f+".name", "duplicate tier name")
		}
		seen[name] = true
		conds, err := c.conditions(f+".match", m["match"], true)
		if err != nil {
			return nil, err
		}
		out = append(out, Tier{Name: name, Match: conds})
	}
	return out, nil
}

func (c *compiler) conditions(field string, raw any, tier bool) ([]Condition, error) {
	list, ok := asList(raw)
	if !ok || len(list) == 0 {
		return nil, c.fail(field, "must be a list of 1 to %d conditions", maxConditions)
	}
	if len(list) > maxConditions {
		return nil, c.fail(field, "more than %d conditions", maxConditions)
	}
	out := make([]Condition, 0, len(list))
	for i, item := range list {
		f := fmt.Sprintf("%s[%d]", field, i)
		m, ok := item.(map[string]any)
		if !ok {
			return nil, c.fail(f, "must be a table")
		}
		if err := c.onlyKeys(f, m, "claim", "values", "pattern", "present", "externalActor", "externalInChain"); err != nil {
			return nil, err
		}
		var cond Condition
		tests := 0
		if _, p := m["externalActor"]; p {
			tests++
		}
		if _, p := m["externalInChain"]; p {
			tests++
		}
		structural := tests > 0
		for _, k := range []string{"values", "pattern", "present"} {
			if _, p := m[k]; p {
				tests++
			}
		}
		if tests != 1 {
			return nil, c.fail(f, "must have exactly one of values, pattern, present, externalActor, externalInChain")
		}
		if structural {
			if !tier {
				return nil, c.fail(f, "externalActor and externalInChain are allowed in trustTiers only")
			}
			if _, p := m["claim"]; p {
				return nil, c.fail(f+".claim", "not allowed with externalActor or externalInChain")
			}
			key := "externalActor"
			if _, ok := m[key]; !ok {
				key = "externalInChain"
			}
			want, ok := m[key].(bool)
			if !ok {
				return nil, c.fail(f+"."+key, "must be a boolean")
			}
			cond.ExternalActor = key == "externalActor"
			cond.ExternalInChain = key == "externalInChain"
			cond.Negate = !want
			out = append(out, cond)
			continue
		}
		path, err := c.path(f+".claim", m["claim"])
		if err != nil {
			return nil, err
		}
		cond.Path = path
		switch {
		case m["values"] != nil:
			vals, ok := asList(m["values"])
			if !ok || len(vals) == 0 || len(vals) > maxValues {
				return nil, c.fail(f+".values", "must be a list of 1 to %d strings", maxValues)
			}
			for _, v := range vals {
				s, ok := v.(string)
				if !ok || s == "" {
					return nil, c.fail(f+".values", "must be non-empty strings")
				}
				cond.Values = append(cond.Values, s)
			}
		case m["pattern"] != nil:
			s, ok := m["pattern"].(string)
			if !ok || s == "" || len(s) > maxPatternLen {
				return nil, c.fail(f+".pattern", "must be a string of 1 to %d characters", maxPatternLen)
			}
			re, err := regexp.Compile(s)
			if err != nil {
				return nil, c.fail(f+".pattern", "not a valid RE2 expression")
			}
			cond.Pattern = re
		default:
			want, ok := m["present"].(bool)
			if !ok {
				return nil, c.fail(f+".present", "must be a boolean")
			}
			cond.Present = true
			cond.Negate = !want
		}
		out = append(out, cond)
	}
	return out, nil
}

// pathRule is the message for a claim path that parsePath refuses. It never quotes the value.
const pathRule = "must be a path from the token root such as $.sub_type, $.act.sub_type or " +
	"$['https://example.com/roles']: $ followed by 1 to 8 names; wildcards, filters, array " +
	"indexes and .. are not supported"

func (c *compiler) path(field string, raw any) ([]string, error) {
	s, ok := raw.(string)
	if !ok {
		return nil, c.fail(field, pathRule)
	}
	p, ok := parsePath(s)
	if !ok {
		return nil, c.fail(field, pathRule)
	}
	return p, nil
}

// parsePath parses the JSONPath subset used for claim paths: "$" followed by 1 to maxPathLen
// member names, each written .name (letters, digits, _ and -) or ['name'] / ["name"] (any
// characters but the quote). Everything else JSONPath allows is refused, so a path always
// names exactly one value.
func parsePath(s string) ([]string, bool) {
	if !strings.HasPrefix(s, "$") {
		return nil, false
	}
	var out []string
	i := 1
	for i < len(s) {
		var name string
		switch s[i] {
		case '.':
			j := i + 1
			for j < len(s) && isNameChar(s[j]) {
				j++
			}
			name = s[i+1 : j]
			i = j
		case '[':
			if i+1 >= len(s) || (s[i+1] != '\'' && s[i+1] != '"') {
				return nil, false
			}
			q := s[i+1]
			end := strings.IndexByte(s[i+2:], q)
			if end < 0 {
				return nil, false
			}
			name = s[i+2 : i+2+end]
			i = i + 2 + end + 1
			if i >= len(s) || s[i] != ']' {
				return nil, false
			}
			i++
		default:
			return nil, false
		}
		if name == "" {
			return nil, false
		}
		out = append(out, name)
		if len(out) > maxPathLen {
			return nil, false
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func isNameChar(b byte) bool {
	return b == '_' || b == '-' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func (c *compiler) actorFromClaims(raw any) (*ActorFromClaims, error) {
	const f = "caller.actorFromClaims"
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, c.fail(f, "must be a table")
	}
	if err := c.onlyKeys(f, m, "claim", "match"); err != nil {
		return nil, err
	}
	if m["claim"] == nil || m["match"] == nil {
		return nil, c.fail(f, "claim and match are both required")
	}
	path, err := c.path(f+".claim", m["claim"])
	if err != nil {
		return nil, err
	}
	conds, err := c.conditions(f+".match", m["match"], false)
	if err != nil {
		return nil, err
	}
	return &ActorFromClaims{Claim: path, Match: conds}, nil
}

// validateEndpoint enforces S5/S6 on url and tokenUrl: absolute https, no userinfo, query or
// fragment; with wantID, exactly one {id} that is a whole path segment.
func (c *compiler) validateEndpoint(field, s string, wantID bool) error {
	// url.Parse lowercases the scheme, but the runtime https-only checks compare the raw
	// string, so HTTPS:// would compile and then fail every call. Require it as written.
	if !strings.HasPrefix(s, "https://") {
		return c.fail(field, "must be an absolute https URL")
	}
	u, err := url.Parse(strings.ReplaceAll(s, "{id}", "ID"))
	if err != nil || u.Scheme != "https" || u.Host == "" || !u.IsAbs() {
		return c.fail(field, "must be an absolute https URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(s, "?#") {
		return c.fail(field, "must not have userinfo, query or fragment")
	}
	n := strings.Count(s, "{id}")
	if !wantID {
		if n != 0 {
			return c.fail(field, "must not contain {id}")
		}
		return nil
	}
	if n != 1 {
		return c.fail(field, "must contain {id} exactly once")
	}
	i := strings.Index(s, "{id}")
	before, after := s[:i], s[i+4:]
	if !strings.HasSuffix(before, "/") || (after != "" && !strings.HasPrefix(after, "/")) {
		return c.fail(field, "{id} must be a whole path segment")
	}
	if strings.Contains(before, "{") || strings.Contains(after, "{") {
		return c.fail(field, "unexpected template")
	}
	// {id} must be in the path, never the host: the host ends at the first "/" after the scheme.
	// Judge the template itself, not the parsed URL, where a literal "/ID" would pass for it.
	rest := strings.TrimPrefix(s, "https://")
	if slash := strings.Index(rest, "/"); slash < 0 || strings.Index(rest, "{id}") < slash {
		return c.fail(field, "{id} must be in the path")
	}
	return nil
}

func (c *compiler) duration(field string, raw any, def, min, max time.Duration) (time.Duration, error) {
	if raw == nil {
		return def, nil
	}
	s, ok := raw.(string)
	if !ok {
		return 0, c.fail(field, "must be a duration string")
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < min || d > max {
		return 0, c.fail(field, "must be a duration between %s and %s", min, max)
	}
	return d, nil
}

func asInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		if n == float64(int64(n)) {
			return int64(n), true
		}
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}
