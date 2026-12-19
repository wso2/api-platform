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

package common

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"gopkg.in/yaml.v3"
)

func commonContext() context.Context {
	return tcontext.WithLocal(
		tcontext.WithShared(context.Background(), tcontext.NewShared("block")),
		tcontext.NewLocal("runner"),
	)
}

func TestGenerateAndStore(t *testing.T) {
	ctx := commonContext()
	require.NoError(t, GenerateAndStore(ctx, "My API", "apiName"))

	value, err := StoredValue(ctx, "apiName")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(value, "My_API_"))

	expanded, err := Expand(ctx, "${CTX:apiName}")
	require.NoError(t, err)
	require.Equal(t, value, expanded)
}

func TestGenerateContextAndStore(t *testing.T) {
	ctx := commonContext()
	require.NoError(t, GenerateContextAndStore(ctx, "My API", "apiContext"))
	value, err := StoredValue(ctx, "apiContext")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(value, "/my-api-"))
}

func TestGenerateAPIVersionAndStore(t *testing.T) {
	ctx := commonContext()
	require.NoError(t, GenerateAPIVersionAndStore(ctx, "health-router", "apiVersion"))
	value, err := StoredValue(ctx, "apiVersion")
	require.NoError(t, err)
	require.Regexp(t, `^v1\.0\.[1-9][0-9]{0,5}$`, value)
}

func TestGenerateUUIDAndStore(t *testing.T) {
	ctx := commonContext()
	require.NoError(t, GenerateUUIDAndStore(ctx, "first"))
	require.NoError(t, GenerateUUIDAndStore(ctx, "second"))
	first, err := StoredValue(ctx, "first")
	require.NoError(t, err)
	second, err := StoredValue(ctx, "second")
	require.NoError(t, err)
	uuidV4 := `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`
	require.Regexp(t, uuidV4, first)
	require.Regexp(t, uuidV4, second)
	require.NotEqual(t, first, second)

	require.ErrorContains(t, GenerateUUIDAndStore(context.Background(), "id"), "runner context")
	require.ErrorContains(t, GenerateUUIDAndStore(commonContext(), " "), "empty key")
}

func TestGenerateStringAndStore(t *testing.T) {
	ctx := commonContext()
	require.NoError(t, GenerateStringAndStore(ctx, 70000, "padding"))
	value, err := StoredValue(ctx, "padding")
	require.NoError(t, err)
	require.Len(t, value, 70000)
	require.Equal(t, strings.Repeat("a", 70000), value)

	require.ErrorContains(t, GenerateStringAndStore(ctx, -1, "padding"), "0 or more")
	require.ErrorContains(t, GenerateStringAndStore(context.Background(), 1, "padding"), "runner context")
}

func TestGenerateAndStoreRejectsInvalidContext(t *testing.T) {
	require.ErrorContains(t, GenerateAndStore(context.Background(), "api", "name"), "runner context")
	require.ErrorContains(t, GenerateAndStore(commonContext(), "api", " "), "empty key")
	_, err := StoredValue(commonContext(), "missing")
	require.ErrorContains(t, err, "no value in context")
}

// claimsTable builds a two-column table from name/value pairs.
func claimsTable(t *testing.T, pairs ...string) *godog.Table {
	t.Helper()
	type cell struct {
		Value string `json:"value"`
	}
	type row struct {
		Cells []cell `json:"cells"`
	}
	var rows []row
	for i := 0; i+1 < len(pairs); i += 2 {
		rows = append(rows, row{Cells: []cell{{pairs[i]}, {pairs[i+1]}}})
	}
	raw, err := json.Marshal(map[string]any{"rows": rows})
	require.NoError(t, err)
	var table godog.Table
	require.NoError(t, json.Unmarshal(raw, &table))
	return &table
}

