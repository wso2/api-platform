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

package ui_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/wso2/api-platform/tests/framework/core/actor"
	frameworkbuilder "github.com/wso2/api-platform/tests/framework/core/builder"
	"github.com/wso2/api-platform/tests/framework/core/catalog"
	"github.com/wso2/api-platform/tests/framework/core/catalog/platformapi"
	"github.com/wso2/api-platform/tests/framework/core/catalog/shared"
	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/components"
	"github.com/wso2/api-platform/tests/framework/core/coverage"
	"github.com/wso2/api-platform/tests/framework/core/logcapture"
	frameworkruntime "github.com/wso2/api-platform/tests/framework/core/runtime"
	"github.com/wso2/api-platform/tests/framework/core/topology"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/suites/ui/steps"
	apiportalsteps "github.com/wso2/api-platform/tests/framework/suites/ui/steps/apiportal"
	"github.com/wso2/api-platform/tests/framework/suites/ui/steps/managementportal"
)

var selection topology.Selection

// logsEnabled turns on combined per-block container log capture (-logs). It is not part
// of Selection because, unlike -coverage, it does not change which images are built or
// how the suite is narrowed — only whether container output is collected at run time.
var logsEnabled bool

func TestMain(m *testing.M) {
	selection.Flags(flag.CommandLine)
	flag.BoolVar(&logsEnabled, "logs", false,
		"capture every block's combined container output to files under IT_LOG_OUT")
	flag.Parse()

	coverageMode := "false"
	if selection.Coverage {
		coverageMode = "true"
	}
	if err := os.Setenv(shared.EnvCoverageMode, coverageMode); err != nil {
		fmt.Fprintln(os.Stderr, "setting coverage mode:", err)
		os.Exit(1)
	}

	// The workspace lists only AI gateways; register this suite's real gateway as one so
	// providers deploy to it.
	if err := os.Setenv(shared.EnvGatewayFunctionalityType, "ai"); err != nil {
		fmt.Fprintln(os.Stderr, "setting gateway functionality type:", err)
		os.Exit(1)
	}

	// See the gateway suite's TestMain: the parallel budget must be settled before m.Run.
	if blocks, runners, ok := suiteShape(); ok {
		if to, raised := frameworkruntime.EnsureParallelBudget(blocks, runners); raised {
			fmt.Fprintln(os.Stderr, frameworkruntime.ParallelBudgetNotice(runtime.GOMAXPROCS(0), to))
		}
	}

	code := m.Run()
	// Shared components outlive every block and are reaped at process exit, so nothing
	// else flushes their log files.
	frameworkruntime.CloseSharedLogs()
	os.Exit(code)
}

// suiteShape returns the resolved block count and largest runner concurrency.
func suiteShape() (blocks, maxRunners int, ok bool) {
	dir, err := os.Getwd()
	if err != nil {
		return 0, 0, false
	}
	return suiteShapeAt(dir, selection)
}

func suiteShapeAt(dir string, selected topology.Selection) (blocks, maxRunners int, ok bool) {
	registry, err := catalog.Registry()
	if err != nil {
		return 0, 0, false
	}
	resolved, err := topology.LoadFile(filepath.Join(dir, "ui-suite.yaml"), registry)
	if err != nil {
		return 0, 0, false
	}
	narrowed, err := selected.Apply(resolved)
	if err != nil {
		return 0, 0, false
	}
	for i := range narrowed.Blocks {
		if p := narrowed.Blocks[i].EffectiveParallel(); p > maxRunners {
			maxRunners = p
		}
	}
	return len(narrowed.Blocks), maxRunners, true
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("locating the working directory: %v", err)
	}
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Skip("could not locate the repository root")
	return ""
}

// TestUISuite is the whole UI suite: one call, everything else declared in YAML —
// exactly the gateway suite's shape, with a browser in the topology.
func TestUISuite(t *testing.T) {
	root := repoRoot(t)
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("locating the working directory: %v", err)
	}

	registry, err := catalog.Registry()
	if err != nil {
		t.Fatalf("building the component registry: %v", err)
	}

	resolved, err := topology.LoadFile(filepath.Join(dir, "ui-suite.yaml"), registry)
	if err != nil {
		t.Fatalf("loading the suite: %v", err)
	}

	if err := topology.ValidateFeatureFiles(resolved, dir); err != nil {
		t.Fatalf("validating feature files: %v", err)
	}

	narrowed, err := selection.Apply(resolved)
	if err != nil {
		t.Fatalf("applying the selection: %v", err)
	}
	for _, skipped := range narrowed.SkippedRunners {
		t.Logf("skipped runner %s/%s: %s", skipped.Block, skipped.Runner, skipped.Reason)
	}
	for _, skipped := range narrowed.SkippedBlocks {
		t.Logf("skipped block %s: %s", skipped.Block, skipped.Reason)
	}
	if err := catalog.BuildSources(context.Background(), narrowed, root, frameworkbuilder.ExecRunner{}, selection.Coverage); err != nil {
		t.Fatalf("building source images: %v", err)
	}

	var sink *coverage.Sink
	if selection.Coverage {
		out := os.Getenv(coverage.EnvOut)
		if out == "" {
			out = filepath.Join(dir, "coverage-out")
		}
		sink, err = coverage.NewSink(out)
		if err != nil {
			t.Fatalf("preparing the coverage sink: %v", err)
		}
		t.Logf("coverage: collecting counters into %s", sink.Root())
	}

	// One sink per run, mirroring the coverage sink above: built here because only the
	// suite knows its own directory, and wiped on creation so a stale local run's log
	// files are never mixed with a fresh run's.
	var logs *logcapture.Sink
	if logsEnabled {
		out := os.Getenv(logcapture.EnvOut)
		if out == "" {
			out = filepath.Join(dir, "logs-out")
		}
		logs, err = logcapture.NewSink(out)
		if err != nil {
			t.Fatalf("preparing the log capture sink: %v", err)
		}
		t.Logf("logcapture: collecting container output into %s", logs.Root())
	}

	frameworkruntime.Run(t, narrowed, frameworkruntime.Deps{
		RepoRoot:    root,
		FeatureRoot: dir,
		Coverage:    sink,
		Logs:        logs,
		Steps: func(topo *frameworkruntime.Topology) (frameworkruntime.StepRegistrar, error) {
			return steps.New(topo, sink).Register, nil
		},
		CleanupDeleters: func(reg *cleanup.Registry, topo *frameworkruntime.Topology) {
			registerUIDeleters(reg, topo)
		},
	})
}

