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
	"context"
	"testing"

	"github.com/wso2/api-platform/platform-api/api"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

func assertSingleAudit(t *testing.T, audit *mockAPIPortalAuditRepository, want auditRecord) {
	t.Helper()
	if len(audit.records) != 1 {
		t.Fatalf("expected 1 audit record, got %d: %#v", len(audit.records), audit.records)
	}
	if got := audit.records[0]; got != want {
		t.Fatalf("audit record = %#v, want %#v", got, want)
	}
}

func TestLLMProviderTemplateAudit_CreateVersion(t *testing.T) {
	repo := &mockLLMProviderTemplateCRUDRepo{countVersionsResult: 1, managedByForGroupIDResult: constants.TemplateManagedByOrganization}
	audit := &mockAPIPortalAuditRepository{}
	svc := NewLLMProviderTemplateService(repo, audit, newTestIdentityService())

	req := &api.CreateLLMProviderTemplateVersionRequest{DisplayName: stringPtr("Mistral"), Version: "v2.0"}
	if _, err := svc.CreateVersion("org-1", "mistralai", "user-1", req); err != nil {
		t.Fatalf("CreateVersion: %v", err)
	}
	assertSingleAudit(t, audit, auditRecord{"CREATE", repo.createdVersion.UUID, "llm_provider_template", "org-1", "user-1"})
}

func TestLLMProviderTemplateAudit_CopyVersion(t *testing.T) {
	repo := &mockLLMProviderTemplateCRUDRepo{
		countVersionsResult:       1,
		managedByForGroupIDResult: constants.TemplateManagedByOrganization,
		getByIDFunc: func(string, string) (*model.LLMProviderTemplate, error) {
			return &model.LLMProviderTemplate{UUID: "src", ID: "mistralai-v1-0", GroupID: "mistralai", Name: "Mistral", Version: "v1.0"}, nil
		},
	}
	audit := &mockAPIPortalAuditRepository{}
	svc := NewLLMProviderTemplateService(repo, audit, newTestIdentityService())

	if _, err := svc.CopyVersion("org-1", "mistralai-v1-0", "", "v2.0", "user-1", nil); err != nil {
		t.Fatalf("CopyVersion: %v", err)
	}
	assertSingleAudit(t, audit, auditRecord{"CREATE", repo.createdVersion.UUID, "llm_provider_template", "org-1", "user-1"})
}

func TestLLMProviderTemplateAudit_EnableDisable(t *testing.T) {
	for _, tc := range []struct {
		enabled bool
		action  string
	}{{true, "ENABLE"}, {false, "DISABLE"}} {
		repo := &mockLLMProviderTemplateCRUDRepo{
			getByIDFunc: func(string, string) (*model.LLMProviderTemplate, error) {
				return &model.LLMProviderTemplate{UUID: "tpl-uuid", ID: "openai-v1-0", GroupID: "openai", Version: "v1.0"}, nil
			},
			getByVersionFunc: func(templateID, _, version string) (*model.LLMProviderTemplate, error) {
				return &model.LLMProviderTemplate{UUID: "tpl-uuid", ID: templateID, Version: version, ManagedBy: "organization", Enabled: tc.enabled}, nil
			},
		}
		audit := &mockAPIPortalAuditRepository{}
		svc := NewLLMProviderTemplateService(repo, audit, newTestIdentityService())

		if _, err := svc.SetEnabledByHandle("org-1", "openai-v1-0", "user-1", tc.enabled); err != nil {
			t.Fatalf("SetEnabledByHandle(%v): %v", tc.enabled, err)
		}
		assertSingleAudit(t, audit, auditRecord{tc.action, "tpl-uuid", "llm_provider_template", "org-1", "user-1"})
	}
}

func TestLLMProviderTemplateAudit_EnableFailureNotRecorded(t *testing.T) {
	repo := &mockLLMProviderTemplateCRUDRepo{
		countProvidersUsingTemplateResult: 1,
		getByVersionFunc: func(templateID, _, version string) (*model.LLMProviderTemplate, error) {
			return &model.LLMProviderTemplate{UUID: "tpl-uuid", ID: templateID, Version: version}, nil
		},
	}
	audit := &mockAPIPortalAuditRepository{}
	svc := NewLLMProviderTemplateService(repo, audit, newTestIdentityService())

	if _, err := svc.SetVersionEnabled("org-1", "openai", "v1.0", "user-1", false); err == nil {
		t.Fatalf("expected in-use error")
	}
	if len(audit.records) != 0 {
		t.Fatalf("expected no audit record on failure, got %#v", audit.records)
	}
}

