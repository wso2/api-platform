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

package backend

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/eventhub"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/transform"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/upstreamguard"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// recorder captures the order in which the router's clusters and the policy engine's records
// change, which is what keeps a request from being routed to a cluster Envoy lacks.
type recorder struct {
	mu        sync.Mutex
	ops       []string
	resources map[string]*storage.LazyResource
	store     *storage.BackendStore

	// failPushes makes the next N record pushes fail after the record was stored, as the
	// lazy-resource manager does when its snapshot update fails.
	failPushes int
	// failSnapshots makes the next N cluster snapshot updates fail.
	failSnapshots int
	// clusters lists the Backends a snapshot holds, as the xDS translator would read them;
	// nil reads the store.
	clusters func() []*models.StoredBackend
	// unbuilt names Backends whose clusters the translation fails to build and skips.
	unbuilt map[string]bool
	// built and applied stand in for the translator's report of the clusters it built and for
	// the snapshot manager's after-apply hook, which run inside a successful UpdateSnapshot.
	built   func(clusterNames []string)
	applied func()

	// snapshot is, by cluster name, what the last applied snapshot holds (empty before the first).
	// held lists every record the policy engine may hold: after a successful push, exactly the
	// staged records; after a failed one, also those it held before, which the push may not have
	// replaced. violations lists every moment a held record named a cluster that snapshot lacked,
	// or one built from a revision with another base path: the moments a request could have
	// paired one revision's base path with another's endpoints, or reached no cluster.
	snapshot   map[string]*models.StoredBackend
	held       []heldRecord
	violations []string
}

// heldRecord is a record as a push sent it to the policy engine.
type heldRecord struct{ id, cluster, basePath string }

func recordOf(resource *storage.LazyResource) heldRecord {
	cluster, _ := resource.Resource["clusterName"].(string)
	basePath, _ := resource.Resource["basePath"].(string)
	return heldRecord{id: resource.ID, cluster: cluster, basePath: basePath}
}

// checkPaired records a violation if the record does not name a cluster of the last applied
// snapshot built from a revision with the record's base path. The caller holds r.mu.
func (r *recorder) checkPaired(when string, record heldRecord) {
	cluster, basePath := record.cluster, record.basePath
	backend, ok := r.snapshot[cluster]
	switch {
	case !ok:
		r.violations = append(r.violations, fmt.Sprintf("%s: record %s names %s, which the snapshot lacks", when, record.id, cluster))
	case backend.BasePath() != basePath:
		r.violations = append(r.violations, fmt.Sprintf("%s: record %s has base path %q, its cluster %s was built with %q",
			when, record.id, basePath, cluster, backend.BasePath()))
	}
}

// The syncer's cluster view hears which clusters the translation built.
var _ transform.BuiltClusterRecorder = ClusterView{}

// wire connects the recorder to a syncer the way the controller connects the xDS translator and
// the snapshot manager.
func (r *recorder) wire(syncer *Syncer) {
	r.clusters = syncer.ClusterView().ListBackends
	r.built = syncer.ClusterView().ClustersBuilt
	r.applied = func() { syncer.markInstalled() }
}

func newRecorder(store *storage.BackendStore) *recorder {
	return &recorder{resources: map[string]*storage.LazyResource{}, store: store}
}

func (r *recorder) GetResourcesByType(resourceType string) map[string]*storage.LazyResource {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]*storage.LazyResource{}
	for id, res := range r.resources {
		if res.ResourceType == resourceType {
			out[id] = res
		}
	}
	return out
}

func (r *recorder) StoreResource(resource *storage.LazyResource, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPaired("record push", recordOf(resource))
	r.resources[resource.ID] = resource
	return r.push("record+" + resource.ID)
}

func (r *recorder) RemoveResourceByIDAndType(id, _, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.resources, id)
	return r.push("record-" + id)
}

func (r *recorder) RefreshSnapshot() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.push("refresh")
}

// push records a push to the policy engine, or fails it. Either way the store has changed. A
// successful push leaves the policy engine holding exactly the staged records; after a failed
// one it may hold those it held before or the staged ones.
func (r *recorder) push(op string) error {
	staged := make([]heldRecord, 0, len(r.resources))
	for _, resource := range r.resources {
		staged = append(staged, recordOf(resource))
	}
	if r.failPushes > 0 {
		r.failPushes--
		r.ops = append(r.ops, "failed:"+op)
		r.held = append(r.held, staged...)
		return errors.New("snapshot update failed")
	}
	r.ops = append(r.ops, op)
	r.held = staged
	return nil
}

func (r *recorder) UpdateSnapshot(context.Context, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failSnapshots > 0 {
		r.failSnapshots--
		r.ops = append(r.ops, "failed:snapshot")
		return errors.New("cds update failed")
	}
	list := r.store.ListBackends
	if r.clusters != nil {
		list = r.clusters
	}
	names := ""
	built := []string{}
	snapshot := map[string]*models.StoredBackend{}
	for _, e := range list() {
		if r.unbuilt[e.GetHandle()] {
			continue
		}
		names += e.GetHandle() + ","
		built = append(built, e.ClusterName())
		snapshot[e.ClusterName()] = e
	}
	if r.built != nil {
		r.built(built)
	}
	r.ops = append(r.ops, "snapshot["+names+"]")
	r.snapshot = snapshot
	for _, record := range r.held {
		r.checkPaired("snapshot", record)
	}
	if r.applied != nil {
		r.applied()
	}
	return nil
}

func (r *recorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	ops := r.ops
	r.ops = nil
	return ops
}

type events struct {
	mu   sync.Mutex
	sent []eventhub.Event
}

func (e *events) PublishEvent(_ string, event eventhub.Event) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sent = append(e.sent, event)
	return nil
}

type fixture struct {
	svc *Service
	db  storage.BackendStorage
	// configs is the same database, as the store of the APIs the gateway deploys.
	configs  storage.Storage
	store    *storage.BackendStore
	rec      *recorder
	events   *events
	deployed []*models.StoredConfig
	// readDeployed, when set, is how the delete guard reads the deployed APIs instead of deployed.
	readDeployed DeployedRestAPIs
}

// dynamicEndpointDefinitions holds dynamic-endpoint, which names a fixed target only, and a custom
// policy (dynamic-backend-router) that also chooses the Backend per request by expression.
func dynamicEndpointDefinitions() map[string]models.PolicyDefinition {
	fixed := map[string]interface{}{"type": "object", "properties": map[string]interface{}{
		"targetUpstream": map[string]interface{}{"type": "string", config.BackendRoutingAnnotation: config.BackendRoutingName},
	}}
	custom := map[string]interface{}{"type": "object", "properties": map[string]interface{}{
		"targetUpstream":    map[string]interface{}{"type": "string", config.BackendRoutingAnnotation: config.BackendRoutingName},
		"backendExpression": map[string]interface{}{"type": "string", config.BackendRoutingAnnotation: config.BackendRoutingExpression},
	}}
	return map[string]models.PolicyDefinition{
		"dynamic-endpoint|v1.1.0":       {Name: "dynamic-endpoint", Version: "v1.1.0", Parameters: &fixed},
		"dynamic-backend-router|v1.0.0": {Name: "dynamic-backend-router", Version: "v1.0.0", Parameters: &custom},
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	db, err := storage.NewStorage(storage.BackendConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "gw.db"), GatewayID: "gw"}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	es, ok := storage.AsBackendStorage(db)
	require.True(t, ok)

	f := &fixture{db: es, configs: db, store: storage.NewBackendStore(), events: &events{}}
	f.rec = newRecorder(f.store)
	syncer := NewSyncer(es, f.store, f.rec, NewPublisher(f.store, f.rec), logger)
	f.rec.wire(syncer)
	t.Cleanup(func() {
		assert.Empty(t, f.rec.violations, "a published record was not paired with its own revision's cluster")
	})
	f.svc = NewService(ServiceConfig{
		DB:                es,
		PolicyDefinitions: dynamicEndpointDefinitions(),
		DeployedRestAPIs: func() ([]*models.StoredConfig, error) {
			if f.readDeployed != nil {
				return f.readDeployed()
			}
			return f.deployed, nil
		},
		Syncer:    syncer,
		Events:    f.events,
		GatewayID: "gw",
		Logger:    logger,
	})
	return f
}

const tenantA = `apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: tenant-a
  labels:
    team: orders
spec:
  basePath: /v1
  endpoints:
    - url: http://orders-tenant-a:9080
`

func yamlReq(body string) Request {
	return Request{Body: []byte(body), ContentType: "application/yaml", CorrelationID: "corr-1"}
}

func TestService_CreatePublishesClusterThenRecordAndTellsReplicas(t *testing.T) {
	f := newFixture(t)

	stored, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	assert.Equal(t, "tenant-a", stored.GetHandle())
	assert.Equal(t, models.OriginGatewayAPI, stored.Origin)

	assert.Equal(t, []string{"snapshot[tenant-a,]", "record+tenant-a"}, f.rec.take(),
		"the cluster reaches the router before the policy engine can pick it")

	record := f.rec.resources["tenant-a"].Resource
	assert.Equal(t, stored.ClusterName(), record["clusterName"])
	assert.True(t, strings.HasPrefix(stored.ClusterName(), "backend_tenant-a_"), stored.ClusterName())
	assert.Equal(t, "/v1", record["basePath"])
	assert.Equal(t, map[string]interface{}{"team": "orders"}, record["labels"])

	require.Len(t, f.events.sent, 1)
	assert.Equal(t, eventhub.EventTypeBackend, f.events.sent[0].EventType)
	assert.Equal(t, "CREATE", f.events.sent[0].Action)
	assert.Equal(t, stored.UUID, f.events.sent[0].EntityID)
}

