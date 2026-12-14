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
	"errors"
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/model"
)

type gatewayAssocAPIRepo struct {
	mockAPIRepository
	created   []*model.APIAssociation
	updateErr error
}

func (r *gatewayAssocAPIRepo) UpdateAPIAssociation(string, string, string, string, string) error {
	return r.updateErr
}

func (r *gatewayAssocAPIRepo) GetAPIAssociations(string, string, string) ([]*model.APIAssociation, error) {
	return nil, nil
}

func (r *gatewayAssocAPIRepo) CreateAPIAssociation(a *model.APIAssociation) error {
	r.created = append(r.created, a)
	return nil
}

func (r *gatewayAssocAPIRepo) GetAPIGatewaysWithDetails(string, string) ([]*model.APIGatewayWithDetails, error) {
	return nil, nil
}

func TestAddGatewaysToAPI_RecordsAudit(t *testing.T) {
	apiModel := &model.API{ID: "api-uuid-1", Handle: "orders", OrganizationID: "org-1"}
	apiRepo := &gatewayAssocAPIRepo{}
	apiRepo.getByUUIDFunc = func(string, string) (*model.API, error) { return apiModel, nil }
	audit := &mockAPIPortalAuditRepository{}
	svc := &APIService{
		apiRepo:     apiRepo,
		gatewayRepo: &mockGatewayRepository{getByNameResult: &model.Gateway{ID: "gw-uuid-1", Handle: "prod", OrganizationID: "org-1"}},
		orgRepo:     &mockOrganizationRepo{org: &model.Organization{ID: "org-1", Handle: "acme"}},
		auditRepo:   audit,
		identity:    newTestIdentityService(),
	}

	if _, err := svc.AddGatewaysToAPI("api-uuid-1", []string{"prod"}, "org-1", "user-1"); err != nil {
		t.Fatalf("AddGatewaysToAPI: %v", err)
	}
	if len(apiRepo.created) != 1 {
		t.Fatalf("created associations = %d, want 1", len(apiRepo.created))
	}
	want := auditRecord{"LINK", "api-uuid-1", "rest_api", "org-1", "user-1"}
	if len(audit.records) != 1 || audit.records[0] != want {
		t.Fatalf("audit records = %+v, want [%+v]", audit.records, want)
	}
}

func TestAddGatewaysToAPI_RecordsCommittedLinksWhenALaterWriteFails(t *testing.T) {
	apiRepo := &gatewayAssocAPIRepo{updateErr: errors.New("db down")}
	apiRepo.getByUUIDFunc = func(string, string) (*model.API, error) {
		return &model.API{ID: "api-uuid-1", OrganizationID: "org-1"}, nil
	}
	audit := &mockAPIPortalAuditRepository{}
	svc := &APIService{
		apiRepo:     apiRepo,
		gatewayRepo: &mockGatewayRepository{getByNameResult: &model.Gateway{ID: "gw-uuid-1", Handle: "prod", OrganizationID: "org-1"}},
		auditRepo:   audit,
	}

	// Both handles resolve to the same gateway: the first write creates it, the second update fails.
	if _, err := svc.AddGatewaysToAPI("api-uuid-1", []string{"prod", "prod"}, "org-1", "user-1"); err == nil {
		t.Fatal("expected the failed write to be returned")
	}
	if len(apiRepo.created) != 1 {
		t.Fatalf("created associations = %d, want 1", len(apiRepo.created))
	}
	want := auditRecord{"LINK", "api-uuid-1", "rest_api", "org-1", "user-1"}
	if len(audit.records) != 1 || audit.records[0] != want {
		t.Fatalf("audit records = %+v, want [%+v]", audit.records, want)
	}
}

func TestAddGatewaysToAPI_UnknownGateway_RecordsNoAudit(t *testing.T) {
	apiRepo := &gatewayAssocAPIRepo{}
	apiRepo.getByUUIDFunc = func(string, string) (*model.API, error) {
		return &model.API{ID: "api-uuid-1", OrganizationID: "org-1"}, nil
	}
	audit := &mockAPIPortalAuditRepository{}
	svc := &APIService{apiRepo: apiRepo, gatewayRepo: &mockGatewayRepository{}, auditRepo: audit}

	if _, err := svc.AddGatewaysToAPI("api-uuid-1", []string{"missing"}, "org-1", "user-1"); err == nil {
		t.Fatal("expected an error for an unknown gateway")
	}
	if len(audit.records) != 0 {
		t.Fatalf("audit records = %+v, want none", audit.records)
	}
}
