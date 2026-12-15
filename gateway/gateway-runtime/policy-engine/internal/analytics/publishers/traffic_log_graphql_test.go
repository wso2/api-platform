/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package publishers

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
)

func graphqlEvent(props map[string]interface{}) *dto.Event {
	e := createBaseEvent()
	e.API.APIType = "GraphQLApi"
	e.Operation.APIMethod = "POST"
	e.Operation.APIResourceTemplate = "/graphql"
	e.Properties[graphqlAnalyticsProperty] = props
	return e
}

// A GraphQL call denied by an authorization policy: auth and decision work as on any
// route, and the graphql block names the operation without the query or variables.
func TestToTrafficLogEvent_GraphQLDeniedOperation(t *testing.T) {
	e := graphqlEvent(map[string]interface{}{
		"operationName": "AddBook",
		"operationType": "mutation",
		"requestType":   "operation",
		"transport":     "http",
		"variableCount": 2,
		"variableNames": []interface{}{"title", "author"},
		"isBatched":     false,
	})
	e.ProxyResponseCode = 403
	e.Properties[dto.PropKeyAuthUserID] = "alice"
	e.Properties[dto.PropKeyAuthType] = "jwt"
	e.Properties[dto.PropKeyAuthAuthorized] = "false"
	e.Properties[dto.PropKeyTerminalReason] = constants.TerminalReasonPolicyDenied
	e.Properties[dto.PropKeyDeniedByPolicy] = "opa-policy"
	e.Properties[dto.PropKeyDeniedPhase] = "request_body"

	raw, line := auditLine(t, e)

	assert.Equal(t, map[string]interface{}{
		"operationName": "AddBook", "operationType": "mutation", "requestType": "operation",
	}, obj(t, line["graphql"]))
	assert.Equal(t, "alice", obj(t, line["auth"])["subject"])
	assert.Equal(t, "opa-policy", obj(t, obj(t, line["decision"])["deniedBy"])["policy"])
	assert.NotContains(t, raw, "title", "variable names are not carried")
	assert.NotContains(t, raw, "variableCount")
}

func TestToTrafficLogEvent_GraphQLBlockShape(t *testing.T) {
	cases := []struct {
		name  string
		props interface{}
		want  map[string]interface{} // nil: no block
	}{
		{"absent", nil, nil},
		{"not a map", "graphql_request_properties", nil},
		{"empty map", map[string]interface{}{}, nil},
		{
			// prepareAnalyticEvent keeps the raw string when the properties did not parse.
			name:  "raw fallback is not carried",
			props: map[string]interface{}{"graphql_request_properties": `{"operationName":"x"}`},
		},
		{
			name:  "an operation name that is not a GraphQL Name is dropped",
			props: map[string]interface{}{"operationName": "alice@example.com { secret }", "operationType": "query"},
			want:  map[string]interface{}{"operationType": "query"},
		},
		{
			name:  "unknown operation and request types are dropped",
			props: map[string]interface{}{"operationName": "_Get1", "operationType": "drop table", "requestType": "x"},
			want:  map[string]interface{}{"operationName": "_Get1"},
		},
		{
			name:  "batched, with a response error",
			props: map[string]interface{}{"isBatched": true, "isError": true, "errorCount": 2, "errorCode": "FORBIDDEN"},
			want:  map[string]interface{}{"isBatched": true, "isError": true},
		},
		{
			name:  "introspection",
			props: map[string]interface{}{"operationType": "query", "requestType": "introspection", "isBatched": false, "isError": false},
			want:  map[string]interface{}{"operationType": "query", "requestType": "introspection", "isError": false},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := createBaseEvent()
			if tc.props != nil {
				e.Properties[graphqlAnalyticsProperty] = tc.props
			}
			_, line := auditLine(t, e)
			if tc.want == nil {
				assert.NotContains(t, line, "graphql")
				return
			}
			assert.Equal(t, tc.want, obj(t, line["graphql"]))
		})
	}
}

func TestIsGraphQLName(t *testing.T) {
	for _, ok := range []string{"A", "_", "getBooks", "Get_Books_2"} {
		assert.True(t, isGraphQLName(ok), ok)
	}
	for _, bad := range []string{"", "2Get", "get-books", "get books", "é", "q{x}"} {
		assert.False(t, isGraphQLName(bad), bad)
	}
}
