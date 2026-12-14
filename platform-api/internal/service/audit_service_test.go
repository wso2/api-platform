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
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/middleware"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

type auditRow struct {
	id                                                       string
	performedAt                                              time.Time
	action, resourceUUID, resourceType, orgUUID, performedBy string
}

type recordingAuditTable struct {
	rows []auditRow
	err  error
}

func (t *recordingAuditTable) Record(id string, performedAt time.Time, action, resourceUUID, resourceType, orgUUID, performedBy string) error {
	t.rows = append(t.rows, auditRow{id, performedAt, action, resourceUUID, resourceType, orgUUID, performedBy})
	return t.err
}

// staticIdentity maps an internal user id to its subject; an unknown id reads
// as a deleted user, as IdentityService does.
type staticIdentity map[string]string

func (m staticIdentity) SubForUUID(internalUserID string) (string, error) {
	if sub, ok := m[internalUserID]; ok {
		return sub, nil
	}
	return constants.DeletedUser, nil
}

var aliceIdentity = staticIdentity{"user-1": "alice-sub"}

type countingAuditOrgs struct {
	refs  map[string]string
	err   error
	calls int
}

func (o *countingAuditOrgs) GetOrganizationByUUID(orgID string) (*model.Organization, error) {
	o.calls++
	if o.err != nil {
		return nil, o.err
	}
	ref, ok := o.refs[orgID]
	if !ok {
		return nil, nil
	}
	return &model.Organization{ID: orgID, IdpOrganizationRefUUID: ref}, nil
}

func TestAuditServiceRecordsToTableAndOutput(t *testing.T) {
	insertErr := errors.New("insert failed")
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"insert succeeds", nil},
		{"insert fails", insertErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &recordingAuditTable{err: tc.err}
			logPath := filepath.Join(t.TempDir(), "audit.log")
			logs := &auditLogBuffer{}
			s, err := NewAuditService(db, aliceIdentity, &countingAuditOrgs{refs: map[string]string{"org-1": "idp-org-1"}}, config.Audit{
				Enabled: true,
				Outputs: []string{config.AuditOutputFile},
				File:    config.AuditFile{Path: logPath, MaxSizeMB: 100},
			}, slog.New(slog.NewTextHandler(logs, nil)))
			if err != nil {
				t.Fatalf("NewAuditService error = %v", err)
			}

			err = s.Record("CREATE", "res-1", "rest_api", "org-1", "user-1")
			if !errors.Is(err, tc.err) {
				t.Fatalf("Record error = %v, want %v", err, tc.err)
			}
			if err := s.Close(context.Background()); err != nil {
				t.Fatalf("Close error = %v", err)
			}
			out, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatalf("reading the audit log: %v", err)
			}

			if len(db.rows) != 1 {
				t.Fatalf("db rows = %d, want 1", len(db.rows))
			}
			row := db.rows[0]
			if row.id == "" || row.performedAt.IsZero() || row.performedAt.Location() != time.UTC {
				t.Fatalf("row id = %q, performedAt = %v; want an id and a UTC time", row.id, row.performedAt)
			}
			if want := (auditRow{row.id, row.performedAt, "CREATE", "res-1", "rest_api", "org-1", "user-1"}); row != want {
				t.Fatalf("db row = %+v, want %+v", row, want)
			}

			var line map[string]any
			if err := json.Unmarshal(out, &line); err != nil {
				t.Fatalf("output line is not one JSON object: %v: %q", err, out)
			}
			want := map[string]any{
				"time":           row.performedAt.Format(time.RFC3339Nano),
				"msg":            "AUDIT",
				"logger":         "audit",
				"eventId":        row.id,
				"action":         "CREATE",
				"status":         "success",
				"resourceType":   "rest_api",
				"resourceId":     "res-1",
				"actorId":        "alice-sub",
				"orgId":          "idp-org-1",
				"organizationId": "org-1",
			}
			if len(line) != len(want) {
				t.Errorf("line = %v, want exactly %v", line, want)
			}
			for key, value := range want {
				if line[key] != value {
					t.Errorf("%s = %v, want %q", key, line[key], value)
				}
			}
			wantLog := tc.err != nil
			if got := strings.Contains(logs.String(), "Failed to write the audit record to the audit table"); got != wantLog {
				t.Errorf("table-write failure logged = %v, want %v:\n%s", got, wantLog, logs)
			}
		})
	}
}

