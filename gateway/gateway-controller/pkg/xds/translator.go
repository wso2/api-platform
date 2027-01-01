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

package xds

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wso2/api-platform/common/collector"
	commonconstants "github.com/wso2/api-platform/common/constants"

	accesslog "github.com/envoyproxy/go-control-plane/envoy/config/accesslog/v3"
	cluster "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	mutationrules "github.com/envoyproxy/go-control-plane/envoy/config/common/mutation_rules/v3"
	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpoint "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listener "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	rbacconfigv3 "github.com/envoyproxy/go-control-plane/envoy/config/rbac/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	tracev3 "github.com/envoyproxy/go-control-plane/envoy/config/trace/v3"
	fileaccesslog "github.com/envoyproxy/go-control-plane/envoy/extensions/access_loggers/file/v3"
	grpc_accesslogv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/access_loggers/grpc/v3"
	extproc "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_proc/v3"
	luav3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/lua/v3"
	rbacv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/rbac/v3"
	router "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	tlsinspectorv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/listener/tls_inspector/v3"
	hcm "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	otelresourcedetectorsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/tracers/opentelemetry/resource_detectors/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	matcher "github.com/envoyproxy/go-control-plane/envoy/type/matcher/v3"
	metadatav3 "github.com/envoyproxy/go-control-plane/envoy/type/metadata/v3"
	tracingv3 "github.com/envoyproxy/go-control-plane/envoy/type/tracing/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	"github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"github.com/envoyproxy/go-control-plane/pkg/wellknown"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/certstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/health"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"google.golang.org/protobuf/proto"
	anypb "google.golang.org/protobuf/types/known/anypb"
	durationpb "google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const (
	DynamicForwardProxyClusterName          = "dynamic-forward-proxy-cluster"
	ExternalProcessorGRPCServiceClusterName = "ext-processor-grpc-service"
	OTELCollectorClusterName                = "otel_collector"
	WebSubHubInternalClusterName            = "WEBSUBHUB_INTERNAL_CLUSTER"

	// Upstream endpoint metadata carrying the backend hostname for tracing peer identity.
	envoyLBMetadataNamespace   = "envoy.lb"
	envoyLBHostnameMetadataKey = "hostname"

	// Route filter metadata carrying the route's path template for tracing (http.route)
	// and other route-scoped consumers.
	envoyRouteMetadataNamespace = "wso2.route"
	envoyRouteHTTPRouteKey      = "http.route"
)

func checkedUInt32FromPositiveInt(fieldName string, value int) (uint32, error) {
	if value <= 0 {
		return 0, fmt.Errorf("%s must be positive, got %d", fieldName, value)
	}
	if value > math.MaxUint32 {
		return 0, fmt.Errorf("%s exceeds uint32 range: %d", fieldName, value)
	}
	return uint32(value), nil
}

// Translator converts API configurations to Envoy xDS resources
type Translator struct {
	logger            *slog.Logger
	routerConfig      *config.RouterConfig
	certStore         *certstore.CertStore
	config            *config.Config
	transformers      map[string]models.ConfigTransformer // kind → transformer (optional)
	eventGatewayHooks EventGatewayXDSHooks                // optional, set by an event-gateway-controller binary

	// tlsSecretRefs is the per-cluster mTLS wiring seen by the current
	// TranslateConfigs call, so SDS builds exactly the secrets its clusters
	// reference.
	tlsSecretRefs []UpstreamTLSSecretRef

	// lastClientCertRequest is the HTTPS listener's certificate request of
	// the previous translation, so a change of mode is logged once.
	lastClientCertRequest clientCertRequest

	// defaultClientCert is the certificate the current TranslateConfigs call
	// presents to HTTPS backends whose upstream definition names no tls
	// identity.
	defaultClientCert defaultClientCertificate
	// loggedDefaultClientCertificate identifies the last logged choice of
	// defaultClientCert, so a change is logged once.
	loggedDefaultClientCertificate string

	// gatewayJWKSRoute adds the gateway JWKS route to every virtual host. Set
	// only when the policy-xDS side carries its chain (see
	// transform.GatewayJWKSRuntimeConfig), so Envoy never routes to a chain the
	// policy engine does not have.
	gatewayJWKSRoute bool

	// backendSource lists the gateway-wide Backends; each becomes one cluster,
	// backend_<name>, in every snapshot. Nil when the binary serves none.
	backendSource BackendClusterSource

	// dynamicHostBackends is set when the current TranslateConfigs call built the cluster of a
	// templated Backend, so the listeners get the dynamic forward proxy filter and the route
	// configuration points it at the host header. Without one, both stay as they were.
	dynamicHostBackends bool
}

// BackendCluster is one gateway-wide Backend, already converted to the upstream-cluster model
// an upstreamDefinitions entry is converted to.
type BackendCluster struct {
	// Name is the Backend's metadata.name.
	Name string
	// ClusterName is the Envoy cluster name of this revision, backend_<name>_<revision>.
	ClusterName string
	// Upstream is the cluster's targets, TLS and connect timeout.
	Upstream *models.UpstreamCluster
}

// BackendClusterSource lists the gateway-wide Backends to emit as clusters. Implementations
// skip (and log) a Backend that cannot be converted, so one bad Backend never blocks the
// snapshot.
type BackendClusterSource interface {
	BackendClusters() []BackendCluster
}

// BackendClusterObserver is implemented by a BackendClusterSource that needs to know which
// Backend clusters a translation built, by cluster name. A cluster that was skipped is left out,
// so nothing treats it as being in the snapshot.
type BackendClusterObserver interface {
	BackendClustersBuilt(clusterNames []string)
}

// SetBackendSource sets where the translator reads the gateway-wide Backends from. Set once at
// startup, before the first snapshot.
func (t *Translator) SetBackendSource(source BackendClusterSource) {
	t.backendSource = source
}

// SetGatewayJWKSRoute enables the gateway JWKS route on every virtual host. Set
// once at startup, before the first snapshot, and only together with the
// policy-xDS runtime config that carries the route's chain.
func (t *Translator) SetGatewayJWKSRoute(enabled bool) {
	t.gatewayJWKSRoute = enabled
}

// GetUpstreamTLSSecretRefs returns the per-cluster mTLS wiring collected by
// the most recent TranslateConfigs call.
func (t *Translator) GetUpstreamTLSSecretRefs() []UpstreamTLSSecretRef {
	return t.tlsSecretRefs
}

// collectUpstreamTLSSecretRefs records one UpstreamTLSSecretRef per cluster
// in rdc whose tls block sets identity or trustedCAs.
func (t *Translator) collectUpstreamTLSSecretRefs(rdc *models.RuntimeDeployConfig) {
	for _, uc := range rdc.UpstreamClusters {
		if uc.TLS == nil || !uc.TLS.HasTLSBlock {
			continue
		}
		if uc.TLS.IdentityName == "" && len(uc.TLS.TrustedCANames) == 0 {
			continue
		}
		t.tlsSecretRefs = append(t.tlsSecretRefs, UpstreamTLSSecretRef{
			IdentityName:   uc.TLS.IdentityName,
			APIHandle:      rdc.Metadata.Handle,
			DefinitionName: uc.Name,
			TrustedCANames: uc.TLS.TrustedCANames,
		})
	}
}

// resolvedTimeout represents parsed timeout values for an upstream.
// Route and Idle come from the resilience block.
type resolvedTimeout struct {
	Connect *time.Duration
	Route   *time.Duration
	Idle    *time.Duration
}

// NewTranslator creates a new translator. It returns an error when the
// certificate store fails to load; the caller must refuse to start.
func NewTranslator(logger *slog.Logger, routerConfig *config.RouterConfig, db storage.Storage, config *config.Config) (*Translator, error) {
	// The certificate store backs every SDS secret, so it always exists;
	// custom_certs_path only adds file-based upstream trust.
	cs := certstore.NewCertStore(
		logger,
		db,
		routerConfig.Upstream.TLS.CustomCertsPath,
		routerConfig.Upstream.TLS.TrustedCertPath,
	)
	// Without the store every upstream TLS context would silently lose its
	// trust bundle and gateway identity, so a load failure is fatal.
	if _, err := cs.LoadCertificates(); err != nil {
		logger.Error("Failed to initialize certificate store",
			slog.String("custom_certs_path", routerConfig.Upstream.TLS.CustomCertsPath),
			slog.Any("error", err))
		return nil, fmt.Errorf("failed to initialize certificate store: %w", err)
	}

	return &Translator{
		logger:       logger,
		routerConfig: routerConfig,
		certStore:    cs,
		config:       config,
	}, nil
}

// convertServerHeaderTransformation converts string configuration values to Envoy enum values
func convertServerHeaderTransformation(transformation string) hcm.HttpConnectionManager_ServerHeaderTransformation {
	switch transformation {
	case commonconstants.APPEND_IF_ABSENT:
		return hcm.HttpConnectionManager_APPEND_IF_ABSENT
	case commonconstants.OVERWRITE:
		return hcm.HttpConnectionManager_OVERWRITE
	case commonconstants.PASS_THROUGH:
		return hcm.HttpConnectionManager_PASS_THROUGH
	default:
		// Default to OVERWRITE if unknown value
		return hcm.HttpConnectionManager_OVERWRITE
	}
}

// GenerateRouteName creates a unique route name in the format: HttpMethod|RoutePath|Vhost
// This format is used by both Envoy routes and the policy engine for route matching
// It builds the full path by combining context, version, and path using ConstructFullPath
func GenerateRouteName(method, context, apiVersion, path, vhost string) string {
	return GenerateRouteNameWithDiscriminator(method, context, apiVersion, path, vhost, "")
}

// GenerateRouteNameWithDiscriminator builds a route key like GenerateRouteName but appends an
// optional discriminator segment so that routes which share method, path and vhost but differ by
// header matches (e.g. multiple Gateway-API HTTPRoute rules on the same path) do not collide in the
// RuntimeDeployConfig route map. When discriminator is empty the result is byte-identical to
// GenerateRouteName, so routes without header matches keep their historical key.
//
// The vhost stays at index 2 when splitting on "|"; the discriminator is the (optional) 4th segment.
func GenerateRouteNameWithDiscriminator(method, context, apiVersion, path, vhost, discriminator string) string {
	fullPath := ConstructFullPath(context, apiVersion, path)
	if discriminator == "" {
		return fmt.Sprintf("%s|%s|%s", method, fullPath, vhost)
	}
	return fmt.Sprintf("%s|%s|%s|%s", method, fullPath, vhost, discriminator)
}

// HeaderMatchDiscriminator returns a short, stable discriminator for a set of route header matchers,
// or "" when there are no header matchers. It is used to keep route keys unique across routes that
// share method/path/vhost but match on different headers. The output is deterministic across
// reconciles: header names are lowercased (mirroring Envoy's case-insensitive header matching) and
// the matchers are canonically sorted by (name, type, value) before hashing, so input order does not
// affect the result.
func HeaderMatchDiscriminator(headers []models.RouteHeaderMatch) string {
	if len(headers) == 0 {
		return ""
	}
	canonical := make([]string, 0, len(headers))
	for _, h := range headers {
		// type defaults to Exact to align with how routes are rendered when unset.
		t := h.Type
		if t == "" {
			t = "Exact"
		}
		canonical = append(canonical, strings.ToLower(strings.TrimSpace(h.Name))+"\x1f"+t+"\x1f"+h.Value)
	}
	sort.Strings(canonical)
	sum := sha256.Sum256([]byte(strings.Join(canonical, "\x1e")))
	return hex.EncodeToString(sum[:8])
}

// ConstructFullPath builds the full path by replacing $version placeholder in context and appending path
// If context contains $version, it will be replaced with the actual apiVersion value
// Example 1: context=/weather/$version, version=v1.0, path=/us/seattle -> /weather/v1.0/us/seattle
// Example 2: context=/weather, version=v1.0, path=/us/seattle -> /weather/us/seattle
func ConstructFullPath(context, apiVersion, path string) string {
	contextWithVersion := strings.ReplaceAll(context, "$version", apiVersion)
	// Allow root context "/"
	if contextWithVersion == "/" {
		contextWithVersion = ""
	}
	return contextWithVersion + path
}

// GetCertStore returns the certificate store instance
func (t *Translator) GetCertStore() *certstore.CertStore {
	return t.certStore
}

// appendMCPResourcePathToBackend reports whether the legacy behaviour of appending the
// "/mcp" resource path to the MCP backend upstream is enabled via configuration. When
// enabled, MCP "/mcp" routes fall through to the standard rewrite (which preserves the
// operation path on the upstream), matching the previous gateway version's behaviour.
func (t *Translator) appendMCPResourcePathToBackend() bool {
	return t.config != nil && t.config.MCP.AppendResourcePathToBackend
}

// SetTransformers sets the kind-to-transformer map used by TranslateConfigs.
// When a transformer is available for a config's kind, the translator will
// produce a RuntimeDeployConfig first, then convert it to Envoy resources.
func (t *Translator) SetTransformers(transformers map[string]models.ConfigTransformer) {
	t.transformers = transformers
}

// translateRuntimeConfig converts a RuntimeDeployConfig to Envoy routes and clusters.
// Route metadata is delivered to the policy engine via the RouteConfig xDS resource type;
// the route name is read directly from the route's name field via xds.route_name.
func (t *Translator) translateRuntimeConfig(rdc *models.RuntimeDeployConfig) ([]*route.Route, []*cluster.Cluster, error) {
	var routes []*route.Route
	var clusters []*cluster.Cluster

	// Build clusters from UpstreamClusters
	for clusterName, uc := range rdc.UpstreamClusters {
		if len(uc.Endpoints) == 0 {
			if uc.FailClosed {
				clusters = append(clusters, t.createFailClosedCluster(clusterName))
			}
			continue
		}
		// "" means the definition uses the gateway-wide trust bundle.
		var validationSecretName string
		if uc.TLS != nil && uc.TLS.HasTLSBlock && len(uc.TLS.TrustedCANames) > 0 {
			validationSecretName = UpstreamCAValidationContextSecretName(rdc.Metadata.Handle, uc.Name)
		}
		c, err := t.buildUpstreamCluster(clusterName, uc, validationSecretName)
		if err != nil {
			return nil, nil, fmt.Errorf("upstream cluster %q: %w", clusterName, err)
		}
		clusters = append(clusters, c)
	}

	// Build routes from Routes map. Iterate in a deterministic order — ascending
	// Route.Order (the source operation/rule index), then route key — so the stable
	// route sorter later resolves equal-precedence ties by Gateway-API rule order
	// instead of relying on non-deterministic map iteration.
	routeKeys := make([]string, 0, len(rdc.Routes))
	for routeKey := range rdc.Routes {
		routeKeys = append(routeKeys, routeKey)
	}
	sort.SliceStable(routeKeys, func(i, j int) bool {
		oi, oj := rdc.Routes[routeKeys[i]].Order, rdc.Routes[routeKeys[j]].Order
		if oi != oj {
			return oi < oj
		}
		return routeKeys[i] < routeKeys[j]
	})
	for _, routeKey := range routeKeys {
		r := t.createRouteFromRDC(routeKey, rdc.Routes[routeKey], rdc)
		routes = append(routes, r)
	}

	return routes, clusters, nil
}

// buildUpstreamCluster turns one upstream-cluster model — an upstreamDefinitions entry or a
// gateway-wide Backend — into an Envoy cluster: a plain cluster for one target, a weighted
// cluster for several. validationSecretName is the SDS secret for a non-empty
// tls.TrustedCANames, or "" when the gateway-wide trust bundle applies.
func (t *Translator) buildUpstreamCluster(clusterName string, uc *models.UpstreamCluster, validationSecretName string) (*cluster.Cluster, error) {
	if uc != nil && uc.HostTemplate != "" {
		return t.createDynamicHostCluster(clusterName, uc, validationSecretName)
	}
	if uc == nil || len(uc.Endpoints) == 0 {
		return nil, fmt.Errorf("upstream cluster %q has no targets", clusterName)
	}
	// Per-upstream connect timeout resolved from timeout.connect; nil falls back to the router
	// default inside createCluster/createWeightedCluster.
	connectTimeout := uc.ConnectTimeout

	if len(uc.Endpoints) == 1 {
		ep := uc.Endpoints[0]
		parsedURL := &url.URL{
			Scheme: "http",
			Host:   net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port)),
			Path:   uc.BasePath,
		}
		if uc.TLS != nil && uc.TLS.Enabled {
			parsedURL.Scheme = "https"
		}
		c, err := t.createCluster(clusterName, parsedURL, nil, connectTimeout, uc.TLS, validationSecretName)
		if err != nil {
			return nil, err
		}
		setClusterEndpointHostname(c, ep.Hostname)
		return c, nil
	}
	return t.createWeightedCluster(clusterName, uc.Endpoints, uc.TLS, connectTimeout, validationSecretName)
}

// addBackendClusters emits one cluster per gateway-wide Backend, whether or not any API can
// reach it yet, and records the SDS secrets their tls blocks reference. A Backend whose cluster
// cannot be built is skipped and logged; the rest of the snapshot is unaffected. A source that
// observes the result is told which Backends' clusters were built.
func (t *Translator) addBackendClusters(log *slog.Logger, clusterMap map[string]*cluster.Cluster) {
	if t.backendSource == nil {
		return
	}
	built := []string{}
	if observer, ok := t.backendSource.(BackendClusterObserver); ok {
		defer func() { observer.BackendClustersBuilt(built) }()
	}
	for _, ec := range t.backendSource.BackendClusters() {
		if ec.Upstream == nil {
			log.Error("Skipping a global backend without an upstream; requests routed to it get 503",
				slog.String("backend", ec.Name))
			continue
		}
		var validationSecretName string
		tls := ec.Upstream.TLS
		if tls != nil && tls.HasTLSBlock && len(tls.TrustedCANames) > 0 {
			validationSecretName = BackendCAValidationContextSecretName(ec.ClusterName)
		}
		c, err := t.buildUpstreamCluster(ec.ClusterName, ec.Upstream, validationSecretName)
		if err != nil {
			log.Error("Failed to build the cluster of a global backend; requests routed to it get 503 until it is fixed",
				slog.String("backend", ec.Name), slog.Any("error", err))
			continue
		}
		clusterMap[c.Name] = c
		built = append(built, ec.ClusterName)
		if ec.Upstream.HostTemplate != "" {
			t.dynamicHostBackends = true
		}
		if tls != nil && tls.HasTLSBlock && (tls.IdentityName != "" || len(tls.TrustedCANames) > 0) {
			t.tlsSecretRefs = append(t.tlsSecretRefs, UpstreamTLSSecretRef{
				IdentityName:             tls.IdentityName,
				TrustedCANames:           tls.TrustedCANames,
				ValidationContextSecret:  validationSecretName,
				ValidationContextSubject: "backend " + ec.Name,
			})
		}
	}
}

// routeTimeoutOrDefault returns the per-route timeout when configured (including an
// explicit zero, which disables the timeout in Envoy), otherwise the global default
// expressed in milliseconds.
func (t *Translator) routeTimeoutOrDefault(v *time.Duration, defaultMs uint32) *durationpb.Duration {
	if v != nil {
		return durationpb.New(*v)
	}
	return durationpb.New(time.Duration(defaultMs) * time.Millisecond)
}

