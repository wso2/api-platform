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
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	sdkutils "github.com/wso2/api-platform/sdk/core/utils"
)

const thunderIss = "https://thunder.example.com/oauth2/token"

// parse turns a JSON literal into the generic map shape config and claims arrive in.
func parse(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("bad JSON %s: %v", s, err)
	}
	return m
}

func compile(t *testing.T, raw string) *Config {
	t.Helper()
	cfg, err := Compile("km", parse(t, raw))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return cfg
}

const thunderRules = `{
  "subject": [
    {"type": "agent", "match": [{"claim": "$.sub_type", "values": ["agent"]}]},
    {"type": "application", "match": [{"claim": "$.sub_type", "values": ["application"]}]}
  ],
  "trustTiers": [
    {"name": "external", "match": [{"externalInChain": true}]},
    {"name": "first-party", "match": [{"claim": "$.ouHandle", "values": ["internal"]}]}
  ]
}`

const auth0Rules = `{
  "subject": [
    {"type": "agent", "match": [{"claim": "$.sub_profile", "pattern": "(^| )ai_agent( |$)"}]},
    {"type": "user", "match": [{"claim": "$.sub_profile", "pattern": "(^| )user( |$)"}]}
  ],
  "actor": [
    {"type": "agent", "match": [{"claim": "$.act.sub_profile", "pattern": "(^| )ai_agent( |$)"}]}
  ]
}`

