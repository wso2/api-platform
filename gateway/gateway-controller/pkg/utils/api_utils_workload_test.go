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

package utils

import (
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIUtilsService_WorkloadAuth(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	var status atomic.Int32
	status.Store(http.StatusOK)
	var calls atomic.Int32
	var gotAuth, gotAPIKey atomic.Value
	server := newHTTPTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotAuth.Store(r.Header.Get("Authorization"))
		gotAPIKey.Store(r.Header.Get("api-key"))
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()

	svc := NewAPIUtilsService(PlatformAPIConfig{BaseURL: server.URL}, testHTTPClient(), logger)
	token := "tok-1"
	var refused atomic.Int32
	svc.SetWorkloadAuth(func() string { return token }, func() { refused.Add(1) })

	_, err := svc.FetchSubscriptionPlans()
	require.NoError(t, err)
	assert.Equal(t, "Bearer tok-1", gotAuth.Load())
	assert.Empty(t, gotAPIKey.Load(), "workload mode sends no api-key")
	assert.Zero(t, refused.Load())

	status.Store(http.StatusUnauthorized)
	_, err = svc.FetchSubscriptionPlans()
	require.Error(t, err)
	assert.Equal(t, int32(1), refused.Load(), "a 401 reports the refused token")

	token = ""
	before := calls.Load()
	_, err = svc.FetchSubscriptionPlans()
	require.ErrorIs(t, err, ErrNoWorkloadToken)
	assert.Equal(t, before, calls.Load(), "nothing is sent without a token")
}
