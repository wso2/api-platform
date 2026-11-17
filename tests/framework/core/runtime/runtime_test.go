/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	dockercontainer "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/wso2/api-platform/tests/framework/core/catalog/apiportal"
	"github.com/wso2/api-platform/tests/framework/core/catalog/platformgateway"
	"github.com/wso2/api-platform/tests/framework/core/components"
	"github.com/wso2/api-platform/tests/framework/core/logcapture"
	"github.com/wso2/api-platform/tests/framework/core/topology"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type slowWriter struct {
	mu sync.Mutex
	b  *bytes.Buffer
}

func newTestHTTPServer(t *testing.T, handler http.Handler, tls bool) *httptest.Server {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "operation not permitted") {
		t.Skipf("loopback listeners are unavailable: %v", err)
	}
	require.NoError(t, err)
	server := httptest.NewUnstartedServer(handler)
	server.Listener = listener
	if tls {
		server.StartTLS()
	} else {
		server.Start()
	}
	t.Cleanup(server.Close)
	return server
}

func TestLaunchComposeInstanceRefusesWhatItCannotStart(t *testing.T) {
	container := &components.Definition{Name: "platform-api"}
	block := &topology.ResolvedBlock{
		Name:       "management-portal-deploy",
		Components: []topology.ResolvedComponent{{Def: container}},
	}
	tests := []struct {
		name      string
		topology  *Topology
		component string
		suffix    string
		wantErr   string
	}{
		{name: "nil topology", component: "platform-gateway", suffix: "-x", wantErr: "topology is required"},
		{name: "no suffix", topology: &Topology{Block: block}, component: "platform-gateway", wantErr: "needs a suffix"},
		{name: "not in the block", topology: &Topology{Block: block}, component: "platform-gateway", suffix: "-x", wantErr: "runs no compose component"},
		{name: "not a compose component", topology: &Topology{Block: block}, component: "platform-api", suffix: "-x", wantErr: "runs no compose component"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stack, err := tt.topology.LaunchComposeInstance(context.Background(), tt.component, tt.suffix, nil)
			require.ErrorContains(t, err, tt.wantErr)
			require.Nil(t, stack)
		})
	}
	for path, want := range map[string]string{
		"api-platform.env":        "is generated for every instance of platform-gateway",
		"config.toml":             "is generated for every instance of platform-gateway",
		"./config.toml":           "is generated for every instance of platform-gateway",
		"dir/../api-platform.env": "is generated for every instance of platform-gateway",
		"../escape":               "escapes the staging directory",
		"/abs":                    "must be relative and non-empty",
		"":                        "must be relative and non-empty",
	} {
		topo := &Topology{Block: block}
		stack, err := topo.LaunchComposeInstanceWithFiles(context.Background(), "platform-gateway", "-x",
			nil, map[string][]byte{path: []byte("x")})
		require.Nil(t, stack)
		require.ErrorContains(t, err, want, path)
		require.NoError(t, topo.claimSuffix("platform-gateway", "-x", 0), "a refused launch claims no suffix")
	}
	topo := &Topology{Block: block}
	stack, err := topo.LaunchComposeInstanceWithFiles(context.Background(), "platform-gateway", "-x",
		nil, map[string][]byte{"dir/a.yaml": []byte("x"), "./dir/a.yaml": []byte("y")})
	require.Nil(t, stack)
	require.ErrorContains(t, err, `more than one file is given for "dir/a.yaml"`)
}

func TestClaimSuffixRefusesANameAlreadyOnTheNetwork(t *testing.T) {
	topo := &Topology{}
	require.ErrorContains(t, topo.claimSuffix("platform-gateway", "-2", 2), "replica 2 already uses")
	require.NoError(t, topo.claimSuffix("platform-gateway", "-console", 1))
	require.ErrorContains(t, topo.claimSuffix("platform-gateway", "-console", 1), "already uses the suffix")
	require.NoError(t, topo.claimSuffix("platform-api", "-console", 1))
}

func TestComponentVersion(t *testing.T) {
	definition := &components.Definition{Name: "platform-gateway"}
	tests := []struct {
		name     string
		topology *Topology
		want     string
		wantErr  string
	}{
		{name: "resolved version", topology: &Topology{Block: &topology.ResolvedBlock{
			Name:       "gateway-core",
			Components: []topology.ResolvedComponent{{Def: definition, Version: "1.2.0-SNAPSHOT"}},
		}}, want: "1.2.0-SNAPSHOT"},
		{name: "missing version", topology: &Topology{Block: &topology.ResolvedBlock{
			Name:       "gateway-core",
			Components: []topology.ResolvedComponent{{Def: definition}},
		}}, wantErr: "no resolved version"},
		{name: "missing component", topology: &Topology{Block: &topology.ResolvedBlock{Name: "gateway-core"}}, wantErr: "not declared"},
		{name: "missing block", topology: &Topology{}, wantErr: "block is required"},
		{name: "nil topology", wantErr: "topology is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.topology.ComponentVersion("platform-gateway")
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestCallbackURL(t *testing.T) {
	container := &components.Definition{
		Name: "platform-api", Image: components.ImageRef{Ref: "platform-api:test"}, Alias: "platform-api",
		Endpoints: []components.Endpoint{{Name: "https", Port: 9243, Scheme: "https"}},
	}
	testbench := &components.Definition{
		Name: "testbench", Image: components.ImageRef{Ref: "testbench:test"}, Alias: "testbench", Shared: true,
		Endpoints: []components.Endpoint{{Name: "stripe", Port: 3022, Scheme: "http"}},
	}
	gateway := &components.Definition{
		Name: "gateway", Alias: "gateway", Compose: &components.ComposeSpec{PrimaryService: "gateway-controller"},
		Endpoints: []components.Endpoint{
			{Name: "admin", Port: 9090, Scheme: "http"},
			{Name: "http", Port: 8080, Scheme: "http", Service: "router"},
		},
	}
	block := &topology.ResolvedBlock{Name: "billing"}
	topo := &Topology{
		Block: block, Instances: components.NewSet(), stacks: map[string]*ComposeStack{},
		network: &Network{name: "6f1c2b9e-net", block: "billing"},
	}
	add := func(topo *Topology, def *components.Definition, ordinal, replicas int) {
		inst, err := components.NewInstance(def, ordinal, replicas, "127.0.0.1", nil)
		require.NoError(t, err)
		require.NoError(t, topo.Instances.Add(inst))
		if def.Compose != nil {
			topo.stacks[inst.Label()] = &ComposeStack{Instance: inst, def: def, suffix: instanceSuffix(ordinal, replicas)}
		}
	}
	add(topo, container, 0, 1)
	add(topo, testbench, 0, 1)
	add(topo, apiportal.APIPortal(), 0, 1)
	add(topo, gateway, 1, 2)
	newTopology := func() *Topology {
		return &Topology{Block: block, Instances: components.NewSet(), stacks: map[string]*ComposeStack{}, network: topo.network}
	}
	otherOrg := newTopology()
	add(otherOrg, apiportal.APIPortalOtherOrg(), 0, 1)
	foreignOrg := newTopology()
	add(foreignOrg, apiportal.APIPortal(), 0, 1)
	add(foreignOrg, apiportal.APIPortalOtherOrg(), 0, 1)

	tests := []struct {
		name, component, endpoint, want string
	}{
		{name: "a block's container is named by its alias on its block's network",
			component: "platform-api", endpoint: "https", want: "https://platform-api.6f1c2b9e-net:9243"},
		{name: "a shared component keeps its own alias",
			component: "testbench", endpoint: "stripe", want: "http://testbench:3022"},
		{name: "the API Portal the billing steps call back is named by its service",
			component: "api-portal", endpoint: "https", want: "https://api-portal.6f1c2b9e-net:9543"},
		{name: "a replica's primary service carries its instance suffix",
			component: "gateway", endpoint: "admin", want: "http://gateway-controller-2.6f1c2b9e-net:9090"},
		{name: "an endpoint is named by the service that serves it",
			component: "gateway", endpoint: "http", want: "http://router-2.6f1c2b9e-net:8080"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := topo.CallbackURL(tt.component, tt.endpoint)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}

	t.Run("a compose component is named by its service, not its alias", func(t *testing.T) {
		got, err := otherOrg.CallbackURL("api-portal-other-org", "https")
		require.NoError(t, err)
		require.Equal(t, "https://api-portal.6f1c2b9e-net:9543", got)
	})

	t.Run("two compose components running the same service have no address of their own", func(t *testing.T) {
		for _, component := range []string{"api-portal", "api-portal-other-org"} {
			_, err := foreignOrg.CallbackURL(component, "https")
			require.ErrorContains(t, err, `both run the "api-portal" service`)
		}
	})

	t.Run("an unknown component or endpoint is reported", func(t *testing.T) {
		_, err := topo.CallbackURL("missing", "https")
		require.Error(t, err)
		_, err = topo.CallbackURL("api-portal", "nope")
		require.ErrorContains(t, err, `no endpoint "nope"`)
	})

	t.Run("a compose component without its running stack is refused", func(t *testing.T) {
		portals := components.NewSet()
		inst, err := components.NewInstance(apiportal.APIPortal(), 0, 1, "127.0.0.1", nil)
		require.NoError(t, err)
		require.NoError(t, portals.Add(inst))
		_, err = (&Topology{Block: block, Instances: portals, network: topo.network}).CallbackURL("api-portal", "https")
		require.ErrorContains(t, err, "has no running compose stack")
	})

	t.Run("a block without a network is refused", func(t *testing.T) {
		_, err := (&Topology{Block: block, Instances: topo.Instances}).CallbackURL("platform-api", "https")
		require.ErrorContains(t, err, `block "billing" has no network`)
	})

	t.Run("a nil topology is refused", func(t *testing.T) {
		var missing *Topology
		_, err := missing.CallbackURL("api-portal", "https")
		require.ErrorContains(t, err, "topology is required")
	})
}

func TestComposeStackCoverageServicesPreservesOutputNames(t *testing.T) {
	stack := &ComposeStack{
		def: &components.Definition{Compose: &components.ComposeSpec{
			CoverageServices: []components.CoverageService{
				{Name: "api-portal", OutputName: "api-portal", Types: []string{"node-v8"}},
				{Name: "gateway", Types: []string{"go"}},
			},
		}},
		suffix: "-2",
	}

	require.Equal(t, []components.CoverageService{
		{Name: "api-portal-2", OutputName: "api-portal-2", Types: []string{"node-v8"}},
		{Name: "gateway-2", Types: []string{"go"}},
	}, stack.CoverageServices())
}

func TestBootExternalOnlyBlockWithoutDocker(t *testing.T) {
	definition := &components.Definition{
		Name:  "external",
		Alias: "external",
		External: &components.ExternalSpec{
			Endpoints: []components.ExternalEndpoint{{Name: "api"}},
			Resolve: func(repoRoot string, parameters map[string]string) (map[string]string, error) {
				require.Equal(t, "test", repoRoot)
				require.Equal(t, "development", parameters["environment"])
				return map[string]string{"api": "https://api.example.com/v1"}, nil
			},
		},
	}
	block := &topology.ResolvedBlock{
		Name: "external-only",
		Components: []topology.ResolvedComponent{{
			Def: definition, Replicas: 1,
			ExternalParameters: map[string]string{"environment": "development"},
		}},
	}

	topo, err := BootBlock(context.Background(), block, "test", nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, topo.Teardown(context.Background())) })
	got, err := topo.URL("external", "api")
	require.NoError(t, err)
	require.Equal(t, "https://api.example.com/v1", got)
	require.NotNil(t, topo.Shared)
	_, err = topo.Component("external")
	require.NoError(t, err)
	require.Nil(t, topo.network, "an external-only block must not create a Docker network")
}

func (w *slowWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.b.Write(p)
	w.mu.Unlock()
	runtime.Gosched()
	return n, err
}

func writeReportLikeGodog(dst io.Writer, runner string, scenarios int) {
	fmt.Fprintf(dst, "%d scenarios", scenarios)
	runtime.Gosched()
	fmt.Fprintf(dst, " (%d passed)", scenarios)
	runtime.Gosched()
	fmt.Fprintf(dst, " [%s]\n", runner)
}

// shortWriter accepts at most limit bytes and then fails, the way a write to a full
// non-blocking pipe does.
type shortWriter struct {
	limit int
	got   bytes.Buffer
}

func (w *shortWriter) Write(p []byte) (int, error) {
	room := w.limit - w.got.Len()
	if room <= 0 {
		return 0, errors.New("resource temporarily unavailable")
	}
	if len(p) > room {
		w.got.Write(p[:room])
		return room, errors.New("resource temporarily unavailable")
	}
	return w.got.Write(p)
}

func TestFlushRunnerOutputReportsAShortWrite(t *testing.T) {
	report := bytes.NewBufferString(strings.Repeat("x", 1000))
	err := flushRunnerOutput(&shortWriter{limit: 100}, "block/runner", report)
	require.ErrorContains(t, err, "block/runner")

	require.ErrorContains(t, flushRunnerOutput(&shortWriter{limit: 0}, "block/runner", &bytes.Buffer{}), "block/runner")

	full := &shortWriter{limit: 1 << 20}
	require.NoError(t, flushRunnerOutput(full, "block/runner", bytes.NewBufferString("report")))
	require.Equal(t, "\n=== block/runner ===\nreport", full.got.String())
}

func TestFlushRunnerOutputWritesALargeReportToAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.log")
	f, err := os.Create(path)
	require.NoError(t, err)
	defer f.Close()
	report := strings.Repeat("0123456789abcdef", 1<<14) // 256 KiB, well past a pipe's capacity
	require.NoError(t, flushRunnerOutput(f, "block/runner", bytes.NewBufferString(report)))
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "\n=== block/runner ===\n"+report, string(got))
}

