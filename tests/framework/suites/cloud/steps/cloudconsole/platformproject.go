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
	"fmt"
	"net/http"
	"net/url"
	"strings"

	corecatalog "github.com/wso2/api-platform/tests/framework/core/catalog/cloudconsole"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// A platform project is a project WSO2 Cloud keeps in the organisation for one of its products,
// marked with the cloud.wso2.com/platform-project label. A managed API Portal has one for each
// login environment, named api-portal-<environment>, with a deployment pipeline of the same name.
// The organisation did not create it, so apip-platform-api keeps no project record for it, and to
// the cloud API it doesn't exist: the project list leaves it out, a read of it or of its deployment
// pipeline answers not found, and a create under its handle, or with a name that derives it, is
// refused. The pipeline list leaves its pipeline out by the label. An organisation that still holds
// a record written before apip-platform-api stopped writing one sees the project as its own.
const (
	// keyPlatformProject holds the platform project of the managed API Portal's login environment.
	keyPlatformProject = "cloudPlatformProject"

	// platformProjectPrefix starts the name of a login environment's platform project and of its
	// deployment pipeline.
	platformProjectPrefix = "api-portal-"

	projectsCollection  = "/projects"
	pipelinesCollection = "/pipelines"
)

// registerPlatformProjectSteps binds the steps that find the managed API Portal's platform project
// and check that the cloud API hides it.
func (s *Steps) registerPlatformProjectSteps(sc stepRegistrar) {
	sc.Step(`^I find the platform project of the managed API Portal's login environment$`, s.findPortalPlatformProject)
	sc.Step(`^the (APIP project|deployment pipeline) list should (include|not include) the (APIP test project|platform project)$`,
		s.assertListedForProject)
	sc.Step(`^I create an APIP project (under the platform project's handle|named after the platform project)$`, s.createProjectForPlatformProject)
}

// platformProjectOf returns the platform project of a managed API Portal's login environment.
func platformProjectOf(loginEnvironment string) (string, error) {
	environment := strings.TrimSpace(loginEnvironment)
	if environment == "" {
		return "", fmt.Errorf("the managed API Portal reports no login environment, so its platform project is not known")
	}
	return platformProjectPrefix + environment, nil
}

// findPortalPlatformProject reads the login environment of the managed API Portal the scenario
// found and records that environment's platform project.
func (s *Steps) findPortalPlatformProject(ctx context.Context) error {
	portalID, err := requiredValue(ctx, keyAPIPortalID)
	if err != nil {
		return fmt.Errorf("the scenario has found no managed API Portal: %w", err)
	}
	resp, err := s.doAuthenticatedRaw(ctx, http.MethodGet, portalPath(portalID), nil)
	if err != nil {
		return err
	}
	var portal struct {
		LoginEnvironment string `json:"loginEnvironment"`
	}
	if err := decodeAnswer(resp, &portal, "reading the managed API Portal "+portalID, http.StatusOK); err != nil {
		return err
	}
	project, err := platformProjectOf(portal.LoginEnvironment)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyPlatformProject, project)
}

// assertListedForProject reads every page of the project or deployment pipeline list and checks
// whether it names the project, or the project's pipeline. The APIP test project's pipeline is the
// one it is bound to; a platform project's pipeline has the project's name.
func (s *Steps) assertListedForProject(ctx context.Context, list, presence, which string) error {
	var key string
	switch which {
	case "APIP test project":
		key = keyScenarioProject
	case "platform project":
		key = keyPlatformProject
	default:
		return fmt.Errorf("unknown project %q", which)
	}
	project, err := requiredValue(ctx, key)
	if err != nil {
		return fmt.Errorf("the scenario has not found the %s: %w", which, err)
	}
	collection, name := projectsCollection, project
	if list == "deployment pipeline" {
		collection = pipelinesCollection
		if which == "APIP test project" {
			if name, err = s.boundPipeline(ctx, project); err != nil {
				return err
			}
		}
	}
	items, err := s.listEveryPage(ctx, collection)
	if err != nil {
		return err
	}
	return checkListed(list+" list", name, presence == "include", items)
}

