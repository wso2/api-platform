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

package utils

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	commonconstants "github.com/wso2/api-platform/common/constants"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"gopkg.in/yaml.v3"
)

// SoapApi is wired into DeployAPIConfiguration through the same extension points as
// GraphQLApi (see graphql_deployment.go): it self-registers its deploy parser, config
// validator and vhost-sentinel resolver here rather than adding cases to
// api_deployment.go's core switches.
func init() {
	RegisterKindDeployParser(soapApiKind, parseSoapAPIDeployment)
	RegisterKindConfigValidator(soapApiKind, validateSoapAPIConfig)
	RegisterKindVhostSentinelResolver(fmt.Sprintf("%T", api.SoapAPI{}), resolveSoapAPIVhostSentinels)
	RegisterKindSpecDesiredState(soapApiKind, soapSpecDesiredState)
}

// soapSpecDesiredState maps a SoapApi's spec.deploymentState onto the stored desired state.
// "undeployed" keeps the configuration but withdraws its routes; absent means deployed.
func soapSpecDesiredState(cfg any) models.DesiredState {
	c, ok := cfg.(api.SoapAPI)
	if !ok || c.Spec.DeploymentState == nil {
		return ""
	}
	if *c.Spec.DeploymentState == api.SoapAPIDataDeploymentStateUndeployed {
		return models.StateUndeployed
	}
	return models.StateDeployed
}

const soapApiKind = string(api.SoapAPIKindSoapApi)

// soapSpecRules supplies the spec-level rules SoapApi shares with RestApi
// (displayName, version, context).
var soapSpecRules = config.NewAPIValidator()

// soapPolicyValidator validates spec.policies references. It is nil until
// SetSoapPolicyValidator is called from main.go, for the same reason as
// graphQLPolicyValidator: the policy definitions are not loaded yet when init() runs.
var soapPolicyValidator *config.PolicyValidator

// SetSoapPolicyValidator wires the shared policy validator into SoapApi config
// validation. Call once from main.go after config.NewPolicyValidator is constructed.
func SetSoapPolicyValidator(pv *config.PolicyValidator) {
	soapPolicyValidator = pv
}

// parseSoapAPIDeployment is the KindDeployParser for SoapApi: the whole request body is
// parsed directly into api.SoapAPI (the deployable shape).
func parseSoapAPIDeployment(parser *config.Parser, data []byte, contentType string) (any, string, string, string, error) {
	var soapConfig api.SoapAPI
	if err := parser.Parse(data, contentType, &soapConfig); err != nil {
		return nil, "", "", "", fmt.Errorf("failed to unmarshal SOAP API configuration: %w", err)
	}
	if err := rejectUnknownSoapAPIFields(data); err != nil {
		return nil, "", "", "", err
	}
	handle := soapConfig.Metadata.Name
	kind := string(soapConfig.Kind)
	annotationArtifactID := AnnotationValue(soapConfig.Metadata.Annotations, commonconstants.AnnotationArtifactID)
	return soapConfig, handle, kind, annotationArtifactID, nil
}

// rejectUnknownSoapAPIFields refuses a SoapApi body carrying a field the kind does not define.
// A misspelt key would otherwise be dropped without a word — "deploymentSate: undeployed"
// would publish the routes it was meant to withdraw. The body is decoded once more with the
// YAML decoder in known-fields mode (JSON is YAML), so it applies the same scalar rules as the
// typed parse — an unquoted number in a string field is accepted here as there — and refuses
// unknown keys only. Free-form maps, such as policy params, stay open.
func rejectUnknownSoapAPIFields(data []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var strict api.SoapAPI
	if err := dec.Decode(&strict); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("invalid SOAP API configuration: %w", err)
	}
	return nil
}

// validateSoapAPIConfig is the KindConfigValidator for SoapApi.
func validateSoapAPIConfig(cfg any) (apiName, apiVersion string, validationErrors []config.ValidationError) {
	soapConfig, ok := cfg.(api.SoapAPI)
	if !ok {
		return "", "", []config.ValidationError{{
			Field:   "config",
			Message: fmt.Sprintf("unexpected configuration type %T for SoapApi", cfg),
		}}
	}

	var errors []config.ValidationError

	if soapConfig.Kind != api.SoapAPIKindSoapApi {
		errors = append(errors, config.ValidationError{
			Field:   "kind",
			Message: "Unsupported kind (must be 'SoapApi')",
		})
	}

	errors = append(errors, config.ValidateMetadata(&soapConfig.Metadata)...)

	spec := soapConfig.Spec
	errors = append(errors, soapSpecRules.ValidateDisplayName(spec.DisplayName)...)
	errors = append(errors, soapSpecRules.ValidateVersion(spec.Version)...)
	errors = append(errors, soapSpecRules.ValidateContext(spec.Context)...)

	errors = append(errors, validateDirectUpstream(soapApiKind, "main", &spec.Upstream.Main)...)
	errors = append(errors, rejectSoapUpstreamTLS("main", &spec.Upstream.Main)...)
	if spec.Upstream.Sandbox != nil {
		errors = append(errors, validateDirectUpstream(soapApiKind, "sandbox", spec.Upstream.Sandbox)...)
		errors = append(errors, rejectSoapUpstreamTLS("sandbox", spec.Upstream.Sandbox)...)
	}

	errors = append(errors, validateSoapAPIVhosts(&soapConfig)...)

	if soapPolicyValidator != nil {
		errors = append(errors, soapPolicyValidator.ValidateSoapAPIPolicies(&soapConfig)...)
	}

	return spec.DisplayName, spec.Version, errors
}