// The Backend records travel in one policy-xDS response, so a write that would take them over the
// catalog budget is refused before anything is stored; a write that does not grow them is allowed
// even over it, so a catalog that is too big can still shrink.
func TestService_CatalogSizeIsBounded(t *testing.T) {
	f := newFixture(t)
	assert.Equal(t, 8<<20, f.svc.maxCatalogBytes, "half of the 16 MiB policy-xDS response")

	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	all, err := f.db.GetAllBackends()
	require.NoError(t, err)
	oneBackend, err := catalogBytes(all, nil)
	require.NoError(t, err)
	f.svc.maxCatalogBytes = oneBackend + 10
	f.rec.take()

	_, err = f.svc.Create(yamlReq(tenantB))
	var invalid *ValidationError
	require.ErrorAs(t, err, &invalid)
	require.ErrorIs(t, err, ErrValidation)
	require.Len(t, invalid.Errors, 1)
	assert.Equal(t, "spec", invalid.Errors[0].Field)
	assert.Contains(t, invalid.Errors[0].Message, fmt.Sprintf("more than the %d allowed", oneBackend+10))
	_, err = f.svc.Get("tenant-b")
	assert.ErrorIs(t, err, ErrNotFound, "a refused create stores nothing")
	assert.Empty(t, f.rec.take(), "and publishes nothing")

	longer := strings.Replace(tenantA, "basePath: /v1", "basePath: /v1/"+strings.Repeat("a", 64), 1)
	_, err = f.svc.Update("tenant-a", yamlReq(longer))
	require.ErrorAs(t, err, &invalid)
	kept, err := f.svc.Get("tenant-a")
	require.NoError(t, err)
	assert.Equal(t, "/v1", *kept.Configuration.Spec.BasePath, "a refused update keeps the stored Backend")

	// Over the budget already: a write that shrinks the records is allowed, one that grows them
	// is not.
	f.svc.maxCatalogBytes = 10
	unlabelled := strings.Replace(tenantA, "  labels:\n    team: orders\n", "", 1)
	require.NotEqual(t, tenantA, unlabelled)
	_, err = f.svc.Update("tenant-a", yamlReq(unlabelled))
	require.NoError(t, err)
	_, err = f.svc.Update("tenant-a", yamlReq(tenantA))
	require.ErrorAs(t, err, &invalid)
}

// The size check counts the access control's hostname rule each templated Backend's record carries,
// so it measures what the policy engine receives; a plain Backend's record carries no rule.
// A restart with a longer hostname rule grows every templated record without a write, so startup
// measures the stored records with the rule it will publish.
func TestSyncer_CatalogSizeAtStartupCountsTheHostRule(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(`apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: env-router
spec:
  endpoints:
    - url: http://env-{env}.example.com
`))
	require.NoError(t, err)
	all, err := f.db.GetAllBackends()
	require.NoError(t, err)

	before, budget, err := f.svc.syncer.CatalogSize()
	require.NoError(t, err)
	assert.Equal(t, maxBackendCatalogBytes, budget)
	without, err := catalogBytes(all, nil)
	require.NoError(t, err)
	assert.Equal(t, without, before)

	hostnames := make([]string, 64)
	for i := range hostnames {
		hostnames[i] = fmt.Sprintf(`tenant-%02d\.%s\.internal`, i, strings.Repeat("x", 200))
	}
	f.svc.syncer.publisher.SetHostRule("deny", hostnames)
	after, _, err := f.svc.syncer.CatalogSize()
	require.NoError(t, err)
	with, err := catalogBytes(all, f.svc.hostRule())
	require.NoError(t, err)
	assert.Equal(t, with, after)
	assert.Greater(t, after-before, 64*200, "the size includes the rule on the templated record")
}

func TestService_CatalogSizeCountsTheHostRule(t *testing.T) {
	f := newFixture(t)
	envRouter := `apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: env-router
spec:
  endpoints:
    - url: http://env-{env}.example.com
`
	_, err := f.svc.Create(yamlReq(envRouter))
	require.NoError(t, err)
	all, err := f.db.GetAllBackends()
	require.NoError(t, err)

	hostnames := make([]string, 64)
	for i := range hostnames {
		hostnames[i] = fmt.Sprintf(`tenant-%02d\.%s\.internal`, i, strings.Repeat("x", 200))
	}
	f.svc.syncer.publisher.SetHostRule("deny", hostnames)
	without, err := catalogBytes(all, nil)
	require.NoError(t, err)
	with, err := catalogBytes(all, f.svc.hostRule())
	require.NoError(t, err)
	assert.Greater(t, with-without, 64*200, "the templated record is measured with the rule")

	// A budget the records fit without the rule but not with it refuses the create.
	_, err = f.svc.Delete("env-router", "corr-del")
	require.NoError(t, err)
	f.svc.maxCatalogBytes = (without + with) / 2
	_, err = f.svc.Create(yamlReq(envRouter))
	var invalid *ValidationError
	require.ErrorAs(t, err, &invalid)
	assert.Contains(t, invalid.Errors[0].Message, fmt.Sprintf("take %d bytes", with))

	f.svc.syncer.publisher.SetHostRule("deny", nil)
	_, err = f.svc.Create(yamlReq(envRouter))
	require.NoError(t, err, "with no rule the same records fit")

	f.svc.maxCatalogBytes = maxBackendCatalogBytes
	f.svc.syncer.publisher.SetHostRule("deny", hostnames)
	_, err = f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	tenant, err := f.svc.Get("tenant-a")
	require.NoError(t, err)
	plain := []*models.StoredBackend{tenant}
	plainWithout, err := catalogBytes(plain, nil)
	require.NoError(t, err)
	plainWith, err := catalogBytes(plain, f.svc.hostRule())
	require.NoError(t, err)
	assert.Equal(t, plainWithout, plainWith, "a plain Backend's record carries no rule")
}

func TestService_DuplicateNameConflicts(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	_, err = f.svc.Create(yamlReq(tenantA))
	assert.True(t, storage.IsConflictError(err), "got %v", err)
}

func TestService_InvalidConfigurationIsAValidationError(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(`apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: Tenant_A
spec:
  endpoints: []
`))
	var invalid *ValidationError
	require.True(t, errors.As(err, &invalid), "got %v", err)
	assert.True(t, errors.Is(err, ErrValidation))
	assert.Empty(t, f.rec.take(), "nothing is published for an invalid Backend")
}

func TestService_UpdateCannotRenameAndRepublishesTheRecord(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	f.rec.take()

	_, err = f.svc.Update("tenant-b", yamlReq(tenantA))
	assert.True(t, errors.Is(err, ErrNotFound))

	renamed := `apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: tenant-z
spec:
  endpoints:
    - url: http://x:1
`
	_, err = f.svc.Update("tenant-a", yamlReq(renamed))
	var invalid *ValidationError
	require.True(t, errors.As(err, &invalid))

	moved := `apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: tenant-a
spec:
  basePath: /v2
  endpoints:
    - url: http://orders-tenant-a-v2:9080
`
	updated, err := f.svc.Update("tenant-a", yamlReq(moved))
	require.NoError(t, err)
	assert.Equal(t, "/v2", updated.BasePath())
	assert.Equal(t, "/v2", f.rec.resources["tenant-a"].Resource["basePath"])
	assert.Equal(t, map[string]interface{}{}, f.rec.resources["tenant-a"].Resource["labels"])
}

func restAPIWithPolicies(handle string, apiPolicies []api.Policy, opPolicies []api.Policy) *models.StoredConfig {
	spec := api.APIConfigData{Operations: []api.Operation{{}}}
	if apiPolicies != nil {
		spec.Policies = &apiPolicies
	}
	if opPolicies != nil {
		spec.Operations[0].Policies = &opPolicies
	}
	return &models.StoredConfig{
		UUID: handle, Handle: handle, Kind: models.KindRestApi, DesiredState: models.StateDeployed,
		Configuration: api.RestAPI{Spec: spec},
	}
}

func TestService_DeleteIsRefusedWhileADeployedAPINamesTheBackendAsItsFixedTarget(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	fixed := map[string]interface{}{"targetUpstream": "tenant-a"}
	header := map[string]interface{}{"backendExpression": "request.Headers['x-backend'][0]"}
	f.deployed = []*models.StoredConfig{
		restAPIWithPolicies("orders-v1.0", nil, []api.Policy{{Name: "dynamic-endpoint", Version: "v1", Params: &fixed}}),
		restAPIWithPolicies("catalog-v1.0", []api.Policy{{Name: "dynamic-backend-router", Version: "v1", Params: &header}}, nil),
	}

	_, err = f.svc.Delete("tenant-a", "corr-2")
	var inUse *InUseError
	require.True(t, errors.As(err, &inUse), "got %v", err)
	require.Len(t, inUse.References, 1, "expression-mode use cannot be guarded and does not block")
	assert.Equal(t, Reference{Kind: models.KindRestApi, APIHandle: "orders-v1.0", FieldPath: "spec.operations[0].policies[0].params.targetUpstream"}, inUse.References[0])
	assert.Contains(t, inUse.Error(), "orders-v1.0")

	_, ok := f.store.Get("tenant-a")
	assert.True(t, ok, "a refused delete changes nothing")
}

// An API whose own upstream refers to the Backend holds it as firmly as a policy's fixed target.
func TestService_DeleteIsRefusedWhileADeployedAPIsUpstreamIsTheBackend(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	mainRef := restAPIWithPolicies("orders-v1.0", nil, nil)
	cfg := mainRef.Configuration.(api.RestAPI)
	cfg.Spec.Upstream.Main = api.Upstream{Ref: api.Ptr("tenant-a")}
	mainRef.Configuration = cfg
	sandboxRef := restAPIWithPolicies("catalog-v1.0", nil, nil)
	cfg = sandboxRef.Configuration.(api.RestAPI)
	cfg.Spec.Upstream.Main = api.Upstream{Url: api.Ptr("http://catalog:8080")}
	cfg.Spec.Upstream.Sandbox = &api.Upstream{Ref: api.Ptr("tenant-a")}
	sandboxRef.Configuration = cfg
	shadowed := restAPIWithPolicies("billing-v1.0", nil, nil)
	cfg = shadowed.Configuration.(api.RestAPI)
	cfg.Spec.Upstream.Main = api.Upstream{Ref: api.Ptr("tenant-a")}
	cfg.Spec.UpstreamDefinitions = &[]api.UpstreamDefinition{{Name: "tenant-a"}}
	shadowed.Configuration = cfg
	f.deployed = []*models.StoredConfig{mainRef, sandboxRef, shadowed}

	_, err = f.svc.Delete("tenant-a", "corr-5")
	var inUse *InUseError
	require.True(t, errors.As(err, &inUse), "got %v", err)
	assert.ElementsMatch(t, []Reference{
		{Kind: models.KindRestApi, APIHandle: "orders-v1.0", FieldPath: "spec.upstream.main.ref"},
		{Kind: models.KindRestApi, APIHandle: "catalog-v1.0", FieldPath: "spec.upstream.sandbox.ref"},
	}, inUse.References, "billing-v1.0 routes to its own upstream definition of that name")
}

