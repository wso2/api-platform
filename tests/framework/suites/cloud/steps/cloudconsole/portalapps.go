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

package cloudconsole

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"
	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// registerPortalApplicationSteps binds the steps for the consumer's own applications and API keys,
// beside the one synthetic application the other consumer steps use.
func (s *Steps) registerPortalApplicationSteps(sc stepRegistrar) {
	sc.Step(`^the consumer creates an application on the managed API Portal stored as "([^"]*)" with:$`, s.createNamedApplication)
	sc.Step(`^the consumer's application "([^"]*)" is registered for cleanup$`, s.registerNamedApplication)
	sc.Step(`^the consumer generates an API key for the portal API "([^"]*)" on the managed API Portal stored as "([^"]*)"$`,
		s.generatePortalAPIKey)
	sc.Step(`^the (consumer|portal administrator) sends the API key route "(generate|regenerate)" of the portal API "([^"]*)" on the managed API Portal with:$`,
		s.sendAPIKeyRoute)
	sc.Step(`^the (consumer|portal administrator) sends the API key route "(generate|regenerate)" of the portal API "([^"]*)" on the managed API Portal$`,
		s.sendAPIKeyRouteWithoutBody)
	sc.Step(`^the API key "([^"]*)" should have a new value$`, s.assertAPIKeyValueChanged)
	sc.Step(`^the API key "([^"]*)" should have been issued with a value$`, s.assertAPIKeyIssued)
	sc.Step(`^the consumer's subscriptions to the portal API "([^"]*)" are registered for cleanup$`, s.registerPortalAPISubscriptions)
	sc.Step(`^I generate a portal handle of (\d+) characters stored as "([^"]*)"$`, s.generatePortalHandleOfLength)
}

// apiKeyValueField is the field of an API key answer that holds the key itself.
const apiKeyValueField = "key"

func (s *Steps) sendAPIKeyRouteWithoutBody(ctx context.Context, actor, route, api string) error {
	return s.sendAPIKeyRoute(ctx, actor, route, api, nil)
}

// sendAPIKeyRoute POSTs the table to an API key route of a portal API, as the consumer or the portal
// administrator. The answer can carry the key itself, a credential, so a copy with the key redacted
// is published, and only a hash of the value is kept, under the key's id, for a later check that
// a rotation changed it. A generate by the consumer has the consumer's keys for the API registered
// for cleanup before the call.
func (s *Steps) sendAPIKeyRoute(ctx context.Context, actor, route, api string, table *godog.Table) error {
	api, err := expandCloudValue(ctx, api)
	if err != nil {
		return err
	}
	api = strings.TrimSpace(api)
	if api == "" {
		return fmt.Errorf("an API key route is sent for a portal API")
	}
	body := map[string]any{}
	if table != nil {
		if body, err = portalAdminBody(ctx, table); err != nil {
			return err
		}
	}
	browser, err := portalActorBrowser(ctx, actor)
	if err != nil {
		return err
	}
	if route == "generate" && actor == "consumer" {
		if err := registerConsumerResource(ctx, cleanup.Resource{
			Kind: kindConsumerAPIKeys, ID: api, Actor: consumerActor, Description: "the consumer's API keys for " + api,
		}); err != nil {
			return fmt.Errorf("registering the consumer's API keys for %q for cleanup: %w", api, err)
		}
	}
	httpx.ClearPublished(ctx)
	resp, err := browser.apiRequest(ctx, http.MethodPost, apiKeysPath(api)+"/"+route, body)
	if err != nil {
		return err
	}
	if err := rememberAPIKeyValue(ctx, resp, body); err != nil {
		return err
	}
	return s.publishPortalAnswer(ctx, redactJSONField(resp, apiKeyValueField))
}