// soapVhostRegex accepts a hostname, as the management schema's vhosts pattern does, plus a
// single leading or trailing "*": the Envoy wildcard form the router's default vhosts use
// ("*", "sandbox-*"), which an omitted vhost resolves to.
var soapVhostRegex = regexp.MustCompile(`^(\*|\*?[a-zA-Z0-9.\-]+|[a-zA-Z0-9.\-]+\*)$`)

// validateSoapAPIVhosts checks the resolved, rendered vhosts before the config is stored. A
// value such as "https://soap.example.com" would otherwise be persisted and published as an
// Envoy domain that no request Host header can match.
func validateSoapAPIVhosts(c *api.SoapAPI) []config.ValidationError {
	if c.Spec.Vhosts == nil {
		return nil
	}
	var errs []config.ValidationError
	// An empty value is what a vhost resolves to when the router has no default for it; the
	// transformer falls back for that itself, so only a value that was set is checked.
	check := func(field, value string) {
		if value != "" && !soapVhostRegex.MatchString(value) {
			errs = append(errs, config.ValidationError{
				Field:   field,
				Message: "must be a hostname (letters, digits, '.' and '-')",
			})
		}
	}
	check("spec.vhosts.main", c.Spec.Vhosts.Main)
	if c.Spec.Vhosts.Sandbox != nil {
		check("spec.vhosts.sandbox", *c.Spec.Vhosts.Sandbox)
	}
	return errs
}

// rejectSoapUpstreamTLS rejects a tls block on a SoapApi upstream. Nothing on the SOAP
// path reads it, so accepting it would deploy an API whose upstream TLS settings were
// silently ignored. Unlike RestApi, a SoapApi has no upstreamDefinitions to move it to.
func rejectSoapUpstreamTLS(label string, up *api.Upstream) []config.ValidationError {
	if up == nil || up.Tls == nil {
		return nil
	}
	return []config.ValidationError{{
		Field:   "spec.upstream." + label + ".tls",
		Message: "tls is not supported on a SoapApi upstream",
	}}
}

// resolveSoapAPIVhostSentinels freezes a SoapApi's vhosts to concrete hostnames, the
// same way resolveVhostSentinels does for RestApi: omitted vhosts take the current
// gateway defaults, and the gateway-default sentinel is replaced by its value.
func resolveSoapAPIVhostSentinels(cfg any, routerCfg *config.RouterConfig) (any, error) {
	c, ok := cfg.(api.SoapAPI)
	if !ok {
		return cfg, nil
	}
	if c.Spec.Vhosts == nil {
		c.Spec.Vhosts = &struct {
			Main    string  `json:"main" yaml:"main"`
			Sandbox *string `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
		}{
			Main: routerCfg.VHosts.Main.Default,
		}
		if sandboxDefault := routerCfg.VHosts.Sandbox.Default; sandboxDefault != "" {
			c.Spec.Vhosts.Sandbox = &sandboxDefault
		}
		return c, nil
	}
	// An omitted or blank vhost is frozen to the default as well, so a stored SoapApi keeps
	// its hostnames, and the routes it owns, when the router defaults later change.
	if c.Spec.Vhosts.Main == constants.VHostGatewayDefault || strings.TrimSpace(c.Spec.Vhosts.Main) == "" {
		c.Spec.Vhosts.Main = routerCfg.VHosts.Main.Default
	}
	if c.Spec.Vhosts.Sandbox == nil || strings.TrimSpace(*c.Spec.Vhosts.Sandbox) == "" || *c.Spec.Vhosts.Sandbox == constants.VHostGatewayDefault {
		resolved := routerCfg.VHosts.Sandbox.Default
		if resolved != "" {
			c.Spec.Vhosts.Sandbox = &resolved
		} else {
			c.Spec.Vhosts.Sandbox = nil
		}
	}
	return c, nil
}
