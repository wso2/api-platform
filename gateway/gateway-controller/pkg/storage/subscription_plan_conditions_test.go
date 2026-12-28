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

package storage

import (
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"gotest.tools/v3/assert"
)

// A plan's conditions are stored and read back as they are: none recorded (nil) stays nil, an empty
// list stays empty, and an update replaces them.
func TestSubscriptionPlan_ConditionsRoundTrip(t *testing.T) {
	store := setupTestStorage(t)
	defer store.db.Close()

	conditions := []models.SubscriptionPlanCondition{
		{ID: "requests", Type: "request-count", Params: []byte(`{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}`)},
		{ID: "ip-ranges", Type: "custom", Params: []byte(`{"cidr":"10.0.0.0/8"}`)},
	}
	for _, plan := range []*models.SubscriptionPlan{
		{ID: "p-gold", PlanName: "Gold", Status: models.SubscriptionPlanStatusActive, Conditions: conditions},
		{ID: "p-free", PlanName: "Free", Status: models.SubscriptionPlanStatusActive, Conditions: []models.SubscriptionPlanCondition{}},
		{ID: "p-old", PlanName: "Old", Status: models.SubscriptionPlanStatusActive},
	} {
		assert.NilError(t, store.SaveSubscriptionPlan(plan))
	}

	gold, err := store.GetSubscriptionPlanByID("p-gold", "")
	assert.NilError(t, err)
	assert.Equal(t, len(gold.Conditions), 2)
	assert.Equal(t, gold.Conditions[1].ID, "ip-ranges")
	assert.Equal(t, string(gold.Conditions[1].Params), `{"cidr":"10.0.0.0/8"}`)

	plans, err := store.ListSubscriptionPlans("")
	assert.NilError(t, err)
	byID := map[string]*models.SubscriptionPlan{}
	for _, p := range plans {
		byID[p.ID] = p
	}
	assert.Assert(t, byID["p-free"].Conditions != nil && len(byID["p-free"].Conditions) == 0, "an empty list must stay empty")
	assert.Assert(t, byID["p-old"].Conditions == nil, "a plan with no conditions recorded must stay nil")

	gold.Conditions = conditions[1:]
	assert.NilError(t, store.UpdateSubscriptionPlan(gold))
	gold, err = store.GetSubscriptionPlanByID("p-gold", "")
	assert.NilError(t, err)
	assert.Equal(t, len(gold.Conditions), 1)
	assert.Equal(t, gold.Conditions[0].ID, "ip-ranges")

	var column sql.NullString
	assert.NilError(t, store.db.QueryRow(`SELECT conditions FROM subscription_plans WHERE uuid = 'p-old'`).Scan(&column))
	assert.Assert(t, !column.Valid, "no conditions recorded is stored as NULL")
}

