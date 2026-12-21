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

package eventlistener

import (
	"context"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/lazyresourcexds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/policyxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/xds"
)

// WebhookSecretEventHandler is the extension point through which an external
// event-gateway-controller binary supplies webhook-secret (HMAC) event
// processing. Core never implements this interface itself.
type WebhookSecretEventHandler interface {
	HandleEvent(event eventhub.Event)
}

// APIKeyXDSManager defines API key xDS operations used by the listener.
type APIKeyXDSManager interface {
	StoreAPIKey(apiId, apiName, apiVersion string, apiKey *models.APIKey, correlationID string) error
	RevokeAPIKey(apiId, apiName, apiVersion, apiKeyName, correlationID string) error
	RemoveAPIKeysByAPI(apiId, apiName, apiVersion, correlationID string) error
}

// SubscriptionSnapshotUpdater defines the subscription xDS refresh surface used by the listener.
type SubscriptionSnapshotUpdater interface {
	UpdateSnapshot(ctx context.Context) error
}

// EventListener listens for events from EventHub and processes them
// to keep the local replica synchronized with other replicas.
type EventListener struct {
	eventHub              eventhub.EventHub
	store                 *storage.ConfigStore
	db                    storage.Storage
	snapshotManager       *xds.SnapshotManager
	subscriptionManager   SubscriptionSnapshotUpdater
	apiKeyXDSManager      APIKeyXDSManager
	lazyResourceManager   *lazyresourcexds.LazyResourceStateManager
	clientAuthorities     ClientAuthorityPublisher
	budgets               BudgetPublisher
	certificates          certificateSnapshot
	policyManager         *policyxds.PolicyManager
	routerConfig          *config.RouterConfig
	logger                *slog.Logger
	systemConfig          *config.Config
	policyDefinitions     map[string]models.PolicyDefinition
	policyValidator       *config.PolicyValidator
	secretResolver        funcs.SecretResolver
	policyVersionResolver utils.PolicyVersionResolver
	webhookSecretHandler  WebhookSecretEventHandler
	retries               *renderRetries
	rotations             chan secretChange
	budgetResender        BudgetResender
	modelServing          ModelServingTracker

	eventCh <-chan eventhub.Event
	ctx     context.Context
	cancel  context.CancelFunc
}

// NewEventListener creates a new EventListener
func NewEventListener(
	eventHub eventhub.EventHub,
	store *storage.ConfigStore,
	db storage.Storage,
	snapshotManager *xds.SnapshotManager,
	subscriptionManager SubscriptionSnapshotUpdater,
	apiKeyXDSManager APIKeyXDSManager,
	lazyResourceManager *lazyresourcexds.LazyResourceStateManager,
	clientAuthorities ClientAuthorityPublisher,
	budgets BudgetPublisher,
	policyManager *policyxds.PolicyManager,
	routerConfig *config.RouterConfig,
	logger *slog.Logger,
	systemConfig *config.Config,
	policyDefinitions map[string]models.PolicyDefinition,
	secretResolver funcs.SecretResolver,
	policyVersionResolver utils.PolicyVersionResolver,
) *EventListener {
	if eventHub == nil {
		panic("event listener requires non-nil EventHub")
	}
	if db == nil {
		panic("event listener requires non-nil storage")
	}
	if systemConfig == nil {
		panic("event listener requires non-nil system config")
	}
	if logger == nil {
		panic("event listener requires non-nil logger")
	}
	if clientAuthorities == nil {
		panic("event listener requires a non-nil client authority publisher")
	}
	if budgets == nil {
		panic("event listener requires a non-nil budget publisher")
	}
	gatewayID := strings.TrimSpace(systemConfig.Controller.Server.GatewayID)
	if gatewayID == "" {
		panic("event listener requires non-empty gateway ID")
	}

	var certificates certificateSnapshot
	if snapshotManager != nil {
		certificates = snapshotManagerCertificates{snapshotManager: snapshotManager}
	}

	ctx, cancel := context.WithCancel(context.Background())
	return &EventListener{
		eventHub:              eventHub,
		store:                 store,
		db:                    db,
		snapshotManager:       snapshotManager,
		subscriptionManager:   subscriptionManager,
		apiKeyXDSManager:      apiKeyXDSManager,
		lazyResourceManager:   lazyResourceManager,
		clientAuthorities:     clientAuthorities,
		budgets:               budgets,
		certificates:          certificates,
		policyManager:         policyManager,
		routerConfig:          routerConfig,
		logger:                logger,
		systemConfig:          systemConfig,
		policyDefinitions:     policyDefinitions,
		policyValidator:       config.NewPolicyValidator(policyDefinitions, nil),
		secretResolver:        secretResolver,
		policyVersionResolver: policyVersionResolver,
		retries:               newRenderRetries(),
		ctx:                   ctx,
		cancel:                cancel,
	}
}

// SetWebhookSecretHandler registers the event-gateway webhook-secret event
// handler. Passing nil (the default) means webhook-secret events are ignored.
func (l *EventListener) SetWebhookSecretHandler(h WebhookSecretEventHandler) {
	l.webhookSecretHandler = h
}

// BudgetResender sends a budget's usage totals to the control plane again.
type BudgetResender interface {
	Resend(budget string)
}

// SetBudgetResender makes budgets made on any replica have this replica send the usage
// totals it holds for them again. Call before Start; nil (the default) sends nothing.
func (l *EventListener) SetBudgetResender(r BudgetResender) {
	l.budgetResender = r
}

