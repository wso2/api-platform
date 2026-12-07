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

package docker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-builder/internal/testutils"
	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/types"
)

// ==== GatewayRuntimeGenerator tests ====

func TestNewGatewayRuntimeGenerator(t *testing.T) {
	gen := NewGatewayRuntimeGenerator("/output", "/bin/policy-engine", "runtime:base", "v1.0.0", false)

	assert.Equal(t, "/output", gen.outputDir)
	assert.Equal(t, "/bin/policy-engine", gen.policyEngineBin)
	assert.Equal(t, "runtime:base", gen.baseImage)
	assert.Equal(t, "v1.0.0", gen.builderVersion)
	assert.False(t, gen.hasPythonPolicies)
}

func TestGatewayRuntimeGenerator_Generate_Success(t *testing.T) {
	tmpDir := t.TempDir()

	// Create fake binary
	binPath := filepath.Join(tmpDir, "policy-engine-bin")
	testutils.WriteFile(t, binPath, "#!/bin/bash\necho hello")

	outputDir := filepath.Join(tmpDir, "output")

	gen := NewGatewayRuntimeGenerator(outputDir, binPath, "ghcr.io/wso2/api-platform/gateway-runtime:v1.0.0", "v1.0.0", false)

	dockerfilePath, err := gen.Generate()

	require.NoError(t, err)
	assert.FileExists(t, dockerfilePath)
	assert.Contains(t, dockerfilePath, "Dockerfile")

	// Verify binary was copied
	copiedBin := filepath.Join(outputDir, "gateway-runtime", "policy-engine")
	assert.FileExists(t, copiedBin)

	runtimeDir := filepath.Join(outputDir, "gateway-runtime")
	runtimeDirInfo, err := os.Stat(runtimeDir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0755), runtimeDirInfo.Mode().Perm())

	// Verify Dockerfile contains expected content
	content, err := os.ReadFile(dockerfilePath)
	require.NoError(t, err)
	assert.Contains(t, string(content), "v1.0.0")                                              // builder version in labels
	assert.Contains(t, string(content), "ghcr.io/wso2/api-platform/gateway-runtime:v1.0.0")    // base image
	assert.Contains(t, string(content), "COPY policy-engine /app/policy-engine")                // binary copy

	dockerfileInfo, err := os.Stat(dockerfilePath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0644), dockerfileInfo.Mode().Perm())
}

func TestGatewayRuntimeGenerator_Generate_MissingBinary(t *testing.T) {
	tmpDir := t.TempDir()

	gen := NewGatewayRuntimeGenerator(
		filepath.Join(tmpDir, "output"),
		"/nonexistent/binary",
		"runtime:base",
		"v1.0.0",
		false,
	)

	_, err := gen.Generate()

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to copy binary")
}

func TestGatewayRuntimeGenerator_Generate_OutputDirCreationFails(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a file where the directory should be to force mkdir failure
	blockingFile := filepath.Join(tmpDir, "output", "gateway-runtime")
	testutils.WriteFile(t, blockingFile, "blocking")

	binPath := filepath.Join(tmpDir, "policy-engine-bin")
	testutils.WriteFile(t, binPath, "binary content")

	gen := NewGatewayRuntimeGenerator(
		filepath.Join(tmpDir, "output"),
		binPath,
		"runtime:base",
		"v1.0.0",
		false,
	)

	_, err := gen.Generate()

	assert.Error(t, err)
}

func TestGatewayRuntimeGenerator_Generate_DirectoryCreationSuccess(t *testing.T) {
	tmpDir := t.TempDir()

	// Create fake binary
	binPath := filepath.Join(tmpDir, "policy-engine-bin")
	testutils.WriteFile(t, binPath, "#!/bin/bash\necho hello")

	// Use nested directory to exercise directory creation
	outputDir := filepath.Join(tmpDir, "deep", "nested", "output")

	gen := NewGatewayRuntimeGenerator(outputDir, binPath, "runtime:base", "v1.0.0", false)

	dockerfilePath, err := gen.Generate()

	require.NoError(t, err)
	assert.FileExists(t, dockerfilePath)
}

