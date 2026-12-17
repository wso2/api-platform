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
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/internal/model"
)

// uuidMeterRepo assigns a UUID on insert, as the repository does.
type uuidMeterRepo struct {
	*fakeMeterRepo
	n int
}

func (r *uuidMeterRepo) assign(m *model.Meter) {
	if m.UUID == "" {
		r.n++
		m.UUID = fmt.Sprintf("meter-%d", r.n)
	}
}

func (r *uuidMeterRepo) Create(m *model.Meter) error {
	r.assign(m)
	return r.fakeMeterRepo.Create(m)
}

func (r *uuidMeterRepo) Upsert(m *model.Meter) error {
	r.assign(m)
	return r.fakeMeterRepo.Upsert(m)
}

func assertAuditRecords(t *testing.T, got []auditRecord, want []auditRecord) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d audit records %+v, want %+v", len(got), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("record %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestMonetizationAdmin_RecordsMeterChangesWithTheActor(t *testing.T) {
	svc, meters, _ := newAdminTestService()
	svc.meterRepo = &uuidMeterRepo{fakeMeterRepo: meters}
	audit := &mockAPIPortalAuditRepository{}
	svc.SetAuditRepository(audit)

	created, err := svc.CreateMeter("org", "user-1", []byte(`{"id":"calls","displayName":"Calls","type":"REQUEST_COUNT"}`))
	if err != nil {
		t.Fatalf("CreateMeter: %v", err)
	}
	if _, err := svc.UpdateMeter("org", "calls", "user-2", []byte(`{"displayName":"All calls","type":"REQUEST_COUNT"}`)); err != nil {
		t.Fatalf("UpdateMeter: %v", err)
	}
	uuid := meters.meters["calls"].UUID
	if uuid == "" {
		t.Fatal("stored meter has no uuid")
	}
	if err := svc.DeleteMeter("org", "calls", "user-3"); err != nil {
		t.Fatalf("DeleteMeter: %v", err)
	}
	if created.UUID == "" || uuid != created.UUID {
		t.Fatalf("meter uuid changed: created %q, stored %q", created.UUID, uuid)
	}
	assertAuditRecords(t, audit.records, []auditRecord{
		{"CREATE", uuid, "meter", "org", "user-1"},
		{"UPDATE", uuid, "meter", "org", "user-2"},
		{"DELETE", uuid, "meter", "org", "user-3"},
	})

	// A refused change records nothing.
	if err := svc.DeleteMeter("org", "calls", "user-3"); err == nil {
		t.Fatal("deleting a missing meter: want an error")
	}
	if len(audit.records) != 3 {
		t.Fatalf("a failed delete was recorded: %+v", audit.records)
	}
}

func TestMonetizationWebhook_RecordsMeterChangesWithoutAnActor(t *testing.T) {
	svc, meters, _ := newMonetizationTestService()
	svc.meterRepo = &uuidMeterRepo{fakeMeterRepo: meters}
	audit := &mockAPIPortalAuditRepository{}
	svc.SetAuditRepository(audit)

	meter := func(at time.Time) *model.Meter {
		return &model.Meter{OrganizationUUID: "org", Handle: "calls", DisplayName: "Calls",
			Type: model.MeterTypeRequestCount, SourceUpdatedAt: at}
	}
	if err := svc.UpsertMeterFromWebhook(meter(monetizationT0)); err != nil {
		t.Fatalf("create: %v", err)
	}
	uuid := meters.meters["calls"].UUID
	if err := svc.UpsertMeterFromWebhook(meter(monetizationT0.Add(time.Minute))); err != nil {
		t.Fatalf("update: %v", err)
	}
	// A stale event changes nothing and records nothing.
	if err := svc.UpsertMeterFromWebhook(meter(monetizationT0.Add(-time.Hour))); err != nil {
		t.Fatalf("stale update: %v", err)
	}
	if err := svc.DeleteMeterFromWebhook("org", "calls", monetizationT0.Add(time.Hour)); err != nil {
		t.Fatalf("delete: %v", err)
	}
	assertAuditRecords(t, audit.records, []auditRecord{
		{"CREATE", uuid, "meter", "org", ""},
		{"UPDATE", uuid, "meter", "org", ""},
		{"DELETE", uuid, "meter", "org", ""},
	})
}

func TestChangePlan_RecordsTheSubscriber(t *testing.T) {
	subs := &billingReadSubRepo{sub: &model.Subscription{UUID: "sub-1", SubscriberID: "alice",
		ArtifactUUID: "api-1", Status: model.SubscriptionStatusActive}}
	audit := &mockAPIPortalAuditRepository{}
	svc := NewSubscriptionService(nil, nil, subs, billingReadPlanRepo{}, nil, nil, audit,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	svc.SetBillingRepository(billingReadRepo{})

	if _, err := svc.ChangePlan("sub-1", "org-1", "bob", "gold"); err == nil {
		t.Fatal("another subscriber's change: want an error")
	}
	if _, err := svc.ChangePlan("sub-1", "org-1", "alice", "gold"); err != nil {
		t.Fatalf("ChangePlan: %v", err)
	}
	assertAuditRecords(t, audit.records, []auditRecord{{"CHANGE_PLAN", "sub-1", "subscription", "org-1", ""}})
}

func TestApplyBillingFromWebhook_RecordsTheChangeWithoutAnActor(t *testing.T) {
	now := time.Now()
	audit := &mockAPIPortalAuditRepository{}
	svc, _ := newBillingApplyService(&billingApplyStore{}, billingApplyGateways{})
	svc.auditRepo = audit

	if err := svc.ApplyBillingFromWebhook("org-1", "sub-1", "weather", "RestApi", "alice", nil, unpaid(now)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	// A stale state is ignored and not recorded.
	if err := svc.ApplyBillingFromWebhook("org-1", "sub-1", "weather", "RestApi", "alice", nil, unpaid(now.Add(-time.Hour))); err != nil {
		t.Fatalf("stale apply: %v", err)
	}
	assertAuditRecords(t, audit.records, []auditRecord{{"UPDATE", "sub-1", "subscription_billing", "org-1", ""}})
}

// racingMeterRepo stores the meter under another UUID before the upsert runs, as a
// concurrent delivery would; the upsert then only updates that row.
type racingMeterRepo struct {
	*fakeMeterRepo
}

func (r *racingMeterRepo) Upsert(m *model.Meter) error {
	won := *m
	won.UUID = "winner-uuid"
	r.meters[m.Handle] = &won
	return nil
}

func TestMonetizationWebhook_RecordsTheStoredMeterAfterAConcurrentCreate(t *testing.T) {
	svc, meters, _ := newMonetizationTestService()
	svc.meterRepo = &racingMeterRepo{fakeMeterRepo: meters}
	audit := &mockAPIPortalAuditRepository{}
	svc.SetAuditRepository(audit)

	if err := svc.UpsertMeterFromWebhook(&model.Meter{OrganizationUUID: "org", Handle: "calls", DisplayName: "Calls",
		Type: model.MeterTypeRequestCount, SourceUpdatedAt: monetizationT0}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	assertAuditRecords(t, audit.records, []auditRecord{{"UPDATE", "winner-uuid", "meter", "org", ""}})
}
