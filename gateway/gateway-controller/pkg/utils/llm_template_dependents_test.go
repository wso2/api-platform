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

package utils

import (
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/eventhub"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

const dependentsTemplate = "acme-llm"

// kindFaultDB is the in-memory test DB with listing by kind that can be made to fail per kind.
type kindFaultDB struct {
	*testMockDB
	listErr map[string]error
	listed  []string
}

func (d *kindFaultDB) GetAllConfigsByKind(kind string) ([]*models.StoredConfig, error) {
	d.listed = append(d.listed, kind)
	if err := d.listErr[kind]; err != nil {
		return nil, err
	}
	return d.testMockDB.GetAllConfigsByKind(kind)
}

func newDependentsService(t *testing.T) (*LLMDeploymentService, *kindFaultDB, *mockLLMEventHub) {
	t.Helper()
	db := &kindFaultDB{testMockDB: newTestMockDB(), listErr: map[string]error{}}
	hub := &mockLLMEventHub{}
	store := storage.NewConfigStore()
	routerConfig := &config.RouterConfig{ListenerPort: 8080}
	apiService := newTestAPIDeploymentServiceWithHub(store, db, nil, nil, routerConfig, hub, testGatewayID)
	return NewLLMDeploymentService(store, db, nil, nil, nil, apiService, routerConfig, nil, nil), db, hub
}

func saveDependentsProvider(t *testing.T, db *kindFaultDB, id, handle, template string) {
	t.Helper()
	provider := api.LLMProviderConfiguration{
		ApiVersion: api.LLMProviderConfigurationApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.LLMProviderConfigurationKindLlmProvider,
		Metadata:   api.Metadata{Name: handle},
		Spec:       api.LLMProviderConfigData{DisplayName: handle, Version: "v1.0", Template: template},
	}
	require.NoError(t, db.SaveConfig(&models.StoredConfig{
		UUID: id, Kind: string(api.LLMProviderConfigurationKindLlmProvider), Handle: handle,
		Configuration: provider, SourceConfiguration: provider,
	}))
}

func saveDependentsProxy(t *testing.T, db *kindFaultDB, id, handle string, spec api.LLMProxyConfigData) {
	t.Helper()
	proxy := api.LLMProxyConfiguration{
		ApiVersion: api.LLMProxyConfigurationApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.LLMProxyConfigurationKindLlmProxy,
		Metadata:   api.Metadata{Name: handle},
		Spec:       spec,
	}
	require.NoError(t, db.SaveConfig(&models.StoredConfig{
		UUID: id, Kind: string(api.LLMProxyConfigurationKindLlmProxy), Handle: handle,
		Configuration: proxy, SourceConfiguration: proxy,
	}))
}

func dependentHandles(cfgs []*models.StoredConfig) []string {
	handles := make([]string, 0, len(cfgs))
	for _, cfg := range cfgs {
		handles = append(handles, cfg.Kind+"/"+cfg.Handle)
	}
	sort.Strings(handles)
	return handles
}

func strRef(s string) *string { return &s }

func TestLLMArtifactsUsingTemplate_EmptyHandle_ListsNothing(t *testing.T) {
	svc, db, _ := newDependentsService(t)
	saveDependentsProvider(t, db, "p-1", "acme-prod", dependentsTemplate)

	dependents, err := svc.LLMArtifactsUsingTemplate("   ")

	require.NoError(t, err)
	assert.Empty(t, dependents)
	assert.Empty(t, db.listed, "a blank handle never reads the store")
}

func TestLLMArtifactsUsingTemplate_ProvidersMatchedOnTheirTemplate(t *testing.T) {
	svc, db, _ := newDependentsService(t)
	saveDependentsProvider(t, db, "p-1", "acme-prod", dependentsTemplate)
	saveDependentsProvider(t, db, "p-2", "acme-spaced", "  "+dependentsTemplate+"  ")
	saveDependentsProvider(t, db, "p-3", "other-prod", "other-llm")
	require.NoError(t, db.SaveConfig(&models.StoredConfig{
		UUID: "p-4", Kind: string(api.LLMProviderConfigurationKindLlmProvider), Handle: "not-hydrated",
		SourceConfiguration: map[string]interface{}{"spec": map[string]interface{}{"template": dependentsTemplate}},
	}))

	dependents, err := svc.LLMArtifactsUsingTemplate(" " + dependentsTemplate + " ")

	require.NoError(t, err)
	assert.Equal(t, []string{"LlmProvider/acme-prod", "LlmProvider/acme-spaced"}, dependentHandles(dependents),
		"providers naming the template match, ignoring surrounding spaces; other templates and unreadable sources do not")
}

func TestLLMArtifactsUsingTemplate_ProxiesFollowTheTransformerRule(t *testing.T) {
	svc, db, _ := newDependentsService(t)
	saveDependentsProvider(t, db, "p-1", "acme-prod", dependentsTemplate)
	saveDependentsProvider(t, db, "p-2", "other-prod", "other-llm")

	// Built from the template through its primary provider, in both provider shapes.
	saveDependentsProxy(t, db, "x-1", "legacy-via-provider", api.LLMProxyConfigData{
		Provider: &api.LLMProxyProvider{Id: "acme-prod"},
	})
	saveDependentsProxy(t, db, "x-2", "canonical-via-primary", api.LLMProxyConfigData{
		Providers: &[]api.LLMProxyProviderEntry{{Id: "other-prod"}, {Id: "acme-prod", IsPrimary: true}},
	})
	// Declares the template as its inbound template.
	saveDependentsProxy(t, db, "x-3", "own-inbound", api.LLMProxyConfigData{
		InboundTemplate: strRef(" " + dependentsTemplate + " "),
		Provider:        &api.LLMProxyProvider{Id: "other-prod"},
	})
	// Not built from it: another inbound template wins over a primary provider that uses it.
	saveDependentsProxy(t, db, "x-4", "other-inbound", api.LLMProxyConfigData{
		InboundTemplate: strRef("other-llm"),
		Provider:        &api.LLMProxyProvider{Id: "acme-prod"},
	})
	// Not built from it: only a secondary provider uses it.
	saveDependentsProxy(t, db, "x-5", "secondary-only", api.LLMProxyConfigData{
		Providers: &[]api.LLMProxyProviderEntry{{Id: "other-prod", IsPrimary: true}, {Id: "acme-prod"}},
	})
	// A blank inbound template counts as none.
	saveDependentsProxy(t, db, "x-6", "blank-inbound", api.LLMProxyConfigData{
		InboundTemplate: strRef("  "),
		Provider:        &api.LLMProxyProvider{Id: "acme-prod"},
	})
	// Unreadable attachments and sources are skipped.
	saveDependentsProxy(t, db, "x-7", "no-primary", api.LLMProxyConfigData{
		Providers: &[]api.LLMProxyProviderEntry{{Id: "acme-prod"}},
	})
	saveDependentsProxy(t, db, "x-8", "no-providers", api.LLMProxyConfigData{})
	require.NoError(t, db.SaveConfig(&models.StoredConfig{
		UUID: "x-9", Kind: string(api.LLMProxyConfigurationKindLlmProxy), Handle: "not-hydrated",
		SourceConfiguration: "raw",
	}))

	dependents, err := svc.LLMArtifactsUsingTemplate(dependentsTemplate)

	require.NoError(t, err)
	assert.Equal(t, []string{
		"LlmProvider/acme-prod",
		"LlmProxy/blank-inbound",
		"LlmProxy/canonical-via-primary",
		"LlmProxy/legacy-via-provider",
		"LlmProxy/own-inbound",
	}, dependentHandles(dependents))
}

func TestLLMArtifactsUsingTemplate_ListingFailuresReturned(t *testing.T) {
	for _, kind := range []string{
		string(api.LLMProviderConfigurationKindLlmProvider),
		string(api.LLMProxyConfigurationKindLlmProxy),
	} {
		t.Run(kind, func(t *testing.T) {
			svc, db, _ := newDependentsService(t)
			saveDependentsProvider(t, db, "p-1", "acme-prod", dependentsTemplate)
			cause := errors.New("database locked")
			db.listErr[kind] = cause

			dependents, err := svc.LLMArtifactsUsingTemplate(dependentsTemplate)

			assert.ErrorIs(t, err, cause)
			assert.Nil(t, dependents, "a partial answer is never returned")
		})
	}
}

func TestReapplyLLMArtifactsUsingTemplate_PublishesOneUpdatePerDependent(t *testing.T) {
	svc, db, hub := newDependentsService(t)
	saveDependentsProvider(t, db, "p-1", "acme-prod", dependentsTemplate)
	saveDependentsProvider(t, db, "p-2", "acme-dev", dependentsTemplate)
	saveDependentsProvider(t, db, "p-3", "other-prod", "other-llm")
	saveDependentsProxy(t, db, "x-1", "via-provider", api.LLMProxyConfigData{
		Provider: &api.LLMProxyProvider{Id: "acme-prod"},
	})

	reapplied, err := svc.ReapplyLLMArtifactsUsingTemplate(dependentsTemplate, "corr-template", nil)

	require.NoError(t, err)
	assert.Equal(t, 3, reapplied)
	require.Len(t, hub.publishedEvents, 3)
	byType := map[eventhub.EventType][]string{}
	eventIDs := map[string]struct{}{}
	for _, published := range hub.publishedEvents {
		assert.Equal(t, testGatewayID, published.gatewayID)
		assert.Equal(t, "UPDATE", published.event.Action)
		assert.NotEqual(t, "corr-template", published.event.EventID,
			"the correlation ID is not reused as the event ID, which the event hub would deduplicate")
		eventIDs[published.event.EventID] = struct{}{}
		byType[published.event.EventType] = append(byType[published.event.EventType], published.event.EntityID)
	}
	assert.Len(t, eventIDs, 3, "each re-apply event has its own ID")
	sort.Strings(byType[eventhub.EventTypeLLMProvider])
	assert.Equal(t, []string{"p-1", "p-2"}, byType[eventhub.EventTypeLLMProvider])
	assert.Equal(t, []string{"x-1"}, byType[eventhub.EventTypeLLMProxy])
}

func TestReapplyLLMArtifactsUsingTemplate_NoDependents_PublishesNothing(t *testing.T) {
	svc, db, hub := newDependentsService(t)
	saveDependentsProvider(t, db, "p-1", "other-prod", "other-llm")

	reapplied, err := svc.ReapplyLLMArtifactsUsingTemplate(dependentsTemplate, "corr-template", nil)

	require.NoError(t, err)
	assert.Zero(t, reapplied)
	assert.Empty(t, hub.publishedEvents)
}

func TestReapplyLLMArtifactsUsingTemplate_ListingFails_PublishesNothing(t *testing.T) {
	svc, db, hub := newDependentsService(t)
	saveDependentsProvider(t, db, "p-1", "acme-prod", dependentsTemplate)
	cause := errors.New("database locked")
	db.listErr[string(api.LLMProxyConfigurationKindLlmProxy)] = cause

	reapplied, err := svc.ReapplyLLMArtifactsUsingTemplate(dependentsTemplate, "corr-template", nil)

	assert.ErrorIs(t, err, cause)
	assert.Zero(t, reapplied)
	assert.Empty(t, hub.publishedEvents, "nothing is re-applied when the dependents are not known in full")
}

func TestDeleteControlPlaneTemplate_InUse_Kept(t *testing.T) {
	svc, db, hub := newDependentsService(t)
	_, _, err := svc.ApplyControlPlaneLLMProviderTemplate(cpTemplate("$.usage.in", ""))
	require.NoError(t, err, "precondition: a template fetched from the control plane")
	saveDependentsProvider(t, db, "p-1", "acme-chat", dependentsTemplate)

	_, err = svc.DeleteControlPlaneLLMProviderTemplate(dependentsTemplate, "corr-delete", nil)

	require.ErrorIs(t, err, ErrLLMTemplateInUse)
	assert.Contains(t, err.Error(), "LlmProvider/acme-chat")
	_, err = db.GetLLMProviderTemplateByHandle(dependentsTemplate)
	assert.NoError(t, err, "a template a provider is built from is kept")
	assert.Empty(t, templateEvents(hub, "DELETE"))
}

func TestDeleteControlPlaneTemplate_DependentsUnknown_Kept(t *testing.T) {
	svc, db, _ := newDependentsService(t)
	_, _, err := svc.ApplyControlPlaneLLMProviderTemplate(cpTemplate("$.usage.in", ""))
	require.NoError(t, err, "precondition: a template fetched from the control plane")
	db.listErr[string(api.LLMProviderConfigurationKindLlmProvider)] = errors.New("database locked")

	_, err = svc.DeleteControlPlaneLLMProviderTemplate(dependentsTemplate, "corr-delete", nil)

	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrLLMTemplateInUse)
	_, err = db.GetLLMProviderTemplateByHandle(dependentsTemplate)
	assert.NoError(t, err, "a template whose dependents cannot be listed is kept")
}

