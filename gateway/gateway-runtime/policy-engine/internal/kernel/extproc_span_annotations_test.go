/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
)

const (
	annotatedRoute = "GET|/agent/chat|localhost"
	plainRoute     = "GET|/plain|localhost"
	agentUIDKey    = "agent-manager/agent-uid"
	projectUIDKey  = "agent-manager/project-uid"
)

// registerRoutes wires each route, with the annotations the controller sent for it, into k.
func registerRoutes(t *testing.T, k *Kernel, routes map[string]map[string]string) {
	t.Helper()
	configs := make(map[string]*RouteConfig, len(routes))
	for routeName, annotations := range routes {
		k.RegisterRoute(routeName, emptyChain())
		rc := &RouteConfig{Metadata: RouteMetadata{RouteName: routeName, Annotations: annotations}}
		require.NoError(t, PrepareRoute(resolver.DefaultRegistry(), routeName, rc))
		configs[routeName] = rc
	}
	k.ApplyWholeRouteConfigs(configs)
}

// processRoute sends one request-headers message for routeName, with extra request
// headers, and returns the ended ext_proc root span.
func processRoute(t *testing.T, routes map[string]map[string]string, routeName string, extra ...*corev3.HeaderValue) sdktrace.ReadOnlySpan {
	t.Helper()
	server, k, sr := newSpanStatusServer(t)
	registerRoutes(t, k, routes)

	req := requestHeadersReq(routeName, "GET", "/agent/chat")
	headers := req.GetRequestHeaders().GetHeaders()
	headers.Headers = append(headers.Headers, extra...)

	require.NoError(t, server.Process(newMockStream([]*extprocv3.ProcessingRequest{req})))
	root := spanByName(sr.Ended(), constants.SpanExternalProcessingProcess)
	require.NotNil(t, root)
	return root
}

func annotatedRoutes() map[string]map[string]string {
	return map[string]map[string]string{
		annotatedRoute: {agentUIDKey: "a-1", projectUIDKey: "p-1"},
		plainRoute:     nil,
	}
}

func TestProcessSpan_CarriesRouteAnnotations(t *testing.T) {
	root := processRoute(t, annotatedRoutes(), annotatedRoute)

	for key, want := range map[string]string{agentUIDKey: "a-1", projectUIDKey: "p-1"} {
		got, ok := attrOf(root, attribute.Key(key))
		require.True(t, ok, "span must carry %s", key)
		assert.Equal(t, want, got.AsString())
	}
	routeName, ok := attrOf(root, attribute.Key(constants.AttrRouteName))
	require.True(t, ok)
	assert.Equal(t, annotatedRoute, routeName.AsString())
}

func TestProcessSpan_RequestHeaderCannotSetAnnotation(t *testing.T) {
	forged := []*corev3.HeaderValue{
		{Key: agentUIDKey, RawValue: []byte("forged")},
		{Key: projectUIDKey, RawValue: []byte("forged")},
	}

	root := processRoute(t, annotatedRoutes(), annotatedRoute, forged...)
	got, ok := attrOf(root, attribute.Key(agentUIDKey))
	require.True(t, ok)
	assert.Equal(t, "a-1", got.AsString(), "a header must not change a carried annotation")

	plain := processRoute(t, annotatedRoutes(), plainRoute, forged...)
	_, ok = attrOf(plain, attribute.Key(agentUIDKey))
	assert.False(t, ok, "a header must not add an annotation to a route without one")
}

func TestProcessSpan_RouteWithoutAnnotationsGetsNone(t *testing.T) {
	root := processRoute(t, annotatedRoutes(), plainRoute)

	for _, key := range []string{agentUIDKey, projectUIDKey} {
		_, ok := attrOf(root, attribute.Key(key))
		assert.False(t, ok, "span must not carry %s", key)
	}
	_, ok := attrOf(root, attribute.Key(constants.AttrRouteName))
	assert.True(t, ok, "built-in attributes are still set")
}

// An annotation named like a built-in attribute never replaces the built-in value.
func TestProcessSpan_AnnotationCannotReplaceBuiltInAttribute(t *testing.T) {
	routes := map[string]map[string]string{annotatedRoute: {constants.AttrRouteName: "spoofed"}}

	root := processRoute(t, routes, annotatedRoute)
	got, ok := attrOf(root, attribute.Key(constants.AttrRouteName))
	require.True(t, ok)
	assert.Equal(t, annotatedRoute, got.AsString())
}
