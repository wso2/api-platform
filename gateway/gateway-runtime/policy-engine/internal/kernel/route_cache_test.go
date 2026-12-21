package kernel

import (
	"context"
	"net"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	commonconstants "github.com/wso2/api-platform/common/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	"google.golang.org/grpc/peer"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestRouteCacheRetentionModesAndFallback(t *testing.T) {
	metrics.Init()
	host := "other.example.com"
	for _, tc := range []struct {
		name, mode, inputs, key string
		mutations               RequestMutations
		upstream, metadata      bool
		body                    *extprocv3.BodyMutation
		clear                   bool
	}{
		{name: "enabled", mode: "enabled", inputs: "v1|:method", key: "x-demo"},
		{name: "observe", mode: "observe", inputs: "v1|:method", key: "x-demo", clear: true},
		{name: "disabled", mode: "off", inputs: "v1|:method", key: "x-demo", clear: true},
		{name: "old controller", mode: "enabled", key: "x-demo", clear: true},
		{name: "unknown version", mode: "enabled", inputs: "v2|:method", key: "x-demo", clear: true},
		{name: "malformed", mode: "enabled", inputs: "v1|:method,,x-header", key: "x-demo", clear: true},
		{name: "matching header", mode: "enabled", inputs: "v1|:method,x-demo", key: "x-demo", clear: true},
		{name: "unapproved header", mode: "enabled", inputs: "v1|:method", key: ":authority", clear: true},
		{name: "authority rewrite", mode: "enabled", inputs: "v1|:method", key: "x-demo", mutations: RequestMutations{Host: &host}, clear: true},
		{name: "upstream directive", mode: "enabled", inputs: "v1|:method", key: "x-demo", upstream: true, clear: true},
		{name: "extra metadata", mode: "enabled", inputs: "v1|:method", key: "x-demo", metadata: true, clear: true},
		{name: "body mutation", mode: "enabled", inputs: "v1|:method", key: "x-demo", body: &extprocv3.BodyMutation{}, clear: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &ExternalProcessorServer{}
			server.ConfigureRouteCacheRetention(config.RouteCacheConfig{Mode: tc.mode, AllowedHeaders: []string{"x-demo"}})
			ctx := &PolicyExecutionContext{
				server: server, routeCacheHeaders: tc.inputs,
				sharedCtx:        &policy.SharedContext{APIKind: policy.APIKindRestApi},
				requestHeaderCtx: &policy.RequestHeaderContext{Method: "GET"},
			}
			headers := &extprocv3.HeaderMutation{SetHeaders: []*corev3.HeaderValueOption{{
				Header: &corev3.HeaderValue{Key: tc.key}, AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
			}}}
			if got := ctx.requestRouteCacheClear(headers, tc.mutations, tc.upstream, tc.body, tc.metadata); got != tc.clear {
				t.Fatalf("clear route cache = %t, want %t", got, tc.clear)
			}
		})
	}
}

func TestTrustedRouteCacheHeadersUsesEnvoyUnixStream(t *testing.T) {
	const inputs = "v1|:method,x-region"
	req := &extprocv3.ProcessingRequest{
		Request: &extprocv3.ProcessingRequest_RequestHeaders{RequestHeaders: &extprocv3.HttpHeaders{EndOfStream: true}},
		Attributes: map[string]*structpb.Struct{constants.ExtProcFilter: {Fields: map[string]*structpb.Value{
			commonconstants.ExtProcRouteCacheHeaders: structpb.NewStringValue(inputs),
		}}},
	}
	ctx := context.Background()
	if got := trustedRouteCacheHeaders(peer.NewContext(ctx, &peer.Peer{Addr: &net.TCPAddr{}}), req); got != "" {
		t.Fatalf("accepted a route attribute over TCP: %q", got)
	}
	unix := peer.NewContext(ctx, &peer.Peer{Addr: &net.UnixAddr{Net: "unix"}})
	if got := trustedRouteCacheHeaders(unix, req); got != inputs {
		t.Fatalf("missing route attribute: %q", got)
	}
	req.GetRequestHeaders().EndOfStream = false
	if got := trustedRouteCacheHeaders(unix, req); got != "" {
		t.Fatalf("accepted a header-only proof for a streaming request: %q", got)
	}
}

func TestRouteCacheRetentionChecksMergedRequestActions(t *testing.T) {
	metrics.Init()
	upstream := "alternate-upstream"
	for _, tc := range []struct {
		name        string
		routeInputs string
		upstream    *string
		wantClear   bool
	}{
		{name: "routing-neutral header", routeInputs: "v1|:method"},
		{name: "competing route header", routeInputs: "v1|:method,x-demo", wantClear: true},
		{name: "upstream directive", routeInputs: "v1|:method", upstream: &upstream, wantClear: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &ExternalProcessorServer{}
			server.ConfigureRouteCacheRetention(config.RouteCacheConfig{Mode: "enabled", AllowedHeaders: []string{"x-demo"}})
			ec := newPolicyExecutionContext(server, "test-route", &registry.PolicyChain{})
			ec.routeCacheHeaders = tc.routeInputs
			ec.sharedCtx = &policy.SharedContext{APIKind: policy.APIKindRestApi, APIId: "test-api"}
			ec.requestHeaderCtx = &policy.RequestHeaderContext{Method: "GET"}
			ec.requestBodyCtx = &policy.RequestContext{Path: "/test", SharedContext: ec.sharedCtx}
			headers := &executor.RequestHeaderExecutionResult{
				Results: []executor.RequestHeaderPolicyResult{{Action: policy.UpstreamRequestHeaderModifications{
					HeadersToSet: map[string]string{"x-demo": "example"},
					UpstreamName: tc.upstream,
				}}},
			}
			response, err := TranslateRequestHeaderActionsWithBodyMerge(headers, &executor.RequestExecutionResult{}, ec)
			if err != nil {
				t.Fatal(err)
			}
			result := response.GetRequestHeaders().GetResponse()
			if len(result.GetHeaderMutation().GetSetHeaders()) == 0 {
				t.Fatal("expected a merged header write")
			}
			if result.GetClearRouteCache() != tc.wantClear {
				t.Fatalf("clear route cache = %t, want %t", result.GetClearRouteCache(), tc.wantClear)
			}
		})
	}
}
