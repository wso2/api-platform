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

package config

import (
	"sort"
	"strings"

	versionutil "github.com/wso2/api-platform/common/version"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// BackendRoutingAnnotation marks a policy parameter that makes a route select its cluster per
// request among the gateway's global Backends. The controller reads it from the policy
// definitions, so no policy name is hard-coded: a route is divertible when its chain sets such a
// parameter.
const BackendRoutingAnnotation = "x-choreolabs-backend-routing"

const (
	// BackendRoutingName annotates a parameter whose value names a fixed target: the API's
	// upstream definition of that name when the API has one, otherwise a Backend (e.g.
	// dynamic-endpoint's targetUpstream).
	BackendRoutingName = "name"
	// BackendRoutingExpression annotates a parameter holding an expression evaluated per request
	// to name the Backend (e.g. a custom policy's backendExpression).
	BackendRoutingExpression = "expression"
)

// BackendRoutingIndex maps a policy (name and major version) to its annotated parameters. Built
// once from the loaded policy definitions.
type BackendRoutingIndex map[string]map[string]backendRoutingParam

// backendRoutingParam is one annotated parameter of a policy version.
type backendRoutingParam struct {
	// annotation is the BackendRoutingAnnotation value: BackendRoutingName or BackendRoutingExpression.
	annotation string
	// systemDefault is set when the definition's systemParameters also declare the parameter. The
	// policy engine then fills it from the gateway configuration whenever an attachment leaves it
	// out, so every instance of the policy may route to a Backend.
	systemDefault bool
}

func backendRoutingKey(name, majorVersion string) string {
	return name + "|" + majorVersion
}

// definitionProperties returns the properties of a policy definition's parameter schema, or nil.
func definitionProperties(schema *map[string]interface{}) map[string]interface{} {
	if schema == nil {
		return nil
	}
	properties, _ := (*schema)["properties"].(map[string]interface{})
	return properties
}

// BuildBackendRoutingIndex collects every parameter annotated BackendRoutingAnnotation from the
// policy definitions' parameters and systemParameters schemas.
func BuildBackendRoutingIndex(definitions map[string]models.PolicyDefinition) BackendRoutingIndex {
	index := BackendRoutingIndex{}
	for _, def := range definitions {
		params, system := definitionProperties(def.Parameters), definitionProperties(def.SystemParameters)
		for _, properties := range []map[string]interface{}{params, system} {
			for param, raw := range properties {
				schema, ok := raw.(map[string]interface{})
				if !ok {
					continue
				}
				value, ok := schema[BackendRoutingAnnotation].(string)
				if !ok || value == "" {
					continue
				}
				key := backendRoutingKey(def.Name, versionutil.MajorVersion(def.Version))
				if index[key] == nil {
					index[key] = map[string]backendRoutingParam{}
				}
				_, fromConfig := system[param]
				index[key][param] = backendRoutingParam{annotation: value, systemDefault: fromConfig}
			}
		}
	}
	return index
}

// annotated returns the annotated parameters of a policy version, which may be major-only ("v1")
// or full ("v1.1.0").
func (idx BackendRoutingIndex) annotated(name, version string) map[string]backendRoutingParam {
	if len(idx) == 0 {
		return nil
	}
	return idx[backendRoutingKey(name, versionutil.MajorVersion(strings.TrimSpace(version)))]
}

// RoutesToBackends reports whether a policy instance with these parameters may route a request to
// a global Backend: it sets at least one annotated parameter to a non-empty value, or the policy
// engine fills an annotated parameter from the gateway configuration.
func (idx BackendRoutingIndex) RoutesToBackends(name, version string, params map[string]interface{}) bool {
	for param, p := range idx.annotated(name, version) {
		if p.systemDefault || isSetParam(params[param]) {
			return true
		}
	}
	return false
}

// StaticBackendRef is one parameter of a policy instance that names a fixed target, which is a
// Backend unless the API has an upstream definition of the same name.
type StaticBackendRef struct {
	// Param is the parameter name, e.g. targetUpstream.
	Param string
	// Backend is the name it holds.
	Backend string
}

// StaticBackendRefs returns the parameters of a policy instance annotated BackendRoutingName
// that are set, ordered by parameter name. The caller excludes names that resolve to one of the
// API's own upstream definitions. A value the policy engine takes from the gateway configuration
// is not the API's, so it is not returned.
func (idx BackendRoutingIndex) StaticBackendRefs(name, version string, params map[string]interface{}) []StaticBackendRef {
	var refs []StaticBackendRef
	for param, p := range idx.annotated(name, version) {
		if p.annotation != BackendRoutingName {
			continue
		}
		if value, ok := params[param].(string); ok && strings.TrimSpace(value) != "" {
			refs = append(refs, StaticBackendRef{Param: param, Backend: strings.TrimSpace(value)})
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Param < refs[j].Param })
	return refs
}

func isSetParam(value interface{}) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(v) != ""
	default:
		return true
	}
}
