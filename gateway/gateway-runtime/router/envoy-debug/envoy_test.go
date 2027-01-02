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

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain lets the test binary stand in for envoy-debug: "log-level set" starts itself again.
func TestMain(m *testing.M) {
	if os.Getenv(socketPathVariable) != "" {
		main()
	}
	os.Exit(m.Run())
}

// fakeEnvoy is the part of Envoy's admin interface that envoy-debug uses.
type fakeEnvoy struct {
	mu                  sync.Mutex
	levels              map[string]string
	started, components string
	pages               map[string]string
	socketPath          string
}

// startEnvoy serves a fake Envoy that started with the given log levels.
func startEnvoy(t *testing.T, started, components string) *fakeEnvoy {
	t.Helper()
	// Short enough for a unix socket path on every platform.
	dir, err := os.MkdirTemp("/tmp", "envoy")
	if err != nil {
		t.Fatal(err)
	}
	e := &fakeEnvoy{
		levels:  map[string]string{},
		started: started, components: components, pages: map[string]string{},
		socketPath: filepath.Join(dir, "admin.sock"),
	}
	for _, name := range append([]string{"ext_proc", "http", "router"}, plainLoggers...) {
		e.levels[name] = started
	}
	// The command line also takes "warn", which the admin interface prints as "warning".
	e.setPaths(strings.ReplaceAll(components, ":warn,", ":warning,"))
	listener, err := net.Listen("unix", e.socketPath)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: e}
	go server.Serve(listener)
	t.Cleanup(func() {
		// A process that waits to put the level back must not outlive its test.
		e.run("log-level", "reset")
		server.Close()
		os.RemoveAll(dir)
	})
	t.Setenv(socketPathVariable, e.socketPath)
	return e
}

// run runs envoy-debug against the fake.
func (e *fakeEnvoy) run(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = command{admin: newAdminClient(e.socketPath, envoyTimeout), stdout: &out, stderr: &errOut}.run(args)
	return code, out.String(), errOut.String()
}

// changed returns the loggers that are not at the level Envoy started with.
func (e *fakeEnvoy) changed() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var changed []string
	for _, name := range slices.Sorted(maps.Keys(e.levels)) {
		if e.levels[name] != e.started {
			changed = append(changed, name+":"+e.levels[name])
		}
	}
	return strings.Join(changed, ",")
}

func (e *fakeEnvoy) waitForChanged(t *testing.T, want string) {
	t.Helper()
	for range 100 {
		if e.changed() == want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the changed loggers are %q, want %q", e.changed(), want)
}

func (e *fakeEnvoy) setPaths(paths string) {
	for _, pair := range strings.Split(paths, ",") {
		if name, level, found := strings.Cut(pair, ":"); found {
			e.levels[name] = level
		}
	}
}

func (e *fakeEnvoy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch r.URL.Path {
	case "/server_info":
		json.NewEncoder(w).Encode(map[string]any{"state": "LIVE", "command_line_options": map[string]any{
			"log_level": e.started, "component_log_level": e.components,
		}})
	case "/logging":
		if r.Method != http.MethodPost {
			http.Error(w, "Method GET not allowed, POST required.", http.StatusMethodNotAllowed)
			return
		}
		for _, pair := range strings.Split("all:"+r.URL.Query().Get("level")+","+r.URL.Query().Get("paths"), ",") {
			if _, level, _ := strings.Cut(pair, ":"); level != "" && !slices.Contains(levels, level) {
				http.Error(w, "error: unknown logger level", http.StatusBadRequest)
				return
			}
		}
		if level := r.URL.Query().Get("level"); level != "" {
			for name := range e.levels {
				e.levels[name] = level
			}
		}
		e.setPaths(r.URL.Query().Get("paths"))
		fmt.Fprintln(w, "active loggers:")
		for _, name := range slices.Sorted(maps.Keys(e.levels)) {
			fmt.Fprintf(w, "  %s: %s\n", name, e.levels[name])
		}
		fmt.Fprintln(w)
	case "/quitquitquit":
		http.Error(w, "request to path /quitquitquit not allowed", http.StatusForbidden)
	case "/ready":
		http.Error(w, "DRAINING", http.StatusServiceUnavailable)
	default:
		page, found := e.pages[r.URL.RequestURI()]
		if !found {
			http.Error(w, "invalid path. admin commands are:", http.StatusNotFound)
			return
		}
		fmt.Fprint(w, page)
	}
}
