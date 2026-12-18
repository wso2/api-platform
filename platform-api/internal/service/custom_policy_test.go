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
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// mockGatewayRepoForPolicy mocks only the GatewayRepository methods used by custom-policy operations.
type mockGatewayRepoForPolicy struct {
	repository.GatewayRepository

	gateway     *model.Gateway
	gatewayErr  error
	manifest    []byte
	manifestErr error

	// call tracking
	getByHandleCalled bool
	getManifestCalled bool
	lastGatewayHandle string
	storedManifest    []byte
	updatedVersion    string
}

// GetByHandleAndOrgID mimics the repository's org-scoped lookup: a gateway is only
// returned when its OrganizationID matches the requested orgID, exactly like the
// real `WHERE g.handle = ? AND g.organization_uuid = ?` query.
func (m *mockGatewayRepoForPolicy) GetByHandleAndOrgID(handle, orgID string) (*model.Gateway, error) {
	m.getByHandleCalled = true
	m.lastGatewayHandle = handle
	if m.gatewayErr != nil {
		return nil, m.gatewayErr
	}
	if m.gateway != nil && m.gateway.OrganizationID != orgID {
		return nil, nil
	}
	return m.gateway, nil
}

// GetByUUID backs ReceiveGatewayManifest, which is called by the gateway controller
// with its own UUID and is unrelated to the handle-based SyncCustomPolicy lookup above.
func (m *mockGatewayRepoForPolicy) GetByUUID(gatewayID string) (*model.Gateway, error) {
	return m.gateway, m.gatewayErr
}

func (m *mockGatewayRepoForPolicy) GetGatewayManifest(gatewayID string) ([]byte, error) {
	m.getManifestCalled = true
	return m.manifest, m.manifestErr
}

func (m *mockGatewayRepoForPolicy) UpdateGatewayManifest(gatewayID string, manifest []byte) error {
	m.storedManifest = manifest
	return nil
}

func (m *mockGatewayRepoForPolicy) UpdateGatewayVersion(gatewayID, version string) error {
	m.updatedVersion = version
	return nil
}

// mockCustomPolicyRepo mocks all CustomPolicyRepository methods.
type mockCustomPolicyRepo struct {
	repository.CustomPolicyRepository
	insertErr                 error
	updateErr                 error
	getPolicyByNameVersion    *model.CustomPolicy
	getPolicyByNameVersionErr error
	getPolicyByUUID           *model.CustomPolicy
	getPolicyByUUIDErr        error
	getPoliciesByName         []*model.CustomPolicy
	getPoliciesByNameErr      error
	listPolicies              []*model.CustomPolicy
	listErr                   error
	deleteIfUnusedErr         error
	deleteIfUnusedPurged      int
	countUsages               int
	countUsagesErr            error
	insertCalled              bool
	insertedPolicy            *model.CustomPolicy
	updateCalled              bool
	updatedPolicy             *model.CustomPolicy
	updateOldVersion          string
	deleteIfUnusedCalled      bool
}

func (m *mockCustomPolicyRepo) InsertCustomPolicy(policy *model.CustomPolicy) error {
	m.insertCalled = true
	m.insertedPolicy = policy
	return m.insertErr
}

func (m *mockCustomPolicyRepo) UpdateCustomPolicy(policy *model.CustomPolicy, oldVersion string) error {
	m.updateCalled = true
	m.updatedPolicy = policy
	m.updateOldVersion = oldVersion
	return m.updateErr
}

func (m *mockCustomPolicyRepo) GetCustomPolicyByNameAndVersion(orgUUID, name, version string) (*model.CustomPolicy, error) {
	return m.getPolicyByNameVersion, m.getPolicyByNameVersionErr
}

func (m *mockCustomPolicyRepo) GetCustomPolicyByUUID(orgUUID, policyUUID string) (*model.CustomPolicy, error) {
	return m.getPolicyByUUID, m.getPolicyByUUIDErr
}

func (m *mockCustomPolicyRepo) GetCustomPoliciesByName(orgUUID, name string) ([]*model.CustomPolicy, error) {
	return m.getPoliciesByName, m.getPoliciesByNameErr
}

func (m *mockCustomPolicyRepo) ListCustomPolicyByOrganization(orgUUID string) ([]*model.CustomPolicy, error) {
	return m.listPolicies, m.listErr
}

func (m *mockCustomPolicyRepo) DeleteCustomPolicyIfUnused(orgUUID, policyUUID string) (int, error) {
	m.deleteIfUnusedCalled = true
	return m.deleteIfUnusedPurged, m.deleteIfUnusedErr
}

func (m *mockCustomPolicyRepo) CountCustomPolicyUsages(policyUUID string) (int, error) {
	return m.countUsages, m.countUsagesErr
}

// makeManifest serialises a slice of GatewayPolicyDefinition to JSON bytes.
func makeManifest(policies []GatewayPolicyDefinition) []byte {
	b, _ := json.Marshal(policies)
	return b
}