func TestDeleteControlPlaneTemplate_WaitsForAnInFlightDeploy(t *testing.T) {
	svc, db, _ := newDependentsService(t)
	_, _, err := svc.ApplyControlPlaneLLMProviderTemplate(cpTemplate("$.usage.in", ""))
	require.NoError(t, err, "precondition: a template fetched from the control plane")

	svc.templateUseMu.RLock() // a provider deploy is in flight
	done := make(chan error, 1)
	go func() {
		_, err := svc.DeleteControlPlaneLLMProviderTemplate(dependentsTemplate, "corr-delete", nil)
		done <- err
	}()
	select {
	case err := <-done:
		svc.templateUseMu.RUnlock()
		t.Fatalf("the delete finished while a deploy was in flight (err %v)", err)
	case <-time.After(100 * time.Millisecond):
	}
	saveDependentsProvider(t, db, "p-1", "acme-chat", dependentsTemplate) // the deploy saves its provider
	svc.templateUseMu.RUnlock()

	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrLLMTemplateInUse, "the delete sees the provider the deploy saved")
	case <-time.After(5 * time.Second):
		t.Fatal("the delete did not finish once the deploy did")
	}
	_, err = db.GetLLMProviderTemplateByHandle(dependentsTemplate)
	assert.NoError(t, err, "the provider is never left without its template")
}

