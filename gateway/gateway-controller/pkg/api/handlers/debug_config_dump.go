/*
 * Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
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

package handlers

import (
	"github.com/wso2/api-platform/common/redact"
	adminapi "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/admin"
)

// DebugConfigDump returns the configuration dump for the debug socket (a debugapi.ConfigDumpFunc).
// Resolved secrets are always redacted, as in ConfigDumpJSON. The other values that can hold a
// credential are masked unless showValues is set.
func (s *APIServer) DebugConfigDump(showValues bool) ([]byte, error) {
	dump, err := s.BuildConfigDumpResponse(s.logger)
	if err != nil {
		return nil, err
	}
	if !showValues {
		maskConfigDump(dump, s.store.GetAllSensitiveValues())
	}
	return s.redactConfigDump(dump)
}

// maskConfigDump masks the artifact configurations of a dump in place; they are copies that
// BuildConfigDumpResponse made for it. The rest of the dump holds no values an API developer
// wrote: policy definitions are schemas, and certificates are listed without their PEM.
func maskConfigDump(dump *adminapi.ConfigDumpResponse, secrets []string) {
	if dump.Apis != nil {
		for _, item := range *dump.Apis {
			if item.Configuration != nil {
				maskFields(*item.Configuration, "", secrets)
			}
		}
	}
	if dump.Budgets != nil {
		for _, item := range *dump.Budgets {
			if item.Configuration != nil {
				maskFields(*item.Configuration, "", secrets)
			}
		}
	}
}

// readableFields are the text fields of an artifact that stay readable in a masked dump: what it
// is, where it is served and what it is made of. Every other text is masked, so that a field
// which is new, or which the schema does not know, is hidden until it is listed here.
var readableFields = toSet(
	// Identity and state
	"apiVersion", "kind", "name", "displayName", "version", "id", "alias", "as",
	"deploymentState", "status", "state", "type", "mode", "subscriptionPlans", "labels",
	// Routing
	"context", "vhost", "main", "sandbox", "method", "methods", "path", "basePath", "ref",
	"hostRewrite", "timeout", "idleTimeout", "connect", "specVersion", "specVersions",
	// Upstream TLS and authentication, without the credential
	"identity", "trustedCAs", "header", "policyName", "policyVersion",
	// LLM and models
	"template", "inboundTemplate", "exposure", "provider", "modelName", "endpoints", "upstreamPaths",
	// Agents
	"protocolVersion", "protocolBinding", "pathPrefix",
	// Budgets
	"budgetKey", "project", "amount", "period", "action",
)

// freeFormFields hold whatever the author or a policy defines, under names that mean nothing here,
// so everything below them is masked: numbers as well as text.
var freeFormFields = toSet("params", "policyParams", "annotations", "content")

func toSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// maskFields masks the values of an object that is the value of the field parent.
func maskFields(object map[string]any, parent string, secrets []string) {
	for name, value := range object {
		switch {
		case freeFormFields[name]:
			object[name] = maskAll(value)
		case parent == "labels", parent == "path" && name == "value":
			// Labels are made to be read, and an operation's path match is {"type", "value"}.
		default:
			object[name] = maskField(name, value, secrets)
		}
	}
}

func maskField(name string, value any, secrets []string) any {
	switch v := value.(type) {
	case map[string]any:
		maskFields(v, name, secrets)
	case []any:
		for i := range v {
			v[i] = maskField(name, v[i], secrets)
		}
	case string:
		switch {
		case name == "url":
			// The secrets first: redact.URL rewrites the URL, and a secret in it would no longer match.
			return redact.URL(redact.Redact(v, secrets))
		case v != "" && !readableFields[name]:
			return redact.MaskedPlaceholder
		}
	}
	return value
}

// maskAll keeps the names and the shape of a JSON value and masks the rest. An empty value stays
// empty, so a credential that is missing can be seen to be missing.
func maskAll(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for name := range v {
			v[name] = maskAll(v[name])
		}
		return v
	case []any:
		for i := range v {
			v[i] = maskAll(v[i])
		}
		return v
	case nil:
		return nil
	case string:
		if v == "" {
			return v
		}
	}
	return redact.MaskedPlaceholder
}