// createRouteFromRDC creates an Envoy route from a RuntimeDeployConfig Route.
func (t *Translator) createRouteFromRDC(routeKey string, rdcRoute *models.Route, rdc *models.RuntimeDeployConfig) *route.Route {
	fullPath := rdcRoute.Path
	method := rdcRoute.Method
	operationPath := rdcRoute.OperationPath

	// Path-type flags needed below for the regex rewrite. The route's path matcher itself
	// is built by setMatchPathSpecifier (which handles wildcard/params/root/exact/default).
	isWildcardPath := strings.HasSuffix(operationPath, "/*")
	isRootPath := operationPath == "/"

	// For MCP proxies the "/mcp" path is only the gateway-facing endpoint marker; it must
	// NOT be appended to the backend. The upstream is expected to be the full MCP endpoint
	// URL, so the request is forwarded to exactly the configured upstream path. See below.
	// When mcp.append_resource_path_to_backend is enabled, this special-casing is skipped so
	// the route falls back to the legacy behaviour of appending "/mcp" to the upstream.
	isMCPResourceRoute := rdc.Metadata.Kind == string(models.KindMcp) &&
		operationPath == constants.MCP_RESOURCE_PATH &&
		!t.appendMCPResourcePathToBackend()

	// A GraphQLApi's single route likewise maps its whole gateway-facing path to exactly
	// the configured upstream URL path — there is no operation suffix to carry over. It
	// must share the MCP branch below rather than the default "(.*)" capture one: with a
	// root upstream (e.g. "https://countries.trevorblades.com/") that branch substitutes
	// "" + "" and Envoy forwards an empty path, which the backend rejects.
	isGraphQLRoute := rdc.Metadata.Kind == string(models.KindGraphQLApi)

	// Build route action with timeouts. Per-route resilience values (from the API/operation
	// resilience block) take precedence; otherwise fall back to the global route defaults.
	var routeResilienceTimeout, routeResilienceIdle *time.Duration
	if rdcRoute.Timeout != nil {
		routeResilienceTimeout = rdcRoute.Timeout.Timeout
		routeResilienceIdle = rdcRoute.Timeout.IdleTimeout
	}
	routeAction := &route.Route_Route{
		Route: &route.RouteAction{
			Timeout:     t.routeTimeoutOrDefault(routeResilienceTimeout, t.routerConfig.Upstream.Timeouts.RouteTimeoutMs),
			IdleTimeout: t.routeTimeoutOrDefault(routeResilienceIdle, t.routerConfig.Upstream.Timeouts.RouteIdleTimeoutMs),
		},
	}

	// Set cluster specifier
	if rdcRoute.Upstream.UseClusterHeader {
		routeAction.Route.ClusterSpecifier = &route.RouteAction_ClusterHeader{
			ClusterHeader: constants.TargetUpstreamHeader,
		}
	} else {
		routeAction.Route.ClusterSpecifier = &route.RouteAction_Cluster{
			Cluster: rdcRoute.Upstream.ClusterKey,
		}
	}

	// Set host rewrite
	if rdcRoute.AutoHostRewrite {
		routeAction.Route.HostRewriteSpecifier = &route.RouteAction_AutoHostRewrite{
			AutoHostRewrite: &wrapperspb.BoolValue{Value: true},
		}
	}

	r := &route.Route{
		Name:   routeKey,
		Match:  &route.RouteMatch{},
		Action: routeAction,
	}

	// Strip target upstream header when using cluster_header routing
	if rdcRoute.Upstream.UseClusterHeader {
		r.RequestHeadersToRemove = append(r.RequestHeadersToRemove, constants.TargetUpstreamHeader)
	}

	// RequestHeadersToRemove applies after ext_proc, so the policy engine
	// still sees both certificate headers; this decides only what the backend
	// receives. With mtls-auth the policy decides, removing a relayed header it
	// did not believe.
	if !chainAttachesMTLSAuth(rdc.PolicyChains[routeKey]) {
		t.stripClientCertificateHeaders(r)
	}

	// The budget stamp from an LLM proxy route ends at the provider route: Envoy drops it
	// after the policy engine has read it, so it never reaches the LLM provider, even if
	// the policy did not run. A proxy route keeps it for the provider route it calls.
	if chainCountsBudgetsAsProvider(rdc.PolicyChains[routeKey]) {
		r.RequestHeadersToRemove = append(r.RequestHeadersToRemove, constants.BudgetAdmittedHeader)
	}

	// Build the request matchers (shared with direct-response routes so both kinds of
	// route match identical requests).
	r.Match.Headers = buildMatchHeaders(method, rdcRoute)
	t.setMatchPathSpecifier(r.Match, fullPath, operationPath, rdcRoute)
	setRouteHTTPRoute(r, fullPath)

	// The policy engine sets the path of everything this route forwards.
	if rdcRoute.NoPathRewrite {
		return r
	}

	// Compute regex rewrite to strip context and prepend upstream path
	upstreamPath := ""
	if uc, ok := rdc.UpstreamClusters[rdcRoute.Upstream.ClusterKey]; ok {
		upstreamPath = uc.BasePath
	}
	upstreamIsRoot := upstreamPath == "/" || upstreamPath == ""
	if upstreamIsRoot {
		upstreamPath = ""
	}

	// Derive context prefix from fullPath minus operationPath (fullPath = context + operationPath).
	// For a wildcard operation path like "/foo/*", strip only the context so the matched literal
	// prefix ("/foo") is PRESERVED on the upstream — consistent with exact paths. The bare "/*"
	// catch-all (empty literal prefix) and "/" root are unaffected. See issue #2071.
	//
	// That "fullPath = context + operationPath" invariant holds for every RestAPITransformer
	// route by construction, but GraphQLApi's single fixed route builds Path from context+version
	// alone and never appends OperationPath — OperationPath there is a synthetic non-empty
	// placeholder some policies require (see GraphQLAPITransformer), unrelated to fullPath's
	// actual content. A string-based guard here (only trim when operationPath "is" a suffix) is
	// not safe either: an API context an operator names e.g. "/sandbox-graphql" genuinely ends
	// with the literal placeholder text, so the trim would fire and corrupt the rewrite anyway.
	// Route the two cases on the one thing that's unambiguous — the route's own kind — rather
	// than on any string relationship between fullPath and operationPath.
	contextWithVersion := fullPath
	if rdc.Metadata.Kind != string(models.KindGraphQLApi) {
		contextWithVersion = strings.TrimSuffix(fullPath, operationPath)
	}

	escapedContext := regexp.QuoteMeta(contextWithVersion)
	if rdcRoute.UpstreamPathOverride != "" {
		// The route's whole gateway-facing path maps to one fixed upstream path,
		// under the upstream's base path. The gateway-facing path is the operator's
		// to choose; the upstream one is fixed by the protocol the route serves (a
		// proxied Agent Card's /.well-known/agent-card.json), so nothing of the
		// matched path survives into the substitution.
		//
		// The optional trailing slash mirrors the branches below: whatever the path
		// matcher accepted the rewrite must also match, or Envoy forwards the
		// request unrewritten.
		r.GetRoute().RegexRewrite = &matcher.RegexMatchAndSubstitute{
			Pattern: &matcher.RegexMatcher{
				Regex: "^" + regexp.QuoteMeta(fullPath) + "/?$",
			},
			Substitution: upstreamPath + rdcRoute.UpstreamPathOverride,
		}
	} else if isMCPResourceRoute || isGraphQLRoute {
		// MCP "/mcp" resource: the whole gateway-facing path ("<context>/mcp") maps to
		// exactly the configured upstream URL path. We deliberately do NOT append "/mcp"
		// to the backend, because some MCP backends serve at a different path (or root)
		// and don't support a "/mcp" sub-path. When the upstream has no path, forward to
		// "/". A GraphQLApi route ("<context>") takes the same rewrite — see isGraphQLRoute.
		mcpSubstitution := upstreamPath
		if mcpSubstitution == "" {
			mcpSubstitution = "/"
		}
		r.GetRoute().RegexRewrite = &matcher.RegexMatchAndSubstitute{
			Pattern: &matcher.RegexMatcher{
				Regex: "^" + regexp.QuoteMeta(fullPath) + "/?$",
			},
			Substitution: mcpSubstitution,
		}
	} else if isRootPath {
		// Root path ("/") matches both /ctx and /ctx/. Using a non-capturing pattern
		// avoids an empty capture group when the trailing slash is absent, which would
		// produce an empty rewritten path. Always normalize to upstreamPath+"/".
		r.GetRoute().RegexRewrite = &matcher.RegexMatchAndSubstitute{
			Pattern: &matcher.RegexMatcher{
				Regex: "^" + escapedContext + "/?$",
			},
			Substitution: upstreamPath + "/",
		}
	} else if isWildcardPath && upstreamIsRoot {
		// Special case: upstream path is "/" with a wildcard operation path.
		// The trailing slash is consumed into the pattern so \\1 never captures an empty
		// string — upstream always receives at least "/".
		// /context → /, /context/ → /, /context/foo → /foo
		r.GetRoute().RegexRewrite = &matcher.RegexMatchAndSubstitute{
			Pattern: &matcher.RegexMatcher{
				Regex: "^" + escapedContext + "/?(.*)$",
			},
			Substitution: "/\\1",
		}
	} else {
		r.GetRoute().RegexRewrite = &matcher.RegexMatchAndSubstitute{
			Pattern: &matcher.RegexMatcher{
				Regex: "^" + escapedContext + "(.*)$",
			},
			Substitution: upstreamPath + "\\1",
		}
	}

	if t.routerConfig.PolicyEngine.EnableEmptyChainBypass && !rdc.RouteNeedsPolicyEngine(routeKey, rdcRoute) {
		if err := disablePolicyEngineFilters(r); err != nil {
			// Fail closed: keep the policy engine in the path rather than drop the route.
			t.logger.Warn("Failed to build per-route filter overrides; keeping the policy engine on the route",
				"route", routeKey, "error", err)
		} else if cluster, ok := rdcRoute.Upstream.PinnedCluster(); ok {
			// The engine would have set the cluster header to this default on every request;
			// with the engine skipped, name the cluster on the route instead. The header is
			// still stripped, so a client cannot steer the request through it.
			r.GetRoute().ClusterSpecifier = &route.RouteAction_Cluster{Cluster: cluster}
		}
	}

	return r
}

// disablePolicyEngineFilters turns off, for one route, the ext_proc call to the policy
// engine and the Lua filter. The Lua script only applies the path, host and method
// rewrites the engine leaves in ext_proc dynamic metadata, so without the engine it has
// nothing to do. Both overrides are built before either is set, so a route never ends up
// with Lua off and the engine still on.
func disablePolicyEngineFilters(r *route.Route) error {
	extProcOff, err := disabledFilterConfig()
	if err != nil {
		return fmt.Errorf("ext_proc per-route override: %w", err)
	}
	luaOff, err := disabledFilterConfig()
	if err != nil {
		return fmt.Errorf("lua per-route override: %w", err)
	}
	if r.TypedPerFilterConfig == nil {
		r.TypedPerFilterConfig = map[string]*anypb.Any{}
	}
	r.TypedPerFilterConfig[constants.ExtProcFilterName] = extProcOff
	r.TypedPerFilterConfig[constants.LuaFilterName] = luaOff
	return nil
}

// disabledFilterConfig returns the per-route config that turns an HTTP filter off for one
// route. Envoy then never creates the filter for that route's requests. A filter's own
// override, such as ExtProcPerRoute or LuaPerRoute with disabled set, has the same effect
// on the request but leaves Envoy to create the filter for every request first, only for
// it to step aside, and that costs CPU on every request.
func disabledFilterConfig() (*anypb.Any, error) {
	return anypb.New(&route.FilterConfig{Disabled: true})
}

// buildMatchHeaders builds the Envoy header matchers for a route: the mandatory :method matcher
// followed by any configured header matches. A header match of type RegularExpression becomes a
// SafeRegexMatch; everything else is an exact string match. This is what makes header-based route
// selection and precedence work, including across separate HTTPRoutes sharing a vhost.
func buildMatchHeaders(method string, rdcRoute *models.Route) []*route.HeaderMatcher {
	headerMatchers := []*route.HeaderMatcher{{
		Name: ":method",
		HeaderMatchSpecifier: &route.HeaderMatcher_StringMatch{
			StringMatch: &matcher.StringMatcher{
				MatchPattern: &matcher.StringMatcher_Exact{Exact: method},
			},
		},
	}}
	for _, hm := range rdcRoute.MatchHeaders {
		name := strings.ToLower(strings.TrimSpace(hm.Name))
		matchType := strings.TrimSpace(hm.Type)
		if matchType == "RegularExpression" {
			headerMatchers = append(headerMatchers, &route.HeaderMatcher{
				Name: name,
				HeaderMatchSpecifier: &route.HeaderMatcher_SafeRegexMatch{
					SafeRegexMatch: &matcher.RegexMatcher{Regex: hm.Value},
				},
			})
		} else {
			headerMatchers = append(headerMatchers, &route.HeaderMatcher{
				Name: name,
				HeaderMatchSpecifier: &route.HeaderMatcher_StringMatch{
					StringMatch: &matcher.StringMatcher{
						MatchPattern: &matcher.StringMatcher_Exact{Exact: hm.Value},
					},
				},
			})
		}
	}
	return headerMatchers
}

// setMatchPathSpecifier sets m.PathSpecifier for the given operation, covering every path type:
// wildcard prefix, parameterized ({param}) regex, root, Envoy's native exact matcher, and the
// default plain-path regex (accepting an optional trailing slash). Branch precedence matches the
// original createRouteFromRDC logic (wildcard > params > root > exact > default).
func (t *Translator) setMatchPathSpecifier(m *route.RouteMatch, fullPath, operationPath string, rdcRoute *models.Route) {
	isWildcardPath := strings.HasSuffix(operationPath, "/*")
	hasParams := strings.Contains(operationPath, "{")
	isRootPath := operationPath == "/"
	isExactPath := strings.EqualFold(rdcRoute.PathMatchType, "Exact")

	switch {
	case isWildcardPath:
		prefixPath := strings.TrimSuffix(fullPath, "/*")
		m.PathSpecifier = &route.RouteMatch_SafeRegex{
			SafeRegex: &matcher.RegexMatcher{
				Regex: "^" + regexp.QuoteMeta(prefixPath) + "(?:/.*)?$",
			},
		}
	case hasParams:
		m.PathSpecifier = &route.RouteMatch_SafeRegex{
			SafeRegex: &matcher.RegexMatcher{
				Regex: t.pathToRegex(fullPath),
			},
		}
	case isRootPath:
		trimmedPath := strings.TrimSuffix(fullPath, "/")
		m.PathSpecifier = &route.RouteMatch_SafeRegex{
			SafeRegex: &matcher.RegexMatcher{
				Regex: "^" + regexp.QuoteMeta(trimmedPath) + "/?$",
			},
		}
	case isExactPath:
		// Use Envoy's native exact path matcher (not safe_regex) so that
		// SortRoutesByPriority ranks Exact above Regex/Prefix. Rendering exact
		// paths as safe_regex made every route look like a Regex to the sorter,
		// which then fell back to regex-string length and let a longer prefix
		// regex (e.g. ^/match(?:/.*)?$) outrank a shorter exact (^/match/exact$).
		m.PathSpecifier = &route.RouteMatch_Path{
			Path: fullPath,
		}
	default:
		// Accept both /path and /path/ but preserve the trailing slash in the rewrite.
		m.PathSpecifier = &route.RouteMatch_SafeRegex{
			SafeRegex: &matcher.RegexMatcher{
				Regex: "^" + regexp.QuoteMeta(fullPath) + "/?$",
			},
		}
	}
}

// createWeightedCluster creates a weighted (multi-endpoint) Envoy cluster. validationSecretName
// is the SDS secret for a non-empty tls.TrustedCANames, or "" when there is none.
func (t *Translator) createWeightedCluster(
	name string,
	endpoints []models.Endpoint,
	tls *models.UpstreamTLS,
	connectTimeout *time.Duration,
	validationSecretName string,
) (*cluster.Cluster, error) {
	tlsEnabled := tls != nil && tls.Enabled

	lbEndpoints := make([]*endpoint.LbEndpoint, 0, len(endpoints))
	var transportSocketMatches []*cluster.Cluster_TransportSocketMatch
	for i, ep := range endpoints {
		lb := &endpoint.LbEndpoint{
			HostIdentifier: &endpoint.LbEndpoint_Endpoint{
				Endpoint: &endpoint.Endpoint{
					Address: &core.Address{
						Address: &core.Address_SocketAddress{
							SocketAddress: &core.SocketAddress{
								Protocol:      core.SocketAddress_TCP,
								Address:       ep.Host,
								PortSpecifier: &core.SocketAddress_PortValue{PortValue: uint32(ep.Port)},
							},
						},
					},
				},
			},
		}
		if ep.Weight != nil && *ep.Weight > 0 {
			lb.LoadBalancingWeight = &wrapperspb.UInt32Value{Value: uint32(*ep.Weight)}
		}
		if ep.Hostname != "" {
			lb.GetEndpoint().Hostname = ep.Hostname
		} else {
			lb.GetEndpoint().Hostname = endpointAuthority(ep.Host, uint32(ep.Port), tlsEnabled)
		}

		// Each endpoint in a weighted upstream can have a different hostname (round-robin/
		// failover across distinct backends), so peer.service metadata is stamped per-endpoint
		// here too, mirroring processEndpoint (the single-endpoint path). Without this, any
		// upstream with more than one endpoint would have no peer.service tracing tag at all.
		setEndpointPeerHostname(lb, ep.Host)

		// When the upstream definition is HTTPS, dial each endpoint over TLS. Endpoints in a
		// weighted definition can have different hostnames, so each gets its own transport
		// socket match carrying an UpstreamTlsContext with that endpoint's SNI, and the
		// LbEndpoint is tagged with the matching lb_id. This mirrors processEndpoint (the
		// single-endpoint path), generalized to multiple endpoints; certs are nil here, same
		// as the single-endpoint RDC path, so TLS relies on SDS or the system trust store.
		if tlsEnabled {
			matchID := strconv.Itoa(i)
			tlsContext, err := t.createUpstreamTLSContext(nil, ep.Host, tls, validationSecretName)
			if err != nil {
				return nil, fmt.Errorf("cluster %q endpoint %q: %w", name, ep.Host, err)
			}
			marshalledTLSContext, err := anypb.New(tlsContext)
			if err != nil {
				t.logger.Error("internal error while marshalling the weighted upstream TLS context",
					slog.String("cluster", name), slog.Any("error", err))
			} else {
				transportSocketMatches = append(transportSocketMatches, &cluster.Cluster_TransportSocketMatch{
					Name: constants.TransportSocketPrefix + matchID,
					Match: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							constants.LoadBalancerIDKey: structpb.NewStringValue(matchID),
						},
					},
					TransportSocket: &core.TransportSocket{
						Name: constants.EnvoyTLSTransportSocket,
						ConfigType: &core.TransportSocket_TypedConfig{
							TypedConfig: marshalledTLSContext,
						},
					},
				})
				setEndpointTransportSocketMatchID(lb, matchID)
			}
		}

		lbEndpoints = append(lbEndpoints, lb)
	}

	var effectiveConnectTimeout time.Duration
	if connectTimeout != nil {
		effectiveConnectTimeout = *connectTimeout
	} else {
		effectiveConnectTimeout = time.Duration(t.routerConfig.Upstream.Timeouts.ConnectTimeoutMs) * time.Millisecond
		if effectiveConnectTimeout == 0 {
			effectiveConnectTimeout = 5 * time.Second
		}
	}

	c := &cluster.Cluster{
		Name:                 name,
		ConnectTimeout:       durationpb.New(effectiveConnectTimeout),
		ClusterDiscoveryType: &cluster.Cluster_Type{Type: cluster.Cluster_STRICT_DNS},
		DnsLookupFamily:      cluster.Cluster_V4_PREFERRED,
		LbPolicy:             cluster.Cluster_ROUND_ROBIN,
		LoadAssignment: &endpoint.ClusterLoadAssignment{
			ClusterName: name,
			Endpoints: []*endpoint.LocalityLbEndpoints{{
				LbEndpoints: lbEndpoints,
			}},
		},
	}
	if len(transportSocketMatches) > 0 {
		c.TransportSocketMatches = transportSocketMatches
	}
	return c, nil
}

// buildGatewayJWKSRoute builds the gateway JWKS route
// (constants.GatewayJWKSPath). Unlike the health routes it keeps ext_proc: the
// JWKS system policy answers it, so the system observability policies see the
// request and the response can honour a conditional GET. It matches every
// method so the policy can answer 405 rather than the request falling through
// to the catch-all 404. Its name is the policy-xDS route key, which is how the
// policy engine finds its chain.
func buildGatewayJWKSRoute() *route.Route {
	return &route.Route{
		Name: constants.GatewayJWKSRouteKey,
		Match: &route.RouteMatch{
			PathSpecifier: &route.RouteMatch_Path{Path: constants.GatewayJWKSPath},
		},
		Action: &route.Route_Route{
			Route: &route.RouteAction{
				ClusterSpecifier: &route.RouteAction_Cluster{Cluster: constants.GatewayInternalSinkClusterName},
			},
		},
	}
}

// buildGatewayInternalSinkCluster is the target of gateway routes a policy
// always answers itself. It has no endpoints, so a request the policy engine
// fails to answer gets Envoy's 503 instead of being forwarded anywhere.
func buildGatewayInternalSinkCluster() *cluster.Cluster {
	return &cluster.Cluster{
		Name:                 constants.GatewayInternalSinkClusterName,
		ClusterDiscoveryType: &cluster.Cluster_Type{Type: cluster.Cluster_STATIC},
		ConnectTimeout:       durationpb.New(time.Second),
		LoadAssignment: &endpoint.ClusterLoadAssignment{
			ClusterName: constants.GatewayInternalSinkClusterName,
		},
	}
}

// endpointAuthority is the host name auto host rewrite writes into the Host header
// of a request to an upstream endpoint: host:port when the port is not the scheme's
// default, or "" when it is, which leaves Envoy's own default, the bare address, in
// place. That default drops a non-default port, so the upstream would get a Host no
// direct client sends it (RFC 9110 §7.2), and a request signed for the upstream URL
// (aws-authentication's SigV4) would fail verification there.
func endpointAuthority(host string, port uint32, tlsEnabled bool) string {
	defaultPort := constants.HTTPDefaultPort
	if tlsEnabled {
		defaultPort = constants.HTTPSDefaultPort
	}
	if host == "" || port == defaultPort {
		return ""
	}
	return net.JoinHostPort(host, strconv.FormatUint(uint64(port), 10))
}

// setClusterEndpointHostname sets the host name of a single-endpoint cluster's
// endpoint, which auto host rewrite then writes into the Host header, in place of
// the endpointAuthority processEndpoint gave it. A no-op for an empty name, which
// is every endpoint but a model endpoint's loopback to a provider route served on
// a vhost of its own.
func setClusterEndpointHostname(c *cluster.Cluster, hostname string) {
	if hostname == "" || c == nil || c.LoadAssignment == nil {
		return
	}
	for _, locality := range c.LoadAssignment.Endpoints {
		for _, lb := range locality.LbEndpoints {
			if ep := lb.GetEndpoint(); ep != nil {
				ep.Hostname = hostname
			}
		}
	}
}

// TranslateConfigs translates all API configurations to Envoy resources
// The correlationID parameter is optional and used for request tracing in logs
// buildGatewayHealthRoutes builds the gateway's own readiness/liveness routes
// (constants.GatewayReadyPath, constants.GatewayHealthyPath). They are exact-path
// matches under a reserved namespace (constants.GatewayHealthPathPrefix) that
// API/LLMProvider/LLMProxy path validation must reject.
//
// Health requests go through the policy-engine ext_proc filter, the same path API
// traffic takes, and the policy engine answers them with its health result. A policy
// engine that is down or not answering therefore fails the probe, since the filter
// fails closed. The static, sterile direct response is reached only when a policy
// engine that predates this handling passes a health request through.
//
// Unless allowedClients is "*", both routes carry per-route RBAC config that admits only
// the allowed clients. The RBAC filter runs before ext_proc, so a refused request gets
// Envoy's 403 without reaching the policy engine, whatever its version.
func buildGatewayHealthRoutes(allowedClients config.ClientList) ([]*route.Route, error) {
	clientsRBAC, err := buildHealthClientsRBAC(allowedClients)
	if err != nil {
		return nil, err
	}
	newHealthRoute := func(name, path, body string) *route.Route {
		r := &route.Route{
			Name: name,
			Match: &route.RouteMatch{
				PathSpecifier: &route.RouteMatch_Path{Path: path},
			},
			Action: &route.Route_DirectResponse{
				DirectResponse: &route.DirectResponseAction{
					Status: 200,
					Body: &core.DataSource{
						Specifier: &core.DataSource_InlineString{InlineString: body},
					},
				},
			},
			ResponseHeadersToAdd: []*core.HeaderValueOption{
				{
					Header: &core.HeaderValue{
						Key:   "content-type",
						Value: "application/json",
					},
				},
			},
			// Health probes fire every few seconds per pod (k8s readiness/liveness). Sampling
			// them produces pure noise in the trace backend, so force the route's effective
			// sampling to zero — overall_sampling is the final upper bound Envoy applies after
			// client-directed, forced and random sampling, so this also defeats a probe sent
			// with x-envoy-force-trace / x-client-trace-id.
			Tracing: &route.Tracing{
				OverallSampling: &typev3.FractionalPercent{
					Numerator:   0,
					Denominator: typev3.FractionalPercent_HUNDRED,
				},
			},
		}
		if clientsRBAC != nil {
			r.TypedPerFilterConfig = map[string]*anypb.Any{constants.RBACFilterName: clientsRBAC}
		}
		return r
	}

	return []*route.Route{
		newHealthRoute(constants.GatewayReadyRouteName, constants.GatewayReadyPath, `{"status":"ready"}`),
		newHealthRoute(constants.GatewayHealthyRouteName, constants.GatewayHealthyPath, `{"status":"healthy"}`),
	}, nil
}

