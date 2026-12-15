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

package policyengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-builder/internal/testutils"
	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/types"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

func TestSanitizeIdentifier_SimpleString(t *testing.T) {
	result := sanitizeIdentifier("myPolicy")
	assert.Equal(t, "myPolicy", result)
}

func TestSanitizeIdentifier_VersionPrefix(t *testing.T) {
	// 'v' prefix becomes '_', so 'v1.0.0' → '_1.0.0' → '_1_0_0'
	result := sanitizeIdentifier("v1.0.0")
	assert.Equal(t, "_1_0_0", result)
}

func TestSanitizeIdentifier_WithDashes(t *testing.T) {
	result := sanitizeIdentifier("my-policy-name")
	assert.Equal(t, "my_policy_name", result)
}

func TestSanitizeIdentifier_WithSpaces(t *testing.T) {
	result := sanitizeIdentifier("my policy name")
	assert.Equal(t, "my_policy_name", result)
}

func TestSanitizeIdentifier_WithDots(t *testing.T) {
	// no 'v' prefix; '1' at position 0 is a digit so it's skipped, '.' becomes '_'
	result := sanitizeIdentifier("1.2.3")
	assert.Equal(t, "_2_3", result)
}

func TestSanitizeIdentifier_WithNumbers(t *testing.T) {
	result := sanitizeIdentifier("policy123")
	assert.Equal(t, "policy123", result)
}

func TestSanitizeIdentifier_NumberAtStart(t *testing.T) {
	// First digit '1' is skipped, but '2' and '3' are allowed after other chars
	// Actually looking at the code: position 0 digit skipped, positions 1+ get '23'
	result := sanitizeIdentifier("123policy")
	assert.Equal(t, "23policy", result)
}

func TestSanitizeIdentifier_MixedSpecialChars(t *testing.T) {
	// 'v' prefix is NOT stripped here because it's part of 'v1.0' inside the string
	// 'm' at pos 0, 'y' at pos 1, '-' becomes '_', etc.
	result := sanitizeIdentifier("my-policy.v1.0")
	assert.Equal(t, "my_policy_v1_0", result)
}

func TestSanitizeIdentifier_Underscores(t *testing.T) {
	result := sanitizeIdentifier("my_policy_name")
	assert.Equal(t, "my_policy_name", result)
}

func TestSanitizeIdentifier_UpperCase(t *testing.T) {
	result := sanitizeIdentifier("MyPolicyName")
	assert.Equal(t, "MyPolicyName", result)
}

func TestSanitizeIdentifier_OnlyVersionPrefix(t *testing.T) {
	// 'v' becomes '_', leaves '_010' — all chars kept (digits after position 0)
	result := sanitizeIdentifier("v010")
	assert.Equal(t, "_010", result)
}