func TestWorkedExamples(t *testing.T) {
	thunder := compile(t, thunderRules)
	auth0 := compile(t, auth0Rules)
	entra := compile(t, `{
	  "actorFromClaims": {"claim": "$.azp", "match": [{"claim": "$.xms_act_fct", "pattern": "(^| )11( |$)"}]},
	  "actor": [{"type": "agent", "match": [{"claim": "$.xms_act_fct", "pattern": "(^| )11( |$)"}]}]
	}`)

	t.Run("E1 user without act", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u-alice"}`), thunder, thunderIss, "thunder").Caller
		if c.SubjectType != "unknown" || c.SubjectTypeSource != "none" || c.Delegated || c.DelegationDepth != 0 || c.KeyManager != "thunder" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("E2 agent own token", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"ag-travel","sub_type":"agent"}`), thunder, thunderIss, "thunder").Caller
		if c.SubjectType != "agent" || c.SubjectTypeSource != "claim" || c.Actor != nil {
			t.Fatalf("%+v", c)
		}
		Attach(&policy.AuthContext{Subject: "ag-travel"}, c)
		if c.Agent() != "ag-travel" || c.User() != "" {
			t.Fatal("Agent should be the subject")
		}
	})
	t.Run("E3 on behalf, actor untyped by claims", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u-alice","act":{"sub":"ag-travel"}}`), thunder, thunderIss, "thunder").Caller
		if c.Actor == nil || c.Actor.Subject != "ag-travel" || c.Actor.Type != "unknown" || c.DelegationDepth != 1 || !c.Delegated || c.Actor.External {
			t.Fatalf("%+v %+v", c, c.Actor)
		}
	})
	t.Run("E4 auth0 typed by claims", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"auth0|alice","sub_profile":"user","act":{"sub":"agt_7Hq","sub_profile":"service ai_agent","client_id":"c1"}}`), auth0, "https://tenant.auth0.com/", "auth0").Caller
		if c.SubjectType != "user" || c.Actor.Type != "agent" || c.Actor.TypeSource != "claim" || c.Actor.ClientID != "c1" {
			t.Fatalf("%+v %+v", c, c.Actor)
		}
		Attach(&policy.AuthContext{Subject: "auth0|alice"}, c)
		if c.Agent() != "agt_7Hq" || c.ActingType() != policy.CallerTypeAgent || c.User() != "auth0|alice" {
			t.Fatal("acting party should be the actor")
		}
	})
	t.Run("E5 nested chain", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u","act":{"sub":"ag-planner","act":{"sub":"ag-booker"}}}`), thunder, thunderIss, "thunder").Caller
		if c.Actor.Subject != "ag-planner" || len(c.ActorChain) != 1 || c.ActorChain[0].Subject != "ag-booker" || c.DelegationDepth != 2 {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("E6 external actor", func(t *testing.T) {
		cfg := compile(t, strings.Replace(thunderRules, `"subject"`, `"lookup": {"enabled": true, "url": "https://reg.example/agents/{id}", "foundMeans": "agent", "actor": {}}, "subject"`, 1))
		d := Derive(parse(t, `{"sub":"u","iss":"x","act":{"sub":"ag-x","iss":"https://other.example"}}`), cfg, thunderIss+"/", "thunder")
		c := d.Caller
		if !c.Actor.External || !c.ExternalInChain || c.TrustTier != "external" || c.Actor.Lookup != policy.LookupSkippedExternal {
			t.Fatalf("%+v %+v", c, c.Actor)
		}
	})
	t.Run("E7 malformed act", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u","act":42}`), thunder, thunderIss, "thunder").Caller
		if !c.Delegated || c.Actor == nil || !c.Actor.Malformed || c.Actor.Type != "unknown" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("E8 application", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"svc","sub_type":"application"}`), thunder, thunderIss, "thunder").Caller
		if c.SubjectType != "application" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("E9 no caller block", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u","sub_type":"agent","act":{"sub":"a","act":{"sub":"b"}}}`), nil, thunderIss, "km").Caller
		if c.SubjectType != "unknown" || c.DelegationDepth != 2 || c.TrustTier != "" || c.Actor.Type != "unknown" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("E11 entra synthesised actor", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"pairwise","azp":"agent-app","xms_act_fct":"3 11"}`), entra, "https://login.microsoftonline.com/t/v2.0", "entra").Caller
		if c.Actor == nil || !c.Actor.Synthesised || c.Actor.Subject != "agent-app" || c.Actor.Type != "agent" || c.DelegationDepth != 1 || !c.Delegated {
			t.Fatalf("%+v", c)
		}
		// azp equal to sub, or condition false: no actor.
		for _, tok := range []string{`{"sub":"x","azp":"x","xms_act_fct":"11"}`, `{"sub":"x","azp":"y","xms_act_fct":"1"}`} {
			if c := Derive(parse(t, tok), entra, "i", "entra").Caller; c.Actor != nil || c.Delegated {
				t.Fatalf("%s: %+v", tok, c)
			}
		}
	})
	t.Run("E12 external inner actor", func(t *testing.T) {
		c := Derive(parse(t, `{"sub":"u","act":{"sub":"ag-local","act":{"sub":"ext-1","iss":"https://other.example"}}}`), thunder, thunderIss, "thunder").Caller
		if c.Actor.External || !c.ExternalInChain || c.TrustTier != "external" {
			t.Fatalf("%+v", c)
		}
	})
}

func TestChainShapes(t *testing.T) {
	cases := []struct {
		name, token          string
		depth                int
		truncated, malformed bool
	}{
		{"null act", `{"sub":"u","act":null}`, 0, false, false},
		{"string act (WSO2 IS impersonation)", `{"sub":"u","act":"admin"}`, 1, false, true},
		{"empty sub", `{"sub":"u","act":{"sub":""}}`, 1, false, true},
		// A malformed inner level is kept as a Malformed chain entry and counted (D11); it is
		// not truncation, and the outermost actor stays well-formed.
		{"bad inner level", `{"sub":"u","act":{"sub":"a","act":[1]}}`, 2, false, false},
		{"inner without sub", `{"sub":"u","act":{"sub":"a","act":{"x":1}}}`, 2, false, false},
		{"inner string", `{"sub":"u","act":{"sub":"a","act":"b"}}`, 2, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Derive(parse(t, tc.token), nil, "i", "km").Caller
			if c.DelegationDepth != tc.depth || c.ChainTruncated != tc.truncated || (c.Actor != nil && c.Actor.Malformed) != tc.malformed {
				t.Fatalf("%+v %+v", c, c.Actor)
			}
		})
	}
	// 12 levels keep 10.
	act := `{"sub":"a12"}`
	for i := 11; i >= 1; i-- {
		act = fmt.Sprintf(`{"sub":"a%d","act":%s}`, i, act)
	}
	c := Derive(parse(t, `{"sub":"u","act":`+act+`}`), nil, "i", "km").Caller
	if c.DelegationDepth != policy.MaxDelegationDepth || !c.ChainTruncated || len(c.ActorChain) != 9 {
		t.Fatalf("depth %d truncated %v chain %d", c.DelegationDepth, c.ChainTruncated, len(c.ActorChain))
	}
}

func TestActorWithoutIssuerAndNoTokenIssuer(t *testing.T) {
	// An actor without act.iss is taken to come from the token's issuer: not external, looked up.
	cfg := compile(t, `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{}}}`)
	if d := Derive(parse(t, `{"sub":"u","act":{"sub":"a"}}`), cfg, "iss", "km"); d.Caller.Actor.External || d.Caller.Actor.Lookup != policy.LookupNone || d.actorID != "a" {
		t.Fatalf("%+v id %q", d.Caller.Actor, d.actorID)
	}
	// A token without an issuer: the actor's origin can't be compared, so it is not looked up.
	cfg2 := compile(t, `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{}}}`)
	if c := Derive(parse(t, `{"sub":"u","act":{"sub":"a"}}`), cfg2, "", "km").Caller; c.Actor.Lookup != policy.LookupSkippedNoIssuer {
		t.Fatalf("%+v", c.Actor)
	}
}

func TestConditionSemantics(t *testing.T) {
	cfg := compile(t, `{"subject":[
	  {"type":"agent","match":[{"claim":"$.roles","values":["agent"]}]},
	  {"type":"application","match":[{"claim":"$.meta.kind","values":["svc"]},{"claim":"$.gty","present":true}]},
	  {"type":"user","match":[{"claim":"$.n","values":["7"]}]}
	]}`)
	cases := map[string]string{
		`{"roles":["x","agent"]}`:            "agent",
		`{"roles":"agent"}`:                  "agent",
		`{"meta":{"kind":"svc"},"gty":"cc"}`: "application",
		`{"meta":{"kind":"svc"}}`:            "unknown", // all conditions must hold
		`{"meta":"svc","gty":"cc"}`:          "unknown", // path meets a non-object
		`{"n":7}`:                            "user",    // numbers compare as text
		`{"roles":[{"agent":true}]}`:         "unknown",
		`{"roles":["Agent"]}`:                "unknown", // exact
	}
	for tok, want := range cases {
		if got := Derive(parse(t, tok), cfg, "i", "km").Caller.SubjectType; string(got) != want {
			t.Errorf("%s: got %s want %s", tok, got, want)
		}
	}
}

func TestCompileRefusals(t *testing.T) {
	refused := map[string]string{
		"unknown key":          `{"subjects":[]}`,
		"unknown rule key":     `{"subject":[{"type":"user","match":[{"claim":"$.a","present":true}],"x":1}]}`,
		"two tests":            `{"subject":[{"type":"user","match":[{"claim":"$.a","present":true,"values":["b"]}]}]}`,
		"zero tests":           `{"subject":[{"type":"user","match":[{"claim":"$.a"}]}]}`,
		"no conditions":        `{"subject":[{"type":"user","match":[]}]}`,
		"empty segment":        `{"subject":[{"type":"user","match":[{"claim":"$.a.","present":true}]}]}`,
		"path too deep":        `{"subject":[{"type":"user","match":[{"claim":"$.1.2.3.4.5.6.7.8.9","present":true}]}]}`,
		"claim without $":      `{"subject":[{"type":"user","match":[{"claim":"a","present":true}]}]}`,
		"claim as list":        `{"subject":[{"type":"user","match":[{"claim":["a"],"present":true}]}]}`,
		"structural in rule":   `{"subject":[{"type":"user","match":[{"externalActor":true}]}]}`,
		"structural + claim":   `{"trustTiers":[{"name":"t","match":[{"externalActor":true,"claim":"$.a"}]}]}`,
		"bad regex":            `{"subject":[{"type":"user","match":[{"claim":"$.a","pattern":"("}]}]}`,
		"unknown type":         `{"subject":[{"type":"unknown","match":[{"claim":"$.a","present":true}]}]}`,
		"in on subject":        `{"subject":[{"type":"user","in":"token","match":[{"claim":"$.a","present":true}]}]}`,
		"in on actor":          `{"actor":[{"type":"user","in":"act","match":[{"claim":"$.a","present":true}]}]}`,
		"map no claim":         `{"subjectType":{"agent":["a"]}}`,
		"map no types":         `{"subjectType":{"claim":"$.t"}}`,
		"map unknown key":      `{"actorType":{"claim":"$.act.t","robot":["r"]}}`,
		"map dup value":        `{"subjectType":{"claim":"$.t","agent":["a"],"user":["a"]}}`,
		"map value twice":      `{"subjectType":{"claim":"$.t","agent":["a","a"]}}`,
		"map empty list":       `{"subjectType":{"claim":"$.t","agent":[]}}`,
		"map empty value":      `{"subjectType":{"claim":"$.t","agent":[""]}}`,
		"map bad path":         `{"actorType":{"claim":"$.act[0]","agent":["a"]}}`,
		"dup tier":             `{"trustTiers":[{"name":"t","match":[{"externalActor":true}]},{"name":"t","match":[{"externalActor":true}]}]}`,
		"bad tier name":        `{"trustTiers":[{"name":"T T","match":[{"externalActor":true}]}]}`,
		"reserved tier name":   `{"trustTiers":[{"name":"none","match":[{"externalActor":true}]}]}`,
		"actorFromClaims half": `{"actorFromClaims":{"claim":"$.azp"}}`,
		"actorIssuer removed":  `{"actorIssuer":"unknown"}`,
		"lookup no party":      `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent"}}`,
		"typeField removed":    `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","typeField":"$.t","actor":{}}}`,
		"lookup no foundMeans": `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","actor":{}}}`,
		"idClaim as list":      `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{"idClaim":["sub"]}}}`,
		"http url":             `{"lookup":{"enabled":true,"url":"http://r.example/a/{id}","foundMeans":"agent","actor":{}}}`,
		"query":                `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}?x=1","foundMeans":"agent","actor":{}}}`,
		"userinfo":             `{"lookup":{"enabled":true,"url":"https://u:p@r.example/a/{id}","foundMeans":"agent","actor":{}}}`,
		"id twice":             `{"lookup":{"enabled":true,"url":"https://r.example/{id}/{id}","foundMeans":"agent","actor":{}}}`,
		"id partial":           `{"lookup":{"enabled":true,"url":"https://r.example/a-{id}","foundMeans":"agent","actor":{}}}`,
		"id in host":           `{"lookup":{"enabled":true,"url":"https://{id}.r.example/a","foundMeans":"agent","actor":{}}}`,
		"id as host, /ID path": `{"lookup":{"enabled":true,"url":"https://{id}/ID","foundMeans":"agent","actor":{}}}`,
		"id as host, /a/ID":    `{"lookup":{"enabled":true,"url":"https://{id}/a/ID","foundMeans":"agent","actor":{}}}`,
		"no id":                `{"lookup":{"enabled":true,"url":"https://r.example/a","foundMeans":"agent","actor":{}}}`,
		"bearer empty":         `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"bearer","token":" "}}}`,
		"bad resource":         `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"client_credentials","tokenUrl":"https://r.example/t","clientId":"i","clientSecret":"s","resource":"not-a-uri"}}}`,
		"multiline audience":   `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"client_credentials","tokenUrl":"https://r.example/t","clientId":"i","clientSecret":"s","audience":"a\nb"}}}`,
		"cc missing":           `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"client_credentials","tokenUrl":"https://r.example/t"}}}`,
		"timeout range":        `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"timeout":"5s"}}`,
		"maxEntries range":     `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"maxEntries":5}}`,
		"notFoundMeans agent":  `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{"notFoundMeans":"agent"}}}`,
		// Finding 5: the scheme must be lowercase https as written (the runtime check is literal).
		"uppercase url scheme":      `{"lookup":{"enabled":true,"url":"HTTPS://r.example/a/{id}","foundMeans":"agent","actor":{}}}`,
		"mixed-case url scheme":     `{"lookup":{"enabled":true,"url":"Https://r.example/a/{id}","foundMeans":"agent","actor":{}}}`,
		"uppercase tokenUrl scheme": `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"client_credentials","tokenUrl":"HTTPS://r.example/t","clientId":"i","clientSecret":"s"}}}`,
		// Finding 7: auth is validated strictly.
		"auth type not string": `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":true}}}`,
		"none with token":      `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"token":"t"}}}`,
		"bearer with tokenUrl": `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"bearer","token":"t","tokenUrl":"https://r.example/t"}}}`,
		"cc with token":        `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"client_credentials","tokenUrl":"https://r.example/t","clientId":"i","clientSecret":"s","token":"t"}}}`,
		"cc scope not string":  `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"client_credentials","tokenUrl":"https://r.example/t","clientId":"i","clientSecret":"s","scope":["a"]}}}`,
		// Finding 7: a disabled lookup is still validated, for what is present.
		"disabled http url":       `{"lookup":{"enabled":false,"url":"http://r.example/a/{id}"}}`,
		"disabled bad auth":       `{"lookup":{"enabled":false,"auth":{"type":"bearer"}}}`,
		"disabled bad timeout":    `{"lookup":{"enabled":false,"timeout":"5s"}}`,
		"disabled bad foundMeans": `{"lookup":{"enabled":false,"foundMeans":"robot"}}`,
		"disabled bad idClaim":    `{"lookup":{"enabled":false,"subject":{"idClaim":"sub"}}}`,
	}
	for name, raw := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := Compile("km", parse(t, raw))
			var ce *ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("expected ConfigError, got %v", err)
			}
		})
	}
	// A secret never appears in the error.
	_, err := Compile("km", parse(t, `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"client_credentials","tokenUrl":"http://r.example/t","clientId":"id","clientSecret":"s3cr3t"}}}`))
	if err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("err = %v", err)
	}
	if cfg, err := Compile("km", nil); cfg != nil || err != nil {
		t.Fatal("nil block means no rules")
	}
	if _, err := Compile("km", parse(t, `{"lookup":{"enabled":false}}`)); err != nil {
		t.Fatalf("a disabled lookup needs nothing else: %v", err)
	}
	for _, raw := range []string{
		`{"lookup":{"enabled":false,"foundMeans":"agent","actor":{}}}`,
		`{"lookup":{"enabled":false,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{}}}`,
		`{"lookup":{"enabled":false,"auth":{"type":"bearer","token":"t"}}}`,
		`{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"none"}}}`,
		`{"lookup":{"enabled":true,"url":"https://r.example/a/{id}","foundMeans":"agent","actor":{},"auth":{"type":"client_credentials","tokenUrl":"https://r.example/t","clientId":"i","clientSecret":"s","scope":"x","resource":"https://api.example","audience":"a"}}}`,
	} {
		if _, err := Compile("km", parse(t, raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	if _, err := Compile("km", parse(t, `{"lookup":{"enabled":true,"url":"https://r.example/a/{id}/","foundMeans":"agent","subject":{"idClaim":"$.oid"}}}`)); err != nil {
		t.Fatalf("trailing slash after {id} is allowed: %v", err)
	}
}

func TestDigestStable(t *testing.T) {
	a := parse(t, `{"subject":[{"type":"user","match":[{"claim":"$.a","present":true}]}]}`)
	b := parse(t, `{"subject":[{"match":[{"present":true,"claim":"$.a"}],"type":"user"}]}`)
	if Digest(a) != Digest(b) || Digest(a) == Digest(parse(t, `{}`)) {
		t.Fatal("digest must ignore key order and differ by content")
	}
}

// ---- lookup ----

type registry struct {
	srv       *httptest.Server
	tokenForm atomic.Value // url.Values of the last token request
	hits      sync.Map     // id -> *int32
	delay     atomic.Int64
	auth      string
}

func (r *registry) count(id string) int32 {
	v, ok := r.hits.Load(id)
	if !ok {
		return 0
	}
	return atomic.LoadInt32(v.(*int32))
}

func newRegistry(t *testing.T) *registry {
	r := &registry{}
	r.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/token" {
			_ = req.ParseForm()
			r.tokenForm.Store(req.Form)
			if u, p, ok := req.BasicAuth(); !ok || u != "cid" || p != "sec" || req.Form.Get("grant_type") != "client_credentials" {
				w.WriteHeader(401)
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"tok-1","expires_in":3600}`))
			return
		}
		id := strings.TrimPrefix(req.URL.EscapedPath(), "/agents/")
		v, _ := r.hits.LoadOrStore(id, new(int32))
		atomic.AddInt32(v.(*int32), 1)
		if r.auth != "" && req.Header.Get("Authorization") != "Bearer "+r.auth {
			w.WriteHeader(401)
			return
		}
		if d := time.Duration(r.delay.Load()); d > 0 {
			time.Sleep(d)
		}
		switch {
		case strings.HasPrefix(id, "ag-"):
			_, _ = w.Write([]byte(`{"id":"` + id + `","kind":"agent"}`))
		case id == "redirect":
			http.Redirect(w, req, "/agents/ag-x", http.StatusFound)
		case id == "array":
			_, _ = w.Write([]byte(`[]`))
		case id == "big":
			_, _ = w.Write([]byte(`{"x":"` + strings.Repeat("a", maxBodyBytes) + `"}`))
		case id == "boom":
			w.WriteHeader(500)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(r.srv.Close)
	sdkutils.SetSharedHTTPClient(r.srv.Client())
	return r
}

func lookupCfg(t *testing.T, r *registry, extra string) *Config {
	return compile(t, `{"lookup":{"enabled":true,"url":"`+r.srv.URL+`/agents/{id}","foundMeans":"agent",
	  "actor":{"notFoundMeans":"application"},"subject":{"notFoundMeans":"user"}`+extra+`}}`)
}

// obs records every observer signal; installed once for the package (SetObserver is one-shot).
var obs struct {
	sync.Mutex
	durations []string // km/outcome
	breaker   []string // km/open
	config    []string // policy/km/invalid
}

func obsHas(list *[]string, want string) bool {
	obs.Lock()
	defer obs.Unlock()
	for _, v := range *list {
		if v == want {
			return true
		}
	}
	return false
}

func TestMain(m *testing.M) {
	policy.SetParamIsolationActive(true)
	SetObserver(Observer{
		LookupDuration: func(km string, outcome policy.LookupOutcome, _ time.Duration) {
			obs.Lock()
			obs.durations = append(obs.durations, km+"/"+string(outcome))
			obs.Unlock()
		},
		BreakerChanged: func(km string, open bool) {
			obs.Lock()
			obs.breaker = append(obs.breaker, fmt.Sprintf("%s/%t", km, open))
			obs.Unlock()
		},
		ConfigInvalid: func(p, km string, invalid bool) {
			obs.Lock()
			obs.config = append(obs.config, fmt.Sprintf("%s/%s/%t", p, km, invalid))
			obs.Unlock()
		},
	})
	SetObserver(Observer{}) // a second call is ignored
	m.Run()
}

// The observer receives a duration per remote call, breaker open and close transitions, and
// config reports; a second SetObserver does not replace the first.
func TestObserverSignals(t *testing.T) {
	r := newRegistry(t)
	cfg := lookupCfg(t, r, "")
	Finish(context.Background(), Derive(parse(t, `{"sub":"ag-obs"}`), cfg, "iss", "km-obs"), cfg)
	if !obsHas(&obs.durations, cfg.Lookup.rt.km+"/fetched") {
		t.Fatalf("durations %v", obs.durations)
	}
	rt := cfg.Lookup.rt
	for i := 0; i < breakerThreshold; i++ {
		rt.record(fmt.Sprintf("bad-%d", i), answer{outcome: policy.LookupError})
	}
	if ok, _ := rt.breakerAdmit(); !obsHas(&obs.breaker, rt.km+"/true") || ok {
		t.Fatalf("breaker open not reported: %v", obs.breaker)
	}
	rt.mu.Lock()
	rt.breakerUntil = time.Now().Add(-time.Millisecond)
	rt.mu.Unlock()
	// Closed is reported when the probe succeeds, not when the window ends.
	c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-obs-probe"}`), cfg, "iss", "km-obs"), cfg)
	if c.SubjectLookup != policy.LookupFetched || !obsHas(&obs.breaker, rt.km+"/false") {
		t.Fatalf("breaker close not reported: %s %v", c.SubjectLookup, obs.breaker)
	}
	ReportConfig("jwt-auth", "auth0", true)
	if !obsHas(&obs.config, "jwt-auth/auth0/true") {
		t.Fatalf("config %v", obs.config)
	}
}

