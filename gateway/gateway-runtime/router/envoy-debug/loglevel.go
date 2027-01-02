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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	defaultDuration = 15 * time.Minute
	maxDuration     = time.Hour

	// holdCommand is "log-level set" in the process that stays behind. It is not for people, so
	// the usage text leaves it out.
	holdCommand = "log-level hold"
)

// levels are the names Envoy's admin interface uses, the most detailed first.
var levels = []string{"trace", "debug", "info", "warning", "error", "critical", "off"}

// adminLevel returns a level as the admin interface names it. Envoy's command line also takes "warn".
func adminLevel(level string) string {
	if level == "warn" {
		return "warning"
	}
	return level
}

// plainLoggers are the loggers a change applies to unless others are named. At debug they print
// addresses, cluster names and the reasons for failures, checked in the source of Envoy v1.39.6.
// Others can print request headers and bodies: http, router and ext_proc do.
var plainLoggers = []string{"conn_handler", "connection", "pool", "upstream"}

// levelChange is what "log-level set" is asked for.
type levelChange struct {
	level          string
	loggers        []string
	duration       time.Duration
	allowSensitive bool
}

// logLevels is the state of Envoy's loggers.
type logLevels struct {
	current map[string]string
	// started and components are the --log-level and --component-log-level Envoy started with.
	started, components string
}

// startedAt returns the level Envoy started the logger with.
func (s logLevels) startedAt(name string) string {
	for _, component := range strings.Split(s.components, ",") {
		if level, found := strings.CutPrefix(component, name+":"); found {
			return level
		}
	}
	return s.started
}

func (a *adminClient) logLevels() (logLevels, error) {
	page, err := a.read(http.MethodPost, "/logging")
	if err != nil {
		return logLevels{}, err
	}
	state := logLevels{current: map[string]string{}}
	for line := range strings.Lines(string(page)) {
		// "  upstream: info", below a line that says "active loggers:".
		if name, level, found := strings.Cut(strings.TrimSpace(line), ": "); found && slices.Contains(levels, level) {
			state.current[name] = level
		}
	}

	info, err := a.read(http.MethodGet, "/server_info")
	if err != nil {
		return logLevels{}, err
	}
	var server struct {
		Options struct {
			LogLevel          string `json:"log_level"`
			ComponentLogLevel string `json:"component_log_level"`
		} `json:"command_line_options"`
	}
	if err := json.Unmarshal(info, &server); err != nil {
		return logLevels{}, fmt.Errorf("read /server_info: %w", err)
	}
	state.started = server.Options.LogLevel
	components := strings.Split(server.Options.ComponentLogLevel, ",")
	for i, component := range components {
		if name, level, found := strings.Cut(component, ":"); found {
			components[i] = name + ":" + adminLevel(level)
		}
	}
	state.components = strings.Join(components, ",")
	if !slices.Contains(levels, state.started) {
		return logLevels{}, fmt.Errorf("Envoy reports the unknown log level %q", state.started)
	}
	return state, nil
}

// setLevels sets the named loggers, written as Envoy does: "upstream:debug,pool:debug".
func (a *adminClient) setLevels(loggers string) error {
	_, err := a.read(http.MethodPost, "/logging?paths="+url.QueryEscape(loggers))
	return err
}

// restoreLevels sets every logger to the level Envoy started with.
func (a *adminClient) restoreLevels() error {
	state, err := a.logLevels()
	if err != nil {
		return err
	}
	if _, err := a.read(http.MethodPost, "/logging?level="+state.started); err != nil {
		return err
	}
	if state.components == "" {
		return nil
	}
	return a.setLevels(state.components)
}

// paths checks the change and returns it as Envoy takes it.
func (l levelChange) paths(state logLevels) (string, error) {
	level := adminLevel(strings.ToLower(l.level))
	detail := slices.Index(levels, level)
	switch {
	case detail < 0:
		return "", fmt.Errorf("there is no log level %q: use %s", l.level, strings.Join(levels, ", "))
	case detail >= slices.Index(levels, state.started):
		return "", fmt.Errorf("the level must be more detailed than the one Envoy started with, %s", state.started)
	case l.duration < time.Second || l.duration > maxDuration:
		return "", errors.New("--for must be a duration such as 15m, from 1s to 1h")
	}
	var paths []string
	sensitive := level == "trace"
	for _, name := range l.loggers {
		if _, known := state.current[name]; !known {
			return "", fmt.Errorf("Envoy has no logger %q. \"envoy-debug log-level get\" lists them", name)
		}
		sensitive = sensitive || !slices.Contains(plainLoggers, name)
		paths = append(paths, name+":"+level)
	}
	if sensitive && !l.allowSensitive {
		return "", fmt.Errorf("this can print request headers and bodies, including access tokens. Only %s at debug are known not to. "+
			"Add --allow-sensitive to do it anyway", strings.Join(plainLoggers, ", "))
	}
	return strings.Join(paths, ","), nil
}

func (c command) showLogLevel() error {
	state, err := c.admin.logLevels()
	if err != nil {
		return err
	}
	return c.printLogLevel(state)
}

