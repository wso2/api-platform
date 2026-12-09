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

package mcpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

type addInput struct {
	A float64 `json:"a"`
	B float64 `json:"b"`
}

// newToolServer serves an add tool, a tool that reports its own failure, and a tool that waits
// until its caller gives up.
func newToolServer() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mcpx-test", Version: "1.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "add", Description: "Adds two numbers"},
		func(_ context.Context, _ *mcp.CallToolRequest, in addInput) (*mcp.CallToolResult, any, error) {
			text := fmt.Sprintf("The sum of %v and %v is %v.", in.A, in.B, in.A+in.B)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "fail", Description: "Always fails"},
		func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "it failed"}}}, nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "wait", Description: "Waits until the call is cancelled"},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "done"}}}, nil, nil
		})
	return server
}

// newDiscoverServer answers server/discover and keeps no session.
func newDiscoverServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := newToolServer()
	return startServer(t, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true}))
}

// newLegacyServer refuses server/discover with "Method not found" and issues session ids, as a
// server that predates MCP 2026-07-28 does, so a client has to fall back to initialize.
func newLegacyServer(t *testing.T) *httptest.Server {
	t.Helper()
	return newDiscoverRefusingServer(t, `{"code":-32601,"message":"Method not found"}`, 0)
}

// newDiscoverRefusingServer answers server/discover with the given JSON-RPC error and serves
// every other request with a stateful SDK server. A non-zero deleteStatus answers every session
// DELETE with that status instead.
func newDiscoverRefusingServer(t *testing.T, discoverError string, deleteStatus int) *httptest.Server {
	t.Helper()
	server := newToolServer()
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	return startServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && deleteStatus != 0 {
			w.WriteHeader(deleteStatus)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var envelope struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(body, &envelope) == nil && envelope.Method == "server/discover" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(envelope.ID) +
				`,"error":` + discoverError + `}`))
			return
		}
		handler.ServeHTTP(w, r)
	}))
}

func startServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func connect(t *testing.T, endpoint string, opts Options) *Session {
	t.Helper()
	session, err := Connect(context.Background(), endpoint, opts)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Errorf("closing the session to %s (id %q): %v", endpoint, session.ID(), err)
		}
	})
	return session
}

func addArguments() map[string]any { return map[string]any{"a": 1, "b": 2} }