func TestLookupOutcomes(t *testing.T) {
	r := newRegistry(t)
	cfg := lookupCfg(t, r, "")
	ctx := context.Background()

	d := Derive(parse(t, `{"sub":"u-alice","act":{"sub":"ag-travel"}}`), cfg, "iss", "thunder")
	c := Finish(ctx, d, cfg)
	if c.Actor.Type != "agent" || c.Actor.TypeSource != "lookup" || c.Actor.Lookup != policy.LookupFetched {
		t.Fatalf("actor %+v", c.Actor)
	}
	if c.SubjectType != "user" || c.SubjectTypeSource != "lookup_not_found" || c.SubjectLookup != policy.LookupNotFound {
		t.Fatalf("subject %+v", c)
	}
	if d.Caller.Actor.Type != "unknown" {
		t.Fatal("Finish must not modify the cached Derived")
	}
	// Ten more requests hit the cache.
	for i := 0; i < 10; i++ {
		c = Finish(ctx, d, cfg)
	}
	if r.count("ag-travel") != 1 || r.count("u-alice") != 1 || c.Actor.Lookup != policy.LookupHit {
		t.Fatalf("hits %d/%d outcome %s", r.count("ag-travel"), r.count("u-alice"), c.Actor.Lookup)
	}

	for id, want := range map[string]policy.LookupOutcome{"redirect": "error", "array": "error", "big": "error", "boom": "error"} {
		d := Derive(parse(t, `{"sub":"`+id+`"}`), cfg, "iss", "km")
		if c := Finish(ctx, d, cfg); c.SubjectLookup != want || c.SubjectType != "unknown" {
			t.Errorf("%s: %s %s", id, c.SubjectLookup, c.SubjectType)
		}
	}
	if r.count("ag-x") != 0 {
		t.Fatal("redirect must not be followed")
	}
}

