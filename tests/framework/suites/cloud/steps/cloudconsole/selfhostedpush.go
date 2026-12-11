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
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// This file covers what a self-hosted gateway sends to the cloud on its own: a REST API created on
// the gateway is pushed to the cloud as a read-only API of its project, and deleting it on the
// gateway undeploys it there. The gateway's management API is the local controller's, which the
// test overlay opens to the admin user.

const (
	// keyLocalGatewayManagement is the local controller's management API base.
	keyLocalGatewayManagement = "cloudLocalGatewayManagement"

	// syncDisabledOverlay turns off the gateway's two-way sync with its control plane while it
	// stays connected.
	syncDisabledOverlay = "tests/framework/core/catalog/overlays/dp-to-cp-sync-disabled.toml"

	// localGatewayAdmin is the test administrator gateway-controller-storage.toml gives every
	// test gateway.
	localGatewayAdmin = "admin"

	gatewaySpecVersion     = "gateway.api-platform.wso2.com/v1"
	gatewayProjectIDHeader = "gateway.api-platform.wso2.com/project-id"

	// gatewayAPIOperation is the one operation a gateway-created API serves.
	gatewayAPIOperation = "/posts/1"

	// keyGatewayAPIManagementPrefix, followed by an API's name, holds the management API of the
	// local gateway that created it, for its cleanup.
	keyGatewayAPIManagementPrefix = "cloudGatewayAPIManagement:"
)

// kindGatewayOriginatedAPI is a REST API a local gateway created and pushed to the cloud. The cloud
// refuses to delete it while it is deployed, and only the gateway that created it can undeploy it,
// so its cleanup deletes it there first. It goes before the cloud's own APIs, while the gateway
// still runs.
var kindGatewayOriginatedAPI = cleanup.Kind{Name: "gateway-originated-api", Order: cleanup.KindAPI.Order - 1}

func (s *Steps) registerSelfHostedPushSteps(sc stepRegistrar) {
	sc.Step(`^I create a REST API on the local self-hosted APIP gateway in the APIP test project$`, s.createAPIOnLocalGateway)
	sc.Step(`^I delete the REST API on the local self-hosted APIP gateway$`, s.deleteAPIOnLocalGateway)
	sc.Step(`^the cloud should hold the REST API from the local gateway as a read-only API of the APIP test project$`, s.assertPushedAPI)
	sc.Step(`^the cloud should not hold the REST API from the local gateway within (\d+) seconds$`, s.assertAPINotPushed)
	sc.Step(`^the REST API from the local gateway should be (deployed|undeployed) on the self-hosted APIP gateway in the cloud$`, s.assertPushedAPIDeployment)
}

// gatewayRESTAPI is the RestApi resource the gateway's management API takes: one GET operation on
// the testbench backend, in the given project.
func gatewayRESTAPI(name, project, backend string) map[string]any {
	return map[string]any{
		"apiVersion": gatewaySpecVersion,
		"kind":       "RestApi",
		"metadata": map[string]any{
			"name":        name,
			"annotations": map[string]any{gatewayProjectIDHeader: project},
		},
		"spec": map[string]any{
			"displayName": name,
			"version":     "v1",
			"context":     "/" + name + "/v1",
			"upstream":    map[string]any{"main": map[string]any{"url": backend}},
			"operations":  []any{map[string]any{"method": http.MethodGet, "path": gatewayAPIOperation}},
		},
	}
}

