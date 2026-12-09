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

package controlplane

import (
	"archive/zip"
	"bytes"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
	"gopkg.in/yaml.v3"
)

// fakeAPIMAPI is one API held by the fake APIM.
type fakeAPIMAPI struct {
	ID       string
	Name     string
	Version  string
	Status   string // lifeCycleStatus
	Context  string
	Swagger  string
	Revision string
	Deployed bool
}

// fakeAPIMImport records one import call.
type fakeAPIMImport struct {
	ID, Name, Version, Context, Swagger string
}

// fakeAPIM imitates the APIM Publisher calls the bottom-up sync makes. Import matches
// by name+version (overwrite), as real APIM does, so a new version creates a new API.
type fakeAPIM struct {
	t   *testing.T
	srv *httptest.Server

	mu                 sync.Mutex
	apis               map[string]*fakeAPIMAPI
	nextID             int
	nextRev            int
	ops                []string // "import", "info:<id>", "swagger:<id>", "undeploy:<id>", "lifecycle:<id>"
	imports            []fakeAPIMImport
	undeployedRevision map[string]string // api id -> revisionId of the last undeploy request
	queued             map[string][]int  // op key -> statuses to answer with before behaving normally
	always             map[string]int    // op key -> status to answer with every time

	// onImport, if set, runs at the start of every import call (outside the lock).
	onImport func()
	// onUndeploy, if set, runs at the start of every undeploy-revision call.
	onUndeploy func()

	// emptyImportID makes import answer 200 with no API id (a malformed APIM response).
	emptyImportID bool

	inImport, maxInImport int
}

func newFakeAPIM(t *testing.T) *fakeAPIM {
	t.Helper()
	f := &fakeAPIM{t: t, apis: map[string]*fakeAPIMAPI{}, queued: map[string][]int{}, always: map[string]int{}, undeployedRevision: map[string]string{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPIM) config() *utils.APIMConfig {
	return &utils.APIMConfig{
		Host:               strings.TrimPrefix(f.srv.URL, "https://"),
		TokenURL:           f.srv.URL + "/oauth2/token",
		ClientID:           "client",
		ClientSecret:       "secret",
		InsecureSkipVerify: true,
		Timeout:            5 * time.Second,
		GatewayName:        "test-gw",
	}
}

// failNext makes the next len(statuses) calls of op answer with those statuses.
func (f *fakeAPIM) failNext(op string, statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queued[op] = append(f.queued[op], statuses...)
}

// failAlways makes every call of op answer with status until clearFailures.
func (f *fakeAPIM) failAlways(op string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.always[op] = status
}

func (f *fakeAPIM) clearFailures() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queued = map[string][]int{}
	f.always = map[string]int{}
}

func (f *fakeAPIM) opLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ops...)
}

func (f *fakeAPIM) count(prefix string) int {
	n := 0
	for _, op := range f.opLog() {
		if op == prefix || strings.HasPrefix(op, prefix+":") {
			n++
		}
	}
	return n
}

func (f *fakeAPIM) resetLog() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = nil
	f.imports = nil
}

func (f *fakeAPIM) get(id string) *fakeAPIMAPI {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.apis[id]; ok {
		cp := *a
		return &cp
	}
	return nil
}

func (f *fakeAPIM) apiCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.apis)
}

func (f *fakeAPIM) lastImport() fakeAPIMImport {
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(f.t, f.imports, "no import call was made")
	return f.imports[len(f.imports)-1]
}

func (f *fakeAPIM) update(id string, fn func(a *fakeAPIMAPI)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.apis[id])
}

// injected returns the failure status for a call of op (0 = behave normally). Caller holds f.mu.
func (f *fakeAPIM) injected(op string) int {
	if q := f.queued[op]; len(q) > 0 {
		f.queued[op] = q[1:]
		return q[0]
	}
	return f.always[op]
}