// buildHealthClientsRBAC returns the per-route RBAC config that admits only the allowed
// clients to the gateway health routes, or nil when every client is allowed ("*").
// Clients are matched on direct_remote_ip, the peer address of the connection, which no
// forwarding header can change.
func buildHealthClientsRBAC(allowedClients config.ClientList) (*anypb.Any, error) {
	allowed, err := health.ParseAllowedClients("router.health", allowedClients)
	if err != nil {
		return nil, err
	}
	if allowed == nil {
		return nil, nil
	}
	prefixes := allowed.Prefixes()
	ids := make([]*rbacconfigv3.Principal, 0, len(prefixes))
	for _, p := range prefixes {
		ids = append(ids, &rbacconfigv3.Principal{
			Identifier: &rbacconfigv3.Principal_DirectRemoteIp{
				DirectRemoteIp: &core.CidrRange{
					AddressPrefix: p.Addr().String(),
					PrefixLen:     wrapperspb.UInt32(uint32(p.Bits())),
				},
			},
		})
	}
	perRoute := &rbacv3.RBACPerRoute{
		Rbac: &rbacv3.RBAC{
			Rules: &rbacconfigv3.RBAC{
				Action: rbacconfigv3.RBAC_ALLOW,
				Policies: map[string]*rbacconfigv3.Policy{
					constants.GatewayHealthClientsPolicyName: {
						Permissions: []*rbacconfigv3.Permission{
							{Rule: &rbacconfigv3.Permission_Any{Any: true}},
						},
						Principals: []*rbacconfigv3.Principal{
							{Identifier: &rbacconfigv3.Principal_OrIds{OrIds: &rbacconfigv3.Principal_Set{Ids: ids}}},
						},
					},
				},
			},
		},
	}
	rbacAny, err := anypb.New(perRoute)
	if err != nil {
		return nil, fmt.Errorf("failed to create health route RBAC config: %w", err)
	}
	return rbacAny, nil
}

func (t *Translator) TranslateConfigs(
	configs []*models.StoredConfig,
	correlationID string,
) (map[resource.Type][]types.Resource, error) {
	// Create a logger with correlation ID if provided
	log := t.logger
	if correlationID != "" {
		log = t.logger.With(slog.String("correlation_id", correlationID))
	}
	resources := make(map[resource.Type][]types.Resource)

	t.tlsSecretRefs = nil
	t.dynamicHostBackends = false

	defaultClientCert, err := t.resolveDefaultClientCertificate()
	if err != nil {
		return nil, err
	}
	t.defaultClientCert = defaultClientCert
	t.logDefaultClientCertificate(defaultClientCert)

	var listeners []types.Resource
	var clusters []types.Resource

	// We'll use a single listener on port 8080 with a single virtual host
	// All API routes are consolidated into one virtual host to avoid wildcard domain conflicts
	allRoutes := make([]*route.Route, 0)
	clusterMap := make(map[string]*cluster.Cluster)

	for _, cfg := range configs {
		// Skip undeployed APIs - they should not appear in xDS routes
		if cfg.DesiredState == models.StateUndeployed {
			log.Debug("Skipping undeployed API in xDS translation",
				slog.String("id", cfg.UUID),
				slog.String("displayName", cfg.DisplayName))
			continue
		}

		// Include all non-undeployed configs (both deployed and pending) in the snapshot.
		// Undeployed configs are excluded so only active/pending APIs appear in xDS,
		// while ensuring existing deployed APIs are not overridden when deploying new ones.

		// A kind that contributes to another artifact's config (a Model, which its
		// model endpoints compile) has nothing of its own to translate. Skipped here
		// rather than left to the lookup below, which would warn about a missing
		// transformer and send it down the legacy path.
		if models.IsContributingKind(cfg.Kind) {
			continue
		}

		// Create routes and clusters for this API
		var routesList []*route.Route
		var clusterList []*cluster.Cluster
		var err error

		// translated records that the RDC path produced this config's output, even
		// when that output is empty. An LlmProvider with `exposure: none`, or a
		// model endpoint with the feature switched off, legitimately compiles to
		// no routes at all — and keying the legacy fallback on an empty route list
		// would rebuild such a config from its stored form, which for an LLM kind
		// means a route at "/".
		translated := false

		// Try RuntimeDeployConfig transformer path first (produces minimal metadata routes)
		transformer, ok := t.transformers[cfg.Kind]
		if !ok && cfg.Kind != "WebSubApi" {
			// Transformers should be registered for every non-WebSub kind before the
			// first snapshot is generated. Falling back here means Envoy cluster/route
			// names will not match the policy engine's resources (503 cluster_not_found /
			// 500 policy chain not found)
			log.Warn("No transformer registered for config kind, using legacy translation path",
				slog.String("id", cfg.UUID),
				slog.String("kind", cfg.Kind))
		}
		if ok {
			rdc, transformErr := transformer.Transform(cfg)
			if transformErr != nil {
				log.Error("Failed to transform config via RuntimeDeployConfig, falling back to legacy path; tls settings and the default identity are not applied on that path",
					slog.String("id", cfg.UUID),
					slog.String("kind", cfg.Kind),
					slog.Any("error", transformErr))
				// Fall through to legacy path
			} else {
				routesList, clusterList, err = t.translateRuntimeConfig(rdc)
				if err != nil {
					log.Error("Failed to translate RuntimeDeployConfig",
						slog.String("id", cfg.UUID),
						slog.Any("error", err))
					continue
				}
				t.collectUpstreamTLSSecretRefs(rdc)
				translated = true
			}
		}

		// Legacy path: direct translation from StoredConfig (WebSubApi, or fallback)
		if !translated {
			if cfg.Kind == "WebSubApi" {
				if t.eventGatewayHooks == nil {
					err = fmt.Errorf("WebSubApi configured but event-gateway support is not compiled into this binary")
				} else {
					routesList, clusterList, err = t.eventGatewayHooks.TranslateWebSubAPI(t, cfg, configs)
				}
			} else {
				routesList, clusterList, err = t.translateAPIConfig(cfg, configs)
			}
			if err != nil {
				log.Error("Failed to translate config",
					slog.String("id", cfg.UUID),
					slog.String("displayName", cfg.DisplayName),
					slog.Any("error", err))
				continue
			}
		}

		allRoutes = append(allRoutes, routesList...)
		// Add clusters (avoiding duplicates)
		for _, c := range clusterList {
			clusterMap[c.Name] = c
		}
	}

	// Gateway-wide Backends: one cluster each, independent of any API.
	t.addBackendClusters(log, clusterMap)

	// Group routes by vhost. Pre-seed the wildcard vhost so no-api-found is
	// always present even when no APIs are deployed.
	vhostMap := map[string][]*route.Route{
		"*": {},
	}

	for _, r := range allRoutes {
		// Extract vhost from route name: "METHOD|PATH|VHOST" with an optional
		// "|DISCRIMINATOR" 4th segment for header-matched routes. The vhost is always
		// at index 2; hostnames and paths never contain "|".
		parts := strings.Split(r.Name, "|")
		if len(parts) < 3 {
			// Routes without proper naming (e.g., catch-all 404) should be added to all vhosts later
			continue // or handle error
		}
		vhost := parts[2]

		vhostMap[vhost] = append(vhostMap[vhost], r)
	}

	// Built once, after every API/LLMProvider/LLMProxy config above has
	// contributed its routes to allRoutes, and reused for every vhost below —
	// this is the single registration point for the gateway's own health routes.
	gatewayHealthRoutes, err := buildGatewayHealthRoutes(t.routerConfig.Health.AllowedClients)
	if err != nil {
		return nil, err
	}
	// The JWKS route joins the health routes ahead of every API route: it is an
	// exact match on a path no resource may register, and like them it must
	// precede any prefix route that would otherwise shadow it.
	if t.gatewayJWKSRoute {
		gatewayHealthRoutes = append(gatewayHealthRoutes, buildGatewayJWKSRoute())
		sink := buildGatewayInternalSinkCluster()
		clusterMap[sink.Name] = sink
	}

	// Create a virtual host for each vhost
	var virtualHosts []*route.VirtualHost
	for vhost, routes := range vhostMap {
		if !t.routerConfig.HTTPListener.AllowPathCaseVariants {
			routes, err = appendCaseVariantGuards(routes)
			if err != nil {
				return nil, err
			}
		}

		// Sort routes by priority (highest priority first) before adding to vhost
		routes = SortRoutesByPriority(routes)

		// Prepend the gateway health routes ahead of every API route and the
		// catch-all 404 below. vhostMap always contains at least the "*" wildcard
		// vhost (pre-seeded above), so /ready and /healthy respond even when zero
		// APIs/LLMProviders/LLMProxies are deployed. They match on an exact,
		// reserved path (constants.GatewayHealthPathPrefix) that API/LLMProvider/
		// LLMProxy path validation must reject, so ordering relative to API routes
		// is never ambiguous — but they still must precede the "/" prefix catch-all
		// appended below, or Envoy's first-match routing would shadow them.
		routes = append(append([]*route.Route{}, gatewayHealthRoutes...), routes...)

		// Append the catch-all 404 route as the last route for each vhost (lowest priority).
		notFound, err := buildNotFoundRoute("no-api-found", &route.RouteMatch{
			PathSpecifier: &route.RouteMatch_Prefix{
				Prefix: "/",
			},
		})
		if err != nil {
			return nil, err
		}
		routes = append(routes, notFound)
		virtualHost := &route.VirtualHost{
			Name:    vhost,
			Domains: t.getVHostDomains(vhost),
			Routes:  routes,
			// Strip any client-supplied x-envoy-original-path so it cannot survive to
			// the collector.ignore_path_prefixes access-log filter (buildIgnorePathsAccessLogFilter):
			// on a route that performs a path rewrite, Envoy's router unconditionally
			// re-sets this header to the true pre-rewrite path after removal, so
			// legitimate suppression (e.g. "/health") is unaffected; on a route that
			// does not rewrite, removal leaves the header absent, which the filter's
			// documented "absent -> never suppress" fallback already treats as safe —
			// closing the gap where a client could otherwise self-suppress its own
			// traffic/analytics record by sending a forged x-envoy-original-path.
			RequestHeadersToRemove: []string{envoyOriginalPathHeader},
		}
		virtualHosts = append(virtualHosts, virtualHost)
	}

	certRequest, err := t.clientCertificateRequest(configs)
	if err != nil {
		return nil, err
	}
	requestClientCert := certRequest.mode != clientCertOff

	// Variable to hold the shared route configuration (created once, used by both listeners)
	var sharedRouteConfig *route.RouteConfiguration

	// Always create the HTTP listener, even with no APIs deployed
	httpListener, routeConfig, err := t.createListener(virtualHosts, false, requestClientCert)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP listener: %w", err)
	}
	listeners = append(listeners, httpListener)
	sharedRouteConfig = routeConfig // Save route config for RDS

	// Create HTTPS listener if enabled
	if t.routerConfig.HTTPSEnabled {
		log.Info("HTTPS is enabled, creating HTTPS listener",
			slog.Int("https_port", t.routerConfig.HTTPSPort),
			slog.Bool("requires_client_cert_validation", requestClientCert))
		httpsListener, _, err := t.createListenerWithCertRequest(virtualHosts, true, certRequest)
		if err != nil {
			log.Error("Failed to create HTTPS listener", slog.Any("error", err))
			return nil, fmt.Errorf("failed to create HTTPS listener: %w", err)
		}
		log.Info("HTTPS listener created successfully",
			slog.String("listener_name", httpsListener.GetName()))
		t.logClientCertRequestChange(log, certRequest)
		listeners = append(listeners, httpsListener)
	} else {
		log.Info("HTTPS is disabled, skipping HTTPS listener creation")
	}

	// Add route configuration for RDS
	var routes []types.Resource
	if sharedRouteConfig != nil {
		routes = append(routes, sharedRouteConfig)
		log.Info("Added shared route configuration for RDS",
			slog.String("route_config_name", sharedRouteConfig.GetName()),
			slog.Int("num_virtual_hosts", len(sharedRouteConfig.GetVirtualHosts())))
	}

	// Add all clusters
	for _, c := range clusterMap {
		clusters = append(clusters, c)
	}

	// Add policy engine cluster
	policyEngineCluster := t.createPolicyEngineCluster()
	clusters = append(clusters, policyEngineCluster)

	// Add ALS cluster if the collector is active (it ships access logs over gRPC)
	log.Debug("gRPC event server config", slog.Any("config", t.config.Collector.Server))
	if t.config.IsCollectorEnabled() {
		log.Info("collector is enabled, creating ALS cluster")
		alsCluster := t.createALSCluster()
		clusters = append(clusters, alsCluster)
	}

	if t.eventGatewayHooks != nil {
		hubClusters, hubListeners, err := t.eventGatewayHooks.BuildHubResources(t, t.routerConfig.HTTPSEnabled)
		if err != nil {
			return nil, fmt.Errorf("failed to build event-gateway hub resources: %w", err)
		}
		for _, c := range hubClusters {
			clusters = append(clusters, c)
		}
		for _, l := range hubListeners {
			listeners = append(listeners, l)
		}
	}

	// Add OTEL collector cluster if tracing is enabled
	// This cluster allows Envoy to send traces to OpenTelemetry collector
	if t.config.TracingConfig.Enabled {
		otelCluster := t.createOTELCollectorCluster()
		if otelCluster != nil {
			clusters = append(clusters, otelCluster)
		}
	}

	// The default identity is named by no tls block, so its secret is
	// requested here, first, and only when a cluster presents it.
	if defaultClientCert.IdentityName != "" && SnapshotReferencesSDSSecret(clusters, nil, defaultClientCert.SecretName) {
		t.tlsSecretRefs = append([]UpstreamTLSSecretRef{{
			IdentityName: defaultClientCert.IdentityName,
			material:     defaultClientCert.material,
		}}, t.tlsSecretRefs...)
	}

	resources[resource.ListenerType] = listeners
	// Add route configuration for RDS (Route Discovery Service)
	// This allows sharing route config between HTTP and HTTPS listeners
	resources[resource.RouteType] = routes
	resources[resource.ClusterType] = clusters

	log.Info("Translated resources ready for snapshot",
		slog.Int("num_listeners", len(listeners)),
		slog.Int("num_routes", len(routes)),
		slog.Int("num_clusters", len(clusters)))
	for i, l := range listeners {
		if listenerProto, ok := l.(*listener.Listener); ok {
			log.Info("Listener details",
				slog.Int("index", i),
				slog.String("name", listenerProto.GetName()),
				slog.Uint64("port", uint64(listenerProto.GetAddress().GetSocketAddress().GetPortValue())))
		}
	}

	return resources, nil
}

// getVHostDomains returns Envoy domain patterns for a resolved vhost.
// If the vhost equals a configured default and that default has explicit domains,
// all configured domains are used; otherwise it falls back to the vhost itself.
func (t *Translator) getVHostDomains(effectiveVHost string) []string {
	// appendDomainPatterns appends domain and, for bare hostnames only, domain+":*".
	// Port-qualified entries (e.g. "api.example.com:8443") are left as-is because
	// appending ":*" to them produces an invalid Envoy domain pattern.
	appendDomainPatterns := func(out []string, domain string) []string {
		domain = strings.TrimSpace(domain)
		if domain == "" {
			return out
		}
		out = append(out, domain)
		if !strings.Contains(domain, ":") {
			out = append(out, domain+":*")
		}
		return out
	}

	expand := func(domains []string) []string {
		expanded := make([]string, 0, len(domains)*2)
		for _, domain := range domains {
			expanded = appendDomainPatterns(expanded, domain)
		}
		return expanded
	}

	return expand(t.config.Router.VHosts.Domains(effectiveVHost))
}

// translateAPIConfig translates a single API configuration. It does not
// honour tls blocks, so its clusters present no client certificate: the
// default one must never stand in for a tls.identity it cannot see.
func (t *Translator) translateAPIConfig(cfg *models.StoredConfig, allConfigs []*models.StoredConfig) ([]*route.Route, []*cluster.Cluster, error) {
	restCfg, ok := cfg.Configuration.(api.RestAPI)
	if !ok {
		return nil, nil, fmt.Errorf("configuration is not a RestAPI")
	}
	apiData := restCfg.Spec

	clusters := []*cluster.Cluster{}

	// -------- MAIN UPSTREAM --------
	mainClusterName, parsedMainURL, mainTimeout, err := t.resolveUpstreamCluster("main", &apiData.Upstream.Main, apiData.UpstreamDefinitions)
	if err != nil {
		return nil, nil, err
	}

	// Timeout for main upstream cluster
	var mainUpstreamClusterConnectTimeout *time.Duration
	if mainTimeout != nil {
		mainUpstreamClusterConnectTimeout = mainTimeout.Connect
	}

	mainCluster, err := t.createCluster(mainClusterName, parsedMainURL, nil, mainUpstreamClusterConnectTimeout, nil, "")
	if err != nil {
		return nil, nil, fmt.Errorf("main cluster %q: %w", mainClusterName, err)
	}
	clusters = append(clusters, mainCluster)

	// Create routes for each operation (default to main cluster)
	routesList := make([]*route.Route, 0)
	mainRoutesList := make([]*route.Route, 0)

	// Determine effective vhosts (fallback to global router defaults when not provided)
	effectiveMainVHost := t.config.Router.VHosts.Main.Default
	effectiveSandboxVHost := t.config.Router.VHosts.Sandbox.Default
	if apiData.Vhosts != nil {
		if strings.TrimSpace(apiData.Vhosts.Main) != "" {
			effectiveMainVHost = apiData.Vhosts.Main
		}
		if apiData.Vhosts.Sandbox != nil && strings.TrimSpace(*apiData.Vhosts.Sandbox) != "" {
			effectiveSandboxVHost = *apiData.Vhosts.Sandbox
		}
	}

	// Extract template handle and provider name for LLM provider/proxy scenarios
	templateHandle := t.extractTemplateHandle(cfg, allConfigs)
	providerName := t.extractProviderName(cfg, allConfigs)

	apiProjectID := extractProjectIDFromConfig(cfg)

	// Build a map of upstream definition name -> basePath for dynamic routing
	// This allows the policy engine to apply the correct path transformation when UpstreamName is used
	upstreamDefPaths := make(map[string]string)
	if apiData.UpstreamDefinitions != nil {
		for _, def := range *apiData.UpstreamDefinitions {
			// Use the explicit basePath if provided
			if def.BasePath != nil && *def.BasePath != "" {
				upstreamDefPaths[def.Name] = *def.BasePath
			} else {
				// Default to "/" if no basePath is specified
				upstreamDefPaths[def.Name] = "/"
			}
		}
	}

	// Resolve API-level resilience timeouts once; operation-level values override per field.
	apiTimeout, apiIdleTimeout, err := ResolveResilience(apiData.Resilience)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid API-level resilience: %w", err)
	}

	// Determine if dynamic cluster selection should be used. Enabled whenever the API has
	// named upstream definitions (so a policy can select one) OR a sandbox upstream (so a
	// policy can redirect between the API's own main/sandbox slots). Sandbox activity here
	// mirrors restapi.go's Url/Ref-aware hasSandbox check, not the looser nil check below
	// (which only gates whether the sandbox cluster itself gets built).
	hasSandboxForClusterHeader := apiData.Upstream.Sandbox != nil &&
		((apiData.Upstream.Sandbox.Url != nil && strings.TrimSpace(*apiData.Upstream.Sandbox.Url) != "") ||
			(apiData.Upstream.Sandbox.Ref != nil && strings.TrimSpace(*apiData.Upstream.Sandbox.Ref) != ""))
	hasUpstreamDefinitions := apiData.UpstreamDefinitions != nil && len(*apiData.UpstreamDefinitions) > 0
	useClusterHeader := hasUpstreamDefinitions || hasSandboxForClusterHeader

	for _, op := range apiData.Operations {
		opTimeout, opIdleTimeout, err := ResolveResilience(op.Resilience)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid resilience for operation %s %s: %w", op.EffectiveMethod(), op.EffectivePath(), err)
		}
		opTimeoutCfg := combineRouteResilience(mainTimeout, apiTimeout, apiIdleTimeout, opTimeout, opIdleTimeout)

		r := t.createRoute(cfg.UUID, apiData.DisplayName, apiData.Version, apiData.Context, op.EffectiveMethod(), op.EffectivePath(),
			mainClusterName, parsedMainURL.Path, effectiveMainVHost, cfg.Kind, templateHandle, providerName, apiData.Upstream.Main.HostRewrite, apiProjectID, opTimeoutCfg, useClusterHeader, upstreamDefPaths)
		mainRoutesList = append(mainRoutesList, r)
	}
	routesList = append(routesList, mainRoutesList...)

	// -------- SANDBOX UPSTREAM --------
	if apiData.Upstream.Sandbox != nil {
		sbClusterName, parsedSbURL, sbTimeout, err := t.resolveUpstreamCluster("sandbox", apiData.Upstream.Sandbox, apiData.UpstreamDefinitions)
		if err != nil {
			return nil, nil, err
		}

		// Timeout for sandbox upstream cluster
		var sbUpstreamClusterConnectTimeout *time.Duration
		if sbTimeout != nil {
			sbUpstreamClusterConnectTimeout = sbTimeout.Connect
		}

		sandboxCluster, err := t.createCluster(sbClusterName, parsedSbURL, nil, sbUpstreamClusterConnectTimeout, nil, "")
		if err != nil {
			return nil, nil, fmt.Errorf("sandbox cluster %q: %w", sbClusterName, err)
		}
		clusters = append(clusters, sandboxCluster)

		// Create sandbox routes. Mirrors main's useClusterHeader (dynamic cluster selection
		// is on whenever upstreamDefinitions exist or a sandbox upstream is configured).
		sbRoutesList := make([]*route.Route, 0)
		for _, op := range apiData.Operations {
			opTimeout, opIdleTimeout, err := ResolveResilience(op.Resilience)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid resilience for operation %s %s: %w", op.EffectiveMethod(), op.EffectivePath(), err)
			}
			opTimeoutCfg := combineRouteResilience(sbTimeout, apiTimeout, apiIdleTimeout, opTimeout, opIdleTimeout)

			r := t.createRoute(cfg.UUID, apiData.DisplayName, apiData.Version, apiData.Context, op.EffectiveMethod(), op.EffectivePath(),
				sbClusterName, parsedSbURL.Path, effectiveSandboxVHost, cfg.Kind, templateHandle, providerName, apiData.Upstream.Sandbox.HostRewrite, apiProjectID, opTimeoutCfg, useClusterHeader, upstreamDefPaths)
			sbRoutesList = append(sbRoutesList, r)
		}
		routesList = append(routesList, sbRoutesList...)
	}

	// -------- UPSTREAM DEFINITIONS (for dynamic cluster selection via UpstreamName) --------
	// Create clusters for all upstreamDefinitions so policies can route to them dynamically
	if apiData.UpstreamDefinitions != nil {
		for _, def := range *apiData.UpstreamDefinitions {
			// Validate upstreams are configured
			if len(def.Upstreams) == 0 || def.Upstreams[0].Url == "" {
				return nil, nil, fmt.Errorf("upstream definition '%s' has no URLs configured", def.Name)
			}

			// Sanitize definition name for use in Envoy cluster name
			// Envoy cluster names must not contain dots or colons
			sanitizedDefName := sanitizeUpstreamDefinitionName(def.Name)

			// Use the definition name as cluster name, scoped by kind and API ID to avoid conflicts
			// Format: upstream_<kind>_<apiId>_<sanitizedDefName>
			defClusterName := constants.UpstreamDefinitionClusterPrefix + cfg.Kind + "_" + cfg.UUID + "_" + sanitizedDefName

			// Parse the first URL from the definition
			rawURL := def.Upstreams[0].Url
			parsedURL, err := url.Parse(rawURL)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid URL in upstream definition '%s': %w", def.Name, err)
			}

			// Validate URL scheme
			if parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
				return nil, nil, fmt.Errorf("invalid upstream definition '%s' URL: must include host and http/https scheme", def.Name)
			}

			// Extract timeout if specified
			var defConnectTimeout *time.Duration
			if def.Timeout != nil {
				resolved, err := resolveTimeoutFromDefinition(&def)
				if err != nil {
					return nil, nil, fmt.Errorf("invalid timeout in upstream definition '%s': %w", def.Name, err)
				}
				if resolved != nil {
					defConnectTimeout = resolved.Connect
				}
			}

			// Create the cluster for this upstream definition
			defCluster, err := t.createCluster(defClusterName, parsedURL, nil, defConnectTimeout, nil, "")
			if err != nil {
				return nil, nil, fmt.Errorf("upstream definition %q: %w", def.Name, err)
			}
			clusters = append(clusters, defCluster)

			t.logger.Debug("Created cluster for upstream definition",
				slog.String("definition_name", def.Name),
				slog.String("cluster_name", defClusterName),
				slog.String("url", rawURL))
		}
	}

	return routesList, clusters, nil
}

