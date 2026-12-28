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
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// A restricted caller is a console user of the suite's organisation whose token holds fewer scopes
// than the suite's own, for the scenarios that check what such a caller is refused. Its token comes
// from the environment, like the console token, and is sent by one step at a time: the step that
// names the caller sends it, and every other step and cleanup send the console token.
const (
	callerReadOnly = "read-only"
	callerNoScope  = "no-APIP-scope"

	cloudConsoleReadOnlyTokenEnv     = "CLOUD_CONSOLE_READ_ONLY_ACCESS_TOKEN"
	cloudConsoleReadOnlyTokenFileEnv = "CLOUD_CONSOLE_READ_ONLY_ACCESS_TOKEN_FILE"
	cloudConsoleNoScopeTokenEnv      = "CLOUD_CONSOLE_NO_SCOPE_ACCESS_TOKEN"
	cloudConsoleNoScopeTokenFileEnv  = "CLOUD_CONSOLE_NO_SCOPE_ACCESS_TOKEN_FILE"

	// keyCallerToken holds the restricted caller's token while one step sends it.
	keyCallerToken = "cloudRestrictedCallerToken"
)

// restrictedScopes are the scopes a read-only caller must not hold for the checks to mean anything:
// with any of them, a refusal the scenario expects could not happen.
var restrictedScopes = []string{"ap:rest_api:create", "ap:rest_api:update", "ap:rest_api:delete", "ap:rest_api:manage"}

func (s *Steps) registerRestrictedCallerSteps(sc stepRegistrar) {
	sc.Step(`^I hold the (read-only|no-APIP-scope) caller's console token$`, s.holdCallerToken)
	sc.Step(`^I send an authenticated "([^"]*)" request to the APIP cloud path "([^"]*)" as the (read-only|no-APIP-scope) caller$`,
		func(ctx context.Context, method, path, caller string) error {
			return s.asCaller(ctx, caller, func(ctx context.Context) error {
				path, err := expandCloudValue(ctx, path)
				if err != nil {
					return err
				}
				return s.sendAuthenticatedRequest(ctx, method, path)
			})
		})
	sc.Step(`^I validate the spec fixture "([^"]*)" as the (read-only|no-APIP-scope) caller$`,
		func(ctx context.Context, fixture, caller string) error {
			return s.asCaller(ctx, caller, func(ctx context.Context) error { return s.validateSpecFixture(ctx, fixture) })
		})
	sc.Step(`^I submit a synthetic REST API import as the (read-only|no-APIP-scope) caller with:$`,
		func(ctx context.Context, caller string, table *godog.Table) error {
			return s.asCaller(ctx, caller, func(ctx context.Context) error { return s.submitAPIImport(ctx, table) })
		})
	sc.Step(`^I try to replace the definition of the synthetic REST API with the spec fixture "([^"]*)" as the (read-only|no-APIP-scope) caller$`,
		func(ctx context.Context, fixture, caller string) error {
			return s.asCaller(ctx, caller, func(ctx context.Context) error {
				_, err := s.sendReplaceDefinition(ctx, fixture)
				return err
			})
		})
}

// callerToken returns the caller's token, or "" when the environment supplies none.
func callerToken(caller string) (string, error) {
	tokenEnv, fileEnv := cloudConsoleReadOnlyTokenEnv, cloudConsoleReadOnlyTokenFileEnv
	if caller == callerNoScope {
		tokenEnv, fileEnv = cloudConsoleNoScopeTokenEnv, cloudConsoleNoScopeTokenFileEnv
	}
	if strings.TrimSpace(os.Getenv(tokenEnv)) == "" && strings.TrimSpace(os.Getenv(fileEnv)) == "" {
		return "", nil
	}
	return currentToken(tokenEnv, fileEnv)
}

// checkCallerScopes refuses a token whose scopes would make the caller's refusals meaningless: a
// read-only caller reads REST APIs and may not write them, and a no-APIP-scope caller holds no ap:
// scope at all. The token is never quoted; only the scopes it holds are named.
func checkCallerScopes(caller, token string) error {
	_, claims, err := decodeJWT(token)
	if err != nil {
		return fmt.Errorf("the %s caller's token is not a readable JWT: %w", caller, err)
	}
	scope, _ := claims["scope"].(string)
	scopes := strings.Fields(scope)
	switch caller {
	case callerReadOnly:
		if !slices.Contains(scopes, "ap:rest_api:read") {
			return fmt.Errorf("the read-only caller's token does not hold ap:rest_api:read")
		}
		for _, held := range restrictedScopes {
			if slices.Contains(scopes, held) {
				return fmt.Errorf("the read-only caller's token holds %s, so it is not read-only", held)
			}
		}
	case callerNoScope:
		for _, held := range scopes {
			if strings.HasPrefix(held, "ap:") {
				return fmt.Errorf("the no-APIP-scope caller's token holds %s", held)
			}
		}
	}
	return nil
}

// holdCallerToken checks the environment supplies the caller's token, with the scopes the caller
// is named for, and skips the scenario when it supplies none.
func (s *Steps) holdCallerToken(_ context.Context, caller string) error {
	_, err := checkedCallerToken(caller)
	return err
}

// checkedCallerToken reads the caller's token once and returns it only when it holds the scopes the
// caller is named for, so the token checked is the token sent. It returns godog.ErrSkip when the
// environment supplies none.
func checkedCallerToken(caller string) (string, error) {
	token, err := callerToken(caller)
	if err != nil {
		return "", err
	}
	if token == "" {
		slog.Warn("skipping: no restricted caller token supplied", "caller", caller)
		return "", godog.ErrSkip
	}
	if err := checkCallerScopes(caller, token); err != nil {
		return "", err
	}
	return token, nil
}

// asCaller runs a request step with the caller's token in place of the console token, and puts the
// console token back after it, so no later step or cleanup sends the caller's token.
func (s *Steps) asCaller(ctx context.Context, caller string, step func(context.Context) error) error {
	token, err := checkedCallerToken(caller)
	if err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyCallerToken, token); err != nil {
		return err
	}
	defer func() { _ = tcontext.Set(ctx, keyCallerToken, "") }()
	return step(ctx)
}

// sendReplaceDefinition PUTs a spec fixture as the synthetic REST API's definition and publishes the
// answer, whatever its status.
func (s *Steps) sendReplaceDefinition(ctx context.Context, fixture string) (*httpx.Response, error) {
	id, err := requiredValue(ctx, primaryAPI.id)
	if err != nil {
		return nil, err
	}
	body, contentType, err := documentForm([][2]string{{"file", specFieldPrefix + fixture}})
	if err != nil {
		return nil, err
	}
	return s.doAuthenticatedContent(ctx, http.MethodPut,
		restAPIsCollection+"/"+url.PathEscape(id)+"/openapi", contentType, body)
}
