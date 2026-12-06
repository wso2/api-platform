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

package controlplane

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/version"
)

const (
	fakeRoot   = "/m/ai-gateway/internal"
	fakeWSPath = fakeRoot + "/ws/gateways/connect"
)

// fakeAgentManager serves the heartbeat, the module's internal REST root and its
// WebSocket connect route on one TLS server.
type fakeAgentManager struct {
	srv *httptest.Server

	mu         sync.Mutex
	beats      []heartbeatRequest
	beatStatus int    // 0 answers 200
	beatBody   string // body of a refused heartbeat
	tokenSeq   int
	wsPath     string // the websocket endpoint advertised
	restStatus int    // 0 answers 404
	closeCode  int    // close code sent once, right after connection.ack
	wsAuth     []string
	wsPaths    []string
	restAuth   []string
	wellKnown  int
	connected  chan struct{}
}

func newFakeAgentManager(t *testing.T) *fakeAgentManager {
	t.Helper()
	f := &fakeAgentManager{wsPath: fakeWSPath, connected: make(chan struct{}, 16)}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAgentManager) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/hb":
		f.heartbeat(w, r)
	case strings.HasSuffix(r.URL.Path, "/gateways/connect"):
		f.connect(w, r)
	case strings.Contains(r.URL.Path, ".well-known"):
		f.mu.Lock()
		f.wellKnown++
		f.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
	default:
		f.mu.Lock()
		f.restAuth = append(f.restAuth, r.Header.Get("Authorization"))
		status := f.restStatus
		f.mu.Unlock()
		if status == 0 {
			status = http.StatusNotFound
		}
		w.WriteHeader(status)
	}
}

func (f *fakeAgentManager) heartbeat(w http.ResponseWriter, r *http.Request) {
	var req heartbeatRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	f.beats = append(f.beats, req)
	status, body := f.beatStatus, f.beatBody
	f.tokenSeq++
	token := fmt.Sprintf("tok-%d", f.tokenSeq)
	wsPath := f.wsPath
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
		return
	}
	host := strings.TrimPrefix(f.srv.URL, "https://")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"token": token, "tokenType": "Bearer", "expiresAt": time.Now().Add(15 * time.Minute),
		"module": "ai-gateway", "workload": "gateway-controller",
		"endpoints": map[string]string{"rest": f.srv.URL + fakeRoot, "websocket": "wss://" + host + wsPath},
	})
}

func (f *fakeAgentManager) connect(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	f.mu.Lock()
	f.wsAuth = append(f.wsAuth, r.Header.Get("Authorization")+"|"+r.Header.Get("api-key"))
	f.wsPaths = append(f.wsPaths, r.URL.Path)
	closeCode := f.closeCode
	f.closeCode = 0
	f.mu.Unlock()

	ack, _ := json.Marshal(ConnectionAckMessage{Type: "connection.ack", GatewayID: "gw-1", ConnectionID: "conn-1"})
	_ = conn.WriteMessage(websocket.TextMessage, ack)
	f.connected <- struct{}{}
	if closeCode != 0 {
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(closeCode, "token refused"))
	}
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func (f *fakeAgentManager) set(fn func(f *fakeAgentManager)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeAgentManager) snapshot() fakeAgentManager {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fakeAgentManager{
		beats: append([]heartbeatRequest(nil), f.beats...), wsAuth: append([]string(nil), f.wsAuth...),
		wsPaths: append([]string(nil), f.wsPaths...), restAuth: append([]string(nil), f.restAuth...),
		wellKnown: f.wellKnown,
	}
}

// waitConnected waits for the next WebSocket connection and for the client to hold it.
func (f *fakeAgentManager) waitConnected(t *testing.T, client *Client) {
	t.Helper()
	select {
	case <-f.connected:
	case <-time.After(5 * time.Second):
		t.Fatal("controller did not connect")
	}
	require.Eventually(t, client.IsConnected, 5*time.Second, 5*time.Millisecond)
}

