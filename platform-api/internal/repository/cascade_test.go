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

package repository

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/wso2/api-platform/platform-api/internal/model"
)

// graph holds the identifiers seeded into a single organization.
type graph struct {
	org, project, app          string
	apiArtifact, depArtifact   string
	plan, sub, gateway, deploy string
	apiKey                     string
	planCondition              string
	secretHandle               string
	customPolicy               string
	apiPortal                  string
	apiDoc                     string
}

// seedOrgGraph inserts a representative object graph for one organization that
// touches every table whose foreign keys were changed for SQL Server
// (applications, subscriptions, deployments, deployment_status, api_portals)
// plus their parents. api_portals carries one active portal row per org.
// api_documents carries one fixture row too — api_publication_doc_mappings.doc_uuid
// has a hard FK to api_documents(uuid), so real docIds resolution needs a real
// row to resolve against. api_publications itself stays unseeded — no
// repository code writes it via this fixture path; the integration tests
// that exercise it seed through PublicationService/PublicationRepo directly
// instead.
func seedOrgGraph(t *testing.T, tdb *schemaDB) graph {
	t.Helper()
	g := graph{
		org: id(), project: id(), app: id(),
		apiArtifact: id(), depArtifact: id(),
		plan: id(), sub: id(), gateway: id(), deploy: id(),
		apiKey:        id(),
		planCondition: id(),
		secretHandle:  id(),
		customPolicy:  id(),
		apiPortal:     id(),
		apiDoc:        id(),
	}

	tdb.exec(t, `INSERT INTO organizations (uuid, handle, display_name, region, idp_organization_ref_uuid) VALUES (?, ?, ?, ?, ?)`,
		g.org, "h-"+g.org[:8], "it org", "us", "idp-ref")
	tdb.exec(t, `INSERT INTO projects (uuid, handle, display_name, organization_uuid) VALUES (?, ?, ?, ?)`,
		g.project, "proj", "proj", g.org)
	tdb.exec(t, `INSERT INTO applications (uuid, handle, project_uuid, organization_uuid, display_name, type) VALUES (?, ?, ?, ?, ?, ?)`,
		g.app, "app-"+g.app[:8], g.project, g.org, "app", "standard")

	// REST API: an artifact + its rest_apis row (shared uuid).
	tdb.exec(t, `INSERT INTO artifacts (uuid, type, organization_uuid) VALUES (?, ?, ?)`,
		g.apiArtifact, "rest_api", g.org)
	tdb.exec(t, `INSERT INTO rest_apis (uuid, organization_uuid, handle, display_name, version, project_uuid, lifecycle_status, configuration) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		g.apiArtifact, g.org, "api-"+g.apiArtifact[:8], "api", "v1.0", g.project, "CREATED", []byte("{}"))

	tdb.exec(t, `INSERT INTO subscription_plans (uuid, handle, display_name, organization_uuid) VALUES (?, ?, ?, ?)`,
		g.plan, "plan-"+g.plan[:8], "Plan "+g.plan[:8], g.org)
	tdb.exec(t, `INSERT INTO subscription_plan_conditions (uuid, subscription_plan_uuid, organization_uuid, condition_id, condition_type, params) VALUES (?, ?, ?, ?, ?, ?)`,
		g.planCondition, g.plan, g.org, "requests", "request-count", []byte(`{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}`))
	tdb.exec(t, `INSERT INTO subscriptions (uuid, artifact_uuid, subscriber_id, subscription_token, subscription_token_hash, subscription_plan_uuid, organization_uuid)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		g.sub, g.apiArtifact, "subscriber", "tok-"+g.sub[:8], "hash-"+g.sub[:8], g.plan, g.org)

	// Gateway + a deployment + its current status.
	tdb.exec(t, `INSERT INTO gateways (uuid, organization_uuid, handle, display_name, properties) VALUES (?, ?, ?, ?, ?)`,
		g.gateway, g.org, "gw-"+g.gateway[:8], "gw", []byte("{}"))
	tdb.exec(t, `INSERT INTO artifacts (uuid, type, organization_uuid) VALUES (?, ?, ?)`,
		g.depArtifact, "rest_api", g.org)
	tdb.exec(t, `INSERT INTO deployments (uuid, display_name, artifact_uuid, organization_uuid, gateway_uuid, content) VALUES (?, ?, ?, ?, ?, ?)`,
		g.deploy, "d", g.depArtifact, g.org, g.gateway, []byte("x"))
	tdb.exec(t, `INSERT INTO deployment_status (artifact_uuid, organization_uuid, gateway_uuid, deployment_uuid) VALUES (?, ?, ?, ?)`,
		g.depArtifact, g.org, g.gateway, g.deploy)

	// One gateway-scoped secret ref (written at deploy time) and one artifact-level secret
	// ref (gateway_id = ''), so gateway deletion tests can assert only the former is removed.
	tdb.exec(t, `INSERT INTO artifact_secret_refs (organization_uuid, artifact_uuid, secret_handle, gateway_id) VALUES (?, ?, ?, ?)`,
		g.org, g.depArtifact, g.secretHandle, g.gateway)
	tdb.exec(t, `INSERT INTO artifact_secret_refs (organization_uuid, artifact_uuid, secret_handle, gateway_id) VALUES (?, ?, ?, ?)`,
		g.org, g.depArtifact, g.secretHandle, "")

	// An API key on the deployment artifact + its application mapping.
	tdb.exec(t, `INSERT INTO api_keys (uuid, artifact_uuid, handle, display_name, masked_api_key, api_key_hashes) VALUES (?, ?, ?, ?, ?, ?)`,
		g.apiKey, g.depArtifact, "key", "key", "ab12", []byte("{}"))
	tdb.exec(t, `INSERT INTO application_api_key_mappings (application_uuid, api_key_id) VALUES (?, ?)`, g.app, g.apiKey)
	tdb.exec(t, `INSERT INTO application_artifact_mappings (application_uuid, artifact_uuid) VALUES (?, ?)`, g.app, g.depArtifact)

	// A gateway custom policy locked "in use" by the REST API artifact.
	tdb.exec(t, `INSERT INTO gateway_custom_policies (uuid, organization_uuid, name, version, policy_definition) VALUES (?, ?, ?, ?, ?)`,
		g.customPolicy, g.org, "policy-"+g.customPolicy[:8], "v1.0.0", []byte("{}"))
	tdb.exec(t, `INSERT INTO gateway_custom_policy_usages (policy_uuid, artifact_uuid) VALUES (?, ?)`,
		g.customPolicy, g.apiArtifact)

	// One active API Portal fixture. api_publications itself stays unseeded
	// here — no repository code writes it via this fixture path.
	tdb.exec(t, `INSERT INTO api_portals (uuid, organization_uuid, handle, display_name, status, internal_auth_key, metadata) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		g.apiPortal, g.org, "portal-"+g.apiPortal[:8], "portal", "active", []byte("dummy-key"), []byte("{}"))

	// One API document fixture — see the comment above the graph struct.
	// Real doc content is owned by another team; this is only ever resolved
	// by handle, never served, by this feature.
	tdb.exec(t, `INSERT INTO api_documents (uuid, artifact_uuid, organization_uuid, type, handle, display_name, file_name, content_type, content) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.apiDoc, g.apiArtifact, g.org, "MARKDOWN", "doc-"+g.apiDoc[:8], "Quickstart", "quickstart.md", "text/markdown", []byte("# Quickstart"))
	return g
}

