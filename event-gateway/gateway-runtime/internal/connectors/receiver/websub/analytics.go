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

package websub

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/analytics"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/tracing"
)

func analyticsAPI(ch connectors.ChannelInfo) analytics.API {
	return analytics.API{ID: ch.APIID, Name: ch.Name, Version: ch.Version, Context: ch.Context, Type: tracing.APIType(ch.Mode)}
}

// recordHubRequests records each subscribe and unsubscribe once the hub has
// answered, failures included.
func recordHubRequests(api analytics.API, defaultLease int, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		var kind analytics.Kind
		switch r.FormValue("hub.mode") {
		case "subscribe":
			kind = analytics.KindSubscribe
		case "unsubscribe":
			kind = analytics.KindUnsubscribe
		default:
			return
		}
		ev := requestEvent(r, api, kind, rec.status)
		ev.Topic = r.FormValue("hub.topic")
		ev.CallbackURL = safeCallback(r.FormValue("hub.callback"))
		if kind == analytics.KindSubscribe {
			ev.LeaseSeconds = defaultLease
			if lease, err := strconv.Atoi(r.FormValue("hub.lease_seconds")); err == nil {
				ev.LeaseSeconds = lease
			}
		}
		analytics.Record(ev)
	})
}

// recordReceivedMessages records each message a publisher posts, once the
// webhook receiver has answered.
func recordReceivedMessages(api analytics.API, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		ev := requestEvent(r, api, analytics.KindMessageReceived, rec.status)
		ev.Topic = r.URL.Query().Get("topic")
		analytics.Record(ev)
	})
}

func requestEvent(r *http.Request, api analytics.API, kind analytics.Kind, status int) analytics.Event {
	return analytics.Event{
		Kind:       kind,
		API:        api,
		Path:       r.URL.Path,
		StatusCode: status,
		Outcome:    analytics.OutcomeOf(status),
		TraceID:    analytics.TraceID(r.Context()),
	}
}

// recordDelivery records one message's delivery to one subscriber, after its
// last attempt.
func (d *Deliverer) recordDelivery(ctx context.Context, callbackURL, topic string, status, attempts int, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if channel := d.topicChannels[topic]; channel != "" {
		topic = channel
	}
	ev := analytics.Event{
		Kind:        analytics.KindDelivery,
		API:         d.api,
		Topic:       topic,
		CallbackURL: safeCallback(callbackURL),
		StatusCode:  status,
		Attempts:    attempts,
		Outcome:     analytics.OutcomeSuccess,
		TraceID:     analytics.TraceID(ctx),
	}
	if err != nil {
		ev.Outcome = analytics.OutcomeFailed
		ev.FailureReason = deliveryFailureReason(status, err)
	}
	analytics.Record(ev)
}

func deliveryFailureReason(status int, err error) string {
	if status > 0 {
		return fmt.Sprintf("subscriber returned %d", status)
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return "timeout"
	}
	return "connection failed"
}
