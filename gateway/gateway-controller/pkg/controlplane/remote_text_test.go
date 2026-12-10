/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Text the control plane chose (a redirect's Location, the line of a response that is not
// HTTP, a character or number of a payload) stays out of the controller's log.

const controlPlaneText = "TEXT-THE-CONTROL-PLANE-CHOSE"

// misbehavingHandlers answer in ways whose client errors quote what they sent.
func misbehavingHandlers() map[string]http.HandlerFunc {
	redirect := func(location string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusTemporaryRedirect)
		}
	}
	return map[string]http.HandlerFunc{
		"a Location that does not parse": redirect("/next/%zz?token=" + controlPlaneText),
		"a redirect loop":                redirect("/loop?token=" + controlPlaneText),
		"a status line that is not HTTP": func(w http.ResponseWriter, _ *http.Request) {
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 " + controlPlaneText + " nope\r\n\r\n")
			_ = buf.Flush()
		},
	}
}

func capturedLog(client *Client) *bytes.Buffer {
	var logged bytes.Buffer
	client.logger = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return &logged
}

func TestPricingPush_ABadRedirectOrAnswerIsNotQuotedInTheLog(t *testing.T) {
	for name, handler := range misbehavingHandlers() {
		t.Run(name, func(t *testing.T) {
			client := newManifestTLSServer(t, handler)
			client.pushMaxAttempts = 2
			client.pushRetryBaseWait = time.Millisecond
			client.pushRetryMaxWait = 2 * time.Millisecond
			logged := capturedLog(client)
			withPricing(t, client, smallCatalog)

			client.pushPricingOnConnect(testGatewayID)

			assert.NotContains(t, logged.String(), controlPlaneText)
			assert.NotContains(t, logged.String(), "Location")
			assert.Contains(t, logged.String(), "attempt failed", "the failure is still logged")
		})
	}
}

func TestSyncBudgets_ABadRedirectOrAnswerIsNotQuotedInTheLog(t *testing.T) {
	for name, handler := range misbehavingHandlers() {
		t.Run(name, func(t *testing.T) {
			client := newManifestTLSServer(t, handler)
			logged := capturedLog(client)
			client.SetBudgetApplier(&fakeBudgetApplier{})

			client.syncBudgets()

			assert.NotContains(t, logged.String(), controlPlaneText)
			assert.NotContains(t, logged.String(), "Location")
			assert.Contains(t, logged.String(), "Failed to sync control-plane budgets")
		})
	}
}

// A budget event that cannot be read is logged without what it held: time.Time quotes the
// text it could not parse, and a number is quoted when it does not fit a number field.
func TestBudgetEvents_WhatAnEventHeldIsNotQuotedInTheLog(t *testing.T) {
	client := newManifestTLSServer(t, func(http.ResponseWriter, *http.Request) {})
	logged := capturedLog(client)
	client.SetBudgetApplier(&fakeBudgetApplier{})

	client.handleBudgetEvent(map[string]interface{}{
		"type": "budget.created", "payload": map[string]interface{}{"budgetId": "b-1", "updatedAt": controlPlaneText},
	})
	client.handleBudgetDeletedEvent(map[string]interface{}{
		"type": "budget.deleted", "payload": map[string]interface{}{"budgetId": []interface{}{controlPlaneText}},
	})

	require.Contains(t, logged.String(), "Failed to parse budget event")
	require.Contains(t, logged.String(), "Failed to parse budget.deleted event")
	assert.NotContains(t, logged.String(), controlPlaneText)
}
