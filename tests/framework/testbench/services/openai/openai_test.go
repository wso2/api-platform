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
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/tests/framework/testbench/services/entra"
)

func send(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	New().Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body)))
	return rec
}

// dataFrames returns the JSON payloads of every "data:" line, skipping [DONE].
func dataFrames(t *testing.T, stream string) []map[string]any {
	t.Helper()
	var frames []map[string]any
	for _, line := range strings.Split(stream, "\n") {
		payload, ok := strings.CutPrefix(line, "data: ")
		if !ok || payload == "[DONE]" {
			continue
		}
		var frame map[string]any
		require.NoError(t, json.Unmarshal([]byte(payload), &frame), "frame %q", payload)
		frames = append(frames, frame)
	}
	return frames
}

func TestStreamRequested(t *testing.T) {
	require.True(t, streamRequested("/openai/v1/chat/completions", []byte(`{"stream":true}`)))
	require.True(t, streamRequested("/gemini/v1/models/gemini-2.5-flash:streamGenerateContent", nil))
	require.False(t, streamRequested("/openai/v1/chat/completions", []byte(`{"stream":false}`)))
	require.False(t, streamRequested("/openai/v1/chat/completions", []byte(`{}`)))
	require.False(t, streamRequested("/openai/v1/chat/completions", []byte(`not json`)))
	require.False(t, streamRequested("/openai/v1/chat/completions", nil))
}

