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

package utils

import (
	"fmt"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/xds"
)

// A route key (METHOD|PATH|VHOST) names one route and its policy chain. Two deployed
// artifacts with the same key collapse to one policy chain while Envoy keeps both routes,
// so traffic can reach one API's backend under the other's policies. A SoapApi's keys
// follow from its context and vhosts alone, so two SoapApis on the same context and vhost
// always collide, as does a RestApi with a wildcard "/*" GET or POST operation there.
//
// The checks below run before a deployed SoapApi or RestApi is persisted. A RestApi is
// checked only against SoapApis: collisions between RestApis predate this check, and
// refusing them now could refuse configurations gateways already serve.
func init() {
	RegisterKindRouteChecker(soapApiKind, checkSoapAPIRoutes)
	RegisterKindRouteChecker(models.KindRestApi, checkRestAPIRoutesAgainstSoapAPIs)
}

// checkSoapAPIRoutes refuses a SoapApi whose sandbox resolves to its main vhost — the
// transformer would refuse it, leaving it stored as deployed with no routes, and failing
// startup on restart — and one whose routes another deployed SoapApi or RestApi publishes.
func checkSoapAPIRoutes(db storage.Storage, vhosts config.VHostsConfig, cfg any, apiID string) error {
	soapConfig, ok := cfg.(api.SoapAPI)
	if !ok {
		return nil
	}
	main, sandbox, hasSandbox := config.SoapAPIVhosts(soapConfig.Spec, vhosts)
	if hasSandbox && sandbox == main {
		return &ValidationErrorListError{Errors: []config.ValidationError{{
			Field:   "spec.vhosts.sandbox",
			Message: fmt.Sprintf("the sandbox upstream resolves to the same vhost %q as the main upstream; configure a distinct sandbox vhost", main),
		}}}
	}

	own := soapAPIRouteKeys(soapConfig.Spec, vhosts)
	for _, kind := range []string{models.KindSoapApi, models.KindRestApi} {
		if err := checkRouteKeysAgainst(db, kind, own, apiID, vhosts); err != nil {
			return err
		}
	}
	return nil
}

// checkRestAPIRoutesAgainstSoapAPIs refuses a RestApi that would publish a route a
// deployed SoapApi already publishes.
func checkRestAPIRoutesAgainstSoapAPIs(db storage.Storage, vhosts config.VHostsConfig, cfg any, apiID string) error {
	restConfig, ok := cfg.(api.RestAPI)
	if !ok {
		return nil
	}
	return checkRouteKeysAgainst(db, models.KindSoapApi, restAPIRouteKeys(restConfig.Spec, vhosts), apiID, vhosts)
}

// checkRouteKeysAgainst reports a conflict when a deployed artifact of kind, other than
// apiID, publishes any of the keys in own.
func checkRouteKeysAgainst(db storage.Storage, kind string, own map[string]bool, apiID string, vhosts config.VHostsConfig) error {
	if len(own) == 0 {
		return nil
	}
	others, err := db.GetAllConfigsByKind(kind)
	if err != nil {
		return fmt.Errorf("failed to check %s routes for conflicts: %w", kind, err)
	}
	for _, other := range others {
		if other == nil || other.UUID == apiID || other.DesiredState != models.StateDeployed {
			continue
		}
		var keys map[string]bool
		switch c := other.Configuration.(type) {
		case api.SoapAPI:
			keys = soapAPIRouteKeys(c.Spec, vhosts)
		case api.RestAPI:
			keys = restAPIRouteKeys(c.Spec, vhosts)
		}
		for key := range keys {
			if own[key] {
				return fmt.Errorf("%w: %s '%s' already serves the route %s", storage.ErrConflict, kind, other.Handle, key)
			}
		}
	}
	return nil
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
			keys[xds.GenerateRouteName(method, spec.Context, spec.Version, config.SoapWildcardPath, host)] = true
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
			keys[xds.GenerateRouteName(op.EffectiveMethod(), spec.Context, spec.Version, op.EffectivePath(), host)] = true
		}
	}
	return keys
}
