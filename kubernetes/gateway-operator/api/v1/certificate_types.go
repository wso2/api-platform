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

package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// CertificateUsage says what a certificate is for on the gateway.
type CertificateUsage string

const (
	// CertificateUsageUpstream is backend trust: the certificate joins the trust used
	// to verify HTTPS backends.
	CertificateUsageUpstream CertificateUsage = "upstream"
	// CertificateUsageDownstream is a client certificate authority that authenticates
	// mutual-TLS callers (the mtls-auth policy).
	CertificateUsageDownstream CertificateUsage = "downstream"
	// CertificateUsageIdentity is a gateway identity: a certificate chain and private
	// key the gateway presents to backends that require mutual TLS.
	CertificateUsageIdentity CertificateUsage = "identity"
)

// CertificateRole says how the gateway uses a downstream or identity certificate.
type CertificateRole string

const (
	// CertificateRoleClient validates a client certificate presented directly on the
	// mTLS connection. It is the gateway's default for usage downstream.
	CertificateRoleClient CertificateRole = "client"
	// CertificateRoleRelay validates a client certificate relayed in a header by a
	// terminating load balancer.
	CertificateRoleRelay CertificateRole = "relay"
	// CertificateRoleDefault marks the identity presented to HTTPS backends whose
	// upstream definition names no tls identity.
	CertificateRoleDefault CertificateRole = "default"
)

// CertificateMatch narrows a role relay entry to the connections it vouches for.
// +kubebuilder:validation:MinProperties=1
type CertificateMatch struct {
	// DNSSANs lists the accepted DNS subject alternative names.
	// +optional
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`\S`
	DNSSANs []string `json:"dnsSANs,omitempty"`

	// URISANs lists the accepted URI subject alternative names.
	// +optional
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=2048
	// +kubebuilder:validation:items:Pattern=`\S`
	URISANs []string `json:"uriSANs,omitempty"`
}

// CertificateSpec mirrors the management-API CertificateUploadRequest, with
// the PEM bytes expressed as a SecretValueSource so production-grade
// certificates can be referenced from a Kubernetes Secret rather than
// inlined into the CR. The certificate's name on the gateway is the CR's
// metadata.name, which is what upstream tls and mtls-auth references use.
//
// The gateway-controller assigns a UUID id on first upload that the
// controller persists to .status.id. Usage, role and match cannot change after
// upload. A usage identity certificate is rotated in place with
// PUT /certificates/{status.id} when its certificate or private key changes. The
// gateway cannot replace any other usage, so its certificate cannot change after
// upload either; a changed Secret sets Programmed to False.
//
// +kubebuilder:validation:XValidation:rule="has(self.privateKey) == ((has(self.usage) ? self.usage : 'upstream') == 'identity')",message="privateKey is required for usage identity and not allowed for any other usage"
// +kubebuilder:validation:XValidation:rule="!has(self.privateKey) || has(self.privateKey.valueFrom)",message="privateKey must come from a Secret (valueFrom); an inline value is not allowed"
// +kubebuilder:validation:XValidation:rule="!has(self.privateKey) || !has(self.privateKey.valueFrom) || !has(self.privateKey.valueFrom.optional) || !self.privateKey.valueFrom.optional",message="privateKey.valueFrom.optional must not be true"
// +kubebuilder:validation:XValidation:rule="!has(self.role) || (self.role == 'default' ? (has(self.usage) ? self.usage : 'upstream') == 'identity' : (has(self.usage) ? self.usage : 'upstream') == 'downstream')",message="role client and relay apply only to usage downstream; role default applies only to usage identity"
// +kubebuilder:validation:XValidation:rule="!has(self.match) || (has(self.role) && self.role == 'relay')",message="match applies only to role relay"
// +kubebuilder:validation:XValidation:rule="(has(self.usage) ? self.usage : 'upstream') == (has(oldSelf.usage) ? oldSelf.usage : 'upstream')",message="usage is immutable; delete and recreate the Certificate to change it"
// +kubebuilder:validation:XValidation:rule="(has(self.role) ? self.role : ((has(self.usage) ? self.usage : 'upstream') == 'downstream' ? 'client' : 'none')) == (has(oldSelf.role) ? oldSelf.role : ((has(oldSelf.usage) ? oldSelf.usage : 'upstream') == 'downstream' ? 'client' : 'none'))",message="role is immutable; delete and recreate the Certificate to change it"
// +kubebuilder:validation:XValidation:rule="has(self.match) == has(oldSelf.match) && (!has(self.match) || self.match == oldSelf.match)",message="match is immutable; delete and recreate the Certificate to change it"
type CertificateSpec struct {
	// DisplayName is a human-readable label for the certificate, shown by the
	// control plane. It is not sent to the gateway: the gateway names the
	// certificate after the CR's metadata.name.
	// +kubebuilder:validation:Required
	DisplayName string `json:"displayName"`

	// Certificate is the PEM-encoded X.509 certificate (single or bundle). For
	// usage identity it is the chain presented to backends, leaf first. Only a
	// usage identity certificate can change after upload.
	// +kubebuilder:validation:Required
	Certificate SecretValueSource `json:"certificate"`

	// Usage says what the certificate is for: backend trust used to verify HTTPS
	// upstream connections (upstream, the default), a client certificate authority
	// that authenticates mutual-TLS callers (downstream), or a gateway identity
	// presented to backends that require mutual TLS (identity). Immutable.
	// +optional
	// +kubebuilder:default=upstream
	// +kubebuilder:validation:Enum=upstream;downstream;identity
	Usage CertificateUsage `json:"usage,omitempty"`

	// Role says how the gateway uses the certificate. With usage downstream,
	// client (the gateway's default) validates a client certificate presented on
	// the mTLS connection, and relay validates one relayed in a header by a
	// terminating load balancer. With usage identity, default makes this the
	// identity presented to backends whose upstream definition names no tls
	// identity. Not allowed with usage upstream. Immutable.
	// +optional
	// +kubebuilder:validation:Enum=client;relay;default
	Role CertificateRole `json:"role,omitempty"`

	// Match narrows a role relay entry to the connections it vouches for. Only
	// valid with role relay, and lists at least one of dnsSANs and uriSANs. Immutable.
	// +optional
	Match *CertificateMatch `json:"match,omitempty"`

	// PrivateKey is the PEM-encoded, unencrypted private key matching the leaf
	// certificate. Required for usage identity and not allowed otherwise. It must
	// come from a Secret (valueFrom), for example the tls.key of a
	// kubernetes.io/tls Secret.
	// +optional
	PrivateKey *SecretValueSource `json:"privateKey,omitempty"`
}