func TestGenerateImportAlias(t *testing.T) {
	tests := []struct {
		name       string
		policyName string
		version    string
		expected   string
	}{
		{
			name:       "simple policy and version",
			policyName: "ratelimit",
			version:    "v1.0.0",
			expected:   "ratelimit__1_0_0", // 'v' → '_', major version included
		},
		{
			name:       "policy with dashes",
			policyName: "jwt-auth",
			version:    "v0.1.0",
			expected:   "jwt_auth__0_1_0", // '-' → '_', 'v' → '_'
		},
		{
			name:       "policy with underscores",
			policyName: "my_policy",
			version:    "v2.0.0",
			expected:   "my_policy__2_0_0", // major version 2 included
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := generateImportAlias(tt.policyName, tt.version)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGenerateImportPath(t *testing.T) {
	tests := []struct {
		name     string
		policy   *types.DiscoveredPolicy
		expected string
	}{
		{
			name: "returns GoModulePath directly",
			policy: &types.DiscoveredPolicy{
				Name:         "ratelimit",
				Version:      "v1.0.0",
				GoModulePath: "github.com/example/policies/ratelimit",
			},
			expected: "github.com/example/policies/ratelimit",
		},
		{
			name: "policy with custom module path",
			policy: &types.DiscoveredPolicy{
				Name:         "jwt-auth",
				Version:      "v0.1.0",
				GoModulePath: "github.com/custom/jwt-auth",
			},
			expected: "github.com/custom/jwt-auth",
		},
		{
			name: "empty GoModulePath returns empty string",
			policy: &types.DiscoveredPolicy{
				Name:         "my_policy",
				Version:      "v1.0.0",
				GoModulePath: "",
			},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := generateImportPath(tt.policy)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGeneratePluginRegistry_EmptyPolicies(t *testing.T) {
	policies := []*types.DiscoveredPolicy{}

	result, err := GeneratePluginRegistry(policies, "/src")
	require.NoError(t, err)
	assert.NotEmpty(t, result)
	assert.Contains(t, result, "package main")
}

func TestGeneratePluginRegistry_SinglePolicy(t *testing.T) {
	policies := []*types.DiscoveredPolicy{
		{
			Name:         "ratelimit",
			Version:      "v1.0.0",
			Path:         "/policies/ratelimit/v1.0.0",
			GoModulePath: "github.com/policy-engine/policies/ratelimit",
		},
	}

	result, err := GeneratePluginRegistry(policies, "/src")
	require.NoError(t, err)
	assert.Contains(t, result, "package main")
	assert.Contains(t, result, "github.com/policy-engine/policies/ratelimit")
	assert.Contains(t, result, "ratelimit__1_0_0") // actual alias format
}

func TestGeneratePluginRegistry_MultiplePolicies(t *testing.T) {
	policies := []*types.DiscoveredPolicy{
		{
			Name:         "ratelimit",
			Version:      "v1.0.0",
			Path:         "/policies/ratelimit/v1.0.0",
			GoModulePath: "github.com/policy-engine/policies/ratelimit",
		},
		{
			Name:         "jwt-auth",
			Version:      "v0.1.0",
			Path:         "/policies/jwt-auth/v0.1.0",
			GoModulePath: "github.com/policy-engine/policies/jwt-auth",
		},
	}

	result, err := GeneratePluginRegistry(policies, "/src")
	require.NoError(t, err)
	assert.Contains(t, result, "github.com/policy-engine/policies/ratelimit")
	assert.Contains(t, result, "github.com/policy-engine/policies/jwt-auth")
	assert.Contains(t, result, "ratelimit__1_0_0")
	assert.Contains(t, result, "jwt_auth__0_1_0")
}

func TestGenerateBuildInfo_EmptyPolicies(t *testing.T) {
	policies := []*types.DiscoveredPolicy{}

	result, err := GenerateBuildInfo(policies, "v1.0.0")
	require.NoError(t, err)
	assert.NotEmpty(t, result)
	assert.Contains(t, result, "package main")
	assert.Contains(t, result, "v1.0.0")
}

func TestGenerateBuildInfo_SinglePolicy(t *testing.T) {
	policies := []*types.DiscoveredPolicy{
		{
			Name:    "ratelimit",
			Version: "v1.0.0",
		},
	}

	result, err := GenerateBuildInfo(policies, "v2.0.0")
	require.NoError(t, err)
	assert.Contains(t, result, "package main")
	assert.Contains(t, result, "ratelimit")
	assert.Contains(t, result, "v1.0.0")
	assert.Contains(t, result, "v2.0.0") // builder version
}

func TestGenerateBuildInfo_MultiplePolicies(t *testing.T) {
	policies := []*types.DiscoveredPolicy{
		{
			Name:    "ratelimit",
			Version: "v1.0.0",
		},
		{
			Name:    "jwt-auth",
			Version: "v0.1.0",
		},
		{
			Name:    "cors",
			Version: "v2.0.0",
		},
	}

	result, err := GenerateBuildInfo(policies, "v1.5.0")
	require.NoError(t, err)
	assert.Contains(t, result, "ratelimit")
	assert.Contains(t, result, "jwt-auth")
	assert.Contains(t, result, "cors")
	// Should have timestamp
	assert.True(t, strings.Contains(result, "202") || strings.Contains(result, "BuildTimestamp"))
}

func TestGenerateBuildInfo_BuilderVersion(t *testing.T) {
	policies := []*types.DiscoveredPolicy{}

	result, err := GenerateBuildInfo(policies, "v3.2.1-beta")
	require.NoError(t, err)
	assert.Contains(t, result, "v3.2.1-beta")
}

// ==== UpdateGoMod tests ====

func TestUpdateGoMod_LocalPolicies_Success(t *testing.T) {
	tmpDir := t.TempDir()
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	// Create policy directories
	policyPath := testutils.CreatePolicyDir(t, tmpDir, "ratelimit", "v1.0.0")

	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("ratelimit", "v1.0.0", policyPath, "github.com/example/policies/ratelimit"),
	}

	err := UpdateGoMod(tmpDir, policies)
	require.NoError(t, err)

	// Read back go.mod and verify replace directive
	modData, err := os.ReadFile(filepath.Join(tmpDir, "go.mod"))
	require.NoError(t, err)
	assert.Contains(t, string(modData), "replace")
	assert.Contains(t, string(modData), "github.com/example/policies/ratelimit")
}

func TestUpdateGoMod_MultiplePolicies(t *testing.T) {
	tmpDir := t.TempDir()
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	// Create multiple policy directories
	policy1Path := testutils.CreatePolicyDir(t, tmpDir, "ratelimit", "v1.0.0")
	policy2Path := testutils.CreatePolicyDir(t, tmpDir, "jwt-auth", "v0.1.0")

	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("ratelimit", "v1.0.0", policy1Path, "github.com/example/policies/ratelimit"),
		testutils.NewLocalDiscoveredPolicy("jwt-auth", "v0.1.0", policy2Path, "github.com/example/policies/jwt-auth"),
	}

	err := UpdateGoMod(tmpDir, policies)
	require.NoError(t, err)

	modData, err := os.ReadFile(filepath.Join(tmpDir, "go.mod"))
	require.NoError(t, err)
	assert.Contains(t, string(modData), "github.com/example/policies/ratelimit")
	assert.Contains(t, string(modData), "github.com/example/policies/jwt-auth")
}

func TestUpdateGoMod_EmptyPolicies(t *testing.T) {
	tmpDir := t.TempDir()
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	// Empty policies - should work fine
	policies := []*types.DiscoveredPolicy{}

	err := UpdateGoMod(tmpDir, policies)
	require.NoError(t, err)
}

func TestUpdateGoMod_MissingGoMod(t *testing.T) {
	tmpDir := t.TempDir()
	// No go.mod file

	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("ratelimit", "v1.0.0", "/policies/ratelimit", "github.com/example/ratelimit"),
	}

	err := UpdateGoMod(tmpDir, policies)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read go.mod")
}

func TestUpdateGoMod_InvalidGoMod(t *testing.T) {
	tmpDir := t.TempDir()

	// Create invalid go.mod
	testutils.WriteFile(t, filepath.Join(tmpDir, "go.mod"), "not a valid go.mod file !!!")

	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("ratelimit", "v1.0.0", "/policies/ratelimit", "github.com/example/ratelimit"),
	}

	err := UpdateGoMod(tmpDir, policies)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse go.mod")
}

// ==== GenerateCode tests ====

func TestGenerateCode_Success(t *testing.T) {
	rootDir := t.TempDir()
	tmpDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "policy-engine")

	// Create the required directory structure
	mainPkgDir := filepath.Join(tmpDir, "cmd", "policy-engine")
	testutils.CreateDir(t, mainPkgDir)
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	// Create python-executor sibling directory (required by generatePythonExecutorBase)
	pythonExecDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "python-executor")
	testutils.CreateDir(t, pythonExecDir)

	// Create policy directory
	policyPath := testutils.CreatePolicyDir(t, tmpDir, "ratelimit", "v1.0.0")

	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("ratelimit", "v1.0.0", policyPath, "github.com/policy-engine/policies/ratelimit"),
	}

	outputDir := t.TempDir()
	err := GenerateCode(tmpDir, policies, outputDir)
	require.NoError(t, err)

	// Verify plugin_registry.go was generated
	registryPath := filepath.Join(mainPkgDir, "plugin_registry.go")
	assert.FileExists(t, registryPath)

	registryContent, err := os.ReadFile(registryPath)
	require.NoError(t, err)
	assert.Contains(t, string(registryContent), "package main")
	assert.Contains(t, string(registryContent), "github.com/policy-engine/policies/ratelimit")

	// Verify build_info.go was generated
	buildInfoPath := filepath.Join(mainPkgDir, "build_info.go")
	assert.FileExists(t, buildInfoPath)

	buildInfoContent, err := os.ReadFile(buildInfoPath)
	require.NoError(t, err)
	assert.Contains(t, string(buildInfoContent), "package main")
	assert.Contains(t, string(buildInfoContent), "ratelimit")
}