func TestLLMArtifactsUsingTemplate_TemplateExpressionsMatchedOnTheirRenderedValue(t *testing.T) {
	svc, db, _ := newDependentsService(t)
	saveDependentsProvider(t, db, "p-1", "acme-prod", `{{ default "acme-llm" "" }}`)
	saveDependentsProvider(t, db, "p-2", "acme-trimmed", `{{ " acme-llm " }}`)
	saveDependentsProvider(t, db, "p-3", "other-prod", "other-llm")
	saveDependentsProxy(t, db, "x-1", "inbound-expression", api.LLMProxyConfigData{
		InboundTemplate: strRef(`{{ default "acme-llm" "" }}`),
		Provider:        &api.LLMProxyProvider{Id: "other-prod"},
	})
	saveDependentsProxy(t, db, "x-2", "provider-expression", api.LLMProxyConfigData{
		Provider: &api.LLMProxyProvider{Id: `{{ default "acme-prod" "" }}`},
	})

	dependents, err := svc.LLMArtifactsUsingTemplate(dependentsTemplate)

	require.NoError(t, err)
	assert.Equal(t, []string{
		"LlmProvider/acme-prod",
		"LlmProvider/acme-trimmed",
		"LlmProxy/inbound-expression",
		"LlmProxy/provider-expression",
	}, dependentHandles(dependents))
	stored, err := db.GetConfig("p-1")
	require.NoError(t, err)
	assert.Equal(t, `{{ default "acme-llm" "" }}`, stored.SourceConfiguration.(api.LLMProviderConfiguration).Spec.Template,
		"the stored source keeps its unrendered expression")
}

