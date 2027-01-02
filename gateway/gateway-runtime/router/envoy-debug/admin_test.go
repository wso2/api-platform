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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGet(t *testing.T) {
	e := startEnvoy(t, "info", "")
	const profile = "\x1f\x8b\x08\x00binary\x00\xff\n"
	e.pages["/clusters"] = "orders::10.0.0.1:80::health_flags::healthy\n"
	e.pages[`/stats?filter=^http\.http\.`] = "http.http.downstream_rq_active: 3\n"
	e.pages["/heap_dump"] = profile

	for path, want := range map[string]string{
		"/clusters":                   e.pages["/clusters"],
		"clusters":                    e.pages["/clusters"],
		`/stats?filter=^http\.http\.`: "http.http.downstream_rq_active: 3\n",
		"/heap_dump":                  profile,
	} {
		code, stdout, stderr := e.run("get", path)
		if code != 0 || stdout != want || stderr != "" {
			t.Errorf("get %s: exit code %d, output %q, error %q, want %q", path, code, stdout, stderr, want)
		}
	}
}

func TestFailedCommands(t *testing.T) {
	e := startEnvoy(t, "info", "")
	for _, tt := range []struct {
		args string
		code int
		want string // part of standard error
	}{
		{"", 2, "a command is missing"},
		{"get", 2, `"get" takes 1 argument(s), got 0`},
		{"get /clusters /stats", 2, `"get" takes 1 argument(s), got 2`},
		{"get /clusters --for 5m", 2, `"get" does not take --for`},
		{"get /%zz", 2, "is not a valid path"},
		{"get /quitquitquit", 1, "the gateway does not allow the admin page /quitquitquit"},
		{"get /logging?level=debug", 1, "/logging changes Envoy, and get only reads"},
		{"get /nothing", 1, "Envoy has no admin page /nothing"},
		{"get /ready", 1, "Envoy answered 503 Service Unavailable: DRAINING"},
		{"log-level", 2, `unknown command "log-level"`},
		{"log-level raise", 2, `unknown command "log-level raise"`},
		{"log-level get debug", 2, `"log-level get" takes 0 argument(s), got 1`},
		{"log-level set", 2, `"log-level set" takes 1 argument(s), got 0`},
		{"log-level set debug --for soon", 2, "invalid value"},
		{"log-level set debug --show-values", 2, `"log-level set" does not take --show-values`},
		{"log-level set loud", 1, `there is no log level "loud": use trace, debug, info`},
		{"log-level set info", 1, "must be more detailed than the one Envoy started with, info"},
		{"log-level set warn", 1, "must be more detailed than the one Envoy started with, info"},
		{"log-level set debug --for 2h", 1, "--for must be a duration such as 15m, from 1s to 1h"},
		{"log-level set debug --for 10ms", 1, "--for must be a duration such as 15m, from 1s to 1h"},
		{"log-level set debug --loggers upstream,nothing", 1, `Envoy has no logger "nothing"`},
		{"log-level set debug --loggers http", 1, "including access tokens"},
		{"log-level set debug --loggers upstream,router", 1, "Add --allow-sensitive"},
		{"log-level set trace", 1, "including access tokens"},
		{"config", 2, `unknown command "config"`},
		{"config dump all", 2, `"config dump" takes 0 argument(s), got 1`},
	} {
		t.Run(tt.args, func(t *testing.T) {
			code, stdout, stderr := e.run(strings.Fields(tt.args)...)
			if code != tt.code || !strings.Contains(stderr, tt.want) {
				t.Errorf("exit code %d, error %q, want %d and %q", code, stderr, tt.code, tt.want)
			}
			if stdout != "" {
				t.Errorf("standard output holds %q", stdout)
			}
			if changed := e.changed(); changed != "" {
				t.Errorf("the command changed %s", changed)
			}
		})
	}
}

// A slow reader of the output must not end the call, and an Envoy that stops answering must.
func TestTimeout(t *testing.T) {
	const timeout = 300 * time.Millisecond
	// More than the buffers between the two hold.
	page := strings.Repeat("http.http.downstream_rq_active: 3\n", 200_000)
	e := startEnvoy(t, "info", "")
	e.pages["/stats"] = page

	output := slowWriter{pause: 3 * timeout}
	var errors bytes.Buffer
	get := command{admin: newAdminClient(e.socketPath, timeout), stdout: &output, stderr: &errors}
	if code := get.run([]string{"get", "/stats"}); code != 0 || output.String() != page {
		t.Errorf("slow reader: exit code %d, error %q, %d of %d bytes", code, errors.String(), output.Len(), len(page))
	}

	e.mu.Lock() // the fake answers nothing while this is held
	code := get.run([]string{"get", "/stats"})
	e.mu.Unlock()
	if code != 1 || !strings.Contains(errors.String(), "Envoy did not answer in time") {
		t.Errorf("stuck Envoy: exit code %d, error %q", code, errors.String())
	}
}

// slowWriter pauses before the first write.
type slowWriter struct {
	bytes.Buffer
	pause time.Duration
}

func (w *slowWriter) Write(p []byte) (int, error) {
	time.Sleep(w.pause)
	w.pause = 0
	return w.Buffer.Write(p)
}

func TestHelp(t *testing.T) {
	e := startEnvoy(t, "info", "")
	for _, args := range [][]string{{"--help"}, {"log-level", "set", "-h"}} {
		if code, stdout, _ := e.run(args...); code != 0 || !strings.HasPrefix(stdout, "Usage: envoy-debug") {
			t.Errorf("%v: exit code %d, output %q", args, code, stdout)
		}
	}
}

func TestEnvoyIsNotThere(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "stale.sock")
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "missing.sock"), stale} {
		e := &fakeEnvoy{socketPath: path}
		for _, args := range [][]string{{"get", "/clusters"}, {"log-level", "get"}, {"config", "dump"}} {
			code, _, stderr := e.run(args...)
			if code != 1 || !strings.Contains(stderr, path) && !strings.Contains(stderr, "socket") {
				t.Errorf("%v on %s: exit code %d, error %q", args, path, code, stderr)
			}
		}
	}
}
