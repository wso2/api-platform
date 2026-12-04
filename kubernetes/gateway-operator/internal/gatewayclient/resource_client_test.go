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

package gatewayclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestDeleteResourceKeepsTheRefusalBody covers a delete the gateway refuses: the
// error keeps the gateway's body, so the operator can say which APIs block it.
func TestDeleteResourceKeepsTheRefusalBody(t *testing.T) {
	const refusal = `{"status":"error","message":"client-CA authority 'partner-b' is named by a deployed API; remove those references first",` +
		`"errors":[{"field":"spec.policies[0].params.accept[0].ca","message":"referenced by API 'multi'"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodDelete, r.Method)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(refusal))
	}))
	t.Cleanup(srv.Close)

	err := DeleteResource(context.Background(), srv.URL, ManagementAPIBasePath+"/certificates", "cert-id", nil)
	var refused *NonRetryableError
	require.True(t, errors.As(err, &refused))
	require.Equal(t, http.StatusConflict, refused.StatusCode)
	require.JSONEq(t, refusal, string(refused.Body))
}
