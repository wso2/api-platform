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

package websub

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/binding"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/config"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/subscription"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/tracing"
)

// Options holds WebSub-specific configuration passed at registration time.
type Options struct {
	Port                       int
	VerificationTimeoutSeconds int
	DefaultLeaseSeconds        int
	DeliveryMaxRetries         int
	DeliveryInitialDelayMs     int
	DeliveryMaxDelayMs         int
	DeliveryConcurrency        int
	RuntimeID                  string
	ConsumerGroupPrefix        string
	// HTTPClient configures the shared outbound HTTP client used by both the
	// Verifier (subscribe/unsubscribe intent verification) and the Deliverer
	// (message delivery) — see config.HTTPClientConfig's doc comment.
	HTTPClient config.HTTPClientConfig
}

// WebSubReceiver is a multi-channel WebSub receiver.
// It owns the topic registry, subscription store, delivery engine,
// consumer manager, and the sync producer for subscription state.
type WebSubReceiver struct {
	hubHandler          *HubHandler
	webhookHandler      *WebhookReceiverHandler
	deliverer           *Deliverer
	topics              *TopicRegistry
	store               subscription.SubscriptionStore
	consumerMgr         *ConsumerManager
	syncProducer        *subscription.SyncProducer
	syncWatcherReceiver connectors.Receiver
	brokerDriver        connectors.BrokerDriver
	channel             connectors.ChannelInfo
	mux                 connectors.RouteMux
	opts                Options
}

