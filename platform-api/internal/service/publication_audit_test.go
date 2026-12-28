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

package service_test

import (
	"context"
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/model"
)

type publicationAuditRow struct{ action, resourceUUID, resourceType, orgUUID, performedBy string }

type publicationAuditRepo struct{ rows []publicationAuditRow }

func (r *publicationAuditRepo) Record(action, resourceUUID, resourceType, orgUUID, performedBy string) error {
	r.rows = append(r.rows, publicationAuditRow{action, resourceUUID, resourceType, orgUUID, performedBy})
	return nil
}

func TestPublication_RecordsAuditForDraftSavesAndLifecycle(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)
	svc := newPublicationTestService(tdb)
	audit := &publicationAuditRepo{}
	svc.SetAuditRepository(audit)

	apiType, apiHandle, portalHandle := "rest-api", apiHandleFor(g), portalHandleFor(g)
	const actor = "user-1"
	ctx := context.Background()

	draft := &model.Publication{DisplayName: "V1", Version: "1.0", AgentVisibility: "VISIBLE"}
	saved, err := svc.SaveDraftDetails(apiType, apiHandle, portalHandle, g.org, actor, draft, nil, nil)
	if err != nil {
		t.Fatalf("SaveDraftDetails: %v", err)
	}
	if err := svc.SaveDraftDefinition(apiType, apiHandle, portalHandle, g.org, actor, "application/json", []byte(minimalValidDefinition)); err != nil {
		t.Fatalf("SaveDraftDefinition: %v", err)
	}
	if err := svc.SaveDraftLandingPage(apiType, apiHandle, portalHandle, g.org, actor, []byte("# Hello")); err != nil {
		t.Fatalf("SaveDraftLandingPage: %v", err)
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 24)...)
	if err := svc.SaveDraftThumbnail(apiType, apiHandle, portalHandle, g.org, actor, "t.png", png); err != nil {
		t.Fatalf("SaveDraftThumbnail: %v", err)
	}
	published, _, err := svc.Publish(ctx, apiType, apiHandle, portalHandle, g.org, actor)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if _, err := svc.Deprecate(ctx, apiType, apiHandle, portalHandle, g.org, actor); err != nil {
		t.Fatalf("Deprecate: %v", err)
	}
	if err := svc.Unpublish(ctx, apiType, apiHandle, portalHandle, g.org, actor); err != nil {
		t.Fatalf("Unpublish: %v", err)
	}

	want := []string{"UPDATE", "UPDATE", "UPDATE", "UPDATE", "PUBLISH", "DEPRECATE", "UNPUBLISH"}
	if len(audit.rows) != len(want) {
		t.Fatalf("want %d audit rows, got %d: %+v", len(want), len(audit.rows), audit.rows)
	}
	for i, row := range audit.rows {
		if row.action != want[i] || row.resourceType != "publication" || row.orgUUID != g.org || row.performedBy != actor {
			t.Fatalf("row %d = %+v, want action %s on publication in org %s by %s", i, row, want[i], g.org, actor)
		}
		// The draft row is promoted in place, so every record names the same publication.
		if row.resourceUUID != saved.UUID || row.resourceUUID != published.UUID {
			t.Fatalf("row %d names %s, want publication %s", i, row.resourceUUID, saved.UUID)
		}
	}
}

func TestPublication_FailedSaveRecordsNothing(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)
	svc := newPublicationTestService(tdb)
	audit := &publicationAuditRepo{}
	svc.SetAuditRepository(audit)

	draft := &model.Publication{DisplayName: "", Version: "1.0"}
	if _, err := svc.SaveDraftDetails("rest-api", apiHandleFor(g), portalHandleFor(g), g.org, "user-1", draft, nil, nil); err == nil {
		t.Fatalf("want a validation error for a missing displayName")
	}
	if len(audit.rows) != 0 {
		t.Fatalf("want no audit rows for a failed save, got %+v", audit.rows)
	}
}
