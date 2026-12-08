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

// A controllable mock LLM provider, for demonstrating model failover.
//
// It exists to make three otherwise-invisible things visible to an audience:
//
//  1. WHICH model each attempt asked for. The per-attempt chain rewrites "model"
//     in the payload before the attempt leaves the gateway, so a fallback is asked
//     for its OWN model rather than the primary's. This server reports the model it
//     was actually sent.
//  2. WHICH credential each attempt carried. A provider's credential is appended
//     last to its own per-attempt chain, so only the attempt routed to it ever
//     carries it. This server reports the auth header it received (masked).
//  3. WHICH wire format the request arrived in. A cross-vendor fallback is
//     transformed into that vendor's shape on the way out and back on the way in.
//     An Anthropic-shaped server receiving an Anthropic-shaped body is the proof.
//
// Health is controllable at runtime so a demo can fail a provider, watch the chain
// move on, watch it get suspended, then bring it back -- without redeploying.
//
// Routes:
//
//	POST /__control   {"failing":true,"status":503,"latencyMs":0}  set health
//	GET  /__control   current state
//	POST /__reset     clear the request log and restore health
//	GET  /__requests  what this provider has been sent, newest first
//	ANY  /*           treated as an inference call
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// vendor selects the request shape this server expects and the response shape it
// returns. The two are not cosmetic: a cross-vendor fallback only works if the
// transformer's output actually matches what the fallback vendor accepts, so a
// mock that accepted anything would hide the one thing the demo is proving.
type vendor string

const (
	vendorOpenAI    vendor = "openai"
	vendorAnthropic vendor = "anthropic"
)

type state struct {
	mu        sync.Mutex
	failing   bool
	status    int
	latencyMs int
	// failModels fails only the named models, leaving the rest healthy.
	//
	// This is what makes a SAME-VENDOR chain demonstrable on one provider: a chain
	// of gpt-4o then gpt-4o-mini is an ordinary cost-control fallback, and both
	// members resolve to the SAME cluster. That is exactly the shape that broke
	// when the per-attempt model lookup was keyed by cluster -- the two members
	// collapsed onto one key and the second attempt re-sent the first one's
	// request. A whole-provider failure switch cannot show it, because the second
	// attempt would fail too.
	failModels map[string]bool
	requests   []observation
}

// observation is one request as this provider saw it. It is both logged to stdout
// and posted to the dashboard, so a demo can be driven from either.
type observation struct {
	At       string `json:"at"`
	Provider string `json:"provider"`
	Vendor   string `json:"vendor"`
	Method   string `json:"method"`
	Path     string `json:"path"`
	// Model is what the PAYLOAD asked for, which is the substituted value on a
	// fallback attempt -- not the model the client originally named.
	Model string `json:"model"`
	// AuthHeader and AuthMasked show that each provider's own credential, and only
	// its own, reached it.
	AuthHeader string `json:"authHeader"`
	AuthMasked string `json:"authMasked"`
	// BodyShape reports which vendor's request shape was detected, independently of
	// which vendor this server is. They disagree only when a transformer is missing.
	BodyShape string `json:"bodyShape"`
	Status    int    `json:"status"`
	Outcome   string `json:"outcome"`
	RequestID string `json:"requestId"`
}

const maxRequestLog = 200

func main() {
	name := env("PROVIDER_NAME", "mock-provider")
	v := vendor(env("PROVIDER_VENDOR", string(vendorOpenAI)))
	addr := ":" + env("PORT", "9080")
	dashboard := env("DASHBOARD_URL", "")

	s := &state{status: 503}

	mux := http.NewServeMux()
	mux.HandleFunc("/__control", s.handleControl)
	mux.HandleFunc("/__reset", s.handleReset)
	mux.HandleFunc("/__requests", s.handleRequests)
	mux.HandleFunc("/", s.handleInference(name, v, dashboard))

	log.Printf("[%s] mock %s provider listening on %s", name, v, addr)

	// Explicit timeouts rather than the zero-value server, per the repo's network
	// hardening rule: a demo stack is still a server that a slow client can hold open.
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadTimeout:       30 * time.Second,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("[%s] server stopped: %v", name, err)
	}
}

