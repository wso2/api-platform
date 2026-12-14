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

package apiportal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

// portalMockAgentKind is the clean-up kind of an agent a scenario registers straight in the
// testbench's ThunderID agent API.
var portalMockAgentKind = cleanup.Kind{Name: "api-portal-mock-agent", Order: 70}

// registerAgentKeySteps binds the steps that read and fill the testbench's ThunderID agent API, for
// AI agent keys.
func (s *Steps) registerAgentKeySteps(sc *godog.ScenarioContext) {
	sc.Step(`^the API Portal key manager mock should (hold|not hold) the agent "([^"]*)"$`, s.mockHoldsAgent)
	sc.Step(`^the API Portal key manager mock should have received (\d+) agent registrations?$`, s.mockAgentRegistrations)
	sc.Step(`^the API Portal key manager mock agent "([^"]*)" should have "([^"]*)" equal to '([^']*)'$`, s.mockAgentField)
	sc.Step(`^an agent named "([^"]*)" is registered directly in the API Portal key manager mock and stored as "([^"]*)"$`,
		s.registerMockAgent)
}

// mockAgents is the testbench's listing of the agents in this scenario's partition and the agent
// API calls it received.
type mockAgents struct {
	Agents   []map[string]any `json:"agents"`
	Requests []struct {
		Method string `json:"method"`
		Path   string `json:"path"`
		Status int    `json:"status"`
	} `json:"requests"`
}

// mockBase returns the scenario's partition of the testbench OAuth2 service.
func (s *Steps) mockBase(ctx context.Context) (string, error) {
	base, err := s.topo.URL("testbench", "oauth2")
	if err != nil {
		return "", err
	}
	partition, err := s.webhookPartition(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(base, "/") + "/" + partition, nil
}

// readMockAgents reads the partition's agents from the testbench.
func (s *Steps) readMockAgents(ctx context.Context) (mockAgents, error) {
	var listing mockAgents
	base, err := s.mockBase(ctx)
	if err != nil {
		return listing, err
	}
	response, err := s.client.Do(ctx, httpx.Request{Method: http.MethodGet, URL: base + "/debug/agents"}, 0, 0)
	if err != nil {
		return listing, fmt.Errorf("reading the key manager mock's agents: %w", err)
	}
	if !response.Succeeded() {
		return listing, fmt.Errorf("reading the key manager mock's agents: %s", response.Describe())
	}
	if err := json.Unmarshal(response.Body, &listing); err != nil {
		return listing, fmt.Errorf("decoding the key manager mock's agents: %w", err)
	}
	return listing, nil
}

// mockAgent returns the held agent with the id, or nil.
func (m mockAgents) mockAgent(id string) map[string]any {
	for _, held := range m.Agents {
		if held["id"] == id {
			return held
		}
	}
	return nil
}

// mockHoldsAgent asserts whether the key manager mock holds the agent.
func (s *Steps) mockHoldsAgent(ctx context.Context, mode, agentID string) error {
	agentID, err := stepscommon.Expand(ctx, agentID)
	if err != nil {
		return err
	}
	listing, err := s.readMockAgents(ctx)
	if err != nil {
		return err
	}
	held := listing.mockAgent(agentID) != nil
	if held != (mode == "hold") {
		return fmt.Errorf("the key manager mock holds agent %q: %t, want %t", agentID, held, mode == "hold")
	}
	return nil
}

// mockAgentRegistrations asserts how many agents the portal registered (successful POST /agents).
func (s *Steps) mockAgentRegistrations(ctx context.Context, want int) error {
	listing, err := s.readMockAgents(ctx)
	if err != nil {
		return err
	}
	got := 0
	for _, request := range listing.Requests {
		if request.Method == http.MethodPost && strings.HasSuffix(request.Path, "/agents") && request.Status == http.StatusCreated {
			got++
		}
	}
	if got != want {
		return fmt.Errorf("the key manager mock registered %d agents, want %d", got, want)
	}
	return nil
}

// mockAgentField asserts a dotted field of a held agent equals a JSON value.
func (s *Steps) mockAgentField(ctx context.Context, agentID, field, want string) error {
	agentID, err := stepscommon.Expand(ctx, agentID)
	if err != nil {
		return err
	}
	want, err = stepscommon.Expand(ctx, want)
	if err != nil {
		return err
	}
	var wantValue any
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		return fmt.Errorf("expected value %q is not JSON: %w", want, err)
	}
	listing, err := s.readMockAgents(ctx)
	if err != nil {
		return err
	}
	held := listing.mockAgent(agentID)
	if held == nil {
		return fmt.Errorf("the key manager mock does not hold agent %q", agentID)
	}
	var got any = held
	for _, part := range strings.Split(field, ".") {
		name, index, indexed := strings.Cut(part, "[")
		object, ok := got.(map[string]any)
		if !ok {
			return fmt.Errorf("agent field %q is absent", field)
		}
		if got, ok = object[name]; !ok {
			return fmt.Errorf("agent field %q is absent", field)
		}
		if indexed {
			list, ok := got.([]any)
			var i int
			if _, err := fmt.Sscanf(strings.TrimSuffix(index, "]"), "%d", &i); err != nil || !ok || i < 0 || i >= len(list) {
				return fmt.Errorf("agent field %q is absent", field)
			}
			got = list[i]
		}
	}
	if !reflect.DeepEqual(got, wantValue) {
		encoded, _ := json.Marshal(got)
		return fmt.Errorf("agent %q field %q is %s, want %s", agentID, field, encoded, want)
	}
	return nil
}