// makeCustomPolicy builds a minimal CustomPolicy for use in tests.
func makeCustomPolicy(uuid, orgID, name, version string) *model.CustomPolicy {
	return &model.CustomPolicy{
		UUID:             uuid,
		OrganizationUUID: orgID,
		Name:             name,
		Version:          version,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}
}

// sampleManifest returns a manifest with one custom policy entry including both
// parameters and systemParameters sections.
func sampleManifest(name, version string) []byte {
	return makeManifest([]GatewayPolicyDefinition{
		{
			Name:      name,
			Version:   version,
			ManagedBy: constants.PolicyManagedByOrganization,
			PolicyDefinition: map[string]interface{}{
				"parameters": map[string]interface{}{
					"type":       "object",
					"properties": map[string]interface{}{},
				},
				"systemParameters": map[string]interface{}{
					"type":       "object",
					"properties": map[string]interface{}{},
				},
			},
		},
	})
}

// testActorUUID is the internal platform UUID of the user triggering a sync in tests.
const testActorUUID = "user-uuid-0001"

// newTestGatewayService provides a GatewayService with given mock repos.
func newTestGatewayService(gwRepo repository.GatewayRepository, cpRepo repository.CustomPolicyRepository) *GatewayService {
	return &GatewayService{
		gatewayRepo:      gwRepo,
		customPolicyRepo: cpRepo,
		slogger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		identity:         newTestIdentityService(),
	}
}

