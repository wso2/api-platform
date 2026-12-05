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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	management "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"gopkg.in/yaml.v3"
)

const (
	// apimMaxResponseBytes bounds every APIM response body read by the sync helpers.
	apimMaxResponseBytes = 8 << 20

	apimLifeCyclePublished = "PUBLISHED"
)

// APIMHTTPError is returned when APIM answers a sync call with a non-success status.
type APIMHTTPError struct {
	Operation  string
	StatusCode int
	Body       string
}

func (e *APIMHTTPError) Error() string {
	return fmt.Sprintf("%s returned status %d: %s", e.Operation, e.StatusCode, e.Body)
}

func newAPIMHTTPError(operation string, statusCode int, body []byte) *APIMHTTPError {
	return &APIMHTTPError{Operation: operation, StatusCode: statusCode, Body: string(body)}
}

// LocalExportError marks a failure found while building the export, before any APIM
// call. The same manifest produces the same failure every time, so it is permanent.
type LocalExportError struct {
	Err error
}

func (e *LocalExportError) Error() string { return e.Err.Error() }
func (e *LocalExportError) Unwrap() error { return e.Err }

// PermanentSyncError marks a sync failure that is decided locally and cannot clear by
// retrying until the API is changed (for example a second version change while the
// previous one is unresolved).
type PermanentSyncError struct {
	Err error
}

func (e *PermanentSyncError) Error() string { return e.Err.Error() }
func (e *PermanentSyncError) Unwrap() error { return e.Err }

// IsPermanentAPIMError reports whether retrying cannot help until the API itself is
// changed: APIM answered 400, 409 or 422, the export failed locally, or the sync itself rejected the change. Everything else
// (401, 403, 404, 408, 429, 5xx, network and token errors) may clear by itself and is
// treated as transient.
func IsPermanentAPIMError(err error) bool {
	if err == nil {
		return false
	}
	var local *LocalExportError
	if errors.As(err, &local) {
		return true
	}
	var permanent *PermanentSyncError
	if errors.As(err, &permanent) {
		return true
	}
	var httpErr *APIMHTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.StatusCode {
		case http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity:
			return true
		}
	}
	return false
}

// IsAPIMStatus reports whether err is an APIM response with the given status code.
func IsAPIMStatus(err error, statusCode int) bool {
	var httpErr *APIMHTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == statusCode
}

// readAPIMResponse reads a response body of at most apimMaxResponseBytes. A larger body is
// an error (never a silently cut-off document), and a permanent one: retrying cannot make it smaller.
func readAPIMResponse(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, apimMaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > apimMaxResponseBytes {
		return nil, &PermanentSyncError{Err: fmt.Errorf("APIM response is larger than %d bytes", apimMaxResponseBytes)}
	}
	return body, nil
}

// APIMAPIInfo is the part of an APIM API record the sync needs.
type APIMAPIInfo struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Version         string `json:"version"`
	LifeCycleStatus string `json:"lifeCycleStatus"`
}

// apimRequest sends one authenticated request and returns the status and bounded body.
func apimRequest(apimConfig APIMConfig, httpClient *http.Client, method, url string, body []byte, operation string) (int, []byte, error) {
	tokenService := NewAPIMTokenService(apimConfig, httpClient)
	token, err := tokenService.getAccessToken()
	if err != nil {
		return 0, nil, fmt.Errorf("failed to get access token: %w", err)
	}

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), effectiveAPIMTimeout(apimConfig.Timeout))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return 0, nil, fmt.Errorf("failed to create %s request: %w", operation, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("failed to send %s request: %w", operation, err)
	}
	defer resp.Body.Close()

	respBody, err := readAPIMResponse(resp.Body)
	if err != nil {
		// An oversized error body must not hide the HTTP status: a 503 with a huge body is still a 503
		// and stays retryable. Only a document that is supposed to be read in full is rejected for its size.
		var tooLarge *PermanentSyncError
		if errors.As(err, &tooLarge) && (resp.StatusCode < 200 || resp.StatusCode > 299) {
			return resp.StatusCode, nil, nil
		}
		return 0, nil, fmt.Errorf("failed to read %s response: %w", operation, err)
	}
	return resp.StatusCode, respBody, nil
}

// FetchAPIInfoFromAPIM reads an API record from APIM. The sync uses its version to
// detect a version change; any failure (404 included) is returned as an error and the
// caller decides what it means.
func FetchAPIInfoFromAPIM(apimConfig APIMConfig, httpClient *http.Client, apiID string, logger *slog.Logger) (*APIMAPIInfo, error) {
	url := fmt.Sprintf(apimScheme+"%s"+apimAPIInfoPath, apimConfig.Host, apiID)
	logger.Info("Fetching API info from APIM", slog.String("api_id", apiID))

	status, body, err := apimRequest(apimConfig, httpClient, http.MethodGet, url, nil, "api info")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, newAPIMHTTPError("api info endpoint", status, body)
	}
	var info APIMAPIInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("failed to parse api info response: %w", err)
	}
	return &info, nil
}

