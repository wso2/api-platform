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

package debugapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"syscall"
	"testing"
	"time"
)

// newTestServer returns a server whose handler can be called without a socket.
func newTestServer(t *testing.T, configured slog.Level) *Server {
	t.Helper()
	level := NewLogLevel(configured)
	captureLog(t, level)
	t.Cleanup(func() { level.Reset() })
	return newServer(Config{LogLevel: level})
}

func call(s *Server, method, path, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(recorder, httptest.NewRequest(method, path, strings.NewReader(body)))
	return recorder
}

// wantError checks the status and the shape every error answer has.
func wantError(t *testing.T, got *httptest.ResponseRecorder, status int, code string) errorResponse {
	t.Helper()
	var body errorResponse
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatalf("the error is not JSON: %v: %q", err, got.Body)
	}
	if got.Code != status || body.Status != "error" || body.Code != code || body.Message == "" {
		t.Errorf("got %d %+v, want %d with status error, code %s and a message", got.Code, body, status, code)
	}
	return body
}

// socketDir returns a directory short enough for a unix socket path on every platform.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dbg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func startTestServer(t *testing.T, path string) *Server {
	t.Helper()
	level := NewLogLevel(slog.LevelInfo)
	captureLog(t, level)
	s, err := Start(Config{SocketPath: path, LogLevel: level})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		level.Reset()
		s.Close()
	})
	return s
}

func TestSocketIsPrivateWhateverTheUmaskIs(t *testing.T) {
	previous := syscall.Umask(0)
	defer syscall.Umask(previous)
	dir := socketDir(t)
	path := filepath.Join(dir, "debug.sock")

	s := startTestServer(t, path)
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode() != os.ModeSocket|0o600 {
		t.Errorf("socket mode = %v, want a socket with 0600", info.Mode())
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("the directory holds %v, want only the socket", files)
	}

	if err := s.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket is still there after Close: %v", err)
	}
}

func TestStartReplacesAStaleSocketOnly(t *testing.T) {
	path := filepath.Join(socketDir(t), "debug.sock")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false) // what a killed process leaves behind
	stale.Close()

	startTestServer(t, path)
	command, out, _ := newTestCommand(path)
	if code := command.Run([]string{"debug", "log-level", "get"}); code != 0 || out.Len() == 0 {
		t.Errorf("the socket that replaced the stale one does not answer: exit code %d", code)
	}

	file := filepath.Join(socketDir(t), "debug.sock")
	if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Start(Config{SocketPath: file, LogLevel: NewLogLevel(slog.LevelInfo)}); err == nil {
		t.Error("Start replaced a file that is not a socket")
	}
	if content, _ := os.ReadFile(file); string(content) != "keep" {
		t.Errorf("the file now holds %q", content)
	}
}

// A second process that fails to start must not cut off the one that runs.
func TestStartKeepsTheSocketOfARunningProcess(t *testing.T) {
	path := filepath.Join(socketDir(t), "debug.sock")
	startTestServer(t, path)
	if _, err := Start(Config{SocketPath: path, LogLevel: NewLogLevel(slog.LevelInfo)}); err == nil {
		t.Error("Start replaced a socket that is in use")
	}
	command, _, _ := newTestCommand(path)
	if code := command.Run([]string{"debug", "log-level", "get"}); code != 0 {
		t.Errorf("the running process no longer answers: exit code %d", code)
	}
}

func TestOnlyOneOfManyStartsGetsTheSocket(t *testing.T) {
	path := filepath.Join(socketDir(t), "debug.sock")
	for range 20 {
		servers := make(chan *Server)
		for range 8 {
			go func() {
				s, _ := Start(Config{SocketPath: path, LogLevel: NewLogLevel(slog.LevelInfo)})
				servers <- s
			}()
		}
		var started []*Server
		for range 8 {
			if s := <-servers; s != nil {
				started = append(started, s)
			}
		}
		if len(started) != 1 {
			t.Errorf("%d processes got the socket, want 1", len(started))
		}
		for _, s := range started {
			s.Close()
		}
	}
}

