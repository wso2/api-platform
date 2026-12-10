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
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	corecatalog "github.com/wso2/api-platform/tests/framework/core/catalog/cloudconsole"
	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

func (s *Steps) obtainToken(ctx context.Context) error {
	token, err := bearerToken(ctx)
	if err != nil {
		return fmt.Errorf("obtaining APIP cloud console token: %w", err)
	}
	if err := tcontext.Set(ctx, keyToken, token); err != nil {
		return err
	}
	return nil
}

// findTestProject finds the project the scenario's feature file works in, asking for it by id
// rather than scanning the list.
//
// /projects is paginated and answers with 20 of them by default, so on an
// organization with more projects than that the project is simply on a later
// page. Scanning the first page reported it missing and sent the reader looking
// for a broken organization: one real organization held 213 projects, with the
// default among them the whole time.
func (s *Steps) findTestProject(ctx context.Context) error {
	project, err := requiredValue(ctx, keyScenarioProject)
	if err != nil {
		return fmt.Errorf("the scenario's project is not known: %w", err)
	}
	resp, err := s.doAuthenticated(ctx, http.MethodGet, "/projects/"+url.PathEscape(project), nil)
	if err != nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return tcontext.Set(ctx, keyProjectID, project)
	case http.StatusNotFound:
		return fmt.Errorf("the organization has no %q project", project)
	default:
		return responseError(resp)
	}
}

// findActiveGateway reads through the managed-gateway endpoint rather than the
// generic gateway one. A cloud scenario should exercise the same route a console
// user drives, so the managed-gateway view is part of what is under test here;
// reading the generic endpoint would skip it.
//
// Only a regular gateway that the platform accepts a deployment to is chosen: one whose
// environment is an entry environment of the deployment pipeline of the project the scenario
// found, that no suite run created for itself, and, when CLOUD_GATEWAY_ID names one, only that
// gateway, whatever its name looks like.
func (s *Steps) findActiveGateway(ctx context.Context) error {
	return s.findGateway(ctx)
}

// findActiveGatewayWithHost is findActiveGateway for a scenario that checks the public host of a
// deployment: it passes over a gateway that lists none.
func (s *Steps) findActiveGatewayWithHost(ctx context.Context) error {
	return s.findGateway(ctx, listsPublicHost)
}

// findGateway chooses the active gateway as findActiveGateway describes, applying extra filters too.
func (s *Steps) findGateway(ctx context.Context, extra ...gatewayFilter) error {
	resp, err := s.doAuthenticated(ctx, http.MethodGet, "/managed-gateways?functionalityType="+url.QueryEscape(regularGatewayKind), nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return responseError(resp)
	}
	items, err := listItems(resp)
	if err != nil {
		return fmt.Errorf("decoding APIP gateways: %w", err)
	}
	filters := append(gatewayFilters(strings.TrimSpace(os.Getenv(cloudGatewayPinEnv))), extra...)
	project := optionalValue(ctx, keyProjectID)
	if project == "" {
		// A scenario that never looks its project up still deploys within it, so its gateway stays
		// in the project's pipeline. Otherwise an environment's default gateway would come first
		// even when that environment belongs to someone else in the shared organisation.
		project = optionalValue(ctx, keyScenarioProject)
	}
	if project != "" {
		paths, err := s.projectPipelinePaths(ctx, project)
		if err != nil {
			return fmt.Errorf("reading the environments of the project's deployment pipeline: %w", err)
		}
		filters = append(filters, inEntryEnvironments(paths))
	}
	choice, err := s.chooseActiveGateway(ctx, items, "APIP gateway", filters...)
	if err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyGatewayID, choice.id); err != nil {
		return err
	}
	// A gateway with no environment must not inherit the environment of an earlier choice.
	tcontext.Remove(ctx, keyGatewayEnv)
	if choice.environment != "" {
		if err := tcontext.Set(ctx, keyGatewayEnv, choice.environment); err != nil {
			return err
		}
	}
	// Nor the public host of an earlier choice.
	tcontext.Remove(ctx, keyGatewayHost)
	if choice.host != "" {
		if err := tcontext.Set(ctx, keyGatewayHost, choice.host); err != nil {
			return err
		}
	}
	return tcontext.Set(ctx, keyGatewayEndpoint, choice.endpoint)
}

