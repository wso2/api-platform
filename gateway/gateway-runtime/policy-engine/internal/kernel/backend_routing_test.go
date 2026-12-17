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

package kernel

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocconfigv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_proc/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/testutils"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	policyenginev1 "github.com/wso2/api-platform/sdk/core/policyengine"
)

// withBackends points the kernel's Backend lookup at a private store holding the given
// Backends (name → base path) for the duration of the test.
func withBackends(t *testing.T, backends map[string]string) {
	t.Helper()
	store := policy.NewLazyResourceStore()
	for name, basePath := range backends {
		require.NoError(t, store.StoreResource(&policy.LazyResource{
			ID:           name,
			ResourceType: policy.LazyResourceTypeBackend,
			Resource: map[string]interface{}{
				policy.BackendResourceKeyName:     name,
				policy.BackendResourceKeyBasePath: basePath,
			},
		}))
	}
	previous := lookupBackend
	lookupBackend = store.LookupBackend
	t.Cleanup(func() { lookupBackend = previous })
}

func newBackendRoutingExecCtx() *PolicyExecutionContext {
	kernel := NewKernel()
	chainExecutor := executor.NewChainExecutor(nil, nil, nil)
	server := NewExternalProcessorServer(kernel, chainExecutor, config.TracingConfig{}, "", testMaxDecompressedBytes, testMaxDecompressedBytes, nil)
	execCtx := newPolicyExecutionContext(server, "test-route", &registry.PolicyChain{})
	execCtx.sharedCtx = &policy.SharedContext{APIKind: "API", APIId: "api-123"}
	execCtx.requestBodyCtx = &policy.RequestContext{Path: "/orders/v1.0/items", SharedContext: execCtx.sharedCtx}
	execCtx.apiContext = "/orders/v1.0"
	execCtx.upstreamBasePath = "/orders-backend"
	execCtx.upstreamDefinitionPaths = map[string]string{"alt-upstream": "/alternate"}
	execCtx.defaultUpstreamCluster = "upstream_main_orders"
	return execCtx
}

func targetUpstreamHeader(t *testing.T, resp *extprocv3.ProcessingResponse) string {
	t.Helper()
	for _, h := range resp.GetRequestHeaders().GetResponse().GetHeaderMutation().GetSetHeaders() {
		if h.GetHeader().GetKey() == constants.TargetUpstreamHeader {
			return string(h.GetHeader().GetRawValue())
		}
	}
	return ""
}

func headerPhase(mods ...policy.UpstreamRequestHeaderModifications) *executor.RequestHeaderExecutionResult {
	result := &executor.RequestHeaderExecutionResult{}
	for _, m := range mods {
		result.Results = append(result.Results, executor.RequestHeaderPolicyResult{Action: m})
	}
	return result
}

func strPtr(s string) *string { return &s }

// newBufferedExecCtx binds the execution context to a chain that buffers the request body, as
// the server binds a route's chain, so the header response is the one Envoy sees for that chain.
func newBufferedExecCtx(chain *registry.PolicyChain) *PolicyExecutionContext {
	execCtx := newBackendRoutingExecCtx()
	execCtx.policyChain = chain
	return execCtx
}

// requireBodyCallback checks that the header response asks Envoy for the buffered request body,
// the callback the body-phase translation runs in.
func requireBodyCallback(t *testing.T, resp *extprocv3.ProcessingResponse) {
	t.Helper()
	require.Equal(t, extprocconfigv3.ProcessingMode_BUFFERED, resp.GetModeOverride().GetRequestBodyMode())
}

// routedTo seeds the header phase's routing choice, as a header phase that settled on it leaves it.
func routedTo(execCtx *PolicyExecutionContext, name, backend *string) {
	execCtx.routing.set(name, backend, nil, nil)
}

func TestBackendRouting_HeaderPhaseRoutesToTheBackendCluster(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v1"})
	execCtx := newBackendRoutingExecCtx()

	resp, err := TranslateRequestHeaderActions(
		headerPhase(policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")}),
		&registry.PolicyChain{}, execCtx)
	require.NoError(t, err)

	assert.Equal(t, "backend_tenant-a", targetUpstreamHeader(t, resp))
	extProc := resp.DynamicMetadata.Fields[constants.ExtProcFilterName].GetStructValue()
	require.NotNil(t, extProc)
	assert.Equal(t, "/v1", extProc.Fields["target_upstream_base_path"].GetStringValue())
	assert.Equal(t, "/orders/v1.0/items", extProc.Fields["path"].GetStringValue(),
		"the raw path goes to Lua, which strips the context and prefixes the Backend base path once")

	// The metadata reports the choice under a label that names the kind; the body phase starts
	// from the engine's own record of it.
	assert.Equal(t, "backend:tenant-a",
		execCtx.dynamicMetadata[constants.ExtProcFilterName][constants.TargetUpstreamNameKey])
	require.NotNil(t, execCtx.routing.backend)
	assert.Equal(t, "tenant-a", *execCtx.routing.backend)
	assert.Equal(t, "backend_tenant-a",
		execCtx.dynamicMetadata[constants.ExtProcFilterName][constants.TargetUpstreamClusterKey])
}

func TestBackendRouting_EmptyBasePathForwardsTheRelativePath(t *testing.T) {
	withBackends(t, map[string]string{"tenant-root": ""})
	execCtx := newBackendRoutingExecCtx()

	resp, err := TranslateRequestHeaderActions(
		headerPhase(policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-root")}),
		&registry.PolicyChain{}, execCtx)
	require.NoError(t, err)

	extProc := resp.DynamicMetadata.Fields[constants.ExtProcFilterName].GetStructValue()
	assert.Equal(t, "/", extProc.Fields["target_upstream_base_path"].GetStringValue(),
		"an empty value would make Lua keep the API's own upstream base path")
}

func TestBackendRouting_MissingBackendFailsClosed(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v1"})
	execCtx := newBackendRoutingExecCtx()

	resp, err := TranslateRequestHeaderActions(
		headerPhase(policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-gone")}),
		&registry.PolicyChain{}, execCtx)

	assert.Nil(t, resp)
	var missing *backendUnavailableError
	require.True(t, errors.As(err, &missing), "expected backendUnavailableError, got %v", err)
	assert.Equal(t, "tenant-gone", missing.name)
}

func TestBackendRouting_LastWriteWinsAcrossUpstreamNameAndBackendName(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v1"})

	t.Run("a Backend set after an upstream definition wins", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(
			policy.UpstreamRequestHeaderModifications{UpstreamName: strPtr("alt-upstream")},
			policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")},
		), &registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err)
		assert.Equal(t, "backend_tenant-a", targetUpstreamHeader(t, resp))
	})

	t.Run("an upstream definition set after a Backend wins", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(
			policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")},
			policy.UpstreamRequestHeaderModifications{UpstreamName: strPtr("alt-upstream")},
		), &registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err)
		assert.Equal(t, constants.UpstreamDefinitionClusterPrefix+"API_api-123_"+sanitizeUpstreamDefinitionName("alt-upstream"),
			targetUpstreamHeader(t, resp))
	})

	t.Run("a later result that sets only one replaces a result that set both", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(
			policy.UpstreamRequestHeaderModifications{UpstreamName: strPtr("alt-upstream"), BackendName: strPtr("alt-upstream")},
			policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")},
		), &registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err)
		assert.Equal(t, "backend_tenant-a", targetUpstreamHeader(t, resp))
	})

	t.Run("a later upstream definition overrides a missing Backend", func(t *testing.T) {
		_, err := TranslateRequestHeaderActions(headerPhase(
			policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-gone")},
			policy.UpstreamRequestHeaderModifications{UpstreamName: strPtr("alt-upstream")},
		), &registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err, "only the live directive is resolved")
	})
}

// A result that sets both UpstreamName and BackendName (dynamic-endpoint's targetUpstream) routes
// to the API's own upstream definition when the API has one of that name, else to the Backend.
func TestBackendRouting_BothSetPrefersTheAPIsUpstreamDefinition(t *testing.T) {
	withBackends(t, map[string]string{"alt-upstream": "/shadowed", "tenant-a": "/v1"})
	both := func(name string) policy.UpstreamRequestHeaderModifications {
		return policy.UpstreamRequestHeaderModifications{UpstreamName: strPtr(name), BackendName: strPtr(name)}
	}

	t.Run("an upstream definition of the API wins over a Backend of the same name", func(t *testing.T) {
		execCtx := newBackendRoutingExecCtx()
		resp, err := TranslateRequestHeaderActions(headerPhase(both("alt-upstream")), &registry.PolicyChain{}, execCtx)
		require.NoError(t, err)
		assert.Equal(t, constants.UpstreamDefinitionClusterPrefix+"API_api-123_"+sanitizeUpstreamDefinitionName("alt-upstream"),
			targetUpstreamHeader(t, resp))
		assert.Equal(t, "alt-upstream", execCtx.dynamicMetadata[constants.ExtProcFilterName][constants.TargetUpstreamNameKey])
		assert.Equal(t, "/alternate", execCtx.dynamicMetadata[constants.ExtProcFilterName]["target_upstream_base_path"])
	})

	t.Run("a name the API does not define routes to the Backend", func(t *testing.T) {
		execCtx := newBackendRoutingExecCtx()
		resp, err := TranslateRequestHeaderActions(headerPhase(both("tenant-a")), &registry.PolicyChain{}, execCtx)
		require.NoError(t, err)
		assert.Equal(t, "backend_tenant-a", targetUpstreamHeader(t, resp))
		assert.Equal(t, "backend:tenant-a", execCtx.dynamicMetadata[constants.ExtProcFilterName][constants.TargetUpstreamNameKey])
	})

	t.Run("a name that is neither fails closed", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(both("tenant-gone")), &registry.PolicyChain{}, newBackendRoutingExecCtx())
		assert.Nil(t, resp)
		var missing *backendUnavailableError
		require.True(t, errors.As(err, &missing), "expected backendUnavailableError, got %v", err)
		assert.Equal(t, "tenant-gone", missing.name)
	})

	t.Run("an API with no upstream definitions routes to the Backend", func(t *testing.T) {
		execCtx := newBackendRoutingExecCtx()
		execCtx.upstreamDefinitionPaths = nil
		resp, err := TranslateRequestHeaderActions(headerPhase(both("alt-upstream")), &registry.PolicyChain{}, execCtx)
		require.NoError(t, err)
		assert.Equal(t, "backend_alt-upstream", targetUpstreamHeader(t, resp))
	})
}