// boundPipeline reads the deployment pipeline a project is bound to.
func (s *Steps) boundPipeline(ctx context.Context, project string) (string, error) {
	resp, err := s.doAuthenticatedRaw(ctx, http.MethodGet, "/projects/"+url.PathEscape(project)+"/deployment-pipeline", nil)
	if err != nil {
		return "", err
	}
	var bound struct {
		Pipeline string `json:"pipeline"`
	}
	if err := decodeAnswer(resp, &bound, "reading the deployment pipeline of project "+project, http.StatusOK); err != nil {
		return "", err
	}
	if strings.TrimSpace(bound.Pipeline) == "" {
		return "", fmt.Errorf("project %q reports no deployment pipeline", project)
	}
	return bound.Pipeline, nil
}

// listEveryPage reads every page of a cloud API collection through the management funnel, so the
// listing is cleared and published like any request a step asserts on.
func (s *Steps) listEveryPage(ctx context.Context, collection string) ([]map[string]any, error) {
	token, err := bearerToken(ctx)
	if err != nil {
		return nil, err
	}
	base, err := s.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	if err != nil {
		return nil, err
	}
	httpx.ClearPublished(ctx)
	items, err := listCollectionPages(ctx, s.client, base, token, collection, nil, s.funnel)
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", collection, err)
	}
	return items, nil
}

// checkListed reports whether a listing names a resource, by its id or its name, as wanted.
func checkListed(what, name string, want bool, items []map[string]any) error {
	listed := false
	for _, item := range items {
		id, _ := item["id"].(string)
		itemName, _ := item["name"].(string)
		if id == name || itemName == name {
			listed = true
			break
		}
	}
	switch {
	case want && !listed:
		return fmt.Errorf("the %s does not include %q among the %d items listed", what, name, len(items))
	case !want && listed:
		return fmt.Errorf("the %s includes %q, which it should leave out", what, name)
	}
	return nil
}

// createProjectForPlatformProject asks for a project that would be the platform project's, and
// publishes the answer: either under its handle, or by a name that derives its handle (the request
// names no id). The handle belongs to WSO2 Cloud, not to the run, so it is not registered for
// cleanup: cleanup deletes a project by its handle and would reach the platform project. A create
// the platform accepts fails the step, naming the record that has to be removed by hand.
//
// By name, the request is sent only when the organisation holds no project record under the
// platform project's handle: with one, the platform derives a free handle and creates a project
// the run could not remove.
func (s *Steps) createProjectForPlatformProject(ctx context.Context, how string) error {
	id, err := requiredValue(ctx, keyPlatformProject)
	if err != nil {
		return fmt.Errorf("the scenario has not found the platform project: %w", err)
	}
	request := map[string]string{
		"displayName": "Synthetic duplicate of " + id,
		"description": "Sent by the APIP cloud integration test, which expects it to be refused.",
	}
	if how == "under the platform project's handle" {
		request["id"] = id
	} else {
		items, err := s.listEveryPage(ctx, projectsCollection)
		if err != nil {
			return err
		}
		if checkListed("APIP project list", id, false, items) != nil {
			return fmt.Errorf("the organisation holds an APIP project record under the platform project's handle %q, "+
				"so a create by its name would be given another handle and could not be removed: remove the record first", id)
		}
		request["displayName"] = id
	}
	resp, err := s.doAuthenticated(ctx, http.MethodPost, projectsCollection, request)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusCreated {
		created := id
		var project struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(resp.Body, &project) == nil && project.ID != "" {
			created = project.ID
		}
		return fmt.Errorf("the platform created an APIP project %q for the platform project %q: "+
			"remove its APIP record by hand, and leave the WSO2 Cloud project of the same name in place", created, id)
	}
	return nil
}