// TestCascade_DeleteRestAPIRemovesSubscriptions verifies the kept
// api_uuid -> rest_apis CASCADE still removes subscriptions (the
// subscriptions.organization_uuid / artifacts edges are now NO ACTION on
// SQL Server, so cleanup must flow through rest_apis).
func TestCascade_DeleteRestAPIRemovesSubscriptions(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)

	if got := tdb.count(t, "subscriptions", "uuid", g.sub); got != 1 {
		t.Fatalf("precondition: want 1 subscription, got %d", got)
	}
	// Mirrors APIRepo.DeleteAPI ordering: deployments are removed explicitly,
	// rest_apis + artifacts cascade the rest.
	tdb.exec(t, `DELETE FROM rest_apis WHERE uuid = ?`, g.apiArtifact)
	tdb.exec(t, `DELETE FROM artifacts WHERE uuid = ?`, g.apiArtifact)

	if got := tdb.count(t, "subscriptions", "uuid", g.sub); got != 0 {
		t.Fatalf("subscription not cascade-deleted after REST API delete: %d remain", got)
	}
}

// TestCascade_DeleteArtifactRemovesCustomPolicyUsages verifies deleting an
// artifact releases any gateway custom policy it locked "in use".
func TestCascade_DeleteArtifactRemovesCustomPolicyUsages(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)

	if got := tdb.count(t, "gateway_custom_policy_usages", "policy_uuid", g.customPolicy); got != 1 {
		t.Fatalf("precondition: want 1 policy usage, got %d", got)
	}

	tdb.exec(t, `DELETE FROM rest_apis WHERE uuid = ?`, g.apiArtifact)
	tdb.exec(t, `DELETE FROM artifacts WHERE uuid = ?`, g.apiArtifact)

	if got := tdb.count(t, "gateway_custom_policy_usages", "policy_uuid", g.customPolicy); got != 0 {
		t.Fatalf("custom policy usage not cascade-deleted after artifact delete: %d remain", got)
	}
}

