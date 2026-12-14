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
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/middleware"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

type auditTable interface {
	Record(id string, performedAt time.Time, action, resourceUUID, resourceType, orgUUID, performedBy string) error
}

type auditIdentity interface {
	SubForUUID(internalUserID string) (string, error)
}

type auditOrganizations interface {
	GetOrganizationByUUID(orgID string) (*model.Organization, error)
}

const (
	auditMaskedValue = "****"

	auditMsg    = "AUDIT"
	auditLogger = "audit"

	auditStatusSuccess = "success"
	auditStatusDenied  = "denied"

	auditActionAccessDenied = "ACCESS_DENIED"

	// auditOrgRefCacheSize bounds the organization reference cache.
	auditOrgRefCacheSize = 10000
)

// auditRecordJSON is one output line. actorId is the identity provider's
// subject. orgId is the identity provider's organization reference;
// organizationId is the platform's own organization id.
type auditRecordJSON struct {
	Time           time.Time `json:"time"`
	Msg            string    `json:"msg"`
	Logger         string    `json:"logger"`
	EventID        string    `json:"eventId"`
	Action         string    `json:"action"`
	Status         string    `json:"status"`
	ResourceType   string    `json:"resourceType,omitempty"`
	ResourceID     string    `json:"resourceId,omitempty"`
	Method         string    `json:"method,omitempty"`
	Route          string    `json:"route,omitempty"`
	ActorID        string    `json:"actorId,omitempty"`
	OrgID          string    `json:"orgId,omitempty"`
	OrganizationID string    `json:"organizationId,omitempty"`
}

// auditSensitiveFields are the record fields that identify a person;
// mask_sensitive_fields hides them in the output lines.
var auditSensitiveFields = []func(*auditRecordJSON) *string{
	func(r *auditRecordJSON) *string { return &r.ActorID },
}

// maskAuditSensitiveFields leaves an empty value empty, so "****" always
// stands for a real one.
func maskAuditSensitiveFields(r *auditRecordJSON) {
	for _, field := range auditSensitiveFields {
		if value := field(r); *value != "" {
			*value = auditMaskedValue
		}
	}
}

// AuditService implements repository.AuditRepository, so the services that
// already record through it are unchanged.
type AuditService struct {
	enabled             bool
	maskSensitiveFields bool
	repo                auditTable
	identity            auditIdentity
	orgs                auditOrganizations
	sinks               []auditSink
	logger              *slog.Logger

	orgRefsMu sync.Mutex
	// orgRefs maps a platform organization id to its identity provider
	// reference, which never changes for an organization.
	orgRefs map[string]string

	tableErrThrottle    auditErrThrottle
	orgLookupThrottle   auditErrThrottle
	actorLookupThrottle auditErrThrottle
}

// NewAuditService builds the configured sinks; an error means startup must fail.
func NewAuditService(repo auditTable, identity auditIdentity, orgs auditOrganizations, cfg config.Audit, logger *slog.Logger) (*AuditService, error) {
	s := &AuditService{
		enabled:             cfg.Enabled,
		maskSensitiveFields: cfg.MaskSensitiveFields,
		repo:                repo,
		identity:            identity,
		orgs:                orgs,
		logger:              logger,
		orgRefs:             make(map[string]string),
	}
	if !cfg.Enabled {
		return s, nil
	}
	sinks, err := newAuditSinks(cfg, logger)
	if err != nil {
		return nil, err
	}
	s.sinks = sinks
	return s, nil
}

const auditSinkCleanupTimeout = 5 * time.Second

// newAuditSinks closes the sinks already built when a later one fails, so a
// failed startup leaks no file descriptor or goroutine.
func newAuditSinks(cfg config.Audit, logger *slog.Logger) ([]auditSink, error) {
	outputs, err := config.NormalizeAuditOutputs(cfg.Outputs)
	if err != nil {
		return nil, err
	}

	sinks := make([]auditSink, 0, len(outputs))
	closeAll := func() {
		ctx, cancel := context.WithTimeout(context.Background(), auditSinkCleanupTimeout)
		defer cancel()
		for _, s := range sinks {
			_ = s.Close(ctx)
		}
	}

	for _, name := range outputs {
		var s auditSink
		var err error
		switch name {
		case config.AuditOutputStdout:
			s = newAuditStdoutSink(logger)
		case config.AuditOutputFile:
			s, err = newAuditFileSink(cfg.File, logger)
		case config.AuditOutputHTTP:
			s, err = newAuditHTTPSink(cfg.HTTP, logger)
		}
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("audit.%s: %w", name, err)
		}
		sinks = append(sinks, s)
	}
	return sinks, nil
}