func TestRunnerOutputIsNotInterleaved(t *testing.T) {
	const runners, scenariosEach = 12, 7

	shared := &slowWriter{b: &bytes.Buffer{}}

	var wg sync.WaitGroup
	for i := 0; i < runners; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var own bytes.Buffer
			writeReportLikeGodog(&own, fmt.Sprintf("runner-%02d", i), scenariosEach)
			require.NoError(t, flushRunnerOutput(shared, fmt.Sprintf("block/runner-%02d", i), &own))
		}(i)
	}
	wg.Wait()

	got := shared.b.String()

	for i := 0; i < runners; i++ {
		want := fmt.Sprintf("%d scenarios (%d passed) [runner-%02d]", scenariosEach, scenariosEach, i)
		require.Contains(t, got, want,
			"runner-%02d's summary was not emitted intact — output was interleaved", i)
	}

	for i := 0; i < runners; i++ {
		header := fmt.Sprintf("=== block/runner-%02d ===\n", i)
		idx := strings.Index(got, header)
		require.GreaterOrEqual(t, idx, 0, "missing header for runner-%02d", i)
		rest := got[idx+len(header):]
		require.True(t, strings.HasPrefix(rest, fmt.Sprintf("%d scenarios", scenariosEach)),
			"runner-%02d's header is not followed by its own report; another runner's output "+
				"was flushed in between", i)
	}
}

func TestSharedWriterCorrupts(t *testing.T) {
	const runners, scenariosEach = 12, 7

	shared := &slowWriter{b: &bytes.Buffer{}}

	var wg sync.WaitGroup
	for i := 0; i < runners; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			writeReportLikeGodog(shared, fmt.Sprintf("runner-%02d", i), scenariosEach)
		}(i)
	}
	wg.Wait()

	got := shared.b.String()
	intact := 0
	for i := 0; i < runners; i++ {
		if strings.Contains(got, fmt.Sprintf("%d scenarios (%d passed) [runner-%02d]",
			scenariosEach, scenariosEach, i)) {
			intact++
		}
	}
	if intact == runners {
		t.Skip("no interleaving occurred this run; the guarded failure mode could not be " +
			"demonstrated, which does not mean it cannot happen")
	}
	t.Logf("shared writer corrupted %d of %d summaries — this is what flushRunnerOutput prevents",
		runners-intact, runners)
}

func owner(name string, types ...components.DBType) *components.Definition {
	if len(types) == 0 {
		types = []components.DBType{components.SQLite, components.Postgres, components.SQLServer}
	}
	return &components.Definition{
		Name: name, Image: components.ImageRef{Ref: name + ":test"}, Alias: name,
		DB: &components.DBContract{
			Supported: types,
			Schema: map[components.DBType][]string{
				components.Postgres:  {name + ".postgres.sql"},
				components.SQLServer: {name + ".sqlserver.sql"},
			},
			SelfMigrates: []components.DBType{components.SQLite},
			Env:          func(components.DSN) map[string]string { return nil },
		},
	}
}

func sharer(name, target string, types ...components.DBType) *components.Definition {
	if len(types) == 0 {
		types = []components.DBType{components.Postgres}
	}
	return &components.Definition{
		Name: name, Image: components.ImageRef{Ref: name + ":test"}, Alias: name,
		DB: &components.DBContract{Supported: types, SharesStoreWith: target},
	}
}