// syncBuffer is a log sink the client's goroutines can share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func writeCredential(t *testing.T, path, credential string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(credential+"\n"), 0o600))
}

// startWorkloadClient starts a workload-mode client against f and returns it with its log.
func startWorkloadClient(t *testing.T, f *fakeAgentManager) (*Client, string, *syncBuffer) {
	t.Helper()
	credFile := filepath.Join(t.TempDir(), "credential")
	writeCredential(t, credFile, "cred-1")
	client := createIntegrationTestClientWithConfig(t, config.ControlPlaneConfig{
		AuthMode:           config.ControlPlaneAuthWorkload,
		HeartbeatURL:       f.srv.URL + "/hb",
		CredentialFile:     credFile,
		HeartbeatInterval:  50 * time.Millisecond,
		InstanceName:       "gw-0",
		ReconnectInitial:   20 * time.Millisecond,
		ReconnectMax:       200 * time.Millisecond,
		InsecureSkipVerify: true,
	})
	logs := &syncBuffer{}
	client.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	require.NoError(t, client.Start())
	t.Cleanup(client.Stop)
	return client, credFile, logs
}

func TestWorkloadMode_ConnectsWithBearerAfterHeartbeat(t *testing.T) {
	f := newFakeAgentManager(t)
	client, _, _ := startWorkloadClient(t, f)
	f.waitConnected(t, client)

	got := f.snapshot()
	require.NotEmpty(t, got.beats)
	assert.Equal(t, heartbeatRequest{Credential: "cred-1", Instance: "gw-0", Protocol: "amp-gateway/v1", Version: version.Version}, got.beats[0])
	require.Len(t, got.wsAuth, 1)
	assert.Regexp(t, `^Bearer tok-\d+\|$`, got.wsAuth[0], "a bearer token and no api-key on the upgrade")
	assert.Equal(t, fakeWSPath, got.wsPaths[0])
	assert.Zero(t, got.wellKnown, "workload mode skips the .well-known lookup")

	token, exp := client.WorkloadTokens().Current()
	assert.True(t, strings.HasPrefix(token, "tok-"))
	assert.True(t, exp.After(time.Now()))
	assert.Equal(t, f.srv.URL+fakeRoot, client.getRestAPIBaseURL())

	// Internal REST calls carry the bearer token too.
	_, _ = client.apiUtilsService.FetchSubscriptionPlans()
	got = f.snapshot()
	require.NotEmpty(t, got.restAuth)
	assert.Regexp(t, `^Bearer tok-\d+$`, got.restAuth[len(got.restAuth)-1])
}

func TestWorkloadMode_WaitsForFirstGoodHeartbeat(t *testing.T) {
	f := newFakeAgentManager(t)
	f.set(func(f *fakeAgentManager) {
		f.beatStatus = http.StatusUnauthorized
		f.beatBody = `{"error":"module_inactive","message":"ai-gateway is not active; stand by and retry"}`
	})
	client, _, logs := startWorkloadClient(t, f)

	require.Eventually(t, func() bool { return len(f.snapshot().beats) >= 2 }, 5*time.Second, 10*time.Millisecond,
		"heartbeats go on while refused")
	assert.Empty(t, f.snapshot().wsAuth, "no connection before an accepted heartbeat")
	assert.Contains(t, logs.String(), "Standing by")
	token, _ := client.WorkloadTokens().Current()
	assert.Empty(t, token)

	f.set(func(f *fakeAgentManager) { f.beatStatus = 0 })
	f.waitConnected(t, client)
	assert.Contains(t, logs.String(), "resuming")
}