// resolveUpstreamCluster validates an upstream (main or sandbox) and creates its cluster.
// Returns clusterName, parsedURL, timeout (can be nil), and error.
func (t *Translator) resolveUpstreamCluster(upstreamName string, up *api.Upstream, upstreamDefinitions *[]api.UpstreamDefinition) (string, *url.URL, *resolvedTimeout, error) {
	var rawURL string
	var timeout *resolvedTimeout
	var refBasePath *string

	// Resolve URL and timeout
	if up.Url != nil && strings.TrimSpace(*up.Url) != "" {
		// Direct URL provided
		rawURL = strings.TrimSpace(*up.Url)
		// No timeout override when using direct URL
		timeout = nil
	} else if up.Ref != nil && strings.TrimSpace(*up.Ref) != "" {
		// Reference to upstream definition
		refName := strings.TrimSpace(*up.Ref)
		definition, err := resolveUpstreamDefinition(refName, upstreamDefinitions)
		if err != nil {
			return "", nil, nil, fmt.Errorf("failed to resolve %s upstream ref: %w", upstreamName, err)
		}

		// Extract URL from the first upstream target in the definition
		// TODO: Support multiple upstream targets
		if len(definition.Upstreams) == 0 || definition.Upstreams[0].Url == "" {
			return "", nil, nil, fmt.Errorf("upstream definition '%s' has no URLs configured", refName)
		}
		rawURL = definition.Upstreams[0].Url

		// A referenced definition's base path comes solely from its basePath field
		// (upstreamDefinitions URLs are host[:port] only).
		defBasePath := ""
		if definition.BasePath != nil {
			defBasePath = *definition.BasePath
		}
		refBasePath = &defBasePath

		// Extract timeout if specified in the definition (may be nil)
		if definition.Timeout != nil {
			resolved, err := resolveTimeoutFromDefinition(definition)
			if err != nil {
				return "", nil, nil, fmt.Errorf("invalid timeout in upstream definition '%s': %w", refName, err)
			}
			timeout = resolved
		}
	} else {
		return "", nil, nil, fmt.Errorf("no %s upstream configured", upstreamName)
	}

	// Parse URL
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return "", nil, nil, fmt.Errorf("invalid %s upstream URL: %w", upstreamName, err)
	}
	if parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return "", nil, nil, fmt.Errorf("invalid %s upstream URL: must include host and http/https scheme", upstreamName)
	}

	// A referenced definition's base path overrides the URL path (which must be empty).
	if refBasePath != nil {
		parsedURL.Path = *refBasePath
	}

	// Generate cluster name
	clusterName := t.sanitizeClusterName(parsedURL.Host, parsedURL.Scheme)

	return clusterName, parsedURL, timeout, nil
}

// SharedRouteConfigName is the name of the shared route configuration used by both HTTP and HTTPS listeners
const SharedRouteConfigName = "shared_route_config"

// convertPathWithEscapedSlashesAction maps the configured string to the Envoy HCM enum.
// Unknown values fall back to KEEP_UNCHANGED.
func convertPathWithEscapedSlashesAction(action string) hcm.HttpConnectionManager_PathWithEscapedSlashesAction {
	switch action {
	case commonconstants.REJECT_REQUEST:
		return hcm.HttpConnectionManager_REJECT_REQUEST
	case commonconstants.UNESCAPE_AND_REDIRECT:
		return hcm.HttpConnectionManager_UNESCAPE_AND_REDIRECT
	case commonconstants.UNESCAPE_AND_FORWARD:
		return hcm.HttpConnectionManager_UNESCAPE_AND_FORWARD
	default:
		return hcm.HttpConnectionManager_KEEP_UNCHANGED
	}
}

// createListener creates an Envoy listener with access logging
// If isHTTPS is true, creates an HTTPS listener with TLS configuration
// Uses RDS (Route Discovery Service) to share route configuration between listeners
func (t *Translator) createListener(virtualHosts []*route.VirtualHost, isHTTPS bool, requireDownstreamClientCA bool) (*listener.Listener, *route.RouteConfiguration, error) {
	req := clientCertRequest{mode: clientCertOff}
	if requireDownstreamClientCA {
		req.mode = clientCertEverywhere
	}
	return t.createListenerWithCertRequest(virtualHosts, isHTTPS, req)
}

// createListenerWithCertRequest creates the HTTP or HTTPS listener. On HTTPS,
// certRequest decides which connections are asked for a client certificate:
// none, all, or only those whose SNI is one of its server names. Every filter
// chain carries the same network filters, so routing and policy do not depend
// on the chain a connection lands on.
func (t *Translator) createListenerWithCertRequest(virtualHosts []*route.VirtualHost, isHTTPS bool, certRequest clientCertRequest) (*listener.Listener, *route.RouteConfiguration, error) {
	routeConfig := t.createRouteConfiguration(virtualHosts)

	// Create router filter with typed config
	routerConfig := &router.Router{}
	routerAny, err := anypb.New(routerConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create router config: %w", err)
	}

	// Build HTTP filters chain
	httpFilters := make([]*hcm.HttpFilter, 0)

	// RBAC comes first, with no rules and disabled by default: it runs only on routes
	// that enable it per route (the gateway health routes), and a request it refuses
	// there never reaches the policy engine.
	rbacFilter, err := createRBACFilter()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create rbac filter: %w", err)
	}
	httpFilters = append(httpFilters, rbacFilter)

	// Add ext_proc filter for policy engine
	extProcFilter, err := t.createExtProcFilter()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create ext_proc filter: %w", err)
	}
	httpFilters = append(httpFilters, extProcFilter)

	luaFilter, err := t.createLuaFilter()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create lua filter: %w", err)
	}
	httpFilters = append(httpFilters, luaFilter)

	// A templated Backend's cluster resolves its host per request through the dynamic forward
	// proxy filter, after the policy engine and Lua have set the host and path.
	if t.dynamicHostBackends {
		dfpFilter, err := t.dynamicForwardProxyFilter()
		if err != nil {
			return nil, nil, fmt.Errorf("failed to create dynamic forward proxy filter: %w", err)
		}
		httpFilters = append(httpFilters, dfpFilter)
	}

	// Add router filter (must be last)
	httpFilters = append(httpFilters, &hcm.HttpFilter{
		Name: wellknown.Router,
		ConfigType: &hcm.HttpFilter_TypedConfig{
			TypedConfig: routerAny,
		},
	})

	// Create HTTP connection manager with RDS (Route Discovery Service)
	// This allows route configuration to be shared between HTTP and HTTPS listeners
	manager := &hcm.HttpConnectionManager{
		CodecType:         hcm.HttpConnectionManager_AUTO,
		StatPrefix:        "http",
		GenerateRequestId: wrapperspb.Bool(true),
		// Return x-request-id in responses, including the gateway's own error replies.
		AlwaysSetRequestIdInResponse: t.routerConfig.HTTPListener.ReturnRequestIDInResponse,
		RouteSpecifier: &hcm.HttpConnectionManager_Rds{
			Rds: &hcm.Rds{
				ConfigSource: &core.ConfigSource{
					ResourceApiVersion: core.ApiVersion_V3,
					ConfigSourceSpecifier: &core.ConfigSource_Ads{
						Ads: &core.AggregatedConfigSource{},
					},
					// No timeout - wait indefinitely for route config
					InitialFetchTimeout: durationpb.New(0),
				},
				RouteConfigName: SharedRouteConfigName,
			},
		},
		HttpFilters:                httpFilters,
		ServerHeaderTransformation: convertServerHeaderTransformation(t.routerConfig.HTTPListener.ServerHeaderTransformation),
		ServerName:                 t.routerConfig.HTTPListener.ServerHeaderValue,
		// HCM-level (downstream) timeouts. Defaults match Envoy's documented defaults.
		RequestTimeout:        durationpb.New(t.routerConfig.HTTPListener.Timeouts.RequestTimeout),
		RequestHeadersTimeout: durationpb.New(t.routerConfig.HTTPListener.Timeouts.RequestHeadersTimeout),
		StreamIdleTimeout:     durationpb.New(t.routerConfig.HTTPListener.Timeouts.StreamIdleTimeout),
		CommonHttpProtocolOptions: &core.HttpProtocolOptions{
			IdleTimeout: durationpb.New(t.routerConfig.HTTPListener.Timeouts.IdleTimeout),
		},
		// Resolve dot-segments and merge duplicate slashes before route matching (enabled unless
		// explicitly disabled), so a request path never desynchronizes from what validators (see
		// validateNotReservedGatewayPath in pkg/config/validator.go) reasoned about at config time.
		// Escaped slashes are handled separately via PathWithEscapedSlashesAction.
		NormalizePath:                wrapperspb.Bool(!t.routerConfig.HTTPListener.DisablePathNormalization),
		MergeSlashes:                 !t.routerConfig.HTTPListener.DisablePathNormalization,
		PathWithEscapedSlashesAction: convertPathWithEscapedSlashesAction(t.routerConfig.HTTPListener.PathWithEscapedSlashesAction),
		// SANITIZE_SET, never APPEND_FORWARD: a caller-sent
		// x-forwarded-client-cert must never survive as this connection's.
		ForwardClientCertDetails: hcm.HttpConnectionManager_SANITIZE_SET,
		SetCurrentClientCertDetails: &hcm.HttpConnectionManager_SetCurrentClientCertDetails{
			Subject: wrapperspb.Bool(true),
			Cert:    true,
			Chain:   true,
			Uri:     true,
			Dns:     true,
		},
	}

	// Add access logs if either consumer needs a sink: the operator-facing stdout
	// log line (router.access_logs.enabled) or the gRPC ALS stream the collector
	// depends on. The collector's sink must not be gated on the stdout toggle —
	// ALS is the only data source for traffic logging and analytics, so gating it
	// there silently disables both. See createAccessLogConfig.
	if t.routerConfig.AccessLogs.Enabled || t.config.IsCollectorEnabled() {
		accessLogs, err := t.createAccessLogConfig()
		if err != nil {
			return nil, nil, fmt.Errorf("failed to create access log config: %w", err)
		}
		manager.AccessLog = accessLogs
	}

	// Add tracing if enabled
	tracingConfig, err := t.createTracingConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create tracing config: %w", err)
	}
	if tracingConfig != nil {
		manager.Tracing = tracingConfig
	}

	pbst, err := anypb.New(manager)
	if err != nil {
		return nil, nil, err
	}

	// Determine listener name and port based on protocol
	var listenerName string
	var port uint32
	if isHTTPS {
		listenerName = fmt.Sprintf("listener_https_%d", t.routerConfig.HTTPSPort)
		port = uint32(t.routerConfig.HTTPSPort)
	} else {
		listenerName = fmt.Sprintf("listener_http_%d", t.routerConfig.ListenerPort)
		port = uint32(t.routerConfig.ListenerPort)
	}

	// Create filter chain
	filterChain := &listener.FilterChain{
		Filters: []*listener.Filter{{
			Name: wellknown.HTTPConnectionManager,
			ConfigType: &listener.Filter_TypedConfig{
				TypedConfig: pbst,
			},
		}},
	}

	filterChains := []*listener.FilterChain{filterChain}

	// Add TLS configuration if HTTPS
	var listenerFilters []*listener.ListenerFilter
	if isHTTPS {
		transportSocket, err := t.downstreamTransportSocket(certRequest.mode != clientCertOff)
		if err != nil {
			return nil, nil, err
		}
		filterChain.TransportSocket = transportSocket

		if certRequest.mode == clientCertScoped {
			// The asking chain matches the SNI of mtls-auth hostnames; every
			// other connection, including one without SNI, lands on the
			// default chain, which never asks and keeps session resumption.
			filterChain.Name = askingFilterChainName
			filterChain.FilterChainMatch = &listener.FilterChainMatch{
				ServerNames: certRequest.serverNames,
			}
			defaultSocket, err := t.downstreamTransportSocket(false)
			if err != nil {
				return nil, nil, err
			}
			filterChains = append(filterChains, &listener.FilterChain{
				Name:            defaultFilterChainName,
				Filters:         cloneFilters(filterChain.Filters),
				TransportSocket: defaultSocket,
			})
		}

		// The TLS Inspector reads the SNI, which selects the filter chain and
		// populates connection.requested_server_name.
		tlsInspectorAny, err := anypb.New(&tlsinspectorv3.TlsInspector{})
		if err != nil {
			return nil, nil, fmt.Errorf("failed to marshal TLS inspector listener filter: %w", err)
		}
		listenerFilters = append(listenerFilters, &listener.ListenerFilter{
			Name: "envoy.filters.listener.tls_inspector",
			ConfigType: &listener.ListenerFilter_TypedConfig{
				TypedConfig: tlsInspectorAny,
			},
		})
	}

	return &listener.Listener{
		Name: listenerName,
		Address: &core.Address{
			Address: &core.Address_SocketAddress{
				SocketAddress: &core.SocketAddress{
					Protocol: core.SocketAddress_TCP,
					Address:  "0.0.0.0",
					PortSpecifier: &core.SocketAddress_PortValue{
						PortValue: port,
					},
				},
			},
		},
		ListenerFilters:               listenerFilters,
		FilterChains:                  filterChains,
		PerConnectionBufferLimitBytes: wrapperspb.UInt32(t.routerConfig.HTTPListener.PerConnectionBufferLimitBytes),
	}, routeConfig, nil
}

// createRouteConfiguration creates a route configuration
// Uses SharedRouteConfigName so it can be discovered via RDS
func (t *Translator) createRouteConfiguration(virtualHosts []*route.VirtualHost) *route.RouteConfiguration {
	rc := &route.RouteConfiguration{
		Name:         SharedRouteConfigName,
		VirtualHosts: virtualHosts,
	}
	if t.dynamicHostBackends {
		// The dynamic forward proxy resolves the host the policy engine put in
		// TargetUpstreamHostHeader, and the router strips the header before forwarding.
		if dfpRoute, err := dynamicForwardProxyRouteConfig(); err == nil {
			rc.TypedPerFilterConfig = map[string]*anypb.Any{dynamicForwardProxyFilterName: dfpRoute}
		} else {
			t.logger.Error("Failed to encode the dynamic forward proxy route config", slog.Any("error", err))
		}
		rc.RequestHeadersToRemove = append(rc.RequestHeadersToRemove, constants.TargetUpstreamHostHeader)
	}
	return rc
}

// getValueFromSourceConfig extracts a value from sourceConfig using a key path.
// The key can be a simple key (e.g., "kind") or a nested path (e.g., "spec.template").
// Returns the value if found, nil otherwise.
func getValueFromSourceConfig(sourceConfig any, key string) (any, error) {
	if sourceConfig == nil {
		return nil, fmt.Errorf("sourceConfig is nil")
	}

	// Convert sourceConfig to a map for easy traversal
	var configMap map[string]interface{}
	j, err := json.Marshal(sourceConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal sourceConfig: %w", err)
	}
	if err := json.Unmarshal(j, &configMap); err != nil {
		return nil, fmt.Errorf("failed to unmarshal sourceConfig: %w", err)
	}

	// Split the key by dots to handle nested paths
	keys := strings.Split(key, ".")
	current := configMap

	// Traverse the nested structure
	for i, k := range keys {
		if i == len(keys)-1 {
			// Last key, return the value
			if val, ok := current[k]; ok {
				return val, nil
			}
			return nil, fmt.Errorf("key '%s' not found in sourceConfig", key)
		}

		// Navigate further down the nested structure
		if next, ok := current[k].(map[string]interface{}); ok {
			current = next
		} else {
			return nil, fmt.Errorf("key path '%s' is invalid: '%s' is not a map", key, strings.Join(keys[:i+1], "."))
		}
	}

	return nil, fmt.Errorf("key '%s' not found in sourceConfig", key)
}

// extractTemplateHandle extracts the template handle from source configuration
// For LlmProvider: extracts from spec.template
// For LlmProxy: resolves provider reference to get spec.template
// extractProjectIDFromConfig reads project ID from the annotation (preferred) then falls back
// to the deprecated bare label, logging a warning if only the label is present.
func extractProjectIDFromConfig(cfg *models.StoredConfig) string {
	if annotations := cfg.GetAnnotations(); annotations != nil {
		if pid, exists := (*annotations)[commonconstants.AnnotationProjectID]; exists {
			return pid
		}
	}
	if labels := cfg.GetLabels(); labels != nil {
		if pid, exists := (*labels)[commonconstants.DeprecatedLabelProjectID]; exists {
			// Use a debug log here since this log will be emitted for any change (delete other config)
			slog.Debug("deprecated project-id label detected; migrate to annotation",
				"annotation", commonconstants.AnnotationProjectID,
				"api", cfg.Handle)
			return pid
		}
	}
	return ""
}

func (t *Translator) extractTemplateHandle(cfg *models.StoredConfig, allConfigs []*models.StoredConfig) string {
	if cfg.SourceConfiguration == nil {
		return ""
	}

	// Get kind from source configuration
	kind, err := getValueFromSourceConfig(cfg.SourceConfiguration, "kind")
	if err != nil {
		return ""
	}

	kindStr, ok := kind.(string)
	if !ok {
		return ""
	}

	// For LlmProvider: extract template handle directly
	switch kindStr {
	case string(api.LLMProviderConfigurationKindLlmProvider):
		templateHandle, err := getValueFromSourceConfig(cfg.SourceConfiguration, "spec.template")
		if err != nil {
			t.logger.Debug("Failed to extract template handle from LlmProvider", slog.Any("error", err))
			return ""
		}
		if templateHandleStr, ok := templateHandle.(string); ok && templateHandleStr != "" {
			return templateHandleStr
		}

	// For LlmProxy: resolve provider reference
	case string(api.LLMProxyConfigurationKindLlmProxy):
		providerName, err := getValueFromSourceConfig(cfg.SourceConfiguration, "spec.provider.id")
		if err != nil {
			t.logger.Debug("Failed to extract provider name from LlmProxy", slog.Any("error", err))
			return ""
		}
		providerNameStr, ok := providerName.(string)
		if !ok || providerNameStr == "" {
			return ""
		}

		// Find the provider config
		for _, providerCfg := range allConfigs {
			if providerCfg.Kind == string(api.LLMProviderConfigurationKindLlmProvider) {
				// Check if this is the provider we're looking for
				providerMetadataName, err := getValueFromSourceConfig(providerCfg.SourceConfiguration, "metadata.name")
				if err == nil {
					if providerMetadataNameStr, ok := providerMetadataName.(string); ok && providerMetadataNameStr == providerNameStr {
						// Found the provider, extract its template
						templateHandle, err := getValueFromSourceConfig(providerCfg.SourceConfiguration, "spec.template")
						if err == nil {
							if templateHandleStr, ok := templateHandle.(string); ok && templateHandleStr != "" {
								return templateHandleStr
							}
						}
					}
				}
			}
		}
	}

	return ""
}

