/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"gotest.tools/v3/assert"
)

// budgetBackends are the databases the budget table is checked on: SQLite always, and
// PostgreSQL and SQL Server when their test DSN is set.
func budgetBackends(t *testing.T, gatewayID string) map[string]BackendConfig {
	t.Helper()
	backends := map[string]BackendConfig{
		"sqlite": {Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "budgets.db"), GatewayID: gatewayID},
	}
	if dsn := os.Getenv("POSTGRES_TEST_DSN"); dsn != "" {
		backends["postgres"] = BackendConfig{Type: "postgres", Postgres: PostgresConnectionConfig{DSN: dsn}, GatewayID: gatewayID}
	}
	if dsn := os.Getenv("SQLSERVER_TEST_DSN"); dsn != "" {
		backends["sqlserver"] = BackendConfig{Type: "sqlserver", SQLServer: SQLServerConnectionConfig{DSN: dsn}, GatewayID: gatewayID}
	}
	return backends
}

func openBudgetStore(t *testing.T, cfg BackendConfig) *sqlStore {
	t.Helper()
	metrics.Init()
	db, err := NewStorage(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	assert.NilError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db.(*sqlStore)
}

func testBudget(id, name string, origin models.Origin) *models.StoredConfig {
	budget := api.BudgetRequest{
		ApiVersion: api.BudgetRequestApiVersionGatewayChoreolabsComv1,
		Kind:       api.BudgetRequestKindBudget,
		Metadata:   api.BudgetMetadata{Name: name},
		Spec:       api.BudgetSpec{Limit: api.BudgetLimit{Amount: "10.00", Period: "day", Action: api.Block}},
	}
	return &models.StoredConfig{UUID: id, Kind: models.KindBudget, Handle: name, Origin: origin,
		Configuration: budget, SourceConfiguration: budget, DesiredState: models.StateDeployed}
}

func TestBudgetStore(t *testing.T) {
	run := fmt.Sprint(time.Now().UnixNano())
	gatewayID := "gw-budgets-" + run
	for backend, cfg := range budgetBackends(t, gatewayID) {
		t.Run(backend, func(t *testing.T) {
			db := openBudgetStore(t, cfg)
			id := "0193f1c2-7a4b-7c3d-9e8f-" + run[len(run)-12:]
			// 253 characters: the longest name the API takes.
			name := strings.Repeat("a", 253)
			t.Cleanup(func() { _ = db.DeleteBudget(id) })

			own := testBudget(id, name, models.OriginGatewayAPI)
			assert.NilError(t, db.SaveBudget(own))
			assert.Assert(t, !own.CreatedAt.IsZero())

			// A budget is a row of its own: nothing is written to artifacts.
			var artifacts int
			assert.NilError(t, db.queryRow(`SELECT COUNT(*) FROM artifacts WHERE uuid = ?`, id).Scan(&artifacts))
			assert.Equal(t, artifacts, 0)

			for _, read := range []func() (*models.StoredConfig, error){
				func() (*models.StoredConfig, error) { return db.GetBudget(id) },
				func() (*models.StoredConfig, error) { return db.GetBudgetByHandle(name) },
			} {
				got, err := read()
				assert.NilError(t, err)
				assert.Equal(t, got.UUID, id)
				assert.Equal(t, got.Handle, name)
				assert.Equal(t, got.Kind, models.KindBudget)
				assert.Equal(t, got.Origin, models.OriginGatewayAPI)
				assert.Equal(t, got.DataVersion, "1.0")
				assert.Assert(t, got.DeployedAt == nil)
				assert.Equal(t, got.SourceConfiguration.(api.BudgetRequest).Spec.Limit.Amount, "10.00")
			}

			// The name and the ID are each unique.
			assert.Assert(t, IsConflictError(db.SaveBudget(testBudget(id, "other-name", models.OriginGatewayAPI))))
			assert.Assert(t, IsConflictError(db.SaveBudget(testBudget("0193f1c2-7a4b-7c3d-9e8f-000000000001", name, models.OriginGatewayAPI))))

			// An update replaces the configuration and keeps the control plane's change time.
			changed := time.Date(2026, 12, 8, 9, 30, 15, 123456000, time.UTC)
			update := testBudget(id, name, models.OriginGatewayAPI)
			spec := update.SourceConfiguration.(api.BudgetRequest)
			spec.Spec.Limit.Amount = "25.50"
			update.SourceConfiguration, update.DeployedAt = spec, &changed
			assert.NilError(t, db.UpdateBudget(update))
			got, err := db.GetBudget(id)
			assert.NilError(t, err)
			assert.Equal(t, got.SourceConfiguration.(api.BudgetRequest).Spec.Limit.Amount, "25.50")
			assert.Assert(t, got.DeployedAt.Equal(changed), "got %s", got.DeployedAt)
			assert.Assert(t, got.CreatedAt.Equal(own.CreatedAt.Truncate(time.Microsecond)) || got.CreatedAt.Sub(own.CreatedAt).Abs() < time.Millisecond)

			all, err := db.GetAllBudgets()
			assert.NilError(t, err)
			assert.Equal(t, len(all), 1)

			// Another gateway sharing the database sees none of it.
			otherCfg := cfg
			otherCfg.GatewayID = gatewayID + "-b"
			other := openBudgetStore(t, otherCfg)
			none, err := other.GetAllBudgets()
			assert.NilError(t, err)
			assert.Equal(t, len(none), 0)
			_, err = other.GetBudget(id)
			assert.Assert(t, IsNotFoundError(err))
			assert.Assert(t, IsNotFoundError(other.DeleteBudget(id)))

			assert.NilError(t, db.DeleteBudget(id))
			_, err = db.GetBudgetByHandle(name)
			assert.Assert(t, IsNotFoundError(err))
			assert.Assert(t, IsNotFoundError(db.DeleteBudget(id)))
			assert.Assert(t, IsNotFoundError(db.UpdateBudget(update)))
		})
	}
}