// TestSuiteShapeReturnsResolvedBlockAndRunnerCounts checks the resolution math itself —
// block/runner counts after selection narrowing — against a small fixture, not the checked
// -in ui-suite.yaml. Asserting against the real suite would break on every routine topology
// edit for reasons unrelated to whether the resolution logic is correct.
func TestSuiteShapeReturnsResolvedBlockAndRunnerCounts(t *testing.T) {
	dir := t.TempDir()
	fixture := `
suite: fixture-suite

defaults:
  parallel: 3
  components:
    platform-gateway:
      db: sqlite
  timeouts:
    boot: 5m
    propagation: 180s

blocks:
  - name: block-a
    parallel: 5
    components:
      - name: platform-gateway
        db:
          matrix: [sqlite, postgres]
    runners:
      - name: runner-a
        features:
          - features/does-not-need-to-exist-a.feature

  - name: block-b
    parallel: 3
    components:
      - name: platform-gateway
        db:
          matrix: [sqlite, postgres]
    runners:
      - name: runner-b
        features:
          - features/does-not-need-to-exist-b.feature
`
	if err := os.WriteFile(filepath.Join(dir, "ui-suite.yaml"), []byte(fixture), 0o644); err != nil {
		t.Fatalf("writing fixture suite: %v", err)
	}

	blocks, maxRunners, ok := suiteShapeAt(dir, topology.Selection{})

	if !ok {
		t.Fatal("suiteShapeAt() should load the fixture suite")
	}
	// 2 blocks x 2 database variants each = 4 resolved blocks.
	if blocks != 4 {
		t.Fatalf("suiteShapeAt() blocks = %d, want 4 resolved database variants", blocks)
	}
	// The larger of the two blocks' EffectiveParallel (block-a's 5 vs block-b's 3).
	if maxRunners != 5 {
		t.Fatalf("suiteShapeAt() max runners = %d, want 5", maxRunners)
	}
}

func TestSuiteShapeRejectsMissingSuiteFile(t *testing.T) {
	blocks, maxRunners, ok := suiteShapeAt(t.TempDir(), topology.Selection{})

	if ok || blocks != 0 || maxRunners != 0 {
		t.Fatalf("suiteShapeAt() = (%d, %d, %t), want (0, 0, false)", blocks, maxRunners, ok)
	}
}

// TestPortalDeleterAsActorUsesEachResourcesOwnActor checks that two resources of one kind,
// registered under different actors, are each deleted with their own actor's session, and that an
// unknown actor falls back.
func TestPortalDeleterAsActorUsesEachResourcesOwnActor(t *testing.T) {
	developer := &apiPortalAuth{user: actor.Credentials{Username: "dev"}}
	other := &apiPortalAuth{user: actor.Credentials{Username: "other"}}
	fallback := &apiPortalAuth{}
	used := map[string]*apiPortalAuth{}
	deleter := portalDeleterAsActor(map[string]*apiPortalAuth{"dev": developer, "other": other}, fallback,
		func(auth *apiPortalAuth) cleanup.Deleter {
			return func(_ context.Context, res cleanup.Resource) error {
				used[res.ID] = auth
				return nil
			}
		})
	for _, res := range []cleanup.Resource{
		{ID: "a", Actor: "dev"}, {ID: "b", Actor: "other"}, {ID: "c", Actor: "unknown"}, {ID: "d"},
	} {
		if err := deleter(context.Background(), res); err != nil {
			t.Fatalf("portalDeleterAsActor(%q) error = %v", res.ID, err)
		}
	}
	want := map[string]*apiPortalAuth{"a": developer, "b": other, "c": fallback, "d": fallback}
	for id, auth := range want {
		if used[id] != auth {
			t.Errorf("resource %q deleted with the wrong session", id)
		}
	}
}

