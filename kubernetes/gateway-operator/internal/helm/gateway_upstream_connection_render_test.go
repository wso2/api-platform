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

package helm

import (
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
)

// The gateway chart renders the settings of backend connections. A value that is missing is
// left out of config.toml, so that the controller's own default applies, and an explicit
// false must survive.
func TestGatewayConfig_UpstreamConnection(t *testing.T) {
	const keepalive, pool = "[router.upstream.tcp_keepalive]", "[router.upstream.connection_pool]"
	tests := []struct {
		name     string
		values   map[string]interface{} // user values under gateway.config.router.upstream
		defaults func(upstream map[string]interface{})
		want     map[string][]string // table header -> its lines; nil means no such table
	}{
		{
			name: "chart defaults",
			want: map[string][]string{
				keepalive: {`enabled = true`, `time = "60s"`, `interval = "10s"`, `probes = 3`},
				pool:      {`idle_timeout = "1h"`},
			},
		},
		{
			name:   "keepalive off",
			values: map[string]interface{}{"tcp_keepalive": map[string]interface{}{"enabled": false}},
			want: map[string][]string{
				keepalive: {`enabled = false`, `time = "60s"`, `interval = "10s"`, `probes = 3`},
				pool:      {`idle_timeout = "1h"`},
			},
		},
		{
			// helm upgrade --reuse-values replaces the chart's defaults with the old release's.
			name: "defaults of a chart without the tables",
			defaults: func(upstream map[string]interface{}) {
				delete(upstream, "tcp_keepalive")
				delete(upstream, "connection_pool")
			},
			want: map[string][]string{keepalive: nil, pool: nil},
		},
		{
			name:   "missing keys, and a zero that the controller has to refuse",
			values: map[string]interface{}{"tcp_keepalive": map[string]interface{}{"interval": "5s", "probes": 0}},
			defaults: func(upstream map[string]interface{}) {
				delete(upstream, "tcp_keepalive")
			},
			want: map[string][]string{
				keepalive: {`interval = "5s"`, `probes = 0`},
				pool:      {`idle_timeout = "1h"`},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chrt, err := loader.Load(gatewayHelmChartPath)
			if err != nil {
				t.Fatalf("load chart: %v", err)
			}
			if tt.defaults != nil {
				tt.defaults(navigate(t, chrt.Values, "gateway", "config", "router", "upstream").(map[string]interface{}))
			}
			gateway := map[string]interface{}{
				"controller": map[string]interface{}{
					"encryptionKeys": map[string]interface{}{"enabled": true, "secretName": "dummy-secret"},
				},
			}
			if tt.values != nil {
				gateway["config"] = map[string]interface{}{"router": map[string]interface{}{"upstream": tt.values}}
			}
			values, err := chartutil.ToRenderValues(chrt, map[string]interface{}{"gateway": gateway},
				chartutil.ReleaseOptions{Name: "test", Namespace: "default"}, nil)
			if err != nil {
				t.Fatalf("build render values: %v", err)
			}
			rendered, err := engine.Render(chrt, values)
			if err != nil {
				t.Fatalf("render chart: %v", err)
			}

			manifest := rendered["gateway/templates/gateway/gateway-config.yaml"]
			if !strings.Contains(manifest, "[router.upstream.timeouts]") {
				t.Fatalf("config.toml was not rendered:\n%s", manifest)
			}
			for header, want := range tt.want {
				got := tomlTableLines(manifest, header)
				if (got == nil) != (want == nil) {
					t.Errorf("%s: table rendered = %t, want %t", header, got != nil, want != nil)
				} else if strings.Join(got, "\n") != strings.Join(want, "\n") {
					t.Errorf("%s:\n got %q\nwant %q", header, got, want)
				}
			}
		})
	}
}

// tomlTableLines returns the non-empty lines of a table, or nil when it is not there.
func tomlTableLines(manifest, header string) []string {
	_, rest, found := strings.Cut(manifest, header+"\n")
	if !found {
		return nil
	}
	lines := []string{}
	for _, line := range strings.Split(rest, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			break
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
