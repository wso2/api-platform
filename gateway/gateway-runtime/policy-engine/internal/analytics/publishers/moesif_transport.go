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
 */

package publishers

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/moesif/moesifapi-go"
	"github.com/moesif/moesifapi-go/models"
)

const (
	defaultMoesifBaseURL        = "https://api.moesif.net"
	defaultMoesifQueueSize      = 10000
	defaultMoesifBatchSize      = 100
	defaultMoesifTimerWakeupSec = 3
	defaultMoesifHTTPTimeout    = 10 * time.Second
	defaultMoesifMaxConcurrency = 4
	defaultMoesifSendQueueCap   = defaultMoesifMaxConcurrency * 4
	maxPooledMoesifBufCap       = 2 * 1024 * 1024 // 2 MiB
	maxMoesifResponseDrainBytes = 4096
	moesifUserAgent             = "moesifapi-go/1.2.1"
)

var (
	moesifBufPool = sync.Pool{
		New: func() any {
			return new(bytes.Buffer)
		},
	}
	moesifGzipPool = sync.Pool{
		New: func() any {
			w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
			return w
		},
	}
)

// moesifBatchClient replaces moesifapi-go's unpooled gzip/HTTP batch sender while
// preserving the moesifapi.API interface contract. It avoids mutating global
// moesifapi.Config, pools gzip.Writer and bytes.Buffer instances, drains HTTP
// response bodies for keep-alive reuse, and bounds concurrent HTTP flushes.
type moesifBatchClient struct {
	appID      string
	batchURL   string
	batchSize  int
	interval   time.Duration
	httpClient *http.Client

	ch             chan []*models.EventModel
	flushCh        chan chan struct{}
	sendCh         chan []*models.EventModel
	spaceCh        chan struct{}
	droppedBatches atomic.Int64
	inflightWG     sync.WaitGroup
	workerWG       sync.WaitGroup
	ctx            context.Context
	cancel         context.CancelFunc
	closeOnce      sync.Once
	done           chan struct{}
}

func newMoesifBatchClient(appID, baseURL string, eventQueueSize, batchSize, timerWakeupSeconds int) *moesifBatchClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultMoesifBaseURL
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if eventQueueSize <= 0 {
		eventQueueSize = defaultMoesifQueueSize
	}
	if batchSize <= 0 {
		batchSize = defaultMoesifBatchSize
	}
	if timerWakeupSeconds <= 0 {
		timerWakeupSeconds = defaultMoesifTimerWakeupSec
	}

	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	}

	ctx, cancel := context.WithCancel(context.Background())
	c := &moesifBatchClient{
		appID:      appID,
		batchURL:   baseURL + "/v1/events/batch",
		batchSize:  batchSize,
		interval:   time.Duration(timerWakeupSeconds) * time.Second,
		httpClient: &http.Client{Timeout: defaultMoesifHTTPTimeout, Transport: transport},
		ch:         make(chan []*models.EventModel, eventQueueSize),
		flushCh:    make(chan chan struct{}),
		sendCh:     make(chan []*models.EventModel, defaultMoesifSendQueueCap),
		spaceCh:    make(chan struct{}, 1),
		ctx:        ctx,
		cancel:     cancel,
		done:       make(chan struct{}),
	}
	for i := 0; i < defaultMoesifMaxConcurrency; i++ {
		c.workerWG.Add(1)
		go c.worker()
	}
	go c.start()
	return c
}

func (c *moesifBatchClient) worker() {
	defer c.workerWG.Done()
	for batch := range c.sendCh {
		select {
		case c.spaceCh <- struct{}{}:
		default:
		}
		c.sendBatch(batch)
		c.inflightWG.Done()
	}
}

