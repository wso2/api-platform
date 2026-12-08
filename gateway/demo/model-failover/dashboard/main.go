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

// A live view of what model failover did to each request, for demonstrating it to
// an audience.
//
// HOW INTERACTIONS ARE ASSEMBLED. Each mock provider posts an observation as it
// serves or fails an attempt; the driver posts one marker per client request once
// it has the response. The dashboard attaches every observation received since the
// previous marker to the marker that follows them.
//
// That is correlation by ORDER, not by request id, and it is deliberate: Envoy
// mints x-request-id itself and does not hand it back to the caller, so a driver
// cannot know the id its own request was given. Order is exact as long as the demo
// is driven one request at a time, which is what a demo is. Anything concurrent
// would need the id, and would mean reading it out of the gateway rather than the
// client.
//
// Routes:
//
//	POST /ingest     an attempt, from a mock provider
//	POST /client     a completed client request, from the driver
//	POST /note       a free-text caption, so a scenario can narrate itself
//	POST /reset      clear the timeline
//	GET  /api/timeline  the whole timeline as JSON
//	GET  /            the page
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type attempt struct {
	At         string `json:"at"`
	Provider   string `json:"provider"`
	Vendor     string `json:"vendor"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	Model      string `json:"model"`
	AuthHeader string `json:"authHeader"`
	AuthMasked string `json:"authMasked"`
	BodyShape  string `json:"bodyShape"`
	Status     int    `json:"status"`
	Outcome    string `json:"outcome"`
	RequestID  string `json:"requestId"`
}

// interaction is one client request and every attempt the gateway made for it.
type interaction struct {
	Kind     string    `json:"kind"` // "request" or "note"
	At       string    `json:"at"`
	Scenario string    `json:"scenario"`
	Label    string    `json:"label"`
	Status   int       `json:"status"`
	Attempts int       `json:"attempts"` // x-envoy-attempt-count, as the CLIENT saw it
	ServedBy string    `json:"servedBy"`
	Body     string    `json:"body"`
	Tried    []attempt `json:"tried"`
	Note     string    `json:"note"`
}

const maxTimeline = 60

type store struct {
	mu       sync.Mutex
	pending  []attempt
	timeline []interaction
}

func main() {
	addr := ":" + env("PORT", "8090")
	s := &store{}

	mux := http.NewServeMux()
	mux.HandleFunc("/ingest", s.handleIngest)
	mux.HandleFunc("/client", s.handleClient)
	mux.HandleFunc("/note", s.handleNote)
	mux.HandleFunc("/reset", s.handleReset)
	mux.HandleFunc("/api/timeline", s.handleTimeline)
	mux.HandleFunc("/", s.handlePage)

	log.Printf("[dashboard] listening on %s", addr)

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
		log.Fatalf("[dashboard] server stopped: %v", err)
	}
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func (s *store) handleIngest(w http.ResponseWriter, r *http.Request) {
	var a attempt
	if err := decode(w, r, &a); err != nil {
		http.Error(w, `{"error":"bad attempt"}`, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.pending = append(s.pending, a)
	s.mu.Unlock()
	log.Printf("[attempt] %s model=%q -> %d", a.Provider, a.Model, a.Status)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *store) handleClient(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Scenario string `json:"scenario"`
		Label    string `json:"label"`
		Status   int    `json:"status"`
		Attempts int    `json:"attempts"`
		Body     string `json:"body"`
	}
	if err := decode(w, r, &in); err != nil {
		http.Error(w, `{"error":"bad client marker"}`, http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	tried := s.pending
	s.pending = nil
	s.timeline = append(s.timeline, interaction{
		Kind: "request", At: time.Now().UTC().Format("15:04:05"),
		Scenario: in.Scenario, Label: in.Label, Status: in.Status, Attempts: in.Attempts,
		ServedBy: servedBy(tried), Body: truncate(in.Body, 240), Tried: tried,
	})
	s.trimLocked()
	s.mu.Unlock()

	log.Printf("[client] %s -> %d after %d attempt(s)", in.Label, in.Status, in.Attempts)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *store) handleNote(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Scenario string `json:"scenario"`
		Note     string `json:"note"`
	}
	if err := decode(w, r, &in); err != nil {
		http.Error(w, `{"error":"bad note"}`, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.timeline = append(s.timeline, interaction{
		Kind: "note", At: time.Now().UTC().Format("15:04:05"),
		Scenario: in.Scenario, Note: in.Note,
	})
	s.trimLocked()
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *store) handleReset(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.pending, s.timeline = nil, nil
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"reset": true})
}

func (s *store) handleTimeline(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	out := make([]interaction, len(s.timeline))
	for i, it := range s.timeline {
		out[len(s.timeline)-1-i] = it // newest first
	}
	pending := append([]attempt(nil), s.pending...)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"timeline": out, "pending": pending})
}

func (s *store) handlePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(page))
}

// servedBy names the provider whose attempt succeeded, or "" when none did.
func servedBy(tried []attempt) string {
	for _, a := range tried {
		if a.Status == http.StatusOK {
			return a.Provider
		}
	}
	return ""
}

func (s *store) trimLocked() {
	if len(s.timeline) > maxTimeline {
		s.timeline = s.timeline[len(s.timeline)-maxTimeline:]
	}
}

func decode(w http.ResponseWriter, r *http.Request, into any) error {
	defer func() { _ = r.Body.Close() }()
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(into)
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