func TestBuildPlanBasics(t *testing.T) {
	t.Run("each owning component gets its own store", func(t *testing.T) {
		plan, err := BuildPlan([]Request{
			{Def: owner("gateway-controller"), Type: components.Postgres, Replicas: 1},
			{Def: owner("platform-api"), Type: components.Postgres, Replicas: 1},
		})
		require.NoError(t, err)
		require.Len(t, plan.Stores, 2)

		gc, ok := plan.StoreFor("gateway-controller", 0)
		require.True(t, ok)
		pa, ok := plan.StoreFor("platform-api", 0)
		require.True(t, ok)
		require.NotEqual(t, gc.Database, pa.Database, "different components must not share a database")
	})

	t.Run("one server per engine, not per component", func(t *testing.T) {
		plan, err := BuildPlan([]Request{
			{Def: owner("gateway-controller"), Type: components.Postgres},
			{Def: owner("platform-api"), Type: components.Postgres},
			{Def: owner("api-portal"), Type: components.Postgres},
		})
		require.NoError(t, err)
		require.Len(t, plan.Servers, 1)
		require.Equal(t, components.Postgres, plan.Servers[0].Type)
		require.Len(t, plan.Servers[0].Stores, 3)
	})

	t.Run("mixed engines produce one server each", func(t *testing.T) {
		plan, err := BuildPlan([]Request{
			{Def: owner("platform-api"), Type: components.Postgres},
			{Def: owner("gateway-controller"), Type: components.SQLite},
		})
		require.NoError(t, err)
		require.Len(t, plan.Servers, 1, "sqlite is embedded and needs no server")
		require.True(t, plan.NeedsServer(components.Postgres))
		require.False(t, plan.NeedsServer(components.SQLite))
	})

	t.Run("an embedded engine still gets a store, just no server", func(t *testing.T) {
		plan, err := BuildPlan([]Request{
			{Def: owner("gateway-controller"), Type: components.SQLite},
		})
		require.NoError(t, err)
		require.Empty(t, plan.Servers)
		s, ok := plan.StoreFor("gateway-controller", 0)
		require.True(t, ok)
		require.True(t, s.Embedded)
	})

	t.Run("a component without storage is skipped entirely", func(t *testing.T) {
		plan, err := BuildPlan([]Request{
			{Def: &components.Definition{Name: "mock-jwks", Image: components.ImageRef{Ref: "j"}, Alias: "j"}},
		})
		require.NoError(t, err)
		require.Empty(t, plan.Stores)
		require.Empty(t, plan.Servers)
	})
}

func TestBuildPlanCarriesDatabaseImage(t *testing.T) {
	image := components.ImageRef{Ref: "postgres:17-alpine"}
	plan, err := BuildPlan([]Request{{
		Def: owner("gateway-controller"), Type: components.Postgres, Image: image,
	}})
	require.NoError(t, err)
	require.Len(t, plan.Servers, 1)
	require.Equal(t, image, plan.Servers[0].Image)
}

func TestServerDefinitionsUseConfiguredImages(t *testing.T) {
	postgresDefault, err := (postgresEngine{}).serverDefinition(Credentials{}, nil, "")
	require.NoError(t, err)
	require.Equal(t, "postgres:16-alpine", postgresDefault.Image.Ref)

	postgres, err := (postgresEngine{}).serverDefinition(Credentials{}, nil, "", components.ImageRef{
		Ref: "postgres:17-alpine",
	})
	require.NoError(t, err)
	require.Equal(t, "postgres:17-alpine", postgres.Image.Ref)

	sqlserver, err := (sqlServerEngine{}).serverDefinition(Credentials{}, nil, "", components.ImageRef{
		Ref: "mssql/server:custom",
	})
	require.NoError(t, err)
	require.Equal(t, "mssql/server:custom", sqlserver.Image.Ref)
	require.Empty(t, sqlserver.Image.ByArch)

	sqlserverDefault, err := (sqlServerEngine{}).serverDefinition(Credentials{}, nil, "")
	require.NoError(t, err)
	require.Equal(t, "mcr.microsoft.com/mssql/server:2022-latest", sqlserverDefault.Image.Ref)
	require.Equal(t, "mcr.microsoft.com/azure-sql-edge:latest", sqlserverDefault.Image.ByArch["arm64"])
}

func TestIsFloatingImageTag(t *testing.T) {
	require.True(t, isFloatingImageTag("ghcr.io/wso2/api-platform/testbench:latest"),
		"only the framework's own published :latest is force-pulled")

	require.False(t, isFloatingImageTag("ghcr.io/wso2/api-platform/testbench:test"),
		"the local-build-only tag is never pushed to a registry, so it must never be force-pulled")
	require.False(t, isFloatingImageTag("ghcr.io/wso2/api-platform/testbench:0.3.1"))
	require.False(t, isFloatingImageTag(""), "an empty, build-only resolved image must never be force-pulled")
	require.False(t, isFloatingImageTag("postgres"), "an upstream image's own :latest default is left alone")
	require.False(t, isFloatingImageTag("postgres:16-alpine"))
	require.False(t, isFloatingImageTag("localhost:5000/testbench:latest"),
		"a different repository must never be force-pulled, even sharing the tag and image name —"+
			" this also covers an operator override that happens to be tagged :latest for a local build")
}

func TestBuildRequestNeverForcePullsAnEmptyImage(t *testing.T) {
	net := &Network{name: "test-net", block: "test-block"}

	buildOnly := &components.Definition{
		Name:  "build-only",
		Image: components.ImageRef{Build: &components.ImageBuild{Context: "."}},
	}
	req, err := buildRequest(buildOnly, Options{Network: net}, "build-only", "amd64", 1)
	require.NoError(t, err)
	require.Empty(t, req.Image, "Resolve returns Ref, which is empty for a build-only definition")
	require.False(t, req.AlwaysPullImage,
		"an empty resolved image must never be marked for a forced pull")

	pullBased := &components.Definition{
		Name:  "pull-based",
		Image: components.ImageRef{Ref: "ghcr.io/wso2/api-platform/testbench:latest"},
	}
	req, err = buildRequest(pullBased, Options{Network: net}, "pull-based", "amd64", 1)
	require.NoError(t, err)
	require.True(t, req.AlwaysPullImage)
}

func TestBuildPlanSchema(t *testing.T) {
	t.Run("the framework applies schema for an external engine", func(t *testing.T) {
		plan, err := BuildPlan([]Request{{Def: owner("gateway-controller"), Type: components.Postgres}})
		require.NoError(t, err)
		s, _ := plan.StoreFor("gateway-controller", 0)
		require.Equal(t, []string{"gateway-controller.postgres.sql"}, s.Schema)
	})

	t.Run("no schema is planned for a self-migrating engine", func(t *testing.T) {
		plan, err := BuildPlan([]Request{{Def: owner("gateway-controller"), Type: components.SQLite}})
		require.NoError(t, err)
		s, _ := plan.StoreFor("gateway-controller", 0)
		require.Empty(t, s.Schema)
	})

	t.Run("a sharer's store carries only the owner's schema", func(t *testing.T) {
		plan, err := BuildPlan([]Request{
			{Def: owner("gateway-controller"), Type: components.Postgres},
			{Def: sharer("mock-platform-api", "gateway-controller"), Type: components.Postgres},
		})
		require.NoError(t, err)
		require.Len(t, plan.Stores, 1, "a sharer must not create a second store")

		gc, _ := plan.StoreFor("gateway-controller", 0)
		mock, _ := plan.StoreFor("mock-platform-api", 0)
		require.Equal(t, gc.ID, mock.ID)
		require.Equal(t, "gateway-controller", gc.Owner)
		require.Equal(t, []string{"gateway-controller.postgres.sql"}, gc.Schema)
	})
}

func TestBuildPlanReplicas(t *testing.T) {
	t.Run("replicas get independent stores by default", func(t *testing.T) {
		plan, err := BuildPlan([]Request{
			{Def: owner("gateway-controller"), Type: components.Postgres, Replicas: 2},
		})
		require.NoError(t, err)
		require.Len(t, plan.Stores, 2)

		first, ok := plan.StoreFor("gateway-controller", 0)
		require.True(t, ok)
		second, ok := plan.StoreFor("gateway-controller", 1)
		require.True(t, ok)
		require.NotEqual(t, first.Database, second.Database)
		require.Equal(t, "gateway_controller", first.Database)
		require.Equal(t, "gateway_controller_2", second.Database)
	})

	t.Run("a single-instance owner is shared by all sharer instances", func(t *testing.T) {
		plan, err := BuildPlan([]Request{
			{Def: owner("gateway-controller"), Type: components.Postgres, Replicas: 1},
			{Def: sharer("mock-platform-api", "gateway-controller"), Type: components.Postgres, Replicas: 3},
		})
		require.NoError(t, err)
		require.Len(t, plan.Stores, 1)
		for i := range 3 {
			s, ok := plan.StoreFor("mock-platform-api", i)
			require.True(t, ok)
			require.Equal(t, StoreID("gateway-controller"), s.ID)
		}
	})

	t.Run("matching replica counts pair by position", func(t *testing.T) {
		plan, err := BuildPlan([]Request{
			{Def: owner("gateway-controller"), Type: components.Postgres, Replicas: 2},
			{Def: sharer("mock-platform-api", "gateway-controller"), Type: components.Postgres, Replicas: 2},
		})
		require.NoError(t, err)
		second, _ := plan.StoreFor("mock-platform-api", 1)
		ownerSecond, _ := plan.StoreFor("gateway-controller", 1)
		require.Equal(t, ownerSecond.ID, second.ID, "sharer #2 must read owner #2's store")
	})

	t.Run("an ambiguous replica pairing is refused rather than guessed", func(t *testing.T) {
		_, err := BuildPlan([]Request{
			{Def: owner("gateway-controller"), Type: components.Postgres, Replicas: 3},
			{Def: sharer("mock-platform-api", "gateway-controller"), Type: components.Postgres, Replicas: 2},
		})
		require.ErrorContains(t, err, "replica counts must match")
	})
}

