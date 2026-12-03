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

// Package counterproto is the wire contract of the shared counter service between a
// policy engine and its gateway-controller (sdk/core/counters).
//
// It lives in gateway/common because both sides must agree on it and neither can
// import the other. The messages travel over a gRPC bidirectional stream on the
// controller's policy server, encoded as JSON by Codec, so the contract needs no
// generated code.
//
// Every interval the engine syncs the counters it uses, in as many SyncRequests as they
// need, one after another: each names counters by their key text, with the amount added
// to each since the last counted request (0 only reads). The controller counts a
// request's ID once and answers with a SyncResponse carrying the totals, which include
// every gateway's adds.
package counterproto

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// ServiceName is the gRPC service name.
	ServiceName = "wso2.apip.counters.v1.Counters"
	// SyncMethod is the bidirectional stream method.
	SyncMethod = "Sync"
	// FullSyncMethod is the method path a client opens.
	FullSyncMethod = "/" + ServiceName + "/" + SyncMethod
	// CodecName is the gRPC content subtype of Codec.
	CodecName = "counterproto-json"
)

// Key names one counter: sdk/core/counters.Key.
type Key struct {
	Namespace string
	ID        string
	// Window is the start of the counter's period, Unix seconds; 0 for none.
	Window int64
}

// WindowTime returns the window as a time.
func (k Key) WindowTime() time.Time {
	if k.Window == 0 {
		return time.Time{}
	}
	return time.Unix(k.Window, 0).UTC()
}

// KeyFor builds a key.
func KeyFor(namespace, id string, window time.Time) Key {
	k := Key{Namespace: namespace, ID: id}
	if !window.IsZero() {
		k.Window = window.Unix()
	}
	return k
}

var (
	namespaceEscaper   = strings.NewReplacer("%", "%25", ":", "%3A")
	namespaceUnescaper = strings.NewReplacer("%25", "%", "%3A", ":")
)

const secondsPerDay = 24 * 60 * 60

// Text writes the key as it names the counter in a message and, after the key prefix, in
// Redis: "<namespace>:<id>:<window start>". The window start is its UTC date when it
// starts at midnight, as every budget and cost period does, else Unix seconds (0 for no
// window). The ID is written as it is: it may hold ":".
func (k Key) Text() string {
	window := strconv.FormatInt(k.Window, 10)
	if k.Window != 0 && k.Window%secondsPerDay == 0 {
		window = time.Unix(k.Window, 0).UTC().Format(time.DateOnly)
	}
	return TextPrefix(k.Namespace, k.ID) + ":" + window
}

// TextPrefix is how the Text of every key of namespace whose ID starts with idPrefix begins.
func TextPrefix(namespace, idPrefix string) string {
	return namespaceEscaper.Replace(namespace) + ":" + idPrefix
}

// ParseKey reads a key's Text back.
func ParseKey(text string) (Key, bool) {
	namespace, rest, found := strings.Cut(text, ":")
	end := strings.LastIndex(rest, ":")
	if !found || namespace == "" || end < 0 {
		return Key{}, false
	}
	k := Key{Namespace: namespaceUnescaper.Replace(namespace), ID: rest[:end]}
	window := rest[end+1:]
	if day, err := time.Parse(time.DateOnly, window); err == nil {
		k.Window = day.Unix()
		return k, true
	}
	seconds, err := strconv.ParseInt(window, 10, 64)
	if err != nil {
		return Key{}, false
	}
	k.Window = seconds
	return k, true
}

// Add is an amount added to one counter.
type Add struct {
	Key   Key
	Delta float64
}

// Total is the shared total of one counter.
type Total struct {
	Key   Key
	Total float64
}

// SyncRequest goes from the policy engine to its controller.
type SyncRequest struct {
	// ID is "<engine id>/<number>"; the engine id is new at each start. A request sent
	// again keeps its ID, and the adds of an ID are counted once.
	ID string `json:"id"`
	// Counters are the counters to add to and read, by Key.Text.
	Counters map[string]Counter `json:"counters"`
}

// Counter is what a request says about one counter.
type Counter struct {
	// Add is what is new since the last counted request; 0 only reads.
	Add float64 `json:"add"`
	// InRedis is the total the engine last read from Redis; sent for budget counters
	// while it cannot reach Redis.
	InRedis *float64 `json:"inRedis,omitempty"`
}

// Parts splits a request into what a store is asked: the amounts to add, and the counters
// to read back, those readBack allows. unreadable lists the keys that are not key texts.
func (r *SyncRequest) Parts(readBack func(Key) bool) (adds []Add, keys []Key, unreadable []string) {
	for text, counter := range r.Counters {
		key, ok := ParseKey(text)
		if !ok {
			unreadable = append(unreadable, text)
			continue
		}
		if counter.Add != 0 {
			adds = append(adds, Add{Key: key, Delta: counter.Add})
		}
		if readBack(key) {
			keys = append(keys, key)
		}
	}
	return adds, keys, unreadable
}

// InRedis lists the totals the engine last read from Redis, sent while it cannot reach it.
func (r *SyncRequest) InRedis() []Total {
	var totals []Total
	for text, counter := range r.Counters {
		if key, ok := ParseKey(text); ok && counter.InRedis != nil {
			totals = append(totals, Total{Key: key, Total: *counter.InRedis})
		}
	}
	return totals
}

// SplitID splits a request ID into the engine's and the request's number, as a store marks
// the reports it has applied.
func SplitID(id string) (source, number string) {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		return id[:i], id[i+1:]
	}
	return id, ""
}

// Counted answers the request id: its adds are counted, and these are the totals.
func Counted(id string, totals []Total) *SyncResponse {
	resp := &SyncResponse{ID: id, OK: true, Totals: make(map[string]float64, len(totals))}
	for _, t := range totals {
		resp.Totals[t.Key.Text()] = t.Total
	}
	return resp
}

// SyncResponse goes from the controller to the policy engine.
type SyncResponse struct {
	// ID is the request answered.
	ID string `json:"id"`
	// OK reports that the request's adds, if any, are counted. False when the store
	// failed; the engine then sends the request again.
	OK bool `json:"ok"`
	// Totals are the current totals of the request's counters, by Key.Text; AI cost
	// counters are not read back.
	Totals map[string]float64 `json:"totals,omitempty"`
}

// Codec encodes the messages as JSON. It satisfies gRPC's encoding.Codec.
type Codec struct{}

// Marshal encodes v.
func (Codec) Marshal(v any) ([]byte, error) {
	switch v.(type) {
	case *SyncRequest, *SyncResponse:
		return json.Marshal(v)
	default:
		return nil, fmt.Errorf("counterproto: cannot encode %T", v)
	}
}

// Unmarshal decodes data into v.
func (Codec) Unmarshal(data []byte, v any) error {
	switch v.(type) {
	case *SyncRequest, *SyncResponse:
		return json.Unmarshal(data, v)
	default:
		return fmt.Errorf("counterproto: cannot decode into %T", v)
	}
}

// Name returns CodecName.
func (Codec) Name() string { return CodecName }
