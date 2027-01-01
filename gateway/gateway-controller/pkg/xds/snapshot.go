/*
 * Copyright (c) 2025, WSO2 LLC. (https://www.wso2.com).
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

package xds

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	xdslog "github.com/envoyproxy/go-control-plane/pkg/log"
	"github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

// slogAdapter adapts slog.Logger to the go-control-plane Logger interface
type slogAdapter struct {
	logger *slog.Logger
}

func (a *slogAdapter) Debugf(format string, args ...interface{}) {
	a.logger.Debug(fmt.Sprintf(format, args...))
}

func (a *slogAdapter) Infof(format string, args ...interface{}) {
	a.logger.Info(fmt.Sprintf(format, args...))
}

func (a *slogAdapter) Warnf(format string, args ...interface{}) {
	a.logger.Warn(fmt.Sprintf(format, args...))
}

func (a *slogAdapter) Errorf(format string, args ...interface{}) {
	a.logger.Error(fmt.Sprintf(format, args...))
}

// Ensure slogAdapter implements xdslog.Logger
var _ xdslog.Logger = (*slogAdapter)(nil)

// StatusUpdateCallback is called after xDS snapshot update completes
type StatusUpdateCallback func(configID string, success bool, correlationID string)

// SnapshotManager manages xDS snapshots for Envoy
type SnapshotManager struct {
	secretRetry      chan struct{}
	retryNeeded      bool
	mu               sync.Mutex
	cache            cache.SnapshotCache
	translator       *Translator
	store            *storage.ConfigStore
	logger           *slog.Logger
	nodeID           string // Node ID for Envoy (default: "router-node")
	statusCallback   StatusUpdateCallback
	sdsSecretManager *SDSSecretManager
	afterGetAll      func() // nil in production; test hook for deterministic race testing
}

// NewSnapshotManager creates a new snapshot manager. It returns an error
// when the certificate store fails to load; the caller must refuse to start.
func NewSnapshotManager(store *storage.ConfigStore, logger *slog.Logger, routerConfig *config.RouterConfig, db storage.Storage, cfg *config.Config) (*SnapshotManager, error) {
	// Create a snapshot cache with a simple node ID hasher
	snapshotCache := cache.NewSnapshotCache(false, cache.IDHash{}, &slogAdapter{logger: logger})

	translator, err := NewTranslator(logger, routerConfig, db, cfg)
	if err != nil {
		return nil, err
	}

	return &SnapshotManager{
		secretRetry:      make(chan struct{}, 1),
		cache:            snapshotCache,
		translator:       translator,
		store:            store,
		logger:           logger,
		nodeID:           "router-node",
		statusCallback:   nil,
		sdsSecretManager: nil,
	}, nil
}

// SetSDSSecretManager sets the SDS secret manager
func (sm *SnapshotManager) SetSDSSecretManager(sdsSecretManager *SDSSecretManager) {
	sm.sdsSecretManager = sdsSecretManager
}

// SetStatusCallback sets the callback for status updates
func (sm *SnapshotManager) SetStatusCallback(callback StatusUpdateCallback) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.statusCallback = callback
}

// RetrySecretFailures coalesces failed translations, including failures before
// the listener started. Every retry takes a new snapshot of the active store.
func (sm *SnapshotManager) RetrySecretFailures(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-sm.secretRetry:
		}
		// Once recovery starts, a different error (such as a cache write
		// failure) must not strand the last good snapshot indefinitely.
		for delay := time.Second; ; delay = min(2*delay, time.Minute) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			sm.mu.Lock()
			needed := sm.retryNeeded
			sm.mu.Unlock()
			if !needed || ctx.Err() != nil || sm.UpdateSnapshot(ctx, "secret-recovery") == nil {
				break
			}
		}
	}
}

// UpdateSnapshot generates a new xDS snapshot from all configurations and updates the cache
// The correlationID parameter is optional and used for request tracing in logs
func (sm *SnapshotManager) UpdateSnapshot(ctx context.Context, correlationID string) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	startTime := time.Now()
	trigger := "manual"
	if correlationID != "" {
		trigger = "api_update"
	}

	// Create a logger with correlation ID if provided
	log := sm.logger
	if correlationID != "" {
		log = sm.logger.With(slog.String("correlation_id", correlationID))
	}
	// Get all configurations from in-memory store
	configs := sm.store.GetAll()
	if sm.afterGetAll != nil {
		sm.afterGetAll()
	}

	resources, err := sm.translator.TranslateConfigs(configs, correlationID)
	if err != nil {
		if errors.Is(err, vault.ErrUnavailable) && !sm.retryNeeded {
			sm.retryNeeded = true
			select {
			case sm.secretRetry <- struct{}{}:
			default:
			}
		}
		log.Error("Failed to translate configurations", slog.Any("error", err))
		metrics.SnapshotGenerationTotal.WithLabelValues("main", "error", trigger).Inc()
		metrics.TranslationErrorsTotal.WithLabelValues("translation_failed").Inc()
		// Mark all pending configs as failed
		if sm.statusCallback != nil {
			for _, cfg := range configs {
				sm.statusCallback(cfg.UUID, false, correlationID)
			}
		}
		return fmt.Errorf("failed to translate configurations: %w", err)
	}

	// Include only the secrets a cluster or listener in this snapshot
	// references; Envoy ignores the rest. A failure here fails the snapshot.
	if sm.sdsSecretManager != nil {
		secrets, err := sm.sdsSecretManager.GetSecrets(sm.translator.GetUpstreamTLSSecretRefs())
		if err != nil {
			log.Error("Failed to build SDS secrets", slog.Any("error", err))
			metrics.SnapshotGenerationTotal.WithLabelValues("main", "error", trigger).Inc()
			metrics.TranslationErrorsTotal.WithLabelValues("sds_secrets_failed").Inc()
			if sm.statusCallback != nil {
				for _, cfg := range configs {
					sm.statusCallback(cfg.UUID, false, correlationID)
				}
			}
			return fmt.Errorf("failed to build SDS secrets: %w", err)
		}

		var included []types.Resource
		for _, secret := range secrets {
			s, ok := secret.(*tlsv3.Secret)
			if !ok {
				continue
			}
			if SnapshotReferencesSDSSecret(resources[resource.ClusterType], resources[resource.ListenerType], s.GetName()) {
				included = append(included, secret)
				log.Debug("Added SDS secret to snapshot", slog.String("secret_name", s.GetName()))
			}
		}
		if len(included) > 0 {
			resources[resource.SecretType] = included
		}
	}

	// Increment snapshot version
	version := sm.store.IncrementSnapshotVersion()

	// Create new snapshot
	snapshot, err := cache.NewSnapshot(
		fmt.Sprintf("%d", version),
		resources,
	)
	if err != nil {
		log.Error("Failed to create snapshot", slog.Any("error", err))
		metrics.SnapshotGenerationTotal.WithLabelValues("main", "error", trigger).Inc()
		metrics.TranslationErrorsTotal.WithLabelValues("snapshot_create_failed").Inc()
		// Mark all pending configs as failed
		if sm.statusCallback != nil {
			for _, cfg := range configs {
				sm.statusCallback(cfg.UUID, false, correlationID)
			}
		}
		return fmt.Errorf("failed to create snapshot: %w", err)
	}

	// Validate snapshot consistency
	if err := snapshot.Consistent(); err != nil {
		log.Error("Snapshot is inconsistent", slog.Any("error", err))
		metrics.SnapshotGenerationTotal.WithLabelValues("main", "error", trigger).Inc()
		metrics.TranslationErrorsTotal.WithLabelValues("snapshot_inconsistent").Inc()
		// Mark all pending configs as failed
		if sm.statusCallback != nil {
			for _, cfg := range configs {
				sm.statusCallback(cfg.UUID, false, correlationID)
			}
		}
		return fmt.Errorf("snapshot is inconsistent: %w", err)
	}

	// Update cache with new snapshot. The caller's deadline must not reach
	// SetSnapshot: it stores the snapshot first and then notifies each open
	// Envoy watch with a select on the watch channel and ctx.Done(). If the
	// deadline already passed (spent waiting for sm.mu or translating), Go
	// picks either case at random, so a watch can be left un-notified and that
	// Envoy keeps its old config until a later update. The watch channels are
	// buffered, so the notification never blocks without a deadline.
	if err := sm.cache.SetSnapshot(context.WithoutCancel(ctx), sm.nodeID, snapshot); err != nil {
		log.Error("Failed to set snapshot", slog.Any("error", err))
		metrics.SnapshotGenerationTotal.WithLabelValues("main", "error", trigger).Inc()
		metrics.TranslationErrorsTotal.WithLabelValues("cache_set_failed").Inc()
		// Mark all pending configs as failed
		if sm.statusCallback != nil {
			for _, cfg := range configs {
				sm.statusCallback(cfg.UUID, false, correlationID)
			}
		}
		return fmt.Errorf("failed to set snapshot: %w", err)
	}

	sm.retryNeeded = false
	log.Info("Updated xDS snapshot",
		slog.Int64("version", version),
		slog.Int("num_configs", len(configs)),
		slog.Int("num_listeners", len(resources[resource.ListenerType])),
		slog.Int("num_routes", len(resources[resource.RouteType])),
		slog.Int("num_clusters", len(resources[resource.ClusterType])),
	)

	// Record successful snapshot generation metrics
	duration := time.Since(startTime)
	metrics.SnapshotGenerationTotal.WithLabelValues("main", "success", trigger).Inc()
	metrics.SnapshotGenerationDurationSeconds.WithLabelValues("main").Observe(duration.Seconds())

	// Record snapshot sizes
	metrics.SnapshotSize.WithLabelValues("listener").Set(float64(len(resources[resource.ListenerType])))
	metrics.SnapshotSize.WithLabelValues("route").Set(float64(len(resources[resource.RouteType])))
	metrics.SnapshotSize.WithLabelValues("cluster").Set(float64(len(resources[resource.ClusterType])))
	metrics.SnapshotSize.WithLabelValues("endpoint").Set(float64(len(resources[resource.EndpointType])))

	// Record routes per API metric (if there are APIs)
	if len(configs) > 0 && len(resources[resource.RouteType]) > 0 {
		routesPerAPI := float64(len(resources[resource.RouteType])) / float64(len(configs))
		metrics.RoutesPerAPI.Observe(routesPerAPI)
	}

	// Mark all successfully deployed configs
	if sm.statusCallback != nil {
		for _, cfg := range configs {
			sm.statusCallback(cfg.UUID, true, correlationID)
		}
	}

	return nil
}

// GetCache returns the snapshot cache for use by xDS server
func (sm *SnapshotManager) GetCache() cache.SnapshotCache {
	return sm.cache
}

// GetTranslator returns the translator instance
func (sm *SnapshotManager) GetTranslator() *Translator {
	return sm.translator
}