func TestAuditServiceNoOutput(t *testing.T) {
	db := &recordingAuditTable{}
	s, err := NewAuditService(db, nil, nil, config.Audit{Enabled: true}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewAuditService error = %v", err)
	}

	if err := s.Record("DELETE", "res-1", "project", "org-1", "user-1"); err != nil {
		t.Fatalf("Record error = %v", err)
	}
	if len(db.rows) != 1 {
		t.Fatalf("db rows = %d, want 1", len(db.rows))
	}
}

type unresolvableIdentity struct{}

func (unresolvableIdentity) SubForUUID(string) (string, error) {
	return "", errors.New("user lookup failed")
}

func TestAuditServiceLineHidesTheInternalUserID(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mask     bool
		identity auditIdentity
		wantID   string
		wantLog  string
	}{
		{"mask_sensitive_fields", true, aliceIdentity, "****", ""},
		{"identity lookup fails", false, unresolvableIdentity{}, "", "Failed to resolve the audit actor; leaving actorId out of the output"},
		{"user has no mapping", false, staticIdentity{}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &recordingAuditTable{}
			logPath := filepath.Join(t.TempDir(), "audit.log")
			logs := &auditLogBuffer{}
			s, err := NewAuditService(db, tc.identity, nil, config.Audit{
				Enabled:             true,
				MaskSensitiveFields: tc.mask,
				Outputs:             []string{config.AuditOutputFile},
				File:                config.AuditFile{Path: logPath},
			}, slog.New(slog.NewTextHandler(logs, nil)))
			if err != nil {
				t.Fatalf("NewAuditService error = %v", err)
			}

			if err := s.Record("UPDATE", "res-1", "rest_api", "org-1", "user-1"); err != nil {
				t.Fatalf("Record error = %v", err)
			}
			if err := s.Close(context.Background()); err != nil {
				t.Fatalf("Close error = %v", err)
			}

			out, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			var line auditRecordJSON
			if err := json.Unmarshal(out, &line); err != nil {
				t.Fatalf("output line is not one JSON object: %v: %q", err, out)
			}
			if line.ActorID != tc.wantID {
				t.Errorf("line actorId = %q, want %q", line.ActorID, tc.wantID)
			}
			if strings.Contains(string(out), constants.DeletedUser) {
				t.Errorf("line carries the %q placeholder: %s", constants.DeletedUser, out)
			}
			if db.rows[0].performedBy != "user-1" {
				t.Errorf("row performedBy = %q, want the internal user id", db.rows[0].performedBy)
			}
			if tc.wantLog != "" && !strings.Contains(logs.String(), tc.wantLog) {
				t.Errorf("log lacks %q:\n%s", tc.wantLog, logs)
			}
		})
	}
}

func TestAuditServiceLogsAFailedActorLookupOncePerInterval(t *testing.T) {
	s, logPath, logs := newFileAuditService(t, nil, config.Audit{Enabled: true})
	s.identity = unresolvableIdentity{}
	for range 3 {
		if err := s.Record("UPDATE", "res-1", "rest_api", "org-1", "user-1"); err != nil {
			t.Fatalf("Record error = %v", err)
		}
	}
	if lines := closeAndReadAuditLines(t, s, logPath); len(lines) != 3 {
		t.Fatalf("lines = %d, want 3", len(lines))
	}
	if n := strings.Count(logs.String(), "Failed to resolve the audit actor"); n != 1 {
		t.Fatalf("logged %d times, want 1:\n%s", n, logs)
	}
}

func TestAuditServiceWritesTheActorSubjectUnchanged(t *testing.T) {
	s, logPath, _ := newFileAuditService(t, nil, config.Audit{Enabled: true})
	s.identity = staticIdentity{"user-1": " alice-sub "}
	if err := s.Record("UPDATE", "res-1", "rest_api", "org-1", "user-1"); err != nil {
		t.Fatalf("Record error = %v", err)
	}
	lines := closeAndReadAuditLines(t, s, logPath)
	if len(lines) != 1 || lines[0]["actorId"] != " alice-sub " {
		t.Fatalf("lines = %v, want one line with actorId %q", lines, " alice-sub ")
	}
}

