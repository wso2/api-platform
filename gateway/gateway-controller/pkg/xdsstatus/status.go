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

package xdsstatus

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

// State says whether a replica runs the configuration this controller sent it.
type State string

const (
	// StateInSync means everything sent was accepted.
	StateInSync State = "in_sync"
	// StateUpdating means an update is waiting for an answer, for less than the threshold.
	StateUpdating State = "updating"
	// StateBehind means an update has been waiting for an answer for the threshold or longer.
	StateBehind State = "behind"
	// StateRejected means an update was rejected and none has been accepted since.
	StateRejected State = "rejected"
	// StateDisconnected means the connection was lost. The replica may still be serving
	// the configuration it had.
	StateDisconnected State = "disconnected"
)

// severity orders states so that a replica shows the worst of its resource types.
var severity = map[State]int{
	StateInSync:       0,
	StateUpdating:     1,
	StateBehind:       2,
	StateRejected:     3,
	StateDisconnected: 4,
}

// ReplicaStatus is the state of one component of one gateway replica.
type ReplicaStatus struct {
	Name           string
	Component      Component
	Address        string
	State          State
	BehindSince    time.Time // zero when no update is waiting
	ConnectedAt    time.Time
	DisconnectedAt time.Time // zero while connected
	Resources      []ResourceStatus
}

// ResourceStatus is the state of one resource type on a replica. Times are zero, and
// versions empty, when the event has not happened on the current connection.
type ResourceStatus struct {
	TypeURL         string
	State           State
	BehindSince     time.Time
	SentVersion     string
	SentAt          time.Time
	AcceptedVersion string
	AcceptedAt      time.Time
	RejectedVersion string
	RejectedAt      time.Time
	LastError       string
}

// Replicas returns the state of every replica connected to this controller, and of those
// disconnected recently, ordered by name and component.
func (t *Tracker) Replicas() []ReplicaStatus {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked()

	type replicaKey struct {
		component     Component
		name, address string
	}
	replicas := make(map[replicaKey]*ReplicaStatus)
	// In a fixed order, so that equal states always give the same answer.
	streams := slices.SortedFunc(maps.Values(t.streams), func(a, b *stream) int {
		return cmp.Or(cmp.Compare(a.key.server, b.key.server), cmp.Compare(a.key.id, b.key.id))
	})
	for _, s := range streams {
		if s.name == "" {
			continue
		}
		key := replicaKey{s.component, s.name, s.address}
		rep, ok := replicas[key]
		if !ok {
			rep = &ReplicaStatus{Name: s.name, Component: s.component, Address: s.address, State: StateInSync}
			replicas[key] = rep
		}
		rep.add(s, t.now(), t.threshold)
	}

	out := make([]ReplicaStatus, 0, len(replicas))
	for _, rep := range replicas {
		slices.SortFunc(rep.Resources, func(a, b ResourceStatus) int { return cmp.Compare(a.TypeURL, b.TypeURL) })
		out = append(out, *rep)
	}
	slices.SortFunc(out, func(a, b ReplicaStatus) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Component, b.Component), cmp.Compare(a.Address, b.Address))
	})
	return out
}

// add merges a stream into the replica it belongs to. One replica can hold several: the
// event gateway opens one per type, and replicas can share a name and address. Where two
// cover the same type the worse one is shown, so a healthy stream never hides a stale one.
func (rep *ReplicaStatus) add(s *stream, now time.Time, threshold time.Duration) {
	if s.connectedAt.After(rep.ConnectedAt) {
		rep.ConnectedAt = s.connectedAt
	}
	if s.closed() {
		rep.State = StateDisconnected
		if s.closedAt.After(rep.DisconnectedAt) {
			rep.DisconnectedAt = s.closedAt
		}
	}
	for typeURL, r := range s.resources {
		if r.unsubscribed {
			continue
		}
		res := r.status(typeURL, s.closed(), now, threshold)
		if severity[res.State] > severity[rep.State] {
			rep.State = res.State
		}
		if !res.BehindSince.IsZero() && (rep.BehindSince.IsZero() || res.BehindSince.Before(rep.BehindSince)) {
			rep.BehindSince = res.BehindSince
		}
		i := slices.IndexFunc(rep.Resources, func(o ResourceStatus) bool { return o.TypeURL == typeURL })
		if i < 0 {
			rep.Resources = append(rep.Resources, res)
		} else if res.worseThan(rep.Resources[i]) {
			rep.Resources[i] = res
		}
	}
}

// worseThan orders by state, then by how long an update has been waiting.
func (res ResourceStatus) worseThan(other ResourceStatus) bool {
	if a, b := severity[res.State], severity[other.State]; a != b {
		return a > b
	}
	return !res.BehindSince.IsZero() && (other.BehindSince.IsZero() || res.BehindSince.Before(other.BehindSince))
}

func (r *resource) status(typeURL string, closed bool, now time.Time, threshold time.Duration) ResourceStatus {
	state := StateInSync
	switch {
	case closed:
		state = StateDisconnected
	case r.rejected:
		state = StateRejected
	case r.outstanding && now.Sub(r.behindSince) >= threshold:
		state = StateBehind
	case r.outstanding:
		state = StateUpdating
	}
	return ResourceStatus{
		TypeURL:         typeURL,
		State:           state,
		BehindSince:     r.behindSince,
		SentVersion:     r.sentVersion,
		SentAt:          r.sentAt,
		AcceptedVersion: r.acceptedVersion,
		AcceptedAt:      r.acceptedAt,
		RejectedVersion: r.rejectedVersion,
		RejectedAt:      r.rejectedAt,
		LastError:       r.lastError,
	}
}
