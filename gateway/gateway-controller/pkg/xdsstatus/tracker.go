/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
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

// Package xdsstatus records, for every gateway replica connected to this controller,
// which configuration it was sent and which it accepted, so a replica that keeps
// serving old configuration can be named.
//
// A replica is behind when it has been sent an update it has not accepted. That is
// enough: the xDS server sends a stream nothing newer for a resource type until the
// last response is answered. Versions are not compared with the newest one in the
// cache, because a linear cache can raise its version without sending anything.
package xdsstatus

import (
	"context"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discovery "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"google.golang.org/grpc/peer"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
)

// Server names the xDS server a stream belongs to. Stream IDs are unique only within one.
// The values are the "server" label of the xDS metrics.
type Server string

const (
	// ServerMain serves the Router (Envoy).
	ServerMain Server = "main"
	// ServerPolicy serves the policy engine and the event gateway.
	ServerPolicy Server = "policy"
)

// Component is the process of a gateway replica that holds the connection.
type Component string

const (
	ComponentRouter       Component = "router"
	ComponentPolicyEngine Component = "policy-engine"
	ComponentEventGateway Component = "event-gateway"
)

const (
	// ReplicaNameMetadataKey is the node metadata field a gateway replica sends its name
	// in. The node ID can't carry it: every Router shares one ID, which is the key its
	// configuration is stored under.
	ReplicaNameMetadataKey = "replica_name"

	// eventGatewayCluster is the node cluster the event gateway runtime identifies with.
	eventGatewayCluster = "event-gateway"

	// behindThreshold is how long an update may stay unanswered before the replica counts
	// as behind instead of updating.
	behindThreshold = 30 * time.Second

	// disconnectedRetention and maxDisconnected bound how long, and how many, closed
	// streams stay in the status. A replica that lost its connection keeps serving the
	// configuration it has, so it must not vanish from the status at once.
	disconnectedRetention = 15 * time.Minute
	maxDisconnected       = 100

	// maxErrorLength bounds the rejection text kept from a replica.
	maxErrorLength = 512
)

