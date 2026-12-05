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
	"fmt"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// A route key (METHOD|PATH|VHOST) names one route and its policy chain. Two deployed
// artifacts with the same key collapse to one policy chain while Envoy keeps both routes,
// so traffic can reach one API's backend under the other's policies. A SoapApi's keys
// follow from its context and vhosts alone, so a SoapApi collides with any artifact that
// publishes "<context>/*" on its vhost: another SoapApi, a RestApi with a wildcard GET or
// POST operation, or an LLM provider in allow-all mode, whose catch-all routes are "/*".
//
// The checks below run before a SoapApi or RestApi is persisted, under storage.LockRoutes,
// so a concurrent deployment cannot pass the same check. A RestApi is checked only against
// SoapApis: collisions between other kinds predate this check, and refusing them now could
// refuse configurations gateways already serve.
func init() {
	RegisterKindRouteChecker(soapApiKind, checkSoapAPIRoutes)
	RegisterKindRouteChecker(models.KindRestApi, checkRestAPIRoutesAgainstSoapAPIs)
}

// ArtifactRouteKeysFunc returns the route keys a stored artifact publishes: the keys of the
// runtime configuration its kind's transformer builds from it, rendered and, for a derived
// kind (LLM provider/proxy, MCP proxy), hydrated first.
type ArtifactRouteKeysFunc func(cfg *models.StoredConfig) (map[string]bool, error)

// artifactRouteKeys is set from main.go, where the transformers are built. Until it is set,
// only SoapApi and RestApi keys can be worked out (soapAPIRouteKeys, restAPIRouteKeys).
var artifactRouteKeys ArtifactRouteKeysFunc

// SetArtifactRouteKeys wires the function that works out any artifact's route keys into the
// SoapApi route check. Call once from main.go after the transformer registry is built.
func SetArtifactRouteKeys(fn ArtifactRouteKeysFunc) {
	artifactRouteKeys = fn
}

// checkSoapAPIRoutes refuses, in either state, a SoapApi whose sandbox resolves to its main
// vhost: the transformer refuses it, so stored it would fail startup. A deployed SoapApi is
// also refused when another deployed artifact of any kind publishes one of its routes.
func checkSoapAPIRoutes(rc RouteCheck, cfg any) error {
	soapConfig, ok := cfg.(api.SoapAPI)
	if !ok {
		return nil
	}
	main, sandbox, hasSandbox := config.SoapAPIVhosts(soapConfig.Spec, rc.VHosts)
	if hasSandbox && sandbox == main {
		return &ValidationErrorListError{Errors: []config.ValidationError{{
			Field:   "spec.vhosts.sandbox",
			Message: fmt.Sprintf("the sandbox upstream resolves to the same vhost %q as the main upstream; configure a distinct sandbox vhost", main),
		}}}
	}
	if !rc.Deployed {
		return nil
	}

	own := soapAPIRouteKeys(soapConfig.Spec, rc.VHosts)
	others, err := rc.DB.GetAllConfigs()
	if err != nil {
		return fmt.Errorf("failed to check SOAP API routes for conflicts: %w", err)
	}
	for _, other := range others {
		if !rc.isOtherDeployed(other) {
			continue
		}
		keys, err := rc.routeKeysOf(other)
		if err != nil {
			// An artifact whose routes cannot be worked out publishes none either: the
			// translator drops what its transformer refuses.
			continue
		}
		if key, hit := firstShared(own, keys); hit {
			return routeConflict(other, key)
		}
	}
	return nil
}

// checkRestAPIRoutesAgainstSoapAPIs refuses a deployed RestApi that would publish a route a
// deployed SoapApi already publishes.
func checkRestAPIRoutesAgainstSoapAPIs(rc RouteCheck, cfg any) error {
	restConfig, ok := cfg.(api.RestAPI)
	if !ok || !rc.Deployed {
		return nil
	}
	own := restAPIRouteKeys(restConfig.Spec, rc.VHosts)
	if len(own) == 0 {
		return nil
	}
	soapAPIs, err := rc.DB.GetAllConfigsByKind(models.KindSoapApi)
	if err != nil {
		return fmt.Errorf("failed to check REST API routes for conflicts: %w", err)
	}
	for _, other := range soapAPIs {
		if !rc.isOtherDeployed(other) {
			continue
		}
		soapConfig, ok := rc.rendered(other).(api.SoapAPI)
		if !ok {
			continue
		}
		if key, hit := firstShared(own, soapAPIRouteKeys(soapConfig.Spec, rc.VHosts)); hit {
			return routeConflict(other, key)
		}
	}
	return nil
}

// isOtherDeployed reports whether a stored artifact is deployed and is not the one being
// checked.
func (rc RouteCheck) isOtherDeployed(other *models.StoredConfig) bool {
	return other != nil && other.UUID != rc.APIID && other.DesiredState == models.StateDeployed
}

// rendered is a stored artifact's configuration with its templates resolved, which is what
// its routes are built from; the stored form keeps {{ env ... }} and the like as written.
func (rc RouteCheck) rendered(other *models.StoredConfig) any {
	if rc.Render == nil {
		return other.Configuration
	}
	return rc.Render(other)
}

// routeKeysOf returns the route keys a stored artifact publishes.
func (rc RouteCheck) routeKeysOf(other *models.StoredConfig) (map[string]bool, error) {
	if artifactRouteKeys != nil {
		return artifactRouteKeys(other)
	}
	switch c := rc.rendered(other).(type) {
	case api.SoapAPI:
		return soapAPIRouteKeys(c.Spec, rc.VHosts), nil
	case api.RestAPI:
		return restAPIRouteKeys(c.Spec, rc.VHosts), nil
	}
	return nil, nil
}

func firstShared(own, other map[string]bool) (string, bool) {
	for key := range other {
		if own[key] {
			return key, true
		}
	}
	return "", false
}

func routeConflict(other *models.StoredConfig, key string) error {
	return fmt.Errorf("%w: %s '%s' already serves the route %s", errRouteConflict, other.Kind, other.Handle, key)
}

// soapAPIRouteKeys are the route keys the SoapApi transformer publishes for spec.
func soapAPIRouteKeys(spec api.SoapAPIData, vhosts config.VHostsConfig) map[string]bool {
	main, sandbox, hasSandbox := config.SoapAPIVhosts(spec, vhosts)
	hosts := []string{main}
	if hasSandbox {
		hosts = append(hosts, sandbox)
	}
	keys := make(map[string]bool, len(hosts)*len(config.SoapRouteMethods))
	for _, host := range hosts {
		for _, method := range config.SoapRouteMethods {
			keys[generateRouteName(method, spec.Context, spec.Version, config.SoapWildcardPath, host)] = true
		}
	}
	return keys
}

// restAPIRouteKeys are the route keys the RestApi transformer publishes for spec's
// operations without header matches. An operation with header matches carries a
// discriminator in its key, so it cannot equal a SOAP route's key.
func restAPIRouteKeys(spec api.APIConfigData, vhosts config.VHostsConfig) map[string]bool {
	mains, sandbox, hasSandbox := config.RestAPIVhosts(spec, vhosts)
	hosts := append([]string{}, mains...)
	if hasSandbox {
		hosts = append(hosts, sandbox)
	}
	keys := make(map[string]bool)
	for _, op := range spec.Operations {
		if len(op.EffectiveHeaders()) > 0 {
			continue
		}
		for _, host := range hosts {
			keys[generateRouteName(op.EffectiveMethod(), spec.Context, spec.Version, op.EffectivePath(), host)] = true
		}
	}
	return keys
}
