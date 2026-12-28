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
	"testing"

	"github.com/wso2/api-platform/tests/framework/core/util/retry"
)

func TestRequireOneReplicaInSync(t *testing.T) {
	router := replicaSync{Name: "gw-1", Component: "router", Address: "10.0.0.1", State: "in_sync"}
	engine := replicaSync{Name: "gw-1", Component: "policy-engine", Address: "10.0.0.1", State: "in_sync"}
	with := func(r replicaSync, change func(*replicaSync)) replicaSync { change(&r); return r }

	for name, tc := range map[string]struct {
		replicas  []replicaSync
		ok, retry bool
	}{
		"both in sync":          {replicas: []replicaSync{router, engine}, ok: true},
		"none connected yet":    {retry: true},
		"policy engine missing": {replicas: []replicaSync{router}, retry: true},
		"still updating":        {replicas: []replicaSync{router, with(engine, func(r *replicaSync) { r.State = "updating" })}, retry: true},
		"earlier one is gone":   {replicas: []replicaSync{with(router, func(r *replicaSync) { r.Name, r.State = "gw-0", "disconnected" }), router, engine}, ok: true},
		"two names":             {replicas: []replicaSync{router, with(engine, func(r *replicaSync) { r.Name = "gw-2" })}},
		"no name sent":          {replicas: []replicaSync{with(router, func(r *replicaSync) { r.Name = r.Address }), engine}},
	} {
		t.Run(name, func(t *testing.T) {
			err := requireOneReplicaInSync(tc.replicas)
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok %t", err, tc.ok)
			}
			if err != nil && retry.IsTransient(err) != tc.retry {
				t.Fatalf("err = %v, want it retried: %t", err, tc.retry)
			}
		})
	}
}