func TestOpenAIStreamCarriesTheReplyAndEndsWithDone(t *testing.T) {
	rec := send(t, "/openai/v1/chat/completions", `{"model":"gpt-4o","stream":true}`)
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
	body := rec.Body.String()
	require.True(t, strings.HasSuffix(body, "data: [DONE]\n\n"))

	var text strings.Builder
	for _, frame := range dataFrames(t, body) {
		require.Equal(t, "gpt-4o", frame["model"])
		delta := frame["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
		if content, ok := delta["content"].(string); ok {
			text.WriteString(content)
		}
	}
	require.Equal(t, StreamedReply, text.String())
	require.Equal(t, body, send(t, "/openai/v1/chat/completions", `{"model":"gpt-4o","stream":true}`).Body.String(),
		"the stream must be byte-for-byte deterministic")
}

func TestOpenAIStreamErrorTrigger(t *testing.T) {
	body := send(t, "/openai/v1/chat/completions",
		`{"stream":true,"messages":[{"role":"user","content":"STREAM_ERROR"}]}`).Body.String()
	frames := dataFrames(t, body)
	require.Contains(t, frames[len(frames)-1], "error")
	require.NotContains(t, body, "[DONE]")
}

func TestOpenAIStreamUsageChunk(t *testing.T) {
	plain := dataFrames(t, send(t, "/openai/v1/chat/completions", `{"stream":true}`).Body.String())
	require.NotContains(t, plain[len(plain)-1], "usage", "usage is sent only when the request asks for it")

	frames := dataFrames(t, send(t, "/openai/v1/chat/completions",
		`{"stream":true,"stream_options":{"include_usage":true}}`).Body.String())
	require.Len(t, frames, len(plain)+1)
	last := frames[len(frames)-1]
	require.Empty(t, last["choices"])
	require.Equal(t, map[string]any{
		"prompt_tokens": float64(10), "completion_tokens": float64(len(replyWords())),
		"total_tokens": float64(10 + len(replyWords())),
	}, last["usage"])
	require.Equal(t, "stop", frames[len(frames)-2]["choices"].([]any)[0].(map[string]any)["finish_reason"])
}

// flushCounter records how many times a stream was flushed.
type flushCounter struct {
	*httptest.ResponseRecorder
	flushes int
}

func (f *flushCounter) Flush() { f.flushes++ }

func TestPacedStreamWritesEachEventOnItsOwn(t *testing.T) {
	stream := func(body string) *flushCounter {
		rec := &flushCounter{ResponseRecorder: httptest.NewRecorder()}
		New().Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/openai/v1/chat/completions", strings.NewReader(body)))
		return rec
	}
	whole := stream(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, 1, whole.flushes)

	paced := stream(`{"stream":true,"messages":[{"role":"user","content":"STREAM_PACED"}]}`)
	require.Equal(t, strings.Count(paced.Body.String(), "\n\n"), paced.flushes, "one flush per event")
	require.Equal(t, whole.Body.String(), paced.Body.String(), "pacing changes the timing, not the bytes")
}

func TestPacedStreamStopsWhenTheClientGoesAway(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec := httptest.NewRecorder()
	New().Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/openai/v1/chat/completions", strings.NewReader(`{"stream":true,"note":"STREAM_PACED"}`)))
	require.Len(t, dataFrames(t, rec.Body.String()), 1, "only the event written before the first pause")
}

func TestAnthropicStream(t *testing.T) {
	clean := send(t, "/anthropic/v1/messages", `{"model":"claude-x","stream":true}`).Body.String()
	require.Contains(t, clean, "event: message_start\n")
	require.True(t, strings.HasSuffix(clean, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	require.NotContains(t, clean, "event: error")

	failed := send(t, "/anthropic/v1/messages", `{"stream":true,"note":"STREAM_ERROR"}`).Body.String()
	require.True(t, strings.HasSuffix(failed,
		"event: error\ndata: {\"error\":{\"message\":\"Overloaded\",\"type\":\"overloaded_error\"},\"type\":\"error\"}\n\n"))
	require.NotContains(t, failed, "message_stop")
}

func TestGeminiStream(t *testing.T) {
	path := "/gemini/v1/models/gemini-2.5-flash:streamGenerateContent"
	frames := dataFrames(t, send(t, path, `{}`).Body.String())
	require.Len(t, frames, len(replyWords()))
	last := frames[len(frames)-1]
	require.Equal(t, "gemini-2.5-flash", last["modelVersion"])
	require.Equal(t, "STOP", last["candidates"].([]any)[0].(map[string]any)["finishReason"])

	failed := dataFrames(t, send(t, path, `{"contents":[{"parts":[{"text":"STREAM_ERROR"}]}]}`).Body.String())
	require.Equal(t, "UNAVAILABLE", failed[len(failed)-1]["error"].(map[string]any)["status"])
}

func TestGeminiStreamModelFollowsTheAPIVersion(t *testing.T) {
	require.Equal(t, "gemini-2.5-pro", geminiStreamModel("/gemini/v1beta/models/gemini-2.5-pro:streamGenerateContent"))
	require.Equal(t, "gemini-2.5-flash", geminiStreamModel("/gemini/v1/models/gemini-2.5-flash:streamGenerateContent"))
	require.Equal(t, "", geminiStreamModel("/gemini/v1beta/other"))
	frames := dataFrames(t, send(t, "/gemini/v1beta/models/gemini-2.5-pro:streamGenerateContent", `{}`).Body.String())
	require.Equal(t, "gemini-2.5-pro", frames[0]["modelVersion"])
}

func TestNonStreamingRequestsAreUnchanged(t *testing.T) {
	rec := send(t, "/openai/v1/chat/completions", `{"model":"gpt-4o"}`)
	require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	var reply map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply))
	require.Equal(t, "chat.completion", reply["object"])
}

func TestKeyedUpstreamRefusesAWrongKeyWithoutRepeatingIt(t *testing.T) {
	request := func(header, value, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			KeyedPathPrefix+"/chat/completions", strings.NewReader(body))
		if header != "" {
			req.Header.Set(header, value)
		}
		rec := httptest.NewRecorder()
		New().Handler().ServeHTTP(rec, req)
		return rec
	}

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"wrong api-key":            request("api-key", "sk-wrong-key", `{"model":"gpt-4o"}`),
		"wrong bearer":             request("Authorization", "Bearer sk-wrong-key", `{"model":"gpt-4o"}`),
		"no key":                   request("", "", `{"model":"gpt-4o"}`),
		"empty api-key":            request("api-key", "", `{"model":"gpt-4o"}`),
		"key without bearer":       request("Authorization", "sk-testbench-valid-keyX", `{"model":"gpt-4o"}`),
		"valid key without bearer": request("Authorization", ValidAPIKey, `{"model":"gpt-4o"}`),
	} {
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", name, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "invalid_api_key") {
			t.Errorf("%s: body %q does not name invalid_api_key", name, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "sk-wrong-key") {
			t.Errorf("%s: the refusal repeats the presented key: %s", name, rec.Body.String())
		}
	}

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"api-key": request("api-key", ValidAPIKey, `{"model":"gpt-4o"}`),
		"bearer":  request("Authorization", "Bearer "+ValidAPIKey, `{"model":"gpt-4o"}`),
	} {
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "How can I assist you today?") {
			t.Errorf("%s: want the OpenAI chat reply, got %d %s", name, rec.Code, rec.Body.String())
		}
	}

	stream := request("api-key", ValidAPIKey, `{"model":"gpt-4o","stream":true}`)
	if stream.Code != http.StatusOK || !strings.Contains(stream.Body.String(), "data: [DONE]") {
		t.Errorf("a keyed stream should end in [DONE], got %d %s", stream.Code, stream.Body.String())
	}
}