// defaultGatewaysFirst orders the listed gateways so that an environment's default gateway is
// considered before the others, keeping the listing's order otherwise. The shared organisation also
// holds short-lived gateways that other clients create and delete, and choosing one of those can
// leave a scenario deploying to a gateway that is gone or no longer active.
func defaultGatewaysFirst(items []map[string]any) []map[string]any {
	ordered := slices.Clone(items)
	slices.SortStableFunc(ordered, func(a, b map[string]any) int {
		aDefault, _ := a["isDefault"].(bool)
		bDefault, _ := b["isDefault"].(bool)
		switch {
		case aDefault == bDefault:
			return 0
		case aDefault:
			return -1
		default:
			return 1
		}
	})
	return ordered
}

// gatewayChoice is a listed gateway a scenario can deploy to and send traffic through. The host is
// the public host the gateway lists, empty when it lists none.
type gatewayChoice struct {
	id          string
	environment string
	endpoint    string
	host        string
}

// gatewayFilter returns why a listed gateway must not be chosen, or "" when it may be.
type gatewayFilter func(item map[string]any) string

// regularGatewayKind is the functionality type of a gateway that serves REST APIs.
const regularGatewayKind = "regular"

// syntheticGatewayName is the display name a suite run gives the managed gateways it creates:
// "sgw" and the run's suffix and counter.
// A name cut to the length limit of a handle keeps its tail, so the prefix may be cut short and the
// name may be padded with letters.
var syntheticGatewayName = regexp.MustCompile(`^(?:s|sg|sgw|g|gw|w)?-?[a-z2-7]{8}-\d+x*$`)

// syntheticEnvironmentName is the name earlier suite runs gave the environments they created, which
// an organization may still hold.
var syntheticEnvironmentName = regexp.MustCompile(`^(?:e|syn-env)-[a-z2-7]{8}-\d+$`)

// regularGatewaysOnly rejects a gateway that is not of the regular kind. A listing that does not
// say what kind a gateway is leaves it to the platform's own filter.
func regularGatewaysOnly(item map[string]any) string {
	if kind, ok := item["functionalityType"].(string); ok && kind != regularGatewayKind {
		return fmt.Sprintf("functionality type %q", kind)
	}
	return ""
}

// notSyntheticGateway rejects a gateway that a suite run created for its own scenario: it is
// deleted when that scenario ends, and it may still be provisioning.
func notSyntheticGateway(item map[string]any) string {
	for _, field := range []string{"displayName", "name"} {
		if name, _ := item[field].(string); syntheticGatewayName.MatchString(strings.ToLower(strings.TrimSpace(name))) {
			return "a synthetic gateway of a suite run"
		}
	}
	return ""
}

// notInSyntheticEnvironment rejects a gateway of an environment that an earlier suite run created
// for its own scenario, whose gateways are not the shared one the scenarios deploy to.
func notInSyntheticEnvironment(item map[string]any) string {
	environment, _ := item["environment"].(string)
	if syntheticEnvironmentName.MatchString(strings.ToLower(strings.TrimSpace(environment))) {
		return "an environment of a suite run"
	}
	return ""
}

// gatewayFilters returns the filters that choose a gateway to deploy to. A gateway a suite run
// created for its scenarios is never chosen, as its description says. A gateway the operator names
// through CLOUD_GATEWAY_ID is otherwise their explicit choice, so it is taken as named: the names
// that mark a suite run's own gateways and environments can look like an operator's, and only an
// unpinned run has to tell them apart by name.
func gatewayFilters(pin string) []gatewayFilter {
	filters := []gatewayFilter{regularGatewaysOnly, notScenarioGateway}
	if pin != "" {
		return append(filters, pinnedGateway(pin))
	}
	return append(filters, notSyntheticGateway, notInSyntheticEnvironment)
}

// notScenarioGateway rejects a gateway a suite run created for one of its scenarios, which that run
// deletes when the scenario or runner ends.
func notScenarioGateway(item map[string]any) string {
	if description, _ := item["description"].(string); strings.HasPrefix(description, scenarioGatewayDescription) {
		return "a scenario gateway of a suite run"
	}
	return ""
}