// An MCP proxy and an LLM proxy are deployed as REST APIs and route to a Backend the same way, so
// they hold it as firmly as a RestApi does. Their references name the kind; the REST API's field
// paths are not theirs, so none is given.
func TestService_DeleteIsRefusedWhileAnAPIDeployedAsARestAPINamesTheBackend(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	fixed := map[string]interface{}{"targetUpstream": "tenant-a"}
	mcp := restAPIWithPolicies("weather-mcp", []api.Policy{{Name: "dynamic-endpoint", Version: "v1", Params: &fixed}}, nil)
	mcp.Kind = models.KindMcp
	llm := restAPIWithPolicies("assistant-proxy", nil, nil)
	llm.Kind = models.KindLlmProxy
	cfg := llm.Configuration.(api.RestAPI)
	cfg.Spec.Upstream.Main = api.Upstream{Ref: api.Ptr("tenant-a")}
	llm.Configuration = cfg
	f.deployed = []*models.StoredConfig{mcp, llm}

	_, err = f.svc.Delete("tenant-a", "corr-6")
	var inUse *InUseError
	require.True(t, errors.As(err, &inUse), "got %v", err)
	assert.ElementsMatch(t, []Reference{
		{Kind: models.KindMcp, APIHandle: "weather-mcp"},
		{Kind: models.KindLlmProxy, APIHandle: "assistant-proxy"},
	}, inUse.References)
	assert.Contains(t, inUse.Error(), "weather-mcp (Mcp)")
	assert.Contains(t, inUse.Error(), "assistant-proxy (LlmProxy)")
}

// agentWithPolicies is a deployed Agent with the given upstream definitions, whose API-level,
// first-operation and public-card policies are the given ones.
func agentWithPolicies(handle string, definitions []string, apiPolicies, opPolicies, cardPolicies []api.Policy) *models.StoredConfig {
	spec := api.AgentConfigData{}
	if definitions != nil {
		defs := make([]api.UpstreamDefinition, 0, len(definitions))
		for _, d := range definitions {
			defs = append(defs, api.UpstreamDefinition{Name: d})
		}
		spec.UpstreamDefinitions = &defs
	}
	if apiPolicies != nil {
		spec.A2a.OperationConfigs.Policies = &apiPolicies
	}
	if opPolicies != nil {
		spec.A2a.OperationConfigs.Operations = &[]api.A2AOperationConfig{{Name: "message/send", Policies: &opPolicies}}
	}
	if cardPolicies != nil {
		spec.A2a.AgentCard = &api.A2AAgentCard{Public: &api.A2APublicAgentCard{Policies: &cardPolicies}}
	}
	return &models.StoredConfig{
		UUID: handle, Handle: handle, Kind: models.KindAgent, DesiredState: models.StateDeployed,
		Configuration: api.AgentConfiguration{Spec: spec},
	}
}

// An Agent with upstream definitions routes by cluster header, so a policy that names a Backend
// as its fixed target routes there and holds it, wherever the Agent declares the policy. An Agent
// without upstream definitions never routes by that header, and one with a definition of the
// Backend's name routes to the definition: neither holds the Backend.
func TestService_DeleteIsRefusedWhileAnAgentsPolicyNamesTheBackend(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	fixed := []api.Policy{{Name: "dynamic-endpoint", Version: "v1", Params: &map[string]interface{}{"targetUpstream": "tenant-a"}}}
	f.deployed = []*models.StoredConfig{
		agentWithPolicies("planner-agent", []string{"primary"}, fixed, fixed, fixed),
		agentWithPolicies("direct-agent", nil, fixed, nil, nil),
		agentWithPolicies("shadowing-agent", []string{"primary", "tenant-a"}, fixed, nil, nil),
	}

	_, err = f.svc.Delete("tenant-a", "corr-8")
	var inUse *InUseError
	require.True(t, errors.As(err, &inUse), "got %v", err)
	assert.ElementsMatch(t, []Reference{
		{Kind: models.KindAgent, APIHandle: "planner-agent", FieldPath: "spec.a2a.operationConfigs.policies[0].params.targetUpstream"},
		{Kind: models.KindAgent, APIHandle: "planner-agent", FieldPath: "spec.a2a.operationConfigs.operations[0].policies[0].params.targetUpstream"},
		{Kind: models.KindAgent, APIHandle: "planner-agent", FieldPath: "spec.a2a.agentCard.public.policies[0].params.targetUpstream"},
	}, inUse.References)
	assert.Contains(t, inUse.Error(), "planner-agent (Agent)")

	f.deployed = f.deployed[1:]
	_, err = f.svc.Delete("tenant-a", "corr-9")
	require.NoError(t, err, "neither remaining Agent can route to the Backend")
}

// An LLM proxy is stored in its own form: its global policies become the REST API's policies only
// when it is converted. The guard reads it through the conversion startup applies, so a proxy whose
// global dynamic-endpoint policy names the Backend as its fixed target holds it.
func TestService_DeleteIsRefusedWhileAnLLMProxysGlobalPolicyNamesTheBackend(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	f.readDeployed = DeployedRestAPIsFrom(f.configs, nil, nil, saveAssistantProxy(t, f, "tenant-a"))

	_, err = f.svc.Delete("tenant-a", "corr-7")
	var inUse *InUseError
	require.True(t, errors.As(err, &inUse), "got %v", err)
	assert.Equal(t, []Reference{{Kind: models.KindLlmProxy, APIHandle: "assistant-proxy"}}, inUse.References,
		"the provider names no Backend")

	_, ok := f.store.Get("tenant-a")
	assert.True(t, ok, "a refused delete changes nothing")
}

// saveAssistantProxy stores an LLM proxy whose global dynamic-endpoint policy has the given fixed
// target, with the provider and template it is converted with, as deployment stores them. It
// returns the conversion startup applies, for the guard to read the proxy through.
func saveAssistantProxy(t *testing.T, f *fixture, targetUpstream string) HydrateRestAPI {
	t.Helper()
	require.NoError(t, f.configs.SaveLLMProviderTemplate(&models.StoredLLMProviderTemplate{
		UUID:          "0000-template-1-0000-000000000000",
		Configuration: api.LLMProviderTemplate{Metadata: api.Metadata{Name: "openai"}},
	}))
	providerURL := "https://api.openai.com"
	require.NoError(t, f.configs.SaveConfig(&models.StoredConfig{
		UUID: "0000-provider-1-0000-000000000000", Kind: models.KindLlmProvider, Handle: "openai-provider",
		DisplayName: "OpenAI", Version: "v1.0", DesiredState: models.StateDeployed, Origin: models.OriginGatewayAPI,
		SourceConfiguration: api.LLMProviderConfiguration{
			Metadata: api.Metadata{Name: "openai-provider"},
			Spec: api.LLMProviderConfigData{
				DisplayName: "OpenAI", Version: "v1.0", Template: "openai",
				Upstream:      api.LLMProviderConfigData_Upstream{Url: &providerURL},
				AccessControl: &api.LLMAccessControl{Mode: api.AllowAll},
			},
		},
	}))
	fixed := map[string]interface{}{"targetUpstream": targetUpstream}
	require.NoError(t, f.configs.SaveConfig(&models.StoredConfig{
		UUID: "0000-proxy-1-0000-000000000000", Kind: models.KindLlmProxy, Handle: "assistant-proxy",
		DisplayName: "Assistant", Version: "v1.0", DesiredState: models.StateDeployed, Origin: models.OriginGatewayAPI,
		SourceConfiguration: api.LLMProxyConfiguration{
			Metadata: api.Metadata{Name: "assistant-proxy"},
			Spec: api.LLMProxyConfigData{
				DisplayName: "Assistant", Version: "v1.0",
				Provider:       &api.LLMProxyProvider{Id: "openai-provider"},
				GlobalPolicies: &[]api.Policy{{Name: "dynamic-endpoint", Version: "v1", Params: &fixed}},
			},
		},
	}))

	// The policies the gateway image loads: the proxy's conversion adds set-headers of its own.
	definitions := dynamicEndpointDefinitions()
	definitions["set-headers|v1.0.0"] = models.PolicyDefinition{Name: "set-headers", Version: "v1.0.0"}
	return func(c *models.StoredConfig) error {
		return utils.HydrateLLMConfig(c, storage.NewConfigStore(), f.configs, &config.RouterConfig{}, definitions)
	}
}

// secretsOf resolves secrets by handle, as the gateway's secret store does.
type secretsOf map[string]string

func (s secretsOf) Resolve(handle string) (string, error) {
	if value, ok := s[handle]; ok {
		return value, nil
	}
	return "", fmt.Errorf("no secret named %s", handle)
}

// saveRestAPI stores a deployed RestApi as deployment stores it: as written, its templates unrendered.
func saveRestAPI(t *testing.T, f *fixture, uuid, handle string, edit func(*api.APIConfigData)) {
	t.Helper()
	spec := api.APIConfigData{DisplayName: handle, Version: "v1.0", Context: "/" + handle,
		Operations: []api.Operation{{Method: api.Ptr(api.OperationMethodGET), Path: api.Ptr("/items")}}}
	spec.Upstream.Main = api.Upstream{Url: api.Ptr("http://orders:8080")}
	edit(&spec)
	restAPI := api.RestAPI{ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1, Kind: api.RestAPIKindRestApi,
		Metadata: api.Metadata{Name: handle}, Spec: spec}
	require.NoError(t, f.configs.SaveConfig(&models.StoredConfig{
		UUID: uuid, Kind: models.KindRestApi, Handle: handle, DisplayName: handle, Version: "v1.0",
		DesiredState: models.StateDeployed, Origin: models.OriginGatewayAPI,
		SourceConfiguration: restAPI, Configuration: restAPI,
	}))
}