func TestDisabledAuditServiceRecordsNothing(t *testing.T) {
	db := &recordingAuditTable{}
	s, err := NewAuditService(db, nil, nil, config.Audit{Outputs: []string{"stdout"}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewAuditService error = %v", err)
	}

	if err := s.Record("CREATE", "res-1", "rest_api", "org-1", "user-1"); err != nil {
		t.Fatalf("Record error = %v", err)
	}
	if len(db.rows) != 0 {
		t.Fatalf("db rows = %d, want 0 while audit is disabled", len(db.rows))
	}
}

func TestNewAuditServiceFailsOnABadOutput(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tc := range []struct {
		name    string
		cfg     config.Audit
		wantErr string
	}{
		{"unknown output", config.Audit{Enabled: true, Outputs: []string{"syslog"}}, `unknown output "syslog"`},
		// The file output is built first and must be closed again.
		{"later output fails", config.Audit{
			Enabled: true,
			Outputs: []string{config.AuditOutputFile, config.AuditOutputHTTP},
			File:    config.AuditFile{Path: filepath.Join(t.TempDir(), "audit.log")},
		}, "audit.http"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := NewAuditService(&recordingAuditTable{}, nil, nil, tc.cfg, logger)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("NewAuditService = %v, %v; want an error containing %q", s, err, tc.wantErr)
			}
		})
	}
}

type closeFailingAuditSink struct{ name string }

func (closeFailingAuditSink) Write([]byte) {}

func (closeFailingAuditSink) Close(context.Context) error { return errors.New("still flushing") }

func (c closeFailingAuditSink) Name() string { return c.name }

func TestAuditServiceCloseReportsEveryOutput(t *testing.T) {
	s := &AuditService{sinks: []auditSink{closeFailingAuditSink{"file"}, closeFailingAuditSink{"http"}}}

	err := s.Close(context.Background())

	for _, want := range []string{"closing the file audit output", "closing the http audit output"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Close error = %v, want it to contain %q", err, want)
		}
	}
}

func newFileAuditService(t *testing.T, orgs auditOrganizations, cfg config.Audit) (*AuditService, string, *auditLogBuffer) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "audit.log")
	logs := &auditLogBuffer{}
	cfg.Outputs = []string{config.AuditOutputFile}
	cfg.File = config.AuditFile{Path: logPath}
	s, err := NewAuditService(&recordingAuditTable{}, aliceIdentity, orgs, cfg, slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatalf("NewAuditService error = %v", err)
	}
	return s, logPath, logs
}

// closeAndReadAuditLines closes s so every line is on disk, then decodes them.
func closeAndReadAuditLines(t *testing.T, s *AuditService, logPath string) []map[string]any {
	t.Helper()
	if err := s.Close(context.Background()); err != nil {
		t.Fatalf("Close error = %v", err)
	}
	out, err := os.ReadFile(logPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if raw == "" {
			continue
		}
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("output line is not one JSON object: %v: %q", err, raw)
		}
		lines = append(lines, line)
	}
	return lines
}

func TestAuditServiceWritesTheOrgReferenceUnchanged(t *testing.T) {
	orgs := &countingAuditOrgs{refs: map[string]string{"org-1": " idp-org-1 "}}
	s, logPath, _ := newFileAuditService(t, orgs, config.Audit{Enabled: true})
	if err := s.Record("UPDATE", "res-1", "rest_api", "org-1", "user-1"); err != nil {
		t.Fatalf("Record error = %v", err)
	}
	lines := closeAndReadAuditLines(t, s, logPath)
	if len(lines) != 1 || lines[0]["orgId"] != " idp-org-1 " {
		t.Fatalf("lines = %v, want one line with orgId %q", lines, " idp-org-1 ")
	}
}