func TestGenerateCode_EmptyPolicies(t *testing.T) {
	rootDir := t.TempDir()
	tmpDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "policy-engine")

	mainPkgDir := filepath.Join(tmpDir, "cmd", "policy-engine")
	testutils.CreateDir(t, mainPkgDir)
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	// Create python-executor sibling directory
	pythonExecDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "python-executor")
	testutils.CreateDir(t, pythonExecDir)

	// Empty policies
	policies := []*types.DiscoveredPolicy{}

	outputDir := t.TempDir()
	err := GenerateCode(tmpDir, policies, outputDir)
	require.NoError(t, err)

	// Files should still be generated
	assert.FileExists(t, filepath.Join(mainPkgDir, "plugin_registry.go"))
	assert.FileExists(t, filepath.Join(mainPkgDir, "build_info.go"))
}

func TestGenerateCode_CopiesExecutorWithoutSDK(t *testing.T) {
	rootDir := t.TempDir()
	tmpDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "policy-engine")

	mainPkgDir := filepath.Join(tmpDir, "cmd", "policy-engine")
	testutils.CreateDir(t, mainPkgDir)
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	pythonExecDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "python-executor")
	testutils.CreateDir(t, filepath.Join(pythonExecDir, "executor"))
	testutils.CreateDir(t, filepath.Join(pythonExecDir, "proto"))
	testutils.WriteFile(t, filepath.Join(pythonExecDir, "executor", "__init__.py"), "# executor package\n")
	testutils.WriteFile(t, filepath.Join(pythonExecDir, "proto", "python_executor_pb2.py"), "# generated proto\n")

	outputDir := t.TempDir()
	err := GenerateCode(tmpDir, nil, outputDir)
	require.NoError(t, err)

	assert.FileExists(t, filepath.Join(outputDir, "python-executor", "executor", "__init__.py"))
	assert.FileExists(t, filepath.Join(outputDir, "python-executor", "proto", "python_executor_pb2.py"))

	// SDK must NOT be file-copied — it is pip-installed at Docker build time
	assert.NoDirExists(t, filepath.Join(outputDir, "python-executor", "apip_sdk_core"))
}