// The database keeps an API as written, its templates unrendered, and the gateway routes by what
// they render to. An API whose upstream or fixed target renders to the Backend's name holds it, as
// a literal reference does, whatever kind it is; one that renders to another name doesn't.
func TestService_DeleteIsRefusedWhileATemplatedReferenceRendersToTheBackend(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	_, err = f.svc.Create(yamlReq(strings.Replace(tenantA, "name: tenant-a", "name: tenant-c", 1)))
	require.NoError(t, err)

	saveRestAPI(t, f, "0000-orders-1-0000-000000000000", "orders-api", func(spec *api.APIConfigData) {
		spec.Upstream.Main = api.Upstream{Ref: api.Ptr(`{{ secret "orders-backend" }}`)}
	})
	fixed := map[string]interface{}{"targetUpstream": `{{ secret "orders-backend" }}`}
	saveRestAPI(t, f, "0000-catalog-1-0000-000000000000", "catalog-api", func(spec *api.APIConfigData) {
		spec.Operations[0].Policies = &[]api.Policy{{Name: "dynamic-endpoint", Version: "v1", Params: &fixed}}
	})
	saveRestAPI(t, f, "0000-billing-1-0000-000000000000", "billing-api", func(spec *api.APIConfigData) {
		spec.Upstream.Main = api.Upstream{Ref: api.Ptr(`{{ secret "billing-backend" }}`)}
	})
	hydrate := saveAssistantProxy(t, f, `{{ secret "orders-backend" }}`)
	f.readDeployed = DeployedRestAPIsFrom(f.configs, nil,
		secretsOf{"orders-backend": "tenant-a", "billing-backend": "tenant-b"}, hydrate)

	_, err = f.svc.Delete("tenant-a", "corr-8")
	var inUse *InUseError
	require.True(t, errors.As(err, &inUse), "got %v", err)
	assert.ElementsMatch(t, []Reference{
		{Kind: models.KindRestApi, APIHandle: "orders-api", FieldPath: "spec.upstream.main.ref"},
		{Kind: models.KindRestApi, APIHandle: "catalog-api", FieldPath: "spec.operations[0].policies[0].params.targetUpstream"},
		{Kind: models.KindLlmProxy, APIHandle: "assistant-proxy"},
	}, inUse.References, "billing-api renders to tenant-b")
	_, ok := f.store.Get("tenant-a")
	assert.True(t, ok, "a refused delete changes nothing")

	_, err = f.svc.Delete("tenant-c", "corr-9")
	assert.NoError(t, err, "no deployed API renders to tenant-c")
}

// An API whose templates can't be rendered can't be checked, so the delete is refused, naming it.
func TestService_DeleteIsRefusedWhileADeployedAPIsTemplatesCantBeRendered(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	saveRestAPI(t, f, "0000-orders-1-0000-000000000000", "orders-api", func(spec *api.APIConfigData) {
		spec.Upstream.Main = api.Upstream{Ref: api.Ptr(`{{ secret "orders-backend" }}`)}
	})
	f.readDeployed = DeployedRestAPIsFrom(f.configs, nil, secretsOf{}, nil)

	_, err = f.svc.Delete("tenant-a", "corr-10")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrInUse)
	var unverified *ReferenceCheckError
	require.ErrorAs(t, err, &unverified, "the refusal names the API to fix, so it is not an internal error")
	assert.Equal(t, "tenant-a", unverified.Name)
	assert.Equal(t, models.KindRestApi, unverified.API.Kind)
	assert.Equal(t, "orders-api", unverified.API.Handle)
	assert.ErrorContains(t, err, "RestApi 'orders-api'")
	assert.NotContains(t, err.Error(), "orders-backend", "the secret's name stays out of the response")
	_, ok := f.store.Get("tenant-a")
	assert.True(t, ok, "a refused delete changes nothing")

	// A database that can't be read is still an internal error.
	f.readDeployed = func() ([]*models.StoredConfig, error) { return nil, errors.New("database is down") }
	_, err = f.svc.Delete("tenant-a", "corr-11")
	require.Error(t, err)
	assert.False(t, errors.As(err, &unverified))
}

// The delete guard reads what every deployed API renders to. It must not run the check that
// deployment runs on a rendering: that check resolves every upstream host of every API, and an
// API it would refuse today names the same Backends it named when it was deployed.
func TestService_DeleteReadsDeployedAPIsWithoutThePostRenderCheck(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	_, err = f.svc.Create(yamlReq(strings.Replace(tenantA, "name: tenant-a", "name: tenant-c", 1)))
	require.NoError(t, err)
	saveRestAPI(t, f, "0000-orders-1-0000-000000000000", "orders-api", func(spec *api.APIConfigData) {
		spec.Upstream.Main = api.Upstream{Ref: api.Ptr("tenant-a")}
	})
	saveRestAPI(t, f, "0000-billing-1-0000-00000000000", "billing-api", func(*api.APIConfigData) {})
	f.readDeployed = DeployedRestAPIsFrom(f.configs, nil, secretsOf{}, nil)

	checked := 0
	templateengine.SetPostRenderCheck(func(string, any) error {
		checked++
		return errors.New("refused by network access control")
	})
	t.Cleanup(func() { templateengine.SetPostRenderCheck(nil) })

	_, err = f.svc.Delete("tenant-c", "corr-12")
	require.NoError(t, err, "an API the check would refuse does not block an unrelated delete")
	_, err = f.svc.Delete("tenant-a", "corr-13")
	require.ErrorIs(t, err, ErrInUse, "and its references are still read")
	assert.Zero(t, checked, "the check ran on a read")
}

// An update can make a plain Backend templated while deployed APIs use it as their own upstream.
// Those APIs were deployed without a warning and are not redeployed, so the update's response
// says which APIs now get 503. A policy that names the Backend can supply the key, so it is not
// warned about.
func TestService_WarnsWhenATemplatedBackendIsAnAPIsOwnUpstream(t *testing.T) {
	f := newFixture(t)
	created, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	saveRestAPI(t, f, "0000-orders-1-0000-000000000000", "orders-api", func(spec *api.APIConfigData) {
		spec.Upstream.Main = api.Upstream{Ref: api.Ptr("tenant-a")}
	})
	saveRestAPI(t, f, "0000-sandbox-1-0000-00000000000", "sandbox-api", func(spec *api.APIConfigData) {
		spec.Upstream.Sandbox = &api.Upstream{Ref: api.Ptr("tenant-a")}
	})
	saveRestAPI(t, f, "0000-policy-1-0000-000000000000", "policy-api", func(spec *api.APIConfigData) {
		spec.Policies = &[]api.Policy{{Name: "dynamic-endpoint", Version: "v1",
			Params: &map[string]interface{}{"targetUpstream": "tenant-a"}}}
	})
	f.readDeployed = DeployedRestAPIsFrom(f.configs, nil, secretsOf{}, nil)
	assert.Empty(t, f.svc.Warnings(created), "a plain Backend is fine as an upstream")

	updated, err := f.svc.Update("tenant-a", yamlReq(strings.Replace(tenantA,
		"http://orders-tenant-a:9080", "http://orders-{env}.example.com:9080", 1)))
	require.NoError(t, err, "the update is not refused")

	warnings := f.svc.Warnings(updated)
	require.Len(t, warnings, 2)
	fields := []string{}
	for _, w := range warnings {
		assert.Equal(t, WarningBackendTemplated, w.Code)
		assert.Equal(t, "spec.endpoints[0].url", w.Field)
		fields = append(fields, w.Message)
	}
	assert.Contains(t, fields[0], "API 'orders-api' uses this Backend as its own upstream (spec.upstream.main.ref)")
	assert.Contains(t, fields[1], "API 'sandbox-api' uses this Backend as its own upstream (spec.upstream.sandbox.ref)")

	// A warning that can't be computed never fails the response of a write already made.
	f.readDeployed = func() ([]*models.StoredConfig, error) { return nil, errors.New("database is down") }
	assert.Empty(t, f.svc.Warnings(updated))
}

// An unrelated API that can't be read doesn't hide the APIs that use the Backend: the update
// still warns about them, and says which API went unchecked. A delete is still refused.
func TestService_WarnsAboutTheReadableAPIsWhenAnotherCantBeRead(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	saveRestAPI(t, f, "0000-orders-1-0000-000000000000", "orders-api", func(spec *api.APIConfigData) {
		spec.Upstream.Main = api.Upstream{Ref: api.Ptr("tenant-a")}
	})
	saveRestAPI(t, f, "0000-billing-1-0000-00000000000", "billing-api", func(spec *api.APIConfigData) {
		spec.Upstream.Main = api.Upstream{Ref: api.Ptr(`{{ secret "billing-backend" }}`)}
	})
	f.readDeployed = DeployedRestAPIsFrom(f.configs, nil, secretsOf{}, nil)

	updated, err := f.svc.Update("tenant-a", yamlReq(strings.Replace(tenantA,
		"http://orders-tenant-a:9080", "http://orders-{env}.example.com:9080", 1)))
	require.NoError(t, err, "the update is not refused")

	warnings := f.svc.Warnings(updated)
	require.Len(t, warnings, 2)
	for _, w := range warnings {
		assert.Equal(t, WarningBackendTemplated, w.Code)
		assert.NotContains(t, w.Message, "billing-backend", "the secret's name stays out of the response")
	}
	assert.Contains(t, warnings[0].Message, "API 'orders-api' uses this Backend as its own upstream (spec.upstream.main.ref)")
	assert.Contains(t, warnings[1].Message, "Not every deployed API was checked: RestApi 'billing-api' can't be read")

	_, err = f.svc.Delete("tenant-a", "corr-14")
	var unverified *ReferenceCheckError
	require.ErrorAs(t, err, &unverified, "the delete guard stays closed")
	assert.Equal(t, "billing-api", unverified.API.Handle)
}

