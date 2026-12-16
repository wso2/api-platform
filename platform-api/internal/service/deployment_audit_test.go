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
	"reflect"
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

const deployAuditOrg = "org-deploy-audit"

// Every Agent proxy lifecycle step that succeeds records the deployment, the
// build and the acting user.
func TestAgentDeployment_LifecycleRecordsAudit(t *testing.T) {
	env := depTSetup(t)
	audit := &mockAPIPortalAuditRepository{}
	env.svc.SetAuditRepository(audit)

	build, err := env.svc.CreateBuildByHandle(depTProxyHandle, importTestOrgID, "builder", "", nil)
	if err != nil {
		t.Fatalf("CreateBuildByHandle: %v", err)
	}
	first := env.deploy(t, "gw1")
	env.ack(t, first, model.DeploymentStatusDeployed, "")
	second := env.deploy(t, "gw1")
	env.ack(t, second, model.DeploymentStatusDeployed, "")
	if _, err := env.svc.RestoreByHandle(depTProxyHandle, first, "gw1", importTestOrgID, "restorer"); err != nil {
		t.Fatalf("RestoreByHandle: %v", err)
	}
	env.ack(t, first, model.DeploymentStatusDeployed, "")
	if _, err := env.svc.UndeployByHandle(depTProxyHandle, first, "gw1", importTestOrgID, "undeployer"); err != nil {
		t.Fatalf("UndeployByHandle: %v", err)
	}
	env.ack(t, first, model.DeploymentStatusUndeployed, "")
	if err := env.svc.DeleteByHandle(depTProxyHandle, first, importTestOrgID, "deleter"); err != nil {
		t.Fatalf("DeleteByHandle: %v", err)
	}
	// A refused delete (the deployment is gone) records nothing.
	if err := env.svc.DeleteByHandle(depTProxyHandle, first, importTestOrgID, "deleter"); err == nil {
		t.Fatal("second DeleteByHandle succeeded, want DeploymentNotFound")
	}
	if err := env.svc.DeleteBuildByHandle(depTProxyHandle, build.BuildId, importTestOrgID, "build-deleter"); err != nil {
		t.Fatalf("DeleteBuildByHandle: %v", err)
	}

	if len(audit.records) != 7 {
		t.Fatalf("audit records = %+v, want 7", audit.records)
	}
	buildUUID := audit.records[0].resourceUUID
	if buildUUID == "" {
		t.Fatal("build CREATE record has no resource id")
	}
	want := []auditRecord{
		{"CREATE", buildUUID, "build", importTestOrgID, "builder"},
		{"DEPLOY", first, "deployment", importTestOrgID, "deployer"},
		{"DEPLOY", second, "deployment", importTestOrgID, "deployer"},
		{"RESTORE", first, "deployment", importTestOrgID, "restorer"},
		{"UNDEPLOY", first, "deployment", importTestOrgID, "undeployer"},
		{"DELETE", first, "deployment", importTestOrgID, "deleter"},
		{"DELETE", buildUUID, "build", importTestOrgID, "build-deleter"},
	}
	if !reflect.DeepEqual(audit.records, want) {
		t.Errorf("audit records = %+v\nwant %+v", audit.records, want)
	}
}

// deployAuditDeploymentRepo serves one undeployed deployment and records deletes.
type deployAuditDeploymentRepo struct {
	repository.DeploymentRepository
	status  *model.DeploymentStatus
	deleted string
}

func (r *deployAuditDeploymentRepo) GetWithState(deploymentID, artifactUUID, orgUUID string) (*model.Deployment, error) {
	return &model.Deployment{DeploymentID: deploymentID, ArtifactID: artifactUUID, OrganizationID: orgUUID, Status: r.status}, nil
}

func (r *deployAuditDeploymentRepo) Delete(deploymentID, artifactUUID, orgUUID string) error {
	r.deleted = deploymentID
	return nil
}

type deployAuditProviderRepo struct {
	repository.LLMProviderRepository
}

func (deployAuditProviderRepo) GetByID(providerID, orgUUID string) (*model.LLMProvider, error) {
	return &model.LLMProvider{UUID: "provider-uuid", ID: providerID, OrganizationUUID: orgUUID}, nil
}

type deployAuditProxyRepo struct {
	repository.LLMProxyRepository
}

func (deployAuditProxyRepo) GetByID(proxyID, orgUUID string) (*model.LLMProxy, error) {
	return &model.LLMProxy{UUID: "proxy-uuid", ID: proxyID, OrganizationUUID: orgUUID}, nil
}