func TestLLMArtifactsUsingTemplate_UnrenderableReference_DependentsUnknown(t *testing.T) {
	svc, db, _ := newDependentsService(t)
	saveDependentsProvider(t, db, "p-1", "broken", `{{ nosuchfunc }}`)

	_, err := svc.LLMArtifactsUsingTemplate(dependentsTemplate)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "broken")
}

func TestDeleteControlPlaneTemplate_ReferenceCannotBeRendered_Kept(t *testing.T) {
	svc, db, hub := newDependentsService(t)
	_, _, err := svc.ApplyControlPlaneLLMProviderTemplate(cpTemplate("$.usage.in", ""))
	require.NoError(t, err, "precondition: a template fetched from the control plane")
	saveDependentsProvider(t, db, "p-1", "broken", `{{ nosuchfunc }}`)

	_, err = svc.DeleteControlPlaneLLMProviderTemplate(dependentsTemplate, "corr-delete", nil)

	require.Error(t, err)
	_, err = db.GetLLMProviderTemplateByHandle(dependentsTemplate)
	assert.NoError(t, err, "a template is kept while the gateway cannot tell whether a provider uses it")
	assert.Empty(t, templateEvents(hub, "DELETE"))
}

// rejectingHub is the test event hub refusing the events for some entities.
type rejectingHub struct {
	*mockLLMEventHub
	reject map[string]error // entity ID -> error
}

