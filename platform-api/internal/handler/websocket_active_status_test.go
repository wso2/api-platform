/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package handler

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
	"github.com/wso2/api-platform/platform-api/internal/service"
	ws "github.com/wso2/api-platform/platform-api/internal/websocket"
)

const (
	activeStatusOrg         = "33333333-3333-3333-3333-333333333333"
	activeStatusReadOnlyOrg = "44444444-4444-4444-4444-444444444444"
)

type activeStatusTransport struct{}

func (activeStatusTransport) Send([]byte) error                    { return nil }
func (activeStatusTransport) Close(int, string) error              { return nil }
func (activeStatusTransport) SetReadDeadline(time.Time) error      { return nil }
func (activeStatusTransport) SetWriteDeadline(time.Time) error     { return nil }
func (activeStatusTransport) EnablePongHandler(func(string) error) {}
func (activeStatusTransport) SendPing() error                      { return nil }

// activeStatusRepo records is_active writes in order and holds the resulting
// value per gateway. markActiveStarted/releaseMarkActive, when set, pause
// MarkActive after it is entered, modelling a slow write.
type activeStatusRepo struct {
	repository.GatewayRepository

	mu     sync.Mutex
	writes []string
	active map[string]bool

	markActiveStarted chan struct{}
	releaseMarkActive chan struct{}
}

func newActiveStatusRepo() *activeStatusRepo {
	return &activeStatusRepo{active: map[string]bool{}}
}

func (r *activeStatusRepo) MarkActive(ids []string) (int64, error) {
	if r.markActiveStarted != nil {
		close(r.markActiveStarted)
		<-r.releaseMarkActive
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var changed int64
	for _, id := range ids {
		r.writes = append(r.writes, id+"=true")
		if !r.active[id] {
			r.active[id] = true
			changed++
		}
	}
	return changed, nil
}

func (r *activeStatusRepo) UpdateActiveStatus(id string, isActive bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if isActive {
		r.writes = append(r.writes, id+"=true")
	} else {
		r.writes = append(r.writes, id+"=false")
	}
	r.active[id] = isActive
	return nil
}

func (r *activeStatusRepo) snapshot() ([]string, map[string]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.writes), maps.Clone(r.active)
}

func newActiveStatusHandler(t *testing.T, repo *activeStatusRepo) (*WebSocketHandler, *ws.Manager) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := ws.DefaultManagerConfig()
	cfg.HeartbeatInterval = time.Hour // no pings during the test
	cfg.HeartbeatTimeout = 2 * time.Hour
	cfg.MetricsLogEnabled = false
	manager := ws.NewManager(cfg, logger)
	t.Cleanup(manager.Shutdown)
	gatewayService := service.NewGatewayService(repo, nil, nil, nil, nil, logger, false, false, nil, nil)
	return NewWebSocketHandler(manager, gatewayService, nil, 10, logger), manager
}

func register(t *testing.T, m *ws.Manager, gatewayID, orgID string) *ws.Connection {
	t.Helper()
	conn, err := m.Register(gatewayID, activeStatusTransport{}, "token", orgID)
	if err != nil {
		t.Fatalf("register %s: %v", gatewayID, err)
	}
	return conn
}

// A pass marks active exactly the gateways holding an open connection on this
// replica: not one whose only connection is closed, and not one of a
// read-only organization.
func TestReassertActiveStatus_MarksGatewaysConnectedHere(t *testing.T) {
	repo := newActiveStatusRepo()
	h, m := newActiveStatusHandler(t, repo)
	h.SetReadOnly(&config.ReadOnly{Enabled: true, WritableOrganizations: []string{activeStatusOrg}})

	register(t, m, "gw-connected", activeStatusOrg)
	register(t, m, "gw-two-conns", activeStatusOrg)
	register(t, m, "gw-two-conns", activeStatusOrg)
	register(t, m, "gw-read-only", activeStatusReadOnlyOrg)
	closed := register(t, m, "gw-closed", activeStatusOrg)
	_ = closed.Close(1000, "test")

	h.reassertActiveStatus()

	writes, active := repo.snapshot()
	want := []string{"gw-connected=true", "gw-two-conns=true"}
	if !slices.Equal(writes, want) {
		t.Fatalf("writes = %v, want %v", writes, want)
	}
	if active["gw-read-only"] || active["gw-closed"] {
		t.Fatalf("read-only or closed gateway marked active: %v", active)
	}
}