// listsPublicHost rejects a gateway that lists no public host.
func listsPublicHost(item map[string]any) string {
	if host, _ := item["host"].(string); strings.TrimSpace(host) == "" {
		return "lists no public host"
	}
	return ""
}

// pinnedGateway rejects every gateway but the one a run was told to use.
func pinnedGateway(id string) gatewayFilter {
	return func(item map[string]any) string {
		if got, _ := item["id"].(string); strings.TrimSpace(got) != id {
			return "not the gateway named by " + cloudGatewayPinEnv
		}
		return ""
	}
}

// inEntryEnvironments rejects a gateway whose environment is not an entry environment of the
// project's deployment pipeline, because the platform refuses a deployment to it: an environment
// outside the pipeline is never deployed to, and a promotion target only through a promotion.
func inEntryEnvironments(paths []promotionPath) gatewayFilter {
	environments, entries := environmentsOf(paths), entryEnvironmentsOf(paths)
	return func(item map[string]any) string {
		environment, _ := item["environment"].(string)
		environment = strings.TrimSpace(environment)
		switch {
		case !environments[environment]:
			return fmt.Sprintf("environment %q is not in the project's deployment pipeline", environment)
		case !entries[environment]:
			return fmt.Sprintf("environment %q is a promotion target of the project's deployment pipeline", environment)
		}
		return ""
	}
}

// chooseActiveGateway picks the first listed gateway that is active, has an approved data-plane
// endpoint and passes every filter. label names the kind of gateway in the failure.
func (s *Steps) chooseActiveGateway(ctx context.Context, items []map[string]any, label string, filters ...gatewayFilter) (gatewayChoice, error) {
	// Record why each candidate was rejected. Skipping silently and reporting
	// only "none found" hides the difference between an organization with no
	// gateways and one whose gateways were all filtered out here.
	skipped := make([]string, 0, len(items))
	for _, item := range defaultGatewaysFirst(items) {
		id, _ := item["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			skipped = append(skipped, "<no id>")
			continue
		}
		if active, ok := item["isActive"].(bool); !ok || !active {
			skipped = append(skipped, id+": not active")
			continue
		}
		rejected := ""
		for _, filter := range filters {
			if rejected = filter(item); rejected != "" {
				break
			}
		}
		if rejected != "" {
			skipped = append(skipped, id+": "+rejected)
			continue
		}
		endpoints, ok := item["endpoints"].([]any)
		if !ok || len(endpoints) == 0 {
			skipped = append(skipped, id+": no endpoints")
			continue
		}
		endpoint, ok, err := firstApprovedDataPlaneEndpoint(ctx, s, endpoints)
		if err != nil {
			return gatewayChoice{}, err
		}
		if !ok {
			skipped = append(skipped, id+": no endpoint passed the data-plane host check")
			continue
		}
		environment, _ := item["environment"].(string)
		host, _ := item["host"].(string)
		return gatewayChoice{id: id, environment: strings.TrimSpace(environment), endpoint: endpoint,
			host: strings.TrimSpace(host)}, nil
	}
	if len(items) == 0 {
		return gatewayChoice{}, fmt.Errorf("the organization has no %ss", label)
	}
	return gatewayChoice{}, fmt.Errorf("no usable %s among %d listed: %s", label, len(items), strings.Join(skipped, "; "))
}

// sendUntilStatus invokes an absolute cloud data-plane URL until it returns the exact status.
func (s *Steps) sendUntilStatus(ctx context.Context, method, target string, want int) error {
	return s.sendUntilStatusWith(ctx, method, target, want, nil)
}

// sendUntilStatusWith is sendUntilStatus with extra request headers.
func (s *Steps) sendUntilStatusWith(ctx context.Context, method, target string, want int, headers map[string]string) error {
	return s.sendRequestUntilStatus(ctx, httpx.Request{Method: method, URL: target, Headers: headers}, want)
}