// A buffered request's body-phase policies see the Backend a header policy routed it to, as they
// see an upstream definition a header policy redirects to: its base path, not the route's.
func TestBackendRouting_BodyPoliciesSeeTheBackendAHeaderPolicyChose(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v2"})
	bufferedChain := &registry.PolicyChain{RequiresRequestBody: true}
	original := &policyenginev1.UpstreamInfo{ClusterName: "upstream_main_orders", URL: "http://orders:8080/original", BasePath: "/original"}

	execCtx := newBufferedExecCtx(bufferedChain)
	execCtx.requestBodyCtx.UpstreamInfo = original
	execCtx.requestBodyCtx.Upstream = toRequestUpstream(original)
	_, err := TranslateRequestHeaderActions(
		headerPhase(policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")}), bufferedChain, execCtx)
	require.NoError(t, err)
	require.NotNil(t, execCtx.requestBodyCtx.Upstream)
	assert.Equal(t, "/v2", execCtx.requestBodyCtx.Upstream.BasePath)
	assert.Empty(t, execCtx.requestBodyCtx.Upstream.URL, "a fixed Backend has no single URL")
	require.NotNil(t, execCtx.requestBodyCtx.UpstreamInfo)
	assert.Equal(t, "backend_tenant-a", execCtx.requestBodyCtx.UpstreamInfo.ClusterName)

	// A missing Backend is decided in the body phase, so nothing is published for it.
	execCtx = newBufferedExecCtx(bufferedChain)
	execCtx.defaultUpstream = original
	execCtx.requestBodyCtx.UpstreamInfo = original
	execCtx.requestBodyCtx.Upstream = toRequestUpstream(original)
	_, err = TranslateRequestHeaderActions(
		headerPhase(policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-gone")}), bufferedChain, execCtx)
	require.NoError(t, err)
	assert.Equal(t, "/original", execCtx.requestBodyCtx.Upstream.BasePath)
	assert.Same(t, original, execCtx.requestBodyCtx.UpstreamInfo)
}

// A header policy's choice of an upstream definition is shown to later policies as soon as it is
// made. When a later header policy replaces it with a Backend that does not resolve, the request
// is not routed to that definition, so the body policies see the route's own upstream again, on
// both the deferred translation path and the path that runs body policies before translation.
func TestBackendRouting_BodyPoliciesDontSeeAReplacedUpstreamDefinition(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v2"})
	bufferedChain := &registry.PolicyChain{RequiresRequestBody: true}
	original := &policyenginev1.UpstreamInfo{ClusterName: "upstream_main_orders", URL: "http://orders:8080/original", BasePath: "/original"}
	replaced := headerPhase(
		policy.UpstreamRequestHeaderModifications{UpstreamName: strPtr("alt-upstream")},
		policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-gone")},
	)
	// newExecCtx is a context whose redirect hook has already shown the first policy's choice.
	newExecCtx := func(t *testing.T) *PolicyExecutionContext {
		execCtx := newBufferedExecCtx(bufferedChain)
		execCtx.defaultUpstream = original
		execCtx.upstreamDefinitionURLs = map[string]string{"alt-upstream": "http://alt:8080/alternate"}
		execCtx.requestBodyCtx.UpstreamInfo = original
		execCtx.requestBodyCtx.Upstream = toRequestUpstream(original)
		execCtx.requestStreamContext = &policy.RequestStreamContext{Upstream: toRequestUpstream(original)}
		execCtx.noteUpstreamRedirect("alt-upstream")
		require.Equal(t, "/alternate", execCtx.requestBodyCtx.Upstream.BasePath)
		return execCtx
	}

	t.Run("translated before the body phase", func(t *testing.T) {
		execCtx := newExecCtx(t)
		_, err := TranslateRequestHeaderActions(replaced, bufferedChain, execCtx)
		require.NoError(t, err)
		assert.Same(t, original, execCtx.requestBodyCtx.UpstreamInfo)
		assert.Equal(t, "/original", execCtx.requestBodyCtx.Upstream.BasePath)
		assert.Equal(t, "/original", execCtx.requestStreamContext.Upstream.BasePath)
		require.NotNil(t, execCtx.routing.backend, "the failed choice is still decided in the body phase")
		assert.Equal(t, "tenant-gone", *execCtx.routing.backend)
	})

	t.Run("body policies run before translation", func(t *testing.T) {
		execCtx := newExecCtx(t)
		execCtx.noteHeaderBackendChoice(replaced)
		assert.Same(t, original, execCtx.requestBodyCtx.UpstreamInfo)
		assert.Equal(t, "/original", execCtx.requestStreamContext.Upstream.BasePath)
	})

	t.Run("a Backend that resolves is still shown", func(t *testing.T) {
		execCtx := newExecCtx(t)
		execCtx.noteHeaderBackendChoice(headerPhase(
			policy.UpstreamRequestHeaderModifications{UpstreamName: strPtr("alt-upstream")},
			policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")},
		))
		assert.Equal(t, "/v2", execCtx.requestBodyCtx.Upstream.BasePath)
		assert.Equal(t, "backend_tenant-a", execCtx.requestBodyCtx.UpstreamInfo.ClusterName)
	})

	// With no route default (the route's own Backend was missing at binding), the body view is
	// empty and a fault policy reads the header view instead. That view must not still show the
	// replaced definition, which the request never went to.
	for _, path := range []struct {
		name string
		run  func(t *testing.T, execCtx *PolicyExecutionContext)
	}{
		{"translated before the body phase", func(t *testing.T, execCtx *PolicyExecutionContext) {
			_, err := TranslateRequestHeaderActions(replaced, bufferedChain, execCtx)
			require.NoError(t, err)
		}},
		{"body policies run before translation", func(t *testing.T, execCtx *PolicyExecutionContext) {
			execCtx.noteHeaderBackendChoice(replaced)
		}},
	} {
		t.Run("fault policies, no route default, "+path.name, func(t *testing.T) {
			execCtx := newBufferedExecCtx(bufferedChain)
			execCtx.upstreamDefinitionURLs = map[string]string{"alt-upstream": "http://alt:8080/alternate"}
			execCtx.requestHeaderCtx = &policy.RequestHeaderContext{SharedContext: execCtx.sharedCtx}
			execCtx.noteUpstreamRedirect("alt-upstream")
			require.Equal(t, "/alternate", execCtx.requestHeaderCtx.Upstream.BasePath)

			path.run(t, execCtx)
			assert.Nil(t, execCtx.requestHeaderCtx.Upstream)
			assert.Nil(t, execCtx.requestBodyCtx.Upstream)
			assert.Nil(t, execCtx.faultUpstream(), "a fault policy saw the replaced upstream definition")
		})
	}

	t.Run("fault policies, with a route default", func(t *testing.T) {
		execCtx := newExecCtx(t)
		execCtx.requestHeaderCtx = &policy.RequestHeaderContext{
			SharedContext: execCtx.sharedCtx, Upstream: toRequestUpstream(original),
		}
		execCtx.noteUpstreamRedirect("alt-upstream")
		execCtx.noteHeaderBackendChoice(replaced)
		assert.Equal(t, "/original", execCtx.requestHeaderCtx.Upstream.BasePath)
		require.NotNil(t, execCtx.faultUpstream())
		assert.Equal(t, "/original", execCtx.faultUpstream().BasePath)
	})
}

func TestBackendRouting_NoDirectiveKeepsTheRouteDefault(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v1"})
	resp, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}),
		&registry.PolicyChain{}, newBackendRoutingExecCtx())
	require.NoError(t, err)
	assert.Equal(t, "upstream_main_orders", targetUpstreamHeader(t, resp))
}

func TestBackendRouting_BodyPhaseReResolvesTheHeaderPhaseBackend(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v1"})
	execCtx := newBackendRoutingExecCtx()
	routedTo(execCtx, nil, strPtr("tenant-a"))

	// A body-phase chain that leaves routing alone keeps the header-phase Backend.
	out, err := translateRequestActionsCore(&executor.RequestExecutionResult{
		Results: []executor.RequestPolicyResult{{Action: policy.UpstreamRequestModifications{}}},
	}, execCtx)
	require.NoError(t, err)
	assert.Equal(t, "backend_tenant-a", out.DynamicMetadata[constants.ExtProcFilterName][constants.CurrentUpstreamKey].(map[string]interface{})["cluster_name"])
	assert.Equal(t, "/v1", out.DynamicMetadata[constants.ExtProcFilterName]["target_upstream_base_path"])
}

func TestBackendRouting_BodyPhaseFailsClosedWhenTheBackendWasRemoved(t *testing.T) {
	withBackends(t, map[string]string{})
	execCtx := newBackendRoutingExecCtx()
	routedTo(execCtx, nil, strPtr("tenant-a"))

	_, err := translateRequestActionsCore(&executor.RequestExecutionResult{}, execCtx)
	var missing *backendUnavailableError
	require.True(t, errors.As(err, &missing))
}

func TestBackendRouting_BodyPhaseKeepsAnUpstreamDefinition(t *testing.T) {
	withBackends(t, map[string]string{})
	execCtx := newBackendRoutingExecCtx()
	routedTo(execCtx, strPtr("alt-upstream"), nil)

	out, err := translateRequestActionsCore(&executor.RequestExecutionResult{}, execCtx)
	require.NoError(t, err)
	assert.Equal(t, "/alternate", out.DynamicMetadata[constants.ExtProcFilterName]["target_upstream_base_path"])
}

// The body phase restores routing from the engine's own state. A header-phase policy that writes
// the routing label into dynamic metadata, and sets no routing field, leaves the request on the
// route's default upstream: it can't reach a Backend, or skip the policy's allowlist, that way.
func TestBackendRouting_ABodyPhaseIgnoresARoutingLabelThatAPolicyWrote(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v1"})
	bufferedChain := &registry.PolicyChain{RequiresRequestBody: true}

	for _, label := range []string{"backend:tenant-a", "alt-upstream"} {
		t.Run(label, func(t *testing.T) {
			execCtx := newBufferedExecCtx(bufferedChain)
			resp, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{
				DynamicMetadata: map[string]map[string]any{
					constants.ExtProcFilterName: {constants.TargetUpstreamNameKey: label},
				},
			}), bufferedChain, execCtx)
			require.NoError(t, err)
			requireBodyCallback(t, resp)
			assert.Equal(t, "upstream_main_orders", targetUpstreamHeader(t, resp))
			require.Equal(t, label, execCtx.dynamicMetadata[constants.ExtProcFilterName][constants.TargetUpstreamNameKey],
				"the policy's metadata reached the execution context")

			out, err := translateRequestActionsCore(&executor.RequestExecutionResult{
				Results: []executor.RequestPolicyResult{{Action: policy.UpstreamRequestModifications{}}},
			}, execCtx)
			require.NoError(t, err)
			assert.Equal(t, "upstream_main_orders",
				out.DynamicMetadata[constants.ExtProcFilterName][constants.CurrentUpstreamKey].(map[string]interface{})["cluster_name"])
		})
	}
}