// TestPortalKeyRevokersRejectAnIDWithoutResourceAndKey checks that an id not shaped
// "resource/key" is refused before any request is sent, for API and MCP server keys alike.
func TestPortalKeyRevokersRejectAnIDWithoutResourceAndKey(t *testing.T) {
	for name, revoker := range map[string]func(*apiPortalAuth) cleanup.Deleter{
		"portalAPIKeyRevoker": portalAPIKeyRevoker, "portalMCPKeyRevoker": portalMCPKeyRevoker,
	} {
		revoke := revoker(&apiPortalAuth{})
		for _, id := range []string{"", "only-resource", "/key", "resource/"} {
			if err := revoke(context.Background(), cleanup.Resource{ID: id}); err == nil {
				t.Fatalf("%s() accepted id %q", name, id)
			}
		}
	}
}

// TestPortalOrganizationRestorerRejectsAPayloadWithoutHandle checks that a restore payload that is
// not JSON or has no organization id is refused before any request is sent.
func TestPortalOrganizationRestorerRejectsAPayloadWithoutHandle(t *testing.T) {
	restore := portalOrganizationRestorer(&apiPortalAuth{})
	for _, id := range []string{"", "not json", "{}", `{"id":""}`} {
		if err := restore(context.Background(), cleanup.Resource{ID: id}); err == nil {
			t.Fatalf("portalOrganizationRestorer() accepted payload %q", id)
		}
	}
}

// TestResourcesNamedPicksTheNamedOnesAndPages checks that a list page yields the ids of the
// resources with the name, an exact match, and the offset of the next page until the last.
func TestResourcesNamedPicksTheNamedOnesAndPages(t *testing.T) {
	body := `{"count":3,"list":[{"id":"a","displayName":"IT Webhook x"},{"id":"b","displayName":"IT Webhook x Edited"},` +
		`{"id":"c","displayName":"IT Webhook x"}],"pagination":{"limit":3,"offset":0,"total":5}}`
	ids, next, err := resourcesNamed([]byte(body), "IT Webhook x")
	if err != nil || strings.Join(ids, ",") != "a,c" || next != 3 {
		t.Fatalf("resourcesNamed() = %v, %d, %v, want [a c], 3", ids, next, err)
	}
	last := `{"count":2,"list":[{"id":"d","displayName":"other"},{"id":"e","displayName":"IT Webhook x"}],"pagination":{"limit":3,"offset":3,"total":5}}`
	if ids, next, err := resourcesNamed([]byte(last), "IT Webhook x"); err != nil || strings.Join(ids, ",") != "e" || next != -1 {
		t.Fatalf("resourcesNamed() on the last page = %v, %d, %v, want [e], -1", ids, next, err)
	}
	empty := `{"count":0,"list":[],"pagination":{"limit":100,"offset":0,"total":0}}`
	if ids, next, err := resourcesNamed([]byte(empty), "IT Webhook x"); err != nil || len(ids) != 0 || next != -1 {
		t.Fatalf("resourcesNamed() on an empty list = %v, %d, %v, want none, -1", ids, next, err)
	}
	if _, _, err := resourcesNamed([]byte("not json"), "x"); err == nil {
		t.Fatal("resourcesNamed() accepted a body that is not JSON")
	}
}

// TestPortalByNameDeleterRejectsAnEmptyName checks that an empty name is refused before any
// request is sent, so a sweep never deletes every resource that has no name.
func TestPortalByNameDeleterRejectsAnEmptyName(t *testing.T) {
	if err := portalByNameDeleter(&apiPortalAuth{}, "webhook-subscribers")(context.Background(), cleanup.Resource{}); err == nil {
		t.Fatal("portalByNameDeleter() accepted an empty name")
	}
}

func TestRepoRootFindsWorkspaceRoot(t *testing.T) {
	root := repoRoot(t)

	if _, err := os.Stat(filepath.Join(root, "go.work")); err != nil {
		t.Fatalf("repoRoot() = %q, expected go.work: %v", root, err)
	}
}

