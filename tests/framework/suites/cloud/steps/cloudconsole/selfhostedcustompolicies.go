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
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	corecatalog "github.com/wso2/api-platform/tests/framework/core/catalog/cloudconsole"
	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	frameworkruntime "github.com/wso2/api-platform/tests/framework/core/runtime"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"github.com/wso2/api-platform/tests/framework/suites/cloud/setup/finalizer"
)

// kindCustomPolicy is a custom policy synced into the organisation, identified by its name. It is
// deleted after the APIs, since the platform refuses to delete a policy in use.
var kindCustomPolicy = cleanup.Kind{Name: "gateway-custom-policy", Order: cleanup.KindPolicy.Order}

const (
	customPoliciesCollection = "/gateway-custom-policies"
	customPolicyVersionsPart = "/versions/"

	// customPolicyVersion is the version of the custom policy a local gateway reports.
	customPolicyVersion = "v1.0.0"

	// keyCustomPolicyName holds the name of the custom policy the scenario's local gateway reports.
	keyCustomPolicyName = "cloudCustomPolicyName"
	// keyCustomPolicyID and keyCustomPolicyVersion hold the record of the last sync.
	keyCustomPolicyID      = "cloudCustomPolicyID"
	keyCustomPolicyVersion = "cloudCustomPolicyVersion"
)