func TestClaimsFromTableDecodesListsMapsAndQuotedStrings(t *testing.T) {
	claims, err := ClaimsFromTable(context.Background(), claimsTable(t,
		"sub", "ivy",
		"org_id", `["acme"]`,
		"org_map", `{"acme": {"id": "1"}}`,
		"padded", `"default "`,
		"org_name", "Acme Corp",
	))
	require.NoError(t, err)
	require.Equal(t, "ivy", claims["sub"])
	require.Equal(t, []any{"acme"}, claims["org_id"])
	require.Equal(t, map[string]any{"acme": map[string]any{"id": "1"}}, claims["org_map"])
	require.Equal(t, "default ", claims["padded"], "a quoted value keeps the space Gherkin would trim")
	require.Equal(t, "Acme Corp", claims["org_name"])
}

func TestClaimsFromTableRejectsMalformedTables(t *testing.T) {
	cases := map[string]*godog.Table{
		"nil table":    nil,
		"missing sub":  claimsTable(t, "org_id", "acme"),
		"empty sub":    claimsTable(t, "sub", ""),
		"empty name":   claimsTable(t, "sub", "u", " ", "value"),
		"duplicate":    claimsTable(t, "sub", "u", "sub", "v"),
		"invalid JSON": claimsTable(t, "sub", "u", "roles", "[unclosed"),
		"wrong columns": func() *godog.Table {
			table := claimsTable(t, "sub", "u")
			table.Rows[0].Cells = table.Rows[0].Cells[:1]
			return table
		}(),
	}
	for name, table := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ClaimsFromTable(context.Background(), table)
			require.Error(t, err)
		})
	}
}

func TestExpansionResolvesScopedValuesConcurrently(t *testing.T) {
	ConfigureExpansion()
	ctx := commonContext()
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := Expand(ctx, `${UNIQUE:api}`)
			if err != nil {
				t.Errorf("Expand() error = %v", err)
				return
			}
			if !strings.HasPrefix(value, "api_") {
				t.Errorf("Expand() = %q, want generated api name", value)
			}
		}()
	}
	wg.Wait()
}

func TestAwaitResponse(t *testing.T) {
	t.Run("retries transient errors and accepts the matching response", func(t *testing.T) {
		var calls int
		err := AwaitResponse(context.Background(), func(context.Context) (*httpx.Response, error) {
			calls++
			if calls < 2 {
				return nil, retry.Transient(errors.New("route is warming up"))
			}
			return &httpx.Response{StatusCode: http.StatusOK}, nil
		}, func(response *httpx.Response) bool {
			return response != nil && response.StatusCode == http.StatusOK
		}, "waiting for route")
		require.NoError(t, err)
		require.Equal(t, 2, calls)
	})

	t.Run("rejects missing polling functions before starting a wait", func(t *testing.T) {
		require.ErrorContains(t, AwaitResponse(context.Background(), nil,
			func(*httpx.Response) bool { return true }, "waiting"), "attempt is required")
		require.ErrorContains(t, AwaitResponse(context.Background(), func(context.Context) (*httpx.Response, error) {
			return nil, nil
		}, nil, "waiting"), "condition is required")
	})

	t.Run("does not retry a programming error", func(t *testing.T) {
		calls := 0
		err := AwaitResponse(context.Background(), func(context.Context) (*httpx.Response, error) {
			calls++
			return nil, retryError("invalid request")
		}, func(*httpx.Response) bool { return true }, "waiting")
		require.ErrorContains(t, err, "invalid request")
		require.Equal(t, 1, calls)
	})
}

type retryError string

func (e retryError) Error() string { return string(e) }

func TestAwaitResponseHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	err := AwaitResponse(ctx, func(context.Context) (*httpx.Response, error) {
		return nil, retry.Transient(errors.New("not ready"))
	}, func(*httpx.Response) bool { return false }, "waiting")
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(start), time.Second)
}

func TestSubstituteTemplateValues(t *testing.T) {
	table := templateTable("apiName", "${UNIQUE:api}", "context", "${CTX:apiContext}")

	got, err := substituteTemplateValues("name: ${VALUE:apiName}\ncontext: ${VALUE:context}\n", table)
	require.NoError(t, err)
	require.Equal(t, "name: ${UNIQUE:api}\ncontext: ${CTX:apiContext}\n", got)

	_, err = substituteTemplateValues("name: ${VALUE:missing}", table)
	require.ErrorContains(t, err, `no value supplied for "missing"`)
	_, err = substituteTemplateValues("name: ${VALUE:apiName", table)
	require.ErrorContains(t, err, "unterminated")

	_, err = substituteTemplateValues("name: ${VALUE:self}", templateTable("self", "${VALUE:self}"))
	require.ErrorContains(t, err, "recursive template placeholder")
	_, err = substituteTemplateValues("name: ${VALUE:first}", templateTable(
		"first", "${VALUE:second}", "second", "${VALUE:first}"))
	require.ErrorContains(t, err, "recursive template placeholder")
}