// extractProviderName extracts the provider name for LLM provider/proxy scenarios
// For LlmProvider: returns the provider's own metadata.name
// For LlmProxy: returns the referenced provider's metadata.name
func (t *Translator) extractProviderName(cfg *models.StoredConfig, allConfigs []*models.StoredConfig) string {
	if cfg.SourceConfiguration == nil {
		return ""
	}

	// Get kind from source configuration
	kind, err := getValueFromSourceConfig(cfg.SourceConfiguration, "kind")
	if err != nil {
		return ""
	}

	kindStr, ok := kind.(string)
	if !ok {
		return ""
	}

	switch kindStr {
	case string(api.LLMProviderConfigurationKindLlmProvider):
		// For LlmProvider: return its own metadata.name
		providerName, err := getValueFromSourceConfig(cfg.SourceConfiguration, "metadata.name")
		if err != nil {
			t.logger.Debug("Failed to extract provider name from LlmProvider", slog.Any("error", err))
			return ""
		}
		if providerNameStr, ok := providerName.(string); ok && providerNameStr != "" {
			return providerNameStr
		}

	case string(api.LLMProxyConfigurationKindLlmProxy):
		// For LlmProxy: return the referenced provider name from spec.provider.id
		providerName, err := getValueFromSourceConfig(cfg.SourceConfiguration, "spec.provider.id")
		if err != nil {
			t.logger.Debug("Failed to extract provider reference from LlmProxy", slog.Any("error", err))
			return ""
		}
		if providerNameStr, ok := providerName.(string); ok && providerNameStr != "" {
			return providerNameStr
		}
	}

	return ""
}

// createRoute creates a route for an operation
// When useClusterHeader is true, the route uses cluster_header for dynamic cluster selection;
// the no-policy fallback cluster is supplied by the policy engine (default_upstream_cluster),
// not by the route action.
// upstreamDefPaths maps upstream definition names to their URL paths for dynamic path rewriting.
func (t *Translator) createRoute(apiId, apiName, apiVersion, context, method, path, clusterName,
	upstreamPath string, vhost string, apiKind string, templateHandle string, providerName string, hostRewrite *api.UpstreamHostRewrite, projectID string, timeoutCfg *resolvedTimeout, useClusterHeader bool, upstreamDefPaths map[string]string) *route.Route {
	// Resolve version placeholder in context
	context = strings.ReplaceAll(context, "$version", apiVersion)

	// Build the full path, handling root context "/" to avoid duplication
	var fullPath string
	if context == "/" {
		fullPath = path
	} else {
		fullPath = context + path
	}

	// Generate unique route name using the helper function
	// Format: HttpMethod|RoutePath|Vhost (e.g., "GET|/weather/v1.0/us/seattle|localhost")
	routeName := GenerateRouteName(method, context, "", path, vhost)

	// Check if path is a wildcard catch-all (e.g., /v1/*)
	isWildcardPath := strings.HasSuffix(path, "/*")

	// Check if path contains parameters (e.g., {country_code})
	hasParams := strings.Contains(path, "{")

	// Check if path is the root path "/" (should match both /ctx and /ctx/)
	isRootPath := path == "/"

	// Check if this is the "/mcp" resource of an MCP proxy. For MCP proxies the "/mcp"
	// path is only the gateway-facing endpoint marker; it must NOT be appended to the
	// backend. The upstream is expected to be the full MCP endpoint URL, so the request
	// is forwarded to exactly the configured upstream path. See below for the rewrite.
	// When mcp.append_resource_path_to_backend is enabled, this special-casing is skipped so
	// the route falls back to the legacy behaviour of appending "/mcp" to the upstream.
	isMCPResourceRoute := apiKind == string(models.KindMcp) &&
		path == constants.MCP_RESOURCE_PATH &&
		!t.appendMCPResourcePathToBackend()

	var pathSpecifier *route.RouteMatch_SafeRegex
	if isWildcardPath {
		// For wildcard paths, require end-of-string or a slash after the prefix to avoid
		// matching sibling paths (e.g. /api2 must not match /api/*).
		// e.g. context /weather/v1.0 + path /* → ^/weather/v1\.0(?:/.*)?$
		prefixPath := strings.TrimSuffix(fullPath, "/*")
		pathSpecifier = &route.RouteMatch_SafeRegex{
			SafeRegex: &matcher.RegexMatcher{
				Regex: "^" + regexp.QuoteMeta(prefixPath) + "(?:/.*)?$",
			},
		}
	} else if hasParams {
		// Use regex matching for parameterized paths
		regexPattern := t.pathToRegex(fullPath)
		pathSpecifier = &route.RouteMatch_SafeRegex{
			SafeRegex: &matcher.RegexMatcher{
				Regex: regexPattern,
			},
		}
	} else if isRootPath {
		// Root path "/" must match both /ctx and /ctx/ (trailing slash optional).
		trimmedPath := strings.TrimSuffix(fullPath, "/")
		pathSpecifier = &route.RouteMatch_SafeRegex{
			SafeRegex: &matcher.RegexMatcher{
				Regex: "^" + regexp.QuoteMeta(trimmedPath) + "/?$",
			},
		}
	}

	// Route-level timeouts: per-route resilience values (resilience block) take precedence,
	// otherwise fall back to the global configuration defaults.
	var routeTimeout, routeIdleTimeout *time.Duration
	if timeoutCfg != nil {
		routeTimeout = timeoutCfg.Route
		routeIdleTimeout = timeoutCfg.Idle
	}
	routeAction := &route.Route_Route{
		Route: &route.RouteAction{
			Timeout:     t.routeTimeoutOrDefault(routeTimeout, t.routerConfig.Upstream.Timeouts.RouteTimeoutMs),
			IdleTimeout: t.routeTimeoutOrDefault(routeIdleTimeout, t.routerConfig.Upstream.Timeouts.RouteIdleTimeoutMs),
		},
	}

	// Set cluster specifier based on whether dynamic cluster selection is enabled
	if useClusterHeader {
		// Use cluster_header for dynamic cluster selection
		// The cluster name will be read from the x-target-upstream header
		routeAction.Route.ClusterSpecifier = &route.RouteAction_ClusterHeader{
			ClusterHeader: constants.TargetUpstreamHeader,
		}
	} else {
		// Use static cluster
		routeAction.Route.ClusterSpecifier = &route.RouteAction_Cluster{
			Cluster: clusterName,
		}
	}

	// Set host rewrite based on configuration
	if hostRewrite == nil || *hostRewrite != api.UpstreamHostRewriteManual {
		routeAction.Route.HostRewriteSpecifier = &route.RouteAction_AutoHostRewrite{
			AutoHostRewrite: &wrapperspb.BoolValue{
				Value: true,
			},
		}
	}

	r := &route.Route{
		Name:   routeName,
		Match:  &route.RouteMatch{},
		Action: routeAction,
	}

	// When using cluster_header routing, strip the x-target-upstream header
	// before forwarding to the upstream to avoid leaking cluster topology
	if useClusterHeader {
		r.RequestHeadersToRemove = append(r.RequestHeadersToRemove, constants.TargetUpstreamHeader)
	}

	// Routes built here never carry a policy chain that evaluates the
	// client-certificate headers, so no backend behind them may see one.
	t.stripClientCertificateHeaders(r)

	r.Match = &route.RouteMatch{
		Headers: []*route.HeaderMatcher{{
			Name: ":method",
			HeaderMatchSpecifier: &route.HeaderMatcher_StringMatch{
				StringMatch: &matcher.StringMatcher{
					MatchPattern: &matcher.StringMatcher_Exact{
						Exact: method,
					},
				},
			},
		}},
	}

	// Set path specifier based on whether we have parameters
	if isWildcardPath || hasParams || isRootPath {
		r.Match.PathSpecifier = pathSpecifier
	} else {
		// Accept both /path and /path/ but preserve the trailing slash in the rewrite.
		r.Match.PathSpecifier = &route.RouteMatch_SafeRegex{
			SafeRegex: &matcher.RegexMatcher{
				Regex: "^" + regexp.QuoteMeta(fullPath) + "/?$",
			},
		}
	}
	setRouteHTTPRoute(r, fullPath)

	// Add path rewriting if upstream has a path prefix
	// Strip the API context (with version if included) and prepend the upstream path
	// Example 1: request /weather/v1.0/us/seattle with context /weather/$version and upstream /api/v2
	//            should result in /api/v2/us/seattle
	// Example 2: request /weather/us/seattle with context /weather and upstream /api/v2
	//            should result in /api/v2/us/seattle

	// Use RegexRewrite to strip the context (with version substituted if present) and prepend upstream path
	// Pattern captures everything after the context
	// Escape special regex characters (e.g., dots in version like v1.0)
	upstreamIsRoot := upstreamPath == "/" || upstreamPath == ""
	if upstreamIsRoot {
		upstreamPath = ""
	}
	// Strip only the API context (with version) from the upstream path. For a wildcard
	// operation path like "/foo/*", the matched literal prefix ("/foo") is PRESERVED on the
	// upstream — the capture group below already includes everything after the context — so
	// behavior is consistent with exact paths (exact "/foo" also forwards "/foo"). The bare
	// "/*" catch-all (empty literal prefix) and "/" root are unaffected. See issue #2071.
	contextWithVersion := ConstructFullPath(context, apiVersion, "")
	escapedContext := regexp.QuoteMeta(contextWithVersion)
	if isMCPResourceRoute {
		// MCP "/mcp" resource: the whole gateway-facing path ("<context>/mcp") maps to
		// exactly the configured upstream URL path. We deliberately do NOT append "/mcp"
		// to the backend, because some MCP backends serve at a different path (or root)
		// and don't support a "/mcp" sub-path. When the upstream has no path, forward to
		// "/".
		mcpSubstitution := upstreamPath
		if mcpSubstitution == "" {
			mcpSubstitution = "/"
		}
		r.GetRoute().RegexRewrite = &matcher.RegexMatchAndSubstitute{
			Pattern: &matcher.RegexMatcher{
				Regex: "^" + regexp.QuoteMeta(fullPath) + "/?$",
			},
			Substitution: mcpSubstitution,
		}
	} else if isRootPath {
		// Root path ("/") matches both /ctx and /ctx/. Using a non-capturing pattern
		// avoids an empty capture group when the trailing slash is absent, which would
		// produce an empty rewritten path. Always normalize to upstreamPath+"/".
		r.GetRoute().RegexRewrite = &matcher.RegexMatchAndSubstitute{
			Pattern: &matcher.RegexMatcher{
				Regex: "^" + escapedContext + "/?$",
			},
			Substitution: upstreamPath + "/",
		}
	} else if isWildcardPath && upstreamIsRoot {
		// Special case: upstream path is "/" or "" with a wildcard operation path.
		// The trailing slash is consumed into the pattern so \\1 never captures an empty
		// string — upstream always receives at least "/".
		// /context → /, /context/ → /, /context/foo → /foo
		r.GetRoute().RegexRewrite = &matcher.RegexMatchAndSubstitute{
			Pattern: &matcher.RegexMatcher{
				Regex: "^" + escapedContext + "/?(.*)$",
			},
			Substitution: "/\\1",
		}
	} else {
		r.GetRoute().RegexRewrite = &matcher.RegexMatchAndSubstitute{
			Pattern: &matcher.RegexMatcher{
				Regex: "^" + escapedContext + "(.*)$",
			},
			Substitution: upstreamPath + "\\1",
		}
	}

	return r
}

// createRoutePerTopic creates a route for an operation
func (t *Translator) createRoutePerTopic(apiId, apiName, apiVersion, context, method, channelName, clusterName, vhost, apiKind, projectID string) *route.Route {
	routeName := GenerateRouteName(method, context, apiVersion, channelName, vhost)
	fullPath := ConstructFullPath(context, apiVersion, channelName)
	r := &route.Route{
		Name: routeName,
		Match: &route.RouteMatch{
			Headers: []*route.HeaderMatcher{{
				Name: ":method",
				HeaderMatchSpecifier: &route.HeaderMatcher_StringMatch{
					StringMatch: &matcher.StringMatcher{
						MatchPattern: &matcher.StringMatcher_Exact{
							Exact: "POST",
						},
					},
				},
			}},
		},
		Action: &route.Route_Route{
			Route: &route.RouteAction{
				ClusterSpecifier: &route.RouteAction_Cluster{
					Cluster: clusterName,
				},
			},
		},
	}

	metaMap := map[string]interface{}{
		"route_name":  routeName,
		"api_id":      apiId,
		"api_name":    apiName,
		"api_version": apiVersion,
		"api_context": context,
		"path":        channelName,
		"method":      method,
		"vhost":       vhost,
		"api_kind":    apiKind,
	}

	// Add projectID if available
	if projectID != "" {
		metaMap["project_id"] = projectID
	}

	if metaStruct, err := structpb.NewStruct(metaMap); err == nil {
		r.Metadata = &core.Metadata{FilterMetadata: map[string]*structpb.Struct{
			envoyRouteMetadataNamespace: metaStruct,
		}}
	}
	setRouteHTTPRoute(r, fullPath)

	r.Match.PathSpecifier = &route.RouteMatch_Path{
		Path: fullPath,
	}

	r.GetRoute().PrefixRewrite = "/hub"

	t.stripClientCertificateHeaders(r)
	return r
}

// createFailClosedCluster builds a cluster with no endpoints. The router answers a
// request routed to it with 503 (no healthy upstream), so a route default that
// names it reaches nothing.
func (t *Translator) createFailClosedCluster(name string) *cluster.Cluster {
	return &cluster.Cluster{
		Name:                 name,
		ConnectTimeout:       durationpb.New(5 * time.Second),
		ClusterDiscoveryType: &cluster.Cluster_Type{Type: cluster.Cluster_STATIC},
		LoadAssignment:       &endpoint.ClusterLoadAssignment{ClusterName: name},
	}
}

// createCluster creates an Envoy cluster. tlsOpts/validationSecretName carry a definition's mTLS
// wiring; pass nil/"" for a cluster that does not honour tls blocks, in which case the error is
// always nil and no client certificate is presented.
func (t *Translator) createCluster(
	name string,
	upstreamURL *url.URL,
	upstreamCerts map[string][]byte,
	connectTimeout *time.Duration,
	tlsOpts *models.UpstreamTLS,
	validationSecretName string,
) (*cluster.Cluster, error) {
	endpoints, transportSocketMatch, err := t.processEndpoint(upstreamURL, upstreamCerts, tlsOpts, validationSecretName)
	if err != nil {
		return nil, err
	}

	var effectiveConnectTimeout time.Duration
	if connectTimeout != nil {
		effectiveConnectTimeout = *connectTimeout
	} else {
		effectiveConnectTimeout = time.Duration(t.routerConfig.Upstream.Timeouts.ConnectTimeoutMs) * time.Millisecond
		if effectiveConnectTimeout == 0 {
			effectiveConnectTimeout = 5 * time.Second
		}
	}

	c := &cluster.Cluster{
		Name:                 name,
		ConnectTimeout:       durationpb.New(effectiveConnectTimeout),
		ClusterDiscoveryType: &cluster.Cluster_Type{Type: cluster.Cluster_STRICT_DNS},
		// Include AAAA so IPv6-only hostnames resolve (otherwise 503 UH).
		DnsLookupFamily: cluster.Cluster_V4_PREFERRED,
		LoadAssignment: &endpoint.ClusterLoadAssignment{
			ClusterName: name,
			Endpoints:   endpoints,
		},
	}

	if transportSocketMatch != nil {
		c.TransportSocketMatches = []*cluster.Cluster_TransportSocketMatch{transportSocketMatch}
	}

	return c, nil
}

// effectiveConnectTimeout is a cluster's connect timeout: its own when set, else the router's
// default, else 5s, as createCluster resolves it.
func (t *Translator) effectiveConnectTimeout(connectTimeout *time.Duration) time.Duration {
	if connectTimeout != nil {
		return *connectTimeout
	}
	if ms := t.routerConfig.Upstream.Timeouts.ConnectTimeoutMs; ms != 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return 5 * time.Second
}

// createPolicyEngineCluster creates an Envoy cluster for the policy engine ext_proc service
func (t *Translator) createPolicyEngineCluster() *cluster.Cluster {
	policyEngine := t.routerConfig.PolicyEngine

	// Build the endpoint address (UDS or TCP)
	var address *core.Address

	if policyEngine.Mode == "tcp" {
		// TCP mode - use host:port
		address = &core.Address{
			Address: &core.Address_SocketAddress{
				SocketAddress: &core.SocketAddress{
					Protocol: core.SocketAddress_TCP,
					Address:  policyEngine.Host,
					PortSpecifier: &core.SocketAddress_PortValue{
						PortValue: policyEngine.Port,
					},
				},
			},
		}
	} else {
		// UDS mode (default) - use Unix domain socket with constant path
		address = &core.Address{
			Address: &core.Address_Pipe{
				Pipe: &core.Pipe{
					Path: constants.DefaultPolicyEngineSocketPath,
				},
			},
		}
	}

	// Create the load balancing endpoint
	lbEndpoint := &endpoint.LbEndpoint{
		HostIdentifier: &endpoint.LbEndpoint_Endpoint{
			Endpoint: &endpoint.Endpoint{
				Address: address,
			},
		},
	}

	// Create locality lb endpoints
	localityLbEndpoints := &endpoint.LocalityLbEndpoints{
		LbEndpoints: []*endpoint.LbEndpoint{lbEndpoint},
	}

	// Determine cluster discovery type based on connection mode
	// UDS uses STATIC (no DNS resolution needed), TCP uses STRICT_DNS
	clusterType := cluster.Cluster_STATIC
	if policyEngine.Mode == "tcp" {
		clusterType = cluster.Cluster_STRICT_DNS
	}

	// Create the cluster with HTTP/2 support for gRPC
	c := &cluster.Cluster{
		Name:                 constants.PolicyEngineClusterName,
		ConnectTimeout:       durationpb.New(5 * time.Second),
		ClusterDiscoveryType: &cluster.Cluster_Type{Type: clusterType},
		LbPolicy:             cluster.Cluster_ROUND_ROBIN,
		LoadAssignment: &endpoint.ClusterLoadAssignment{
			ClusterName: constants.PolicyEngineClusterName,
			Endpoints:   []*endpoint.LocalityLbEndpoints{localityLbEndpoints},
		},
		// Enable HTTP/2 for gRPC
		Http2ProtocolOptions: &core.Http2ProtocolOptions{},
	}

	// Add TLS transport socket if TLS is enabled
	if policyEngine.TLS.Enabled {
		tlsContext := &tlsv3.UpstreamTlsContext{
			CommonTlsContext: &tlsv3.CommonTlsContext{
				TlsParams: &tlsv3.TlsParameters{
					TlsMinimumProtocolVersion: tlsv3.TlsParameters_TLSv1_2,
					TlsMaximumProtocolVersion: tlsv3.TlsParameters_TLSv1_3,
				},
			},
		}

		// Add client certificates for mTLS if provided
		if policyEngine.TLS.CertPath != "" && policyEngine.TLS.KeyPath != "" {
			tlsContext.CommonTlsContext.TlsCertificates = []*tlsv3.TlsCertificate{
				{
					CertificateChain: &core.DataSource{
						Specifier: &core.DataSource_Filename{
							Filename: policyEngine.TLS.CertPath,
						},
					},
					PrivateKey: &core.DataSource{
						Specifier: &core.DataSource_Filename{
							Filename: policyEngine.TLS.KeyPath,
						},
					},
				},
			}
		}

		// Configure CA certificate for server verification
		if !policyEngine.TLS.SkipVerify {
			var trustedCASource *core.DataSource
			if policyEngine.TLS.CAPath != "" {
				trustedCASource = &core.DataSource{
					Specifier: &core.DataSource_Filename{
						Filename: policyEngine.TLS.CAPath,
					},
				}
			}

			if trustedCASource != nil {
				tlsContext.CommonTlsContext.ValidationContextType = &tlsv3.CommonTlsContext_ValidationContext{
					ValidationContext: &tlsv3.CertificateValidationContext{
						TrustedCa: trustedCASource,
					},
				}
			}
		}

		// Set SNI if server name is provided
		if policyEngine.TLS.ServerName != "" {
			tlsContext.Sni = policyEngine.TLS.ServerName
		}

		// Create transport socket
		tlsAny, err := anypb.New(tlsContext)
		if err != nil {
			t.logger.Error("Failed to marshal TLS context for policy engine cluster", slog.Any("error", err))
		} else {
			c.TransportSocket = &core.TransportSocket{
				Name: wellknown.TransportSocketTls,
				ConfigType: &core.TransportSocket_TypedConfig{
					TypedConfig: tlsAny,
				},
			}
		}
	}

	if policyEngine.Mode == "tcp" {
		c.DnsLookupFamily = cluster.Cluster_V4_PREFERRED
	}

	return c
}

