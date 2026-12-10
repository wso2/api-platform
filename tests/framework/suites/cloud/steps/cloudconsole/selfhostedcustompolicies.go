/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except in compliance
 * with the License. You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package cloudconsole

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	corecatalog "github.com/wso2/api-platform/tests/framework/core/catalog/cloudconsole"
	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// kindCustomPolicy is a custom policy synced into the organisation. It is deleted after the APIs,
// since the platform refuses to delete a policy in use.
var kindCustomPolicy = cleanup.Kind{Name: "gateway-custom-policy", Order: cleanup.KindPolicy.Order}

const (
	customPoliciesCollection = "/gateway-custom-policies"
	customPolicyVersionsPart = "/versions/"

	// fixtureCustomPolicyPrefix prefixes the names of the integration-test policy definitions.
	fixtureCustomPolicyPrefix = "it-custom-"

	// staleCustomPolicyAge is the age after which a fixture custom policy is an earlier run's leftover.
	staleCustomPolicyAge = 10 * time.Minute

	// keyCustomPolicyID and keyCustomPolicyVersion hold the record of the last sync.
	keyCustomPolicyID      = "cloudCustomPolicyID"
	keyCustomPolicyVersion = "cloudCustomPolicyVersion"
)

// registerCustomPolicySteps binds the gateway manifest and custom policy steps.
func (s *Steps) registerCustomPolicySteps(sc stepRegistrar) {
	sc.Step(`^no custom policy an earlier run synced is left in the organisation$`, s.removeStaleFixtureCustomPolicies)
	sc.Step(`^the self-hosted APIP gateway's manifest should report the policy "([^"]*)" version "([^"]*)" as (custom|built in)$`,
		s.assertManifestReportsPolicy)
	sc.Step(`^I sync the custom policy "([^"]*)" version "([^"]*)" from the self-hosted APIP gateway$`, s.syncCustomPolicy)
	sc.Step(`^the organisation's custom policies should (list|no longer list) the synced custom policy$`, s.assertCustomPolicyListed)
	sc.Step(`^I delete the synced custom policy$`, s.deleteSyncedCustomPolicy)
}

func gatewayManifestPath(gatewayID string) string {
	return "/gateways/" + url.PathEscape(gatewayID) + "/manifest"
}

func customPolicySyncPath(gatewayID, name, version string) string {
	query := url.Values{"gatewayId": {gatewayID}, "policyName": {name}, "policyVersion": {version}}
	return customPoliciesCollection + "/sync?" + query.Encode()
}

func customPolicyVersionPath(policyID, version string) string {
	return customPoliciesCollection + "/" + url.PathEscape(policyID) + customPolicyVersionsPart + url.PathEscape(version)
}

// customPolicyCleanupID names one version of a custom policy record for cleanup.
func customPolicyCleanupID(policyID, version string) string {
	return policyID + customPolicyVersionsPart + version
}

// assertManifestReportsPolicy waits until the self-hosted gateway's manifest reports a policy and
// checks whether it is reported as custom or as built in.
func (s *Steps) assertManifestReportsPolicy(ctx context.Context, name, version, kind string) error {
	id, err := requiredValue(ctx, keySelfHostedGatewayID)
	if err != nil {
		return err
	}
	var policy map[string]any
	err = retry.Await(ctx, retry.Options{Timeout: localGatewayStateTimeout, Interval: 3 * time.Second},
		func(ctx context.Context) (map[string]any, error) {
			resp, err := s.doAuthenticatedRaw(ctx, http.MethodGet, gatewayManifestPath(id), nil)
			if err != nil {
				return nil, retry.Transient(err)
			}
			if resp.StatusCode != http.StatusOK {
				return nil, retry.Transient(responseError(resp))
			}
			found, err := manifestPolicy(resp.Body, name, version)
			if err == nil {
				policy = found
			}
			return found, err
		}, func(found map[string]any) bool { return found != nil },
		fmt.Sprintf("waiting for the manifest of self-hosted gateway %q to report %s %s", id, name, version))
	if err != nil {
		return err
	}
	return checkManifestPolicy(policy, name, version, kind == "custom")
}

// manifestPolicy returns the manifest policy with the name and version, or nil when absent.
func manifestPolicy(body []byte, name, version string) (map[string]any, error) {
	var manifest struct {
		Policies []map[string]any `json:"policies"`
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return nil, fmt.Errorf("decoding the gateway manifest: %w", err)
	}
	for _, policy := range manifest.Policies {
		if policy["name"] == name && policy["version"] == version {
			return policy, nil
		}
	}
	return nil, nil
}