func (c *moesifBatchClient) start() {
	defer close(c.done)
	timer := time.NewTimer(c.interval)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	defer timer.Stop()
	timerActive := false

	buffer := make([]*models.EventModel, 0, c.batchSize)
	dispatch := func(waitForSpace bool) {
		if len(buffer) == 0 {
			return
		}
		batch := make([]*models.EventModel, len(buffer))
		copy(batch, buffer)
		clear(buffer)
		buffer = buffer[:0]
		c.dispatchBatch(batch, waitForSpace)
	}
	armTimer := func() {
		if !timerActive {
			timer.Reset(c.interval)
			timerActive = true
		}
	}
	disarmTimer := func() {
		if !timerActive {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timerActive = false
	}

	for {
		// Pause draining c.ch when sendCh is full so healthy micro-bursts wait
		// for workers instead of prematurely dropping batches, while true
		// outages propagate backpressure to QueueEvents with bounded memory.
		var recvCh chan []*models.EventModel
		if len(c.sendCh) < cap(c.sendCh) {
			recvCh = c.ch
		}
		select {
		case <-c.ctx.Done():
			disarmTimer()
			dispatch(false)
			return
		case <-c.spaceCh:
			// Worker freed a sendCh slot; loop re-evaluates recvCh.
		case <-timer.C:
			timerActive = false
			dispatch(false)
		case events := <-recvCh:
			for _, ev := range events {
				buffer = append(buffer, ev)
				if len(buffer) >= c.batchSize {
					dispatch(false)
				}
			}
			if len(buffer) > 0 {
				armTimer()
			} else {
				disarmTimer()
			}
		case ack := <-c.flushCh:
			// Drain any batches already queued in c.ch before signaling completion.
		drain:
			for {
				select {
				case events := <-c.ch:
					for _, ev := range events {
						buffer = append(buffer, ev)
						if len(buffer) >= c.batchSize {
							dispatch(true)
						}
					}
				default:
					break drain
				}
			}
			disarmTimer()
			dispatch(true)
			c.inflightWG.Wait()
			close(ack)
		}
	}
}

func (c *moesifBatchClient) dispatchBatch(batch []*models.EventModel, waitForSpace bool) {
	c.inflightWG.Add(1)
	if waitForSpace {
		timer := time.NewTimer(defaultMoesifHTTPTimeout)
		defer timer.Stop()
		select {
		case c.sendCh <- batch:
			return
		case <-timer.C:
		case <-c.ctx.Done():
		}
	} else {
		select {
		case c.sendCh <- batch:
			return
		default:
		}
	}
	c.inflightWG.Done()
	dropped := c.droppedBatches.Add(1)
	slog.Error("Moesif batch send queue is full; dropping batch",
		"count", len(batch), "droppedBatches", dropped)
}

func (c *moesifBatchClient) sendBatch(batch []*models.EventModel) {
	buf := moesifBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= maxPooledMoesifBufCap {
			buf.Reset()
			moesifBufPool.Put(buf)
		}
	}()

	gz := moesifGzipPool.Get().(*gzip.Writer)
	gz.Reset(buf)
	encErr := json.NewEncoder(gz).Encode(batch)
	closeErr := gz.Close()
	gz.Reset(io.Discard)
	moesifGzipPool.Put(gz)
	if encErr != nil {
		slog.Error("Failed to encode Moesif event batch", "error", encErr, "count", len(batch))
		return
	}
	if closeErr != nil {
		slog.Error("Failed to finalize gzip Moesif event batch", "error", closeErr, "count", len(batch))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultMoesifHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.batchURL, bytes.NewReader(buf.Bytes()))
	if err != nil {
		slog.Error("Failed to create Moesif HTTP request", "error", err)
		return
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("X-Moesif-Application-Id", c.appID)
	req.Header.Set("User-Agent", moesifUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		slog.Error("Moesif API request error", "path", "/v1/events/batch", "error", err)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxMoesifResponseDrainBytes))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		slog.Error("Moesif API returned non-2xx status", "status", resp.StatusCode, "count", len(batch))
	}
}

func (c *moesifBatchClient) QueueEvent(e *models.EventModel) error {
	return c.QueueEvents([]*models.EventModel{e})
}

func (c *moesifBatchClient) QueueEvents(e []*models.EventModel) error {
	if len(e) == 0 {
		return nil
	}
	select {
	case c.ch <- e:
		return nil
	default:
		return fmt.Errorf("Unable to send event, queue is full.  Use a larger queue size or create more workers.")
	}
}

func (c *moesifBatchClient) Flush() {
	ack := make(chan struct{})
	select {
	case c.flushCh <- ack:
		<-ack
	case <-c.done:
		c.inflightWG.Wait()
	}
}

func (c *moesifBatchClient) Close() {
	c.closeOnce.Do(func() {
		c.Flush()
		c.cancel()
		<-c.done
		close(c.sendCh)
		c.workerWG.Wait()
		if c.httpClient != nil {
			c.httpClient.CloseIdleConnections()
		}
	})
}

func (c *moesifBatchClient) QueueUser(*models.UserModel) error                    { return nil }
func (c *moesifBatchClient) QueueUsers([]*models.UserModel) error                 { return nil }
func (c *moesifBatchClient) QueueCompany(*models.CompanyModel) error              { return nil }
func (c *moesifBatchClient) QueueCompanies([]*models.CompanyModel) error          { return nil }
func (c *moesifBatchClient) QueueSubscription(*models.SubscriptionModel) error    { return nil }
func (c *moesifBatchClient) QueueSubscriptions([]*models.SubscriptionModel) error { return nil }
func (c *moesifBatchClient) CreateEvent(*models.EventModel) (http.Header, error)  { return nil, nil }
func (c *moesifBatchClient) CreateEventsBatch([]*models.EventModel) (http.Header, error) {
	return nil, nil
}
func (c *moesifBatchClient) CreateEventSync(*models.EventModel) (int, http.Header, error) {
	return 0, nil, nil
}
func (c *moesifBatchClient) UpdateUser(*models.UserModel) error                         { return nil }
func (c *moesifBatchClient) UpdateUsersBatch([]*models.UserModel) error                 { return nil }
func (c *moesifBatchClient) GetAppConfig() (*http.Response, error)                      { return nil, nil }
func (c *moesifBatchClient) UpdateCompany(*models.CompanyModel) error                   { return nil }
func (c *moesifBatchClient) UpdateCompaniesBatch([]*models.CompanyModel) error          { return nil }
func (c *moesifBatchClient) UpdateSubscription(*models.SubscriptionModel) error         { return nil }
func (c *moesifBatchClient) UpdateSubscriptionsBatch([]*models.SubscriptionModel) error { return nil }
func (c *moesifBatchClient) GetGovernanceRules() (moesifapi.GovernanceRulesResponse, error) {
	return moesifapi.GovernanceRulesResponse{}, nil
}
func (c *moesifBatchClient) SetEventsHeaderCallback(string, func(string)) {}