func TestBuildPlanErrors(t *testing.T) {
	t.Run("a sharer whose owner is absent from the block is caught", func(t *testing.T) {
		_, err := BuildPlan([]Request{
			{Def: sharer("mock-platform-api", "gateway-controller"), Type: components.Postgres},
		})
		require.ErrorContains(t, err, "is not in this block")
	})

	t.Run("an engine mismatch between sharer and owner is caught", func(t *testing.T) {
		_, err := BuildPlan([]Request{
			{Def: owner("gateway-controller"), Type: components.SQLServer},
			{Def: sharer("mock-platform-api", "gateway-controller",
				components.Postgres, components.SQLServer), Type: components.Postgres},
		})
		require.ErrorContains(t, err, "shares")
		require.ErrorContains(t, err, "which is")
	})

	t.Run("an unresolved engine is caught", func(t *testing.T) {
		_, err := BuildPlan([]Request{{Def: owner("gateway-controller"), Type: ""}})
		require.ErrorContains(t, err, "no engine was resolved")
	})

	t.Run("an unsupported engine is caught", func(t *testing.T) {
		_, err := BuildPlan([]Request{
			{Def: owner("gateway-controller", components.Postgres), Type: components.SQLite},
		})
		require.ErrorContains(t, err, `does not support engine "sqlite"`)
	})

	t.Run("a duplicate component in one block is caught", func(t *testing.T) {
		_, err := BuildPlan([]Request{
			{Def: owner("gateway-controller"), Type: components.Postgres},
			{Def: owner("gateway-controller"), Type: components.Postgres},
		})
		require.ErrorContains(t, err, "appears twice")
	})

	t.Run("all problems are reported at once", func(t *testing.T) {
		_, err := BuildPlan([]Request{
			{Def: owner("a", components.Postgres), Type: components.SQLite},
			{Def: sharer("b", "missing"), Type: components.Postgres},
		})
		require.ErrorContains(t, err, "does not support engine")
		require.ErrorContains(t, err, "is not in this block")
	})

	t.Run("database name collisions are rejected", func(t *testing.T) {
		_, err := BuildPlan([]Request{
			{Def: owner("a-b"), Type: components.Postgres},
			{Def: owner("a_b"), Type: components.Postgres},
		})
		require.ErrorContains(t, err, "same database name")
	})
}

func TestRuntimeInputValidation(t *testing.T) {
	t.Run("compose replicas use the normal validation path before Docker access", func(t *testing.T) {
		def := &components.Definition{Name: "stack", Compose: &components.ComposeSpec{}}
		_, err := LaunchCompose(context.Background(), def, &components.ComposeSpec{}, Options{
			Network: &Network{name: "test", block: "block"}, Replicas: 2,
		})
		require.ErrorContains(t, err, "staged path")
	})

	t.Run("staged paths cannot escape their directory", func(t *testing.T) {
		for _, path := range []string{"../secret", "../../secret", "/absolute/path"} {
			require.Error(t, validateStagePath(path), path)
		}
		require.NoError(t, validateStagePath("nested/config.toml"))
	})
}

func TestSQLServerDefinition(t *testing.T) {
	def, err := sqlServerEngine{}.serverDefinition(Credentials{User: "sa", Password: "Aa1!x"}, nil, "")
	require.NoError(t, err)
	require.Equal(t, "mcr.microsoft.com/azure-sql-edge:latest", def.Image.Resolve("arm64"))
	require.Equal(t, "mcr.microsoft.com/mssql/server:2022-latest", def.Image.Resolve("amd64"))
	require.Equal(t, "Aa1!x", def.Env["MSSQL_SA_PASSWORD"])
	require.Equal(t, "Aa1!x", def.Env["SA_PASSWORD"])
}

func TestDatabaseEngineCapabilities(t *testing.T) {
	require.False(t, sqlServerEngine{}.canBootstrapAtStart())
	require.True(t, postgresEngine{}.canBootstrapAtStart())
	require.Equal(t, sqlServerBootAttempts, (sqlServerEngine{}).bootAttempts())
	require.Equal(t, 1, (postgresEngine{}).bootAttempts())
}

func TestGeneratedPasswordSatisfiesEngineRequirements(t *testing.T) {
	for range 20 {
		creds, err := NewCredentials()
		require.NoError(t, err)
		require.Greater(t, len(creds.Password), 8)
		require.True(t, strings.ContainsAny(creds.Password, "abcdefghijklmnopqrstuvwxyz"))
		require.True(t, strings.ContainsAny(creds.Password, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"))
		require.True(t, strings.ContainsAny(creds.Password, "0123456789"))
		require.True(t, strings.ContainsAny(creds.Password, "!"))
		require.NotContains(t, creds.Password, "-")
		require.NotContains(t, creds.Password, "=")
	}
}

func TestProvisionValidation(t *testing.T) {
	t.Run("missing schema files fail before Docker access", func(t *testing.T) {
		gc := owner("gateway-controller", components.Postgres)
		gc.DB.Schema[components.Postgres] = []string{"does/not/exist.sql"}
		_, err := Provision(context.Background(), DatabaseOptions{
			Network:  &Network{name: "test", block: "test"},
			RepoRoot: t.TempDir(), Requests: []Request{{Def: gc, Type: components.Postgres}},
		})
		require.Error(t, err)
		require.ErrorContains(t, err, "does/not/exist.sql")
	})

	t.Run("embedded engines need no server", func(t *testing.T) {
		gc := &components.Definition{
			Name: "gateway-controller", Image: components.ImageRef{Ref: "gc:test"}, Alias: "gateway-controller",
			DB: &components.DBContract{
				Supported:    []components.DBType{components.SQLite},
				SelfMigrates: []components.DBType{components.SQLite},
				Env: func(d components.DSN) map[string]string {
					return map[string]string{"GATEWAY_DB_PATH": d.FilePath}
				},
			},
		}
		p, err := Provision(context.Background(), DatabaseOptions{Requests: []Request{{Def: gc, Type: components.SQLite}}})
		require.NoError(t, err)
		require.Empty(t, p.Servers)
		require.Equal(t, "/app/data/gateway_controller.db",
			p.Env[KeyFor("gateway-controller", 0)]["GATEWAY_DB_PATH"])
	})
}

func TestPlanDeterminism(t *testing.T) {
	requests := []Request{
		{Def: owner("platform-api"), Type: components.Postgres},
		{Def: owner("gateway-controller"), Type: components.SQLServer},
		{Def: owner("api-portal"), Type: components.Postgres},
	}
	first, err := BuildPlan(requests)
	require.NoError(t, err)

	for range 20 {
		again, err := BuildPlan(requests)
		require.NoError(t, err)
		require.Equal(t, first.StoreIDs(), again.StoreIDs())
		require.Equal(t, len(first.Servers), len(again.Servers))
		for i := range first.Servers {
			require.Equal(t, first.Servers[i].Type, again.Servers[i].Type)
			require.Equal(t, first.Servers[i].Stores, again.Servers[i].Stores)
		}
	}
}

func TestDatabaseName(t *testing.T) {
	t.Run("hyphens become underscores", func(t *testing.T) {
		require.Equal(t, "gateway_controller", databaseName("gateway-controller", 0))
	})

	t.Run("replicas are suffixed by position", func(t *testing.T) {
		require.Equal(t, "gateway_controller_2", databaseName("gateway-controller", 1))
	})

	t.Run("a name with no usable characters still yields something legal", func(t *testing.T) {
		require.Equal(t, "store", databaseName("---", 0))
	})

	t.Run("names are deterministic", func(t *testing.T) {
		require.Equal(t, databaseName("platform-api", 0), databaseName("platform-api", 0))
	})
}

func TestLaunchWithRetrySucceedsAfterFailures(t *testing.T) {
	calls := 0
	c, err := launchWithRetry(context.Background(), "sqlserver", 3,
		func(context.Context) (*Container, error) {
			calls++
			if calls < 3 {
				return nil, errors.New("container exited with code 1")
			}
			return &Container{}, nil
		})
	require.NoError(t, err)
	require.NotNil(t, c)
	require.Equal(t, 3, calls)
}

func TestLaunchWithRetryReturnsLastErrorWhenBudgetSpent(t *testing.T) {
	calls := 0
	boom := errors.New("container exited with code 1")
	_, err := launchWithRetry(context.Background(), "sqlserver", 3,
		func(context.Context) (*Container, error) {
			calls++
			return nil, boom
		})
	require.ErrorIs(t, err, boom)
	require.Equal(t, 3, calls)
}

func TestLaunchWithRetrySingleAttemptFailsFast(t *testing.T) {
	calls := 0
	_, err := launchWithRetry(context.Background(), "postgres", 1,
		func(context.Context) (*Container, error) {
			calls++
			return nil, errors.New("boom")
		})
	require.Error(t, err)
	require.Equal(t, 1, calls)
}

func TestLaunchWithRetryStopsOnCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	_, err := launchWithRetry(ctx, "sqlserver", 3,
		func(context.Context) (*Container, error) {
			calls++
			cancel()
			return nil, errors.New("container exited with code 1")
		})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, calls, "a dead run must not keep booting containers")
}

