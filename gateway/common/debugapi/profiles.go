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
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	netpprof "net/http/pprof"
	"net/url"
	"runtime"
	"runtime/pprof"
	"strconv"
	"time"
)

const (
	defaultRecordingSeconds = 30
	// maxRecordingSeconds bounds a recording: it costs the gateway CPU, and the connection of a
	// kubectl exec that stays silent for minutes is often cut by a load balancer in between.
	maxRecordingSeconds = 120

	// The sampling a block or mutex recording switches on, when the process is not already
	// sampling: about one event per 10 microseconds blocked, and 1 in 100 contended unlocks.
	recordingBlockProfileRate     = 10_000
	recordingMutexProfileFraction = 100
)

// profileTypes are the profiles on offer. The value tells whether the profile is recorded over a
// period of time; the others are a snapshot. The command-line page of net/http/pprof is left out
// on purpose, because process arguments can hold secrets.
var profileTypes = map[string]bool{
	"heap":      false,
	"goroutine": false,
	"cpu":       true,
	"block":     true,
	"mutex":     true,
}

// profileTypeList names the profile types in messages.
const profileTypeList = "heap, goroutine, cpu, block or mutex"

func (s *Server) getProfile(w http.ResponseWriter, r *http.Request) {
	profileType := r.PathValue("profileType")
	recorded, known := profileTypes[profileType]
	if !known {
		writeError(w, http.StatusNotFound, codeNotFound, "There is no such profile type. Use "+profileTypeList+".")
		return
	}
	seconds, err := recordingSeconds(r.URL.Query(), recorded)
	if err != nil {
		writeError(w, http.StatusBadRequest, codeValidationFailed, "The profile request is not valid.",
			fieldError{Field: "seconds", Message: err.Error()})
		return
	}
	// One at a time: a second request is turned away instead of adding its cost to a gateway
	// that may already be in trouble.
	if !s.profiling.TryLock() {
		writeError(w, http.StatusConflict, codeConflict, "Another profile is being taken. Try again when it is done.")
		return
	}
	defer s.profiling.Unlock()

	slog.Info("Profile requested through the debug socket", "type", profileType, "seconds", seconds)
	w.Header().Set("Content-Type", "application/octet-stream")
	switch profileType {
	case "cpu":
		if err := recordCPU(r.Context(), w, time.Duration(seconds)*time.Second); err != nil {
			writeError(w, http.StatusConflict, codeConflict, "A CPU profile is already being recorded through the admin API.")
		}
	case "block":
		runtime.SetBlockProfileRate(samplingRate(s.cfg.BlockProfileRate, recordingBlockProfileRate))
		defer runtime.SetBlockProfileRate(s.cfg.BlockProfileRate)
		recordDelta(w, r, profileType, seconds)
	case "mutex":
		current := runtime.SetMutexProfileFraction(-1) // reads it
		runtime.SetMutexProfileFraction(samplingRate(current, recordingMutexProfileFraction))
		defer runtime.SetMutexProfileFraction(current)
		recordDelta(w, r, profileType, seconds)
	default:
		if err := pprof.Lookup(profileType).WriteTo(w, 0); err != nil {
			slog.Error("Failed to write the profile", "type", profileType, "error", err)
		}
	}
}

// recordingSeconds returns how long to record, 0 for a snapshot.
func recordingSeconds(query url.Values, recorded bool) (int, error) {
	value := query.Get("seconds")
	switch {
	case !recorded && value != "":
		return 0, fmt.Errorf("applies to cpu, block and mutex only")
	case !recorded:
		return 0, nil
	case value == "":
		return defaultRecordingSeconds, nil
	}
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 1 || seconds > maxRecordingSeconds {
		return 0, fmt.Errorf("must be a whole number from 1 to %d", maxRecordingSeconds)
	}
	return seconds, nil
}

// samplingRate keeps the rate of a process that is already sampling.
func samplingRate(current, recording int) int {
	if current > 0 {
		return current
	}
	return recording
}

// recordCPU records for d, or until the caller is gone. It fails, before writing anything, when a
// CPU profile is already running in the process.
func recordCPU(ctx context.Context, w io.Writer, d time.Duration) error {
	if err := pprof.StartCPUProfile(w); err != nil {
		return err
	}
	defer pprof.StopCPUProfile()
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
	return nil
}

// recordDelta writes what was sampled during the next seconds. Block and mutex profiles add up
// from the start of the process, so it is the difference of two snapshots that the standard
// handler returns.
func recordDelta(w http.ResponseWriter, r *http.Request, profileType string, seconds int) {
	r = r.Clone(r.Context())
	r.URL.RawQuery = "seconds=" + strconv.Itoa(seconds)
	netpprof.Handler(profileType).ServeHTTP(w, r)
}
