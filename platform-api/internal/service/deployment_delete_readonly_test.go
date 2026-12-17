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
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// A gateway-originated artifact's deployment history belongs to the data plane, so the
// control plane must refuse to delete its deployments, as it refuses deploy, undeploy
// and restore. The services are built without a deployment repository: reaching it
// would panic, so a pass also shows the check runs before any deployment lookup.
func TestDeleteDeployment_GatewayOriginatedIsReadOnly(t *testing.T) {
	d := setupImportTest(t)
	const restUUID = "bbbbbbbb-0000-0000-0000-000000000001"
	const mcpUUID = "bbbbbbbb-0000-0000-0000-000000000002"
	const gqlUUID = "bbbbbbbb-0000-0000-0000-000000000003"
	const templateUUID = "bbbbbbbb-0000-0000-0000-000000000004"
	const providerUUID = "bbbbbbbb-0000-0000-0000-000000000005"
	const proxyUUID = "bbbbbbbb-0000-0000-0000-000000000006"
	seed := []struct {
		query string
		args  []interface{}
	}{
		{`INSERT INTO artifacts (uuid, type, organization_uuid) VALUES (?, ?, ?)`,
			[]interface{}{restUUID, constants.RestApi, importTestOrgID}},
		{`INSERT INTO rest_apis (uuid, organization_uuid, handle, display_name, project_uuid, configuration, origin) VALUES (?, ?, 'dp-rest', 'DP REST', ?, '{}', ?)`,
			[]interface{}{restUUID, importTestOrgID, importTestProjectID, constants.OriginDP}},
		{`INSERT INTO artifacts (uuid, type, organization_uuid) VALUES (?, ?, ?)`,
			[]interface{}{mcpUUID, constants.MCPProxy, importTestOrgID}},
		{`INSERT INTO mcp_proxies (uuid, organization_uuid, handle, display_name, description, project_uuid, configuration, origin) VALUES (?, ?, 'dp-mcp', 'DP MCP', '', ?, '{}', ?)`,
			[]interface{}{mcpUUID, importTestOrgID, importTestProjectID, constants.OriginDP}},
		{`INSERT INTO artifacts (uuid, type, organization_uuid) VALUES (?, ?, ?)`,
			[]interface{}{gqlUUID, constants.GraphQLApi, importTestOrgID}},
		{`INSERT INTO graphql_apis (uuid, organization_uuid, handle, display_name, description, project_uuid, configuration, origin) VALUES (?, ?, 'dp-gql', 'DP GraphQL', '', ?, '{}', ?)`,
			[]interface{}{gqlUUID, importTestOrgID, importTestProjectID, constants.OriginDP}},
		{`INSERT INTO llm_provider_templates (uuid, organization_uuid, handle, group_id, display_name, configuration) VALUES (?, ?, 'dp-template', 'dp-template', 'DP Template', '{}')`,
			[]interface{}{templateUUID, importTestOrgID}},
		{`INSERT INTO artifacts (uuid, type, organization_uuid) VALUES (?, ?, ?)`,
			[]interface{}{providerUUID, constants.LLMProvider, importTestOrgID}},
		{`INSERT INTO llm_providers (uuid, handle, display_name, description, template_uuid, configuration, origin, organization_uuid) VALUES (?, 'dp-provider', 'DP Provider', '', ?, '{}', ?, ?)`,
			[]interface{}{providerUUID, templateUUID, constants.OriginDP, importTestOrgID}},
		{`INSERT INTO artifacts (uuid, type, organization_uuid) VALUES (?, ?, ?)`,
			[]interface{}{proxyUUID, constants.LLMProxy, importTestOrgID}},
		{`INSERT INTO llm_proxies (uuid, handle, display_name, description, project_uuid, provider_uuid, configuration, origin, organization_uuid) VALUES (?, 'dp-proxy', 'DP Proxy', '', ?, ?, '{}', ?, ?)`,
			[]interface{}{proxyUUID, importTestProjectID, providerUUID, constants.OriginDP, importTestOrgID}},
	}
	for _, s := range seed {
		if _, err := d.db.Exec(s.query, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	rest := &DeploymentService{artifactRepo: d.artifactRepo}
	if err := rest.DeleteDeployment(restUUID, "dep-1", importTestOrgID, "tester"); !apperror.ArtifactReadOnly.Is(err) {
		t.Errorf("REST DeleteDeployment error = %v, want ArtifactReadOnly", err)
	}

	mcp := &MCPDeploymentService{artifactRepo: d.artifactRepo, mcpRepo: repository.NewMCPProxyRepo(d.db)}
	if err := mcp.DeleteDeploymentByHandle("dp-mcp", "dep-1", importTestOrgID, "tester"); !apperror.ArtifactReadOnly.Is(err) {
		t.Errorf("MCP DeleteDeploymentByHandle error = %v, want ArtifactReadOnly", err)
	}

	gql := &GraphQLAPIDeploymentService{graphqlRepo: d.graphqlAPIRepo}
	if err := gql.DeleteGraphQLAPIDeployment("dp-gql", "dep-1", importTestOrgID, "tester"); !apperror.ArtifactReadOnly.Is(err) {
		t.Errorf("GraphQL DeleteGraphQLAPIDeployment error = %v, want ArtifactReadOnly", err)
	}

	provider := &LLMProviderDeploymentService{providerRepo: repository.NewLLMProviderRepo(d.db)}
	if err := provider.DeleteLLMProviderDeployment("dp-provider", "dep-1", importTestOrgID, "tester"); !apperror.ArtifactReadOnly.Is(err) {
		t.Errorf("LLM provider DeleteLLMProviderDeployment error = %v, want ArtifactReadOnly", err)
	}

	proxy := &LLMProxyDeploymentService{proxyRepo: repository.NewLLMProxyRepo(d.db)}
	if err := proxy.DeleteLLMProxyDeployment("dp-proxy", "dep-1", importTestOrgID, "tester"); !apperror.ArtifactReadOnly.Is(err) {
		t.Errorf("LLM proxy DeleteLLMProxyDeployment error = %v, want ArtifactReadOnly", err)
	}
}