func TestCustomPolicyDeleterDeletesEveryVersionWhenOneFails(t *testing.T) {
	pages := map[string]string{
		"0": `{"list":[{"uuid":"in-use","name":"it-policy","version":"v1.0.0"},` +
			`{"uuid":"other","name":"it-other","version":"v1.0.0"}],"pagination":{"total":3}}`,
		"2": `{"list":[{"uuid":"free","name":"it-policy","version":"v2.0.0"}],"pagination":{"total":3}}`,
	}
	var mu sync.Mutex
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, pages[r.URL.Query().Get("offset")])
		case http.MethodDelete:
			mu.Lock()
			deleted = append(deleted, r.URL.Path)
			mu.Unlock()
			if strings.Contains(r.URL.Path, "/in-use/") {
				w.WriteHeader(http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	def := &components.Definition{Name: "platform-api", Alias: "platform-api",
		External: &components.ExternalSpec{Endpoints: []components.ExternalEndpoint{{Name: "https"}}}}
	inst, err := components.NewExternalInstance(def, 0, 1, map[string]string{"https": srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	set := components.NewSet()
	if err := set.Add(inst); err != nil {
		t.Fatal(err)
	}
	auth := &platformAPIAuth{
		topo:   &frameworkruntime.Topology{Instances: set},
		client: httpx.NewClient(httpx.Options{}),
		token:  "test",
	}

	err = customPolicyDeleter(auth)(context.Background(), cleanup.Resource{
		Kind: managementportal.KindCustomPolicy, ID: "it-policy"})

	if err == nil || !strings.Contains(err.Error(), "v1.0.0") {
		t.Fatalf("customPolicyDeleter() error = %v, want the v1.0.0 delete failure", err)
	}
	want := []string{
		"/api/v0.9/gateway-custom-policies/in-use/versions/v1.0.0",
		"/api/v0.9/gateway-custom-policies/free/versions/v2.0.0",
	}
	if strings.Join(deleted, " ") != strings.Join(want, " ") {
		t.Fatalf("deleted %v, want %v", deleted, want)
	}
}

// registerUIDeleters configures cleanup handlers for every resource kind a UI scenario can
// create. A deleter runs independently of any browser page — by the time a sweep runs, the
// scenario's own page may already be closed — so every one here uses its own HTTP client
// and its own authentication against platform-api, never the browser's session.
//
// KindLLMProvider, KindLLMProxy, and KindSecret are shared with the IT suite, which targets
// platform-gateway's management API under those same names. Registries are per-suite and
// never collide at runtime, but the two suites mean different underlying resources by them.
func registerUIDeleters(reg *cleanup.Registry, topo *frameworkruntime.Topology) {
	client := httpx.NewClient(httpx.Options{
		MaxRetries:      1,
		TLSClientConfig: platformAPITLSConfig(),
	})
	auth := &platformAPIAuth{topo: topo, client: client}

	reg.RegisterDeleter(cleanup.KindLLMProvider, platformAPIDeleter(auth, "/api/v0.9/llm-providers"))
	reg.RegisterDeleter(cleanup.KindLLMProviderTemplate, platformAPIDeleter(auth, "/api/v0.9/llm-provider-templates"))
	reg.RegisterDeleter(cleanup.KindLLMProxy, platformAPIDeleter(auth, "/api/v0.9/llm-proxies"))
	reg.RegisterDeleter(cleanup.KindSecret, platformAPIDeleter(auth, "/api/v0.9/secrets"))
	reg.RegisterDeleter(cleanup.KindProject, platformAPIDeleter(auth, "/api/v0.9/projects"))
	reg.RegisterDeleter(cleanup.KindMCPServer, platformAPIDeleter(auth, "/api/v0.9/mcp-proxies"))
	reg.RegisterDeleter(cleanup.KindAgentProxy, platformAPIDeleter(auth, "/api/v0.9/agent-proxies"))
	reg.RegisterDeleter(cleanup.KindGateway, platformAPIDeleter(auth, "/api/v0.9/gateways"))
	reg.RegisterDeleter(cleanup.KindApplication, platformAPIDeleter(auth, "/api/v0.9/applications"))
	reg.RegisterDeleter(cleanup.KindAPIKey, deleteAPIKey(auth))
	reg.RegisterDeleter(cleanup.KindAPI, platformAPIDeleter(auth, "/api/v0.9/rest-apis"))
	reg.RegisterDeleter(managementportal.KindGraphQLAPI, platformAPIDeleter(auth, "/api/v0.9/graphql-apis"))
	reg.RegisterDeleter(managementportal.KindAPIPortal, platformAPIDeleter(auth, "/api/v0.9/api-portals"))
	reg.RegisterDeleter(managementportal.KindCustomPolicy, customPolicyDeleter(auth))
	secondOrganization := &platformAPIAuth{topo: topo, client: client, secondOrganization: true}
	reg.RegisterDeleter(managementportal.KindSecondOrganizationRESTAPI,
		platformAPIDeleter(secondOrganization, "/api/v0.9/rest-apis"))
	reg.RegisterDeleter(managementportal.KindSecondOrganizationGateway,
		platformAPIDeleter(secondOrganization, "/api/v0.9/gateways"))
	portalClient := httpx.NewClient(httpx.Options{MaxRetries: 1, TLSClientConfig: shared.APIPortalClientTLS()})
	portalAuth := &apiPortalAuth{topo: topo, client: portalClient, cookies: map[string]string{}}
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalAPI, portalAPIDeleter(portalAuth, "apis"))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalMCP, portalAPIDeleter(portalAuth, "mcp-servers"))
	developerAuth := &apiPortalAuth{topo: topo, client: portalClient, cookies: map[string]string{}, user: actor.Developer()}
	byActor := map[string]*apiPortalAuth{actor.Developer().Username: developerAuth}
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalApplication, portalDeleterAsActor(byActor, portalAuth,
		func(auth *apiPortalAuth) cleanup.Deleter { return portalAPIDeleter(auth, "applications") }))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalApplicationKey, portalAPIApplicationKeyDeleter(portalAuth))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalKeyManager, portalAPIDeleter(portalAuth, "key-managers"))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalOAuth2Key, portalDeleterAsActor(byActor, developerAuth,
		func(auth *apiPortalAuth) cleanup.Deleter { return portalAPIDeleter(auth, "oauth2-keys") }))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalView, portalAPIDeleter(portalAuth, "views"))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalLabel, portalAPIDeleter(portalAuth, "labels"))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalWorkflow, portalAPIWorkflowDeleter(portalAuth))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalSubscriptionPlan, portalAPIDeleter(portalAuth, "subscription-plans"))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalMeter, portalAPIDeleter(portalAuth, "meters"))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalBilling, portalAPIPathDeleter(portalAuth,
		func(string) string { return "/billing-configuration" }))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalPaidSubscription, portalDeleterAsActor(byActor, developerAuth,
		func(auth *apiPortalAuth) cleanup.Deleter {
			return portalAPIPathDeleter(auth,
				func(id string) string { return "/subscriptions/" + url.PathEscape(id) + "?immediate=true" })
		}))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalSubscription, portalDeleterAsActor(byActor, developerAuth,
		func(auth *apiPortalAuth) cleanup.Deleter {
			return portalAPIPathDeleter(auth, func(id string) string { return "/subscriptions/" + url.PathEscape(id) })
		}))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalAPIKey, portalDeleterAsActor(byActor, developerAuth, portalAPIKeyRevoker))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalMCPKey, portalDeleterAsActor(byActor, developerAuth, portalMCPKeyRevoker))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalWebhook, portalAPIDeleter(portalAuth, "webhook-subscribers"))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalWebhookByName, portalByNameDeleter(portalAuth, "webhook-subscribers"))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalAccessKey, portalAPIDeleter(portalAuth, "access-keys"))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalAccessKeyByName, portalByNameDeleter(portalAuth, "access-keys"))
	reg.RegisterDeleter(apiportalsteps.KindAPIPortalOrganization, portalOrganizationRestorer(portalAuth))
}