// replicaNamePattern is what a replica may call itself. Pod names and hostnames fit.
var replicaNamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,251}[A-Za-z0-9])?$`)

type streamKey struct {
	server Server
	id     int64
}

// stream is one xDS stream. It outlives its connection for disconnectedRetention.
type stream struct {
	key         streamKey
	address     string
	name        string // empty until the first request identifies the replica
	sentName    bool   // name is the one the replica sent, not its address
	tookOver    bool   // a closed stream was dropped for this one; see dropReplacedLocked
	component   Component
	connectedAt time.Time
	closedAt    time.Time // zero while connected
	resources   map[string]*resource
}

func (s *stream) closed() bool { return !s.closedAt.IsZero() }

// resource is the state of one resource type on one stream.
type resource struct {
	sentVersion string
	sentNonce   string
	sentAt      time.Time

	acceptedVersion string
	acceptedAt      time.Time

	rejectedVersion string
	rejectedAt      time.Time
	lastError       string

	// named is set once the replica has asked for resources by name, and unsubscribed
	// when it then asks for none: Envoy no longer uses the type and may leave a
	// response for it unanswered. This holds even when the xDS server skips the request
	// for its stale nonce, so the type is left out of the status either way.
	named        bool
	unsubscribed bool

	outstanding bool // the last response has not been answered
	rejected    bool // an update was rejected and none has been accepted since
	// behindSince is when the replica was sent the oldest update it has not accepted, or
	// when it subscribed again if that was later; zero when in sync.
	behindSince time.Time
	warned      bool // the current behind period has been logged
	timer       *time.Timer
}

func (r *resource) stopTimer() {
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
}

// Tracker records the state of every xDS stream. The xDS servers' callbacks feed it.
// A nil *Tracker is valid and records nothing.
type Tracker struct {
	logger    *slog.Logger
	now       func() time.Time
	threshold time.Duration

	mu      sync.Mutex
	streams map[streamKey]*stream
}

// NewTracker creates an empty tracker.
func NewTracker(logger *slog.Logger) *Tracker {
	return &Tracker{
		logger:    logger,
		now:       time.Now,
		threshold: behindThreshold,
		streams:   make(map[streamKey]*stream),
	}
}

// StreamOpened records a new stream. The replica is not known until its first request.
func (t *Tracker) StreamOpened(ctx context.Context, server Server, id int64) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.streams[streamKey{server, id}] = &stream{
		key:         streamKey{server, id},
		address:     peerHost(ctx),
		connectedAt: t.now(),
		resources:   make(map[string]*resource),
	}
}

// StreamClosed marks the stream disconnected and removes its metrics.
func (t *Tracker) StreamClosed(server Server, id int64) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.streams[streamKey{server, id}]
	if !ok || s.closed() {
		return
	}
	if s.name == "" { // closed before it said who it is
		delete(t.streams, s.key)
		return
	}
	s.closedAt = t.now()
	for typeURL, r := range s.resources {
		r.stopTimer()
		t.updateMetric(s, typeURL)
	}
	t.logger.Info("Gateway replica disconnected", s.logAttrs()...)
	if t.replacedLocked(s) {
		delete(t.streams, s.key)
	}
	t.pruneLocked()
}

// Request records a discovery request: the subscription it makes and, when it answers the
// last response sent for its type, whether that update was accepted or rejected.
func (t *Tracker) Request(server Server, id int64, req *discovery.DiscoveryRequest) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.streams[streamKey{server, id}]
	if !ok || s.closed() {
		return
	}
	if s.name == "" {
		// Envoy sends its node on the first message of a stream only.
		s.identify(req.GetNode())
		t.logger.Info("Gateway replica connected", s.logAttrs()...)
	}

	typeURL := req.GetTypeUrl()
	r, seen := s.resources[typeURL]
	if !seen {
		r = &resource{}
		s.resources[typeURL] = r
		t.dropReplacedLocked(s, typeURL)
	}

	// The version of a request that answers nothing is ignored: after a reconnect it can
	// come from another controller, and each controller numbers its own versions.
	if r.outstanding && req.GetResponseNonce() != "" && req.GetResponseNonce() == r.sentNonce {
		switch {
		case req.GetErrorDetail() != nil:
			t.rejected(s, typeURL, r, req)
		case req.GetVersionInfo() == r.sentVersion:
			t.accepted(s, typeURL, r)
		case server == ServerPolicy:
			// A policy engine or event gateway that predates error details rejects an
			// update by answering with the version it kept. If it kept that version from
			// another controller and the numbers happen to be equal, the rejection can't
			// be told from an accept and is recorded as one.
			t.rejected(s, typeURL, r, req)
		default:
			// Envoy always gives an error when it rejects. Without one it dropped the
			// response, having no use for the type just then, and is asking again: the
			// update stays unanswered.
		}
	}

	wasUnsubscribed := r.unsubscribed
	r.named = r.named || len(req.GetResourceNames()) > 0
	r.unsubscribed = r.named && len(req.GetResourceNames()) == 0
	if r.unsubscribed {
		// outstanding is kept: the update still has to be accepted if the replica
		// subscribes again.
		r.rejected, r.warned = false, false
		r.behindSince = time.Time{}
		r.stopTimer()
	} else if wasUnsubscribed && r.outstanding {
		t.startBehind(s, typeURL, r)
	}
	if !seen || r.unsubscribed != wasUnsubscribed {
		t.updateMetric(s, typeURL)
	}
}

// Response records a discovery response being sent.
func (t *Tracker) Response(server Server, id int64, resp *discovery.DiscoveryResponse) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.streams[streamKey{server, id}]
	if !ok || s.closed() {
		return
	}
	typeURL := resp.GetTypeUrl()
	r, ok := s.resources[typeURL]
	if !ok {
		r = &resource{}
		s.resources[typeURL] = r
	}
	r.sentVersion, r.sentNonce, r.sentAt = resp.GetVersionInfo(), resp.GetNonce(), t.now()
	r.outstanding = true
	if r.unsubscribed || !r.behindSince.IsZero() {
		return // not used, or already behind since an earlier update
	}
	t.startBehind(s, typeURL, r)
	t.updateMetric(s, typeURL)
}

// startBehind starts the period in which an update waits to be accepted.
func (t *Tracker) startBehind(s *stream, typeURL string, r *resource) {
	r.behindSince = t.now()
	r.timer = time.AfterFunc(t.threshold, func() { t.warnIfBehind(s, typeURL, r) })
}

func (t *Tracker) accepted(s *stream, typeURL string, r *resource) {
	metrics.XDSSnapshotAckTotal.WithLabelValues(string(s.key.server), "client", "ack").Inc()
	now := t.now()
	if r.warned {
		t.logger.Info("Gateway replica is up to date again", append(s.logAttrs(),
			slog.String("type_url", typeURL),
			slog.String("version", r.sentVersion),
			slog.Duration("behind_for", now.Sub(r.behindSince)))...)
	}
	r.acceptedVersion, r.acceptedAt = r.sentVersion, now
	r.outstanding, r.rejected, r.warned = false, false, false
	r.behindSince = time.Time{}
	r.stopTimer()
	t.updateMetric(s, typeURL)
}

func (t *Tracker) rejected(s *stream, typeURL string, r *resource, req *discovery.DiscoveryRequest) {
	metrics.XDSSnapshotAckTotal.WithLabelValues(string(s.key.server), "client", "nack").Inc()
	// A rejected snapshot is sent again at once, and rejected again, many times a second.
	// Only the first rejection of a version is news.
	repeated := r.rejected && r.rejectedVersion == r.sentVersion
	r.outstanding, r.rejected = false, true
	r.rejectedVersion, r.rejectedAt = r.sentVersion, t.now()
	r.stopTimer()
	if repeated {
		return
	}
	r.lastError = truncate(req.GetErrorDetail().GetMessage())
	r.warned = true
	t.logger.Warn("Gateway replica rejected a configuration update and keeps its old configuration",
		append(s.logAttrs(),
			slog.String("type_url", typeURL),
			slog.String("rejected_version", r.rejectedVersion),
			slog.String("accepted_version", r.acceptedVersion),
			slog.String("error", r.lastError))...)
}

// warnIfBehind runs behindThreshold after an update was sent.
func (t *Tracker) warnIfBehind(s *stream, typeURL string, r *resource) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// The update may have been answered, and another sent, while this waited for the lock.
	if s.closed() || !r.outstanding || r.unsubscribed || r.warned || t.now().Sub(r.behindSince) < t.threshold {
		return
	}
	r.warned = true
	t.logger.Warn("Gateway replica is behind: it has not answered a configuration update",
		append(s.logAttrs(),
			slog.String("type_url", typeURL),
			slog.String("sent_version", r.sentVersion),
			slog.String("accepted_version", r.acceptedVersion),
			slog.Time("behind_since", r.behindSince))...)
}

// dropReplacedLocked forgets the closed streams that s, on its first request for typeURL,
// takes over from. The event gateway holds one stream per type, so the type must match.
// The whole stream goes, with types s has not asked for yet: a replica subscribes to all it
// uses as it connects, and one it no longer uses must not leave it disconnected.
//
// Replicas known only by address can share one, so there s stands for a single replica and
// takes over from one closed stream, the latest: any others may be replicas still missing.
// A different replica connecting from that address can't be told from the same one coming
// back. The second is far more common, so that is what it is taken for.
func (t *Tracker) dropReplacedLocked(s *stream, typeURL string) {
	if s.tookOver {
		return
	}
	var latest *stream
	for key, old := range t.streams {
		if !old.closed() || old.component != s.component || old.name != s.name {
			continue
		}
		if _, ok := old.resources[typeURL]; !ok {
			continue
		}
		if s.sentName {
			delete(t.streams, key)
		} else if latest == nil || old.closedAt.After(latest.closedAt) {
			latest = old
		}
	}
	if latest != nil {
		delete(t.streams, latest.key)
		s.tookOver = true
	}
}

// replacedLocked reports whether the replica of the closing stream s already connected again:
// the old connection of a replica that lost it is often noticed only after the new one is up.
// Replicas known only by address are not matched, because several can share one.
func (t *Tracker) replacedLocked(s *stream) bool {
	if !s.sentName {
		return false
	}
	for _, other := range t.streams {
		if other.closed() || other.key.server != s.key.server || other.key.id < s.key.id ||
			other.component != s.component || !other.sentName || other.name != s.name {
			continue
		}
		for typeURL := range s.resources {
			if _, ok := other.resources[typeURL]; ok {
				return true
			}
		}
	}
	return false
}

// pruneLocked forgets closed streams past their retention, and the oldest over the limit.
func (t *Tracker) pruneLocked() {
	cutoff := t.now().Add(-disconnectedRetention)
	closed := 0
	for key, s := range t.streams {
		if !s.closed() {
			continue
		}
		if s.closedAt.Before(cutoff) {
			delete(t.streams, key)
			continue
		}
		closed++
	}
	for ; closed > maxDisconnected; closed-- {
		var oldest *stream
		for _, s := range t.streams {
			if s.closed() && (oldest == nil || s.closedAt.Before(oldest.closedAt)) {
				oldest = s
			}
		}
		delete(t.streams, oldest.key)
	}
}

// updateMetric sets the behind-since gauge of one replica and type. Streams can share a
// name, so it reports the longest behind of them, and is removed with the last one.
func (t *Tracker) updateMetric(changed *stream, typeURL string) {
	gauge := metrics.XDSReplicaBehindSince
	labels := []string{string(changed.key.server), changed.name, typeURL}
	found := false
	var since time.Time
	for _, s := range t.streams {
		if s.closed() || s.key.server != changed.key.server || s.name != changed.name {
			continue
		}
		r, ok := s.resources[typeURL]
		if !ok || r.unsubscribed {
			continue
		}
		found = true
		if !r.behindSince.IsZero() && (since.IsZero() || r.behindSince.Before(since)) {
			since = r.behindSince
		}
	}
	switch {
	case !found:
		gauge.DeleteLabelValues(labels...)
	case since.IsZero():
		gauge.WithLabelValues(labels...).Set(0)
	default:
		gauge.WithLabelValues(labels...).Set(float64(since.UnixMilli()) / 1000)
	}
}

func (s *stream) identify(node *core.Node) {
	switch {
	case s.key.server == ServerMain:
		s.component = ComponentRouter
	case node.GetCluster() == eventGatewayCluster:
		s.component = ComponentEventGateway
	default:
		s.component = ComponentPolicyEngine
	}
	s.name = node.GetMetadata().GetFields()[ReplicaNameMetadataKey].GetStringValue()
	s.sentName = replicaNamePattern.MatchString(s.name)
	if !s.sentName {
		// A runtime that predates replica names: its address still tells it apart.
		s.name = s.address
	}
}

func (s *stream) logAttrs() []any {
	return []any{
		slog.String("replica", s.name),
		slog.String("component", string(s.component)),
		slog.String("address", s.address),
		slog.Int64("stream_id", s.key.id),
	}
}

// peerHost returns the address of the stream's peer without its port.
func peerHost(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil || host == "" {
		return "unknown"
	}
	return host
}

func truncate(s string) string {
	if len(s) <= maxErrorLength {
		return strings.ToValidUTF8(s, "")
	}
	return strings.ToValidUTF8(s[:maxErrorLength], "") + "..."
}
