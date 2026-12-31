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

package platformgateway

import (
	"context"
	"fmt"
)

// replicaSync is one entry of replicas in the controller's /xds_sync_status.
type replicaSync struct {
	Name      string `json:"name"`
	Component string `json:"component"`
	Address   string `json:"address"`
	State     string `json:"state"`
}

// replicaInSync waits until the controller that feeds the runtime reports the router and the
// policy engine of the one gateway replica as in sync, both under the name the replica sent.
func (g *Gateway) replicaInSync(ctx context.Context) error {
	service, _, err := g.runtimeControllerAdmin()
	if err != nil {
		return err
	}
	return awaitReadState(ctx, "waiting for the controller to report the gateway replica in sync",
		func(ctx context.Context) error {
			var status struct {
				Replicas []replicaSync `json:"replicas"`
			}
			if err := g.readJSON(ctx, service, "/xds_sync_status", &status); err != nil {
				return err
			}
			return requireOneReplicaInSync(status.Replicas)
		})
}

// requireOneReplicaInSync tolerates a replica that is still connecting or being updated.
// Replicas that disconnected stay listed for a while after a restart and are passed over.
func requireOneReplicaInSync(replicas []replicaSync) error {
	names := make(map[string]string)
	for _, r := range replicas {
		if r.State == "disconnected" {
			continue
		}
		if r.Name == r.Address {
			return fmt.Errorf("the %s at %s sent no replica name", r.Component, r.Address)
		}
		if r.State != "in_sync" {
			return tolerated("the %s of replica %q is %s", r.Component, r.Name, r.State)
		}
		names[r.Component] = r.Name
	}
	router, engine := names["router"], names["policy-engine"]
	switch {
	case router == "" || engine == "":
		return tolerated("the controller lists router %q and policy engine %q", router, engine)
	case router != engine:
		return fmt.Errorf("the router is named %q and the policy engine %q, want one name for the replica", router, engine)
	}
	return nil
}