// printLogLevel prints the level Envoy started with and the loggers that differ from it.
func (c command) printLogLevel(state logLevels) error {
	changed := map[string][]string{}
	for name, level := range state.current {
		if level != state.startedAt(name) {
			changed[level] = append(changed[level], name)
		}
	}
	if len(changed) == 0 {
		names := make([]string, 0, len(state.current))
		for name := range state.current {
			names = append(names, name)
		}
		slices.Sort(names)
		_, err := fmt.Fprintf(c.stdout, "Log level: %s (as Envoy started)\nLoggers: %s\n", state.started, strings.Join(names, ", "))
		return err
	}
	until := "changed until somebody runs log-level reset"
	if timer, running := c.runningTimer(); running {
		until = "changed until " + clock(timer.Until)
	}
	fmt.Fprintf(c.stdout, "Log level: %s, %s:\n", state.started, until)
	for _, level := range levels {
		if names := changed[level]; len(names) > 0 {
			slices.Sort(names)
			fmt.Fprintf(c.stdout, "  %s: %s\n", level, strings.Join(names, ", "))
		}
	}
	return nil
}

// resetLogLevel also undoes changes made without a timer, by calling the admin interface.
func (c command) resetLogLevel() error {
	lock, err := c.takeTimerLock()
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := c.admin.restoreLevels(); err != nil {
		return err
	}
	return c.showLogLevel()
}

// holdReport is what the process that stays behind tells the one that started it.
type holdReport struct {
	Error string `json:"error,omitempty"`
}

// setLogLevel changes the level and returns. Envoy has no timer, so a second process stays behind
// in the container to put the level back. It runs in a session of its own: it must outlive this
// command and a dropped kubectl exec connection.
func (c command) setLogLevel(change levelChange) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	args := append(strings.Fields(holdCommand), change.level, "--for="+change.duration.String(),
		"--loggers="+strings.Join(change.loggers, ","), fmt.Sprintf("--allow-sensitive=%t", change.allowSensitive))
	// Standard input and error are the null device: an open stream would keep kubectl exec waiting.
	hold := exec.Command(self, args...)
	hold.Stdout = writer
	hold.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = hold.Start()
	writer.Close()
	if err != nil {
		return err
	}
	var report holdReport
	if err := json.NewDecoder(reader).Decode(&report); err != nil {
		return errors.New("the log level was not changed: the process that puts it back did not start")
	}
	if report.Error != "" {
		return errors.New(report.Error)
	}
	return c.showLogLevel()
}

// holdLogLevel changes the level, reports, waits and puts the level back.
func (c command) holdLogLevel(change levelChange) error {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	lock, err := c.applyLogLevel(change)
	report := holdReport{}
	if err != nil {
		report.Error = err.Error()
	}
	// The other process may be gone; the level still has to go back.
	signal.Ignore(syscall.SIGPIPE)
	_ = json.NewEncoder(c.stdout).Encode(report)
	if file, ok := c.stdout.(*os.File); ok {
		file.Close()
	}
	if lock == nil {
		return err
	}
	defer lock.Close()

	// A change that failed may have been made all the same, if Envoy only answered too late.
	if err == nil {
		select {
		case <-time.After(change.duration):
		case <-stop:
		}
	}
	for range 10 {
		if err = c.admin.restoreLevels(); err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return err
}

// applyLogLevel changes the level. It returns the timer lock once the level may have changed, also
// with an error.
func (c command) applyLogLevel(change levelChange) (*os.File, error) {
	// Checked first, so that a mistake leaves an earlier change alone.
	state, err := c.admin.logLevels()
	if err != nil {
		return nil, err
	}
	paths, err := change.paths(state)
	if err != nil {
		return nil, err
	}
	lock, err := c.takeTimerLock()
	if err != nil {
		return nil, err
	}
	timer := runningTimer{PID: os.Getpid(), Until: time.Now().Add(change.duration)}
	if err := json.NewEncoder(lock).Encode(timer); err != nil {
		return lock, err
	}
	return lock, c.admin.setLevels(paths)
}

// runningTimer is what the timer file holds. Whoever waits to put a level back holds a lock on the
// file, which ends with the process however it dies, so what an old file says is never believed.
type runningTimer struct {
	PID   int       `json:"pid"`
	Until time.Time `json:"until"`
}

func (c command) timerPath() string {
	return filepath.Join(filepath.Dir(c.admin.socketPath), "envoy-debug.timer")
}

func (c command) runningTimer() (runningTimer, bool) {
	file, err := os.Open(c.timerPath())
	if err != nil {
		return runningTimer{}, false
	}
	defer file.Close()
	if syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) == nil {
		return runningTimer{}, false
	}
	var timer runningTimer
	err = json.NewDecoder(file).Decode(&timer)
	return timer, err == nil
}

// takeTimerLock ends a timer that is running, which puts the level back, and returns the emptied
// timer file, locked. Closing the file ends the lock.
func (c command) takeTimerLock() (*os.File, error) {
	// Root can open Envoy's socket, but the timer file and process it leaves behind would be out of
	// reach for the user everybody else runs this as.
	socket, err := os.Stat(c.admin.socketPath)
	if err != nil {
		return nil, c.admin.explain(err)
	}
	if owner := socket.Sys().(*syscall.Stat_t).Uid; int(owner) != os.Geteuid() {
		return nil, fmt.Errorf("only the user Envoy runs as, %d, can change the log level. This is user %d", owner, os.Geteuid())
	}
	file, err := os.OpenFile(c.timerPath(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for range 200 {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return file, file.Truncate(0)
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			file.Close()
			return nil, err
		}
		if timer, running := c.runningTimer(); running {
			_ = syscall.Kill(timer.PID, syscall.SIGTERM)
		}
		time.Sleep(50 * time.Millisecond)
	}
	file.Close()
	return nil, errors.New("another envoy-debug is changing the log level. Try again in a moment")
}