func TestLLMProviderTemplateAudit_Delete(t *testing.T) {
	repo := &mockLLMProviderTemplateCRUDRepo{
		getByIDFunc: func(string, string) (*model.LLMProviderTemplate, error) {
			return &model.LLMProviderTemplate{UUID: "tpl-uuid", ID: "mistralai-v2-0", GroupID: "mistralai", Version: "v2.0"}, nil
		},
		getByVersionFunc: func(templateID, _, version string) (*model.LLMProviderTemplate, error) {
			return &model.LLMProviderTemplate{UUID: "tpl-uuid", ID: templateID, Version: version, ManagedBy: "organization"}, nil
		},
	}
	audit := &mockAPIPortalAuditRepository{}
	svc := NewLLMProviderTemplateService(repo, audit, newTestIdentityService())

	if err := svc.DeleteByHandle("org-1", "mistralai-v2-0", "user-1"); err != nil {
		t.Fatalf("DeleteByHandle: %v", err)
	}
	assertSingleAudit(t, audit, auditRecord{"DELETE", "tpl-uuid", "llm_provider_template", "org-1", "user-1"})
}

// deletableAPIKeyRepo serves one existing key and accepts its deletion.
type deletableAPIKeyRepo struct {
	dpCapturingAPIKeyRepo
	existing *model.APIKey
}

func (r *deletableAPIKeyRepo) GetByArtifactAndName(string, string) (*model.APIKey, error) {
	return r.existing, nil
}

func (r *deletableAPIKeyRepo) Delete(string, string) error { return nil }

func TestLLMProviderAPIKeyAudit_CreateDelete(t *testing.T) {
	provider := &model.LLMProvider{UUID: "prov-uuid", ID: "prov", OrganizationUUID: "org-1"}
	providerRepo := &mockLLMProviderRepo{
		getByIDFunc: func(string, string) (*model.LLMProvider, error) { return provider, nil },
	}
	keyRepo := &dpCapturingAPIKeyRepo{}
	audit := &mockAPIPortalAuditRepository{}
	svc := NewLLMProviderAPIKeyService(providerRepo, dpKeyNoAssocAPIRepo{}, keyRepo, newDPKeyEventsService(), audit, newTestIdentityService(), newTestLogger())

	if _, err := svc.CreateLLMProviderAPIKey(context.Background(), "prov", "org-1", "user-1",
		&api.CreateLLMProviderAPIKeyRequest{DisplayName: "k"}); err != nil {
		t.Fatalf("CreateLLMProviderAPIKey: %v", err)
	}
	assertSingleAudit(t, audit, auditRecord{"CREATE", keyRepo.created.UUID, "api_key", "org-1", "user-1"})

	audit.records = nil
	delRepo := &deletableAPIKeyRepo{existing: &model.APIKey{UUID: "key-uuid", Name: "k", CreatedBy: "user-1"}}
	svc = NewLLMProviderAPIKeyService(providerRepo, dpKeyNoAssocAPIRepo{}, delRepo, newDPKeyEventsService(), audit, newTestIdentityService(), newTestLogger())
	if err := svc.DeleteLLMProviderAPIKey(context.Background(), "prov", "org-1", "user-1", "k", false); err != nil {
		t.Fatalf("DeleteLLMProviderAPIKey: %v", err)
	}
	assertSingleAudit(t, audit, auditRecord{"DELETE", "key-uuid", "api_key", "org-1", "user-1"})
}

func TestLLMProxyAPIKeyAudit_CreateDelete(t *testing.T) {
	proxy := &model.LLMProxy{UUID: "proxy-uuid", ID: "proxy", OrganizationUUID: "org-1"}
	proxyRepo := &mockLLMProxyRepo{
		getByIDFunc: func(string, string) (*model.LLMProxy, error) { return proxy, nil },
	}
	keyRepo := &dpCapturingAPIKeyRepo{}
	audit := &mockAPIPortalAuditRepository{}
	svc := NewLLMProxyAPIKeyService(proxyRepo, dpKeyNoAssocAPIRepo{}, keyRepo, newDPKeyEventsService(), audit, newTestIdentityService(), newTestLogger())

	if _, err := svc.CreateLLMProxyAPIKey(context.Background(), "proxy", "org-1", "user-1",
		&api.CreateLLMProxyAPIKeyRequest{DisplayName: "k"}); err != nil {
		t.Fatalf("CreateLLMProxyAPIKey: %v", err)
	}
	assertSingleAudit(t, audit, auditRecord{"CREATE", keyRepo.created.UUID, "api_key", "org-1", "user-1"})

	audit.records = nil
	delRepo := &deletableAPIKeyRepo{existing: &model.APIKey{UUID: "key-uuid", Name: "k", CreatedBy: "user-1"}}
	svc = NewLLMProxyAPIKeyService(proxyRepo, dpKeyNoAssocAPIRepo{}, delRepo, newDPKeyEventsService(), audit, newTestIdentityService(), newTestLogger())
	if err := svc.DeleteLLMProxyAPIKey(context.Background(), "proxy", "org-1", "user-1", "k", false); err != nil {
		t.Fatalf("DeleteLLMProxyAPIKey: %v", err)
	}
	assertSingleAudit(t, audit, auditRecord{"DELETE", "key-uuid", "api_key", "org-1", "user-1"})
}