// CertificateStatus is the observed state of a Certificate.
type CertificateStatus struct {
	ResourceStatus `json:",inline"`

	// UploadedSHA256 is a SHA-256 over the certificate, and for usage identity the
	// private key, that the gateway accepted. The operator writes it in the same
	// status update as id and compares the Secret against it to detect a change
	// after upload.
	// +optional
	UploadedSHA256 string `json:"uploadedSHA256,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:storageversion
//+kubebuilder:subresource:status
//+kubebuilder:resource:path=certificates,singular=certificate,shortName=cert
//+kubebuilder:printcolumn:name="Usage",type=string,JSONPath=`.spec.usage`
//+kubebuilder:printcolumn:name="Role",type=string,JSONPath=`.spec.role`
//+kubebuilder:printcolumn:name="Programmed",type=string,JSONPath=`.status.conditions[?(@.type=="Programmed")].status`
//+kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// The API server drops status on create, so the name rule checks new resources only
// and a Certificate stored before the rule existed stays writable. The certificate
// rule applies once the operator has uploaded the certificate (status.id is set).
//+kubebuilder:validation:XValidation:rule="has(self.status) || self.metadata.name.size() <= 100",message="metadata.name must be at most 100 characters, the gateway's limit for certificate names"
//+kubebuilder:validation:XValidation:rule="!has(oldSelf.status) || !has(oldSelf.status.id) || oldSelf.status.id == '' || !has(self.spec) || !has(oldSelf.spec) || (has(self.spec.usage) ? self.spec.usage : 'upstream') == 'identity' || self.spec.certificate == oldSelf.spec.certificate",message="certificate cannot change after upload except for usage identity; the gateway cannot replace it in place, so add a Certificate under a new name"

// Certificate is the Schema for the certificates API.
type Certificate struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   CertificateSpec   `json:"spec,omitempty"`
	Status CertificateStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// CertificateList contains a list of Certificate.
type CertificateList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Certificate `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Certificate{}, &CertificateList{})
}