// Changing a secret doesn't redeploy the APIs that render it: the route in place keeps the
// Backend the API rendered to when it was applied, while a fresh rendering names the new one. Both
// are held until the API is applied again. An API only the in-memory store still holds, deleted
// from the database, holds nothing.
func TestService_DeleteIsRefusedWhileTheAppliedRouteStillNamesTheBackend(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"tenant-a", "tenant-b", "tenant-c"} {
		_, err := f.svc.Create(yamlReq(strings.Replace(tenantA, "name: tenant-a", "name: "+name, 1)))
		require.NoError(t, err)
	}
	const ordersID = "0000-orders-1-0000-000000000000"
	saveRestAPI(t, f, ordersID, "orders-api", func(spec *api.APIConfigData) {
		spec.Upstream.Main = api.Upstream{Ref: api.Ptr(`{{ secret "orders-backend" }}`)}
	})
	// applied is orders-api as the gateway applies it: read from the database, rendered then.
	applied := func(secret string) *models.StoredConfig {
		configs, err := f.configs.GetAllConfigsByKind(models.KindRestApi)
		require.NoError(t, err)
		require.Len(t, configs, 1)
		require.Equal(t, ordersID, configs[0].UUID)
		require.NoError(t, templateengine.RenderSpec(configs[0], secretsOf{"orders-backend": secret}, nil))
		return configs[0]
	}
	store := storage.NewConfigStore()
	require.NoError(t, store.Add(applied("tenant-a")))
	goneSpec := api.APIConfigData{DisplayName: "gone-api", Version: "v1.0", Context: "/gone-api"}
	goneSpec.Upstream.Main = api.Upstream{Ref: api.Ptr("tenant-c")}
	require.NoError(t, store.Add(&models.StoredConfig{UUID: "0000-gone-1-0000-000000000000", Kind: models.KindRestApi,
		Handle: "gone-api", DisplayName: "gone-api", Version: "v1.0", DesiredState: models.StateDeployed,
		Configuration: api.RestAPI{Kind: api.RestAPIKindRestApi, Metadata: api.Metadata{Name: "gone-api"}, Spec: goneSpec}}))
	inUseBy := func(name string) []Reference {
		t.Helper()
		_, err := f.svc.Delete(name, "corr-"+name)
		var inUse *InUseError
		require.True(t, errors.As(err, &inUse), "%s: got %v", name, err)
		return inUse.References
	}
	ordersRef := []Reference{{Kind: models.KindRestApi, APIHandle: "orders-api", FieldPath: "spec.upstream.main.ref"}}

	f.readDeployed = DeployedRestAPIsFrom(f.configs, store, secretsOf{"orders-backend": "tenant-a"}, nil)
	assert.Equal(t, ordersRef, inUseBy("tenant-a"), "rendered now and as applied, the reference is listed once")

	f.readDeployed = DeployedRestAPIsFrom(f.configs, store, secretsOf{"orders-backend": "tenant-b"}, nil)
	assert.Equal(t, ordersRef, inUseBy("tenant-a"), "the route in place still names tenant-a")
	assert.Equal(t, ordersRef, inUseBy("tenant-b"), "the next deployment routes to tenant-b")
	_, err := f.svc.Delete("tenant-c", "corr-c")
	assert.NoError(t, err, "an API deleted from the database holds nothing")

	require.NoError(t, store.Update(applied("tenant-b")))
	_, err = f.svc.Delete("tenant-a", "corr-a2")
	assert.NoError(t, err, "once orders-api is applied again, nothing routes to tenant-a")
	_, ok := f.store.Get("tenant-b")
	assert.True(t, ok)
}

// The guard reads every kind deployed as a REST API, each in that form: a kind stored in its own
// form is converted on a copy, so the store keeps its own configuration, and one that can't be
// converted refuses the check rather than letting the delete through.
func TestDeployedRestAPIsFrom_ReadsEveryKindDeployedAsARestAPI(t *testing.T) {
	store := storage.NewConfigStore()
	rest := restAPIWithPolicies("orders-api", nil, nil)
	rest.DisplayName, rest.Version = "orders-api", "v1.0"
	require.NoError(t, store.Add(rest))
	mcp := &models.StoredConfig{
		UUID: "weather-mcp", Handle: "weather-mcp", Kind: models.KindMcp, DisplayName: "weather-mcp", Version: "v1.0",
		DesiredState: models.StateDeployed, SourceConfiguration: api.MCPProxyConfiguration{},
	}
	require.NoError(t, store.Add(mcp))

	var hydrated []string
	hydrate := func(c *models.StoredConfig) error {
		hydrated = append(hydrated, c.Kind+"/"+c.Handle)
		c.Configuration = api.RestAPI{}
		return nil
	}
	agent := agentWithPolicies("planner-agent", []string{"primary"}, nil, nil, nil)
	agent.DisplayName, agent.Version = "planner-agent", "v1.0"
	require.NoError(t, store.Add(agent))

	got, err := DeployedRestAPIsFrom(nil, store, nil, hydrate)()
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, []string{"Mcp/weather-mcp"}, hydrated, "a RestApi and an Agent are read in their own form")
	for _, c := range got {
		if c.Kind == models.KindAgent {
			_, ok := c.Configuration.(api.AgentConfiguration)
			assert.True(t, ok, "%s is read as an Agent", c.Handle)
			continue
		}
		_, ok := c.Configuration.(api.RestAPI)
		assert.True(t, ok, "%s is read as a REST API", c.Handle)
	}
	stored, err := store.Get(mcp.UUID)
	require.NoError(t, err)
	assert.Nil(t, stored.Configuration, "the store's own configuration is not changed")

	_, err = DeployedRestAPIsFrom(nil, store, nil, func(*models.StoredConfig) error { return errors.New("no template") })()
	assert.ErrorContains(t, err, "weather-mcp")
	_, err = DeployedRestAPIsFrom(nil, store, nil, nil)()
	assert.Error(t, err, "without a way to convert it, the check can't run")
}

func TestService_DeleteIsAllowedWhenTheAPIsOwnUpstreamDefinitionHasTheName(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	fixed := map[string]interface{}{"targetUpstream": "tenant-a"}
	shadowing := restAPIWithPolicies("orders-v1.0", nil, []api.Policy{{Name: "dynamic-endpoint", Version: "v1", Params: &fixed}})
	restCfg := shadowing.Configuration.(api.RestAPI)
	restCfg.Spec.UpstreamDefinitions = &[]api.UpstreamDefinition{{Name: "tenant-a"}}
	shadowing.Configuration = restCfg
	f.deployed = []*models.StoredConfig{shadowing}

	_, err = f.svc.Delete("tenant-a", "corr-4")
	require.NoError(t, err, "the API routes to its own upstream definition, never to the Backend")
}

func TestService_DeleteWithdrawsTheRecordBeforeTheCluster(t *testing.T) {
	f := newFixture(t)
	stored, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	f.rec.take()

	_, err = f.svc.Delete("tenant-a", "corr-3")
	require.NoError(t, err)
	assert.Equal(t, []string{"record-tenant-a", "snapshot[]"}, f.rec.take(),
		"the policy engine stops picking the Backend before its cluster goes")

	_, err = f.svc.Get("tenant-a")
	assert.True(t, errors.Is(err, ErrNotFound))
	last := f.events.sent[len(f.events.sent)-1]
	assert.Equal(t, "DELETE", last.Action)
	assert.Equal(t, stored.UUID, last.EntityID)
}

func TestSyncer_ReplicaEventsConvergeOnTheDatabase(t *testing.T) {
	f := newFixture(t)
	stored, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	// A second replica: its own memory and records, the shared database.
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	replicaStore := storage.NewBackendStore()
	replicaRec := newRecorder(replicaStore)
	replica := NewSyncer(f.db, replicaStore, replicaRec, NewPublisher(replicaStore, replicaRec), logger)
	replicaRec.wire(replica)

	replica.HandleBackendEvent(eventhub.Event{Action: "CREATE", EntityID: stored.UUID, EventID: "e1"})
	replica.HandleBackendEvent(eventhub.Event{Action: "CREATE", EntityID: stored.UUID, EventID: "e1"}) // duplicate
	_, ok := replicaStore.Get("tenant-a")
	assert.True(t, ok)
	assert.Equal(t, []string{"snapshot[tenant-a,]", "record+tenant-a", "snapshot[tenant-a,]"}, replicaRec.take(),
		"a duplicate event is harmless: the unchanged record is not re-sent")

	// The Backend is deleted before this replica sees the (reordered) update: it converges.
	require.NoError(t, f.db.DeleteBackend(stored.UUID))
	replica.HandleBackendEvent(eventhub.Event{Action: "UPDATE", EntityID: stored.UUID, EventID: "e2"})
	_, ok = replicaStore.Get("tenant-a")
	assert.False(t, ok)
	assert.Empty(t, replicaRec.resources)
}

// A replica can hear of a Backend created again under a deleted one's name before it hears of
// the delete. If the snapshot with the replacement's cluster then fails, the deleted Backend's
// record is withdrawn rather than left routing to the deleted endpoints.
func TestSyncer_AReplacementWhoseSnapshotFailsWithdrawsTheDeletedBackendsRecord(t *testing.T) {
	f := newFixture(t)
	stored, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	replicaStore := storage.NewBackendStore()
	replicaRec := newRecorder(replicaStore)
	replica := NewSyncer(f.db, replicaStore, replicaRec, NewPublisher(replicaStore, replicaRec), logger)
	replicaRec.wire(replica)
	replica.HandleBackendEvent(eventhub.Event{Action: "CREATE", EntityID: stored.UUID, EventID: "e1"})
	require.Contains(t, replicaRec.resources, "tenant-a")

	_, err = f.svc.Delete("tenant-a", "corr-del")
	require.NoError(t, err)
	replacement, err := f.svc.Create(yamlReq(strings.Replace(tenantA, "basePath: /v1", "basePath: /v9", 1)))
	require.NoError(t, err)
	require.NotEqual(t, stored.UUID, replacement.UUID)

	replicaRec.failSnapshots = 1
	replica.HandleBackendEvent(eventhub.Event{Action: "CREATE", EntityID: replacement.UUID, EventID: "e2"})
	assert.NotContains(t, replicaRec.resources, "tenant-a",
		"the deleted tenant-a's record stayed published for its replacement")
}

func TestSyncer_LoadAllAndPublishAtStartup(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	freshStore := storage.NewBackendStore()
	freshRec := newRecorder(freshStore)
	// A stale record from before a restart is removed by the first full reconcile.
	freshRec.resources["gone"] = &storage.LazyResource{ID: "gone", ResourceType: LazyResourceType}
	publisher := NewPublisher(freshStore, freshRec)
	syncer := NewSyncer(f.db, freshStore, freshRec, publisher, logger)
	require.NoError(t, syncer.LoadAll())

	// Nothing is published before the first snapshot holds the clusters.
	require.NoError(t, publisher.Publish(""))
	_, ok := freshRec.resources["tenant-a"]
	assert.False(t, ok)

	// The first applied snapshot installs the loaded Backends; the next publish reconciles.
	freshRec.wire(syncer)
	require.NoError(t, freshRec.UpdateSnapshot(context.Background(), ""))
	require.NoError(t, publisher.Publish(""))

	_, ok = freshRec.resources["tenant-a"]
	assert.True(t, ok)
	_, ok = freshRec.resources["gone"]
	assert.False(t, ok)
	assert.Empty(t, freshRec.violations, "the record names a cluster the applied snapshot holds")
}

// An API the database no longer holds can linger in the in-memory store until the replica
// converges. The guard reads the database, so deleting the Backend right after the API is not
// refused; without a database it falls back to the store.
func TestDeployedRestAPIsFrom_ReadsTheDatabaseWhenThereIsOne(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	db, err := storage.NewStorage(storage.BackendConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "gw.db"), GatewayID: "gw"}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	stale := restAPIWithPolicies("deleted-api", nil, nil)
	stale.DisplayName, stale.Version = "deleted-api", "v1.0"
	store := storage.NewConfigStore()
	require.NoError(t, store.Add(stale))

	withDB, err := DeployedRestAPIsFrom(db, store, nil, nil)()
	require.NoError(t, err)
	assert.Empty(t, withDB, "a deleted API still in memory must not block the delete")

	storeOnly, err := DeployedRestAPIsFrom(nil, store, nil, nil)()
	require.NoError(t, err)
	require.Len(t, storeOnly, 1)
	assert.Equal(t, "deleted-api", storeOnly[0].Handle)
}

