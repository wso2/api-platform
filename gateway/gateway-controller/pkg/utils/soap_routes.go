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
	"errors"
	"fmt"
	"log/slog"
	"strings"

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
// The checks below run before an artifact that publishes routes is persisted as deployed,
// under storage.LockRoutes, so a concurrent deployment cannot pass the same check. A SoapApi
// is checked against every deployed artifact; every other route-publishing kind is checked
// against deployed SoapApis. Collisions between two artifacts of other kinds predate this
// check, and refusing them now could refuse configurations gateways already serve.
func init() {
	RegisterKindRouteChecker(soapApiKind, checkSoapAPIRoutes)
	for _, kind := range []string{models.KindRestApi, models.KindLlmProvider, models.KindLlmProxy, models.KindMcp, models.KindAgent} {
		RegisterKindRouteChecker(kind, checkRoutesAgainstSoapAPIs)
	}
}

// ArtifactRouteKeysFunc returns the route keys a stored artifact publishes. live adds the
// keys of the runtime configuration this replica serves for it, which is what is committed:
// a fresh rendering can differ (a secret changed since it was deployed) or fail (a secret
// was deleted) while the live routes stay. The candidate being checked is worked out with
// live false, from its rendered (and, for a derived kind, hydrated) spec alone.
type ArtifactRouteKeysFunc func(cfg *models.StoredConfig, live bool) (map[string]bool, error)

// ErrRoutesNotServed is what an ArtifactRouteKeysFunc asked for live keys returns, wrapped,
// when the runtime store serves nothing for the artifact and a fresh rendering fails too:
// the artifact publishes no routes on this gateway, so it cannot collide with anything.
var ErrRoutesNotServed = errors.New("the artifact serves no routes and cannot be rendered")

// artifactRouteKeys is set from main.go, where the transformers and the runtime store are
// built. Until it is set, only SoapApi and RestApi keys can be worked out
// (soapAPIRouteKeys, restAPIRouteKeys), from rendered configurations.
var artifactRouteKeys ArtifactRouteKeysFunc

// SetArtifactRouteKeys wires the function that works out any artifact's route keys into the
// route checks. Call once from main.go after the transformer registry and runtime store exist.
func SetArtifactRouteKeys(fn ArtifactRouteKeysFunc) {
	artifactRouteKeys = fn
}

// checkSoapAPIRoutes refuses, in either state, a SoapApi whose sandbox resolves to its main
// vhost (Envoy compares domains case-insensitively): the transformer refuses it, so stored it
// would fail startup, and case-only variants would make Envoy reject the route configuration.
// A deployed SoapApi is also refused when another deployed artifact of any kind publishes one
// of its routes.
func checkSoapAPIRoutes(rc RouteCheck, cfg any) error {
	if soapConfig, ok := cfg.(api.SoapAPI); ok {
		main, sandbox, hasSandbox := config.SoapAPIVhosts(soapConfig.Spec, rc.VHosts)
		if hasSandbox && strings.EqualFold(strings.TrimSpace(sandbox), strings.TrimSpace(main)) {
			return &ValidationErrorListError{Errors: []config.ValidationError{{
				Field:   "spec.vhosts.sandbox",
				Message: fmt.Sprintf("the sandbox upstream resolves to the same vhost %q as the main upstream; configure a distinct sandbox vhost", main),
			}}}
		}
	}
	if !rc.Deployed {
		return nil
	}
	own, err := rc.candidateKeys(cfg)
	if err != nil {
		return err
	}
	others, err := rc.DB.GetAllConfigs()
	if err != nil {
		return fmt.Errorf("failed to check SOAP API routes for conflicts: %w", err)
	}
	return rc.refuseShared(own, others)
}

// checkRoutesAgainstSoapAPIs refuses a deployed artifact of another kind that would publish a
// route a deployed SoapApi already publishes.
func checkRoutesAgainstSoapAPIs(rc RouteCheck, cfg any) error {
	if !rc.Deployed {
		return nil
	}
	soapAPIs, err := rc.DB.GetAllConfigsByKind(models.KindSoapApi)
	if err != nil {
		return fmt.Errorf("failed to check routes against SOAP APIs: %w", err)
	}
	// Without a deployed SoapApi there is nothing to collide with, so the candidate's routes
	// are not worked out at all: a gateway that serves no SOAP APIs deploys the other kinds
	// exactly as before.
	deployed := false
	for _, other := range soapAPIs {
		if rc.isOtherDeployed(other) {
			deployed = true
			break
		}
	}
	if !deployed {
		return nil
	}
	own, err := rc.candidateKeys(cfg)
	if err != nil {
		return err
	}
	return rc.refuseShared(own, soapAPIs)
}