// registerCustomPolicySteps binds the gateway manifest and custom policy steps.
func (s *Steps) registerCustomPolicySteps(sc stepRegistrar) {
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

// newCustomPolicy names a run-unique custom policy, records it in the scenario, and returns the
// files that make a gateway report it as custom: its definition and a build manifest listing it.
func newCustomPolicy(ctx context.Context) (map[string][]byte, error) {
	if err := generateResourceAndStore(ctx, "it-cp", keyCustomPolicyName); err != nil {
		return nil, err
	}
	name, err := requiredValue(ctx, keyCustomPolicyName)
	if err != nil {
		return nil, err
	}
	return customPolicyFiles(name), nil
}

// customPolicyFiles returns the definition and build manifest of a custom policy, by their paths in
// a gateway's staging directory.
func customPolicyFiles(name string) map[string][]byte {
	definition := fmt.Sprintf(`name: %s
version: %s
displayName: IT Custom Basic
description: Sets a header on each upstream request.
parameters:
  type: object
  additionalProperties: false
  properties:
    headerValue:
      type: string
      description: Value of the header.
  required:
    - headerValue
systemParameters:
  type: object
  additionalProperties: false
  properties: {}
`, name, customPolicyVersion)
	manifest := fmt.Sprintf(`version: v1
policies:
  - name: %s
    version: %s
    filePath: ./policies/%s
`, name, customPolicyVersion, name)
	return map[string][]byte{
		"custom-policies/definitions/" + name + "-" + customPolicyVersion + ".yaml": []byte(definition),
		"custom-policies/build-manifest.yaml":                                       []byte(manifest),
	}
}

// assertManifestReportsPolicy waits until the self-hosted gateway's manifest reports a policy and
// checks whether it is reported as custom or as built in.
func (s *Steps) assertManifestReportsPolicy(ctx context.Context, rawName, version, kind string) error {
	id, err := requiredValue(ctx, keySelfHostedGatewayID)
	if err != nil {
		return err
	}
	name, err := expandCloudValue(ctx, rawName)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, localGatewayStateTimeout)
	defer cancel()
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

// syncCustomPolicy syncs a policy from the self-hosted gateway's manifest into the organisation.
// The policy is registered for cleanup by name before the request, so a sync whose answer is lost
// is still removed.
func (s *Steps) syncCustomPolicy(ctx context.Context, rawName, version string) error {
	id, err := requiredValue(ctx, keySelfHostedGatewayID)
	if err != nil {
		return err
	}
	name, err := expandCloudValue(ctx, rawName)
	if err != nil {
		return err
	}
	tcontext.Remove(ctx, keyCustomPolicyID)
	tcontext.Remove(ctx, keyCustomPolicyVersion)
	if err := cleanup.Register(ctx, cleanup.Resource{
		Kind: kindCustomPolicy, ID: name, Actor: resourceActor, Description: "custom policy " + name,
	}); err != nil {
		return fmt.Errorf("registering custom policy %s for cleanup: %w", name, err)
	}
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
	wait := s.customPolicyListingWait()
	ctx, cancel := context.WithTimeout(ctx, wait.Timeout)
	defer cancel()
	var items []map[string]any
	err = retry.Await(ctx, wait,
		func(ctx context.Context) ([]map[string]any, error) {
			listing, err := stableListing(ctx, func(ctx context.Context) ([]map[string]any, error) {
				return listCollectionPages(ctx, s.client, base, token, customPoliciesCollection, nil, s.funnel)
			}, customPolicyKey)
			if errors.Is(err, errListingUnsettled) {
				return nil, retry.Transient(err)
			}
			items = listing
			return listing, err
		}, func([]map[string]any) bool { return true }, "listing the organisation's custom policies")
	if err != nil {
		return err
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

// customPolicyListingWait returns the pacing of the waits for a settled custom policy listing.
func (s *Steps) customPolicyListingWait() retry.Options {
	wait := s.policyListing
	if wait.Timeout <= 0 {
		wait.Timeout = customPolicyListingTimeout
	}
	if wait.Interval <= 0 {
		wait.Interval = 2 * time.Second
	}
	return wait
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
		if name, err := requiredValue(ctx, keyCustomPolicyName); err == nil {
			deregister(ctx, kindCustomPolicy, name)
		}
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

// customPolicyLeftovers lists the organisation's custom policies as leftovers, each identified by
// its uuid and version and named by its policy name.
func customPolicyLeftovers(ctx context.Context, client *httpx.Client, base, token string) ([]finalizer.Leftover, error) {
	items, err := listCollection(ctx, client, base, token, customPoliciesCollection)
	leftovers := make([]finalizer.Leftover, 0, len(items))
	for _, item := range items {
		policyID := firstString(item, []string{"uuid"})
		version := firstString(item, []string{"version"})
		name := firstString(item, []string{"name"})
		if policyID == "" || version == "" || name == "" {
			continue
		}
		leftovers = append(leftovers, finalizer.Leftover{ID: policyID + customPolicyVersionsPart + version, Names: []string{name}})
	}
	return leftovers, err
}

// deleteCustomPolicyVersion deletes the custom policy version an id of the form uuid/versions/version
// names. A record that is already gone is not an error.
func deleteCustomPolicyVersion(ctx context.Context, client *httpx.Client, base, token, id string) error {
	policyID, version, found := strings.Cut(id, customPolicyVersionsPart)
	if !found || policyID == "" || version == "" {
		return fmt.Errorf("custom policy id %q does not name a policy and a version", id)
	}
	resp, err := client.Do(ctx, httpx.Request{
		Method:  http.MethodDelete,
		URL:     cloudAPIURL(base, customPolicyVersionPath(policyID, version)),
		Headers: map[string]string{"Authorization": "Bearer " + liveConsoleToken(token)},
	}, 0, 0)
	if err != nil {
		return err
	}
	if !customPolicyGone(resp) {
		return responseError(resp)
	}
	return nil
}

// stableCustomPolicyLeftovers lists the custom policies until two consecutive listings agree.
func stableCustomPolicyLeftovers(ctx context.Context, client *httpx.Client, base, token string) ([]finalizer.Leftover, error) {
	return stableListing(ctx, func(ctx context.Context) ([]finalizer.Leftover, error) {
		return customPolicyLeftovers(ctx, client, base, token)
	}, func(leftover finalizer.Leftover) string { return leftover.ID })
}

// customPolicyKey identifies a listed custom policy version.
func customPolicyKey(item map[string]any) string {
	return firstString(item, []string{"uuid"}) + customPolicyVersionsPart + firstString(item, []string{"version"})
}

// deleteCustomPolicyVersionRetrying is deleteCustomPolicyVersion retried for finalizerDeleteTimeout,
// for a platform that refuses or fails a delete for a while.
func deleteCustomPolicyVersionRetrying(ctx context.Context, client *httpx.Client, base, token, id string) error {
	if _, _, found := strings.Cut(id, customPolicyVersionsPart); !found {
		return deleteCustomPolicyVersion(ctx, client, base, token, id)
	}
	ctx, cancel := context.WithTimeout(ctx, finalizerDeleteTimeout)
	defer cancel()
	return retry.Await(ctx, retry.Options{Timeout: finalizerDeleteTimeout, Interval: 5 * time.Second},
		func(ctx context.Context) (bool, error) {
			if err := deleteCustomPolicyVersion(ctx, client, base, token, id); err != nil {
				return false, retry.Transient(err)
			}
			return true, nil
		}, func(deleted bool) bool { return deleted }, "deleting custom policy "+id)
}

// customPolicySweep is the finalizer's view of the organisation's custom policies.
func customPolicySweep(client *httpx.Client, base, token string) finalizer.Collection {
	return finalizer.Collection{
		Name:    customPoliciesCollection,
		Timeout: finalizerCollectionBudget,
		List: func(ctx context.Context) ([]finalizer.Leftover, error) {
			leftovers, err := stableCustomPolicyLeftovers(ctx, client, base, token)
			if errors.Is(err, errCollectionNotServed) && !errors.Is(err, errListingInterrupted) && len(leftovers) == 0 {
				return nil, nil
			}
			return leftovers, err
		},
		Delete: func(ctx context.Context, id string) error {
			return deleteCustomPolicyVersionRetrying(ctx, client, base, token, id)
		},
	}
}

// customPolicyDeleter deletes every version of the custom policy a cleanup id names.
func customPolicyDeleter(topo *frameworkruntime.Topology, client *httpx.Client) cleanup.Deleter {
	return func(ctx context.Context, resource cleanup.Resource) error {
		base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
		if err != nil {
			return err
		}
		token, err := bearerToken(ctx)
		if err != nil {
			return err
		}
		for range maxStableListings {
			leftovers, err := stableCustomPolicyLeftovers(ctx, client, base, token)
			if err != nil {
				return fmt.Errorf("listing custom policies to remove %s: %w", resource.ID, err)
			}
			var errs []error
			found := false
			for _, leftover := range leftovers {
				if leftover.Names[0] == resource.ID {
					found = true
					errs = append(errs, deleteCustomPolicyVersionRetrying(ctx, client, base, token, leftover.ID))
				}
			}
			if err := errors.Join(errs...); err != nil || !found {
				return err
			}
		}
		return fmt.Errorf("custom policy %s is still listed after it was deleted", resource.ID)
	}
}

const (
	// maxStableListings bounds the listings stableListing reads.
	maxStableListings = 4
	// customPolicyListingTimeout bounds the wait for a settled listing of the custom policies.
	customPolicyListingTimeout = time.Minute
)

var (
	// errListingUnsettled reports a collection that changed in every listing stableListing read.
	errListingUnsettled = errors.New("the collection kept changing")
	// errListingInterrupted reports a listing that failed after an earlier listing succeeded.
	errListingInterrupted = errors.New("a later listing of the collection failed")
)

// stableListing lists a paged collection until two consecutive listings hold the same entries, as
// key identifies them, since a collection that changes between pages can be read with an entry
// skipped. When it cannot settle, or a listing fails, it returns every entry it read together with
// the error.
func stableListing[T any](ctx context.Context, list func(context.Context) ([]T, error), key func(T) string) ([]T, error) {
	seen := map[string]T{}
	var previous []string
	for range maxStableListings {
		current, err := list(ctx)
		keys := make([]string, 0, len(current))
		for _, item := range current {
			seen[key(item)] = item
			keys = append(keys, key(item))
		}
		if err != nil {
			if previous != nil {
				err = fmt.Errorf("%w: %w", errListingInterrupted, err)
			}
			return sortedValues(seen), err
		}
		slices.Sort(keys)
		if previous != nil && slices.Equal(keys, previous) {
			return current, nil
		}
		previous = keys
	}
	return sortedValues(seen), fmt.Errorf("%w over %d listings", errListingUnsettled, maxStableListings)
}

// sortedValues returns the values of entries in the order of their keys.
func sortedValues[T any](entries map[string]T) []T {
	keys := slices.Sorted(maps.Keys(entries))
	values := make([]T, 0, len(keys))
	for _, k := range keys {
		values = append(values, entries[k])
	}
	return values
}