func TestStartFailsWithoutADirectory(t *testing.T) {
	s, err := Start(Config{SocketPath: filepath.Join(socketDir(t), "missing", "debug.sock"), LogLevel: NewLogLevel(slog.LevelInfo)})
	if err == nil {
		t.Fatal("Start succeeded in a directory that does not exist")
	}
	// What the processes do next: they keep running without the socket.
	s.SetConfigDump(func(bool) ([]byte, error) { return nil, nil })
	if err := s.Close(); err != nil {
		t.Errorf("Close on a nil server: %v", err)
	}
}

func TestLogLevelOperations(t *testing.T) {
	s := newTestServer(t, slog.LevelInfo)
	status := func(got *httptest.ResponseRecorder) LogLevelStatus {
		t.Helper()
		var body LogLevelStatus
		if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
			t.Fatalf("got %d %q: %v", got.Code, got.Body, err)
		}
		return body
	}

	if got := call(s, "GET", BasePath+"/log-level", "").Body.String(); got != `{"level":"info","configuredLevel":"info"}`+"\n" {
		t.Errorf("without an override the answer is %q", got)
	}
	got := status(call(s, "POST", BasePath+"/log-level/override", `{"level":"debug"}`))
	if got.Level != "debug" || got.ConfiguredLevel != "info" || got.ExpiresAt == nil {
		t.Fatalf("after the override: %+v", got)
	}
	if left := time.Until(*got.ExpiresAt); left > DefaultOverrideDuration || left < DefaultOverrideDuration-time.Minute {
		t.Errorf("without a duration the override lasts %v, want %v", left, DefaultOverrideDuration)
	}
	got = status(call(s, "POST", BasePath+"/log-level/override", `{"level":"debug","duration":"1h"}`))
	if left := time.Until(*got.ExpiresAt); left > time.Hour || left < 59*time.Minute {
		t.Errorf("the override lasts %v, want 1h", left)
	}
	if got := status(call(s, "POST", BasePath+"/log-level/reset", "")); got != (LogLevelStatus{Level: "info", ConfiguredLevel: "info"}) {
		t.Errorf("after the reset: %+v", got)
	}
}

func TestInvalidOverridesChangeNothing(t *testing.T) {
	s := newTestServer(t, slog.LevelInfo)
	tests := []struct {
		name, body string
		fields     []string // the fields the answer names
	}{
		{"no body", ``, nil},
		{"not JSON", `level=debug`, nil},
		{"unknown field", `{"level":"debug","for":"15m"}`, nil},
		{"too large", `{"level":"` + strings.Repeat("d", maxRequestBytes) + `"}`, nil},
		{"text after the object", `{"level":"debug"}NOT_JSON`, nil},
		{"two objects", `{"level":"debug"}{"level":"debug"}`, nil},
		{"too large after the object", `{"level":"debug"}` + strings.Repeat(" ", maxRequestBytes), nil},
		{"no level", `{}`, []string{"level"}},
		{"unknown level", `{"level":"trace"}`, []string{"level"}},
		{"quieter than configured", `{"level":"warn"}`, []string{"level"}},
		{"duration without a unit", `{"level":"debug","duration":"15"}`, []string{"duration"}},
		{"negative duration", `{"level":"debug","duration":"-5m"}`, []string{"duration"}},
		{"no time at all", `{"level":"debug","duration":"0s"}`, []string{"duration"}},
		{"longer than the limit", `{"level":"debug","duration":"61m"}`, []string{"duration"}},
		{"both wrong", `{"level":"loud","duration":"forever"}`, []string{"level", "duration"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := wantError(t, call(s, "POST", BasePath+"/log-level/override", tt.body), http.StatusBadRequest, codeValidationFailed)
			var fields []string
			for _, f := range body.Errors {
				fields = append(fields, f.Field)
			}
			if strings.Join(fields, ",") != strings.Join(tt.fields, ",") {
				t.Errorf("the answer names %v, want %v", fields, tt.fields)
			}
			if got := s.cfg.LogLevel.Status(); got.Level != "info" || got.ExpiresAt != nil {
				t.Errorf("the level changed to %+v", got)
			}
		})
	}
}