// compileWith adds a subject rule to the lookup config of r.
func compileWith(t *testing.T, r *registry) *Config {
	return compile(t, `{"subject":[{"type":"agent","match":[{"claim":"$.sub","pattern":"^ag-"}]}],
	  "lookup":{"enabled":true,"url":"`+r.srv.URL+`/agents/{id}","foundMeans":"agent","subject":{}}}`)
}

func TestLookupSkipsTypedParties(t *testing.T) {
	r := newRegistry(t)
	cfg := compileWith(t, r)
	c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-claimed"}`), cfg, "iss", "km"), cfg)
	if c.SubjectTypeSource != "claim" || c.SubjectLookup != "" || r.count("ag-claimed") != 0 {
		t.Fatalf("%+v", c)
	}
}

// The actor's id defaults to $.act.sub and, like every path, is read from the token root.
func TestLookupActorIDFromTokenRoot(t *testing.T) {
	r := newRegistry(t)
	cfg := compile(t, `{"lookup":{"enabled":true,"url":"`+r.srv.URL+`/agents/{id}","foundMeans":"agent","actor":{}}}`)
	c := Finish(context.Background(), Derive(parse(t, `{"sub":"u","act":{"sub":"ag-1"}}`), cfg, "iss", "km"), cfg)
	if c.Actor.Type != "agent" || c.Actor.TypeSource != "lookup" || r.count("ag-1") != 1 {
		t.Fatalf("%+v", c.Actor)
	}
	cfg = compile(t, `{"lookup":{"enabled":true,"url":"`+r.srv.URL+`/agents/{id}","foundMeans":"agent","actor":{"idClaim":"$.act.client_id"}}}`)
	c = Finish(context.Background(), Derive(parse(t, `{"sub":"u","act":{"sub":"x","client_id":"ag-2"}}`), cfg, "iss", "km"), cfg)
	if c.Actor.Type != "agent" || r.count("ag-2") != 1 {
		t.Fatalf("%+v", c.Actor)
	}
}

