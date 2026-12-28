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
	"math/rand/v2"
	"sort"
	"time"
)

// RunActiveStatusReassert keeps gateways.is_active true for every gateway that
// holds a live connection on this replica, re-asserting it about once per
// interval (pass the WebSocket ping interval). It blocks until ctx is done.
//
// Connection state lives in each replica's memory, but is_active is one shared
// row. When a gateway is connected to two replicas and the connection on one of
// them closes, that replica sees no connections left and writes false although
// the gateway is still connected to the other. This pass lets the replica that
// still holds the connection put the row back. Only rows that are currently
// false are written, so a steady state costs no writes.
func (h *WebSocketHandler) RunActiveStatusReassert(ctx context.Context, interval time.Duration) {
	if interval/2 <= 0 {
		h.slogger.Error("Gateway active-status re-assert disabled: interval too small", "interval", interval)
		return
	}
	for {
		// Jittered wait before every pass (between 3/4 and 5/4 of the interval),
		// so replicas restarted together do not write in lockstep.
		timer := time.NewTimer(interval*3/4 + rand.N(interval/2))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		h.reassertActiveStatus()
	}
}

// reassertActiveStatus runs one pass. It holds activeStatusMu across the
// snapshot and the write, the same lock the disconnect path holds across its
// "no connections left" check and its write of false. Without it, a pass could
// take its snapshot, the last connection could close and write false, and the
// pass would then write true for a gateway with no connection anywhere.
func (h *WebSocketHandler) reassertActiveStatus() {
	h.activeStatusMu.Lock()
	defer h.activeStatusMu.Unlock()

	ids := h.connectedGatewayIDs()
	if len(ids) == 0 {
		return
	}
	changed, err := h.gatewayService.MarkGatewaysActive(ids)
	if err != nil {
		h.slogger.Error("Failed to re-assert gateway active status", "gateways", len(ids), "error", err)
		return
	}
	if changed > 0 {
		h.slogger.Info("Re-asserted active status for connected gateways that were marked inactive",
			"changed", changed, "connectedGateways", len(ids))
	}
}

// connectedGatewayIDs returns, sorted, the gateways with at least one open
// connection on this replica, leaving out those of read-only organizations.
func (h *WebSocketHandler) connectedGatewayIDs() []string {
	var ids []string
	for gatewayID, conns := range h.manager.GetAllConnections() {
		for _, conn := range conns {
			if conn.IsClosed() || h.isReadOnlyOrg(conn.OrganizationID) { // TEMP-READ-ONLY-MODE: drop the isReadOnlyOrg check when removing the mode
				continue
			}
			ids = append(ids, gatewayID)
			break
		}
	}
	sort.Strings(ids)
	return ids
}
