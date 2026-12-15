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

package controlplane

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/eventhub"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

func tmplEvtTemplateEvent(t *testing.T, eventType, handle string) map[string]any {
	return agentEvtEvent(t, eventType, map[string]any{"templateHandle": handle}, "corr-"+eventType+"-"+handle)
}

// publishedLLMEvents returns the replica-sync events of one type and action, in the order they were published.
func publishedLLMEvents(hub *mockControlPlaneEventHub, eventType eventhub.EventType, action string) []eventhub.Event {
	var events []eventhub.Event
	for _, e := range hub.publishedEvents {
		if e.event.EventType == eventType && e.event.Action == action {
			events = append(events, e.event)
		}
	}
	return events
}

func entityIDs(events []eventhub.Event) []string {
	ids := make([]string, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.EntityID)
	}
	return ids
}

// deployTemplateProvider has the gateway take the acme-llm template from a created event, then deploys the fixture
// provider, which uses it, through the control-plane deploy event.
func deployTemplateProvider(t *testing.T, h *agentEventsHarness, cp *templateControlPlane) {
	t.Helper()
	cp.providerYAML = tmplEvtProviderYAML(tmplEvtHandle)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))
	ack := deployAndAck(t, h, "dep-1", time.Now().Truncate(time.Millisecond))
	require.Equal(t, "success", ack.Status, "precondition: the provider deploys (error code %q)", ack.ErrorCode)
}

func serveTemplate(cp *templateControlPlane, handle, yaml string) {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.templates[handle] = yaml
}

func TestTemplateCreatedEvent_FetchesAndHoldsTemplate(t *testing.T) {
	h, cp, pusher := newTemplateEventsHarness(t)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))

	raw, err := json.Marshal(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))
	require.NoError(t, err)
	h.client.handleMessage(websocket.TextMessage, raw)

	assert.Equal(t, []string{tmplEvtHandle}, cp.templateFetches())
	stored, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	require.NoError(t, err, "the WebSocket event reaches the handler, and the gateway holds the template before any provider uses it")
	assert.True(t, stored.IsFromControlPlane())
	assert.Len(t, tmplEvtTemplateCreateEvents(h.hub), 1)
	assert.Zero(t, pusher.count(), "a template fetched from the control plane is never pushed back to it")
}

func TestTemplateUpdatedEvent_ReappliesProvidersBuiltFromIt(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	deployTemplateProvider(t, h, cp)
	providerUpdatesBefore := len(publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"))

	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAMLWith(tmplEvtHandle, "$.usage.input_tokens"))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))

	stored, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	require.NoError(t, err)
	assert.Equal(t, "$.usage.input_tokens", stored.Configuration.Spec.PromptTokens.Identifier, "the edit reached the gateway")
	assert.Len(t, tmplEvtTemplateEvents(h.hub, "UPDATE"), 1)

	providerUpdates := publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE")[providerUpdatesBefore:]
	require.Len(t, providerUpdates, 1, "the provider built from the template is re-applied")
	assert.Equal(t, tmplEvtProviderID, providerUpdates[0].EntityID)
	assert.NotEqual(t, "corr-llmprovidertemplate.updated-"+tmplEvtHandle, providerUpdates[0].EventID,
		"the re-apply gets its own event ID, which the event hub would otherwise deduplicate")
}

func TestTemplateUpdatedEvent_UnchangedTemplate_NothingReapplied(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	deployTemplateProvider(t, h, cp)
	providerUpdatesBefore := len(publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"))

	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))

	assert.Len(t, cp.templateFetches(), 2, "the event still fetches the template")
	assert.Empty(t, tmplEvtTemplateEvents(h.hub, "UPDATE"), "an unchanged template is not rewritten")
	assert.Len(t, publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"), providerUpdatesBefore,
		"no provider is re-applied when the template did not change")
}