// portalByNameDeleter deletes every resource of a collection whose display name is the resource
// id, reading every page of the list. None with that name means the click that would have
// created it created nothing, or it is already gone: both count as deleted, and so does a
// 404 on the delete.
func portalByNameDeleter(auth *apiPortalAuth, collection string) cleanup.Deleter {
	return func(ctx context.Context, res cleanup.Resource) error {
		if res.ID == "" {
			return fmt.Errorf("cleanup: API Portal %s name is empty", collection)
		}
		base, err := auth.baseURL()
		if err != nil {
			return err
		}
		headers, err := auth.authHeaders(ctx)
		if err != nil {
			return err
		}
		var ids []string
		for offset := 0; offset >= 0; {
			resp, err := auth.client.Do(ctx, httpx.Request{
				Method:  http.MethodGet,
				URL:     fmt.Sprintf("%s/api-portal/api/v0.9/%s?limit=100&offset=%d", base, collection, offset),
				Headers: headers,
			}, 1, 0)
			if err != nil {
				return err
			}
			if !resp.Succeeded() {
				return fmt.Errorf("cleanup: %s", resp.Describe())
			}
			named, next, err := resourcesNamed(resp.Body, res.ID)
			if err != nil {
				return err
			}
			if next >= 0 && next <= offset {
				return fmt.Errorf("cleanup: the API Portal %s list did not advance past offset %d", collection, offset)
			}
			ids = append(ids, named...)
			offset = next
		}
		for _, id := range ids {
			if err := portalMutation(ctx, auth, http.MethodDelete, "/"+collection+"/"+url.PathEscape(id), nil, http.StatusNotFound); err != nil {
				return err
			}
		}
		return nil
	}
}

