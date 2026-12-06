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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/version"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/workload"
)

// In workload mode the controller heartbeats to Agent Manager with its workload credential.
// Each accepted heartbeat returns a short-lived token, kept in memory only, and the endpoints
// every REST and WebSocket call is built from. A 401 from the heartbeat or the internal API,
// or WebSocket close code 4001, puts the controller on stand-by: it keeps serving its
// persisted configuration and heartbeating, and reconnects after the next accepted heartbeat.

const (
	workloadProtocol  = "amp-gateway/v1"
	restEndpoint      = "rest"
	websocketEndpoint = "websocket"
	heartbeatTimeout  = 10 * time.Second
	// maxCredentialBytes matches the largest heartbeat body Agent Manager accepts.
	maxCredentialBytes = 4 << 10
	// closeTokenRefused is the WebSocket close code for a refused workload token.
	closeTokenRefused = 4001
)

// errWorkloadUnauthorized is a 401 from Agent Manager; the controller stands by.
var errWorkloadUnauthorized = errors.New("agent manager refused the workload credential or token")

// protocolRefusedError is a heartbeat refused because Agent Manager does not accept this protocol.
type protocolRefusedError struct {
	status   int
	accepted []string
	message  string
}

func (e *protocolRefusedError) Error() string {
	return fmt.Sprintf("heartbeat returned %d: protocol %s not accepted", e.status, workloadProtocol)
}

type heartbeatRequest struct {
	Credential string `json:"credential"`
	Instance   string `json:"instance"`
	Protocol   string `json:"protocol"`
	Version    string `json:"version"`
}

type heartbeatResponse struct {
	Token     string            `json:"token"`
	TokenType string            `json:"tokenType"`
	ExpiresAt time.Time         `json:"expiresAt"`
	Endpoints map[string]string `json:"endpoints"`
}

// workloadRefusal is the body of a refused heartbeat or internal call.
type workloadRefusal struct {
	Error     string   `json:"error"`
	Message   string   `json:"message"`
	Protocols []string `json:"protocols"`
}

type workloadEndpoints struct{ rest, websocket string }

// workloadSession is the controller's state as an Agent Manager workload.
type workloadSession struct {
	tokens   *workload.TokenProvider
	instance string
	wake     chan struct{} // signalled after each accepted heartbeat

	mu         sync.Mutex
	endpoints  workloadEndpoints // from the last accepted heartbeat; empty while standing by
	dialed     workloadEndpoints // what the live connection was opened with
	standingBy bool
}

func newWorkloadSession(cfg config.ControlPlaneConfig) *workloadSession {
	instance := cfg.InstanceName
	if instance == "" {
		instance, _ = os.Hostname()
	}
	return &workloadSession{tokens: workload.NewTokenProvider(), instance: instance, wake: make(chan struct{}, 1)}
}

func (s *workloadSession) current() workloadEndpoints {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.endpoints
}

// WorkloadTokens returns the workload token provider, or nil in api-key mode.
func (c *Client) WorkloadTokens() *workload.TokenProvider {
	if c.workload == nil {
		return nil
	}
	return c.workload.tokens
}

func (c *Client) workloadToken() string {
	token, _ := c.workload.tokens.Current()
	return token
}

// authHeaders returns the credential header for a control-plane call.
func (c *Client) authHeaders() (http.Header, error) {
	headers := http.Header{}
	if c.workload == nil {
		headers.Add("api-key", c.config.Token)
		return headers, nil
	}
	token := c.workloadToken()
	if token == "" {
		return nil, utils.ErrNoWorkloadToken
	}
	headers.Set("Authorization", "Bearer "+token)
	return headers, nil
}

// runHeartbeats heartbeats until shutdown, waiting a jittered interval before each beat
// and backing off while heartbeats fail.
func (c *Client) runHeartbeats() {
	defer c.wg.Done()
	interval := c.config.HeartbeatInterval
	var wait time.Duration // the first beat waits for jitter only
	failures := 0
	for {
		delay := wait
		if half := interval / 2; half > 0 {
			delay += rand.N(half) // #nosec G404 -- jitter, not a secret.
		}
		select {
		case <-time.After(delay):
		case <-c.stopChan:
			return
		case <-c.ctx.Done():
			return
		}

		resp, err := c.heartbeat()
		if err == nil {
			err = c.acceptHeartbeat(resp)
		}
		var refused *protocolRefusedError
		switch {
		case err == nil:
			failures, wait = 0, interval
			continue
		case errors.As(err, &refused):
			// Not a process exit: a control plane's answer never terminates the controller.
			c.logger.Error("Agent Manager does not accept this controller's protocol; deploy a controller that speaks one it accepts",
				slog.String("protocol", workloadProtocol),
				slog.Any("accepted_protocols", refused.accepted),
				slog.String("message", refused.message),
			)
			c.standBy("protocol not accepted")
			wait = max(c.config.ReconnectMax, interval)
			continue
		case errors.Is(err, errWorkloadUnauthorized):
			c.standBy(err.Error())
		default:
			c.logger.Warn("Heartbeat failed", slog.Any("error", err))
		}
		failures++
		wait = heartbeatBackoff(interval, failures, c.config.ReconnectMax)
	}
}

