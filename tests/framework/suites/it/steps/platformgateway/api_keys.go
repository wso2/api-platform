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

package platformgateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/runtime"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

// apiKeyOwners maps the API kind a step names onto the controller collection that owns its
// API keys and the cleanup kind that deletes them.
var apiKeyOwners = map[string]struct {
	collection string
	kind       cleanup.Kind
}{
	"SOAP API": {collSoapAPIs, cleanup.KindSoapAPIKey},
}

// apiKeyCollections maps each API key cleanup kind onto the collection of the API that owns it.
var apiKeyCollections = map[cleanup.Kind]string{
	cleanup.KindSoapAPIKey: collSoapAPIs,
}

func (g *Gateway) registerAPIKeySteps(sc *godog.ScenarioContext) {
	sc.Step(`^I create an API key "([^"]*)" for the (SOAP API) "([^"]*)"$`, g.createAPIKey)
}

// createAPIKey creates an API key for a controller API through the service request funnel, so
// the creation response is published for the next assertion. A created key is registered for
// cleanup at once as the admin that created it; if registration fails, the step fails and the
// key is deleted on a best-effort basis. A rejected creation registers nothing and is left for
// the next step to assert.
func (g *Gateway) createAPIKey(ctx context.Context, keyExpr, apiKind, apiExpr string) error {
	owner, ok := apiKeyOwners[apiKind]
	if !ok {
		return fmt.Errorf("unknown API kind %q for an API key", apiKind)
	}
	keyName, err := stepscommon.Expand(ctx, keyExpr)
	if err != nil {
		return err
	}
	apiName, err := stepscommon.Expand(ctx, apiExpr)
	if err != nil {
		return err
	}
	keyName, apiName = strings.TrimSpace(keyName), strings.TrimSpace(apiName)
	if keyName == "" || apiName == "" {
		return fmt.Errorf("an API key needs a key name and an API name, got %q and %q", keyName, apiName)
	}

	keysPath := owner.collection + "/" + url.PathEscape(apiName) + "/api-keys"
	createURL, err := g.serviceURL(ctx, "gateway-controller", keysPath)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]string{"name": keyName})
	if err != nil {
		return err
	}
	headers := g.headerWith(ctx, "Content-Type", "application/json")
	if err := g.invokeService(ctx, http.MethodPost, createURL, headers, payload); err != nil {
		return err
	}
	resp, err := httpx.Published(ctx)
	if err != nil || resp == nil || !resp.Succeeded() {
		return nil //nolint:nilerr // the response is the assertion; the next Then reads it
	}

	if err := cleanup.Register(ctx, cleanup.Resource{
		Kind: owner.kind, ID: apiName + "/" + keyName, Actor: "admin",
		Description: "created by " + scenarioLabel(ctx),
	}); err != nil {
		deleteURL, urlErr := g.serviceURL(ctx, "gateway-controller", keysPath+"/"+url.PathEscape(keyName))
		if urlErr == nil {
			if deleteErr := g.compensateDelete(ctx, deleteURL, g.scenarioHeaders(ctx)); deleteErr != nil {
				return fmt.Errorf("registering %s API key %q of %q for cleanup: %w; compensation failed: %v",
					apiKind, keyName, apiName, err, deleteErr)
			}
		}
		return fmt.Errorf("registering %s API key %q of %q for cleanup: %w", apiKind, keyName, apiName, err)
	}
	return nil
}

// registerAPIKeyDeleters registers the cleanup deleters for API keys of controller APIs.
func registerAPIKeyDeleters(reg *cleanup.Registry, topo *runtime.Topology, client *httpx.Client) {
	for kind, collection := range apiKeyCollections {
		reg.RegisterDeleter(kind, func(ctx context.Context, res cleanup.Resource) error {
			endpoint, err := managementEndpointOf(topo)
			if err != nil {
				return err
			}
			return endpoint.deleteAPIKey(ctx, client, collection, res.ID)
		})
	}
}

// deleteAPIKey revokes an API key recorded as "<api>/<key>". A 404 means the key, or the API
// that owned it, is already gone, which is success for a sweep.
func (e managementEndpoint) deleteAPIKey(ctx context.Context, client *httpx.Client, collection, id string) error {
	apiName, keyName, ok := strings.Cut(id, "/")
	if !ok || apiName == "" || keyName == "" {
		return fmt.Errorf("invalid API key cleanup record %q: want <api>/<key>", id)
	}
	resp, err := client.Do(ctx, httpx.Request{
		Method: http.MethodDelete,
		URL: e.restURL + ManagementBasePathForVersion(e.version) + collection + "/" +
			url.PathEscape(apiName) + "/api-keys/" + url.PathEscape(keyName),
		Headers: map[string]string{"Authorization": e.authorization},
	}, 1, 0)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusNotFound && !resp.Succeeded() {
		return &deleteError{resp: resp}
	}
	return nil
}