func TestTemplateUpdatedEvent_ProvidersOfOtherTemplatesUntouched(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	deployTemplateProvider(t, h, cp)
	serveTemplate(cp, "other-llm", tmplEvtTemplateYAML("other-llm"))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", "other-llm"))
	providerUpdatesBefore := len(publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"))

	serveTemplate(cp, "other-llm", tmplEvtTemplateYAMLWith("other-llm", "$.other.tokens"))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", "other-llm"))

	assert.Len(t, tmplEvtTemplateEvents(h.hub, "UPDATE"), 1, "precondition: other-llm changed")
	assert.Len(t, publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"), providerUpdatesBefore,
		"a provider built from acme-llm is not re-applied when other-llm changes")
}

func TestTemplateUpdatedEvent_ReappliesProxiesBuiltFromIt(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	deployTemplateProvider(t, h, cp)
	// The proxies are stored as the gateway stores them; which proxies are re-applied depends only on their source
	// configuration, so they are not run through a full deploy (which needs the policy definitions loaded).
	deployProxy := func(id, name, inboundTemplate string) {
		t.Helper()
		proxy := api.LLMProxyConfiguration{
			ApiVersion: api.LLMProxyConfigurationApiVersionGatewayApiPlatformWso2Comv1,
			Kind:       api.LLMProxyConfigurationKindLlmProxy,
			Metadata:   api.Metadata{Name: name},
			Spec: api.LLMProxyConfigData{
				DisplayName: name,
				Version:     "v1.0",
				Provider:    &api.LLMProxyProvider{Id: "acme-prod"},
			},
		}
		if inboundTemplate != "" {
			proxy.Spec.InboundTemplate = &inboundTemplate
		}
		now := time.Now()
		require.NoError(t, h.db.SaveConfig(&models.StoredConfig{
			UUID: id, Kind: string(api.LLMProxyConfigurationKindLlmProxy), Handle: name, DisplayName: name,
			Version: "v1.0", Configuration: proxy, SourceConfiguration: proxy, DesiredState: models.StateDeployed,
			Origin: models.OriginControlPlane, CreatedAt: now, UpdatedAt: now,
		}), "precondition: proxy %s is stored", name)
	}
	serveTemplate(cp, "other-llm", tmplEvtTemplateYAML("other-llm"))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", "other-llm"))
	deployProxy("aaaaaaaa-0000-0000-0000-000000000001", "via-provider", "")
	deployProxy("aaaaaaaa-0000-0000-0000-000000000002", "own-inbound", "other-llm")
	proxyUpdatesBefore := len(publishedLLMEvents(h.hub, eventhub.EventTypeLLMProxy, "UPDATE"))

	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAMLWith(tmplEvtHandle, "$.usage.input_tokens"))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))

	proxyUpdates := publishedLLMEvents(h.hub, eventhub.EventTypeLLMProxy, "UPDATE")[proxyUpdatesBefore:]
	assert.Equal(t, []string{"aaaaaaaa-0000-0000-0000-000000000001"}, entityIDs(proxyUpdates),
		"a proxy using its provider's template is re-applied; one with its own inbound template is not")
}

func TestTemplateChangedEvent_TemplateFromAnotherOrigin_NotFetched(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	_, err := h.client.llmDeploymentService.CreateLLMProviderTemplate(utils.LLMTemplateParams{
		Spec: []byte(tmplEvtTemplateYAML(tmplEvtHandle)), ContentType: "application/yaml",
		CorrelationID: "corr-hand-applied", Logger: h.client.logger,
	})
	require.NoError(t, err, "precondition: a template applied through the management API")
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAMLWith(tmplEvtHandle, "$.from.control.plane"))

	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))

	assert.Empty(t, cp.templateFetches(), "a gateway-managed template is never replaced from the control plane")
	held, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	require.NoError(t, err)
	assert.Equal(t, "$.meta.tokens.in", held.Configuration.Spec.PromptTokens.Identifier)
}

func TestTemplateEvent_WithoutHandle_Ignored(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)

	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", "  "))
	h.client.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", ""))

	assert.Empty(t, cp.templateFetches())
	assert.Empty(t, h.hub.publishedEvents)
}