func TestConnectValidatesItsInputs(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint string
		opts           Options
		want           string
	}{
		{name: "empty endpoint", endpoint: "", want: "endpoint URL is required"},
		{name: "blank endpoint", endpoint: "   ", want: "endpoint URL is required"},
		{name: "relative endpoint", endpoint: "/mcp", want: "absolute http or https URL"},
		{name: "unsupported scheme", endpoint: "ftp://example.test/mcp", want: "absolute http or https URL"},
		{name: "missing host", endpoint: "http:///mcp", want: "absolute http or https URL"},
		{name: "malformed endpoint", endpoint: "http://exa mple.test/mcp", want: "endpoint URL"},
		{name: "negative timeout", endpoint: "http://example.test/mcp", opts: Options{CallTimeout: -time.Second},
			want: "must not be negative"},
		{name: "empty header name", endpoint: "http://example.test/mcp",
			opts: Options{Headers: map[string]string{" ": "x"}}, want: "header name must not be empty"},
		{name: "session id header", endpoint: "http://example.test/mcp",
			opts: Options{Headers: map[string]string{"mcp-session-id": "stale"}}, want: "chosen by the MCP SDK"},
		{name: "content type header", endpoint: "http://example.test/mcp",
			opts: Options{Headers: map[string]string{"Content-Type": "text/plain"}}, want: "chosen by the MCP SDK"},
		{name: "protocol version header", endpoint: "http://example.test/mcp",
			opts: Options{Headers: map[string]string{"MCP-Protocol-Version": "2025-06-18"}}, want: "chosen by the MCP SDK"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, err := Connect(context.Background(), tc.endpoint, tc.opts)
			require.Nil(t, session)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestConnectFallsBackToInitializeWhenServerDiscoverIsRefused(t *testing.T) {
	session := connect(t, newLegacyServer(t).URL+"/mcp", Options{})

	require.Equal(t, []string{"server/discover", "initialize", "notifications/initialized"}, session.Handshake())
	require.Equal(t, "2025-11-25", session.ProtocolVersion())
	require.NotEmpty(t, session.ID())

	result, err := session.CallTool(context.Background(), "add", addArguments())
	require.NoError(t, err)
	require.Equal(t, ToolResult{Text: "The sum of 1 and 2 is 3."}, result)
}

func TestConnectFallsBackToInitializeOnAnyOtherServerDiscoverError(t *testing.T) {
	server := newDiscoverRefusingServer(t, `{"code":-32603,"message":"Internal error"}`, 0)
	session := connect(t, server.URL+"/mcp", Options{})
	require.Equal(t, []string{"server/discover", "initialize", "notifications/initialized"}, session.Handshake())
	require.Equal(t, "2025-11-25", session.ProtocolVersion())
}

func TestConnectUsesServerDiscoverWhenTheServerAnswersIt(t *testing.T) {
	session := connect(t, newDiscoverServer(t).URL+"/mcp", Options{})

	require.Equal(t, []string{"server/discover"}, session.Handshake())
	require.Equal(t, "2026-07-28", session.ProtocolVersion())
	require.Empty(t, session.ID())

	result, err := session.CallTool(context.Background(), "add", addArguments())
	require.NoError(t, err)
	require.Equal(t, "The sum of 1 and 2 is 3.", result.Text)
}

func TestConnectReportsARefusedEndpoint(t *testing.T) {
	server := startServer(t, http.NotFoundHandler())
	session, err := Connect(context.Background(), server.URL+"/mcp", Options{})
	require.Nil(t, session)
	require.ErrorContains(t, err, "mcpx: connecting to "+server.URL+"/mcp")
}

func TestConnectDoesNotFollowRedirects(t *testing.T) {
	var reached sync.Mutex
	elsewhere := 0
	other := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Lock()
		elsewhere++
		reached.Unlock()
		http.Error(w, "should not be reached", http.StatusTeapot)
	}))
	redirecting := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/mcp", http.StatusTemporaryRedirect)
	}))

	session, err := Connect(context.Background(), redirecting.URL+"/mcp",
		Options{Headers: map[string]string{"Authorization": "Bearer secret"}})
	require.Nil(t, session)
	require.ErrorContains(t, err, "mcpx: connecting to")
	reached.Lock()
	defer reached.Unlock()
	require.Zero(t, elsewhere, "the client followed a redirect to another host")
}

func TestHandshakeIsACopy(t *testing.T) {
	session := connect(t, newDiscoverServer(t).URL+"/mcp", Options{})
	handshake := session.Handshake()
	handshake[0] = "changed"
	require.Equal(t, []string{"server/discover"}, session.Handshake())
}

// recordedRequest is what a recording proxy saw of one request.
type recordedRequest struct {
	header       http.Header
	host, method string
	body         []byte
}

// newRecordingProxy forwards every request to upstream and keeps a copy of each.
func newRecordingProxy(t *testing.T, upstream string) (*httptest.Server, func() []recordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var seen []recordedRequest
	proxy := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		var envelope struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &envelope)
		mu.Lock()
		seen = append(seen, recordedRequest{header: r.Header.Clone(), host: r.Host, method: envelope.Method, body: body})
		mu.Unlock()
		forward(w, r, upstream)
	}))
	return proxy, func() []recordedRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedRequest(nil), seen...)
	}
}

func TestRequestsCarryTheCallerHeadersButKeepTheProtocolHeaders(t *testing.T) {
	proxy, seen := newRecordingProxy(t, newDiscoverServer(t).URL)

	headers := map[string]string{"Authorization": "Basic YWRtaW46YWRtaW4="}
	session := connect(t, proxy.URL+"/mcp", Options{Headers: headers, Host: "mcp.example.test"})
	headers["Authorization"] = "changed after Connect"
	_, err := session.CallTool(context.Background(), "add", addArguments())
	require.NoError(t, err)

	requests := seen()
	require.Len(t, requests, 2)
	require.Equal(t, "server/discover", requests[0].method)
	require.Equal(t, "tools/call", requests[1].method)
	for _, req := range requests {
		require.Equal(t, "Basic YWRtaW46YWRtaW4=", req.header.Get("Authorization"))
		require.Equal(t, "application/json", req.header.Get("Content-Type"))
		require.Equal(t, "mcp.example.test", req.host)
	}
}

