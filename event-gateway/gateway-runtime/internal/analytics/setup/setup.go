// --------------------------------------------------------------------
// Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.
// --------------------------------------------------------------------

// Package setup builds the analytics publishers from config and makes them the
// default. It sits apart from analytics because the publishers import
// analytics themselves.
package setup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/analytics"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/analytics/moesif"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/config"
)

const shutdownTimeout = 5 * time.Second

// Init starts analytics and returns the function that stops it. Call that only
// after the receivers have stopped, so their last events are published.
func Init(cfg config.AnalyticsConfig) (func(), error) {
	if !cfg.Enabled {
		slog.Info("Analytics is disabled by configuration")
		return func() {}, nil
	}

	publishers := make([]analytics.Publisher, 0, len(cfg.EnabledPublishers))
	for _, name := range cfg.EnabledPublishers {
		switch name {
		case config.AnalyticsPublisherMoesif:
			m := cfg.Publishers.Moesif
			p, err := moesif.New(moesif.Config{
				ApplicationID:          m.ApplicationID,
				BaseURL:                m.BaseURL,
				PublishIntervalSeconds: m.PublishInterval,
				EventQueueSize:         m.EventQueueSize,
				BatchSize:              m.BatchSize,
				TimerWakeupSeconds:     m.TimerWakeupSeconds,
			})
			if err != nil {
				closeAll(publishers)
				return nil, fmt.Errorf("failed to start the Moesif publisher: %w", err)
			}
			publishers = append(publishers, p)
		default:
			closeAll(publishers)
			return nil, fmt.Errorf("unknown analytics publisher %q", name)
		}
	}

	analytics.SetDefault(publishers...)
	slog.Info("Analytics is enabled", "publishers", cfg.EnabledPublishers)

	return func() {
		analytics.SetDefault()
		if err := closeAll(publishers); err != nil {
			slog.Warn("Analytics did not shut down cleanly", "error", err)
		}
	}, nil
}

// closeAll closes each publisher that buffers events, all within shutdownTimeout.
func closeAll(publishers []analytics.Publisher) error {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	var errs []error
	for _, p := range publishers {
		if c, ok := p.(analytics.Closer); ok {
			errs = append(errs, c.Close(ctx))
		}
	}
	return errors.Join(errs...)
}