// prepareDataPlaneRequest checks a data-plane request can be sent: a method, a funnel, and a
// target that expands and passes the data-plane host check. It returns the request ready to send.
func (s *Steps) prepareDataPlaneRequest(ctx context.Context, request httpx.Request) (httpx.Request, error) {
	if s.funnel == nil {
		return request, fmt.Errorf("sending %s request: HTTP funnel is required", strings.ToUpper(request.Method))
	}
	request.Method = strings.ToUpper(strings.TrimSpace(request.Method))
	if request.Method == "" {
		return request, fmt.Errorf("sending request: HTTP method is required")
	}
	target, err := expandCloudValue(ctx, request.URL)
	if err != nil {
		return request, err
	}
	request.URL, err = s.resolveDataPlaneURL(ctx, target)
	return request, err
}

// sendRequestUntilStatus sends a data-plane request until the gateway answers with the status.
func (s *Steps) sendRequestUntilStatus(ctx context.Context, request httpx.Request, want int) error {
	if want < 100 || want > 599 {
		return fmt.Errorf("sending %s request: invalid HTTP status %d", strings.ToUpper(request.Method), want)
	}
	return s.sendRequestUntil(ctx, request, func(response *httpx.Response) bool {
		return response.StatusCode == want
	}, fmt.Sprintf("to return %d", want))
}

// keyCountedRequests holds how many requests a wait for a counted route sent that the gateway
// counted.
const keyCountedRequests = "cloudCountedRequests"

// sendCountedRequestUntilStatus is sendRequestUntilStatus for a request the gateway counts, such as
// one under a rate limit: an answer lost in transit fails the step instead of repeating the request,
// since the gateway may have counted it and the scenario's count would then be off.
func (s *Steps) sendCountedRequestUntilStatus(ctx context.Context, request httpx.Request, want int) error {
	if want < 100 || want > 599 {
		return fmt.Errorf("sending %s request: invalid HTTP status %d", strings.ToUpper(request.Method), want)
	}
	request, err := s.prepareDataPlaneRequest(ctx, request)
	if err != nil {
		return err
	}
	// Every answer but the router's 404 for a route it does not hold yet came through the API, so
	// the gateway counted it; the count is kept for the steps that use up what the limit allows.
	counted := 0
	defer func() { _ = tcontext.Set(ctx, keyCountedRequests, strconv.Itoa(counted)) }()
	return retry.Await(ctx, retry.Options{Timeout: propagationTimeout(s.topo)},
		func(ctx context.Context) (*httpx.Response, error) {
			response, sendErr := s.funnel.Send(ctx, request)
			if sendErr != nil {
				return nil, fmt.Errorf("the answer to a counted request was lost, so the gateway may have counted it: %w", sendErr)
			}
			if response.StatusCode != http.StatusNotFound {
				counted++
			}
			return response, nil
		},
		func(response *httpx.Response) bool {
			return response != nil && response.StatusCode == want
		},
		fmt.Sprintf("waiting for %s %s to return %d", request.Method, request.URL, want))
}

// sendRequestUntil sends a data-plane request until the gateway's answer satisfies done.
func (s *Steps) sendRequestUntil(ctx context.Context, request httpx.Request, done func(*httpx.Response) bool, what string) error {
	request, err := s.prepareDataPlaneRequest(ctx, request)
	if err != nil {
		return err
	}
	return retry.Await(ctx, retry.Options{Timeout: propagationTimeout(s.topo)},
		func(ctx context.Context) (*httpx.Response, error) {
			response, sendErr := s.funnel.Send(ctx, request)
			if sendErr != nil {
				return nil, retry.Transient(sendErr)
			}
			return response, nil
		},
		func(response *httpx.Response) bool {
			return response != nil && done(response)
		},
		fmt.Sprintf("waiting for %s %s %s", request.Method, request.URL, what))
}

func (s *Steps) assertAPIResponse(ctx context.Context, post int) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(response.Body, &body); err != nil {
		return fmt.Errorf("decoding the synthetic REST API response: %w (%s)", err, response.Describe())
	}
	if !strings.HasSuffix(body.Path, fmt.Sprintf("/posts/%d", post)) {
		return fmt.Errorf("expected the synthetic REST API response to contain post %d, got %s", post, response.Describe())
	}
	return nil
}

