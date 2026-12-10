/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package main

import (
	"log/slog"
	"time"

	coreconfig "github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/health"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/health/dbcheck"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage/observe"
)

// newHealthChecker builds the checker behind the admin server's health probes, with one
// check: the controller's storage database on pool, deciding from the operation outcomes
// recorded in window by every pool of the controller, as on the gateway controller. It
// gives the same body, headers, method handling, logging and
// controller.health.allowed_clients enforcement as the gateway controller. The caller
// starts it, so probes are answered from a result refreshed in the background, and stops
// it before closing the database pools.
func newHealthChecker(cfg *coreconfig.Config, pool dbcheck.Pool, window *observe.Window,
	log *slog.Logger) (*health.Checker, error) {
	hc := cfg.Controller.Health
	allowed, err := health.ParseAllowedClients("controller.health", hc.AllowedClients)
	if err != nil {
		return nil, err
	}
	checker := health.NewChecker(health.Options{
		HealthyStatus:  "healthy",
		CacheTTL:       hc.CacheTTL,
		Logger:         log,
		DebugLogger:    log,
		AllowedClients: allowed,
	})
	checker.Register("database", dbcheck.New(pool, window, hc.Database, time.Now).Check,
		health.WithTimeout(hc.Database.CheckTimeout))
	return checker, nil
}
