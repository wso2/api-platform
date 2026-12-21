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

package gateway

import (
	"fmt"
	"net/url"

	"github.com/wso2/api-platform/cli/utils"
)

// ResourceKind represents the type of gateway resource
const (
	ResourceKindRestAPI     = "RestApi"
	ResourceKindMCP         = "Mcp"
	ResourceKindLLMProvider = "LlmProvider"
	ResourceKindLLMProxy    = "LlmProxy"
	ResourceKindGraphQLAPI  = "GraphQLApi"
	ResourceKindBudget      = "Budget"
	ResourceKindSoapAPI     = "SoapApi"
)

// Resource represents a parsed gateway resource
type Resource struct {
	Kind    string
	Handle  string // metadata.name
	RawYAML []byte
}

// ResourceHandler defines the interface for handling different resource kinds
type ResourceHandler interface {
	// GetEndpoint returns the GET endpoint to check if resource exists
	GetEndpoint(handle string) string

	// CreateEndpoint returns the POST endpoint to create a new resource
	CreateEndpoint() string

	// UpdateEndpoint returns the PUT endpoint to update an existing resource
	UpdateEndpoint(handle string) string
}

// RestAPIHandler handles RestApi kind resources
type RestAPIHandler struct{}

func (h *RestAPIHandler) GetEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayAPIByIDPath, handle)
}

func (h *RestAPIHandler) CreateEndpoint() string {
	return utils.GatewayAPIsPath
}

func (h *RestAPIHandler) UpdateEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayAPIByIDPath, handle)
}

// MCPHandler handles mcp kind resources
type MCPHandler struct{}

func (h *MCPHandler) GetEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayMCPProxyByIDPath, handle)
}

func (h *MCPHandler) CreateEndpoint() string {
	return utils.GatewayMCPProxiesPath
}

func (h *MCPHandler) UpdateEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayMCPProxyByIDPath, handle)
}

// LLMProviderHandler handles LlmProvider kind resources
type LLMProviderHandler struct{}

func (h *LLMProviderHandler) GetEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayLLMProviderByIDPath, handle)
}

func (h *LLMProviderHandler) CreateEndpoint() string {
	return utils.GatewayLLMProvidersPath
}

func (h *LLMProviderHandler) UpdateEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayLLMProviderByIDPath, handle)
}

// LLMProxyHandler handles LlmProxy kind resources
type LLMProxyHandler struct{}

func (h *LLMProxyHandler) GetEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayLLMProxyByIDPath, handle)
}

func (h *LLMProxyHandler) CreateEndpoint() string {
	return utils.GatewayLLMProxiesPath
}

func (h *LLMProxyHandler) UpdateEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayLLMProxyByIDPath, handle)
}

// GraphQLAPIHandler handles GraphQLApi kind resources
type GraphQLAPIHandler struct{}

func (h *GraphQLAPIHandler) GetEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayGraphQLAPIByIDPath, handle)
}

func (h *GraphQLAPIHandler) CreateEndpoint() string {
	return utils.GatewayGraphQLAPIsPath
}

func (h *GraphQLAPIHandler) UpdateEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayGraphQLAPIByIDPath, handle)
}

// BudgetHandler handles Budget kind resources
type BudgetHandler struct{}

func (h *BudgetHandler) GetEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayBudgetByIDPath, handle)
}

func (h *BudgetHandler) CreateEndpoint() string {
	return utils.GatewayBudgetsPath
}

func (h *BudgetHandler) UpdateEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewayBudgetByIDPath, handle)
}

// SoapAPIHandler handles SoapApi kind resources
type SoapAPIHandler struct{}

// The handle is escaped into the path, as `ap gateway soap-api get` and `delete` do, so a
// handle such as "calculator#blue" addresses that API rather than "calculator".
func (h *SoapAPIHandler) GetEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewaySoapAPIByIDPath, url.PathEscape(handle))
}

func (h *SoapAPIHandler) CreateEndpoint() string {
	return utils.GatewaySoapAPIsPath
}

func (h *SoapAPIHandler) UpdateEndpoint(handle string) string {
	return fmt.Sprintf(utils.GatewaySoapAPIByIDPath, url.PathEscape(handle))
}

// GetResourceHandler returns the appropriate handler for a resource kind
func GetResourceHandler(kind string) ResourceHandler {
	switch kind {
	case ResourceKindRestAPI:
		return &RestAPIHandler{}
	case ResourceKindMCP:
		return &MCPHandler{}
	case ResourceKindLLMProvider:
		return &LLMProviderHandler{}
	case ResourceKindLLMProxy:
		return &LLMProxyHandler{}
	case ResourceKindGraphQLAPI:
		return &GraphQLAPIHandler{}
	case ResourceKindBudget:
		return &BudgetHandler{}
	case ResourceKindSoapAPI:
		return &SoapAPIHandler{}
	default:
		return nil
	}
}