// createAPIOnLocalGateway creates a REST API on the local gateway, as its operator would, in the
// APIP test project. The cloud's copy is registered for cleanup before the create, under the name
// the gateway gives it, so a push that happens after a failed step is still removed.
func (s *Steps) createAPIOnLocalGateway(ctx context.Context) error {
	project, err := requiredValue(ctx, keyProjectID)
	if err != nil {
		return fmt.Errorf("find the APIP test project first: %w", err)
	}
	if err := generateResourceAndStore(ctx, "syn-gwapi", keyAPIID); err != nil {
		return err
	}
	name, err := requiredValue(ctx, keyAPIID)
	if err != nil {
		return err
	}
	backend, err := testbenchURL(backendEnv, defaultBackend)
	if err != nil {
		return err
	}
	if err := cleanup.Register(ctx, cleanup.Resource{
		Kind: kindGatewayOriginatedAPI, ID: name, Actor: resourceActor, Description: "REST API " + name + " pushed by a local gateway",
	}); err != nil {
		return err
	}
	management, err := requiredValue(ctx, keyLocalGatewayManagement)
	if err != nil {
		return fmt.Errorf("start a local APIP gateway first: %w", err)
	}
	if err := tcontext.Set(ctx, keyGatewayAPIManagementPrefix+name, management); err != nil {
		return err
	}
	status, body, err := s.localGatewayRequest(ctx, http.MethodPost, "/rest-apis", gatewayRESTAPI(name, project, backend))
	if err != nil {
		return err
	}
	if status != http.StatusCreated {
		return fmt.Errorf("creating REST API %s on the local gateway: status %d: %s", name, status, body)
	}
	return nil
}

// deleteAPIOnLocalGateway deletes the scenario's REST API on the local gateway. The cloud's copy
// stays registered: the gateway undeploys it there, and the cloud keeps the API.
func (s *Steps) deleteAPIOnLocalGateway(ctx context.Context) error {
	name, err := requiredValue(ctx, keyAPIID)
	if err != nil {
		return err
	}
	status, body, err := s.localGatewayRequest(ctx, http.MethodDelete, "/rest-apis/"+url.PathEscape(name), nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("deleting REST API %s on the local gateway: status %d: %s", name, status, body)
	}
	return nil
}

// localGatewayRequest sends one request to the local controller's management API as its admin.
func (s *Steps) localGatewayRequest(ctx context.Context, method, path string, payload any) (int, string, error) {
	base, err := requiredValue(ctx, keyLocalGatewayManagement)
	if err != nil {
		return 0, "", fmt.Errorf("start a local APIP gateway first: %w", err)
	}
	return managementRequest(ctx, base, method, path, payload)
}

// gatewayOriginatedAPIDeleter deletes a gateway-created API on the local gateway that created it,
// which undeploys it in the cloud, then deletes the cloud's copy, waiting while the cloud still
// reports it deployed. An API the gateway no longer holds, or a gateway this run no longer knows,
// leaves only the cloud's copy to delete.
func gatewayOriginatedAPIDeleter(deleteCloudCopy cleanup.Deleter) cleanup.Deleter {
	return func(ctx context.Context, resource cleanup.Resource) error {
		if value, ok := tcontext.Get(ctx, keyGatewayAPIManagementPrefix+resource.ID); ok {
			if base, ok := value.(string); ok && base != "" {
				status, body, err := managementRequest(ctx, base, http.MethodDelete, "/rest-apis/"+url.PathEscape(resource.ID), nil)
				if err != nil {
					return err
				}
				if status != http.StatusOK && status != http.StatusNoContent && status != http.StatusNotFound {
					return fmt.Errorf("deleting REST API %s on its local gateway: status %d: %s", resource.ID, status, body)
				}
			}
		}
		return waitOutConflicts(deleteCloudCopy)(ctx, resource)
	}
}

// managementRequest sends one request to a local controller's management API as its admin.
func managementRequest(ctx context.Context, base, method, path string, payload any) (int, string, error) {
	req := httpx.Request{
		Method: method,
		URL:    base + path,
		Headers: map[string]string{
			"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(localGatewayAdmin+":"+localGatewayAdmin)),
		},
	}
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return 0, "", err
		}
		req.Body, req.ContentType = encoded, "application/json"
	}
	resp, err := httpx.NewClient(httpx.Options{Timeout: 30 * time.Second}).Do(ctx, req, 0, 0)
	if err != nil {
		return 0, "", fmt.Errorf("%s %s on the local gateway: %w", method, path, err)
	}
	return resp.StatusCode, string(resp.Body), nil
}