// createALSCluster creates an Envoy cluster for the gRPC access log service
func (t *Translator) createALSCluster() *cluster.Cluster {
	grpcConfig := t.config.Collector.Server

	// Build the endpoint address (UDS or TCP)
	var address *core.Address

	if grpcConfig.Mode == "tcp" {
		// TCP mode - use host:port. grpcConfig.Port is a deprecated override
		// (see its doc comment); the fixed collector.ServerPort constant is used
		// unless a config already sets it explicitly.
		port := collector.ServerPort
		if grpcConfig.Port != 0 {
			port = grpcConfig.Port
		}
		address = &core.Address{
			Address: &core.Address_SocketAddress{
				SocketAddress: &core.SocketAddress{
					Protocol: core.SocketAddress_TCP,
					Address:  t.config.Router.PolicyEngine.Host,
					PortSpecifier: &core.SocketAddress_PortValue{
						PortValue: uint32(port),
					},
				},
			},
		}
	} else {
		// UDS mode (default) - use Unix domain socket with constant path
		address = &core.Address{
			Address: &core.Address_Pipe{
				Pipe: &core.Pipe{
					Path: constants.DefaultALSSocketPath,
				},
			},
		}
	}

	lbEndpoint := &endpoint.LbEndpoint{
		HostIdentifier: &endpoint.LbEndpoint_Endpoint{
			Endpoint: &endpoint.Endpoint{
				Address: address,
			},
		},
	}

	localityLbEndpoints := &endpoint.LocalityLbEndpoints{
		LbEndpoints: []*endpoint.LbEndpoint{lbEndpoint},
	}

	// UDS uses STATIC (no DNS resolution needed), TCP uses STRICT_DNS
	clusterType := cluster.Cluster_STATIC
	if grpcConfig.Mode == "tcp" {
		clusterType = cluster.Cluster_STRICT_DNS
	}

	alsCluster := &cluster.Cluster{
		Name:                 constants.GRPCAccessLogClusterName,
		ConnectTimeout:       durationpb.New(5 * time.Second),
		ClusterDiscoveryType: &cluster.Cluster_Type{Type: clusterType},
		LbPolicy:             cluster.Cluster_ROUND_ROBIN,
		LoadAssignment: &endpoint.ClusterLoadAssignment{
			ClusterName: constants.GRPCAccessLogClusterName,
			Endpoints:   []*endpoint.LocalityLbEndpoints{localityLbEndpoints},
		},
		// Enable HTTP/2 for gRPC
		Http2ProtocolOptions: &core.Http2ProtocolOptions{},
	}
	if clusterType == cluster.Cluster_STRICT_DNS {
		alsCluster.DnsLookupFamily = cluster.Cluster_V4_PREFERRED
	}
	return alsCluster
}

// createOTELCollectorCluster creates an Envoy cluster for OpenTelemetry collector
func (t *Translator) createOTELCollectorCluster() *cluster.Cluster {
	// Return nil if tracing is not enabled
	if !t.config.TracingConfig.Enabled {
		return nil
	}

	otelEndpoint, host, port := t.otelCollectorEndpoint()

	// Build the endpoint address
	address := &core.Address{
		Address: &core.Address_SocketAddress{
			SocketAddress: &core.SocketAddress{
				Protocol: core.SocketAddress_TCP,
				Address:  host,
				PortSpecifier: &core.SocketAddress_PortValue{
					PortValue: port,
				},
			},
		},
	}

	// Create the load balancing endpoint
	lbEndpoint := &endpoint.LbEndpoint{
		HostIdentifier: &endpoint.LbEndpoint_Endpoint{
			Endpoint: &endpoint.Endpoint{
				Address: address,
			},
		},
	}

	// Create locality lb endpoints
	localityLbEndpoints := &endpoint.LocalityLbEndpoints{
		LbEndpoints: []*endpoint.LbEndpoint{lbEndpoint},
	}

	c := &cluster.Cluster{
		Name:                 OTELCollectorClusterName,
		ConnectTimeout:       durationpb.New(5 * time.Second),
		ClusterDiscoveryType: &cluster.Cluster_Type{Type: cluster.Cluster_STRICT_DNS},
		DnsLookupFamily:      cluster.Cluster_V4_PREFERRED,
		LbPolicy:             cluster.Cluster_ROUND_ROBIN,
		LoadAssignment: &endpoint.ClusterLoadAssignment{
			ClusterName: OTELCollectorClusterName,
			Endpoints:   []*endpoint.LocalityLbEndpoints{localityLbEndpoints},
		},
	}
	// OTLP/gRPC needs HTTP/2; OTLP/HTTP is plain HTTP/1.1.
	if !t.otelOverHTTP() {
		c.Http2ProtocolOptions = &core.Http2ProtocolOptions{}
	}

	t.logger.Info("Created OTEL collector cluster",
		slog.String("cluster_name", OTELCollectorClusterName),
		slog.String("endpoint", otelEndpoint))

	return c
}

// otelOverHTTP reports whether spans are exported with OTLP/HTTP rather than OTLP/gRPC.
func (t *Translator) otelOverHTTP() bool {
	return t.config.TracingConfig.Protocol == config.TracingProtocolHTTP
}

// otelCollectorEndpoint splits the configured collector endpoint into host and port,
// defaulting to the protocol's standard OTLP port. An IPv6 host is returned without
// brackets ("[::1]:4318" and "::1" are both host "::1"), as the socket address and
// net.JoinHostPort expect.
func (t *Translator) otelCollectorEndpoint() (endpoint, host string, port uint32) {
	defaultPort := uint32(4317)
	if t.otelOverHTTP() {
		defaultPort = 4318
	}
	endpoint = t.config.TracingConfig.Endpoint
	if endpoint == "" {
		endpoint = fmt.Sprintf("otel-collector:%d", defaultPort)
	}
	splitHost, splitPort, err := net.SplitHostPort(endpoint)
	if err != nil {
		// No port: a hostname, a bare IPv6 address, or a bracketed one.
		return endpoint, strings.TrimSuffix(strings.TrimPrefix(endpoint, "["), "]"), defaultPort
	}
	host, port = splitHost, defaultPort
	if parsedPort, err := strconv.ParseUint(splitPort, 10, 16); err != nil {
		t.logger.Warn("Invalid OTEL collector port, using the protocol default",
			slog.String("endpoint", endpoint), slog.Uint64("port", uint64(defaultPort)))
	} else {
		port = uint32(parsedPort)
	}
	return endpoint, host, port
}

// createUpstreamTLSContext creates an upstream TLS context. tlsOpts carries a
// cluster's mTLS wiring and is nil for a cluster that does not honour tls
// blocks. Only a tlsOpts with APITraffic set presents the default client
// certificate. validationSecretName is the SDS secret for a non-empty
// tlsOpts.TrustedCANames. It errors when a tls block has no trust source, since
// a context without one would silently skip chain and hostname validation.
func (t *Translator) createUpstreamTLSContext(certificate []byte, address string, tlsOpts *models.UpstreamTLS, validationSecretName string) (*tlsv3.UpstreamTlsContext, error) {
	return t.buildUpstreamTLSContext(certificate, address, false, tlsOpts, validationSecretName)
}

// buildUpstreamTLSContext is createUpstreamTLSContext for a fixed host (address) or, with
// dynamicHost, for a templated Backend whose host each request chooses: address is then the
// template, used only in messages, and the context sets no server name or SAN matcher, since the
// cluster's auto SNI and SAN validation take both from the host a request resolves.
func (t *Translator) buildUpstreamTLSContext(certificate []byte, address string, dynamicHost bool, tlsOpts *models.UpstreamTLS, validationSecretName string) (*tlsv3.UpstreamTlsContext, error) {
	// Create TLS context with base configuration
	upstreamTLSContext := &tlsv3.UpstreamTlsContext{
		CommonTlsContext: &tlsv3.CommonTlsContext{
			TlsParams: &tlsv3.TlsParameters{
				TlsMinimumProtocolVersion: t.createTLSProtocolVersion(
					t.routerConfig.Upstream.TLS.MinimumProtocolVersion,
				),
				TlsMaximumProtocolVersion: t.createTLSProtocolVersion(
					t.routerConfig.Upstream.TLS.MaximumProtocolVersion,
				),
				CipherSuites: t.parseCipherSuites(t.routerConfig.Upstream.TLS.Ciphers),
				EcdhCurves:   t.parseCipherSuites(t.routerConfig.Upstream.TLS.EcdhCurves),
			},
		},
	}

	// Determine if address is IP or hostname and set SNI accordingly
	isIP := !dynamicHost && net.ParseIP(address) != nil
	if !isIP && !dynamicHost {
		upstreamTLSContext.Sni = address
	}

	hasTLSBlock := tlsOpts != nil && tlsOpts.HasTLSBlock

	// The client certificate, in order: the definition's tls.identity, then
	// the default client certificate. Delivered via SDS so the private key is
	// never inlined in the Cluster.
	clientCertSecretName := ""
	switch {
	case hasTLSBlock && tlsOpts.IdentityName != "":
		clientCertSecretName = GatewayIdentitySecretName(tlsOpts.IdentityName)
	case tlsOpts != nil && tlsOpts.APITraffic:
		clientCertSecretName = t.defaultClientCert.SecretName
	}
	if clientCertSecretName != "" {
		upstreamTLSContext.CommonTlsContext.TlsCertificateSdsSecretConfigs = []*tlsv3.SdsSecretConfig{
			{
				Name: clientCertSecretName,
				SdsConfig: &core.ConfigSource{
					ResourceApiVersion: core.ApiVersion_V3,
					ConfigSourceSpecifier: &core.ConfigSource_Ads{
						Ads: &core.AggregatedConfigSource{},
					},
				},
			},
		}
	}

	effectiveVerifyHostName := t.routerConfig.Upstream.TLS.VerifyHostName
	if hasTLSBlock {
		effectiveVerifyHostName = tlsOpts.VerifyHostName
	}

	// Configure SSL verification unless disabled
	if !t.routerConfig.Upstream.TLS.DisableSslVerification {
		// Trust source, in order: per-upstream trustedCAs; an error for a tls
		// block with no trust source; otherwise the gateway bundle via SDS.
		// An empty bundle leaves an upstream without a tls block with no
		// trusted authority, so its handshake fails until an upstream
		// certificate is added.
		switch {
		case hasTLSBlock && len(tlsOpts.TrustedCANames) > 0 && validationSecretName != "":
			sdsConfig := &core.ConfigSource{
				ResourceApiVersion: core.ApiVersion_V3,
				ConfigSourceSpecifier: &core.ConfigSource_Ads{
					Ads: &core.AggregatedConfigSource{},
				},
			}
			upstreamTLSContext.CommonTlsContext.ValidationContextType = &tlsv3.CommonTlsContext_CombinedValidationContext{
				CombinedValidationContext: &tlsv3.CommonTlsContext_CombinedCertificateValidationContext{
					DefaultValidationContext: &tlsv3.CertificateValidationContext{},
					ValidationContextSdsSecretConfig: &tlsv3.SdsSecretConfig{
						Name:      validationSecretName,
						SdsConfig: sdsConfig,
					},
				},
			}
			t.logger.Debug("Using per-upstream trust bundle for upstream TLS validation",
				slog.String("upstream", address),
				slog.String("secret_name", validationSecretName))

		case hasTLSBlock && len(t.certStore.GetCombinedCertificates()) == 0:
			// A cluster with no trusted authority would skip chain validation,
			// so fail this API's translation instead.
			return nil, fmt.Errorf(
				"upstream %q: tls block requires a trust source (trustedCAs, or at least one upstream certificate in the gateway bundle) but none is configured",
				address)

		default:
			// Use SDS to dynamically fetch certificates, riding the same ADS
			// stream Envoy already has open for LDS/CDS/RDS (bootstrap
			// xds_cluster, see envoy-bootstrap.yaml's dynamic_resources).
			// The SDS service is registered on the same gRPC server/cache as
			// the main xDS server (see xds/server.go), so no dedicated
			// cluster or connection is needed -- this also means
			// gateway-controller never needs to know any TLS client cert/key
			// paths that live on gateway-runtime's filesystem: the ADS
			// connection's own TLS is entirely gateway-runtime's concern,
			// configured in its own bootstrap (docker-entrypoint.sh +
			// config-override.yaml's xds_cluster), independent of this
			// process.
			sdsConfig := &core.ConfigSource{
				ResourceApiVersion: core.ApiVersion_V3,
				ConfigSourceSpecifier: &core.ConfigSource_Ads{
					Ads: &core.AggregatedConfigSource{},
				},
			}

			upstreamTLSContext.CommonTlsContext.ValidationContextType = &tlsv3.CommonTlsContext_CombinedValidationContext{
				CombinedValidationContext: &tlsv3.CommonTlsContext_CombinedCertificateValidationContext{
					// Default validation context (for hostname verification, etc.)
					DefaultValidationContext: &tlsv3.CertificateValidationContext{},
					// Dynamic validation context from SDS
					ValidationContextSdsSecretConfig: &tlsv3.SdsSecretConfig{
						Name:      SecretNameUpstreamCA,
						SdsConfig: sdsConfig,
					},
				},
			}
			t.logger.Debug("Using SDS for upstream TLS certificates",
				slog.String("upstream", address),
				slog.String("secret_name", SecretNameUpstreamCA))
		}

		// Every branch reachable with a tls block sets a
		// CombinedValidationContext, so verifyHostName always takes effect.
		if effectiveVerifyHostName && !dynamicHost {
			sanType := tlsv3.SubjectAltNameMatcher_DNS
			if isIP {
				sanType = tlsv3.SubjectAltNameMatcher_IP_ADDRESS
			}

			sanMatcher := []*tlsv3.SubjectAltNameMatcher{
				{
					SanType: sanType,
					Matcher: &matcher.StringMatcher{
						MatchPattern: &matcher.StringMatcher_Exact{
							Exact: address,
						},
					},
				},
			}

			// Apply SAN matching based on the validation context type
			if combinedContext := upstreamTLSContext.CommonTlsContext.GetCombinedValidationContext(); combinedContext != nil {
				// SDS case - add to default validation context
				if combinedContext.DefaultValidationContext != nil {
					combinedContext.DefaultValidationContext.MatchTypedSubjectAltNames = sanMatcher
				}
			} else if validationContext := upstreamTLSContext.CommonTlsContext.GetValidationContext(); validationContext != nil {
				// Non-SDS case - add to regular validation context
				validationContext.MatchTypedSubjectAltNames = sanMatcher
			}
		}
	}

	return upstreamTLSContext, nil
}

// upstreamTLSReferencesSecret reports whether an upstream TLS transport socket references the
// SDS secret named secretName, as its client certificate or its validation context.
func upstreamTLSReferencesSecret(ts *core.TransportSocket, secretName string) bool {
	typedConfig := ts.GetTypedConfig()
	if typedConfig == nil {
		return false
	}
	var tlsCtx tlsv3.UpstreamTlsContext
	if err := typedConfig.UnmarshalTo(&tlsCtx); err != nil {
		return false
	}
	for _, tc := range tlsCtx.GetCommonTlsContext().GetTlsCertificateSdsSecretConfigs() {
		if tc.GetName() == secretName {
			return true
		}
	}
	combined, ok := tlsCtx.GetCommonTlsContext().GetValidationContextType().(*tlsv3.CommonTlsContext_CombinedValidationContext)
	return ok && combined.CombinedValidationContext.GetValidationContextSdsSecretConfig().GetName() == secretName
}

// SnapshotReferencesSDSSecret reports whether any cluster or listener
// references the SDS secret named secretName, as a validation context or a
// TLS certificate. Envoy watches only referenced secrets, so an unreferenced
// one is left out of the snapshot.
func SnapshotReferencesSDSSecret(clusters, listeners []types.Resource, secretName string) bool {
	for _, res := range clusters {
		c, ok := res.(*cluster.Cluster)
		if !ok {
			continue
		}
		// A cluster carries TLS in its transport socket matches, or, for a templated Backend's
		// dynamic forward proxy cluster, in its own transport socket.
		if upstreamTLSReferencesSecret(c.GetTransportSocket(), secretName) {
			return true
		}
		for _, tsm := range c.GetTransportSocketMatches() {
			if upstreamTLSReferencesSecret(tsm.GetTransportSocket(), secretName) {
				return true
			}
		}
	}

	for _, res := range listeners {
		l, ok := res.(*listener.Listener)
		if !ok {
			continue
		}
		for _, fc := range l.GetFilterChains() {
			typedConfig := fc.GetTransportSocket().GetTypedConfig()
			if typedConfig == nil {
				continue
			}
			var tlsCtx tlsv3.DownstreamTlsContext
			if err := typedConfig.UnmarshalTo(&tlsCtx); err != nil {
				continue
			}
			common := tlsCtx.GetCommonTlsContext()
			if common.GetValidationContextSdsSecretConfig().GetName() == secretName {
				return true
			}
			for _, tc := range common.GetTlsCertificateSdsSecretConfigs() {
				if tc.GetName() == secretName {
					return true
				}
			}
		}
	}

	return false
}

// createDownstreamTLSContext creates a downstream TLS context for HTTPS
// listeners. The certificate and key come via SDS so the Listener never
// carries private key material. When requireDownstreamClientCA is true the
// listener requests a client certificate and validates it against the
// client-CA pool, leaving the verdict for mtls-auth to act on.
func (t *Translator) createDownstreamTLSContext(requireDownstreamClientCA bool) (*tlsv3.DownstreamTlsContext, error) {
	// Parse cipher suites
	var cipherSuites []string
	if t.routerConfig.DownstreamTLS.Ciphers != "" {
		cipherSuites = t.parseCipherSuites(t.routerConfig.DownstreamTLS.Ciphers)
	}

	// Parse ECDH curves
	var ecdhCurves []string
	if t.routerConfig.DownstreamTLS.EcdhCurves != "" {
		ecdhCurves = t.parseCipherSuites(t.routerConfig.DownstreamTLS.EcdhCurves)
	}

	sdsConfigSource := &core.ConfigSource{
		ResourceApiVersion: core.ApiVersion_V3,
		ConfigSourceSpecifier: &core.ConfigSource_Ads{
			Ads: &core.AggregatedConfigSource{},
		},
	}

	commonTLSContext := &tlsv3.CommonTlsContext{
		TlsCertificateSdsSecretConfigs: []*tlsv3.SdsSecretConfig{
			{
				Name:      SecretNameDownstreamListenerCert,
				SdsConfig: sdsConfigSource,
			},
		},
		TlsParams: &tlsv3.TlsParameters{
			TlsMinimumProtocolVersion: t.createTLSProtocolVersion(
				t.routerConfig.DownstreamTLS.MinimumProtocolVersion,
			),
			TlsMaximumProtocolVersion: t.createTLSProtocolVersion(
				t.routerConfig.DownstreamTLS.MaximumProtocolVersion,
			),
			CipherSuites: cipherSuites,
			EcdhCurves:   ecdhCurves,
		},
		AlpnProtocols: []string{constants.ALPNProtocolHTTP2, constants.ALPNProtocolHTTP11},
	}

	downstreamTLSContext := &tlsv3.DownstreamTlsContext{
		CommonTlsContext: commonTLSContext,
	}

	if requireDownstreamClientCA {
		commonTLSContext.ValidationContextType = &tlsv3.CommonTlsContext_ValidationContextSdsSecretConfig{
			ValidationContextSdsSecretConfig: &tlsv3.SdsSecretConfig{
				Name:      SecretNameDownstreamClientCA,
				SdsConfig: sdsConfigSource,
			},
		}
		// Request, never require: a caller with no or a bad certificate must
		// still reach mtls-auth rather than have the connection closed.
		downstreamTLSContext.RequireClientCertificate = wrapperspb.Bool(false)
		// A resumed session presents no client certificate to mtls-auth, so
		// an accepted caller would be refused on its next connection. Every
		// connection runs a full handshake instead.
		downstreamTLSContext.SessionTicketKeysType = &tlsv3.DownstreamTlsContext_DisableStatelessSessionResumption{
			DisableStatelessSessionResumption: true,
		}
		downstreamTLSContext.DisableStatefulSessionResumption = true
	}

	return downstreamTLSContext, nil
}

// downstreamTransportSocket wraps createDownstreamTLSContext in the TLS
// transport socket of an HTTPS filter chain.
func (t *Translator) downstreamTransportSocket(requestClientCertificate bool) (*core.TransportSocket, error) {
	tlsContext, err := t.createDownstreamTLSContext(requestClientCertificate)
	if err != nil {
		return nil, fmt.Errorf("failed to create downstream TLS context: %w", err)
	}
	tlsContextAny, err := anypb.New(tlsContext)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal downstream TLS context: %w", err)
	}
	return &core.TransportSocket{
		Name: "envoy.transport_sockets.tls",
		ConfigType: &core.TransportSocket_TypedConfig{
			TypedConfig: tlsContextAny,
		},
	}, nil
}

func cloneFilters(filters []*listener.Filter) []*listener.Filter {
	out := make([]*listener.Filter, 0, len(filters))
	for _, f := range filters {
		out = append(out, proto.Clone(f).(*listener.Filter))
	}
	return out
}

// Filter chain names of an HTTPS listener that asks only some hostnames for a
// client certificate.
const (
	askingFilterChainName  = "client_certificate_requested"
	defaultFilterChainName = "default"
)

// clientCertMode is which HTTPS connections are asked for a client
// certificate.
type clientCertMode int

const (
	// clientCertOff asks no connection.
	clientCertOff clientCertMode = iota
	// clientCertScoped asks only connections whose SNI is a hostname of an
	// API that attaches mtls-auth.
	clientCertScoped
	// clientCertEverywhere asks every connection.
	clientCertEverywhere
)

func (m clientCertMode) String() string {
	switch m {
	case clientCertScoped:
		return "SCOPED"
	case clientCertEverywhere:
		return "EVERYWHERE"
	default:
		return "OFF"
	}
}

// clientCertRequest is the HTTPS listener's client certificate request.
// serverNames is sorted and set only in clientCertScoped mode.
type clientCertRequest struct {
	mode        clientCertMode
	serverNames []string
}

func (r clientCertRequest) equal(o clientCertRequest) bool {
	return r.mode == o.mode && slices.Equal(r.serverNames, o.serverNames)
}

