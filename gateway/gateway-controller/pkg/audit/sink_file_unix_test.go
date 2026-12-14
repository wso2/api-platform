//go:build linux || darwin

/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package audit

import (
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// limitFileSize caps the size of every file this process writes, so a write
// past the cap stops partway with EFBIG. It is process-wide: no test in this
// package runs in parallel.
func limitFileSize(t *testing.T, size int64) (restore func()) {
	t.Helper()
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	signal.Ignore(syscall.SIGXFSZ)
	limited := old
	limited.Cur = uint64(size)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limited); err != nil {
		t.Fatal(err)
	}
	restored := false
	restore = func() {
		if restored {
			return
		}
		restored = true
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
			t.Fatal(err)
		}
		signal.Reset(syscall.SIGXFSZ)
	}
	t.Cleanup(restore)
	return restore
}

func TestFileSinkCutsWhatAShortWriteLeft(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	s, logs := newTestFileSink(t, path, 100)
	s.Write([]byte(`{"id":"1"}`))

	restore := limitFileSize(t, s.size+5)
	s.Write([]byte(`{"id":"2","action":"DELETE"}`))
	restore()
	s.Write([]byte(`{"id":"3"}`))

	if want := []string{`{"id":"1"}`, `{"id":"3"}`}; !slices.Equal(readLines(t, path), want) {
		t.Fatalf("lines = %q, want %q", readLines(t, path), want)
	}
	if s.torn {
		t.Fatal("torn is still set after the short write was cut off")
	}
	if !strings.Contains(logs.String(), "Failed to write audit record to the file; dropping it") {
		t.Fatalf("the failed write was not logged:\n%s", logs)
	}
}