func chatContent(t *testing.T, rec *httptest.ResponseRecorder) (model, content string) {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	var resp struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Choices, 1)
	return resp.Model, resp.Choices[0].Message.Content
}

func TestChatEchoRepliesWithTheLastUserMessage(t *testing.T) {
	cases := []struct {
		name, payload, model, reply string
	}{
		{"string content",
			`{"model":"m","messages":[{"role":"user","content":"first"},{"role":"assistant","content":"x"},{"role":"user","content":"latest question"}]}`,
			"m", "latest question"},
		{"trailing assistant message",
			`{"messages":[{"role":"user","content":"the question"},{"role":"assistant","content":"which one?"}]}`,
			"gpt-4o", "the question"},
		{"content parts",
			`{"messages":[{"role":"user","content":[{"type":"text","text":"part one"},{"type":"image_url","image_url":{"url":"x"}},{"type":"text","text":"part two"}]}]}`,
			"gpt-4o", "part one part two"},
		{"no user message", `{"messages":[{"role":"system","content":"rules"}]}`, "gpt-4o", ""},
		{"no messages", `{}`, "gpt-4o", ""},
		{"non-text content", `{"messages":[{"role":"user","content":42}]}`, "gpt-4o", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model, content := chatContent(t, send(t, ChatEchoPath, tc.payload))
			require.Equal(t, tc.model, model)
			require.Equal(t, tc.reply, content)
		})
	}
}

func TestChatEchoProviderPathBehavesLikeChatEcho(t *testing.T) {
	model, content := chatContent(t, send(t, ChatEchoProviderPath, `{"model":"m","messages":[{"role":"user","content":"routed"}]}`))
	require.Equal(t, "m", model)
	require.Equal(t, "routed", content)

	rec := send(t, ChatEchoProviderPath, `{"stream":true,"messages":[{"role":"user","content":"streamed"}]}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
	require.Contains(t, rec.Body.String(), `"content":"streamed"`)
	require.True(t, strings.HasSuffix(rec.Body.String(), "data: [DONE]\n\n"))
}

func TestChatEchoRejectsNonJSON(t *testing.T) {
	rec := send(t, ChatEchoPath, "not json")
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestChatEchoStreamsTheReply(t *testing.T) {
	rec := send(t, ChatEchoPath, `{"model":"m","stream":true,"messages":[{"role":"user","content":"hello streamed world"}]}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))

	events := strings.Split(strings.TrimSuffix(rec.Body.String(), "\n\n"), "\n\n")
	require.Equal(t, "data: [DONE]", events[len(events)-1])
	var reply strings.Builder
	var finish []any
	for _, event := range events[:len(events)-1] {
		data, ok := strings.CutPrefix(event, "data: ")
		require.True(t, ok, event)
		var chunk struct {
			Object  string `json:"object"`
			Model   string `json:"model"`
			Choices []struct {
				Delta        map[string]string `json:"delta"`
				FinishReason any               `json:"finish_reason"`
			} `json:"choices"`
		}
		require.NoError(t, json.Unmarshal([]byte(data), &chunk))
		require.Equal(t, "chat.completion.chunk", chunk.Object)
		require.Equal(t, "m", chunk.Model)
		reply.WriteString(chunk.Choices[0].Delta["content"])
		finish = append(finish, chunk.Choices[0].FinishReason)
	}
	require.Equal(t, "hello streamed world", reply.String())
	require.Len(t, events, 6, "role chunk, three words, stop chunk, [DONE]")
	require.Equal(t, "stop", finish[len(finish)-1])
	for _, reason := range finish[:len(finish)-1] {
		require.Nil(t, reason)
	}
}