func TestTemplateValuesRejectsMalformedTables(t *testing.T) {
	for name, table := range map[string]*godog.Table{
		"nil":                nil,
		"empty":              {},
		"wrong column count": tableFromJSON(`{"rows":[{"cells":[{"value":"key"}]}]}`),
		"empty key":          tableFromJSON(`{"rows":[{"cells":[{"value":" "},{"value":"value"}]}]}`),
		"duplicate key": tableFromJSON(`{"rows":[
			{"cells":[{"value":"key"},{"value":"one"}]},
			{"cells":[{"value":"key"},{"value":"two"}]}
		]}`),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := templateValues(table)
			require.Error(t, err)
		})
	}
}

func TestSubstituteTemplateValuesIsSafeForConcurrentCalls(t *testing.T) {
	table := templateTable("name", "api")
	const workers = 32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := substituteTemplateValues(fmt.Sprintf("name: ${VALUE:name}-%d", i), table)
			if err != nil {
				t.Errorf("substitution failed: %v", err)
			}
		}(i)
	}
	wg.Wait()
}

func TestRenderCanonicalTemplateSupportsOptionalTypedFields(t *testing.T) {
	table := templateTable(
		"apiVersion", "gateway.api-platform.wso2.com/v1",
		"name", "proxy",
		"displayName", "Proxy",
		"version", "v1.0",
		"context", "/proxy",
		"provider.id", "provider",
		"spec.resilience.timeout", "6s",
	)
	definition, err := renderCanonicalTemplate(context.Background(), []byte(canonicalProxyTemplate), table)
	require.NoError(t, err)

	var document map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(definition), &document))
	spec := document["spec"].(map[string]any)
	provider := spec["provider"].(map[string]any)
	resilience := spec["resilience"].(map[string]any)
	require.Equal(t, "provider", provider["id"])
	require.Equal(t, "6s", resilience["timeout"])
}

func TestParentFirstFieldPathsAppliesParentsBeforeChildren(t *testing.T) {
	require.Equal(t, []string{"a", "z", "a.b", "a.b.c"},
		parentFirstFieldPaths(map[string]string{"a.b.c": "", "a.b": "", "z": "", "a": ""}))
}

func TestRenderCanonicalTemplateOmitsUnspecifiedOptionalFields(t *testing.T) {
	table := templateTable(
		"apiVersion", "gateway.api-platform.wso2.com/v1",
		"name", "proxy",
		"displayName", "Proxy",
		"version", "v1.0",
		"context", "/proxy",
		"provider.id", "provider",
	)
	definition, err := renderCanonicalTemplate(context.Background(), []byte(canonicalProxyTemplate), table)
	require.NoError(t, err)

	var document map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(definition), &document))
	spec := document["spec"].(map[string]any)
	_, present := spec["resilience"]
	require.False(t, present)
}

func TestCanonicalRestAPITemplateRemainsValidAfterRendering(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)
	path := filepath.Join(filepath.Dir(source), "..", "..", "resources", "templates", "rest-api.yaml")
	template, err := os.ReadFile(path)
	require.NoError(t, err)
	table := templateTable(
		"apiVersion", "gateway.api-platform.wso2.com/v1",
		"name", "api",
		"spec", `{"displayName":"API","version":"v1.0","context":"/api/$version","upstream":{"main":{"url":"http://testbench:3000"}},"operations":[{"method":"GET","path":"/test"}]}`,
	)
	definition, err := RenderResourceTemplate(context.Background(), "resources/templates/rest-api.yaml", template, table)
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(definition), &document))
}