// resourcesNamed reads one page of an API Portal list and returns the ids of the
// resources whose display name is name, and the offset of the next page, or -1 after the last.
func resourcesNamed(body []byte, name string) ([]string, int, error) {
	var page struct {
		List []struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
		} `json:"list"`
		Pagination struct {
			Limit  int `json:"limit"`
			Offset int `json:"offset"`
			Total  int `json:"total"`
		} `json:"pagination"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, -1, fmt.Errorf("cleanup: decoding an API Portal list: %w", err)
	}
	var ids []string
	for _, resource := range page.List {
		if resource.DisplayName == name && resource.ID != "" {
			ids = append(ids, resource.ID)
		}
	}
	next := page.Pagination.Offset + len(page.List)
	if len(page.List) == 0 || next >= page.Pagination.Total {
		return ids, -1, nil
	}
	return ids, next, nil
}

func platformAPITLSConfig() *tls.Config {
	rootCAs, err := x509.SystemCertPool()
	if err != nil || rootCAs == nil {
		rootCAs = x509.NewCertPool()
	}
	if ok := rootCAs.AppendCertsFromPEM(shared.ControlPlaneCrypto()["certs/cert.pem"]); !ok {
		panic("loading the generated Platform API CA certificate")
	}
	return &tls.Config{RootCAs: rootCAs, ServerName: "platform-api"}
}

// platformAPIAuth authenticates against platform-api's own login endpoint the first time a
// deleter needs a token during a sweep, and caches it for the rest of that sweep.
type platformAPIAuth struct {
	topo   *frameworkruntime.Topology
	client *httpx.Client
	token  string
	// secondOrganization authenticates as the control plane's second organization instead.
	secondOrganization bool
}

func (a *platformAPIAuth) baseURL() (string, error) {
	return a.topo.URL("platform-api", "https")
}

func (a *platformAPIAuth) authHeader(ctx context.Context) (string, error) {
	if a.token != "" {
		return "Bearer " + a.token, nil
	}
	base, err := a.baseURL()
	if err != nil {
		return "", err
	}
	if a.secondOrganization {
		token, err := platformapi.SecondOrganizationLogin(ctx, base)
		if err != nil {
			return "", fmt.Errorf("authenticating as the second organization: %w", err)
		}
		a.token = token
		return "Bearer " + a.token, nil
	}
	form := url.Values{
		"username": {a.topo.Admin.Username},
		"password": {a.topo.Admin.Password},
	}
	resp, err := a.client.Do(ctx, httpx.Request{
		Method:      http.MethodPost,
		URL:         base + "/api/portal/v0.9/auth/login",
		ContentType: "application/x-www-form-urlencoded",
		Body:        []byte(form.Encode()),
	}, 1, 0)
	if err != nil {
		return "", fmt.Errorf("authenticating against platform-api: %w", err)
	}
	if !resp.Succeeded() {
		return "", fmt.Errorf("platform-api login failed: %s", resp.Describe())
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return "", fmt.Errorf("parsing the platform-api login response: %w", err)
	}
	if body.Token == "" {
		return "", fmt.Errorf("platform-api login returned no token")
	}
	a.token = body.Token
	return "Bearer " + a.token, nil
}

// platformAPIDeleter returns a Deleter issuing DELETE {collection}/{id} against
// platform-api. A 404 means the resource is already gone, which is success for a sweep.
func platformAPIDeleter(auth *platformAPIAuth, collection string) cleanup.Deleter {
	return func(ctx context.Context, res cleanup.Resource) error {
		base, err := auth.baseURL()
		if err != nil {
			return err
		}
		authHeader, err := auth.authHeader(ctx)
		if err != nil {
			return err
		}
		resp, err := auth.client.Do(ctx, httpx.Request{
			Method:  http.MethodDelete,
			URL:     base + collection + "/" + res.ID,
			Headers: map[string]string{"Authorization": authHeader},
		}, 1, 0)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusNotFound || resp.Succeeded() {
			return nil
		}
		if res.Kind.Name == cleanup.KindProject.Name && platformapi.IsLastProjectRetention(resp.StatusCode, resp.Body) {
			return nil
		}
		return fmt.Errorf("cleanup: %s", resp.Describe())
	}
}

// customPolicyDeleter deletes every version of the custom policy named by the resource ID that
// the organization holds. One synced from the console is known only by name. Every page is read
// before anything is deleted, so a delete cannot shift a later page. A failed delete does not
// stop the others.
func customPolicyDeleter(auth *platformAPIAuth) cleanup.Deleter {
	type policyVersion struct{ uuid, version string }
	return func(ctx context.Context, res cleanup.Resource) error {
		base, err := auth.baseURL()
		if err != nil {
			return err
		}
		authHeader, err := auth.authHeader(ctx)
		if err != nil {
			return err
		}
		headers := map[string]string{"Authorization": authHeader}
		var matched []policyVersion
		for offset := 0; ; {
			listed, err := auth.client.Do(ctx, httpx.Request{
				Method:  http.MethodGet,
				URL:     fmt.Sprintf("%s/api/v0.9/gateway-custom-policies?limit=100&offset=%d", base, offset),
				Headers: headers,
			}, 1, 0)
			if err != nil {
				return err
			}
			if !listed.Succeeded() {
				return fmt.Errorf("cleanup: listing custom policies: %s", listed.Describe())
			}
			var page struct {
				List []struct {
					UUID    string `json:"uuid"`
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"list"`
				Pagination struct {
					Total int `json:"total"`
				} `json:"pagination"`
			}
			if err := json.Unmarshal(listed.Body, &page); err != nil {
				return fmt.Errorf("cleanup: decoding the custom policy list: %w", err)
			}
			for _, policy := range page.List {
				if policy.Name == res.ID {
					matched = append(matched, policyVersion{policy.UUID, policy.Version})
				}
			}
			offset += len(page.List)
			if len(page.List) == 0 || offset >= page.Pagination.Total {
				break
			}
		}
		var errs []error
		for _, policy := range matched {
			resp, err := auth.client.Do(ctx, httpx.Request{
				Method: http.MethodDelete, Headers: headers,
				URL: base + "/api/v0.9/gateway-custom-policies/" + url.PathEscape(policy.uuid) + "/versions/" + url.PathEscape(policy.version),
			}, 1, 0)
			switch {
			case err != nil:
				errs = append(errs, fmt.Errorf("cleanup: deleting %s %s: %w", res.ID, policy.version, err))
			case resp.StatusCode != http.StatusNotFound && !resp.Succeeded():
				errs = append(errs, fmt.Errorf("cleanup: deleting %s %s: %s", res.ID, policy.version, resp.Describe()))
			}
		}
		return errors.Join(errs...)
	}
}

// apiPortalAuth owns the cookie session used by Portal-owned resource deleters. Portal
// resources are separate from Platform API resources, so their cleanup must authenticate
// against the Portal management API rather than reuse the Platform API bearer token.
type apiPortalAuth struct {
	topo    *frameworkruntime.Topology
	client  *httpx.Client
	cookies map[string]string
	// user signs in; the administrator when it is empty.
	user actor.Credentials
}

func (a *apiPortalAuth) credentials() actor.Credentials {
	if a.user.Username != "" {
		return a.user
	}
	return a.topo.Admin
}

func (a *apiPortalAuth) baseURL() (string, error) {
	return a.topo.URL("api-portal", "https")
}