// A push to the policy engine that fails after the store changed leaves the publisher stale; the
// next Publish pushes the whole store again before reconciling.
func TestPublisher_RetriesAFailedPushOnTheNextPublish(t *testing.T) {
	f := newFixture(t)
	f.rec.failPushes = 1
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err, "the Backend is stored; the push is retried")
	assert.True(t, f.svc.syncer.publisher.Stale())
	f.rec.take()

	require.NoError(t, f.svc.syncer.publisher.Publish("retry"))
	assert.Equal(t, []string{"refresh"}, f.rec.take(),
		"the record was already in the store, so only the full re-push was missing")
	assert.False(t, f.svc.syncer.publisher.Stale())
}

// If the cluster update fails, the record is not published, so no policy can select a Backend
// whose cluster Envoy lacks.
func TestSyncer_DoesNotPublishARecordWhenTheClusterUpdateFails(t *testing.T) {
	f := newFixture(t)
	f.rec.failSnapshots = 1
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	assert.Equal(t, []string{"failed:snapshot"}, f.rec.take())
	_, published := f.rec.resources["tenant-a"]
	assert.False(t, published)
}

// If withdrawing the record fails, the cluster stays, and a repeated delete event finishes the
// withdrawal.
func TestSyncer_KeepsTheClusterUntilTheRecordIsWithdrawn(t *testing.T) {
	f := newFixture(t)
	stored, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	f.rec.take()

	f.rec.failPushes = 1
	_, err = f.svc.Delete("tenant-a", "corr-del")
	require.NoError(t, err)
	assert.Equal(t, []string{"failed:record-tenant-a"}, f.rec.take(), "no cluster removal yet")

	f.svc.syncer.HandleBackendEvent(eventhub.Event{Action: "DELETE", EntityID: stored.UUID, EventID: "replay"})
	assert.Equal(t, []string{"refresh", "snapshot[]"}, f.rec.take())
}

// A delete for an old UUID never removes a Backend created again under the same name.
func TestBackendStore_DeleteByUUIDLeavesAReplacementInPlace(t *testing.T) {
	store := storage.NewBackendStore()
	old := &models.StoredBackend{UUID: "u-old", Configuration: api.BackendRequest{Metadata: api.Metadata{Name: "tenant-a"}}}
	replacement := &models.StoredBackend{UUID: "u-new", Configuration: api.BackendRequest{Metadata: api.Metadata{Name: "tenant-a"}}}
	require.NoError(t, store.Upsert(old))
	require.NoError(t, store.Upsert(replacement))

	assert.Nil(t, store.DeleteByUUID("u-old"))
	got, ok := store.Get("tenant-a")
	require.True(t, ok)
	assert.Equal(t, "u-new", got.UUID)
	assert.Equal(t, replacement, store.DeleteByUUID("u-new"))
}

// The network access control that applies to API upstream URLs applies to a Backend's endpoints:
// a refused Backend is rejected on create, and one already stored is not served after a restart.
func TestService_NetworkAccessControlAppliesToEndpoints(t *testing.T) {
	f := newFixture(t)
	refuseOrdersHosts := func(kind string, rendered any) error {
		cfg, ok := rendered.(*api.BackendRequest)
		if !ok || kind != string(models.KindBackend) {
			return nil
		}
		for i, e := range cfg.Spec.Endpoints {
			if strings.Contains(e.Url, "orders-tenant-a") {
				return &upstreamguard.RefusedError{FieldPath: fmt.Sprintf("spec.endpoints[%d].url", i)}
			}
		}
		return nil
	}

	// Stored while access control was off.
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	templateengine.SetPostRenderCheck(refuseOrdersHosts)
	t.Cleanup(func() { templateengine.SetPostRenderCheck(nil) })

	_, err = f.svc.Create(yamlReq(strings.Replace(tenantA, "name: tenant-a", "name: tenant-c", 1)))
	var invalid *ValidationError
	require.True(t, errors.As(err, &invalid), "got %v", err)
	require.Len(t, invalid.Errors, 1)
	assert.Equal(t, "spec.endpoints[0].url", invalid.Errors[0].Field)
	assert.NotContains(t, invalid.Errors[0].Message, "orders-tenant-a", "the refused URL is never echoed")

	restarted := storage.NewBackendStore()
	require.NoError(t, NewSyncer(f.db, restarted, nil, nil, nil).LoadAll())
	_, served := restarted.Get("tenant-a")
	assert.False(t, served, "a stored Backend the access control refuses gets no cluster or record")
}

const tenantB = `apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: tenant-b
spec:
  basePath: /b
  endpoints:
    - url: http://orders-tenant-b:9080
`

// An update whose cluster update failed is not published by a later sync either: deleting
// another Backend reconciles every record, and the failed revision keeps its previous record,
// which matches the cluster Envoy still has.
func TestSyncer_AFailedRevisionKeepsItsPreviousRecordThroughLaterSyncs(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	_, err = f.svc.Create(yamlReq(tenantB))
	require.NoError(t, err)

	f.rec.failSnapshots = 1
	moved := strings.Replace(tenantA, "basePath: /v1", "basePath: /v2", 1)
	_, err = f.svc.Update("tenant-a", yamlReq(moved))
	require.NoError(t, err)
	assert.Equal(t, "/v1", f.rec.resources["tenant-a"].Resource["basePath"])

	_, err = f.svc.Delete("tenant-b", "corr-b")
	require.NoError(t, err)
	assert.Equal(t, "/v1", f.rec.resources["tenant-a"].Resource["basePath"],
		"the /v2 revision has no cluster yet, so its record is not published")
	_, published := f.rec.resources["tenant-b"]
	assert.False(t, published)

	// The delete's snapshot held the /v2 cluster; the next sync publishes its record.
	require.NoError(t, f.svc.syncer.publisher.Publish("next"))
	assert.Equal(t, "/v2", f.rec.resources["tenant-a"].Resource["basePath"])
}

// After a failed withdrawal, a later sync keeps the deleted Backend's cluster in its snapshot
// until the record is withdrawn, and only then drops it.
func TestSyncer_AFailedWithdrawalKeepsTheClusterThroughLaterSnapshots(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantB))
	require.NoError(t, err)
	f.rec.take()

	f.rec.failPushes = 1
	_, err = f.svc.Delete("tenant-b", "corr-del")
	require.NoError(t, err)
	assert.Equal(t, []string{"failed:record-tenant-b"}, f.rec.take())

	_, err = f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	assert.Equal(t, []string{
		"snapshot[tenant-a,tenant-b,]", // tenant-b's cluster stays while its record may be published
		"refresh",                      // the failed withdrawal is pushed again
		"record+tenant-a",
		"snapshot[tenant-a,]", // only now does tenant-b's cluster go
	}, f.rec.take())
}

// A snapshot that another change triggered (an API deploy, startup) also installs a pending
// revision, and its record is published in the background.
func TestSyncer_SnapshotAppliedElsewhereInstallsAndPublishesPendingRevisions(t *testing.T) {
	f := newFixture(t)
	f.rec.failSnapshots = 1
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	_, published := f.rec.resources["tenant-a"]
	require.False(t, published)

	// The other change's snapshot, applied with the real after-apply hook.
	f.rec.applied = f.svc.syncer.SnapshotApplied
	require.NoError(t, f.rec.UpdateSnapshot(context.Background(), "api-deploy"))
	require.Eventually(t, func() bool {
		f.rec.mu.Lock()
		defer f.rec.mu.Unlock()
		_, ok := f.rec.resources["tenant-a"]
		return ok
	}, 5*time.Second, 10*time.Millisecond)
}

// A delete after a failed update retains the revision Envoy holds, not the pending one, so a
// later snapshot cannot pair the pending revision's cluster with the published record.
func TestSyncer_ADeleteAfterAFailedUpdateRetainsTheInstalledRevision(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	f.rec.failSnapshots = 1
	moved := strings.NewReplacer("basePath: /v1", "basePath: /v2",
		"http://orders-tenant-a:9080", "http://orders-tenant-a-v2:9080").Replace(tenantA)
	_, err = f.svc.Update("tenant-a", yamlReq(moved))
	require.NoError(t, err)

	require.Equal(t, "/v1", f.rec.resources["tenant-a"].Resource["basePath"], "the /v2 revision was never installed")
	f.rec.take()

	f.rec.failPushes = 1
	_, err = f.svc.Delete("tenant-a", "corr-del")
	require.NoError(t, err)
	require.Equal(t, []string{"failed:record-tenant-a"}, f.rec.take(), "the withdrawal failed, so the /v1 record may still be in the policy engine")

	// An unrelated snapshot (an API deploy) lists the clusters while the record is still published.
	listed := f.svc.syncer.ClusterView().ListBackends()
	require.Len(t, listed, 1)
	assert.Equal(t, "/v1", listed[0].BasePath())
	assert.Equal(t, "http://orders-tenant-a:9080", listed[0].Configuration.Spec.Endpoints[0].Url,
		"the retained cluster is the one the published record describes")
}

// A normal delete retains the installed revision until its record is withdrawn.
func TestSyncer_ADeleteRetainsTheCurrentInstalledRevision(t *testing.T) {
	f := newFixture(t)
	stored, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	f.rec.failPushes = 1
	_, err = f.svc.Delete("tenant-a", "corr-del")
	require.NoError(t, err)
	listed := f.svc.syncer.ClusterView().ListBackends()
	require.Len(t, listed, 1)
	assert.Equal(t, stored.UUID, listed[0].UUID)
}

// lockCheckingStore records each store call that must be atomic with the cluster listing but ran
// without the syncer's stateMu held. The syncer is driven from one goroutine, so TryLock fails
// exactly when that goroutine holds the lock.
type lockCheckingStore struct {
	*storage.BackendStore
	syncer   *Syncer
	unlocked []string
}

func (l *lockCheckingStore) check(call string) {
	if l.syncer.stateMu.mu.TryLock() {
		l.syncer.stateMu.mu.Unlock()
		l.unlocked = append(l.unlocked, call)
	}
}

func (l *lockCheckingStore) DeleteByUUID(uuid string) *models.StoredBackend {
	l.check("DeleteByUUID")
	return l.BackendStore.DeleteByUUID(uuid)
}

