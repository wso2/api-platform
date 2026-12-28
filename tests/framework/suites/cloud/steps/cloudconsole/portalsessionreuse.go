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
	"net/http"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// A portal runner signs in once per actor and reuses the session in the scenarios after: signing in
// for every scenario is a burst the identity provider throttles, refusing sign-ins and failing the
// portal's own code exchange. A scenario tagged @fresh-sign-in tests the sign-in itself, so it
// always signs in afresh, and a session the portal no longer takes is signed in again.

const (
	// freshSignInTag marks a scenario whose sign-in is what it tests.
	freshSignInTag = "@fresh-sign-in"
	// keyFreshSignIn holds "true" while the scenario carries freshSignInTag.
	keyFreshSignIn = "cloudFreshSignIn"
	// keyRunnerConsumerSession and keyRunnerAdminSession hold the runner's signed-in browsers.
	keyRunnerConsumerSession = "cloudRunnerConsumerSession"
	keyRunnerAdminSession    = "cloudRunnerAdminSession"
	// adminSessionProbe is a listing only a signed-in portal administrator may read.
	adminSessionProbe = "/webhook-subscribers?limit=1"
)

// markFreshSignIn records whether the scenario tests its own sign-in.
func markFreshSignIn(ctx context.Context, scenario *godog.Scenario) error {
	fresh := ""
	if scenario != nil {
		for _, tag := range scenario.Tags {
			if tag != nil && tag.Name == freshSignInTag {
				fresh = "true"
			}
		}
	}
	return tcontext.Set(ctx, keyFreshSignIn, fresh)
}

// runnerSession returns the runner's browser under key, or nil when the scenario signs in afresh or
// the runner holds none.
func runnerSession(ctx context.Context, key string) *portalBrowser {
	if optionalValue(ctx, keyFreshSignIn) != "" {
		return nil
	}
	value, ok := tcontext.Get(ctx, key)
	if !ok {
		return nil
	}
	browser, _ := value.(*portalBrowser)
	return browser
}

// keepRunnerSession records a browser that has just signed in as the runner's session for its actor.
func keepRunnerSession(ctx context.Context, key string, browser *portalBrowser) error {
	if browser == nil {
		return nil
	}
	return tcontext.Set(ctx, key, browser)
}

// reuseConsumerSession gives the scenario the runner's consumer browser when the portal still takes
// its session, publishing the signed-in page as a sign-in would. It reports whether it did.
func (s *Steps) reuseConsumerSession(ctx context.Context) (bool, error) {
	browser := runnerSession(ctx, keyRunnerConsumerSession)
	if browser == nil {
		return false, nil
	}
	resp, err := s.openSignedInPage(ctx, browser)
	if err != nil || resp.StatusCode != http.StatusOK {
		return false, nil
	}
	return true, tcontext.Set(ctx, keyPortalBrowser, browser)
}

// reusableAdminSession returns the runner's administrator browser when the portal still takes its
// session, or nil.
func reusableAdminSession(ctx context.Context) *portalBrowser {
	browser := runnerSession(ctx, keyRunnerAdminSession)
	if browser == nil {
		return nil
	}
	resp, err := browser.apiRequest(ctx, http.MethodGet, adminSessionProbe, nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil
	}
	return browser
}