// rememberAPIKeyValue keeps a hash of the key an answer carries, under the key's id, and the hash it
// replaces as the key's previous value.
func rememberAPIKeyValue(ctx context.Context, resp *httpx.Response, body map[string]any) error {
	var answer map[string]any
	if resp == nil || json.Unmarshal(resp.Body, &answer) != nil {
		return nil
	}
	value, _ := answer[apiKeyValueField].(string)
	if value == "" {
		return nil
	}
	id, _ := answer["id"].(string)
	if id == "" {
		id, _ = body["keyId"].(string)
	}
	if id == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(value))
	current := apiKeyHashKey(id)
	if previous := optionalValue(ctx, current); previous != "" {
		if err := tcontext.Set(ctx, current+":previous", previous); err != nil {
			return err
		}
	}
	return tcontext.Set(ctx, current, hex.EncodeToString(sum[:]))
}

// redactField replaces the named field throughout a JSON value and reports whether it found one.
func redactField(value any, field string) bool {
	found := false
	switch node := value.(type) {
	case map[string]any:
		for name, child := range node {
			if strings.EqualFold(name, field) {
				node[name] = redactedValue
				found = true
			} else if redactField(child, field) {
				found = true
			}
		}
	case []any:
		for _, child := range node {
			if redactField(child, field) {
				found = true
			}
		}
	}
	return found
}

func apiKeyHashKey(id string) string { return "cloudAPIKeyValueHash:" + id }

// assertAPIKeyIssued checks that the API key route's answer carried a value for the key, which a
// key field that is null or empty does not.
func (s *Steps) assertAPIKeyIssued(ctx context.Context, id string) error {
	id, err := expandCloudValue(ctx, id)
	if err != nil {
		return err
	}
	if optionalValue(ctx, apiKeyHashKey(id)) == "" {
		return fmt.Errorf("API key %q was not issued with a value through the API key route step", id)
	}
	return nil
}

// assertAPIKeyValueChanged checks that the key's latest value differs from the one before it.
func (s *Steps) assertAPIKeyValueChanged(ctx context.Context, id string) error {
	id, err := expandCloudValue(ctx, id)
	if err != nil {
		return err
	}
	current, previous := optionalValue(ctx, apiKeyHashKey(id)), optionalValue(ctx, apiKeyHashKey(id)+":previous")
	if current == "" || previous == "" {
		return fmt.Errorf("API key %q was not both issued and rotated through the API key route step", id)
	}
	if current == previous {
		return fmt.Errorf("API key %q kept its value through the rotation", id)
	}
	return nil
}

// redactJSONField returns a copy of a JSON answer with the named field replaced wherever it
// appears, in any spelling of its name, such as in each item of a list. An answer that is not JSON
// has no fields, so it is published as it is.
func redactJSONField(resp *httpx.Response, field string) *httpx.Response {
	if resp == nil || len(resp.Body) == 0 {
		return resp
	}
	var answer any
	if json.Unmarshal(resp.Body, &answer) != nil || !redactField(answer, field) {
		return resp
	}
	copied := *resp
	redacted, err := json.Marshal(answer)
	if err != nil {
		copied.Body = []byte(redactedValue)
		return &copied
	}
	copied.Body = redacted
	return &copied
}

// generatePortalHandleOfLength stores a unique handle of exactly length characters: the generated
// handle, padded with "x".
func (s *Steps) generatePortalHandleOfLength(ctx context.Context, length int, key string) error {
	if err := generateResourceAndStore(ctx, "syn-handle", key); err != nil {
		return err
	}
	handle, err := requiredValue(ctx, key)
	if err != nil {
		return err
	}
	if len(handle) > length {
		return fmt.Errorf("a unique handle takes %d characters, more than the %d asked for", len(handle), length)
	}
	return tcontext.Set(ctx, strings.TrimSpace(key), handle+strings.Repeat("x", length-len(handle)))
}

