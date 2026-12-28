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

// ModelEndpointTransformer converts the endpoint's inbound format to a
// provider's, for the providers it matches. Mirrors the management-API
// ModelEndpointTransformer payload.
// +kubebuilder:validation:XValidation:rule="has(self.provider) != has(self.template)",message="exactly one of provider or template must be set"
// +kubebuilder:validation:XValidation:rule="self.type == 'none' || has(self.version)",message="version is required unless type is none"
type ModelEndpointTransformer struct {
	// Provider is the LlmProvider handle this entry applies to. Wins over a
	// template entry.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Provider *string `json:"provider,omitempty"`

	// Template is the provider template handle or template group this entry
	// applies to.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Template *string `json:"template,omitempty"`

	// Type is an installed transformer policy name, or none for a provider that
	// already speaks the endpoint's format.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Type string `json:"type"`

	// Version is the major-only transformer policy version (for example v1).
	// +optional
	// +kubebuilder:validation:Pattern=`^v\d+$`
	Version *string `json:"version,omitempty"`

	// Params are passed to the transformer. The gateway injects providerId.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	Params *runtime.RawExtension `json:"params,omitempty"`

	// UpstreamPaths are the paths the transformer writes upstream, used only to
	// check that a provider reached through its own route allows them.
	// +optional
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=512
	UpstreamPaths []string `json:"upstreamPaths,omitempty"`
}

// ModelEndpointConfigData mirrors the management-API ModelEndpointConfigData
// payload.
type ModelEndpointConfigData struct {
	// DisplayName is a human-readable endpoint name, unique among the gateway's
	// model endpoints.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9\-_\. ]+$`
	DisplayName string `json:"displayName"`

	// Version is the semantic version of the endpoint (for example v1.0).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^v\d+\.\d+$`
	Version string `json:"version"`

	// Context is the base path the endpoint is served at. Required for every
	// endpoint but openai, whose context the gateway configuration sets.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=200
	// +kubebuilder:validation:Pattern=`^\/([a-zA-Z0-9_\-\/]*[^\/])?$`
	Context *string `json:"context,omitempty"`

	// Vhost is the virtual host the endpoint is served on; the gateway's default
	// vhost when absent.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^(\*\.|[a-zA-Z0-9](?:[a-zA-Z0-9\-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}$`
	Vhost *string `json:"vhost,omitempty"`

	// InboundTemplate is the provider template describing the wire format
	// clients send: openai (the default), anthropic or gemini.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	InboundTemplate *string `json:"inboundTemplate,omitempty"`

	// Policies run first in every Model chain and in the catalog chain. When
	// omitted, the gateway applies api-key-auth on Authorization: Bearer <key>.
	// An explicit list is used as given, so an empty list serves the endpoint
	// without authentication; a pointer keeps that empty list in the payload.
	// +optional
	Policies *[]Policy `json:"policies,omitempty"`

	// FaultPolicies run when any request on the endpoint fails, after a Model's
	// own fault policies.
	// +optional
	FaultPolicies []Policy `json:"faultPolicies,omitempty"`

	// Transformers convert the endpoint's inbound format to a provider's. A
	// provider whose template is the inbound template needs none.
	// +optional
	// +kubebuilder:validation:MaxItems=128
	Transformers []ModelEndpointTransformer `json:"transformers,omitempty"`

	// Resilience configures route timeouts for the endpoint's dispatch and
	// catalog operations.
	// +optional
	Resilience *Resilience `json:"resilience,omitempty"`

	// DeploymentState is deployed (the default) or undeployed. An undeployed
	// endpoint serves nothing; its Models and keys are kept.
	// +optional
	// +kubebuilder:validation:Enum=deployed;undeployed
	DeploymentState *string `json:"deploymentState,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:storageversion
//+kubebuilder:subresource:status
//+kubebuilder:resource:path=modelendpoints,singular=modelendpoint,shortName=mdlep

// ModelEndpoint is the Schema for the modelendpoints API: an inbound LLM API
// (context, auth and wire format) that serves the Models naming it.
type ModelEndpoint struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec is the model endpoint configuration payload.
	// +kubebuilder:validation:Required
	Spec   ModelEndpointConfigData `json:"spec"`
	Status ResourceStatus          `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// ModelEndpointList contains a list of ModelEndpoint.
type ModelEndpointList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ModelEndpoint `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ModelEndpoint{}, &ModelEndpointList{})
}
