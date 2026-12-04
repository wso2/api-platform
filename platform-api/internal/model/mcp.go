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

package model

import "time"

type MCPProxy struct {
	UUID                      string                     `json:"uuid" db:"-"`
	Handle                    string                     `json:"id" db:"-"`
	OrganizationUUID          string                     `json:"organizationId" db:"-"`
	ProjectUUID               *string                    `json:"projectId" db:"-"`
	Name                      string                     `json:"name" db:"-"`
	Description               string                     `json:"description,omitempty" db:"-"`
	CreatedBy                 string                     `json:"createdBy,omitempty" db:"created_by"`
	UpdatedBy                 string                     `json:"updatedBy,omitempty" db:"updated_by"`
	Version                   string                     `json:"version" db:"-"`
	CreatedAt                 time.Time                  `json:"createdAt" db:"-"`
	UpdatedAt                 time.Time                  `json:"updatedAt" db:"-"`
	Configuration             MCPProxyConfiguration      `json:"configuration" db:"-"`
	Origin                    string                     `json:"origin,omitempty" db:"origin"`
	DataVersion               string                     `json:"dataVersion,omitempty" db:"data_version"`
	AssociatedGateways        []AssociatedGatewayMapping `json:"-" db:"-"`
	ReplaceAssociatedGateways bool                       `json:"-" db:"-"`
}

type MCPProxyConfiguration struct {
	Name         string                `json:"name" db:"-"`
	Version      string                `json:"version" db:"-"`
	Context      *string               `json:"context" db:"-"`
	Vhost        *string               `json:"vhost" db:"-"`
	SpecVersion  string                `json:"specVersion,omitempty" db:"-"`
	SpecVersions []string              `json:"specVersions,omitempty" db:"-"`
	Upstream     UpstreamConfig        `json:"upstream" db:"-"`
	Policies     []Policy              `json:"policies,omitempty" db:"-"`
	Capabilities *MCPProxyCapabilities `json:"capabilities,omitempty" db:"-"`
	// SubscriptionPlans lists the plan handles enabled for this proxy, as RestAPIConfig does.
	SubscriptionPlans []string `json:"subscriptionPlans,omitempty" db:"-"`
	// UpstreamSpecVersions is what the server reported at discovery. It declares nothing and
	// reaches no gateway: MCPProxyDeploymentSpec is an allow-list struct that omits it.
	UpstreamSpecVersions []string `json:"upstreamSpecVersions,omitempty" db:"-"`
}

type MCPProxyCapabilities struct {
	Prompts   *[]map[string]any `json:"prompts,omitempty"`
	Resources *[]map[string]any `json:"resources,omitempty"`
	Tools     *[]map[string]any `json:"tools,omitempty"`
}