func (a *apiPortalAuth) cookieHeader() string {
	parts := make([]string, 0, len(a.cookies))
	for name, value := range a.cookies {
		parts = append(parts, name+"="+value)
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}

func (a *apiPortalAuth) rememberCookies(resp *httpx.Response) {
	for _, raw := range resp.Headers.Values("Set-Cookie") {
		pair := strings.SplitN(raw, ";", 2)[0]
		name, value, ok := strings.Cut(pair, "=")
		if ok {
			a.cookies[name] = value
		}
	}
}

func (a *apiPortalAuth) authHeaders(ctx context.Context) (map[string]string, error) {
	if len(a.cookies) == 0 {
		base, err := a.baseURL()
		if err != nil {
			return nil, err
		}
		loginURL := base + "/api-portal/default/views/default/login"
		resp, err := a.client.Do(ctx, httpx.Request{Method: http.MethodGet, URL: loginURL}, 1, 0)
		if err != nil {
			return nil, fmt.Errorf("loading API Portal login: %w", err)
		}
		a.rememberCookies(resp)
		credentials := a.credentials()
		form := url.Values{
			"username": {credentials.Username},
			"password": {credentials.Password},
		}
		resp, err = a.client.Do(ctx, httpx.Request{
			Method: http.MethodPost, URL: loginURL,
			Headers:     map[string]string{"Cookie": a.cookieHeader()},
			ContentType: "application/x-www-form-urlencoded", Body: []byte(form.Encode()),
		}, 1, 0)
		if err != nil {
			return nil, fmt.Errorf("authenticating against API Portal: %w", err)
		}
		a.rememberCookies(resp)
		if resp.StatusCode < 200 || resp.StatusCode >= 400 {
			return nil, fmt.Errorf("API Portal login returned HTTP status %d", resp.StatusCode)
		}
		// Login may rotate the session identifier. Load a portal page with the new
		// session so the CSRF cookie is generated for that session before deletion.
		resp, err = a.client.Do(ctx, httpx.Request{
			Method: http.MethodGet, URL: base + "/api-portal",
			Headers: map[string]string{"Cookie": a.cookieHeader()},
		}, 1, 0)
		if err != nil {
			return nil, fmt.Errorf("loading API Portal after authentication: %w", err)
		}
		a.rememberCookies(resp)
	}
	headers := map[string]string{
		"Cookie":       a.cookieHeader(),
		"organization": "default",
	}
	if token, ok := a.cookies["XSRF-TOKEN"]; ok {
		decoded, err := url.QueryUnescape(token)
		if err != nil {
			return nil, fmt.Errorf("decoding API Portal CSRF token: %w", err)
		}
		headers["X-CSRF-Token"] = decoded
	}
	return headers, nil
}

func portalAPIDeleter(auth *apiPortalAuth, collection string) cleanup.Deleter {
	return func(ctx context.Context, res cleanup.Resource) error {
		base, err := auth.baseURL()
		if err != nil {
			return err
		}
		headers, err := auth.authHeaders(ctx)
		if err != nil {
			return err
		}
		resp, err := auth.client.Do(ctx, httpx.Request{
			Method:  http.MethodDelete,
			URL:     base + "/api-portal/api/v0.9/" + collection + "/" + url.PathEscape(res.ID),
			Headers: headers,
		}, 1, 0)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusNotFound || resp.Succeeded() {
			return nil
		}
		return fmt.Errorf("cleanup: %s", resp.Describe())
	}
}

// portalAPIPathDeleter returns a Deleter issuing DELETE on the path target gives for a resource,
// under the API Portal's REST API. A 404 means the resource is already gone.
func portalAPIPathDeleter(auth *apiPortalAuth, target func(id string) string) cleanup.Deleter {
	return func(ctx context.Context, res cleanup.Resource) error {
		base, err := auth.baseURL()
		if err != nil {
			return err
		}
		headers, err := auth.authHeaders(ctx)
		if err != nil {
			return err
		}
		resp, err := auth.client.Do(ctx, httpx.Request{
			Method:  http.MethodDelete,
			URL:     base + "/api-portal/api/v0.9" + target(res.ID),
			Headers: headers,
		}, 1, 0)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusNotFound || resp.Succeeded() {
			return nil
		}
		return fmt.Errorf("cleanup: %s", resp.Describe())
	}
}

// portalDeleterAsActor deletes a resource as the actor that created it, taken from the resource
// rather than captured by the closure: an actor named in byActor uses that session, any other the
// fallback. Applications, subscriptions and API keys are visible only to their owner, so another
// user's delete answers 404 and would leave the resource behind.
func portalDeleterAsActor(byActor map[string]*apiPortalAuth, fallback *apiPortalAuth,
	deleterFor func(*apiPortalAuth) cleanup.Deleter) cleanup.Deleter {
	return func(ctx context.Context, res cleanup.Resource) error {
		auth, ok := byActor[res.Actor]
		if !ok {
			auth = fallback
		}
		return deleterFor(auth)(ctx, res)
	}
}

// portalAPIKeyRevoker revokes an API key, identified as "apiId/keyId", as the developer that
// generated it.
var portalAPIKeyRevoker = portalKeyRevoker("apis")

// portalMCPKeyRevoker revokes an MCP server key, identified as "mcpServerId/keyId", as the
// developer that generated it.
var portalMCPKeyRevoker = portalKeyRevoker("mcp-servers")

// portalKeyRevoker returns a revoker for the API keys of collection's resources, each identified
// as "resourceId/keyId". An already revoked or deleted key is success for a sweep.
func portalKeyRevoker(collection string) func(*apiPortalAuth) cleanup.Deleter {
	return func(auth *apiPortalAuth) cleanup.Deleter {
		return func(ctx context.Context, res cleanup.Resource) error {
			resourceID, keyID, ok := strings.Cut(res.ID, "/")
			if !ok || resourceID == "" || keyID == "" {
				return fmt.Errorf("cleanup: API Portal %s key resource id %q is not \"resource/key\"", collection, res.ID)
			}
			body, err := json.Marshal(map[string]string{"keyId": keyID})
			if err != nil {
				return err
			}
			return portalMutation(ctx, auth, http.MethodPost, "/"+collection+"/"+url.PathEscape(resourceID)+"/api-keys/revoke", body,
				http.StatusNotFound, http.StatusConflict)
		}
	}
}

// portalOrganizationRestorer puts an organization's details back. The resource id is the JSON
// restore payload, whose "id" is the organization handle.
func portalOrganizationRestorer(auth *apiPortalAuth) cleanup.Deleter {
	return func(ctx context.Context, res cleanup.Resource) error {
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(res.ID), &payload); err != nil || payload.ID == "" {
			return fmt.Errorf("cleanup: API Portal organization restore payload is not valid JSON with an id")
		}
		return portalMutation(ctx, auth, http.MethodPut, "/organizations/"+url.PathEscape(payload.ID), []byte(res.ID))
	}
}

