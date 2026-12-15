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
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

const (
	// echoBackendEnv overrides the backend deployment overrides are pointed at.
	echoBackendEnv = "CLOUD_IT_ECHO_BACKEND_URL"
	// defaultEchoBackend is the testbench echo service, which answers with the request it received.
	defaultEchoBackend = "https://development-wso2cloud.gateway.dev.cloud.wso2.com/apip-testbench-mocks/echo"
)

// testbenchURL reads the https base URL of a testbench service from the environment, falling
// back to the given default, without a trailing slash. With CLOUD_IT_LOCAL_DATA_PLANE on, the
// testbench of a cloud on the developer's machine is accepted as well: http on a .localhost host.
func testbenchURL(env, fallback string) (string, error) {
	value := strings.TrimSpace(os.Getenv(env))
	if value == "" {
		value = fallback
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" ||
		(parsed.Scheme != "https" && !(localDataPlaneEnabled() && approvedLocalDataPlaneTarget(parsed))) {
		return "", fmt.Errorf("%s must be an https URL with a host, or http on a .localhost host with %s on",
			env, cloudLocalDataPlaneEnv)
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", fmt.Errorf("%s is a base URL that paths are added to, so it takes no query or fragment", env)
	}
	return strings.TrimRight(value, "/"), nil
}

// deployedTimeout bounds how long a deployment on a gateway may take to report DEPLOYED.
const deployedTimeout = 10 * time.Minute

// buildIDPattern is the shape of a build identifier: the day it was prepared and that day's index.
var buildIDPattern = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-[1-9]\d*$`)

// isBuildID reports whether id is a real calendar day followed by that day's index.
func isBuildID(id string) bool {
	match := buildIDPattern.FindStringSubmatch(id)
	if match == nil {
		return false
	}
	_, err := time.Parse(time.DateOnly, match[1])
	return err == nil
}

// deploymentRequestKeys lists the values a deployment request table may carry.
var deploymentRequestKeys = map[string]bool{
	"environment": true, "gatewayId": true, "gatewayIds": true,
	"buildId": true, "fromEnvironment": true, "parameters": true,
}

// apiScopePath is the project-and-API prefix of the cloud-extension build and deployment routes
// for the synthetic REST API.
func apiScopePath(ctx context.Context) (string, error) {
	return refScopePath(ctx, primaryAPI)
}

// refScopePath is the project-and-API prefix of the build and deployment routes for the API a ref
// points at. A route under it still needs the ref's kind.
func refScopePath(ctx context.Context, ref apiRef) (string, error) {
	projectID, err := requiredValue(ctx, keyProjectID)
	if err != nil {
		return "", err
	}
	apiID, err := requiredValue(ctx, ref.id)
	if err != nil {
		return "", err
	}
	return "/projects/" + url.PathEscape(projectID) + "/apis/" + url.PathEscape(apiID), nil
}

// optionalValue reads a scenario value that may be unset.
func optionalValue(ctx context.Context, key string) string {
	value, err := tcontext.ResolveString(ctx, key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

// ownBuildState drops the builds a previous scenario recorded for the synthetic REST API.
func ownBuildState(ctx context.Context) error {
	return ownBuildsOf(ctx, primaryAPI, keyBuildID, keyBuildMetadata, keyBuildMetadataOf)
}

// ownBuildsOf drops the builds, and the related keys, that the scenario state holds for an API
// other than the one a ref points at now. Scenario state lives as long as the runner and a build
// id is a day and an index that is only unique within one API, so builds recorded for another API
// must not be mistaken for this API's.
func ownBuildsOf(ctx context.Context, ref apiRef, related ...string) error {
	apiID, err := requiredValue(ctx, ref.id)
	if err != nil {
		return err
	}
	if optionalValue(ctx, ref.buildsOwner) == apiID {
		return nil
	}
	for _, key := range append([]string{ref.builds}, related...) {
		if err := tcontext.Set(ctx, key, ""); err != nil {
			return err
		}
	}
	return tcontext.Set(ctx, ref.buildsOwner, apiID)
}

// ownRefBuilds drops the builds the scenario state holds for an API other than the one a ref
// points at, with the related keys of the synthetic REST API's builds.
func ownRefBuilds(ctx context.Context, ref apiRef) error {
	if ref.builds == primaryAPI.builds {
		return ownBuildState(ctx)
	}
	return ownBuildsOf(ctx, ref)
}

// appendBuild adds a build to the builds the scenario saw for the API a ref points at.
func appendBuild(ctx context.Context, ref apiRef, buildID string) error {
	if err := ownRefBuilds(ctx, ref); err != nil {
		return err
	}
	if seen := optionalValue(ctx, ref.builds); seen != "" {
		buildID = seen + "," + buildID
	}
	return tcontext.Set(ctx, ref.builds, buildID)
}

// seenBuilds lists the builds the scenario saw for the API a ref points at, oldest first.
func seenBuilds(ctx context.Context, ref apiRef) ([]string, error) {
	if err := ownRefBuilds(ctx, ref); err != nil {
		return nil, err
	}
	seen := optionalValue(ctx, ref.builds)
	if seen == "" {
		return nil, nil
	}
	return strings.Split(seen, ","), nil
}

// seenBuild is the nth build, counted from 1, that the scenario saw for the API a ref points at.
func seenBuild(ctx context.Context, ref apiRef, n int) (string, error) {
	builds, err := seenBuilds(ctx, ref)
	if err != nil {
		return "", err
	}
	if n < 1 || n > len(builds) {
		return "", fmt.Errorf("build %d was not seen; the scenario has seen %d builds", n, len(builds))
	}
	return builds[n-1], nil
}

// prepareBuild prepares a build of the synthetic REST API, optionally recording metadata with it.
func (s *Steps) prepareBuild(ctx context.Context, table *godog.Table) error {
	metadata, err := tableValues(table)
	if err != nil {
		return err
	}
	scope, err := apiScopePath(ctx)
	if err != nil {
		return err
	}
	if err := ownBuildState(ctx); err != nil {
		return err
	}
	var body any
	recorded := map[string]any{}
	for key, value := range metadata {
		expanded, err := expandCloudValue(ctx, value)
		if err != nil {
			return err
		}
		recorded[key] = expanded
	}
	if len(recorded) > 0 {
		body = map[string]any{"metadata": recorded}
	}
	resp, err := s.doAuthenticated(ctx, http.MethodPost, scope+"/builds", body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated {
		return responseError(resp)
	}
	buildID, err := stringField(resp, "buildId")
	if err != nil {
		return fmt.Errorf("preparing a build: %w", err)
	}
	encoded := ""
	if len(recorded) > 0 {
		raw, err := json.Marshal(recorded)
		if err != nil {
			return err
		}
		encoded = string(raw)
	}
	if err := tcontext.Set(ctx, keyBuildMetadata, encoded); err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyBuildMetadataOf, buildID); err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyBuildID, buildID); err != nil {
		return err
	}
	if prepared := optionalValue(ctx, keyBuildIDs); prepared != "" {
		buildID = prepared + "," + buildID
	}
	return tcontext.Set(ctx, keyBuildIDs, buildID)
}

// latestPreparedBuild is the most recently prepared build of the scenario's API.
func latestPreparedBuild(ctx context.Context) (string, error) {
	if err := ownBuildState(ctx); err != nil {
		return "", err
	}
	prepared, err := requiredValue(ctx, keyBuildIDs)
	if err != nil {
		return "", fmt.Errorf("no build has been prepared: %w", err)
	}
	ids := strings.Split(prepared, ",")
	return ids[len(ids)-1], nil
}

func (s *Steps) assertBuildIDShape(ctx context.Context) error {
	id, err := latestPreparedBuild(ctx)
	if err != nil {
		return err
	}
	if !isBuildID(id) {
		return fmt.Errorf("build id %q is not a day and index such as 2026-01-31-1", id)
	}
	return nil
}

// fetchBuilds lists the synthetic REST API's builds, newest first.
func (s *Steps) fetchBuilds(ctx context.Context) ([]map[string]any, error) {
	scope, err := apiScopePath(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := s.doAuthenticatedRaw(ctx, http.MethodGet, scope+"/builds", nil)
	if err != nil {
		return nil, retry.Transient(err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, retry.Transient(responseError(resp))
	}
	items, err := listItems(resp)
	if err != nil {
		return nil, retry.Transient(fmt.Errorf("decoding builds: %w", err))
	}
	return items, nil
}

func buildPositions(items []map[string]any) map[string]int {
	positions := make(map[string]int, len(items))
	for index, item := range items {
		if id, ok := item["buildId"].(string); ok {
			positions[id] = index
		}
	}
	return positions
}

// awaitBuilds waits until every given build is listed and returns the list.
func (s *Steps) awaitBuilds(ctx context.Context, ids []string) ([]map[string]any, error) {
	var listed []map[string]any
	err := retry.Await(ctx, retry.Options{Timeout: propagationTimeout(s.topo), Interval: 3 * time.Second},
		s.fetchBuilds,
		func(items []map[string]any) bool {
			positions := buildPositions(items)
			for _, id := range ids {
				if _, ok := positions[id]; !ok {
					return false
				}
			}
			listed = items
			return true
		}, "waiting for builds "+strings.Join(ids, ", ")+" to be listed")
	return listed, err
}

// assertBuildListed checks that the build the scenario last prepared is listed, with the metadata
// it was prepared with. That is the build a prepare recorded, which a later deployment's build does
// not replace; without a prepare it is the latest build the scenario saw.
func (s *Steps) assertBuildListed(ctx context.Context) error {
	if err := ownBuildState(ctx); err != nil {
		return err
	}
	id := optionalValue(ctx, keyBuildMetadataOf)
	if id == "" {
		latest, err := latestPreparedBuild(ctx)
		if err != nil {
			return err
		}
		id = latest
	}
	encoded := optionalValue(ctx, keyBuildMetadata)
	listed, err := s.awaitBuilds(ctx, []string{id})
	if err != nil {
		return err
	}
	if encoded == "" {
		return nil
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(encoded), &want); err != nil {
		return err
	}
	got, _ := listed[buildPositions(listed)[id]]["metadata"].(map[string]any)
	if !reflect.DeepEqual(want, got) {
		return fmt.Errorf("build %s lists metadata %v, want %v", id, got, want)
	}
	return nil
}

// assertBuildsNewestFirst checks that every prepared build is listed and that a later build is
// listed before an earlier one.
func (s *Steps) assertBuildsNewestFirst(ctx context.Context) error {
	prepared, err := requiredValue(ctx, keyBuildIDs)
	if err != nil {
		return fmt.Errorf("no build has been prepared: %w", err)
	}
	ids := strings.Split(prepared, ",")
	if len(ids) < 2 {
		return fmt.Errorf("ordering needs at least two prepared builds, have %d", len(ids))
	}
	listed, err := s.awaitBuilds(ctx, ids)
	if err != nil {
		return err
	}
	positions := buildPositions(listed)
	for i := 1; i < len(ids); i++ {
		if positions[ids[i]] >= positions[ids[i-1]] {
			return fmt.Errorf("build %s was prepared after %s but is not listed before it (positions %d and %d)",
				ids[i], ids[i-1], positions[ids[i]], positions[ids[i-1]])
		}
	}
	return nil
}

// buildDeploymentRequest turns a values table into the body of a deployment request.
func buildDeploymentRequest(ctx context.Context, values map[string]string) (map[string]any, error) {
	expanded := make(map[string]string, len(values))
	for key, value := range values {
		if !deploymentRequestKeys[key] {
			return nil, fmt.Errorf("unsupported deployment request value %q", key)
		}
		resolved, err := expandCloudValue(ctx, value)
		if err != nil {
			return nil, err
		}
		expanded[key] = strings.TrimSpace(resolved)
	}
	body := map[string]any{}
	for _, key := range []string{"environment", "buildId", "fromEnvironment"} {
		if expanded[key] != "" {
			body[key] = expanded[key]
		}
	}
	if expanded["gatewayId"] != "" && expanded["gatewayIds"] != "" {
		return nil, fmt.Errorf("a deployment request names either gatewayId or gatewayIds, not both")
	}
	var gateways []map[string]any
	if expanded["gatewayId"] != "" {
		gateways = append(gateways, map[string]any{"gatewayId": expanded["gatewayId"]})
	}
	for _, id := range strings.Split(expanded["gatewayIds"], ",") {
		if id = strings.TrimSpace(id); id != "" {
			gateways = append(gateways, map[string]any{"gatewayId": id})
		}
	}
	if expanded["parameters"] != "" {
		if len(gateways) != 1 {
			return nil, fmt.Errorf("parameters apply to exactly one named gateway, have %d", len(gateways))
		}
		var parameters map[string]string
		if err := json.Unmarshal([]byte(expanded["parameters"]), &parameters); err != nil {
			return nil, fmt.Errorf("deployment parameters are not a JSON object of strings: %w", err)
		}
		gateways[0]["parameters"] = parameters
	}
	if len(gateways) > 0 {
		body["gateways"] = gateways
	}
	return body, nil
}

// requestDeployment asks for a deployment through the project and environment route and publishes
// the response without requiring success, so a scenario can assert on a refusal.
func (s *Steps) requestDeployment(ctx context.Context, table *godog.Table) error {
	// The targets of an earlier request must not answer for this one if it creates none.
	tcontext.Remove(ctx, keyDeployedTargets)
	values, err := tableValues(table)
	if err != nil {
		return err
	}
	body, err := buildDeploymentRequest(ctx, values)
	if err != nil {
		return err
	}
	scope, err := apiScopePath(ctx)
	if err != nil {
		return err
	}
	resp, err := s.doAuthenticated(ctx, http.MethodPost, scope+"/deployments", body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated {
		return nil
	}
	return recordDeployments(ctx, resp)
}

// recordDeployments keeps what a successful request created: the build it deployed and the
// deployment on the active gateway.
func recordDeployments(ctx context.Context, resp *httpx.Response) error {
	items, err := listItems(resp)
	if err != nil {
		return fmt.Errorf("decoding the deployment response: %w", err)
	}
	build := ""
	targets := map[string]string{}
	for _, item := range items {
		gatewayID, _ := item["gatewayId"].(string)
		deploymentID, _ := item["deploymentId"].(string)
		if gatewayID == "" || deploymentID == "" {
			continue
		}
		targets[gatewayID] = deploymentID
		if id, _ := item["buildId"].(string); id != "" {
			build = id
		}
		if gatewayID == optionalValue(ctx, keyGatewayID) {
			if err := tcontext.Set(ctx, keyDeploymentID, deploymentID); err != nil {
				return err
			}
		}
	}
	encoded, err := json.Marshal(targets)
	if err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyDeployedTargets, string(encoded)); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyDeployedBuildID, build)
}

// stillDeployed are the statuses a deployment listing gives a gateway that serves, or is about to
// serve, the API.
var stillDeployed = map[string]bool{"DEPLOYED": true, "DEPLOYING": true}

// recordedTargets reads the deployments the last successful request created, by gateway.
func recordedTargets(ctx context.Context) (map[string]string, error) {
	encoded, err := requiredValue(ctx, keyDeployedTargets)
	if err != nil {
		return nil, fmt.Errorf("no deployment has been requested: %w", err)
	}
	targets := map[string]string{}
	if err := json.Unmarshal([]byte(encoded), &targets); err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("the deployment request created no deployment")
	}
	return targets, nil
}

// waitDeployedOnTargets waits until every deployment the last request created is DEPLOYED.
func (s *Steps) waitDeployedOnTargets(ctx context.Context) error {
	targets, err := recordedTargets(ctx)
	if err != nil {
		return err
	}
	apiID, err := requiredValue(ctx, keyAPIID)
	if err != nil {
		return err
	}
	return retry.Await(ctx, retry.Options{Timeout: deployedTimeout, Interval: 5 * time.Second},
		func(ctx context.Context) (string, error) {
			resp, err := s.doAuthenticatedRaw(ctx, http.MethodGet, "/rest-apis/"+url.PathEscape(apiID)+"/deployments", nil)
			if err != nil {
				return "", retry.Transient(err)
			}
			if resp.StatusCode != http.StatusOK {
				return "", retry.Transient(responseError(resp))
			}
			items, err := listItems(resp)
			if err != nil {
				return "", retry.Transient(fmt.Errorf("decoding APIP deployments: %w", err))
			}
			status := map[string]string{}
			for _, item := range items {
				deploymentID, _ := item["deploymentId"].(string)
				state, _ := item["status"].(string)
				status[deploymentID] = state
			}
			pending := make([]string, 0, len(targets))
			for gatewayID, deploymentID := range targets {
				if status[deploymentID] != "DEPLOYED" {
					pending = append(pending, gatewayID+": "+status[deploymentID])
				}
			}
			sort.Strings(pending)
			return strings.Join(pending, ", "), nil
		},
		func(pending string) bool { return pending == "" },
		"waiting for every requested deployment to be DEPLOYED")
}

// assertBuildCount waits until the synthetic REST API holds exactly the given number of builds.
func (s *Steps) assertBuildCount(ctx context.Context, want int) error {
	return retry.Await(ctx, retry.Options{Timeout: propagationTimeout(s.topo), Interval: 3 * time.Second},
		s.fetchBuilds,
		func(items []map[string]any) bool { return len(items) == want },
		fmt.Sprintf("waiting for the synthetic REST API to hold %d builds", want))
}

// deploymentEntry finds the response entry for a gateway.
func deploymentEntry(resp *httpx.Response, gatewayID string) (map[string]any, error) {
	items, err := listItems(resp)
	if err != nil {
		return nil, fmt.Errorf("decoding the deployment response: %w", err)
	}
	for _, item := range items {
		if item["gatewayId"] == gatewayID {
			return item, nil
		}
	}
	return nil, fmt.Errorf("the deployment response does not list gateway %q: %s", gatewayID, resp.Describe())
}

func (s *Steps) assertDeploymentListsActiveGateway(ctx context.Context) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	gatewayID, err := requiredValue(ctx, keyGatewayID)
	if err != nil {
		return err
	}
	entry, err := deploymentEntry(response, gatewayID)
	if err != nil {
		return err
	}
	if id, _ := entry["deploymentId"].(string); id == "" {
		return fmt.Errorf("the deployment on gateway %q has no deployment id: %s", gatewayID, response.Describe())
	}
	return nil
}

// recordRenderedBuild keeps the build the last deployment rendered from the API's definition as
// the scenario's latest build, so a later step can list it or deploy it by name. Each deployment
// without a build named must render a build of its own.
func (s *Steps) recordRenderedBuild(ctx context.Context) error {
	if err := ownBuildState(ctx); err != nil {
		return err
	}
	id, err := requiredValue(ctx, keyDeployedBuildID)
	if err != nil {
		return fmt.Errorf("the deployment did not report a build: %w", err)
	}
	if !isBuildID(id) {
		return fmt.Errorf("build id %q is not a day and index such as 2026-01-31-1", id)
	}
	rendered := optionalValue(ctx, keyBuildIDs)
	if rendered != "" {
		for _, known := range strings.Split(rendered, ",") {
			if known == id {
				return fmt.Errorf("the deployment reused build %q instead of rendering a new one", id)
			}
		}
		id = rendered + "," + id
	}
	if err := tcontext.Set(ctx, keyBuildIDs, id); err != nil {
		return err
	}
	latest, err := latestPreparedBuild(ctx)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyBuildID, latest)
}

func (s *Steps) assertDeployedBuildIsPrepared(ctx context.Context) error {
	prepared, err := latestPreparedBuild(ctx)
	if err != nil {
		return err
	}
	deployed, err := requiredValue(ctx, keyDeployedBuildID)
	if err != nil {
		return fmt.Errorf("the deployment did not report a build: %w", err)
	}
	if deployed != prepared {
		return fmt.Errorf("the deployment runs build %q, want the prepared build %q", deployed, prepared)
	}
	return nil
}

// assertDeploymentReportsEchoEndpoint checks that the deployment records the echo backend as the
// production endpoint it was made with.
func (s *Steps) assertDeploymentReportsEchoEndpoint(ctx context.Context) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	gatewayID, err := requiredValue(ctx, keyGatewayID)
	if err != nil {
		return err
	}
	entry, err := deploymentEntry(response, gatewayID)
	if err != nil {
		return err
	}
	want, err := requiredValue(ctx, keyEchoBackendURL)
	if err != nil {
		return err
	}
	if got, _ := entry["endpointUrl"].(string); got != want {
		return fmt.Errorf("the deployment reports production endpoint %q, want %q", got, want)
	}
	return nil
}

// assertDeploymentOnGatewayHost checks that a deployment made with no main host of its own is
// reported on the public host its gateway lists, and with no sandbox host.
func (s *Steps) assertDeploymentOnGatewayHost(ctx context.Context) error {
	host, err := requiredValue(ctx, keyGatewayHost)
	if err != nil {
		return fmt.Errorf("the active gateway lists no public host: %w", err)
	}
	return s.assertDeploymentHosts(ctx, host, "")
}

// assertDeploymentHosts checks the main and sandbox hosts the deployment response reports for the
// active gateway. An empty sandbox host means the response must report none.
func (s *Steps) assertDeploymentHosts(ctx context.Context, mainHost, sandboxHost string) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	gatewayID, err := requiredValue(ctx, keyGatewayID)
	if err != nil {
		return err
	}
	entry, err := deploymentEntry(response, gatewayID)
	if err != nil {
		return err
	}
	wantMain, err := expandCloudValue(ctx, mainHost)
	if err != nil {
		return err
	}
	wantSandbox, err := expandCloudValue(ctx, sandboxHost)
	if err != nil {
		return err
	}
	gotMain, _ := entry["vhostMain"].(string)
	gotSandbox, hasSandbox := entry["vhostSandbox"]
	if gotMain != wantMain {
		return fmt.Errorf("the deployment reports main host %q, want %q (%s)", gotMain, wantMain, response.Describe())
	}
	if wantSandbox == "" {
		if hasSandbox {
			return fmt.Errorf("the deployment reports sandbox host %v, want none (%s)", gotSandbox, response.Describe())
		}
		return nil
	}
	if gotSandbox != wantSandbox {
		return fmt.Errorf("the deployment reports sandbox host %v, want %q (%s)", gotSandbox, wantSandbox, response.Describe())
	}
	return nil
}

// useEchoBackend records the backend deployment overrides are pointed at.
func (s *Steps) useEchoBackend(ctx context.Context) error {
	backend, err := testbenchURL(echoBackendEnv, defaultEchoBackend)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyEchoBackendURL, backend)
}

// assertEchoBackendReceived checks that the data-plane response is the echo backend's reflection of
// the request and that the path it saw ends with the given path, whether or not the route in front
// of the backend keeps the backend's own base path.
func (s *Steps) assertEchoBackendReceived(ctx context.Context, path string) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var echoed struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(response.Body, &echoed); err != nil || echoed.Path == "" {
		return fmt.Errorf("the response is not an echo of the request: %s", response.Describe())
	}
	if !strings.HasSuffix(echoed.Path, path) {
		return fmt.Errorf("the echo backend received path %q, want one ending in %q", echoed.Path, path)
	}
	return nil
}

// stages reads the deployment stages of the synthetic REST API through its project.
func (s *Steps) stages(ctx context.Context) ([]map[string]any, error) {
	scope, err := apiScopePath(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := s.doAuthenticated(ctx, http.MethodGet, scope+"/deployments", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, responseError(resp)
	}
	return listItems(resp)
}

// pipelinePaths reads the promotion paths of the deployment pipeline the scenario's project is
// bound to.
func (s *Steps) pipelinePaths(ctx context.Context) ([]promotionPath, error) {
	projectID, err := requiredValue(ctx, keyProjectID)
	if err != nil {
		return nil, err
	}
	return s.projectPipelinePaths(ctx, projectID)
}

// projectPipelinePaths reads the promotion paths of the deployment pipeline a project is bound to.
func (s *Steps) projectPipelinePaths(ctx context.Context, projectID string) ([]promotionPath, error) {
	return pipelinePathsOf(ctx, projectID, func(ctx context.Context, path string) (*httpx.Response, error) {
		return s.doAuthenticatedRaw(ctx, http.MethodGet, path, nil)
	})
}

// pipelineEnvironments reads the environments of the deployment pipeline a project is bound to.
func (s *Steps) pipelineEnvironments(ctx context.Context) (map[string]bool, error) {
	paths, err := s.pipelinePaths(ctx)
	if err != nil {
		return nil, err
	}
	return environmentsOf(paths), nil
}

// pipelineGetter reads a path of the platform's API.
type pipelineGetter func(ctx context.Context, path string) (*httpx.Response, error)

// environmentsOf collects the environments a pipeline's promotion paths reach.
func environmentsOf(paths []promotionPath) map[string]bool {
	environments := map[string]bool{}
	for _, path := range paths {
		environments[path.SourceEnvironment] = true
		for _, target := range path.TargetEnvironments {
			environments[target] = true
		}
	}
	return environments
}

// entryEnvironmentsOf collects the entry environments of a pipeline: the sources no promotion path
// targets. They are the only environments the platform accepts a deployment to without a
// promotion.
func entryEnvironmentsOf(paths []promotionPath) map[string]bool {
	targets := map[string]bool{}
	for _, path := range paths {
		for _, target := range path.TargetEnvironments {
			targets[target] = true
		}
	}
	entries := map[string]bool{}
	for _, path := range paths {
		if path.SourceEnvironment != "" && !targets[path.SourceEnvironment] {
			entries[path.SourceEnvironment] = true
		}
	}
	return entries
}

// promotionPath is one step of a deployment pipeline: where a build is promoted from and to.
type promotionPath struct {
	SourceEnvironment  string   `json:"sourceEnvironment"`
	TargetEnvironments []string `json:"targetEnvironments"`
}

// pipelinePathsOf reads the promotion paths of the deployment pipeline a project is bound to.
func pipelinePathsOf(ctx context.Context, projectID string, get pipelineGetter) ([]promotionPath, error) {
	_, paths, err := boundPipelineOf(ctx, projectID, get)
	return paths, err
}

// boundPipelineOf reads which deployment pipeline a project is bound to and that pipeline's
// promotion paths.
func boundPipelineOf(ctx context.Context, projectID string, get pipelineGetter) (string, []promotionPath, error) {
	bound, err := get(ctx, "/projects/"+url.PathEscape(projectID)+"/deployment-pipeline")
	if err != nil {
		return "", nil, err
	}
	if bound.StatusCode == http.StatusNotFound {
		return "", nil, &pipelineBindingMissingError{cause: responseError(bound)}
	}
	if bound.StatusCode != http.StatusOK {
		return "", nil, responseError(bound)
	}
	name, err := stringField(bound, "pipeline")
	if err != nil {
		return "", nil, fmt.Errorf("reading the project's deployment pipeline: %w", err)
	}
	listed, err := get(ctx, "/pipelines")
	if err != nil {
		return "", nil, err
	}
	if listed.StatusCode != http.StatusOK {
		return "", nil, responseError(listed)
	}
	listedName, paths, err := findListedPipeline(listed, name)
	return listedName, paths, err
}

// listedPipelinePaths finds a pipeline in a /pipelines listing and returns its promotion paths.
func listedPipelinePaths(listed *httpx.Response, pipeline string) ([]promotionPath, error) {
	_, paths, err := findListedPipeline(listed, pipeline)
	return paths, err
}

func findListedPipeline(listed *httpx.Response, pipeline string) (string, []promotionPath, error) {
	var document struct {
		List []struct {
			ID             string          `json:"id"`
			Name           string          `json:"name"`
			PromotionPaths []promotionPath `json:"promotionPaths"`
		} `json:"list"`
	}
	if err := json.Unmarshal(listed.Body, &document); err != nil {
		return "", nil, fmt.Errorf("decoding deployment pipelines: %w", err)
	}
	for _, candidate := range document.List {
		if candidate.ID == pipeline || candidate.Name == pipeline {
			name := candidate.Name
			if strings.TrimSpace(name) == "" {
				name = candidate.ID
			}
			return name, candidate.PromotionPaths, nil
		}
	}
	return "", nil, &pipelineNotListedError{pipeline: pipeline}
}

// assertStagesMatchPipeline checks that the deployment listing has exactly one stage for each
// environment of the project's deployment pipeline.
func (s *Steps) assertStagesMatchPipeline(ctx context.Context) error {
	stages, err := s.stages(ctx)
	if err != nil {
		return err
	}
	want, err := s.pipelineEnvironments(ctx)
	if err != nil {
		return err
	}
	got := map[string]bool{}
	for _, stage := range stages {
		environment, _ := stage["environment"].(string)
		if environment == "" {
			return fmt.Errorf("a deployment stage has no environment")
		}
		if got[environment] {
			return fmt.Errorf("environment %q has more than one deployment stage", environment)
		}
		if _, isList := stage["gateways"].([]any); !isList {
			return fmt.Errorf("the stage for environment %q does not list its gateways", environment)
		}
		got[environment] = true
	}
	if !reflect.DeepEqual(got, want) {
		return fmt.Errorf("deployment stages cover environments %v, the pipeline has %v", sortedKeys(got), sortedKeys(want))
	}
	return nil
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// assertActiveGatewayStageStatus checks the status the deployment listing gives the active
// gateway in its own environment.
func (s *Steps) assertActiveGatewayStageStatus(ctx context.Context, want string) error {
	environment, err := requiredValue(ctx, keyGatewayEnv)
	if err != nil {
		return fmt.Errorf("the active gateway does not report its environment: %w", err)
	}
	gatewayID, err := requiredValue(ctx, keyGatewayID)
	if err != nil {
		return err
	}
	stages, err := s.stages(ctx)
	if err != nil {
		return err
	}
	for _, stage := range stages {
		if stage["environment"] != environment {
			continue
		}
		gateways, _ := stage["gateways"].([]any)
		for _, raw := range gateways {
			gateway, _ := raw.(map[string]any)
			if gateway["gatewayId"] != gatewayID {
				continue
			}
			if got, _ := gateway["status"].(string); got != want {
				return fmt.Errorf("gateway %q is %q in environment %q, want %q", gatewayID, got, environment, want)
			}
			return nil
		}
		return fmt.Errorf("the stage for environment %q does not list gateway %q", environment, gatewayID)
	}
	return fmt.Errorf("no deployment stage for environment %q", environment)
}

// statusReasonCode is the only shape a deployment's status reason takes: an error code.
var statusReasonCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// assertDeploymentStatusReason checks that the synthetic REST API's deployment carries a status
// reason in the form of an error code.
func (s *Steps) assertDeploymentStatusReason(ctx context.Context) error {
	record, err := s.deploymentRecord(ctx, primaryAPI)
	if err != nil {
		return err
	}
	if record == nil {
		return fmt.Errorf("the deployment is not listed")
	}
	reason, _ := record["statusReason"].(string)
	if !statusReasonCode.MatchString(reason) {
		return fmt.Errorf("the deployment reports status reason %q, want an error code", reason)
	}
	return nil
}