// ==== GatewayControllerGenerator tests ====

func TestNewGatewayControllerGenerator(t *testing.T) {
	policies := []*types.DiscoveredPolicy{
		{Name: "test-policy", Version: "v1.0.0"},
	}

	gen := NewGatewayControllerGenerator("/output", "base:image", policies, "v1.0.0")

	assert.Equal(t, "/output", gen.outputDir)
	assert.Equal(t, "base:image", gen.baseImage)
	assert.Len(t, gen.policies, 1)
	assert.Equal(t, "v1.0.0", gen.builderVersion)
}

func TestGatewayControllerGenerator_Generate_Success(t *testing.T) {
	tmpDir := t.TempDir()

	// Create policy directory with policy.yaml
	policyDir := filepath.Join(tmpDir, "policies", "test-policy")
	testutils.CreateDir(t, policyDir)

	policyYAMLPath := filepath.Join(policyDir, "policy.yaml")
	testutils.CreatePolicyYAML(t, policyDir, "test-policy", "v1.0.0")

	outputDir := filepath.Join(tmpDir, "output")

	policies := []*types.DiscoveredPolicy{
		{Name: "test-policy", Version: "v1.0.0", YAMLPath: policyYAMLPath},
	}

	gen := NewGatewayControllerGenerator(outputDir, "base:image", policies, "v1.0.0")

	dockerfilePath, err := gen.Generate()

	require.NoError(t, err)
	assert.FileExists(t, dockerfilePath)

	// Verify policy file was copied with correct name
	copiedPolicy := filepath.Join(outputDir, "gateway-controller", "policies", "test-policy-v1.0.0.yaml")
	assert.FileExists(t, copiedPolicy)

	controllerDir := filepath.Join(outputDir, "gateway-controller")
	controllerDirInfo, err := os.Stat(controllerDir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0755), controllerDirInfo.Mode().Perm())

	policiesDir := filepath.Join(controllerDir, "policies")
	policiesDirInfo, err := os.Stat(policiesDir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0755), policiesDirInfo.Mode().Perm())

	// Verify Dockerfile contains expected content
	content, err := os.ReadFile(dockerfilePath)
	require.NoError(t, err)
	assert.Contains(t, string(content), "base:image")

	dockerfileInfo, err := os.Stat(dockerfilePath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0644), dockerfileInfo.Mode().Perm())
}

func TestGatewayControllerGenerator_Generate_NoPolicies(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	gen := NewGatewayControllerGenerator(outputDir, "base:image", nil, "v1.0.0")

	dockerfilePath, err := gen.Generate()

	require.NoError(t, err)
	assert.FileExists(t, dockerfilePath)
}

func TestGatewayControllerGenerator_Generate_MissingPolicyYAML(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	policies := []*types.DiscoveredPolicy{
		{Name: "test-policy", Version: "v1.0.0", YAMLPath: "/nonexistent/policy.yaml"},
	}

	gen := NewGatewayControllerGenerator(outputDir, "base:image", policies, "v1.0.0")

	_, err := gen.Generate()

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to copy policy files")
}

func TestGatewayControllerGenerator_Generate_OutputDirCreationFails(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a file where the directory should be to force mkdir failure
	blockingFile := filepath.Join(tmpDir, "output", "gateway-controller")
	testutils.WriteFile(t, blockingFile, "blocking")

	policies := []*types.DiscoveredPolicy{}

	gen := NewGatewayControllerGenerator(
		filepath.Join(tmpDir, "output"),
		"base:image",
		policies,
		"v1.0.0",
	)

	_, err := gen.Generate()

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create gateway-controller directory")
}

func TestGatewayControllerGenerator_Generate_EmptyPolicies(t *testing.T) {
	tmpDir := t.TempDir()
	outputDir := filepath.Join(tmpDir, "output")

	// No policies - should still create Dockerfile
	gen := NewGatewayControllerGenerator(outputDir, "base:image", nil, "v1.0.0")

	dockerfilePath, err := gen.Generate()

	require.NoError(t, err)
	assert.FileExists(t, dockerfilePath)

	// Verify Dockerfile contains base image
	content, err := os.ReadFile(dockerfilePath)
	require.NoError(t, err)
	assert.Contains(t, string(content), "base:image")
}