// cloudDataPlaneDomainsEnv lists comma-separated gateway domains; a gateway host is then
// <label>.<domain>. Unset, it must be <label>.gateway[.<label>...].wso2.com.
const cloudDataPlaneDomainsEnv = "CLOUD_IT_DATA_PLANE_DOMAINS"

// errCloudDataPlaneDomains marks an invalid CLOUD_IT_DATA_PLANE_DOMAINS value.
var errCloudDataPlaneDomains = errors.New("invalid " + cloudDataPlaneDomainsEnv)

const dnsLabelPattern = `[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?`

var defaultCloudDataPlaneHost = regexp.MustCompile(
	`^` + dnsLabelPattern + `\.gateway(?:\.` + dnsLabelPattern + `)*\.wso2\.com$`,
)

// validCloudDataPlaneDomain needs two labels or more, so a bare TLD is refused.
var validCloudDataPlaneDomain = regexp.MustCompile(`^` + dnsLabelPattern + `(?:\.` + dnsLabelPattern + `)+$`)

// approvedCloudDataPlaneHost returns the pattern a gateway host must match.
func approvedCloudDataPlaneHost() (*regexp.Regexp, error) {
	raw := strings.TrimSpace(os.Getenv(cloudDataPlaneDomainsEnv))
	if raw == "" {
		return defaultCloudDataPlaneHost, nil
	}
	var domains []string
	for _, domain := range strings.Split(raw, ",") {
		domain = strings.ToLower(strings.TrimSpace(domain))
		if domain == "" {
			continue
		}
		if !validCloudDataPlaneDomain.MatchString(domain) {
			return nil, fmt.Errorf("%w: %q is not a domain of two labels or more", errCloudDataPlaneDomains, domain)
		}
		domains = append(domains, regexp.QuoteMeta(domain))
	}
	if len(domains) == 0 {
		return nil, fmt.Errorf("%w: no domain", errCloudDataPlaneDomains)
	}
	return regexp.Compile(`^` + dnsLabelPattern + `\.(?:` + strings.Join(domains, "|") + `)$`)
}

// cloudLocalDataPlaneEnv, when set to a true value, also approves gateway URLs on a .localhost
// host over http or https and any port: the data plane of a cloud that runs on the developer's
// machine. It is off by default, and no other destination is widened.
const cloudLocalDataPlaneEnv = "CLOUD_IT_LOCAL_DATA_PLANE"

// cloudLocalDataPlanePortEnv names the port the local data plane serves plain http on. The platform
// reports a gateway as https://<host> with no port, which on a developer's machine reaches nothing, so
// an approved local URL that carries no port is called on this one over http instead.
const cloudLocalDataPlanePortEnv = "CLOUD_IT_LOCAL_DATA_PLANE_PORT"

var approvedLocalDataPlaneHost = regexp.MustCompile(
	`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+localhost$`,
)

func localDataPlaneEnabled() bool {
	enabled, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(cloudLocalDataPlaneEnv)))
	return err == nil && enabled
}

// approvedLocalDataPlaneTarget reports whether target is an http(s) URL on a named .localhost
// host with no credentials. IP literals never match.
func approvedLocalDataPlaneTarget(parsed *url.URL) bool {
	if parsed.User != nil || parsed.Host == "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return approvedLocalDataPlaneHost.MatchString(strings.ToLower(parsed.Hostname()))
}

// localDataPlaneTarget sends an approved local URL that names no port to the local data plane's http
// port, when CLOUD_IT_LOCAL_DATA_PLANE_PORT holds one. Any other URL is returned as it came.
func localDataPlaneTarget(parsed *url.URL, target string) string {
	port, err := strconv.Atoi(strings.TrimSpace(os.Getenv(cloudLocalDataPlanePortEnv)))
	if err != nil || port < 1 || port > 65535 || parsed.Port() != "" {
		return target
	}
	rewritten := *parsed
	rewritten.Scheme = "http"
	rewritten.Host = net.JoinHostPort(parsed.Hostname(), strconv.Itoa(port))
	return rewritten.String()
}

func (s *Steps) resolveDataPlaneURL(ctx context.Context, target string) (string, error) {
	if s != nil && s.dataPlaneURLResolver != nil {
		return s.dataPlaneURLResolver(ctx, target)
	}
	return resolveCloudDataPlaneURL(ctx, target)
}