func TestSyncCustomPolicy(t *testing.T) {
	const (
		orgID      = "org-uuid-0001"
		gwID       = "gw-uuid-0001"
		otherOrg   = "org-uuid-OTHER"
		policyUUID = "pol-uuid-0001"
	)

	tests := []struct {
		name                string
		gateway             *model.Gateway
		gatewayErr          error
		manifest            []byte
		manifestErr         error
		existingPolicies    []*model.CustomPolicy
		existingPoliciesErr error
		insertErr           error
		updateErr           error
		persistedPolicy     *model.CustomPolicy
		policyName          string
		version             string
		wantErr             bool
		errContains         string
		wantInsert          bool
		wantUpdate          bool
	}{
		// gateway validation
		{
			name:        "gateway lookup fails - internal error, not not-found",
			gatewayErr:  errors.New("db error"),
			policyName:  "rate-limit",
			version:     "1.0.0",
			wantErr:     true,
			errContains: "failed to get gateway",
		},
		{
			name:        "gateway not found - nil returned",
			gateway:     nil,
			policyName:  "rate-limit",
			version:     "1.0.0",
			wantErr:     true,
			errContains: "GATEWAY_NOT_FOUND",
		},
		{
			name:        "gateway belongs to different org",
			gateway:     &model.Gateway{ID: gwID, OrganizationID: otherOrg},
			policyName:  "rate-limit",
			version:     "1.0.0",
			wantErr:     true,
			errContains: "GATEWAY_NOT_FOUND",
		},

		// manifest validation
		{
			name:        "manifest fetch error",
			gateway:     &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifestErr: errors.New("storage error"),
			policyName:  "rate-limit",
			version:     "1.0.0",
			wantErr:     true,
			errContains: "failed to read gateway manifest",
		},
		{
			name:        "manifest is empty",
			gateway:     &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest:    []byte{},
			policyName:  "rate-limit",
			version:     "1.0.0",
			wantErr:     true,
			errContains: "POLICY_INVALID_STATE",
		},
		{
			name:    "policy not found in manifest",
			gateway: &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: makeManifest([]GatewayPolicyDefinition{
				{Name: "other-policy", Version: "1.0.0", ManagedBy: constants.PolicyManagedByOrganization},
			}),
			policyName:  "rate-limit",
			version:     "1.0.0",
			wantErr:     true,
			errContains: "CUSTOM_POLICY_VERSION_NOT_FOUND",
		},
		{
			name:    "policy version mismatch in manifest",
			gateway: &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: makeManifest([]GatewayPolicyDefinition{
				{Name: "rate-limit", Version: "1.1.0", ManagedBy: constants.PolicyManagedByOrganization},
			}),
			policyName:  "rate-limit",
			version:     "1.0.0",
			wantErr:     true,
			errContains: "CUSTOM_POLICY_VERSION_NOT_FOUND",
		},
		{
			name:    "policy is not a custom policy (wso2 managed)",
			gateway: &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: makeManifest([]GatewayPolicyDefinition{
				{Name: "rate-limit", Version: "1.0.0", ManagedBy: "wso2"},
			}),
			policyName:  "rate-limit",
			version:     "1.0.0",
			wantErr:     true,
			errContains: "POLICY_INVALID_STATE",
		},

		// version conflict rules
		{
			name:     "exact same version already exists",
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("rate-limit", "1.2.0"),
			existingPolicies: []*model.CustomPolicy{
				makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.2.0"),
			},
			policyName:  "rate-limit",
			version:     "1.2.0",
			wantErr:     true,
			errContains: "POLICY_VERSION_CONFLICT",
		},
		{
			name:     "patch version update is not allowed",
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("rate-limit", "1.2.1"),
			existingPolicies: []*model.CustomPolicy{
				makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.2.0"),
			},
			policyName:  "rate-limit",
			version:     "1.2.1",
			wantErr:     true,
			errContains: "POLICY_VERSION_CONFLICT",
		},
		{
			name:     "minor version bump - record moved off the replaced version",
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("rate-limit", "1.3.0"),
			existingPolicies: []*model.CustomPolicy{
				makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.2.0"),
			},
			updateErr:   repository.ErrCustomPolicyVersionChanged,
			policyName:  "rate-limit",
			version:     "1.3.0",
			wantErr:     true,
			errContains: "POLICY_VERSION_CONFLICT",
			wantUpdate:  true,
		},
		{
			name:             "database refuses the text as too long on insert",
			gateway:          &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest:         sampleManifest("rate-limit", "1.0.0"),
			existingPolicies: []*model.CustomPolicy{},
			insertErr:        errors.Join(repository.ErrCustomPolicyTextTooLong, errors.New("value too long")),
			policyName:       "rate-limit",
			version:          "1.0.0",
			wantErr:          true,
			errContains:      "VALIDATION_FAILED",
			wantInsert:       true,
		},
		{
			name:     "database refuses the text as too long on a minor version bump",
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("rate-limit", "1.3.0"),
			existingPolicies: []*model.CustomPolicy{
				makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.2.0"),
			},
			updateErr:   errors.Join(repository.ErrCustomPolicyTextTooLong, errors.New("value too long")),
			policyName:  "rate-limit",
			version:     "1.3.0",
			wantErr:     true,
			errContains: "VALIDATION_FAILED",
			wantUpdate:  true,
		},
		{
			name:     "downgrade is not allowed",
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("rate-limit", "1.1.0"),
			existingPolicies: []*model.CustomPolicy{
				makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.3.0"),
			},
			policyName:  "rate-limit",
			version:     "1.1.0",
			wantErr:     true,
			errContains: "POLICY_VERSION_CONFLICT",
		},

		//  custom policy successful paths
		{
			name:             "first sync - new policy inserted",
			gateway:          &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest:         sampleManifest("rate-limit", "1.0.0"),
			existingPolicies: []*model.CustomPolicy{},
			persistedPolicy:  makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.0.0"),
			policyName:       "rate-limit",
			version:          "1.0.0",
			wantErr:          false,
			wantInsert:       true,
			wantUpdate:       false,
		},
		{
			name:     "minor version bump - existing record updated",
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("rate-limit", "1.3.0"),
			existingPolicies: []*model.CustomPolicy{
				makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.2.0"),
			},
			persistedPolicy: makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.3.0"),
			policyName:      "rate-limit",
			version:         "1.3.0",
			wantErr:         false,
			wantInsert:      false,
			wantUpdate:      true,
		},
		{
			name:     "new major version - separate record inserted",
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("rate-limit", "2.0.0"),
			existingPolicies: []*model.CustomPolicy{
				makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.5.0"),
			},
			persistedPolicy: makeCustomPolicy("pol-uuid-0002", orgID, "rate-limit", "2.0.0"),
			policyName:      "rate-limit",
			version:         "2.0.0",
			wantErr:         false,
			wantInsert:      true,
			wantUpdate:      false,
		},
		{
			name:             "policy name normalised to lowercase before lookup",
			gateway:          &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest:         sampleManifest("rate-limit", "1.0.0"),
			existingPolicies: []*model.CustomPolicy{},
			persistedPolicy:  makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.0.0"),
			policyName:       "Rate-Limit",
			version:          "1.0.0",
			wantErr:          false,
			wantInsert:       true,
		},
		{
			name:     "minor version update preserves the existing UUID",
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("auth-policy", "1.2.0"),
			existingPolicies: []*model.CustomPolicy{
				makeCustomPolicy("stable-uuid", orgID, "auth-policy", "1.1.0"),
			},
			persistedPolicy: makeCustomPolicy("stable-uuid", orgID, "auth-policy", "1.2.0"),
			policyName:      "auth-policy",
			version:         "1.2.0",
			wantErr:         false,
			wantUpdate:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gwRepo := &mockGatewayRepoForPolicy{
				gateway:     tt.gateway,
				gatewayErr:  tt.gatewayErr,
				manifest:    tt.manifest,
				manifestErr: tt.manifestErr,
			}
			cpRepo := &mockCustomPolicyRepo{
				getPoliciesByName:      tt.existingPolicies,
				getPoliciesByNameErr:   tt.existingPoliciesErr,
				insertErr:              tt.insertErr,
				updateErr:              tt.updateErr,
				getPolicyByNameVersion: tt.persistedPolicy,
			}

			svc := newTestGatewayService(gwRepo, cpRepo)
			policy, err := svc.SyncCustomPolicy(gwID, orgID, tt.policyName, tt.version, testActorUUID)

			if (err != nil) != tt.wantErr {
				t.Errorf("SyncCustomPolicy() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.wantErr && tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
				t.Errorf("SyncCustomPolicy() error = %q, want it to contain %q", err.Error(), tt.errContains)
			}
			if !tt.wantErr && policy == nil {
				t.Error("SyncCustomPolicy() returned nil policy on success")
			}
			if tt.wantInsert && !cpRepo.insertCalled {
				t.Error("SyncCustomPolicy() expected InsertCustomPolicy to be called, but it was not")
			}
			if !tt.wantInsert && cpRepo.insertCalled {
				t.Error("SyncCustomPolicy() did not expect InsertCustomPolicy to be called")
			}
			if tt.wantUpdate && !cpRepo.updateCalled {
				t.Error("SyncCustomPolicy() expected UpdateCustomPolicy to be called, but it was not")
			}
			if !tt.wantUpdate && cpRepo.updateCalled {
				t.Error("SyncCustomPolicy() did not expect UpdateCustomPolicy to be called")
			}
		})
	}
}