func TestAuditServiceResolvesTheOrgReference(t *testing.T) {
	t.Run("found, then served from the cache", func(t *testing.T) {
		orgs := &countingAuditOrgs{refs: map[string]string{"org-1": "idp-org-1"}}
		s, logPath, _ := newFileAuditService(t, orgs, config.Audit{Enabled: true})
		for range 3 {
			if err := s.Record("UPDATE", "res-1", "rest_api", "org-1", "user-1"); err != nil {
				t.Fatalf("Record error = %v", err)
			}
		}
		lines := closeAndReadAuditLines(t, s, logPath)
		if len(lines) != 3 {
			t.Fatalf("lines = %d, want 3", len(lines))
		}
		for _, line := range lines {
			if line["orgId"] != "idp-org-1" || line["organizationId"] != "org-1" {
				t.Errorf("orgId = %v, organizationId = %v; want idp-org-1, org-1", line["orgId"], line["organizationId"])
			}
		}
		if orgs.calls != 1 {
			t.Errorf("organization lookups = %d, want 1", orgs.calls)
		}
	})

	for _, tc := range []struct {
		name    string
		orgs    auditOrganizations
		wantLog string
	}{
		{"lookup fails", &countingAuditOrgs{err: errors.New("db down")}, "Failed to resolve the audit organization reference"},
		{"organization not found", &countingAuditOrgs{}, ""},
		{"no organization repository", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, logPath, logs := newFileAuditService(t, tc.orgs, config.Audit{Enabled: true})
			if err := s.Record("UPDATE", "res-1", "rest_api", "org-1", "user-1"); err != nil {
				t.Fatalf("Record error = %v, want nil: the lookup must not fail the request", err)
			}
			lines := closeAndReadAuditLines(t, s, logPath)
			if len(lines) != 1 {
				t.Fatalf("lines = %d, want 1", len(lines))
			}
			if _, ok := lines[0]["orgId"]; ok {
				t.Errorf("orgId = %v, want it left out", lines[0]["orgId"])
			}
			if lines[0]["organizationId"] != "org-1" {
				t.Errorf("organizationId = %v, want org-1", lines[0]["organizationId"])
			}
			if tc.wantLog != "" && !strings.Contains(logs.String(), tc.wantLog) {
				t.Errorf("log lacks %q:\n%s", tc.wantLog, logs)
			}
		})
	}
}

func TestAuditServiceLogsAFailedTableWriteOncePerInterval(t *testing.T) {
	db := &recordingAuditTable{err: errors.New("insert failed")}
	logs := &auditLogBuffer{}
	s, err := NewAuditService(db, nil, nil, config.Audit{Enabled: true}, slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatalf("NewAuditService error = %v", err)
	}
	for range 3 {
		if err := s.Record("CREATE", "res-1", "rest_api", "org-1", "user-1"); err == nil {
			t.Fatal("Record error = nil, want the table error")
		}
	}
	if n := strings.Count(logs.String(), "Failed to write the audit record to the audit table"); n != 1 {
		t.Fatalf("logged %d times, want 1:\n%s", n, logs)
	}
}

func deniedRequest(user, displayName, org string) *http.Request {
	r := httptest.NewRequest(http.MethodDelete, "/api/v0.9/gateways/gw-1?force=true", nil)
	if user != "" {
		r = middleware.WithUserID(r, user)
	}
	if displayName != "" {
		r = middleware.WithDisplayName(r, displayName)
	}
	if org != "" {
		r = middleware.WithOrganization(r, org)
	}
	return r
}