// firstApprovedDataPlaneEndpoint skips rejected endpoints; an invalid domains setting is returned.
func firstApprovedDataPlaneEndpoint(ctx context.Context, s *Steps, endpoints []any) (string, bool, error) {
	for _, rawEndpoint := range endpoints {
		endpoint, ok := rawEndpoint.(string)
		if !ok || strings.TrimSpace(endpoint) == "" {
			continue
		}
		endpoint, err := s.resolveDataPlaneURL(ctx, strings.TrimSpace(endpoint))
		if errors.Is(err, errCloudDataPlaneDomains) {
			return "", false, err
		}
		if err != nil {
			continue
		}
		return strings.TrimRight(endpoint, "/"), true, nil
	}
	return "", false, nil
}

func resolveCloudDataPlaneURL(ctx context.Context, target string) (string, error) {
	parsed, err := url.Parse(target)
	if err != nil {
		return "", fmt.Errorf("invalid cloud data-plane URL %q: %w", target, err)
	}
	// The runtime of a gateway this runner started on this machine is plain http on a loopback
	// address; only the exact origin it was started on is let through, while it runs.
	if isLocalGatewayTarget(ctx, parsed) {
		return target, nil
	}
	if localDataPlaneEnabled() && approvedLocalDataPlaneTarget(parsed) {
		return localDataPlaneTarget(parsed, target), nil
	}
	if parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return "", fmt.Errorf("cloud data-plane target must be an approved HTTPS URL, got %q", target)
	}
	host := strings.ToLower(parsed.Hostname())
	if ip := net.ParseIP(host); ip != nil {
		return "", fmt.Errorf("cloud data-plane target has an unapproved IP destination %q", target)
	}
	if parsed.Port() != "" && parsed.Port() != "443" {
		return "", fmt.Errorf("cloud data-plane target has an unapproved port %q", target)
	}
	approvedHost, err := approvedCloudDataPlaneHost()
	if err != nil {
		return "", err
	}
	if !approvedHost.MatchString(host) {
		return "", fmt.Errorf("cloud data-plane target has an unapproved destination %q", target)
	}
	return target, nil
}

func (s *Steps) deleteAPI(ctx context.Context) error {
	id, err := requiredValue(ctx, keyAPIID)
	if err != nil {
		return err
	}
	resp, err := s.doAuthenticated(ctx, http.MethodDelete, "/rest-apis/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotFound {
		return responseError(resp)
	}
	if resp.StatusCode == http.StatusNotFound {
		deregister(ctx, cleanup.KindAPI, id)
	}
	return nil
}

func (s *Steps) verifyAPIDeleted(ctx context.Context) error {
	id, err := requiredValue(ctx, keyAPIID)
	if err != nil {
		return err
	}
	if err := s.awaitNotFound(ctx, "/rest-apis/"+url.PathEscape(id), "REST API "+id); err != nil {
		return err
	}
	deregister(ctx, cleanup.KindAPI, id)
	return nil
}

func (s *Steps) createProject(ctx context.Context) error {
	return s.createProjectOf(ctx, cleanup.KindProject)
}

// createProjectOf creates a uniquely named project, registered for cleanup under the given kind
// before it is requested, and keeps it as the scenario's project.
func (s *Steps) createProjectOf(ctx context.Context, kind cleanup.Kind) error {
	id, resp, err := s.requestProjectOf(ctx, kind)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated {
		return responseError(resp)
	}
	return s.keepCreatedProject(ctx, kind, id, resp)
}

// requestProjectOf asks for a uniquely named project and returns the answer whatever it is. The
// project is registered for cleanup under the given kind before it is requested.
func (s *Steps) requestProjectOf(ctx context.Context, kind cleanup.Kind) (string, *httpx.Response, error) {
	if err := generateResourceAndStore(ctx, "syn-project", keyProjectID); err != nil {
		return "", nil, err
	}
	id, err := requiredValue(ctx, keyProjectID)
	if err != nil {
		return "", nil, err
	}
	if err := cleanup.Register(ctx, cleanup.Resource{
		Kind: kind, ID: id, Actor: resourceActor, Description: "project " + id,
	}); err != nil {
		return "", nil, fmt.Errorf("registering project %q for cleanup: %w", id, err)
	}
	resp, err := s.doAuthenticated(ctx, http.MethodPost, "/projects", map[string]string{
		"id": id, "displayName": "Synthetic " + id,
		"description": "Created and deleted by the APIP cloud integration test. Safe to delete.",
	})
	if err != nil {
		return "", nil, err
	}
	return id, resp, nil
}