// TestSyncCustomPolicy_MinorUpdatePreservesUUID verifies that a minor-version bump
// reuses the existing UUID instead of creating a new one.
func TestSyncCustomPolicy_MinorUpdatePreservesUUID(t *testing.T) {
	const (
		orgID      = "org-uuid-0001"
		gwID       = "gw-uuid-0001"
		existingID = "stable-policy-uuid"
	)

	existing := makeCustomPolicy(existingID, orgID, "my-policy", "1.1.0")
	persisted := makeCustomPolicy(existingID, orgID, "my-policy", "1.2.0")

	gwRepo := &mockGatewayRepoForPolicy{
		gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
		manifest: sampleManifest("my-policy", "1.2.0"),
	}
	cpRepo := &mockCustomPolicyRepo{
		getPoliciesByName:      []*model.CustomPolicy{existing},
		getPolicyByNameVersion: persisted,
	}

	svc := newTestGatewayService(gwRepo, cpRepo)
	result, err := svc.SyncCustomPolicy(gwID, orgID, "my-policy", "1.2.0", testActorUUID)
	if err != nil {
		t.Fatalf("SyncCustomPolicy() unexpected error: %v", err)
	}
	if result.UUID != existingID {
		t.Errorf("SyncCustomPolicy() UUID = %q, want %q (existing UUID should be preserved)", result.UUID, existingID)
	}
	if cpRepo.updateOldVersion != "1.1.0" {
		t.Errorf("UpdateCustomPolicy() called with oldVersion = %q, want %q", cpRepo.updateOldVersion, "1.1.0")
	}
}

// TestSyncCustomPolicy_TextLongerThanRecord verifies that a gateway policy whose
// name, display name, version or description does not fit its record is refused
// with a 400 before anything is written, and that text at the limit is synced.
func TestSyncCustomPolicy_TextLongerThanRecord(t *testing.T) {
	const (
		orgID = "org-uuid-0001"
		gwID  = "gw-uuid-0001"
	)
	longName := "hmac-" + strings.Repeat("n", 251)
	longVersion := "1.0." + strings.Repeat("0", 26) + "1"
	manifestWith := func(name, version, displayName, description string) []byte {
		return makeManifest([]GatewayPolicyDefinition{{
			Name:        name,
			Version:     version,
			DisplayName: displayName,
			Description: &description,
			ManagedBy:   constants.PolicyManagedByOrganization,
		}})
	}

	tests := []struct {
		name             string
		manifest         []byte
		policyName       string
		version          string
		existingPolicies []*model.CustomPolicy
		wantMsg          string
		wantInsert       bool
	}{
		{
			name:       "description longer than the record holds",
			manifest:   manifestWith("hmac-signer", "1.0.0", "HMAC Signer", strings.Repeat("d", 1024)),
			policyName: "hmac-signer",
			version:    "1.0.0",
			wantMsg:    "The description of policy 'hmac-signer' version '1.0.0' must be at most 1023 characters.",
		},
		{
			name:       "description longer than the record holds on a minor version bump",
			manifest:   manifestWith("hmac-signer", "1.1.0", "HMAC Signer", strings.Repeat("d", 1024)),
			policyName: "hmac-signer",
			version:    "1.1.0",
			existingPolicies: []*model.CustomPolicy{
				makeCustomPolicy("pol-uuid-0001", orgID, "hmac-signer", "1.0.0"),
			},
			wantMsg: "The description of policy 'hmac-signer' version '1.1.0' must be at most 1023 characters.",
		},
		{
			name:       "display name longer than the record holds",
			manifest:   manifestWith("hmac-signer", "1.0.0", strings.Repeat("n", 256), "Signs requests."),
			policyName: "hmac-signer",
			version:    "1.0.0",
			wantMsg:    "The display name of policy 'hmac-signer' version '1.0.0' must be at most 255 characters.",
		},
		{
			name:       "name longer than the record holds",
			manifest:   manifestWith(longName, "1.0.0", "HMAC Signer", "Signs requests."),
			policyName: longName,
			version:    "1.0.0",
			wantMsg:    "The name of policy '" + longName + "' version '1.0.0' must be at most 255 characters.",
		},
		{
			name:       "version longer than the record holds",
			manifest:   manifestWith("hmac-signer", longVersion, "HMAC Signer", "Signs requests."),
			policyName: "hmac-signer",
			version:    longVersion,
			wantMsg:    "The version of policy 'hmac-signer' version '" + longVersion + "' must be at most 30 characters.",
		},
		{
			name:       "every field at the limit",
			manifest:   manifestWith(longName[:255], "1.0."+strings.Repeat("0", 25)+"1", strings.Repeat("n", 255), strings.Repeat("d", 1023)),
			policyName: longName[:255],
			version:    "1.0." + strings.Repeat("0", 25) + "1",
			wantInsert: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gwRepo := &mockGatewayRepoForPolicy{
				gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
				manifest: tt.manifest,
			}
			cpRepo := &mockCustomPolicyRepo{
				getPoliciesByName:      tt.existingPolicies,
				getPolicyByNameVersion: makeCustomPolicy("pol-uuid-0002", orgID, tt.policyName, tt.version),
			}

			svc := newTestGatewayService(gwRepo, cpRepo)
			_, err := svc.SyncCustomPolicy(gwID, orgID, tt.policyName, tt.version, testActorUUID)

			if tt.wantMsg == "" {
				if err != nil {
					t.Fatalf("SyncCustomPolicy() unexpected error: %v", err)
				}
			} else {
				var appErr *apperror.Error
				if !errors.As(err, &appErr) {
					t.Fatalf("SyncCustomPolicy() error = %v, want an *apperror.Error", err)
				}
				if appErr.Code != apperror.CodeCommonValidationFailed || appErr.HTTPStatus != 400 {
					t.Errorf("SyncCustomPolicy() error = %s/%d, want %s/400", appErr.Code, appErr.HTTPStatus, apperror.CodeCommonValidationFailed)
				}
				if !strings.HasPrefix(appErr.Message, tt.wantMsg) {
					t.Errorf("SyncCustomPolicy() message = %q, want it to start with %q", appErr.Message, tt.wantMsg)
				}
			}
			if cpRepo.insertCalled != tt.wantInsert {
				t.Errorf("InsertCustomPolicy() called = %v, want %v", cpRepo.insertCalled, tt.wantInsert)
			}
			if cpRepo.updateCalled {
				t.Error("UpdateCustomPolicy() called, want no update")
			}
		})
	}
}

