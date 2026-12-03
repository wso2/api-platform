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

package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ScriptedPathPrefix starts every path whose reply the request itself scripts. A request on any
// path below it gets exactly the reply its body names in ScriptedReplyField, so a scenario
// controls the model, usage and stream shape a gateway policy sees. Paths outside the prefix are
// unaffected.
const ScriptedPathPrefix = "/scripted/"

// ScriptedReplyField is the request body field that scripts the reply. Its value is an object
// with exactly one of:
//
//	"body":   any JSON value except null, written as an application/json body (script a
//	          literal null with "raw": "null")
//	"raw":    a string written verbatim, for malformed or empty bodies
//	"events": a server-sent event stream, one element per event: a JSON object or array is
//	          sent as "data: <compact JSON>", and a string is sent as the event's raw lines,
//	          such as "data: [DONE]" or "event: message_start\ndata: {...}"
//
// "contentType" optionally replaces the default content type of the chosen form. The service
// flushes after every event, so the gateway receives the stream as it is written.
//
// Events written close together can still reach the gateway in one piece. "eventDelayMs"
// optionally pauses for that many milliseconds between one event and the next, which makes it
// likely that they arrive apart. There is no pause before the first event or after the last one.
// It needs at least two events and a text/event-stream reply, and the pauses of one stream
// together last at most maxEventDelay. Any other use is refused with 400. The stream stops if the
// caller disconnects during a pause.
const ScriptedReplyField = "x_testbench_reply"

// ScriptedHeader is set on every scripted reply, so a scenario can show that the gateway
// passed the upstream's headers through unchanged.
const ScriptedHeader = "X-Testbench-Scripted"

// ScriptedEventDelayHeader is set to the eventDelayMs of a stream that pauses between its events,
// and only on such a stream, so a scenario can show that the pauses were used.
const ScriptedEventDelayHeader = "X-Testbench-Event-Delay-Ms"

// maxEventDelay bounds the total length of one stream's pauses. It leaves the stream well inside
// the testbench server's 30-second write timeout.
const maxEventDelay = 10 * time.Second

// defaultEventsContentType is the content type of a scripted stream that names none.
const defaultEventsContentType = "text/event-stream"

type scriptedReply struct {
	Body         json.RawMessage   `json:"body"`
	Raw          *string           `json:"raw"`
	Events       []json.RawMessage `json:"events"`
	ContentType  string            `json:"contentType"`
	EventDelayMs *int64            `json:"eventDelayMs"`
}

// eventDelay returns the pause between two events, or zero when the reply sets none.
func (r scriptedReply) eventDelay() (time.Duration, error) {
	if r.EventDelayMs == nil {
		return 0, nil
	}
	// A stream with fewer than two events has nowhere to pause. The check also keeps the division
	// below from dividing by zero.
	if len(r.Events) < 2 {
		return 0, errors.New("eventDelayMs needs at least two events")
	}
	mediaType, _, err := mime.ParseMediaType(orElse(r.ContentType, defaultEventsContentType))
	if err != nil || mediaType != defaultEventsContentType {
		return 0, fmt.Errorf("eventDelayMs needs a %s reply", defaultEventsContentType)
	}
	// Divide rather than multiply: a huge eventDelayMs would overflow.
	longest := maxEventDelay.Milliseconds() / int64(len(r.Events)-1)
	if *r.EventDelayMs < 1 || *r.EventDelayMs > longest {
		return 0, fmt.Errorf("eventDelayMs must be at least 1, and the pauses together at most %d ms",
			maxEventDelay.Milliseconds())
	}
	return time.Duration(*r.EventDelayMs) * time.Millisecond, nil
}

func isScriptedPath(path string) bool {
	return strings.HasPrefix(path, ScriptedPathPrefix)
}

