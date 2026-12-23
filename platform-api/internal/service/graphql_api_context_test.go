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

package service

import (
	"strings"
	"testing"

	"github.com/wso2/api-platform/platform-api/api"
	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/utils"
)

// The gateway-controller validates a GraphQL artifact's context with the same rule it applies
// to a REST API ("Context must start with /", see graphql_deployment.go's
// validateGraphQLAPIConfig and config.APIValidator.ValidateContext), and it compiles the value
// into the route regex "^" + QuoteMeta(context) + "/?$", which a path without a leading slash
// can never match. The Platform API accepted the string anyway, so the failure surfaced only
// when a deployment was attempted, against a field the create had already accepted. The REST
// side refuses the same string at create with "Invalid API context format.", so the GraphQL
// side has to refuse it there too. The same goes for the gateway's other two context rules: no
// trailing slash except on "/", and at most 200 characters.
func TestGraphQLCreate_RefusesContextTheGatewayRejects(t *testing.T) {
	refused := []string{
		"countries", "graphql/countries", " /countries", "v1/countries",
		"/countries/", "/countries/v1.0/graphql/", "//",
		"/" + strings.Repeat("a", 200),
	}
	for _, context := range refused {
		repo := &mockGraphQLAPIRepo{}
		svc := newGraphQLTestService(repo, &model.Project{ID: "project-uuid", OrganizationID: "org-1"})
		req := &api.CreateGraphQLAPIRequest{
			DisplayName: "Countries GraphQL API",
			Context:     graphQLStrPtr(context),
			Version:     "v1.0",
			ProjectId:   "project-uuid",
			Sdl:         graphQLStrPtr(validCountriesGraphQLSDL),
			Upstream: api.Upstream{
				Main: api.UpstreamDefinition{Url: graphQLStrPtr("https://countries.example.com/graphql")},
			},
		}

		_, err := svc.Create("org-1", "creator-uuid", req)
		if err == nil {
			t.Fatalf("Create accepted the context %q, which the gateway rejects when the API is deployed", context)
		}
		if code := graphQLCatalogCode(t, err); code != apperror.CodeCommonValidationFailed {
			t.Errorf("Create refused the context %q with %q, want %q", context, code, apperror.CodeCommonValidationFailed)
		}
		if repo.created != nil {
			t.Fatalf("Create stored an API for the refused context %q", context)
		}
	}
}

// The control: a context the gateway can serve is still accepted, and so is an omitted one,
// which keeps the documented behaviour of deriving "/{handle}/{version}/graphql".
func TestGraphQLCreate_AcceptedContexts(t *testing.T) {
	cases := []struct {
		name    string
		context *string
	}{
		{"root-relative context", graphQLStrPtr("/countries")},
		{"context with the version placeholder", graphQLStrPtr("/countries/$version")},
		{"context ending in /graphql", graphQLStrPtr("/countries/v1.0/graphql")},
		{"root context", graphQLStrPtr("/")},
		{"context of 200 characters", graphQLStrPtr("/" + strings.Repeat("a", 199))},
		{"context omitted", nil},
		{"whitespace-only context", graphQLStrPtr("   ")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &mockGraphQLAPIRepo{}
			svc := newGraphQLTestService(repo, &model.Project{ID: "project-uuid", OrganizationID: "org-1"})
			req := &api.CreateGraphQLAPIRequest{
				DisplayName: "Countries GraphQL API",
				Context:     tc.context,
				Version:     "v1.0",
				ProjectId:   "project-uuid",
				Sdl:         graphQLStrPtr(validCountriesGraphQLSDL),
				Upstream: api.Upstream{
					Main: api.UpstreamDefinition{Url: graphQLStrPtr("https://countries.example.com/graphql")},
				},
			}

			if _, err := svc.Create("org-1", "creator-uuid", req); err != nil {
				t.Fatalf("Create refused a context the gateway can serve: %v", err)
			}
			if repo.created == nil {
				t.Fatal("expected the API to be stored")
			}
			if repo.created.Configuration.Context == nil || *repo.created.Configuration.Context == "" {
				t.Fatal("expected the stored API to carry a context")
			}
			if tc.name == "whitespace-only context" {
				want := defaultGraphQLContext(repo.created.Handle, "v1.0")
				if got := *repo.created.Configuration.Context; got != want {
					t.Errorf("whitespace-only context stored as %q, want the default %q", got, want)
				}
			}
		})
	}
}

// The shared helper the Agent proxy and the LLM paths validate a context with is not usable
// here: its charset has no ".", so it refuses "/countries/v1.0/graphql" — the shape the
// documented default ("/{handle}/v{version}/graphql") produces for any dotted version. This
// pins that difference so a later refactor onto utils.ValidateContext does not silently break
// the default path.
func TestGraphQLContext_SharedHelperIsStricterThanTheDefault(t *testing.T) {
	if err := utils.ValidateContext("/countries/v1.0/graphql"); err == nil {
		t.Fatal("utils.ValidateContext accepted a dotted version segment; the narrow check could be replaced by the shared helper")
	}
	if err := utils.ValidateContext("countries"); err == nil {
		t.Fatal("utils.ValidateContext accepted a context without a leading slash")
	}
	if err := utils.ValidateContext("/countries"); err != nil {
		t.Fatalf("utils.ValidateContext refused a plain context: %v", err)
	}
}

// Update takes the same context, and a caller who supplies a broken one on update has to be
// told before the new deployment carries it.
func TestGraphQLUpdate_RefusesContextTheGatewayRejects(t *testing.T) {
	stored := &model.GraphQLAPI{
		ID:             "some-uuid",
		Handle:         "countries-graphql-api",
		OrganizationID: "org-1",
		ProjectID:      "project-uuid",
		Origin:         "control_plane",
		Configuration:  model.GraphQLAPIConfig{SDL: validCountriesGraphQLSDL, IntrospectionMode: "SDL"},
	}
	repo := &mockGraphQLAPIRepo{
		getByHandleFunc: func(handle, orgUUID string) (*model.GraphQLAPI, error) {
			return stored, nil
		},
	}
	svc := newGraphQLTestService(repo, nil)
	for _, context := range []string{"countries", "/countries/", "/" + strings.Repeat("a", 200)} {
		req := &api.GraphQLAPI{
			DisplayName: "Countries GraphQL API",
			Context:     graphQLStrPtr(context),
			Version:     "v1.0",
			Sdl:         graphQLStrPtr(validCountriesGraphQLSDL),
			Upstream:    api.Upstream{Main: api.UpstreamDefinition{Url: graphQLStrPtr("https://example.com/graphql")}},
		}

		_, err := svc.Update("org-1", "countries-graphql-api", "updater-uuid", req)
		if err == nil {
			t.Fatalf("Update accepted the context %q, which the gateway rejects when the API is deployed", context)
		}
		if code := graphQLCatalogCode(t, err); code != apperror.CodeCommonValidationFailed {
			t.Errorf("Update refused the context %q with %q, want %q", context, code, apperror.CodeCommonValidationFailed)
		}
		if repo.updated != nil {
			t.Fatalf("Update stored an API for the refused context %q", context)
		}
	}
}