func TestFailClosedOnUnavailableBackend(t *testing.T) {
	execCtx := newBackendRoutingExecCtx()
	ctx := context.Background()

	t.Run("a missing Backend becomes a 503 with a correlation id", func(t *testing.T) {
		resp, err := execCtx.failClosedOnUnavailableBackend(ctx, "request_headers", nil, &backendUnavailableError{name: "tenant-gone"})
		require.NoError(t, err)
		imm := resp.GetImmediateResponse()
		require.NotNil(t, imm)
		assert.Equal(t, int32(http.StatusServiceUnavailable), int32(imm.GetStatus().GetCode()))
		var errorID string
		for _, h := range imm.GetHeaders().GetSetHeaders() {
			if h.GetHeader().GetKey() == "x-error-id" {
				errorID = string(h.GetHeader().GetRawValue())
			}
		}
		assert.NotEmpty(t, errorID)
		assert.Contains(t, string(imm.GetBody()), errorID)
		assert.NotContains(t, string(imm.GetBody()), "tenant-gone", "the Backend name stays in the log")
		assert.Contains(t, string(imm.GetBody()), `"message":"The request could not be processed."`)
		assert.Equal(t, constants.TerminalReasonBackendUnavailable, execCtx.generated.outcome.Reason)
	})

	// A templated Backend without a valid key is answered exactly like a missing Backend, and as
	// dynamic-endpoint answers a value it can't route, so a caller can't tell the cases apart.
	t.Run("a templated Backend without a valid key becomes the same 503", func(t *testing.T) {
		execCtx := newBackendRoutingExecCtx()
		resp, err := execCtx.failClosedOnUnavailableBackend(ctx, "request_headers", nil,
			&backendUnavailableError{name: "env-router", keyRejected: true})
		require.NoError(t, err)
		imm := resp.GetImmediateResponse()
		require.NotNil(t, imm)
		assert.Equal(t, int32(http.StatusServiceUnavailable), int32(imm.GetStatus().GetCode()))
		body := string(imm.GetBody())
		assert.Contains(t, body, `{"error":"Service Unavailable","message":"The request could not be processed.","error_id":"`)
		assert.NotContains(t, body, "env-router", "the Backend name stays in the log")
		assert.Equal(t, constants.TerminalReasonBackendUnavailable, execCtx.generated.outcome.Reason)
	})

	t.Run("other outcomes pass through", func(t *testing.T) {
		want := &extprocv3.ProcessingResponse{}
		resp, err := execCtx.failClosedOnUnavailableBackend(ctx, "request_headers", want, nil)
		require.NoError(t, err)
		assert.Same(t, want, resp)

		other := errors.New("boom")
		_, err = execCtx.failClosedOnUnavailableBackend(ctx, "request_headers", nil, other)
		assert.Same(t, other, err)
	})
}

// A header-phase choice of a Backend the gateway lacks is not final while a buffered body phase
// is still to run: a body-phase policy may choose another target, and only if none does does the
// request fail closed. A streamed request, or a chain without body policies, fails at once.
func TestBackendRouting_MissingHeaderPhaseBackendIsDecidedInABufferedBodyPhase(t *testing.T) {
	withBackends(t, map[string]string{})
	bufferedChain := &registry.PolicyChain{RequiresRequestBody: true}
	missingBackend := headerPhase(policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-gone")})

	t.Run("a body-phase policy replaces the choice", func(t *testing.T) {
		execCtx := newBufferedExecCtx(bufferedChain)
		resp, err := TranslateRequestHeaderActions(missingBackend, bufferedChain, execCtx)
		require.NoError(t, err)
		requireBodyCallback(t, resp)
		assert.Equal(t, "upstream_main_orders", targetUpstreamHeader(t, resp), "nothing is routed to the missing Backend")
		require.NotNil(t, execCtx.routing.backend, "the choice is carried into the body phase")
		assert.Equal(t, "tenant-gone", *execCtx.routing.backend)

		out, err := translateRequestActionsCore(&executor.RequestExecutionResult{
			Results: []executor.RequestPolicyResult{{Action: policy.UpstreamRequestModifications{UpstreamName: strPtr("alt-upstream")}}},
		}, execCtx)
		require.NoError(t, err)
		assert.Equal(t, "alt-upstream", execCtx.dynamicMetadata[constants.ExtProcFilterName][constants.TargetUpstreamNameKey])
		target, ok := headerSet(out.HeaderMutation, constants.TargetUpstreamHeader)
		assert.True(t, ok, "the body phase routes the request to the replacement")
		assert.Equal(t, constants.UpstreamDefinitionClusterPrefix+"API_api-123_"+sanitizeUpstreamDefinitionName("alt-upstream"), target)
	})

	t.Run("nothing replaces it, so the body phase fails closed", func(t *testing.T) {
		execCtx := newBufferedExecCtx(bufferedChain)
		resp, err := TranslateRequestHeaderActions(missingBackend, bufferedChain, execCtx)
		require.NoError(t, err)
		requireBodyCallback(t, resp)
		_, err = translateRequestActionsCore(&executor.RequestExecutionResult{}, execCtx)
		var missing *backendUnavailableError
		require.True(t, errors.As(err, &missing))
		assert.Equal(t, "tenant-gone", missing.name)
	})

	t.Run("a streamed request is routed at the header phase, so it fails at once", func(t *testing.T) {
		execCtx := newBackendRoutingExecCtx()
		execCtx.isStreamingRequest = true
		_, err := TranslateRequestHeaderActions(missingBackend, bufferedChain, execCtx)
		var missing *backendUnavailableError
		require.True(t, errors.As(err, &missing))
	})

	t.Run("a chain without body policies fails at once", func(t *testing.T) {
		_, err := TranslateRequestHeaderActions(missingBackend, &registry.PolicyChain{}, newBackendRoutingExecCtx())
		var missing *backendUnavailableError
		require.True(t, errors.As(err, &missing))
	})
}

// publishBackends points the kernel's Backend lookup at a private store for the duration of the
// test. The returned function publishes a Backend record naming the cluster of one revision,
// replacing the record already there, as the gateway controller does on an update.
func publishBackends(t *testing.T) func(name, clusterName, basePath string) {
	t.Helper()
	store := policy.NewLazyResourceStore()
	previous := lookupBackend
	lookupBackend = store.LookupBackend
	t.Cleanup(func() { lookupBackend = previous })
	return func(name, clusterName, basePath string) {
		require.NoError(t, store.StoreResource(&policy.LazyResource{
			ID:           name,
			ResourceType: policy.LazyResourceTypeBackend,
			Resource: map[string]interface{}{
				policy.BackendResourceKeyName:        name,
				policy.BackendResourceKeyClusterName: clusterName,
				policy.BackendResourceKeyBasePath:    basePath,
			},
		}))
	}
}

func pinnedTo(name, clusterName string) policy.UpstreamRequestHeaderModifications {
	return policy.UpstreamRequestHeaderModifications{BackendName: strPtr(name), BackendClusterName: strPtr(clusterName)}
}

func requireRevisionChanged(t *testing.T, err error) {
	t.Helper()
	var unavailable *backendUnavailableError
	require.True(t, errors.As(err, &unavailable), "expected backendUnavailableError, got %v", err)
	assert.Equal(t, "tenant-a", unavailable.name)
	assert.True(t, unavailable.revisionChanged, "the Backend exists, on another revision")
}

// A policy that checked a Backend's record (its labels, say) pins the revision it checked. The
// request reaches the Backend only on that revision: if the Backend changed in between, the
// policy's check held for a revision the request would not reach, so it fails closed.
func TestBackendRouting_APinnedBackendIsRoutedOnlyOnTheRevisionThePolicyChecked(t *testing.T) {
	publish := publishBackends(t)
	publish("tenant-a", "backend_tenant-a_aaaaaaaaaaaa", "/v1")

	t.Run("the Backend is still on that revision", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(
			headerPhase(pinnedTo("tenant-a", "backend_tenant-a_aaaaaaaaaaaa")),
			&registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err)
		assert.Equal(t, "backend_tenant-a_aaaaaaaaaaaa", targetUpstreamHeader(t, resp))
	})

	t.Run("the Backend moved to another revision", func(t *testing.T) {
		_, err := TranslateRequestHeaderActions(
			headerPhase(pinnedTo("tenant-a", "backend_tenant-a_000000000000")),
			&registry.PolicyChain{}, newBackendRoutingExecCtx())
		requireRevisionChanged(t, err)
	})

	t.Run("an unpinned directive takes the current revision", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(
			headerPhase(policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")}),
			&registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err)
		assert.Equal(t, "backend_tenant-a_aaaaaaaaaaaa", targetUpstreamHeader(t, resp))
	})

	t.Run("a later result without a pin drops the earlier pin", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(
			headerPhase(pinnedTo("tenant-a", "backend_tenant-a_000000000000"),
				policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")}),
			&registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err)
		assert.Equal(t, "backend_tenant-a_aaaaaaaaaaaa", targetUpstreamHeader(t, resp))
	})
}

