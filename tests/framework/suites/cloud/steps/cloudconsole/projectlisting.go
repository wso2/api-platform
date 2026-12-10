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
	"fmt"
	"net/http"
	"net/url"
	"slices"

	corecatalog "github.com/wso2/api-platform/tests/framework/core/catalog/cloudconsole"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

const (
	// keyOtherProjectID is the suite project the scenario does not work in, which holds the REST
	// API keyOtherProjectAPIID names.
	keyOtherProjectID            = "cloudOtherProjectID"
	keyOtherProjectAPIID         = "cloudOtherProjectAPIID"
	keyOtherProjectAPIDefinition = "cloudOtherProjectAPIDefinition"
)

// otherProjectAPI is a REST API the scenario creates in the suite's other project, so a list by
// project has an API of another project to leave out.
var otherProjectAPI = apiRef{id: keyOtherProjectAPIID, definition: keyOtherProjectAPIDefinition, collection: restAPIsCollection}

// registerProjectListingSteps binds the steps that list REST APIs by project.
func (s *Steps) registerProjectListingSteps(sc stepRegistrar) {
	sc.Step(`^I create a synthetic REST API in the other APIP test project$`, s.createAPIInOtherProject)
	sc.Step(`^the REST APIs listed for the (APIP test project|other APIP test project) should (contain|not contain) the (synthetic REST API|synthetic REST API of the other project)$`,
		s.assertProjectListing)
	sc.Step(`^I list the REST APIs of an APIP project that does not exist$`, s.listAbsentProjectAPIs)
}

// createAPIInOtherProject creates a REST API in the suite project the scenario does not work in.
// The scenario must have found its own project first, so the two can be told apart.
func (s *Steps) createAPIInOtherProject(ctx context.Context) error {
	own, err := requiredValue(ctx, keyProjectID)
	if err != nil {
		return fmt.Errorf("the scenario has not found its project: %w", err)
	}
	other, err := otherSuiteProject(own)
	if err != nil {
		return err
	}
	resp, err := s.doAuthenticated(ctx, http.MethodGet, "/projects/"+url.PathEscape(other), nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("reading the suite's other project %q: %w", other, responseError(resp))
	}
	if err := tcontext.Set(ctx, keyOtherProjectID, other); err != nil {
		return err
	}
	return s.createAPIIn(ctx, otherProjectAPI, other, nil)
}

// otherSuiteProject is the suite project that is not the given one.
func otherSuiteProject(own string) (string, error) {
	if !slices.Contains(suiteProjects, own) {
		return "", fmt.Errorf("the scenario works in %q, which is not a project of the suite", own)
	}
	for _, project := range suiteProjects {
		if project != own {
			return project, nil
		}
	}
	return "", fmt.Errorf("the suite has no project besides %q", own)
}

// assertProjectListing lists a project's REST APIs page by page, each page sent through the
// funnel, and checks whether an API is among them. Other scenarios' APIs share the project, so
// the list's size is not checked.
func (s *Steps) assertProjectListing(ctx context.Context, which, verdict, api string) error {
	projectKey, apiKey := keyProjectID, keyAPIID
	if which == "other APIP test project" {
		projectKey = keyOtherProjectID
	}
	if api == "synthetic REST API of the other project" {
		apiKey = keyOtherProjectAPIID
	}
	project, err := requiredValue(ctx, projectKey)
	if err != nil {
		return err
	}
	id, err := requiredValue(ctx, apiKey)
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
	items, err := listCollectionPages(ctx, s.client, base, token, restAPIsCollection,
		url.Values{"projectId": {project}}, s.funnel)
	if err != nil {
		return fmt.Errorf("listing the REST APIs of project %q: %w", project, err)
	}
	listed := slices.ContainsFunc(items, func(item map[string]any) bool { return item["id"] == id })
	if listed != (verdict == "contain") {
		return fmt.Errorf("the %d REST APIs listed for project %q should %s %q", len(items), project, verdict, id)
	}
	// projectId is a required field of a REST API, so an item without it cannot show its project.
	for _, item := range items {
		projectID, ok := item["projectId"].(string)
		if !ok {
			return fmt.Errorf("the REST APIs listed for project %q hold %v, which names no project", project, item["id"])
		}
		if projectID != project {
			return fmt.Errorf("the REST APIs listed for project %q hold %v of project %q", project, item["id"], projectID)
		}
	}
	return nil
}

// listAbsentProjectAPIs lists the REST APIs of a project that does not exist and publishes the
// answer.
func (s *Steps) listAbsentProjectAPIs(ctx context.Context) error {
	id, err := chooseAbsentProjectID(ctx)
	if err != nil {
		return err
	}
	_, err = s.doAuthenticated(ctx, http.MethodGet, restAPIsCollection+"?projectId="+url.QueryEscape(id), nil)
	return err
}
