/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// ModelTarget is one upstream model a Model can be served by: a deployed
// LlmProvider and the model name that provider knows it by. Mirrors the
// management-API ModelTarget payload.
type ModelTarget struct {
	// Name is the model name sent to the provider, as the provider knows it.
	// For an Azure OpenAI provider this is the deployment name.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// Provider is the handle (metadata.name) of a deployed LlmProvider.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Provider string `json:"provider"`

	// Alias is a short name a routing policy's model fields may use for this
	// target in place of its name. Defaults to name, and unique within the Model.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=100
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9\-_]+$`
	Alias *string `json:"alias,omitempty"`

	// Auth is the credential the gateway presents to a provider reached through
	// its own route, as auth on an LlmProxy's provider. Required when that
	// route authenticates with api-key-auth; rejected for a provider with
	// exposure none.
	// +optional
	Auth *LLMUpstreamAuth `json:"auth,omitempty"`
}

// ModelRoutingPolicy names the routing policy that chooses a target per request.
type ModelRoutingPolicy struct {
	// Name is the routing policy name (for example model-round-robin).
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Version is the major-only routing policy version (for example v1).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^v\d+$`
	Version string `json:"version"`
}

// ModelRouting chooses between a Model's targets. Mirrors the management-API
// ModelRouting payload.
type ModelRouting struct {
	// Policy is the routing policy.
	// +kubebuilder:validation:Required
	Policy ModelRoutingPolicy `json:"policy"`

	// Params are the routing policy's parameters, exactly as the policy defines
	// them. A model field may name a target by its alias or its name.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	Params *runtime.RawExtension `json:"params,omitempty"`
}

// ModelConfigData mirrors the management-API ModelConfigData payload.
// +kubebuilder:validation:XValidation:rule="size(self.targets) <= 1 || has(self.routing)",message="routing is required when a Model has more than one target"
type ModelConfigData struct {
	// DisplayName is a human-readable Model name.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=100
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9\-_\. ]+$`
	DisplayName string `json:"displayName"`

	// Version is the semantic version of the Model (for example v1.0).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^v\d+\.\d+$`
	Version string `json:"version"`

	// ModelName is the name clients send for this Model. Unique across Models
	// on the gateway, and matched exactly and case-sensitively.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	ModelName string `json:"modelName"`

	// Endpoints are the handles of the ModelEndpoints that serve this Model,
	// for example openai, the endpoint the gateway provisions.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=253
	// +listType=set
	Endpoints []string `json:"endpoints"`

	// Targets are the upstream models this Model can be served by. The first
	// target serves a request the routing policy did not place.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	Targets []ModelTarget `json:"targets"`

	// Routing chooses between the targets; required with more than one.
	// +optional
	Routing *ModelRouting `json:"routing,omitempty"`

	// Policies apply to every request for this Model, after the endpoint's own
	// policies and before routing.
	// +optional
	Policies []Policy `json:"policies,omitempty"`

	// FaultPolicies run only when a request for this Model fails, before the
	// endpoint's own fault policies.
	// +optional
	FaultPolicies []Policy `json:"faultPolicies,omitempty"`

	// DeploymentState is deployed (the default) or undeployed. An undeployed
	// Model stops resolving on every endpoint but its configuration is kept.
	// +optional
	// +kubebuilder:validation:Enum=deployed;undeployed
	DeploymentState *string `json:"deploymentState,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:storageversion
//+kubebuilder:subresource:status
//+kubebuilder:resource:path=models,singular=model,shortName=mdl

// Model is the Schema for the models API: a model clients call by name on one
// or more ModelEndpoints, served by one or more LlmProviders.
type Model struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec is the Model configuration payload.
	// +kubebuilder:validation:Required
	Spec   ModelConfigData `json:"spec"`
	Status ResourceStatus  `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// ModelList contains a list of Model.
type ModelList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Model `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Model{}, &ModelList{})
}
