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

package service

import (
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/database"
	"github.com/wso2/api-platform/platform-api/internal/dto"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"

	_ "github.com/mattn/go-sqlite3"
	commonconstants "github.com/wso2/api-platform/common/constants"
)

// projectAnnotations builds the k8s-style metadata annotations that convey the project.
func projectAnnotations(project string) map[string]string {
	return map[string]string{commonconstants.AnnotationProjectID: project}
}

const (
	importTestOrgID     = "org-import-001"
	importTestProjectID = "project-import-001"
	importTestGatewayID = "gw-import-001"
)

// Fixed deployment timestamps used to express last-in-wins intent deterministically.
// A re-push that carries a DeployedAt strictly newer than the current watermark wins
// (its metadata is written); a re-push carrying an older/equal/nil DeployedAt is stale
// and leaves the working copy untouched.
var (
	baseDeployedAt      = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newerDeployedAt     = baseDeployedAt.Add(time.Hour)
	evenNewerDeployedAt = baseDeployedAt.Add(2 * time.Hour)
	olderDeployedAt     = baseDeployedAt.Add(-time.Hour)
)

// withDeployedAt returns a copy of req with its DeployedAt set to t.
func withDeployedAt(req dto.ImportGatewayArtifactRequest, t time.Time) dto.ImportGatewayArtifactRequest {
	req.DeployedAt = &t
	return req
}

// importTestDeps bundles the import service with the repos and db needed for assertions.
type importTestDeps struct {
	svc            *ArtifactImportService
	db             *database.DB
	artifactRepo   repository.ArtifactRepository
	apiRepo        repository.APIRepository
	templateRepo   repository.LLMProviderTemplateRepository
	deployment     repository.DeploymentRepository
	graphqlAPIRepo repository.GraphQLAPIRepository
}