func TestChatEchoStreamKeepsTheReplyWhitespace(t *testing.T) {
	const text = "  two  spaces\tand a tab\nand a newline "
	payload, err := json.Marshal(map[string]any{"stream": true, "messages": []map[string]string{{"role": "user", "content": text}}})
	require.NoError(t, err)
	rec := send(t, ChatEchoPath, string(payload))
	require.Equal(t, http.StatusOK, rec.Code)

	var reply strings.Builder
	for _, event := range strings.Split(strings.TrimSuffix(rec.Body.String(), "\n\n"), "\n\n") {
		data, ok := strings.CutPrefix(event, "data: ")
		require.True(t, ok, event)
		if data == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta map[string]string `json:"delta"`
			} `json:"choices"`
		}
		require.NoError(t, json.Unmarshal([]byte(data), &chunk))
		reply.WriteString(chunk.Choices[0].Delta["content"])
	}
	require.Equal(t, text, reply.String())
}

func TestChatEchoStreamsAnEmptyReply(t *testing.T) {
	rec := send(t, ChatEchoPath, `{"stream":true,"messages":[]}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 3, strings.Count(rec.Body.String(), "data: "), "role chunk, stop chunk, [DONE]")
}

func TestScriptedBodyIsReturnedAsCompactJSON(t *testing.T) {
	rec := send(t, "/scripted/openai/deployments/d1/chat/completions?api-version=2024-10-21",
		`{"model":"d1","x_testbench_reply":{"body":{"model":"gpt-4o-mini", "usage":{"prompt_tokens":10}}}}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	require.Equal(t, "true", rec.Header().Get(ScriptedHeader))
	require.Equal(t, `{"model":"gpt-4o-mini","usage":{"prompt_tokens":10}}`, rec.Body.String())
}

func TestScriptedRawIsWrittenVerbatim(t *testing.T) {
	for name, raw := range map[string]string{"malformed": "{not json", "empty": "", "text": "plain words"} {
		t.Run(name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]any{ScriptedReplyField: map[string]any{"raw": raw}})
			require.NoError(t, err)
			rec := send(t, "/scripted/chat/completions", string(payload))
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
			require.Equal(t, raw, rec.Body.String())
		})
	}
}

func TestScriptedContentTypeOverridesTheDefault(t *testing.T) {
	rec := send(t, "/scripted/chat/completions", `{"x_testbench_reply":{"raw":"hi","contentType":"text/plain"}}`)
	require.Equal(t, "text/plain", rec.Header().Get("Content-Type"))
	rec = send(t, "/scripted/chat/completions", `{"x_testbench_reply":{"events":[{"a":1}],"contentType":"application/x-ndjson"}}`)
	require.Equal(t, "application/x-ndjson", rec.Header().Get("Content-Type"))
}