type deployAuditArtifactRepo struct {
	repository.ArtifactRepository
}

func (deployAuditArtifactRepo) GetAPIMetadataByHandleAndKind(handle, kind, orgUUID string) (*model.APIMetadata, error) {
	return &model.APIMetadata{ID: "mcp-uuid", Handle: handle, Kind: kind, OrganizationID: orgUUID}, nil
}

type deployAuditMCPRepo struct {
	repository.MCPProxyRepository
}

func (deployAuditMCPRepo) GetByUUID(uuid, orgUUID string) (*model.MCPProxy, error) {
	return &model.MCPProxy{UUID: uuid, OrganizationUUID: orgUUID}, nil
}

func undeployedStatus() *model.DeploymentStatus {
	s := model.DeploymentStatusUndeployed
	return &s
}

func TestLLMProviderDeployment_DeleteRecordsAudit(t *testing.T) {
	depRepo := &deployAuditDeploymentRepo{status: undeployedStatus()}
	audit := &mockAPIPortalAuditRepository{}
	svc := &LLMProviderDeploymentService{providerRepo: deployAuditProviderRepo{}, deploymentRepo: depRepo, auditRepo: audit}

	if err := svc.DeleteLLMProviderDeployment("openai", "dep-1", deployAuditOrg, "deleter"); err != nil {
		t.Fatalf("DeleteLLMProviderDeployment: %v", err)
	}
	want := []auditRecord{{"DELETE", "dep-1", "deployment", deployAuditOrg, "deleter"}}
	if !reflect.DeepEqual(audit.records, want) {
		t.Errorf("audit records = %+v, want %+v", audit.records, want)
	}
}

// A refused delete of an active deployment records nothing.
func TestLLMProviderDeployment_RefusedDeleteRecordsNoAudit(t *testing.T) {
	deployed := model.DeploymentStatusDeployed
	audit := &mockAPIPortalAuditRepository{}
	svc := &LLMProviderDeploymentService{providerRepo: deployAuditProviderRepo{},
		deploymentRepo: &deployAuditDeploymentRepo{status: &deployed}, auditRepo: audit}

	if err := svc.DeleteLLMProviderDeployment("openai", "dep-1", deployAuditOrg, "deleter"); err == nil {
		t.Fatal("deleted an active deployment")
	}
	if len(audit.records) != 0 {
		t.Errorf("audit records = %+v, want none", audit.records)
	}
}

// A refused deploy records nothing.
func TestLLMProviderDeployment_RefusedDeployRecordsNoAudit(t *testing.T) {
	audit := &mockAPIPortalAuditRepository{}
	svc := &LLMProviderDeploymentService{auditRepo: audit}

	if _, err := svc.DeployLLMProvider("openai", nil, deployAuditOrg, "deployer"); err == nil {
		t.Fatal("DeployLLMProvider accepted a nil request")
	}
	if len(audit.records) != 0 {
		t.Errorf("audit records = %+v, want none", audit.records)
	}
}

func TestLLMProxyDeployment_DeleteRecordsAudit(t *testing.T) {
	depRepo := &deployAuditDeploymentRepo{status: undeployedStatus()}
	audit := &mockAPIPortalAuditRepository{}
	svc := &LLMProxyDeploymentService{proxyRepo: deployAuditProxyRepo{}, deploymentRepo: depRepo, auditRepo: audit}

	if err := svc.DeleteLLMProxyDeployment("chat", "dep-2", deployAuditOrg, "deleter"); err != nil {
		t.Fatalf("DeleteLLMProxyDeployment: %v", err)
	}
	want := []auditRecord{{"DELETE", "dep-2", "deployment", deployAuditOrg, "deleter"}}
	if !reflect.DeepEqual(audit.records, want) {
		t.Errorf("audit records = %+v, want %+v", audit.records, want)
	}
}

func TestMCPDeployment_DeleteRecordsAudit(t *testing.T) {
	depRepo := &deployAuditDeploymentRepo{status: undeployedStatus()}
	audit := &mockAPIPortalAuditRepository{}
	svc := &MCPDeploymentService{artifactRepo: deployAuditArtifactRepo{}, mcpRepo: deployAuditMCPRepo{},
		deploymentRepo: depRepo, auditRepo: audit}

	if err := svc.DeleteDeploymentByHandle("weather", "dep-3", deployAuditOrg, "deleter"); err != nil {
		t.Fatalf("DeleteDeploymentByHandle: %v", err)
	}
	if depRepo.deleted != "dep-3" {
		t.Fatalf("deleted %q, want dep-3", depRepo.deleted)
	}
	want := []auditRecord{{"DELETE", "dep-3", "deployment", deployAuditOrg, "deleter"}}
	if !reflect.DeepEqual(audit.records, want) {
		t.Errorf("audit records = %+v, want %+v", audit.records, want)
	}
}

