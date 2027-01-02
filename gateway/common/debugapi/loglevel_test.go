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
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// captureLog installs a default logger that follows level and returns what it writes.
func captureLog(t *testing.T, level slog.Leveler) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: level})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &out
}

func mustOverride(t *testing.T, l *LogLevel, level slog.Level, d time.Duration) LogLevelStatus {
	t.Helper()
	status, err := l.Override(level, d)
	if err != nil {
		t.Fatalf("Override(%v, %v) failed: %v", level, d, err)
	}
	return status
}

func TestOverrideAppliesToLoggersMadeBeforeItAndExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		level := NewLogLevel(slog.LevelInfo)
		out := captureLog(t, level)
		logger := slog.Default().With("component", "test")

		logger.Debug("before")
		status := mustOverride(t, level, slog.LevelDebug, 15*time.Minute)
		if status.Level != "debug" || status.ConfiguredLevel != "info" || status.ExpiresAt == nil {
			t.Fatalf("status after the override = %+v", status)
		}
		if got := time.Until(*status.ExpiresAt); got != 15*time.Minute {
			t.Errorf("the override ends in %v, want 15m", got)
		}
		logger.Debug("during")

		time.Sleep(15*time.Minute - time.Second)
		synctest.Wait()
		if level.Level() != slog.LevelDebug {
			t.Fatal("the override ended too early")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		logger.Debug("after")

		if got := level.Status(); got != (LogLevelStatus{Level: "info", ConfiguredLevel: "info"}) {
			t.Errorf("status after the override expired = %+v", got)
		}
		for line, want := range map[string]bool{"msg=before": false, "msg=during": true, "msg=after": false} {
			if got := strings.Contains(out.String(), line); got != want {
				t.Errorf("%q logged = %v, want %v", line, got, want)
			}
		}
	})
}

func TestSecondOverrideReplacesTheFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		level := NewLogLevel(slog.LevelWarn)
		captureLog(t, level)

		mustOverride(t, level, slog.LevelInfo, 10*time.Minute)
		time.Sleep(9 * time.Minute)
		mustOverride(t, level, slog.LevelDebug, 10*time.Minute)

		// The first timer would fire here. It must neither end the second override nor bring
		// back the first one.
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		if got := level.Status().Level; got != "debug" {
			t.Fatalf("level = %s after the replaced override's time, want debug", got)
		}
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		if got := level.Status().Level; got != "warn" {
			t.Errorf("level = %s after the second override, want the configured warn, not the first override", got)
		}
	})
}

func TestResetEndsTheOverride(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		level := NewLogLevel(slog.LevelInfo)
		out := captureLog(t, level)

		level.Reset()
		if out.Len() != 0 {
			t.Errorf("a reset without an override logged: %s", out)
		}
		mustOverride(t, level, slog.LevelDebug, time.Hour)
		if got := level.Reset(); got != (LogLevelStatus{Level: "info", ConfiguredLevel: "info"}) {
			t.Errorf("status after reset = %+v", got)
		}
		out.Reset()
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if out.Len() != 0 {
			t.Errorf("the timer of a reset override still acted: %s", out)
		}
	})
}

func TestOverrideNeverHidesConfiguredLines(t *testing.T) {
	level := NewLogLevel(slog.LevelInfo)
	captureLog(t, level)

	for _, quieter := range []slog.Level{slog.LevelWarn, slog.LevelError} {
		if _, err := level.Override(quieter, time.Minute); err == nil {
			t.Errorf("Override(%v) was accepted although the configured level is info", quieter)
		}
	}
	if got := level.Status(); got != (LogLevelStatus{Level: "info", ConfiguredLevel: "info"}) {
		t.Errorf("a refused override changed the level: %+v", got)
	}
	// The configured level itself is fine: it is how someone turns debug off again.
	mustOverride(t, level, slog.LevelDebug, time.Minute)
	if got := mustOverride(t, level, slog.LevelInfo, time.Minute).Level; got != "info" {
		t.Errorf("level = %s, want info", got)
	}
	level.Reset()
}

// Every change must leave a line in the log, even on a gateway configured to log errors only.
func TestEveryChangeIsLogged(t *testing.T) {
	for _, configured := range []slog.Level{slog.LevelInfo, slog.LevelWarn, slog.LevelError} {
		t.Run(levelName(configured), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				level := NewLogLevel(configured)
				out := captureLog(t, level)

				mustOverride(t, level, slog.LevelDebug, time.Minute)
				time.Sleep(time.Minute)
				synctest.Wait()
				mustOverride(t, level, slog.LevelDebug, time.Minute)
				level.Reset()

				if got := strings.Count(out.String(), "Log level changed through the debug socket"); got != 2 {
					t.Errorf("%d changes logged, want 2:\n%s", got, out)
				}
				for _, reason := range []string{"the override expired", "reset through the debug socket"} {
					if !strings.Contains(out.String(), reason) {
						t.Errorf("no line for %q:\n%s", reason, out)
					}
				}
			})
		})
	}
}
