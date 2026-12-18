/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */


package server

import (
	"io"
	"log/slog"
	"testing"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// seedOrgRepo keeps organizations by handle; the rest of the interface is unused here.
type seedOrgRepo struct {
	repository.OrganizationRepository
	byHandle map[string]*model.Organization
}

func (r *seedOrgRepo) GetOrganizationByHandle(handle string) (*model.Organization, error) {
	return r.byHandle[handle], nil
}

func (r *seedOrgRepo) CreateOrganization(org *model.Organization) error {
	r.byHandle[org.Handle] = org
	return nil
}

// The file-based organization's UUID is returned only when this start created it, so the default
// plans are made once, not again on every restart.
func TestSeedFileBasedOrg_ReturnsTheUUIDOnlyWhenItCreatesTheOrganization(t *testing.T) {
	cfg := &config.Server{}
	cfg.Auth.File.Organization.ID = "default"
	cfg.Auth.File.Organization.DisplayName = "Default"
	repo := &seedOrgRepo{byHandle: map[string]*model.Organization{}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	created, err := seedFileBasedOrg(cfg, repo, logger)
	if err != nil || created == "" || repo.byHandle["default"] == nil || created != repo.byHandle["default"].ID {
		t.Fatalf("first start: created = %q, err = %v, org = %+v", created, err, repo.byHandle["default"])
	}

	again, err := seedFileBasedOrg(cfg, repo, logger)
	if err != nil || again != "" {
		t.Fatalf("restart: created = %q, err = %v, want \"\"", again, err)
	}
}