// heartbeatBackoff doubles interval for each failure, up to limit.
func heartbeatBackoff(interval time.Duration, failures int, limit time.Duration) time.Duration {
	d := interval
	for i := 0; i < failures && d < limit; i++ {
		d *= 2
	}
	return max(min(d, limit), interval)
}

// heartbeat posts one heartbeat and returns Agent Manager's answer.
func (c *Client) heartbeat() (*heartbeatResponse, error) {
	credential, err := readCredential(c.config.CredentialFile)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(heartbeatRequest{
		Credential: credential, Instance: c.workload.instance, Protocol: workloadProtocol, Version: version.Version,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to encode heartbeat: %w", err)
	}

	ctx, cancel := context.WithTimeout(c.ctx, heartbeatTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.config.HeartbeatURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create heartbeat request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("heartbeat request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		var out heartbeatResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return nil, fmt.Errorf("failed to decode heartbeat answer: %w", err)
		}
		return &out, nil
	}
	var refusal workloadRefusal
	_ = json.NewDecoder(resp.Body).Decode(&refusal)
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("%w: heartbeat refused (%s)", errWorkloadUnauthorized, refusal.Error)
	case http.StatusConflict, http.StatusUnprocessableEntity:
		return nil, &protocolRefusedError{status: resp.StatusCode, accepted: refusal.Protocols, message: refusal.Message}
	default:
		return nil, fmt.Errorf("heartbeat returned %d (%s)", resp.StatusCode, refusal.Error)
	}
}

// readCredential reads the workload credential, refusing a file group or others can access;
// it is read on every heartbeat, so a rotated file takes effect at the next one.
func readCredential(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- operator-configured credential file.
	if err != nil {
		return "", fmt.Errorf("failed to open workload credential file: %w", err)
	}
	defer f.Close()
	// Stat the opened file, so a symlinked secret mount is checked at its target.
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("failed to stat workload credential file: %w", err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return "", fmt.Errorf("workload credential file %s has mode %#o, which group or others can access; set it to 0600 or 0400",
			path, perm)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxCredentialBytes+1))
	if err != nil {
		return "", fmt.Errorf("failed to read workload credential file: %w", err)
	}
	if len(b) > maxCredentialBytes {
		return "", errors.New("workload credential file is too large")
	}
	credential := strings.TrimSpace(string(b))
	if credential == "" {
		return "", errors.New("workload credential file is empty")
	}
	return credential, nil
}

// acceptHeartbeat keeps the token, points REST calls at the answer's endpoints and
// reconnects the WebSocket when they changed.
func (c *Client) acceptHeartbeat(resp *heartbeatResponse) error {
	if resp.Token == "" || !strings.EqualFold(resp.TokenType, "Bearer") || !time.Now().Before(resp.ExpiresAt) {
		return errors.New("heartbeat answer holds no usable bearer token")
	}
	c.workload.tokens.Set(resp.Token, resp.ExpiresAt)

	ep := workloadEndpoints{rest: resp.Endpoints[restEndpoint], websocket: resp.Endpoints[websocketEndpoint]}
	if !hasScheme(ep.rest, "https") || !hasScheme(ep.websocket, "wss") {
		return fmt.Errorf("heartbeat answer lacks an https %q or a wss %q endpoint", restEndpoint, websocketEndpoint)
	}

	s := c.workload
	s.mu.Lock()
	restChanged := s.endpoints.rest != ep.rest
	reconnect := s.dialed != (workloadEndpoints{}) && s.dialed != ep
	resumed := s.standingBy
	s.endpoints, s.standingBy = ep, false
	s.mu.Unlock()

	if restChanged {
		c.apiUtilsService.SetBaseURL(ep.rest)
	}
	if resumed {
		c.logger.Info("Heartbeat accepted, resuming")
	}
	if reconnect {
		c.logger.Info("Agent Manager endpoints changed, reconnecting")
		c.dropConnection()
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func hasScheme(raw, scheme string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == scheme && u.Host != ""
}

// standBy drops the token and the connection; heartbeats go on and the next accepted one resumes.
func (c *Client) standBy(reason string) {
	s := c.workload
	s.tokens.Clear()
	s.mu.Lock()
	first := !s.standingBy
	s.standingBy, s.endpoints = true, workloadEndpoints{}
	s.mu.Unlock()
	if first {
		c.logger.Warn("Standing by: serving the persisted configuration until the next accepted heartbeat",
			slog.String("reason", reason))
	}
	c.dropConnection()
}

// dropConnection closes the live WebSocket, if any, so the connection loop reconnects.
func (c *Client) dropConnection() {
	c.workload.mu.Lock()
	c.workload.dialed = workloadEndpoints{}
	c.workload.mu.Unlock()

	c.state.mu.Lock()
	conn := c.state.Conn
	c.state.Conn = nil
	c.state.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// waitForWorkload blocks until an accepted heartbeat gave a token and endpoints; false on shutdown.
func (c *Client) waitForWorkload() bool {
	for {
		if c.workload.current() != (workloadEndpoints{}) && c.workloadToken() != "" {
			return true
		}
		select {
		case <-c.workload.wake:
		case <-c.stopChan:
			return false
		case <-c.ctx.Done():
			return false
		}
	}
}