func TestTemplateDeletedEvent_UnusedControlPlaneTemplate_Removed(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))

	h.client.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", tmplEvtHandle))

	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.True(t, storage.IsNotFoundError(err), "the gateway drops a control-plane template nothing uses (got %v)", err)
	assert.Len(t, tmplEvtTemplateEvents(h.hub, "DELETE"), 1)
}

func TestTemplateDeletedEvent_TemplateInUse_Kept(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	deployTemplateProvider(t, h, cp)

	h.client.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", tmplEvtHandle))

	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.NoError(t, err, "removing a template a provider is built from would break the provider")
	assert.Empty(t, tmplEvtTemplateEvents(h.hub, "DELETE"))
}

func TestTemplateDeletedEvent_TemplateFromAnotherOrigin_Kept(t *testing.T) {
	h, _, _ := newTemplateEventsHarness(t)
	_, err := h.client.llmDeploymentService.CreateLLMProviderTemplate(utils.LLMTemplateParams{
		Spec: []byte(tmplEvtTemplateYAML(tmplEvtHandle)), ContentType: "application/yaml",
		CorrelationID: "corr-hand-applied", Logger: h.client.logger,
	})
	require.NoError(t, err)

	h.client.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", tmplEvtHandle))

	_, err = h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.NoError(t, err, "the control plane never deletes a template it did not provide")
}

func TestTemplateDeletedEvent_TemplateNotHeld_NoOp(t *testing.T) {
	h, _, _ := newTemplateEventsHarness(t)

	h.client.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", tmplEvtHandle))

	assert.Empty(t, h.hub.publishedEvents)
}

func TestProviderDeploy_DoesNotFetchTemplate(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	cp.providerYAML = tmplEvtProviderYAML(tmplEvtHandle)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))

	ack := deployAndAck(t, h, tmplEvtDeploymentID, time.Now().Truncate(time.Millisecond))

	assert.Equal(t, "failed", ack.Status, "a provider whose template the gateway does not hold fails to deploy")
	assert.Empty(t, cp.templateFetches(), "templates arrive through template events and full sync, not provider deploys")
	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.True(t, storage.IsNotFoundError(err), "nothing is saved (got %v)", err)
}

func TestProviderRedeploy_HeldTemplate_NotFetchedAgain(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	deployTemplateProvider(t, h, cp)

	ack := deployAndAck(t, h, "dep-2", time.Now().Add(time.Second).Truncate(time.Millisecond))

	assert.Equal(t, "success", ack.Status, "error code %q", ack.ErrorCode)
	assert.Equal(t, []string{tmplEvtHandle}, cp.templateFetches(), "only the template event fetched the template")
}

func TestTemplateCreatedEvent_ControlPlaneHasNoTemplate_NothingSaved(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)

	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))

	assert.Equal(t, []string{tmplEvtHandle}, cp.templateFetches())
	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.True(t, storage.IsNotFoundError(err), "nothing is saved for a template the control plane lacks (got %v)", err)
}

func TestTemplateEvent_ControlPlaneServesWrongTemplate_Rejected(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML("some-other-template"))

	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))

	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.True(t, storage.IsNotFoundError(err), "a template whose name differs from the requested handle is not saved")
	_, err = h.db.GetLLMProviderTemplateByHandle("some-other-template")
	assert.True(t, storage.IsNotFoundError(err), "nor under its own name")
}

func TestTemplateEvent_UnsafeHandle_NotFetched(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)

	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", "../secrets"))

	assert.Empty(t, cp.templateFetches(), "a handle that is not a single safe path segment is never requested")
}

func TestTemplateUpdatedEvent_ControlPlaneDropsTemplate_KeepsHeldCopy(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	deployTemplateProvider(t, h, cp)
	cp.mu.Lock()
	delete(cp.templates, tmplEvtHandle)
	cp.mu.Unlock()

	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))

	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.NoError(t, err, "a refresh that finds nothing keeps the copy the gateway holds")
}