func TestUnknownPathsAndMethods(t *testing.T) {
	s := newTestServer(t, slog.LevelInfo)
	wantError(t, call(s, "GET", "/", ""), http.StatusNotFound, codeNotFound)
	wantError(t, call(s, "GET", "/debug/pprof/cmdline", ""), http.StatusNotFound, codeNotFound)
	wantError(t, call(s, "GET", BasePath+"/profiles/cmdline", ""), http.StatusNotFound, codeNotFound)
	wantError(t, call(s, "GET", BasePath+"/profiles/trace", ""), http.StatusNotFound, codeNotFound)

	got := call(s, "GET", BasePath+"/log-level/override", "")
	wantError(t, got, http.StatusMethodNotAllowed, codeMethodNotAllowed)
	if allow := got.Header().Get("Allow"); allow != "POST" {
		t.Errorf("Allow = %q, want POST", allow)
	}
	wantError(t, call(s, "POST", BasePath+"/config-dump", ""), http.StatusMethodNotAllowed, codeMethodNotAllowed)
}

// isProfile reports whether data is gzip-compressed, as the profiles go tool pprof reads are.
func isProfile(data []byte) bool { return bytes.HasPrefix(data, []byte{0x1f, 0x8b}) }

func TestProfiles(t *testing.T) {
	s := newTestServer(t, slog.LevelInfo)
	for profileType, recorded := range profileTypes {
		t.Run(profileType, func(t *testing.T) {
			path := BasePath + "/profiles/" + profileType
			if recorded {
				path += "?seconds=1"
			}
			got := call(s, "GET", path, "")
			if got.Code != http.StatusOK || !isProfile(got.Body.Bytes()) {
				t.Fatalf("got %d, %d bytes, want a profile", got.Code, got.Body.Len())
			}
			if contentType := got.Header().Get("Content-Type"); contentType != "application/octet-stream" {
				t.Errorf("Content-Type = %q", contentType)
			}
		})
	}
}

func TestProfileSeconds(t *testing.T) {
	s := newTestServer(t, slog.LevelInfo)
	for _, path := range []string{
		"/profiles/cpu?seconds=0", "/profiles/cpu?seconds=121", "/profiles/block?seconds=-1",
		"/profiles/mutex?seconds=ten", "/profiles/heap?seconds=5", "/profiles/goroutine?seconds=5",
	} {
		body := wantError(t, call(s, "GET", BasePath+path, ""), http.StatusBadRequest, codeValidationFailed)
		if len(body.Errors) != 1 || body.Errors[0].Field != "seconds" {
			t.Errorf("%s: the answer names %v, want seconds", path, body.Errors)
		}
	}
}

func TestOneProfileAtATime(t *testing.T) {
	s := newTestServer(t, slog.LevelInfo)
	s.profiling.Lock()
	wantError(t, call(s, "GET", BasePath+"/profiles/heap", ""), http.StatusConflict, codeConflict)
	s.profiling.Unlock()
	if got := call(s, "GET", BasePath+"/profiles/heap", ""); got.Code != http.StatusOK {
		t.Errorf("got %d after the other profile was done", got.Code)
	}

	// A CPU profile the admin API started.
	if err := pprof.StartCPUProfile(io.Discard); err != nil {
		t.Fatal(err)
	}
	defer pprof.StopCPUProfile()
	wantError(t, call(s, "GET", BasePath+"/profiles/cpu?seconds=1", ""), http.StatusConflict, codeConflict)
}

// The runtime does not tell the block rate, so this checks whether blocking is sampled.
func TestBlockingIsSampledOnlyDuringARecording(t *testing.T) {
	s := newTestServer(t, slog.LevelInfo)
	got := call(s, "GET", BasePath+"/profiles/block?seconds=1", "")
	reader, err := gzip.NewReader(got.Body)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	// The handler's own wait is a blocking event.
	if !bytes.Contains(profile, []byte("serveDeltaProfile")) {
		t.Error("nothing was sampled during the recording")
	}
	sampled := pprof.Lookup("block").Count()
	<-time.After(20 * time.Millisecond)
	if pprof.Lookup("block").Count() != sampled {
		t.Error("blocking is still sampled after the recording")
	}
}