func TestGatewayControllerGenerator_Generate_MultiplePolicies(t *testing.T) {
	tmpDir := t.TempDir()

	// Create multiple policy directories with policy.yaml
	policy1Dir := filepath.Join(tmpDir, "policies", "ratelimit")
	policy2Dir := filepath.Join(tmpDir, "policies", "jwt-auth")
	testutils.CreateDir(t, policy1Dir)
	testutils.CreateDir(t, policy2Dir)

	policy1YAML := filepath.Join(policy1Dir, "policy.yaml")
	policy2YAML := filepath.Join(policy2Dir, "policy.yaml")
	testutils.CreatePolicyYAML(t, policy1Dir, "ratelimit", "v1.0.0")
	testutils.CreatePolicyYAML(t, policy2Dir, "jwt-auth", "v0.1.0")

	outputDir := filepath.Join(tmpDir, "output")

	policies := []*types.DiscoveredPolicy{
		{Name: "ratelimit", Version: "v1.0.0", YAMLPath: policy1YAML},
		{Name: "jwt-auth", Version: "v0.1.0", YAMLPath: policy2YAML},
	}

	gen := NewGatewayControllerGenerator(outputDir, "base:image", policies, "v1.0.0")

	dockerfilePath, err := gen.Generate()

	require.NoError(t, err)
	assert.FileExists(t, dockerfilePath)

	// Verify both policy files were copied
	copiedPolicy1 := filepath.Join(outputDir, "gateway-controller", "policies", "ratelimit-v1.0.0.yaml")
	copiedPolicy2 := filepath.Join(outputDir, "gateway-controller", "policies", "jwt-auth-v0.1.0.yaml")
	assert.FileExists(t, copiedPolicy1)
	assert.FileExists(t, copiedPolicy2)
}

// A build with no Python policies must not emit the APT/PyPI dependency step:
// the base image already ships the merged requirements in /app/python-libs, and
// the step would otherwise make every Go-only build require network access to
// the Ubuntu archive and PyPI. See wso2/api-platform#4349.
func TestGatewayRuntimeGenerator_Generate_NoPythonPolicies_OmitsPythonDependencyStep(t *testing.T) {
	tmpDir := t.TempDir()

	binPath := filepath.Join(tmpDir, "policy-engine-bin")
	testutils.WriteFile(t, binPath, "#!/bin/bash\necho hello")

	outputDir := filepath.Join(tmpDir, "output")

	gen := NewGatewayRuntimeGenerator(outputDir, binPath, "runtime:base", "v1.0.0", false)

	dockerfilePath, err := gen.Generate()
	require.NoError(t, err)

	content, err := os.ReadFile(dockerfilePath)
	require.NoError(t, err)
	dockerfile := string(content)

	assert.NotContains(t, dockerfile, "apt-get")
	assert.NotContains(t, dockerfile, "pip3")

	// The executor itself is still replaced — that needs no network.
	assert.Contains(t, dockerfile, "COPY python-executor/ /app/python-executor/")
	assert.Contains(t, dockerfile, "USER wso2")
}

func TestGatewayRuntimeGenerator_Generate_WithPythonPolicies_KeepsPythonDependencyStep(t *testing.T) {
	tmpDir := t.TempDir()

	binPath := filepath.Join(tmpDir, "policy-engine-bin")
	testutils.WriteFile(t, binPath, "#!/bin/bash\necho hello")

	outputDir := filepath.Join(tmpDir, "output")

	gen := NewGatewayRuntimeGenerator(outputDir, binPath, "runtime:base", "v1.0.0", true)

	dockerfilePath, err := gen.Generate()
	require.NoError(t, err)

	content, err := os.ReadFile(dockerfilePath)
	require.NoError(t, err)
	dockerfile := string(content)

	assert.Contains(t, dockerfile, "apt-get install -y --no-install-recommends git python3-pip")
	assert.Contains(t, dockerfile,
		"pip3 install --no-cache-dir --target /app/python-libs -r /app/python-executor/requirements.txt")
	assert.Contains(t, dockerfile, "USER wso2")
}

