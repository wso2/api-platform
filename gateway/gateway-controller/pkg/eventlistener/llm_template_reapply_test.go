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

package eventlistener

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/eventhub"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/lazyresourcexds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/policyxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

// A changed template reaches a deployed provider through a plain provider UPDATE event: the listener rebuilds the
// provider's derived configuration from its stored source with the template the database now holds. This is what
// the gateway relies on when it re-applies the providers built from a template the control plane changed.
func TestHandleEvent_LLMProviderUpdate_PicksUpChangedTemplate(t *testing.T) {
	store := storage.NewConfigStore()
	db := setupSQLiteDBForEventListenerTests(t)

	template := testLLMProviderTemplate("tmpl-reapply", "acme-llm")
	template.Configuration.Spec.PromptTokens = &api.ExtractionIdentifier{
		Location: api.Payload, Identifier: "$.before.prompt_tokens",
	}
	require.NoError(t, store.AddTemplate(template))
	require.NoError(t, db.SaveLLMProviderTemplate(template))

	policies := &[]api.LLMPolicy{{
		Name:    "rate-limit",
		Version: "v1",
		Paths: []api.LLMPolicyPath{{
			Path:    "chat/completions",
			Methods: []api.LLMPolicyPathMethods{api.LLMPolicyPathMethodsPOST},
		}},
	}}
	cfg := testLLMProviderStoredConfig("llm-provider-reapply-id", "provider-reapply", "acme-llm", policies)
	require.NoError(t, db.SaveConfig(cfg))

	lazyStore := storage.NewLazyResourceStore(newTestLogger())
	lazySnapshot := lazyresourcexds.NewLazyResourceSnapshotManager(lazyStore, newTestLogger())
	lazyManager := lazyresourcexds.NewLazyResourceStateManager(lazyStore, lazySnapshot, newTestLogger())
	snapshotMgr := policyxds.NewSnapshotManager(newTestLogger())
	listener := &EventListener{
		store:               store,
		db:                  db,
		lazyResourceManager: lazyManager,
		policyManager:       policyxds.NewPolicyManager(snapshotMgr, newTestLogger()),
		routerConfig: &config.RouterConfig{
			GatewayHost: "gateway.example.com",
			VHosts:      config.VHostsConfig{Main: config.VHostEntry{Default: "api.example.com"}},
		},
		systemConfig:      &config.Config{},
		policyDefinitions: map[string]models.PolicyDefinition{"rate-limit-v1.0.0": {Name: "rate-limit", Version: "v1.0.0"}},
		logger:            newTestLogger(),
	}
	derived := func() string {
		t.Helper()
		stored, err := store.Get(cfg.UUID)
		require.NoError(t, err)
		restAPI, ok := stored.Configuration.(api.RestAPI)
		require.True(t, ok, "the provider is held in its derived RestAPI form")
		raw, err := json.Marshal(restAPI)
		require.NoError(t, err)
		return string(raw)
	}

	listener.handleEvent(eventhub.Event{
		EventType: eventhub.EventTypeLLMProvider, Action: "CREATE", EntityID: cfg.UUID, EventID: "corr-create",
	})
	require.Contains(t, derived(), "$.before.prompt_tokens", "precondition: the policy carries the template's extraction field")

	edited := *template
	edited.Configuration.Spec.PromptTokens = &api.ExtractionIdentifier{
		Location: api.Payload, Identifier: "$.after.prompt_tokens",
	}
	edited.UpdatedAt = time.Now()
	require.NoError(t, db.UpdateLLMProviderTemplate(&edited))

	listener.handleEvent(eventhub.Event{
		EventType: eventhub.EventTypeLLMProvider, Action: "UPDATE", EntityID: cfg.UUID, EventID: "corr-reapply",
	})

	after := derived()
	assert.Contains(t, after, "$.after.prompt_tokens", "the re-applied provider reads the changed template")
	assert.NotContains(t, after, "$.before.prompt_tokens")
}
