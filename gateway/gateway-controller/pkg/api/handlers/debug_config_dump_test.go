/*
 * Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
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

package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adminapi "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/admin"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

func TestDebugConfigDump(t *testing.T) {
	const credential = "super-secret-upstream-key"
	server := createTestAPIServer()
	require.Equal(t, http.StatusCreated, postAgent(t, server, agentArtifactYAML).Code)
	stored, err := server.db.GetConfigByKindAndHandle(models.KindAgent, "weather-agent-v1-0")
	require.NoError(t, err)
	require.NoError(t, server.store.Add(stored))

	masked, err := server.DebugConfigDump(false)
	require.NoError(t, err)
	assert.True(t, json.Valid(masked))
	assert.Contains(t, string(masked), "weather-agent-v1-0")
	assert.NotContains(t, string(masked), credential)

	shown, err := server.DebugConfigDump(true)
	require.NoError(t, err)
	assert.Contains(t, string(shown), credential, "showValues shows a value that is not a known secret")

	// A value that came from a secret is never shown.
	stored.SensitiveValues = []string{credential}
	require.NoError(t, server.store.Update(stored))
	redacted, err := server.DebugConfigDump(true)
	require.NoError(t, err)
	assert.NotContains(t, string(redacted), credential)
}

// Masking rewrites a URL, which must not hide a secret in it from the redaction.
func TestDebugConfigDump_SecretInAURL(t *testing.T) {
	const prefix, suffix = "https://hooks.example.com/", "/in"
	for _, part := range []string{"plain-s3cret", "s3cret with space", "{s3cret}|42", "left?s3cret", "left#s3cret"} {
		url := prefix + part + suffix
		for secret, want := range map[string]string{
			part: prefix + "***REDACTED***" + suffix,
			url:  `"url":"***`, // the secret is the whole URL
		} {
			server := createTestAPIServer()
			config := api.RestAPI{Metadata: api.Metadata{Name: "hooks"}}
			config.Spec.Upstream.Main.Url = &url
			require.NoError(t, server.store.Add(&models.StoredConfig{
				UUID: "hooks-uuid", Handle: "hooks", Kind: "RestApi", Configuration: config, SensitiveValues: []string{secret},
			}))

			for _, showValues := range []bool{false, true} {
				dump, err := server.DebugConfigDump(showValues)
				require.NoError(t, err)
				assert.Contains(t, string(dump), want, "secret %q, showValues %v", secret, showValues)
			}
		}
	}
}

func TestMaskConfigDump(t *testing.T) {
	const before = `{
		"kind": "RestApi",
		"metadata": {"name": "orders", "labels": {"team": "checkout"}, "annotations": {"last-applied": "s3cret"}},
		"spec": {
			"context": "/orders",
			"upstream": {"main": {
				"url": "https://user:s3cret@example.com/v1?key=s3cret",
				"auth": {"type": "api-key", "header": "x-key", "value": "s3cret", "policyParams": {"bearerToken": "s3cret"}},
				"notInTheSchema": "s3cret"
			}},
			"resilience": {"timeout": "30s"},
			"operations": [{
				"method": "GET",
				"path": "/items",
				"match": {
					"path": {"type": "Exact", "value": "/items"},
					"headers": [{"name": "x-tenant", "type": "Exact", "value": "s3cret"}]
				},
				"policies": [{
					"name": "rate-limit", "version": "v1",
					"executionCondition": "request.headers['x'] == 's3cret'",
					"params": {"name": "s3cret", "pin": 1234, "on": true, "empty": "", "none": null, "list": ["s3cret"]}
				}]
			}]
		}
	}`
	const after = `{
		"kind": "RestApi",
		"metadata": {"name": "orders", "labels": {"team": "checkout"}, "annotations": {"last-applied": "***"}},
		"spec": {
			"context": "/orders",
			"upstream": {"main": {
				"url": "https://example.com/v1?***",
				"auth": {"type": "api-key", "header": "x-key", "value": "***", "policyParams": {"bearerToken": "***"}},
				"notInTheSchema": "***"
			}},
			"resilience": {"timeout": "30s"},
			"operations": [{
				"method": "GET",
				"path": "/items",
				"match": {
					"path": {"type": "Exact", "value": "/items"},
					"headers": [{"name": "x-tenant", "type": "Exact", "value": "***"}]
				},
				"policies": [{
					"name": "rate-limit", "version": "v1",
					"executionCondition": "***",
					"params": {"name": "***", "pin": "***", "on": "***", "empty": "", "none": null, "list": ["***"]}
				}]
			}]
		}
	}`
	parse := func(text string) *map[string]any {
		var configuration map[string]any
		require.NoError(t, json.Unmarshal([]byte(text), &configuration))
		return &configuration
	}
	artifact, budget := parse(before), parse(`{"kind": "Budget", "metadata": {"labels": ["finance"]}, "spec": {"filters": [{"type": "cel", "expression": "s3cret"}], "limit": {"amount": "10.00", "blockAt": 90}}}`)

	maskConfigDump(&adminapi.ConfigDumpResponse{
		Apis:    &[]adminapi.ConfigDumpAPIItem{{Configuration: artifact}, {}},
		Budgets: &[]adminapi.ConfigDumpBudgetItem{{Configuration: budget}},
	}, nil)

	assert.Equal(t, parse(after), artifact)
	assert.Equal(t, parse(`{"kind": "Budget", "metadata": {"labels": ["finance"]}, "spec": {"filters": [{"type": "cel", "expression": "***"}], "limit": {"amount": "10.00", "blockAt": 90}}}`), budget)
}