// The orchestrator must derive the flag from the discovered policies, so a
// Go-only build produces a Dockerfile with no APT/PyPI step end to end.
func TestDockerfileGenerator_GenerateAll_GoOnlyBuild_OmitsPythonDependencyStep(t *testing.T) {
	tmpDir := t.TempDir()

	binPath := filepath.Join(tmpDir, "policy-engine-bin")
	testutils.WriteFile(t, binPath, "#!/bin/bash\necho hello")

	policyDir := filepath.Join(tmpDir, "policies", "test-policy")
	testutils.CreateDir(t, policyDir)
	policyYAMLPath := filepath.Join(policyDir, "policy.yaml")
	testutils.CreatePolicyYAML(t, policyDir, "test-policy", "v1.0.0")

	outputDir := filepath.Join(tmpDir, "output")

	gen := &DockerfileGenerator{
		PolicyEngineBin: binPath,
		Policies: []*types.DiscoveredPolicy{
			{Name: "test-policy", Version: "v1.0.0", YAMLPath: policyYAMLPath, Runtime: "go"},
		},
		OutputDir:                  outputDir,
		GatewayControllerBaseImage: "gc:base",
		GatewayRuntimeBaseImage:    "runtime:base",
		BuilderVersion:             "v1.0.0",
	}

	result, err := gen.GenerateAll()
	require.NoError(t, err)
	require.True(t, result.Success)

	content, err := os.ReadFile(result.GatewayRuntimeDockerfile)
	require.NoError(t, err)
	assert.NotContains(t, string(content), "apt-get")
	assert.NotContains(t, string(content), "pip3")
}

func TestDockerfileGenerator_GenerateAll_PythonBuild_KeepsPythonDependencyStep(t *testing.T) {
	tmpDir := t.TempDir()

	binPath := filepath.Join(tmpDir, "policy-engine-bin")
	testutils.WriteFile(t, binPath, "#!/bin/bash\necho hello")

	policyDir := filepath.Join(tmpDir, "policies", "test-policy")
	testutils.CreateDir(t, policyDir)
	policyYAMLPath := filepath.Join(policyDir, "policy.yaml")
	testutils.CreatePolicyYAML(t, policyDir, "test-policy", "v1.0.0")

	outputDir := filepath.Join(tmpDir, "output")

	gen := &DockerfileGenerator{
		PolicyEngineBin: binPath,
		Policies: []*types.DiscoveredPolicy{
			{Name: "test-policy", Version: "v1.0.0", YAMLPath: policyYAMLPath, Runtime: "python"},
		},
		OutputDir:                  outputDir,
		GatewayControllerBaseImage: "gc:base",
		GatewayRuntimeBaseImage:    "runtime:base",
		BuilderVersion:             "v1.0.0",
	}

	result, err := gen.GenerateAll()
	require.NoError(t, err)
	require.True(t, result.Success)

	content, err := os.ReadFile(result.GatewayRuntimeDockerfile)
	require.NoError(t, err)
	assert.Contains(t, string(content), "apt-get install -y --no-install-recommends git python3-pip")
}

// ==== DockerfileGenerator tests ====

func TestDockerfileGenerator_GenerateAll_Success(t *testing.T) {
	tmpDir := t.TempDir()

	// Create fake binary
	binPath := filepath.Join(tmpDir, "policy-engine-bin")
	testutils.WriteFile(t, binPath, "#!/bin/bash\necho hello")

	// Create policy directory with policy.yaml
	policyDir := filepath.Join(tmpDir, "policies", "test-policy")
	testutils.CreateDir(t, policyDir)

	policyYAMLPath := filepath.Join(policyDir, "policy.yaml")
	testutils.CreatePolicyYAML(t, policyDir, "test-policy", "v1.0.0")

	outputDir := filepath.Join(tmpDir, "output")

	policies := []*types.DiscoveredPolicy{
		{Name: "test-policy", Version: "v1.0.0", YAMLPath: policyYAMLPath},
	}

	gen := &DockerfileGenerator{
		PolicyEngineBin:            binPath,
		Policies:                   policies,
		OutputDir:                  outputDir,
		GatewayControllerBaseImage: "gc:base",
		GatewayRuntimeBaseImage:    "runtime:base",
		BuilderVersion:             "v1.0.0",
	}

	result, err := gen.GenerateAll()

	require.NoError(t, err)
	assert.True(t, result.Success)
	assert.Empty(t, result.Errors)
	assert.FileExists(t, result.GatewayRuntimeDockerfile)
	assert.FileExists(t, result.GatewayControllerDockerfile)
}

