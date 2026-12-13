/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package policyv1alpha2

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// PolicyParameters holds policy configuration with type-safe validated values
type PolicyParameters struct {
	// Raw parameter values as received from xDS config (JSON/YAML)
	Raw map[string]interface{}

	// Validated parameters matching the policy's schema
	// Validated at configuration time, not execution time
	// Key: parameter name, Value: typed validated value
	Validated map[string]TypedValue
}

// PolicyDefinition describes a specific version of a policy
type PolicyDefinition struct {
	// Policy name (e.g., "jwtValidation", "rateLimiting")
	Name string `yaml:"name" json:"name"`

	// Semantic version of THIS definition (e.g., "v1.0.0", "v2.0.0")
	// Each version gets its own PolicyDefinition
	Version string `yaml:"version" json:"version"`

	// Parameters for THIS version
	// Each schema defines name, type, validation rules
	Parameters map[string]interface{} `yaml:"parameters" json:"parameters"`

	// SystemParameters for THIS version
	SystemParameters map[string]interface{} `yaml:"systemParameters" json:"systemParameters"`

	// ParameterNames and SystemParameterNames are the property names the policy declares under
	// parameters and systemParameters. The gateway builder fills them; the engine keeps only
	// ParameterNames from an API's params, so an API cannot override an operator-only system
	// parameter. Nil means the definition was built without them (older builder): params are
	// merged as before and not isolated.
	ParameterNames       []string `yaml:"-" json:"-"`
	SystemParameterNames []string `yaml:"-" json:"-"`
}

// PropertyNames returns the sorted property names of a JSON-schema object, or an empty
// (non-nil) slice when it declares none. Names declared inside allOf, anyOf or oneOf
// branches, or behind a local $ref ("#/..."), count too, so a schema that declares its
// fields there does not have every parameter dropped by parameter isolation. References
// are read as the controller's validator (gojsonschema) reads them when it checks an API's
// params: a $ref is resolved against schema itself, its percent-encoded fragment decoded,
// and the keywords beside it are ignored. A reference to another document is not followed.
func PropertyNames(schema map[string]interface{}) []string {
	seen := map[string]bool{}
	collectPropertyNames(schema, schema, seen, map[string]bool{}, 0)
	names := make([]string, 0, len(seen))
	for k := range seen {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// maxSchemaCombinatorDepth bounds the walk through nested combinators and references.
const maxSchemaCombinatorDepth = 8

// collectPropertyNames adds the names schema declares to seen. root is the document local
// references resolve against; following tracks the references on the current path, so a
// reference cycle ends instead of looping.
func collectPropertyNames(root, schema map[string]interface{}, seen, following map[string]bool, depth int) {
	if schema == nil || depth > maxSchemaCombinatorDepth {
		return
	}
	// The validator follows a $ref and ignores every keyword beside it, so names written
	// there are never checked and are not declared parameters either.
	if ref, ok := schema["$ref"].(string); ok {
		if target, ok := resolveLocalRef(root, ref); ok && !following[ref] {
			following[ref] = true
			collectPropertyNames(root, target, seen, following, depth+1)
			delete(following, ref)
		}
		return
	}
	props, _ := schema["properties"].(map[string]interface{})
	for k := range props {
		seen[k] = true
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		branches, _ := schema[key].([]interface{})
		for _, b := range branches {
			if m, ok := b.(map[string]interface{}); ok {
				collectPropertyNames(root, m, seen, following, depth+1)
			}
		}
	}
}

// resolveLocalRef resolves a same-document reference ("#" or "#/a/b") as a JSON pointer
// (RFC 6901) into root, taking the pointer from the URI's decoded fragment as gojsonreference
// does. It reports false for any other reference or a missing target.
func resolveLocalRef(root map[string]interface{}, ref string) (map[string]interface{}, bool) {
	if !strings.HasPrefix(ref, "#") {
		return nil, false
	}
	u, err := url.Parse(ref)
	if err != nil {
		return nil, false
	}
	ptr := u.Fragment
	if ptr == "" {
		return root, true
	}
	if !strings.HasPrefix(ptr, "/") {
		return nil, false
	}
	var cur interface{} = root
	for _, tok := range strings.Split(ptr[1:], "/") {
		tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
		switch c := cur.(type) {
		case map[string]interface{}:
			next, ok := c[tok]
			if !ok {
				return nil, false
			}
			cur = next
		case []interface{}:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(c) {
				return nil, false
			}
			cur = c[i]
		default:
			return nil, false
		}
	}
	m, ok := cur.(map[string]interface{})
	return m, ok
}

// PolicySpec is a configuration instance specifying how to use a policy
type PolicySpec struct {
	// Policy identifier (e.g., "jwtValidation", "rateLimiting")
	// Must match a registered policy name in PolicyRegistry
	Name string `yaml:"name" json:"name"`

	// Semantic version of policy implementation (e.g., "v1.0.0", "v2.1.0")
	// Must match a registered policy version in PolicyRegistry
	Version string `yaml:"version" json:"version"`

	// Static enable/disable toggle
	// If false, policy never executes regardless of ExecutionCondition
	Enabled bool `yaml:"enabled" json:"enabled"`

	// Typed and validated configuration parameters
	// Validated against PolicyDefinition.ParameterSchemas at config time
	Parameters PolicyParameters `yaml:"parameters" json:"parameters"`

	// Optional CEL expression for dynamic conditional execution
	// nil = always execute (when Enabled=true)
	// non-nil = only execute when expression evaluates to true
	// Expression context: RequestContext (request phase) or ResponseContext (response phase)
	ExecutionCondition *string `yaml:"executionCondition,omitempty" json:"executionCondition,omitempty"`
}