func TestScriptedEventsAreSentInOrder(t *testing.T) {
	rec := send(t, "/scripted/openai/v1/chat/completions", `{"stream":true,"x_testbench_reply":{"events":[
		{"model":"","choices":[]},
		"event: message_start\ndata: {\"type\":\"message_start\"}",
		"data: not json",
		{"model":"gpt-4o", "usage":null},
		"data: [DONE]"]}}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
	require.Equal(t, "true", rec.Header().Get(ScriptedHeader))
	require.Equal(t, `data: {"model":"","choices":[]}`+"\n\n"+
		"event: message_start\ndata: {\"type\":\"message_start\"}\n\n"+
		"data: not json\n\n"+
		`data: {"model":"gpt-4o","usage":null}`+"\n\n"+
		"data: [DONE]\n\n", rec.Body.String())
}

// flushRecorder records how much of the body was written at each flush, so a test can see that a
// handler flushed after every event rather than once at the end.
type flushRecorder struct {
	*httptest.ResponseRecorder
	flushedAt []int
}

func (f *flushRecorder) Flush() {
	f.flushedAt = append(f.flushedAt, f.Body.Len())
	f.ResponseRecorder.Flush()
}

func TestScriptedEventsAreFlushedOneByOne(t *testing.T) {
	first, second := `data: {"a":1}`+"\n\n", "data: [DONE]\n\n"
	rec := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
	New().Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/scripted/chat/completions", strings.NewReader(`{"x_testbench_reply":{"events":[{"a":1},"data: [DONE]"]}}`)))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, first+second, rec.Body.String())
	require.Equal(t, []int{len(first), len(first) + len(second)}, rec.flushedAt)
}

func TestScriptedEmptyEventListIsAnEmptyStream(t *testing.T) {
	rec := send(t, "/scripted/chat/completions", `{"x_testbench_reply":{"events":[]}}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
	require.Empty(t, rec.Body.String())
}

func TestScriptedRequestsThatScriptNothingAreRejected(t *testing.T) {
	cases := map[string]struct{ payload, reason string }{
		"not json":       {`not json`, "needs a JSON object body"},
		"not an object":  {`["x_testbench_reply"]`, "needs a JSON object body"},
		"missing field":  {`{"model":"d1"}`, `needs the "x_testbench_reply" field`},
		"field not obj":  {`{"x_testbench_reply":"body"}`, `"x_testbench_reply" must be an object`},
		"no form":        {`{"x_testbench_reply":{}}`, "must name exactly one of body, raw or events"},
		"null body":      {`{"x_testbench_reply":{"body":null}}`, "must name exactly one of body, raw or events"},
		"two forms":      {`{"x_testbench_reply":{"body":{},"raw":""}}`, "must name exactly one of body, raw or events"},
		"events not arr": {`{"x_testbench_reply":{"events":{"a":1}}}`, "cannot unmarshal object"},
		"null event":     {`{"x_testbench_reply":{"events":[{"a":1},null]}}`, "scripted event 1 is null"},
		"empty body":     {``, "needs a JSON object body"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := send(t, "/scripted/chat/completions", tc.payload)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Empty(t, rec.Header().Get(ScriptedHeader))
			require.Contains(t, rec.Body.String(), tc.reason)
		})
	}
}

// timedFlushRecorder records when each flush happened and how much of the body was written by then.
type timedFlushRecorder struct {
	*httptest.ResponseRecorder
	start   time.Time
	flushes []timedFlush
}

type timedFlush struct {
	after time.Duration
	bytes int
}

func (r *timedFlushRecorder) Flush() {
	r.flushes = append(r.flushes, timedFlush{after: time.Since(r.start), bytes: r.Body.Len()})
	r.ResponseRecorder.Flush()
}

// sendTimed sends a scripted request and reports how long the handler took. Call it inside a
// synctest bubble, where pauses take no real time and are exact.
func sendTimed(ctx context.Context, reply string) (*timedFlushRecorder, time.Duration) {
	rec := &timedFlushRecorder{ResponseRecorder: httptest.NewRecorder(), start: time.Now()}
	New().Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/scripted/chat/completions", strings.NewReader(`{"x_testbench_reply":`+reply+`}`)))
	return rec, time.Since(rec.start)
}