// TestCascade_DeleteGatewayRemovesDeployments verifies gateway deletion still
// removes its deployments and deployment_status (deployment_status now cascades
// only via deployment_uuid on SQL Server).
func TestCascade_DeleteGatewayRemovesDeployments(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)

	if got := tdb.count(t, "deployment_status", "deployment_uuid", g.deploy); got != 1 {
		t.Fatalf("precondition: want 1 deployment_status, got %d", got)
	}
	tdb.exec(t, `DELETE FROM gateways WHERE uuid = ? AND organization_uuid = ?`, g.gateway, g.org)

	if got := tdb.count(t, "deployments", "uuid", g.deploy); got != 0 {
		t.Fatalf("deployment not removed after gateway delete: %d remain", got)
	}
	if got := tdb.count(t, "deployment_status", "deployment_uuid", g.deploy); got != 0 {
		t.Fatalf("deployment_status not removed after gateway delete: %d remain", got)
	}
}

// TestCascade_GatewayRepoDeleteRemovesDeploymentInfo verifies that
// GatewayRepo.Delete (issue #2658) explicitly removes deployments,
// deployment_status and gateway-scoped artifact_secret_refs for the deleted
// gateway, rather than relying solely on FK cascade — which on SQL Server does
// not cover a deployment_status row without a matching deployments snapshot,
// and never covers artifact_secret_refs (no FK to gateways on any engine).
// It also confirms HasActiveDeployment no longer reports the artifact as
// deployed, which is what previously blocked artifact deletion with a 409
// ARTIFACT_DEPLOYED after the gateway had already been removed.
func TestCascade_GatewayRepoDeleteRemovesDeploymentInfo(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)

	if got := tdb.count(t, "deployment_status", "deployment_uuid", g.deploy); got != 1 {
		t.Fatalf("precondition: want 1 deployment_status, got %d", got)
	}
	if got := tdb.count(t, "artifact_secret_refs", "secret_handle", g.secretHandle); got != 2 {
		t.Fatalf("precondition: want 2 artifact_secret_refs, got %d", got)
	}

	deploymentRepo := NewDeploymentRepo(tdb.db, NewArtifactTableRegistry())
	if active, err := deploymentRepo.HasActiveDeployment(g.depArtifact, g.org); err != nil {
		t.Fatalf("HasActiveDeployment precondition check failed: %v", err)
	} else if !active {
		t.Fatalf("precondition: want artifact to have an active deployment")
	}

	gatewayRepo := NewGatewayRepo(tdb.db)
	if err := gatewayRepo.Delete(g.gateway, g.org); err != nil {
		t.Fatalf("GatewayRepo.Delete failed: %v", err)
	}

	if got := tdb.count(t, "deployments", "uuid", g.deploy); got != 0 {
		t.Fatalf("deployment not removed after GatewayRepo.Delete: %d remain", got)
	}
	if got := tdb.count(t, "deployment_status", "deployment_uuid", g.deploy); got != 0 {
		t.Fatalf("deployment_status not removed after GatewayRepo.Delete: %d remain", got)
	}

	var gatewayScopedRefs int
	q := tdb.db.Rebind(`SELECT COUNT(*) FROM artifact_secret_refs WHERE secret_handle = ? AND gateway_id = ?`)
	if err := tdb.db.QueryRow(q, g.secretHandle, g.gateway).Scan(&gatewayScopedRefs); err != nil {
		t.Fatalf("count gateway-scoped artifact_secret_refs failed: %v", err)
	}
	if gatewayScopedRefs != 0 {
		t.Fatalf("gateway-scoped artifact_secret_refs not removed after GatewayRepo.Delete: %d remain", gatewayScopedRefs)
	}

	var artifactLevelRefs int
	q = tdb.db.Rebind(`SELECT COUNT(*) FROM artifact_secret_refs WHERE secret_handle = ? AND gateway_id = ?`)
	if err := tdb.db.QueryRow(q, g.secretHandle, "").Scan(&artifactLevelRefs); err != nil {
		t.Fatalf("count artifact-level artifact_secret_refs failed: %v", err)
	}
	if artifactLevelRefs != 1 {
		t.Fatalf("artifact-level artifact_secret_refs unexpectedly removed: want 1, got %d", artifactLevelRefs)
	}

	active, err := deploymentRepo.HasActiveDeployment(g.depArtifact, g.org)
	if err != nil {
		t.Fatalf("HasActiveDeployment failed: %v", err)
	}
	if active {
		t.Fatalf("HasActiveDeployment still reports an active deployment after gateway delete; artifact delete would be blocked with 409 ARTIFACT_DEPLOYED")
	}
}