// refuseShared reports a conflict when a deployed artifact among others, other than the one
// being checked, publishes one of the keys in own. An artifact that serves no routes and
// cannot be rendered (ErrRoutesNotServed) is skipped with a warning: nothing it publishes can
// collide. Its own later redeploy is checked by its kind's route check. Any other failure to
// work out an artifact's routes refuses the check: what it serves cannot be ruled out.
func (rc RouteCheck) refuseShared(own map[string]bool, others []*models.StoredConfig) error {
	if len(own) == 0 {
		return nil
	}
	ownNorm := normalizeRouteKeys(own)
	for _, other := range others {
		if !rc.isOtherDeployed(other) {
			continue
		}
		keys, err := rc.routeKeysOf(other)
		if errors.Is(err, ErrRoutesNotServed) {
			if rc.Logger != nil {
				rc.Logger.Warn("Skipping a deployed artifact in the route check: it serves no routes and cannot be rendered",
					slog.String("kind", other.Kind), slog.String("handle", other.Handle), slog.Any("error", err))
			}
			continue
		}
		if err != nil {
			if rc.Logger != nil {
				rc.Logger.Warn("Cannot work out the routes of a deployed artifact; refusing the route check",
					slog.String("kind", other.Kind), slog.String("handle", other.Handle), slog.Any("error", err))
			}
			return fmt.Errorf("%w: the routes of %s '%s' cannot be determined, so route ownership cannot be checked",
				errRouteConflict, other.Kind, other.Handle)
		}
		for key := range normalizeRouteKeys(keys) {
			if ownNorm[key] {
				return routeConflict(other, key)
			}
		}
	}
	return nil
}

// isOtherDeployed reports whether a stored artifact is deployed and is not the one being
// checked.
func (rc RouteCheck) isOtherDeployed(other *models.StoredConfig) bool {
	return other != nil && other.UUID != rc.APIID && other.DesiredState == models.StateDeployed
}

// candidateKeys returns the route keys the configuration being checked will publish. A
// SoapApi or RestApi arrives rendered; another kind arrives as its stored configuration,
// whose keys its own transformer works out.
func (rc RouteCheck) candidateKeys(cfg any) (map[string]bool, error) {
	switch c := cfg.(type) {
	case api.SoapAPI:
		return soapAPIRouteKeys(c.Spec, rc.VHosts), nil
	case api.RestAPI:
		return restAPIRouteKeys(c.Spec, rc.VHosts), nil
	case *models.StoredConfig:
		if artifactRouteKeys != nil {
			return artifactRouteKeys(c, false)
		}
		return rc.staticKeys(c.Configuration), nil
	}
	return nil, nil
}

// routeKeysOf returns the route keys a stored artifact publishes: its live routes and a fresh
// rendering. It fails only when neither can be worked out.
func (rc RouteCheck) routeKeysOf(other *models.StoredConfig) (map[string]bool, error) {
	if artifactRouteKeys != nil {
		return artifactRouteKeys(other, true)
	}
	rendered, err := rc.rendered(other)
	if err != nil {
		return nil, err
	}
	return rc.staticKeys(rendered), nil
}

// rendered is a stored artifact's configuration with its templates resolved, which is what
// its routes are built from; the stored form keeps {{ env ... }} and the like as written.
func (rc RouteCheck) rendered(other *models.StoredConfig) (any, error) {
	if rc.Render == nil {
		return other.Configuration, nil
	}
	return rc.Render(other)
}

// staticKeys works out the keys of a rendered SoapApi or RestApi without a transformer.
func (rc RouteCheck) staticKeys(cfg any) map[string]bool {
	switch c := cfg.(type) {
	case api.SoapAPI:
		return soapAPIRouteKeys(c.Spec, rc.VHosts)
	case api.RestAPI:
		return restAPIRouteKeys(c.Spec, rc.VHosts)
	}
	return nil
}

// normalizeRouteKeys lower-cases the vhost segment of each key (METHOD|PATH|VHOST[|...]):
// Envoy matches domains case-insensitively, so keys that differ only in the vhost's case name
// the same routes. Paths stay case-sensitive, as Envoy matches them.
func normalizeRouteKeys(keys map[string]bool) map[string]bool {
	out := make(map[string]bool, len(keys))
	for key := range keys {
		parts := strings.SplitN(key, "|", 4)
		if len(parts) >= 3 {
			parts[2] = strings.ToLower(parts[2])
			key = strings.Join(parts, "|")
		}
		out[key] = true
	}
	return out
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
