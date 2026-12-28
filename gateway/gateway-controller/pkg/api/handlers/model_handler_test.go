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

package handlers

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// A duplicate model name is a conflict, answered 409, though it is also a validation failure; any other validation
// failure is 400.
func TestWriteModelWriteError(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"duplicate model name", fmt.Errorf("%w: %w: Model 'a' already serves model name 'gpt'", utils.ErrModelValidation,
			storage.ErrConflict), http.StatusConflict},
		{"invalid definition", fmt.Errorf("%w: 1 error(s)", utils.ErrModelValidation), http.StatusBadRequest},
		{"gateway fault", errors.New("database is down"), http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeModelWriteError(w, log, "create", tc.err)
			assert.Equal(t, tc.want, w.Code)
		})
	}
}