// keepCreatedProject makes the project a create answered 201 for the scenario's project, and
// registers the id the platform gave it when that differs from the one requested.
func (s *Steps) keepCreatedProject(ctx context.Context, kind cleanup.Kind, id string, resp *httpx.Response) error {
	createdID, err := stringField(resp, "id")
	if err != nil {
		return fmt.Errorf("creating APIP project: %w", err)
	}
	if createdID != id {
		deregister(ctx, kind, id)
		if err := cleanup.Register(ctx, cleanup.Resource{
			Kind: kind, ID: createdID, Actor: resourceActor, Description: "project " + createdID,
		}); err != nil {
			return fmt.Errorf("registering project %q for cleanup: %w", createdID, err)
		}
	}
	return tcontext.Set(ctx, keyProjectID, createdID)
}

func (s *Steps) getProject(ctx context.Context) error {
	id, err := requiredValue(ctx, keyProjectID)
	if err != nil {
		return err
	}
	err = retry.Await(ctx, retry.Options{Timeout: propagationTimeout(s.topo), Interval: 3 * time.Second},
		func(ctx context.Context) (*httpx.Response, error) {
			return s.doAuthenticatedRaw(ctx, http.MethodGet, "/projects/"+url.PathEscape(id), nil)
		}, func(resp *httpx.Response) bool {
			if resp == nil || resp.StatusCode != http.StatusOK {
				return false
			}
			value, fieldErr := stringField(resp, "id")
			return fieldErr == nil && value == id
		}, "waiting for APIP project "+id+" to be retrievable")
	return err
}

func (s *Steps) selectGatewayEnvironment(ctx context.Context) error {
	items, err := s.listEnvironments(ctx)
	if err != nil {
		return err
	}
	name, err := usableEnvironment(items, hostsSuiteGateways(ctx, s.rawDo))
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyEnvironmentName, name)
}

// selectOtherGatewayEnvironment selects a listed non-production environment other than the active
// gateway's, for a gateway the runner creates beside the one it creates there. An environment a
// suite run once created for itself is passed over.
func (s *Steps) selectOtherGatewayEnvironment(ctx context.Context) error {
	active, err := requiredValue(ctx, keyGatewayEnv)
	if err != nil {
		return fmt.Errorf("the active gateway does not report its environment: %w", err)
	}
	items, err := s.listEnvironments(ctx)
	if err != nil {
		return err
	}
	name, err := otherEnvironment(items, active, hostsSuiteGateways(ctx, s.rawDo))
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyEnvironmentName, name)
}

// listEnvironments reads every page of the environments the platform lists for the organisation,
// as the starter does, so both see the same list.
func (s *Steps) listEnvironments(ctx context.Context) ([]map[string]any, error) {
	token, err := bearerToken(ctx)
	if err != nil {
		return nil, err
	}
	base, err := s.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	if err != nil {
		return nil, err
	}
	items, err := listCollection(ctx, s.client, base, token, "/environments")
	if errors.Is(err, errCollectionNotServed) {
		return nil, errors.New("the platform does not serve APIP environments")
	}
	if err != nil {
		return nil, fmt.Errorf("listing APIP environments: %w", err)
	}
	return items, nil
}

// usableEnvironment returns the name of the first listed environment the suite may select (the
// default one or one named with the suite's prefix) and that fits reports as allowing the suite's
// gateway names.
func usableEnvironment(items []map[string]any, fits func(string) bool) (string, error) {
	for _, item := range items {
		name, ok := item["name"].(string)
		if ok && ownedEnvironment(name) && fits(name) {
			return name, nil
		}
	}
	return "", fmt.Errorf("APIP environment list contains no environment named %q or starting with %q that allows a gateway handle of %d characters",
		defaultEnvironmentName, testResourcePrefix, minGatewayHandleBudget)
}