func TestDockerfileGenerator_GenerateAll_GatewayRuntimeFails(t *testing.T) {
	tmpDir := t.TempDir()

	// Create policy directory with policy.yaml
	policyDir := filepath.Join(tmpDir, "policies", "test-policy")
	testutils.CreateDir(t, policyDir)

	policyYAMLPath := filepath.Join(policyDir, "policy.yaml")
	testutils.CreatePolicyYAML(t, policyDir, "test-policy", "v1.0.0")

	outputDir := filepath.Join(tmpDir, "output")

	policies := []*types.DiscoveredPolicy{
		{Name: "test-policy", Version: "v1.0.0", YAMLPath: policyYAMLPath},
	}

	gen := &DockerfileGenerator{
		PolicyEngineBin:            "/nonexistent/binary",
		Policies:                   policies,
		OutputDir:                  outputDir,
		GatewayControllerBaseImage: "gc:base",
		GatewayRuntimeBaseImage:    "runtime:base",
		BuilderVersion:             "v1.0.0",
	}

	result, err := gen.GenerateAll()

	require.NoError(t, err) // GenerateAll doesn't return error, just sets Success=false
	assert.False(t, result.Success)
	assert.NotEmpty(t, result.Errors)
	assert.Contains(t, result.Errors[0].Error(), "gateway runtime generation failed")
}

func TestDockerfileGenerator_GenerateAll_GatewayControllerFails(t *testing.T) {
	tmpDir := t.TempDir()

	// Create fake binary
	binPath := filepath.Join(tmpDir, "policy-engine-bin")
	testutils.WriteFile(t, binPath, "#!/bin/bash\necho hello")

	outputDir := filepath.Join(tmpDir, "output")

	// Policy with non-existent YAML path
	policies := []*types.DiscoveredPolicy{
		{Name: "test-policy", Version: "v1.0.0", YAMLPath: "/nonexistent/policy.yaml"},
	}

	gen := &DockerfileGenerator{
		PolicyEngineBin:            binPath,
		Policies:                   policies,
		OutputDir:                  outputDir,
		GatewayControllerBaseImage: "gc:base",
		GatewayRuntimeBaseImage:    "runtime:base",
		BuilderVersion:             "v1.0.0",
	}

	result, err := gen.GenerateAll()

	require.NoError(t, err)
	assert.False(t, result.Success)
	assert.NotEmpty(t, result.Errors)

	hasGCError := false
	for _, e := range result.Errors {
		if strings.Contains(e.Error(), "gateway controller generation failed") {
			hasGCError = true
			break
		}
	}
	assert.True(t, hasGCError, "expected error containing 'gateway controller generation failed'")
}

func TestDockerfileGenerator_GenerateAll_AllSuccess(t *testing.T) {
	tmpDir := t.TempDir()

	// Create fake binary
	binPath := filepath.Join(tmpDir, "policy-engine-bin")
	testutils.WriteFile(t, binPath, "#!/bin/bash\necho hello")

	outputDir := filepath.Join(tmpDir, "output")

	// No policies - simplest success case
	gen := &DockerfileGenerator{
		PolicyEngineBin:            binPath,
		Policies:                   nil,
		OutputDir:                  outputDir,
		GatewayControllerBaseImage: "gc:base",
		GatewayRuntimeBaseImage:    "runtime:base",
		BuilderVersion:             "v1.0.0",
	}

	result, err := gen.GenerateAll()

	require.NoError(t, err)
	assert.True(t, result.Success)
	assert.Empty(t, result.Errors)
	assert.Equal(t, outputDir, result.OutputDir)
	assert.Equal(t, binPath, result.PolicyEngineBin)
}
