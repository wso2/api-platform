/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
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

package service

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// auditSink must be safe for concurrent use. A sink that cannot deliver a line
// drops it and logs; it never fails the request.
type auditSink interface {
	// Write emits one JSON line, without a trailing newline. It runs on the
	// request path, so it must not block for more than a short, bounded time.
	Write(line []byte)

	Close(ctx context.Context) error

	Name() string
}

// Sink failures are usually persistent, so log at most one error per interval.
const auditErrorLogInterval = 30 * time.Second

type auditErrThrottle struct {
	mu         sync.Mutex
	lastLogged time.Time
	suppressed int
}

func (t *auditErrThrottle) logError(logger *slog.Logger, msg, sinkName string, err error) {
	t.log(logger, slog.LevelError, msg, "sink", sinkName, "error", err)
}

func (t *auditErrThrottle) log(logger *slog.Logger, level slog.Level, msg string, attrs ...any) {
	suppressed, ok := t.allow()
	if !ok {
		return
	}
	if suppressed > 0 {
		attrs = append(attrs, "suppressedSinceLastLog", suppressed)
	}
	logger.Log(context.Background(), level, msg, attrs...)
}

// allow reports whether a log is due, and how many were suppressed since the
// last one.
func (t *auditErrThrottle) allow() (suppressed int, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if !t.lastLogged.IsZero() && now.Sub(t.lastLogged) < auditErrorLogInterval {
		t.suppressed++
		return 0, false
	}
	suppressed = t.suppressed
	t.suppressed = 0
	t.lastLogged = now
	return suppressed, true
}