// registerMockAgent registers an agent straight in the testbench's agent API, as a tool outside
// the portal would, and stores its id, client id and secret as <key>AgentId, <key>ClientId and
// <key>ClientSecret. It is registered for clean-up in the mock.
func (s *Steps) registerMockAgent(ctx context.Context, name, key string) error {
	name, err := stepscommon.Expand(ctx, name)
	if err != nil {
		return err
	}
	// Nothing is created unless it can be registered for clean-up.
	if _, err := cleanup.Of(ctx); err != nil {
		return err
	}
	base, err := s.mockBase(ctx)
	if err != nil {
		return err
	}
	token, err := s.mockToken(ctx, base)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{
		"type": "default", "attributes": map[string]string{"name": name},
		"inboundAuthConfig": []map[string]any{{"type": "oauth2", "config": map[string]any{"grantTypes": []string{"client_credentials"}}}},
	})
	if err != nil {
		return err
	}
	response, err := s.client.Do(ctx, httpx.Request{
		Method: http.MethodPost, URL: base + "/agents", Body: body, ContentType: "application/json",
		Headers: map[string]string{"Authorization": "Bearer " + token},
	}, 0, 0)
	if err != nil {
		return fmt.Errorf("registering agent %q in the key manager mock: %w", name, err)
	}
	if response.StatusCode != http.StatusCreated {
		return fmt.Errorf("registering agent %q in the key manager mock: %s", name, response.Describe())
	}
	var created struct {
		ID                string `json:"id"`
		InboundAuthConfig []struct {
			Config struct {
				ClientID     string `json:"clientId"`
				ClientSecret string `json:"clientSecret"`
			} `json:"config"`
		} `json:"inboundAuthConfig"`
	}
	if err := json.Unmarshal(response.Body, &created); err != nil || created.ID == "" {
		return fmt.Errorf("the key manager mock answered an agent registration without an id: %s", response.Describe())
	}
	if err := s.registerMockAgentCleanup(ctx, created.ID); err != nil {
		return err
	}
	if len(created.InboundAuthConfig) == 0 {
		return fmt.Errorf("the key manager mock answered an agent registration without credentials: %s", response.Describe())
	}
	config := created.InboundAuthConfig[0].Config
	return errors.Join(
		tcontext.Set(ctx, key+"AgentId", created.ID),
		tcontext.Set(ctx, key+"ClientId", config.ClientID),
		tcontext.Set(ctx, key+"ClientSecret", config.ClientSecret))
}

// mockToken gets a provisioning token from the testbench OAuth2 service for its fixed client.
func (s *Steps) mockToken(ctx context.Context, base string) (string, error) {
	response, err := s.client.Do(ctx, httpx.Request{
		Method: http.MethodPost, URL: base + "/oauth2/token",
		Body:        []byte("grant_type=client_credentials&client_id=test-client&client_secret=test-secret"),
		ContentType: "application/x-www-form-urlencoded",
	}, 0, 0)
	if err != nil {
		return "", fmt.Errorf("getting a key manager mock token: %w", err)
	}
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(response.Body, &token); err != nil || token.AccessToken == "" {
		return "", fmt.Errorf("getting a key manager mock token: %s", response.Describe())
	}
	return token.AccessToken, nil
}

// registerMockAgentCleanup removes the mock agent when the scenario ends; one already gone is
// fine.
func (s *Steps) registerMockAgentCleanup(ctx context.Context, agentID string) error {
	registry, err := cleanup.Of(ctx)
	if err != nil {
		return err
	}
	base, err := s.mockBase(ctx)
	if err != nil {
		return err
	}
	deleter := func(ctx context.Context, resource cleanup.Resource) error {
		token, err := s.mockToken(ctx, base)
		if err != nil {
			return err
		}
		response, err := s.client.Do(ctx, httpx.Request{
			Method: http.MethodDelete, URL: base + "/agents/" + url.PathEscape(resource.ID),
			Headers: map[string]string{"Authorization": "Bearer " + token},
		}, 0, 0)
		if err != nil {
			return err
		}
		if response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusNotFound {
			return fmt.Errorf("deleting mock agent %q: %s", resource.ID, response.Describe())
		}
		return nil
	}
	kind := cleanup.Kind{Name: portalMockAgentKind.Name + ":" + base, Order: portalMockAgentKind.Order}
	if err := registry.RegisterDeleter(kind, deleter); err != nil {
		return errors.Join(err, deleter(ctx, cleanup.Resource{Kind: kind, ID: agentID}))
	}
	resource := cleanup.Resource{Kind: kind, ID: agentID, Actor: "admin", Description: "registered in the key manager mock"}
	if err := registry.RegisterScoped(cleanup.ScenarioScope, resource); err != nil {
		return errors.Join(err, deleter(ctx, resource))
	}
	return nil
}