func TestScriptedEventDelayPausesOnlyBetweenEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		event := len(`data: {"a":1}` + "\n\n")
		rec, took := sendTimed(t.Context(), `{"eventDelayMs":300,"events":[{"a":1},{"a":2},{"a":3}]}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
		require.Equal(t, "true", rec.Header().Get(ScriptedHeader))
		require.Equal(t, "300", rec.Header().Get(ScriptedEventDelayHeader))
		require.Equal(t, []timedFlush{
			{after: 0, bytes: event},
			{after: 300 * time.Millisecond, bytes: 2 * event},
			{after: 600 * time.Millisecond, bytes: 3 * event},
		}, rec.flushes)
		require.Equal(t, 600*time.Millisecond, took, "no pause after the last event")
	})
}

func TestScriptedEventDelayChangesOnlyTheTimingAndItsHeader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const events = `"events":[{"a":1},"data: not json","data: [DONE]"]`
		plain, plainTook := sendTimed(t.Context(), `{`+events+`}`)
		null, nullTook := sendTimed(t.Context(), `{"eventDelayMs":null,`+events+`}`)
		paused, _ := sendTimed(t.Context(), `{"eventDelayMs":5,`+events+`}`)

		require.Zero(t, plainTook)
		require.Zero(t, nullTook, "null is the same as leaving the field out")
		require.NotContains(t, plain.Header(), ScriptedEventDelayHeader)
		require.Equal(t, plain.Header(), null.Header())
		require.Equal(t, plain.Body.String(), null.Body.String())
		require.Equal(t, plain.Body.String(), paused.Body.String())

		require.Equal(t, "5", paused.Header().Get(ScriptedEventDelayHeader))
		paused.Header().Del(ScriptedEventDelayHeader)
		require.Equal(t, plain.Header(), paused.Header())
	})
}

func TestScriptedEventDelayAcceptsEventStreamsUpToTheLimit(t *testing.T) {
	cases := map[string]struct {
		reply string
		took  time.Duration
	}{
		"shortest":                 {`{"eventDelayMs":1,"events":[{},{}]}`, time.Millisecond},
		"one longest pause":        {`{"eventDelayMs":10000,"events":[{},{}]}`, maxEventDelay},
		"two pauses at the limit":  {`{"eventDelayMs":5000,"events":[{},{},{}]}`, maxEventDelay},
		"three rounded down":       {`{"eventDelayMs":3333,"events":[{},{},{},{}]}`, 9999 * time.Millisecond},
		"explicit content type":    {`{"eventDelayMs":1,"events":[{},{}],"contentType":"text/event-stream"}`, time.Millisecond},
		"content type with params": {`{"eventDelayMs":1,"events":[{},{}],"contentType":"Text/Event-Stream; charset=utf-8"}`, time.Millisecond},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec, took := sendTimed(t.Context(), tc.reply)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.Equal(t, tc.took, took)
			})
		})
	}
}

func TestScriptedEventDelayIsRefusedWhereItCannotPause(t *testing.T) {
	const tooFew, notStream = "needs at least two events", "needs a text/event-stream reply"
	const limit = "must be at least 1, and the pauses together at most 10000 ms"
	cases := map[string]struct{ reply, reason string }{
		"body":                  {`{"eventDelayMs":1,"body":{}}`, tooFew},
		"raw":                   {`{"eventDelayMs":1,"raw":"hi"}`, tooFew},
		"no events":             {`{"eventDelayMs":1,"events":[]}`, tooFew},
		"one event":             {`{"eventDelayMs":1,"events":[{}]}`, tooFew},
		"json content type":     {`{"eventDelayMs":1,"events":[{},{}],"contentType":"application/json"}`, notStream},
		"similar content type":  {`{"eventDelayMs":1,"events":[{},{}],"contentType":"text/event-streams"}`, notStream},
		"invalid content type":  {`{"eventDelayMs":1,"events":[{},{}],"contentType":"text/event-stream; ="}`, notStream},
		"zero":                  {`{"eventDelayMs":0,"events":[{},{}]}`, limit},
		"negative":              {`{"eventDelayMs":-1,"events":[{},{}]}`, limit},
		"one pause too long":    {`{"eventDelayMs":10001,"events":[{},{}]}`, limit},
		"two pauses too long":   {`{"eventDelayMs":5001,"events":[{},{},{}]}`, limit},
		"three pauses too long": {`{"eventDelayMs":3334,"events":[{},{},{},{}]}`, limit},
		"largest integer":       {`{"eventDelayMs":9223372036854775807,"events":[{},{},{}]}`, limit},
		"too large to read":     {`{"eventDelayMs":9223372036854775808,"events":[{},{}]}`, "cannot unmarshal number"},
		"fraction":              {`{"eventDelayMs":1.5,"events":[{},{}]}`, "cannot unmarshal number"},
		"text":                  {`{"eventDelayMs":"1","events":[{},{}]}`, "cannot unmarshal string"},
		"null event":            {`{"eventDelayMs":1,"events":[{},null]}`, "scripted event 1 is null"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec, took := sendTimed(t.Context(), tc.reply)
				require.Equal(t, http.StatusBadRequest, rec.Code)
				require.Contains(t, rec.Body.String(), tc.reason)
				require.NotContains(t, rec.Header(), ScriptedHeader)
				require.NotContains(t, rec.Header(), ScriptedEventDelayHeader)
				require.Zero(t, took, "a refused request is answered at once")
			})
		})
	}
}

func TestScriptedEventDelayStopsWhenTheCallerDisconnects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 450*time.Millisecond)
		defer cancel()
		rec, took := sendTimed(ctx, `{"eventDelayMs":300,"events":[{"a":1},{"a":2},{"a":3}]}`)
		require.Equal(t, 450*time.Millisecond, took, "the second pause ends with the request")
		require.Equal(t, "data: {\"a\":1}\n\ndata: {\"a\":2}\n\n", rec.Body.String())
	})
}

func TestScriptedReplyIsIgnoredOutsideThePrefix(t *testing.T) {
	payload := `{"model":"gpt-4o","x_testbench_reply":{"body":{"model":"scripted"}}}`
	for _, path := range []string{"/openai/v1/chat/completions", "/scripted", "/scriptedx/chat", "/v1/scripted/chat"} {
		t.Run(path, func(t *testing.T) {
			rec := send(t, path, payload)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Empty(t, rec.Header().Get(ScriptedHeader))
			require.NotContains(t, rec.Body.String(), `"scripted"`)
		})
	}
}

func TestScriptedRepliesAreIndependentUnderConcurrentUse(t *testing.T) {
	handler := New().Handler()
	const requests = 32
	errs := make(chan error, requests)
	for i := 0; i < requests; i++ {
		go func(i int) {
			want := fmt.Sprintf(`{"model":"m-%d"}`, i)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/scripted/chat/completions",
				strings.NewReader(`{"x_testbench_reply":{"body":`+want+`}}`))
			handler.ServeHTTP(rec, req)
			if rec.Body.String() != want {
				errs <- fmt.Errorf("request %d got %q, want %q", i, rec.Body.String(), want)
				return
			}
			errs <- nil
		}(i)
	}
	for i := 0; i < requests; i++ {
		require.NoError(t, <-errs)
	}
}

const azureChatPath = AzurePathPrefix + "/openai/deployments/coding/chat/completions?api-version=2024-10-21"

// entraToken is a token the testbench Entra mock issues for audience.
func entraToken(t *testing.T, audience string) string {
	t.Helper()
	claims, err := json.Marshal(entra.Claims{Aud: audience, Tid: "7f3c2a10-4b5e-4c6d-8e9f-0a1b2c3d4e5f", AppID: "system-assigned", N: 1})
	require.NoError(t, err)
	return entra.TokenPrefix + base64.RawURLEncoding.EncodeToString(claims)
}

// postAzureChat posts a chat request to the Azure route; an empty path means the default deployment URL.
func postAzureChat(t *testing.T, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	if path == "" {
		path = azureChatPath
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path,
		strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	New().Handler().ServeHTTP(rec, req)
	return rec
}

// azureErrorCode returns the code of an answer in Azure's error envelope.
func azureErrorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	return body.Error.Code
}

// azureChatReply returns the reply of a chat completion.
func azureChatReply(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var completion struct {
		Object  string `json:"object"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &completion), rec.Body.String())
	require.Equal(t, "chat.completion", completion.Object)
	require.Len(t, completion.Choices, 1)
	return completion.Choices[0].Message.Content
}