// pushedAPI is what the cloud's copy of a gateway-created API must report.
type pushedAPI struct {
	ReadOnly  bool   `json:"readOnly"`
	ProjectID string `json:"projectId"`
	Context   string `json:"context"`
}

// pushedAPIDifference says how the cloud's copy differs from what the gateway pushed, or "" when
// it matches.
func pushedAPIDifference(body []byte, project, name string) string {
	var got pushedAPI
	if err := json.Unmarshal(body, &got); err != nil {
		return "the REST API is not JSON: " + err.Error()
	}
	var problems []string
	if !got.ReadOnly {
		problems = append(problems, "it is not read-only")
	}
	if got.ProjectID != project {
		problems = append(problems, fmt.Sprintf("its project is %q, not %q", got.ProjectID, project))
	}
	if !strings.Contains(got.Context, "/"+name) {
		problems = append(problems, fmt.Sprintf("its context %q is not the gateway's", got.Context))
	}
	return strings.Join(problems, "; ")
}

// assertPushedAPI waits until the cloud holds the gateway's REST API as a read-only API of the
// APIP test project, with the context the gateway gave it.
func (s *Steps) assertPushedAPI(ctx context.Context) error {
	project, err := requiredValue(ctx, keyProjectID)
	if err != nil {
		return err
	}
	name, err := requiredValue(ctx, keyAPIID)
	if err != nil {
		return err
	}
	return retry.Await(ctx, retry.Options{Timeout: propagationTimeout(s.topo), Interval: 3 * time.Second},
		func(ctx context.Context) (string, error) {
			resp, err := s.doAuthenticatedRaw(ctx, http.MethodGet, "/rest-apis/"+url.PathEscape(name), nil)
			if err != nil {
				return "", retry.Transient(err)
			}
			if resp.StatusCode == http.StatusNotFound {
				return "the cloud does not hold it yet", nil
			}
			if resp.StatusCode != http.StatusOK {
				return "", retry.Transient(responseError(resp))
			}
			return pushedAPIDifference(resp.Body, project, name), nil
		},
		func(difference string) bool { return difference == "" },
		fmt.Sprintf("waiting for the cloud to hold REST API %s from the local gateway", name))
}

// assertAPINotPushed checks for the whole window that the cloud never holds the gateway's REST
// API. A plain loop, since retry.Await floors its timeout above the windows used here.
func (s *Steps) assertAPINotPushed(ctx context.Context, seconds int) error {
	name, err := requiredValue(ctx, keyAPIID)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for {
		resp, err := s.doAuthenticatedRaw(ctx, http.MethodGet, "/rest-apis/"+url.PathEscape(name), nil)
		if err != nil {
			return err
		}
		switch resp.StatusCode {
		case http.StatusNotFound:
		case http.StatusOK:
			return fmt.Errorf("the cloud holds REST API %s although the local gateway does not sync with it", name)
		default:
			return responseError(resp)
		}
		if !time.Now().Before(deadline) {
			deregister(ctx, kindGatewayOriginatedAPI, name)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

// assertPushedAPIDeployment waits until the cloud reports the gateway's REST API deployed, or no
// longer deployed, on the scenario's self-hosted gateway.
func (s *Steps) assertPushedAPIDeployment(ctx context.Context, state string) error {
	gateway, err := requiredValue(ctx, keySelfHostedGatewayID)
	if err != nil {
		return err
	}
	return s.awaitDeployedOn(ctx, gateway, state == "deployed")
}

// setLocalGatewayManagement records the local controller's management API base.
func setLocalGatewayManagement(ctx context.Context, restEndpoint string) error {
	return tcontext.Set(ctx, keyLocalGatewayManagement, strings.TrimRight(restEndpoint, "/")+"/api/management/v1")
}
