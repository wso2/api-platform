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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const plainAtDebug = "conn_handler:debug,connection:debug,pool:debug,upstream:debug"

func TestLogLevelGoesBackByItself(t *testing.T) {
	e := startEnvoy(t, "info", "")
	code, stdout, stderr := e.run("log-level", "set", "debug", "--for", "1s")
	if code != 0 || e.changed() != plainAtDebug {
		t.Fatalf("exit code %d, error %q, changed %q", code, stderr, e.changed())
	}
	if !strings.Contains(stdout, "Log level: info, changed until ") || !strings.Contains(stdout, "  debug: conn_handler, connection, pool, upstream\n") {
		t.Errorf("the command printed %q", stdout)
	}
	e.waitForChanged(t, "")
	if _, stdout, _ := e.run("log-level", "get"); !strings.HasPrefix(stdout, "Log level: info (as Envoy started)\n") {
		t.Errorf("after the change log-level get printed %q", stdout)
	}
}

func TestLogLevelReset(t *testing.T) {
	e := startEnvoy(t, "info", "")
	e.run("log-level", "set", "debug")
	if code, stdout, stderr := e.run("log-level", "reset"); code != 0 || !strings.Contains(stdout, "(as Envoy started)") {
		t.Errorf("exit code %d, output %q, error %q", code, stdout, stderr)
	}
	if changed := e.changed(); changed != "" {
		t.Errorf("%s is still changed", changed)
	}

	// A change somebody made on the admin interface, which has no timer.
	e.mu.Lock()
	e.levels["http"] = "trace"
	e.mu.Unlock()
	if _, stdout, _ := e.run("log-level", "get"); !strings.Contains(stdout, "changed until somebody runs log-level reset:\n  trace: http\n") {
		t.Errorf("log-level get printed %q", stdout)
	}
	e.run("log-level", "reset")
	if changed := e.changed(); changed != "" {
		t.Errorf("%s is still changed", changed)
	}
}

// The first timer must not end the second change early, nor leave its own loggers changed.
func TestANewChangeReplacesTheLast(t *testing.T) {
	e := startEnvoy(t, "info", "")
	e.run("log-level", "set", "debug", "--for", "2s")
	if code, _, stderr := e.run("log-level", "set", "trace", "--loggers", "http", "--allow-sensitive", "--for", "4s"); code != 0 {
		t.Fatal(stderr)
	}
	e.waitForChanged(t, "http:trace")
	timer, running := command{admin: newAdminClient(e.socketPath, envoyTimeout)}.runningTimer()
	if !running {
		t.Fatal("no timer is running")
	}
	for range 25 { // past the end of the first change
		if e.changed() != "http:trace" {
			t.Fatalf("the change ended early, %s is changed", e.changed())
		}
		time.Sleep(100 * time.Millisecond)
	}
	e.waitForChanged(t, "")
	if left := timer.Until; left.IsZero() {
		t.Error("the timer file holds no end")
	}
}

// A mistake must leave the change that is active alone.
func TestARefusedChangeKeepsTheLast(t *testing.T) {
	e := startEnvoy(t, "info", "")
	e.run("log-level", "set", "debug")
	if code, _, _ := e.run("log-level", "set", "debug", "--loggers", "http"); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	if e.changed() != plainAtDebug {
		t.Errorf("the changed loggers are %q", e.changed())
	}
}

// Envoy can start with a level of its own for some loggers.
func TestLogLevelGoesBackToTheComponentLevels(t *testing.T) {
	e := startEnvoy(t, "error", "router:warn,upstream:info")
	if _, stdout, _ := e.run("log-level", "get"); !strings.HasPrefix(stdout, "Log level: error (as Envoy started)\n") {
		t.Errorf("before any change log-level get printed %q", stdout)
	}
	if code, _, stderr := e.run("log-level", "set", "info", "--loggers", "pool"); code != 0 {
		t.Fatal(stderr)
	}
	if got := e.changed(); got != "pool:info,router:warning,upstream:info" {
		t.Errorf("the changed loggers are %q", got)
	}
	e.run("log-level", "reset")
	if got := e.changed(); got != "router:warning,upstream:info" {
		t.Errorf("after the reset the changed loggers are %q", got)
	}
}

// The process that puts the level back must not keep kubectl exec waiting, and must outlive its
// connection. Here the command runs as it does there, in a process of its own.
func TestTheTimerOutlivesTheCommand(t *testing.T) {
	e := startEnvoy(t, "info", "")
	set := exec.Command(os.Args[0], "log-level", "set", "debug", "--for", "3s")
	set.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	start := time.Now()
	output, err := set.CombinedOutput() // returns when nobody holds the output open any more
	if took := time.Since(start); err != nil || took > 2*time.Second {
		t.Fatalf("the command took %v: %v, %s", took, err, output)
	}
	_ = syscall.Kill(-set.Process.Pid, syscall.SIGHUP)
	time.Sleep(200 * time.Millisecond)
	if _, running := (command{admin: newAdminClient(e.socketPath, envoyTimeout)}).runningTimer(); !running || e.changed() != plainAtDebug {
		t.Errorf("after a hangup the timer runs: %t, changed loggers %q", running, e.changed())
	}
	e.waitForChanged(t, "")
}

// The level must go back also when the command was killed before it heard of the change.
func TestNobodyWaitsForTheReport(t *testing.T) {
	e := startEnvoy(t, "info", "")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	reader.Close()
	hold := exec.Command(os.Args[0], append(strings.Fields(holdCommand), "debug", "--for=1s", "--loggers=upstream")...)
	hold.Stdout = writer
	if err := hold.Start(); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	e.waitForChanged(t, "upstream:debug")
	if err := hold.Wait(); err != nil || e.changed() != "" {
		t.Errorf("the process ended with %v, changed loggers %q", err, e.changed())
	}
}

// What a timer file says counts only while its process is alive.
func TestAnOldTimerFileIsNotBelieved(t *testing.T) {
	e := startEnvoy(t, "info", "")
	file := filepath.Join(filepath.Dir(e.socketPath), "envoy-debug.timer")
	// A wrong guess would signal this process.
	if err := os.WriteFile(file, []byte(`{"pid":1,"until":"2999-01-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, running := (command{admin: newAdminClient(e.socketPath, envoyTimeout)}).runningTimer(); running {
		t.Error("the timer of a process that is gone counts as running")
	}
	if code, stdout, stderr := e.run("log-level", "set", "debug"); code != 0 || strings.Contains(stdout, "2999") {
		t.Errorf("exit code %d, output %q, error %q", code, stdout, stderr)
	}
}
