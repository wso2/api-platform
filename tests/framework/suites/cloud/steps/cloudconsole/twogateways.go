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
	"strings"

	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// The first gateway of a scenario that uses two: the organisation's managed gateway, kept while a
// local self-hosted gateway becomes the active one.
const (
	keyFirstGatewayID       = "cloudFirstGatewayID"
	keyFirstGatewayEnv      = "cloudFirstGatewayEnvironment"
	keyFirstGatewayEndpoint = "cloudFirstGatewayEndpoint"
)

// registerTwoGatewaySteps binds the steps of a scenario that deploys one API to two gateways.
func (s *Steps) registerTwoGatewaySteps(sc stepRegistrar) {
	sc.Step(`^I keep the active APIP gateway as the first gateway$`, s.keepFirstGateway)
	sc.Step(`^I use the first gateway as the active gateway$`, s.useFirstGateway)
	sc.Step(`^I keep the (synthetic REST API|synthetic GraphQL API) deployment as "([^"]*)"$`, s.keepDeployment)
	sc.Step(`^I deploy the (synthetic REST API|synthetic GraphQL API) to the active gateway with the build its first gateway runs$`,
		s.deploySameBuild)
	sc.Step(`^I list the deployments of the (synthetic REST API|synthetic GraphQL API)(?: filtered by (gatewayId|status) "([^"]*)")?$`,
		s.listDeployments)
}

// keepFirstGateway keeps the active gateway's id, environment and endpoint as the first gateway's.
func (s *Steps) keepFirstGateway(ctx context.Context) error {
	return copyGateway(ctx, [3]string{keyGatewayID, keyGatewayEnv, keyGatewayEndpoint},
		[3]string{keyFirstGatewayID, keyFirstGatewayEnv, keyFirstGatewayEndpoint})
}

// useFirstGateway makes the first gateway the active one again.
func (s *Steps) useFirstGateway(ctx context.Context) error {
	return copyGateway(ctx, [3]string{keyFirstGatewayID, keyFirstGatewayEnv, keyFirstGatewayEndpoint},
		[3]string{keyGatewayID, keyGatewayEnv, keyGatewayEndpoint})
}

func copyGateway(ctx context.Context, from, to [3]string) error {
	for i := range from {
		value, err := requiredValue(ctx, from[i])
		if err != nil {
			return fmt.Errorf("the scenario has no gateway to keep: %w", err)
		}
		if err := tcontext.Set(ctx, to[i], value); err != nil {
			return err
		}
	}
	return nil
}

// keepDeployment keeps the id of the API's latest deployment under key, so a later deployment of
// the same API to another gateway does not replace it.
func (s *Steps) keepDeployment(ctx context.Context, label, key string) error {
	id, err := requiredValue(ctx, apiRefFor(label).deployment)
	if err != nil {
		return fmt.Errorf("the %s has no deployment to keep: %w", label, err)
	}
	return tcontext.Set(ctx, strings.TrimSpace(key), id)
}

// deploySameBuild deploys to the active gateway the build the API's latest deployment rendered. An
// environment runs one build of an API at a time, so a second gateway of the same environment
// takes the build the first one runs; a new build there would be refused.
func (s *Steps) deploySameBuild(ctx context.Context, label string) error {
	ref := apiRefFor(label)
	builds := optionalValue(ctx, ref.builds)
	if builds == "" {
		return fmt.Errorf("the %s has no deployed build to deploy again", label)
	}
	_, err := s.deployRefToActiveGateway(ctx, ref, builds[strings.LastIndex(builds, ",")+1:])
	return err
}

// listDeployments lists the API's deployments, filtered by gateway or by status when asked, and
// publishes the answer.
func (s *Steps) listDeployments(ctx context.Context, label, filter, value string) error {
	ref := apiRefFor(label)
	apiID, err := requiredValue(ctx, ref.id)
	if err != nil {
		return err
	}
	path := ref.collection + "/" + url.PathEscape(apiID) + "/deployments"
	if filter != "" {
		if value, err = expandCloudValue(ctx, value); err != nil {
			return err
		}
		path += "?" + url.Values{filter: {value}}.Encode()
	}
	_, err = s.doAuthenticated(ctx, http.MethodGet, path, nil)
	return err
}