// otherEnvironment returns the first listed non-production environment besides the active one that
// the suite may select (the default one or one named with the suite's prefix), that fits reports as
// allowing the suite's gateway names and that no suite run created for itself.
func otherEnvironment(items []map[string]any, active string, fits func(string) bool) (string, error) {
	for _, item := range items {
		name, _ := item["name"].(string)
		name = strings.TrimSpace(name)
		if !ownedEnvironment(name) || name == active || item["isProduction"] == true ||
			syntheticEnvironmentName.MatchString(strings.ToLower(name)) || !fits(name) {
			continue
		}
		return name, nil
	}
	return "", fmt.Errorf("the organization has no non-production environment named %q or starting with %q besides %q that allows a gateway handle of %d characters, to create a second gateway in",
		defaultEnvironmentName, testResourcePrefix, active, minGatewayHandleBudget)
}

// rawDo sends a JSON request as the scenario's user without publishing the answer.
func (s *Steps) rawDo(ctx context.Context, method, path string, body []byte) (*httpx.Response, error) {
	if body == nil {
		return s.doAuthenticatedRaw(ctx, method, path, nil)
	}
	return s.doAuthenticatedRaw(ctx, method, path, json.RawMessage(body))
}

func (s *Steps) awaitNotFound(ctx context.Context, path, what string) error {
	return retry.Await(ctx, retry.Options{Timeout: propagationTimeout(s.topo), Interval: 3 * time.Second},
		func(ctx context.Context) (*httpx.Response, error) {
			return s.doAuthenticatedRaw(ctx, http.MethodGet, path, nil)
		}, func(resp *httpx.Response) bool {
			return resp != nil && resp.StatusCode == http.StatusNotFound
		}, "waiting for "+what+" to be absent")
}

func (s *Steps) doAuthenticated(ctx context.Context, method, path string, body any) (*httpx.Response, error) {
	// A request that fails before an answer must not leave an earlier answer to be asserted.
	httpx.ClearPublished(ctx)
	resp, err := s.doAuthenticatedRaw(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if s.funnel != nil {
		if err := s.funnel.Publish(ctx, resp); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// refusedCreate reports whether a create answer proves nothing was stored: a client error. A
// server error can follow a write the platform already committed, so the resource stays
// registered for cleanup.
func refusedCreate(resp *httpx.Response) bool {
	return resp.StatusCode >= http.StatusBadRequest && resp.StatusCode < http.StatusInternalServerError
}

func (s *Steps) doAuthenticatedRaw(ctx context.Context, method, path string, body any) (*httpx.Response, error) {
	token, err := bearerToken(ctx)
	if err != nil {
		return nil, err
	}
	base, err := s.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	if err != nil {
		return nil, err
	}
	var payload []byte
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request body for %s: %w", path, err)
		}
	}
	return s.client.Do(ctx, httpx.Request{
		Method: method,
		URL:    cloudAPIURL(base, path),
		Headers: map[string]string{
			"Authorization": "Bearer " + token,
			"Content-Type":  "application/json",
		},
		Body: payload,
	}, 0, 0)
}

func deregister(ctx context.Context, kind cleanup.Kind, id string) {
	if registry, err := cleanup.Of(ctx); err == nil {
		registry.Deregister(kind, id)
	}
}

func requiredValue(ctx context.Context, key string) (string, error) {
	value, err := tcontext.ResolveString(ctx, key)
	if err != nil || strings.TrimSpace(value) == "" {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("context key %q is empty", key)
	}
	return value, nil
}

func listItems(resp *httpx.Response) ([]map[string]any, error) {
	var document struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(resp.Body, &document); err != nil {
		return nil, err
	}
	return document.List, nil
}

func stringField(resp *httpx.Response, field string) (string, error) {
	var document map[string]any
	if err := json.Unmarshal(resp.Body, &document); err != nil {
		return "", err
	}
	value, ok := document[field].(string)
	if !ok || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("response field %q is missing or empty", field)
	}
	return value, nil
}