// The body phase re-resolves the header phase's Backend from its label. A pinned choice stays
// held to the policy's revision there, so a Backend that changes while the body is buffered fails
// the request closed; an unpinned choice follows the Backend to its new revision, as before.
func TestBackendRouting_TheBodyPhaseHoldsAPinnedBackendToThePolicysRevision(t *testing.T) {
	bufferedChain := &registry.PolicyChain{RequiresRequestBody: true}
	noRoutingChange := &executor.RequestExecutionResult{
		Results: []executor.RequestPolicyResult{{Action: policy.UpstreamRequestModifications{}}},
	}

	t.Run("pinned, and the Backend changed while the body was buffered", func(t *testing.T) {
		publish := publishBackends(t)
		publish("tenant-a", "backend_tenant-a_aaaaaaaaaaaa", "/v1")
		execCtx := newBufferedExecCtx(bufferedChain)
		resp, err := TranslateRequestHeaderActions(
			headerPhase(pinnedTo("tenant-a", "backend_tenant-a_aaaaaaaaaaaa")), bufferedChain, execCtx)
		require.NoError(t, err)
		requireBodyCallback(t, resp)

		publish("tenant-a", "backend_tenant-a_bbbbbbbbbbbb", "/v2")
		_, err = translateRequestActionsCore(noRoutingChange, execCtx)
		requireRevisionChanged(t, err)
	})

	t.Run("pinned, and the Backend did not change", func(t *testing.T) {
		publish := publishBackends(t)
		publish("tenant-a", "backend_tenant-a_aaaaaaaaaaaa", "/v1")
		execCtx := newBufferedExecCtx(bufferedChain)
		resp, err := TranslateRequestHeaderActions(
			headerPhase(pinnedTo("tenant-a", "backend_tenant-a_aaaaaaaaaaaa")), bufferedChain, execCtx)
		require.NoError(t, err)
		requireBodyCallback(t, resp)

		out, err := translateRequestActionsCore(noRoutingChange, execCtx)
		require.NoError(t, err)
		assert.Equal(t, "backend_tenant-a_aaaaaaaaaaaa",
			out.DynamicMetadata[constants.ExtProcFilterName][constants.CurrentUpstreamKey].(map[string]interface{})["cluster_name"])
	})

	t.Run("unpinned, and the Backend changed while the body was buffered", func(t *testing.T) {
		publish := publishBackends(t)
		publish("tenant-a", "backend_tenant-a_aaaaaaaaaaaa", "/v1")
		execCtx := newBufferedExecCtx(bufferedChain)
		resp, err := TranslateRequestHeaderActions(
			headerPhase(policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")}), bufferedChain, execCtx)
		require.NoError(t, err)
		requireBodyCallback(t, resp)

		publish("tenant-a", "backend_tenant-a_bbbbbbbbbbbb", "/v2")
		out, err := translateRequestActionsCore(noRoutingChange, execCtx)
		require.NoError(t, err)
		assert.Equal(t, "backend_tenant-a_bbbbbbbbbbbb",
			out.DynamicMetadata[constants.ExtProcFilterName][constants.CurrentUpstreamKey].(map[string]interface{})["cluster_name"])
		target, ok := headerSet(out.HeaderMutation, constants.TargetUpstreamHeader)
		assert.True(t, ok, "the body phase routes the request to the current revision")
		assert.Equal(t, "backend_tenant-a_bbbbbbbbbbbb", target)
	})

	t.Run("pinned to a revision that changed before the header phase resolved it, decided in the body phase", func(t *testing.T) {
		publish := publishBackends(t)
		publish("tenant-a", "backend_tenant-a_bbbbbbbbbbbb", "/v2")
		execCtx := newBufferedExecCtx(bufferedChain)
		resp, err := TranslateRequestHeaderActions(
			headerPhase(pinnedTo("tenant-a", "backend_tenant-a_aaaaaaaaaaaa")), bufferedChain, execCtx)
		require.NoError(t, err)
		requireBodyCallback(t, resp)
		assert.Equal(t, "upstream_main_orders", targetUpstreamHeader(t, resp), "nothing is routed to the changed Backend")

		_, err = translateRequestActionsCore(noRoutingChange, execCtx)
		requireRevisionChanged(t, err)
	})
}

// Only a nil BackendClusterName leaves a Backend unpinned. An empty one is a pin that no revision
// matches, so the request fails closed rather than reach whichever revision is current.
func TestBackendRouting_AnEmptyRevisionPinIsStillAPin(t *testing.T) {
	publish := publishBackends(t)
	publish("tenant-a", "backend_tenant-a_aaaaaaaaaaaa", "/v1")

	_, err := TranslateRequestHeaderActions(headerPhase(pinnedTo("tenant-a", "")),
		&registry.PolicyChain{}, newBackendRoutingExecCtx())
	requireRevisionChanged(t, err)

	t.Run("and the body phase keeps it", func(t *testing.T) {
		bufferedChain := &registry.PolicyChain{RequiresRequestBody: true}
		execCtx := newBufferedExecCtx(bufferedChain)
		resp, err := TranslateRequestHeaderActions(headerPhase(pinnedTo("tenant-a", "")), bufferedChain, execCtx)
		require.NoError(t, err)
		requireBodyCallback(t, resp)

		_, err = translateRequestActionsCore(&executor.RequestExecutionResult{}, execCtx)
		requireRevisionChanged(t, err)
	})
}

func TestUpstreamRedirectDirective_APinAppliesOnlyToABackend(t *testing.T) {
	var d upstreamRedirectDirective
	d.set(nil, strPtr("tenant-a"), strPtr("backend_tenant-a_aaaaaaaaaaaa"), nil)
	require.NotNil(t, d.backendCluster)
	assert.Equal(t, "backend_tenant-a_aaaaaaaaaaaa", *d.backendCluster)

	d.set(strPtr("alt-upstream"), nil, strPtr("backend_tenant-a_aaaaaaaaaaaa"), nil)
	assert.Nil(t, d.backendCluster, "a pin applies only to a Backend")

	d.set(nil, strPtr("tenant-a"), nil, nil)
	assert.Nil(t, d.backendCluster, "nil leaves the Backend unpinned")
}

// publishTemplated publishes a templated Backend record, as the controller does for a Backend
// whose endpoint host has the {key} placeholder.
func publishTemplated(t *testing.T, name, clusterName, urlTemplate string) {
	t.Helper()
	store := policy.NewLazyResourceStore()
	require.NoError(t, store.StoreResource(&policy.LazyResource{
		ID:           name,
		ResourceType: policy.LazyResourceTypeBackend,
		Resource: map[string]interface{}{
			policy.BackendResourceKeyName:        name,
			policy.BackendResourceKeyClusterName: clusterName,
			policy.BackendResourceKeyURLTemplate: urlTemplate,
		},
	}))
	require.NoError(t, store.StoreResource(&policy.LazyResource{
		ID:           "tenant-a",
		ResourceType: policy.LazyResourceTypeBackend,
		Resource: map[string]interface{}{
			policy.BackendResourceKeyName:        "tenant-a",
			policy.BackendResourceKeyClusterName: "backend_tenant-a_aaaaaaaaaaaa",
			policy.BackendResourceKeyBasePath:    "/v1",
		},
	}))
	previous := lookupBackend
	lookupBackend = store.LookupBackend
	t.Cleanup(func() { lookupBackend = previous })
}

func keyedTo(name, key string) policy.UpstreamRequestHeaderModifications {
	return policy.UpstreamRequestHeaderModifications{BackendName: strPtr(name), BackendKey: strPtr(key)}
}

// headerSet returns the value a header mutation sets for name, and whether it sets it.
func headerSet(m *extprocv3.HeaderMutation, name string) (string, bool) {
	for _, h := range m.GetSetHeaders() {
		if h.GetHeader().GetKey() == name {
			return string(h.GetHeader().GetRawValue()), true
		}
	}
	return "", false
}

func headerRemoved(m *extprocv3.HeaderMutation, name string) bool {
	for _, h := range m.GetRemoveHeaders() {
		if h == name {
			return true
		}
	}
	return false
}

func requestHeaderMutation(resp *extprocv3.ProcessingResponse) *extprocv3.HeaderMutation {
	return resp.GetRequestHeaders().GetResponse().GetHeaderMutation()
}

func requireKeyRejected(t *testing.T, err error) {
	t.Helper()
	var unavailable *backendUnavailableError
	require.True(t, errors.As(err, &unavailable), "expected backendUnavailableError, got %v", err)
	assert.Equal(t, "env-router", unavailable.name)
	assert.True(t, unavailable.keyRejected)
}

// A templated Backend is routed to its own cluster, a dynamic forward proxy cluster, and the
// host its key expands to goes in x-target-upstream-host for the proxy to resolve.
func TestBackendRouting_ATemplatedBackendGetsTheHostItsKeyExpandsTo(t *testing.T) {
	publishTemplated(t, "env-router", "backend_env-router_bbbbbbbbbbbb", "https://url-{key}.url.fr")
	execCtx := newBackendRoutingExecCtx()

	resp, err := TranslateRequestHeaderActions(headerPhase(keyedTo("env-router", "dev")), &registry.PolicyChain{}, execCtx)
	require.NoError(t, err)

	mutation := requestHeaderMutation(resp)
	assert.Equal(t, "backend_env-router_bbbbbbbbbbbb", targetUpstreamHeader(t, resp))
	host, ok := headerSet(mutation, constants.TargetUpstreamHostHeader)
	require.True(t, ok, "the expanded host is set")
	assert.Equal(t, "url-dev.url.fr", host)

	current := execCtx.dynamicMetadata[constants.ExtProcFilterName][constants.CurrentUpstreamKey].(map[string]interface{})
	assert.Equal(t, "https://url-dev.url.fr", current["url"])
	assert.Equal(t, "/", current["base_path"], "a templated Backend forwards the API-relative path")
}

func TestBackendRouting_ATemplatedBackendWithAPortKeepsItInTheHost(t *testing.T) {
	publishTemplated(t, "env-router", "backend_env-router_bbbbbbbbbbbb", "http://env-{key}.testbench:3000")
	resp, err := TranslateRequestHeaderActions(headerPhase(keyedTo("env-router", "prod")),
		&registry.PolicyChain{}, newBackendRoutingExecCtx())
	require.NoError(t, err)
	host, _ := headerSet(requestHeaderMutation(resp), constants.TargetUpstreamHostHeader)
	assert.Equal(t, "env-prod.testbench:3000", host)
}

// Without a valid key the request fails closed. The proxy must never fall back to resolving the
// client's own Host, which would make the gateway an open proxy.
func TestBackendRouting_ATemplatedBackendWithoutAValidKeyFailsClosed(t *testing.T) {
	publishTemplated(t, "env-router", "backend_env-router_bbbbbbbbbbbb", "https://url-{key}.url.fr")
	for name, mods := range map[string]policy.UpstreamRequestHeaderModifications{
		"no key":              {BackendName: strPtr("env-router")},
		"empty key":           keyedTo("env-router", ""),
		"a dotted key":        keyedTo("env-router", "dev.evil.io"),
		"a key with a port":   keyedTo("env-router", "dev:1"),
		"a key with userinfo": keyedTo("env-router", "x@169.254.169.254"),
		"an upper-case key":   keyedTo("env-router", "DEV"),
		"a key too long":      keyedTo("env-router", strings.Repeat("a", 60)),
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := TranslateRequestHeaderActions(headerPhase(mods), &registry.PolicyChain{}, newBackendRoutingExecCtx())
			assert.Nil(t, resp)
			requireKeyRejected(t, err)
		})
	}
}