func (l *lockCheckingStore) ListBackends() []*models.StoredBackend {
	l.check("ListBackends")
	return l.BackendStore.ListBackends()
}

// A delete removes the Backend from the store under stateMu, in the same section that retains it,
// and the cluster listing reads the store under that lock too, so no listing can run between the
// two steps and find the Backend in neither while its record may be published.
func TestSyncer_MovesADeletedBackendToRetainedUnderTheListingLock(t *testing.T) {
	f := newFixture(t)
	stored, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	store := &lockCheckingStore{BackendStore: storage.NewBackendStore()}
	rec := newRecorder(store.BackendStore)
	syncer := NewSyncer(f.db, store, rec, NewPublisher(store.BackendStore, rec), logger)
	store.syncer = syncer
	rec.wire(syncer)

	syncer.HandleBackendEvent(eventhub.Event{Action: "CREATE", EntityID: stored.UUID, EventID: "e1"})
	require.NoError(t, f.db.DeleteBackend(stored.UUID))
	rec.failPushes = 1 // the withdrawal fails, so the cluster must stay listed
	syncer.HandleBackendEvent(eventhub.Event{Action: "DELETE", EntityID: stored.UUID, EventID: "e2"})

	assert.Empty(t, store.unlocked, "these store calls ran outside the cluster listing's lock")
	listed := syncer.ClusterView().ListBackends()
	require.Len(t, listed, 1, "the deleted Backend is retained until its record is withdrawn")
	assert.Equal(t, "tenant-a", listed[0].GetHandle())
}

// A Backend deleted and created again under its name is a different resource. While the
// replacement's cluster is not installed, a later sync never re-publishes the deleted Backend's
// record, which would send requests to the deleted endpoints instead of failing closed.
func TestSyncer_NeverRepublishesADeletedBackendForAReplacementOfTheSameName(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	_, err = f.svc.Create(yamlReq(tenantB))
	require.NoError(t, err)

	f.rec.failSnapshots = 1 // the record is withdrawn, but the snapshot without the cluster fails
	_, err = f.svc.Delete("tenant-a", "corr-del-a")
	require.NoError(t, err)
	_, published := f.rec.resources["tenant-a"]
	require.False(t, published)

	f.rec.failSnapshots = 1 // the replacement's cluster is not installed either
	replacement := strings.Replace(tenantA, "basePath: /v1", "basePath: /v9", 1)
	_, err = f.svc.Create(yamlReq(replacement))
	require.NoError(t, err)

	_, err = f.svc.Delete("tenant-b", "corr-del-b") // reconciles every record
	require.NoError(t, err)
	_, published = f.rec.resources["tenant-a"]
	assert.False(t, published, "the deleted tenant-a's record came back for its replacement")
}

// A Backend whose cluster the translation cannot build is not in the applied snapshot, so it is
// not installed and gets no record; it is published once a snapshot holds its cluster.
func TestSyncer_ABackendWhoseClusterIsNotBuiltGetsNoRecord(t *testing.T) {
	f := newFixture(t)
	f.rec.unbuilt = map[string]bool{"tenant-a": true}
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	_, err = f.svc.Create(yamlReq(tenantB))
	require.NoError(t, err)
	assert.Equal(t, []string{"snapshot[]", "snapshot[tenant-b,]", "record+tenant-b"}, f.rec.take())
	_, published := f.rec.resources["tenant-a"]
	assert.False(t, published)

	f.rec.unbuilt = nil
	moved := strings.Replace(tenantB, "basePath: /b", "basePath: /b2", 1)
	_, err = f.svc.Update("tenant-b", yamlReq(moved))
	require.NoError(t, err)
	_, published = f.rec.resources["tenant-a"]
	assert.True(t, published, "the next snapshot built its cluster")
}

// Whenever a delete releases the syncer's state lock, a cluster listing that took the lock next
// would still find the Backend, in the store or retained, while its record may be published: the
// removal and the retention are never split across two critical sections.
func TestSyncer_ADeletedBackendIsListableAtEveryReleaseOfTheStateLock(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	f.rec.failPushes = 1 // the withdrawal fails, so the Backend must stay listable throughout

	syncer := f.svc.syncer
	releases, missed := 0, 0
	syncer.stateMu.afterRelease = func() {
		releases++
		syncer.stateMu.mu.Lock() // as a listing would, without re-entering this hook
		defer syncer.stateMu.mu.Unlock()
		if !listableLocked(syncer, "tenant-a") {
			missed++
		}
	}
	_, err = f.svc.Delete("tenant-a", "corr-del")
	syncer.stateMu.afterRelease = nil
	require.NoError(t, err)

	require.Positive(t, releases)
	assert.Zero(t, missed, "a listing at a release of the state lock would have missed the Backend")
}

// A background publish, after a snapshot another change applied, that completes a failed
// withdrawal also releases the deleted Backend's cluster, as a Backend event does.
func TestSyncer_ABackgroundPublishReleasesWithdrawnClusters(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	f.rec.failPushes = 1
	_, err = f.svc.Delete("tenant-a", "corr-del")
	require.NoError(t, err)
	require.True(t, listable(f.svc.syncer, "tenant-a"), "the withdrawal failed, so the cluster stays")

	// tenant-b is stored but not installed, and the foreground re-push fails too, so nothing in
	// the foreground completes the withdrawal: only the background publish below can.
	f.rec.failSnapshots = 1
	f.rec.failPushes = 1
	_, err = f.svc.Create(yamlReq(tenantB))
	require.NoError(t, err)
	f.rec.take()
	require.True(t, listable(f.svc.syncer, "tenant-a"), "the withdrawal is still pending")

	// Another change's snapshot, applied with the real after-apply hook, holds tenant-b's cluster
	// and tenant-a's, which its record may still name.
	f.rec.applied = f.svc.syncer.SnapshotApplied
	require.NoError(t, f.rec.UpdateSnapshot(context.Background(), "api-deploy"))

	require.Eventually(t, func() bool { return !listable(f.svc.syncer, "tenant-a") && !installed(f.svc.syncer, "tenant-a") },
		2*time.Second, 5*time.Millisecond, "the withdrawn Backend's cluster was not released")
	listed := f.svc.syncer.ClusterView().ListBackends()
	require.Len(t, listed, 1)
	assert.Equal(t, "tenant-b", listed[0].GetHandle())
	// The other change's snapshot still held tenant-a's cluster; the background publish's release
	// came after it.
	ops := f.rec.take()
	held, released := slices.Index(ops, "snapshot[tenant-a,tenant-b,]"), slices.Index(ops, "snapshot[tenant-b,]")
	require.NotEqual(t, -1, held, "ops: %v", ops)
	assert.Greater(t, released, held, "ops: %v", ops)
}

// listableLocked reports whether a cluster listing would include a revision of the named Backend:
// its stored revision, or one a record may still name. The caller holds the raw state mutex.
func listableLocked(s *Syncer, name string) bool {
	if _, ok := s.store.Get(name); ok {
		return true
	}
	for _, backend := range s.referenced {
		if backend.GetHandle() == name {
			return true
		}
	}
	return false
}

func listable(s *Syncer, name string) bool {
	s.stateMu.mu.Lock()
	defer s.stateMu.mu.Unlock()
	return listableLocked(s, name)
}

// installed reports whether the last applied snapshot holds a revision of the named Backend.
func installed(s *Syncer, name string) bool {
	s.stateMu.mu.Lock()
	defer s.stateMu.mu.Unlock()
	for _, backend := range s.installed {
		if backend.GetHandle() == name {
			return true
		}
	}
	return false
}

// An update gives the Backend a new revision with its own cluster. Both clusters are in service
// until the new record is published, so a request in between still pairs the old base path with
// the old endpoints; then the old cluster goes. The recorder checks the pairing at every step.
func TestSyncer_AnUpdateServesBothRevisionsUntilTheNewRecordIsPublished(t *testing.T) {
	f := newFixture(t)
	old, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	f.rec.take()

	moved := strings.NewReplacer("basePath: /v1", "basePath: /v2",
		"http://orders-tenant-a:9080", "http://orders-tenant-a-v2:9080").Replace(tenantA)
	updated, err := f.svc.Update("tenant-a", yamlReq(moved))
	require.NoError(t, err)
	require.NotEqual(t, old.ClusterName(), updated.ClusterName())

	assert.Equal(t, []string{
		"snapshot[tenant-a,tenant-a,]", // the new revision's cluster joins the old one
		"record+tenant-a",              // the record switches to the new cluster and base path
		"snapshot[tenant-a,]",          // the old cluster goes once no record names it
	}, f.rec.take())
	record := f.rec.resources["tenant-a"].Resource
	assert.Equal(t, updated.ClusterName(), record["clusterName"])
	assert.Equal(t, "/v2", record["basePath"])
	listed := f.svc.syncer.ClusterView().ListBackends()
	require.Len(t, listed, 1)
	assert.Equal(t, updated.ClusterName(), listed[0].ClusterName())
}

// If the new record's push fails, the policy engine may hold either record, so both clusters stay
// until a later publish succeeds.
func TestSyncer_AFailedRecordPushKeepsBothRevisionsInService(t *testing.T) {
	f := newFixture(t)
	old, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	f.rec.take()

	f.rec.failPushes = 1
	moved := strings.Replace(tenantA, "basePath: /v1", "basePath: /v2", 1)
	updated, err := f.svc.Update("tenant-a", yamlReq(moved))
	require.NoError(t, err)
	assert.Equal(t, []string{"snapshot[tenant-a,tenant-a,]", "failed:record+tenant-a"}, f.rec.take())
	clusters := []string{}
	for _, backend := range f.svc.syncer.ClusterView().ListBackends() {
		clusters = append(clusters, backend.ClusterName())
	}
	assert.ElementsMatch(t, []string{old.ClusterName(), updated.ClusterName()}, clusters)

	// The next sync re-pushes the records and only then releases the old cluster.
	f.svc.syncer.HandleBackendEvent(eventhub.Event{Action: "UPDATE", EntityID: updated.UUID, EventID: "replay"})
	assert.Equal(t, []string{"snapshot[tenant-a,tenant-a,]", "refresh", "snapshot[tenant-a,]"}, f.rec.take())
}