func (h *rejectingHub) PublishEvent(gatewayID string, event eventhub.Event) error {
	if err := h.reject[event.EntityID]; err != nil {
		return err
	}
	return h.mockLLMEventHub.PublishEvent(gatewayID, event)
}

func TestReapplyLLMArtifactsUsingTemplate_UnresolvedReference_KnownMatchesStillReapplied(t *testing.T) {
	svc, db, hub := newDependentsService(t)
	saveDependentsProvider(t, db, "p-1", "acme-prod", dependentsTemplate)
	saveDependentsProvider(t, db, "p-2", "broken", `{{ nosuchfunc }}`)
	saveDependentsProxy(t, db, "x-1", "via-acme", api.LLMProxyConfigData{Provider: &api.LLMProxyProvider{Id: "acme-prod"}})
	saveDependentsProxy(t, db, "x-2", "via-broken", api.LLMProxyConfigData{Provider: &api.LLMProxyProvider{Id: "broken"}})
	saveDependentsProxy(t, db, "x-3", "broken-inbound", api.LLMProxyConfigData{
		InboundTemplate: strRef(`{{ nosuchfunc }}`),
		Provider:        &api.LLMProxyProvider{Id: "acme-prod"},
	})

	reapplied, err := svc.ReapplyLLMArtifactsUsingTemplate(dependentsTemplate, "corr-template", nil)

	require.Error(t, err, "the template stays pending while some artifacts cannot be resolved")
	for _, name := range []string{"'broken'", "'via-broken'", "'broken-inbound'"} {
		assert.Contains(t, err.Error(), name)
	}
	assert.Equal(t, 2, reapplied)
	published := map[string]struct{}{}
	for _, e := range hub.publishedEvents {
		published[e.event.EntityID] = struct{}{}
	}
	assert.Equal(t, map[string]struct{}{"p-1": {}, "x-1": {}}, published, "the artifacts known to use the template are re-applied")

	_, err = svc.LLMArtifactsUsingTemplate(dependentsTemplate)
	assert.Error(t, err, "a delete still sees the dependents as unknown")
}

func TestReapplyLLMArtifactsUsingTemplate_PublishFails_CountsOnlyAcceptedAndFails(t *testing.T) {
	db := &kindFaultDB{testMockDB: newTestMockDB(), listErr: map[string]error{}}
	cause := errors.New("event hub unavailable")
	hub := &rejectingHub{mockLLMEventHub: &mockLLMEventHub{}, reject: map[string]error{"p-2": cause}}
	store := storage.NewConfigStore()
	routerConfig := &config.RouterConfig{ListenerPort: 8080}
	apiService := newTestAPIDeploymentServiceWithHub(store, db, nil, nil, routerConfig, hub, testGatewayID)
	svc := NewLLMDeploymentService(store, db, nil, nil, nil, apiService, routerConfig, nil, nil)
	saveDependentsProvider(t, db, "p-1", "acme-prod", dependentsTemplate)
	saveDependentsProvider(t, db, "p-2", "acme-dev", dependentsTemplate)
	saveDependentsProvider(t, db, "p-3", "acme-test", dependentsTemplate)

	reapplied, err := svc.ReapplyLLMArtifactsUsingTemplate(dependentsTemplate, "corr-template", nil)

	require.ErrorIs(t, err, cause, "a refused publish leaves the template pending")
	assert.Contains(t, err.Error(), "acme-dev")
	assert.Equal(t, 2, reapplied, "only the events the hub took are counted")
	assert.Len(t, hub.publishedEvents, 2, "the other artifacts are still re-applied")
}
