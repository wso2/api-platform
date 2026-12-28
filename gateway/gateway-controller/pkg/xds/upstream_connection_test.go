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
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cluster "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	upstreamhttp "github.com/envoyproxy/go-control-plane/envoy/extensions/upstreams/http/v3"
	"github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// upstreamClusters translates every upstream shape with the router.upstream settings the
// controller loads from the given config file, and returns the snapshot's clusters by name.
func upstreamClusters(t *testing.T, toml string) map[string]*cluster.Cluster {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(toml), 0o600))
	cfg, err := config.LoadConfig(path)
	require.NoError(t, err)

	tc := defaultIdentityTestCase{}
	translator := tc.translator(t, tc.storage(t))
	translator.routerConfig.Upstream.TCPKeepalive = cfg.Router.Upstream.TCPKeepalive
	translator.routerConfig.Upstream.ConnectionPool = cfg.Router.Upstream.ConnectionPool
	translator.SetGatewayJWKSRoute(true)

	clusters := map[string]*cluster.Cluster{}
	for _, res := range translateEveryKind(t, translator)[resource.ClusterType] {
		c := res.(*cluster.Cluster)
		clusters[c.GetName()] = c
	}
	return clusters
}

func requireHTTPProtocolOptions(t *testing.T, c *cluster.Cluster) *upstreamhttp.HttpProtocolOptions {
	t.Helper()
	options := &upstreamhttp.HttpProtocolOptions{}
	require.Contains(t, c.GetTypedExtensionProtocolOptions(), "envoy.extensions.upstreams.http.v3.HttpProtocolOptions")
	require.NoError(t, c.GetTypedExtensionProtocolOptions()["envoy.extensions.upstreams.http.v3.HttpProtocolOptions"].UnmarshalTo(options))
	// The cluster's own validation does not look inside the Any.
	require.NoError(t, options.ValidateAll())
	return options
}

func TestUpstreamConnection(t *testing.T) {
	tests := []struct {
		name                  string
		toml                  string
		keepalive             bool
		time, interval, count uint32
		idle                  time.Duration
	}{
		{name: "empty config file", keepalive: true, time: 60, interval: 10, count: 3, idle: time.Hour},
		{
			name: "custom values",
			toml: "[router.upstream.tcp_keepalive]\ntime = \"2m\"\ninterval = \"15s\"\nprobes = 5\n" +
				"[router.upstream.connection_pool]\nidle_timeout = \"90s\"\n",
			keepalive: true, time: 120, interval: 15, count: 5, idle: 90 * time.Second,
		},
		{name: "keepalive off", toml: "[router.upstream.tcp_keepalive]\nenabled = false\n", idle: time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clusters := upstreamClusters(t, tt.toml)
			for _, name := range []string{"restapi_main", "restapi_def_weighted"} {
				require.Contains(t, clusters, name)
				c := clusters[name]
				require.NoError(t, c.ValidateAll(), name)

				if keepalive := c.GetUpstreamConnectionOptions().GetTcpKeepalive(); tt.keepalive {
					require.NotNil(t, keepalive, name)
					assert.Equal(t, tt.time, keepalive.GetKeepaliveTime().GetValue(), name)
					assert.Equal(t, tt.interval, keepalive.GetKeepaliveInterval().GetValue(), name)
					assert.Equal(t, tt.count, keepalive.GetKeepaliveProbes().GetValue(), name)
				} else {
					assert.Nil(t, c.GetUpstreamConnectionOptions(), name)
				}

				options := requireHTTPProtocolOptions(t, c)
				assert.Equal(t, tt.idle, options.GetCommonHttpProtocolOptions().GetIdleTimeout().AsDuration(), name)
				assert.NotNil(t, options.GetExplicitHttpConfig().GetHttpProtocolOptions(), "%s must stay HTTP/1.1", name)
			}
		})
	}
}

// Every cluster in the snapshot is either a backend, with both settings, or named here. A new
// cluster shape has to be added to upstreamShapesRDC to be seen.
func TestUpstreamConnection_EveryCluster(t *testing.T) {
	notBackends := map[string]bool{
		constants.PolicyEngineClusterName:        true,
		constants.GRPCAccessLogClusterName:       true,
		OTELCollectorClusterName:                 true,
		constants.GatewayInternalSinkClusterName: true,
	}
	clusters := upstreamClusters(t, "")
	for name := range notBackends {
		assert.Contains(t, clusters, name)
	}
	require.Greater(t, len(clusters), len(notBackends))
	for name, c := range clusters {
		if notBackends[name] {
			assert.Nil(t, c.GetUpstreamConnectionOptions(), name)
			assert.Empty(t, c.GetTypedExtensionProtocolOptions(), name)
			continue
		}
		assert.NotNil(t, c.GetUpstreamConnectionOptions().GetTcpKeepalive(), name)
		requireHTTPProtocolOptions(t, c)
	}
}

// The fallback translation path (no transformer for the kind) builds its clusters with
// createCluster too.
func TestUpstreamConnection_FallbackPath(t *testing.T) {
	routerCfg := testRouterConfig()
	routerCfg.Upstream.TCPKeepalive = config.UpstreamTCPKeepalive{Enabled: true, Time: time.Minute, Interval: 10 * time.Second, Probes: 3}
	routerCfg.Upstream.ConnectionPool.IdleTimeout = time.Hour
	cfg := testConfig()
	cfg.Router = *routerCfg
	translator, err := NewTranslator(createTestLogger(), routerCfg, nil, cfg)
	require.NoError(t, err)
	resources, err := translator.TranslateConfigs([]*models.StoredConfig{makeRestAPI("uuid-1", "api-one", "/one")}, "")
	require.NoError(t, err)
	seen := 0
	for _, res := range resources[resource.ClusterType] {
		c := res.(*cluster.Cluster)
		if c.GetName() == constants.PolicyEngineClusterName {
			continue
		}
		seen++
		assert.NotNil(t, c.GetUpstreamConnectionOptions().GetTcpKeepalive(), c.GetName())
		requireHTTPProtocolOptions(t, c)
	}
	require.NotZero(t, seen)
}

// A builder for an upstream shape that upstreamShapesRDC does not have never reaches the
// snapshot above, so this test reads the source: every function that builds a cluster uses
// both upstreamConnectionOptions and upstreamHTTPProtocolOptions, or is named here.
func TestUpstreamConnection_EveryBuilder(t *testing.T) {
	notBackends := map[string]bool{
		"buildGatewayInternalSinkCluster": true,
		"createFailClosedCluster":         true,
		"createPolicyEngineCluster":       true,
		"createALSCluster":                true,
		"createOTELCollectorCluster":      true,
	}
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	backends := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || notBackends[fn.Name.Name] {
				continue
			}
			var buildsCluster bool
			uses := map[string]bool{}
			ast.Inspect(fn, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CompositeLit:
					typ, ok := n.Type.(*ast.SelectorExpr)
					buildsCluster = buildsCluster || ok && typ.Sel.Name == "Cluster"
				case *ast.SelectorExpr:
					uses[n.Sel.Name] = true
				}
				return true
			})
			if buildsCluster {
				backends++
				for _, method := range []string{"upstreamConnectionOptions", "upstreamHTTPProtocolOptions"} {
					assert.True(t, uses[method], "%s builds a backend cluster without %s", fn.Name.Name, method)
				}
			}
		}
	}
	require.NotZero(t, backends)
}