func TestLaunchComposeWithRetrySucceedsAfterFailures(t *testing.T) {
	calls := 0
	stack, err := launchComposeWithRetry(context.Background(), "platform-api", 3,
		func(context.Context) (*ComposeStack, error) {
			calls++
			if calls < 3 {
				return nil, errors.New("container exited with code 2")
			}
			return &ComposeStack{}, nil
		})
	require.NoError(t, err)
	require.NotNil(t, stack)
	require.Equal(t, 3, calls)
}

func TestLaunchComposeWithRetryReturnsLastErrorWhenBudgetSpent(t *testing.T) {
	calls := 0
	boom := errors.New("container exited with code 2")
	_, err := launchComposeWithRetry(context.Background(), "platform-api", 3,
		func(context.Context) (*ComposeStack, error) {
			calls++
			return nil, boom
		})
	require.ErrorIs(t, err, boom)
	require.Equal(t, 3, calls)
}

func TestLaunchComposeWithRetrySingleAttemptFailsFast(t *testing.T) {
	calls := 0
	_, err := launchComposeWithRetry(context.Background(), "gateway", 1,
		func(context.Context) (*ComposeStack, error) {
			calls++
			return nil, errors.New("boom")
		})
	require.Error(t, err)
	require.Equal(t, 1, calls)
}

func TestLaunchComposeWithRetryStopsOnCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	_, err := launchComposeWithRetry(ctx, "platform-api", 3,
		func(context.Context) (*ComposeStack, error) {
			calls++
			cancel()
			return nil, errors.New("container exited with code 2")
		})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, calls, "a dead run must not keep booting stacks")
}

func TestEngineBootAttempts(t *testing.T) {
	require.Equal(t, 3, sqlServerEngine{}.bootAttempts(),
		"sqlserver retries: the arm64 SQL Edge translator crash is probabilistic")
	require.Equal(t, 1, postgresEngine{}.bootAttempts(),
		"postgres fails fast: it has no known probabilistic boot crash")
}

type probeFunc func(ctx context.Context, url string) (int, error)

func (f probeFunc) Probe(ctx context.Context, url string) (int, error) { return f(ctx, url) }

func healthyDef(timeout, interval time.Duration) *components.Definition {
	return &components.Definition{
		Name:  "gateway-controller",
		Image: components.ImageRef{Ref: "gc:test"},
		Alias: "gateway-controller",
		Endpoints: []components.Endpoint{
			{Name: "admin", Port: 9092, Scheme: "http", AwaitListening: true},
		},
		Health: &components.HealthCheck{
			Endpoint: "admin", Path: "/api/admin/v1/health",
			ExpectStatus: 200, Timeout: timeout, Interval: interval,
		},
	}
}

func instanceFor(t *testing.T, def *components.Definition) *components.Instance {
	t.Helper()
	inst, err := components.NewInstance(def, 0, 1, "127.0.0.1", map[int]int{9092: 49200})
	require.NoError(t, err)
	return inst
}

func TestAwaitHealthy(t *testing.T) {
	t.Run("a component with no health check is ready at started", func(t *testing.T) {
		def := healthyDef(time.Second, 10*time.Millisecond)
		def.Health = nil
		require.NoError(t, AwaitHealthy(context.Background(), instanceFor(t, def), probeFunc(
			func(context.Context, string) (int, error) {
				t.Fatal("should not probe a component with no health check")
				return 0, nil
			})))
	})

	t.Run("passes as soon as the declared status appears", func(t *testing.T) {
		def := healthyDef(2*time.Second, 10*time.Millisecond)
		var calls atomic.Int32
		err := AwaitHealthy(context.Background(), instanceFor(t, def), probeFunc(
			func(context.Context, string) (int, error) {
				if calls.Add(1) < 3 {
					return 0, errors.New("connection refused")
				}
				return 200, nil
			}))
		require.NoError(t, err)
		require.EqualValues(t, 3, calls.Load(), "should stop probing once ready")
	})

	t.Run("probes the endpoint URL joined with the health path", func(t *testing.T) {
		def := healthyDef(time.Second, 10*time.Millisecond)
		var seen string
		require.NoError(t, AwaitHealthy(context.Background(), instanceFor(t, def), probeFunc(
			func(_ context.Context, url string) (int, error) {
				seen = url
				return 200, nil
			})))
		require.Equal(t, "http://127.0.0.1:49200/api/admin/v1/health", seen)
	})

	t.Run("a listening-but-never-ready component fails rather than passing", func(t *testing.T) {
		def := healthyDef(120*time.Millisecond, 20*time.Millisecond)
		err := AwaitHealthy(context.Background(), instanceFor(t, def), probeFunc(
			func(context.Context, string) (int, error) { return 503, nil }))
		require.Error(t, err)
		require.ErrorContains(t, err, "did not become healthy")
		require.ErrorContains(t, err, "last status 503 (wanted 200)")
		require.ErrorContains(t, err, "partial boot")
	})

	t.Run("never answering is distinguished from answering wrongly", func(t *testing.T) {
		def := healthyDef(120*time.Millisecond, 20*time.Millisecond)
		err := AwaitHealthy(context.Background(), instanceFor(t, def), probeFunc(
			func(context.Context, string) (int, error) { return 0, errors.New("dial tcp: refused") }))
		require.ErrorContains(t, err, "last error: dial tcp: refused")
		require.NotContains(t, err.Error(), "last status")
	})

	t.Run("the failure names the URL and the attempt count", func(t *testing.T) {
		def := healthyDef(100*time.Millisecond, 20*time.Millisecond)
		err := AwaitHealthy(context.Background(), instanceFor(t, def), probeFunc(
			func(context.Context, string) (int, error) { return 500, nil }))
		require.ErrorContains(t, err, "http://127.0.0.1:49200/api/admin/v1/health")
		require.ErrorContains(t, err, "time(s)")
		require.ErrorContains(t, err, "gateway-controller")
	})

	t.Run("cancellation stops promptly instead of burning the window", func(t *testing.T) {
		def := healthyDef(30*time.Second, 10*time.Millisecond)
		ctx, cancel := context.WithCancel(context.Background())
		start := time.Now()
		err := AwaitHealthy(ctx, instanceFor(t, def), probeFunc(
			func(context.Context, string) (int, error) {
				cancel()
				return 503, nil
			}))
		require.ErrorIs(t, err, context.Canceled)
		require.Less(t, time.Since(start), 5*time.Second, "should not wait out the 30s budget")
	})

	t.Run("bounds an injected prober by the health deadline", func(t *testing.T) {
		def := healthyDef(100*time.Millisecond, 10*time.Millisecond)
		var probeErr error
		err := AwaitHealthy(context.Background(), instanceFor(t, def), probeFunc(
			func(ctx context.Context, _ string) (int, error) {
				<-ctx.Done()
				probeErr = ctx.Err()
				return 0, probeErr
			}))
		require.Error(t, err)
		require.ErrorIs(t, probeErr, context.DeadlineExceeded)
	})

	t.Run("an unresolvable health endpoint is reported clearly", func(t *testing.T) {
		def := healthyDef(time.Second, 10*time.Millisecond)
		def.Health.Endpoint = "does-not-exist"
		err := AwaitHealthy(context.Background(), instanceFor(t, def), nil)
		require.ErrorContains(t, err, `no endpoint "does-not-exist"`)
	})
}

func TestHTTPProber(t *testing.T) {
	t.Run("reports the observed status", func(t *testing.T) {
		srv := newTestHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		}), false)

		code, err := NewHTTPProber(time.Second).Probe(context.Background(), srv.URL)
		require.NoError(t, err)
		require.Equal(t, http.StatusTeapot, code)
	})

	t.Run("rejects an untrusted self-signed certificate", func(t *testing.T) {
		srv := newTestHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}), true)

		_, err := NewHTTPProber(time.Second).Probe(context.Background(), srv.URL)
		require.Error(t, err)
	})

	t.Run("a dead address is an error, not a status", func(t *testing.T) {
		_, err := NewHTTPProber(500*time.Millisecond).Probe(context.Background(), "http://127.0.0.1:1/health")
		require.Error(t, err)
	})
}

func TestReadAllString(t *testing.T) {
	t.Run("preserves output within the limit", func(t *testing.T) {
		want := "complete output"
		got, err := readAllString(strings.NewReader(want))
		require.NoError(t, err)
		require.Equal(t, want, got)
	})

	t.Run("reports and truncates output over the limit", func(t *testing.T) {
		input := bytes.Repeat([]byte{'x'}, int(maxOutputBytes)+1)
		got, err := readAllString(bytes.NewReader(input))
		require.ErrorContains(t, err, "output exceeds the 1048576-byte limit")
		require.Len(t, got, int(maxOutputBytes))
	})
}

func TestReadLimitedStringKeepsAWholeLogOverTheOutputLimit(t *testing.T) {
	input := bytes.Repeat([]byte{'x'}, int(maxOutputBytes)*2)
	got, err := readLimitedString(bytes.NewReader(input), maxLogBytes)
	require.NoError(t, err)
	require.Len(t, got, len(input))
}