// modelList renders the per-model failure set deterministically, so the control
// endpoint and the log line agree and a demo can be replayed.
func modelList(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for m := range set {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// handleControl sets or reports this provider's health.
func (s *state) handleControl(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if r.Method == http.MethodPost {
		var in struct {
			Failing    *bool     `json:"failing"`
			Status     *int      `json:"status"`
			LatencyMs  *int      `json:"latencyMs"`
			FailModels *[]string `json:"failModels"`
		}
		// A 1 MiB ceiling on a control body: small, but the rule is the rule, and an
		// unbounded read here would be the one unguarded reader in the stack.
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			http.Error(w, `{"error":"invalid control body"}`, http.StatusBadRequest)
			return
		}
		if in.Failing != nil {
			s.failing = *in.Failing
		}
		if in.Status != nil && *in.Status >= 400 && *in.Status <= 599 {
			s.status = *in.Status
		}
		if in.LatencyMs != nil && *in.LatencyMs >= 0 {
			s.latencyMs = *in.LatencyMs
		}
		if in.FailModels != nil {
			s.failModels = make(map[string]bool, len(*in.FailModels))
			for _, m := range *in.FailModels {
				s.failModels[m] = true
			}
		}
		log.Printf("[control] failing=%v status=%d latencyMs=%d failModels=%v",
			s.failing, s.status, s.latencyMs, modelList(s.failModels))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"failing": s.failing, "status": s.status, "latencyMs": s.latencyMs,
		"failModels": modelList(s.failModels), "requestsSeen": len(s.requests),
	})
}

func (s *state) handleReset(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.failing, s.status, s.latencyMs, s.requests, s.failModels = false, 503, 0, nil, nil
	s.mu.Unlock()
	log.Printf("[control] reset: healthy, request log cleared")
	writeJSON(w, http.StatusOK, map[string]any{"reset": true})
}

func (s *state) handleRequests(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	out := make([]observation, len(s.requests))
	for i, o := range s.requests {
		out[len(s.requests)-1-i] = o // newest first
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"requests": out})
}

// handleInference answers an attempt, in this provider's own vendor shape.
func (s *state) handleInference(name string, v vendor, dashboard string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := readLimited(w, r)

		model, shape := inspectPayload(body)
		authHeader, authMasked := inspectAuth(r)

		s.mu.Lock()
		failing, status, latency := s.failing, s.status, s.latencyMs
		// A per-model failure is independent of the whole-provider switch: either
		// alone fails this attempt.
		if s.failModels[model] {
			failing = true
		}
		s.mu.Unlock()

		if latency > 0 {
			time.Sleep(time.Duration(latency) * time.Millisecond)
		}

		obs := observation{
			At: time.Now().UTC().Format("15:04:05.000"), Provider: name, Vendor: string(v),
			Method: r.Method, Path: r.URL.Path, Model: model,
			AuthHeader: authHeader, AuthMasked: authMasked, BodyShape: shape,
			RequestID: r.Header.Get("x-request-id"),
		}

		if failing {
			obs.Status, obs.Outcome = status, "failed"
			s.record(obs, dashboard)
			log.Printf("[%s] %s %s model=%q auth=%s shape=%s -> %d FAIL",
				name, r.Method, r.URL.Path, model, authMasked, shape, status)
			writeJSON(w, status, errorBody(v, name, status))
			return
		}

		obs.Status, obs.Outcome = http.StatusOK, "served"
		s.record(obs, dashboard)
		log.Printf("[%s] %s %s model=%q auth=%s shape=%s -> 200 SERVED",
			name, r.Method, r.URL.Path, model, authMasked, shape)
		writeJSON(w, http.StatusOK, successBody(v, name, model))
	}
}