// RetireAPIVersionInAPIM retires an APIM API version the gateway no longer serves:
// it undeploys the given revision from this gateway and deprecates the API only when
// it is PUBLISHED (any other lifecycle state is left alone). A 404 at any step means
// the work is already done, so the call is safe to repeat. An empty revisionID skips
// the undeploy (nothing is known to be deployed).
func RetireAPIVersionInAPIM(apimConfig APIMConfig, httpClient *http.Client, apiID, revisionID string, logger *slog.Logger) error {
	if revisionID != "" {
		if err := UndeployRevisionFromAPIM(apimConfig, httpClient, apiID, revisionID, logger); err != nil && !IsAPIMStatus(err, http.StatusNotFound) {
			return err
		}
	}

	info, err := FetchAPIInfoFromAPIM(apimConfig, httpClient, apiID, logger)
	if err != nil {
		if IsAPIMStatus(err, http.StatusNotFound) {
			return nil
		}
		return err
	}
	if !strings.EqualFold(info.LifeCycleStatus, apimLifeCyclePublished) {
		return nil
	}

	url := fmt.Sprintf(apimScheme+"%s"+apimChangeLifecyclePath, apimConfig.Host, apiID)
	logger.Info("Deprecating retired API version in APIM", slog.String("api_id", apiID))
	status, body, err := apimRequest(apimConfig, httpClient, http.MethodPost, url, nil, "change-lifecycle")
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return nil
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return newAPIMHTTPError("change-lifecycle", status, body)
	}
	return nil
}

// ExportedNameAndVersion returns the API name and version exactly as the export sends them to APIM.
func ExportedNameAndVersion(api *models.StoredConfig) (string, string, error) {
	return extractAPIMetadata(api.Configuration)
}

// ValidateExportable checks, without calling APIM, that the API can be exported: a
// name, a version and an upstream URL. Failures are *LocalExportError (permanent).
func ValidateExportable(api *models.StoredConfig) error {
	if api == nil {
		return &LocalExportError{Err: fmt.Errorf("API configuration is missing")}
	}
	name, version, err := extractAPIMetadata(api.Configuration)
	if err != nil {
		return &LocalExportError{Err: fmt.Errorf("failed to extract API metadata: %w", err)}
	}
	if strings.TrimSpace(name) == "" {
		return &LocalExportError{Err: fmt.Errorf("API name cannot be empty")}
	}
	if strings.TrimSpace(version) == "" {
		return &LocalExportError{Err: fmt.Errorf("API version cannot be empty")}
	}
	if extractUpstreamURL(api.Configuration) == "" {
		return &LocalExportError{Err: fmt.Errorf("no upstream URL configured for endpoint")}
	}
	return nil
}

// openAPIPathItemMethods are the keys of an OpenAPI path item that hold an operation.
var openAPIPathItemMethods = map[string]bool{
	"get": true, "put": true, "post": true, "delete": true,
	"options": true, "head": true, "patch": true, "trace": true,
}

// mergeSwaggerWithManifest rebuilds only the "paths" of the OpenAPI document APIM holds
// for the API so the operations match the manifest, and keeps everything else in that
// document as it is:
//   - an operation (path + method) still in the manifest keeps the definition APIM has;
//   - an operation only in the manifest is added from the locally generated definition;
//   - an operation no longer in the manifest is dropped (and a path left with no
//     operation is dropped), while path-level keys of a kept path survive.
//
// The stored document is returned unchanged when the manifest has no operations, when
// it is not an OpenAPI 3.x document, or when it cannot be parsed or written back.
func mergeSwaggerWithManifest(stored string, config interface{}) string {
	restAPI, ok := config.(management.RestAPI)
	if !ok || len(restAPI.Spec.Operations) == 0 {
		warnSwaggerNotMerged("the API has no operations")
		return stored
	}

	var doc map[string]interface{}
	if err := yaml.Unmarshal([]byte(stored), &doc); err != nil || doc == nil {
		warnSwaggerNotMerged("the stored definition could not be parsed")
		return stored
	}
	if !strings.HasPrefix(fmt.Sprint(doc["openapi"]), "3.") {
		warnSwaggerNotMerged("the stored definition is not an OpenAPI 3.x document")
		return stored
	}

	generated := buildOpenAPIPathsFromRestAPI(restAPI.Spec.Operations)
	existing, _ := doc["paths"].(map[string]interface{})

	merged := make(map[string]interface{}, len(generated))
	for path, genItem := range generated {
		genOps, _ := genItem.(map[string]interface{})
		existingItem, _ := existing[path].(map[string]interface{})

		item := make(map[string]interface{}, len(genOps))
		for key, value := range existingItem {
			if !openAPIPathItemMethods[strings.ToLower(key)] {
				item[key] = value // path-level parameters, summary, extensions
			}
		}
		for method, genOp := range genOps {
			if existingOp, found := existingItem[method]; found {
				item[method] = existingOp
			} else {
				item[method] = genOp
			}
		}
		merged[path] = item
	}
	doc["paths"] = merged

	out, err := yaml.Marshal(doc)
	if err != nil {
		warnSwaggerNotMerged("the merged definition could not be written")
		return stored
	}
	return string(out)
}

// warnSwaggerNotMerged logs that the definition APIM holds is sent back unchanged, so
// operations added or removed on the gateway do not show in APIM for this sync.
func warnSwaggerNotMerged(reason string) {
	slog.Default().Warn("Bottom-up sync: the APIM definition was kept as it is, operation changes were not applied to it",
		slog.String("reason", reason))
}