func (f *fakeAPIM) serve(w http.ResponseWriter, r *http.Request) {
	const base = "/api/am/publisher/v4"
	path := r.URL.Path

	if path == "/oauth2/token" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"test-token","expires_in":3600}`)
		return
	}

	switch {
	case r.Method == http.MethodPost && path == base+"/apis/import":
		f.serveImport(w, r)
	case r.Method == http.MethodPost && path == base+"/apis/change-lifecycle":
		id := r.URL.Query().Get("apiId")
		f.mu.Lock()
		f.ops = append(f.ops, "lifecycle:"+id)
		status := f.injected("lifecycle:" + id)
		a := f.apis[id]
		if status == 0 && a == nil {
			status = http.StatusNotFound
		}
		if status == 0 {
			a.Status = "DEPRECATED"
		}
		f.mu.Unlock()
		writeStatus(w, status, "{}")
	case strings.HasPrefix(path, base+"/apis/"):
		rest := strings.TrimPrefix(path, base+"/apis/")
		parts := strings.Split(rest, "/")
		id := parts[0]
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case len(parts) == 1 && r.Method == http.MethodGet:
			f.ops = append(f.ops, "info:"+id)
			status := f.injected("info:" + id)
			a := f.apis[id]
			if status == 0 && a == nil {
				status = http.StatusNotFound
			}
			if status != 0 {
				writeStatus(w, status, "info failure")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":%q,"name":%q,"version":%q,"lifeCycleStatus":%q}`, a.ID, a.Name, a.Version, a.Status)
		case len(parts) == 2 && parts[1] == "swagger" && r.Method == http.MethodGet:
			f.ops = append(f.ops, "swagger:"+id)
			status := f.injected("swagger:" + id)
			a := f.apis[id]
			if status == 0 && a == nil {
				status = http.StatusNotFound
			}
			if status != 0 {
				writeStatus(w, status, "swagger failure")
				return
			}
			_, _ = io.WriteString(w, a.Swagger)
		case len(parts) == 2 && parts[1] == "undeploy-revision" && r.Method == http.MethodPost:
			if f.onUndeploy != nil {
				f.onUndeploy()
			}
			f.ops = append(f.ops, "undeploy:"+id)
			status := f.injected("undeploy:" + id)
			a := f.apis[id]
			rev := r.URL.Query().Get("revisionId")
			f.undeployedRevision[id] = rev
			mismatch := status == 0 && a != nil && rev != "" && a.Revision != "" && rev != a.Revision
			if status == 0 && (a == nil || rev == "" || mismatch) {
				status = http.StatusNotFound
			}
			if status != 0 {
				if status == http.StatusNotFound && a != nil && !mismatch {
					a.Deployed = false // an injected 404 stands for a deployment that is already gone
				}
				writeStatus(w, status, "undeploy failure")
				return
			}
			a.Deployed = false
			_, _ = io.WriteString(w, "{}")
		default:
			f.ops = append(f.ops, "unhandled:"+r.Method+" "+path)
			http.NotFound(w, r)
		}
	default:
		f.mu.Lock()
		f.ops = append(f.ops, "unhandled:"+r.Method+" "+path)
		f.mu.Unlock()
		http.NotFound(w, r)
	}
}

func writeStatus(w http.ResponseWriter, status int, okBody string) {
	if status == 0 {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, okBody)
		return
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "injected failure")
}

func (f *fakeAPIM) serveImport(w http.ResponseWriter, r *http.Request) {
	if f.onImport != nil {
		f.onImport()
	}
	f.mu.Lock()
	f.inImport++
	if f.inImport > f.maxInImport {
		f.maxInImport = f.inImport
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inImport--
		f.mu.Unlock()
	}()

	// This runs on the server's goroutine: a failed require would call FailNow there and not stop
	// the test. Report the problem, answer 400 and return.
	bad := func(err error) {
		f.t.Errorf("fake APIM: unreadable import request: %v", err)
		writeStatus(w, http.StatusBadRequest, "")
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		bad(err)
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		bad(err)
		return
	}
	defer file.Close()
	raw, err := io.ReadAll(file)
	if err != nil {
		bad(err)
		return
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		bad(err)
		return
	}

	var rec fakeAPIMImport
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			bad(err)
			return
		}
		content, _ := io.ReadAll(rc)
		_ = rc.Close()
		switch {
		case strings.HasSuffix(zf.Name, "/api.yaml"):
			var doc struct {
				Data struct {
					Name    string `yaml:"name"`
					Version string `yaml:"version"`
					Context string `yaml:"context"`
				} `yaml:"data"`
			}
			if err := yaml.Unmarshal(content, &doc); err != nil {
				bad(err)
				return
			}
			rec.Name, rec.Version, rec.Context = doc.Data.Name, doc.Data.Version, doc.Data.Context
		case strings.HasSuffix(zf.Name, "/swagger.yaml"):
			rec.Swagger = string(content)
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, "import")
	if status := f.injected("import"); status != 0 {
		writeStatus(w, status, "")
		return
	}

	var target *fakeAPIMAPI
	for _, a := range f.apis {
		if a.Name == rec.Name && a.Version == rec.Version {
			target = a
		}
	}
	if target == nil {
		f.nextID++
		target = &fakeAPIMAPI{ID: fmt.Sprintf("apim-%d", f.nextID), Name: rec.Name, Version: rec.Version, Status: "CREATED"}
		f.apis[target.ID] = target
	}
	f.nextRev++
	target.Revision = fmt.Sprintf("rev-%d", f.nextRev)
	target.Context = rec.Context
	target.Swagger = rec.Swagger
	target.Deployed = true
	rec.ID = target.ID
	f.imports = append(f.imports, rec)

	w.Header().Set("Content-Type", "application/json")
	if f.emptyImportID {
		_, _ = io.WriteString(w, `{"id":"","revision":""}`)
		return
	}
	_, _ = fmt.Fprintf(w, `{"id":%q,"revision":%q}`, target.ID, target.Revision)
}

// --- gateway side helpers ---