func TestBackendRouting_AKeyIsIgnoredForAnyOtherTarget(t *testing.T) {
	publishTemplated(t, "env-router", "backend_env-router_bbbbbbbbbbbb", "https://url-{key}.url.fr")

	t.Run("a plain Backend", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(keyedTo("tenant-a", "dev")),
			&registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err)
		assert.Equal(t, "backend_tenant-a_aaaaaaaaaaaa", targetUpstreamHeader(t, resp))
		_, set := headerSet(requestHeaderMutation(resp), constants.TargetUpstreamHostHeader)
		assert.False(t, set)
	})

	t.Run("the API's own upstream definition of the same name", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{
			UpstreamName: strPtr("alt-upstream"), BackendName: strPtr("alt-upstream"), BackendKey: strPtr("dev"),
		}), &registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err)
		_, set := headerSet(requestHeaderMutation(resp), constants.TargetUpstreamHostHeader)
		assert.False(t, set)
	})
}

// Only the engine chooses the host the proxy resolves. A value the client sent or a policy set is
// removed when the request goes anywhere but a templated Backend, and replaced when it goes to one.
func TestBackendRouting_OnlyTheEngineSetsTheTargetHost(t *testing.T) {
	publishTemplated(t, "env-router", "backend_env-router_bbbbbbbbbbbb", "https://url-{key}.url.fr")
	clientSent := func() *PolicyExecutionContext {
		execCtx := newBackendRoutingExecCtx()
		execCtx.requestBodyCtx.Headers = policy.NewHeaders(map[string][]string{
			constants.TargetUpstreamHostHeader: {"169.254.169.254"},
		})
		return execCtx
	}
	policySet := policy.UpstreamRequestHeaderModifications{
		HeadersToSet: map[string]string{constants.TargetUpstreamHostHeader: "metadata.internal"},
	}

	t.Run("sent by the client, routed to the default upstream", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}),
			&registry.PolicyChain{}, clientSent())
		require.NoError(t, err)
		assert.True(t, headerRemoved(requestHeaderMutation(resp), constants.TargetUpstreamHostHeader))
	})

	t.Run("sent by the client, routed to a plain Backend", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(keyedTo("tenant-a", "dev")),
			&registry.PolicyChain{}, clientSent())
		require.NoError(t, err)
		assert.True(t, headerRemoved(requestHeaderMutation(resp), constants.TargetUpstreamHostHeader))
	})

	t.Run("set by a policy, routed to a plain Backend", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(policySet, keyedTo("tenant-a", "dev")),
			&registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err)
		mutation := requestHeaderMutation(resp)
		_, set := headerSet(mutation, constants.TargetUpstreamHostHeader)
		assert.False(t, set)
		assert.True(t, headerRemoved(mutation, constants.TargetUpstreamHostHeader))
	})

	t.Run("set by a policy, routed to a templated Backend", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(policySet, keyedTo("env-router", "dev")),
			&registry.PolicyChain{}, clientSent())
		require.NoError(t, err)
		// The dynamic forward proxy uses the header's first value, so the engine's value must
		// replace the client's and the policy's, not be appended after them: exactly one
		// mutation for the header, and it overwrites.
		var options []*corev3.HeaderValueOption
		for _, h := range requestHeaderMutation(resp).GetSetHeaders() {
			if h.GetHeader().GetKey() == constants.TargetUpstreamHostHeader {
				options = append(options, h)
			}
		}
		require.Len(t, options, 1)
		assert.Equal(t, "url-dev.url.fr", string(options[0].GetHeader().GetRawValue()))
		assert.Equal(t, corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD, options[0].GetAppendAction())
		assert.False(t, options[0].GetAppend().GetValue(), "the deprecated append flag must not add a value")
	})

	t.Run("not sent and not set: no op", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}),
			&registry.PolicyChain{}, newBackendRoutingExecCtx())
		require.NoError(t, err)
		assert.False(t, headerRemoved(requestHeaderMutation(resp), constants.TargetUpstreamHostHeader))
	})
}