// A version 7 database that lacks subscription_plans gets it, with the conditions column, rather than
// failing the upgrade on the column check.
func TestSQLite_UpgradeFromV7WithoutPlansTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v7-no-plans.db")
	createReleasedV5Database(t, path)

	rawDB, err := sql.Open("sqlite3", path)
	assert.NilError(t, err)
	for _, statement := range []string{
		`ALTER TABLE certificates ADD COLUMN usage TEXT NOT NULL DEFAULT 'upstream'`,
		`ALTER TABLE certificates ADD COLUMN role TEXT NOT NULL DEFAULT 'client'`,
		`ALTER TABLE certificates ADD COLUMN match_json TEXT`,
		`ALTER TABLE certificates ADD COLUMN private_key_ciphertext TEXT`,
		`ALTER TABLE certificates ADD COLUMN key_algorithm TEXT`,
		`DROP TABLE subscription_plans`,
		fmt.Sprintf("PRAGMA user_version = %d", conditionsSchemaVersion),
	} {
		_, err = rawDB.Exec(statement)
		assert.NilError(t, err, statement)
	}
	assert.NilError(t, rawDB.Close())

	upgraded, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: path, GatewayID: "platform-gateway-id"},
		slog.New(slog.NewTextHandler(os.Stdout, nil)))
	assert.NilError(t, err)
	defer upgraded.(*sqlStore).db.Close()

	var version, hasConditions int
	assert.NilError(t, upgraded.(*sqlStore).db.QueryRow("PRAGMA user_version").Scan(&version))
	assert.Equal(t, version, currentSchemaVersion)
	assert.NilError(t, upgraded.(*sqlStore).db.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('subscription_plans') WHERE name = 'conditions'`).Scan(&hasConditions))
	assert.Equal(t, hasConditions, 1)
}

// A version 7 database gets the conditions column; its plans keep their throttle limit and read with
// no conditions recorded.
func TestSQLite_UpgradeFromV7AddsPlanConditions(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "v7.db")
	createReleasedV5Database(t, path)

	rawDB, err := sql.Open("sqlite3", path)
	assert.NilError(t, err)
	for _, statement := range []string{
		`ALTER TABLE certificates ADD COLUMN usage TEXT NOT NULL DEFAULT 'upstream'`,
		`ALTER TABLE certificates ADD COLUMN role TEXT NOT NULL DEFAULT 'client'`,
		`ALTER TABLE certificates ADD COLUMN match_json TEXT`,
		`ALTER TABLE certificates ADD COLUMN private_key_ciphertext TEXT`,
		`ALTER TABLE certificates ADD COLUMN key_algorithm TEXT`,
		`INSERT INTO subscription_plans (uuid, gateway_id, plan_name, stop_on_quota_reach, throttle_limit_count, throttle_limit_unit, status)
			VALUES ('p-gold', 'platform-gateway-id', 'Gold', 1, 50, 'Min', 'ACTIVE')`,
		fmt.Sprintf("PRAGMA user_version = %d", conditionsSchemaVersion),
	} {
		_, err = rawDB.Exec(statement)
		assert.NilError(t, err, statement)
	}
	assert.NilError(t, rawDB.Close())

	upgraded, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: path, GatewayID: "platform-gateway-id"},
		slog.New(slog.NewTextHandler(os.Stdout, nil)))
	assert.NilError(t, err)
	defer upgraded.(*sqlStore).db.Close()

	var version int
	assert.NilError(t, upgraded.(*sqlStore).db.QueryRow("PRAGMA user_version").Scan(&version))
	assert.Equal(t, version, currentSchemaVersion)

	gold, err := upgraded.GetSubscriptionPlanByID("p-gold", "")
	assert.NilError(t, err)
	assert.Assert(t, gold.Conditions == nil)
	assert.Equal(t, *gold.ThrottleLimitCount, 50)
	effective := gold.EffectiveConditions()
	assert.Equal(t, len(effective), 1)
	assert.Equal(t, string(effective[0].Params), `{"limits":[{"count":50,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}`)
}

// A conditions column that can't be read leaves the plan held by its throttle fields, both by ID and
// in the list, so the subscription snapshot still finds every plan and an update can repair the row.
func TestSubscriptionPlan_UnreadableConditionsColumn(t *testing.T) {
	store := setupTestStorage(t)
	defer store.db.Close()
	count, unit := 50, "Min"
	assert.NilError(t, store.SaveSubscriptionPlan(&models.SubscriptionPlan{ID: "p-bad", PlanName: "Bad",
		ThrottleLimitCount: &count, ThrottleLimitUnit: &unit, StopOnQuotaReach: true, Status: models.SubscriptionPlanStatusActive}))
	_, err := store.db.Exec(`UPDATE subscription_plans SET conditions = 'not json' WHERE uuid = 'p-bad'`)
	assert.NilError(t, err)

	single, err := store.GetSubscriptionPlanByID("p-bad", "")
	assert.NilError(t, err)
	assert.Assert(t, single.Conditions == nil)
	assert.Equal(t, *single.ThrottleLimitCount, 50)
	assert.NilError(t, store.SaveSubscriptionPlan(&models.SubscriptionPlan{ID: "p-good", PlanName: "Good", Status: models.SubscriptionPlanStatusActive}))
	plans, err := store.ListSubscriptionPlans("")
	assert.NilError(t, err)
	assert.Equal(t, len(plans), 2)
	byID := map[string]*models.SubscriptionPlan{}
	for _, p := range plans {
		byID[p.ID] = p
	}
	bad := byID["p-bad"]
	assert.Assert(t, bad != nil)
	assert.Assert(t, bad.Conditions == nil)
	effective := bad.EffectiveConditions()
	assert.Equal(t, len(effective), 1)
	assert.Equal(t, effective[0].ID, models.ConditionIDRequests)
	assert.Assert(t, byID["p-good"] != nil)

	// An update, such as the control plane's next subscriptionPlan.updated, replaces the bad column.
	bad.Conditions = []models.SubscriptionPlanCondition{}
	assert.NilError(t, store.UpdateSubscriptionPlan(bad))
	repaired, err := store.GetSubscriptionPlanByID("p-bad", "")
	assert.NilError(t, err)
	assert.Assert(t, repaired.Conditions != nil)
	assert.Equal(t, len(repaired.Conditions), 0)
}