// parseScriptedReply reads ScriptedReplyField from a request body and checks that it names
// exactly one reply form.
func parseScriptedReply(body []byte) (scriptedReply, error) {
	var request map[string]json.RawMessage
	if err := json.Unmarshal(body, &request); err != nil {
		return scriptedReply{}, fmt.Errorf("a scripted request needs a JSON object body: %w", err)
	}
	field, ok := request[ScriptedReplyField]
	if !ok {
		return scriptedReply{}, fmt.Errorf("a scripted request needs the %q field", ScriptedReplyField)
	}
	var reply scriptedReply
	if err := json.Unmarshal(field, &reply); err != nil {
		return scriptedReply{}, fmt.Errorf("%q must be an object: %w", ScriptedReplyField, err)
	}
	// A JSON null body scripts nothing, like an absent one.
	if string(reply.Body) == "null" {
		reply.Body = nil
	}
	forms := 0
	if len(reply.Body) > 0 {
		forms++
	}
	if reply.Raw != nil {
		forms++
	}
	if reply.Events != nil {
		forms++
	}
	if forms != 1 {
		return scriptedReply{}, fmt.Errorf("%q must name exactly one of body, raw or events", ScriptedReplyField)
	}
	return reply, nil
}

func (s *Service) scripted(ctx context.Context, w http.ResponseWriter, body []byte) {
	reply, err := parseScriptedReply(body)
	if err != nil {
		http.Error(w, "openai: "+err.Error(), http.StatusBadRequest)
		return
	}
	delay, err := reply.eventDelay()
	if err != nil {
		http.Error(w, "openai: "+err.Error(), http.StatusBadRequest)
		return
	}
	// The headers mark a reply the script produced, so they are set only once the script is valid.
	switch {
	case reply.Events != nil:
		events, err := renderScriptedEvents(reply.Events)
		if err != nil {
			http.Error(w, "openai: "+err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set(ScriptedHeader, "true")
		if delay > 0 {
			w.Header().Set(ScriptedEventDelayHeader, strconv.FormatInt(delay.Milliseconds(), 10))
		}
		writeScriptedEvents(ctx, w, events, reply.ContentType, delay)
	case reply.Raw != nil:
		w.Header().Set(ScriptedHeader, "true")
		w.Header().Set("Content-Type", orElse(reply.ContentType, "application/json"))
		_, _ = w.Write([]byte(*reply.Raw))
	default:
		var compact bytes.Buffer
		if err := json.Compact(&compact, reply.Body); err != nil {
			http.Error(w, "openai: scripted body is not valid JSON", http.StatusBadRequest)
			return
		}
		w.Header().Set(ScriptedHeader, "true")
		w.Header().Set("Content-Type", orElse(reply.ContentType, "application/json"))
		_, _ = w.Write(compact.Bytes())
	}
}

// scriptedEvent renders one element of a scripted stream as its SSE lines, ending with the
// blank line that closes an event.
func scriptedEvent(element json.RawMessage) (string, error) {
	// A JSON null decodes into an empty string without error, which would send a blank event.
	if string(bytes.TrimSpace(element)) == "null" {
		return "", fmt.Errorf("is null")
	}
	var raw string
	if json.Unmarshal(element, &raw) == nil {
		return raw + "\n\n", nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, element); err != nil {
		return "", fmt.Errorf("is not valid JSON: %w", err)
	}
	return "data: " + compact.String() + "\n\n", nil
}

// renderScriptedEvents renders every element of a scripted stream, or reports the first one that
// cannot be sent.
func renderScriptedEvents(elements []json.RawMessage) ([]string, error) {
	rendered := make([]string, 0, len(elements))
	for i, element := range elements {
		event, err := scriptedEvent(element)
		if err != nil {
			return nil, fmt.Errorf("scripted event %d %w", i, err)
		}
		rendered = append(rendered, event)
	}
	return rendered, nil
}

// writeScriptedEvents writes and flushes the events in order, pausing for delay between one and
// the next. It stops if ctx ends during a pause.
func writeScriptedEvents(
	ctx context.Context, w http.ResponseWriter, rendered []string, contentType string, delay time.Duration,
) {
	w.Header().Set("Content-Type", orElse(contentType, defaultEventsContentType))
	w.Header().Set("Cache-Control", "no-cache")
	flusher, _ := w.(http.Flusher)
	for i, event := range rendered {
		if i > 0 && delay > 0 && !wait(ctx, delay) {
			return
		}
		_, _ = w.Write([]byte(event))
		if flusher != nil {
			flusher.Flush()
		}
	}
}

// wait blocks for delay unless ctx ends first, reporting whether the delay elapsed.
func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