// The body phase restores the header phase's choice with its key, so a buffered request is routed
// to the same host; a body-phase policy that names the Backend without a key fails closed.
func TestBackendRouting_TheBodyPhaseKeepsATemplatedBackendsKey(t *testing.T) {
	publishTemplated(t, "env-router", "backend_env-router_bbbbbbbbbbbb", "https://url-{key}.url.fr")
	bufferedChain := &registry.PolicyChain{RequiresRequestBody: true}

	t.Run("no body-phase change", func(t *testing.T) {
		execCtx := newBufferedExecCtx(bufferedChain)
		resp, err := TranslateRequestHeaderActions(headerPhase(keyedTo("env-router", "dev")), bufferedChain, execCtx)
		require.NoError(t, err)
		requireBodyCallback(t, resp)

		out, err := translateRequestActionsCore(&executor.RequestExecutionResult{
			Results: []executor.RequestPolicyResult{{Action: policy.UpstreamRequestModifications{}}},
		}, execCtx)
		require.NoError(t, err)
		host, ok := headerSet(out.HeaderMutation, constants.TargetUpstreamHostHeader)
		require.True(t, ok)
		assert.Equal(t, "url-dev.url.fr", host)
	})

	t.Run("a body-phase policy names the Backend without a key", func(t *testing.T) {
		execCtx := newBufferedExecCtx(bufferedChain)
		_, err := TranslateRequestHeaderActions(headerPhase(keyedTo("env-router", "dev")), bufferedChain, execCtx)
		require.NoError(t, err)

		_, err = translateRequestActionsCore(&executor.RequestExecutionResult{
			Results: []executor.RequestPolicyResult{{Action: policy.UpstreamRequestModifications{BackendName: strPtr("env-router")}}},
		}, execCtx)
		requireKeyRejected(t, err)
	})
}

// A fixed target names an upstream definition and a Backend at once. When the API has an upstream
// definition of that name, the request goes there without a key, even if a templated Backend of
// the same name exists; only a request that ends up at the templated Backend needs one.
func TestBackendRouting_AnAPIsOwnDefinitionNeedsNoKeyNextToATemplatedBackend(t *testing.T) {
	publishTemplated(t, "alt-upstream", "backend_alt-upstream_bbbbbbbbbbbb", "https://url-{key}.url.fr")
	both := policy.UpstreamRequestHeaderModifications{UpstreamName: strPtr("alt-upstream"), BackendName: strPtr("alt-upstream")}

	resp, err := TranslateRequestHeaderActions(headerPhase(both), &registry.PolicyChain{}, newBackendRoutingExecCtx())
	require.NoError(t, err)
	assert.Equal(t, constants.UpstreamDefinitionClusterPrefix+"API_api-123_"+sanitizeUpstreamDefinitionName("alt-upstream"),
		targetUpstreamHeader(t, resp))

	t.Run("an API without that definition reaches the templated Backend, which needs the key", func(t *testing.T) {
		execCtx := newBackendRoutingExecCtx()
		execCtx.upstreamDefinitionPaths = nil
		_, err := TranslateRequestHeaderActions(headerPhase(both), &registry.PolicyChain{}, execCtx)
		var unavailable *backendUnavailableError
		require.True(t, errors.As(err, &unavailable))
		assert.True(t, unavailable.keyRejected)
	})
}

// newDefaultBackendExecCtx is a route whose own upstream (upstream.main.ref) names the Backend:
// the controller publishes default_backend and no compiled-in default cluster.
func newDefaultBackendExecCtx(backend string) *PolicyExecutionContext {
	execCtx := newBackendRoutingExecCtx()
	execCtx.defaultUpstreamCluster = ""
	execCtx.upstreamBasePath = ""
	execCtx.defaultBackend = backend
	// Bound as the server binds a request: to the Backend revision current now.
	execCtx.defaultUpstream, execCtx.defaultBackendPin = defaultBackendBinding(backend)
	return execCtx
}

// A request no policy redirects goes to the route's Backend, as a policy's fixed target does:
// its cluster, its base path for the Lua rewrite, and the current-upstream record.
func TestDefaultBackend_ARequestNoPolicyRedirectsGoesToTheRoutesBackend(t *testing.T) {
	withBackends(t, map[string]string{"catalog": "/v2"})
	execCtx := newDefaultBackendExecCtx("catalog")

	resp, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}),
		&registry.PolicyChain{}, execCtx)
	require.NoError(t, err)

	assert.Equal(t, "backend_catalog", targetUpstreamHeader(t, resp))
	extProc := resp.DynamicMetadata.Fields[constants.ExtProcFilterName].GetStructValue()
	require.NotNil(t, extProc)
	assert.Equal(t, "/v2", extProc.Fields["target_upstream_base_path"].GetStringValue())
	assert.Equal(t, "/orders/v1.0/items", extProc.Fields["path"].GetStringValue())
	assert.Equal(t, "backend_catalog",
		execCtx.dynamicMetadata[constants.ExtProcFilterName][constants.CurrentUpstreamKey].(map[string]interface{})["cluster_name"])
}

// A Backend without a base path forwards the API-relative path as it is.
func TestDefaultBackend_NoBasePathForwardsTheRelativePath(t *testing.T) {
	withBackends(t, map[string]string{"catalog": ""})
	resp, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}),
		&registry.PolicyChain{}, newDefaultBackendExecCtx("catalog"))
	require.NoError(t, err)
	extProc := resp.DynamicMetadata.Fields[constants.ExtProcFilterName].GetStructValue()
	assert.Equal(t, "/", extProc.Fields["target_upstream_base_path"].GetStringValue())
}

// The route's Backend not existing (not created yet, or deleted) fails closed: the request is
// never sent anywhere else.
func TestDefaultBackend_AMissingBackendFailsClosed(t *testing.T) {
	withBackends(t, map[string]string{})
	resp, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}),
		&registry.PolicyChain{}, newDefaultBackendExecCtx("catalog"))
	assert.Nil(t, resp)
	var missing *backendUnavailableError
	require.True(t, errors.As(err, &missing), "expected backendUnavailableError, got %v", err)
	assert.Equal(t, "catalog", missing.name)
}

// A templated Backend needs a key only a policy can supply, so it can't be a route's own upstream.
func TestDefaultBackend_ATemplatedBackendFailsClosed(t *testing.T) {
	publishTemplated(t, "env-router", "backend_env-router_aaaaaaaaaaaa", "https://env-{env}.example.com")
	_, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}),
		&registry.PolicyChain{}, newDefaultBackendExecCtx("env-router"))
	var missing *backendUnavailableError
	require.True(t, errors.As(err, &missing))
	assert.True(t, missing.keyRejected)
}

// A policy's choice wins over the route's own Backend.
func TestDefaultBackend_APolicyRedirectWins(t *testing.T) {
	withBackends(t, map[string]string{"catalog": "/v2", "tenant-a": "/v1"})
	resp, err := TranslateRequestHeaderActions(
		headerPhase(policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")}),
		&registry.PolicyChain{}, newDefaultBackendExecCtx("catalog"))
	require.NoError(t, err)
	assert.Equal(t, "backend_tenant-a", targetUpstreamHeader(t, resp))
}

// With a chain that routes in the body phase, a missing route Backend is decided there: a
// body-phase policy may still route the request elsewhere, and if none does it fails closed.
func TestDefaultBackend_AMissingBackendIsDecidedInABufferedBodyPhase(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v1"})
	bufferedChain := &registry.PolicyChain{RequiresRequestBody: true}

	t.Run("a body-phase policy routes elsewhere", func(t *testing.T) {
		execCtx := newDefaultBackendExecCtx("catalog")
		execCtx.policyChain = bufferedChain
		resp, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}), bufferedChain, execCtx)
		require.NoError(t, err)
		requireBodyCallback(t, resp)
		assert.Empty(t, targetUpstreamHeader(t, resp), "nothing is routed to the missing Backend")

		out, err := translateRequestActionsCore(&executor.RequestExecutionResult{
			Results: []executor.RequestPolicyResult{{Action: policy.UpstreamRequestModifications{BackendName: strPtr("tenant-a")}}},
		}, execCtx)
		require.NoError(t, err)
		assert.Equal(t, "backend_tenant-a",
			out.DynamicMetadata[constants.ExtProcFilterName][constants.CurrentUpstreamKey].(map[string]interface{})["cluster_name"])
		target, ok := headerSet(out.HeaderMutation, constants.TargetUpstreamHeader)
		assert.True(t, ok, "the body phase routes the request to the replacement")
		assert.Equal(t, "backend_tenant-a", target)
	})

	t.Run("nothing does, so the body phase fails closed", func(t *testing.T) {
		execCtx := newDefaultBackendExecCtx("catalog")
		execCtx.policyChain = bufferedChain
		_, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}), bufferedChain, execCtx)
		require.NoError(t, err)
		_, err = translateRequestActionsCore(&executor.RequestExecutionResult{}, execCtx)
		var missing *backendUnavailableError
		require.True(t, errors.As(err, &missing))
		assert.Equal(t, "catalog", missing.name)
	})
}

// Policies see the route's Backend as the default upstream.
func TestDefaultBackendBinding(t *testing.T) {
	withBackends(t, map[string]string{"catalog": "", "billing": "/v3"})
	info, pin := defaultBackendBinding("catalog")
	require.NotNil(t, info)
	assert.Equal(t, "backend_catalog", info.ClusterName)
	assert.Equal(t, "/", info.BasePath)
	assert.Equal(t, "backend_catalog", pin)
	info, _ = defaultBackendBinding("billing")
	assert.Equal(t, "/v3", info.BasePath)

	// A Backend that doesn't exist gives policies no default upstream, and an empty pin.
	info, pin = defaultBackendBinding("gone")
	assert.Nil(t, info)
	assert.Empty(t, pin)
	execCtx := newDefaultBackendExecCtx("gone")
	assert.Nil(t, execCtx.defaultUpstream)
}

