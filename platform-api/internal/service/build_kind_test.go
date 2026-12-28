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
	"log/slog"
	"strings"
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

const (
	kindTestOrgUUID = "bbbbbbbb-0000-0000-0000-000000000001"
	kindTestUUID    = "bbbbbbbb-0000-0000-0000-000000000002"
)

// kindTestArtifactRepo reports one artifact of whatever kind the test sets.
type kindTestArtifactRepo struct {
	repository.ArtifactRepository
	kind    string
	missing bool
}

func (m *kindTestArtifactRepo) GetByUUID(uuid, orgUUID string) (*model.Artifact, error) {
	if m.missing {
		return nil, nil
	}
	return &model.Artifact{UUID: uuid, Type: m.kind, OrganizationUUID: orgUUID, Handle: "thing"}, nil
}

// fakeDefinition stands in for one kind's renderer and records being used.
type fakeDefinition struct {
	kind    string
	yaml    string
	origin  string
	called  int
	failErr error
}

func (d *fakeDefinition) Kind() string { return d.kind }

func (d *fakeDefinition) Current(artifact *model.Artifact) (*ArtifactSnapshot, error) {
	d.called++
	if d.failErr != nil {
		return nil, d.failErr
	}
	return &ArtifactSnapshot{Definition: d.yaml, DataVersion: "1.0", Origin: d.origin}, nil
}

func (d *fakeDefinition) Decode(content []byte) (any, error) { return string(content), nil }

func newKindTestBuildService(t *testing.T, kind string, depRepo repository.DeploymentRepository,
	definitions ...ArtifactDefinition) *BuildService {
	t.Helper()
	return NewBuildService(
		&kindTestArtifactRepo{kind: kind},
		depRepo,
		NewArtifactDefinitions(definitions...),
		newTestIdentityService(),
		nil,
		&testConfig,
		slog.Default(),
	)
}

// The point of the shared store: which renderer runs is decided by the kind on the
// artifact row, so an MCP proxy is snapshotted by MCP's renderer and a REST API by
// REST's, through one code path.
func TestBuildService_RendersWithTheDefinitionForTheArtifactsKind(t *testing.T) {
	mcp := &fakeDefinition{kind: "Mcp", yaml: "kind: McpProxy"}
	rest := &fakeDefinition{kind: "RestApi", yaml: "kind: RestApi"}
	depRepo := &buildTestDeploymentRepo{}
	service := newKindTestBuildService(t, "Mcp", depRepo, mcp, rest)

	if _, err := service.Create(kindTestUUID, kindTestOrgUUID, "Mcp", "tester", "", nil); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if mcp.called != 1 {
		t.Errorf("the MCP renderer ran %d times, want 1", mcp.called)
	}
	if rest.called != 0 {
		t.Errorf("the REST renderer ran for an MCP artifact")
	}
	if got := string(depRepo.createdBuild.Content); !strings.Contains(got, "McpProxy") {
		t.Errorf("stored content = %q, want what the MCP renderer produced", got)
	}
}

// A kind with no renderer registered is a wiring mistake, not something a caller
// did, so it must not surface as a not-found or a bad request.
func TestBuildService_UnregisteredKindIsInternal(t *testing.T) {
	service := newKindTestBuildService(t, "Mcp", &buildTestDeploymentRepo{},
		&fakeDefinition{kind: "RestApi"})

	_, err := service.Create(kindTestUUID, kindTestOrgUUID, "Mcp", "tester", "", nil)
	if err == nil {
		t.Fatal("expected an error for a kind with no definition")
	}
	if apperror.ArtifactNotFound.Is(err) {
		t.Error("an unregistered kind was reported as a missing artifact")
	}
}

// A missing artifact is a not-found, whatever the kind would have been.
func TestBuildService_MissingArtifactIsNotFound(t *testing.T) {
	service := NewBuildService(
		&kindTestArtifactRepo{kind: "Mcp", missing: true},
		&buildTestDeploymentRepo{},
		NewArtifactDefinitions(&fakeDefinition{kind: "Mcp"}),
		newTestIdentityService(),
		nil,
		&testConfig,
		slog.Default(),
	)

	if _, err := service.Create(kindTestUUID, kindTestOrgUUID, "Mcp", "tester", "", nil); !apperror.ArtifactNotFound.Is(err) {
		t.Fatalf("error = %v, want ArtifactNotFound", err)
	}
}