// createNamedApplication creates an application as the consumer from the table and publishes the
// answer, which may be a refusal. An application with an id in the table is registered for cleanup
// before the call and dropped again when the portal refuses it; one without an id takes the handle
// the portal derives from its name, which is registered as soon as the answer names it. Either way
// the runner's sweep of the consumer's leftovers removes it too. The handle is kept under key.
// registerNamedApplication registers an application handle for the consumer's cleanup before a
// request that should create nothing under it, so one that does is still removed.
func (s *Steps) registerNamedApplication(ctx context.Context, id string) error {
	id, err := expandCloudValue(ctx, id)
	if err != nil {
		return err
	}
	if id = strings.TrimSpace(id); id == "" || strings.Contains(id, "/") {
		return fmt.Errorf("an application is registered by its handle, got %q", id)
	}
	return registerApplication(ctx, id)
}

func (s *Steps) createNamedApplication(ctx context.Context, key string, table *godog.Table) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("an application is stored under a key")
	}
	if _, err := scenarioBrowser(ctx); err != nil {
		return err
	}
	body, err := portalAdminBody(ctx, table)
	if err != nil {
		return err
	}
	id, _ := body["id"].(string)
	id = strings.TrimSpace(id)
	if id != "" {
		if err := registerApplication(ctx, id); err != nil {
			return err
		}
	}
	resp, err := s.consumerCall(ctx, http.MethodPost, "/applications", body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated {
		// A conflict says an application with that handle exists, which may be one the scenario
		// created and registered before, so its registration stays.
		if id != "" && refusedCreate(resp) && resp.StatusCode != http.StatusConflict {
			deregister(ctx, kindConsumerApplication, id)
		}
		return nil
	}
	created, err := stringField(resp, "id")
	if err != nil {
		return fmt.Errorf("the portal created an application it does not identify: %w", err)
	}
	if created != id {
		if err := registerApplication(ctx, created); err != nil {
			return err
		}
	}
	return tcontext.Set(ctx, key, created)
}

func registerApplication(ctx context.Context, id string) error {
	if err := cleanup.Register(ctx, cleanup.Resource{
		Kind: kindConsumerApplication, ID: id, Actor: consumerActor, Description: "portal application " + id,
	}); err != nil {
		return fmt.Errorf("registering portal application %q for cleanup: %w", id, err)
	}
	return nil
}

// generatePortalAPIKey generates an API key for a portal API as the consumer and keeps its id under
// key. The key's value is a credential, so the answer is not published and the value is not kept.
// The consumer's keys for the API are registered for cleanup before the call.
func (s *Steps) generatePortalAPIKey(ctx context.Context, api, key string) error {
	api, err := expandCloudValue(ctx, api)
	if err != nil {
		return err
	}
	api, key = strings.TrimSpace(api), strings.TrimSpace(key)
	if api == "" || key == "" {
		return fmt.Errorf("an API key is generated for a portal API and stored under a key")
	}
	if _, err := scenarioBrowser(ctx); err != nil {
		return err
	}
	if err := registerConsumerResource(ctx, cleanup.Resource{
		Kind: kindConsumerAPIKeys, ID: api, Actor: consumerActor, Description: "the consumer's API keys for " + api,
	}); err != nil {
		return fmt.Errorf("registering the consumer's API keys for %q for cleanup: %w", api, err)
	}
	resp, err := consumerSecretCall(ctx, http.MethodPost, apiKeysPath(api)+"/generate",
		map[string]any{"displayName": "Synthetic key for " + api})
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated {
		return answerError(resp)
	}
	id, err := stringField(resp, "id")
	if err != nil {
		return fmt.Errorf("the portal generated an API key it does not identify: %w", err)
	}
	return tcontext.Set(ctx, key, id)
}

// registerPortalAPISubscriptions registers the consumer's subscriptions to a portal API for cleanup,
// before a scenario subscribes through the generic request steps.
func (s *Steps) registerPortalAPISubscriptions(ctx context.Context, api string) error {
	api, err := expandCloudValue(ctx, api)
	if err != nil {
		return err
	}
	api = strings.TrimSpace(api)
	if api == "" {
		return fmt.Errorf("subscriptions are registered for a portal API")
	}
	return registerConsumerResource(ctx, cleanup.Resource{
		Kind: kindConsumerSubscriptions, ID: api, Actor: consumerActor, Description: "the consumer's subscriptions to " + api,
	})
}
