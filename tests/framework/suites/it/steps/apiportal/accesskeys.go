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
	"crypto/rand"
	"crypto/sha3"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"github.com/wso2/api-platform/tests/framework/core/util/unique"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

// accessKeyPath is the collection of Portal Access Keys.
const accessKeyPath = "/portal-access-keys"

// singleOrganizationPortalID is the portal_id the single-organization API Portal serves.
const singleOrganizationPortalID = "portal_id"

// idpAccessKeyOrder removes a Portal Access Key after the resources published with it.
const idpAccessKeyOrder = 70

// registerAccessKeySteps binds the steps that create Portal Access Keys and call the portal
// with one.
func (s *Steps) registerAccessKeySteps(sc *godog.ScenarioContext) {
	sc.Step(`^a Portal Access Key is created in portal "([^"]*)" with token "([^"]*)", its id stored as "([^"]*)" and its key as "([^"]*)"$`,
		s.createAccessKey)
	sc.Step(`^I publish a unique REST API to API Portal "([^"]*)" with Portal Access Key "([^"]*)"(?: and header "([^"]*)" set to "([^"]*)")?, removed with token "([^"]*)", and store its id as "([^"]*)"$`,
		s.publishWithAccessKey)
	sc.Step(`^I send an API Portal "([^"]*)" request to "([^"]*)" using portal "([^"]*)" with shared key "([^"]*)"$`,
		s.sendWithSharedKey)
	sc.Step(`^a Portal Access Key of an organization portal "([^"]*)" does not serve is seeded and stored as "([^"]*)"$`,
		s.seedForeignAccessKey)
}

// createAccessKey creates a Portal Access Key as the token's administrator, publishes the
// response and registers the key's removal with the same token.
func (s *Steps) createAccessKey(ctx context.Context, portal, tokenKey, storeIDAs, storeKeyAs string) error {
	headers, err := s.bearerHeaders(ctx, tokenKey)
	if err != nil {
		return err
	}
	name, err := unique.Unique(ctx, "access-key")
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"displayName": name})
	if err := s.tokenRequest(ctx, http.MethodPost, accessKeyPath, portal, tokenKey, body); err != nil {
		return err
	}
	value, _ := tcontext.Get(ctx, httpx.ResponseKey)
	response, ok := value.(*httpx.Response)
	if !ok {
		return errors.New("creating a Portal Access Key published no response")
	}
	// The body carries the raw key, so a failure reports the status alone.
	if response.StatusCode != http.StatusCreated {
		return fmt.Errorf("creating a Portal Access Key: want status %d, got %d", http.StatusCreated, response.StatusCode)
	}
	var created struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if err := json.Unmarshal(response.Body, &created); err != nil {
		return fmt.Errorf("decoding the created Portal Access Key: %w", err)
	}
	if created.ID == "" || created.Key == "" {
		return errors.New("the created Portal Access Key has no id or no key")
	}
	registry, resource, deleteNow, err := s.idpCleanup(ctx, "api-portal-access-key", idpAccessKeyOrder, created.ID, portal,
		deletion(accessKeyPath+"/"+url.PathEscape(created.ID)), headers, "token:"+tokenKey)
	if err != nil {
		return err
	}
	if err := registry.RegisterScoped(cleanup.ScenarioScope, resource); err != nil {
		return errors.Join(err, deleteNow(ctx))
	}
	if err := tcontext.Set(ctx, storeIDAs, created.ID); err != nil {
		return err
	}
	return tcontext.Set(ctx, storeKeyAs, created.Key)
}

// publishWithAccessKey publishes a REST API with a Portal Access Key and publishes the
// response. The API is removed with the token, because the scenario may revoke the key.
func (s *Steps) publishWithAccessKey(ctx context.Context, portal, key, header, value, tokenKey, storeAs string) error {
	key, err := stepscommon.Expand(ctx, key)
	if err != nil {
		return err
	}
	value, err = stepscommon.Expand(ctx, value)
	if err != nil {
		return err
	}
	cleanupHeaders, err := s.bearerHeaders(ctx, tokenKey)
	if err != nil {
		return err
	}
	headers := map[string]string{"Authorization": "SharedKey " + key}
	if header != "" {
		headers[header] = value
	}
	tcontext.Remove(ctx, httpx.ResponseKey)
	response, err := s.createAPI(ctx, portal, headers, cleanupHeaders, "token:"+tokenKey, storeAs)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, httpx.ResponseKey, response)
}

