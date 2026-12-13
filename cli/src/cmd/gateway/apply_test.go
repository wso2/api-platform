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

package gateway

import (
	"net/http"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/wso2/api-platform/cli/internal/config"
	"github.com/wso2/api-platform/cli/internal/gateway"
	"github.com/wso2/api-platform/cli/test/testutil"
)

func newApplyTestClient(t *testing.T, handler http.HandlerFunc) *gateway.Client {
	t.Helper()
	testutil.WithTempHome(t)
	server := testutil.NewGatewayServer(t, handler)
	testutil.WriteCLIConfig(t, &config.Config{
		CurrentPlatform: "default",
		Platforms: map[string]*config.Platform{
			"default": {
				Gateways:      map[string]*config.Gateway{"test-gateway": {Server: server.URL, Auth: config.AuthConfig{Type: "none"}}},
				ActiveGateway: "test-gateway",
			},
		},
	})
	cmd := &cobra.Command{}
	gateway.AddSelectionFlags(cmd)
	client, err := gateway.NewClientFromCommand(cmd)
	if err != nil {
		t.Fatalf("NewClientFromCommand: %v", err)
	}
	return client
}

func soapResource() gateway.Resource {
	return gateway.Resource{
		Kind:    gateway.ResourceKindSoapAPI,
		Handle:  "calculator",
		RawYAML: []byte("apiVersion: gateway.api-platform.wso2.com/v1\nkind: SoapApi\nmetadata:\n  name: calculator\n"),
	}
}

// A gateway that predates SOAP APIs has no /soap-apis routes at all: apply says so instead
// of failing the create with an unexplained 404, and never sends the create.
func TestApplyResource_SoapAPIOnAGatewayWithoutSoapSupport(t *testing.T) {
	posted := false
	client := newApplyTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posted = true
		}
		w.WriteHeader(http.StatusNotFound)
	})

	err := applyResource(client, gateway.GetResourceHandler(gateway.ResourceKindSoapAPI), soapResource())
	if err == nil || !strings.Contains(err.Error(), "does not support SoapApi resources") {
		t.Fatalf("expected an unsupported-gateway error, got %v", err)
	}
	if posted {
		t.Fatal("the create must not be sent to a gateway without SOAP support")
	}
}

// Positive control: a gateway that serves SOAP APIs answers the collection, and the SOAP API
// is created.
func TestApplyResource_CreatesASoapAPI(t *testing.T) {
	var posted string
	client := newApplyTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/soap-apis":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","count":0,"soapApis":[]}`))
		case r.Method == http.MethodGet:
			w.WriteHeader(http.StatusNotFound) // /soap-apis/calculator: not there yet
		case r.Method == http.MethodPost:
			posted = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"metadata":{"name":"calculator"},"status":{"state":"deployed"}}`))
		}
	})

	if err := applyResource(client, gateway.GetResourceHandler(gateway.ResourceKindSoapAPI), soapResource()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if posted != "/soap-apis" {
		t.Fatalf("expected a POST to /soap-apis, got %q", posted)
	}
}
