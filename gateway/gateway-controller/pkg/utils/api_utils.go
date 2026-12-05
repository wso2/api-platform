/*
 * Copyright (c) 2025-2026, Choreo Labs LLC. (https://choreolabs.com).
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

package utils

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	commonconstants "github.com/wso2/api-platform/common/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"gopkg.in/yaml.v3"
)

// ErrDeploymentSyncNotSupported is returned by FetchControlPlaneDeployments when the
// control plane answers GET /deployments with 404.
var ErrDeploymentSyncNotSupported = errors.New("control plane does not support deployment sync")

// defaultMaxResponseBytes is the fallback ceiling applied to response bodies
// read from the platform-API when PlatformAPIConfig.MaxResponseBytes is unset.
const defaultMaxResponseBytes = 50 << 20 // 50 MiB

// PlatformAPIConfig contains configuration for fetching API definitions
type PlatformAPIConfig struct {
	BaseURL            string        // Base URL for API requests
	Token              string        // Authentication token
	InsecureSkipVerify bool          // Skip TLS verification
	Timeout            time.Duration // Request timeout
	MaxResponseBytes   int64         // Maximum bytes read from a single response body
}

// APIUtilsService provides utilities for API operations
type APIUtilsService struct {
	mu          sync.RWMutex
	config      PlatformAPIConfig
	logger      *slog.Logger
	client      *http.Client
	cachedToken string    // Cached OAuth2 access token
	tokenExpiry time.Time // Token expiry time
	// OAuth2 credentials for dynamic token generation
	ClientID     string // OAuth2 client ID
	ClientSecret string // OAuth2 client secret
	Username     string // Resource owner username
	Password     string // Resource owner password
	TokenURL     string // Token endpoint URL
}

// NewAPIUtilsService creates a new API utilities service. httpClient is the single shared
// outbound *http.Client for this process (built once in cmd/controller/main.go and injected
// by every caller), reused here rather than each service building its own.
func NewAPIUtilsService(config PlatformAPIConfig, httpClient *http.Client, logger *slog.Logger) *APIUtilsService {
	// Set default timeout if not provided
	if config.Timeout == 0 {
		config.Timeout = 30 * time.Second
	}
	if config.MaxResponseBytes <= 0 {
		config.MaxResponseBytes = defaultMaxResponseBytes
	}
	if config.InsecureSkipVerify {
		logger.Warn("TLS certificate verification disabled for API utils (insecure_skip_verify=true)")
	}

	return &APIUtilsService{
		config: config,
		logger: logger,
		client: httpClient,
	}
}

// SetBaseURL updates the base URL used for API requests.
// This is used to update the URL after gateway path discovery.
func (s *APIUtilsService) SetBaseURL(baseURL string) {
	s.mu.Lock()
	s.config.BaseURL = baseURL
	s.mu.Unlock()
	s.logger.Debug("Updated API utils service base URL",
		slog.String("base_url", baseURL),
	)
}

// getBaseURL returns the current base URL in a thread-safe manner.
func (s *APIUtilsService) getBaseURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.config.BaseURL
}

// FetchAPIDefinition downloads the API definition as a zip file from the control plane
func (s *APIUtilsService) FetchAPIDefinition(apiID string) ([]byte, error) {
	// Construct the API URL by appending the resource path
	apiURL := s.getBaseURL() + "/apis/" + apiID

	s.logger.Info("Fetching API definition",
		slog.String("api_id", apiID),
		slog.String("url", apiURL),
	)

	// Create request
	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Add authentication header
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/zip")

	// Make request
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch API definition: %w", err)
	}
	defer resp.Body.Close()

	// Check response status
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("API request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	// Read response body
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	s.logger.Info("Successfully fetched API definition",
		slog.String("api_id", apiID),
		slog.Int("size_bytes", len(bodyBytes)),
	)

	return bodyBytes, nil
}

// FetchLLMProviderDefinition downloads the LLM provider definition as a zip file from the control plane
func (s *APIUtilsService) FetchLLMProviderDefinition(providerID string) ([]byte, error) {
	// Construct the LLM provider URL by appending the resource path
	providerURL := s.getBaseURL() + "/llm-providers/" + providerID

	s.logger.Info("Fetching LLM provider definition",
		slog.String("provider_id", providerID),
		slog.String("url", providerURL),
	)

	// Create request
	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", providerURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Add authentication header
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/zip")

	// Make request
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch LLM provider definition: %w", err)
	}
	defer resp.Body.Close()

	// Check response status
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("LLM provider request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	// Read response body
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	s.logger.Info("Successfully fetched LLM provider definition",
		slog.String("provider_id", providerID),
		slog.Int("size_bytes", len(bodyBytes)),
	)

	return bodyBytes, nil
}

// FetchLLMProxyDefinition downloads the LLM proxy definition as a zip file from the control plane
func (s *APIUtilsService) FetchLLMProxyDefinition(proxyID string) ([]byte, error) {
	// Construct the LLM proxy URL by appending the resource path
	proxyURL := s.getBaseURL() + "/llm-proxies/" + proxyID

	s.logger.Info("Fetching LLM proxy definition",
		slog.String("proxy_id", proxyID),
		slog.String("url", proxyURL),
	)

	// Create request
	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", proxyURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Add authentication header
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/zip")

	// Make request
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch LLM proxy definition: %w", err)
	}
	defer resp.Body.Close()

	// Check response status
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("LLM proxy request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	// Read response body
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	s.logger.Info("Successfully fetched LLM proxy definition",
		slog.String("proxy_id", proxyID),
		slog.Int("size_bytes", len(bodyBytes)),
	)

	return bodyBytes, nil
}

// FetchSubscriptionsForAPI fetches subscriptions for the given API from the control plane.
func (s *APIUtilsService) FetchSubscriptionsForAPI(apiID string) ([]models.Subscription, error) {
	subURL := s.getBaseURL() + "/apis/" + apiID + "/subscriptions"

	s.logger.Info("Fetching subscriptions for API",
		slog.String("api_id", apiID),
		slog.String("url", subURL),
	)

	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", subURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create subscriptions request: %w", err)
	}
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch subscriptions: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("subscriptions request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var subs []models.Subscription
	if err := json.NewDecoder(resp.Body).Decode(&subs); err != nil {
		return nil, fmt.Errorf("failed to decode subscriptions response: %w", err)
	}

	s.logger.Info("Successfully fetched subscriptions for API",
		slog.String("api_id", apiID),
		slog.Int("count", len(subs)),
	)

	return subs, nil
}

// controlPlaneAPIKey is the API key response from the control plane REST API.
// The APIKeyHashes field holds a map of hash algorithm → hash value (e.g. {"sha256": "abc123..."}).
type controlPlaneAPIKey struct {
	ETag          string            `json:"etag"`
	UUID          string            `json:"uuid"`
	Name          string            `json:"name"`
	MaskedAPIKey  string            `json:"maskedApiKey"`
	APIKeyHashes  map[string]string `json:"apiKeyHashes"`
	ArtifactUUID  string            `json:"artifactUuid"`
	Status        string            `json:"status"`
	CreatedAt     time.Time         `json:"createdAt"`
	CreatedBy     string            `json:"createdBy"`
	UpdatedAt     time.Time         `json:"updatedAt"`
	ExpiresAt     *time.Time        `json:"expiresAt"`
	Source        string            `json:"source"`
	ExternalRefId *string           `json:"externalRefId"`
	Issuer        *string           `json:"issuer,omitempty"`
}

// FetchAPIKeysByKind fetches all API keys for the given artifact kind from the control plane.
// Supported kinds: KindLlmProvider, KindLlmProxy, KindRestApi, KindWebSubApi, KindWebBrokerApi,
// KindAgent, KindGraphQLApi, KindModel. KindAgent selects the gateway-internal /agents/api-keys route, which the control
// plane serves for its AgentProxy kind — the gateway's Agent vocabulary crosses the boundary here.
// When issuer is non-empty it is appended as a query parameter so the server returns
// only keys matching that issuer; an empty issuer fetches all keys for the kind.
// Only active keys that carry a sha256 hash are returned; others are skipped.
func (s *APIUtilsService) FetchAPIKeysByKind(artifactKind, issuer string) ([]models.APIKey, error) {
	baseURL := s.getBaseURL()
	var path string
	switch artifactKind {
	case models.KindLlmProvider:
		path = "/llm-providers/api-keys"
	case models.KindLlmProxy:
		path = "/llm-proxies/api-keys"
	case models.KindRestApi:
		path = "/apis/api-keys"
	case models.KindWebSubApi:
		path = "/websub-apis/api-keys"
	case models.KindWebBrokerApi:
		path = "/webbroker-apis/api-keys"
	case models.KindAgent:
		path = "/agents/api-keys"
	case models.KindGraphQLApi:
		path = "/graphql-apis/api-keys"
	case models.KindModel:
		path = "/models/api-keys"
	case models.KindModelEndpoint:
		path = "/model-endpoints/api-keys"
	case models.KindSoapApi:
		path = "/soap-apis/api-keys"
	default:
		return nil, fmt.Errorf("unsupported artifact kind for API key fetch: %s", artifactKind)
	}

	endpoint := baseURL + path
	if issuer != "" {
		params := url.Values{}
		params.Set("issuer", issuer)
		endpoint += "?" + params.Encode()
	}

	s.logger.Info("Fetching API keys by kind",
		slog.String("kind", artifactKind),
		slog.Bool("issuer_filtered", issuer != ""),
	)

	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create API keys request: %w", err)
	}
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch API keys: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("API keys request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var cpKeys []controlPlaneAPIKey
	if err := json.NewDecoder(resp.Body).Decode(&cpKeys); err != nil {
		return nil, fmt.Errorf("failed to decode API keys response: %w", err)
	}

	keys := make([]models.APIKey, 0, len(cpKeys))
	for _, ck := range cpKeys {
		if models.APIKeyStatus(ck.Status) != models.APIKeyStatusActive {
			s.logger.Debug("Skipping non-active API key during bulk sync",
				slog.String("kind", artifactKind),
				slog.String("key_name", ck.Name),
				slog.String("status", ck.Status),
			)
			continue
		}
		sha256Hash, ok := ck.APIKeyHashes[constants.HashingAlgorithmSHA256]
		if !ok || sha256Hash == "" {
			s.logger.Warn("Skipping API key without sha256 hash during bulk sync",
				slog.String("kind", artifactKind),
				slog.String("key_name", ck.Name),
			)
			continue
		}
		etag := ck.ETag
		if etag == "" {
			// Fall back to local generation if the platform did not include the etag.
			etag = APIKeyETag(ck.ArtifactUUID, ck.Name, ck.UpdatedAt)
		}
		keys = append(keys, models.APIKey{
			UUID:          ck.UUID,
			Name:          ck.Name,
			APIKey:        sha256Hash,
			MaskedAPIKey:  ck.MaskedAPIKey,
			ArtifactUUID:  ck.ArtifactUUID,
			Status:        models.APIKeyStatus(ck.Status),
			CreatedAt:     ck.CreatedAt,
			CreatedBy:     ck.CreatedBy,
			UpdatedAt:     ck.UpdatedAt,
			ExpiresAt:     ck.ExpiresAt,
			Source:        ck.Source,
			ExternalRefId: ck.ExternalRefId,
			Issuer:        ck.Issuer,
			ETag:          etag,
		})
	}

	s.logger.Info("Successfully fetched API keys by kind",
		slog.String("kind", artifactKind),
		slog.Int("count", len(keys)),
	)

	return keys, nil
}

// FetchSubscriptionPlans fetches all subscription plans from the control plane for the organization.
func (s *APIUtilsService) FetchSubscriptionPlans() ([]models.SubscriptionPlan, error) {
	planURL := s.getBaseURL() + "/subscription-plans"

	s.logger.Info("Fetching subscription plans", slog.String("url", planURL))

	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", planURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create subscription plans request: %w", err)
	}
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch subscription plans: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("subscription plans request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var plans []models.SubscriptionPlan
	if err := json.NewDecoder(resp.Body).Decode(&plans); err != nil {
		return nil, fmt.Errorf("failed to decode subscription plans response: %w", err)
	}

	s.logger.Info("Successfully fetched subscription plans", slog.Int("count", len(plans)))

	return plans, nil
}

// ControlPlaneBudget is a budget created in the control plane, as budget.created and
// budget.updated events and GET /budgets carry it: the Budget kind, with the control
// plane's ID for it and when it last changed.
type ControlPlaneBudget struct {
	BudgetID  string          `json:"budgetId"`
	UpdatedAt time.Time       `json:"updatedAt"`
	Budget    json.RawMessage `json:"budget"`
}

// FetchBudgets fetches the control-plane budgets this gateway enforces, for the sync on
// connect.
func (s *APIUtilsService) FetchBudgets() ([]ControlPlaneBudget, error) {
	budgetsURL := s.getBaseURL() + "/budgets"
	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", budgetsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create budgets request: %w", err)
	}
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch budgets: %w", SendFailure(req, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		// A control plane without budgets (AI Workspace) does not serve the list.
		return nil, ErrBudgetsNotSupported
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("budgets request failed with status %d", resp.StatusCode)
	}
	var budgets []ControlPlaneBudget
	if err := json.NewDecoder(io.LimitReader(resp.Body, s.config.MaxResponseBytes)).Decode(&budgets); err != nil {
		return nil, fmt.Errorf("failed to decode budgets response: %w", DecodeFailure(err))
	}
	s.logger.Info("Fetched control-plane budgets", slog.Int("count", len(budgets)))
	return budgets, nil
}

// maxZipEntries caps how many entries an inbound API definition archive may
// contain, before any entry is opened — a bound independent of the
// decompressed-size guard below, since a zip bomb can also be built from many
// tiny entries rather than one large one.
const maxZipEntries = 1000

// maxZipDecompressionRatio bounds how much larger a single entry's
// decompressed content may be than its compressed size, so a small malicious
// archive can't expand into an unbounded read (file-access.md directive 7).
const maxZipDecompressionRatio = 100

// ExtractYAMLFromZip extracts the API definition YAML from the zip file
func (s *APIUtilsService) ExtractYAMLFromZip(zipData []byte) ([]byte, error) {
	// Create a reader from the zip data
	zipReader, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return nil, fmt.Errorf("failed to create zip reader: %w", err)
	}
	if len(zipReader.File) > maxZipEntries {
		return nil, fmt.Errorf("archive contains too many entries")
	}

	// The archive itself is bounded by the response-size ceiling, but a small
	// archive can inflate to far more than that; bound the decompressed entry
	// by the same ceiling.
	maxEntryBytes := s.config.MaxResponseBytes
	if maxEntryBytes <= 0 {
		maxEntryBytes = defaultMaxResponseBytes
	}

	// Look for YAML files in the zip
	for _, file := range zipReader.File {
		// Check for common API definition file names
		if filepath.Ext(file.Name) == ".yaml" || filepath.Ext(file.Name) == ".yml" {
			s.logger.Info("Found YAML file in zip",
				slog.String("filename", file.Name),
			)

			if file.UncompressedSize64 > uint64(maxEntryBytes) {
				return nil, fmt.Errorf("file %s exceeds maximum allowed size", file.Name)
			}

			// Open the file
			rc, err := file.Open()
			if err != nil {
				return nil, fmt.Errorf("failed to open file %s: %w", file.Name, err)
			}
			defer rc.Close()

			// Read the content. The declared size above is attacker-supplied
			// header data, so the read itself is bounded too — by the response-size
			// ceiling and by a ratio guard on this entry's own compressed size, so a
			// small, highly-compressed entry cannot force a large read either.
			readLimit := maxEntryBytes
			if ratioCap := int64(file.CompressedSize64) * maxZipDecompressionRatio; ratioCap > 0 && ratioCap < readLimit {
				readLimit = ratioCap
			}
			yamlData, err := io.ReadAll(io.LimitReader(rc, readLimit+1))
			if err != nil {
				return nil, fmt.Errorf("failed to read file %s: %w", file.Name, err)
			}
			if int64(len(yamlData)) > readLimit {
				return nil, fmt.Errorf("file %s exceeds maximum allowed size", file.Name)
			}

			return yamlData, nil
		}
	}

	return nil, fmt.Errorf("no YAML file found in zip archive")
}

// CreateAPIFromYAML creates an API configuration from YAML data using the deployment service
func (s *APIUtilsService) CreateAPIFromYAML(yamlData []byte, apiID string, deploymentID string,
	deployedAt *time.Time, correlationID string,
	deploymentService *APIDeploymentService) (*APIDeploymentResult, error) {
	return s.CreateAPIFromYAMLWithState(yamlData, apiID, deploymentID, deployedAt, correlationID, "", deploymentService)
}

// CreateAPIFromYAMLWithState is CreateAPIFromYAML with the desired state the control
// plane holds for the deployment, so a deployment it marked undeployed is stored
// undeployed and its routes are not published. An empty state means deployed.
func (s *APIUtilsService) CreateAPIFromYAMLWithState(yamlData []byte, apiID string, deploymentID string,
	deployedAt *time.Time, correlationID string, desiredState models.DesiredState,
	deploymentService *APIDeploymentService) (*APIDeploymentResult, error) {
	if deploymentID == "" || deployedAt == nil || deployedAt.IsZero() {
		return nil, fmt.Errorf("control-plane deployments require non-empty deploymentID and deployedAt")
	}
	// Use the deployment service to handle the API configuration deployment
	result, err := deploymentService.DeployAPIConfiguration(APIDeploymentParams{
		Data:          yamlData,
		ContentType:   "application/yaml",
		APIID:         apiID, // Use the API ID from the deployment event
		DeploymentID:  deploymentID,
		Origin:        models.OriginControlPlane,
		DeployedAt:    deployedAt,
		DesiredState:  desiredState,
		CorrelationID: correlationID,
		Logger:        s.logger,
	})

	if err != nil {
		return nil, fmt.Errorf("failed to deploy API configuration from YAML: %w", err)
	}

	return result, nil
}

// CreateLLMProviderFromYAML creates an LLM provider configuration from YAML data using the LLM deployment service
func (s *APIUtilsService) CreateLLMProviderFromYAML(yamlData []byte, providerID string, deploymentID string,
	deployedAt *time.Time, correlationID string,
	llmDeploymentService *LLMDeploymentService) (*APIDeploymentResult, error) {
	if deploymentID == "" || deployedAt == nil || deployedAt.IsZero() {
		return nil, fmt.Errorf("control-plane deployments require non-empty deploymentID and deployedAt")
	}
	// Use the LLM deployment service to handle the provider configuration deployment
	result, err := llmDeploymentService.DeployLLMProviderConfiguration(LLMDeploymentParams{
		Data:          yamlData,
		ContentType:   "application/yaml",
		ID:            providerID,
		DeploymentID:  deploymentID,
		Origin:        models.OriginControlPlane,
		DeployedAt:    deployedAt,
		CorrelationID: correlationID,
		Logger:        s.logger,
	})

	if err != nil {
		return nil, fmt.Errorf("failed to deploy LLM provider configuration from YAML: %w", err)
	}

	return result, nil
}

// CreateLLMProxyFromYAML creates an LLM proxy configuration from YAML data using the LLM deployment service
func (s *APIUtilsService) CreateLLMProxyFromYAML(yamlData []byte, proxyID string, deploymentID string,
	deployedAt *time.Time, correlationID string,
	llmDeploymentService *LLMDeploymentService) (*APIDeploymentResult, error) {
	if deploymentID == "" || deployedAt == nil || deployedAt.IsZero() {
		return nil, fmt.Errorf("control-plane deployments require non-empty deploymentID and deployedAt")
	}
	// Use the LLM deployment service to handle the proxy configuration deployment
	result, err := llmDeploymentService.DeployLLMProxyConfiguration(LLMDeploymentParams{
		Data:          yamlData,
		ContentType:   "application/yaml",
		ID:            proxyID,
		DeploymentID:  deploymentID,
		Origin:        models.OriginControlPlane,
		DeployedAt:    deployedAt,
		CorrelationID: correlationID,
		Logger:        s.logger,
	})

	if err != nil {
		return nil, fmt.Errorf("failed to deploy LLM proxy configuration from YAML: %w", err)
	}

	return result, nil
}

// FetchModelDefinition downloads a Model's definition from the control plane:
// GET {base}/models/{modelID}, answered with a zip holding one gateway Model
// YAML. modelID is the control plane's Model UUID, the id model.* events carry.
func (s *APIUtilsService) FetchModelDefinition(modelID string) ([]byte, error) {
	return s.FetchResourceZip("/models/"+url.PathEscape(modelID), "Model definition")
}

// FetchModelEndpointDefinition downloads a model endpoint's definition from the
// control plane: GET {base}/model-endpoints/{endpointID}, answered with a zip
// holding one gateway ModelEndpoint YAML. endpointID is the control plane's
// endpoint UUID, the id modelendpoint.* events carry.
func (s *APIUtilsService) FetchModelEndpointDefinition(endpointID string) ([]byte, error) {
	return s.FetchResourceZip("/model-endpoints/"+url.PathEscape(endpointID), "model endpoint definition")
}

// CreateModelFromYAML deploys a Model fetched from the control plane, stored with
// origin control_plane under modelID, the control plane's Model UUID, in
// desiredState (empty is deployed).
func (s *APIUtilsService) CreateModelFromYAML(yamlData []byte, modelID string, deploymentID string,
	deployedAt *time.Time, desiredState models.DesiredState, correlationID string,
	llmDeploymentService *LLMDeploymentService) (*APIDeploymentResult, error) {
	if deploymentID == "" || deployedAt == nil || deployedAt.IsZero() {
		return nil, fmt.Errorf("control-plane deployments require non-empty deploymentID and deployedAt")
	}
	result, err := llmDeploymentService.DeployModelConfiguration(LLMDeploymentParams{
		Data:          yamlData,
		ContentType:   "application/yaml",
		ID:            modelID,
		DeploymentID:  deploymentID,
		Origin:        models.OriginControlPlane,
		DeployedAt:    deployedAt,
		DesiredState:  desiredState,
		CorrelationID: correlationID,
		Logger:        s.logger,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to deploy Model configuration from YAML: %w", err)
	}
	return result, nil
}

// CreateModelEndpointFromYAML deploys a model endpoint fetched from the control
// plane, stored with origin control_plane under endpointID, the control plane's
// endpoint UUID, in desiredState (empty is deployed).
func (s *APIUtilsService) CreateModelEndpointFromYAML(yamlData []byte, endpointID string, deploymentID string,
	deployedAt *time.Time, desiredState models.DesiredState, correlationID string,
	llmDeploymentService *LLMDeploymentService) (*APIDeploymentResult, error) {
	if deploymentID == "" || deployedAt == nil || deployedAt.IsZero() {
		return nil, fmt.Errorf("control-plane deployments require non-empty deploymentID and deployedAt")
	}
	result, err := llmDeploymentService.DeployModelEndpointConfiguration(LLMDeploymentParams{
		Data:          yamlData,
		ContentType:   "application/yaml",
		ID:            endpointID,
		DeploymentID:  deploymentID,
		Origin:        models.OriginControlPlane,
		DeployedAt:    deployedAt,
		DesiredState:  desiredState,
		CorrelationID: correlationID,
		Logger:        s.logger,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to deploy model endpoint configuration from YAML: %w", err)
	}
	return result, nil
}

// FetchMCPProxyDefinition downloads the MCP proxy definition as a zip file from the control plane
func (s *APIUtilsService) FetchMCPProxyDefinition(proxyID string) ([]byte, error) {
	// Construct the MCP proxy URL by appending the resource path
	proxyURL := s.getBaseURL() + "/mcp-proxies/" + proxyID

	s.logger.Debug("Fetching MCP proxy definition",
		slog.String("proxy_id", proxyID),
		slog.String("url", proxyURL),
	)

	// Create request
	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", proxyURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Add authentication header
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/zip")

	// Make request
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch MCP proxy definition: %w", err)
	}
	defer resp.Body.Close()

	// Check response status
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("MCP proxy request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	// Read response body
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	s.logger.Debug("Successfully fetched MCP proxy definition",
		slog.String("proxy_id", proxyID),
		slog.Int("size_bytes", len(bodyBytes)),
	)

	return bodyBytes, nil
}

// FetchGraphQLAPIDefinition downloads the GraphQL API definition as a zip file
// from the control plane. GraphQLApi is compiled directly into this binary
// (not a separate module), so unlike WebSub/WebBroker it doesn't need
// FetchResourceZip's cross-module reuse — the wrapper is kept anyway to avoid
// duplicating the HTTP/auth/size-limit boilerplate FetchMCPProxyDefinition
// above still carries inline.
func (s *APIUtilsService) FetchGraphQLAPIDefinition(apiID string) ([]byte, error) {
	return s.FetchResourceZip("/graphql-apis/"+apiID, "GraphQL API definition")
}

// FetchResourceZip performs a generic authenticated GET against
// {baseURL}{resourcePath}, expecting a zip response, and returns the raw
// bytes. resourceLabel is used only for log/error messages (e.g. "WebSub API
// definition"). Extracted as a reusable primitive so external modules with
// their own resource kinds (e.g. event-gateway-controller's WebSub/WebBroker
// APIs) can fetch zip definitions without duplicating this HTTP/auth
// boilerplate the way FetchAPIDefinition/FetchLLMProviderDefinition/
// FetchLLMProxyDefinition above do for kinds known to core.
func (s *APIUtilsService) FetchResourceZip(resourcePath, resourceLabel string) ([]byte, error) {
	bodyBytes, _, err := s.fetchZip(resourcePath, resourceLabel)
	return bodyBytes, err
}

// fetchZip is FetchResourceZip returning the response's Content-Type as well,
// for callers that verify what they were sent rather than only that a 200 came
// back.
func (s *APIUtilsService) fetchZip(resourcePath, resourceLabel string) ([]byte, string, error) {
	url := s.getBaseURL() + resourcePath

	s.logger.Debug("Fetching "+resourceLabel,
		slog.String("url", url),
	)

	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, "", fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/zip")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("failed to fetch %s: %w", resourceLabel, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, s.config.MaxResponseBytes))
		return nil, "", &controlPlaneStatusError{
			msg:    fmt.Sprintf("%s request failed with status %d: %s", resourceLabel, resp.StatusCode, string(bodyBytes)),
			status: resp.StatusCode,
		}
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, s.config.MaxResponseBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("failed to read response body: %w", err)
	}
	if int64(len(bodyBytes)) > s.config.MaxResponseBytes {
		return nil, "", fmt.Errorf("%s response exceeds maximum allowed size", resourceLabel)
	}

	s.logger.Debug("Successfully fetched "+resourceLabel,
		slog.Int("size_bytes", len(bodyBytes)),
	)

	return bodyBytes, resp.Header.Get("Content-Type"), nil
}

var ErrControlPlaneNotFound = errors.New("control plane resource not found")

// controlPlaneStatusError is a non-200 answer from the control plane. Its
// message is the one fetchZip has always returned; it additionally matches
// ErrControlPlaneNotFound when the status was 404.
type controlPlaneStatusError struct {
	msg    string
	status int
}

func (e *controlPlaneStatusError) Error() string { return e.msg }

func (e *controlPlaneStatusError) Is(target error) bool {
	return target == ErrControlPlaneNotFound && e.status == http.StatusNotFound
}

// ErrInvalidLLMProviderTemplateArtifact is returned by
// FetchLLMProviderTemplateDefinition for a handle that cannot be a template
// handle, or when the control plane answered 200 with something other than the
// requested template.
var ErrInvalidLLMProviderTemplateArtifact = errors.New("invalid LLM provider template artifact")

// llmProviderTemplateHandlePattern is the set of handles the control plane can
// hold: letters, digits, hyphens and underscores. Restricting it keeps the
// handle a single, unescaped path segment.
var llmProviderTemplateHandlePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`)

// FetchLLMProviderTemplateDefinition downloads an LLM provider template from
// the control plane's gateway-internal API, GET {base}/llm-provider-templates/{handle},
// and returns the template's YAML. The control plane answers with a ZIP holding
// one entry, llm-provider-template-{handle}.yaml, or 404 when it has no such
// template (errors.Is(err, ErrControlPlaneNotFound)). The YAML must be an
// LlmProviderTemplate whose metadata.name is handle; anything else is
// ErrInvalidLLMProviderTemplateArtifact.
func (s *APIUtilsService) FetchLLMProviderTemplateDefinition(handle string) ([]byte, error) {
	if !llmProviderTemplateHandlePattern.MatchString(handle) {
		return nil, fmt.Errorf("%w: handle is not a valid template handle", ErrInvalidLLMProviderTemplateArtifact)
	}

	zipData, err := s.FetchResourceZip("/llm-provider-templates/"+handle, "LLM provider template definition")
	if err != nil {
		return nil, err
	}

	yamlData, err := s.ExtractYAMLFromZip(zipData)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidLLMProviderTemplateArtifact, err)
	}

	var envelope struct {
		Kind     string `yaml:"kind"`
		Metadata struct {
			Name string `yaml:"name"`
		} `yaml:"metadata"`
	}
	if err := yaml.Unmarshal(yamlData, &envelope); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidLLMProviderTemplateArtifact, err)
	}
	if envelope.Kind != string(models.KindLlmProviderTemplate) {
		return nil, fmt.Errorf("%w: expected kind %s, got %q", ErrInvalidLLMProviderTemplateArtifact,
			models.KindLlmProviderTemplate, envelope.Kind)
	}
	if envelope.Metadata.Name != handle {
		return nil, fmt.Errorf("%w: requested template %q, got %q", ErrInvalidLLMProviderTemplateArtifact,
			handle, envelope.Metadata.Name)
	}
	return yamlData, nil
}

// ErrInvalidAgentArtifact is returned by FetchAgentDefinition when the control
// plane answered 200 with something other than the requested Agent's artifact.
var ErrInvalidAgentArtifact = errors.New("invalid agent artifact")

// FetchAgentDefinition downloads an Agent's deployment artifact from the control
// plane's gateway-internal API: GET {base}/agents/{agentID}, answered with the
// immutable snapshot of the Agent's current deployment on this gateway, as a ZIP
// holding exactly one entry, agent-{agentID}.yaml.
//
// agentID is the artifact UUID the agent.* events carry — never the Agent
// proxy's public handle, which the internal API does not accept. It is
// interpolated into the request path, so anything other than a canonical UUID
// is refused before a request is built.
//
// The response is verified to be the artifact that was asked for — a ZIP media
// type, a readable archive, a single entry naming this Agent — so a failed or
// misrouted fetch surfaces here, before anything is parsed or written locally.
func (s *APIUtilsService) FetchAgentDefinition(agentID string) ([]byte, error) {
	if !isCanonicalUUID(agentID) {
		return nil, fmt.Errorf("%w: agent ID is not a canonical UUID", ErrInvalidAgentArtifact)
	}

	zipData, contentType, err := s.fetchZip("/agents/"+agentID, "agent definition")
	if err != nil {
		return nil, err
	}

	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "application/zip" {
		return nil, fmt.Errorf("%w: unexpected content type %q", ErrInvalidAgentArtifact, contentType)
	}

	if err := validateAgentArtifactZip(agentID, zipData); err != nil {
		return nil, err
	}

	return zipData, nil
}

// validateAgentArtifactZip checks that zipData is the archive the control plane
// packages for agentID: exactly one regular entry, named agent-{agentID}.yaml.
// An archive for another Agent, or one carrying extra entries, is refused
// rather than searched for something that looks like YAML.
func validateAgentArtifactZip(agentID string, zipData []byte) error {
	zipReader, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return fmt.Errorf("%w: response is not a readable ZIP archive: %v", ErrInvalidAgentArtifact, err)
	}
	if len(zipReader.File) != 1 {
		return fmt.Errorf("%w: expected exactly one archive entry, found %d", ErrInvalidAgentArtifact, len(zipReader.File))
	}
	entry := zipReader.File[0]
	expected := "agent-" + agentID + ".yaml"
	if entry.Name != expected || entry.FileInfo().IsDir() {
		return fmt.Errorf("%w: unexpected archive entry %q, want %q", ErrInvalidAgentArtifact, entry.Name, expected)
	}
	return nil
}

// isCanonicalUUID reports whether id is a UUID in its canonical 36-character
// form. uuid.Parse alone also accepts the braced, URN and unhyphenated forms,
// none of which the control plane issues.
func isCanonicalUUID(id string) bool {
	if len(id) != 36 {
		return false
	}
	_, err := uuid.Parse(id)
	return err == nil
}

// FetchResourceJSON performs a generic authenticated GET against
// {baseURL}{resourcePath}, expecting a JSON response, and decodes it into out.
// See FetchResourceZip for why this exists as a reusable primitive.
func (s *APIUtilsService) FetchResourceJSON(resourcePath, resourceLabel string, out any) error {
	url := s.getBaseURL() + resourcePath

	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to fetch %s: %w", resourceLabel, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, s.config.MaxResponseBytes))
		return fmt.Errorf("%s request failed with status %d: %s", resourceLabel, resp.StatusCode, string(bodyBytes))
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, s.config.MaxResponseBytes)).Decode(out); err != nil {
		return fmt.Errorf("failed to decode %s response: %w", resourceLabel, err)
	}

	return nil
}

// CreateMCPProxyFromYAML creates an MCP proxy configuration from YAML data using the MCP deployment service
func (s *APIUtilsService) CreateMCPProxyFromYAML(yamlData []byte, proxyID string, deploymentID string,
	deployedAt *time.Time, correlationID string,
	mcpDeploymentService *MCPDeploymentService) (*APIDeploymentResult, error) {
	if deploymentID == "" || deployedAt == nil || deployedAt.IsZero() {
		return nil, fmt.Errorf("control-plane deployments require non-empty deploymentID and deployedAt")
	}
	// Use the MCP deployment service to handle the proxy configuration deployment
	result, err := mcpDeploymentService.DeployMCPConfiguration(MCPDeploymentParams{
		Data:          yamlData,
		ContentType:   "application/yaml",
		ID:            proxyID,
		DeploymentID:  deploymentID,
		Origin:        models.OriginControlPlane,
		DeployedAt:    deployedAt,
		CorrelationID: correlationID,
		Logger:        s.logger,
	})

	if err != nil {
		return nil, fmt.Errorf("failed to deploy MCP proxy configuration from YAML: %w", err)
	}

	return result, nil
}

// FetchControlPlaneDeployments retrieves the list of deployments that should be active on this gateway
// from the platform-API. If since is non-nil, only deployments updated after that timestamp are returned
// (incremental sync). Pass nil for a full sync.
func (s *APIUtilsService) FetchControlPlaneDeployments(since *time.Time) ([]models.ControlPlaneDeployment, error) {
	deploymentsURL := s.getBaseURL() + "/deployments"
	if since != nil {
		deploymentsURL += "?since=" + url.QueryEscape(since.Format(time.RFC3339))
	}

	s.logger.Info("Fetching control plane deployments",
		slog.String("url", deploymentsURL),
	)

	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", deploymentsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch control plane deployments: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: GET %s returned 404", ErrDeploymentSyncNotSupported, deploymentsURL)
	}
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("control plane deployments request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var response models.ControlPlaneDeploymentsResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, fmt.Errorf("failed to decode control plane deployments response: %w", err)
	}

	s.logger.Info("Successfully fetched control plane deployments",
		slog.Int("count", len(response.Deployments)),
	)

	return response.Deployments, nil
}

// BatchFetchDeployments fetches multiple deployment artifacts in a single request.
// It returns the raw tar.gz data containing deployment directories, each named by deployment ID
// and containing the artifact YAML file. Returns an error if the request fails.
func (s *APIUtilsService) BatchFetchDeployments(deploymentIDs []string) ([]byte, error) {
	batchURL := s.getBaseURL() + "/deployments/fetch-batch"

	s.logger.Info("Batch fetching deployments from platform-API",
		slog.String("url", batchURL),
		slog.Int("count", len(deploymentIDs)),
	)

	requestBody := models.BatchFetchRequest{
		DeploymentIDs: deploymentIDs,
	}
	jsonData, err := json.Marshal(requestBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal batch fetch request: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", batchURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/x-tar+gzip")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to batch fetch deployments: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("batch fetch request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read batch fetch response body: %w", err)
	}

	s.logger.Info("Successfully batch fetched deployments",
		slog.Int("count", len(deploymentIDs)),
		slog.Int("size_bytes", len(bodyBytes)),
	)

	return bodyBytes, nil
}

// ExtractDeploymentsFromBatchZip processes a batch tar.gz response and extracts YAML content
// for each deployment. The archive structure has top-level directories named by deployment ID,
// each containing the artifact YAML file. Returns a map of deployment ID to YAML content bytes.
func (s *APIUtilsService) ExtractDeploymentsFromBatchZip(zipData []byte) (map[string][]byte, error) {
	gzReader, err := gzip.NewReader(bytes.NewReader(zipData))
	if err != nil {
		return nil, fmt.Errorf("failed to create gzip reader: %w", err)
	}
	defer gzReader.Close()

	tarReader := tar.NewReader(gzReader)
	deployments := make(map[string][]byte)

	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read tar entry: %w", err)
		}

		// Skip directories
		if header.Typeflag == tar.TypeDir {
			continue
		}

		hasInvalidSegment := false
		for _, segment := range strings.Split(header.Name, "/") {
			if segment == ".." {
				hasInvalidSegment = true
				break
			}
		}
		if hasInvalidSegment {
			s.logger.Warn("Skipping tar entry with invalid path",
				slog.String("path", header.Name),
			)
			continue
		}

		cleanPath := filepath.Clean(header.Name)

		// Extract deployment ID from directory name (first path component)
		dir := filepath.Dir(cleanPath)
		deploymentID := filepath.Base(dir)
		if deploymentID == "." || deploymentID == "" {
			s.logger.Warn("Skipping file with unexpected path in batch archive",
				slog.String("path", header.Name),
			)
			continue
		}

		// Only process YAML files
		ext := filepath.Ext(cleanPath)
		if ext != ".yaml" && ext != ".yml" {
			continue
		}

		content, err := io.ReadAll(tarReader)
		if err != nil {
			s.logger.Warn("Failed to read file in batch archive",
				slog.String("path", header.Name),
				slog.Any("error", err),
			)
			continue
		}

		deployments[deploymentID] = content
	}

	s.logger.Info("Extracted deployments from batch archive",
		slog.Int("count", len(deployments)),
	)

	return deployments, nil
}

// SaveAPIDefinition saves the API definition zip file to disk
func (s *APIUtilsService) SaveAPIDefinition(apiID string, zipData []byte) error {
	// Create data directory if it doesn't exist
	dataDir := "data/apis"
	if err := os.MkdirAll(dataDir, 0750); err != nil {
		return fmt.Errorf("failed to create data directory: %w", err)
	}

	// Save zip file
	filename := filepath.Join(dataDir, fmt.Sprintf("%s.zip", apiID))
	if err := os.WriteFile(filename, zipData, 0600); err != nil {
		return fmt.Errorf("failed to save API definition: %w", err)
	}

	s.logger.Info("Saved API definition to disk",
		slog.String("api_id", apiID),
		slog.String("filename", filename),
	)

	return nil
}

// gatewayArtifactsZipEntry is the file name, inside the multipart "artifacts" zip, that holds
// the JSON array of ImportArtifactRequest. The control plane reads this exact name.
const gatewayArtifactsZipEntry = "artifacts.json"

// ImportArtifactRequest is a single entry in the artifacts.json file inside the zip pushed to
// the control plane's bulk /artifacts/import-gateway-artifacts endpoint. Configuration is the
// gateway artifact custom resource exactly as deployed to the gateway (apiVersion/kind/metadata/
// spec); the artifact type is identified by configuration.kind.
type ImportArtifactRequest struct {
	DPID          string                 `json:"dpid"`
	Configuration map[string]interface{} `json:"configuration"`
	Status        string                 `json:"status"`
	CreatedAt     time.Time              `json:"createdAt"`
	UpdatedAt     time.Time              `json:"updatedAt"`
	DeployedAt    *time.Time             `json:"deployedAt,omitempty"`
	Properties    map[string]interface{} `json:"properties,omitempty"`
}

// deploymentRevisionProperty is the Properties key carrying the per-deployment revision.
const deploymentRevisionProperty = "deploymentRevision"

// ImportArtifactsResponse is the control plane's reply to the bulk DP->CP push: per-artifact
// results keyed by the artifact's data-plane UUID (dpid), plus aggregate counts.
type ImportArtifactsResponse struct {
	Total     int                               `json:"total"`
	Success   int                               `json:"success"`
	Failed    int                               `json:"failed"`
	Artifacts map[string]ImportArtifactResponse `json:"artifacts"`
}

// ImportArtifactResponse is a single per-artifact result within the control plane's reply to a
// DP->CP push. ID is the control-plane artifact UUID (the CP mints its own; it does not reuse
// the gateway's), which the gateway records as the artifact's cp_artifact_id. Error is the
// failure reason (empty on success) the gateway uses to set cp_sync_status.
type ImportArtifactResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  string `json:"error"`
}

// artifactPushOrder is the dependency order in which artifacts are pushed to (and created in)
// the control plane: a kind must come after the kinds it references — LLM providers reference
// templates, model endpoints reference providers in their transformers, Models reference providers
// and endpoints, and LLM proxies reference providers. Mirrors the control plane's create ordering.
// Unknown kinds sort last (stable), which is safe as they have no cross-kind dependencies.
var artifactPushOrder = map[string]int{
	models.KindLlmProviderTemplate: 0,
	models.KindLlmProvider:         1,
	models.KindModelEndpoint:       2,
	models.KindModel:               3,
	models.KindLlmProxy:            4,
	models.KindMcp:                 5,
	models.KindRestApi:             6,
	models.KindWebSubApi:           7,
	models.KindWebBrokerApi:        8,
	models.KindAgent:               9,
}

// artifactPushRank returns the push-order rank for a kind; unknown kinds sort last.
func artifactPushRank(kind string) int {
	if r, ok := artifactPushOrder[kind]; ok {
		return r
	}
	return len(artifactPushOrder)
}

// isOrgLevelKind reports whether the artifact kind is organization-level and thus
// does not belong to a project (the control plane ignores the project for these).
func isOrgLevelKind(kind string) bool {
	switch kind {
	case models.KindLlmProvider, models.KindLlmProviderTemplate, models.KindModel, models.KindModelEndpoint:
		return true
	}
	return false
}

// projectIsOptional reports whether an artifact of the kind may be pushed without a project.
// An MCP proxy without one is organization-level.
func projectIsOptional(kind string) bool {
	return isOrgLevelKind(kind) || kind == models.KindMcp
}

// structToMap converts the typed artifact configuration into a generic map by
// round-tripping through JSON, so the CR can be transmitted (and have its metadata
// labels augmented) without depending on each kind's concrete type.
func structToMap(v any) (map[string]interface{}, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]interface{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]interface{}{}
	}
	return m, nil
}

// hasProjectMetadata reports whether the configuration carries a project on its
// metadata via the project-id annotation or the label as a fallback. The project is never defaulted;
// project-scoped artifacts must declare it explicitly in the CR.
func hasProjectMetadata(cfg map[string]interface{}) bool {
	md, _ := cfg["metadata"].(map[string]interface{})
	if md == nil {
		return false
	}
	anns, _ := md["annotations"].(map[string]interface{})
	if anns != nil {
		if v, _ := anns[commonconstants.AnnotationProjectID].(string); v != "" {
			return true
		}
	}
	labels, _ := md["labels"].(map[string]interface{})
	if labels != nil {
		if v, _ := labels[commonconstants.DeprecatedLabelProjectID].(string); v != "" {
			return true
		}
	}
	return false
}

// PushArtifact pushes a single gateway-created/updated artifact to the control plane via the
// bulk endpoint (a batch of one) and returns the control-plane artifact UUID. It returns an
// error when the artifact could not be imported, so the caller records the sync failure.
func (s *APIUtilsService) PushArtifact(artifactID string, artifact *models.StoredConfig, deploymentID string) (string, error) {
	resp, err := s.PushArtifacts([]*models.StoredConfig{artifact})
	if err != nil {
		return "", err
	}
	item, ok := resp.Artifacts[artifact.UUID]
	if !ok {
		return "", fmt.Errorf("control plane returned no result for artifact %s", artifact.UUID)
	}
	if item.Error != "" {
		return "", fmt.Errorf("artifact import for %s failed: %s", artifact.UUID, item.Error)
	}
	return item.ID, nil
}

// PushArtifacts pushes a batch of gateway-created/updated artifacts to the control plane via the
// bulk /artifacts/import-gateway-artifacts endpoint. The artifacts are ordered by dependency
// (templates → providers → proxies → mcp → rest → ...), serialized as a JSON array into the
// artifacts.json file of a zip, and posted as multipart/form-data ("artifacts" zip + "total").
// The returned response maps each artifact's dpid to its per-artifact result (Error set on
// failure) with aggregate counts. Artifacts that cannot be built locally (e.g. a project-scoped
// kind missing its project) are reported as failures without being sent; the rest are still
// pushed (continue-on-error).
func (s *APIUtilsService) PushArtifacts(artifacts []*models.StoredConfig) (*ImportArtifactsResponse, error) {
	result := &ImportArtifactsResponse{
		Total:     len(artifacts),
		Artifacts: make(map[string]ImportArtifactResponse, len(artifacts)),
	}
	if len(artifacts) == 0 {
		return result, nil
	}

	// Order by dependency (stable) so the control plane can create them in a single pass.
	ordered := make([]*models.StoredConfig, len(artifacts))
	copy(ordered, artifacts)
	sort.SliceStable(ordered, func(i, j int) bool {
		return artifactPushRank(ordered[i].Kind) < artifactPushRank(ordered[j].Kind)
	})

	requests := make([]ImportArtifactRequest, 0, len(ordered))
	for _, artifact := range ordered {
		req, buildErr := s.buildImportArtifactRequest(artifact)
		if buildErr != nil {
			s.logger.Error("Skipping artifact in DP->CP push",
				slog.String("artifact_id", artifact.UUID), slog.String("kind", artifact.Kind),
				slog.Any("error", buildErr))
			result.Artifacts[artifact.UUID] = ImportArtifactResponse{Error: buildErr.Error()}
			result.Failed++
			continue
		}
		requests = append(requests, req)
	}
	if len(requests) == 0 {
		return result, nil // nothing valid to send
	}

	// Serialize the ordered list into artifacts.json inside a zip.
	listJSON, err := json.Marshal(requests)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal artifacts list: %w", err)
	}
	zipBuf := &bytes.Buffer{}
	zw := zip.NewWriter(zipBuf)
	entry, err := zw.Create(gatewayArtifactsZipEntry)
	if err != nil {
		return nil, fmt.Errorf("failed to create zip entry: %w", err)
	}
	if _, err := entry.Write(listJSON); err != nil {
		return nil, fmt.Errorf("failed to write zip entry: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("failed to finalize zip: %w", err)
	}

	// Build the multipart body: "artifacts" (the zip) + "total".
	body := &bytes.Buffer{}
	mp := multipart.NewWriter(body)
	part, err := mp.CreateFormFile("artifacts", "artifacts.zip")
	if err != nil {
		return nil, fmt.Errorf("failed to create multipart file: %w", err)
	}
	if _, err := io.Copy(part, zipBuf); err != nil {
		return nil, fmt.Errorf("failed to write zip to multipart form: %w", err)
	}
	if err := mp.WriteField("total", strconv.Itoa(len(requests))); err != nil {
		return nil, fmt.Errorf("failed to write total field: %w", err)
	}
	if err := mp.Close(); err != nil {
		return nil, fmt.Errorf("failed to finalize multipart form: %w", err)
	}

	importURL := s.getBaseURL() + "/artifacts/import-gateway-artifacts"
	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", importURL, body)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", mp.FormDataContentType())
	req.Header.Add("api-key", s.config.Token)

	s.logger.Info("Pushing artifacts to control plane",
		slog.String("url", importURL), slog.Int("count", len(requests)))

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send artifact import request: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("artifact import failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var cpResp ImportArtifactsResponse
	if err := json.Unmarshal(bodyBytes, &cpResp); err != nil {
		return nil, fmt.Errorf("failed to parse artifact import response: %w", err)
	}
	// Merge the control plane's per-artifact results into the local result (which already holds
	// any build-time failures), recomputing success/failed across both.
	for dpid, item := range cpResp.Artifacts {
		result.Artifacts[dpid] = item
		if item.Error == "" {
			result.Success++
		} else {
			result.Failed++
		}
	}

	s.logger.Info("Pushed artifacts to control plane",
		slog.Int("total", result.Total), slog.Int("success", result.Success), slog.Int("failed", result.Failed))
	return result, nil
}

// buildImportArtifactRequest converts a stored config into the import request entry sent to the
// control plane. It returns an error for a project-scoped artifact that is missing its project
// annotation (the project is never defaulted), so such an artifact is reported as a failure
// rather than being sent. Timestamps are normalized to UTC: the CP uses deployedAt for its
// last-in-wins working-copy decision across gateways.
func (s *APIUtilsService) buildImportArtifactRequest(artifact *models.StoredConfig) (ImportArtifactRequest, error) {
	configuration, err := structToMap(artifact.SourceConfiguration)
	if err != nil {
		return ImportArtifactRequest{}, fmt.Errorf("failed to encode artifact configuration: %w", err)
	}
	if !projectIsOptional(artifact.Kind) && !hasProjectMetadata(configuration) {
		return ImportArtifactRequest{}, fmt.Errorf("cannot push artifact %s (kind %s) to the control plane: a project is required as the %q metadata annotation",
			artifact.UUID, artifact.Kind, commonconstants.AnnotationProjectID)
	}
	var deployedAt *time.Time
	if artifact.DeployedAt != nil {
		utc := artifact.DeployedAt.UTC()
		deployedAt = &utc
	} else if artifact.Kind == models.KindLlmProviderTemplate {
		// UpdatedAt is the template's effective deployment time
		utc := artifact.UpdatedAt.UTC()
		deployedAt = &utc
	}
	var properties map[string]interface{}
	if deployedAt != nil {
		properties = map[string]interface{}{
			deploymentRevisionProperty: deployedAt.Format(time.RFC3339Nano),
		}
	}
	return ImportArtifactRequest{
		DPID:          artifact.UUID,
		Configuration: configuration,
		Status:        string(artifact.DesiredState),
		CreatedAt:     artifact.CreatedAt.UTC(),
		UpdatedAt:     artifact.UpdatedAt.UTC(),
		DeployedAt:    deployedAt,
		Properties:    properties,
	}, nil
}

func MapToStruct(data map[string]interface{}, out interface{}) error {
	// Convert map -> JSON bytes
	jsonBytes, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("failed to marshal map to JSON: %w", err)
	}

	// Unmarshal JSON bytes -> target struct
	if err := json.Unmarshal(jsonBytes, out); err != nil {
		return fmt.Errorf("failed to unmarshal JSON to struct: %w", err)
	}

	return nil
}

// Note: WebSub HMAC secret fetching (platformHmacSecretInfo,
// platformHmacSecretsResponse, HmacSecretInfo, FetchWebSubAPIHmacSecrets) is
// NOT defined here. It is event-gateway-specific and owned by the
// event-gateway-controller module (event-gateway/gateway-controller/pkg/controlplanehooks),
// built on top of FetchResourceJSON above.

// CheckArtifactsExist checks which artifact UUIDs still exist on the platform.
// Returns the subset of provided UUIDs that exist. Used during sync to avoid
// deleting artifacts that still exist but have no active deployment.
func (s *APIUtilsService) CheckArtifactsExist(artifactIDs []string) ([]string, error) {
	if len(artifactIDs) == 0 {
		return nil, nil
	}

	existsURL := s.getBaseURL() + "/artifacts/exists"

	s.logger.Info("Checking artifact existence on platform",
		slog.String("url", existsURL),
		slog.Int("count", len(artifactIDs)),
	)

	requestBody := struct {
		ArtifactIDs []string `json:"artifactIds"`
	}{
		ArtifactIDs: artifactIDs,
	}
	jsonData, err := json.Marshal(requestBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal artifact existence request: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", existsURL, bytes.NewReader(jsonData))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Content-Type", "application/json")
	req.Header.Add("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to check artifact existence: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("artifact existence check failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var response struct {
		Artifacts []struct {
			ArtifactID string `json:"artifactId"`
			Exists     bool   `json:"exists"`
		} `json:"artifacts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, fmt.Errorf("failed to decode artifact existence response: %w", err)
	}

	// Extract only the IDs that exist
	var existingIDs []string
	for _, a := range response.Artifacts {
		if a.Exists {
			existingIDs = append(existingIDs, a.ArtifactID)
		}
	}

	s.logger.Info("Artifact existence check complete",
		slog.Int("requested", len(artifactIDs)),
		slog.Int("existing", len(existingIDs)),
	)

	return existingIDs, nil
}

// PlatformSecretMeta holds the metadata returned by GET /api/internal/v1/secrets.
// Value is non-nil only when the request included ?includeValues=true (startup bulk fetch).
type PlatformSecretMeta struct {
	ID          string  `json:"uuid"`
	Handle      string  `json:"handle"`
	DisplayName string  `json:"name"`
	Hash        string  `json:"hash"`
	Status      string  `json:"status"`
	Value       *string `json:"value,omitempty"`
}

type platformSecretsListResponse struct {
	List  []PlatformSecretMeta `json:"list"`
	Count int                  `json:"count"`
}

type platformSecretValueResponse struct {
	Value string `json:"value"`
}

// FetchPlatformSecrets retrieves secrets from the Platform API internal endpoint.
// If updatedAfter is non-nil, only secrets modified after that time are returned.
// If includeValues is true, decrypted plaintext values are included in the response
// (used on startup for a single bulk fetch instead of N per-secret round trips).
func (s *APIUtilsService) FetchPlatformSecrets(updatedAfter *time.Time, includeValues bool) ([]PlatformSecretMeta, error) {
	secretsURL := s.getBaseURL() + "/secrets"

	params := url.Values{}
	if updatedAfter != nil {
		params.Set("updatedAfter", updatedAfter.UTC().Format(time.RFC3339))
	}
	if includeValues {
		params.Set("includeValues", "true")
	}
	if len(params) > 0 {
		secretsURL += "?" + params.Encode()
	}

	s.logger.Info("Fetching platform secrets",
		slog.String("url", secretsURL),
		slog.Bool("includeValues", includeValues),
	)

	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, secretsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create secrets request: %w", err)
	}
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch platform secrets: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("platform secrets request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var listResp platformSecretsListResponse
	if err := json.NewDecoder(resp.Body).Decode(&listResp); err != nil {
		return nil, fmt.Errorf("failed to decode platform secrets response: %w", err)
	}

	return listResp.List, nil
}

// FetchPlatformSecretValue fetches the decrypted plaintext value of a secret from the
// Platform API internal endpoint GET /internal/v1/secrets/:handle/value.
// The Gateway authenticates using the same api-key header used for all Platform API calls.
func (s *APIUtilsService) FetchPlatformSecretValue(secretHandle string) (string, error) {
	valueURL := s.getBaseURL() + "/secrets/" + secretHandle + "/value"

	s.logger.Debug("Fetching platform secret value",
		slog.String("secret_handle", secretHandle),
		slog.String("url", valueURL),
	)

	ctx, cancel := context.WithTimeout(context.Background(), s.config.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, valueURL, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create secret value request: %w", err)
	}
	req.Header.Add("api-key", s.config.Token)
	req.Header.Add("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to fetch platform secret value: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("platform secret value request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var valueResp platformSecretValueResponse
	if err := json.NewDecoder(resp.Body).Decode(&valueResp); err != nil {
		return "", fmt.Errorf("failed to decode platform secret value response: %w", err)
	}

	return valueResp.Value, nil
}