func TestTemplateEvent_TemplateSecretRefsSyncedBeforeApply(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	syncer := newMockSecretSyncer()
	h.client.secretSyncer = syncer
	serveTemplate(cp, tmplEvtHandle, `apiVersion: gateway.api-platform.wso2.com/v1
kind: LlmProviderTemplate
metadata:
  name: `+tmplEvtHandle+`
spec:
  displayName: '{{ secret "acme-display-name" }}'
  promptTokens:
    location: payload
    identifier: $.meta.tokens.in
`)
	cp.mu.Lock()
	cp.secrets["acme-display-name"] = "Acme Inference"
	cp.mu.Unlock()

	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))

	assert.Equal(t, "Acme Inference", syncer.upserted["acme-display-name"],
		"a secret the fetched template references is synced before the template is rendered")
	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.NoError(t, err)
}

func TestTemplateEvent_TemplateFetchFails_NoSecretSync(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	syncer := newMockSecretSyncer()
	h.client.secretSyncer = syncer
	cp.mu.Lock()
	cp.secrets["acme-display-name"] = "Acme Inference"
	cp.mu.Unlock()

	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))

	assert.Empty(t, syncer.upserted, "a failed fetch syncs nothing")
}

func TestTemplateEvent_UnparseableEvent_Ignored(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))

	h.client.handleLLMProviderTemplateChangedEvent(map[string]any{
		"type": "llmprovidertemplate.created", "payload": map[string]any{"templateHandle": 42},
	})
	h.client.handleLLMProviderTemplateChangedEvent(map[string]any{
		"type": "llmprovidertemplate.created", "payload": map[string]any{"templateHandle": make(chan int)},
	})

	assert.Empty(t, cp.templateFetches(), "an event that does not parse names no template to fetch")
}

func TestTemplateUpdatedEvent_DependentsUnknown_TemplateStillApplied(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	deployTemplateProvider(t, h, cp)
	withTemplateStorageFault(h, &templateStorageFault{listErr: errors.New("database locked")})
	updatesBefore := len(publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"))

	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAMLWith(tmplEvtHandle, "$.usage.input_tokens"))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))

	stored, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	require.NoError(t, err)
	assert.Equal(t, "$.usage.input_tokens", stored.Configuration.Spec.PromptTokens.Identifier,
		"the changed template is saved even when its dependents cannot be listed")
	assert.Len(t, publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"), updatesBefore,
		"no provider is re-applied when the gateway cannot tell which ones use the template")
}

func TestTemplateUpdatedEvent_DependentsUnknown_RetriedOnNextDelivery(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	deployTemplateProvider(t, h, cp)
	fault := &templateStorageFault{listErr: errors.New("database locked")}
	withTemplateStorageFault(h, fault)
	updatesBefore := len(publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"))
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAMLWith(tmplEvtHandle, "$.usage.input_tokens"))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))
	require.Len(t, publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"), updatesBefore,
		"precondition: the dependents could not be listed, so nothing was re-applied")

	fault.listErr = nil
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))

	assert.Len(t, publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"), updatesBefore+1,
		"the next delivery of the unchanged template re-applies the provider the failed attempt missed")

	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))

	assert.Len(t, publishedLLMEvents(h.hub, eventhub.EventTypeLLMProvider, "UPDATE"), updatesBefore+1,
		"once the re-apply succeeds, an unchanged template re-applies nothing")
}

func TestTemplateDeletedEvent_LookupFails_Kept(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))
	withTemplateStorageFault(h, &templateStorageFault{getErr: errors.New("database locked")})

	h.client.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", tmplEvtHandle))

	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.NoError(t, err, "a template the gateway cannot look up is not deleted")
}

func TestTemplateDeletedEvent_DependentsUnknown_Kept(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))
	withTemplateStorageFault(h, &templateStorageFault{listErr: errors.New("database locked")})

	h.client.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", tmplEvtHandle))

	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.NoError(t, err, "a template that may still be in use is kept")
}