// checkManifestPolicy asserts that a policy is custom with a definition, or built in without one.
func checkManifestPolicy(policy map[string]any, name, version string, custom bool) error {
	isCustom, ok := policy["isCustomPolicy"].(bool)
	if !ok {
		return fmt.Errorf("the manifest reports %s %s with no boolean isCustomPolicy", name, version)
	}
	definition, hasDefinition := policy["policyDefinition"].(map[string]any)
	hasDefinition = hasDefinition && len(definition) > 0
	switch {
	case custom && !isCustom:
		return fmt.Errorf("the manifest reports %s %s as built in, want custom", name, version)
	case custom && !hasDefinition:
		return fmt.Errorf("the manifest reports custom policy %s %s without its definition", name, version)
	case !custom && isCustom:
		return fmt.Errorf("the manifest reports %s %s as custom, want built in", name, version)
	case !custom && policy["policyDefinition"] != nil:
		return fmt.Errorf("the manifest reports built-in policy %s %s with a definition", name, version)
	}
	return nil
}

// syncCustomPolicy syncs a policy from the self-hosted gateway's manifest into the organisation
// and registers the stored record for cleanup.
func (s *Steps) syncCustomPolicy(ctx context.Context, name, version string) error {
	id, err := requiredValue(ctx, keySelfHostedGatewayID)
	if err != nil {
		return err
	}
	tcontext.Remove(ctx, keyCustomPolicyID)
	tcontext.Remove(ctx, keyCustomPolicyVersion)
	resp, err := s.doAuthenticated(ctx, http.MethodPost, customPolicySyncPath(id, name, version), nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	policyID, err := stringField(resp, "uuid")
	if err != nil {
		return fmt.Errorf("syncing custom policy %s %s: %w", name, version, err)
	}
	synced, err := stringField(resp, "version")
	if err != nil {
		return fmt.Errorf("syncing custom policy %s %s: %w", name, version, err)
	}
	if err := cleanup.Register(ctx, cleanup.Resource{
		Kind: kindCustomPolicy, ID: customPolicyCleanupID(policyID, synced), Actor: resourceActor,
		Description: "custom policy " + name + " " + synced,
	}); err != nil {
		err = fmt.Errorf("registering custom policy %s %s for cleanup: %w", name, synced, err)
		return errors.Join(err, s.removeCustomPolicy(ctx, policyID, synced))
	}
	if err := tcontext.Set(ctx, keyCustomPolicyID, policyID); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyCustomPolicyVersion, synced)
}

// assertCustomPolicyListed checks whether the synced record is listed at its synced version.
func (s *Steps) assertCustomPolicyListed(ctx context.Context, which string) error {
	policyID, version, err := syncedCustomPolicy(ctx)
	if err != nil {
		return err
	}
	token, err := bearerToken(ctx)
	if err != nil {
		return err
	}
	base, err := s.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	if err != nil {
		return err
	}
	httpx.ClearPublished(ctx)
	items, err := listCollectionPages(ctx, s.client, base, token, customPoliciesCollection, nil, s.funnel)
	if err != nil {
		return fmt.Errorf("listing the organisation's custom policies: %w", err)
	}
	var listed map[string]any
	for _, item := range items {
		if item["uuid"] == policyID {
			listed = item
			break
		}
	}
	if which == "no longer list" {
		if listed != nil {
			return fmt.Errorf("custom policy %s is still listed", policyID)
		}
		return nil
	}
	if listed == nil {
		return fmt.Errorf("custom policy %s is not among the %d listed", policyID, len(items))
	}
	if got, _ := listed["version"].(string); got != version {
		return fmt.Errorf("custom policy %s is listed at version %q, want %q", policyID, got, version)
	}
	return nil
}

// deleteSyncedCustomPolicy deletes the synced version of the custom policy.
func (s *Steps) deleteSyncedCustomPolicy(ctx context.Context) error {
	policyID, version, err := syncedCustomPolicy(ctx)
	if err != nil {
		return err
	}
	resp, err := s.doAuthenticated(ctx, http.MethodDelete, customPolicyVersionPath(policyID, version), nil)
	if err != nil {
		return err
	}
	if customPolicyGone(resp) {
		deregister(ctx, kindCustomPolicy, customPolicyCleanupID(policyID, version))
	}
	return nil
}