func TestAzureChatAnswersWithTheDeploymentName(t *testing.T) {
	rec := postAzureChat(t, "", map[string]string{"api-key": ValidAPIKey})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "coding", azureChatReply(t, rec))

	rec = postAzureChat(t, AzurePathPrefix+"/openai/deployments/travel/chat/completions?api-version=2024-10-21", map[string]string{"api-key": ValidAPIKey})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "travel", azureChatReply(t, rec))
}

func TestAzureChatAcceptsEntraTokensForBothAudiences(t *testing.T) {
	for _, audience := range []string{entra.CognitiveAudience, entra.FoundryAudience} {
		rec := postAzureChat(t, "", map[string]string{"Authorization": "Bearer " + entraToken(t, audience)})
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", audience, rec.Body.String())
		require.Equal(t, "coding", azureChatReply(t, rec))
	}
}

func TestAzureChatRejectsOtherCredentials(t *testing.T) {
	for name, headers := range map[string]map[string]string{
		"no credential":                nil,
		"a wrong key":                  {"api-key": "wrong"},
		"a token for another resource": {"Authorization": "Bearer " + entraToken(t, "api://other")},
	} {
		rec := postAzureChat(t, "", headers)
		require.Equal(t, http.StatusUnauthorized, rec.Code, name)
		require.Equal(t, "401", azureErrorCode(t, rec), name)
	}
}

