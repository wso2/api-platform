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
	"compress/gzip"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	moesifapi "github.com/moesif/moesifapi-go"
	"github.com/moesif/moesifapi-go/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeSampleMoesifEvent(uri string) *models.EventModel {
	now := time.Now().UTC()
	ver := "v1.0"
	ip := "10.0.0.1"
	uid := "anonymous"
	return &models.EventModel{
		Request: models.EventRequestModel{
			Time:       &now,
			Uri:        uri,
			Verb:       "GET",
			ApiVersion: &ver,
			IpAddress:  &ip,
			Headers:    map[string]interface{}{},
		},
		Response: models.EventResponseModel{
			Time:    &now,
			Status:  200,
			Headers: map[string]interface{}{},
		},
		UserId: &uid,
		Metadata: map[string]interface{}{
			"correlationId": "corr-1",
			"apiName":       "perf-api",
			"apiVersion":    "v1.0",
			"apiType":       "RestApi",
		},
	}
}

func TestMoesifBatchClient_RequestFormatAndGzipPayload(t *testing.T) {
	var (
		gotMethod  string
		gotPath    string
		gotCT      string
		gotCE      string
		gotAppID   string
		gotEvents  []map[string]interface{}
		requestCnt atomic.Int64
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCnt.Add(1)
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotCT = r.Header.Get("Content-Type")
		gotCE = r.Header.Get("Content-Encoding")
		gotAppID = r.Header.Get("X-Moesif-Application-Id")

		gr, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer gr.Close()
		raw, err := io.ReadAll(gr)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal(raw, &gotEvents); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := newMoesifBatchClient("test-app-key", srv.URL+"/", 16, 10, 60)
	defer c.Close()

	require.NoError(t, c.QueueEvents([]*models.EventModel{
		makeSampleMoesifEvent("/one"),
		makeSampleMoesifEvent("/two"),
	}))
	c.Flush()

	assert.Equal(t, int64(1), requestCnt.Load())
	assert.Equal(t, http.MethodPost, gotMethod)
	assert.Equal(t, "/v1/events/batch", gotPath)
	assert.Equal(t, "application/json; charset=utf-8", gotCT)
	assert.Equal(t, "gzip", gotCE)
	assert.Equal(t, "test-app-key", gotAppID)
	require.Len(t, gotEvents, 2)
	assert.Equal(t, "/one", gotEvents[0]["request"].(map[string]interface{})["uri"])
	assert.Equal(t, "/two", gotEvents[1]["request"].(map[string]interface{})["uri"])
}

func TestMoesifBatchClient_KeepAliveConnectionReuse(t *testing.T) {
	var (
		mu       sync.Mutex
		connSet  = map[string]struct{}{}
		requests atomic.Int64
	)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		requests.Add(1)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"status":"accepted","count":1}`))
	}))
	srv.Config.ConnState = func(conn net.Conn, state http.ConnState) {
		if state == http.StateActive {
			mu.Lock()
			connSet[conn.RemoteAddr().String()] = struct{}{}
			mu.Unlock()
		}
	}
	srv.Start()
	defer srv.Close()

	c := newMoesifBatchClient("app", srv.URL, 16, 2, 60)
	defer c.Close()

	for i := 0; i < 10; i++ {
		require.NoError(t, c.QueueEvents([]*models.EventModel{
			makeSampleMoesifEvent("/a"),
			makeSampleMoesifEvent("/b"),
		}))
		c.Flush()
	}

	assert.Equal(t, int64(10), requests.Load())
	mu.Lock()
	uniqueConns := len(connSet)
	mu.Unlock()
	assert.Equal(t, 1, uniqueConns, "all sequential batches should reuse one keep-alive TCP connection")
}

func TestMoesifBatchClient_QueueFullError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	c := newMoesifBatchClient("app", srv.URL, 1, 1, 60)
	defer c.Close()

	// Fill channel faster than worker can drain it while sending.
	var sawErr bool
	for i := 0; i < 50; i++ {
		if err := c.QueueEvents([]*models.EventModel{makeSampleMoesifEvent("/x")}); err != nil {
			sawErr = true
			break
		}
	}
	assert.True(t, sawErr, "expected queue-full error when queue capacity is 1")
}

func TestMoesifBatchClient_ConcurrentQueueAndFlush(t *testing.T) {
	var total atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gr, err := gzip.NewReader(r.Body)
		if err == nil {
			var batch []json.RawMessage
			if json.NewDecoder(gr).Decode(&batch) == nil {
				total.Add(int64(len(batch)))
			}
			_ = gr.Close()
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	c := newMoesifBatchClient("app", srv.URL, 256, 8, 60)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				_ = c.QueueEvents([]*models.EventModel{makeSampleMoesifEvent("/c")})
			}
		}()
	}
	wg.Wait()
	c.Flush()
	c.Close()
	assert.Equal(t, int64(160), total.Load())
}

func TestMoesifBatchClient_OutageBoundsGoroutinesAndDropsOverflow(t *testing.T) {
	release := make(chan struct{})
	var inFlight atomic.Int64
	var maxInFlight atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		<-release
		inFlight.Add(-1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	baseGoroutines := runtime.NumGoroutine()
	c := newMoesifBatchClient("app", srv.URL, 8, 1, 60)

	// Queue far more batches than workers (4) + sendCh (16) + queue (8).
	var queueFullErrs int
	for i := 0; i < 80; i++ {
		if err := c.QueueEvents([]*models.EventModel{makeSampleMoesifEvent("/outage")}); err != nil {
			queueFullErrs++
		}
		time.Sleep(1 * time.Millisecond)
	}

	assert.Greater(t, queueFullErrs+int(c.droppedBatches.Load()), 0, "outage must apply bounded backpressure or drop overflow")
	assert.LessOrEqual(t, maxInFlight.Load(), int64(defaultMoesifMaxConcurrency))
	// With 80 queued batches, pre-fix code spawned 80+ waiting goroutines; fixed
	// code holds at most 4 workers + HTTP transport/server loops (<= 20).
	assert.LessOrEqual(t, runtime.NumGoroutine()-baseGoroutines, defaultMoesifMaxConcurrency*4+4, "goroutines must remain bounded during outage")

	close(release)
	c.Close()
}

func TestMoesifBatchClient_LowTrafficTimerDoesNotStarve(t *testing.T) {
	var total atomic.Int64
	flushedAt := make(chan time.Time, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gr, err := gzip.NewReader(r.Body)
		if err == nil {
			var batch []json.RawMessage
			if json.NewDecoder(gr).Decode(&batch) == nil {
				total.Add(int64(len(batch)))
			}
			_ = gr.Close()
		}
		select {
		case flushedAt <- time.Now():
		default:
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	// Use 1s timer interval and trickle 1 event every 250ms (well under batchSize=100).
	c := newMoesifBatchClient("app", srv.URL, 64, 100, 1)
	defer c.Close()

	start := time.Now()
	doneStop := make(chan struct{})
	go func() {
		defer close(doneStop)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for i := 0; i < 8; i++ {
			_ = c.QueueEvents([]*models.EventModel{makeSampleMoesifEvent("/trickle")})
			<-ticker.C
		}
	}()

	select {
	case ts := <-flushedAt:
		elapsed := ts.Sub(start)
		assert.Less(t, elapsed, 1700*time.Millisecond, "low-traffic trickle must flush on initial timer without starvation")
		assert.Greater(t, total.Load(), int64(0))
	case <-time.After(2500 * time.Millisecond):
		t.Fatal("timed out waiting for low-traffic flush; timer starved on incoming events")
	}
	<-doneStop
}

func TestMoesifBatchClient_CloseExitsGoroutines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	c := newMoesifBatchClient("app", srv.URL, 16, 4, 60)
	require.NoError(t, c.QueueEvents([]*models.EventModel{makeSampleMoesifEvent("/exit")}))
	c.Close()

	// Verify no moesifBatchClient.start or .worker goroutines remain after Close().
	buf := make([]byte, 256*1024)
	deadline := time.Now().Add(2 * time.Second)
	for {
		n := runtime.Stack(buf, true)
		stack := string(buf[:n])
		if !strings.Contains(stack, "moesifBatchClient).start") && !strings.Contains(stack, "moesifBatchClient).worker") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("moesifBatchClient goroutines still running after Close():\n%s", stack)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func BenchmarkMoesifBatchClient_SendBatch(b *testing.B) {
	var lastWireBytes atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		lastWireBytes.Store(n)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	batch := make([]*models.EventModel, 100)
	for i := range batch {
		batch[i] = makeSampleMoesifEvent("/perf-test/1.0.0/chat/completions/headers")
	}

	b.Run("pooled_BestSpeed", func(b *testing.B) {
		origNew := moesifGzipPool.New
		moesifGzipPool.New = func() any { w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed); return w }
		defer func() { moesifGzipPool.New = origNew }()
		c := newMoesifBatchClient("app", srv.URL, 16, 100, 60)
		defer c.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			c.sendBatch(batch)
		}
		b.ReportMetric(float64(lastWireBytes.Load()), "wire_B/batch")
	})

	b.Run("pooled_DefaultCompression", func(b *testing.B) {
		origNew := moesifGzipPool.New
		moesifGzipPool.New = func() any { w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression); return w }
		defer func() { moesifGzipPool.New = origNew }()
		c := newMoesifBatchClient("app", srv.URL, 16, 100, 60)
		defer c.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			c.sendBatch(batch)
		}
		b.ReportMetric(float64(lastWireBytes.Load()), "wire_B/batch")
	})

	b.Run("moesifapi_sdk", func(b *testing.B) {
		endpoint := srv.URL
		api := moesifapi.NewAPI("app", &endpoint, 16, 100, 60)
		defer api.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := json.Marshal(&batch)
			if err != nil {
				b.Fatal(err)
			}
			api.(*moesifapi.Client).SendDataToMoesif(raw, "/v1/events/batch")
		}
		b.ReportMetric(float64(lastWireBytes.Load()), "wire_B/batch")
	})
}
