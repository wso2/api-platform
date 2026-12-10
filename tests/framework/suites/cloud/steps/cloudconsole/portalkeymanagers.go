/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except in compliance
 * with the License. You may obtain a copy of the License at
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
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

const (
	// oauth2MockEnv overrides the testbench OAuth2 mock a scenario's key managers issue tokens from.
	oauth2MockEnv     = "CLOUD_IT_OAUTH2_MOCK_URL"
	defaultOAuth2Mock = "https://development-wso2cloud.gateway.dev.cloud.wso2.com/apip-testbench-mocks/oauth2"

	// keyOAuth2Partition is the scenario's own partition of the OAuth2 mock, and keyOAuth2MockURL its
	// base URL: the mock's token endpoint is that URL and /oauth2/token.
	keyOAuth2Partition = "cloudOAuth2Partition"
	keyOAuth2MockURL   = "cloudOAuth2MockURL"
)

// kindConsumerKeyMapping is an application's client mapping to a key manager, identified as
// "<application>/<mapping>". It goes before the application and after the OAuth2 keys.
var kindConsumerKeyMapping = cleanup.Kind{Name: "portal-key-mapping", Order: 18}

// registerPortalKeyManagerSteps binds the steps the key-manager scenarios add to the portal steps.
func (s *Steps) registerPortalKeyManagerSteps(sc stepRegistrar) {
	sc.Step(`^I use an OAuth2 token mock of the scenario's own$`, s.useOAuth2Mock)
	sc.Step(`^the consumer imports OAuth2 keys for client "([^"]*)" from key manager "([^"]*)" on the managed API Portal stored as "([^"]*)"$`,
		s.importConsumerOAuth2Keys)
	sc.Step(`^the consumer's key mapping "([^"]*)" of (?:the synthetic application|the application "([^"]*)") is registered for cleanup$`,
		s.registerConsumerKeyMapping)
}

// useOAuth2Mock gives the scenario a partition of the OAuth2 mock no other scenario uses, and keeps
// its base URL.
func (s *Steps) useOAuth2Mock(ctx context.Context) error {
	base, err := testbenchURL(oauth2MockEnv, defaultOAuth2Mock)
	if err != nil {
		return err
	}
	if err := generateResourceAndStore(ctx, "syn-oauth", keyOAuth2Partition); err != nil {
		return err
	}
	partition, err := requiredValue(ctx, keyOAuth2Partition)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyOAuth2MockURL, base+"/"+url.PathEscape(partition))
}

// importConsumerOAuth2Keys has the consumer import the OAuth2 keys of an existing client from a key
// manager, under a client name the scenario generates, and keeps the keys' id. The keys are
// registered for cleanup by that name before they are created, and by id once they are.
func (s *Steps) importConsumerOAuth2Keys(ctx context.Context, client, manager, key string) error {
	client, manager, err := expandPair(ctx, client, manager)
	if err != nil {
		return err
	}
	if client == "" || manager == "" {
		return fmt.Errorf("OAuth2 keys are imported for a client from a key manager")
	}
	if err := generateResourceAndStore(ctx, "syn-client", keyConsumerOAuth2ClientName); err != nil {
		return err
	}
	name, err := requiredValue(ctx, keyConsumerOAuth2ClientName)
	if err != nil {
		return err
	}
	if err := registerConsumerResource(ctx, cleanup.Resource{
		Kind: kindConsumerOAuth2KeysNamed, ID: name, Actor: consumerActor, Description: "the consumer's OAuth2 client " + name,
	}); err != nil {
		return fmt.Errorf("registering OAuth2 client %q for cleanup: %w", name, err)
	}
	resp, err := s.consumerCall(ctx, http.MethodPost, "/oauth2-keys", map[string]any{
		"keyManagerId": manager,
		"properties":   map[string]any{"client_name": name, "consumerKey": client},
	})
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated {
		return responseError(resp)
	}
	id, err := stringField(resp, "keyId")
	if err != nil {
		return fmt.Errorf("the portal imported OAuth2 keys it does not identify: %w", err)
	}
	if err := registerConsumerResource(ctx, cleanup.Resource{
		Kind: kindConsumerOAuth2Key, ID: id, Actor: consumerActor, Description: "the consumer's OAuth2 key " + id,
	}); err != nil {
		return fmt.Errorf("registering OAuth2 key %q for cleanup: %w", id, err)
	}
	return tcontext.Set(ctx, strings.TrimSpace(key), id)
}

// registerConsumerKeyMapping registers a client mapping the consumer made for an application, the
// synthetic one when app is "", for the consumer to delete after the scenario.
func (s *Steps) registerConsumerKeyMapping(ctx context.Context, mapping, app string) error {
	mapping, err := expandCloudValue(ctx, mapping)
	if err != nil {
		return err
	}
	if app, err = expandCloudValue(ctx, app); err != nil {
		return err
	}
	if strings.TrimSpace(app) == "" {
		if app, err = requiredValue(ctx, keyConsumerApplicationID); err != nil {
			return err
		}
	}
	if strings.Contains(app, "/") {
		return fmt.Errorf("an application is named by its handle, got %q", app)
	}
	if mapping == "" || strings.Contains(mapping, "/") {
		return fmt.Errorf("a key mapping is named by its id, got %q", mapping)
	}
	return registerConsumerResource(ctx, cleanup.Resource{Kind: kindConsumerKeyMapping, ID: app + "/" + mapping,
		Actor: consumerActor, Description: "key mapping " + mapping + " of application " + app})
}

// keyMappingPath is the route of an application's client mapping, from its "<application>/<mapping>" id.
func keyMappingPath(id string) (string, error) {
	app, mapping, ok := strings.Cut(id, "/")
	if !ok || app == "" || mapping == "" {
		return "", fmt.Errorf("key mapping %q names no application and mapping", id)
	}
	return applicationPath(app) + "/oauth-keys/" + url.PathEscape(mapping), nil
}

// deleteKeyMapping deletes an application's client mapping; one already gone is deleted.
func (c consumerSession) deleteKeyMapping(ctx context.Context, id string) error {
	path, err := keyMappingPath(id)
	if err != nil {
		return err
	}
	return c.remove(ctx, http.MethodDelete, path, nil, false)
}