func syncedCustomPolicy(ctx context.Context) (string, string, error) {
	policyID, err := requiredValue(ctx, keyCustomPolicyID)
	if err != nil {
		return "", "", fmt.Errorf("sync a custom policy first: %w", err)
	}
	version, err := requiredValue(ctx, keyCustomPolicyVersion)
	if err != nil {
		return "", "", fmt.Errorf("sync a custom policy first: %w", err)
	}
	return policyID, version, nil
}

// customPolicyGone reports whether a delete answer leaves no record.
func customPolicyGone(resp *httpx.Response) bool {
	return resp.Succeeded() || resp.StatusCode == http.StatusNotFound
}

// removeCustomPolicy deletes a custom policy version and returns nil when it is gone.
func (s *Steps) removeCustomPolicy(ctx context.Context, policyID, version string) error {
	resp, err := s.doAuthenticatedRaw(ctx, http.MethodDelete, customPolicyVersionPath(policyID, version), nil)
	if err != nil {
		return fmt.Errorf("custom policy %s %s may remain: %w", policyID, version, err)
	}
	if !customPolicyGone(resp) {
		return fmt.Errorf("custom policy %s %s may remain: %w", policyID, version, responseError(resp))
	}
	return nil
}

// deleteCustomPolicyRequest builds the delete request for a custom policy cleanup id.
func deleteCustomPolicyRequest(id string) (string, string, func(*httpx.Response) bool, error) {
	policyID, version, found := strings.Cut(id, customPolicyVersionsPart)
	if !found || policyID == "" || version == "" {
		return "", "", nil, fmt.Errorf("custom policy cleanup id %q does not name a policy and a version", id)
	}
	return http.MethodDelete, customPolicyVersionPath(policyID, version), customPolicyGone, nil
}

// staleCustomPolicy is a fixture custom policy an earlier run left in the organisation.
type staleCustomPolicy struct {
	id, name, version string
}

// staleFixtureCustomPolicies returns the fixture policies synced at least staleCustomPolicyAge ago.
// A more recent fixture policy may belong to a running scenario and is reported as an error.
func staleFixtureCustomPolicies(items []map[string]any, now time.Time) ([]staleCustomPolicy, error) {
	var stale []staleCustomPolicy
	var errs []error
	for _, item := range items {
		name := firstString(item, []string{"name"})
		if !strings.HasPrefix(name, fixtureCustomPolicyPrefix) {
			continue
		}
		policy := staleCustomPolicy{
			id: firstString(item, []string{"uuid"}), name: name, version: firstString(item, []string{"version"}),
		}
		synced, err := time.Parse(time.RFC3339Nano, firstString(item, []string{"updatedAt", "createdAt"}))
		if err != nil || policy.id == "" || policy.version == "" {
			errs = append(errs, fmt.Errorf("custom policy %s %s has no uuid, version or sync time to judge it by", name, policy.version))
			continue
		}
		if age := now.Sub(synced); age < staleCustomPolicyAge {
			errs = append(errs, fmt.Errorf("custom policy %s %s was synced %s ago, by a run that may still be using it",
				name, policy.version, age.Round(time.Second)))
			continue
		}
		stale = append(stale, policy)
	}
	return stale, errors.Join(errs...)
}

// removeStaleFixtureCustomPolicies deletes the fixture custom policies earlier runs left behind,
// since a sync of a version the organisation already holds is refused.
func (s *Steps) removeStaleFixtureCustomPolicies(ctx context.Context) error {
	token, err := bearerToken(ctx)
	if err != nil {
		return err
	}
	base, err := s.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	if err != nil {
		return err
	}
	items, err := listCollectionPages(ctx, s.client, base, token, customPoliciesCollection, nil, nil)
	if err != nil {
		return fmt.Errorf("listing the organisation's custom policies: %w", err)
	}
	stale, err := staleFixtureCustomPolicies(items, time.Now())
	errs := []error{err}
	for _, policy := range stale {
		if err := s.removeCustomPolicy(ctx, policy.id, policy.version); err != nil {
			errs = append(errs, fmt.Errorf("removing custom policy %s left by an earlier run: %w", policy.name, err))
		}
	}
	return errors.Join(errs...)
}
