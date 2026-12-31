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

package handlers

import (
	"time"

	adminapi "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/admin"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/xdsstatus"
)

// SetReplicaTracker sets the source of the replicas reported by /xds_sync_status. Unset,
// none are reported.
func (s *APIServer) SetReplicaTracker(tracker *xdsstatus.Tracker) {
	s.replicaTracker = tracker
}

func replicaStatuses(replicas []xdsstatus.ReplicaStatus) []adminapi.XDSReplicaStatus {
	out := make([]adminapi.XDSReplicaStatus, 0, len(replicas))
	for _, r := range replicas {
		resources := make([]adminapi.XDSReplicaResourceStatus, 0, len(r.Resources))
		for _, res := range r.Resources {
			resources = append(resources, adminapi.XDSReplicaResourceStatus{
				TypeUrl:         res.TypeURL,
				State:           adminapi.XDSReplicaState(res.State),
				BehindSince:     omitZero(res.BehindSince),
				SentVersion:     omitZero(res.SentVersion),
				SentAt:          omitZero(res.SentAt),
				AcceptedVersion: omitZero(res.AcceptedVersion),
				AcceptedAt:      omitZero(res.AcceptedAt),
				RejectedVersion: omitZero(res.RejectedVersion),
				RejectedAt:      omitZero(res.RejectedAt),
				LastError:       omitZero(res.LastError),
			})
		}
		out = append(out, adminapi.XDSReplicaStatus{
			Name:           r.Name,
			Component:      adminapi.XDSReplicaStatusComponent(r.Component),
			Address:        r.Address,
			State:          adminapi.XDSReplicaState(r.State),
			BehindSince:    omitZero(r.BehindSince),
			ConnectedAt:    r.ConnectedAt,
			DisconnectedAt: omitZero(r.DisconnectedAt),
			Resources:      resources,
		})
	}
	return out
}

// omitZero returns nil for a zero value, so an optional field is left out.
func omitZero[T time.Time | string](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}
