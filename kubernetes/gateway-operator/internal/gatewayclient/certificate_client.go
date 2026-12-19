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

package gatewayclient

import (
	"context"
	"encoding/json"
	"fmt"
)

// CertificateUploadPayload mirrors the management-API
// CertificateUploadRequest body expected at POST /certificates. Usage, Role,
// Match and PrivateKey are omitted when empty, so an upstream certificate is
// sent exactly as before they existed.
type CertificateUploadPayload struct {
	Name        string                   `json:"name"`
	Certificate string                   `json:"certificate"`
	Usage       string                   `json:"usage,omitempty"`
	Role        string                   `json:"role,omitempty"`
	Match       *CertificateMatchPayload `json:"match,omitempty"`
	PrivateKey  string                   `json:"privateKey,omitempty"`
}

// CertificateMatchPayload mirrors the management-API CertificateMatch.
type CertificateMatchPayload struct {
	DNSSANs []string `json:"dnsSANs,omitempty"`
	URISANs []string `json:"uriSANs,omitempty"`
}

// CertificateRotatePayload is the body of PUT /certificates/{id}. The gateway
// reads only the certificate and private key; name, usage, role and match stay
// as stored. Only usage identity certificates can be rotated.
type CertificateRotatePayload struct {
	Certificate string `json:"certificate"`
	PrivateKey  string `json:"privateKey"`
}

// CertificateCreateResponse captures the gateway-issued id (UUID) returned
// from POST /certificates and is parsed to populate Status.Id.
type CertificateCreateResponse struct {
	Id      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// UploadCertificate POSTs a CertificateUploadRequest payload and returns
// the parsed response (in particular the gateway-issued id).
func UploadCertificate(ctx context.Context, gatewayEndpoint string, payload CertificateUploadPayload, auth AuthHeaderFunc) (*CertificateCreateResponse, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal certificate payload: %w", err)
	}
	respBody, err := CreateResource(ctx, gatewayEndpoint, certificatesPath, body, PayloadContentTypeJSON, auth)
	if err != nil {
		return nil, err
	}
	var out CertificateCreateResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("decode certificate response: %w", err)
	}
	if out.Id == "" {
		return nil, fmt.Errorf("empty certificate id in gateway response")
	}
	return &out, nil
}

// RotateCertificate PUTs a new certificate chain and private key to
// /certificates/{id} for a usage identity certificate.
func RotateCertificate(ctx context.Context, gatewayEndpoint, id string, payload CertificateRotatePayload, auth AuthHeaderFunc) error {
	if id == "" {
		return &NonRetryableError{Err: fmt.Errorf("certificate id is required")}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return &NonRetryableError{Err: fmt.Errorf("marshal certificate payload: %w", err)}
	}
	_, err = UpdateResource(ctx, gatewayEndpoint, certificatesPath, id, body, PayloadContentTypeJSON, auth)
	return err
}

// DeleteCertificate DELETEs /certificates/{id}.
func DeleteCertificate(ctx context.Context, gatewayEndpoint, id string, auth AuthHeaderFunc) error {
	if id == "" {
		return fmt.Errorf("certificate id is required")
	}
	return DeleteResource(ctx, gatewayEndpoint, certificatesPath, id, auth)
}