// A templated Backend's record carries its endpoint template, which the policy engine expands per
// request; a plain Backend's record has no urlTemplate key at all.
func TestResource_PublishesATemplatedBackendsTemplate(t *testing.T) {
	stored := func(name, url string) *models.StoredBackend {
		return &models.StoredBackend{UUID: "u-" + name, Configuration: api.BackendRequest{
			Metadata: api.Metadata{Name: name},
			Spec: api.BackendConfiguration{Endpoints: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{{Url: url}}},
		}}
	}
	templated := stored("env-router", "https://url-{key}.url.fr")
	record := Resource(templated).Resource
	assert.Equal(t, "https://url-{key}.url.fr", record["urlTemplate"])
	assert.Equal(t, templated.ClusterName(), record["clusterName"])

	_, present := Resource(stored("tenant-a", "https://a.example.com")).Resource["urlTemplate"]
	assert.False(t, present)
}

// An API whose own upstream refers to a templated Backend deploys, and the response warns that the
// Backend can't serve it. A missing Backend is refused at validation, so it gets no warning here.
func TestService_UpstreamWarnings(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	_, err = f.svc.Create(yamlReq(`apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: env-router
spec:
  endpoints:
    - url: http://env-{env}.example.com
`))
	require.NoError(t, err)

	spec := func(main string, sandbox *string, defs ...string) api.APIConfigData {
		var s api.APIConfigData
		s.Upstream.Main = api.Upstream{Ref: api.Ptr(main)}
		if sandbox != nil {
			s.Upstream.Sandbox = &api.Upstream{Ref: sandbox}
		}
		if len(defs) > 0 {
			list := make([]api.UpstreamDefinition, 0, len(defs))
			for _, d := range defs {
				list = append(list, api.UpstreamDefinition{Name: d})
			}
			s.UpstreamDefinitions = &list
		}
		return s
	}

	assert.Empty(t, f.svc.UpstreamWarnings(spec("tenant-a", nil)), "an existing plain Backend serves it")
	assert.Empty(t, f.svc.UpstreamWarnings(spec("catalog", nil, "catalog")), "the API's own definition")

	warnings := f.svc.UpstreamWarnings(spec("catalog", api.Ptr("env-router")))
	require.Len(t, warnings, 1, "a missing Backend (an undeployed API's) is not warned about")
	assert.Equal(t, WarningBackendTemplated, warnings[0].Code)
	assert.Equal(t, "spec.upstream.sandbox.ref", warnings[0].Field)
	assert.Contains(t, warnings[0].Message, "only a policy can supply the key")

	warnings = f.svc.UpstreamWarnings(spec("env-router", nil))
	require.Len(t, warnings, 1)
	assert.Equal(t, WarningBackendTemplated, warnings[0].Code)
	assert.Equal(t, "spec.upstream.main.ref", warnings[0].Field)

	url := api.APIConfigData{}
	url.Upstream.Main = api.Upstream{Url: api.Ptr("http://catalog:8080")}
	assert.Empty(t, f.svc.UpstreamWarnings(url), "a URL refers to no Backend")
}

// While access control restricts hostnames, every templated Backend's record carries the rule, so
// the policy engine checks each host a request expands the template to; a plain Backend's record
// never does.
func TestPublisher_AddsTheHostRuleToTemplatedBackends(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	_, err = f.svc.Create(yamlReq(`apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: env-router
spec:
  endpoints:
    - url: http://env-{env}.example.com
`))
	require.NoError(t, err)

	publisher := NewPublisher(f.store, f.rec)
	publisher.SetHostRule(" Deny ", []string{`.*\.internal`})
	require.NoError(t, publisher.Publish("corr-h"))
	templated, plain := f.rec.lastResource(t, "env-router"), f.rec.lastResource(t, "tenant-a")
	assert.Equal(t, map[string]interface{}{"mode": "deny", "hostnames": []interface{}{`.*\.internal`}}, templated["hostRule"])
	assert.NotContains(t, plain, "hostRule")

	publisher.SetHostRule("deny", nil)
	require.NoError(t, publisher.Publish("corr-h2"))
	assert.NotContains(t, f.rec.lastResource(t, "env-router"), "hostRule", "no hostnames, nothing to check")
}

// lastResource returns the record most recently stored for a Backend.
func (r *recorder) lastResource(t *testing.T, id string) map[string]interface{} {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	res, ok := r.resources[id]
	require.True(t, ok, "no record stored for %s", id)
	return res.Resource
}

// Every operation publishes its own event ID, with or without a correlation ID, so an event store
// that keeps one event per ID never drops a second update to the same Backend.
func TestService_EachOperationGetsItsOwnEventID(t *testing.T) {
	t.Run("without a correlation ID", func(t *testing.T) {
		assertDistinctEventIDs(t, "")
	})
	t.Run("with a correlation ID the client reuses", func(t *testing.T) {
		assertDistinctEventIDs(t, "corr-reused")
	})
}

func assertDistinctEventIDs(t *testing.T, correlationID string) {
	t.Helper()
	f := newFixture(t)
	req := func(body string) Request {
		return Request{Body: []byte(body), ContentType: "application/yaml", CorrelationID: correlationID}
	}
	_, err := f.svc.Create(req(tenantA))
	require.NoError(t, err)
	_, err = f.svc.Update("tenant-a", req(strings.Replace(tenantA, "basePath: /v1", "basePath: /v2", 1)))
	require.NoError(t, err)
	_, err = f.svc.Update("tenant-a", req(strings.Replace(tenantA, "basePath: /v1", "basePath: /v3", 1)))
	require.NoError(t, err)

	require.Len(t, f.events.sent, 3)
	ids := map[string]bool{}
	for _, e := range f.events.sent {
		require.NotEmpty(t, e.EventID)
		assert.NotEqual(t, e.EntityID, e.EventID, "the Backend's UUID is the same for every operation on it")
		ids[e.EventID] = true
	}
	assert.Len(t, ids, 3)
}

// A revision the gateway keeps serving after a failed snapshot update is still in service, so a
// certificate only that revision names is not free to delete.
func TestService_RevisionsInServiceIncludeOneKeptAfterAFailedSnapshot(t *testing.T) {
	f := newFixture(t)
	first, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	f.rec.failSnapshots = 1
	second, err := f.svc.Update("tenant-a", yamlReq(strings.Replace(tenantA, "basePath: /v1", "basePath: /v2", 1)))
	require.NoError(t, err)
	require.NotEqual(t, first.ClusterName(), second.ClusterName())

	stored, err := f.svc.List()
	require.NoError(t, err)
	require.Len(t, stored, 1, "the store holds only the new revision")

	inService, err := f.svc.RevisionsInService()
	require.NoError(t, err)
	clusters := map[string]bool{}
	for _, b := range inService {
		clusters[b.ClusterName()] = true
	}
	assert.True(t, clusters[first.ClusterName()], "the installed previous revision is still served")
	assert.True(t, clusters[second.ClusterName()])
}

func TestValidationError_NamesEachField(t *testing.T) {
	err := &ValidationError{Errors: []config.ValidationError{
		{Field: "metadata.name", Message: "must be a DNS label"},
		{Message: "the document is empty"},
	}}
	assert.Equal(t, "backend configuration invalid: metadata.name: must be a DNS label; the document is empty", err.Error())
	assert.True(t, errors.Is(err, ErrValidation))
}

// A body that is not a Backend document is refused as invalid on create and on update, and
// nothing is published.
func TestService_UnparsableBodyIsAValidationError(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq("metadata: [unclosed"))
	var invalid *ValidationError
	require.True(t, errors.As(err, &invalid), "got %v", err)
	assert.Contains(t, err.Error(), "failed to parse Backend configuration")

	_, err = f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	f.rec.take()
	_, err = f.svc.Update("tenant-a", yamlReq("metadata: [unclosed"))
	require.True(t, errors.As(err, &invalid), "got %v", err)
	assert.Empty(t, f.rec.take(), "nothing is published for an invalid update")
}

// A policy that names no version is checked against the latest definition of that policy, and a
// policy without params cannot name a Backend.
func TestService_DeleteGuardReadsAPolicyWithoutAVersionAtItsLatestDefinition(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	fixed := map[string]interface{}{"targetUpstream": "tenant-a"}
	f.deployed = []*models.StoredConfig{
		restAPIWithPolicies("orders-v1.0", []api.Policy{{Name: "dynamic-endpoint"}, {Name: "dynamic-endpoint", Params: &fixed}}, nil),
	}
	_, err = f.svc.Delete("tenant-a", "corr-2")
	var inUse *InUseError
	require.True(t, errors.As(err, &inUse), "got %v", err)
	require.Len(t, inUse.References, 1)
	assert.Equal(t, "spec.policies[1].params.targetUpstream", inUse.References[0].FieldPath)
}

type failingEvents struct{}

func (failingEvents) PublishEvent(string, eventhub.Event) error { return errors.New("event hub down") }

// Telling the other replicas is best effort: a failed publish is logged, and the change this
// replica made stands.
func TestService_AFailedReplicaEventDoesNotFailTheChange(t *testing.T) {
	f := newFixture(t)
	f.svc.events = failingEvents{}
	created, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	_, ok := f.store.Get("tenant-a")
	assert.True(t, ok)
	_, err = f.svc.Delete(created.GetHandle(), "corr-2")
	require.NoError(t, err)
}

func TestService_WithoutASyncerServesOnlyTheStoredRevisions(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)

	svc := NewService(ServiceConfig{DB: f.db})
	revisions, err := svc.RevisionsInService()
	require.NoError(t, err)
	require.Len(t, revisions, 1)
	assert.Equal(t, "tenant-a", revisions[0].GetHandle())
	assert.Nil(t, svc.Warnings(nil))
}

// A replica ignores an event it does not understand, and keeps what it serves when the database
// cannot be read: the next event or sync converges it.
func TestSyncer_UnknownEventsAndUnreadableDatabaseChangeNothing(t *testing.T) {
	f := newFixture(t)
	stored, err := f.svc.Create(yamlReq(tenantA))
	require.NoError(t, err)
	f.rec.take()
	syncer := f.svc.syncer

	syncer.HandleBackendEvent(eventhub.Event{Action: "PATCH", EntityID: stored.UUID, EventID: "e1"})
	assert.Empty(t, f.rec.take(), "an unknown action changes nothing")

	require.NoError(t, f.configs.Close())
	syncer.HandleBackendEvent(eventhub.Event{Action: "UPDATE", EntityID: stored.UUID, EventID: "e2"})
	_, ok := f.store.Get("tenant-a")
	assert.True(t, ok, "a database failure does not withdraw a served Backend")
	assert.Empty(t, f.rec.take())
	assert.ErrorContains(t, syncer.LoadAll(), "loading backends")
}
