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

package controlplane

import (
	"time"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// DeploymentAckMessage represents the acknowledgement message sent back to the control plane
// after a gateway has processed a deployment or undeployment event.
type DeploymentAckMessage struct {
	Type    string               `json:"type"` // always "deployment.ack"
	Payload DeploymentAckPayload `json:"payload"`
}

// DeploymentAckPayload contains the details of the deployment acknowledgement
type DeploymentAckPayload struct {
	DeploymentID string    `json:"deploymentId"`
	ArtifactID   string    `json:"artifactId"`
	ResourceType string    `json:"resourceType"` // "api", "llmprovider", "llmproxy", "mcpproxy", "Agent"
	Action       string    `json:"action"`       // "deploy", "undeploy"
	Status       string    `json:"status"`       // "success", "failed"
	PerformedAt  time.Time `json:"performedAt"`
	ErrorCode    string    `json:"errorCode,omitempty"`
	// ErrorMessage says what failed, for a failed deploy whose cause the gateway can name (a Model's validation
	// errors, naming the endpoint and provider). Optional: control planes that predate it ignore it.
	ErrorMessage string `json:"errorMessage,omitempty"`
}

// ConnectionAckMessage represents the acknowledgment message sent by the control plane
// upon successful WebSocket connection establishment
type ConnectionAckMessage struct {
	Type         string `json:"type"`         // Message type (always "connection.ack")
	GatewayID    string `json:"gatewayId"`    // Gateway UUID
	ConnectionID string `json:"connectionId"` // Unique connection UUID
	Timestamp    string `json:"timestamp"`    // RFC3339 timestamp
}

// APIDeployedEventPayload represents the payload of an API deployment event
type APIDeployedEventPayload struct {
	APIID        string    `json:"apiId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// APIDeployedEvent represents the complete API deployment event
type APIDeployedEvent struct {
	Type          string                  `json:"type"`
	Payload       APIDeployedEventPayload `json:"payload"`
	Timestamp     string                  `json:"timestamp"`
	CorrelationID string                  `json:"correlationId"`
}

// LLMProviderDeployedEventPayload represents the payload of an LLM provider deployment event
type LLMProviderDeployedEventPayload struct {
	ProviderID   string    `json:"providerId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// LLMProviderDeployedEvent represents the complete LLM provider deployment event
type LLMProviderDeployedEvent struct {
	Type          string                          `json:"type"`
	Payload       LLMProviderDeployedEventPayload `json:"payload"`
	Timestamp     string                          `json:"timestamp"`
	CorrelationID string                          `json:"correlationId"`
}

// LLMProviderUndeployedEventPayload represents the payload of an LLM provider undeployment event
type LLMProviderUndeployedEventPayload struct {
	ProviderID   string    `json:"providerId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// LLMProviderUndeployedEvent represents the complete LLM provider undeployment event
type LLMProviderUndeployedEvent struct {
	Type          string                            `json:"type"`
	Payload       LLMProviderUndeployedEventPayload `json:"payload"`
	Timestamp     string                            `json:"timestamp"`
	CorrelationID string                            `json:"correlationId"`
}

// LLMProxyDeployedEventPayload represents the payload of an LLM proxy deployment event
type LLMProxyDeployedEventPayload struct {
	ProxyID      string    `json:"proxyId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// LLMProxyDeployedEvent represents the complete LLM proxy deployment event
type LLMProxyDeployedEvent struct {
	Type          string                       `json:"type"`
	Payload       LLMProxyDeployedEventPayload `json:"payload"`
	Timestamp     string                       `json:"timestamp"`
	CorrelationID string                       `json:"correlationId"`
}

// LLMProxyUndeployedEventPayload represents the payload of an LLM proxy undeployment event
type LLMProxyUndeployedEventPayload struct {
	ProxyID      string    `json:"proxyId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// LLMProxyUndeployedEvent represents the complete LLM proxy undeployment event
type LLMProxyUndeployedEvent struct {
	Type          string                         `json:"type"`
	Payload       LLMProxyUndeployedEventPayload `json:"payload"`
	Timestamp     string                         `json:"timestamp"`
	CorrelationID string                         `json:"correlationId"`
}

// APIUndeployedEventPayload represents the payload of an API undeployment event
type APIUndeployedEventPayload struct {
	APIID        string    `json:"apiId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// APIUndeployedEvent represents the complete API undeployment event
type APIUndeployedEvent struct {
	Type          string                    `json:"type"`
	Payload       APIUndeployedEventPayload `json:"payload"`
	Timestamp     string                    `json:"timestamp"`
	CorrelationID string                    `json:"correlationId"`
}

// APIDeletedEventPayload represents the payload of an API deletion event
type APIDeletedEventPayload struct {
	APIID string `json:"apiId"`
}

// APIDeletedEvent represents the complete API deletion event
type APIDeletedEvent struct {
	Type          string                 `json:"type"`
	Payload       APIDeletedEventPayload `json:"payload"`
	Timestamp     string                 `json:"timestamp"`
	CorrelationID string                 `json:"correlationId"`
}

// APIKeyCreatedEventPayload represents the payload of an API key created event.
type APIKeyCreatedEventPayload struct {
	UUID          string  `json:"uuid"` // UUID v7 from platform API for cross-system correlation
	ApiId         string  `json:"apiId"`
	ApiKeyHashes  string  `json:"apiKeyHashes"`   // JSON string of hashed API key values keyed by algorithm e.g. {"sha256": "<hash>"}
	MaskedApiKey  string  `json:"maskedApiKey"`   // Masked representation of the API key for display
	Name          string  `json:"name,omitempty"` // URL-safe identifier (3-63 chars, lowercase alphanumeric with hyphens)
	ExternalRefId *string `json:"externalRefId,omitempty"`
	ExpiresAt     *string `json:"expiresAt,omitempty"` // ISO 8601 format
	ExpiresIn     *struct {
		Duration int    `json:"duration,omitempty"`
		Unit     string `json:"unit,omitempty"`
	} `json:"expiresIn,omitempty"`
	Issuer    *string `json:"issuer,omitempty"` // nil if not provided by the platform API
	CreatedAt string  `json:"createdAt"`        // RFC3339 timestamp from platform API
	UpdatedAt string  `json:"updatedAt"`        // RFC3339 timestamp from platform API
}

// APIKeyCreatedEvent represents the complete API key created event
type APIKeyCreatedEvent struct {
	Type          string                    `json:"type"`
	Payload       APIKeyCreatedEventPayload `json:"payload"`
	Timestamp     string                    `json:"timestamp"`
	CorrelationID string                    `json:"correlationId"`
	UserId        string                    `json:"userId"`
}

type APIKeyUpdatedEventPayload struct {
	ApiId         string  `json:"apiId"`
	KeyName       string  `json:"keyName"`
	ApiKeyHashes  string  `json:"apiKeyHashes"` // JSON string of hashed API key values keyed by algorithm e.g. {"sha256": "<hash>"}
	MaskedApiKey  string  `json:"maskedApiKey"` // Masked representation of the API key for display
	ExternalRefId *string `json:"externalRefId"`
	ExpiresAt     *string `json:"expiresAt,omitempty"` // ISO 8601 format
	ExpiresIn     *struct {
		Duration int    `json:"duration,omitempty"`
		Unit     string `json:"unit,omitempty"`
	} `json:"expiresIn,omitempty"`
	Issuer    *string `json:"issuer,omitempty"` // nil if not provided by the platform API
	UpdatedAt string  `json:"updatedAt"`        // RFC3339 timestamp from platform API
}

// APIKeyUpdatedEvent represents the complete API key updated event
type APIKeyUpdatedEvent struct {
	Type          string                    `json:"type"`
	Payload       APIKeyUpdatedEventPayload `json:"payload"`
	Timestamp     string                    `json:"timestamp"`
	CorrelationID string                    `json:"correlationId"`
	UserId        string                    `json:"userId"`
}

// APIKeyRevokedEventPayload represents the payload of an API key revoked event
type APIKeyRevokedEventPayload struct {
	ApiId   string `json:"apiId"`
	KeyName string `json:"keyName"`
}

// APIKeyRevokedEvent represents the complete API key revoked event
type APIKeyRevokedEvent struct {
	Type          string                    `json:"type"`
	Payload       APIKeyRevokedEventPayload `json:"payload"`
	Timestamp     string                    `json:"timestamp"`
	CorrelationID string                    `json:"correlationId"`
	UserId        string                    `json:"userId"`
}

// MCPProxyDeployedEventPayload represents the payload of an MCP proxy deployment event
type MCPProxyDeployedEventPayload struct {
	ProxyID      string    `json:"proxyId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// MCPProxyDeployedEvent represents the complete MCP proxy deployment event
type MCPProxyDeployedEvent struct {
	Type          string                       `json:"type"`
	Payload       MCPProxyDeployedEventPayload `json:"payload"`
	Timestamp     string                       `json:"timestamp"`
	CorrelationID string                       `json:"correlationId"`
}

// MCPProxyUndeployedEventPayload represents the payload of an MCP proxy undeployment event
type MCPProxyUndeployedEventPayload struct {
	ProxyID      string    `json:"proxyId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// MCPProxyUndeployedEvent represents the complete MCP proxy undeployment event
type MCPProxyUndeployedEvent struct {
	Type          string                         `json:"type"`
	Payload       MCPProxyUndeployedEventPayload `json:"payload"`
	Timestamp     string                         `json:"timestamp"`
	CorrelationID string                         `json:"correlationId"`
}

// LLMProviderDeletedEventPayload represents the payload of an LLM provider deletion event
type LLMProviderDeletedEventPayload struct {
	ProviderID string `json:"providerId"`
}

// LLMProviderDeletedEvent represents the complete LLM provider deletion event
type LLMProviderDeletedEvent struct {
	Type          string                         `json:"type"`
	Payload       LLMProviderDeletedEventPayload `json:"payload"`
	Timestamp     string                         `json:"timestamp"`
	CorrelationID string                         `json:"correlationId"`
}

// LLMProviderTemplateEventPayload is the payload of an llmprovidertemplate.created, .updated or .deleted event: the
// control plane names the template, and the gateway fetches the template itself.
type LLMProviderTemplateEventPayload struct {
	TemplateHandle string `json:"templateHandle"`
}

// LLMProviderTemplateEvent is an llmprovidertemplate.created, .updated or .deleted event.
type LLMProviderTemplateEvent struct {
	Type          string                          `json:"type"`
	Payload       LLMProviderTemplateEventPayload `json:"payload"`
	Timestamp     string                          `json:"timestamp"`
	CorrelationID string                          `json:"correlationId"`
}

// LLMProxyDeletedEventPayload represents the payload of an LLM proxy deletion event
type LLMProxyDeletedEventPayload struct {
	ProxyID string `json:"proxyId"`
}

// LLMProxyDeletedEvent represents the complete LLM proxy deletion event
type LLMProxyDeletedEvent struct {
	Type          string                      `json:"type"`
	Payload       LLMProxyDeletedEventPayload `json:"payload"`
	Timestamp     string                      `json:"timestamp"`
	CorrelationID string                      `json:"correlationId"`
}

// MCPProxyDeletedEventPayload represents the payload of an MCP proxy deletion event
type MCPProxyDeletedEventPayload struct {
	ProxyID string `json:"proxyId"`
}

// MCPProxyDeletedEvent represents the complete MCP proxy deletion event
type MCPProxyDeletedEvent struct {
	Type          string                      `json:"type"`
	Payload       MCPProxyDeletedEventPayload `json:"payload"`
	Timestamp     string                      `json:"timestamp"`
	CorrelationID string                      `json:"correlationId"`
}

// AgentDeployedEventPayload represents the payload of an Agent deployment event
type AgentDeployedEventPayload struct {
	ProxyID      string    `json:"proxyId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// AgentDeployedEvent represents the complete Agent deployment event
type AgentDeployedEvent struct {
	Type          string                    `json:"type"`
	Payload       AgentDeployedEventPayload `json:"payload"`
	Timestamp     string                    `json:"timestamp"`
	CorrelationID string                    `json:"correlationId"`
}

// AgentUndeployedEventPayload represents the payload of an Agent undeployment event
type AgentUndeployedEventPayload struct {
	ProxyID      string    `json:"proxyId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// AgentUndeployedEvent represents the complete Agent undeployment event
type AgentUndeployedEvent struct {
	Type          string                      `json:"type"`
	Payload       AgentUndeployedEventPayload `json:"payload"`
	Timestamp     string                      `json:"timestamp"`
	CorrelationID string                      `json:"correlationId"`
}

// AgentDeletedEventPayload represents the payload of an Agent deletion event
type AgentDeletedEventPayload struct {
	ProxyID string `json:"proxyId"`
}

// AgentDeletedEvent represents the complete Agent deletion event
type AgentDeletedEvent struct {
	Type          string                   `json:"type"`
	Payload       AgentDeletedEventPayload `json:"payload"`
	Timestamp     string                   `json:"timestamp"`
	CorrelationID string                   `json:"correlationId"`
}

// GraphQLAPIDeployedEventPayload represents the payload of a GraphQL API deployment event
type GraphQLAPIDeployedEventPayload struct {
	ApiId        string    `json:"apiId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// GraphQLAPIDeployedEvent represents the complete GraphQL API deployment event
type GraphQLAPIDeployedEvent struct {
	Type          string                         `json:"type"`
	Payload       GraphQLAPIDeployedEventPayload `json:"payload"`
	Timestamp     string                         `json:"timestamp"`
	CorrelationID string                         `json:"correlationId"`
}

// GraphQLAPIUndeployedEventPayload represents the payload of a GraphQL API undeployment event
type GraphQLAPIUndeployedEventPayload struct {
	ApiId        string    `json:"apiId"`
	DeploymentID string    `json:"deploymentId"`
	PerformedAt  time.Time `json:"performedAt"`
}

// GraphQLAPIUndeployedEvent represents the complete GraphQL API undeployment event
type GraphQLAPIUndeployedEvent struct {
	Type          string                           `json:"type"`
	Payload       GraphQLAPIUndeployedEventPayload `json:"payload"`
	Timestamp     string                           `json:"timestamp"`
	CorrelationID string                           `json:"correlationId"`
}

// GraphQLAPIDeletedEventPayload represents the payload of a GraphQL API deletion event
type GraphQLAPIDeletedEventPayload struct {
	ApiId string `json:"apiId"`
}

// GraphQLAPIDeletedEvent represents the complete GraphQL API deletion event
type GraphQLAPIDeletedEvent struct {
	Type          string                        `json:"type"`
	Payload       GraphQLAPIDeletedEventPayload `json:"payload"`
	Timestamp     string                        `json:"timestamp"`
	CorrelationID string                        `json:"correlationId"`
}

// Note: WebSub/WebBroker deploy/undeploy/delete event payload types
// (WebSubAPIDeployedEvent, WebBrokerAPIDeployedEvent, etc.) are NOT defined
// here. They are event-gateway-specific and owned by the
// event-gateway-controller module (event-gateway/gateway-controller/pkg/controlplanehooks),
// which implements controlplane.ControlPlaneEventGatewayHooks.

// SubscriptionCreatedEventPayload represents the payload of a subscription created event.
type SubscriptionCreatedEventPayload struct {
	APIID                 string `json:"apiId"`
	SubscriptionID        string `json:"subscriptionId"`
	ApplicationID         string `json:"applicationId,omitempty"`
	SubscriptionToken     string `json:"subscriptionToken"`
	SubscriptionPlanId    string `json:"subscriptionPlanId,omitempty"`
	Status                string `json:"status"`
	BillingCustomerID     string `json:"billingCustomerId,omitempty"`
	BillingSubscriptionID string `json:"billingSubscriptionId,omitempty"`
}

// SubscriptionCreatedEvent represents the complete subscription.created event.
type SubscriptionCreatedEvent struct {
	Type          string                          `json:"type"`
	Payload       SubscriptionCreatedEventPayload `json:"payload"`
	Timestamp     string                          `json:"timestamp"`
	CorrelationID string                          `json:"correlationId"`
}

// SubscriptionUpdatedEventPayload represents the payload of a subscription updated event.
type SubscriptionUpdatedEventPayload struct {
	APIID                 string `json:"apiId"`
	SubscriptionID        string `json:"subscriptionId"`
	ApplicationID         string `json:"applicationId,omitempty"`
	SubscriptionToken     string `json:"subscriptionToken"`
	SubscriptionPlanId    string `json:"subscriptionPlanId,omitempty"`
	Status                string `json:"status"`
	BillingCustomerID     string `json:"billingCustomerId,omitempty"`
	BillingSubscriptionID string `json:"billingSubscriptionId,omitempty"`
}

// SubscriptionUpdatedEvent represents the complete subscription.updated event.
type SubscriptionUpdatedEvent struct {
	Type          string                          `json:"type"`
	Payload       SubscriptionUpdatedEventPayload `json:"payload"`
	Timestamp     string                          `json:"timestamp"`
	CorrelationID string                          `json:"correlationId"`
}

// SubscriptionDeletedEventPayload represents the payload of a subscription deleted event.
type SubscriptionDeletedEventPayload struct {
	APIID             string `json:"apiId"`
	SubscriptionID    string `json:"subscriptionId"`
	ApplicationID     string `json:"applicationId,omitempty"`
	SubscriptionToken string `json:"subscriptionToken"`
}

// SubscriptionDeletedEvent represents the complete subscription.deleted event.
type SubscriptionDeletedEvent struct {
	Type          string                          `json:"type"`
	Payload       SubscriptionDeletedEventPayload `json:"payload"`
	Timestamp     string                          `json:"timestamp"`
	CorrelationID string                          `json:"correlationId"`
}

// SubscriptionPlanCreatedEventPayload represents the payload of a subscriptionPlan.created event.
type SubscriptionPlanCreatedEventPayload struct {
	PlanId             string     `json:"planId"`
	PlanName           string     `json:"planName"`
	BillingPlan        string     `json:"billingPlan,omitempty"`
	StopOnQuotaReach   bool       `json:"stopOnQuotaReach"`
	ThrottleLimitCount *int       `json:"throttleLimitCount,omitempty"`
	ThrottleLimitUnit  string     `json:"throttleLimitUnit,omitempty"`
	ExpiryTime         *time.Time `json:"expiryTime,omitempty"`
	Status             string     `json:"status"`
	// Conditions are the plan's conditions; absent from control planes that predate them.
	Conditions []models.SubscriptionPlanCondition `json:"conditions"`
}

// SubscriptionPlanCreatedEvent represents the complete subscriptionPlan.created event.
type SubscriptionPlanCreatedEvent struct {
	Type          string                              `json:"type"`
	Payload       SubscriptionPlanCreatedEventPayload `json:"payload"`
	Timestamp     string                              `json:"timestamp"`
	CorrelationID string                              `json:"correlationId"`
}

// SubscriptionPlanUpdatedEventPayload represents the payload of a subscriptionPlan.updated event.
type SubscriptionPlanUpdatedEventPayload struct {
	PlanId             string     `json:"planId"`
	PlanName           string     `json:"planName"`
	BillingPlan        string     `json:"billingPlan,omitempty"`
	StopOnQuotaReach   bool       `json:"stopOnQuotaReach"`
	ThrottleLimitCount *int       `json:"throttleLimitCount,omitempty"`
	ThrottleLimitUnit  string     `json:"throttleLimitUnit,omitempty"`
	ExpiryTime         *time.Time `json:"expiryTime,omitempty"`
	Status             string     `json:"status"`
	// Conditions are the plan's conditions; absent from control planes that predate them.
	Conditions []models.SubscriptionPlanCondition `json:"conditions"`
}

// SubscriptionPlanUpdatedEvent represents the complete subscriptionPlan.updated event.
type SubscriptionPlanUpdatedEvent struct {
	Type          string                              `json:"type"`
	Payload       SubscriptionPlanUpdatedEventPayload `json:"payload"`
	Timestamp     string                              `json:"timestamp"`
	CorrelationID string                              `json:"correlationId"`
}

// SubscriptionPlanDeletedEventPayload represents the payload of a subscriptionPlan.deleted event.
type SubscriptionPlanDeletedEventPayload struct {
	PlanId   string `json:"planId"`
	PlanName string `json:"planName"`
}

// SubscriptionPlanDeletedEvent represents the complete subscriptionPlan.deleted event.
type SubscriptionPlanDeletedEvent struct {
	Type          string                              `json:"type"`
	Payload       SubscriptionPlanDeletedEventPayload `json:"payload"`
	Timestamp     string                              `json:"timestamp"`
	CorrelationID string                              `json:"correlationId"`
}

// ApplicationKeyMappingPayload represents a single application to API key mapping entry.
type ApplicationKeyMappingPayload struct {
	ApiKeyUuid string `json:"apiKeyUuid"`
}

// ApplicationUpdatedEventPayload represents the payload for application mapping updates.
type ApplicationUpdatedEventPayload struct {
	ApplicationId   string                         `json:"applicationId"`
	ApplicationUuid string                         `json:"applicationUuid"`
	ApplicationName string                         `json:"applicationName"`
	ApplicationType string                         `json:"applicationType"`
	Mappings        []ApplicationKeyMappingPayload `json:"mappings"`
}

// ApplicationUpdatedEvent represents the complete application updated event.
type ApplicationUpdatedEvent struct {
	Type          string                         `json:"type"`
	Payload       ApplicationUpdatedEventPayload `json:"payload"`
	Timestamp     string                         `json:"timestamp"`
	CorrelationID string                         `json:"correlationId"`
	UserId        string                         `json:"userId"`
}

// BudgetEvent is a budget.created or budget.updated event.
type BudgetEvent struct {
	Type          string                   `json:"type"`
	Payload       utils.ControlPlaneBudget `json:"payload"`
	Timestamp     string                   `json:"timestamp"`
	CorrelationID string                   `json:"correlationId"`
}

// BudgetDeletedEvent is a budget.deleted event.
type BudgetDeletedEvent struct {
	Type    string `json:"type"`
	Payload struct {
		BudgetID string `json:"budgetId"`
	} `json:"payload"`
	Timestamp     string `json:"timestamp"`
	CorrelationID string `json:"correlationId"`
}

// ModelDeployedEventPayload is the payload of a model.deployed event: the
// control plane deployed a Model, by its UUID, to this gateway.
type ModelDeployedEventPayload struct {
	ModelID        string    `json:"modelId"`
	DeploymentID   string    `json:"deploymentId"`
	PerformedAt    time.Time `json:"performedAt"`
	GatewayID      string    `json:"gatewayId,omitempty"`
	OrganizationID string    `json:"organizationId,omitempty"`
	Status         string    `json:"status,omitempty"`
}

// ModelDeployedEvent is the complete model.deployed event.
type ModelDeployedEvent struct {
	Type          string                    `json:"type"`
	Payload       ModelDeployedEventPayload `json:"payload"`
	Timestamp     string                    `json:"timestamp"`
	CorrelationID string                    `json:"correlationId"`
}

// ModelUndeployedEventPayload is the payload of a model.undeployed event.
// DeploymentID is optional: when sent it is checked against the current
// deployment and echoed in the ack, as for the other kinds.
type ModelUndeployedEventPayload struct {
	ModelID        string    `json:"modelId"`
	DeploymentID   string    `json:"deploymentId,omitempty"`
	PerformedAt    time.Time `json:"performedAt"`
	GatewayID      string    `json:"gatewayId,omitempty"`
	OrganizationID string    `json:"organizationId,omitempty"`
}

// ModelUndeployedEvent is the complete model.undeployed event.
type ModelUndeployedEvent struct {
	Type          string                      `json:"type"`
	Payload       ModelUndeployedEventPayload `json:"payload"`
	Timestamp     string                      `json:"timestamp"`
	CorrelationID string                      `json:"correlationId"`
}

// ModelDeletedEventPayload is the payload of a model.deleted event.
type ModelDeletedEventPayload struct {
	ModelID        string `json:"modelId"`
	GatewayID      string `json:"gatewayId,omitempty"`
	OrganizationID string `json:"organizationId,omitempty"`
}

// ModelDeletedEvent is the complete model.deleted event.
type ModelDeletedEvent struct {
	Type          string                   `json:"type"`
	Payload       ModelDeletedEventPayload `json:"payload"`
	Timestamp     string                   `json:"timestamp"`
	CorrelationID string                   `json:"correlationId"`
}

// ModelEndpointDeployedEventPayload is the payload of a modelendpoint.deployed
// event: the control plane deployed a model endpoint, by its UUID, to this gateway.
type ModelEndpointDeployedEventPayload struct {
	EndpointID     string    `json:"endpointId"`
	DeploymentID   string    `json:"deploymentId"`
	PerformedAt    time.Time `json:"performedAt"`
	GatewayID      string    `json:"gatewayId,omitempty"`
	OrganizationID string    `json:"organizationId,omitempty"`
	Status         string    `json:"status,omitempty"`
}

// ModelEndpointDeployedEvent is the complete modelendpoint.deployed event.
type ModelEndpointDeployedEvent struct {
	Type          string                            `json:"type"`
	Payload       ModelEndpointDeployedEventPayload `json:"payload"`
	Timestamp     string                            `json:"timestamp"`
	CorrelationID string                            `json:"correlationId"`
}

// ModelEndpointUndeployedEventPayload is the payload of a
// modelendpoint.undeployed event. DeploymentID is optional, as for Models.
type ModelEndpointUndeployedEventPayload struct {
	EndpointID     string    `json:"endpointId"`
	DeploymentID   string    `json:"deploymentId,omitempty"`
	PerformedAt    time.Time `json:"performedAt"`
	GatewayID      string    `json:"gatewayId,omitempty"`
	OrganizationID string    `json:"organizationId,omitempty"`
}

// ModelEndpointUndeployedEvent is the complete modelendpoint.undeployed event.
type ModelEndpointUndeployedEvent struct {
	Type          string                              `json:"type"`
	Payload       ModelEndpointUndeployedEventPayload `json:"payload"`
	Timestamp     string                              `json:"timestamp"`
	CorrelationID string                              `json:"correlationId"`
}

// ModelEndpointDeletedEventPayload is the payload of a modelendpoint.deleted event.
type ModelEndpointDeletedEventPayload struct {
	EndpointID     string `json:"endpointId"`
	GatewayID      string `json:"gatewayId,omitempty"`
	OrganizationID string `json:"organizationId,omitempty"`
}

// ModelEndpointDeletedEvent is the complete modelendpoint.deleted event.
type ModelEndpointDeletedEvent struct {
	Type          string                           `json:"type"`
	Payload       ModelEndpointDeletedEventPayload `json:"payload"`
	Timestamp     string                           `json:"timestamp"`
	CorrelationID string                           `json:"correlationId"`
}