// A DP-originated artifact is read-only in the control plane, so there is nothing
// to snapshot — and that guard has to hold for every kind, not just REST.
func TestBuildService_RefusesADataPlaneArtifactForAnyKind(t *testing.T) {
	depRepo := &buildTestDeploymentRepo{}
	service := newKindTestBuildService(t, "Mcp", depRepo,
		&fakeDefinition{kind: "Mcp", yaml: "kind: McpProxy", origin: constants.OriginDP})

	if _, err := service.Create(kindTestUUID, kindTestOrgUUID, "Mcp", "tester", "", nil); err == nil {
		t.Fatal("expected a data-plane artifact to be refused")
	}
	if depRepo.createdBuild != nil {
		t.Error("a build was stored for a data-plane artifact")
	}
}

// Every kind now deploys the same way: `current` snapshots the artifact and hands
// back an unstored build for the caller to commit with the deployment, and `build`
// ships a stored snapshot and names it. This is the contract the three non-REST
// kinds moved onto, replacing `base: <deploymentId>`.
func TestSourceForDeploy_CurrentRendersAnUnstoredBuild(t *testing.T) {
	definition := &fakeDefinition{kind: "Mcp", yaml: "kind: McpProxy"}
	service := newKindTestBuildService(t, "Mcp", &buildTestDeploymentRepo{}, definition)

	source, err := service.SourceForDeploy(kindTestUUID, kindTestOrgUUID, "Mcp", "tester", "current", "")
	if err != nil {
		t.Fatalf("SourceForDeploy: %v", err)
	}
	if source.NewBuild == nil {
		t.Fatal("base 'current' produced no build to store with the deployment")
	}
	if source.BuildUUID != nil || source.BuildID != nil {
		t.Error("an unstored build must not be named yet; the id is assigned when it is stored")
	}
	if definition.called != 1 {
		t.Errorf("the renderer ran %d times, want 1", definition.called)
	}
}

// Deploying a named build ships the STORED snapshot, decoded through the kind's own
// definition — nothing is re-rendered, which is what makes a promotion carry the
// artifact that was tested rather than one built again from a definition that may
// have moved on.
func TestSourceForDeploy_BuildShipsTheStoredSnapshot(t *testing.T) {
	definition := &fakeDefinition{kind: "Mcp", yaml: "kind: McpProxy"}
	depRepo := &buildTestDeploymentRepo{build: &model.Build{
		UUID:        "build-uuid",
		BuildID:     buildTestBuildID,
		Content:     []byte("stored: snapshot"),
		DataVersion: "1.0",
	}}
	service := newKindTestBuildService(t, "Mcp", depRepo, definition)

	source, err := service.SourceForDeploy(kindTestUUID, kindTestOrgUUID, "Mcp", "tester", "build", buildTestBuildID)
	if err != nil {
		t.Fatalf("SourceForDeploy: %v", err)
	}
	if source.NewBuild != nil {
		t.Error("deploying a stored build must not render a new one")
	}
	if definition.called != 0 {
		t.Error("the renderer ran while deploying an existing build")
	}
	if source.BuildUUID == nil || *source.BuildUUID != "build-uuid" {
		t.Errorf("buildUUID = %v, want the stored build's", source.BuildUUID)
	}
	if got, ok := source.Definition.(string); !ok || got != "stored: snapshot" {
		t.Errorf("definition = %v, want the stored content decoded", source.Definition)
	}
}

// A build id that is not one of this artifact's is a not-found rather than a
// silently different deployment.
func TestSourceForDeploy_UnknownBuildIsNotFound(t *testing.T) {
	service := newKindTestBuildService(t, "Mcp", &buildTestDeploymentRepo{},
		&fakeDefinition{kind: "Mcp"})

	_, err := service.SourceForDeploy(kindTestUUID, kindTestOrgUUID, "Mcp", "tester", "build", "2026-01-31-9")
	if !apperror.BuildNotFound.Is(err) {
		t.Fatalf("error = %v, want BuildNotFound", err)
	}
}

