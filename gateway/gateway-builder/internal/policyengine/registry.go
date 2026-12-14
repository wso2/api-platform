/*
 * Copyright (c) 2025, WSO2 LLC. (https://www.wso2.com).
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

package policyengine

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"text/template"

	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/types"
	"github.com/wso2/api-platform/gateway/gateway-builder/templates"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// PolicyImport represents a policy import for code generation
type PolicyImport struct {
	Name             string
	Version          string
	ImportPath       string
	ImportAlias      string
	SystemParameters map[string]interface{} // from policy-definition.yaml
	// ParameterNames and SystemParameterNames are the declared property names (D3).
	ParameterNames       []string
	SystemParameterNames []string
	Runtime              string // "go" or "python"
}

// declaredNames lists the property names a policy declares under parameters or
// systemParameters; empty (never nil) when it declares none. It fails for a schema whose
// names can't all be read: the engine would drop every parameter the list missed.
func declaredNames(p *types.DiscoveredPolicy, system bool) ([]string, error) {
	if p.Definition == nil {
		return []string{}, nil
	}
	schema, kind := p.Definition.Parameters, "parameters"
	if system {
		schema, kind = p.Definition.SystemParameters, "systemParameters"
	}
	if externalRef(schema, 0) != "" {
		// Parameter isolation follows only references within the schema itself. Names declared
		// in another document are not seen, so an API can't set them. The reference itself is
		// not logged: a URI can carry credentials or a query.
		slog.Warn("Policy parameter schema refers to another document; parameters declared there are not passed from APIs",
			"policy", p.Name, "version", p.Version, "schema", kind)
	}
	names, err := policy.PropertyNames(schema)
	if err != nil {
		return nil, fmt.Errorf("policy %s %s: %s: %w", p.Name, p.Version, kind, err)
	}
	return names, nil
}

// declaredParameterNames returns the names declared under parameters and systemParameters.
func declaredParameterNames(p *types.DiscoveredPolicy) (params, system []string, err error) {
	if params, err = declaredNames(p, false); err != nil {
		return nil, nil, err
	}
	if system, err = declaredNames(p, true); err != nil {
		return nil, nil, err
	}
	return params, system, nil
}

// externalRef returns the first $ref in schema that points outside it, or "".
func externalRef(v interface{}, depth int) string {
	if depth > 32 {
		return ""
	}
	switch x := v.(type) {
	case map[string]interface{}:
		if ref, ok := x["$ref"].(string); ok && !strings.HasPrefix(ref, "#") {
			return ref
		}
		for _, child := range x {
			if ref := externalRef(child, depth+1); ref != "" {
				return ref
			}
		}
	case []interface{}:
		for _, child := range x {
			if ref := externalRef(child, depth+1); ref != "" {
				return ref
			}
		}
	}
	return ""
}

// GeneratePluginRegistry generates the plugin_registry.go file
func GeneratePluginRegistry(policies []*types.DiscoveredPolicy, srcDir string) (string, error) {
	slog.Debug("Generating plugin registry",
		"policyCount", len(policies),
		"phase", "generation")

	// Separate Go and Python policies
	var goPolicies []PolicyImport
	var pythonPolicies []PolicyImport

	for _, p := range policies {
		paramNames, systemNames, err := declaredParameterNames(p)
		if err != nil {
			return "", err
		}
		if p.Runtime == "python" {
			pythonPolicies = append(pythonPolicies, PolicyImport{
				Name:                 p.Name,
				Version:              p.Version,
				ImportAlias:          generateImportAlias(p.Name, p.Version),
				SystemParameters:     p.SystemParameters,
				ParameterNames:       paramNames,
				SystemParameterNames: systemNames,
				Runtime:              "python",
			})
		} else {
			// Go policy
			importPath := generateImportPath(p)
			importAlias := generateImportAlias(p.Name, p.Version)

			slog.Debug("Creating policy import",
				"name", p.Name,
				"version", p.Version,
				"importPath", importPath,
				"alias", importAlias,
				"phase", "generation")

			goPolicies = append(goPolicies, PolicyImport{
				Name:                 p.Name,
				Version:              p.Version,
				ImportPath:           importPath,
				ImportAlias:          importAlias,
				SystemParameters:     p.SystemParameters,
				ParameterNames:       paramNames,
				SystemParameterNames: systemNames,
				Runtime:              "go",
			})
		}
	}

	// Parse embedded template
	tmpl, err := template.New("plugin_registry").Parse(templates.PluginRegistryTemplate)
	if err != nil {
		return "", fmt.Errorf("failed to parse template: %w", err)
	}

	slog.Debug("Executing plugin registry template",
		"goPolicyCount", len(goPolicies),
		"pythonPolicyCount", len(pythonPolicies),
		"phase", "generation")

	// Execute template
	var buf bytes.Buffer
	data := struct {
		GoPolicies        []PolicyImport
		PythonPolicies    []PolicyImport
		HasGoPolicies     bool
		HasPythonPolicies bool
	}{
		GoPolicies:        goPolicies,
		PythonPolicies:    pythonPolicies,
		HasGoPolicies:     len(goPolicies) > 0,
		HasPythonPolicies: len(pythonPolicies) > 0,
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("failed to execute template: %w", err)
	}

	return buf.String(), nil
}

// generateImportPath returns the Go import path for a policy.
// For gomodule entries this is the real published module path;
// for filePath entries it is the module path declared in the policy's go.mod.
func generateImportPath(policy *types.DiscoveredPolicy) string {
	return policy.GoModulePath
}

// generateImportAlias creates a valid Go identifier for import alias
func generateImportAlias(name, version string) string {
	// Sanitize name and version to create a valid Go identifier
	alias := sanitizeIdentifier(name)
	versionSuffix := sanitizeIdentifier(version)

	// Combine name and version to ensure uniqueness
	return fmt.Sprintf("%s_%s", alias, versionSuffix)
}

// sanitizeIdentifier converts a string to a valid Go identifier
func sanitizeIdentifier(s string) string {
	// Replace 'v' prefix with '_' so versions like v1.0.0 → _1_0_0
	// (avoids stripping the prefix entirely, which would cause collisions between v1/v2 only if names differ)
	if strings.HasPrefix(s, "v") {
		s = "_" + s[1:]
	}

	// Replace invalid characters.
	var result strings.Builder
	for i, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r == '_') {
			result.WriteRune(r)
		} else if i > 0 && r >= '0' && r <= '9' {
			result.WriteRune(r)
		} else if r == '.' || r == '-' || r == ' ' {
			result.WriteRune('_')
		}
	}

	return result.String()
}