// TestCascade_DeleteApplicationRemovesMappings verifies application deletion
// still cascade-removes its key and artifact mappings (these edges are
// unchanged, but the app's organization edge changed, so it is worth pinning).
func TestCascade_DeleteApplicationRemovesMappings(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)

	tdb.exec(t, `DELETE FROM applications WHERE uuid = ? AND organization_uuid = ?`, g.app, g.org)
	if got := tdb.count(t, "application_api_key_mappings", "api_key_id", g.apiKey); got != 0 {
		t.Fatalf("application_api_key_mappings not removed after application delete: %d remain", got)
	}
	if got := tdb.count(t, "application_artifact_mappings", "application_uuid", g.app); got != 0 {
		t.Fatalf("application_artifact_mappings not removed after application delete: %d remain", got)
	}
}

// TestCascade_DeleteSubscriptionPlanRemovesConditions verifies that deleting a
// subscription plan cascade-removes its subscription_plan_conditions rows. On SQL
// Server the condition's organization edge is NO ACTION (to avoid the
// multiple-cascade-paths restriction), so cleanup must flow through the
// subscription_plan_uuid -> subscription_plans CASCADE edge. The subscription is
// removed first because subscriptions.subscription_plan_uuid blocks plan deletion.
func TestCascade_DeleteSubscriptionPlanRemovesConditions(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)

	if got := tdb.count(t, "subscription_plan_conditions", "uuid", g.planCondition); got != 1 {
		t.Fatalf("precondition: want 1 subscription_plan_condition, got %d", got)
	}
	tdb.exec(t, `DELETE FROM subscriptions WHERE uuid = ?`, g.sub)
	tdb.exec(t, `DELETE FROM subscription_plans WHERE uuid = ? AND organization_uuid = ?`, g.plan, g.org)

	if got := tdb.count(t, "subscription_plan_conditions", "uuid", g.planCondition); got != 0 {
		t.Fatalf("subscription_plan_condition not removed after plan delete: %d remain", got)
	}
}

// TestCascade_APIPublicationFixtures verifies the API Publication feature's
// fixture data: one active api_portals row and one api_documents row both
// insert cleanly against the real schema.
func TestCascade_APIPublicationFixtures(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)

	if got := tdb.count(t, "api_portals", "uuid", g.apiPortal); got != 1 {
		t.Fatalf("want 1 api_portals row, got %d", got)
	}
	var status string
	q := tdb.db.Rebind(`SELECT status FROM api_portals WHERE uuid = ?`)
	if err := tdb.db.QueryRow(q, g.apiPortal).Scan(&status); err != nil {
		t.Fatalf("querying api_portals.status: %v", err)
	}
	if status != "active" {
		t.Fatalf("want status 'active', got %q", status)
	}
	if got := tdb.count(t, "api_documents", "uuid", g.apiDoc); got != 1 {
		t.Fatalf("want 1 api_documents row, got %d", got)
	}
}