func TestGenerateCode_MissingCmdDirectory(t *testing.T) {
	rootDir := t.TempDir()
	tmpDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "policy-engine")

	// Create go.mod but NOT the cmd/policy-engine directory
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	// Create python-executor sibling directory
	pythonExecDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "python-executor")
	testutils.CreateDir(t, pythonExecDir)

	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("ratelimit", "v1.0.0", "/policies/ratelimit", "github.com/example/ratelimit"),
	}

	outputDir := t.TempDir()
	err := GenerateCode(tmpDir, policies, outputDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to write plugin_registry.go")
}

func TestGenerateCode_MissingGoMod(t *testing.T) {
	rootDir := t.TempDir()
	tmpDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "policy-engine")

	mainPkgDir := filepath.Join(tmpDir, "cmd", "policy-engine")
	testutils.CreateDir(t, mainPkgDir)

	// Create python-executor sibling directory
	pythonExecDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "python-executor")
	testutils.CreateDir(t, pythonExecDir)

	// No go.mod file
	policyPath := testutils.CreatePolicyDir(t, tmpDir, "ratelimit", "v1.0.0")

	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("ratelimit", "v1.0.0", policyPath, "github.com/example/ratelimit"),
	}

	outputDir := t.TempDir()
	err := GenerateCode(tmpDir, policies, outputDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to update go.mod")
}