// The request is held to the revision it was bound to, the one policies saw as the default
// upstream: a Backend that moves to another revision before routing gets the revision-changed
// 503, never the new revision's base path and endpoints.
func TestDefaultBackend_RoutingKeepsTheRevisionTheRequestWasBoundTo(t *testing.T) {
	publish := publishBackends(t)
	publish("catalog", "backend_catalog_aaaaaaaaaaaa", "/v1")

	t.Run("unchanged revision routes", func(t *testing.T) {
		resp, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}),
			&registry.PolicyChain{}, newDefaultBackendExecCtx("catalog"))
		require.NoError(t, err)
		assert.Equal(t, "backend_catalog_aaaaaaaaaaaa", targetUpstreamHeader(t, resp))
	})

	t.Run("a new revision before routing fails closed", func(t *testing.T) {
		execCtx := newDefaultBackendExecCtx("catalog")
		require.Equal(t, "/v1", execCtx.defaultUpstream.BasePath, "policies see the bound revision")
		publish("catalog", "backend_catalog_bbbbbbbbbbbb", "/v2")
		_, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}),
			&registry.PolicyChain{}, execCtx)
		var changed *backendUnavailableError
		require.True(t, errors.As(err, &changed), "got %v", err)
		assert.True(t, changed.revisionChanged)
	})

	t.Run("a new revision before a buffered body phase fails closed there", func(t *testing.T) {
		publish("catalog", "backend_catalog_cccccccccccc", "/v3")
		bufferedChain := &registry.PolicyChain{RequiresRequestBody: true}
		execCtx := newDefaultBackendExecCtx("catalog")
		execCtx.policyChain = bufferedChain
		_, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}), bufferedChain, execCtx)
		require.NoError(t, err)
		publish("catalog", "backend_catalog_dddddddddddd", "/v4")
		_, err = translateRequestActionsCore(&executor.RequestExecutionResult{}, execCtx)
		var changed *backendUnavailableError
		require.True(t, errors.As(err, &changed), "got %v", err)
		assert.True(t, changed.revisionChanged)
	})
}

// A Backend that didn't exist when the request was bound is not followed if it appears before
// routing: policies saw no default upstream, so the request fails closed.
func TestDefaultBackend_ABackendCreatedAfterBindingIsNotFollowed(t *testing.T) {
	publish := publishBackends(t)
	execCtx := newDefaultBackendExecCtx("catalog")
	require.Nil(t, execCtx.defaultUpstream)
	publish("catalog", "backend_catalog_aaaaaaaaaaaa", "/v1")
	_, err := TranslateRequestHeaderActions(headerPhase(policy.UpstreamRequestHeaderModifications{}),
		&registry.PolicyChain{}, execCtx)
	var missing *backendUnavailableError
	require.True(t, errors.As(err, &missing), "got %v", err)
	assert.Equal(t, "catalog", missing.name)
}

// publishTemplatedWithHostRule publishes a templated Backend whose record carries the network
// access control's hostname rule, as the controller does while access control restricts hostnames.
func publishTemplatedWithHostRule(t *testing.T, name, urlTemplate, mode string, hostnames ...string) {
	t.Helper()
	store := policy.NewLazyResourceStore()
	names := make([]interface{}, 0, len(hostnames))
	for _, h := range hostnames {
		names = append(names, h)
	}
	require.NoError(t, store.StoreResource(&policy.LazyResource{
		ID:           name,
		ResourceType: policy.LazyResourceTypeBackend,
		Resource: map[string]interface{}{
			policy.BackendResourceKeyName:        name,
			policy.BackendResourceKeyURLTemplate: urlTemplate,
			policy.BackendResourceKeyHostRule:    map[string]interface{}{"mode": mode, "hostnames": names},
		},
	}))
	previous := lookupBackend
	lookupBackend = store.LookupBackend
	t.Cleanup(func() { lookupBackend = previous })
}

// A policy asks BackendInfo.AllowsHost before it names a templated Backend, and gets the engine's
// own answer: the netguard rule, host:port accepted, and a rule the access control refuses
// refusing every host (a plain regular expression would let "" through as a deny rule).
func TestBackendRouting_APolicyChecksAHostAsTheEngineDoes(t *testing.T) {
	cases := []struct {
		mode, hostname, authority string
		allowed                   bool
	}{
		{"deny", `api-admin\.example\.com`, "api-dev.example.com:8443", true},
		{"deny", `api-admin\.example\.com`, "api-admin.example.com:8443", false},
		{"deny", `api-admin\.example\.com`, "API-ADMIN.example.com", false},
		{"allow", `api-(dev|prod)\.example\.com`, "api-prod.example.com", true},
		{"allow", `api-(dev|prod)\.example\.com`, "api-qa.example.com", false},
		{"deny", "", "api-dev.example.com", false},
	}
	for _, c := range cases {
		publishTemplatedWithHostRule(t, "env-router", "https://api-{env}.example.com", c.mode, c.hostname)
		backend, found := lookupBackend("env-router")
		require.True(t, found)
		assert.Equal(t, c.allowed, backend.AllowsHost(c.authority), "%s %q, host %s", c.mode, c.hostname, c.authority)
		assert.Equal(t, templatedHostAllowed(backend.HostRule, c.authority), backend.AllowsHost(c.authority))
	}
}

// The key chooses the host, so each expanded host passes the access control's hostname rule
// before the request is routed: a deny rule refuses a host it matches, an allow rule refuses
// every host it doesn't, and a refused host fails closed without ever being resolved.
func TestBackendRouting_ATemplatedHostIsCheckedAgainstTheHostnameRule(t *testing.T) {
	route := func(key string) error {
		_, err := TranslateRequestHeaderActions(headerPhase(keyedTo("env-router", key)), &registry.PolicyChain{}, newBackendRoutingExecCtx())
		return err
	}

	t.Run("deny", func(t *testing.T) {
		publishTemplatedWithHostRule(t, "env-router", "https://api-{env}.example.com:8443", "deny", `api-admin\.example\.com`)
		require.NoError(t, route("dev"))
		err := route("admin")
		var refused *backendUnavailableError
		require.True(t, errors.As(err, &refused), "got %v", err)
		assert.True(t, refused.hostRefused)
		assert.False(t, refused.keyRejected)
	})

	t.Run("allow", func(t *testing.T) {
		publishTemplatedWithHostRule(t, "env-router", "https://api-{env}.example.com", "allow", `api-(dev|prod)\.example\.com`)
		require.NoError(t, route("prod"))
		var refused *backendUnavailableError
		require.True(t, errors.As(route("qa"), &refused))
		assert.True(t, refused.hostRefused)
	})

	// The SDK drops a record whose hostname isn't a valid expression, so the Backend is
	// unavailable before any host is expanded.
	t.Run("a hostname that isn't a valid expression leaves the Backend unavailable", func(t *testing.T) {
		publishTemplatedWithHostRule(t, "env-router", "https://api-{env}.example.com", "deny", `api-(`)
		var unavailable *backendUnavailableError
		require.True(t, errors.As(route("dev"), &unavailable))
		assert.Equal(t, "env-router", unavailable.name)
		assert.False(t, unavailable.hostRefused, "the record is dropped before any host is checked")
	})

	// A rule that compiles but that the access control refuses (here an empty hostname) reaches
	// the engine, which refuses every host rather than opening the door.
	t.Run("a rule the access control refuses refuses every host", func(t *testing.T) {
		publishTemplatedWithHostRule(t, "env-router", "https://api-{env}.example.com", "deny", "")
		var refused *backendUnavailableError
		require.True(t, errors.As(route("dev"), &refused))
		assert.True(t, refused.hostRefused)
	})

	t.Run("a refused host gets the same 503", func(t *testing.T) {
		execCtx := newBackendRoutingExecCtx()
		resp, err := execCtx.failClosedOnUnavailableBackend(context.Background(), "request_headers", nil,
			&backendUnavailableError{name: "env-router", hostRefused: true})
		require.NoError(t, err)
		imm := resp.GetImmediateResponse()
		require.NotNil(t, imm)
		assert.Equal(t, int32(http.StatusServiceUnavailable), int32(imm.GetStatus().GetCode()))
		assert.Contains(t, string(imm.GetBody()), `"message":"The request could not be processed."`)
		assert.NotContains(t, string(imm.GetBody()), "env-router")
	})
}

func TestTemplatedHostAllowed(t *testing.T) {
	assert.True(t, templatedHostAllowed(nil, "anything.example.com"), "no rule permits every host")
	deny := &policy.BackendHostRule{Mode: "deny", Hostnames: []string{`.*\.internal`}}
	assert.False(t, templatedHostAllowed(deny, "db.internal:5432"), "the port is not part of the hostname")
	assert.False(t, templatedHostAllowed(deny, "DB.INTERNAL"), "hostnames match case-insensitively")
	assert.True(t, templatedHostAllowed(deny, "db.internal.example.com"), "patterns match the whole hostname")
	allow := &policy.BackendHostRule{Mode: "allow", Hostnames: []string{`api-[a-z]+\.example\.com`}}
	assert.True(t, templatedHostAllowed(allow, "api-dev.example.com"))
	assert.False(t, templatedHostAllowed(allow, "api-1x.example.com"))
}