// The gateway must not keep paying for sampling after a recording, and a gateway configured to
// sample must keep its own rate.
func TestRecordingRestoresTheSamplingRates(t *testing.T) {
	for _, configured := range []int{0, 7} {
		s := newTestServer(t, slog.LevelInfo)
		runtime.SetMutexProfileFraction(configured)
		defer runtime.SetMutexProfileFraction(0)

		during := make(chan int)
		go func() {
			time.Sleep(500 * time.Millisecond)
			during <- runtime.SetMutexProfileFraction(-1)
		}()
		call(s, "GET", BasePath+"/profiles/mutex?seconds=1", "")
		if got, want := <-during, samplingRate(configured, recordingMutexProfileFraction); got != want {
			t.Errorf("configured %d: the fraction is %d while recording, want %d", configured, got, want)
		}
		if got := runtime.SetMutexProfileFraction(-1); got != configured {
			t.Errorf("the fraction is %d after the recording, want %d", got, configured)
		}
	}
}

func TestRecordingStopsWhenTheCallerIsGone(t *testing.T) {
	s := newTestServer(t, slog.LevelInfo)
	for _, profileType := range []string{"cpu", "block", "mutex"} {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		request := httptest.NewRequest("GET", BasePath+"/profiles/"+profileType+"?seconds=60", nil).WithContext(ctx)
		started := time.Now()
		s.http.Handler.ServeHTTP(httptest.NewRecorder(), request)
		cancel()
		if took := time.Since(started); took > 5*time.Second {
			t.Errorf("the %s recording went on for %v after the caller was gone", profileType, took)
		}
	}
}

// The read deadline cancels a request in progress, so it must outlast the longest recording.
func TestTimeoutsOutlastTheLongestRecording(t *testing.T) {
	s := newTestServer(t, slog.LevelInfo)
	longest := maxRecordingSeconds * time.Second
	if s.http.ReadTimeout <= longest || s.http.WriteTimeout <= longest {
		t.Errorf("ReadTimeout %v and WriteTimeout %v must be longer than %v", s.http.ReadTimeout, s.http.WriteTimeout, longest)
	}
}

func TestConfigDump(t *testing.T) {
	s := newTestServer(t, slog.LevelInfo)
	wantError(t, call(s, "GET", BasePath+"/config-dump", ""), http.StatusServiceUnavailable, codeServiceUnavailable)

	s.SetConfigDump(func(showValues bool) ([]byte, error) { return json.Marshal(map[string]bool{"shown": showValues}) })
	for query, want := range map[string]string{
		"": `{"shown":false}`, "?showValues=false": `{"shown":false}`, "?showValues=true": `{"shown":true}`,
	} {
		if got := call(s, "GET", BasePath+"/config-dump"+query, ""); got.Code != http.StatusOK || got.Body.String() != want {
			t.Errorf("%q: got %d %s, want %s", query, got.Code, got.Body, want)
		}
	}
	wantError(t, call(s, "GET", BasePath+"/config-dump?showValues=yes", ""), http.StatusBadRequest, codeValidationFailed)

	s.SetConfigDump(func(bool) ([]byte, error) { return nil, errors.New("db password is hunter2") })
	got := call(s, "GET", BasePath+"/config-dump", "")
	wantError(t, got, http.StatusInternalServerError, codeInternalError)
	if strings.Contains(got.Body.String(), "hunter2") {
		t.Errorf("the answer carries the internal error: %s", got.Body)
	}
}

// openapi.yaml is written by hand, so check that it and the server name the same operations.
func TestOpenAPIDescribesEveryRoute(t *testing.T) {
	spec, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(spec)
	if !strings.Contains(text, "url: http://localhost"+BasePath+"\n") {
		t.Errorf("openapi.yaml does not name the base path %s", BasePath)
	}
	routes := newServer(Config{}).routes()
	for _, r := range routes {
		if !strings.Contains(text, "\n  "+r.path+":\n    "+strings.ToLower(r.method)+":\n") {
			t.Errorf("openapi.yaml does not describe %s %s", r.method, r.path)
		}
	}
	if got := strings.Count(text, "\n      operationId: "); got != len(routes) {
		t.Errorf("openapi.yaml describes %d operations, the server has %d", got, len(routes))
	}
	for profileType := range profileTypes {
		if !strings.Contains(text, "\n          - "+profileType+"\n") {
			t.Errorf("openapi.yaml does not list the profile type %s", profileType)
		}
	}
}
