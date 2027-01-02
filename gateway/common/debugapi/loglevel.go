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
	"fmt"
	"log/slog"
	"sync"
	"time"
)

const (
	// DefaultOverrideDuration is how long an override lasts when the caller names no duration.
	DefaultOverrideDuration = 15 * time.Minute
	// MaxOverrideDuration bounds one override. A longer session overrides again.
	MaxOverrideDuration = time.Hour
)

// LogLevel is the level a running process logs at. It starts at the configured level and can be
// overridden for a limited time. When the time is up the level goes back to the configured one,
// never to "the one before", so overlapping overrides cannot leave a process at debug.
//
// It implements slog.Leveler: a handler built with it follows every change at once.
type LogLevel struct {
	live       slog.LevelVar
	configured slog.Level

	mu       sync.Mutex
	override *override // nil while the configured level applies
}

// override is one temporary change. A timer acts only while its own override is still the current
// one, so the timer of a replaced override does nothing.
type override struct {
	expiresAt time.Time
	timer     *time.Timer
}

// LogLevelStatus is the log level as the API reports it.
type LogLevelStatus struct {
	Level           string `json:"level"`
	ConfiguredLevel string `json:"configuredLevel"`
	// ExpiresAt is when the override ends. It is absent while the configured level applies.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// NewLogLevel returns a LogLevel that starts at the configured level.
func NewLogLevel(configured slog.Level) *LogLevel {
	l := &LogLevel{configured: configured}
	l.live.Set(configured)
	return l
}

// Level implements slog.Leveler.
func (l *LogLevel) Level() slog.Level { return l.live.Level() }

// Status reports the current level.
func (l *LogLevel) Status() LogLevelStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.statusLocked()
}

// Override changes the level for d, replacing an override that is still active. A level quieter
// than the configured one is refused, so an override can never hide errors. The configured level
// itself ends an active override, as Reset does.
func (l *LogLevel) Override(level slog.Level, d time.Duration) (LogLevelStatus, error) {
	if level > l.configured {
		return LogLevelStatus{}, fmt.Errorf("must be at least as detailed as the configured level, %s", levelName(l.configured))
	}
	if level == l.configured {
		return l.Reset(), nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.override != nil {
		l.override.timer.Stop()
	}
	o := &override{expiresAt: time.Now().Add(d).UTC()}
	o.timer = time.AfterFunc(d, func() { l.expire(o) })
	l.override = o
	previous := l.live.Level()
	l.live.Set(level)
	// Written after the change and at warn, so the line appears whatever the configured level is.
	slog.Warn("Log level changed through the debug socket",
		"level", levelName(level), "previous_level", levelName(previous),
		"configured_level", levelName(l.configured), "duration", d.String(), "expires_at", o.expiresAt)
	return l.statusLocked(), nil
}

// Reset ends an active override. Without one it changes nothing.
func (l *LogLevel) Reset() LogLevelStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.override != nil {
		l.override.timer.Stop()
		l.endLocked("reset through the debug socket")
	}
	return l.statusLocked()
}

func (l *LogLevel) expire(o *override) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.override == o {
		l.endLocked("the override expired")
	}
}

func (l *LogLevel) endLocked(reason string) {
	// Written before the change, while the more detailed level still lets the line through.
	slog.Warn("Log level is back to the configured level",
		"level", levelName(l.configured), "previous_level", levelName(l.live.Level()), "reason", reason)
	l.live.Set(l.configured)
	l.override = nil
}

func (l *LogLevel) statusLocked() LogLevelStatus {
	status := LogLevelStatus{Level: levelName(l.live.Level()), ConfiguredLevel: levelName(l.configured)}
	if l.override != nil {
		expiresAt := l.override.expiresAt
		status.ExpiresAt = &expiresAt
	}
	return status
}

// levels are the level names the gateway's configuration uses.
var levels = map[string]slog.Level{
	"debug": slog.LevelDebug,
	"info":  slog.LevelInfo,
	"warn":  slog.LevelWarn,
	"error": slog.LevelError,
}

func levelName(level slog.Level) string {
	for name, l := range levels {
		if l == level {
			return name
		}
	}
	return level.String()
}