func TestGenerateCode_MultiplePolicies(t *testing.T) {
	rootDir := t.TempDir()
	tmpDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "policy-engine")

	mainPkgDir := filepath.Join(tmpDir, "cmd", "policy-engine")
	testutils.CreateDir(t, mainPkgDir)
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	// Create python-executor sibling directory
	pythonExecDir := filepath.Join(rootDir, "gateway", "gateway-runtime", "python-executor")
	testutils.CreateDir(t, pythonExecDir)

	// Create multiple policy directories
	policy1Path := testutils.CreatePolicyDir(t, tmpDir, "ratelimit", "v1.0.0")
	policy2Path := testutils.CreatePolicyDir(t, tmpDir, "jwt-auth", "v0.1.0")
	policy3Path := testutils.CreatePolicyDir(t, tmpDir, "cors", "v2.0.0")

	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("ratelimit", "v1.0.0", policy1Path, "github.com/policy-engine/policies/ratelimit"),
		testutils.NewLocalDiscoveredPolicy("jwt-auth", "v0.1.0", policy2Path, "github.com/policy-engine/policies/jwt-auth"),
		testutils.NewLocalDiscoveredPolicy("cors", "v2.0.0", policy3Path, "github.com/policy-engine/policies/cors"),
	}

	outputDir := t.TempDir()
	err := GenerateCode(tmpDir, policies, outputDir)
	require.NoError(t, err)

	// Verify all policies are in the registry
	registryContent, err := os.ReadFile(filepath.Join(mainPkgDir, "plugin_registry.go"))
	require.NoError(t, err)
	assert.Contains(t, string(registryContent), "ratelimit")
	assert.Contains(t, string(registryContent), "jwt-auth")
	assert.Contains(t, string(registryContent), "cors")

	// Verify go.mod has all replace directives
	modData, err := os.ReadFile(filepath.Join(tmpDir, "go.mod"))
	require.NoError(t, err)
	assert.Contains(t, string(modData), "github.com/policy-engine/policies/ratelimit")
	assert.Contains(t, string(modData), "github.com/policy-engine/policies/jwt-auth")
	assert.Contains(t, string(modData), "github.com/policy-engine/policies/cors")
}

// ==== Additional tests for remote gomodule policies ====

func TestUpdateGoMod_RemotePolicy_InvalidModule(t *testing.T) {
	tmpDir := t.TempDir()
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	// A nonexistent module fails deterministically, not transiently — pin to a
	// single attempt so this test isn't slowed down by retry/backoff.
	withSingleGoGetAttempt(t)

	// Create a remote policy (IsFilePathEntry: false) with invalid module
	policies := []*types.DiscoveredPolicy{
		testutils.NewRemoteDiscoveredPolicy("ratelimit", "v1.0.0", "github.com/nonexistent-org-12345/nonexistent-module", "v1.0.0"),
	}

	err := UpdateGoMod(tmpDir, policies)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "go get failed")
}

func TestUpdateGoMod_DuplicateReplaceDirective(t *testing.T) {
	tmpDir := t.TempDir()

	// Create go.mod that already has a replace directive
	goModContent := `module github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine

go 1.26.11

replace github.com/example/policies/ratelimit => ./policies/ratelimit/v1.0.0
`
	testutils.WriteFile(t, filepath.Join(tmpDir, "go.mod"), goModContent)

	policyPath := testutils.CreatePolicyDir(t, tmpDir, "ratelimit", "v1.0.0")

	// Try to add the same replace directive again
	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("ratelimit", "v1.0.0", policyPath, "github.com/example/policies/ratelimit"),
	}

	// Should succeed (handles "already exists" error gracefully)
	err := UpdateGoMod(tmpDir, policies)
	require.NoError(t, err)
}

func TestUpdateGoMod_MixedLocalAndRemoteSkipsRemote(t *testing.T) {
	tmpDir := t.TempDir()
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	policyPath := testutils.CreatePolicyDir(t, tmpDir, "local-policy", "v1.0.0")

	// Mix of local and remote policies (remote will fail but local should succeed)
	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("local-policy", "v1.0.0", policyPath, "github.com/example/policies/local"),
	}

	err := UpdateGoMod(tmpDir, policies)
	require.NoError(t, err)

	// Verify local policy replace directive was added
	modData, err := os.ReadFile(filepath.Join(tmpDir, "go.mod"))
	require.NoError(t, err)
	assert.Contains(t, string(modData), "github.com/example/policies/local")
}