func TestWorkloadMode_StandsByOnClose4001AndResumes(t *testing.T) {
	f := newFakeAgentManager(t)
	f.set(func(f *fakeAgentManager) { f.closeCode = closeTokenRefused })
	client, _, logs := startWorkloadClient(t, f)
	select {
	case <-f.connected:
	case <-time.After(5 * time.Second):
		t.Fatal("controller did not connect")
	}

	f.waitConnected(t, client)
	assert.Contains(t, logs.String(), "workload token refused")
	assert.Contains(t, logs.String(), "resuming")
	assert.GreaterOrEqual(t, len(f.snapshot().wsAuth), 2)
}

func TestWorkloadMode_StandsByOnInternalAPI401(t *testing.T) {
	f := newFakeAgentManager(t)
	client, _, logs := startWorkloadClient(t, f)
	f.waitConnected(t, client)

	f.set(func(f *fakeAgentManager) { f.restStatus = http.StatusUnauthorized })
	_, err := client.apiUtilsService.FetchSubscriptionPlans()
	require.Error(t, err)
	assert.Contains(t, logs.String(), `reason="control plane refused the workload token"`)
	assert.False(t, client.IsConnected(), "the connection is dropped")

	// Nothing exits, and the next accepted heartbeat resumes.
	f.set(func(f *fakeAgentManager) { f.restStatus = 0 })
	f.waitConnected(t, client)
}

func TestWorkloadMode_ReconnectsWhenEndpointChanges(t *testing.T) {
	f := newFakeAgentManager(t)
	client, _, logs := startWorkloadClient(t, f)
	f.waitConnected(t, client)

	moved := fakeRoot + "/ws2/gateways/connect"
	f.set(func(f *fakeAgentManager) { f.wsPath = moved })
	f.waitConnected(t, client)
	assert.Contains(t, logs.String(), "endpoints changed")
	paths := f.snapshot().wsPaths
	assert.Equal(t, moved, paths[len(paths)-1])
}

func TestWorkloadMode_RereadsCredentialFile(t *testing.T) {
	f := newFakeAgentManager(t)
	client, credFile, _ := startWorkloadClient(t, f)
	f.waitConnected(t, client)

	writeCredential(t, credFile, "cred-2")
	require.Eventually(t, func() bool {
		beats := f.snapshot().beats
		return beats[len(beats)-1].Credential == "cred-2"
	}, 5*time.Second, 10*time.Millisecond)
}

func TestWorkloadMode_ProtocolRefusalStandsByWithoutExiting(t *testing.T) {
	f := newFakeAgentManager(t)
	f.set(func(f *fakeAgentManager) {
		f.beatStatus = http.StatusConflict
		f.beatBody = `{"error":"unsupported_protocol","message":"deploy a gateway-controller it accepts","protocols":["amp-gateway/v2"]}`
	})
	client, _, logs := startWorkloadClient(t, f)

	require.Eventually(t, func() bool { return strings.Contains(logs.String(), "amp-gateway/v2") }, 5*time.Second, 10*time.Millisecond,
		"the accepted protocols are logged")
	assert.Contains(t, logs.String(), "does not accept this controller's protocol")
	assert.Empty(t, f.snapshot().wsAuth, "a refused controller does not connect")
	token, _ := client.WorkloadTokens().Current()
	assert.Empty(t, token)

	// Heartbeats continue at the longest backoff, so an upgraded Agent Manager is picked up.
	f.set(func(f *fakeAgentManager) { f.beatStatus = 0 })
	f.waitConnected(t, client)
}

func TestWorkloadMode_HeartbeatNeverLogsSecrets(t *testing.T) {
	f := newFakeAgentManager(t)
	client, _, logs := startWorkloadClient(t, f)
	f.waitConnected(t, client)
	token, _ := client.WorkloadTokens().Current()
	require.NotEmpty(t, token)
	assert.NotContains(t, logs.String(), "cred-1")
	assert.NotContains(t, logs.String(), token)
}

