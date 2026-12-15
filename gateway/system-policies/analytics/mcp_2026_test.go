package analytics

import (
	"context"
	"testing"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// MCP 2026-07-28 keeps the JSON-RPC 2.0 envelope (jsonrpc, id, method, params) and only
// mirrors the method and target into the Mcp-Method / Mcp-Name request headers. On a
// route without the MCP resolver this policy still reads the body, and a 2026-07-28
// request yields the same method, tool name and JSON-RPC id from it.
func TestOnRequestBody_MCP20260728EnvelopeUnchanged(t *testing.T) {
	props := mcpRequestProps(t,
		`{"jsonrpc":"2.0","id":"call-42","method":"tools/call",`+
			`"params":{"name":"get_forecast","arguments":{"city":"Colombo"},"_meta":{"progressToken":1}}}`)
	if props.JsonRpcMethod != "tools/call" || props.CapabilityName != "get_forecast" || props.JsonRpcID != "call-42" {
		t.Fatalf("2026-07-28 body facts not extracted: %+v", props)
	}
	if props.Capability != McpCapabilityTool {
		t.Errorf("capability = %q, want %q", props.Capability, McpCapabilityTool)
	}
}

// A JSON-RPC batch names several operations and so identifies none; batching was removed
// from MCP in 2025-06-18 and is not part of 2026-07-28. No MCP request facts are
// published for one (the resolver likewise marks it not-an-object), so nothing from a
// batch's members can be misattributed to the request.
func TestOnRequestBody_MCPBatchPublishesNoFacts(t *testing.T) {
	action := (&AnalyticsPolicy{}).OnRequestBody(context.Background(), &policy.RequestContext{
		SharedContext: &policy.SharedContext{APIKind: policy.APIKindMCP},
		Body: &policy.Body{Content: []byte(`[{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"a"}},` +
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"b"}}]`)},
	}, nil)
	if mods, ok := action.(policy.UpstreamRequestModifications); ok {
		if _, has := mods.AnalyticsMetadata["mcp_request_properties"]; has {
			t.Fatalf("a batch must publish no MCP request properties, got %v", mods.AnalyticsMetadata)
		}
	}
}

// On a resolver route a 2026-07-28 request is read from the mirrored headers, and the
// JSON-RPC id — which has no header — from the resolver's attribute.
func TestOnRequestHeaders_MCP20260728NumericIDFromResolver(t *testing.T) {
	got := mcpPropsFromHeaderPhase(t, resolvedHeaderCtx(
		map[string][]string{
			"mcp-protocol-version": {"2026-07-28"},
			"mcp-method":           {"tools/call"},
			"mcp-name":             {"get_forecast"},
		},
		map[string]string{"mcp.body.method": "tools/call", "mcp.body.capability.name": "get_forecast", "mcp.body.jsonrpc.id": "12"},
	), nil)
	want := `{"jsonRpcMethod":"tools/call","jsonRpcId":"12","capability":"TOOL","capabilityName":"get_forecast","clientInfo":{"requestedProtocolVersion":"2026-07-28","name":"","version":""}}`
	if got != want {
		t.Fatalf("mcp_request_properties\n got: %s\nwant: %s", got, want)
	}
}