// clientCertificateRequest decides which HTTPS connections are asked for a
// client certificate.
//
// No connection is asked unless some deployed API attaches mtls-auth and the
// client-CA pool holds at least one certificate. With an empty pool the
// listener names no downstream_client_ca secret, so it never waits on a
// secret that is not served, and mtls-auth denies for lack of a certificate.
//
// With client_certificate_request all_connections, every connection is
// asked. With mtls_hostnames, asking is scoped to the SNI of the hostnames of
// those APIs; every connection is asked instead when one of those APIs is
// served on a default hostname or on one that cannot be matched on SNI, or
// when the pool holds a relay entry, whose front proxy connects on any
// hostname.
//
// A pool that cannot be read fails the translation, as it fails the SDS
// secrets.
func (t *Translator) clientCertificateRequest(configs []*models.StoredConfig) (clientCertRequest, error) {
	off := clientCertRequest{mode: clientCertOff}
	if t.certStore == nil {
		return off, nil
	}

	anyMTLSAuth := false
	scopable := true
	nameSet := make(map[string]struct{})
	for _, cfg := range configs {
		if cfg.DesiredState == models.StateUndeployed || !configAttachesMTLSAuth(cfg) {
			continue
		}
		anyMTLSAuth = true
		names, ok := t.mtlsAuthServerNames(cfg)
		if !ok {
			scopable = false
			continue
		}
		for _, n := range names {
			nameSet[n] = struct{}{}
		}
	}
	if !anyMTLSAuth {
		return off, nil
	}

	bundle, hasRelay, err := t.certStore.GetClientCAPool()
	if err != nil {
		return off, fmt.Errorf("failed to load client-CA pool: %w", err)
	}
	if len(bundle) == 0 {
		return off, nil
	}
	if hasRelay || !scopable || t.routerConfig.DownstreamTLS.AsksAllConnections() {
		return clientCertRequest{mode: clientCertEverywhere}, nil
	}

	names := make([]string, 0, len(nameSet))
	for n := range nameSet {
		names = append(names, n)
	}
	sort.Strings(names)
	return clientCertRequest{mode: clientCertScoped, serverNames: names}, nil
}

// mtlsAuthServerNames returns the SNI server names of every vhost an API
// attaching mtls-auth is served on. ok is false when some vhost cannot be
// matched on SNI.
func (t *Translator) mtlsAuthServerNames(cfg *models.StoredConfig) (names []string, ok bool) {
	restCfg, isRest := cfg.Configuration.(api.RestAPI)
	if !isRest {
		return nil, false
	}
	vhosts := t.config.Router.VHosts
	mainVhosts, sandbox, hasSandbox := config.RestAPIVhosts(restCfg.Spec, vhosts)
	if hasSandbox {
		mainVhosts = append(mainVhosts, sandbox)
	}
	for _, vh := range mainVhosts {
		n, ok := vhosts.ServerName(vh)
		if !ok {
			return nil, false
		}
		names = append(names, n)
	}
	return names, true
}

// logClientCertRequestChange logs the client certificate request of a built
// HTTPS listener when it differs from the previous one.
func (t *Translator) logClientCertRequestChange(log *slog.Logger, req clientCertRequest) {
	if req.equal(t.lastClientCertRequest) {
		return
	}
	t.lastClientCertRequest = req
	log.Info("HTTPS listener client certificate request changed",
		slog.String("mode", req.mode.String()),
		slog.Int("hostname_count", len(req.serverNames)),
		slog.String("client_certificate_request", t.routerConfig.DownstreamTLS.ClientCertificateRequest))
}

// configAttachesMTLSAuth reports whether cfg's RestAPI representation
// attaches mtls-auth at API level or on any operation. A config that is not
// an api.RestAPI never matches.
func configAttachesMTLSAuth(cfg *models.StoredConfig) bool {
	restCfg, ok := cfg.Configuration.(api.RestAPI)
	if !ok {
		return false
	}
	if policiesAttachMTLSAuth(restCfg.Spec.Policies) {
		return true
	}
	for _, op := range restCfg.Spec.Operations {
		if policiesAttachMTLSAuth(op.Policies) {
			return true
		}
	}
	return false
}

func policiesAttachMTLSAuth(policies *[]api.Policy) bool {
	if policies == nil {
		return false
	}
	for _, p := range *policies {
		if p.Name == config.MtlsAuthPolicyName {
			return true
		}
	}
	return false
}

// xfccHeaderName is the forwarded-client-certificate header Envoy sets on the
// HTTP and HTTPS listeners.
const xfccHeaderName = "x-forwarded-client-cert"

// stripClientCertificateHeaders removes both certificate-bearing headers
// before the backend of a route whose policy chain never evaluates them:
// Envoy's forwarded-certificate header and the operator-named header a front
// proxy relays a certificate in.
func (t *Translator) stripClientCertificateHeaders(r *route.Route) {
	r.RequestHeadersToRemove = append(r.RequestHeadersToRemove, xfccHeaderName)
	if name := t.routerConfig.DownstreamTLS.ClientCertificateHeader.Name; name != "" {
		r.RequestHeadersToRemove = append(r.RequestHeadersToRemove, strings.ToLower(name))
	}
}

// chainCountsBudgetsAsProvider reports whether a route's chain holds the AI cost system
// policy in its provider role: the route an LLM provider is called from.
func chainCountsBudgetsAsProvider(chain *models.PolicyChain) bool {
	if chain == nil {
		return false
	}
	for _, p := range chain.Policies {
		if p.Name == constants.AI_COST_SYSTEM_POLICY_NAME && p.Params["role"] == "provider" {
			return true
		}
	}
	return false
}

// chainAttachesMTLSAuth reports whether a route's policy chain contains
// mtls-auth. A nil chain does not.
func chainAttachesMTLSAuth(chain *models.PolicyChain) bool {
	if chain == nil {
		return false
	}
	for _, p := range chain.Policies {
		if p.Name == config.MtlsAuthPolicyName {
			return true
		}
	}
	return false
}

// createTLSProtocolVersion converts string TLS version to Envoy TLS version enum
func (t *Translator) createTLSProtocolVersion(version string) tlsv3.TlsParameters_TlsProtocol {
	switch strings.ToUpper(version) {
	case constants.TLSVersion10:
		return tlsv3.TlsParameters_TLSv1_0
	case constants.TLSVersion11:
		return tlsv3.TlsParameters_TLSv1_1
	case constants.TLSVersion12:
		return tlsv3.TlsParameters_TLSv1_2
	case constants.TLSVersion13:
		return tlsv3.TlsParameters_TLSv1_3
	default:
		return tlsv3.TlsParameters_TLS_AUTO
	}
}

// parseCipherSuites splits and trims a comma-separated string into an array.
// Used for both cipher suite lists and ECDH curve lists.
func (t *Translator) parseCipherSuites(ciphers string) []string {
	if ciphers == "" {
		return nil
	}
	ciphersList := strings.Split(ciphers, constants.CipherSuiteSeparator)
	for i := range ciphersList {
		ciphersList[i] = strings.TrimSpace(ciphersList[i])
	}
	return ciphersList
}

// processEndpoint creates locality load endpoints for the given upstream URL and returns both
// endpoints and transport socket match if TLS is enabled. tlsOpts/validationSecretName carry a
// cluster's mTLS wiring; pass nil/"" for a cluster that does not honour tls blocks.
func (t *Translator) processEndpoint(
	upstreamURL *url.URL,
	upstreamCerts map[string][]byte,
	tlsOpts *models.UpstreamTLS,
	validationSecretName string,
) ([]*endpoint.LocalityLbEndpoints, *cluster.Cluster_TransportSocketMatch, error) {
	port := constants.HTTPDefaultPort
	if upstreamURL.Scheme == constants.SchemeHTTPS {
		port = constants.HTTPSDefaultPort
	}
	if upstreamURL.Port() != "" {
		var parsedPort uint32
		if _, err := fmt.Sscanf(upstreamURL.Port(), "%d", &parsedPort); err == nil {
			port = parsedPort
		}
	}

	localityLbEndpoints := &endpoint.LocalityLbEndpoints{
		LbEndpoints: []*endpoint.LbEndpoint{{
			HostIdentifier: &endpoint.LbEndpoint_Endpoint{
				Endpoint: &endpoint.Endpoint{
					Address: &core.Address{
						Address: &core.Address_SocketAddress{
							SocketAddress: &core.SocketAddress{
								Protocol: core.SocketAddress_TCP,
								Address:  upstreamURL.Hostname(),
								PortSpecifier: &core.SocketAddress_PortValue{
									PortValue: port,
								},
							},
						},
					},
				},
			},
		}},
	}
	localityLbEndpoints.LbEndpoints[0].GetEndpoint().Hostname =
		endpointAuthority(upstreamURL.Hostname(), port, upstreamURL.Scheme == constants.SchemeHTTPS)

	setEndpointPeerHostname(localityLbEndpoints.LbEndpoints[0], upstreamURL.Hostname())

	if upstreamURL.Scheme == constants.SchemeHTTPS {
		var epCert []byte
		if cert, found := upstreamCerts[upstreamURL.String()]; found {
			epCert = cert
		} else if defaultCerts, found := upstreamCerts[constants.DefaultCertificateKey]; found {
			epCert = defaultCerts
		}

		upstreamtlsContext, err := t.createUpstreamTLSContext(epCert, upstreamURL.Hostname(), tlsOpts, validationSecretName)
		if err != nil {
			return nil, nil, fmt.Errorf("endpoint %q: %w", upstreamURL.Hostname(), err)
		}
		marshalledTLSContext, err := anypb.New(upstreamtlsContext)
		if err != nil {
			t.logger.Error("internal Error while marshalling the upstream TLS Context", slog.Any("error", err))
			return []*endpoint.LocalityLbEndpoints{localityLbEndpoints}, nil, nil
		}

		// Create transport socket match with a unique identifier
		// We use index 0 since we're dealing with a single endpoint
		matchID := constants.DefaultMatchID
		transportSocketMatch := &cluster.Cluster_TransportSocketMatch{
			// Name format: ts0 (transport socket + match ID)
			Name: constants.TransportSocketPrefix + matchID,
			Match: &structpb.Struct{
				Fields: map[string]*structpb.Value{
					// The lb_id field is used to match the endpoint with its transport socket
					constants.LoadBalancerIDKey: structpb.NewStringValue(matchID),
				},
			},
			TransportSocket: &core.TransportSocket{
				Name: constants.EnvoyTLSTransportSocket,
				ConfigType: &core.TransportSocket_TypedConfig{
					TypedConfig: marshalledTLSContext,
				},
			},
		}

		// Set metadata for transport socket matching
		// This metadata links the endpoint to its transport socket configuration
		setEndpointTransportSocketMatchID(localityLbEndpoints.LbEndpoints[0], matchID)

		return []*endpoint.LocalityLbEndpoints{localityLbEndpoints}, transportSocketMatch, nil
	}

	return []*endpoint.LocalityLbEndpoints{localityLbEndpoints}, nil, nil
}

// pathToRegex converts a path with parameters to a regex pattern
// Converts paths like /weather/v1.0/{country_code}/{city} to ^/weather/v1\.0/[^/]+/[^/]+$
// Special characters (like dots in version) are escaped, but {params} become [^/]+ patterns
func (t *Translator) pathToRegex(path string) string {
	// First, escape all special regex characters to handle literals like dots in versions
	regex := regexp.QuoteMeta(path)

	// Now replace escaped parameter placeholders \{paramName\} with [^/]+ pattern
	// After QuoteMeta, {param} becomes \{param\}, so we need to replace those
	for strings.Contains(regex, "\\{") {
		start := strings.Index(regex, "\\{")
		end := strings.Index(regex, "\\}")
		if end > start {
			// Replace \{paramName\} with [^/]+ (matches one or more non-slash chars)
			regex = regex[:start] + "[^/]+" + regex[end+2:]
		} else {
			break
		}
	}

	// Anchor the regex to match the entire path
	return "^" + regex + "$"
}

// sanitizeClusterName creates a valid cluster name from a hostname and scheme
func (t *Translator) sanitizeClusterName(hostname, scheme string) string {
	name := strings.ReplaceAll(hostname, ".", "_")
	name = strings.ReplaceAll(name, ":", "_")
	// Include scheme to differentiate HTTP and HTTPS clusters for the same host
	return "cluster_" + scheme + "_" + name
}

// sanitizeUpstreamDefinitionName sanitizes an upstream definition name for use in Envoy cluster names.
// Envoy cluster names cannot contain dots or colons.
func sanitizeUpstreamDefinitionName(name string) string {
	sanitized := strings.ReplaceAll(name, ".", "_")
	sanitized = strings.ReplaceAll(sanitized, ":", "_")
	return sanitized
}

// createAccessLogConfig builds the router's access log sinks. Two independent
// consumers can each require a sink, so this is called whenever *either* is
// active (see the call site in createHTTPConnectionManager):
//
//   - router.access_logs.enabled — the operator-facing stdout log line
//   - the collector (analytics / traffic logging) — the gRPC ALS stream, which is
//     the only thing that feeds the policy-engine's analytics pipeline
//
// The two must stay decoupled: turning off the stdout log line is a log-formatting
// choice and must not silently starve traffic logging and analytics of their only
// data source.
//
// Both sinks suppress the reserved `/_gateway-health` prefix (see
// buildReservedHealthPathAccessLogFilter), so kubernetes readiness/liveness probes
// never reach either the operator's stdout log or the collector's analytics stream.
func (t *Translator) createAccessLogConfig() ([]*accesslog.AccessLog, error) {
	var accessLogs []*accesslog.AccessLog

	if t.routerConfig.AccessLogs.Enabled {
		fileAccessLog, err := t.createFileAccessLog()
		if err != nil {
			return nil, err
		}
		accessLogs = append(accessLogs, fileAccessLog)
	}

	// If the collector is active, create the gRPC access log config and append to existing access logs.
	// The failure is fatal rather than a warning: ALS is the collector's only data
	// source, so continuing without it would push a listener that silently reports
	// nothing to traffic logging and analytics while both are enabled in config.
	if t.config.IsCollectorEnabled() {
		t.logger.Info("Creating gRPC access log configuration")
		grpcAccessLog, err := t.createGRPCAccessLog()
		if err != nil {
			return nil, fmt.Errorf("failed to create gRPC access log config: %w", err)
		}
		accessLogs = append(accessLogs, grpcAccessLog)
	}

	return accessLogs, nil
}

// createFileAccessLog creates the stdout access log sink based on the configured
// format (JSON or text). The sink suppresses the reserved `/_gateway-health`
// prefix so kubernetes readiness/liveness probes never reach the operator's log.
func (t *Translator) createFileAccessLog() (*accesslog.AccessLog, error) {
	var fileAccessLog *fileaccesslog.FileAccessLog

	if t.routerConfig.AccessLogs.Format == "json" {
		// Use JSON log format fields from config
		jsonFormat := t.routerConfig.AccessLogs.JSONFields
		if len(jsonFormat) == 0 {
			return nil, fmt.Errorf("json_fields not configured in access log config")
		}

		// Convert to structpb.Struct
		jsonStruct, err := structpb.NewStruct(convertToInterface(jsonFormat))
		if err != nil {
			return nil, fmt.Errorf("failed to create json struct: %w", err)
		}

		fileAccessLog = &fileaccesslog.FileAccessLog{
			Path: "/dev/stdout",
			AccessLogFormat: &fileaccesslog.FileAccessLog_LogFormat{
				LogFormat: &core.SubstitutionFormatString{
					Format: &core.SubstitutionFormatString_JsonFormat{
						JsonFormat: jsonStruct,
					},
				},
			},
		}
	} else {
		// Use text format from config
		textFormat := t.routerConfig.AccessLogs.TextFormat
		if textFormat == "" {
			return nil, fmt.Errorf("text_format not configured in access log config")
		}

		fileAccessLog = &fileaccesslog.FileAccessLog{
			Path: "/dev/stdout",
			AccessLogFormat: &fileaccesslog.FileAccessLog_LogFormat{
				LogFormat: &core.SubstitutionFormatString{
					Format: &core.SubstitutionFormatString_TextFormatSource{
						TextFormatSource: &core.DataSource{
							Specifier: &core.DataSource_InlineString{
								InlineString: textFormat,
							},
						},
					},
				},
			},
		}
	}

	// Marshal to Any
	fileAccessLogAny, err := anypb.New(fileAccessLog)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal access log config: %w", err)
	}

	return &accesslog.AccessLog{
		Name:   "envoy.access_loggers.file",
		Filter: buildReservedHealthPathAccessLogFilter(), // same suppression as the ALS sink
		ConfigType: &accesslog.AccessLog_TypedConfig{
			TypedConfig: fileAccessLogAny,
		},
	}, nil
}

// createGRPCAccessLog creates a gRPC access log configuration for the gateway controller
func (t *Translator) createGRPCAccessLog() (*accesslog.AccessLog, error) {
	grpcConfig := t.config.Collector.Server
	bufferSizeBytes, err := checkedUInt32FromPositiveInt("collector.server.buffer_size_bytes", grpcConfig.BufferSizeBytes)
	if err != nil {
		return nil, err
	}

	httpGrpcAccessLog := &grpc_accesslogv3.HttpGrpcAccessLogConfig{
		CommonConfig: &grpc_accesslogv3.CommonGrpcAccessLogConfig{
			TransportApiVersion: corev3.ApiVersion_V3,
			LogName:             constants.DefaultALSLogName,
			BufferFlushInterval: durationpb.New(time.Duration(grpcConfig.BufferFlushInterval)),
			BufferSizeBytes:     wrapperspb.UInt32(bufferSizeBytes),
			GrpcService: &corev3.GrpcService{
				TargetSpecifier: &corev3.GrpcService_EnvoyGrpc_{
					EnvoyGrpc: &corev3.GrpcService_EnvoyGrpc{
						ClusterName: constants.GRPCAccessLogClusterName,
					},
				},
				Timeout: durationpb.New(time.Duration(grpcConfig.GRPCRequestTimeout)),
			},
		},
		// populates HTTPResponseProperties.ResponseHeaders
		// so responseContentType can resolve for a request that matched no route and
		// therefore never reached the policy chain.
		AdditionalResponseHeadersToLog: []string{"content-type"},
	}

	grpcAccessLogAny, err := anypb.New(httpGrpcAccessLog)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal gRPC access log config: %w", err)
	}

	return &accesslog.AccessLog{
		Name:   "envoy.access_loggers.http_grpc",
		Filter: buildAccessLogFilter(t.config.Collector.IgnorePathPrefixes),
		ConfigType: &accesslog.AccessLog_TypedConfig{
			TypedConfig: grpcAccessLogAny,
		},
	}, nil
}

func buildAccessLogFilter(prefixes []string) *accesslog.AccessLogFilter {
	filters := []*accesslog.AccessLogFilter{buildReservedHealthPathAccessLogFilter()}
	if userFilter := buildIgnorePathsAccessLogFilter(prefixes); userFilter != nil {
		filters = append(filters, userFilter)
	}
	if len(filters) == 1 {
		return filters[0]
	}
	return &accesslog.AccessLogFilter{
		FilterSpecifier: &accesslog.AccessLogFilter_AndFilter{
			AndFilter: &accesslog.AndFilter{Filters: filters},
		},
	}
}

const envoyPathPseudoHeader = ":path"

func buildReservedHealthPathAccessLogFilter() *accesslog.AccessLogFilter {
	return headerPrefixFilter(envoyPathPseudoHeader, constants.GatewayHealthPathPrefix, true)
}

// envoyOriginalPathHeader is the header Envoy's router sets to the pre-rewrite,
// client-facing path whenever a route applies a path rewrite (PrefixRewrite/
// RegexRewrite) — which every proxied API route in this gateway does, for
// context-path stripping. buildIgnorePathsAccessLogFilter matches against this
// header rather than :path so that collector.ignore_path_prefixes is evaluated
// against what the client actually called, not the rewritten backend path.
const envoyOriginalPathHeader = "x-envoy-original-path"

// buildIgnorePathsAccessLogFilter builds an Envoy AccessLogFilter that suppresses
// the ALS access-log entry entirely for requests whose client-facing path matches
// one of the configured prefixes, so the policy-engine never receives them (no
// analytics event, no traffic-log line). Returns nil (no filter, log everything)
// when no usable prefixes are configured.
func buildIgnorePathsAccessLogFilter(prefixes []string) *accesslog.AccessLogFilter {
	filters := make([]*accesslog.AccessLogFilter, 0, len(prefixes))
	for _, prefix := range prefixes {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" {
			continue
		}
		filters = append(filters, notEffectivelyMatchesPrefix(prefix))
	}
	switch len(filters) {
	case 0:
		return nil
	case 1:
		return filters[0]
	default:
		return &accesslog.AccessLogFilter{
			FilterSpecifier: &accesslog.AccessLogFilter_AndFilter{
				AndFilter: &accesslog.AndFilter{Filters: filters},
			},
		}
	}
}

// notEffectivelyMatchesPrefix builds the per-prefix filter: OR(origAbsent,
// origDoesNotMatch) — i.e. suppress the log entry (filter evaluates false) only
// when x-envoy-original-path is present AND matches the prefix; log (filter
// evaluates true) in every other case, including when the header is absent
// entirely. There is deliberately no fallback to matching bare :path: without
// the original-path header we cannot distinguish a route that genuinely never
// rewrites (where :path is the real client path) from an upstream/backend path
// that merely happens to share the prefix, so we always log rather than risk a
// false-positive suppression of legitimate traffic.
func notEffectivelyMatchesPrefix(prefix string) *accesslog.AccessLogFilter {
	origAbsent := headerPresentFilter(envoyOriginalPathHeader, false)
	origDoesNotMatch := headerPrefixFilter(envoyOriginalPathHeader, prefix, true)
	return &accesslog.AccessLogFilter{
		FilterSpecifier: &accesslog.AccessLogFilter_OrFilter{
			OrFilter: &accesslog.OrFilter{
				Filters: []*accesslog.AccessLogFilter{origAbsent, origDoesNotMatch},
			},
		},
	}
}

// headerPrefixFilter builds an AccessLogFilter matching (or, when invert is
// true, not matching) a header's value against a prefix.
func headerPrefixFilter(headerName, prefix string, invert bool) *accesslog.AccessLogFilter {
	return &accesslog.AccessLogFilter{
		FilterSpecifier: &accesslog.AccessLogFilter_HeaderFilter{
			HeaderFilter: &accesslog.HeaderFilter{
				Header: &route.HeaderMatcher{
					Name:                 headerName,
					InvertMatch:          invert,
					HeaderMatchSpecifier: &route.HeaderMatcher_PrefixMatch{PrefixMatch: prefix},
				},
			},
		},
	}
}