func TestReassertActiveStatus_NoConnectionsWritesNothing(t *testing.T) {
	repo := newActiveStatusRepo()
	h, _ := newActiveStatusHandler(t, repo)

	h.reassertActiveStatus()

	if writes, _ := repo.snapshot(); len(writes) != 0 {
		t.Fatalf("writes = %v, want none", writes)
	}
}

// The race the lock exists for: a pass has taken its snapshot (the gateway's
// last connection still registered) and is about to write true when the
// connection closes. The disconnect's false must land after the pass's true,
// leaving the gateway inactive.
func TestReassertActiveStatus_DisconnectDuringPassEndsInactive(t *testing.T) {
	repo := newActiveStatusRepo()
	repo.markActiveStarted = make(chan struct{})
	repo.releaseMarkActive = make(chan struct{})
	h, m := newActiveStatusHandler(t, repo)
	conn := register(t, m, "gw-1", activeStatusOrg)

	passDone := make(chan struct{})
	go func() { h.reassertActiveStatus(); close(passDone) }()
	<-repo.markActiveStarted // snapshot taken, write in progress

	m.Unregister("gw-1", conn.ConnectionID)
	disconnectDone := make(chan struct{})
	go func() {
		h.markInactiveIfNoConnections(&model.Gateway{ID: "gw-1", OrganizationID: activeStatusOrg})
		close(disconnectDone)
	}()

	select {
	case <-disconnectDone:
		t.Fatal("disconnect wrote is_active while a re-assert pass was in progress")
	case <-time.After(100 * time.Millisecond):
	}
	close(repo.releaseMarkActive)
	<-passDone
	<-disconnectDone

	writes, active := repo.snapshot()
	if want := []string{"gw-1=true", "gw-1=false"}; !slices.Equal(writes, want) {
		t.Fatalf("writes = %v, want %v", writes, want)
	}
	if active["gw-1"] {
		t.Fatal("gateway with no connection left must end inactive")
	}
}

// Positive control for the disconnect path: with another connection still
// registered on this replica, a disconnect writes nothing.
func TestMarkInactiveIfNoConnections_KeepsActiveWhileConnected(t *testing.T) {
	repo := newActiveStatusRepo()
	h, m := newActiveStatusHandler(t, repo)
	first := register(t, m, "gw-1", activeStatusOrg)
	register(t, m, "gw-1", activeStatusOrg)

	m.Unregister("gw-1", first.ConnectionID)
	h.markInactiveIfNoConnections(&model.Gateway{ID: "gw-1", OrganizationID: activeStatusOrg})

	if writes, _ := repo.snapshot(); len(writes) != 0 {
		t.Fatalf("writes = %v, want none", writes)
	}
}

func TestRunActiveStatusReassert_StopsOnContextAndRejectsTinyInterval(t *testing.T) {
	repo := newActiveStatusRepo()
	h, m := newActiveStatusHandler(t, repo)
	register(t, m, "gw-1", activeStatusOrg)

	// An interval too small to jitter returns at once instead of spinning.
	done := make(chan struct{})
	go func() { h.RunActiveStatusReassert(context.Background(), time.Nanosecond); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RunActiveStatusReassert did not reject a 1ns interval")
	}

	ctx, cancel := context.WithCancel(context.Background())
	done = make(chan struct{})
	go func() { h.RunActiveStatusReassert(ctx, 40*time.Millisecond); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, active := repo.snapshot(); active["gw-1"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no re-assert pass ran within 2s at a 40ms interval")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RunActiveStatusReassert did not stop on context cancellation")
	}
}