// GetCustomPolicyByUUID tests

func TestGetCustomPolicyByUUID(t *testing.T) {
	const (
		orgID      = "org-uuid-0001"
		policyUUID = "pol-uuid-0001"
	)

	tests := []struct {
		name        string
		repoPolicy  *model.CustomPolicy
		repoErr     error
		version     string
		wantErr     bool
		expectedErr error
	}{
		{
			name:       "policy found with matching version",
			repoPolicy: makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.0.0"),
			version:    "1.0.0",
			wantErr:    false,
		},
		{
			name:        "policy not found - nil from repo",
			repoPolicy:  nil,
			version:     "1.0.0",
			wantErr:     true,
			expectedErr: apperror.CustomPolicyNotFound.New(),
		},
		{
			name:    "repo returns error",
			repoErr: errors.New("db failure"),
			version: "1.0.0",
			wantErr: true,
		},
		{
			name:        "version mismatch",
			repoPolicy:  makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.0.0"),
			version:     "1.1.0",
			wantErr:     true,
			expectedErr: apperror.CustomPolicyVersionNotFnd.New(),
		},
		{
			name:        "major version mismatch",
			repoPolicy:  makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.0.0"),
			version:     "2.0.0",
			wantErr:     true,
			expectedErr: apperror.CustomPolicyVersionNotFnd.New(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cpRepo := &mockCustomPolicyRepo{
				getPolicyByUUID:    tt.repoPolicy,
				getPolicyByUUIDErr: tt.repoErr,
			}
			svc := newTestGatewayService(&mockGatewayRepoForPolicy{}, cpRepo)

			policy, err := svc.GetCustomPolicyByUUID(orgID, policyUUID, tt.version)

			if (err != nil) != tt.wantErr {
				t.Errorf("GetCustomPolicyByUUID() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.expectedErr != nil && !errors.Is(err, tt.expectedErr) {
				t.Errorf("GetCustomPolicyByUUID() error = %v, want %v", err, tt.expectedErr)
			}
			if !tt.wantErr && policy == nil {
				t.Error("GetCustomPolicyByUUID() returned nil policy on success")
			}
			if !tt.wantErr && policy != nil && policy.UUID != policyUUID {
				t.Errorf("GetCustomPolicyByUUID() UUID = %q, want %q", policy.UUID, policyUUID)
			}
		})
	}
}

// DeleteCustomPolicyByUUID tests

func TestDeleteCustomPolicyByUUID(t *testing.T) {
	const (
		orgID      = "org-uuid-0001"
		policyUUID = "pol-uuid-0001"
	)

	tests := []struct {
		name              string
		repoPolicy        *model.CustomPolicy
		repoErr           error
		deleteIfUnusedErr error
		version           string
		wantErr           bool
		expectedErr       error
		wantDeleteCalled  bool
	}{
		{
			name:             "successful delete",
			repoPolicy:       makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.0.0"),
			version:          "1.0.0",
			wantErr:          false,
			wantDeleteCalled: true,
		},
		{
			name:        "policy not found",
			repoPolicy:  nil,
			version:     "1.0.0",
			wantErr:     true,
			expectedErr: apperror.CustomPolicyNotFound.New(),
		},
		{
			name:    "repo returns error on lookup",
			repoErr: errors.New("db failure"),
			version: "1.0.0",
			wantErr: true,
		},
		{
			name:        "version mismatch",
			repoPolicy:  makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.0.0"),
			version:     "2.0.0",
			wantErr:     true,
			expectedErr: apperror.CustomPolicyVersionNotFnd.New(),
		},
		{
			name:              "policy in use by APIs",
			repoPolicy:        makeCustomPolicy(policyUUID, orgID, "rate-limit", "1.0.0"),
			version:           "1.0.0",
			deleteIfUnusedErr: apperror.PolicyInUse.New(),
			wantErr:           true,
			expectedErr:       apperror.PolicyInUse.New(),
			wantDeleteCalled:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cpRepo := &mockCustomPolicyRepo{
				getPolicyByUUID:    tt.repoPolicy,
				getPolicyByUUIDErr: tt.repoErr,
				deleteIfUnusedErr:  tt.deleteIfUnusedErr,
			}
			svc := newTestGatewayService(&mockGatewayRepoForPolicy{}, cpRepo)
			audit := &mockAPIPortalAuditRepository{}
			svc.auditRepo = audit

			err := svc.DeleteCustomPolicyByUUID(orgID, policyUUID, tt.version, "user-uuid-0001")

			if (err != nil) != tt.wantErr {
				t.Errorf("DeleteCustomPolicyByUUID() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.expectedErr != nil && !errors.Is(err, tt.expectedErr) {
				t.Errorf("DeleteCustomPolicyByUUID() error = %v, want %v", err, tt.expectedErr)
			}
			if tt.wantDeleteCalled && !cpRepo.deleteIfUnusedCalled {
				t.Error("DeleteCustomPolicyByUUID() expected DeleteCustomPolicyIfUnused to be called, but it was not")
			}
			if !tt.wantDeleteCalled && cpRepo.deleteIfUnusedCalled {
				t.Error("DeleteCustomPolicyByUUID() did not expect DeleteCustomPolicyIfUnused to be called")
			}
			want := []auditRecord{}
			if !tt.wantErr {
				want = []auditRecord{{"DELETE", policyUUID, "custom_policy", orgID, "user-uuid-0001"}}
			}
			if len(audit.records) != len(want) || (len(want) == 1 && audit.records[0] != want[0]) {
				t.Errorf("audit records = %+v, want %+v", audit.records, want)
			}
		})
	}
}

// ListCustomPolicies tests

func TestListCustomPolicies(t *testing.T) {
	const orgID = "org-uuid-0001"

	tests := []struct {
		name         string
		repoPolicies []*model.CustomPolicy
		repoErr      error
		wantCount    int
		wantErr      bool
	}{
		{
			name: "returns all policies for org",
			repoPolicies: []*model.CustomPolicy{
				makeCustomPolicy("p1", orgID, "policy-a", "1.0.0"),
				makeCustomPolicy("p2", orgID, "policy-b", "2.0.0"),
			},
			wantCount: 2,
		},
		{
			name:         "returns empty list when no policies exist",
			repoPolicies: []*model.CustomPolicy{},
			wantCount:    0,
		},
		{
			name:    "repo error propagated",
			repoErr: errors.New("db failure"),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cpRepo := &mockCustomPolicyRepo{
				listPolicies: tt.repoPolicies,
				listErr:      tt.repoErr,
			}
			svc := newTestGatewayService(&mockGatewayRepoForPolicy{}, cpRepo)

			policies, _, err := svc.ListCustomPolicies(orgID, 20, 0)

			if (err != nil) != tt.wantErr {
				t.Errorf("ListCustomPolicies() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && len(policies) != tt.wantCount {
				t.Errorf("ListCustomPolicies() count = %d, want %d", len(policies), tt.wantCount)
			}
		})
	}
}

// TestReceiveGatewayManifest_LegacyCustomerNormalized verifies that when a gateway manifest is received, any policies marked as "legacy customer" are normalized to "organization" in the stored manifest.
func TestReceiveGatewayManifest_LegacyCustomerNormalized(t *testing.T) {
	const (
		orgID = "org-uuid-0001"
		gwID  = "gw-uuid-0001"
	)

	gwRepo := &mockGatewayRepoForPolicy{
		gateway: &model.Gateway{OrganizationID: orgID, Version: "1.1.0"},
	}
	svc := newTestGatewayService(gwRepo, &mockCustomPolicyRepo{})

	params := map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}
	policies := []GatewayPolicyInput{
		{Name: "legacy-custom", Version: "v1.0.0", ManagedBy: constants.PolicyManagedByLegacyCustomer, Parameters: params},
		{Name: "new-custom", Version: "v1.0.0", ManagedBy: constants.PolicyManagedByOrganization, Parameters: params},
		{Name: "built-in", Version: "v1.0.0", ManagedBy: constants.PolicyManagedByWSO2},
		{Name: "bogus", Version: "v1.0.0", ManagedBy: "somebody-else"},
	}

	if err := svc.ReceiveGatewayManifest(orgID, gwID, "1.1.0", "", policies); err != nil {
		t.Fatalf("ReceiveGatewayManifest() error = %v", err)
	}

	var stored []GatewayPolicyDefinition
	if err := json.Unmarshal(gwRepo.storedManifest, &stored); err != nil {
		t.Fatalf("failed to unmarshal stored manifest: %v", err)
	}
	if len(stored) != 3 {
		t.Fatalf("expected 3 stored policies (bogus skipped), got %d", len(stored))
	}
	byName := map[string]GatewayPolicyDefinition{}
	for _, p := range stored {
		byName[p.Name] = p
	}
	for _, name := range []string{"legacy-custom", "new-custom"} {
		p, ok := byName[name]
		if !ok {
			t.Fatalf("policy %q missing from stored manifest", name)
		}
		if p.ManagedBy != constants.PolicyManagedByOrganization {
			t.Errorf("policy %q stored with managedBy %q, want %q", name, p.ManagedBy, constants.PolicyManagedByOrganization)
		}
		if p.PolicyDefinition == nil {
			t.Errorf("policy %q should have its policy definition stored", name)
		}
	}
	if p := byName["built-in"]; p.ManagedBy != constants.PolicyManagedByWSO2 {
		t.Errorf("built-in policy stored with managedBy %q, want %q", p.ManagedBy, constants.PolicyManagedByWSO2)
	}
}