func setupImportTest(t *testing.T) *importTestDeps {
	t.Helper()

	tmpDir := t.TempDir()
	sqlDB, err := sql.Open("sqlite3", filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if _, err := sqlDB.Exec("PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("enable fks: %v", err)
	}
	db := &database.DB{DB: sqlDB}
	t.Cleanup(func() { db.Close() })

	schema, err := os.ReadFile(filepath.Join("..", "database", "schema.sqlite.sql"))
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatalf("apply schema: %v", err)
	}

	// Seed org, project, gateway.
	if _, err := db.Exec(`INSERT INTO organizations (uuid, handle, display_name, region, idp_organization_ref_uuid, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'idp-ref', datetime('now'), datetime('now'))`,
		importTestOrgID, "h-"+importTestOrgID, "Import Org", "default"); err != nil {
		t.Fatalf("seed org: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (uuid, handle, display_name, organization_uuid, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, datetime('now'), datetime('now'))`,
		importTestProjectID, "default", "Default", importTestOrgID, ""); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO gateways (uuid, organization_uuid, handle, display_name, description, properties, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, datetime('now'), datetime('now'))`,
		importTestGatewayID, importTestOrgID, "gw1", "Gateway 1", "", "{}"); err != nil {
		t.Fatalf("seed gateway: %v", err)
	}

	apiRepo := repository.NewAPIRepo(db)
	providerRepo := repository.NewLLMProviderRepo(db)
	templateRepo := repository.NewLLMProviderTemplateRepo(db)
	proxyRepo := repository.NewLLMProxyRepo(db)
	mcpProxyRepo := repository.NewMCPProxyRepo(db)
	reg := repository.NewArtifactTableRegistry()
	artifactRepo := repository.NewArtifactRepo(db, reg)
	deploymentRepo := repository.NewDeploymentRepo(db, reg)
	gatewayRepo := repository.NewGatewayRepo(db)
	projectRepo := repository.NewProjectRepo(db)
	graphqlAPIRepo := repository.NewGraphQLAPIRepo(db, reg)

	cfg := &config.Server{}
	cfg.Deployments.MaxPerAPIGateway = 10

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	agentProxyRepo := repository.NewAgentProxyRepo(db)
	svc := NewArtifactImportService(apiRepo, providerRepo, templateRepo, proxyRepo, mcpProxyRepo, agentProxyRepo, graphqlAPIRepo,
		artifactRepo, deploymentRepo, gatewayRepo, projectRepo, cfg, logger, fakeMCPServerInfoFetcher{}, nil)

	return &importTestDeps{
		svc:            svc,
		db:             db,
		artifactRepo:   artifactRepo,
		apiRepo:        apiRepo,
		templateRepo:   templateRepo,
		deployment:     deploymentRepo,
		graphqlAPIRepo: graphqlAPIRepo,
	}
}

func restImportRequest(id, name, displayName string) dto.ImportGatewayArtifactRequest {
	return dto.ImportGatewayArtifactRequest{
		DPID:   id,
		Status: "deployed",
		Configuration: dto.ArtifactImportConfig{
			APIVersion: "api-platform.wso2.com/v1",
			Kind:       constants.RestApi,
			Metadata:   dto.ArtifactImportMetadata{Name: name, Annotations: projectAnnotations("default")},
			Spec: map[string]interface{}{
				"displayName": displayName,
				"version":     "v1.0",
				"context":     "/weather",
			},
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
}

func TestArtifactImport_CreateRestAPI(t *testing.T) {
	d := setupImportTest(t)

	const id = "11111111-1111-1111-1111-111111111111"
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, restImportRequest(id, "weather-api", "Weather API"))
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}

	// The control plane mints its own UUID; it must NOT reuse the data-plane UUID.
	if resp.ID == "" || resp.ID == id {
		t.Errorf("response ID = %q, want a freshly generated CP UUID (not the DP UUID %q)", resp.ID, id)
	}
	cpID := resp.ID
	if resp.Origin != constants.OriginDP {
		t.Errorf("response Origin = %q, want DP", resp.Origin)
	}
	if resp.Status != "deployed" {
		t.Errorf("response Status = %q, want deployed", resp.Status)
	}

	// Artifact row should exist with origin DP under the CP-generated UUID.
	art, err := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if err != nil || art == nil {
		t.Fatalf("GetByUUID returned (%v, %v)", art, err)
	}
	if art.Origin != constants.OriginDP {
		t.Errorf("artifact origin = %q, want DP", art.Origin)
	}
	if art.Type != constants.RestApi {
		t.Errorf("artifact kind = %q, want RestApi", art.Type)
	}

	// Deployment status should be DEPLOYED on the gateway.
	depID, status, _, err := d.deployment.GetStatus(cpID, importTestOrgID, importTestGatewayID)
	if err != nil {
		t.Fatalf("GetStatus error = %v", err)
	}
	if depID == "" || status != model.DeploymentStatusDeployed {
		t.Errorf("deployment status = (%q,%q), want non-empty DEPLOYED", depID, status)
	}
}

func graphqlImportRequest(id, name, displayName string) dto.ImportGatewayArtifactRequest {
	return dto.ImportGatewayArtifactRequest{
		DPID:   id,
		Status: "deployed",
		Configuration: dto.ArtifactImportConfig{
			APIVersion: "gateway.api-platform.wso2.com/v1",
			Kind:       constants.GraphQLApi,
			Metadata:   dto.ArtifactImportMetadata{Name: name, Annotations: projectAnnotations("default")},
			Spec: map[string]interface{}{
				"displayName": displayName,
				"version":     "v1.0",
				"context":     "/countries",
				// upstream is deliberately omitted so resolveSchema's introspection
				// fetch short-circuits without a real network call — this test only
				// asserts the artifact lands, not schema resolution.
			},
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
}

func TestArtifactImport_CreateGraphQLAPI(t *testing.T) {
	d := setupImportTest(t)

	const id = "55555555-5555-5555-5555-555555555555"
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, graphqlImportRequest(id, "countries-graphql", "Countries GraphQL API"))
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}

	// The control plane mints its own UUID; it must NOT reuse the data-plane UUID.
	if resp.ID == "" || resp.ID == id {
		t.Errorf("response ID = %q, want a freshly generated CP UUID (not the DP UUID %q)", resp.ID, id)
	}
	cpID := resp.ID
	if resp.Origin != constants.OriginDP {
		t.Errorf("response Origin = %q, want DP", resp.Origin)
	}

	// Artifact row should exist with origin DP and kind GraphQLApi under the
	// CP-generated UUID.
	art, err := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if err != nil || art == nil {
		t.Fatalf("GetByUUID returned (%v, %v)", art, err)
	}
	if art.Origin != constants.OriginDP {
		t.Errorf("artifact origin = %q, want DP", art.Origin)
	}
	if art.Type != constants.GraphQLApi {
		t.Errorf("artifact kind = %q, want GraphQLApi", art.Type)
	}

	graphqlAPI, err := d.graphqlAPIRepo.GetByUUID(cpID, importTestOrgID)
	if err != nil || graphqlAPI == nil {
		t.Fatalf("GetByUUID returned (%v, %v)", graphqlAPI, err)
	}
	if graphqlAPI.Kind != constants.GraphQLApi {
		t.Errorf("GraphQLAPI.Kind = %q, want GraphQLApi", graphqlAPI.Kind)
	}

	// Deployment status should be DEPLOYED on the gateway.
	depID, status, _, err := d.deployment.GetStatus(cpID, importTestOrgID, importTestGatewayID)
	if err != nil {
		t.Fatalf("GetStatus error = %v", err)
	}
	if depID == "" || status != model.DeploymentStatusDeployed {
		t.Errorf("deployment status = (%q,%q), want non-empty DEPLOYED", depID, status)
	}
}

func TestArtifactImport_RestAPIFlatOperationsPreserved(t *testing.T) {
	d := setupImportTest(t)

	req := restImportRequest("11111111-1111-1111-1111-111111111112", "flat-ops-api", "Flat Ops API")
	req.Configuration.Spec["operations"] = []interface{}{
		map[string]interface{}{"method": "get", "path": "/weather/{city}"},
		map[string]interface{}{
			"method": "POST",
			"path":   "/alerts",
			"policies": []interface{}{
				map[string]interface{}{"name": "set-headers", "version": "v1"},
			},
		},
	}

	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}

	api, err := d.apiRepo.GetAPIByUUID(resp.ID, importTestOrgID)
	if err != nil || api == nil {
		t.Fatalf("GetAPIByUUID returned (%v, %v)", api, err)
	}
	ops := api.Configuration.Operations
	if len(ops) != 2 {
		t.Fatalf("stored %d operations, want 2", len(ops))
	}
	want := []struct{ method, path string }{{"GET", "/weather/{city}"}, {"POST", "/alerts"}}
	for i, w := range want {
		if ops[i].Request == nil {
			t.Fatalf("operation %d has nil request", i)
		}
		if ops[i].Request.Method != w.method || ops[i].Request.Path != w.path {
			t.Errorf("operation %d = (%q, %q), want (%q, %q)", i, ops[i].Request.Method, ops[i].Request.Path, w.method, w.path)
		}
	}
	if p := ops[1].Request.Policies; len(p) != 1 || p[0].Name != "set-headers" || p[0].Version != "v1" {
		t.Errorf("operation 1 policies = %+v, want [set-headers v1]", p)
	}
}

func TestArtifactImport_RestAPIMatchOperationsPreserved(t *testing.T) {
	d := setupImportTest(t)

	req := restImportRequest("11111111-1111-1111-1111-111111111114", "match-ops-api", "Match Ops API")
	req.Configuration.Spec["operations"] = []interface{}{
		map[string]interface{}{
			// The match form takes precedence over the simple fields.
			"method": "DELETE",
			"path":   "/ignored",
			"match": map[string]interface{}{
				"method":  "post",
				"path":    map[string]interface{}{"type": "Exact", "value": "/alerts/{id}"},
				"headers": []interface{}{map[string]interface{}{"name": "x-tenant", "value": "a"}},
			},
			"policies": []interface{}{
				map[string]interface{}{"name": "set-headers", "version": "v1"},
			},
		},
	}

	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}

	api, err := d.apiRepo.GetAPIByUUID(resp.ID, importTestOrgID)
	if err != nil || api == nil {
		t.Fatalf("GetAPIByUUID returned (%v, %v)", api, err)
	}
	ops := api.Configuration.Operations
	if len(ops) != 1 || ops[0].Request == nil {
		t.Fatalf("stored operations = %+v, want 1 with a request", ops)
	}
	if r := ops[0].Request; r.Method != "POST" || r.Path != "/alerts/{id}" {
		t.Errorf("operation = (%q, %q), want (POST, /alerts/{id}) from match", r.Method, r.Path)
	}
	if p := ops[0].Request.Policies; len(p) != 1 || p[0].Name != "set-headers" || p[0].Version != "v1" {
		t.Errorf("operation policies = %+v, want [set-headers v1]", p)
	}
}

func TestArtifactImport_RestAPIMatchOnlyOperation(t *testing.T) {
	d := setupImportTest(t)

	req := restImportRequest("11111111-1111-1111-1111-111111111116", "match-only-api", "Match Only API")
	req.Configuration.Spec["operations"] = []interface{}{
		// No flat method/path: the match block is the only source of the request.
		map[string]interface{}{
			"match": map[string]interface{}{
				"method": "patch",
				"path":   map[string]interface{}{"value": "/alerts/{id}"},
			},
		},
	}

	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	api, err := d.apiRepo.GetAPIByUUID(resp.ID, importTestOrgID)
	if err != nil || api == nil {
		t.Fatalf("GetAPIByUUID returned (%v, %v)", api, err)
	}
	ops := api.Configuration.Operations
	if len(ops) != 1 || ops[0].Request == nil {
		t.Fatalf("stored operations = %+v, want 1 with a request", ops)
	}
	if r := ops[0].Request; r.Method != "PATCH" || r.Path != "/alerts/{id}" {
		t.Errorf("operation = (%q, %q), want (PATCH, /alerts/{id}) from match", r.Method, r.Path)
	}
}

func TestArtifactImport_RestAPIOperationsReplacedOnNewerPush(t *testing.T) {
	d := setupImportTest(t)

	const id = "11111111-1111-1111-1111-111111111115"
	first := restImportRequest(id, "replace-ops-api", "Replace Ops API")
	first.Configuration.Spec["operations"] = []interface{}{
		map[string]interface{}{"method": "GET", "path": "/alerts"},
	}
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, withDeployedAt(first, baseDeployedAt))
	if err != nil {
		t.Fatalf("first import: %v", err)
	}

	second := restImportRequest(id, "replace-ops-api", "Replace Ops API")
	second.Configuration.Spec["operations"] = []interface{}{
		map[string]interface{}{"method": "PUT", "path": "/alerts/{id}"},
	}
	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, withDeployedAt(second, newerDeployedAt)); err != nil {
		t.Fatalf("second import: %v", err)
	}

	api, err := d.apiRepo.GetAPIByUUID(resp.ID, importTestOrgID)
	if err != nil || api == nil {
		t.Fatalf("GetAPIByUUID returned (%v, %v)", api, err)
	}
	ops := api.Configuration.Operations
	if len(ops) != 1 || ops[0].Request == nil || ops[0].Request.Method != "PUT" || ops[0].Request.Path != "/alerts/{id}" {
		t.Errorf("stored operations = %+v, want exactly the newer push's single PUT operation (replaced, not merged)", ops)
	}
}

func TestArtifactImport_RestAPIMalformedOperationRejected(t *testing.T) {
	d := setupImportTest(t)

	// A non-string method passes the nested decode (which ignores it) but fails the flat one.
	req := restImportRequest("11111111-1111-1111-1111-111111111113", "bad-ops-api", "Bad Ops API")
	req.Configuration.Spec["operations"] = []interface{}{
		map[string]interface{}{"method": 42, "path": "/weather"},
	}

	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req); err == nil {
		t.Fatal("Import() error = nil, want a decode error for a non-string method")
	}
}

func TestNormalizeGatewayRestOperations_KeepsNestedRequest(t *testing.T) {
	spec := map[string]interface{}{
		"operations": []interface{}{
			map[string]interface{}{"method": "post", "path": "/alerts"},
			map[string]interface{}{
				"name":    "getWeather",
				"request": map[string]interface{}{"method": "GET", "path": "/weather/{city}"},
			},
		},
	}
	var cfg model.RestAPIConfig
	cfg.Operations = []model.Operation{
		{},
		{Name: "getWeather", Request: &model.OperationRequest{Method: "GET", Path: "/weather/{city}"}},
	}

	if err := normalizeGatewayRestOperations(spec, &cfg); err != nil {
		t.Fatalf("normalizeGatewayRestOperations() error = %v", err)
	}

	if r := cfg.Operations[0].Request; r == nil || r.Method != "POST" || r.Path != "/alerts" {
		t.Errorf("flat operation request = %+v, want POST /alerts", r)
	}
	if op := cfg.Operations[1]; op.Name != "getWeather" || op.Request.Method != "GET" || op.Request.Path != "/weather/{city}" {
		t.Errorf("nested operation = %+v (request %+v), want it unchanged", op, op.Request)
	}
}

func TestArtifactImport_UnsupportedKind(t *testing.T) {
	d := setupImportTest(t)
	req := restImportRequest("22222222-2222-2222-2222-222222222222", "x", "X")
	req.Configuration.Kind = "Nonexistent"

	_, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req)
	if !apperror.ValidationFailed.Is(err) {
		t.Fatalf("Import() error = %v, want ErrArtifactInvalidKind", err)
	}
}

func TestArtifactImport_MissingProjectForProjectScopedKind(t *testing.T) {
	d := setupImportTest(t)
	req := restImportRequest("33333333-3333-3333-3333-333333333333", "x", "X")
	req.Configuration.Metadata.Annotations = nil // REST requires a project

	_, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req)
	if !apperror.ValidationFailed.Is(err) {
		t.Fatalf("Import() error = %v, want ErrInvalidInput", err)
	}
}

func TestArtifactImport_NonexistentProject(t *testing.T) {
	d := setupImportTest(t)
	const id = "44444444-4444-4444-4444-444444444444"
	req := restImportRequest(id, "x", "X")
	req.Configuration.Metadata.Annotations = projectAnnotations("no-such-project")

	// Project provided but not present in the org -> the import fails with ErrProjectNotFound
	// and no artifact is created.
	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req); !apperror.ProjectNotFound.Is(err) {
		t.Fatalf("Import() error = %v, want ErrProjectNotFound", err)
	}
	art, err := d.artifactRepo.GetByHandle("x", importTestOrgID)
	if err != nil {
		t.Fatalf("GetByHandle: %v", err)
	}
	if art != nil {
		t.Errorf("artifact was created despite the project not existing in the org")
	}
}

// TestArtifactImport_ResolvesProjectByHandleNotDisplayName is the regression guard for #2678:
// the project-id annotation carries the project handle, not the display name. The seeded
// project has handle "default" and display name "Default". A push whose annotation is the
// handle ("default") must resolve and create the artifact; a push whose annotation is the
// display name ("Default") must be rejected with ProjectNotFound.
func TestArtifactImport_ResolvesProjectByHandleNotDisplayName(t *testing.T) {
	d := setupImportTest(t)

	// The display name ("Default") is not a handle -> the import must fail.
	byDisplayName := restImportRequest("55555555-5555-5555-5555-555555555555", "by-display-name", "By Display Name")
	byDisplayName.Configuration.Metadata.Annotations = projectAnnotations("Default")
	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, byDisplayName); !apperror.ProjectNotFound.Is(err) {
		t.Fatalf("Import(display name) error = %v, want ErrProjectNotFound", err)
	}
	if art, err := d.artifactRepo.GetByHandle("by-display-name", importTestOrgID); err != nil {
		t.Fatalf("GetByHandle: %v", err)
	} else if art != nil {
		t.Errorf("artifact was created for a display-name project reference")
	}

	// The handle ("default") resolves -> the import succeeds and lands in the project.
	byHandle := restImportRequest("66666666-6666-6666-6666-666666666666", "by-handle", "By Handle")
	byHandle.Configuration.Metadata.Annotations = projectAnnotations("default")
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, byHandle)
	if err != nil {
		t.Fatalf("Import(handle) error = %v", err)
	}
	apiModel, err := d.apiRepo.GetAPIByUUID(resp.ID, importTestOrgID)
	if err != nil {
		t.Fatalf("GetAPIByUUID: %v", err)
	}
	if apiModel == nil {
		t.Fatalf("artifact was not created for a valid handle project reference")
	}
	if apiModel.ProjectID != importTestProjectID {
		t.Errorf("artifact ProjectID = %q, want %q (the project resolved by handle)", apiModel.ProjectID, importTestProjectID)
	}
}

func TestArtifactImport_CPArtifactMetadataNotOverwritten(t *testing.T) {
	d := setupImportTest(t)

	const DPId = "55555555-5555-5555-5555-555555555556"
	// Pre-create a CP-originated REST API. The control plane mints its own UUID on
	// create, so capture the assigned UUID instead of assuming one.
	cpAPI := &model.API{
		Handle:          "cp-api",
		Name:            "Original CP Name",
		Version:         "v1.0",
		Kind:            constants.RestApi,
		ProjectID:       importTestProjectID,
		OrganizationID:  importTestOrgID,
		Origin:          constants.OriginCP,
		LifeCycleStatus: "CREATED",
		Configuration:   model.RestAPIConfig{Name: "Original CP Name", Version: "v1.0", Transport: []string{"https"}},
	}
	if err := d.apiRepo.CreateAPI(cpAPI); err != nil {
		t.Fatalf("seed CP api: %v", err)
	}
	cpID := cpAPI.ID // UUID assigned by the control plane on create

	// The gateway creates the same handle (with a different DP UUID and minor
	// differences) and pushes it to the control plane. Because the artifact's origin is
	// CP, its metadata must be preserved even though this gateway syncs metadata; the
	// push should only add a new deployment entry for the existing CP artifact.
	req := restImportRequest(DPId, "cp-api", "Hacked Name")
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}

	// The push must re-attach to the existing CP artifact (matched by handle) rather
	// than mint a new artifact or adopt the data-plane UUID.
	if resp.ID != cpID {
		t.Errorf("import response ID = %q, want existing CP UUID %q", resp.ID, cpID)
	}

	art, _ := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if art == nil {
		t.Fatal("artifact missing after import")
	}
	if art.Name != "Original CP Name" {
		t.Errorf("CP artifact name overwritten to %q; metadata must not change for origin CP", art.Name)
	}
	if art.Origin != constants.OriginCP {
		t.Errorf("origin changed to %q; must stay CP", art.Origin)
	}

	// A new deployment entry must have been added for the CP artifact on this gateway.
	depID, status, _, err := d.deployment.GetStatus(cpID, importTestOrgID, importTestGatewayID)
	if err != nil {
		t.Fatalf("GetStatus error = %v", err)
	}
	if depID == "" || status != model.DeploymentStatusDeployed {
		t.Errorf("deployment status = (%q, %q), want a new DEPLOYED entry for the CP artifact", depID, status)
	}
}

func TestArtifactImport_DPArtifactMetadataUpdatedOnNewerPush(t *testing.T) {
	d := setupImportTest(t)

	const id = "66666666-6666-6666-6666-666666666666"
	// First import creates the DP artifact and sets the metadata watermark.
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id, "dp-api", "First Name"), baseDeployedAt))
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	cpID := resp.ID
	// Second import (same handle) carries a strictly newer DeployedAt, so it wins and
	// updates the working-copy display name (last-in-wins).
	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id, "dp-api", "Second Name"), newerDeployedAt)); err != nil {
		t.Fatalf("second import: %v", err)
	}

	art, _ := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if art == nil || art.Name != "Second Name" {
		t.Errorf("DP artifact name = %v, want updated to 'Second Name' for a newer-DeployedAt push", art)
	}
}

func TestArtifactImport_DPArtifactMetadataNotUpdatedOnStalePush(t *testing.T) {
	d := setupImportTest(t)

	const id = "77777777-7777-7777-7777-777777777777"
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id, "dp-api", "First Name"), baseDeployedAt))
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	cpID := resp.ID
	// The re-push carries an OLDER DeployedAt than the watermark, so it is stale: the
	// working copy/metadata must be left untouched.
	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id, "dp-api", "Second Name"), olderDeployedAt)); err != nil {
		t.Fatalf("second import: %v", err)
	}

	art, _ := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if art == nil || art.Name != "First Name" {
		t.Errorf("DP artifact name = %v, want unchanged 'First Name' for a stale (older-DeployedAt) push", art)
	}
}

// failOnceImporter wraps a real importer and returns a synthetic unique-constraint violation
// on its first Import call, delegating to the real importer thereafter. It deterministically
// simulates the TOCTOU race in which a concurrent same-handle push wins the create and this
// push's INSERT is rejected by the (organization_uuid, handle) unique index.
type failOnceImporter struct {
	delegate GatewayArtifactImporter
	calls    int
}

func (f *failOnceImporter) Kind() string          { return f.delegate.Kind() }
func (f *failOnceImporter) RequiresProject() bool { return f.delegate.RequiresProject() }
func (f *failOnceImporter) Import(ctx *ImportContext) (*ImportResult, error) {
	f.calls++
	if f.calls == 1 {
		// A representative SQLite unique-violation string; IsUniqueViolation matches it.
		return nil, errors.New("insert failed: UNIQUE constraint failed: rest_apis.organization_uuid, rest_apis.handle")
	}
	return f.delegate.Import(ctx)
}

// TestArtifactImport_RetriesAsUpdateOnHandleConflict verifies the TOCTOU fix: when the per-kind
// importer's create loses a concurrent same-handle race (unique violation), the service
// re-resolves by handle and retries as an Update — and last-in-wins still applies (the newer
// push wins the working copy).
func TestArtifactImport_RetriesAsUpdateOnHandleConflict(t *testing.T) {
	d := setupImportTest(t)

	const id1 = "99999999-9999-9999-9999-999999999991"
	// The "winning" gateway creates and imports the handle first.
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id1, "shared-handle", "First Name"), baseDeployedAt))
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	cpID := resp.ID

	// Force the second (newer) push's first importer call to fail with a unique violation,
	// as if its INSERT lost the create race.
	real := d.svc.importers[constants.RestApi]
	fake := &failOnceImporter{delegate: real}
	d.svc.importers[constants.RestApi] = fake
	t.Cleanup(func() { d.svc.importers[constants.RestApi] = real })

	const id2 = "99999999-9999-9999-9999-999999999992"
	resp2, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id2, "shared-handle", "Second Name"), newerDeployedAt))
	if err != nil {
		t.Fatalf("second import should recover via retry, got error: %v", err)
	}
	if fake.calls < 2 {
		t.Fatalf("importer was not retried after the unique violation: calls = %d, want >= 2", fake.calls)
	}
	// The retry re-resolved to the existing artifact (same CP UUID, no duplicate minted).
	if resp2.ID != cpID {
		t.Errorf("retry returned a different artifact: got %q, want existing %q", resp2.ID, cpID)
	}
	// Last-in-wins preserved on the retry's Update path: the newer push wins the working copy.
	art, _ := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if art == nil || art.Name != "Second Name" {
		t.Errorf("artifact name = %v, want 'Second Name' (newer push wins on retry)", art)
	}
}

// TestArtifactImport_RetryPreservesLastInWinsForStalePush verifies that when the losing push
// is stale (older DeployedAt), the retry re-runs the last-in-wins decision and leaves the
// working copy untouched (SkipWorkingCopy) rather than clobbering the newer winner.
func TestArtifactImport_RetryPreservesLastInWinsForStalePush(t *testing.T) {
	d := setupImportTest(t)

	const id1 = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaa1"
	// The winner imports with the NEWER deployment time.
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id1, "stale-handle", "Winner Name"), newerDeployedAt))
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	cpID := resp.ID

	real := d.svc.importers[constants.RestApi]
	fake := &failOnceImporter{delegate: real}
	d.svc.importers[constants.RestApi] = fake
	t.Cleanup(func() { d.svc.importers[constants.RestApi] = real })

	const id2 = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaa2"
	// The loser pushes with an OLDER deployment time; after the forced conflict + retry it
	// must be treated as stale and NOT overwrite the winner's metadata.
	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id2, "stale-handle", "Loser Name"), olderDeployedAt)); err != nil {
		t.Fatalf("second import should recover via retry, got error: %v", err)
	}
	if fake.calls < 2 {
		t.Fatalf("importer was not retried after the unique violation: calls = %d, want >= 2", fake.calls)
	}
	art, _ := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if art == nil || art.Name != "Winner Name" {
		t.Errorf("artifact name = %v, want unchanged 'Winner Name' (stale loser must not win on retry)", art)
	}
}

// TestImportersReturnUniqueViolationOnDuplicateHandle verifies the load-bearing assumption of
// the TOCTOU retry: for EVERY artifact kind, a duplicate (organization_uuid, handle) create
// surfaces an error that repository.IsUniqueViolation detects — so importValidated actually
// retries as an update. It runs against the real SQLite driver.
//
// Deployable kinds are exercised through importer.Import with ctx.Existing == nil (the losing
// push's view of the race) after the row already exists, so the importer takes its Create branch
// and hits the child table's UNIQUE(organization_uuid, handle) index. LLM provider templates are
// org-level and the template importer re-resolves existence internally (GetByID) on every call,
// so a duplicate create is only reachable under a true concurrent race; the violation therefore
// originates in templateRepo.Create — which the importer propagates verbatim via %w — and is
// verified at the repo layer here.
func TestImportersReturnUniqueViolationOnDuplicateHandle(t *testing.T) {
	// createCtx builds the losing push's context: Existing == nil (it read before the winner
	// committed) forces the importer's Create branch even though the row now exists.
	createCtx := func(req dto.ImportGatewayArtifactRequest, projectID string) *ImportContext {
		return &ImportContext{
			OrgID:         importTestOrgID,
			GatewayID:     importTestGatewayID,
			DPID:          req.DPID,
			Configuration: req.Configuration,
			Status:        req.Status,
			ProjectID:     projectID,
			ID:            "cp-" + req.DPID,
			Existing:      nil,
		}
	}
	assertViolation := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("expected a unique-constraint violation, got nil")
		}
		if !repository.IsUniqueViolation(err) {
			t.Fatalf("error is not detected as a unique violation by repository.IsUniqueViolation: %v", err)
		}
	}

	t.Run("RestApi", func(t *testing.T) {
		d := setupImportTest(t)
		mustImport(t, d, restImportRequest("dp-rest-w", "dup-rest", "Rest Winner"))
		imp := d.svc.importers[constants.RestApi]
		_, err := imp.Import(createCtx(restImportRequest("dp-rest-l", "dup-rest", "Rest Loser"), importTestProjectID))
		assertViolation(t, err)
	})

	t.Run("LLMProvider", func(t *testing.T) {
		d := setupImportTest(t)
		mustImport(t, d, dpTemplateReq("dp-tmpl", "dup-tmpl", "Tmpl"))
		mustImport(t, d, dpProviderReq("dp-prov-w", "dup-prov", "Prov Winner", "dup-tmpl"))
		imp := d.svc.importers[constants.LLMProvider]
		_, err := imp.Import(createCtx(dpProviderReq("dp-prov-l", "dup-prov", "Prov Loser", "dup-tmpl"), ""))
		assertViolation(t, err)
	})

	t.Run("LLMProxy", func(t *testing.T) {
		d := setupImportTest(t)
		mustImport(t, d, dpTemplateReq("dp-tmpl2", "dup-tmpl2", "Tmpl"))
		mustImport(t, d, dpProviderReq("dp-prov2", "dup-prov2", "Prov", "dup-tmpl2"))
		mustImport(t, d, dpProxyReq("dp-proxy-w", "dup-proxy", "Proxy Winner", "dup-prov2"))
		imp := d.svc.importers[constants.LLMProxy]
		_, err := imp.Import(createCtx(dpProxyReq("dp-proxy-l", "dup-proxy", "Proxy Loser", "dup-prov2"), importTestProjectID))
		assertViolation(t, err)
	})

	t.Run("MCPProxy", func(t *testing.T) {
		d := setupImportTest(t)
		mustImport(t, d, dpMCPReq("dp-mcp-w", "dup-mcp", "Mcp Winner"))
		imp := d.svc.importers[constants.MCPProxy]
		_, err := imp.Import(createCtx(dpMCPReq("dp-mcp-l", "dup-mcp", "Mcp Loser"), importTestProjectID))
		assertViolation(t, err)
	})

	t.Run("LLMProviderTemplate", func(t *testing.T) {
		d := setupImportTest(t)
		mustImport(t, d, dpTemplateReq("dp-tmpl-t", "dup-tmpl-t", "Tmpl Winner"))
		// The template importer re-resolves by handle internally, so a single-threaded second
		// Import would take the Update branch. Drive the duplicate at the repo layer — this is
		// exactly the error importer.Import wraps and returns under a genuine concurrent race.
		err := d.templateRepo.Create(&model.LLMProviderTemplate{
			ID:               "dup-tmpl-t",
			OrganizationUUID: importTestOrgID,
			Name:             "Tmpl Loser",
			Origin:           constants.OriginDP,
		})
		assertViolation(t, err)
	})
}

func TestArtifactImport_UndeployedStatus(t *testing.T) {
	d := setupImportTest(t)

	const id = "88888888-8888-8888-8888-888888888888"
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, restImportRequest(id, "u-api", "U API"))
	if err != nil {
		t.Fatalf("create import: %v", err)
	}
	cpID := resp.ID
	// Push an undeployed status.
	req := restImportRequest(id, "u-api", "U API")
	req.Status = "undeployed"
	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req); err != nil {
		t.Fatalf("undeploy import: %v", err)
	}

	_, status, _, err := d.deployment.GetStatus(cpID, importTestOrgID, importTestGatewayID)
	if err != nil {
		t.Fatalf("GetStatus error = %v", err)
	}
	if status != model.DeploymentStatusUndeployed {
		t.Errorf("status = %q, want UNDEPLOYED", status)
	}
	// Artifact must still exist.
	if art, _ := d.artifactRepo.GetByUUID(cpID, importTestOrgID); art == nil {
		t.Error("artifact was removed; it must remain in an undeployed state")
	}
}

func TestArtifactImport_LLMProviderTemplate_OrgLevelNoDeployment(t *testing.T) {
	d := setupImportTest(t)

	const id = "99999999-9999-9999-9999-999999999999"
	req := dto.ImportGatewayArtifactRequest{
		DPID:   id,
		Status: "deployed",
		Configuration: dto.ArtifactImportConfig{
			APIVersion: "api-platform.wso2.com/v1",
			Kind:       constants.LLMProviderTemplate,
			// No project — org-level kind.
			Metadata: dto.ArtifactImportMetadata{Name: "openai-template"},
			Spec:     map[string]interface{}{"displayName": "OpenAI Template"},
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if resp.Origin != constants.OriginDP {
		t.Errorf("response origin = %q, want DP", resp.Origin)
	}
	cpID := resp.ID

	tmpl, err := d.templateRepo.GetByUUID(cpID, importTestOrgID)
	if err != nil || tmpl == nil {
		t.Fatalf("template GetByUUID = (%v, %v)", tmpl, err)
	}
	if tmpl.Origin != constants.OriginDP {
		t.Errorf("template origin = %q, want DP", tmpl.Origin)
	}
	// Templates have no per-gateway deployment status.
	depID, _, _, err := d.deployment.GetStatus(cpID, importTestOrgID, importTestGatewayID)
	if err != nil {
		t.Fatalf("GetStatus error = %v", err)
	}
	if depID != "" {
		t.Errorf("template should not have a deployment status row, got deploymentID %q", depID)
	}
}

func TestArtifactImport_Enforcement_ReadOnlyAndDeletion(t *testing.T) {
	d := setupImportTest(t)

	const id = "b0000000-0000-0000-0000-000000000001"
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, restImportRequest(id, "guarded-api", "Guarded API"))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	cpID := resp.ID

	// The REST read path must surface origin=DP so the service guards can act on it.
	api, err := d.apiRepo.GetAPIByUUID(cpID, importTestOrgID)
	if err != nil || api == nil {
		t.Fatalf("GetAPIByUUID = (%v, %v)", api, err)
	}
	if api.Origin != constants.OriginDP {
		t.Fatalf("api.Origin = %q, want DP", api.Origin)
	}

	// Update of a DP artifact is blocked.
	if err := ensureOriginMutable(api.Origin); !apperror.ArtifactReadOnly.Is(err) {
		t.Errorf("ensureOriginMutable = %v, want ErrArtifactReadOnly", err)
	}

	// While deployed, deletion is blocked.
	active, err := d.deployment.HasActiveDeployment(cpID, importTestOrgID)
	if err != nil {
		t.Fatalf("HasActiveDeployment: %v", err)
	}
	if !active {
		t.Fatal("HasActiveDeployment = false, want true for a deployed artifact")
	}
	if err := ensureOriginDeletable(d.deployment, api.Origin, cpID, importTestOrgID); !apperror.ArtifactDeployed.Is(err) {
		t.Errorf("ensureOriginDeletable (deployed) = %v, want ErrArtifactDeployed", err)
	}

	// Once undeployed on the gateway, deletion is permitted.
	undeploy := restImportRequest(id, "guarded-api", "Guarded API")
	undeploy.Status = "undeployed"
	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, undeploy); err != nil {
		t.Fatalf("undeploy import: %v", err)
	}
	active, err = d.deployment.HasActiveDeployment(cpID, importTestOrgID)
	if err != nil {
		t.Fatalf("HasActiveDeployment after undeploy: %v", err)
	}
	if active {
		t.Fatal("HasActiveDeployment = true after undeploy, want false")
	}
	if err := ensureOriginDeletable(d.deployment, api.Origin, cpID, importTestOrgID); err != nil {
		t.Errorf("ensureOriginDeletable (undeployed) = %v, want nil", err)
	}
}

func TestArtifactGuard_CPArtifactUnaffected(t *testing.T) {
	// CP-origin artifacts are never read-only and not subject to the DP deletion guard.
	if err := ensureOriginMutable(constants.OriginCP); err != nil {
		t.Errorf("ensureOriginMutable(CP) = %v, want nil", err)
	}
	d := setupImportTest(t)
	if err := ensureOriginDeletable(d.deployment, constants.OriginCP, "any", importTestOrgID); err != nil {
		t.Errorf("ensureOriginDeletable(CP) = %v, want nil", err)
	}
}

func TestArtifactImport_AllSupportedKindsRegistered(t *testing.T) {
	d := setupImportTest(t)
	for _, kind := range []string{
		constants.RestApi,
		constants.LLMProvider,
		constants.LLMProviderTemplate,
		constants.LLMProxy,
		constants.MCPProxy,
		constants.GraphQLApi,
	} {
		importer, ok := d.svc.importers[kind]
		if !ok {
			t.Errorf("no importer registered for kind %q", kind)
			continue
		}
		if importer.Kind() != kind {
			t.Errorf("importer for %q reports Kind() = %q", kind, importer.Kind())
		}
	}
}

func TestArtifactImport_ProxyMissingProvider(t *testing.T) {
	d := setupImportTest(t)

	req := dto.ImportGatewayArtifactRequest{
		DPID:   "c0000000-0000-0000-0000-0000000000ff",
		Status: "deployed",
		Configuration: dto.ArtifactImportConfig{
			APIVersion: "api-platform.wso2.com/v1",
			Kind:       constants.LLMProxy,
			Metadata:   dto.ArtifactImportMetadata{Name: "orphan-proxy", Annotations: projectAnnotations("default")},
			Spec:       map[string]interface{}{"provider": map[string]interface{}{"id": "does-not-exist-handle"}},
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	_, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req)
	if !apperror.ValidationFailed.Is(err) {
		t.Fatalf("Import() error = %v, want ErrInvalidInput for a missing provider reference", err)
	}
}

func TestArtifactImport_UndeployThenRedeploy(t *testing.T) {
	d := setupImportTest(t)

	const id = "ab000000-0000-0000-0000-000000000001"

	// 1. Initial deploy (sets the metadata watermark).
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id, "rd-api", "Original Name"), baseDeployedAt))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	cpID := resp.ID
	dep1, st1, _, err := d.deployment.GetStatus(cpID, importTestOrgID, importTestGatewayID)
	if err != nil || dep1 == "" || st1 != model.DeploymentStatusDeployed {
		t.Fatalf("after deploy: dep=%q status=%q err=%v", dep1, st1, err)
	}

	// 2. Gateway delete -> undeploy push: artifact stays, status flips to UNDEPLOYED,
	//    no new deployment, metadata untouched. The data-plane UUID is regenerated on
	//    recreate, so the undeploy is matched by handle, not UUID.
	undeploy := restImportRequest("ab000000-0000-0000-0000-0000000000ff", "rd-api", "Hacked On Undeploy")
	undeploy.Status = "undeployed"
	undeployResp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, undeploy)
	if err != nil {
		t.Fatalf("undeploy: %v", err)
	}
	// Undeploy must resolve to the same CP artifact (by handle) and echo its CP UUID.
	if undeployResp.ID != cpID {
		t.Errorf("undeploy resolved CP ID = %q, want %q (matched by handle)", undeployResp.ID, cpID)
	}
	depU, stU, _, _ := d.deployment.GetStatus(cpID, importTestOrgID, importTestGatewayID)
	if stU != model.DeploymentStatusUndeployed {
		t.Errorf("after undeploy status = %q, want UNDEPLOYED", stU)
	}
	if depU != dep1 {
		t.Errorf("undeploy must not create a new deployment (dep1=%q depU=%q)", dep1, depU)
	}
	art, _ := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if art == nil {
		t.Fatal("artifact was deleted on undeploy; it must remain")
	}
	if art.Name != "Original Name" {
		t.Errorf("undeploy changed metadata name to %q; metadata must be untouched", art.Name)
	}

	// 3. Re-create on the gateway with a NEW data-plane UUID and re-push: the CP finds
	//    the undeployed artifact by handle, reuses its CP UUID, creates a NEW deployment
	//    (status DEPLOYED), and updates metadata because this push carries a newer DeployedAt.
	redeploy := withDeployedAt(restImportRequest("ab000000-0000-0000-0000-00000000aaaa", "rd-api", "Updated Name"), newerDeployedAt)
	redeployResp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, redeploy)
	if err != nil {
		t.Fatalf("redeploy: %v", err)
	}
	if redeployResp.ID != cpID {
		t.Errorf("redeploy CP ID = %q, want reuse of %q (matched by handle)", redeployResp.ID, cpID)
	}
	dep2, st2, _, _ := d.deployment.GetStatus(cpID, importTestOrgID, importTestGatewayID)
	if st2 != model.DeploymentStatusDeployed {
		t.Errorf("after redeploy status = %q, want DEPLOYED", st2)
	}
	if dep2 == "" || dep2 == dep1 {
		t.Errorf("redeploy must create a new deployment (dep1=%q dep2=%q)", dep1, dep2)
	}
	art2, _ := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if art2.Name != "Updated Name" {
		t.Errorf("redeploy with a newer DeployedAt did not update metadata name: got %q", art2.Name)
	}
}

func TestArtifactImport_RedeployNoMetadataUpdateOnStalePush(t *testing.T) {
	d := setupImportTest(t)

	const id = "ab000000-0000-0000-0000-000000000002"
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id, "rd2-api", "Original Name"), baseDeployedAt))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	cpID := resp.ID
	// Re-deploy with a different display name but an OLDER DeployedAt (stale); metadata
	// must NOT change.
	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAt(restImportRequest(id, "rd2-api", "Updated Name"), olderDeployedAt)); err != nil {
		t.Fatalf("redeploy: %v", err)
	}
	art, _ := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if art == nil || art.Name != "Original Name" {
		t.Errorf("metadata changed despite a stale (older-DeployedAt) push: got %v", art)
	}
}

func TestArtifactImport_GatewayNotFound(t *testing.T) {
	d := setupImportTest(t)
	_, err := d.svc.importArtifact(importTestOrgID, "nonexistent-gateway", restImportRequest("a0000000-0000-0000-0000-000000000000", "x", "X"))
	if !apperror.GatewayNotFound.Is(err) {
		t.Fatalf("Import() error = %v, want ErrGatewayNotFound", err)
	}
}

// withDeployedAtRev sets DeployedAt and the matching deploymentRevision property, mirroring how
// the gateway builds an import request (revision derived from the deployment time). Distinct
// deployment times therefore carry distinct revisions; a re-push of the same deployment carries
// the same revision and is deduped by the control plane.
func withDeployedAtRev(req dto.ImportGatewayArtifactRequest, t time.Time) dto.ImportGatewayArtifactRequest {
	req.DeployedAt = &t
	req.Properties = map[string]interface{}{deploymentRevisionProperty: t.UTC().Format(time.RFC3339Nano)}
	return req
}

// countDeployments returns the number of deployment rows for an artifact on a given gateway.
func countDeployments(t *testing.T, d *importTestDeps, artifactUUID, gatewayID string) int {
	t.Helper()
	var n int
	if err := d.db.QueryRow(
		`SELECT COUNT(*) FROM deployments WHERE artifact_uuid = ? AND gateway_uuid = ?`,
		artifactUUID, gatewayID,
	).Scan(&n); err != nil {
		t.Fatalf("count deployments: %v", err)
	}
	return n
}

// A replay re-push (reconnect / full reconcile) carries the same deploymentRevision as the current
// deployment. It must not create a duplicate deployment row, but must keep the artifact and its
// gateway association intact.
func TestArtifactImport_ReplayDoesNotDuplicateDeployment(t *testing.T) {
	d := setupImportTest(t)

	const id = "22222222-2222-2222-2222-222222222222"
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAtRev(restImportRequest(id, "replay-api", "Replay API"), baseDeployedAt))
	if err != nil {
		t.Fatalf("initial import: %v", err)
	}
	cpID := resp.ID
	if got := countDeployments(t, d, cpID, importTestGatewayID); got != 1 {
		t.Fatalf("after initial import: deployments = %d, want 1", got)
	}

	// Re-push the same artifact twice (same revision) — simulates reconnect/full reconcile.
	for i := 0; i < 2; i++ {
		if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
			withDeployedAtRev(restImportRequest(id, "replay-api", "Replay API"), baseDeployedAt)); err != nil {
			t.Fatalf("replay import %d: %v", i, err)
		}
	}
	if got := countDeployments(t, d, cpID, importTestGatewayID); got != 1 {
		t.Errorf("after replay re-pushes: deployments = %d, want 1 (no duplicates)", got)
	}
	// The association must still be present exactly once.
	assocs, err := d.apiRepo.GetAPIAssociations(cpID, constants.AssociationTypeGateway, importTestOrgID)
	if err != nil {
		t.Fatalf("get associations: %v", err)
	}
	count := 0
	for _, a := range assocs {
		if a.GatewayID == importTestGatewayID {
			count++
		}
	}
	if count != 1 {
		t.Errorf("gateway associations = %d, want 1", count)
	}
}

// Two genuinely distinct deployments (e.g. a create then an update, even when they reach the CP
// out of order) carry distinct revisions and must both be recorded, while last-in-wins keeps the
// newest working copy. This models the create/PUT reordering: the newer PUT lands first.
func TestArtifactImport_DistinctRevisionsRecordSeparateDeployments(t *testing.T) {
	d := setupImportTest(t)

	const id = "33333333-3333-3333-3333-333333333333"
	// PUT (newer) arrives first: creates the artifact with the newer working copy.
	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAtRev(restImportRequest(id, "ro-api", "PUT Name"), newerDeployedAt))
	if err != nil {
		t.Fatalf("put import: %v", err)
	}
	cpID := resp.ID

	// CREATE (older) arrives second: stale for the working copy (SkipWorkingCopy) but a genuinely
	// distinct deployment — it must add a second deployment row.
	if _, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID,
		withDeployedAtRev(restImportRequest(id, "ro-api", "CREATE Name"), baseDeployedAt)); err != nil {
		t.Fatalf("create import: %v", err)
	}

	if got := countDeployments(t, d, cpID, importTestGatewayID); got != 2 {
		t.Errorf("distinct deployments = %d, want 2", got)
	}
	// Last-in-wins: the newer PUT metadata must survive the later, older CREATE push.
	art, _ := d.artifactRepo.GetByUUID(cpID, importTestOrgID)
	if art == nil || art.Name != "PUT Name" {
		t.Errorf("working copy = %v, want newer 'PUT Name' to win", art)
	}
	// The latest deployment watermark is the newer time.
	latest, err := d.deployment.GetLatestDeploymentTime(cpID, importTestOrgID)
	if err != nil || latest == nil || !latest.Equal(newerDeployedAt) {
		t.Errorf("latest deployment time = %v, want %v", latest, newerDeployedAt)
	}
}

// The revision match is scoped per gateway: a second gateway re-pushing the same artifact with the
// same revision must still record its own deployment (a new gateway registration must be synced).
func TestArtifactImport_DifferentGatewaySameRevisionRecordsOwnDeployment(t *testing.T) {
	d := setupImportTest(t)

	const gw2 = "gw-import-002"
	if _, err := d.db.Exec(`INSERT INTO gateways (uuid, organization_uuid, handle, display_name, description, properties, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, datetime('now'), datetime('now'))`,
		gw2, importTestOrgID, "gw2", "Gateway 2", "", "{}"); err != nil {
		t.Fatalf("seed gateway2: %v", err)
	}
	// The second gateway must authenticate; the import resolves the gateway by the ID passed in,
	// so seeding the row is sufficient for the service to accept it.

	const id = "44444444-4444-4444-4444-444444444444"
	req := withDeployedAtRev(restImportRequest(id, "mg-api", "Multi GW API"), baseDeployedAt)

	resp, err := d.svc.importArtifact(importTestOrgID, importTestGatewayID, req)
	if err != nil {
		t.Fatalf("gw1 import: %v", err)
	}
	cpID := resp.ID

	// Same artifact (same handle → same CP UUID) and same revision, but pushed by a different
	// gateway: must create a deployment for gw2 rather than being deduped as a replay.
	if _, err := d.svc.importArtifact(importTestOrgID, gw2, req); err != nil {
		t.Fatalf("gw2 import: %v", err)
	}

	if got := countDeployments(t, d, cpID, importTestGatewayID); got != 1 {
		t.Errorf("gw1 deployments = %d, want 1", got)
	}
	if got := countDeployments(t, d, cpID, gw2); got != 1 {
		t.Errorf("gw2 deployments = %d, want 1", got)
	}
}

func TestArtifactImport_RecordsCreateAuditOnlyForNewArtifacts(t *testing.T) {
	d := setupImportTest(t)
	audit := &mockAPIPortalAuditRepository{}
	d.svc.SetAuditRepository(audit)

	req := withDeployedAt(restImportRequest("11111111-1111-1111-1111-111111111111", "weather-api", "Weather API"), baseDeployedAt)
	resp, err := d.svc.Import(importTestOrgID, importTestGatewayID, req)
	if err != nil {
		t.Fatalf("first Import() error = %v", err)
	}
	// A later push of the same artifact updates it and records no CREATE.
	if _, err := d.svc.Import(importTestOrgID, importTestGatewayID, withDeployedAt(req, newerDeployedAt)); err != nil {
		t.Fatalf("second Import() error = %v", err)
	}

	want := auditRecord{"CREATE", resp.ID, "rest_api", importTestOrgID, ""}
	if len(audit.records) != 1 || audit.records[0] != want {
		t.Fatalf("audit records = %+v, want [%+v]", audit.records, want)
	}
}

func TestArtifactImport_RecordsCreateWhenTheDeploymentWriteFails(t *testing.T) {
	d := setupImportTest(t)
	audit := &mockAPIPortalAuditRepository{}
	d.svc.SetAuditRepository(audit)
	// An invalid limit makes the deployment write fail after the artifact is stored.
	d.svc.cfg.Deployments.MaxPerAPIGateway = 0

	req := withDeployedAt(restImportRequest("11111111-1111-1111-1111-111111111111", "weather-api", "Weather API"), baseDeployedAt)
	if _, err := d.svc.Import(importTestOrgID, importTestGatewayID, req); err == nil {
		t.Fatal("expected the deployment write to fail")
	}
	if len(audit.records) != 1 || audit.records[0].action != "CREATE" || audit.records[0].resourceUUID == "" {
		t.Fatalf("audit records = %+v, want one CREATE with the artifact id", audit.records)
	}
}