func (s *state) record(o observation, dashboard string) {
	s.mu.Lock()
	s.requests = append(s.requests, o)
	if len(s.requests) > maxRequestLog {
		s.requests = s.requests[len(s.requests)-maxRequestLog:]
	}
	s.mu.Unlock()

	if dashboard == "" {
		return
	}
	// Fire-and-forget: the dashboard being down must never change what the gateway
	// sees from this provider, or the demo would be measuring the wrong thing.
	go func() {
		payload, err := json.Marshal(o)
		if err != nil {
			return
		}
		client := &http.Client{Timeout: 2 * time.Second}
		resp, err := client.Post(dashboard, "application/json", bytes.NewReader(payload))
		if err != nil {
			return
		}
		_ = resp.Body.Close()
	}()
}

// readLimited reads the request body under a ceiling.
func readLimited(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	defer func() { _ = r.Body.Close() }()
	var buf bytes.Buffer
	_, err := buf.ReadFrom(http.MaxBytesReader(w, r.Body, 4<<20))
	return buf.Bytes(), err
}

// inspectPayload reports the model the payload asked for and which vendor's request
// shape it looks like.
//
// The shape test is deliberately structural rather than a header check: "max_tokens
// with a top-level system or a bare messages array and no OpenAI-only key" is what
// an Anthropic request looks like after the transformer has run. A demo that trusted
// a header would report success even when the transformer never fired.
func inspectPayload(body []byte) (model string, shape string) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
		return "", "unknown"
	}
	model, _ = payload["model"].(string)

	_, hasSystemTop := payload["system"]
	_, hasMaxTokens := payload["max_tokens"]
	_, hasOpenAIOnly := payload["frequency_penalty"]
	if !hasOpenAIOnly {
		_, hasOpenAIOnly = payload["n"]
	}

	switch {
	case hasSystemTop || (hasMaxTokens && !hasOpenAIOnly):
		return model, "anthropic"
	case payload["messages"] != nil:
		return model, "openai"
	default:
		return model, "unknown"
	}
}

// inspectAuth reports which credential header arrived, masked.
func inspectAuth(r *http.Request) (string, string) {
	for _, h := range []string{"authorization", "x-api-key", "api-key"} {
		if v := r.Header.Get(h); v != "" {
			return h, mask(v)
		}
	}
	return "", "(none)"
}

// mask keeps a credential recognisable without printing it, per the repo's
// token-logging rule -- a demo projected on a screen is the worst possible place
// for a full credential, even a fake one.
func mask(v string) string {
	if idx := strings.IndexByte(v, ' '); idx > 0 && idx < 12 {
		scheme, rest := v[:idx], strings.TrimSpace(v[idx+1:])
		return scheme + " " + maskValue(rest)
	}
	return maskValue(v)
}

func maskValue(v string) string {
	if len(v) <= 8 {
		return "[MASKED]"
	}
	return v[:4] + "..." + v[len(v)-4:]
}

func successBody(v vendor, provider, model string) any {
	// The text names the provider that answered. On a cross-vendor rescue the client
	// receives OpenAI's shape carrying Anthropic's text, which is the whole mechanism
	// visible in one line of output.
	text := fmt.Sprintf("Answered by %s using %s.", provider, displayModel(model))

	if v == vendorAnthropic {
		return map[string]any{
			"id": "msg_demo_" + strconv.FormatInt(time.Now().UnixNano(), 36), "type": "message",
			"role": "assistant", "model": model,
			"content":     []any{map[string]any{"type": "text", "text": text}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 19, "output_tokens": 10},
		}
	}
	return map[string]any{
		"id":     "chatcmpl_demo_" + strconv.FormatInt(time.Now().UnixNano(), 36),
		"object": "chat.completion", "created": time.Now().Unix(), "model": model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": text},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 19, "completion_tokens": 10, "total_tokens": 29},
	}
}

func displayModel(model string) string {
	if model == "" {
		return "(no model in payload)"
	}
	return model
}

func errorBody(v vendor, provider string, status int) any {
	msg := fmt.Sprintf("%s is unavailable (demo-injected %d).", provider, status)
	if v == vendorAnthropic {
		return map[string]any{
			"type":  "error",
			"error": map[string]any{"type": "api_error", "message": msg},
		}
	}
	return map[string]any{
		"error": map[string]any{"message": msg, "type": "server_error", "code": nil},
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