// TestSyncCustomPolicy_ActorRecordedAsCreator verifies that created_by/updated_by
// carry the triggering user's internal UUID, not the gateway's ID, and that an
// existing policy's original creator survives a minor-version update.
func TestSyncCustomPolicy_ActorRecordedAsCreator(t *testing.T) {
	const (
		orgID      = "org-uuid-0001"
		gwID       = "gw-uuid-0001"
		existingID = "stable-policy-uuid"
	)

	t.Run("insert", func(t *testing.T) {
		gwRepo := &mockGatewayRepoForPolicy{
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("my-policy", "1.0.0"),
		}
		cpRepo := &mockCustomPolicyRepo{}

		svc := newTestGatewayService(gwRepo, cpRepo)
		if _, err := svc.SyncCustomPolicy(gwID, orgID, "my-policy", "1.0.0", testActorUUID); err != nil {
			t.Fatalf("SyncCustomPolicy() unexpected error: %v", err)
		}
		if cpRepo.insertedPolicy == nil {
			t.Fatal("InsertCustomPolicy() was not called")
		}
		if got := cpRepo.insertedPolicy.CreatedBy; got != testActorUUID {
			t.Errorf("CreatedBy = %q, want %q (the triggering user, not the gateway)", got, testActorUUID)
		}
		if got := cpRepo.insertedPolicy.UpdatedBy; got != testActorUUID {
			t.Errorf("UpdatedBy = %q, want %q", got, testActorUUID)
		}
	})

	t.Run("minor version update", func(t *testing.T) {
		const originalCreator = "user-uuid-0002"
		existing := makeCustomPolicy(existingID, orgID, "my-policy", "1.1.0")
		existing.CreatedBy = originalCreator

		gwRepo := &mockGatewayRepoForPolicy{
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("my-policy", "1.2.0"),
		}
		cpRepo := &mockCustomPolicyRepo{getPoliciesByName: []*model.CustomPolicy{existing}}

		svc := newTestGatewayService(gwRepo, cpRepo)
		if _, err := svc.SyncCustomPolicy(gwID, orgID, "my-policy", "1.2.0", testActorUUID); err != nil {
			t.Fatalf("SyncCustomPolicy() unexpected error: %v", err)
		}
		if cpRepo.updatedPolicy == nil {
			t.Fatal("UpdateCustomPolicy() was not called")
		}
		if got := cpRepo.updatedPolicy.UpdatedBy; got != testActorUUID {
			t.Errorf("UpdatedBy = %q, want %q (the triggering user)", got, testActorUUID)
		}
		if got := cpRepo.updatedPolicy.CreatedBy; got != originalCreator {
			t.Errorf("CreatedBy = %q, want %q (original creator preserved)", got, originalCreator)
		}
	})
}