func TestCopyFileFromContainerEnforcesFileSizeLimit(t *testing.T) {
	oldLimit := maxComponentDBFileBytes
	maxComponentDBFileBytes = 4
	t.Cleanup(func() { maxComponentDBFileBytes = oldLimit })

	data, err := readComponentDBFile(strings.NewReader("okay"))
	require.NoError(t, err)
	require.Equal(t, []byte("okay"), data)

	data, err = readComponentDBFile(strings.NewReader("too-large"))
	require.Nil(t, data)
	require.ErrorContains(t, err, "file exceeds the 4-byte limit")
}

func TestPhaseString(t *testing.T) {
	require.Equal(t, "started", PhaseStarted.String())
	require.Equal(t, "healthy", PhaseHealthy.String())
	require.Equal(t, "schema-applied", PhaseSchemaApplied.String())
	require.Less(t, int(PhaseStarted), int(PhaseHealthy))
	require.Less(t, int(PhaseHealthy), int(PhaseSchemaApplied))
}

func TestPostgresDSN(t *testing.T) {
	got := postgresDSN("127.0.0.1", 54321, Credentials{User: "apip_it", Password: "Aa1!p@ss/word"}, "apip_test")
	require.Equal(t, "postgres://apip_it:Aa1%21p%40ss%2Fword@127.0.0.1:54321/apip_test?sslmode=disable", got)
}

// TestIsNotFoundMatchesDockerNotFoundErrors pins the upstream convention isNotFound relies
// on: the Docker client marks a missing object with a NotFound method rather than a
// comparable sentinel. DistributionInspect returns that error for an empty reference
// without contacting a daemon, so this asserts the real type, not a local stand-in.
func TestIsNotFoundMatchesDockerNotFoundErrors(t *testing.T) {
	docker, err := client.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = docker.Close() })

	_, err = docker.DistributionInspect(context.Background(), "", client.DistributionInspectOptions{})

	require.Error(t, err)
	require.True(t, isNotFound(err),
		"the Docker client no longer marks a missing object with NotFound(); a checkpointed WAL sidecar would now fail the snapshot")
	require.True(t, isNotFound(fmt.Errorf("copying %q: %w", "/app/data/x.db-wal", err)),
		"isNotFound must match through the wrapping copyContainerFile applies")
}

// TestIsNotFoundMatchesADaemonNotFoundResponse asks the Docker client for a file through a
// daemon that answers 404, as the archive endpoint does for a WAL sidecar that has been
// checkpointed away. The client gives that error no NotFound method, only the daemon's message.
func TestIsNotFoundMatchesADaemonNotFoundResponse(t *testing.T) {
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Could not find the file /app/data/x.db-wal in container c"}`))
	}))
	t.Cleanup(daemon.Close)
	docker, err := client.New(client.WithHost("tcp://" + strings.TrimPrefix(daemon.URL, "http://")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = docker.Close() })

	_, err = docker.CopyFromContainer(context.Background(), "c", client.CopyFromContainerOptions{SourcePath: "/app/data/x.db-wal"})

	require.Error(t, err)
	require.True(t, isNotFound(err), "a daemon 404 is not recognised as a missing file: %v", err)
	require.True(t, isNotFound(fmt.Errorf("runtime: copying %q: %w", "/app/data/x.db-wal", err)))
}

// TestIsNotFoundRejectsCopyFailures keeps every non-absence failure fatal: treating one as an
// absent sidecar would open a database missing the commits still held in its WAL.
func TestIsNotFoundRejectsCopyFailures(t *testing.T) {
	require.False(t, isNotFound(nil))
	require.False(t, isNotFound(errors.New("runtime: copying \"/app/data/x.db-wal\": connection refused")))
	require.False(t, isNotFound(fmt.Errorf("file exceeds the %d-byte limit", 1024)))
	require.False(t, isNotFound(fmt.Errorf("wrapped: %w", errors.New("permission denied"))))
	require.False(t, isNotFound(errors.New("No such container: c")))
}

func TestContainedSourceAcceptsFilesInsideTheRepository(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "catalog", "docker-compose.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte("services: {}\n"), 0o644))

	resolved, err := containedSource(root, file)

	require.NoError(t, err)
	require.FileExists(t, resolved)
}

// A symlinked checkout must still stage: both sides resolve into the same namespace.
func TestContainedSourceAcceptsASymlinkedRepositoryRoot(t *testing.T) {
	real := t.TempDir()
	file := filepath.Join(real, "compose.yaml")
	require.NoError(t, os.WriteFile(file, []byte("services: {}\n"), 0o644))
	link := filepath.Join(t.TempDir(), "checkout")
	require.NoError(t, os.Symlink(real, link))

	resolved, err := containedSource(link, filepath.Join(link, "compose.yaml"))

	require.NoError(t, err)
	require.FileExists(t, resolved)
}

func TestContainedSourceRejectsSourcesResolvingOutsideTheRepository(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.yaml")
	require.NoError(t, os.WriteFile(outside, []byte("secret\n"), 0o600))

	t.Run("symlink escaping the root", func(t *testing.T) {
		link := filepath.Join(root, "escape.yaml")
		require.NoError(t, os.Symlink(outside, link))

		_, err := containedSource(root, link)

		require.ErrorContains(t, err, "resolves outside the repository")
	})

	t.Run("absolute source outside the root", func(t *testing.T) {
		_, err := containedSource(root, outside)

		require.ErrorContains(t, err, "resolves outside the repository")
	})

	t.Run("sibling directory sharing a prefix", func(t *testing.T) {
		sibling := root + "-other"
		require.NoError(t, os.MkdirAll(sibling, 0o755))
		t.Cleanup(func() { _ = os.RemoveAll(sibling) })
		file := filepath.Join(sibling, "compose.yaml")
		require.NoError(t, os.WriteFile(file, []byte("services: {}\n"), 0o644))

		_, err := containedSource(root, file)

		require.ErrorContains(t, err, "resolves outside the repository")
	})
}

func TestContainedSourceSkipsTheCheckWithoutARepositoryRoot(t *testing.T) {
	resolved, err := containedSource("", "/anywhere/compose.yaml")

	require.NoError(t, err)
	require.Equal(t, "/anywhere/compose.yaml", resolved)
}

// A stack that names ${BLOCK} cannot be staged without its block's partition: Compose would
// otherwise fill the name in from its own environment, or leave it empty.
func TestStagingAStackThatNamesBLOCKNeedsThePartition(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	gateway := platformgateway.PlatformGateway()
	network := &Network{name: "apip-net", block: "a network label"}

	_, err := stageComposeFiles(gateway, gateway.Compose, t.TempDir(),
		composeSubstitutions(gateway.Compose, Options{Network: network}, ""))
	require.ErrorContains(t, err, "${BLOCK}")

	dir, err := stageComposeFiles(gateway, gateway.Compose, t.TempDir(),
		composeSubstitutions(gateway.Compose, Options{Network: network, Partition: "azure-authentication-sqlite"}, ""))
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	staged, err := os.ReadFile(filepath.Join(dir, gateway.Compose.StagingName()))
	require.NoError(t, err)
	require.Contains(t, string(staged), "https://testbench:3029/azure-authentication-sqlite/msi/token")
	require.NotContains(t, string(staged), "${BLOCK}")
}

// A stack that doesn't name ${BLOCK} needs no partition.
func TestInterpolateStagedFileNeedsNoPartitionWithoutBLOCK(t *testing.T) {
	path := filepath.Join(t.TempDir(), "docker-compose.yaml")
	require.NoError(t, os.WriteFile(path, []byte("image: ${IMAGE}\n"), 0o644))
	require.NoError(t, interpolateStagedFile(path, map[string]string{"IMAGE": "img:1", components.VarBlock: ""}))
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "image: img:1\n", string(got))
}