// The base contract, which is the same for every kind now.
func TestValidateDeployBase(t *testing.T) {
	buildID := buildTestBuildID
	empty := ""
	cases := []struct {
		name    string
		base    string
		buildID *string
		wantErr bool
	}{
		{"current alone", "current", nil, false},
		{"build with an id", "build", &buildID, false},
		{"no base", "", nil, true},
		{"a deploymentId is no longer a base", "some-deployment-uuid", nil, true},
		{"build without an id", "build", nil, true},
		{"build with a blank id", "build", &empty, true},
		{"current with an id", "current", &buildID, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ValidateDeployBase(tc.base, tc.buildID, apperror.MCPProxyDeploymentValidationFailed)
			if tc.wantErr && err == nil {
				t.Error("expected the request to be refused")
			}
			if !tc.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

// Handles are unique only WITHIN a kind, and the artifact lookup resolves one across
// every kind's table. So an endpoint has to say which kind it serves: reaching an
// artifact of another kind through it is a not-found, not a build of the wrong
// thing.
func TestBuildService_RefusesAnArtifactOfAnotherKind(t *testing.T) {
	depRepo := &buildTestDeploymentRepo{}
	// The artifact is a REST API; the caller is the MCP proxy endpoint.
	service := newKindTestBuildService(t, "RestApi", depRepo,
		&fakeDefinition{kind: "RestApi", yaml: "kind: RestApi"},
		&fakeDefinition{kind: "Mcp", yaml: "kind: McpProxy"})

	_, err := service.Create(kindTestUUID, kindTestOrgUUID, "Mcp", "tester", "", nil)
	if !apperror.ArtifactNotFound.Is(err) {
		t.Fatalf("error = %v, want ArtifactNotFound for a REST API reached through the MCP path", err)
	}
	if depRepo.createdBuild != nil {
		t.Error("a build was stored for an artifact of another kind")
	}
}

// The kind registry is what plugins reach the platform through, so it has to route
// to the right kind and refuse one it does not serve.
func TestDeploymentsByKind_RoutesAndRefuses(t *testing.T) {
	registry := DeploymentsByKind{}
	if _, err := registry.For("Mcp"); err == nil {
		t.Error("an unregistered kind should be refused")
	}

	// An unknown kind is the caller naming something the platform does not deploy,
	// so it is a bad request rather than a missing artifact or an internal fault.
	_, err := registry.GetBuildsByHandle("orders", "NotAKind", kindTestOrgUUID, 0)
	if err == nil {
		t.Fatal("expected an unknown kind to be refused")
	}
	if apperror.ArtifactNotFound.Is(err) {
		t.Error("an unknown kind was reported as a missing artifact")
	}
	if !strings.Contains(err.Error(), "NotAKind") {
		t.Errorf("error %q does not name the kind that was asked for", err.Error())
	}
}

type kindTestProjects struct {
	project string
	found   bool
}

func (p kindTestProjects) GetProjectHandle(kind, handle, orgUUID string) (string, bool, error) {
	return p.project, p.found, nil
}

// Plugins scope a deployment by the artifact's own project, so the capability
// reports it, refuses a kind it does not deploy, and reports a missing artifact
// as missing rather than as one that belongs to no project.
func TestPluginDeployments_GetArtifactProjectByHandle(t *testing.T) {
	kinds := DeploymentsByKind{constants.RestApi: restDeployments{}}

	got, err := PluginDeployments{DeploymentsByKind: kinds, Projects: kindTestProjects{"payments", true}}.
		GetArtifactProjectByHandle("orders", constants.RestApi, kindTestOrgUUID)
	if err != nil || got != "payments" {
		t.Fatalf("project = (%q, %v), want payments", got, err)
	}

	got, err = PluginDeployments{DeploymentsByKind: kinds, Projects: kindTestProjects{"", true}}.
		GetArtifactProjectByHandle("orders", constants.RestApi, kindTestOrgUUID)
	if err != nil || got != "" {
		t.Fatalf("project of an artifact in no project = (%q, %v), want empty", got, err)
	}

	_, err = PluginDeployments{DeploymentsByKind: kinds, Projects: kindTestProjects{}}.
		GetArtifactProjectByHandle("orders", constants.RestApi, kindTestOrgUUID)
	if !apperror.ArtifactNotFound.Is(err) {
		t.Fatalf("missing artifact error = %v, want ArtifactNotFound", err)
	}

	_, err = PluginDeployments{DeploymentsByKind: kinds, Projects: kindTestProjects{"payments", true}}.
		GetArtifactProjectByHandle("orders", "NotAKind", kindTestOrgUUID)
	if err == nil || apperror.ArtifactNotFound.Is(err) {
		t.Fatalf("unknown kind error = %v, want a validation failure", err)
	}
}