// NewReceiver creates a WebSub receiver supporting multiple channels (topics).
// Start registers its hub and webhook-receiver handlers on the shared HTTP mux in cfg.
func NewReceiver(cfg connectors.ReceiverConfig, opts Options) (connectors.Receiver, error) {
	store := subscription.NewInMemoryStore(opts.RuntimeID)
	topics := NewTopicRegistry()

	// Register all channel names in the topic registry.
	if len(cfg.Channel.Channels) > 0 {
		for channelName := range cfg.Channel.Channels {
			topics.Register(channelName)
		}
	} else {
		// Fallback for legacy single-topic mode.
		topics.Register(cfg.Channel.PublicTopic)
	}

	deliverer, err := NewDeliverer(DeliveryConfig{
		MaxRetries:     opts.DeliveryMaxRetries,
		InitialDelayMs: opts.DeliveryInitialDelayMs,
		MaxDelayMs:     opts.DeliveryMaxDelayMs,
		Concurrency:    opts.DeliveryConcurrency,
		HTTPClient:     opts.HTTPClient,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create deliverer: %w", err)
	}
	deliverer.apiAttrs = tracing.APIAttributes(cfg.Channel.Name, cfg.Channel.Version, cfg.Channel.Context, cfg.Channel.Mode)
	deliverer.api = analyticsAPI(cfg.Channel)
	deliverer.topicChannels = make(map[string]string, len(cfg.Channel.Channels))
	for channel, topic := range cfg.Channel.Channels {
		deliverer.topicChannels[topic] = channel
	}

	// Create consumer manager for per-callback consumers.
	consumerMgr := NewConsumerManager(
		cfg.BrokerDriver,
		opts.ConsumerGroupPrefix,
		cfg.Processor,
		cfg.Channel.Name,
		deliverer,
	)

	// Create sync producer for subscription state.
	var syncProducer *subscription.SyncProducer
	if cfg.Channel.InternalSubTopic != "" {
		syncProducer = subscription.NewSyncProducer(cfg.BrokerDriver, opts.RuntimeID, cfg.Channel.InternalSubTopic)
	}

	verificationTimeout := time.Duration(opts.VerificationTimeoutSeconds) * time.Second

	// Create HubHandler for subscribe/unsubscribe on {context}/{version}/hub.
	hubHandler, err := NewHubHandler(
		topics, store, verificationTimeout, opts.DefaultLeaseSeconds,
		cfg.Processor, cfg.BrokerDriver, cfg.Channel.Name,
		cfg.Channel.Channels, consumerMgr, syncProducer,
		opts.HTTPClient,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create hub handler: %w", err)
	}

	// Create WebhookReceiverHandler for ingress on {context}/{version}/webhook-receiver.
	webhookHandler := NewWebhookReceiverHandler(
		topics, cfg.Processor, cfg.BrokerDriver,
		cfg.Channel.Name, cfg.Channel.Channels,
	)

	apiPath := strings.Trim(binding.WebSubApiBasePath(cfg.Channel.Context, cfg.Channel.Version), "/")
	hubHandler.apiPath = apiPath
	webhookHandler.apiPath = apiPath

	return &WebSubReceiver{
		hubHandler:     hubHandler,
		webhookHandler: webhookHandler,
		deliverer:      deliverer,
		topics:         topics,
		store:          store,
		consumerMgr:    consumerMgr,
		syncProducer:   syncProducer,
		brokerDriver:   cfg.BrokerDriver,
		channel:        cfg.Channel,
		mux:            cfg.Mux,
		opts:           opts,
	}, nil
}

// Start ensures Kafka topics exist and sets up the consumer manager context.
// The HTTP server is managed by the runtime.
func (e *WebSubReceiver) Start(ctx context.Context) error {
	// Collect all Kafka topics to ensure and build metadata for WebSubAPI topics.
	var topicsToEnsure []string
	topicMetadata := make(map[string]map[string]string)

	for channelName, kafkaTopic := range e.channel.Channels {
		topicsToEnsure = append(topicsToEnsure, kafkaTopic)
		// Add metadata for WebSubAPI topics
		topicMetadata[kafkaTopic] = map[string]string{
			"apiName":     e.channel.Name,
			"apiVersion":  e.channel.Version,
			"channelName": channelName,
		}
	}

	if len(topicsToEnsure) > 0 {
		if err := e.brokerDriver.EnsureTopics(ctx, topicsToEnsure, topicMetadata); err != nil {
			return fmt.Errorf("failed to ensure %s topics: %w", e.brokerDriver.Type(), err)
		}
	}

	e.consumerMgr.SetContext(ctx)

	// Ensure the subscription sync topic exists before producing or reconciling.
	if e.syncProducer != nil {
		if err := e.syncProducer.EnsureSyncTopic(ctx); err != nil {
			slog.Warn("Failed to ensure subscription sync topic",
				"broker", e.brokerDriver.Type(), "error", err)
		}
	}

	// Restore subscriptions from the sync topic. A failure is returned so the
	// runtime retries Start instead of running with subscribers missing.
	if err := e.reconcileSubscriptions(ctx); err != nil {
		return err
	}

	// After reconcile, tail the sync topic to propagate subscription changes
	// from other instances in real time.
	if err := e.startSyncWatcher(ctx); err != nil {
		return err
	}

	basePath := binding.WebSubApiBasePath(e.channel.Context, e.channel.Version)
	if e.mux != nil {
		apiAttrs := tracing.APIAttributes(e.channel.Name, e.channel.Version, e.channel.Context, e.channel.Mode)
		api := analyticsAPI(e.channel)
		e.mux.Handle(basePath+"/hub", traceRequests(basePath+"/hub", apiAttrs,
			recordHubRequests(api, e.opts.DefaultLeaseSeconds, e.hubHandler)))
		e.mux.Handle(basePath+"/webhook-receiver", traceRequests(basePath+"/webhook-receiver", apiAttrs,
			recordReceivedMessages(api, e.webhookHandler)))
	}

	slog.Info("WebSub receiver started",
		"api", e.channel.Name,
		"channels", len(e.channel.Channels),
		"subscribe_url", basePath+"/hub",
		"data_ingress_url", basePath+"/webhook-receiver",
	)
	return nil
}

// Stop stops the sync watcher first, then all per-callback consumers, then the sync producer.
func (e *WebSubReceiver) Stop(ctx context.Context) error {
	if e.syncWatcherReceiver != nil {
		if err := e.syncWatcherReceiver.Stop(ctx); err != nil {
			slog.Error("Failed to stop sync watcher", "api", e.channel.Name, "error", err)
		}
	}

	e.consumerMgr.StopAll(ctx)

	if e.syncProducer != nil {
		e.syncProducer.Close()
	}

	return nil
}

// startSyncWatcher tails the subscription sync topic after reconciliation so
// that subscription changes made on other instances are applied in real time.
func (e *WebSubReceiver) startSyncWatcher(ctx context.Context) error {
	if e.channel.InternalSubTopic == "" {
		return nil
	}

	normalized := binding.JoinNormalizedTopic(e.channel.Context, e.channel.Version)
	apiID := normalized
	if len(normalized) > 12 {
		apiID = normalized[:12]
	}
	slog.Info("Subscription sync watcher API mapping",
		"api", e.channel.Name,
		"context", e.channel.Context,
		"version", e.channel.Version,
		"api_id", apiID)
	watcher := subscription.NewSyncWatcher(e.brokerDriver, e.store, e.opts.RuntimeID, apiID, e.channel.InternalSubTopic)

	ownedChannels := make(map[string]bool, len(e.channel.Channels))
	for channelName := range e.channel.Channels {
		ownedChannels[channelName] = true
	}

	watcher.SetCallback(func(sub *subscription.Subscription, isTombstone bool) {
		kafkaTopic, ok := e.channel.Channels[sub.Topic]
		if !ok {
			return
		}
		if isTombstone {
			if err := e.consumerMgr.RemoveSubscription(sub.CallbackURL, kafkaTopic); err != nil {
				slog.Error("Sync watcher: failed to remove consumer",
					"callback", sub.CallbackURL, "topic", sub.Topic, "error", err)
			}
			return
		}
		if sub.State != subscription.StateActive {
			return
		}
		if !ownedChannels[sub.Topic] {
			return
		}
		if err := e.consumerMgr.AddSubscription(sub.CallbackURL, sub.Secret, kafkaTopic); err != nil {
			slog.Error("Sync watcher: failed to add consumer",
				"callback", sub.CallbackURL, "topic", sub.Topic, "error", err)
		}
	})

	receiver, err := watcher.Watch(ctx)
	if err != nil {
		return fmt.Errorf("failed to start subscription sync watcher for %q: %w", e.channel.Name, err)
	}
	e.syncWatcherReceiver = receiver
	return nil
}

// reconcileSubscriptions replays subscriptions from the Kafka sync topic and
// restores any active subscriptions whose channel names belong to this receiver.
func (e *WebSubReceiver) reconcileSubscriptions(ctx context.Context) error {
	if e.channel.InternalSubTopic == "" {
		return nil
	}

	reconciler := subscription.NewReconciler(e.brokerDriver, e.store, e.opts.RuntimeID, e.channel.InternalSubTopic)

	// Build a set of channel names this receiver owns.
	ownedChannels := make(map[string]bool, len(e.channel.Channels))
	for channelName := range e.channel.Channels {
		ownedChannels[channelName] = true
	}

	// Callback: when a subscription is replayed, start its per-callback consumer
	// if the subscription's topic (channel name) belongs to this receiver.
	reconciler.SetCallback(func(sub *subscription.Subscription, isTombstone bool) {
		if isTombstone {
			return
		}
		if sub.State != subscription.StateActive {
			return
		}
		if !ownedChannels[sub.Topic] {
			return // subscription belongs to a different API
		}
		kafkaTopic, ok := e.channel.Channels[sub.Topic]
		if !ok {
			return
		}
		if err := e.consumerMgr.AddSubscription(sub.CallbackURL, sub.Secret, kafkaTopic); err != nil {
			slog.Error("Failed to restore consumer during reconciliation",
				"callback", sub.CallbackURL,
				"topic", sub.Topic,
				"error", err)
		}
	})

	if err := reconciler.Reconcile(ctx); err != nil {
		return fmt.Errorf("failed to restore subscriptions for %q: %w", e.channel.Name, err)
	}
	return nil
}