// mappingIdentityRepo maps internal platform UUIDs to external identities, so
// tests can tell a resolved response apart from a raw UUID (unlike
// passthroughIdentityRepo, which returns the input unchanged).
type mappingIdentityRepo struct {
	subs map[string]string
}

func (m mappingIdentityRepo) GetOrCreateUUID(identity string) (string, error) {
	return identity, nil
}

func (m mappingIdentityRepo) GetSubByUUID(uuid string) (string, bool, error) {
	sub, ok := m.subs[uuid]
	return sub, ok, nil
}

func (m mappingIdentityRepo) GetSubsByUUIDs(uuids []string) (map[string]string, error) {
	result := make(map[string]string, len(uuids))
	for _, id := range uuids {
		if sub, ok := m.subs[id]; ok {
			result[id] = sub
		}
	}
	return result, nil
}

func (m mappingIdentityRepo) GetOrCreateUUIDWithDisplayName(identity, _ string) (string, error) {
	return identity, nil
}

func (m mappingIdentityRepo) GetIdentitiesByUUIDs(uuids []string) (map[string]repository.UserIdentity, error) {
	result := make(map[string]repository.UserIdentity, len(uuids))
	for _, id := range uuids {
		if sub, ok := m.subs[id]; ok {
			result[id] = repository.UserIdentity{IdpID: sub}
		}
	}
	return result, nil
}

