/*
 * Copyright (c) 2025, WSO2 LLC. (https://www.wso2.com).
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

package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/upstreamguard"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
	"github.com/wso2/api-platform/httpkit/httputil"
)

// Helper functions to convert values to pointers

func stringPtr(s string) *string {
	return &s
}

func timePtr(t time.Time) *time.Time {
	return &t
}

func uuidToOpenAPIUUID(id string) (*openapi_types.UUID, error) {
	parsedUUID, err := uuid.Parse(id)
	if err != nil {
		return nil, err
	}
	openapiUUID := openapi_types.UUID(parsedUUID)
	return &openapiUUID, nil
}

// convertHandleToUUID converts a handle string to an OpenAPI UUID pointer
// Returns nil if the conversion fails (should not happen in normal operation)
func convertHandleToUUID(handle string) *openapi_types.UUID {
	uuid, err := uuidToOpenAPIUUID(handle)
	if err != nil {
		return nil
	}
	return uuid
}

func statusPtr(s string) *string {
	return &s
}

func intPtr(i int) *int {
	return &i
}

// mapRenderError checks whether err wraps a *templateengine.RenderError and, if so,
// writes a 400 response with a user-friendly message and returns true. A secret
// store outage is not a problem with the request: it gets a 503 with
// Retry-After so the client retries instead of changing the artifact.
// operation is used for metrics labelling (e.g. "create", "update").
// Returns false when err is not a RenderError, allowing the caller to proceed.
func mapRenderError(w http.ResponseWriter, operation string, err error) bool {
	if errors.Is(err, vault.ErrUnavailable) {
		metrics.ValidationErrorsTotal.WithLabelValues(operation, "secret_store_unavailable").Inc()
		w.Header().Set("Retry-After", "10")
		httputil.WriteJSON(w, http.StatusServiceUnavailable, api.ErrorResponse{
			Status:  "error",
			Message: "A secret store the configuration references is temporarily unavailable. Retry the request later.",
		})
		return true
	}
	var renderErr *templateengine.RenderError
	if !errors.As(err, &renderErr) {
		return false
	}
	metrics.ValidationErrorsTotal.WithLabelValues(operation, "render_failed").Inc()
	var secretErr *funcs.SecretError
	if errors.As(renderErr, &secretErr) {
		message := secretErr.Error()
		if vault.IsExternalRef(secretErr.Key) {
			message = "Failed to resolve an external secret."
			if errors.Is(secretErr, vault.ErrAccessDenied) {
				message = vault.ErrAccessDenied.Error()
			}
		}
		httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{
			Status:  "error",
			Message: message,
		})
		return true
	}
	if upstreamguard.IsRefused(renderErr) {
		// Fixed message plus the refused field only: never the URL, its host's
		// addresses, or which rule refused it.
		field := upstreamguard.RefusedFieldPath(renderErr)
		detail := "This URL is not permitted."
		httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{
			Status:  "error",
			Message: "An upstream or policy URL is not permitted by the gateway's network access control.",
			Errors:  &[]api.ValidationError{{Field: &field, Message: &detail}},
		})
		return true
	}
	var envErr *funcs.EnvAccessError
	if errors.As(renderErr, &envErr) {
		// Fixed message only: renderErr.Cause carries the config handle and
		// template text, and the requested variable name is not echoed back.
		httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{
			Status:  "error",
			Message: envErr.Error(),
		})
		return true
	}
	var tmplParseErr *templateengine.TemplateParseError
	if errors.As(renderErr, &tmplParseErr) {
		httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{
			Status:  "error",
			Message: tmplParseErr.Error(),
		})
		return true
	}
	httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{
		Status:  "error",
		Message: fmt.Sprintf("Failed to render configuration: %v", renderErr.Cause),
	})
	return true
}
