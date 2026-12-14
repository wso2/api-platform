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

package controller

import (
	"context"
	"fmt"
	"sync"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// deploySnapshotClient reads each referenced Secret and ConfigMap once per
// deploy. The first Get of an object goes to the wrapped client; later Gets of
// the same object return a copy of that first read.
//
// A deploy reads these objects twice: once to fingerprint them (their
// resourceVersion) and once to resolve the values sent to the gateway. Routing
// both through one deploySnapshotClient makes them see the same revision, so
// the fingerprint names exactly what was deployed. A change made during the
// deploy is then always newer than the fingerprint and triggers a redeploy.
//
// Use a new instance for every deploy. Other object kinds and all other client
// methods go straight to the wrapped client.
type deploySnapshotClient struct {
	client.Client

	mu   sync.Mutex
	seen map[string]client.Object
}

func newDeploySnapshotClient(c client.Client) *deploySnapshotClient {
	return &deploySnapshotClient{Client: c, seen: map[string]client.Object{}}
}

func (s *deploySnapshotClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	var kind string
	switch obj.(type) {
	case *corev1.Secret:
		kind = "Secret"
	case *corev1.ConfigMap:
		kind = "ConfigMap"
	default:
		return s.Client.Get(ctx, key, obj, opts...)
	}
	cacheKey := fmt.Sprintf("%s/%s", kind, key.String())

	s.mu.Lock()
	defer s.mu.Unlock()

	if cached, ok := s.seen[cacheKey]; ok {
		copySnapshotInto(cached, obj)
		return nil
	}
	// Errors are not remembered: the deploy stops on the first failed read.
	if err := s.Client.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	s.seen[cacheKey] = obj.DeepCopyObject().(client.Object)
	return nil
}

// copySnapshotInto deep-copies a remembered Secret or ConfigMap into obj, so a
// caller that changes what it got back does not change the snapshot.
func copySnapshotInto(cached, obj client.Object) {
	switch dst := obj.(type) {
	case *corev1.Secret:
		cached.(*corev1.Secret).DeepCopyInto(dst)
	case *corev1.ConfigMap:
		cached.(*corev1.ConfigMap).DeepCopyInto(dst)
	}
}