// seedPublications gives the seeded API a live listing plus a newer draft on
// the seeded portal, so both rows of api_publications exist.
func seedPublications(t *testing.T, tdb *schemaDB, g graph) {
	t.Helper()
	repo := NewPublicationRepo(tdb.db)
	draft := func(version string) *model.Publication {
		return &model.Publication{
			OrganizationUUID: g.org,
			ArtifactUUID:     g.apiArtifact,
			APIPortalUUID:    g.apiPortal,
			DisplayName:      "Listing",
			Version:          version,
			AgentVisibility:  "VISIBLE",
		}
	}
	plans := []model.PublicationSelection{{UUID: g.plan, Handle: "plan", DisplayName: "Plan"}}
	docs := []model.PublicationSelection{{UUID: g.apiDoc, Handle: "doc", DisplayName: "Doc"}}
	first, err := repo.SaveDraftDetails(draft("1.0.0"), plans, docs, "actor")
	if err != nil {
		t.Fatalf("saving first draft: %v", err)
	}
	content := &model.PublicationContent{
		OrganizationUUID: g.org,
		PublicationUUID:  first.UUID,
		Type:             model.PublicationContentTypeDefinition,
		FileName:         "openapi.json",
		ContentType:      "application/json",
		Content:          []byte(`{"openapi":"3.0.0"}`),
	}
	if err := repo.SaveContent(content, "actor"); err != nil {
		t.Fatalf("saving definition content: %v", err)
	}
	saved, _, _, err := repo.GetDraft(g.apiArtifact, g.apiPortal, g.org)
	if err != nil || saved == nil {
		t.Fatalf("reading saved draft: %v", err)
	}
	if _, _, err := repo.PromoteDraftToPublication(g.apiArtifact, g.apiPortal, g.org, "actor", saved.UpdatedAt, time.Now().UTC(), plans, docs); err != nil {
		t.Fatalf("promoting draft: %v", err)
	}
	if _, err := repo.SaveDraftDetails(draft("1.0.1"), plans, docs, "actor"); err != nil {
		t.Fatalf("saving second draft: %v", err)
	}
	if got := tdb.count(t, "api_publications", "artifact_uuid", g.apiArtifact); got != 2 {
		t.Fatalf("precondition: want a live row and a draft row, got %d", got)
	}
}

// TestCascade_DeleteRemovesPublications verifies deleting an API or an API
// Portal that still has a live listing and a draft succeeds and removes both
// rows. SQL Server's FKs from api_publications are NO ACTION, so the delete
// paths must remove those rows explicitly.
func TestCascade_DeleteRemovesPublications(t *testing.T) {
	cases := []struct {
		name        string
		parentTable string
		parentCol   string
		fkCol       string
		parentID    func(graph) string
		del         func(*schemaDB, graph) error
	}{
		{"api", "artifacts", "uuid", "artifact_uuid",
			func(g graph) string { return g.apiArtifact },
			func(tdb *schemaDB, g graph) error { return NewAPIRepo(tdb.db).DeleteAPI(g.apiArtifact, g.org) }},
		{"portal", "api_portals", "uuid", "api_portal_uuid",
			func(g graph) string { return g.apiPortal },
			func(tdb *schemaDB, g graph) error { return NewAPIPortalRepo(tdb.db).Delete(g.apiPortal, g.org) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tdb := openSchemaDB(t)
			g := seedOrgGraph(t, tdb)
			seedPublications(t, tdb, g)

			if err := tc.del(tdb, g); err != nil {
				t.Fatalf("delete with publications: %v", err)
			}
			if got := tdb.count(t, "api_publications", tc.fkCol, tc.parentID(g)); got != 0 {
				t.Errorf("publications remain: %d", got)
			}
			if got := tdb.count(t, tc.parentTable, tc.parentCol, tc.parentID(g)); got != 0 {
				t.Errorf("%s row remains: %d", tc.parentTable, got)
			}
		})
	}
}

func id() string { return uuid.NewString() }
