/*
 * Copyright (c) 2025-2026, Choreo Labs LLC. (https://choreolabs.com).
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

package types

import (
	"slices"
	"time"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// DiscoveredPolicy represents a policy found during the discovery phase
type DiscoveredPolicy struct {
	Name             string
	Version          string
	Path             string
	YAMLPath         string
	GoModPath        string
	SourceFiles      []string
	SystemParameters map[string]interface{}
	Definition       *policy.PolicyDefinition
	GoModulePath     string // The actual Go module path (from go.mod or gomodule field)
	GoModuleVersion  string // Resolved version for gomodule entries (e.g., "v0.1.0")
	IsFilePathEntry  bool   // True if from filePath manifest entry (needs replace directive)
	IsPacked         bool   // True if packed with the builder (see discovery.LoadPatchedPolicies)

	// Runtime is auto-detected: "go" or "python"
	Runtime         string
	PythonSourceDir string // Path to Python source directory (local filePath and extracted pip policies)

	// Pip package fields (set only for pipPackage policies)
	IsPipPackage         bool   // True if from pipPackage manifest entry
	OriginalPipSpec      string // Original pipPackage value from build.yaml before resolution
	PipSpec              string // Full pip specifier (e.g., "my-gateway-policy==1.0.0")
	PipIndexURL          string // Optional custom PyPI index URL
	PythonTopLevelModule string // Python module name from wheel's top_level.txt
}

// ConditionDef represents execution conditions
type ConditionDef struct {
	Supported bool `yaml:"supported"`
}

// BodyRequirements specifies body processing needs
type BodyRequirements struct {
	Request  bool `yaml:"request"`
	Response bool `yaml:"response"`
}

// ValidationResult contains validation errors and warnings
type ValidationResult struct {
	Valid    bool
	Errors   []ValidationError
	Warnings []ValidationWarning
}

// ValidationError represents a validation failure
type ValidationError struct {
	PolicyName    string
	PolicyVersion string
	FilePath      string
	LineNumber    int
	Message       string
}

// ValidationWarning represents a non-blocking validation issue
type ValidationWarning struct {
	PolicyName    string
	PolicyVersion string
	FilePath      string
	Message       string
}

// BuildMetadata contains information about the build
type BuildMetadata struct {
	Timestamp      time.Time
	BuilderVersion string
	Version        string // Policy Engine version
	GitCommit      string // Git commit hash
	Policies       []PolicyInfo
}

// PolicyInfo contains basic policy information for build metadata
type PolicyInfo struct {
	Name    string
	Version string
}

// CoverageOptions controls Go coverage instrumentation.
type CoverageOptions struct {
	Enabled  bool
	Packages string
}

// CompilationOptions contains settings for the compilation phase.
type CompilationOptions struct {
	OutputPath  string
	LDFlags     string
	BuildTags   []string
	CGOEnabled  bool
	TargetOS    string
	TargetArch  string
	Coverage    CoverageOptions
	EnableDebug bool // Disable optimizations/inlining for dlv remote debugging
}

// PackagingMetadata contains Docker image metadata
type PackagingMetadata struct {
	BaseImage      string
	Labels         map[string]string
	BuildTimestamp time.Time
	Policies       []PolicyInfo
}

// HasPythonPolicies reports whether any discovered policy runs on the Python
// executor. The gateway runtime Dockerfile installs Python dependencies only
// for such a build: with Go-only policies the merged requirements are already
// satisfied by /app/python-libs in the base image, so the step would require
// APT and PyPI access for nothing. See wso2/api-platform#4349.
func HasPythonPolicies(policies []*DiscoveredPolicy) bool {
	return slices.ContainsFunc(policies, func(p *DiscoveredPolicy) bool {
		return p != nil && p.Runtime == "python"
	})
}
