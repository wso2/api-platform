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
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

const (
	auditTestOrg    = "org-1"
	auditTestAPI    = "api-uuid-1"
	auditTestDeploy = "dep-1"
	auditTestActor  = "user-1"
)

type auditRow struct{ action, resourceUUID, resourceType, orgUUID, performedBy string }

type recordingAudit struct{ rows []auditRow }

func (a *recordingAudit) Record(action, resourceUUID, resourceType, orgUUID, performedBy string) error {
	a.rows = append(a.rows, auditRow{action, resourceUUID, resourceType, orgUUID, performedBy})
	return nil
}

type auditArtifactRepo struct{ repository.ArtifactRepository }

// GetByUUID reports a control-plane artifact, so the read-only check lets the delete through.
func (auditArtifactRepo) GetByUUID(uuid, orgUUID string) (*model.Artifact, error) {
	return &model.Artifact{UUID: uuid, OrganizationUUID: orgUUID}, nil
}

func (auditArtifactRepo) GetByHandle(handle, orgUUID string) (*model.Artifact, error) {
	return &model.Artifact{UUID: auditTestAPI, Handle: handle, OrganizationUUID: orgUUID}, nil
}

type auditWebSubRepo struct{ repository.WebSubAPIRepository }

func (auditWebSubRepo) GetByUUID(uuid, orgUUID string) (*model.WebSubAPI, error) {
	return &model.WebSubAPI{UUID: uuid}, nil
}

type auditWebBrokerRepo struct {
	repository.WebBrokerAPIRepository
}

func (auditWebBrokerRepo) GetByUUID(uuid, orgUUID string) (*model.WebBrokerAPI, error) {
	return &model.WebBrokerAPI{UUID: uuid}, nil
}

type auditDeploymentRepo struct {
	repository.DeploymentRepository
	status model.DeploymentStatus
}

func (r *auditDeploymentRepo) GetWithState(deploymentID, artifactUUID, orgUUID string) (*model.Deployment, error) {
	status := r.status
	return &model.Deployment{DeploymentID: deploymentID, ArtifactID: artifactUUID, Status: &status}, nil
}

func (r *auditDeploymentRepo) Delete(string, string, string) error { return nil }

func assertDeleteAudit(t *testing.T, audit *recordingAudit, wantRecord bool) {
	t.Helper()
	if !wantRecord {
		if len(audit.rows) != 0 {
			t.Fatalf("audit rows = %+v, want none", audit.rows)
		}
		return
	}
	want := auditRow{"DELETE", auditTestDeploy, "deployment", auditTestOrg, auditTestActor}
	if len(audit.rows) != 1 || audit.rows[0] != want {
		t.Fatalf("audit rows = %+v, want [%+v]", audit.rows, want)
	}
}

func TestWebSubDeleteDeployment_RecordsAudit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  model.DeploymentStatus
		wantErr bool
	}{
		{"undeployed deployment", model.DeploymentStatusUndeployed, false},
		{"active deployment is refused", model.DeploymentStatusDeployed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			audit := &recordingAudit{}
			svc := &WebSubAPIDeploymentService{
				artifactRepo:   auditArtifactRepo{},
				websubAPIRepo:  auditWebSubRepo{},
				deploymentRepo: &auditDeploymentRepo{status: tc.status},
				auditService:   audit,
			}
			err := svc.DeleteWebSubAPIDeploymentByHandle("orders", auditTestDeploy, auditTestOrg, auditTestActor)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
			assertDeleteAudit(t, audit, !tc.wantErr)
		})
	}
}

func TestWebBrokerDeleteDeployment_RecordsAudit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  model.DeploymentStatus
		wantErr bool
	}{
		{"undeployed deployment", model.DeploymentStatusUndeployed, false},
		{"active deployment is refused", model.DeploymentStatusDeployed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			audit := &recordingAudit{}
			svc := &WebBrokerAPIDeploymentService{
				artifactRepo:     auditArtifactRepo{},
				webbrokerAPIRepo: auditWebBrokerRepo{},
				deploymentRepo:   &auditDeploymentRepo{status: tc.status},
				auditService:     audit,
			}
			err := svc.DeleteWebBrokerAPIDeploymentByHandle("orders", auditTestDeploy, auditTestOrg, auditTestActor)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
			assertDeleteAudit(t, audit, !tc.wantErr)
		})
	}
}