func TestAzureChatRequiresAnAPIVersion(t *testing.T) {
	rec := postAzureChat(t, AzurePathPrefix+"/openai/deployments/coding/chat/completions", map[string]string{"api-key": ValidAPIKey})
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Equal(t, "400", azureErrorCode(t, rec))
}

func TestAzureChatChecksTheCredentialBeforeTheAPIVersion(t *testing.T) {
	rec := postAzureChat(t, AzurePathPrefix+"/openai/deployments/coding/chat/completions", nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	require.Equal(t, "401", azureErrorCode(t, rec))
}

func TestOpenAIChatStillTakesNoCredential(t *testing.T) {
	rec := send(t, "/openai/v1/chat/completions", `{"messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotEmpty(t, azureChatReply(t, rec))
}

// Azure answers chat completions to POST only; other methods must not reach the default completion.
func TestAzureChatAllowsOnlyPost(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequestWithContext(t.Context(), method, azureChatPath, nil)
		req.Header.Set("api-key", ValidAPIKey)
		rec := httptest.NewRecorder()
		New().Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusMethodNotAllowed, rec.Code, method)
		require.Equal(t, http.MethodPost, rec.Header().Get("Allow"), method)
	}
}

// The openai-to-azure-openai-transformer suite sends an Azure deployment path with no key and
// expects the default completion, so only the prefixed path takes the Azure credential rule.
func TestAzureDeploymentPathOutsideThePrefixKeepsTheDefaultChat(t *testing.T) {
	rec := send(t, "/openai/deployments/gpt-4o/chat/completions?api-version=2024-10-21",
		`{"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	model, content := chatContent(t, rec)
	require.Equal(t, "gpt-4o", model)
	require.Equal(t, "Hello from the testbench.", content)
}