func TestCallToolSendsAnEmptyArgumentsObjectForNilArguments(t *testing.T) {
	proxy, seen := newRecordingProxy(t, newDiscoverServer(t).URL)
	session := connect(t, proxy.URL+"/mcp", Options{})

	_, err := session.CallTool(context.Background(), "fail", nil)
	require.NoError(t, err)

	requests := seen()
	require.Equal(t, "tools/call", requests[len(requests)-1].method)
	var call struct {
		Params struct {
			Arguments json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	require.NoError(t, json.Unmarshal(requests[len(requests)-1].body, &call))
	require.JSONEq(t, `{}`, string(call.Params.Arguments))
}

func TestCallToolValidatesItsInputs(t *testing.T) {
	var nilSession *Session
	_, err := nilSession.CallTool(context.Background(), "add", addArguments())
	require.ErrorIs(t, err, ErrNotConnected)

	session := connect(t, newDiscoverServer(t).URL+"/mcp", Options{})
	_, err = session.CallTool(context.Background(), " ", addArguments())
	require.ErrorContains(t, err, "tool name is required")

	require.NoError(t, session.Close())
	_, err = session.CallTool(context.Background(), "add", addArguments())
	require.ErrorIs(t, err, ErrSessionClosed)
}

func TestCallToolReportsFailures(t *testing.T) {
	session := connect(t, newDiscoverServer(t).URL+"/mcp", Options{})

	result, err := session.CallTool(context.Background(), "fail", nil)
	require.NoError(t, err)
	require.Equal(t, ToolResult{Text: "it failed", IsError: true}, result)

	_, err = session.CallTool(context.Background(), "missing", nil)
	require.ErrorContains(t, err, `mcpx: calling tool "missing"`)
}

func TestCallToolHonoursTheCallTimeout(t *testing.T) {
	session := connect(t, newDiscoverServer(t).URL+"/mcp", Options{CallTimeout: 200 * time.Millisecond})
	start := time.Now()
	_, err := session.CallTool(context.Background(), "wait", nil)
	require.Error(t, err)
	require.Less(t, time.Since(start), 1500*time.Millisecond)
}

func TestOneSessionServesConcurrentCalls(t *testing.T) {
	session := connect(t, newDiscoverServer(t).URL+"/mcp", Options{})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := session.CallTool(context.Background(), "add", map[string]any{"a": i, "b": 1})
			if err == nil && result.Text != fmt.Sprintf("The sum of %d and 1 is %d.", i, i+1) {
				err = fmt.Errorf("call %d returned %q", i, result.Text)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func TestNilAndClosedSessionsAreSafe(t *testing.T) {
	var nilSession *Session
	require.Nil(t, nilSession.Handshake())
	require.Empty(t, nilSession.ProtocolVersion())
	require.Empty(t, nilSession.ID())
	require.NoError(t, nilSession.Close())

	session := connect(t, newLegacyServer(t).URL+"/mcp", Options{})
	require.NoError(t, session.Close())
	require.NoError(t, session.Close())
}

func TestConnectReleasesTheSessionWhenInitializeAnswersAnUnsupportedVersion(t *testing.T) {
	var mu sync.Mutex
	var deleted []string
	server := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			mu.Lock()
			deleted = append(deleted, r.Header.Get("Mcp-Session-Id"))
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var envelope struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &envelope)
		w.Header().Set("Content-Type", "application/json")
		switch envelope.Method {
		case "server/discover":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(envelope.ID) +
				`,"error":{"code":-32601,"message":"Method not found"}}`))
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "session-1")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(envelope.ID) + `,"result":{` +
				`"protocolVersion":"1999-01-01","capabilities":{},"serverInfo":{"name":"old","version":"1"}}}`))
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))

	session, err := Connect(context.Background(), server.URL+"/mcp", Options{})
	require.Nil(t, session)
	require.ErrorContains(t, err, "1999-01-01")
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"session-1"}, deleted, "the session the server issued was not deleted")
}

