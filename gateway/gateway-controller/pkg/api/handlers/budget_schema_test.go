/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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
	"path/filepath"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/require"
)

// budgetSchema loads a schema of the published management API, the document the docs and
// the generated types come from.
func budgetSchema(t *testing.T, name string) *openapi3.Schema {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile(filepath.Join("..", "..", "..", "api", "management-openapi.yaml"))
	require.NoError(t, err)
	ref := doc.Components.Schemas[name]
	require.NotNil(t, ref, "schema %s", name)
	return ref.Value
}

func decodeJSON(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var v map[string]any
	require.NoError(t, json.Unmarshal(body, &v))
	return v
}

// Every budget response carries status. A response that the published Budget schema
// rejects is not a response its own API contract describes.
func TestBudgetResponseValidatesAgainstTheBudgetSchema(t *testing.T) {
	server := newBudgetTestServer(t)
	created := postBudget(server, testBudgetBody)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	got := budgetRequest(server, http.MethodGet, "research-team-monthly", "")
	require.Equal(t, http.StatusOK, got.Code, got.Body.String())

	schema := budgetSchema(t, "Budget")
	for name, body := range map[string][]byte{"create": created.Body.Bytes(), "get": got.Body.Bytes()} {
		resp := decodeJSON(t, body)
		require.Contains(t, resp, "status", name)
		require.NoError(t, schema.VisitJSON(resp, openapi3.VisitAsResponse()), name)
	}
}

// A request still rejects a field it does not define, status included: only the response
// has status.
func TestBudgetRequestSchemaRejectsUnknownFields(t *testing.T) {
	schema := budgetSchema(t, "BudgetRequest")
	request := decodeJSON(t, []byte(testBudgetBody))
	require.NoError(t, schema.VisitJSON(request), "the request itself is valid")

	for _, field := range []string{"status", "extra"} {
		withField := decodeJSON(t, []byte(testBudgetBody))
		withField[field] = map[string]any{"id": "x"}
		require.Error(t, schema.VisitJSON(withField), field)
	}
}