// portalMutation sends a JSON request to the API Portal Management API as auth's user. A status in
// tolerated counts as success.
func portalMutation(ctx context.Context, auth *apiPortalAuth, method, path string, body []byte, tolerated ...int) error {
	base, err := auth.baseURL()
	if err != nil {
		return err
	}
	headers, err := auth.authHeaders(ctx)
	if err != nil {
		return err
	}
	resp, err := auth.client.Do(ctx, httpx.Request{
		Method: method, URL: base + "/api-portal/api/v0.9" + path,
		Headers: headers, ContentType: "application/json", Body: body,
	}, 1, 0)
	if err != nil {
		return err
	}
	if resp.Succeeded() || slices.Contains(tolerated, resp.StatusCode) {
		return nil
	}
	return fmt.Errorf("cleanup: %s", resp.Describe())
}

func portalAPIWorkflowDeleter(auth *apiPortalAuth) cleanup.Deleter {
	return func(ctx context.Context, res cleanup.Resource) error {
		parts := strings.SplitN(res.ID, "/", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return fmt.Errorf("cleanup: API Portal workflow resource id is not \"view/workflow\"")
		}
		base, err := auth.baseURL()
		if err != nil {
			return err
		}
		headers, err := auth.authHeaders(ctx)
		if err != nil {
			return err
		}
		resp, err := auth.client.Do(ctx, httpx.Request{
			Method:  http.MethodDelete,
			URL:     base + "/api-portal/api/v0.9/views/" + url.PathEscape(parts[0]) + "/api-workflows/" + url.PathEscape(parts[1]),
			Headers: headers,
		}, 1, 0)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusNotFound || resp.Succeeded() {
			return nil
		}
		return fmt.Errorf("cleanup: %s", resp.Describe())
	}
}

func portalAPIApplicationKeyDeleter(auth *apiPortalAuth) cleanup.Deleter {
	return func(ctx context.Context, res cleanup.Resource) error {
		parts := strings.SplitN(res.ID, "/", 2)
		if len(parts) != 2 {
			return fmt.Errorf("cleanup: API Portal application key resource id %q is not \"application/mapping\"", res.ID)
		}
		base, err := auth.baseURL()
		if err != nil {
			return err
		}
		headers, err := auth.authHeaders(ctx)
		if err != nil {
			return err
		}
		resp, err := auth.client.Do(ctx, httpx.Request{
			Method:  http.MethodDelete,
			URL:     base + "/api-portal/api/v0.9/applications/" + url.PathEscape(parts[0]) + "/oauth-keys/" + url.PathEscape(parts[1]),
			Headers: headers,
		}, 1, 0)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusNotFound || resp.Succeeded() {
			return nil
		}
		return fmt.Errorf("cleanup: %s", resp.Describe())
	}
}

// deleteAPIKey removes an API key nested under either an LLM provider or an app LLM proxy
// — the two owners have separate, otherwise identically-shaped endpoints. The resource id
// is registered as "<collection>/<ownerID>/<keyName>" (collection is "llm-providers" or
// "llm-proxies"), since the endpoint is nested under the owner rather than a flat
// collection.
func deleteAPIKey(auth *platformAPIAuth) cleanup.Deleter {
	return func(ctx context.Context, res cleanup.Resource) error {
		parts := strings.SplitN(res.ID, "/", 3)
		if len(parts) != 3 {
			return fmt.Errorf("cleanup: api-key resource id %q is not \"collection/ownerID/keyName\"", res.ID)
		}
		collection, ownerID, keyName := parts[0], parts[1], parts[2]
		base, err := auth.baseURL()
		if err != nil {
			return err
		}
		authHeader, err := auth.authHeader(ctx)
		if err != nil {
			return err
		}
		resp, err := auth.client.Do(ctx, httpx.Request{
			Method:  http.MethodDelete,
			URL:     base + "/api/v0.9/" + collection + "/" + ownerID + "/api-keys/" + keyName,
			Headers: map[string]string{"Authorization": authHeader},
		}, 1, 0)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusNotFound || resp.Succeeded() {
			return nil
		}
		return fmt.Errorf("cleanup: %s", resp.Describe())
	}
}
