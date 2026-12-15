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
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

const (
	// tokenIssuerEnv overrides the testbench mock that issues signed tokens and publishes its JWKS.
	tokenIssuerEnv     = "CLOUD_IT_TOKEN_ISSUER_URL"
	defaultTokenIssuer = "https://development-wso2cloud.gateway.dev.cloud.wso2.com/apip-testbench-mocks/jwks"

	// keyIssuerToken holds a token the testbench issuer signed. It is a credential, so it is
	// expanded only into request headers and never published or reported.
	keyIssuerToken = "cloudIssuerToken"
)

// registerTokenIssuerSteps binds the steps that make a synthetic managed gateway the active one,
// trust the testbench token issuer on it, and obtain a token from that issuer.
func (s *Steps) registerTokenIssuerSteps(sc stepRegistrar) {
	sc.Step(`^I use synthetic managed APIP gateway (\d+) as the active gateway$`, s.useSyntheticGateway)
	sc.Step(`^I trust the testbench token issuer on the selected gateway as "([^"]*)"$`, s.trustTokenIssuer)
	sc.Step(`^I obtain a token from the testbench token issuer$`, s.obtainIssuerToken)
	sc.Step(`^I send the GraphQL request "([^"]*)" to the synthetic GraphQL API with the header "([^"]*)" set to "([^"]*)" until status (\d+)$`,
		s.sendGraphQLWithHeader)
}

// useSyntheticGateway makes a synthetic managed gateway of the runner the one the deployment and
// data-plane steps use, with the first endpoint it lists that passes the data-plane host check.
func (s *Steps) useSyntheticGateway(ctx context.Context, n int) error {
	id, environment, err := syntheticGatewayAt(ctx, n)
	if err != nil {
		return err
	}
	items, err := s.fetchGatewayList(ctx, "")
	if err != nil {
		return err
	}
	for _, item := range items {
		if got, _ := item["id"].(string); got != id {
			continue
		}
		endpoints, _ := item["endpoints"].([]any)
		endpoint, ok, err := firstApprovedDataPlaneEndpoint(ctx, s, endpoints)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("synthetic managed gateway %s lists no endpoint that passes the data-plane host check", id)
		}
		tcontext.Remove(ctx, keyGatewayHost)
		if host, _ := item["host"].(string); strings.TrimSpace(host) != "" {
			if err := tcontext.Set(ctx, keyGatewayHost, strings.TrimSpace(host)); err != nil {
				return err
			}
		}
		for key, value := range map[string]string{keyGatewayID: id, keyGatewayEnv: environment, keyGatewayEndpoint: endpoint} {
			if err := tcontext.Set(ctx, key, value); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("synthetic managed gateway %s is not listed", id)
}

// tokenIssuer is the testbench mock's base URL.
func tokenIssuer() (string, error) {
	return testbenchURL(tokenIssuerEnv, defaultTokenIssuer)
}

// issueToken asks the testbench issuer for a signed token.
func (s *Steps) issueToken(ctx context.Context) (string, error) {
	base, err := tokenIssuer()
	if err != nil {
		return "", err
	}
	resp, err := s.client.Do(ctx, httpx.Request{Method: http.MethodGet, URL: base + "/token"}, 0, 0)
	if err != nil {
		return "", fmt.Errorf("asking the testbench issuer for a token: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the testbench issuer answered %d", resp.StatusCode)
	}
	token := strings.TrimSpace(string(resp.Body))
	if strings.Count(token, ".") != 2 {
		return "", fmt.Errorf("the testbench issuer did not answer with a JWT")
	}
	return token, nil
}

// tokenIssuerClaim reads the iss claim of a JWT without verifying it: the gateway is what verifies it.
func tokenIssuerClaim(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("decoding the token's claims: %w", err)
	}
	var claims struct {
		Issuer string `json:"iss"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", fmt.Errorf("reading the token's claims: %w", err)
	}
	if claims.Issuer == "" {
		return "", fmt.Errorf("the token names no issuer")
	}
	return claims.Issuer, nil
}

// trustTokenIssuer adds the testbench issuer as a key manager of the selected gateway's
// configuration, under the name a jwt-auth policy refers to it by. The issuer is read from a token
// it signs, so the key manager trusts exactly the issuer its tokens name. It writes only to a
// synthetic gateway the scenario selected, never falling back to the shared active gateway.
func (s *Steps) trustTokenIssuer(ctx context.Context, name string) error {
	id := optionalValue(ctx, keyConfigTarget)
	if id == "" {
		return fmt.Errorf("trusting an issuer changes a gateway's configuration: select a synthetic managed gateway's configuration first")
	}
	resolved, err := expandCloudValue(ctx, name)
	if err != nil {
		return err
	}
	token, err := s.issueToken(ctx)
	if err != nil {
		return err
	}
	issuer, err := tokenIssuerClaim(token)
	if err != nil {
		return err
	}
	base, err := tokenIssuer()
	if err != nil {
		return err
	}
	body := map[string]any{
		"values": map[string]any{},
		"keyManagers": []map[string]string{{
			"name": resolved, "issuer": issuer, "jwksUri": base + "/.well-known/jwks.json",
		}},
	}
	return retry.Await(ctx, retry.Options{Timeout: configSaveTimeout, Interval: 3 * time.Second},
		func(ctx context.Context) (*httpx.Response, error) {
			resp, err := s.doAuthenticated(ctx, http.MethodPut, configurationPath(id), body)
			if err != nil {
				return nil, retry.Transient(err)
			}
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict {
				return nil, responseError(resp)
			}
			return resp, nil
		},
		func(resp *httpx.Response) bool { return resp != nil && resp.StatusCode == http.StatusOK },
		"waiting for the key manager of managed gateway "+id+" to be saved")
}

// obtainIssuerToken keeps a token the testbench issuer signed for the scenario's requests.
func (s *Steps) obtainIssuerToken(ctx context.Context) error {
	token, err := s.issueToken(ctx)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyIssuerToken, token)
}

// sendGraphQLWithHeader posts a GraphQL request with one header, whose value may name a stored
// token, until the gateway answers with the status.
func (s *Steps) sendGraphQLWithHeader(ctx context.Context, request, name, value string, want int) error {
	resolved, err := expandCloudValue(ctx, value)
	if err != nil {
		return err
	}
	return s.sendGraphQL(ctx, request, map[string]string{name: resolved}, want)
}
