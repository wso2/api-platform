// --------------------------------------------------------------------
// Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.
// --------------------------------------------------------------------

package analytics

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/trace"
)

type Kind string

const (
	KindSubscribe       Kind = "subscribe"
	KindUnsubscribe     Kind = "unsubscribe"
	KindMessageReceived Kind = "message_received"
	KindDelivery        Kind = "delivery"
	KindConnectionInit  Kind = "connection_init"
	KindProduce         Kind = "produce"
	KindConsume         Kind = "consume"
)

type Outcome string

const (
	OutcomeSuccess Outcome = "success"
	OutcomeFailed  Outcome = "failed"
)

// API identifies the API an event belongs to.
type API struct {
	ID      string
	Name    string
	Version string
	Context string
	Type    string
}

// Event is one action at a WebSub or WebBroker API. Fields that do not apply
// to its Kind stay at their zero value.
type Event struct {
	Kind          Kind
	API           API
	Path          string
	Topic         string
	Channel       string
	CallbackURL   string
	LeaseSeconds  int
	StatusCode    int
	Attempts      int
	Outcome       Outcome
	FailureReason string
	TraceID       string
	Time          time.Time
}

// OutcomeOf follows WebSub, where only a 2xx response is a success.
func OutcomeOf(statusCode int) Outcome {
	if statusCode >= 200 && statusCode < 300 {
		return OutcomeSuccess
	}
	return OutcomeFailed
}

// TraceID returns the current trace's ID, or "" when tracing is off.
func TraceID(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.TraceID().IsValid() {
		return ""
	}
	return sc.TraceID().String()
}