// A project that imports the framework has no api-platform checkout, so the gateway stack must
// stage from the framework's embedded copies and generated key material alone.
func TestStageComposeFilesStagesTheGatewayWithoutACheckout(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	definition := platformgateway.PlatformGateway()

	dir, err := stageComposeFiles(definition, definition.Compose, t.TempDir(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	for _, name := range []string{
		definition.Compose.StagingName(),
		"aesgcm-keys/default-aesgcm256-v1.bin",
		"listener-certs/default-listener.crt",
		"listener-certs/default-listener.key",
		"certificates/default-listener.crt",
		"llm-pricing/model_prices.json",
	} {
		require.FileExists(t, filepath.Join(dir, filepath.FromSlash(name)))
	}
	key, err := os.ReadFile(filepath.Join(dir, "aesgcm-keys", "default-aesgcm256-v1.bin"))
	require.NoError(t, err)
	require.Len(t, key, 32)
}

// A generated file mount is sent to the container from memory; a host-path mount is read from
// disk.
func TestResolveFilesSendsGeneratedContentFromMemory(t *testing.T) {
	definition := &components.Definition{
		Name: "gateway-controller",
		Files: []components.FileMount{
			{Content: []byte("generated"), ContainerPath: "/app/key", Mode: 0o600},
			{HostPath: "host/file", ContainerPath: "/app/file"},
		},
	}

	files, err := resolveFiles(definition, Options{RepoRoot: "/workspace"})

	require.NoError(t, err)
	require.Len(t, files, 2)
	require.Empty(t, files[0].HostFilePath)
	require.NotNil(t, files[0].Reader)
	require.Equal(t, int64(0o600), files[0].FileMode)
	require.Equal(t, filepath.Join("/workspace", "host", "file"), files[1].HostFilePath)
	require.Nil(t, files[1].Reader)
}

// A file the workspace holds wins over the embedded copy, so a run inside a checkout reads
// the live source.
func TestStageComposeFilesPrefersTheWorkspaceCopy(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	workspace := t.TempDir()
	live := filepath.Join(workspace, "gateway", "configs", "llm-pricing", "model_prices.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(live), 0o755))
	require.NoError(t, os.WriteFile(live, []byte(`{"live":true}`), 0o644))
	spec := &components.ComposeSpec{
		ComposeFile: "tests/framework/core/catalog/platformgateway/docker-compose.yaml",
		StagedFiles: map[string]string{"llm-pricing/model_prices.json": "gateway/configs/llm-pricing/model_prices.json"},
	}

	dir, err := stageComposeFiles(&components.Definition{Name: "platform-gateway"}, spec, workspace, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	content, err := os.ReadFile(filepath.Join(dir, "llm-pricing", "model_prices.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"live":true}`, string(content))
}

// The embedded directory is trusted only for files the framework carries; a source that
// resolves outside both the workspace and the embedded tree is still refused.
func TestContainedSourceStillRefusesFilesOutsideTheWorkspaceAndEmbeddedTree(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(outside, []byte("x"), 0o644))

	_, err := containedSource(workspace, outside)

	require.ErrorContains(t, err, "resolves outside the repository")
}

// A schema the workspace does not hold is read from the framework's embedded snapshot.
func TestResolveDDLFallsBackToTheEmbeddedSchema(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)

	for _, engine := range []string{"postgres", "sqlserver"} {
		ddl := "gateway/gateway-controller/pkg/storage/gateway-controller-db." + engine + ".sql"

		content, err := os.ReadFile(resolveDDL(t.TempDir(), ddl))

		require.NoError(t, err, engine)
		require.Contains(t, strings.ToUpper(string(content)), "CREATE TABLE", engine)
	}
}

// Each replica must provision under its own identity; sharing one would hand every instance
// the same credentials.
func TestProvisionedByDistinguishesReplicas(t *testing.T) {
	var mu sync.Mutex
	var dependents []string
	provider := &components.Definition{
		Name: "platform-api",
		Provisions: func(_ context.Context, _ *components.Instance, dependent string) (map[string]string, error) {
			mu.Lock()
			defer mu.Unlock()
			dependents = append(dependents, dependent)
			return map[string]string{"TOKEN": "for-" + dependent}, nil
		},
	}
	topo := &Topology{}
	require.NoError(t, topo.runProvisioner(context.Background(), provider, &components.Instance{}, "platform-api"))

	first, err := topo.provisionedBy(context.Background(), "platform-api", components.Label("gateway", 0, 2))
	require.NoError(t, err)
	second, err := topo.provisionedBy(context.Background(), "platform-api", components.Label("gateway", 1, 2))
	require.NoError(t, err)

	require.Equal(t, "for-gateway#1", first["TOKEN"])
	require.Equal(t, "for-gateway#2", second["TOKEN"])
	require.Equal(t, []string{"gateway#1", "gateway#2"}, dependents)
}

// A single-replica component keeps the bare name, so the change is inert at replicas == 1.
func TestProvisionedBySingleReplicaUsesTheComponentName(t *testing.T) {
	var dependents []string
	provider := &components.Definition{
		Name: "platform-api",
		Provisions: func(_ context.Context, _ *components.Instance, dependent string) (map[string]string, error) {
			dependents = append(dependents, dependent)
			return map[string]string{"TOKEN": "for-" + dependent}, nil
		},
	}
	topo := &Topology{}
	require.NoError(t, topo.runProvisioner(context.Background(), provider, &components.Instance{}, "platform-api"))

	values, err := topo.provisionedBy(context.Background(), "platform-api", components.Label("gateway", 0, 1))

	require.NoError(t, err)
	require.Equal(t, "for-gateway", values["TOKEN"])
	require.Equal(t, []string{"gateway"}, dependents)
}

// A relative repository root must still accept its own files: EvalSymlinks leaves a relative
// path relative, so "." would never prefix the cleaned path of a file beneath it.
func TestContainedSourceAcceptsARelativeRepositoryRoot(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "catalog"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "catalog", "docker-compose.yaml"),
		[]byte("services: {}\n"), 0o644))
	restore, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(root))
	t.Cleanup(func() { _ = os.Chdir(restore) })

	for _, relative := range []string{".", "./"} {
		t.Run("root "+relative, func(t *testing.T) {
			resolved, err := containedSource(relative, filepath.Join(relative, "catalog", "docker-compose.yaml"))

			require.NoError(t, err)
			require.True(t, filepath.IsAbs(resolved))
			require.FileExists(t, resolved)
		})
	}
}

// Escapes must stay rejected when the root is relative, not just when it is absolute.
func TestContainedSourceRejectsEscapesFromARelativeRepositoryRoot(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.yaml")
	require.NoError(t, os.WriteFile(outside, []byte("secret\n"), 0o600))
	root := t.TempDir()
	restore, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(root))
	t.Cleanup(func() { _ = os.Chdir(restore) })

	_, err = containedSource(".", outside)

	require.ErrorContains(t, err, "resolves outside the repository")
}

// A nil sink means the run is not collecting container output at all; a shared component
// must then start uncaptured rather than fail.
func TestSharedLogWriterWithoutASinkIsNil(t *testing.T) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	require.Nil(t, sharedLogWriter("testbench", nil))
}

// The writer is opened once and reused, so a component attached to many blocks keeps one
// file for the whole run instead of rebinding to whichever block started it.
func TestSharedLogWriterIsOpenedOnceAndReused(t *testing.T) {
	defer CloseSharedLogs()
	sink, err := logcapture.NewSink(t.TempDir())
	require.NoError(t, err)

	sharedMu.Lock()
	first := sharedLogWriter("testbench", sink)
	second := sharedLogWriter("testbench", sink)
	sharedMu.Unlock()

	require.NotNil(t, first)
	require.Same(t, first, second)

	path, err := sink.SharedFileFor("testbench")
	require.NoError(t, err)
	require.FileExists(t, path)
}

func TestCloseSharedLogsReleasesEveryWriter(t *testing.T) {
	sink, err := logcapture.NewSink(t.TempDir())
	require.NoError(t, err)

	sharedMu.Lock()
	require.NotNil(t, sharedLogWriter("testbench", sink))
	sharedMu.Unlock()

	CloseSharedLogs()

	sharedMu.Lock()
	remaining := len(sharedLogs)
	sharedMu.Unlock()
	require.Zero(t, remaining)
}

func TestDatabaseServerResolvesTheBlockServer(t *testing.T) {
	postgres := &Container{}
	block := &topology.ResolvedBlock{Name: "health"}

	tests := []struct {
		name    string
		topo    *Topology
		engine  components.DBType
		want    *Container
		wantErr string
	}{
		{name: "nil topology", topo: nil, engine: components.Postgres,
			wantErr: "block has no provisioned storage"},
		{name: "no storage", topo: &Topology{Block: block}, engine: components.Postgres,
			wantErr: "block has no provisioned storage"},
		{name: "no servers", topo: &Topology{Block: block, Storage: &Provisioned{}}, engine: components.Postgres,
			wantErr: `no "postgres" database server is running in block "health"; it runs []`},
		{name: "embedded engine has no server",
			topo:    &Topology{Block: block, Storage: &Provisioned{Servers: map[components.DBType]*Container{components.Postgres: postgres}}},
			engine:  components.SQLite,
			wantErr: `no "sqlite" database server is running in block "health"; it runs [postgres]`},
		{name: "nil server entry is not running",
			topo: &Topology{Storage: &Provisioned{Servers: map[components.DBType]*Container{
				components.Postgres: nil, components.SQLServer: {},
			}}},
			engine:  components.Postgres,
			wantErr: `no "postgres" database server is running in block "<unknown>"; it runs [sqlserver]`},
		{name: "running server",
			topo:   &Topology{Block: block, Storage: &Provisioned{Servers: map[components.DBType]*Container{components.Postgres: postgres}}},
			engine: components.Postgres, want: postgres},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := tt.topo.DatabaseServer(tt.engine)
			if tt.wantErr != "" {
				require.EqualError(t, err, "runtime: "+tt.wantErr)
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			require.Same(t, tt.want, got)
		})
	}
}

func TestContainerLifecycleControlsRequireAContainer(t *testing.T) {
	ctx := context.Background()
	for _, c := range []*Container{nil, {}} {
		require.EqualError(t, c.Halt(ctx), "runtime: no container to halt")
		require.EqualError(t, c.Resume(ctx), "runtime: no container to resume")
		require.EqualError(t, c.Pause(ctx), "runtime: no container to pause")
		require.EqualError(t, c.Unpause(ctx), "runtime: no container to unpause")
	}
}

func pipeNonblock(t *testing.T, f *os.File) bool {
	t.Helper()
	raw, err := f.SyscallConn()
	require.NoError(t, err)
	var flags uintptr
	var errno syscall.Errno
	require.NoError(t, raw.Control(func(fd uintptr) {
		flags, _, errno = syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0)
	}))
	require.Zero(t, errno)
	return flags&syscall.O_NONBLOCK != 0
}