func TestLookupIDValidation(t *testing.T) {
	r := newRegistry(t)
	cfg := lookupCfg(t, r, "")
	for _, id := range []string{"..", ".", " ", "a\u0000b", strings.Repeat("a", 257)} {
		raw, _ := json.Marshal(map[string]string{"sub": id})
		c := Finish(context.Background(), Derive(parse(t, string(raw)), cfg, "iss", "km"), cfg)
		if c.SubjectLookup != policy.LookupError || c.SubjectType != "unknown" {
			t.Errorf("%q: %+v", id, c)
		}
	}
	// A slash is escaped, never a new segment.
	c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-a/../x"}`), cfg, "iss", "km"), cfg)
	if r.count("ag-a%2F..%2Fx") != 1 || c.SubjectType != "agent" {
		t.Fatalf("escaped id not used: %+v", c)
	}
}

func TestLookupTimeoutAndBreaker(t *testing.T) {
	r := newRegistry(t)
	r.delay.Store(int64(200 * time.Millisecond))
	cfg := lookupCfg(t, r, `,"timeout":"50ms"`)
	start := time.Now()
	c := Finish(context.Background(), Derive(parse(t, `{"sub":"slow-1"}`), cfg, "iss", "km"), cfg)
	if c.SubjectLookup != policy.LookupTimeout || time.Since(start) > 150*time.Millisecond {
		t.Fatalf("%s after %s", c.SubjectLookup, time.Since(start))
	}
	r.delay.Store(0)
	// Five failures open the breaker.
	for i := 0; i < breakerThreshold; i++ {
		Finish(context.Background(), Derive(parse(t, fmt.Sprintf(`{"sub":"boom-%d"}`, i)), cfg, "iss", "km"), cfg)
	}
	time.Sleep(250 * time.Millisecond) // let the detached slow call finish and record
	cfg2 := lookupCfg(t, r, "")
	for i := 0; i < breakerThreshold; i++ {
		cfg2.Lookup.rt.record(fmt.Sprintf("x%d", i), answer{outcome: policy.LookupError})
	}
	c = Finish(context.Background(), Derive(parse(t, `{"sub":"ag-new"}`), cfg2, "iss", "km"), cfg2)
	if c.SubjectLookup != policy.LookupBreakerOpen || r.count("ag-new") != 0 {
		t.Fatalf("%+v", c)
	}
}

func TestLookupErrorCacheDoesNotEvictGood(t *testing.T) {
	r := newRegistry(t)
	cfg := lookupCfg(t, r, "")
	Finish(context.Background(), Derive(parse(t, `{"sub":"ag-good"}`), cfg, "iss", "km"), cfg)
	for i := 0; i < 1500; i++ {
		cfg.Lookup.rt.bad.set(fmt.Sprintf("e%d", i), answer{outcome: policy.LookupError}, time.Minute)
	}
	if _, ok := cfg.Lookup.rt.good.get("ag-good"); !ok || cfg.Lookup.rt.bad.len() != errorCacheEntries {
		t.Fatal("error entries must live in their own bounded LRU")
	}
}

func TestLookupSingleflight(t *testing.T) {
	r := newRegistry(t)
	r.delay.Store(int64(50 * time.Millisecond))
	cfg := lookupCfg(t, r, "")
	d := Derive(parse(t, `{"sub":"ag-sf"}`), cfg, "iss", "km")
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); Finish(context.Background(), d, cfg) }()
	}
	wg.Wait()
	if r.count("ag-sf") != 1 {
		t.Fatalf("hits %d", r.count("ag-sf"))
	}
}

func TestLookupAuth(t *testing.T) {
	r := newRegistry(t)
	r.auth = "tok-1"
	cfg := lookupCfg(t, r, `,"auth":{"type":"client_credentials","tokenUrl":"`+r.srv.URL+`/token","clientId":"cid","clientSecret":"sec"}`)
	c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-1"}`), cfg, "iss", "km"), cfg)
	if c.SubjectType != "agent" {
		t.Fatalf("%+v", c)
	}
	if f, _ := r.tokenForm.Load().(url.Values); f.Has("resource") || f.Has("audience") {
		t.Fatalf("resource/audience sent although unset: %v", f)
	}
	withRes := lookupCfg(t, r, `,"auth":{"type":"client_credentials","tokenUrl":"`+r.srv.URL+`/token","clientId":"cid","clientSecret":"sec","scope":"org:agent:view","resource":"https://idp.example/mcp","audience":"https://registry.example/"}`)
	if c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-4"}`), withRes, "iss", "km"), withRes); c.SubjectType != "agent" {
		t.Fatalf("%+v", c)
	}
	f, _ := r.tokenForm.Load().(url.Values)
	if f.Get("resource") != "https://idp.example/mcp" || f.Get("audience") != "https://registry.example/" || f.Get("scope") != "org:agent:view" {
		t.Fatalf("token request form = %v", f)
	}
	bearer := lookupCfg(t, r, `,"auth":{"type":"bearer","token":"tok-1"}`)
	if c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-2"}`), bearer, "iss", "km"), bearer); c.SubjectType != "agent" {
		t.Fatalf("%+v", c)
	}
	bad := lookupCfg(t, r, `,"auth":{"type":"client_credentials","tokenUrl":"`+r.srv.URL+`/token","clientId":"cid","clientSecret":"wrong"}`)
	if c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-3"}`), bad, "iss", "km"), bad); c.SubjectLookup != policy.LookupError {
		t.Fatalf("%+v", c)
	}
}

