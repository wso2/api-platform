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

package platformapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/wso2/api-platform/tests/framework/core/actor"
	"github.com/wso2/api-platform/tests/framework/core/catalog/shared"
	"github.com/wso2/api-platform/tests/framework/core/components"
)

// EnvImagePlatformAPI names the environment variable used to override the Platform API image.
const EnvImagePlatformAPI = "PA_IMAGE"

const svcPlatformAPI = "platform-api"

const envWebhookSecret = "APIP_CP_WEBHOOK_SECRET"

// envHealthAllowedClients sets the clients the health endpoints answer.
const envHealthAllowedClients = "APIP_CP_HEALTH_ALLOWED_CLIENTS"

var webhookSecretState struct {
	sync.Once
	value string
}

// platformAPIBootAttempts caps retries of a failed platform-api boot
const platformAPIBootAttempts = 3

// PlatformAPI returns the Platform API component definition.
func PlatformAPI() *components.Definition {
	generated := map[string][]byte{
		"certs/api-portal-ca.pem": shared.APIPortalTLS().CertPEM,
		// The testbench specs service's certificate, for a block that imports OpenAPI documents
		// over HTTPS (overlays/platform-api-openapi-import.toml).
		"certs/specs-ca.pem": shared.SpecsTLS().CertPEM,
	}
	for name, content := range shared.ControlPlaneCrypto() {
		generated[name] = content
	}
	env := map[string]string{EnvImagePlatformAPI: shared.Image(EnvImagePlatformAPI, shared.PlatformAPIImage()).Ref}
	for key, value := range adminEnvironment() {
		env[key] = value
	}
	env[envWebhookSecret] = WebhookSecret()
	env[envHealthAllowedClients] = shared.HealthAllowedClients
	for key, value := range runtimeCoverageEnvironment() {
		env[key] = value
	}

	return &components.Definition{
		Name:         svcPlatformAPI,
		Alias:        svcPlatformAPI,
		AliasIsFixed: true,

		Compose: &components.ComposeSpec{
			ComposeFile: "tests/framework/core/catalog/platformapi/docker-compose.yaml",

			Env:            env,
			PrimaryService: svcPlatformAPI,
			Services:       []string{svcPlatformAPI},
			StagedFiles: map[string]string{
				"role-to-scope-mapping.yaml": "platform-api/resources/role-to-scope-mapping.yaml",
			},
			GeneratedFiles: generated,
			CoverageServices: []components.CoverageService{{
				Name: svcPlatformAPI, Types: []string{"go"},
			}},
			BootAttempts: platformAPIBootAttempts,
		},

		Endpoints: []components.Endpoint{
			{Name: "https", Port: 9243, Scheme: "https", AwaitListening: true},
		},

		Health: &components.HealthCheck{
			Endpoint: "https", Path: "/health", ExpectStatus: 200,
			Timeout: 120 * time.Second, Interval: 2 * time.Second,
		},

		Config: &components.ConfigInjection{
			BaseConfigPath:    "platform-api/config/config.toml",
			SharedOverlayPath: "tests/framework/core/catalog/overlays/platform-api-storage.toml",
			ContainerPath:     "/config.toml",
			Format:            components.TOML,
		},

		DB: &components.DBContract{
			Supported: []components.DBType{components.SQLite, components.Postgres, components.SQLServer},
			Schema: map[components.DBType][]string{
				components.Postgres:  {"platform-api/internal/database/schema.postgres.sql"},
				components.SQLServer: {"platform-api/internal/database/schema.sqlserver.sql"},
			},
			SelfMigrates: []components.DBType{components.SQLite},
			Env:          platformAPIDBEnv,
		},

		Provisions: provisionGatewayRegistration,

		Limits: components.ResourceLimits{CPUs: 1.5, MemoryMB: 2048},
	}
}

// WebhookSecret returns the per-process secret shared by the platform-api receiver and API
// Portal webhook registration steps.
func WebhookSecret() string {
	webhookSecretState.Do(func() {
		key, err := shared.HexKey(32)
		if err != nil {
			panic("catalog: generating webhook secret: " + err.Error())
		}
		webhookSecretState.value = key
	})
	return webhookSecretState.value
}