// ModelServingTracker learns that a model endpoint is not deployed here, so the Models naming it are not served.
type ModelServingTracker interface {
	EndpointUnavailable(endpoint string, modelHandles []string)
}

// SetModelServingTracker has an endpoint undeployed or deleted on any replica reported as unavailable to the Models
// that name it. Call before Start; nil (the default) reports nothing.
func (l *EventListener) SetModelServingTracker(t ModelServingTracker) {
	l.modelServing = t
}

// Start begins listening for events
func (l *EventListener) Start() error {
	gatewayID := strings.TrimSpace(l.systemConfig.Controller.Server.GatewayID)

	ch, err := l.eventHub.Subscribe(gatewayID)
	if err != nil {
		return err
	}
	l.eventCh = ch

	if l.store != nil {
		l.store.RebuildSecretUsers()
		l.rotations = make(chan secretChange)
		go l.watchSecrets(time.Minute, l.reconcileLocalSecrets)
		if interval := l.systemConfig.Controller.Vault.PollInterval; interval > 0 {
			go l.watchSecrets(interval, l.pollExternalSecrets)
		}
	}
	if l.snapshotManager != nil {
		go l.snapshotManager.RetrySecretFailures(l.ctx)
	}
	// Start processing goroutine
	go l.processEvents()

	l.logger.Info("Event listener started", slog.String("gateway_id", gatewayID))
	return nil
}

// Stop gracefully stops the event listener
func (l *EventListener) Stop() {
	l.cancel()
	if l.eventHub != nil && l.eventCh != nil && l.systemConfig != nil {
		gatewayID := strings.TrimSpace(l.systemConfig.Controller.Server.GatewayID)
		if gatewayID != "" {
			if err := l.eventHub.Unsubscribe(gatewayID, l.eventCh); err != nil {
				l.logger.Warn("Failed to unsubscribe event listener",
					slog.String("gateway_id", gatewayID),
					slog.Any("error", err))
			}
		}
	}
	l.logger.Info("Event listener stopped")
}

// processEvents handles incoming events from the EventHub subscription
func (l *EventListener) processEvents() {
	// Replays share this loop with hub events, so the two never interleave. A
	// replay is queued only once its secret store answers again (see
	// fireRetry), so an outage keeps its reads off this loop.
	var replays <-chan eventhub.Event
	if l.retries != nil {
		replays = l.retries.ch
	}
	for {
		select {
		case <-l.ctx.Done():
			return
		case event, ok := <-l.eventCh:
			if !ok {
				l.logger.Info("Event channel closed, stopping event processing")
				return
			}
			l.processEventSafely(event)
		case change := <-l.rotations:
			l.refreshSecret(change)
		case event := <-replays:
			l.processEventSafely(event)
		}
	}
}

// processEventSafely processes a single event and recovers from panics so
// the listener loop can continue processing subsequent events.
func (l *EventListener) processEventSafely(event eventhub.Event) {
	defer func() {
		if p := recover(); p != nil {
			l.logger.Error("Recovered from panic while processing event",
				slog.String("event_type", string(event.EventType)),
				slog.String("action", event.Action),
				slog.String("entity_id", event.EntityID),
				slog.String("event_id", event.EventID),
				slog.Any("panic", p),
				slog.String("stack_trace", string(debug.Stack())))
		}
	}()

	l.handleEvent(event)
}

// handleEvent dispatches events to the appropriate handler by event type
func (l *EventListener) handleEvent(event eventhub.Event) {
	l.logger.Info("Processing replica sync event",
		slog.String("event_type", string(event.EventType)),
		slog.String("action", event.Action),
		slog.String("entity_id", event.EntityID),
		slog.String("event_id", event.EventID))

	switch event.EventType {
	case eventhub.EventTypeAPI:
		l.processAPIEvent(event)
	case eventhub.EventTypeAPIKey:
		l.processAPIKeyEvent(event)
	case eventhub.EventTypeCertificate:
		l.processCertificateEvent(event)
	case eventhub.EventTypeSubscription:
		l.processSubscriptionEvent(event)
	case eventhub.EventTypeSubscriptionPlan:
		l.processSubscriptionPlanEvent(event)
	case eventhub.EventTypeApplication:
		l.processApplicationEvent(event)
	case eventhub.EventTypeLLMProvider:
		l.processLLMProviderEvent(event)
	case eventhub.EventTypeLLMProxy:
		l.processLLMProxyEvent(event)
	case eventhub.EventTypeLLMTemplate:
		l.processLLMTemplateEvent(event)
	case eventhub.EventTypeMCPProxy:
		l.processMCPProxyEvent(event)
	case eventhub.EventTypeAgent:
		l.processAgentEvent(event)
	case eventhub.EventTypeBudget:
		l.processBudgetEvent(event)
	case eventhub.EventTypeModel:
		l.processModelEvent(event)
	case eventhub.EventTypeModelEndpoint:
		l.processModelEndpointEvent(event)
	case eventhub.EventTypeSecret:
		if event.Action == "UPDATE" && l.store != nil {
			l.refreshSecret(secretChange{key: event.EntityID})
		}
	case eventhub.EventTypeWebhookSecret:
		if l.webhookSecretHandler != nil {
			l.webhookSecretHandler.HandleEvent(event)
		}
	default:
		l.logger.Warn("Unknown event type received",
			slog.String("event_type", string(event.EventType)),
			slog.String("entity_id", event.EntityID))
	}
}
