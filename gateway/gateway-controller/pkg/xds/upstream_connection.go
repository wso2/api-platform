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

package xds

import (
	"fmt"
	"time"

	cluster "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	upstreamhttp "github.com/envoyproxy/go-control-plane/envoy/extensions/upstreams/http/v3"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// upstreamProtocolOptionsExtension is the key of Envoy's HTTP protocol options in
// cluster.TypedExtensionProtocolOptions.
const upstreamProtocolOptionsExtension = "envoy.extensions.upstreams.http.v3.HttpProtocolOptions"

// upstreamConnectionOptions returns the TCP keepalive of backend connections
// (router.upstream.tcp_keepalive), or nil when it is off.
func (t *Translator) upstreamConnectionOptions() *cluster.UpstreamConnectionOptions {
	keepalive := t.routerConfig.Upstream.TCPKeepalive
	if !keepalive.Enabled {
		return nil
	}
	return &cluster.UpstreamConnectionOptions{
		TcpKeepalive: &core.TcpKeepalive{
			KeepaliveTime:     wrapperspb.UInt32(uint32(keepalive.Time / time.Second)),
			KeepaliveInterval: wrapperspb.UInt32(uint32(keepalive.Interval / time.Second)),
			KeepaliveProbes:   wrapperspb.UInt32(uint32(keepalive.Probes)),
		},
	}
}

// upstreamHTTPProtocolOptions returns the HTTP options of a backend cluster: the pool idle
// timeout (router.upstream.connection_pool.idle_timeout) and HTTP/1.1. Envoy requires a
// protocol to be named here, and HTTP/1.1 is what a cluster without these options speaks.
func (t *Translator) upstreamHTTPProtocolOptions() (map[string]*anypb.Any, error) {
	options, err := anypb.New(&upstreamhttp.HttpProtocolOptions{
		CommonHttpProtocolOptions: &core.HttpProtocolOptions{
			IdleTimeout: durationpb.New(t.routerConfig.Upstream.ConnectionPool.IdleTimeout),
		},
		UpstreamProtocolOptions: &upstreamhttp.HttpProtocolOptions_ExplicitHttpConfig_{
			ExplicitHttpConfig: &upstreamhttp.HttpProtocolOptions_ExplicitHttpConfig{
				ProtocolConfig: &upstreamhttp.HttpProtocolOptions_ExplicitHttpConfig_HttpProtocolOptions{
					HttpProtocolOptions: &core.Http1ProtocolOptions{},
				},
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to encode the upstream HTTP protocol options: %w", err)
	}
	return map[string]*anypb.Any{upstreamProtocolOptionsExtension: options}, nil
}