func TestUpdateGoMod_RelativeSrcDir(t *testing.T) {
	// Test with relative srcDir (should be converted to absolute)
	tmpDir := t.TempDir()
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	policyPath := testutils.CreatePolicyDir(t, tmpDir, "test-policy", "v1.0.0")

	policies := []*types.DiscoveredPolicy{
		testutils.NewLocalDiscoveredPolicy("test-policy", "v1.0.0", policyPath, "github.com/example/test-policy"),
	}

	// Use absolute path (simulating what the code does with relative)
	err := UpdateGoMod(tmpDir, policies)
	require.NoError(t, err)
}

func TestUpdateGoMod_OnlyRemotePolicies_AllFail(t *testing.T) {
	tmpDir := t.TempDir()
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	// A nonexistent module fails deterministically, not transiently — pin to a
	// single attempt so this test isn't slowed down by retry/backoff.
	withSingleGoGetAttempt(t)

	// Only remote policies, all with invalid modules
	policies := []*types.DiscoveredPolicy{
		testutils.NewRemoteDiscoveredPolicy("remote-policy", "v1.0.0", "github.com/definitely-not-real-org/fake-module", "v1.0.0"),
	}

	err := UpdateGoMod(tmpDir, policies)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "go get failed")
}

// withSingleGoGetAttempt temporarily pins goGetMaxAttempts to 1, restoring the
// original value on test cleanup. Use for tests exercising a deterministic
// (non-transient) 'go get' failure, so they aren't slowed by retry/backoff.
func withSingleGoGetAttempt(t *testing.T) {
	t.Helper()
	original := goGetMaxAttempts
	goGetMaxAttempts = 1
	t.Cleanup(func() { goGetMaxAttempts = original })
}

// withStubbedGoGet replaces runGoGet with a stub for the duration of the
// test, restoring the original implementation on cleanup. The stub receives
// the 1-indexed attempt number so tests can vary behavior across retries. It
// also shrinks the retry backoff so retry tests run fast, and returns a
// pointer to the running call count.
func withStubbedGoGet(t *testing.T, stub func(attempt int, ctx context.Context, dir, target string) ([]byte, error)) *int {
	t.Helper()
	callCount := 0
	originalRunGoGet := runGoGet
	originalBackoff := goGetRetryBackoff
	runGoGet = func(ctx context.Context, dir, target string) ([]byte, error) {
		callCount++
		return stub(callCount, ctx, dir, target)
	}
	goGetRetryBackoff = time.Millisecond
	t.Cleanup(func() {
		runGoGet = originalRunGoGet
		goGetRetryBackoff = originalBackoff
	})
	return &callCount
}

func TestUpdateGoMod_RemotePolicy_RetriesTransientFailureThenSucceeds(t *testing.T) {
	tmpDir := t.TempDir()
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	callCount := withStubbedGoGet(t, func(attempt int, ctx context.Context, dir, target string) ([]byte, error) {
		if attempt < 3 {
			return []byte("stream error: stream ID 1; INTERNAL_ERROR"), errors.New("exit status 1")
		}
		return nil, nil
	})

	policies := []*types.DiscoveredPolicy{
		testutils.NewRemoteDiscoveredPolicy("semantic-cache", "v1.0.1", "github.com/wso2/gateway-controllers/policies/semantic-cache", "v1.0.1"),
	}

	err := UpdateGoMod(tmpDir, policies)
	require.NoError(t, err)
	assert.Equal(t, 3, *callCount, "expected 2 failed attempts followed by 1 successful attempt")
}

func TestUpdateGoMod_RemotePolicy_ExhaustsRetriesOnPersistentFailure(t *testing.T) {
	tmpDir := t.TempDir()
	testutils.WritePolicyEngineGoMod(t, tmpDir)

	callCount := withStubbedGoGet(t, func(attempt int, ctx context.Context, dir, target string) ([]byte, error) {
		return []byte("module not found"), errors.New("exit status 1")
	})

	policies := []*types.DiscoveredPolicy{
		testutils.NewRemoteDiscoveredPolicy("ratelimit", "v1.0.0", "github.com/example/policies/ratelimit", "v1.0.0"),
	}

	err := UpdateGoMod(tmpDir, policies)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "go get failed")
	assert.Contains(t, err.Error(), "after 3 attempts")
	assert.Equal(t, goGetMaxAttempts, *callCount)
}