func TestCloseReportsARefusedSessionDeletion(t *testing.T) {
	session, err := Connect(context.Background(),
		newDiscoverRefusingServer(t, `{"code":-32601,"message":"Method not found"}`, http.StatusInternalServerError).URL+"/mcp",
		Options{})
	require.NoError(t, err)
	require.NotEmpty(t, session.ID())

	require.ErrorContains(t, session.Close(), "HTTP 500")
	require.ErrorContains(t, session.Close(), "HTTP 500", "a later Close must report the same failure")
}

func TestCloseAcceptsAnAlreadyDeletedSession(t *testing.T) {
	session, err := Connect(context.Background(),
		newDiscoverRefusingServer(t, `{"code":-32601,"message":"Method not found"}`, http.StatusNotFound).URL+"/mcp",
		Options{})
	require.NoError(t, err)
	require.NoError(t, session.Close())
}

func TestDeletionOutcome(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNoContent, http.StatusNotFound} {
		outcome := &deletionOutcome{}
		outcome.observe(status)
		require.NoError(t, outcome.failure(), "HTTP %d", status)
	}
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusInternalServerError} {
		outcome := &deletionOutcome{}
		outcome.observe(status)
		require.ErrorContains(t, outcome.failure(), fmt.Sprintf("HTTP %d", status))
	}
}

func TestZeroValueSessionIsSafe(t *testing.T) {
	var session Session
	require.Nil(t, session.Handshake())
	require.Empty(t, session.ProtocolVersion())
	require.Empty(t, session.ID())
	require.NoError(t, session.Close())
	_, err := session.CallTool(context.Background(), "add", addArguments())
	require.ErrorIs(t, err, ErrNotConnected)
}

func TestJSONRPCMethod(t *testing.T) {
	newRequest := func(method string, body io.Reader) *http.Request {
		req, err := http.NewRequest(method, "http://example.test/mcp", body)
		require.NoError(t, err)
		return req
	}

	req := newRequest(http.MethodPost, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`))
	require.Equal(t, "tools/call", jsonRPCMethod(req))
	sent, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Contains(t, string(sent), "tools/call", "the body that is sent must stay unread")

	require.Empty(t, jsonRPCMethod(newRequest(http.MethodDelete, nil)))
	require.Empty(t, jsonRPCMethod(newRequest(http.MethodPost, strings.NewReader(`{"jsonrpc":`))))
	require.Empty(t, jsonRPCMethod(newRequest(http.MethodPost, strings.NewReader(`{"jsonrpc":"2.0","id":1}`))))
	require.Empty(t, jsonRPCMethod(nil))

	failing := newRequest(http.MethodPost, strings.NewReader(`{}`))
	failing.GetBody = func() (io.ReadCloser, error) { return nil, errors.New("no body") }
	require.Empty(t, jsonRPCMethod(failing))
}

func TestSentMethodsIsSafeForConcurrentUse(t *testing.T) {
	recorded := &sentMethods{}
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			recorded.add("ping")
			_ = recorded.list()
		}()
	}
	wg.Wait()
	require.Len(t, recorded.list(), 50)
}

func TestCloneHeaders(t *testing.T) {
	require.Nil(t, cloneHeaders(nil))
	require.Nil(t, cloneHeaders(map[string]string{}))
	original := map[string]string{"A": "1"}
	cloned := cloneHeaders(original)
	original["A"] = "2"
	require.Equal(t, map[string]string{"A": "1"}, cloned)
}

// forward passes a request on to the upstream and copies its answer back.
func forward(w http.ResponseWriter, r *http.Request, upstream string) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	proxy, err := http.NewRequestWithContext(r.Context(), r.Method, upstream+r.URL.Path, bytes.NewReader(body))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	proxy.Header = r.Header.Clone()
	resp, err := http.DefaultClient.Do(proxy)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for name, values := range resp.Header {
		w.Header()[name] = values
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
