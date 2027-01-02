/*
 * Copyright (c) 2026-2027, Choreo Labs LLC. (https://choreolabs.com).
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

package platformgateway

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	koanftoml "github.com/knadh/koanf/parsers/toml/v2"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/wso2/api-platform/tests/framework/core/assets"
	frameworkbuilder "github.com/wso2/api-platform/tests/framework/core/builder"
	"github.com/wso2/api-platform/tests/framework/core/catalog/shared"
	"github.com/wso2/api-platform/tests/framework/core/components"
	"github.com/wso2/api-platform/tests/framework/testbench/services/entra"
)

type policyRecordingRunner struct {
	commands []frameworkbuilder.Command
	failAt   int
}

func (r *policyRecordingRunner) Run(_ context.Context, command frameworkbuilder.Command) error {
	r.commands = append(r.commands, command)
	if r.failAt > 0 && len(r.commands) == r.failAt {
		return fmt.Errorf("synthetic command failure")
	}
	return nil
}

func unitRepoRoot(t *testing.T) string {
	t.Helper()
	root, ok := shared.RepoRootFromCallerFile()
	require.True(t, ok, "repository root not found")
	return root
}

func gatewayControllersPolicySource(t *testing.T) string {
	t.Helper()
	root := unitRepoRoot(t)
	source := filepath.Join(root, "..", "gateway-controllers", "policies")
	info, err := os.Stat(source)
	if os.IsNotExist(err) {
		t.Skipf("gateway-controllers policy checkout is not present at %s", source)
	}
	require.NoError(t, err, "gateway-controllers policy checkout is required at %s", source)
	require.True(t, info.IsDir(), "gateway-controllers policy checkout is not a directory: %s", source)
	return filepath.Join("..", "gateway-controllers", "policies")
}

// composeFile is the gateway stack the suite actually runs.
func composeFile(t *testing.T) map[string]any {
	t.Helper()
	return composeFileNamed(t, "docker-compose.yaml")
}

func composeFileNamed(t *testing.T, name string) map[string]any {
	t.Helper()

	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)

	path := filepath.Join(filepath.Dir(thisFile), name)
	raw, err := os.ReadFile(path)
	require.NoError(t, err, "cannot read %s", path)

	rendered := strings.ReplaceAll(string(raw), "${INSTANCE:-}", "")
	var doc map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(rendered), &doc), "%s is not valid YAML", path)
	return doc
}

// composeServiceEnv returns a service's `environment:` list as a map.
//
// Only the KEY=VALUE list form is understood, which is the form this file uses. A mapping-form
// environment block would silently return nothing, so the caller asserts non-emptiness rather
// than trusting a zero result.
func composeServiceEnv(t *testing.T, service string) map[string]string {
	t.Helper()
	return composeServiceEnvIn(t, composeFile(t), service)
}

func composeServiceEnvIn(t *testing.T, doc map[string]any, service string) map[string]string {
	t.Helper()

	services, ok := doc["services"].(map[string]any)
	require.True(t, ok, "compose file has no services map")

	svc, ok := services[service].(map[string]any)
	require.True(t, ok, "compose file has no %q service", service)

	env := map[string]string{}
	entries, ok := svc["environment"].([]any)
	if !ok {
		return env
	}
	for _, e := range entries {
		s, ok := e.(string)
		if !ok {
			continue
		}
		if k, v, found := strings.Cut(s, "="); found {
			env[k] = v
		}
	}
	return env
}

// TestComposeCarriesTheControllerITVars verifies parity between the service definition and
// the Compose stack used by integration tests.
func TestComposeCarriesTheControllerITVars(t *testing.T) {
	composeEnv := composeServiceEnv(t, "gateway-controller")
	require.NotEmpty(t, composeEnv,
		"the gateway-controller service has no parseable environment: list — if it was "+
			"converted to the mapping form, composeServiceEnv needs updating, otherwise this "+
			"test silently guards nothing")

	definitionEnv := GatewayController().Env

	for key, want := range definitionEnv {
		if !strings.HasPrefix(key, "IT_") {
			continue
		}
		got, present := composeEnv[key]
		require.True(t, present,
			"%s is missing from docker-compose.yaml", key)
		require.Equal(t, want, got,
			"%s disagrees between GatewayController() (%q) and the compose file (%q)",
			key, want, got)
	}
}

func TestPlatformGatewayDefinition(t *testing.T) {
	definition := PlatformGateway()
	require.Equal(t, "platform-gateway", definition.Name)
	require.True(t, definition.IsCompose())
	require.Equal(t, "gateway-runtime", definition.Compose.PrimaryService)
	require.ElementsMatch(t, []string{"gateway-controller", "gateway-runtime"}, definition.Compose.Services)
	for _, endpoint := range []string{"http", "https", "rest", "admin"} {
		_, ok := definition.Endpoint(endpoint)
		require.True(t, ok, endpoint)
	}
}

func TestPlatformGatewayVersionUpdatesBothServices(t *testing.T) {
	t.Setenv(shared.EnvCoverageMode, "false")
	definition := PlatformGateway().WithImageVersion("legacy")

	require.Equal(t, "ghcr.io/wso2/api-platform/gateway-controller:legacy",
		definition.Compose.Env["PG_CONTROLLER_IMAGE"])
	require.Equal(t, "ghcr.io/wso2/api-platform/gateway-runtime:legacy",
		definition.Compose.Env["PG_RUNTIME_IMAGE"])
}

func TestPlatformGatewayReleasedConfigProfilesUseOfficialBases(t *testing.T) {
	definition := PlatformGateway()
	for version, want := range map[string]string{
		"1.1.0": "tests/framework/core/catalog/platformgateway/resources/1.1.0/config.toml",
		"1.2.0": "tests/framework/core/catalog/platformgateway/resources/1.2.0/config.toml",
	} {
		selected, err := definition.WithReleaseVersion(version)
		require.NoError(t, err)
		require.Equal(t, want, selected.Config.BaseConfigPath)
		require.Equal(t,
			"tests/framework/core/catalog/platformgateway/resources/"+version+"/gateway-controller-storage.toml",
			selected.Config.SharedOverlayPath)
	}

	_, err := definition.WithReleaseVersion("1.3.0")
	require.ErrorContains(t, err, `no profile for version "1.3.0"`)

	runtimeDefinition := GatewayRuntime()
	runtimeConfig, err := runtimeDefinition.WithReleaseVersion("1.1.0")
	require.NoError(t, err)
	require.Empty(t, runtimeConfig.Config.SharedOverlayPath)

	legacy, err := definition.WithReleaseVersion("1.1.0")
	require.NoError(t, err)
	require.Equal(t, "/api/admin/v0.9/health", legacy.Health.Path)
	current, err := definition.WithReleaseVersion("1.2.0")
	require.NoError(t, err)
	require.Equal(t, "/api/admin/v1/health", current.Health.Path)
}

func TestPlatformGatewayReleasedConfigProfilesAssembleVersionSpecificLayers(t *testing.T) {
	root := unitRepoRoot(t)
	for version, wantLiteralEnv := range map[string]bool{"1.1.0": false, "1.2.0": true} {
		t.Run(version, func(t *testing.T) {
			definition, err := PlatformGateway().WithConfigVersion(version)
			require.NoError(t, err)
			content, err := components.Assemble(definition.Config, root, "", components.Vars{components.VarBlock: "gateway"})
			require.NoError(t, err)

			config := string(content)
			require.Contains(t, config, "username = 'consumer'")
			require.Contains(t, config, "enabled = true")
			require.Equal(t, wantLiteralEnv, strings.Contains(config, "{{ env"))
		})
	}
}

// TestComposeRuntimeBoundsItsShutdownDrain verifies the configured graceful shutdown period.
//
// Asserted on the compose file rather than trusted to a comment because the failure is silent —
// tests still pass, teardown just costs a forced 10s per container and no process exits cleanly.
func TestComposeRuntimeBoundsItsShutdownDrain(t *testing.T) {
	env := composeServiceEnv(t, "gateway-runtime")

	drain, ok := env["ROUTER_DRAIN_MIN_TIME_SECONDS"]
	require.True(t, ok,
		"gateway-runtime does not set ROUTER_DRAIN_MIN_TIME_SECONDS. The entrypoint's own default "+
			"leaves less headroom inside docker's 10s stop timeout than the suites need")
	require.Equal(t, "2", drain,
		"ROUTER_DRAIN_MIN_TIME_SECONDS is %q; it must stay well inside docker's stop timeout", drain)
	require.Equal(t, drain, env["ROUTER_DRAIN_TIME_SECONDS"],
		"released gateways read only the earlier name, so it must carry the same value")

	doc := composeFile(t)
	services := doc["services"].(map[string]any)
	runtime := services["gateway-runtime"].(map[string]any)
	require.Equal(t, "30s", runtime["stop_grace_period"],
		"gateway-runtime must raise stop_grace_period above the drain, so a later increase to "+
			"ROUTER_DRAIN_MIN_TIME_SECONDS cannot silently reintroduce the mid-drain SIGKILL")
}

// A policy fetching keys from the testbench OIDC provider over HTTPS must verify the provider's
// certificate, not skip verification, so the runtime has to trust it: the certificate is staged
// next to the Jev one and mounted into the directory SSL_CERT_DIR names.
func TestRuntimeTrustsTheTestbenchOIDCCertificate(t *testing.T) {
	staged := gatewayGeneratedFiles()
	require.Equal(t, shared.IdentityProviderTLS().CertPEM, staged["testbench-ca/oidc.pem"],
		"the staged OIDC certificate must be the one the testbench identity provider serves")

	doc := composeFile(t)
	runtime := doc["services"].(map[string]any)["gateway-runtime"].(map[string]any)
	require.Contains(t, runtime["volumes"],
		"./testbench-ca/oidc.pem:/etc/testbench-ca/oidc.pem:ro",
		"gateway-runtime does not mount the OIDC certificate into /etc/testbench-ca")
	require.Contains(t, runtime["environment"], "SSL_CERT_DIR=/etc/ssl/certs:/etc/testbench-ca",
		"gateway-runtime does not read extra trusted certificates from /etc/testbench-ca")
}

// TestComposeCarriesTheAzureWorkloadIdentity verifies the runtime gets what the AKS Workload
// Identity webhook gives a pod: the identity, the authority (the testbench Entra mock over the TLS
// the runtime trusts) and a readable federated token file, with an empty alternative a block can
// stage instead. It also gets the managed identity endpoint Azure Container Apps gives an app: the
// mock's identity endpoint under the block's partition, and the identity header the mock requires.
func TestComposeCarriesTheAzureWorkloadIdentity(t *testing.T) {
	env := composeServiceEnv(t, "gateway-runtime")
	require.Equal(t, "7f3c2a10-4b5e-4c6d-8e9f-0a1b2c3d4e5f", env["AZURE_TENANT_ID"])
	require.Equal(t, "5d6e7f80-91a2-4b3c-8d4e-5f6a7b8c9d0e", env["AZURE_CLIENT_ID"])
	require.Equal(t, "/var/run/secrets/azure/tokens/azure-identity-token", env["AZURE_FEDERATED_TOKEN_FILE"])
	require.Equal(t, fmt.Sprintf("https://testbench:%d/", entra.TLSPort), env["AZURE_AUTHORITY_HOST"])
	require.Equal(t, fmt.Sprintf("https://testbench:%d/${BLOCK}/msi/token", entra.TLSPort), env["IDENTITY_ENDPOINT"])
	require.Equal(t, entra.IdentityHeader, env["IDENTITY_HEADER"])
	require.NotContains(t, env, "AZURE_IMDS_TOKEN_ENDPOINT")

	services := composeFile(t)["services"].(map[string]any)
	volumes, ok := services["gateway-runtime"].(map[string]any)["volumes"].([]any)
	require.True(t, ok, "gateway-runtime has no volumes list")
	require.Contains(t, volumes, "./azure-identity-token:/var/run/secrets/azure/tokens/azure-identity-token:ro")

	staged := PlatformGateway().Compose.StagedFiles
	require.Equal(t, azureIdentityTokenFile, staged["azure-identity-token"])
	// The Azure Identity SDK sends the file's bytes as the client assertion unchanged, so the token
	// has no trailing newline, as Kubernetes writes a projected token.
	for file, want := range map[string]string{
		azureIdentityTokenFile:      "testbench-federated-identity-token",
		azureIdentityTokenEmptyFile: "",
	} {
		raw, err := os.ReadFile(assets.Resolve("", file))
		require.NoError(t, err, "%s must be embedded", file)
		require.Equal(t, want, string(raw), file)
	}
}

func TestPlatformGatewayCoverageEnvironmentFollowsRunMode(t *testing.T) {
	t.Setenv(shared.EnvCoverageMode, "false")
	require.NotContains(t, PlatformGateway().Compose.Env, "GOCOVERDIR")

	t.Setenv(shared.EnvCoverageMode, "true")
	require.Equal(t, "/coverage", PlatformGateway().Compose.Env["GOCOVERDIR"])
}

func TestBuildSourceWithPoliciesStagesCompletePolicyTree(t *testing.T) {
	root := unitRepoRoot(t)
	source := gatewayControllersPolicySource(t)
	runner := &policyRecordingRunner{}

	images, err := BuildSourceWithPolicies(context.Background(), root, "1.2.0-SNAPSHOT", source, runner, false)
	require.NoError(t, err)
	require.Contains(t, images.Controller, "local/apip-gateway-controller:framework-1.2.0-snapshot-policies-")
	require.Contains(t, images.Runtime, "local/apip-gateway-runtime:framework-1.2.0-snapshot-policies-")
	require.Len(t, runner.commands, 4)
	require.Contains(t, strings.Join(runner.commands[0].Args, " "), "--build-context")
	require.Contains(t, strings.Join(runner.commands[0].Args, " "), "dev-policies=")
	require.Contains(t, strings.Join(runner.commands[0].Args, " "), images.Runtime)
	require.Contains(t, strings.Join(runner.commands[3].Args, " "), images.Controller)
	require.Equal(t, root, runner.commands[0].Directory)
}

func TestStagePolicyWorkspaceGeneratesDeterministicManifest(t *testing.T) {
	root := unitRepoRoot(t)
	source, err := os.MkdirTemp(root, ".framework-policy-source-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(source)) })
	for _, policy := range []struct {
		name    string
		version string
	}{{"z-policy", "v1.0.0"}, {"a-policy", "v2.0.0"}} {
		dir := filepath.Join(source, policy.name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "policy-definition.yaml"), []byte(
			"name: "+policy.name+"\nversion: "+policy.version+"\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "policy.go"), []byte("package policy\n"), 0o644))
	}

	relative, err := filepath.Rel(root, source)
	require.NoError(t, err)
	workspace, err := stagePolicyWorkspace(root, relative, nil, true)
	require.NoError(t, err)
	data, err := os.ReadFile(workspace.BuildFile)
	require.NoError(t, err)
	var manifest policyBuildFile
	require.NoError(t, yaml.Unmarshal(data, &manifest))
	require.Equal(t, "v1", manifest.Version)
	require.Equal(t, []policyBuildEntry{
		{Name: "a-policy", FilePath: "policies/a-policy"},
		{Name: "z-policy", FilePath: "policies/z-policy"},
	}, manifest.Policies)
	sourceData, err := os.ReadFile(filepath.Join(workspace.Target, "build.yaml"))
	require.NoError(t, err)
	var sourceManifest policyBuildFile
	require.NoError(t, yaml.Unmarshal(sourceData, &sourceManifest))
	require.Equal(t, "dev-policies/a-policy", sourceManifest.Policies[0].FilePath)
	require.NotEmpty(t, workspace.Digest)

	workspace.close()
	_, err = os.Stat(workspace.Root)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestBuildVersionedWithPoliciesUsesGatewayBuilderAndDerivedImages(t *testing.T) {
	root := unitRepoRoot(t)
	source := gatewayControllersPolicySource(t)
	runner := &policyRecordingRunner{}

	images, err := BuildVersionedWithPolicies(context.Background(), root, "1.2.0-SNAPSHOT", source,
		"ghcr.io/wso2/api-platform/gateway-controller:1.2.0-SNAPSHOT",
		"ghcr.io/wso2/api-platform/gateway-runtime:1.2.0-SNAPSHOT", runner, false)
	require.NoError(t, err)
	require.Contains(t, images.Controller, "local/apip-gateway-controller:framework-1.2.0-snapshot-policies-")
	require.Contains(t, images.Runtime, "local/apip-gateway-runtime:framework-1.2.0-snapshot-policies-")
	require.Len(t, runner.commands, 3)
	require.Equal(t, "docker", runner.commands[0].Args[0])
	require.Contains(t, strings.Join(runner.commands[0].Args, " "), "gateway-builder:1.2.0-SNAPSHOT")
	require.Contains(t, strings.Join(runner.commands[0].Args, " "), "-gateway-controller-base-image")
	require.Contains(t, strings.Join(runner.commands[1].Args, " "), "gateway-runtime/Dockerfile")
	require.Contains(t, strings.Join(runner.commands[2].Args, " "), "gateway-controller/Dockerfile")
}

func TestGatewayBuilderImageFollowsTheBaseImageRepository(t *testing.T) {
	cases := []struct {
		name, controllerBase, want string
	}{
		{"release registry", "ghcr.io/wso2/api-platform/gateway-controller:1.1.0", "ghcr.io/wso2/api-platform/gateway-builder:1.1.0"},
		{"host override", "registry.example/test-gateway/gateway-controller:1.1.0", "registry.example/test-gateway/gateway-builder:1.1.0"},
		{"registry with a port", "registry.example:5000/team/gateway-controller:1.1.0", "registry.example:5000/team/gateway-builder:1.1.0"},
		{"unrecognised base image", "local/custom:1.1.0", "ghcr.io/wso2/api-platform/gateway-builder:1.1.0"},
		{"empty base image", "", "ghcr.io/wso2/api-platform/gateway-builder:1.1.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, gatewayBuilderImage(tc.controllerBase, "1.1.0"))
		})
	}
}

func TestPolicyWorkspaceRejectsNonPolicyEntries(t *testing.T) {
	root := unitRepoRoot(t)
	source, err := os.MkdirTemp(root, ".framework-policy-source-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(source)) })
	require.NoError(t, os.MkdirAll(source, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(source, "README.md"), []byte("not a policy"), 0o644))

	relative, err := filepath.Rel(root, source)
	require.NoError(t, err)
	_, err = BuildSourceWithPolicies(context.Background(), root, "1.2.0-SNAPSHOT", relative, &policyRecordingRunner{}, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not a directory")
}

func TestPolicyWorkspaceRejectsSourceOutsideApprovedRoots(t *testing.T) {
	root := unitRepoRoot(t)
	outside := t.TempDir()
	source, err := filepath.Rel(root, outside)
	require.NoError(t, err)

	_, err = stagePolicyWorkspace(root, source, nil, true)
	require.ErrorContains(t, err, "must resolve within repository root or ../gateway-controllers/policies")
}

func TestPolicyWorkspaceRejectsDuplicatePolicyNames(t *testing.T) {
	root := unitRepoRoot(t)
	source, err := os.MkdirTemp(root, ".framework-policy-duplicate-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(source)) })
	for _, name := range []string{"one", "two"} {
		dir := filepath.Join(source, name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "policy-definition.yaml"), []byte(
			"name: same-policy\nversion: v1.0.0\n"), 0o644))
	}

	relative, err := filepath.Rel(root, source)
	require.NoError(t, err)
	_, err = BuildSourceWithPolicies(context.Background(), root, "1.2.0-SNAPSHOT", relative, &policyRecordingRunner{}, false)
	require.ErrorContains(t, err, "duplicate policy name")
}

func TestPolicyWorkspaceAllowsTheSamePolicyAtDifferentVersions(t *testing.T) {
	root := unitRepoRoot(t)
	source, err := os.MkdirTemp(root, ".framework-policy-versions-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(source)) })
	for name, version := range map[string]string{"same-policy": "v1.0.0", "same-policy-v2": "v2.0.0"} {
		dir := filepath.Join(source, name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "policy-definition.yaml"), []byte(
			"name: same-policy\nversion: "+version+"\n"), 0o644))
	}

	relative, err := filepath.Rel(root, source)
	require.NoError(t, err)
	workspace, err := stagePolicyWorkspace(root, relative, nil, false)
	require.NoError(t, err)
	t.Cleanup(workspace.close)
	manifest, err := os.ReadFile(workspace.BuildFile)
	require.NoError(t, err)
	require.Contains(t, string(manifest), "same-policy-v2")
}

func TestPolicyBuildValidatesInputsBeforeStaging(t *testing.T) {
	root := unitRepoRoot(t)
	runner := &policyRecordingRunner{}
	_, err := BuildSourceWithPolicies(context.Background(), root, "", "missing", runner, false)
	require.ErrorContains(t, err, "gateway version is required")
	_, err = BuildSourceWithPolicies(context.Background(), root, "1.2.0-SNAPSHOT", "missing", nil, false)
	require.ErrorContains(t, err, "build runner is required")
	_, err = BuildVersionedWithPolicies(context.Background(), root, "1.2.0-SNAPSHOT", "missing", "controller", "runtime", runner, false)
	require.ErrorContains(t, err, "resolving policy source")
}

func TestVersionedPolicyBuildDoesNotReturnImagesAfterCommandFailure(t *testing.T) {
	root := unitRepoRoot(t)
	runner := &policyRecordingRunner{failAt: 2}

	images, err := BuildVersionedWithPolicies(context.Background(), root, "1.2.0-SNAPSHOT",
		gatewayControllersPolicySource(t),
		"ghcr.io/wso2/api-platform/gateway-controller:1.2.0-SNAPSHOT",
		"ghcr.io/wso2/api-platform/gateway-runtime:1.2.0-SNAPSHOT", runner, false)
	require.ErrorContains(t, err, "versioned policy build command 2")
	require.Empty(t, images.Controller)
	require.Empty(t, images.Runtime)
}

func TestPlatformGatewayWiringControllers(t *testing.T) {
	spec := PlatformGateway().Wiring
	for _, ok := range []string{"{}", "{controllers: 1}", "{controllers: 2}", "{controllers: 0}"} {
		var node yaml.Node
		require.NoError(t, yaml.Unmarshal([]byte(ok), &node))
		_, err := spec.Decode(node.Content[0])
		require.NoError(t, err, ok)
	}
	for _, bad := range []string{"{controllers: 3}", "{controllers: -1}", "{controllers: two}"} {
		var node yaml.Node
		require.NoError(t, yaml.Unmarshal([]byte(bad), &node))
		_, err := spec.Decode(node.Content[0])
		require.Error(t, err, bad)
	}
}

func TestOneControllerWiringKeepsTheDefinition(t *testing.T) {
	definition := PlatformGateway()
	for _, wiring := range []*PlatformGatewayWiring{{}, {Controllers: 1}, {LogLevel: "debug"}} {
		got, err := definition.ApplyWiring(definition, wiring)
		require.NoError(t, err)
		require.Same(t, definition, got)
	}
}

func TestTwoControllerGatewayDefinition(t *testing.T) {
	t.Setenv(shared.EnvCoverageMode, "false")
	registered := PlatformGateway().WithImageVersion("current")
	got, err := registered.ApplyWiring(registered, &PlatformGatewayWiring{Controllers: 2})
	require.NoError(t, err)
	require.NoError(t, got.Validate())

	require.Equal(t, "platform-gateway", got.Name)
	require.Equal(t, registered.Compose.ComposeFile, got.Compose.ComposeFile)
	require.Equal(t, []string{xdsControllerComposeFile}, got.Compose.ComposeOverrideFiles)
	require.Equal(t, svcRuntime, got.Compose.PrimaryService)
	require.Equal(t, []string{svcController, svcRuntime, svcXDSController}, got.Compose.Services)
	require.Equal(t, xdsControllerConfigFile, got.Compose.StagedFiles[xdsControllerConfigName])
	require.Contains(t, got.Compose.CoverageServices, components.CoverageService{Name: svcXDSController, Types: []string{"go"}})
	require.Equal(t, registered.Compose.Env, got.Compose.Env, "image versions must carry over")

	admin, ok := got.Endpoint(EndpointXDSControllerAdmin)
	require.True(t, ok)
	require.Equal(t, components.Endpoint{Name: EndpointXDSControllerAdmin, Port: xdsControllerAdminPort, Scheme: "http", Service: svcXDSController}, admin)
	for _, name := range []string{"rest", "admin", "metrics"} {
		endpoint, ok := got.Endpoint(name)
		require.True(t, ok, name)
		require.Equal(t, svcController, endpoint.Service, "%s stays on the management controller", name)
	}
	require.Equal(t, svcController, got.Health.Service)

	require.Equal(t, []components.DBType{components.Postgres}, got.DB.Supported)
	ddl, ok := got.DB.SchemaFor(components.Postgres)
	require.True(t, ok)
	require.Equal(t, registered.DB.Schema[components.Postgres], ddl)
	_, err = got.ResolveDBType(components.SQLite, "")
	require.Error(t, err)

	require.Empty(t, registered.Compose.ComposeOverrideFiles, "the registered definition must not change")
	require.NotContains(t, registered.Compose.StagedFiles, xdsControllerConfigName)
	_, ok = registered.Endpoint(EndpointXDSControllerAdmin)
	require.False(t, ok)
	require.Len(t, registered.DB.Supported, 3)
}

func TestTwoControllerGatewayRejectsWhatItCannotRun(t *testing.T) {
	definition := PlatformGateway()
	_, err := definition.ApplyWiring(definition, PlatformGatewayWiring{Controllers: 2})
	require.ErrorContains(t, err, "wiring must be")
	_, err = definition.ApplyWiring(definition, nil)
	require.ErrorContains(t, err, "wiring must be")

	twice, err := definition.ApplyWiring(definition, &PlatformGatewayWiring{Controllers: 2})
	require.NoError(t, err)
	_, err = twice.ApplyWiring(twice, &PlatformGatewayWiring{Controllers: 2})
	require.ErrorContains(t, err, "already runs a dedicated xDS controller")

	_, err = withXDSController(nil)
	require.Error(t, err)
	sqliteOnly := *definition
	sqliteOnly.DB = &components.DBContract{Supported: []components.DBType{components.SQLite}}
	_, err = withXDSController(&sqliteOnly)
	require.ErrorContains(t, err, "does not support postgres")
}

// TestTwoControllerComposeOverride verifies that the override runs the second controller the
// way the definition addresses it and points the runtime at it.
func TestTwoControllerComposeOverride(t *testing.T) {
	doc := composeFileNamed(t, filepath.Base(xdsControllerComposeFile))
	services, ok := doc["services"].(map[string]any)
	require.True(t, ok)
	require.ElementsMatch(t, []string{svcController, svcXDSController, svcRuntime}, keysOf(services))

	xds := services[svcXDSController].(map[string]any)
	require.Contains(t, xds["command"], "/etc/gateway-controller/"+xdsControllerConfigName)
	require.Contains(t, xds["volumes"], "./"+xdsControllerConfigName+":/etc/gateway-controller/"+xdsControllerConfigName+":ro")
	require.Contains(t, xds["ports"], fmt.Sprint(xdsControllerAdminPort))
	require.Contains(t, xds["env_file"], "api-platform.env", "both controllers must read the same database settings")
	require.Contains(t, xds["image"], "${"+EnvImagePGController)
	require.Contains(t, fmt.Sprint(xds["healthcheck"]), fmt.Sprintf("localhost:%d/api/admin/v1/ready", xdsControllerAdminPort))

	base := composeServiceEnv(t, svcController)
	replica := composeServiceEnvIn(t, doc, svcXDSController)
	for key, want := range base {
		require.Equal(t, want, replica[key], "%s must match the management controller", key)
	}

	runtimeService := services[svcRuntime].(map[string]any)
	require.Equal(t, svcXDSController, composeServiceEnvIn(t, doc, svcRuntime)["GATEWAY_CONTROLLER_HOST"])
	require.Contains(t, runtimeService["depends_on"], svcXDSController)

	raw, err := os.ReadFile(filepath.Join(unitRepoRoot(t), xdsControllerConfigFile))
	require.NoError(t, err)
	config, err := koanftoml.Parser().Unmarshal(raw)
	require.NoError(t, err)
	adminServer := config["controller"].(map[string]any)["admin_server"].(map[string]any)
	require.EqualValues(t, xdsControllerAdminPort, adminServer["port"])
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// stubReleasedPolicies stands in for the docker call that reads a release's build manifest.
func stubReleasedPolicies(t *testing.T, names map[string]bool, err error) *string {
	t.Helper()
	var asked string
	original := releasedPolicyNames
	releasedPolicyNames = func(_ context.Context, runtimeImage string) (map[string]bool, error) {
		asked = runtimeImage
		return names, err
	}
	t.Cleanup(func() { releasedPolicyNames = original })
	return &asked
}

func writeNamedPolicy(t *testing.T, source, name string) {
	t.Helper()
	dir := filepath.Join(source, name)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "policy-definition.yaml"), []byte(
		"name: "+name+"\nversion: v1.0.0\n"), 0o644))
}

// With a release's policy list, only the policies it ships are staged — the ones its users
// would upgrade. Without one, the whole tree is.
func TestStagePolicyWorkspaceStagesOnlyTheNamedPolicies(t *testing.T) {
	root := unitRepoRoot(t)
	source, err := os.MkdirTemp(root, ".framework-policy-released-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(source)) })
	for _, name := range []string{"shipped", "also-shipped", "unreleased"} {
		writeNamedPolicy(t, source, name)
	}
	relative, err := filepath.Rel(root, source)
	require.NoError(t, err)

	staged := func(only map[string]bool) []string {
		workspace, err := stagePolicyWorkspace(root, relative, only, false)
		require.NoError(t, err)
		t.Cleanup(workspace.close)
		data, err := os.ReadFile(workspace.BuildFile)
		require.NoError(t, err)
		var manifest policyBuildFile
		require.NoError(t, yaml.Unmarshal(data, &manifest))
		names := make([]string, 0, len(manifest.Policies))
		for _, p := range manifest.Policies {
			names = append(names, p.Name)
		}
		return names
	}

	require.Equal(t, []string{"also-shipped", "shipped"},
		staged(map[string]bool{"shipped": true, "also-shipped": true, "removed-since": true}))
	require.Equal(t, []string{"also-shipped", "shipped", "unreleased"}, staged(nil))
}

// releasedOnly reads the list from the release's runtime image, and an unreadable list fails
// the build: the option was asked for, so silently building everything would hide that.
func TestBuildVersionedWithPoliciesReadsTheReleasedPolicyList(t *testing.T) {
	root := unitRepoRoot(t)
	source, err := os.MkdirTemp(root, ".framework-policy-released-build-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(source)) })
	writeNamedPolicy(t, source, "shipped")
	relative, err := filepath.Rel(root, source)
	require.NoError(t, err)

	asked := stubReleasedPolicies(t, map[string]bool{"shipped": true}, nil)
	runner := &policyRecordingRunner{}
	_, err = BuildVersionedWithPolicies(context.Background(), root, "1.1.0", relative,
		"controller-base", "runtime-base", runner, true)
	require.NoError(t, err)
	require.Equal(t, "runtime-base", *asked)

	stubReleasedPolicies(t, nil, errors.New("no docker"))
	_, err = BuildVersionedWithPolicies(context.Background(), root, "1.1.0", relative,
		"controller-base", "runtime-base", &policyRecordingRunner{}, true)
	require.ErrorContains(t, err, "no docker")
}

func TestPlatformGatewayWiringPlacesReplicasInTheSecondOrganization(t *testing.T) {
	wiring := &PlatformGatewayWiring{SecondOrganizationReplicas: []int{2}}
	require.NoError(t, wiring.Validate())
	require.True(t, wiring.InSecondOrganization("platform-gateway#2"))
	require.False(t, wiring.InSecondOrganization("platform-gateway#1"))
	require.False(t, wiring.InSecondOrganization("platform-gateway#12"))
	require.False(t, wiring.InSecondOrganization("platform-gateway"), "a single gateway is replica 1")

	require.True(t, (&PlatformGatewayWiring{SecondOrganizationReplicas: []int{1}}).InSecondOrganization("platform-gateway"))
	require.False(t, (&PlatformGatewayWiring{}).InSecondOrganization("platform-gateway#2"), "no list keeps every replica in the default organization")

	require.ErrorContains(t, (&PlatformGatewayWiring{SecondOrganizationReplicas: []int{0}}).Validate(), "replica 0")
	require.ErrorContains(t, (&PlatformGatewayWiring{SecondOrganizationReplicas: []int{-1}}).Validate(), "replica -1")
	require.ErrorContains(t, (&PlatformGatewayWiring{SecondOrganizationReplicas: []int{2, 2}}).Validate(), "listed twice")

	require.NoError(t, wiring.ValidateReplicas(2))
	require.ErrorContains(t, wiring.ValidateReplicas(1), "replica 2 exceeds the block's 1 replica(s)")
	require.NoError(t, (&PlatformGatewayWiring{}).ValidateReplicas(1), "no list names no replica")
}

func TestStagePolicyWorkspaceExcludesIntegrationTests(t *testing.T) {
	root := unitRepoRoot(t)
	source, err := os.MkdirTemp(root, ".framework-policy-source-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(source)) })
	dir := filepath.Join(source, "a-policy")
	features := filepath.Join(dir, "it", "features")
	require.NoError(t, os.MkdirAll(features, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "policy-definition.yaml"), []byte("name: a-policy\nversion: v1.0.0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "policy.go"), []byte("package policy\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(features, "a.feature"), []byte("Feature: a\n"), 0o644))
	relative, err := filepath.Rel(root, source)
	require.NoError(t, err)

	stage := func() policyWorkspace {
		workspace, err := stagePolicyWorkspace(root, relative, nil, true)
		require.NoError(t, err)
		t.Cleanup(workspace.close)
		return workspace
	}

	first := stage()
	staged := filepath.Join(first.Policies, "a-policy")
	require.FileExists(t, filepath.Join(staged, "policy.go"))
	require.FileExists(t, filepath.Join(staged, "policy-definition.yaml"))
	require.NoDirExists(t, filepath.Join(staged, "it"))

	require.NoError(t, os.WriteFile(filepath.Join(features, "a.feature"), []byte("Feature: a, edited\n"), 0o644))
	require.Equal(t, first.Digest, stage().Digest, "editing a feature must not change the image digest")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "policy.go"), []byte("package policy // edited\n"), 0o644))
	require.NotEqual(t, first.Digest, stage().Digest, "editing policy code must change the image digest")
}

// A project that imports the framework has no api-platform checkout. The version profiles and
// overlays the gateway needs must come from the framework's embedded copies.
func TestReleasedGatewayConfigAssemblesWithoutACheckout(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	definition := PlatformGateway()

	for _, version := range []string{"1.1.0", "1.2.0"} {
		injection, err := definition.Config.ForVersion(version)
		require.NoError(t, err, version)

		out, err := components.Assemble(injection, t.TempDir(), "", components.Vars{components.VarBlock: "unit"})

		require.NoError(t, err, version)
		require.NotEmpty(t, out, version)
	}
}

// writeMinimalPolicyProject creates a project that has a policy tree and nothing else, the
// shape of a repository that imports the framework and has no gateway source.
func writeMinimalPolicyProject(t *testing.T) string {
	t.Helper()
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	root := t.TempDir()
	dir := filepath.Join(root, "policies", "a-policy")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "policy-definition.yaml"), []byte("name: a-policy\nversion: v1.0.0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "policy.go"), []byte("package policy\n"), 0o644))
	return root
}

func TestVersionedPolicyWorkspaceNeedsNoGatewaySource(t *testing.T) {
	root := writeMinimalPolicyProject(t)

	workspace, err := stagePolicyWorkspace(root, "policies", nil, false)
	require.NoError(t, err)
	t.Cleanup(workspace.close)

	require.FileExists(t, workspace.BuildFile)
	require.NoDirExists(t, workspace.Target)

	_, err = stagePolicyWorkspace(root, "policies", nil, true)
	require.ErrorContains(t, err, "staging LICENSE")
}

func TestBuildVersionedWithPoliciesNeedsNoGatewaySource(t *testing.T) {
	root := writeMinimalPolicyProject(t)
	runner := &policyRecordingRunner{}

	images, err := BuildVersionedWithPolicies(context.Background(), root, "1.2.0", "policies",
		"ghcr.io/wso2/api-platform/gateway-controller:1.2.0", "ghcr.io/wso2/api-platform/gateway-runtime:1.2.0", runner, false)

	require.NoError(t, err)
	require.NotEmpty(t, images.Controller)
	require.NotEmpty(t, images.Runtime)
	require.Len(t, runner.commands, 3)
	require.Contains(t, runner.commands[0].Args, "ghcr.io/wso2/api-platform/gateway-builder:1.2.0")
	for _, command := range runner.commands {
		require.Equal(t, root, command.Directory)
		for _, arg := range command.Args {
			require.NotContains(t, arg, filepath.Join(root, "gateway"), "a released-version build must not read gateway source")
		}
	}
}

// The published latest tag moves with every merge, so a copy pulled for an earlier run must
// not be reused; a release tag is immutable and its local copy is.
func TestBuildVersionedWithPoliciesRepullsOnlyTheMovingLatestTag(t *testing.T) {
	build := func(version string) []frameworkbuilder.Command {
		root := writeMinimalPolicyProject(t)
		runner := &policyRecordingRunner{}
		_, err := BuildVersionedWithPolicies(context.Background(), root, version, "policies",
			"registry.example/test-gateway/gateway-controller:"+version, "registry.example/test-gateway/gateway-runtime:"+version,
			runner, false)
		require.NoError(t, err)
		require.Len(t, runner.commands, 3)
		return runner.commands
	}

	latest := build("latest")
	require.Contains(t, strings.Join(latest[0].Args, " "), "docker run --rm --pull always -v ")
	require.Contains(t, latest[0].Args, "registry.example/test-gateway/gateway-builder:latest")
	require.Contains(t, strings.Join(latest[1].Args, " "), "docker buildx build --pull -f ")
	require.Contains(t, strings.Join(latest[2].Args, " "), "docker buildx build --pull -f ")

	// A direct caller may spell the tag in any case; it is still the moving tag.
	require.Contains(t, strings.Join(build(" LATEST ")[0].Args, " "), "--pull always")

	release := build("1.2.0")
	for _, command := range release {
		require.NotContains(t, command.Args, "--pull")
	}
}

func TestPlatformGatewayWiringSigningKeys(t *testing.T) {
	spec := PlatformGateway().Wiring
	for _, ok := range []string{"{signingKeys: true}", "{signingKeys: false}", "{signingKeys: true, controllers: 2}"} {
		var node yaml.Node
		require.NoError(t, yaml.Unmarshal([]byte(ok), &node))
		_, err := spec.Decode(node.Content[0])
		require.NoError(t, err, ok)
	}
	var node yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte("{signingKeys: maybe}"), &node))
	_, err := spec.Decode(node.Content[0])
	require.Error(t, err)
}

func TestSigningKeysGatewayDefinition(t *testing.T) {
	t.Setenv(shared.EnvCoverageMode, "false")
	registered := PlatformGateway().WithImageVersion("current")
	got, err := registered.ApplyWiring(registered, &PlatformGatewayWiring{SigningKeys: true})
	require.NoError(t, err)
	require.NoError(t, got.Validate())

	require.Equal(t, []string{signingKeysComposeFile}, got.Compose.ComposeOverrideFiles)
	require.Equal(t, signingKeyActivePEM, got.Compose.ProjectEnv[envSigningKeyActive])
	require.Equal(t, signingKeyPreviousPEM, got.Compose.ProjectEnv[envSigningKeyPrevious])
	require.Equal(t, registered.Compose.Env, got.Compose.Env, "the keys must not reach the services' env file")
	require.Equal(t, registered.Compose.Services, got.Compose.Services)
	require.Equal(t, registered.DB, got.DB)

	require.Empty(t, registered.Compose.ComposeOverrideFiles, "the registered definition must not change")
	require.Empty(t, registered.Compose.ProjectEnv)

	unchanged, err := registered.ApplyWiring(registered, &PlatformGatewayWiring{SigningKeys: false})
	require.NoError(t, err)
	require.Same(t, registered, unchanged)
}

func TestSigningKeysComposeWithTwoControllers(t *testing.T) {
	registered := PlatformGateway()
	got, err := registered.ApplyWiring(registered, &PlatformGatewayWiring{Controllers: 2, SigningKeys: true})
	require.NoError(t, err)
	require.Equal(t, []string{xdsControllerComposeFile, signingKeysComposeFile}, got.Compose.ComposeOverrideFiles)
	require.Contains(t, got.Compose.Services, svcXDSController)
	require.Equal(t, signingKeyActivePEM, got.Compose.ProjectEnv[envSigningKeyActive])
	require.Equal(t, []components.DBType{components.Postgres}, got.DB.Supported)
}

func TestSigningKeysRejectWhatTheyCannotApply(t *testing.T) {
	_, err := withSigningKeys(nil)
	require.Error(t, err)
	noCompose := *PlatformGateway()
	noCompose.Compose = nil
	_, err = withSigningKeys(&noCompose)
	require.ErrorContains(t, err, "compose-backed")

	once, err := withSigningKeys(PlatformGateway())
	require.NoError(t, err)
	_, err = withSigningKeys(once)
	require.ErrorContains(t, err, "already holds the gateway signing keys")

	got, err := withSigningKeys(PlatformGateway())
	require.NoError(t, err)
	require.Len(t, got.Compose.ProjectEnv, 2)
}

// TestSigningKeysComposeOverride verifies that the override copies each key to the path the
// gateway-core overlay configures, owned by the runtime user and unreadable by others.
func TestSigningKeysComposeOverride(t *testing.T) {
	doc := composeFileNamed(t, filepath.Base(signingKeysComposeFile))
	services, ok := doc["services"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, []string{svcRuntime}, keysOf(services))

	sources, ok := doc["configs"].(map[string]any)
	require.True(t, ok)
	envBySource := map[string]string{}
	for name, raw := range sources {
		source, ok := raw.(map[string]any)
		require.True(t, ok, name)
		require.NotContains(t, source, "file", "a file-backed config is bind-mounted without its owner and mode")
		envBySource[name], _ = source["environment"].(string)
	}

	targets := map[string]string{}
	for _, raw := range services[svcRuntime].(map[string]any)["configs"].([]any) {
		mount := raw.(map[string]any)
		require.Equal(t, "10001", mount["uid"])
		require.Equal(t, "10001", mount["gid"])
		require.EqualValues(t, 0o400, mount["mode"])
		targets[envBySource[mount["source"].(string)]] = mount["target"].(string)
	}
	require.Equal(t, map[string]string{
		envSigningKeyActive:   "/secrets/gateway-runtime/signing/active.pem",
		envSigningKeyPrevious: "/secrets/gateway-runtime/signing/previous.pem",
	}, targets)

	raw, err := os.ReadFile(filepath.Join(unitRepoRoot(t), "tests/framework/core/catalog/overlays/gateway-core.toml"))
	require.NoError(t, err)
	overlay, err := koanftoml.Parser().Unmarshal(raw)
	require.NoError(t, err)
	var paths []string
	for _, key := range overlay["signing"].(map[string]any)["keys"].([]any) {
		paths = append(paths, key.(map[string]any)["path"].(string))
	}
	require.ElementsMatch(t, []string{targets[envSigningKeyActive], targets[envSigningKeyPrevious]}, paths)
}

func TestSigningKeysAreTheExpectedKeyTypes(t *testing.T) {
	parse := func(name, content string) any {
		block, rest := pem.Decode([]byte(content))
		require.NotNil(t, block, name)
		require.Empty(t, strings.TrimSpace(string(rest)), "%s holds one PEM block", name)
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		require.NoError(t, err, name)
		return key
	}
	active, ok := parse("active", signingKeyActivePEM).(*ecdsa.PrivateKey)
	require.True(t, ok, "the active key is EC")
	require.Equal(t, elliptic.P256(), active.Curve)

	previous, ok := parse("previous", signingKeyPreviousPEM).(*rsa.PrivateKey)
	require.True(t, ok, "the previous key is RSA")
	require.Equal(t, 2048, previous.N.BitLen())
}

func TestPlatformGatewayWiringCustomPolicies(t *testing.T) {
	spec := PlatformGateway().Wiring
	for _, ok := range []string{"{customPolicies: true}", "{customPolicies: false}", "{customPolicies: true, signingKeys: true}",
		"{customPolicies: true, controllers: 1}", "{customPolicies: false, controllers: 2}"} {
		var node yaml.Node
		require.NoError(t, yaml.Unmarshal([]byte(ok), &node))
		_, err := spec.Decode(node.Content[0])
		require.NoError(t, err, ok)
	}
	for _, bad := range []string{"{customPolicies: maybe}", "{customPolicies: true, controllers: 2}"} {
		var node yaml.Node
		require.NoError(t, yaml.Unmarshal([]byte(bad), &node))
		_, err := spec.Decode(node.Content[0])
		require.Error(t, err, bad)
	}
}

func TestCustomPoliciesGatewayDefinition(t *testing.T) {
	t.Setenv(shared.EnvCoverageMode, "false")
	registered := PlatformGateway().WithImageVersion("current")
	got, err := registered.ApplyWiring(registered, &PlatformGatewayWiring{CustomPolicies: true})
	require.NoError(t, err)
	require.NoError(t, got.Validate())

	require.Equal(t, []string{customPoliciesComposeFile}, got.Compose.ComposeOverrideFiles)
	require.Equal(t, customPoliciesSource, got.Compose.StagedFiles[customPoliciesStagedName])
	for name, source := range registered.Compose.StagedFiles {
		require.Equal(t, source, got.Compose.StagedFiles[name], name)
	}
	require.Len(t, got.Compose.StagedFiles, len(registered.Compose.StagedFiles)+1)
	require.Equal(t, registered.Compose.Services, got.Compose.Services)
	require.Equal(t, registered.Compose.Env, got.Compose.Env)
	require.Equal(t, registered.DB, got.DB)

	require.Empty(t, registered.Compose.ComposeOverrideFiles, "the registered definition must not change")
	require.NotContains(t, registered.Compose.StagedFiles, customPoliciesStagedName)

	unchanged, err := registered.ApplyWiring(registered, &PlatformGatewayWiring{CustomPolicies: false})
	require.NoError(t, err)
	require.Same(t, registered, unchanged)
}

func TestCustomPoliciesWithSigningKeys(t *testing.T) {
	registered := PlatformGateway()
	got, err := registered.ApplyWiring(registered, &PlatformGatewayWiring{SigningKeys: true, CustomPolicies: true})
	require.NoError(t, err)
	require.Equal(t, []string{signingKeysComposeFile, customPoliciesComposeFile}, got.Compose.ComposeOverrideFiles)
	require.Equal(t, signingKeyActivePEM, got.Compose.ProjectEnv[envSigningKeyActive])
	require.Equal(t, customPoliciesSource, got.Compose.StagedFiles[customPoliciesStagedName])
}

func TestCustomPoliciesRejectWhatTheyCannotApply(t *testing.T) {
	_, err := withCustomPolicies(nil)
	require.Error(t, err)
	noCompose := *PlatformGateway()
	noCompose.Compose = nil
	_, err = withCustomPolicies(&noCompose)
	require.ErrorContains(t, err, "compose-backed")

	once, err := withCustomPolicies(PlatformGateway())
	require.NoError(t, err)
	_, err = withCustomPolicies(once)
	require.ErrorContains(t, err, "already loads the gateway custom policies")

	twoControllers, err := withXDSController(PlatformGateway())
	require.NoError(t, err)
	_, err = withCustomPolicies(twoControllers)
	require.ErrorContains(t, err, "two controllers")

	noStaged := *PlatformGateway()
	compose := *noStaged.Compose
	compose.StagedFiles = nil
	noStaged.Compose = &compose
	got, err := withCustomPolicies(&noStaged)
	require.NoError(t, err)
	require.Equal(t, map[string]string{customPoliciesStagedName: customPoliciesSource}, got.Compose.StagedFiles)
}

// TestCustomPoliciesComposeOverride verifies that the override mounts the staged fixtures into
// the controller only, at the paths the controller reads policy definitions and its build
// manifest from.
func TestCustomPoliciesComposeOverride(t *testing.T) {
	doc := composeFileNamed(t, filepath.Base(customPoliciesComposeFile))
	services, ok := doc["services"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, []string{svcController}, keysOf(services))

	var mounts []string
	for _, raw := range services[svcController].(map[string]any)["volumes"].([]any) {
		mounts = append(mounts, raw.(string))
	}
	require.Equal(t, []string{
		"./" + customPoliciesStagedName + "/definitions:/app/default-policies/it-custom-policies:ro",
		"./" + customPoliciesStagedName + "/build-manifest.yaml:/app/build-manifest.yaml:ro",
	}, mounts)
}

// TestCustomPoliciesFixtures verifies that every definition loads on the gateway, which refuses
// to start on a malformed version or a repeated name and version, and that the build manifest
// lists every definition except it-builtin.
func TestCustomPoliciesFixtures(t *testing.T) {
	source := filepath.Join(unitRepoRoot(t), customPoliciesSource)
	version := regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

	entries, err := os.ReadDir(filepath.Join(source, "definitions"))
	require.NoError(t, err)
	defined := map[string]bool{}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(source, "definitions", entry.Name()))
		require.NoError(t, err)
		var def struct {
			Name        string         `yaml:"name"`
			Version     string         `yaml:"version"`
			DisplayName string         `yaml:"displayName"`
			Parameters  map[string]any `yaml:"parameters"`
		}
		require.NoError(t, yaml.Unmarshal(raw, &def), entry.Name())
		require.NotEmpty(t, def.Name, entry.Name())
		require.Regexp(t, version, def.Version, entry.Name())
		require.NotEmpty(t, def.DisplayName, entry.Name())
		require.NotEmpty(t, def.Parameters, entry.Name())
		require.Equal(t, def.Name+"-"+def.Version+".yaml", entry.Name())
		key := def.Name + "|" + def.Version
		require.False(t, defined[key], "%s is defined twice", key)
		defined[key] = true
	}

	raw, err := os.ReadFile(filepath.Join(source, "build-manifest.yaml"))
	require.NoError(t, err)
	var manifest struct {
		Policies []struct {
			Name     string `yaml:"name"`
			Version  string `yaml:"version"`
			FilePath string `yaml:"filePath"`
		} `yaml:"policies"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &manifest))
	listed := map[string]bool{}
	for _, entry := range manifest.Policies {
		key := entry.Name + "|" + entry.Version
		require.True(t, defined[key], "the build manifest lists %s, which has no definition", key)
		require.NotEmpty(t, entry.FilePath, key)
		require.False(t, listed[key], "the build manifest lists %s twice", key)
		listed[key] = true
	}
	for key := range defined {
		require.Equal(t, !strings.HasPrefix(key, "it-builtin|"), listed[key], key)
	}
}