func TestAgentTemplateRendersNestedOverrides(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)
	template, err := os.ReadFile(filepath.Join(filepath.Dir(source), "..", "..", "resources", "templates", "agent.yaml"))
	require.NoError(t, err)

	table := templateTable(
		"apiVersion", "gateway.api-platform.wso2.com/v1",
		"name", "imported-agent",
		"displayName", "Imported Agent",
		"context", "/imported",
		"upstreamUrl", "http://a2a-trip-planner:9099",
		"transports", `[{"protocolBinding":"JSONRPC","pathPrefix":"/"}]`,
		"metadata.annotations", `{"gateway.api-platform.wso2.com/project-id":"project"}`,
		"spec.upstream", `{"ref":"trip-planner","hostRewrite":"manual"}`,
		"spec.a2a.operationConfigs.policies", `[{"name":"api-key-auth","version":"v1"}]`,
	)
	definition, err := RenderResourceTemplate(context.Background(), "resources/templates/agent.yaml", template, table)
	require.NoError(t, err)

	var document struct {
		Kind     string `yaml:"kind"`
		Metadata struct {
			Name        string            `yaml:"name"`
			Annotations map[string]string `yaml:"annotations"`
		} `yaml:"metadata"`
		Spec struct {
			Version  string         `yaml:"version"`
			Upstream map[string]any `yaml:"upstream"`
			A2A      struct {
				ProtocolVersion  string `yaml:"protocolVersion"`
				OperationConfigs struct {
					Transports []map[string]any `yaml:"transports"`
					Policies   []map[string]any `yaml:"policies"`
				} `yaml:"operationConfigs"`
			} `yaml:"a2a"`
		} `yaml:"spec"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(definition), &document))
	require.Equal(t, "Agent", document.Kind)
	require.Equal(t, "imported-agent", document.Metadata.Name)
	require.Equal(t, "project", document.Metadata.Annotations["gateway.api-platform.wso2.com/project-id"])
	require.Equal(t, "v1.0", document.Spec.Version)
	require.Equal(t, "1.0", document.Spec.A2A.ProtocolVersion, "the protocol version stays a string")
	require.Equal(t, map[string]any{"ref": "trip-planner", "hostRewrite": "manual"}, document.Spec.Upstream,
		"a complete spec.upstream override replaces the templated url")
	require.Len(t, document.Spec.A2A.OperationConfigs.Transports, 1)
	require.Equal(t, "api-key-auth", document.Spec.A2A.OperationConfigs.Policies[0]["name"],
		"a nested override sits beside the templated transports")
}

// TestCanonicalResourceTemplates keeps the template catalogue limited to the supported resource
// kinds.
func TestCanonicalResourceTemplates(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)

	root := filepath.Join(filepath.Dir(source), "..", "..", "resources", "templates")
	// Platform Gateway templates and the API Portal organization manifest own the
	// apiVersion, kind, metadata and spec resource envelope.
	gatewayKinds := map[string]string{
		"agent.yaml":                   "Agent",
		"api-portal-agent.yaml":        "Agent",
		"api-portal-organization.yaml": "Organization",
		"budget.yaml":                  "Budget",
		"backend.yaml":                 "Backend",
		"graphql-api.yaml":             "GraphQLApi",
		"llm-provider-template.yaml":   "LlmProviderTemplate",
		"llm-provider.yaml":            "LlmProvider",
		"llm-proxy.yaml":               "LlmProxy",
		"mcp.yaml":                     "Mcp",
		"model-endpoint.yaml":          "ModelEndpoint",
		"model.yaml":                   "Model",
		"rest-api.yaml":                "RestApi",
		"subscription.yaml":            "Subscription",
	}
	// Control-plane and API Portal templates are publisher-API payloads, which carry no gateway
	// envelope. Each names the payload block that identifies the resource.
	controlPlaneBlocks := map[string]string{
		"agent-proxy.yaml":              "a2a",
		"api-portal-api.yaml":           "endPoints",
		"llm-provider-cp.yaml":          "upstream",
		"llm-provider-template-cp.yaml": "metadata",
		"rest-api-cp.yaml":              "upstream",
	}
	// Control-plane payloads without a protocol block name the fields every request carries.
	controlPlaneFields := map[string][]string{
		"service-account.yaml": {"displayName", "roles"},
	}

	paths, err := filepath.Glob(filepath.Join(root, "*.yaml"))
	require.NoError(t, err)
	require.Len(t, paths, len(gatewayKinds)+len(controlPlaneBlocks)+len(controlPlaneFields))
	for _, path := range paths {
		name := filepath.Base(path)
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		var document map[string]any
		require.NoError(t, yaml.Unmarshal(content, &document))

		if fields, isControlPlane := controlPlaneFields[name]; isControlPlane {
			for _, envelope := range []string{"apiVersion", "kind", "metadata", "spec"} {
				require.NotContains(t, document, envelope, "control-plane template %q must not carry a gateway envelope", name)
			}
			require.Len(t, document, len(fields), "template %q", name)
			for _, field := range fields {
				require.Contains(t, document, field, "template %q", name)
			}
			continue
		}

		if blockName, isControlPlane := controlPlaneBlocks[name]; isControlPlane {
			if name == "agent-proxy.yaml" {
				require.Equal(t, "a2a", document["protocol"], "template %q", name)
			}
			for _, envelope := range []string{"apiVersion", "kind", "metadata", "spec"} {
				if envelope == blockName {
					// The payload's own block, such as an LLM provider template's metadata.
					continue
				}
				require.NotContains(t, document, envelope, "control-plane template %q must not carry a gateway envelope", name)
			}
			block, ok := document[blockName].(map[string]any)
			require.True(t, ok, "template %q must define its %q block", name, blockName)
			require.NotEmpty(t, block, "template %q", name)
			continue
		}

		expectedKind, expected := gatewayKinds[name]
		require.Truef(t, expected, "unexpected canonical template %q", name)
		require.Equal(t, expectedKind, document["kind"], "template %q", name)
		require.NotEmpty(t, document["apiVersion"], "template %q", name)
		require.NotEmpty(t, document["metadata"], "template %q", name)
		spec, ok := document["spec"].(map[string]any)
		require.True(t, ok, "template %q must define a spec mapping", name)
		require.NotNil(t, spec, "template %q", name)
	}
}

func templateTable(values ...string) *godog.Table {
	rows := make([][]string, 0, len(values)/2)
	for i := 0; i < len(values); i += 2 {
		rows = append(rows, []string{values[i], values[i+1]})
	}
	return tableFromRows(rows...)
}

func tableFromRows(rows ...[]string) *godog.Table {
	payload := struct {
		Rows []struct {
			Cells []struct {
				Value string `json:"value"`
			} `json:"cells"`
		} `json:"rows"`
	}{}
	for _, row := range rows {
		encodedRow := struct {
			Cells []struct {
				Value string `json:"value"`
			} `json:"cells"`
		}{Cells: make([]struct {
			Value string `json:"value"`
		}, len(row))}
		for i, value := range row {
			encodedRow.Cells[i].Value = value
		}
		payload.Rows = append(payload.Rows, encodedRow)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(fmt.Sprintf("marshal table fixture: %v", err))
	}
	return tableFromJSON(string(raw))
}

func tableFromJSON(raw string) *godog.Table {
	var table godog.Table
	if err := json.Unmarshal([]byte(raw), &table); err != nil {
		panic(fmt.Sprintf("unmarshal table fixture: %v", err))
	}
	return &table
}

const canonicalProxyTemplate = `
apiVersion: ${VALUE:apiVersion}
kind: LlmProxy
metadata:
  name: ${VALUE:name}
spec:
  displayName: ${VALUE:displayName}
  version: ${VALUE:version}
  context: ${VALUE:context}
  provider:
    id: ${VALUE:provider.id}
`

func TestResourceTemplatePath(t *testing.T) {
	root := t.TempDir()
	path, err := ResourceTemplatePath(root, "resources/templates/custom.yaml")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "resources/templates/custom.yaml"), path)

	for _, name := range []string{"", "   ", "/tmp/agent.yaml", "..", "../agent.yaml", "resources/../../agent.yaml"} {
		_, err := ResourceTemplatePath(root, name)
		require.Error(t, err, "name %q", name)
	}
	_, err = ResourceTemplatePath("", "resources/templates/agent-proxy.yaml")
	require.ErrorContains(t, err, "root is not configured")

	outside := filepath.Join(t.TempDir(), "outside.yaml")
	require.NoError(t, os.WriteFile(outside, []byte("protocol: a2a\n"), 0o600))
	link := filepath.Join(root, "resources", "templates", "link.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(t, os.Symlink(outside, link))
	_, err = ResourceTemplatePath(root, "resources/templates/link.yaml")
	require.ErrorContains(t, err, "escapes")
}

// TestYAMLToJSONKeepsTypedScalars ensures scalars keep the types YAML resolved.
func TestYAMLToJSONKeepsTypedScalars(t *testing.T) {
	got, err := YAMLToJSON([]byte("protocol: a2a\na2a:\n  protocolVersion: \"1.0\"\n  operationConfigs:\n    transports:\n      - protocolBinding: JSONRPC\nrewriteUrls: false\n"))
	require.NoError(t, err)
	require.JSONEq(t, `{"protocol":"a2a","a2a":{"protocolVersion":"1.0","operationConfigs":{"transports":[{"protocolBinding":"JSONRPC"}]}},"rewriteUrls":false}`, string(got))

	for _, document := range []string{"", "- a\n- b\n", "just a scalar\n", "a: [\n"} {
		_, err := YAMLToJSON([]byte(document))
		require.Error(t, err, document)
	}
}

// TestRenderResourceTemplateJSON covers rendering a template to JSON and its failure cases.
func TestRenderResourceTemplateJSON(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "resources", "templates")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "custom.yaml"),
		[]byte("id: ${VALUE:id}\nversion: v1.0\nendPoints:\n  productionURL: https://a.invalid\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "list.yaml"), []byte("- ${VALUE:id}\n"), 0o600))
	ctx := context.Background()

	got, err := RenderResourceTemplateJSON(ctx, root, "resources/templates/custom.yaml",
		templateTable("id", "api-1", "endPoints.sandboxURL", "https://b.invalid", "tags", `["one"]`))
	require.NoError(t, err)
	require.JSONEq(t, `{"id":"api-1","version":"v1.0","tags":["one"],
		"endPoints":{"productionURL":"https://a.invalid","sandboxURL":"https://b.invalid"}}`, string(got))

	for name, tc := range map[string]struct {
		root, template string
		table          *godog.Table
	}{
		"missing value":    {root, "resources/templates/custom.yaml", templateTable("other", "x")},
		"nil table":        {root, "resources/templates/custom.yaml", nil},
		"missing template": {root, "resources/templates/absent.yaml", templateTable("id", "x")},
		"not a mapping":    {root, "resources/templates/list.yaml", templateTable("id", "x")},
		"empty root":       {"", "resources/templates/custom.yaml", templateTable("id", "x")},
		"escaping path":    {root, "../custom.yaml", templateTable("id", "x")},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := RenderResourceTemplateJSON(ctx, tc.root, tc.template, tc.table)
			require.Error(t, err)
		})
	}
}

func TestResourceTemplatePathFallsBackToTheShippedTemplate(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	root := t.TempDir()
	own := filepath.Join(root, "resources", "templates", "rest-api.yaml")

	shipped, err := ResourceTemplatePath(root, "resources/templates/rest-api.yaml")
	require.NoError(t, err)
	require.NotEqual(t, own, shipped)
	content, err := os.ReadFile(shipped)
	require.NoError(t, err)
	require.Contains(t, string(content), "kind: RestApi")

	require.NoError(t, os.MkdirAll(filepath.Dir(own), 0o755))
	require.NoError(t, os.WriteFile(own, []byte("kind: Own\n"), 0o600))
	path, err := ResourceTemplatePath(root, "resources/templates/rest-api.yaml")
	require.NoError(t, err)
	require.Equal(t, own, path, "the root's own template wins")

	for _, name := range []string{"resources/templates/not-shipped.yaml", "resources/fixtures/rest-api.yaml"} {
		path, err := ResourceTemplatePath(root, name)
		require.NoError(t, err, name)
		require.Equal(t, filepath.Join(root, filepath.FromSlash(name)), path, "only a shipped template falls back")
	}
}

func TestCanonicalAgentProxyTemplateRendersTheContractPayload(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)
	path := filepath.Join(filepath.Dir(source), "..", "..", "resources", "templates", "agent-proxy.yaml")
	template, err := os.ReadFile(path)
	require.NoError(t, err)

	render := func(t *testing.T, values ...string) map[string]any {
		t.Helper()
		definition, err := RenderResourceTemplate(context.Background(), "resources/templates/agent-proxy.yaml",
			template, templateTable(values...))
		require.NoError(t, err)
		var document map[string]any
		require.NoError(t, yaml.Unmarshal([]byte(definition), &document))
		return document
	}
	required := []string{
		"displayName", "Agent",
		"projectId", "project",
		"context", "/agent",
		"upstreamUrl", "http://a2a-trip-planner:9099",
		"transports", `[{"protocolBinding":"JSONRPC","pathPrefix":"/"}]`,
	}

	minimal := render(t, required...)
	require.Equal(t, "a2a", minimal["protocol"])
	require.Equal(t, "v1.0", minimal["version"])
	a2a := minimal["a2a"].(map[string]any)
	require.Equal(t, "1.0", a2a["protocolVersion"], "the protocol version must stay a string, not the number 1")
	operationConfigs := a2a["operationConfigs"].(map[string]any)
	require.Len(t, operationConfigs["transports"], 1)
	require.Equal(t, "http://a2a-trip-planner:9099", minimal["upstream"].(map[string]any)["main"].(map[string]any)["url"])
	for _, optional := range []string{"id", "description", "vhost", "resilience", "associatedGateways"} {
		require.NotContains(t, minimal, optional, "an unsupplied optional field must stay absent")
	}
	require.NotContains(t, a2a, "agentCard")
	require.NotContains(t, operationConfigs, "policies", "an unsupplied optional field must stay absent")
	require.NotContains(t, operationConfigs, "operations", "an unsupplied optional field must stay absent")

	full := render(t, append(required,
		"id", "agent-handle",
		"upstream.main.auth", `{"type":"api-key","header":"X-Key","value":"{{ secret \"handle\" }}"}`,
		"a2a.agentCard", `{"public":{"mode":"passthrough","rewriteUrls":false}}`,
		"a2a.operationConfigs.policies", `[{"name":"api-key-auth","version":"v1"}]`,
	)...)
	require.Equal(t, "agent-handle", full["id"])
	auth := full["upstream"].(map[string]any)["main"].(map[string]any)["auth"].(map[string]any)
	require.Equal(t, `{{ secret "handle" }}`, auth["value"])
	card := full["a2a"].(map[string]any)["agentCard"].(map[string]any)["public"].(map[string]any)
	require.Equal(t, false, card["rewriteUrls"], "an explicit false must survive rendering")
	fullOperationConfigs := full["a2a"].(map[string]any)["operationConfigs"].(map[string]any)
	require.Len(t, fullOperationConfigs["transports"], 1,
		"a nested operationConfigs override sits beside the templated transports rather than replacing them")
	require.Equal(t, "api-key-auth", fullOperationConfigs["policies"].([]any)[0].(map[string]any)["name"])

	_, err = RenderResourceTemplate(context.Background(), "resources/templates/agent-proxy.yaml", template,
		templateTable("displayName", "Agent"))
	require.ErrorContains(t, err, "no value supplied")
}

func TestStoredJSONMarker(t *testing.T) {
	require.Equal(t, StoredJSONMarkerKey("value"), StoredJSONMarkerKey("<value>"))
	require.NotEqual(t, StoredJSONMarkerKey("value"), StoredJSONMarkerKey("other"))

	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner"))
	require.NoError(t, tcontext.Set(ctx, StoredJSONMarkerKey("value"), "false"))
	ForgetStoredJSON(ctx, "<value>")
	_, found := tcontext.Get(ctx, StoredJSONMarkerKey("value"))
	require.False(t, found)
	ForgetStoredJSON(ctx, "never-stored")
	ForgetStoredJSON(context.Background(), "value")
}
