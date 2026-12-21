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

package oauth2

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/wso2/api-platform/tests/framework/testbench"
)

// maxClients bounds the registered clients a partition keeps.
const maxClients = 256

// registeredClient is a client registered through RFC 7591 dynamic client registration.
type registeredClient struct {
	id          string
	secret      string
	accessToken string
	issuedAt    int64
	metadata    map[string]any
}

// baseURL is the externally visible root of the request's partition.
func baseURL(r *http.Request) string {
	key, _ := testbench.PartitionKeyFromContext(r.Context())
	return "http://" + r.Host + "/" + key
}

// discovery serves an OpenID Connect discovery document for the partition.
func (s *Service) discovery(w http.ResponseWriter, r *http.Request) {
	base := baseURL(r)
	writeJSON(w, map[string]any{
		"issuer":                 base,
		"token_endpoint":         base + "/oauth2/token",
		"authorization_endpoint": base + "/oauth2/authorize",
		"registration_endpoint":  base + "/register",
		"jwks_uri":               base + "/jwks",
		"grant_types_supported":  []string{"client_credentials", "password"},
	})
}

// register creates a client (RFC 7591). The caller must present some credential, as a
// key manager's provisioning credential would; its value is not checked.
func (s *Service) register(w http.ResponseWriter, r *http.Request) {
	p, ok := s.scoped(r)
	if !ok {
		http.Error(w, "oauth2: missing partition", http.StatusInternalServerError)
		return
	}
	if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
		writeUnauthorized(w)
		return
	}
	metadata, ok := readMetadata(w, r)
	if !ok {
		return
	}
	id, err := randomHex(8)
	if err != nil {
		http.Error(w, "oauth2: generating a client id", http.StatusInternalServerError)
		return
	}
	secret, err := randomHex(16)
	if err != nil {
		http.Error(w, "oauth2: generating a client secret", http.StatusInternalServerError)
		return
	}
	accessToken, err := randomHex(16)
	if err != nil {
		http.Error(w, "oauth2: generating a registration token", http.StatusInternalServerError)
		return
	}
	client := &registeredClient{
		id:          "dcr-" + id,
		secret:      secret,
		accessToken: accessToken,
		issuedAt:    time.Now().Unix(),
		metadata:    metadata,
	}
	p.mu.Lock()
	if len(p.clients) >= maxClients {
		p.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "server_error", "too many registered clients")
		return
	}
	if p.clients == nil {
		p.clients = map[string]*registeredClient{}
	}
	p.clients[client.id] = client
	body := client.response(r, true)
	p.mu.Unlock()
	writeJSONStatus(w, http.StatusCreated, body)
}

// manageClient reads, replaces or deletes a registered client (RFC 7592) with the
// registration access token issued for it.
func (s *Service) manageClient(w http.ResponseWriter, r *http.Request) {
	p, ok := s.scoped(r)
	if !ok {
		http.Error(w, "oauth2: missing partition", http.StatusInternalServerError)
		return
	}
	id := r.PathValue("id")
	p.mu.Lock()
	client := p.clients[id]
	p.mu.Unlock()
	if client == nil {
		writeUnauthorized(w)
		return
	}
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || subtle.ConstantTimeCompare([]byte(token), []byte(client.accessToken)) != 1 {
		writeUnauthorized(w)
		return
	}
	switch r.Method {
	case http.MethodGet:
		p.mu.Lock()
		body := client.response(r, false)
		p.mu.Unlock()
		writeJSON(w, body)
	case http.MethodPut:
		metadata, ok := readMetadata(w, r)
		if !ok {
			return
		}
		if sent, _ := metadata["client_id"].(string); sent != client.id {
			writeError(w, http.StatusBadRequest, "invalid_client_metadata", "client_id must name this client")
			return
		}
		delete(metadata, "client_id")
		p.mu.Lock()
		client.metadata = metadata
		body := client.response(r, false)
		p.mu.Unlock()
		writeJSON(w, body)
	case http.MethodDelete:
		p.mu.Lock()
		delete(p.clients, id)
		p.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// registeredSecret reports whether id and secret name a client registered in p.
func registeredSecret(p *partition, id, secret string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	client := p.clients[id]
	return client != nil && subtle.ConstantTimeCompare([]byte(secret), []byte(client.secret)) == 1
}

// response is the client information response. The secret is returned only when the client
// is registered: a secret in a later response announces a rotated one. The caller holds the
// partition lock.
func (c *registeredClient) response(r *http.Request, withSecret bool) map[string]any {
	body := make(map[string]any, len(c.metadata)+6)
	for k, v := range c.metadata {
		body[k] = v
	}
	body["client_id"] = c.id
	if withSecret {
		body["client_secret"] = c.secret
	}
	body["client_id_issued_at"] = c.issuedAt
	body["client_secret_expires_at"] = 0
	body["registration_access_token"] = c.accessToken
	body["registration_client_uri"] = baseURL(r) + "/register/" + c.id
	return body
}

// readMetadata decodes a client metadata document, answering the error itself.
func readMetadata(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var metadata map[string]any
	if err := json.NewDecoder(r.Body).Decode(&metadata); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return nil, false
		}
		writeError(w, http.StatusBadRequest, "invalid_client_metadata", "the body must be a JSON object")
		return nil, false
	}
	if metadata == nil {
		writeError(w, http.StatusBadRequest, "invalid_client_metadata", "the body must be a JSON object")
		return nil, false
	}
	return metadata, true
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("reading random bytes: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func writeJSONStatus(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