// Record writes a change that has succeeded. It returns only the table error:
// a sink failure never fails the request.
func (s *AuditService) Record(action, resourceUUID, resourceType, orgUUID, performedBy string) error {
	if !s.enabled {
		return nil
	}
	id := uuid.New().String()
	// Microseconds: the finest precision every supported database stores, so
	// the row and the line hold the same time.
	performedAt := time.Now().UTC().Truncate(time.Microsecond)

	err := s.repo.Record(id, performedAt, action, resourceUUID, resourceType, orgUUID, performedBy)
	if err != nil {
		s.tableErrThrottle.log(s.logger, slog.LevelError, "Failed to write the audit record to the audit table",
			"action", action, "resourceType", resourceType, "error", err)
	}
	if len(s.sinks) == 0 {
		return err
	}
	orgRef, _ := s.idpOrgRef(orgUUID)
	actorID := s.actorID(performedBy)
	s.write(auditRecordJSON{
		Time:           performedAt,
		EventID:        id,
		Action:         action,
		Status:         auditStatusSuccess,
		ResourceType:   resourceType,
		ResourceID:     resourceUUID,
		ActorID:        actorID,
		OrgID:          orgRef,
		OrganizationID: orgUUID,
	})
	return err
}

// RecordAccessDenied writes an authenticated request refused with 403 to the
// outputs only: the table has no status, so a row would read as a change.
// route is the matched route pattern. It satisfies middleware.AccessDeniedFunc.
func (s *AuditService) RecordAccessDenied(r *http.Request, route string) {
	if !s.enabled || len(s.sinks) == 0 {
		return
	}
	actorID, ok := middleware.GetActorIdentityFromRequest(r)
	if !ok {
		return
	}
	record := auditRecordJSON{
		Time:    time.Now().UTC().Truncate(time.Microsecond),
		EventID: uuid.New().String(),
		Action:  auditActionAccessDenied,
		Status:  auditStatusDenied,
		Method:  strings.ToUpper(r.Method),
		Route:   route,
		ActorID: actorID,
	}
	// The context holds the platform id once the organization resolved, else
	// the raw claim, which is neither id and is left out.
	if orgUUID, ok := middleware.GetOrganizationFromRequest(r); ok {
		if orgRef, found := s.idpOrgRef(orgUUID); found {
			record.OrgID = orgRef
			record.OrganizationID = orgUUID
		}
	}
	s.write(record)
}

func (s *AuditService) write(record auditRecordJSON) {
	record.Msg = auditMsg
	record.Logger = auditLogger
	if s.maskSensitiveFields {
		maskAuditSensitiveFields(&record)
	}
	line, err := json.Marshal(record)
	if err != nil {
		s.logger.Error("Failed to marshal audit record", "error", err)
		return
	}
	for _, sk := range s.sinks {
		sk.Write(line)
	}
}

// idpOrgRef returns the identity provider's reference for a platform
// organization id; found is false when no such organization exists. A failed
// lookup is logged and reads as not found.
func (s *AuditService) idpOrgRef(orgUUID string) (ref string, found bool) {
	if orgUUID == "" || s.orgs == nil {
		return "", false
	}
	s.orgRefsMu.Lock()
	ref, found = s.orgRefs[orgUUID]
	s.orgRefsMu.Unlock()
	if found {
		return ref, true
	}

	org, err := s.orgs.GetOrganizationByUUID(orgUUID)
	if err != nil {
		s.orgLookupThrottle.log(s.logger, slog.LevelWarn,
			"Failed to resolve the audit organization reference; leaving orgId out of the output", "error", err)
		return "", false
	}
	if org == nil {
		return "", false
	}
	ref = strings.TrimSpace(org.IdpOrganizationRefUUID)

	s.orgRefsMu.Lock()
	defer s.orgRefsMu.Unlock()
	if len(s.orgRefs) >= auditOrgRefCacheSize {
		for k := range s.orgRefs {
			delete(s.orgRefs, k)
			break
		}
	}
	s.orgRefs[orgUUID] = ref
	return ref, true
}

// actorID maps the internal user id the table keeps to the identity
// provider's subject. The internal id must never leave the process, so a
// failed or missing lookup leaves actorId out; the table row still holds the id.
func (s *AuditService) actorID(internalUserID string) string {
	if s.identity == nil || internalUserID == "" {
		return ""
	}
	id, err := s.identity.SubForUUID(internalUserID)
	if err != nil {
		s.actorLookupThrottle.log(s.logger, slog.LevelWarn,
			"Failed to resolve the audit actor; leaving actorId out of the output", "error", err)
		return ""
	}
	return knownAuditActor(id)
}

func knownAuditActor(v string) string {
	if v == constants.DeletedUser {
		return ""
	}
	return v
}

func (s *AuditService) Close(ctx context.Context) error {
	var errs []error
	for _, sk := range s.sinks {
		if err := sk.Close(ctx); err != nil {
			errs = append(errs, fmt.Errorf("closing the %s audit output: %w", sk.Name(), err))
		}
	}
	return errors.Join(errs...)
}