func TestLookupDisabledWithoutIsolation(t *testing.T) {
	// ParamIsolationActive is process-wide and one-shot; exercise the branch through a fresh
	// flag value by checking the helper directly.
	if !policy.ParamIsolationActive() {
		t.Skip("isolation inactive in this process")
	}
	r := newRegistry(t)
	cfg := lookupCfg(t, r, "")
	paramIsolationActive = func() bool { return false }
	defer func() { paramIsolationActive = policy.ParamIsolationActive }()
	c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-1","act":{"sub":"ag-2"}}`), cfg, "iss", "km"), cfg)
	if c.SubjectLookup != policy.LookupDisabled || c.Actor.Lookup != policy.LookupDisabled || r.count("ag-1") != 0 {
		t.Fatalf("%+v", c)
	}
}

// Attach copies the layer's ids into the caller, so the caller and the layer never disagree.
func TestAttach(t *testing.T) {
	layer := &policy.AuthContext{Authenticated: true, Subject: "alice", Issuer: "https://idp"}
	c := &policy.CallerContext{Subject: "stale", SubjectType: policy.CallerTypeUser}
	Attach(layer, c)
	if layer.Caller != c || c.Subject != "alice" || c.Issuer != "https://idp" || c.User() != "alice" {
		t.Fatalf("%+v", c)
	}
	Attach(nil, c)
	Attach(layer, nil)
	if layer.Caller != c {
		t.Fatal("a nil caller must not clear the layer's caller")
	}
	// A later layer without a caller (api-key-auth) does not hide it.
	head := &policy.AuthContext{Authenticated: true, AuthType: "apikey", Previous: layer}
	if got, ok := policy.ResolveCaller(head); !ok || got.User() != "alice" {
		t.Fatalf("%+v %v", got, ok)
	}
}

// The registry credentials never appear when a configuration is printed, logged or encoded.
func TestLookupAuthRedactsSecrets(t *testing.T) {
	a := LookupAuth{Type: LookupAuthClientCredentials, TokenURL: "https://idp/token", ClientID: "cid", ClientSecret: "s3cr3t-value", Token: "t0k3n-value"}
	var buf strings.Builder
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("cfg", "auth", a)
	slog.New(slog.NewTextHandler(&buf, nil)).Info("cfg", "auth", a)
	js, err := json.Marshal(struct{ Auth LookupAuth }{a})
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{fmt.Sprint(a), fmt.Sprintf("%+v", a), fmt.Sprintf("%#v", a), fmt.Sprintf("%v", &LookupConfig{Auth: a}), buf.String(), string(js)} {
		if strings.Contains(out, "s3cr3t") || strings.Contains(out, "t0k3n") {
			t.Fatalf("secret printed: %s", out)
		}
		if !strings.Contains(out, "cid") {
			t.Fatalf("non-secret field missing: %s", out)
		}
	}
	if a.ClientSecret != "s3cr3t-value" {
		t.Fatal("redaction must not change the value used for the request")
	}
}

// ---- review fixes ----

func TestCompileRefusesNonFiniteNumbers(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		a := map[string]any{
			"subject": []any{map[string]any{"type": "agent", "match": []any{map[string]any{"claim": "$.t", "present": true}}}},
			"lookup":  map[string]any{"enabled": false, "maxEntries": v},
		}
		if _, err := Compile("km", a); err == nil {
			t.Fatalf("a %v inside a disabled lookup must be refused", v)
		}
	}
	// Two blocks that differ only in rules must never share a digest, marshalable or not.
	mk := func(typ string) map[string]any {
		return map[string]any{
			"subject": []any{map[string]any{"type": typ}},
			"lookup":  map[string]any{"enabled": false, "maxEntries": math.NaN()},
		}
	}
	if Digest(mk("agent")) == Digest(mk("user")) {
		t.Fatal("unmarshalable blocks with different rules share a digest")
	}
}

func TestTokenTTL(t *testing.T) {
	cases := []struct {
		raw  string
		want time.Duration
	}{
		{``, 60 * time.Second},
		{`3600`, 3570 * time.Second},
		{`"3600"`, 3570 * time.Second},
		{`"abc"`, 60 * time.Second},
		{`-5`, 60 * time.Second},
		{`0`, 60 * time.Second},
		{`10`, 5 * time.Second},
		{`99999999999999`, maxTokenTTL - 30*time.Second},
		{`1.5`, 60 * time.Second},
		{`null`, 60 * time.Second},
	}
	for _, c := range cases {
		if got := tokenTTL(json.RawMessage(c.raw)); got != c.want {
			t.Errorf("expires_in %s: ttl %v, want %v", c.raw, got, c.want)
		}
	}
}

// rotatingIdP issues tok-1, tok-2, … and its registry accepts only the token named in accept.
func rotatingIdP(t *testing.T, tokenDelay time.Duration) (*httptest.Server, *atomic.Value, *atomic.Int32) {
	accept := &atomic.Value{}
	accept.Store("")
	issued := &atomic.Int32{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/token" {
			time.Sleep(tokenDelay)
			n := issued.Add(1)
			_, _ = fmt.Fprintf(w, `{"access_token":"tok-%d","expires_in":3600}`, n)
			return
		}
		if req.Header.Get("Authorization") != "Bearer "+accept.Load().(string) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"kind":"agent"}`))
	}))
	t.Cleanup(srv.Close)
	sdkutils.SetSharedHTTPClient(srv.Client())
	return srv, accept, issued
}

func ccConfig(t *testing.T, srv *httptest.Server, extra string) *Config {
	return compile(t, `{"lookup":{"enabled":true,"url":"`+srv.URL+`/agents/{id}","foundMeans":"agent",
	  "subject":{"notFoundMeans":"user"}`+extra+`,
	  "auth":{"type":"client_credentials","tokenUrl":"`+srv.URL+`/token","clientId":"cid","clientSecret":"sec"}}}`)
}

func TestLookupDropsTokenTheRegistryRejects(t *testing.T) {
	srv, accept, issued := rotatingIdP(t, 0)
	cfg := ccConfig(t, srv, "")
	accept.Store("tok-2") // the IdP rotated: the first token it hands out is already rejected
	if c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-r1"}`), cfg, "iss", "km"), cfg); c.SubjectLookup != policy.LookupError {
		t.Fatalf("rejected token: want error, got %+v", c)
	}
	c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-r2"}`), cfg, "iss", "km"), cfg)
	if c.SubjectType != "agent" || issued.Load() != 2 {
		t.Fatalf("after a 401 the next lookup must fetch a new token: issued=%d %+v", issued.Load(), c)
	}
}

func TestLookupTokenFetchOutlivesLookupTimeout(t *testing.T) {
	srv, accept, _ := rotatingIdP(t, 300*time.Millisecond)
	accept.Store("tok-1")
	cfg := ccConfig(t, srv, `,"timeout":"100ms"`)
	if c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-s1"}`), cfg, "iss", "km"), cfg); c.SubjectType == "agent" {
		t.Fatalf("first lookup cannot finish inside 100ms: %+v", c)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c := Finish(context.Background(), Derive(parse(t, `{"sub":"ag-s2-`+time.Now().Format("150405.000")+`"}`), cfg, "iss", "km"), cfg)
		if c.SubjectType == "agent" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("a token endpoint slower than the lookup timeout must still yield a cached token")
}