func adminEnvironment() map[string]string {
	admin := actor.Administrator()
	adminHash := passwordHash("APIP_CP_ADMIN_PASSWORD_HASH", admin.Password, "admin")
	developer := actor.Developer()
	developerHash := passwordHash("APIP_CP_DEVELOPER_PASSWORD_HASH", developer.Password, "developer")
	secondDeveloper := actor.SecondDeveloper()
	secondDeveloperHash := passwordHash("APIP_CP_DEVELOPER2_PASSWORD_HASH", secondDeveloper.Password, "second developer")
	publisher := actor.Publisher()
	publisherHash := passwordHash("APIP_CP_PUBLISHER_PASSWORD_HASH", publisher.Password, "publisher")
	narrow := actor.Narrow()
	narrowHash := passwordHash("APIP_CP_NARROW_PASSWORD_HASH", narrow.Password, "narrow")
	viewer := actor.Viewer()
	viewerHash := passwordHash("APIP_CP_VIEWER_PASSWORD_HASH", viewer.Password, "viewer")
	apiWriter := actor.APIWriter()
	apiWriterHash := passwordHash("APIP_CP_API_WRITER_PASSWORD_HASH", apiWriter.Password, "API writer")
	return map[string]string{
		"APIP_CP_ADMIN_USERNAME":           admin.Username,
		"APIP_CP_ADMIN_PASSWORD_HASH":      adminHash,
		"APIP_CP_DEVELOPER_USERNAME":       developer.Username,
		"APIP_CP_DEVELOPER_PASSWORD_HASH":  developerHash,
		"APIP_CP_DEVELOPER2_USERNAME":      secondDeveloper.Username,
		"APIP_CP_DEVELOPER2_PASSWORD_HASH": secondDeveloperHash,
		"APIP_CP_PUBLISHER_USERNAME":       publisher.Username,
		"APIP_CP_PUBLISHER_PASSWORD_HASH":  publisherHash,
		"APIP_CP_NARROW_USERNAME":          narrow.Username,
		"APIP_CP_NARROW_PASSWORD_HASH":     narrowHash,
		"APIP_CP_VIEWER_USERNAME":          viewer.Username,
		"APIP_CP_VIEWER_PASSWORD_HASH":     viewerHash,
		"APIP_CP_API_WRITER_USERNAME":      apiWriter.Username,
		"APIP_CP_API_WRITER_PASSWORD_HASH": apiWriterHash,
	}
}

func passwordHash(envKey, password, description string) string {
	hash := strings.TrimSpace(os.Getenv(envKey))
	if hash != "" {
		return hash
	}
	generated, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		panic("catalog: generating Platform API " + description + " password hash: " + err.Error())
	}
	return string(generated)
}

func runtimeCoverageEnvironment() map[string]string {
	if !shared.CoverageMode() {
		return nil
	}
	spec, err := BuildSpec("")
	if err != nil {
		panic("catalog: building Platform API coverage specification: " + err.Error())
	}
	env := make(map[string]string, len(spec.Coverage.Environment))
	for key, value := range spec.Coverage.Environment {
		env[key] = value
	}
	return env
}

// platformAPIClient returns an HTTP client that verifies the control plane's generated certificate.
func platformAPIClient() (*http.Client, error) {
	rootCAs, err := x509.SystemCertPool()
	if err != nil || rootCAs == nil {
		rootCAs = x509.NewCertPool()
	}
	if ok := rootCAs.AppendCertsFromPEM(shared.ControlPlaneCrypto()["certs/cert.pem"]); !ok {
		return nil, fmt.Errorf("loading the generated Platform API CA certificate")
	}

	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: rootCAs, ServerName: svcPlatformAPI},
		},
	}, nil
}

// platformAPIDBEnv converts a database DSN to the Platform API environment variables.
func platformAPIDBEnv(d components.DSN) map[string]string {
	env := map[string]string{"APIP_CP_DATABASE_DRIVER": string(d.Type)}
	switch d.Type {
	case components.SQLite:
		env["APIP_CP_DATABASE_DRIVER"] = "sqlite3"
		env["APIP_CP_DATABASE_PATH"] = d.FilePath
	case components.Postgres:
		env["APIP_CP_DATABASE_DRIVER"] = "postgres"
		env["APIP_CP_DATABASE_HOST"] = d.Host
		env["APIP_CP_DATABASE_PORT"] = strconv.Itoa(d.Port)
		env["APIP_CP_DATABASE_NAME"] = d.Database
		env["APIP_CP_DATABASE_USER"] = d.User
		env["APIP_CP_DATABASE_PASSWORD"] = d.Password
		env["APIP_CP_DATABASE_SSL_MODE"] = d.SSLMode
	case components.SQLServer:
		env["APIP_CP_DATABASE_DRIVER"] = "sqlserver"
		env["APIP_CP_DATABASE_HOST"] = d.Host
		env["APIP_CP_DATABASE_PORT"] = strconv.Itoa(d.Port)
		env["APIP_CP_DATABASE_NAME"] = d.Database
		env["APIP_CP_DATABASE_USER"] = d.User
		env["APIP_CP_DATABASE_PASSWORD"] = d.Password
	}
	return env
}