func TestTemplateDeletedEvent_DeleteFails_Kept(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))
	withTemplateStorageFault(h, &templateStorageFault{deleteErr: errors.New("database locked")})

	assert.NotPanics(t, func() {
		h.client.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", tmplEvtHandle))
	})

	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.NoError(t, err)
	assert.Empty(t, publishedLLMEvents(h.hub, eventhub.EventTypeLLMTemplate, "DELETE"), "a failed delete announces nothing")
}

func TestTemplateDeletedEvent_RemovedConcurrently_NoOp(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))
	// The handler's own lookup finds the template; the delete's lookup no longer does.
	withTemplateStorageFault(h, &templateStorageFault{getNotFoundAfter: 1})

	h.client.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", tmplEvtHandle))

	assert.Empty(t, publishedLLMEvents(h.hub, eventhub.EventTypeLLMTemplate, "DELETE"),
		"a template removed between the lookup and the delete is treated as already gone")
}

func TestTemplateDeletedEvent_WithoutServices_DoesNothing(t *testing.T) {
	c := &Client{logger: newAgentEventsHarness(t).client.logger}
	assert.NotPanics(t, func() {
		c.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", tmplEvtHandle))
		c.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))
	})
}

func TestReconnectPush_SkipsTemplatesFetchedFromControlPlane(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))
	fetched, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	require.NoError(t, err, "precondition: the gateway holds the template the control plane sent")
	gatewayMade, err := h.client.llmDeploymentService.CreateLLMProviderTemplate(utils.LLMTemplateParams{
		Spec: []byte(tmplEvtTemplateYAML("gateway-made")), ContentType: "application/yaml",
		CorrelationID: "corr-hand-applied", Logger: h.client.logger,
	})
	require.NoError(t, err, "precondition: a template applied through the management API")

	var (
		mu     sync.Mutex
		pushed []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dpids := decodePushedArtifactDPIDs(t, r)
		mu.Lock()
		pushed = append(pushed, dpids...)
		mu.Unlock()
		writeImportArtifactsResponse(w, dpids)
	}))
	defer server.Close()
	h.client.apiUtilsService.SetBaseURL(server.URL)

	h.client.pushGatewayArtifacts()

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{gatewayMade.UUID}, pushed,
		"the reconnect push sends the gateway's own template and never the one fetched from the control plane (%s)", fetched.UUID)
}

func TestTemplateDeletedEvent_WaitsForAnInFlightRefresh(t *testing.T) {
	h, cp, _ := newTemplateEventsHarness(t)
	serveTemplate(cp, tmplEvtHandle, tmplEvtTemplateYAML(tmplEvtHandle))
	h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.created", tmplEvtHandle))
	_, err := h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	require.NoError(t, err, "precondition: the gateway holds the control-plane template")

	fetching, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(fetching)
		<-release
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(tmplEvtZip(t, "llm-provider-template-"+tmplEvtHandle+".yaml",
			tmplEvtTemplateYAMLWith(tmplEvtHandle, "$.usage.input_tokens")))
	}))
	defer server.Close()
	h.client.apiUtilsService = utils.NewAPIUtilsService(utils.PlatformAPIConfig{
		BaseURL: server.URL + "/api/internal/v1",
		Token:   agentEvtToken,
	}, testHTTPClient(false), h.client.logger)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		h.client.handleLLMProviderTemplateChangedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.updated", tmplEvtHandle))
	}()
	<-fetching // the refresh has fetched the template the control plane is about to delete
	deleted := make(chan struct{})
	go func() {
		defer wg.Done()
		h.client.handleLLMProviderTemplateDeletedEvent(tmplEvtTemplateEvent(t, "llmprovidertemplate.deleted", tmplEvtHandle))
		close(deleted)
	}()
	select {
	case <-deleted:
		close(release)
		wg.Wait()
		t.Fatal("the delete ran while a refresh of the same template was in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	wg.Wait()

	_, err = h.db.GetLLMProviderTemplateByHandle(tmplEvtHandle)
	assert.True(t, storage.IsNotFoundError(err), "the refresh finishes first and the delete is final (got %v)", err)
}