// fastBackoff makes retries near-instant for the test.
func fastBackoff(t *testing.T) {
	t.Helper()
	old := syncRetryBackoff
	syncRetryBackoff = func(int) time.Duration { return time.Millisecond }
	t.Cleanup(func() { syncRetryBackoff = old })
	// A failed API is due again at once, so tests that run the sync twice need no wait. Tests of
	// the wait itself set crossRunBackoff to a real duration.
	oldRun := crossRunBackoff
	crossRunBackoff = func(int) time.Duration { return -time.Second }
	t.Cleanup(func() { crossRunBackoff = oldRun })
}

func newSyncTestClient(t *testing.T) (*Client, storage.Storage) {
	t.Helper()
	fastBackoff(t)
	metrics.Init()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := storage.NewStorage(storage.BackendConfig{
		Type:       "sqlite",
		SQLitePath: filepath.Join(t.TempDir(), "sync.db"),
		GatewayID:  "test-gateway",
	}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	return &Client{
		logger:      logger,
		db:          db,
		state:       &ConnectionState{},
		gatewayPath: "/internal/data/v1", // marks the control plane as on-prem
		// The fake APIM serves a self-signed certificate, so the shared client the controller
		// injects in production is replaced by one that accepts it (test only).
		httpClient: &http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test server certificate
		}},
	}, db
}

var syncTestCounter int

// gatewayAPI describes a RestApi the gateway holds.
type gatewayAPI struct {
	Name, Version, Context, Upstream string
	Ops                              [][2]string // {method, path}
}

func (g gatewayAPI) restAPI() api.RestAPI {
	var ops []api.Operation
	for _, op := range g.Ops {
		method := api.OperationMethod(op[0])
		path := op[1]
		ops = append(ops, api.Operation{Method: &method, Path: &path})
	}
	upstream := g.Upstream
	cfg := api.RestAPI{
		ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.RestAPIKindRestApi,
		Metadata:   api.Metadata{Name: strings.ToLower(g.Name)},
		Spec: api.APIConfigData{
			DisplayName: g.Name,
			Version:     g.Version,
			Context:     g.Context,
			Operations:  ops,
		},
	}
	if upstream != "" {
		cfg.Spec.Upstream.Main = api.Upstream{Url: &upstream}
	}
	return cfg
}

// seedGatewayAPI saves a new gateway-origin API with status pending and returns its UUID.
func seedGatewayAPI(t *testing.T, db storage.Storage, g gatewayAPI) string {
	t.Helper()
	syncTestCounter++
	cfg := g.restAPI()
	stored := &models.StoredConfig{
		UUID:                fmt.Sprintf("gw-uuid-%d", syncTestCounter),
		Kind:                models.KindRestApi,
		Handle:              cfg.Metadata.Name,
		DisplayName:         g.Name,
		Version:             g.Version,
		Configuration:       cfg,
		SourceConfiguration: cfg,
		DesiredState:        models.StateDeployed,
		Origin:              models.OriginGatewayAPI,
		CPSyncStatus:        models.CPSyncStatusPending,
		CreatedAt:           time.Now(),
		UpdatedAt:           time.Now(),
	}
	require.NoError(t, db.SaveConfig(stored))
	return stored.UUID
}

// editGatewayAPI replaces the manifest of an existing API and marks it pending, like a REST update.
func editGatewayAPI(t *testing.T, db storage.Storage, uuid string, g gatewayAPI, state models.DesiredState) {
	t.Helper()
	require.NoError(t, tryEditGatewayAPI(db, uuid, g, state))
}

// editGatewayAPIFromHook is editGatewayAPI for a fake APIM hook, which runs on the server's
// goroutine where a fatal assertion would not stop the test: a failure is reported with Errorf.
func editGatewayAPIFromHook(t *testing.T, db storage.Storage, uuid string, g gatewayAPI, state models.DesiredState) {
	t.Helper()
	if err := tryEditGatewayAPI(db, uuid, g, state); err != nil {
		t.Errorf("edit from a fake APIM hook failed: %v", err)
	}
}

func tryEditGatewayAPI(db storage.Storage, uuid string, g gatewayAPI, state models.DesiredState) error {
	cur, err := db.GetConfig(uuid)
	if err != nil {
		return err
	}
	cfg := g.restAPI()
	cur.Configuration = cfg
	cur.SourceConfiguration = cfg
	cur.DisplayName = g.Name
	cur.Version = g.Version
	cur.DesiredState = state
	cur.CPSyncStatus = models.CPSyncStatusPending
	return db.UpdateConfig(cur)
}

type syncRow struct {
	Status     models.CPSyncStatus
	ArtifactID string
	Info       models.CPSyncInfoData
}

func readSyncRow(t *testing.T, db storage.Storage, uuid string) syncRow {
	t.Helper()
	cur, err := db.GetConfig(uuid)
	require.NoError(t, err)
	return syncRow{Status: cur.CPSyncStatus, ArtifactID: cur.CPArtifactID, Info: models.ParseCPSyncInfo(cur.CPSyncInfo)}
}

func runSync(t *testing.T, c *Client, f *fakeAPIM) {
	t.Helper()
	require.NoError(t, c.SyncArtifactsToOnPremAPIM(f.config()))
}
