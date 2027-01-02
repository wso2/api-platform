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
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func newTestCommand(path string) (command Command, stdout, stderr *bytes.Buffer) {
	stdout, stderr = new(bytes.Buffer), new(bytes.Buffer)
	return Command{Program: "policy-engine", SocketPath: path, Stdout: stdout, Stderr: stderr}, stdout, stderr
}

func TestIsCommand(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"-config", "config.toml"}, false},
		{[]string{"-config", "debug"}, false},
		{[]string{"debug"}, true},
		{[]string{"debug", "log-level", "get"}, true},
	} {
		if got := IsCommand(tt.args); got != tt.want {
			t.Errorf("IsCommand(%q) = %v, want %v", tt.args, got, tt.want)
		}
	}
}

func TestCommands(t *testing.T) {
	path := filepath.Join(socketDir(t), "debug.sock")
	s := startTestServer(t, path)
	s.SetConfigDump(func(showValues bool) ([]byte, error) { return json.Marshal(map[string]bool{"shown": showValues}) })

	until := ` until \d\d:\d\d:\d\d UTC \(\d+m\d+s left\), then info\n$`
	for _, tt := range []struct {
		args string
		want string // a pattern for standard output
	}{
		{"log-level get", `^Log level: info \(as configured\)\n$`},
		{"log-level set debug", `^Log level: debug` + until},
		{"log-level get", `^Log level: debug` + until},
		{"log-level set DEBUG --for 30m", `^Log level: debug until \d\d:\d\d:\d\d UTC \((30m0s|29m5\ds) left\), then info\n$`},
		{"log-level set --for=45m debug", `^Log level: debug until \d\d:\d\d:\d\d UTC \((45m0s|44m5\ds) left\), then info\n$`},
		{"log-level reset", `^Log level: info \(as configured\)\n$`},
		{"profile get heap", `^\x1f`},
		{"profile get goroutine", `^\x1f`},
		{"profile get cpu --seconds 1", `^\x1f`},
		{"config dump", `^{"shown":false}$`},
		{"config dump --show-values", `^{"shown":true}$`},
		{"--help", `^Usage: policy-engine debug `},
		{"log-level set --help", `^Usage: policy-engine debug `},
	} {
		t.Run(tt.args, func(t *testing.T) {
			command, stdout, stderr := newTestCommand(path)
			if code := command.Run(append([]string{"debug"}, strings.Fields(tt.args)...)); code != 0 {
				t.Fatalf("exit code %d: %s", code, stderr)
			}
			if !regexp.MustCompile(tt.want).Match(stdout.Bytes()) {
				t.Errorf("standard output = %.200q, want it to match %s", stdout, tt.want)
			}
		})
	}
}

// Standard output is usually redirected to a file, so a failure must leave it empty.
func TestFailedCommands(t *testing.T) {
	path := filepath.Join(socketDir(t), "debug.sock")
	startTestServer(t, path)

	for _, tt := range []struct {
		args string
		code int
		want string // part of standard error
	}{
		{"", 2, "a command is missing"},
		{"log-level", 2, "a command is missing"},
		{"log-level raise", 2, `unknown command "log-level raise"`},
		{"log-level set", 2, `"log-level set" takes 1 argument(s), got 0`},
		{"log-level get debug", 2, `"log-level get" takes 0 argument(s), got 1`},
		{"log-level set debug --until 15m", 2, "flag provided but not defined: -until"},
		{"log-level get --for 15m", 2, `"log-level get" does not take --for`},
		{"profile get heap --show-values", 2, `"profile get" does not take --show-values`},
		{"profile get cmdline", 2, `there is no profile type "cmdline"`},
		{"profile get cpu --seconds soon", 2, "invalid value"},
		{"log-level set loud", 1, "level: must be debug, info, warn or error"},
		{"log-level set error", 1, "level: must be at least as detailed as the configured level, info"},
		{"log-level set debug --for 2h", 1, "duration: must be a duration such as 15m, from 1s to 1h"},
		{"profile get heap --seconds 5", 1, "seconds: applies to cpu, block and mutex only"},
		{"profile get cpu --seconds -40", 1, "seconds: must be a whole number from 1 to 120"},
		{"profile get cpu --seconds 600", 1, "seconds: must be a whole number from 1 to 120"},
		{"config dump", 1, "The configuration is not loaded yet"},
	} {
		t.Run(tt.args, func(t *testing.T) {
			command, stdout, stderr := newTestCommand(path)
			if code := command.Run(append([]string{"debug"}, strings.Fields(tt.args)...)); code != tt.code {
				t.Errorf("exit code = %d, want %d", code, tt.code)
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("standard error = %q, want it to contain %q", stderr, tt.want)
			}
			if stdout.Len() != 0 {
				t.Errorf("standard output = %q, want nothing", stdout)
			}
		})
	}
}

func TestCommandWithoutARunningProcess(t *testing.T) {
	path := filepath.Join(socketDir(t), "debug.sock")
	command, _, stderr := newTestCommand(path)
	if code := command.Run([]string{"debug", "log-level", "get"}); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	for _, want := range []string{"does not answer on " + path, "debug_socket.enabled"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("standard error = %q, want it to contain %q", stderr, want)
		}
	}
}

func TestIsTerminal(t *testing.T) {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	file, err := os.Create(filepath.Join(t.TempDir(), "heap.pprof"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if isTerminal(null) || isTerminal(file) || isTerminal(new(bytes.Buffer)) {
		t.Error("the null device, a file or a buffer was taken for a terminal")
	}
	if tty, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0); err == nil {
		defer tty.Close()
		if !isTerminal(tty) {
			t.Error("a pseudo-terminal was not recognised")
		}
	}
}