// TestCustomPolicyResponses_ResolveIdentity verifies that sync, get, and list
// responses expose the external identity behind created_by/updated_by rather
// than the internal platform UUID stored in the column, and fall back to the
// deleted-user placeholder when a UUID has no mapping.
func TestCustomPolicyResponses_ResolveIdentity(t *testing.T) {
	const (
		orgID      = "org-uuid-0001"
		gwID       = "gw-uuid-0001"
		policyID   = "pol-uuid-0001"
		unmappedID = "user-uuid-gone"
	)

	newSvc := func(gwRepo repository.GatewayRepository, cpRepo repository.CustomPolicyRepository) *GatewayService {
		svc := newTestGatewayService(gwRepo, cpRepo)
		svc.identity = NewIdentityService(mappingIdentityRepo{subs: map[string]string{testActorUUID: "alice"}})
		return svc
	}

	t.Run("sync", func(t *testing.T) {
		persisted := makeCustomPolicy(policyID, orgID, "my-policy", "1.0.0")
		persisted.CreatedBy = testActorUUID
		persisted.UpdatedBy = testActorUUID

		svc := newSvc(&mockGatewayRepoForPolicy{
			gateway:  &model.Gateway{ID: gwID, OrganizationID: orgID},
			manifest: sampleManifest("my-policy", "1.0.0"),
		}, &mockCustomPolicyRepo{getPolicyByNameVersion: persisted})

		got, err := svc.SyncCustomPolicy(gwID, orgID, "my-policy", "1.0.0", testActorUUID)
		if err != nil {
			t.Fatalf("SyncCustomPolicy() unexpected error: %v", err)
		}
		if got.CreatedBy != "alice" || got.UpdatedBy != "alice" {
			t.Errorf("SyncCustomPolicy() createdBy/updatedBy = %q/%q, want %q/%q", got.CreatedBy, got.UpdatedBy, "alice", "alice")
		}
	})

	t.Run("get", func(t *testing.T) {
		stored := makeCustomPolicy(policyID, orgID, "my-policy", "1.0.0")
		stored.CreatedBy = testActorUUID
		stored.UpdatedBy = unmappedID

		svc := newSvc(&mockGatewayRepoForPolicy{}, &mockCustomPolicyRepo{getPolicyByUUID: stored})

		got, err := svc.GetCustomPolicyByUUID(orgID, policyID, "1.0.0")
		if err != nil {
			t.Fatalf("GetCustomPolicyByUUID() unexpected error: %v", err)
		}
		if got.CreatedBy != "alice" {
			t.Errorf("GetCustomPolicyByUUID() createdBy = %q, want %q", got.CreatedBy, "alice")
		}
		if got.UpdatedBy != constants.DeletedUser {
			t.Errorf("GetCustomPolicyByUUID() updatedBy = %q, want %q for an unmapped UUID", got.UpdatedBy, constants.DeletedUser)
		}
	})

	t.Run("list", func(t *testing.T) {
		mapped := makeCustomPolicy(policyID, orgID, "my-policy", "1.0.0")
		mapped.CreatedBy = testActorUUID
		mapped.UpdatedBy = testActorUUID
		unmapped := makeCustomPolicy("pol-uuid-0002", orgID, "other-policy", "1.0.0")
		unmapped.CreatedBy = unmappedID

		svc := newSvc(&mockGatewayRepoForPolicy{}, &mockCustomPolicyRepo{
			listPolicies: []*model.CustomPolicy{mapped, unmapped},
		})

		got, _, err := svc.ListCustomPolicies(orgID, 10, 0)
		if err != nil {
			t.Fatalf("ListCustomPolicies() unexpected error: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("ListCustomPolicies() returned %d policies, want 2", len(got))
		}
		if got[0].CreatedBy != "alice" || got[0].UpdatedBy != "alice" {
			t.Errorf("ListCustomPolicies() createdBy/updatedBy = %q/%q, want %q/%q", got[0].CreatedBy, got[0].UpdatedBy, "alice", "alice")
		}
		if got[1].CreatedBy != constants.DeletedUser {
			t.Errorf("ListCustomPolicies() createdBy = %q, want %q for an unmapped UUID", got[1].CreatedBy, constants.DeletedUser)
		}
	})
}