// provisionGatewayRegistration registers the gateway and returns its control-plane credentials.
func provisionGatewayRegistration(
	ctx context.Context, inst *components.Instance, dependent string,
) (map[string]string, error) {
	if dependent != "platform-gateway" && !strings.HasPrefix(dependent, "platform-gateway#") {
		return nil, nil
	}
	base, err := inst.URL("https")
	if err != nil {
		return nil, err
	}

	client, err := platformAPIClient()
	if err != nil {
		return nil, err
	}

	var bearer string
	if placement, ok := components.DependentWiring(ctx).(interface{ InSecondOrganization(string) bool }); ok &&
		placement.InSecondOrganization(dependent) {
		bearer, err = secondOrganizationBearer(ctx, client, base)
	} else {
		bearer, err = platformAPILogin(ctx, client, base, actor.Administrator())
	}
	if err != nil {
		return nil, err
	}

	gatewayHandle := "it-gateway"
	gatewaySuffix := ""
	if index := strings.LastIndex(dependent, "#"); index >= 0 {
		gatewaySuffix = "-" + dependent[index+1:]
	}
	gatewayHandle += gatewaySuffix

	const apiBase = "/api/v0.9"

	var created struct {
		ID   string `json:"id"`
		UUID string `json:"uuid"`
	}
	if err := platformAPICall(ctx, client, http.MethodPost, base+apiBase+"/gateways", bearer,
		map[string]any{
			"id":                gatewayHandle,
			"displayName":       gatewayHandle,
			"endpoints":         []string{"http://gateway-runtime" + gatewaySuffix + ":8080"},
			"functionalityType": shared.GatewayFunctionalityType(),
		}, &created); err != nil {
		return nil, fmt.Errorf("registering the gateway: %w", err)
	}

	id := created.UUID
	if id == "" {
		id = created.ID
	}
	if id == "" {
		return nil, fmt.Errorf("the control plane returned no gateway id")
	}

	var minted struct {
		Token string `json:"token"`
	}
	if err := platformAPICall(ctx, client, http.MethodPost,
		base+apiBase+"/gateways/"+id+"/tokens", bearer, map[string]any{}, &minted); err != nil {
		return nil, fmt.Errorf("minting the gateway token: %w", err)
	}
	if minted.Token == "" {
		return nil, fmt.Errorf("the control plane returned an empty gateway token")
	}

	return GatewayControlPlaneEnv(minted.Token), nil
}

// GatewayControlPlaneEnv is the environment that connects a gateway to the block's control
// plane with a registration token.
func GatewayControlPlaneEnv(token string) map[string]string {
	return map[string]string{
		"APIP_GW_CONTROLLER_CONTROLPLANE_HOST":                 svcPlatformAPI + ":9243",
		"APIP_GW_CONTROLLER_CONTROLPLANE_TOKEN":                token,
		"APIP_GW_CONTROLLER_CONTROLPLANE_INSECURE_SKIP_VERIFY": "true",
	}
}

// ControlPlaneLogin exchanges credentials for a control-plane bearer token.
func ControlPlaneLogin(ctx context.Context, base, username, password string) (string, error) {
	client, err := platformAPIClient()
	if err != nil {
		return "", err
	}
	return platformAPILogin(ctx, client, base,
		actor.Credentials{Username: username, Password: password})
}

// platformAPILogin exchanges credentials for a control-plane bearer token.
func platformAPILogin(
	ctx context.Context, client *http.Client, base string, admin actor.Credentials,
) (string, error) {
	form := url.Values{"username": {admin.Username}, "password": {admin.Password}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/api/portal/v0.9/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("logging in to the control plane: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != http.StatusOK || out.Token == "" {
		return "", fmt.Errorf("logging in as %q -> %d: %s", admin.Username, resp.StatusCode, bytes.TrimSpace(raw))
	}
	return out.Token, nil
}

// platformAPICall issues a JSON request and decodes the response.
func platformAPICall(
	ctx context.Context, client *http.Client, method, url, bearer string, body, out any,
) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s -> %d: %s", method, url, resp.StatusCode, bytes.TrimSpace(raw))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s %s returned unparseable JSON: %w: %s", method, url, err, raw)
	}
	return nil
}