// headerPresentFilter builds an AccessLogFilter matching whether a header is
// present (present=true) or absent (present=false).
func headerPresentFilter(headerName string, present bool) *accesslog.AccessLogFilter {
	return &accesslog.AccessLogFilter{
		FilterSpecifier: &accesslog.AccessLogFilter_HeaderFilter{
			HeaderFilter: &accesslog.HeaderFilter{
				Header: &route.HeaderMatcher{
					Name:                 headerName,
					HeaderMatchSpecifier: &route.HeaderMatcher_PresentMatch{PresentMatch: present},
				},
			},
		},
	}
}

// createTracingConfig creates tracing configuration for HCM if tracing is enabled
func (t *Translator) createTracingConfig() (*hcm.HttpConnectionManager_Tracing, error) {
	// Return nil if tracing is not enabled
	if !t.config.TracingConfig.Enabled {
		return nil, nil
	}

	// Determine service name with fallback
	serviceName := t.config.Router.TracingServiceName
	if serviceName == "" {
		serviceName = "envoy-gateway"
	}

	// Determine sampling rate - convert from 0.0-1.0 to 0.0-100.0 (Envoy percentage)
	samplingRate := t.config.TracingConfig.SamplingRate
	if samplingRate <= 0.0 {
		samplingRate = 1.0 // Default to 100% sampling
	}
	samplingPercentage := samplingRate * 100.0

	resourceDetectors, err := t.createOTelResourceDetectors()
	if err != nil {
		return nil, err
	}

	// Create OpenTelemetry tracing configuration
	otelConfig := &tracev3.OpenTelemetryConfig{
		ServiceName:       serviceName,
		ResourceDetectors: resourceDetectors,
	}
	if t.otelOverHTTP() {
		// The cluster carries the address; Envoy takes the request's authority and
		// path from the URI.
		_, host, port := t.otelCollectorEndpoint()
		otelConfig.HttpService = &core.HttpService{
			HttpUri: &core.HttpUri{
				Uri:              fmt.Sprintf("http://%s/v1/traces", net.JoinHostPort(host, strconv.FormatUint(uint64(port), 10))),
				HttpUpstreamType: &core.HttpUri_Cluster{Cluster: OTELCollectorClusterName},
				Timeout:          durationpb.New(5 * time.Second),
			},
		}
	} else {
		otelConfig.GrpcService = &core.GrpcService{
			TargetSpecifier: &core.GrpcService_EnvoyGrpc_{
				EnvoyGrpc: &core.GrpcService_EnvoyGrpc{
					ClusterName: OTELCollectorClusterName,
				},
			},
		}
	}

	// Marshal to Any
	otelConfigAny, err := anypb.New(otelConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal OpenTelemetry config: %w", err)
	}

	// Tracing essentials for Datadog Dependencies:
	// 1) spawn_upstream_span → CLIENT child span for the upstream call
	// 2) peer.service → backend hostname Datadog can aggregate as a peer
	tracingConfig := &hcm.HttpConnectionManager_Tracing{
		Provider: &tracev3.Tracing_Http{
			Name: "envoy.tracers.opentelemetry",
			ConfigType: &tracev3.Tracing_Http_TypedConfig{
				TypedConfig: otelConfigAny,
			},
		},
		SpawnUpstreamSpan: wrapperspb.Bool(true),
		RandomSampling: &typev3.Percent{
			Value: samplingPercentage,
		},
		CustomTags: createTracingCustomTags(),
	}

	t.logger.Info("Tracing configuration created",
		slog.String("service_name", serviceName),
		slog.Float64("sampling_rate", samplingRate),
		slog.String("protocol", t.config.TracingConfig.Protocol),
		slog.String("collector_cluster", OTELCollectorClusterName))

	return tracingConfig, nil
}

// createOTelResourceDetectors builds the resource detectors attached to Envoy's
// OpenTelemetry tracer, in the order Envoy merges them (later detectors win).
//
// The environment detector comes first: it reads OTEL_RESOURCE_ATTRIBUTES from the
// Envoy process and contributes nothing when the variable is unset. The static
// detector comes second, so attributes configured explicitly under
// [tracing.resource_attributes] take precedence over ambient environment values.
// The policy-engine applies the same precedence to its own spans, keeping the two
// components' resource attributes consistent.
func (t *Translator) createOTelResourceDetectors() ([]*core.TypedExtensionConfig, error) {
	envDetector, err := createOTelEnvironmentResourceDetector()
	if err != nil {
		return nil, fmt.Errorf("failed to create environment resource detector: %w", err)
	}
	detectors := []*core.TypedExtensionConfig{envDetector}

	attributes := t.config.TracingConfig.ResourceAttributes
	if len(attributes) == 0 {
		return detectors, nil
	}

	staticDetector, err := createOTelStaticResourceDetector(attributes)
	if err != nil {
		return nil, fmt.Errorf("failed to create static resource detector: %w", err)
	}
	return append(detectors, staticDetector), nil
}

func createOTelEnvironmentResourceDetector() (*core.TypedExtensionConfig, error) {
	envDetectorConfig := &otelresourcedetectorsv3.EnvironmentResourceDetectorConfig{}
	envDetectorAny, err := anypb.New(envDetectorConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal environment resource detector config: %w", err)
	}

	return &core.TypedExtensionConfig{
		Name:        "envoy.tracers.opentelemetry.resource_detectors.environment",
		TypedConfig: envDetectorAny,
	}, nil
}

func createOTelStaticResourceDetector(attributes map[string]string) (*core.TypedExtensionConfig, error) {
	staticDetectorConfig := &otelresourcedetectorsv3.StaticConfigResourceDetectorConfig{
		Attributes: maps.Clone(attributes),
	}
	staticDetectorAny, err := anypb.New(staticDetectorConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal static resource detector config: %w", err)
	}

	return &core.TypedExtensionConfig{
		Name:        "envoy.tracers.opentelemetry.resource_detectors.static_config",
		TypedConfig: staticDetectorAny,
	}, nil
}

// createTracingCustomTags builds the HCM-level tracing custom tags:
//
//   - peer.service: a standard OTel semantic-convention attribute identifying the
//     upstream dependency. The value comes from the selected upstream host's metadata
//     rather than the Host header, so it stays correct for upstreams configured with
//     hostRewrite: manual.
//   - http.route: the route's path template (e.g. "/reading-list/v1.0/{id}"), read from
//     route metadata set by setRouteHTTPRoute. This is the standard OTel semantic
//     convention attribute for the matched route template, distinct from http.url/
//     http.target which carry the concrete request path. APM backends commonly derive a
//     span's display name/resource from "<http.method> <http.route>" and fall back to the
//     bare method when http.route is absent. Sourced from route (not host) metadata,
//     since the path template is a property of the matched route, not the selected
//     upstream endpoint.
func createTracingCustomTags() []*tracingv3.CustomTag {
	return []*tracingv3.CustomTag{
		{
			Tag: "peer.service",
			Type: &tracingv3.CustomTag_Metadata_{
				Metadata: &tracingv3.CustomTag_Metadata{
					Kind: &metadatav3.MetadataKind{
						Kind: &metadatav3.MetadataKind_Host_{
							Host: &metadatav3.MetadataKind_Host{},
						},
					},
					MetadataKey: &metadatav3.MetadataKey{
						Key: envoyLBMetadataNamespace,
						Path: []*metadatav3.MetadataKey_PathSegment{
							{
								Segment: &metadatav3.MetadataKey_PathSegment_Key{
									Key: envoyLBHostnameMetadataKey,
								},
							},
						},
					},
				},
			},
		},
		{
			Tag: envoyRouteHTTPRouteKey,
			Type: &tracingv3.CustomTag_Metadata_{
				Metadata: &tracingv3.CustomTag_Metadata{
					Kind: &metadatav3.MetadataKind{
						Kind: &metadatav3.MetadataKind_Route_{
							Route: &metadatav3.MetadataKind_Route{},
						},
					},
					MetadataKey: &metadatav3.MetadataKey{
						Key: envoyRouteMetadataNamespace,
						Path: []*metadatav3.MetadataKey_PathSegment{
							{
								Segment: &metadatav3.MetadataKey_PathSegment_Key{
									Key: envoyRouteHTTPRouteKey,
								},
							},
						},
					},
				},
			},
		},
	}
}

// ensureFilterMetadata returns lbEndpoint's FilterMetadata map, allocating Metadata/
// FilterMetadata on demand. Every filter-metadata writer goes through this helper so no
// writer depends on another having run first or on call ordering within a single endpoint.
func ensureFilterMetadata(lbEndpoint *endpoint.LbEndpoint) map[string]*structpb.Struct {
	if lbEndpoint.Metadata == nil {
		lbEndpoint.Metadata = &core.Metadata{}
	}
	if lbEndpoint.Metadata.FilterMetadata == nil {
		lbEndpoint.Metadata.FilterMetadata = map[string]*structpb.Struct{}
	}
	return lbEndpoint.Metadata.FilterMetadata
}

// setEndpointPeerHostname stamps the upstream hostname on an endpoint under the envoy.lb
// namespace so the peer.service custom tag (createTracingCustomTags) can read it
// as the upstream CLIENT span's peer identity. Routing is unaffected. Applies to both plaintext
// and TLS endpoints — peer.service tracing doesn't depend on transport security. A nil endpoint
// or empty hostname is a no-op, checked before any allocation, so an endpoint that genuinely has
// no resolvable hostname doesn't gain an empty Metadata shell.
func setEndpointPeerHostname(lbEndpoint *endpoint.LbEndpoint, hostname string) {
	if lbEndpoint == nil || hostname == "" {
		return
	}

	ensureFilterMetadata(lbEndpoint)[envoyLBMetadataNamespace] = &structpb.Struct{
		Fields: map[string]*structpb.Value{
			envoyLBHostnameMetadataKey: structpb.NewStringValue(hostname),
		},
	}
}

// ensureRouteFilterMetadata returns route r's FilterMetadata map, allocating Metadata/
// FilterMetadata on demand — mirrors ensureFilterMetadata but for routes rather than
// endpoints, so multiple writers (e.g. createRoutePerTopic's own metadata block and
// setRouteHTTPRoute) can populate the same route without depending on call order.
func ensureRouteFilterMetadata(r *route.Route) map[string]*structpb.Struct {
	if r.Metadata == nil {
		r.Metadata = &core.Metadata{}
	}
	if r.Metadata.FilterMetadata == nil {
		r.Metadata.FilterMetadata = map[string]*structpb.Struct{}
	}
	return r.Metadata.FilterMetadata
}

// setRouteHTTPRoute records the route's path template under wso2.route/http.route so the
// HCM tracing custom tag (see createTracingCustomTags) can surface it as the OTel
// http.route attribute — the standard semantic-convention attribute for the matched
// route template, as distinct from the concrete request path. Without it, APM backends
// that key a span's display name/resource off "<http.method> <http.route>" fall back to
// the bare method. A nil route or empty template is a no-op, so a route with nothing to
// report doesn't gain an empty Metadata shell. Merges into any existing wso2.route
// namespace struct rather than overwriting it, so this can run regardless of whether a
// caller (e.g. createRoutePerTopic) already wrote other keys under the same namespace.
func setRouteHTTPRoute(r *route.Route, pathTemplate string) {
	if r == nil || pathTemplate == "" {
		return
	}

	filterMetadata := ensureRouteFilterMetadata(r)
	routeMeta := filterMetadata[envoyRouteMetadataNamespace]
	if routeMeta == nil {
		routeMeta = &structpb.Struct{Fields: map[string]*structpb.Value{}}
		filterMetadata[envoyRouteMetadataNamespace] = routeMeta
	} else if routeMeta.Fields == nil {
		routeMeta.Fields = map[string]*structpb.Value{}
	}
	routeMeta.Fields[envoyRouteHTTPRouteKey] = structpb.NewStringValue(pathTemplate)
}

// setEndpointTransportSocketMatchID tags an endpoint with the lb_id its Cluster_
// TransportSocketMatch was registered under, so Envoy selects the matching per-endpoint TLS
// transport socket. Shared by the single-endpoint (processEndpoint) and weighted
// (createWeightedCluster) cluster-building paths.
func setEndpointTransportSocketMatchID(lbEndpoint *endpoint.LbEndpoint, matchID string) {
	if lbEndpoint == nil {
		return
	}

	ensureFilterMetadata(lbEndpoint)[constants.TransportSocketMatchKey] = &structpb.Struct{
		Fields: map[string]*structpb.Value{
			constants.LoadBalancerIDKey: structpb.NewStringValue(matchID),
		},
	}
}

// convertToInterface converts map[string]string to map[string]interface{} for structpb
func convertToInterface(m map[string]string) map[string]interface{} {
	result := make(map[string]interface{})
	for k, v := range m {
		result[k] = v
	}
	return result
}

// createLuaFilter creates an Envoy lua filter for request transformation
func (t *Translator) createLuaFilter() (*hcm.HttpFilter, error) {
	luaScriptPath := strings.TrimSpace(t.routerConfig.Lua.RequestTransformation.ScriptPath)
	if luaScriptPath == "" {
		luaScriptPath = strings.TrimSpace(t.routerConfig.LuaScriptPath)
	}
	if luaScriptPath == "" {
		luaScriptPath = config.DefaultLuaScriptPath
	}

	scriptBytes, err := os.ReadFile(luaScriptPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read lua script from %s: %w", luaScriptPath, err)
	}

	script := strings.TrimSpace(string(scriptBytes))
	if script == "" {
		return nil, fmt.Errorf("lua script at %s is empty", luaScriptPath)
	}

	luaConfig := &luav3.Lua{
		InlineCode:      string(scriptBytes),
		ClearRouteCache: wrapperspb.Bool(false),
	}

	luaAny, err := anypb.New(luaConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal lua config: %w", err)
	}

	return &hcm.HttpFilter{
		Name: constants.LuaFilterName,
		ConfigType: &hcm.HttpFilter_TypedConfig{
			TypedConfig: luaAny,
		},
	}, nil
}

// createRBACFilter returns the RBAC HTTP filter with no rules, disabled by default. With no
// rules it would enforce nothing, so Envoy creates it only on routes that enable it with
// per-route RBAC config (the gateway health routes); every other request skips it.
func createRBACFilter() (*hcm.HttpFilter, error) {
	rbacAny, err := anypb.New(&rbacv3.RBAC{})
	if err != nil {
		return nil, err
	}
	return &hcm.HttpFilter{
		Name:       constants.RBACFilterName,
		ConfigType: &hcm.HttpFilter_TypedConfig{TypedConfig: rbacAny},
		Disabled:   true,
	}, nil
}

// createExtProcFilter creates an Envoy ext_proc filter for policy engine integration
func (t *Translator) createExtProcFilter() (*hcm.HttpFilter, error) {
	policyEngine := t.routerConfig.PolicyEngine

	// Create ext_proc configuration
	// RouteCacheAction is set to DEFAULT so ext_proc can control ClearRouteCache per-request
	extProcConfig := &extproc.ExternalProcessor{
		GrpcService: &core.GrpcService{
			TargetSpecifier: &core.GrpcService_EnvoyGrpc_{
				EnvoyGrpc: &core.GrpcService_EnvoyGrpc{
					ClusterName: constants.PolicyEngineClusterName,
				},
			},
			Timeout: durationpb.New(time.Duration(policyEngine.TimeoutMs) * time.Millisecond),
		},
		// Always fail closed: if the policy engine fails, the request must not reach the upstream.
		FailureModeAllow: false,
		RouteCacheAction: extproc.ExternalProcessor_DEFAULT,
		// Always allow mode override: the policy engine sets the per-request body mode
		// (skip/buffered/streamed); without this Envoy would ignore it and never send bodies.
		AllowModeOverride: true,
		RequestAttributes: []string{
			constants.ExtProcRequestAttributeRouteName,
			constants.ExtProcRequestAttributeConnectionMTLS,
			constants.ExtProcRequestAttributeConnectionPeerCertificate,
			constants.ExtProcRequestAttributeConnectionPeerCertificateDigest,
			constants.ExtProcRequestAttributeConnectionSubjectPeerCertificate,
			constants.ExtProcRequestAttributeConnectionURISANPeerCertificate,
			constants.ExtProcRequestAttributeConnectionDNSSANPeerCertificate,
			constants.ExtProcRequestAttributeConnectionTLSVersion,
			constants.ExtProcRequestAttributeConnectionRequestedServerName,
			constants.ExtProcRequestAttributeConnectionPeerCertificateValid,
		},
		// Response attributes tell the engine WHO produced an error response. Without
		// them a backend's own 503 and the router's "no healthy upstream" 503 are
		// indistinguishable, so error handling can only approximate the split with a
		// status threshold.
		ResponseAttributes: []string{constants.ExtProcResponseAttributeCodeDetails},
		ProcessingMode: &extproc.ProcessingMode{
			RequestHeaderMode: extproc.ProcessingMode_SEND,
		},
		MessageTimeout: durationpb.New(time.Duration(policyEngine.MessageTimeoutMs) * time.Millisecond),
		MutationRules: &mutationrules.HeaderMutationRules{
			DisallowSystem:  wrapperspb.Bool(false),
			DisallowIsError: wrapperspb.Bool(true),
		},
		MetadataOptions: &extproc.MetadataOptions{
			ReceivingNamespaces: &extproc.MetadataOptions_MetadataNamespaces{
				Untyped: []string{constants.ExtProcMetadataNamespace},
			},
			ForwardingNamespaces: &extproc.MetadataOptions_MetadataNamespaces{
				Untyped: []string{constants.ExtProcMetadataNamespace},
			},
		},
	}

	// Marshal to Any
	extProcAny, err := anypb.New(extProcConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal ext_proc config: %w", err)
	}

	return &hcm.HttpFilter{
		Name: constants.ExtProcFilterName,
		ConfigType: &hcm.HttpFilter_TypedConfig{
			TypedConfig: extProcAny,
		},
	}, nil
}

// resolveUpstreamDefinition finds an upstream definition by its reference name
// Returns the upstream definition and error if not found
func resolveUpstreamDefinition(ref string, definitions *[]api.UpstreamDefinition) (*api.UpstreamDefinition, error) {
	if definitions == nil {
		return nil, fmt.Errorf("upstream definition '%s' not found: no definitions provided", ref)
	}

	for _, def := range *definitions {
		if def.Name == ref {
			return &def, nil
		}
	}

	return nil, fmt.Errorf("upstream definition '%s' not found", ref)
}

// parseTimeout parses a duration string (e.g., "30s", "1m", "500ms") and returns a time.Duration.
// Returns nil if the input is nil or empty.
func parseTimeout(timeoutStr *string) (*time.Duration, error) {
	if timeoutStr == nil || strings.TrimSpace(*timeoutStr) == "" {
		return nil, nil
	}

	duration, err := time.ParseDuration(strings.TrimSpace(*timeoutStr))
	if err != nil {
		return nil, fmt.Errorf("invalid timeout format: %w", err)
	}

	if duration <= 0 {
		return nil, fmt.Errorf("timeout must be positive, got: %v", duration)
	}

	return &duration, nil
}

// parseDurationAllowZero parses a duration string (e.g. "15s", "0s") into a *time.Duration.
// Unlike parseTimeout it accepts zero ("0s" means the timeout is explicitly disabled). The format
// is enforced against constants.ResilienceDurationPattern so this downstream parser stays
// consistent with the CRD admission controller and the management-API validator: compound
// ("1h30m"), negative ("-30s"), and unitless ("0") values are rejected. Returns nil for nil/empty.
func parseDurationAllowZero(timeoutStr *string) (*time.Duration, error) {
	if timeoutStr == nil || strings.TrimSpace(*timeoutStr) == "" {
		return nil, nil
	}

	s := strings.TrimSpace(*timeoutStr)
	if !constants.ResilienceDurationRegex.MatchString(s) {
		return nil, fmt.Errorf("invalid timeout format %q: expected a single-unit duration like \"30s\", \"500ms\", or \"0s\" to disable", s)
	}

	duration, err := time.ParseDuration(s)
	if err != nil {
		return nil, fmt.Errorf("invalid timeout format: %w", err)
	}

	return &duration, nil
}

// ResolveResilience parses a resilience block into route timeout and idle-timeout durations.
// A nil block, or unset fields, yield nil durations (meaning "use the global default").
// "0s" yields a non-nil zero duration (meaning "explicitly disabled").
func ResolveResilience(r *api.Resilience) (timeout *time.Duration, idleTimeout *time.Duration, err error) {
	if r == nil {
		return nil, nil, nil
	}
	if timeout, err = parseDurationAllowZero(r.Timeout); err != nil {
		return nil, nil, fmt.Errorf("invalid resilience.timeout: %w", err)
	}
	if idleTimeout, err = parseDurationAllowZero(r.IdleTimeout); err != nil {
		return nil, nil, fmt.Errorf("invalid resilience.idleTimeout: %w", err)
	}
	return timeout, idleTimeout, nil
}

// combineRouteResilience returns a resolvedTimeout for a single route, preserving the
// upstream connect timeout from base and applying the effective route/idle timeouts
// (operation-level overriding API-level, per field). It returns base unchanged when no
// resilience is configured at either level.
func combineRouteResilience(base *resolvedTimeout, apiTimeout, apiIdle, opTimeout, opIdle *time.Duration) *resolvedTimeout {
	effTimeout := opTimeout
	if effTimeout == nil {
		effTimeout = apiTimeout
	}
	effIdle := opIdle
	if effIdle == nil {
		effIdle = apiIdle
	}
	if effTimeout == nil && effIdle == nil {
		return base
	}
	rt := resolvedTimeout{Route: effTimeout, Idle: effIdle}
	if base != nil {
		rt.Connect = base.Connect
	}
	return &rt
}

// resolveTimeoutFromDefinition converts an UpstreamDefinition's timeout block into a resolvedTimeout.
// Returns nil if there is no timeout block or all fields are empty.
func resolveTimeoutFromDefinition(def *api.UpstreamDefinition) (*resolvedTimeout, error) {
	if def == nil || def.Timeout == nil {
		return nil, nil
	}

	var rt resolvedTimeout
	var err error

	if rt.Connect, err = parseTimeout(def.Timeout.Connect); err != nil {
		return nil, err
	}

	if rt.Connect == nil {
		return nil, nil
	}

	return &rt, nil
}