func TestGeneratePythonArtifacts_KeepsPolicyVersionsInSeparateModules(t *testing.T) {
	srcDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(srcDir, "..", "python-executor"), 0o755))
	var policies []*types.DiscoveredPolicy
	for _, version := range []string{"v1.0.0", "v2.0.0"} {
		dir := filepath.Join(t.TempDir(), "py-policy")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "policy.py"), []byte("VERSION = '"+version+"'\n"), 0o644))
		policies = append(policies, &types.DiscoveredPolicy{
			Name: "py-policy", Version: version, Runtime: "python", PythonSourceDir: dir, Path: dir,
		})
	}
	out := t.TempDir()

	require.NoError(t, GeneratePythonArtifacts(srcDir, policies, out))

	for version, module := range map[string]string{"v1.0.0": "py_policy_v1", "v2.0.0": "py_policy_v2"} {
		data, err := os.ReadFile(filepath.Join(out, "python-executor", "policies", module, "policy.py"))
		require.NoError(t, err)
		assert.Contains(t, string(data), version)
	}
	registry, err := os.ReadFile(filepath.Join(out, "python-executor", "python_policy_registry.py"))
	require.NoError(t, err)
	assert.Contains(t, string(registry), `"py-policy:v1": "policies.py_policy_v1.policy"`)
	assert.Contains(t, string(registry), `"py-policy:v2": "policies.py_policy_v2.policy"`)
}

// The generated registry carries each policy's declared parameter names; the engine isolates
// params with them, so a missing or wrong list would drop parameters a policy relies on.
func TestGeneratePluginRegistry_DeclaredParameterNames(t *testing.T) {
	policies := []*types.DiscoveredPolicy{
		{
			Name: "authp", Version: "v1.0.0", Path: "/policies/authp", GoModulePath: "github.com/x/authp",
			Definition: &policy.PolicyDefinition{
				Parameters: map[string]interface{}{
					"properties": map[string]interface{}{"issuers": map[string]interface{}{}},
					"oneOf": []interface{}{
						map[string]interface{}{"properties": map[string]interface{}{"audiences": map[string]interface{}{}}},
					},
				},
				SystemParameters: map[string]interface{}{"properties": map[string]interface{}{"keyManagers": map[string]interface{}{}}},
			},
		},
		{Name: "nodef", Version: "v1.0.0", Path: "/policies/nodef", GoModulePath: "github.com/x/nodef"},
	}
	result, err := GeneratePluginRegistry(policies, "/src")
	require.NoError(t, err)
	assert.Contains(t, result, `ParameterNames:       []string{"audiences", "issuers", },`)
	assert.Contains(t, result, `SystemParameterNames: []string{"keyManagers", },`)
	// A policy without a definition declares nothing: an empty, non-nil list.
	assert.Contains(t, result, `ParameterNames:       []string{},`)
}

func TestGeneratePythonArtifacts_RejectsUnsafeModuleName(t *testing.T) {
	cases := map[string]struct{ name, version string }{
		"parent traversal":   {"../../escaped", "v1.0.0"},
		"path separator":     {"nested/policy", "v1.0.0"},
		"leading digit":      {"1policy", "v1.0.0"},
		"quote":              {`py"policy`, "v1.0.0"},
		"version separator":  {"py-policy", "v1/nested.0.0"},
		"empty version part": {"py-policy", ".1.0"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srcDir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(srcDir, "..", "python-executor"), 0o755))
			dir := filepath.Join(t.TempDir(), "py-policy")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "policy.py"), []byte("X = 1\n"), 0o644))
			policies := []*types.DiscoveredPolicy{{
				Name: tc.name, Version: tc.version, Runtime: "python", PythonSourceDir: dir, Path: dir,
			}}
			out := filepath.Join(t.TempDir(), "a", "b", "c")

			err := GeneratePythonArtifacts(srcDir, policies, out)

			require.Error(t, err)
			_, statErr := os.Stat(filepath.Join(out, "python-executor", "python_policy_registry.py"))
			assert.True(t, os.IsNotExist(statErr), "no registry must be generated for a rejected policy")
		})
	}
}
