/*
 * Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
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

// Package debugapi lets support look inside a running gateway process without restarting it: it
// changes the log level for a limited time and returns profiles and the loaded configuration.
//
// Each Go process of the gateway (policy-engine and gateway-controller) serves the small HTTP API
// described in openapi.yaml on a unix socket that only its own user can open. There is no TCP
// port, so nothing outside the container can reach it, and neither can an API whose backend points
// at localhost. The file permission is the access control: whoever can run a command in the
// container as the gateway's user can already read its configuration.
//
// The client is the same binary: "policy-engine debug ..." or "controller debug ...", run with
// kubectl exec or docker exec, makes one call over the socket, prints the answer and exits.
package debugapi

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// BasePath is the path prefix of the API. It must match servers.url in openapi.yaml.
const BasePath = "/api/debug/v1"

const (
	maxRequestBytes = 4 << 10
	maxHeaderBytes  = 16 << 10
	// requestTimeout bounds reading a request and writing its answer. It has to outlast the
	// longest recording: the read deadline cancels a request that is still being handled.
	requestTimeout = (maxRecordingSeconds + 60) * time.Second
)

// Error codes, the same ones the platform's other APIs use.
const (
	codeValidationFailed   = "VALIDATION_FAILED"
	codeNotFound           = "NOT_FOUND"
	codeMethodNotAllowed   = "METHOD_NOT_ALLOWED"
	codeConflict           = "CONFLICT"
	codeInternalError      = "INTERNAL_ERROR"
	codeServiceUnavailable = "SERVICE_UNAVAILABLE"
)

// Config configures a Server.
type Config struct {
	// SocketPath is where the socket is created. Its directory must exist and be writable.
	SocketPath string
	// LogLevel is the level the process logs at.
	LogLevel *LogLevel
	// BlockProfileRate is the rate the process samples blocking with, 0 for not at all. A
	// recording has to put it back, and the runtime does not tell it.
	BlockProfileRate int
}

// ConfigDumpFunc returns the loaded configuration as JSON. Secrets are always redacted. Other
// values that can hold a credential are masked unless showValues is set.
type ConfigDumpFunc func(showValues bool) ([]byte, error)

// Server serves the debug API. The methods of a nil *Server do nothing, so a process that runs
// without the socket needs no checks.
type Server struct {
	cfg        Config
	http       *http.Server
	configDump atomic.Pointer[ConfigDumpFunc]
	profiling  sync.Mutex // held while a profile is taken
}

// Start creates the socket and serves the API in the background.
func Start(cfg Config) (*Server, error) {
	listener, err := listenPrivate(cfg.SocketPath)
	if err != nil {
		return nil, err
	}
	s := newServer(cfg)
	go func() {
		if err := s.http.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("The debug API stopped", "error", err)
		}
	}()
	slog.Info("Debug API listening on a unix socket", "path", cfg.SocketPath)
	return s, nil
}

func newServer(cfg Config) *Server {
	s := &Server{cfg: cfg}
	s.http = &http.Server{
		Handler:        s.handler(),
		ReadTimeout:    requestTimeout,
		WriteTimeout:   requestTimeout,
		IdleTimeout:    time.Minute,
		MaxHeaderBytes: maxHeaderBytes,
	}
	return s
}

// SetConfigDump makes the config dump available. Until then it answers 503, so the rest of the
// API already works while a process is still starting.
func (s *Server) SetConfigDump(dump ConfigDumpFunc) {
	if s != nil {
		s.configDump.Store(&dump)
	}
}

// Close stops the API and removes the socket. A request in progress is cut off, so a recording
// never delays the shutdown of the process.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	err := s.http.Close()
	if removeErr := os.Remove(s.cfg.SocketPath); !errors.Is(removeErr, fs.ErrNotExist) {
		err = errors.Join(err, removeErr)
	}
	return err
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	for _, r := range s.routes() {
		mux.HandleFunc(r.method+" "+BasePath+r.path, r.handle)
		// Without the method: every other method on the same path.
		mux.HandleFunc(BasePath+r.path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Allow", r.method)
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, "Use "+r.method+" on this path.")
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, codeNotFound, "There is nothing on this path.")
	})
	return http.MaxBytesHandler(mux, maxRequestBytes)
}

type route struct {
	method, path string
	handle       http.HandlerFunc
}

// routes lists the operations of openapi.yaml.
func (s *Server) routes() []route {
	return []route{
		{http.MethodGet, "/log-level", s.getLogLevel},
		{http.MethodPost, "/log-level/override", s.overrideLogLevel},
		{http.MethodPost, "/log-level/reset", s.resetLogLevel},
		{http.MethodGet, "/profiles/{profileType}", s.getProfile},
		{http.MethodGet, "/config-dump", s.getConfigDump},
	}
}

func (s *Server) getLogLevel(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.cfg.LogLevel.Status())
}

// logLevelOverride is the body of POST /log-level/override.
type logLevelOverride struct {
	Level string `json:"level"`
	// Duration is a Go duration such as "15m". Empty means DefaultOverrideDuration.
	Duration string `json:"duration,omitempty"`
}

func (s *Server) overrideLogLevel(w http.ResponseWriter, r *http.Request) {
	var body logLevelOverride
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	// The second call checks that nothing follows the first value.
	if decoder.Decode(&body) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		writeError(w, http.StatusBadRequest, codeValidationFailed,
			`The body must be JSON such as {"level": "debug", "duration": "15m"}.`)
		return
	}

	var invalid []fieldError
	level, known := levels[body.Level]
	if !known {
		invalid = append(invalid, fieldError{Field: "level", Message: "must be debug, info, warn or error"})
	}
	duration := DefaultOverrideDuration
	if body.Duration != "" {
		var err error
		duration, err = time.ParseDuration(body.Duration)
		if err != nil || duration < time.Second || duration > MaxOverrideDuration {
			invalid = append(invalid, fieldError{Field: "duration", Message: "must be a duration such as 15m, from 1s to 1h"})
		}
	}
	var status LogLevelStatus
	if len(invalid) == 0 {
		var err error
		if status, err = s.cfg.LogLevel.Override(level, duration); err != nil {
			invalid = append(invalid, fieldError{Field: "level", Message: err.Error()})
		}
	}
	if len(invalid) > 0 {
		writeError(w, http.StatusBadRequest, codeValidationFailed, "The log level was not changed.", invalid...)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) resetLogLevel(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.cfg.LogLevel.Reset())
}

func (s *Server) getConfigDump(w http.ResponseWriter, r *http.Request) {
	showValues := false
	if value := r.URL.Query().Get("showValues"); value != "" {
		var err error
		if showValues, err = strconv.ParseBool(value); err != nil {
			writeError(w, http.StatusBadRequest, codeValidationFailed, "The config dump request is not valid.",
				fieldError{Field: "showValues", Message: "must be true or false"})
			return
		}
	}
	dump := s.configDump.Load()
	if dump == nil {
		writeError(w, http.StatusServiceUnavailable, codeServiceUnavailable,
			"The configuration is not loaded yet. Try again when the process has started.")
		return
	}
	slog.Info("Config dump requested through the debug socket", "show_values", showValues)
	body, err := (*dump)(showValues)
	if err != nil {
		slog.Error("Failed to build the config dump", "error", err)
		writeError(w, http.StatusInternalServerError, codeInternalError, "The config dump failed. The log has the reason.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// errorResponse is the platform's error shape.
type errorResponse struct {
	Status  string       `json:"status"`
	Code    string       `json:"code"`
	Message string       `json:"message"`
	Errors  []fieldError `json:"errors,omitempty"`
}

type fieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string, fields ...fieldError) {
	writeJSON(w, status, errorResponse{Status: "error", Code: code, Message: message, Errors: fields})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