func TestFlushRunnerOutputRestoresABlockingPipe(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer r.Close()
	defer w.Close()
	require.True(t, pipeNonblock(t, w), "precondition: the os.Pipe write end is non-blocking")
	require.NoError(t, flushRunnerOutput(w, "block/runner", bytes.NewBufferString("report")))
	require.False(t, pipeNonblock(t, w), "flushRunnerOutput must restore blocking mode")
}

// A compose stack's staged files are filled with ${BLOCK}, the block's testbench partition the
// options carry, so a service can address a block-partitioned testbench route the way a config
// overlay does. Neither the definition nor the options' env can override it.
func TestComposeSubstitutionsCarryTheBlockPartition(t *testing.T) {
	spec := &components.ComposeSpec{Env: map[string]string{"IMAGE": "img:1", components.VarBlock: "spoofed"}}
	opts := Options{
		Network:   &Network{name: "apip-net", block: "a network label that is not the partition"},
		Partition: "azure-authentication-sqlite",
		Env:       map[string]string{"EXTRA": "x", components.VarBlock: "spoofed"},
	}

	got := composeSubstitutions(spec, opts, "-2")

	require.Equal(t, "apip-net", got[EnvComposeNetwork])
	require.Equal(t, "-2", got[EnvInstanceSuffix])
	require.Equal(t, "img:1", got["IMAGE"])
	require.Equal(t, "x", got["EXTRA"])
	require.Equal(t, "azure-authentication-sqlite", got[components.VarBlock])
}

// fakeExitContainer stands in for a Docker container in the teardown-warning tests: it records
// whether it runs, its exit code and the exit time of its latest execution, and can fail
// chosen State reads.
type fakeExitContainer struct {
	testcontainers.Container
	running    bool
	exitCode   int
	finishedAt string
	executions int
	// startErr fails Start; startRuns says whether a new execution began (and exited) first,
	// as when a readiness hook fails after Docker started the container.
	startErr  error
	startRuns bool
	// failReads lists the State calls, counted from 1, that fail.
	failReads map[int]bool
	reads     int
}

func (f *fakeExitContainer) State(context.Context) (*dockercontainer.State, error) {
	f.reads++
	if f.failReads[f.reads] {
		return nil, errors.New("docker did not answer")
	}
	status := "exited"
	if f.running {
		status = "running"
	}
	return &dockercontainer.State{Status: dockercontainer.ContainerState(status), Running: f.running, ExitCode: f.exitCode, FinishedAt: f.finishedAt}, nil
}

// Stop stops a running container and, like Docker, does nothing to one that already exited.
func (f *fakeExitContainer) Stop(context.Context, *time.Duration) error {
	if f.running {
		f.running = false
		f.executions++
		f.finishedAt = fmt.Sprintf("stopped-%d", f.executions)
	}
	return nil
}

func (f *fakeExitContainer) Start(context.Context) error {
	if f.startErr != nil && !f.startRuns {
		return f.startErr
	}
	f.executions++
	f.running = f.startErr == nil
	if !f.running {
		f.finishedAt = fmt.Sprintf("exited-after-start-%d", f.executions)
	}
	return f.startErr
}

func (f *fakeExitContainer) Terminate(context.Context, ...testcontainers.TerminateOption) error {
	return nil
}

// exitWarnings runs fn with slog captured and returns how many teardown warnings it logged.
func exitWarnings(t *testing.T, fn func()) int {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	fn()
	return strings.Count(logs.String(), "container had exited before teardown")
}

func newFakeExitContainer(f *fakeExitContainer) *Container {
	return &Container{container: f, def: &components.Definition{Name: "fake"}}
}

func TestHaltReportsAContainerThatHadAlreadyExited(t *testing.T) {
	ctx := context.Background()
	c := newFakeExitContainer(&fakeExitContainer{running: false, exitCode: 137, finishedAt: "crashed"})
	require.Equal(t, 1, exitWarnings(t, func() {
		require.NoError(t, c.Halt(ctx))
		require.NoError(t, c.Stop(ctx))
	}), "the exit before Halt is reported once, and not again at teardown")
}

func TestHaltedContainerIsNotReportedAtTeardown(t *testing.T) {
	ctx := context.Background()
	c := newFakeExitContainer(&fakeExitContainer{running: true})
	require.Equal(t, 0, exitWarnings(t, func() {
		require.NoError(t, c.Halt(ctx))
		require.NoError(t, c.Halt(ctx))
		require.NoError(t, c.Stop(ctx))
	}))
}

func TestResumeThatFailsBeforeStartingKeepsTheHalt(t *testing.T) {
	ctx := context.Background()
	f := &fakeExitContainer{running: true}
	c := newFakeExitContainer(f)
	require.Equal(t, 0, exitWarnings(t, func() {
		require.NoError(t, c.Halt(ctx))
		f.startErr = errors.New("docker refused the start")
		require.Error(t, c.Resume(ctx))
		require.NoError(t, c.Stop(ctx))
	}))
}

func TestResumeThatFailsAfterStartingIsReportedWhenItExits(t *testing.T) {
	ctx := context.Background()
	f := &fakeExitContainer{running: true}
	c := newFakeExitContainer(f)
	require.Equal(t, 1, exitWarnings(t, func() {
		require.NoError(t, c.Halt(ctx))
		f.startErr, f.startRuns, f.exitCode = errors.New("readiness failed"), true, 1
		require.Error(t, c.Resume(ctx))
		require.NoError(t, c.Stop(ctx))
	}))
}

func TestResumedContainerThatLaterExitsIsReported(t *testing.T) {
	ctx := context.Background()
	f := &fakeExitContainer{running: true}
	c := newFakeExitContainer(f)
	require.Equal(t, 1, exitWarnings(t, func() {
		require.NoError(t, c.Halt(ctx))
		require.NoError(t, c.Resume(ctx))
		f.running, f.exitCode, f.finishedAt = false, 2, "crashed-after-resume"
		require.NoError(t, c.Stop(ctx))
	}))
}

// A deliberate stop whose exit time could not be read records nothing, so the stopped container
// is reported at teardown rather than possibly hiding an exit of its own.
func TestDeliberateStopWithAnUnreadableExitTimeIsReported(t *testing.T) {
	ctx := context.Background()
	// Halt reads the state before stopping (read 1) and after (read 2); read 2 fails.
	c := newFakeExitContainer(&fakeExitContainer{running: true, failReads: map[int]bool{2: true}})
	require.Equal(t, 1, exitWarnings(t, func() {
		require.NoError(t, c.Halt(ctx))
		require.NoError(t, c.Stop(ctx))
	}))
}

func TestUnreadableStateAtTeardownIsNotReported(t *testing.T) {
	ctx := context.Background()
	c := newFakeExitContainer(&fakeExitContainer{running: false, exitCode: 1, finishedAt: "crashed", failReads: map[int]bool{1: true}})
	require.Equal(t, 0, exitWarnings(t, func() {
		require.NoError(t, c.Stop(ctx))
	}))
}

// When the state before a deliberate stop cannot be read, an exit that had already happened is
// not recorded as deliberate, so teardown still reports it.
func TestHaltOfAnExitedContainerWithAnUnreadableStateIsReported(t *testing.T) {
	ctx := context.Background()
	// Halt's read before stopping (read 1) fails; the container had already crashed.
	c := newFakeExitContainer(&fakeExitContainer{running: false, exitCode: 137, finishedAt: "crashed", failReads: map[int]bool{1: true}})
	require.Equal(t, 1, exitWarnings(t, func() {
		require.NoError(t, c.Halt(ctx))
		require.NoError(t, c.Stop(ctx))
	}))
}

// A second deliberate stop whose state before it cannot be read keeps the first stop's record, so
// a container still stopped from that first stop is not reported.
func TestRepeatedHaltWithAnUnreadableStateKeepsTheEarlierStop(t *testing.T) {
	ctx := context.Background()
	// The first Halt reads the state before (read 1) and after (read 2) stopping; the second
	// Halt's read before stopping (read 3) fails.
	c := newFakeExitContainer(&fakeExitContainer{running: true, failReads: map[int]bool{3: true}})
	require.Equal(t, 0, exitWarnings(t, func() {
		require.NoError(t, c.Halt(ctx))
		require.NoError(t, c.Halt(ctx))
		require.NoError(t, c.Stop(ctx))
	}))
}

// A single container carries its definition's extra aliases next to its alias; a replica of a
// set carries only its own suffixed alias.
func TestNetworkAliases(t *testing.T) {
	def := &components.Definition{Name: "testbench", Alias: "testbench", ExtraAliases: []string{"env-dev.testbench"}}
	if got := networkAliases(def, "testbench", 1); len(got) != 2 || got[0] != "testbench" || got[1] != "env-dev.testbench" {
		t.Fatalf("single replica: %v", got)
	}
	if got := networkAliases(def, "testbench-2", 3); len(got) != 1 || got[0] != "testbench-2" {
		t.Fatalf("replica set: %v", got)
	}
}
