/*
 * Copyright (c) 2026-2027, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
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

// Package backend provides the stateless upstream used by integration tests.
package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wso2/api-platform/tests/framework/testbench"
)

// Port is the container port. Features address http://testbench:3000.
const Port = 3000

// responseHeaderParam lets tests choose headers for the reply, each written Name:Value, as in
// ?responseHeader=X-Backend-Marker:sent. Repeat it to send more headers. A badly written or
// refused header gets a 400.
const responseHeaderParam = "responseHeader"

// ownedResponseHeaders are headers a test cannot choose, because the testbench or the HTTP layer
// controls them.
var ownedResponseHeaders = map[string]bool{
	"Content-Type":            true,
	"Content-Length":          true,
	"Content-Encoding":        true,
	"Transfer-Encoding":       true,
	"Connection":              true,
	"Keep-Alive":              true,
	"Proxy-Connection":        true,
	"Te":                      true,
	"Trailer":                 true,
	"Upgrade":                 true,
	testbench.RequestIDHeader: true,
}

// Service implements the stateless backend test service.
type Service struct{}

// New creates a backend service.
func New() *Service { return &Service{} }

// Name returns the service name used by the testbench registry.
func (s *Service) Name() string { return "backend" }

// Port returns the service's listening port.
func (s *Service) Port() int { return Port }

// Stateful reports whether the service keeps request-specific state.
func (s *Service) Stateful() bool { return false }

// requestInfo is the response format expected by the integration tests.
type requestInfo struct {
	Method  string              `json:"method"`
	Path    string              `json:"path"`
	Query   string              `json:"query,omitempty"`
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body,omitempty"`
}

// Handler returns the backend service's HTTP handler.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	// The delay endpoint exercises upstream response timeouts independently of connection
	// failures.
	mux.HandleFunc("GET /delay/{seconds}", s.delay)
	mux.HandleFunc("GET /sandbox/whoami", s.whoami)
	mux.HandleFunc("/", s.reflect)
	return testbench.NormalizeMethod(mux)
}

// requestedResponseHeaders reads the responseHeader parameters of a request. It returns an
// error naming the first bad entry.
func requestedResponseHeaders(rawQuery string) (http.Header, error) {
	// ParseQuery leaves out an entry it cannot read. Report that only when the request uses
	// responseHeader; a malformed query is otherwise accepted.
	query, err := url.ParseQuery(rawQuery)
	if err != nil && strings.Contains(rawQuery, responseHeaderParam+"=") {
		return nil, fmt.Errorf("%s: %w", responseHeaderParam, err)
	}

	headers := make(http.Header)
	for _, entry := range query[responseHeaderParam] {
		name, value, ok := strings.Cut(entry, ":")
		// Trim only spaces and tabs: TrimSpace would also drop a line break, hiding a bad entry.
		name, value = strings.Trim(name, " \t"), strings.Trim(value, " \t")
		if !ok || name == "" {
			return nil, fmt.Errorf("%s %q must be Name:Value", responseHeaderParam, entry)
		}
		if !validHeaderName(name) {
			return nil, fmt.Errorf("%s %q has an invalid header name", responseHeaderParam, entry)
		}
		if !validHeaderValue(value) {
			return nil, fmt.Errorf("%s %q has a control character in its value", responseHeaderParam, entry)
		}
		canonical := http.CanonicalHeaderKey(name)
		if ownedResponseHeaders[canonical] {
			return nil, fmt.Errorf("%s cannot set %s", responseHeaderParam, canonical)
		}
		headers.Add(canonical, value)
	}
	return headers, nil
}

// validHeaderName reports whether name holds only the characters RFC 9110 allows in a field
// name: letters, digits and some punctuation.
func validHeaderName(name string) bool {
	for i := 0; i < len(name); i++ {
		b := name[i]
		isLetter := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
		isDigit := b >= '0' && b <= '9'
		if !isLetter && !isDigit && strings.IndexByte("!#$%&'*+-.^_`|~", b) < 0 {
			return false
		}
	}
	return true
}

// validHeaderValue reports whether value holds no control character other than a tab, as
// RFC 9110 requires of a field value.
func validHeaderValue(value string) bool {
	for i := 0; i < len(value); i++ {
		if b := value[i]; (b < ' ' && b != '\t') || b == 0x7f {
			return false
		}
	}
	return true
}

// reflect returns the incoming request as JSON for arbitrary upstream paths.
func (s *Service) reflect(w http.ResponseWriter, r *http.Request) {
	responseHeaders, err := requestedResponseHeaders(r.URL.RawQuery)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	body, err := io.ReadAll(r.Body)
	defer func() { _ = r.Body.Close() }()
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "Request Entity Too Large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}

	// net/http stores the Host separately from the ordinary headers. Clone the map before
	// adding it to keep the request unchanged.
	headers := r.Header.Clone()
	if r.Host != "" {
		headers.Set("Host", r.Host)
	}

	info := requestInfo{
		Method:  r.Method,
		Path:    r.URL.Path,
		Query:   r.URL.RawQuery,
		Headers: headers,
	}
	if len(body) > 0 {
		info.Body = string(body)
	}

	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/analytics-headers" || strings.HasPrefix(r.URL.Path, "/analytics-headers/") {
		w.Header().Set("X-Allowed-Response", "allowed")
		w.Header().Set("X-Denied-Response", "denied")
		w.Header().Set("X-Removed-Response", "removed")
		// Two separate header lines exercise filtering of a multi-valued response header.
		w.Header().Add("X-Multi-Response", "first")
		w.Header().Add("X-Multi-Response", "second")
		// Lets a test tie a response header to the request that produced it.
		if id := r.Header.Get("X-Correlation-Id"); id != "" {
			w.Header().Set("X-Correlation-Response", id)
		}
	}

	for name, values := range responseHeaders {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}

	// statusCode lets tests request a specific upstream response status.
	if codeStr := r.URL.Query().Get("statusCode"); codeStr != "" {
		if code, err := strconv.Atoi(codeStr); err == nil && code >= 200 && code <= 599 {
			w.WriteHeader(code)
		}
	}

	if err := writeJSON(w, info); err != nil {
		return
	}
}

func (s *Service) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := writeJSON(w, map[string]string{"status": "healthy"}); err != nil {
		return
	}
}

// delay waits for the requested duration, then reflects the request.
func (s *Service) delay(w http.ResponseWriter, r *http.Request) {
	seconds, err := strconv.ParseFloat(r.PathValue("seconds"), 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 {
		http.Error(w, "delay must be a non-negative number of seconds", http.StatusBadRequest)
		return
	}
	if seconds > 30 {
		seconds = 30
	}

	select {
	case <-time.After(time.Duration(seconds * float64(time.Second))):
	case <-r.Context().Done():
		return
	}
	s.reflect(w, r)
}

// whoami identifies the sandbox upstream used by routing tests.
func (s *Service) whoami(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := writeJSON(w, map[string]string{
		"environment": "sandbox",
		"source":      "sample-backend",
		"path":        "/sandbox/whoami",
	}); err != nil {
		return
	}
}

func writeJSON(w http.ResponseWriter, v any) error {
	return json.NewEncoder(w).Encode(v)
}