func TestAuditServiceRecordsAccessDenied(t *testing.T) {
	orgs := &countingAuditOrgs{refs: map[string]string{"org-1": "idp-org-1"}}
	db := &recordingAuditTable{}
	logPath := filepath.Join(t.TempDir(), "audit.log")
	s, err := NewAuditService(db, nil, orgs, config.Audit{
		Enabled: true,
		Outputs: []string{config.AuditOutputFile},
		File:    config.AuditFile{Path: logPath},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewAuditService error = %v", err)
	}

	s.RecordAccessDenied(deniedRequest("alice-sub", "", "org-1"), "/api/v0.9/gateways/{gatewayId}")
	s.RecordAccessDenied(deniedRequest("alice-sub", "Alice", "org-1"), "/api/v0.9/gateways/{gatewayId}")
	s.RecordAccessDenied(deniedRequest("alice-sub", "", "unregistered-claim"), "/api/v0.9/gateways/{gatewayId}")
	s.RecordAccessDenied(deniedRequest("", "", "org-1"), "/api/v0.9/gateways/{gatewayId}")

	lines := closeAndReadAuditLines(t, s, logPath)
	if len(db.rows) != 0 {
		t.Errorf("db rows = %d, want 0: a denial is written to the outputs only", len(db.rows))
	}
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want 3 (none for the request without a user): %v", len(lines), lines)
	}
	first := lines[0]
	eventID, _ := first["eventId"].(string)
	if parsed, err := uuid.Parse(eventID); err != nil || parsed == uuid.Nil {
		t.Errorf("eventId = %q, want a non-nil UUID", eventID)
	}
	if ts, _ := first["time"].(string); ts == "" {
		t.Error("time is empty")
	} else if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
		t.Errorf("time = %q is not RFC 3339: %v", ts, err)
	}
	want := map[string]any{
		"msg":            "AUDIT",
		"logger":         "audit",
		"action":         "ACCESS_DENIED",
		"status":         "denied",
		"method":         "DELETE",
		"route":          "/api/v0.9/gateways/{gatewayId}",
		"actorId":        "alice-sub",
		"orgId":          "idp-org-1",
		"organizationId": "org-1",
	}
	for key, value := range want {
		if first[key] != value {
			t.Errorf("%s = %v, want %q", key, first[key], value)
		}
	}
	if len(first) != len(want)+2 {
		t.Errorf("line = %v, want only time, eventId and %v", first, want)
	}
	if lines[1]["actorId"] != "alice-sub" {
		t.Errorf("actorId = %v, want the subject alice-sub, not the display name", lines[1]["actorId"])
	}
	if len(lines[1]) != len(lines[0]) {
		t.Errorf("line with a display-name claim = %v, want the same fields as one without", lines[1])
	}
	for _, key := range []string{"orgId", "organizationId"} {
		if _, ok := lines[2][key]; ok {
			t.Errorf("%s = %v, want it left out for an organization that did not resolve", key, lines[2][key])
		}
	}
}

func TestAuditServiceAccessDeniedRespectsTheSettings(t *testing.T) {
	t.Run("mask_sensitive_fields", func(t *testing.T) {
		s, logPath, _ := newFileAuditService(t, nil, config.Audit{Enabled: true, MaskSensitiveFields: true})
		s.RecordAccessDenied(deniedRequest("alice-sub", "Alice", "org-1"), "/api/v0.9/gateways/{gatewayId}")
		lines := closeAndReadAuditLines(t, s, logPath)
		if len(lines) != 1 || lines[0]["actorId"] != "****" {
			t.Fatalf("lines = %v, want one line with actorId ****", lines)
		}
	})
	t.Run("audit disabled", func(t *testing.T) {
		s, logPath, _ := newFileAuditService(t, nil, config.Audit{})
		s.RecordAccessDenied(deniedRequest("alice-sub", "", "org-1"), "/api/v0.9/gateways/{gatewayId}")
		if lines := closeAndReadAuditLines(t, s, logPath); len(lines) != 0 {
			t.Fatalf("lines = %v, want none while audit is disabled", lines)
		}
	})
}

func TestAuditServiceBoundsTheOrgReferenceCache(t *testing.T) {
	orgs := &countingAuditOrgs{refs: map[string]string{}}
	for i := range auditOrgRefCacheSize + 5 {
		orgs.refs[fmt.Sprintf("org-%d", i)] = fmt.Sprintf("idp-%d", i)
	}
	s := &AuditService{orgs: orgs, orgRefs: make(map[string]string)}
	for id := range orgs.refs {
		if ref, found := s.idpOrgRef(id); !found || ref != orgs.refs[id] {
			t.Fatalf("idpOrgRef(%s) = %q, %v; want %q", id, ref, found, orgs.refs[id])
		}
	}
	if len(s.orgRefs) != auditOrgRefCacheSize {
		t.Fatalf("cache holds %d entries, want %d", len(s.orgRefs), auditOrgRefCacheSize)
	}
}
