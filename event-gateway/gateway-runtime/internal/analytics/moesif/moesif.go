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

// Package moesif publishes analytics events to Moesif through moesifapi-go,
// as the API gateway's policy engine does, so both send the same metadata keys.
package moesif

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	moesifapi "github.com/moesif/moesifapi-go"
	"github.com/moesif/moesifapi-go/models"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/analytics"
)

const (
	anonymousUser     = "anonymous"
	directionOutgoing = "Outgoing"
)

// Config holds the Moesif client settings.
type Config struct {
	ApplicationID          string
	BaseURL                string
	PublishIntervalSeconds int
	EventQueueSize         int
	BatchSize              int
	TimerWakeupSeconds     int
}

// client is the part of moesifapi.API the publisher uses, so tests can fake it.
type client interface {
	QueueEvents([]*models.EventModel) error
	Flush()
}

// Publisher collects events and hands them to the Moesif client, which sends
// them in batches. It hands them over once a batch is full or a publish
// interval has passed.
type Publisher struct {
	client    client
	batchSize int
	mu        sync.Mutex
	pending   []*models.EventModel
	closed    bool
	stop      chan struct{}
	dropped   atomic.Int64
	closeOnce sync.Once
	closeErr  error
}

var _ analytics.Publisher = (*Publisher)(nil)
var _ analytics.Closer = (*Publisher)(nil)

// New validates cfg and starts the Moesif client.
func New(cfg Config) (*Publisher, error) {
	if strings.TrimSpace(cfg.ApplicationID) == "" {
		return nil, errors.New("moesif application ID is required")
	}
	for _, field := range []struct {
		name  string
		value int
	}{
		{"publish interval seconds", cfg.PublishIntervalSeconds},
		{"event queue size", cfg.EventQueueSize},
		{"batch size", cfg.BatchSize},
		{"timer wakeup seconds", cfg.TimerWakeupSeconds},
	} {
		if field.value < 1 {
			return nil, fmt.Errorf("moesif %s must be at least 1, got %d", field.name, field.value)
		}
	}
	if cfg.TimerWakeupSeconds >= cfg.PublishIntervalSeconds {
		return nil, fmt.Errorf("moesif timer wakeup seconds (%d) must be less than the publish interval (%d)", cfg.TimerWakeupSeconds, cfg.PublishIntervalSeconds)
	}
	var endpoint *string
	if cfg.BaseURL != "" {
		endpoint = &cfg.BaseURL
	}
	api := moesifapi.NewAPI(cfg.ApplicationID, endpoint, cfg.EventQueueSize, cfg.BatchSize, cfg.TimerWakeupSeconds)
	return newPublisher(api, cfg.BatchSize, time.Duration(cfg.PublishIntervalSeconds)*time.Second), nil
}

func newPublisher(c client, batchSize int, interval time.Duration) *Publisher {
	p := &Publisher{client: c, batchSize: batchSize, stop: make(chan struct{})}
	go p.tick(interval)
	return p
}

// tick hands over a part batch every interval. The client restarts its own
// timer on every event, so under steady traffic it would hold them until a batch fills.
func (p *Publisher) tick(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-ticker.C:
			p.mu.Lock()
			p.handOff()
			p.mu.Unlock()
		}
	}
}

// Publish adds ev to the events waiting to be handed over, and hands them
// over at once when they fill a batch.
func (p *Publisher) Publish(ev analytics.Event) {
	model := toEventModel(ev)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		p.drop(1)
		return
	}
	p.pending = append(p.pending, model)
	if len(p.pending) >= p.batchSize {
		p.handOff()
	}
}

// handOff gives the waiting events to the client, which never blocks
func (p *Publisher) handOff() {
	if len(p.pending) == 0 {
		return
	}
	if err := p.client.QueueEvents(p.pending); err != nil {
		p.drop(len(p.pending))
	}
	p.pending = nil
}

func (p *Publisher) drop(n int) {
	if p.dropped.Add(int64(n)) == int64(n) {
		slog.Warn("Dropping analytics events; the total is reported on shutdown")
	}
}

// Dropped reports how many events were dropped, because the client queue was
// full or the publisher had closed.
func (p *Publisher) Dropped() int64 {
	return p.dropped.Load()
}

// Close hands over the waiting events and asks the client to send what it
// holds, waiting at most until ctx ends. The client sends that last batch in
// the background, so it may still be in flight when Close returns.
func (p *Publisher) Close(ctx context.Context) error {
	p.closeOnce.Do(func() {
		close(p.stop)
		p.mu.Lock()
		p.closed = true
		p.handOff()
		p.mu.Unlock()

		flushed := make(chan struct{})
		go func() {
			p.client.Flush()
			close(flushed)
		}()
		select {
		case <-flushed:
		case <-ctx.Done():
			p.closeErr = fmt.Errorf("moesif flush did not finish before shutdown: %w", ctx.Err())
		}
		if n := p.Dropped(); n > 0 {
			slog.Warn("Analytics events were dropped", "count", n)
		}
	})
	return p.closeErr
}

func toEventModel(ev analytics.Event) *models.EventModel {
	verb, uri := requestLine(ev)
	at := ev.Time
	userID := anonymousUser
	model := &models.EventModel{
		Request: models.EventRequestModel{
			Time:       &at,
			Uri:        uri,
			Verb:       verb,
			Headers:    map[string]interface{}{},
			ApiVersion: &ev.API.Version,
		},
		Response: models.EventResponseModel{
			Time:    &at,
			Status:  ev.StatusCode,
			Headers: map[string]interface{}{},
		},
		UserId:   &userID,
		Metadata: metadata(ev),
	}
	if ev.Kind == analytics.KindDelivery {
		direction := directionOutgoing
		model.Direction = &direction
	}
	return model
}

// requestLine names the HTTP request each kind stands for.
func requestLine(ev analytics.Event) (string, string) {
	switch ev.Kind {
	case analytics.KindSubscribe, analytics.KindUnsubscribe, analytics.KindMessageReceived:
		return http.MethodPost, ev.Path
	case analytics.KindDelivery:
		return http.MethodPost, ev.CallbackURL
	default:
		return http.MethodGet, ev.Path
	}
}

func metadata(ev analytics.Event) map[string]interface{} {
	md := map[string]interface{}{
		"apiId":      ev.API.ID,
		"apiName":    ev.API.Name,
		"apiVersion": ev.API.Version,
		"apiContext": ev.API.Context,
		"apiType":    ev.API.Type,
		"eventType":  string(ev.Kind),
	}
	for key, value := range map[string]string{
		"topic":         ev.Topic,
		"channel":       ev.Channel,
		"callbackUrl":   ev.CallbackURL,
		"outcome":       string(ev.Outcome),
		"failureReason": ev.FailureReason,
		"traceId":       ev.TraceID,
	} {
		if value != "" {
			md[key] = value
		}
	}
	if ev.LeaseSeconds > 0 {
		md["leaseSeconds"] = ev.LeaseSeconds
	}
	if ev.Attempts > 0 {
		md["attempts"] = ev.Attempts
	}
	return md
}