// Finding 5: the token call refuses a non-https tokenUrl at runtime, independent of compile.
func TestTokenFetchRefusesNonHTTPS(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"access_token":"t","expires_in":60}`))
	}))
	defer srv.Close()
	for _, u := range []string{srv.URL + "/token", strings.Replace(srv.URL, "http://", "HTTPS://", 1) + "/token"} {
		a := LookupAuth{Type: "client_credentials", TokenURL: u, ClientID: "c", ClientSecret: "s"}
		if _, _, err := fetchClientCredentials(context.Background(), srv.Client(), a); err == nil {
			t.Fatalf("%s: token fetch over a non-https URL must fail", u)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("the token endpoint was called %d times", hits.Load())
	}
}

// Finding 6: after the open window one probe is admitted (half-open); others still get
// breaker_open until it settles. A failed probe reopens; a successful one closes.
func TestBreakerHalfOpenProbe(t *testing.T) {
	r := newRegistry(t)
	cfg := lookupCfg(t, r, "")
	rt := cfg.Lookup.rt
	ctx := context.Background()
	trip := func() {
		for i := 0; i < breakerThreshold; i++ {
			rt.record(fmt.Sprintf("trip-%d-%d", i, time.Now().UnixNano()), answer{outcome: policy.LookupError})
		}
	}
	expire := func() {
		rt.mu.Lock()
		rt.breakerUntil = time.Now().Add(-time.Millisecond)
		rt.mu.Unlock()
	}
	isOpen := func() bool { rt.mu.Lock(); defer rt.mu.Unlock(); return rt.breakerOpen }
	trip()
	if !isOpen() {
		t.Fatal("breaker not open")
	}

	// Window over; a slow probe is in flight. Concurrent callers are refused, and exactly one
	// registry call is made.
	expire()
	r.delay.Store(int64(150 * time.Millisecond))
	var wg sync.WaitGroup
	outcomes := make([]policy.LookupOutcome, 20)
	for i := range outcomes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			outcomes[i] = rt.resolve(ctx, fmt.Sprintf("ag-probe-%d", i)).outcome
		}(i)
	}
	wg.Wait()
	r.delay.Store(0)
	fetched, refused := 0, 0
	for _, o := range outcomes {
		switch o {
		case policy.LookupFetched:
			fetched++
		case policy.LookupBreakerOpen:
			refused++
		}
	}
	if fetched != 1 || refused != len(outcomes)-1 || isOpen() {
		t.Fatalf("want one probe then closed: fetched=%d refused=%d open=%v %v", fetched, refused, isOpen(), outcomes)
	}
	if o := rt.resolve(ctx, "ag-after-close"); o.outcome != policy.LookupFetched {
		t.Fatalf("closed breaker must admit everyone: %s", o.outcome)
	}

	// A failed probe reopens for a full window: the next caller is refused without a call.
	trip()
	expire()
	if o := rt.resolve(ctx, "boom"); o.outcome != policy.LookupError {
		t.Fatalf("probe outcome %s", o.outcome)
	}
	if o := rt.resolve(ctx, "ag-after-failed-probe"); o.outcome != policy.LookupBreakerOpen || !isOpen() || r.count("ag-after-failed-probe") != 0 {
		t.Fatalf("failed probe must reopen: %s open=%v", o.outcome, isOpen())
	}
	// not_found is a healthy registry: it closes the breaker.
	expire()
	if o := rt.resolve(ctx, "nobody"); o.outcome != policy.LookupNotFound || isOpen() {
		t.Fatalf("not_found probe must close: %s open=%v", o.outcome, isOpen())
	}
}

// Finding 8: a disabled lookup records no outcome and no ids, even for parties it would skip.
func TestDisabledLookupRecordsNothing(t *testing.T) {
	cfg := compile(t, `{"lookup":{"enabled":false,"foundMeans":"agent","actor":{},"subject":{}}}`)
	for _, tok := range []string{
		`{"sub":"u","act":{"sub":"a","iss":"https://other.example"}}`, // external
		`{"sub":"u","act":{"sub":"a","iss":"iss"}}`,                   // would be looked up
	} {
		d := Derive(parse(t, tok), cfg, "iss", "km")
		if d.Caller.Actor.Lookup != policy.LookupNone || d.subjectID != "" || d.actorID != "" {
			t.Fatalf("%s: lookup %q ids %q/%q", tok, d.Caller.Actor.Lookup, d.subjectID, d.actorID)
		}
		if c := Finish(context.Background(), d, cfg); c.Actor.Lookup != policy.LookupNone || c.SubjectLookup != policy.LookupNone {
			t.Fatalf("%s: %+v", tok, c)
		}
	}
}

// Finding 9: a malformed inner act is kept as a Malformed chain entry, never typed or looked up.
func TestMalformedInnerActKept(t *testing.T) {
	cfg := compile(t, `{"actor":[{"type":"agent","match":[{"claim":"$.act.sub","present":true}]}]}`)
	for _, inner := range []string{`"b"`, `42`, `[1]`, `{"x":1}`, `{"sub":""}`} {
		c := Derive(parse(t, `{"sub":"u","act":{"sub":"a","act":`+inner+`}}`), cfg, "iss", "km").Caller
		if c.Actor == nil || c.Actor.Malformed || c.Actor.Type != "agent" || len(c.ActorChain) != 1 ||
			!c.ActorChain[0].Malformed || c.ActorChain[0].Type != policy.CallerTypeUnknown ||
			c.DelegationDepth != 2 || c.ChainTruncated {
			t.Fatalf("%s: %+v actor %+v chain %+v", inner, c, c.Actor, c.ActorChain)
		}
	}
	// Past depth 10 the chain is truncated, and only then.
	act := `"bad"`
	for i := 11; i >= 1; i-- {
		act = fmt.Sprintf(`{"sub":"a%d","act":%s}`, i, act)
	}
	c := Derive(parse(t, `{"sub":"u","act":`+act+`}`), nil, "i", "km").Caller
	if !c.ChainTruncated || c.DelegationDepth != policy.MaxDelegationDepth {
		t.Fatalf("depth %d truncated %v", c.DelegationDepth, c.ChainTruncated)
	}
}

// ---- claim paths and type mappings ----

func TestParsePath(t *testing.T) {
	ok := map[string][]string{
		"$.sub":                          {"sub"},
		"$.act.sub_type":                 {"act", "sub_type"},
		"$['https://example.com/roles']": {"https://example.com/roles"},
		`$["a.b"].c`:                     {"a.b", "c"},
		"$.a-b.C_9":                      {"a-b", "C_9"},
		"$.1.2.3.4.5.6.7.8":              {"1", "2", "3", "4", "5", "6", "7", "8"},
	}
	for in, want := range ok {
		got, valid := parsePath(in)
		if !valid || strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: got %q valid=%v, want %q", in, got, valid, want)
		}
	}
	for _, in := range []string{"", "$", "sub", ".sub", "$sub", "$.", "$..sub", "$.*", "$[*]", "$[0]",
		"$.a[0]", "$['a'", "$['']", "$['a\"]", "$.a b", "$.1.2.3.4.5.6.7.8.9", "$[?(@.a)]", "$['it's']"} {
		if p, valid := parsePath(in); valid {
			t.Errorf("%q must be refused, got %q", in, p)
		}
	}
}

// Every path is read from the token root: an actor rule names act explicitly, and one rule can
// test top-level claims too.
func TestActorRulesReadFromTokenRoot(t *testing.T) {
	cfg := compile(t, `{"actor":[
	  {"type":"agent","match":[{"claim":"$.act.sub_type","values":["agent"]}]},
	  {"type":"application","match":[{"claim":"$.azp","present":true}]}
	]}`)
	c := Derive(parse(t, `{"sub":"u","act":{"sub":"a","sub_type":"agent"}}`), cfg, "iss", "km").Caller
	if c.Actor.Type != "agent" || c.Actor.TypeSource != "claim" {
		t.Fatalf("act.sub_type: %+v", c.Actor)
	}
	// A top-level sub_type describes the subject: it does not type the actor.
	c = Derive(parse(t, `{"sub":"u","sub_type":"agent","act":{"sub":"a"}}`), cfg, "iss", "km").Caller
	if c.Actor.Type != "unknown" {
		t.Fatalf("top-level sub_type must not type the actor: %+v", c.Actor)
	}
	c = Derive(parse(t, `{"sub":"u","azp":"x","act":{"sub":"a"}}`), cfg, "iss", "km").Caller
	if c.Actor.Type != "application" {
		t.Fatalf("top-level azp: %+v", c.Actor)
	}
}

// Rules and mappings type the acting party only. Inner actors are never typed, even when their
// own act object carries a matching claim.
func TestInnerActorsStayUnknown(t *testing.T) {
	cfg := compile(t, `{"actorType":{"claim":"$.act.sub_type","agent":["agent"]},
	  "actor":[{"type":"agent","match":[{"claim":"$.act.kind","values":["agent"]}]}]}`)
	c := Derive(parse(t, `{"sub":"u","act":{"sub":"p","sub_type":"agent","act":{"sub":"b","sub_type":"agent","kind":"agent"}}}`), cfg, "iss", "km").Caller
	if c.Actor.Type != "agent" || len(c.ActorChain) != 1 || c.ActorChain[0].Type != "unknown" || c.ActorChain[0].TypeSource != "none" {
		t.Fatalf("actor %+v chain %+v", c.Actor, c.ActorChain)
	}
}

func TestTypeMaps(t *testing.T) {
	cfg := compile(t, `{
	  "subjectType":{"claim":"$.sub_type","agent":["agent"],"application":["application","service"],"user":["user"]},
	  "subject":[{"type":"user","match":[{"claim":"$.email","present":true}]}],
	  "actorType":{"claim":"$.act.sub_type","agent":["agent"]}
	}`)
	cases := []struct {
		token         string
		subject       policy.CallerType
		subjectSource policy.TypeSource
		actor         policy.CallerType
	}{
		{`{"sub":"s","sub_type":"service"}`, "application", "claim", ""},
		{`{"sub":"s","sub_type":"agent"}`, "agent", "claim", ""},
		// Not mapped, so the rules run.
		{`{"sub":"s","email":"a@x"}`, "user", "claim", ""},
		// The mapping wins over a rule that also holds.
		{`{"sub":"s","sub_type":"agent","email":"a@x"}`, "agent", "claim", ""},
		// An unlisted value, a number, an object: unknown.
		{`{"sub":"s","sub_type":"robot"}`, "unknown", "none", ""},
		{`{"sub":"s","sub_type":{"k":"agent"}}`, "unknown", "none", ""},
		// A list: one type if its listed values agree, none if they don't.
		{`{"sub":"s","sub_type":["x","agent"]}`, "agent", "claim", ""},
		{`{"sub":"s","sub_type":["agent","user"]}`, "unknown", "none", ""},
		{`{"sub":"u","act":{"sub":"a","sub_type":"agent"}}`, "unknown", "none", "agent"},
		{`{"sub":"u","act":{"sub":"a"}}`, "unknown", "none", "unknown"},
	}
	for _, tc := range cases {
		c := Derive(parse(t, tc.token), cfg, "iss", "km").Caller
		if c.SubjectType != tc.subject || c.SubjectTypeSource != tc.subjectSource {
			t.Errorf("%s: subject %s/%s, want %s/%s", tc.token, c.SubjectType, c.SubjectTypeSource, tc.subject, tc.subjectSource)
		}
		var got policy.CallerType
		if c.Actor != nil {
			got = c.Actor.Type
		}
		if got != tc.actor {
			t.Errorf("%s: actor %q, want %q", tc.token, got, tc.actor)
		}
	}
	// A malformed actor is never typed by a mapping either.
	c := Derive(parse(t, `{"sub":"u","act":"agent"}`), cfg, "iss", "km").Caller
	if !c.Actor.Malformed || c.Actor.Type != "unknown" {
		t.Fatalf("%+v", c.Actor)
	}
}

// A refused path's message names the field and the form, never the configured value.
func TestPathErrorDoesNotQuoteValue(t *testing.T) {
	_, err := Compile("km", parse(t, `{"subject":[{"type":"user","match":[{"claim":"secret-looking-value","present":true}]}]}`))
	var ce *ConfigError
	if !errors.As(err, &ce) || ce.Field != "caller.subject[0].match[0].claim" || strings.Contains(err.Error(), "secret-looking-value") {
		t.Fatalf("%v", err)
	}
}

// "none" is what metrics and decisions report for "no tier", so a tier can't use it; names that only
// contain it are fine.
func TestReservedTierName(t *testing.T) {
	_, err := Compile("km", parse(t, `{"trustTiers":[{"name":"none","match":[{"externalActor":true}]}]}`))
	var ce *ConfigError
	if !errors.As(err, &ce) || ce.Field != "caller.trustTiers[0].name" || !strings.Contains(ce.Reason, "reserved") {
		t.Fatalf("want a reserved-name error on caller.trustTiers[0].name, got %v", err)
	}
	for _, name := range []string{"none-1", "nonexternal", "no-tier"} {
		if _, err := Compile("km", parse(t, `{"trustTiers":[{"name":"`+name+`","match":[{"externalActor":true}]}]}`)); err != nil {
			t.Fatalf("tier %q: %v", name, err)
		}
	}
}