type missingProviderRepo struct {
	repository.LLMProviderRepository
}

func (missingProviderRepo) GetByID(string, string) (*model.LLMProvider, error) { return nil, nil }

type missingProxyRepo struct{ repository.LLMProxyRepository }

func (missingProxyRepo) GetByID(string, string) (*model.LLMProxy, error) { return nil, nil }

type missingArtifactRepo struct{ repository.ArtifactRepository }

func (missingArtifactRepo) GetAPIMetadataByHandleAndKind(string, string, string) (*model.APIMetadata, error) {
	return nil, nil
}

// Each kind's undeploy, restore and build delete, reached by kind, refuses an artifact
// that does not exist and records nothing.
func TestDeploymentsByKind_RefusedChangesRecordNoAudit(t *testing.T) {
	env := depTSetup(t)
	audit := &mockAPIPortalAuditRepository{}
	env.svc.SetAuditRepository(audit)
	kinds := NewDeploymentsByKind(nil,
		&MCPDeploymentService{artifactRepo: missingArtifactRepo{}, auditRepo: audit},
		&LLMProxyDeploymentService{proxyRepo: missingProxyRepo{}, auditRepo: audit},
		&LLMProviderDeploymentService{providerRepo: missingProviderRepo{}, auditRepo: audit},
		env.svc, nil)

	for _, kind := range []string{constants.MCPProxy, constants.LLMProxy, constants.LLMProvider, constants.AgentProxy} {
		t.Run(kind, func(t *testing.T) {
			if _, err := kinds.UndeployDeploymentByHandle("missing", kind, "dep-1", "gw1", importTestOrgID, "alice"); err == nil {
				t.Error("undeploy of a missing artifact succeeded")
			}
			if _, err := kinds.RestoreDeploymentByHandle("missing", kind, "dep-1", "gw1", importTestOrgID, "alice"); err == nil {
				t.Error("restore of a missing artifact succeeded")
			}
			if err := kinds.DeleteBuildByHandle("missing", kind, "build-1", importTestOrgID, "alice"); err == nil {
				t.Error("build delete of a missing artifact succeeded")
			}
		})
	}
	if err := kinds.DeleteBuildByHandle("missing", "no-such-kind", "build-1", importTestOrgID, "alice"); err == nil {
		t.Error("build delete of an unknown kind succeeded")
	}
	if len(audit.records) != 0 {
		t.Errorf("audit records = %+v, want none", audit.records)
	}
}

// dpOriginArtifactRepo serves an MCP proxy that came from a gateway, so the control
// plane may not change its deployments.
type dpOriginArtifactRepo struct{ deployAuditArtifactRepo }

func (dpOriginArtifactRepo) GetByUUID(uuid, orgUUID string) (*model.Artifact, error) {
	return &model.Artifact{UUID: uuid, OrganizationUUID: orgUUID, Origin: constants.OriginDP}, nil
}

// A refused change to a gateway-owned MCP proxy records nothing.
func TestMCPDeployment_RefusedChangesRecordNoAudit(t *testing.T) {
	audit := &mockAPIPortalAuditRepository{}
	svc := &MCPDeploymentService{artifactRepo: dpOriginArtifactRepo{}, mcpRepo: deployAuditMCPRepo{},
		gatewayRepo: &mockGatewayRepository{getByNameResult: &model.Gateway{ID: "gw-uuid", Handle: "gw1", OrganizationID: deployAuditOrg}},
		auditRepo:   audit}

	if _, err := svc.DeployMCPProxyByHandle("weather", nil, deployAuditOrg, "alice"); err == nil {
		t.Error("deploy without a request succeeded")
	}
	if _, err := svc.RestoreMCPDeploymentByHandle("weather", "dep-1", "gw1", deployAuditOrg, "alice"); err == nil {
		t.Error("restore of a gateway-owned proxy succeeded")
	}
	if _, err := svc.UndeployDeploymentByHandle("weather", "dep-1", "gw1", deployAuditOrg, "alice"); err == nil {
		t.Error("undeploy of a gateway-owned proxy succeeded")
	}
	if len(audit.records) != 0 {
		t.Errorf("audit records = %+v, want none", audit.records)
	}
}