func TestHeartbeatBackoff(t *testing.T) {
	assert.Equal(t, 20*time.Second, heartbeatBackoff(10*time.Second, 1, 5*time.Minute))
	assert.Equal(t, 160*time.Second, heartbeatBackoff(10*time.Second, 4, 5*time.Minute))
	assert.Equal(t, 5*time.Minute, heartbeatBackoff(10*time.Second, 40, 5*time.Minute))
	assert.Equal(t, 10*time.Second, heartbeatBackoff(10*time.Second, 3, time.Second), "never below the interval")
}

func TestReadCredential(t *testing.T) {
	dir := t.TempDir()
	_, err := readCredential(filepath.Join(dir, "missing"))
	assert.Error(t, err)

	empty := filepath.Join(dir, "empty")
	writeCredential(t, empty, "  ")
	_, err = readCredential(empty)
	assert.ErrorContains(t, err, "empty")

	big := filepath.Join(dir, "big")
	writeCredential(t, big, strings.Repeat("x", maxCredentialBytes+1))
	_, err = readCredential(big)
	assert.ErrorContains(t, err, "too large")
}

func TestReadCredential_RefusesGroupOrOtherAccess(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []os.FileMode{0o600, 0o400, 0o640, 0o644, 0o604} {
		t.Run(fmt.Sprintf("%#o", mode), func(t *testing.T) {
			path := filepath.Join(dir, fmt.Sprintf("cred-%o", mode))
			writeCredential(t, path, "secret-cred")
			require.NoError(t, os.Chmod(path, mode)) // exact mode, regardless of umask

			credential, err := readCredential(path)
			if mode&0o077 == 0 {
				require.NoError(t, err)
				assert.Equal(t, "secret-cred", credential)
				return
			}
			require.Error(t, err)
			assert.Empty(t, credential)
			assert.Contains(t, err.Error(), path)
			assert.Contains(t, err.Error(), "0600 or 0400")
			assert.NotContains(t, err.Error(), "secret-cred")
		})
	}

	// A symlink is checked at its target, as a mounted secret is.
	target := filepath.Join(dir, "target")
	writeCredential(t, target, "secret-cred")
	require.NoError(t, os.Chmod(target, 0o644))
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(target, link))
	_, err := readCredential(link)
	assert.ErrorContains(t, err, "0600 or 0400")
}

func TestWorkloadMode_NoHeartbeatWithOpenCredentialFile(t *testing.T) {
	f := newFakeAgentManager(t)
	client, credFile, logs := startWorkloadClient(t, f)
	f.waitConnected(t, client)

	require.NoError(t, os.Chmod(credFile, 0o644))
	sent := len(f.snapshot().beats)
	require.Eventually(t, func() bool { return strings.Contains(logs.String(), "0600 or 0400") }, 5*time.Second, 10*time.Millisecond)
	assert.LessOrEqual(t, len(f.snapshot().beats), sent+1, "no heartbeat is sent with a refused file")
	assert.NotContains(t, logs.String(), "cred-1")

	// Fixing the mode resumes heartbeats.
	require.NoError(t, os.Chmod(credFile, 0o600))
	require.Eventually(t, func() bool { return len(f.snapshot().beats) > sent+1 }, 5*time.Second, 10*time.Millisecond)
}

func TestAPIKeyMode_Unchanged(t *testing.T) {
	client := createIntegrationTestClient(t)
	assert.Nil(t, client.WorkloadTokens())

	headers, err := client.authHeaders()
	require.NoError(t, err)
	assert.Equal(t, "test-token", headers.Get("api-key"))
	assert.Empty(t, headers.Get("Authorization"))
	assert.Equal(t, "https://control-plane.example.com/api/internal/v1", client.getRestAPIBaseURL())

	// A refused manifest is still a permanent failure in api-key mode.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "test-token", r.Header.Get("api-key"))
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	client = createIntegrationTestClientWithHost(t, strings.TrimPrefix(srv.URL, "https://"))
	err = client.pushGatewayManifest("gw-1", nil)
	assert.True(t, errors.Is(err, errPermanentControlPlaneFailure))
}
