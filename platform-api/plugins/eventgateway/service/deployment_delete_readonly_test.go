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

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// fakeOriginArtifactRepo reports every artifact with the given origin.
type fakeOriginArtifactRepo struct {
	repository.ArtifactRepository
	origin string
}

func (f *fakeOriginArtifactRepo) GetByUUID(uuid, orgUUID string) (*model.Artifact, error) {
	return &model.Artifact{UUID: uuid, OrganizationUUID: orgUUID, Origin: f.origin}, nil
}

// A gateway-originated WebSub or WebBroker API's deployment history belongs to the data
// plane, so the control plane must refuse to delete its deployments, as it refuses deploy,
// undeploy and restore. The services are built without API or deployment repositories:
// reaching them would panic, so a pass also shows the check runs before any lookup.
func TestDeleteDeployment_GatewayOriginatedIsReadOnly(t *testing.T) {
	artifacts := &fakeOriginArtifactRepo{origin: constants.OriginDP}

	websub := &WebSubAPIDeploymentService{artifactRepo: artifacts}
	if err := websub.deleteWebSubAPIDeployment("art-websub", "dep-1", "org-1"); !apperror.ArtifactReadOnly.Is(err) {
		t.Errorf("WebSub deleteWebSubAPIDeployment error = %v, want ArtifactReadOnly", err)
	}

	webbroker := &WebBrokerAPIDeploymentService{artifactRepo: artifacts}
	if err := webbroker.deleteWebBrokerAPIDeployment("art-webbroker", "dep-1", "org-1"); !apperror.ArtifactReadOnly.Is(err) {
		t.Errorf("WebBroker deleteWebBrokerAPIDeployment error = %v, want ArtifactReadOnly", err)
	}
}