// sendWithSharedKey issues one request authenticated with a shared key and publishes its
// response.
func (s *Steps) sendWithSharedKey(ctx context.Context, method, path, portal, key string) error {
	tcontext.Remove(ctx, httpx.ResponseKey)
	path, err := stepscommon.Expand(ctx, path)
	if err != nil {
		return err
	}
	key, err = stepscommon.Expand(ctx, key)
	if err != nil {
		return err
	}
	base, err := s.portalBaseNamed(portal)
	if err != nil {
		return err
	}
	response, err := s.client.Do(ctx, httpx.Request{
		Method: strings.ToUpper(method), URL: s.portalRequestURL(base, path),
		Headers: map[string]string{"Authorization": "SharedKey " + key},
	}, 0, 0)
	if err != nil {
		return fmt.Errorf("API Portal %s %s with a shared key: %w", method, path, err)
	}
	return tcontext.Set(ctx, httpx.ResponseKey, response)
}

// hashAccessKey is the form the portal stores a Portal Access Key in.
func hashAccessKey(key string) string {
	sum := sha3.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// seedForeignAccessKey writes an organization and a Portal Access Key of it into the database
// of a single-organization portal, as multi-organization mode leaves them once it is turned
// off. The portal's own API cannot create either.
func (s *Steps) seedForeignAccessKey(ctx context.Context, portal, storeAs string) error {
	ids := make([]string, 3)
	for i := range ids {
		id, err := unique.Unique(ctx, "foreign-key")
		if err != nil {
			return err
		}
		ids[i] = strings.ToLower(strings.ReplaceAll(id, "_", "-"))
	}
	org, group, keyID := ids[0], ids[1], ids[2]
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Errorf("generating a Portal Access Key: %w", err)
	}
	key := hex.EncodeToString(raw)

	registry, err := cleanup.Of(ctx)
	if err != nil {
		return err
	}
	kind := cleanup.Kind{Name: "api-portal-seeded-access-key/" + org, Order: seededRowsOrder}
	deleter := func(ctx context.Context, _ cleanup.Resource) error {
		database, err := s.openPortalDB(ctx, portal, singleOrganizationPortalID)
		if err != nil {
			return err
		}
		defer func() { _ = database.close() }()
		for _, row := range []struct{ query, id string }{
			{"DELETE FROM portal_access_keys WHERE uuid = ?", keyID},
			{"DELETE FROM portal_access_key_groups WHERE uuid = ?", group},
			{"DELETE FROM organizations WHERE uuid = ?", org},
		} {
			if _, err := database.db.ExecContext(ctx, database.bind(row.query), row.id); err != nil {
				return fmt.Errorf("deleting a seeded Portal Access Key: %w", err)
			}
		}
		return nil
	}
	if err := registry.RegisterDeleter(kind, deleter); err != nil {
		return err
	}
	if err := registry.RegisterScoped(cleanup.ScenarioScope, cleanup.Resource{
		Kind: kind, ID: org, Actor: "database", Description: "a Portal Access Key of an organization the portal does not serve",
	}); err != nil {
		return err
	}

	database, err := s.openPortalDB(ctx, portal, singleOrganizationPortalID)
	if err != nil {
		return err
	}
	defer func() { _ = database.close() }()
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{"INSERT INTO organizations (uuid, portal_id, display_name, handle, idp_ref_id, configuration, created_by, updated_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			[]any{org, singleOrganizationPortalID, org, org, org, "{}", "it", "it"}},
		{"INSERT INTO portal_access_key_groups (uuid, org_uuid, portal_id, display_name, created_by) VALUES (?, ?, ?, ?, ?)",
			[]any{group, org, singleOrganizationPortalID, group, "it"}},
		{"INSERT INTO portal_access_keys (uuid, group_uuid, portal_id, key_hash, key_hint, created_by) VALUES (?, ?, ?, ?, ?, ?)",
			[]any{keyID, group, singleOrganizationPortalID, hashAccessKey(key), key[len(key)-4:], "it"}},
	} {
		if _, err := database.db.ExecContext(ctx, database.bind(statement.query), statement.args...); err != nil {
			return fmt.Errorf("seeding a Portal Access Key: %w", err)
		}
	}
	return tcontext.Set(ctx, storeAs, key)
}