// Two hostname lists that a newline-joined cache key would have conflated each compile and apply
// on their own: ["kc-x\nkc-y.example.com"] is one pattern no hostname matches, while
// ["kc-x", "kc-y.example.com"] denies the host kc-x.
func TestTemplatedHostAllowed_DistinctRulesNeverShareACacheEntry(t *testing.T) {
	onePattern := &policy.BackendHostRule{Mode: "deny", Hostnames: []string{"kc-x\nkc-y.example.com"}}
	twoPatterns := &policy.BackendHostRule{Mode: "deny", Hostnames: []string{"kc-x", "kc-y.example.com"}}
	assert.True(t, templatedHostAllowed(onePattern, "kc-x"), "no hostname contains a newline, so nothing is denied")
	assert.False(t, templatedHostAllowed(twoPatterns, "kc-x"), "the second list is compiled on its own")
	assert.NotEqual(t, hostRuleKey(onePattern), hostRuleKey(twoPatterns))
}

// headerBackendPolicy routes every request to a Backend from its request-headers phase.
type headerBackendPolicy struct{ backend string }

func (p *headerBackendPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{RequestHeaderMode: policy.HeaderModeProcess}
}

func (p *headerBackendPolicy) OnRequestHeaders(_ context.Context, _ *policy.RequestHeaderContext, _ map[string]interface{}) policy.RequestHeaderAction {
	return policy.UpstreamRequestHeaderModifications{BackendName: &p.backend}
}

// A bodyless request's body policies run inline, before the header phase is translated. They
// must still see the Backend a header policy routed the request to, as a request with a body
// shows them. A missing Backend changes nothing they see; the request then fails closed.
func TestBackendRouting_BodylessRequestsBodyPoliciesSeeTheHeaderPhaseBackend(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v2"})
	original := policyenginev1.UpstreamInfo{ClusterName: "upstream_main_orders", URL: "http://orders:8080/original", BasePath: "/original"}

	for _, tc := range []struct {
		backend      string
		wantBasePath string
		wantStatus   int
	}{
		{backend: "tenant-a", wantBasePath: "/v2"},
		{backend: "tenant-gone", wantBasePath: "/original", wantStatus: 503},
	} {
		t.Run(tc.backend, func(t *testing.T) {
			var seen *policy.UpstreamRequestContext
			var endOfStream bool
			bodyPolicy := &testutils.ConfigurableMockPolicy{
				MockMode: policy.ProcessingMode{RequestBodyMode: policy.BodyModeBuffer},
				OnReqFn: func(ctx *policy.RequestContext, _ map[string]interface{}) policy.RequestAction {
					seen, endOfStream = ctx.Upstream, ctx.Body != nil && ctx.Body.EndOfStream
					return policy.UpstreamRequestModifications{}
				},
			}
			server := NewExternalProcessorServer(NewKernel(), newTestExecutor(), config.TracingConfig{}, "", testMaxDecompressedBytes, testMaxDecompressedBytes, nil)
			execCtx := newPolicyExecutionContext(server, "test-route", &registry.PolicyChain{
				RequiresRequestBody: true,
				Policies:            []policy.Policy{&headerBackendPolicy{backend: tc.backend}, bodyPolicy},
				PolicySpecs:         []policy.PolicySpec{{Enabled: true}, {Enabled: true}},
			})
			info := original
			execCtx.defaultUpstream = &info
			execCtx.defaultUpstreamCluster = original.ClusterName
			execCtx.buildRequestContexts(getRequestHeaders("", true), RouteMetadata{})
			require.True(t, execCtx.requestHasNoBody())

			resp, err := execCtx.processRequestHeaders(context.Background())
			require.NoError(t, err)
			require.NotNil(t, seen, "the body policy ran inline")
			assert.True(t, endOfStream, "the inline body phase is the end of the stream")
			assert.Equal(t, tc.wantBasePath, seen.BasePath)
			if tc.wantStatus != 0 {
				assert.EqualValues(t, tc.wantStatus, resp.GetImmediateResponse().GetStatus().GetCode())
			} else {
				assert.Nil(t, resp.GetImmediateResponse())
			}
		})
	}
}

// fixedRouteExecCtx is a request on a route with one fixed cluster: the controller published
// neither a default cluster nor a Backend for it, as for a GraphQLApi's route or an Agent's
// without upstream definitions. The router ignores the header the engine sets there.
func fixedRouteExecCtx() *PolicyExecutionContext {
	execCtx := newBackendRoutingExecCtx()
	execCtx.defaultUpstreamCluster = ""
	execCtx.upstreamDefinitionPaths = nil
	return execCtx
}

// dynamic-endpoint names its target as both an upstream definition and a Backend. On a route the
// router can't divert, that keeps meaning what it meant before Backends existed: the request
// stays on the route's own upstream, with its path untouched, whether or not a Backend of that
// name exists. Routing "to the Backend" there would only prefix the Backend's base path to a
// request that still goes to the route's own upstream.
func TestBackendRouting_AFixedRouteIgnoresANameThatIsAlsoABackend(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v1"})
	both := func(name string) policy.UpstreamRequestHeaderModifications {
		return policy.UpstreamRequestHeaderModifications{UpstreamName: strPtr(name), BackendName: strPtr(name)}
	}

	for _, name := range []string{"tenant-a", "tenant-gone"} {
		t.Run(name, func(t *testing.T) {
			execCtx := fixedRouteExecCtx()
			resp, err := TranslateRequestHeaderActions(headerPhase(both(name)), &registry.PolicyChain{}, execCtx)
			require.NoError(t, err, "no 503: the request is served as it was before the upgrade")

			assert.Nil(t, execCtx.routing.backend, "the engine does not record a Backend it can't route to")
			extProc := resp.DynamicMetadata.GetFields()[constants.ExtProcFilterName].GetStructValue()
			assert.NotContains(t, extProc.GetFields(), "target_upstream_base_path", "the Backend's base path is not applied")
			assert.NotContains(t, extProc.GetFields(), "path", "the request path is left to the route")
			assert.NotEqual(t, "backend_"+name, targetUpstreamHeader(t, resp))
		})
	}
}

// A policy that names only a Backend chose that Backend and nothing else, so on a route the
// router can't divert the request fails closed instead of going to the route's own upstream.
func TestBackendRouting_AFixedRouteFailsClosedForABackendOnlyTarget(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v1"})

	resp, err := TranslateRequestHeaderActions(
		headerPhase(policy.UpstreamRequestHeaderModifications{BackendName: strPtr("tenant-a")}),
		&registry.PolicyChain{}, fixedRouteExecCtx())

	assert.Nil(t, resp)
	var unavailable *backendUnavailableError
	require.True(t, errors.As(err, &unavailable), "expected backendUnavailableError, got %v", err)
	assert.True(t, unavailable.fixedRoute)
	assert.Equal(t, "tenant-a", unavailable.name)
	assert.Contains(t, unavailable.Error(), "fixed upstream")
}

// A route is divertible when the controller published a default cluster for it, or the Backend
// its own upstream names.
func TestRouteCanBeDiverted(t *testing.T) {
	execCtx := fixedRouteExecCtx()
	assert.False(t, routeCanBeDiverted(execCtx))

	execCtx.defaultUpstreamCluster = "upstream_main_orders"
	assert.True(t, routeCanBeDiverted(execCtx))

	execCtx.defaultUpstreamCluster, execCtx.defaultBackend = "", "orders"
	assert.True(t, routeCanBeDiverted(execCtx))
}

// An MCP or A2A route that resolves its operation from the request body runs the header and body
// policies together, at the body callback, before the header phase is translated. Its body
// policies must still see the Backend a header policy routed the request to.
func TestBackendRouting_DeferredChainsBodyPoliciesSeeTheHeaderPhaseBackend(t *testing.T) {
	withBackends(t, map[string]string{"tenant-a": "/v2"})
	r := &fakeOperationResolver{name: "body", reqs: resolver.RequestRequirements{Body: resolver.BodyBuffered}, bodyField: "method"}
	f := newResolutionFixture(t, r)
	original := policyenginev1.UpstreamInfo{ClusterName: "upstream_main_rpc", URL: "http://rpc:8080/original", BasePath: "/original"}
	rc := f.unpreparedRoute("POST|/rpc|example.com", resolver.RouteResolution{ResolverName: "body"})
	rc.Metadata.DefaultUpstream = &original
	rc.Metadata.DefaultUpstreamCluster = original.ClusterName
	require.NoError(t, PrepareRoute(f.resolvers, "POST|/rpc|example.com", rc))
	f.kernel.ApplyWholeRouteConfigs(map[string]*RouteConfig{"POST|/rpc|example.com": rc})

	var seen *policy.UpstreamRequestContext
	f.operationChain("SendMessage",
		&headerBackendPolicy{backend: "tenant-a"},
		&testutils.ConfigurableMockPolicy{
			MockMode: policy.ProcessingMode{RequestBodyMode: policy.BodyModeBuffer},
			OnReqFn: func(ctx *policy.RequestContext, _ map[string]interface{}) policy.RequestAction {
				seen = ctx.Upstream
				return policy.UpstreamRequestModifications{}
			},
		},
	)

	execCtx := f.bindPending(t, "POST|/rpc|example.com")
	resp, err := execCtx.processRequestBody(context.Background(), &extprocv3.HttpBody{Body: []byte(`{"method":"SendMessage"}`), EndOfStream: true})
	require.NoError(t, err)
	require.Nil(t, resp.GetImmediateResponse())
	require.NotNil(t, seen, "the body policy ran")
	assert.Equal(t, "/v2", seen.BasePath)
}
