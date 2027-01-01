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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/clientca"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

type backendEndpoint = struct {
	Url    string `json:"url" yaml:"url"`
	Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
}

func validBackend() *api.BackendRequest {
	basePath := "/v1"
	labels := map[string]string{"team": "orders"}
	return &api.BackendRequest{
		ApiVersion: api.BackendRequestApiVersionGatewayChoreolabsComv1,
		Kind:       api.BackendRequestKindBackend,
		Metadata:   api.Metadata{Name: "tenant-a", Labels: &labels},
		Spec: api.BackendConfiguration{
			BasePath:  &basePath,
			Endpoints: []backendEndpoint{{Url: "http://orders-tenant-a:9080"}},
		},
	}
}

func fields(errs []ValidationError) []string {
	out := make([]string, 0, len(errs))
	for _, e := range errs {
		out = append(out, e.Field)
	}
	return out
}

func TestBackendValidator_AcceptsAValidBackend(t *testing.T) {
	assert.Empty(t, NewBackendValidator(nil).Validate(validBackend()))
}

// The display name and description limits count characters, as the schema's maxLength does, so
// multibyte text up to the limit is accepted.
func TestBackendValidator_LengthLimitsCountCharacters(t *testing.T) {
	b := validBackend()
	displayName := strings.Repeat("é", backendDisplayNameMaxLength)
	description := strings.Repeat("é", backendDescriptionMaxLength)
	b.Spec.DisplayName, b.Spec.Description = &displayName, &description
	assert.Empty(t, NewBackendValidator(nil).Validate(b))

	tooLong := displayName + "é"
	b.Spec.DisplayName = &tooLong
	assert.Equal(t, []string{"spec.displayName"}, fields(NewBackendValidator(nil).Validate(b)))
}

// An explicit port must be a valid socket port; an omitted port stays valid.
func TestBackendValidator_EndpointPortRange(t *testing.T) {
	for url, ok := range map[string]bool{
		"http://orders:65535": true,
		"http://orders:1":     true,
		"http://orders":       true,
		"http://orders:65536": false,
		"http://orders:0":     false,
	} {
		b := validBackend()
		b.Spec.Endpoints = []backendEndpoint{{Url: url}}
		errs := NewBackendValidator(nil).Validate(b)
		if ok {
			assert.Empty(t, errs, url)
		} else {
			assert.Equal(t, []string{"spec.endpoints[0].url"}, fields(errs), url)
		}
	}
}

// An endpoint weight is 0 to 100, as for an upstream definition; an omitted weight stays valid.
func TestBackendValidator_EndpointWeightRange(t *testing.T) {
	weight := func(w int) *int { return &w }
	for _, tc := range []struct {
		weight *int
		ok     bool
	}{
		{nil, true}, {weight(0), true}, {weight(100), true}, {weight(-1), false}, {weight(101), false},
	} {
		b := validBackend()
		b.Spec.Endpoints = []backendEndpoint{{Url: "http://orders:9080", Weight: tc.weight}}
		errs := NewBackendValidator(nil).Validate(b)
		if tc.ok {
			assert.Empty(t, errs, tc.weight)
			continue
		}
		require.Len(t, errs, 1, *tc.weight)
		assert.Equal(t, "spec.endpoints[0].weight", errs[0].Field)
		assert.Equal(t, "Weight must be between 0 and 100", errs[0].Message)
	}
}

func TestBackendValidator_NameRule(t *testing.T) {
	for _, name := range []string{"ab", strings.Repeat("a", 41), "Tenant-A", "tenant_a", "tenant--a", "-a1", "a1-", "backend.x"} {
		e := validBackend()
		e.Metadata.Name = name
		assert.Contains(t, fields(NewBackendValidator(nil).Validate(e)), "metadata.name", "name %q", name)
	}
	for _, name := range []string{"abc", "tenant-a", "a1-b2", strings.Repeat("a", 40)} {
		e := validBackend()
		e.Metadata.Name = name
		assert.Empty(t, NewBackendValidator(nil).Validate(e), "name %q", name)
	}
}

func TestBackendValidator_ReportsSpecErrorsUnderSpec(t *testing.T) {
	e := validBackend()
	bad := "/v1/"
	e.Spec.BasePath = &bad
	e.Spec.Endpoints = []backendEndpoint{{Url: "ftp://x:21"}}
	got := fields(NewBackendValidator(nil).Validate(e))
	assert.Contains(t, got, "spec.basePath")
	assert.Contains(t, got, "spec.endpoints[0].url")
	for _, f := range got {
		assert.NotContains(t, f, "upstreamDefinitions", "errors must point at the Backend's own fields")
	}
}

func TestBackendValidator_RequiresAnEndpoint(t *testing.T) {
	e := validBackend()
	e.Spec.Endpoints = nil
	assert.Contains(t, fields(NewBackendValidator(nil).Validate(e)), "spec.endpoints")
}

func TestBackendValidator_RejectsMixedSchemes(t *testing.T) {
	e := validBackend()
	e.Spec.Endpoints = []backendEndpoint{{Url: "https://a:443"}, {Url: "http://b:80"}}
	assert.Contains(t, fields(NewBackendValidator(nil).Validate(e)), "spec.endpoints")
}

// An endpoint URL with a port but no hostname would give the cluster an endpoint with an empty
// address, so it is refused before it is stored. Ordinary hostnames and bracketed IPv6 addresses
// stay valid.
func TestBackendValidator_RequiresAHostname(t *testing.T) {
	e := validBackend()
	e.Spec.Endpoints = []backendEndpoint{{Url: "http://:8080"}, {Url: "http://orders:8080"}}
	errs := NewBackendValidator(nil).Validate(e)
	assert.Equal(t, []string{"spec.endpoints[0].url"}, fields(errs))
	assert.Contains(t, errs[0].Message, "must include a hostname")

	for _, u := range []string{"http://orders:8080", "http://[::1]:8080", "https://[2001:db8::1]"} {
		e := validBackend()
		e.Spec.Endpoints = []backendEndpoint{{Url: u}}
		assert.Empty(t, NewBackendValidator(nil).Validate(e), u)
	}
}

// A username or password in an endpoint URL is refused: the gateway would never send it, yet it
// would be stored and returned by every read of the Backend. The message must not echo it.
func TestBackendValidator_RejectsUserInfo(t *testing.T) {
	for _, u := range []string{"http://user:secret@orders.example.com", "http://user@orders:8080", "http://@orders:8080"} {
		e := validBackend()
		e.Spec.Endpoints = []backendEndpoint{{Url: "http://orders:8080"}, {Url: u}}
		errs := NewBackendValidator(nil).Validate(e)
		require.Len(t, errs, 1, u)
		assert.Equal(t, "spec.endpoints[1].url", errs[0].Field, u)
		assert.Contains(t, errs[0].Message, "must not contain a username or password", u)
		assert.NotContains(t, errs[0].Message, "secret", u)
	}

	e := validBackend()
	e.Spec.Endpoints = []backendEndpoint{{Url: "https://user:secret@orders.example.com"}}
	errs := NewBackendValidator(nil).Validate(e)
	require.Len(t, errs, 1)
	assert.Equal(t, "spec.endpoints[0].url", errs[0].Field)

	b := validBackend()
	b.Spec.Endpoints = []backendEndpoint{{Url: "https://user:secret@url-{key}.url.fr"}}
	errs = NewBackendValidator(nil).Validate(b)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Message, "user info")
}

func TestBackendValidator_EnvelopeAndLabels(t *testing.T) {
	e := validBackend()
	e.Kind = "RestApi"
	e.ApiVersion = "v2"
	labels := map[string]string{"bad key": "x"}
	e.Metadata.Labels = &labels
	got := fields(NewBackendValidator(nil).Validate(e))
	assert.Contains(t, got, "kind")
	assert.Contains(t, got, "apiVersion")
	assert.Contains(t, got, "metadata.labels")
}

// A basePath may not carry a query or fragment delimiter, or anything else outside the path
// characters; the shared rule's error alone answers a basePath it refuses.
func TestBackendValidator_BasePathHasOnlyPathCharacters(t *testing.T) {
	// The character is named as the reason wherever it is in the path, not only at its end.
	for _, bad := range []string{"/a?", "/a#", "/v1/items?", "/a ", "/a\u00e9", "/v1?tenant=a", "/a#b", "/a b", "/a?b/c"} {
		e := validBackend()
		e.Spec.BasePath = &bad
		errs := NewBackendValidator(nil).Validate(e)
		require.Len(t, errs, 1, bad)
		assert.Equal(t, "spec.basePath", errs[0].Field, bad)
		assert.Contains(t, errs[0].Message, "'?', '#'", bad)
	}
	// A path of the wrong shape keeps the shared rule's reason.
	for _, bad := range []string{"v1", "/", "/v1?x=1/"} {
		e := validBackend()
		e.Spec.BasePath = &bad
		errs := NewBackendValidator(nil).Validate(e)
		require.Len(t, errs, 1, bad)
		assert.Equal(t, "spec.basePath", errs[0].Field, bad)
		assert.Contains(t, errs[0].Message, "must start with '/' and must not end with '/'", bad)
	}
	for _, good := range []string{"/a", "/v1/items", "/a.b~c", "/a%20b", "/a:b@c"} {
		e := validBackend()
		e.Spec.BasePath = &good
		assert.Empty(t, NewBackendValidator(nil).Validate(e), good)
	}
	e := validBackend()
	e.Spec.BasePath = nil
	assert.Empty(t, NewBackendValidator(nil).Validate(e), "an omitted basePath is root")

	trailing := "/v1/"
	e.Spec.BasePath = &trailing
	errs := NewBackendValidator(nil).Validate(e)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Message, "must not end with '/'")
}

func TestBackendValidator_MessagesNameTheBackendsFields(t *testing.T) {
	e := validBackend()
	e.Spec.Endpoints = []backendEndpoint{{Url: "http://orders-tenant-a:9080/v1"}}
	errs := NewBackendValidator(nil).Validate(e)
	require.Len(t, errs, 1)
	assert.Equal(t, "spec.endpoints[0].url", errs[0].Field)
	assert.Contains(t, errs[0].Message, "spec.basePath")
	assert.NotContains(t, errs[0].Message, "upstreamDefinitions")

	tls := map[string]interface{}{}
	e = validBackend()
	e.Spec.Tls = &tls
	errs = NewBackendValidator(NewUpstreamTLSValidator(newFakeMtlsCertStore(), false)).Validate(e)
	require.Len(t, errs, 1)
	assert.Equal(t, "spec.endpoints[0].url", errs[0].Field)
	assert.Contains(t, errs[0].Message, "every endpoint of a Backend with tls must be https://")
}

// tlsBackend is a valid Backend with the given tls block (none when nil) and one endpoint per url.
func tlsBackend(tls map[string]interface{}, urls ...string) *api.BackendRequest {
	e := validBackend()
	e.Spec.Endpoints = nil
	for _, u := range urls {
		e.Spec.Endpoints = append(e.Spec.Endpoints, backendEndpoint{Url: u})
	}
	if tls != nil {
		e.Spec.Tls = &tls
	}
	return e
}

func warningsAt(warnings []clientca.Warning) []string {
	out := make([]string, 0, len(warnings))
	for _, w := range warnings {
		out = append(out, w.Code+"@"+w.Field)
	}
	return out
}

func TestBackendValidator_Warnings(t *testing.T) {
	store := newFakeMtlsCertStore(
		gatewayIdentityCert("gw-client"),
		expiredGatewayIdentityCert("gw-retired"),
		&models.StoredCertificate{Name: "payments-root-ca", Usage: models.CertificateUsageUpstream},
	)
	hasBundle := func() bool { return true }
	emptyBundle := func() bool { return false }
	privateCA := []interface{}{"payments-root-ca"}

	cases := []struct {
		name            string
		backend         *api.BackendRequest
		verificationOff bool
		bundle          func() bool
		want            []string
	}{
		{name: "https with the gateway bundle", backend: tlsBackend(nil, "https://api.vendor.example.com"), bundle: hasBundle},
		{name: "plaintext", backend: tlsBackend(nil, "http://orders:9080"), bundle: emptyBundle},
		{
			name:    "hostname verification off",
			backend: tlsBackend(map[string]interface{}{"trustedCAs": privateCA, "verifyHostName": false}, "https://10.20.0.15:8443"),
			bundle:  hasBundle,
			want:    []string{"TLS_VERIFY_HOSTNAME_DISABLED@spec.tls.verifyHostName"},
		},
		{
			name:    "expired identity",
			backend: tlsBackend(map[string]interface{}{"identity": "gw-retired"}, "https://partner-gw.example.net"),
			bundle:  hasBundle,
			want:    []string{"TLS_IDENTITY_EXPIRED@spec.tls.identity"},
		},
		{
			name:    "tls block without trustedCAs and an empty bundle",
			backend: tlsBackend(map[string]interface{}{"identity": "gw-client"}, "https://a.example.com", "https://b.example.com"),
			bundle:  emptyBundle,
			want:    []string{"TLS_NO_TRUST_SOURCE@spec.tls"},
		},
		{
			name:    "no tls block and an empty bundle",
			backend: tlsBackend(nil, "https://a.example.com"),
			bundle:  emptyBundle,
			want:    []string{"TLS_NO_TRUST_SOURCE@spec.endpoints"},
		},
		{
			name:    "trustedCAs with an empty bundle",
			backend: tlsBackend(map[string]interface{}{"trustedCAs": privateCA}, "https://ledger.payments.internal:8443"),
			bundle:  emptyBundle,
		},
		{
			name:            "verification disabled with an empty bundle",
			backend:         tlsBackend(map[string]interface{}{"identity": "gw-client"}, "https://a.example.com"),
			verificationOff: true,
			bundle:          emptyBundle,
		},
		{
			name:    "a templated https endpoint and an empty bundle",
			backend: tlsBackend(map[string]interface{}{"identity": "gw-client"}, "https://url-{key}.url.fr"),
			bundle:  emptyBundle,
			want:    []string{"TLS_NO_TRUST_SOURCE@spec.tls"},
		},
		{name: "no bundle check configured", backend: tlsBackend(nil, "https://a.example.com")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := NewBackendValidator(NewUpstreamTLSValidator(store, c.verificationOff))
			if c.bundle != nil {
				v = v.WithTrustBundleCheck(c.bundle)
			}
			require.Empty(t, v.Validate(c.backend), "the fixture must be a valid Backend")
			assert.Equal(t, c.want, nilIfEmpty(warningsAt(v.Warnings(c.backend))))
		})
	}

	assert.Nil(t, NewBackendValidator(nil).Warnings(tlsBackend(nil, "https://a.example.com")),
		"without a tls validator there is nothing to check against")
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

func dynamicEndpointDefinition(version string, annotated bool) models.PolicyDefinition {
	props := map[string]interface{}{
		"targetUpstream": map[string]interface{}{"type": "string"},
	}
	if annotated {
		props["targetUpstream"] = map[string]interface{}{"type": "string", BackendRoutingAnnotation: BackendRoutingName}
	}
	params := map[string]interface{}{"type": "object", "properties": props}
	return models.PolicyDefinition{Name: "dynamic-endpoint", Version: version, Parameters: &params}
}

// customRouterDefinition is a custom policy that also chooses the Backend per request by
// expression, as #414's dynamic-backend-router does.
func customRouterDefinition() models.PolicyDefinition {
	params := map[string]interface{}{"type": "object", "properties": map[string]interface{}{
		"targetUpstream":    map[string]interface{}{"type": "string", BackendRoutingAnnotation: BackendRoutingName},
		"backendExpression": map[string]interface{}{"type": "string", BackendRoutingAnnotation: BackendRoutingExpression},
	}}
	return models.PolicyDefinition{Name: "dynamic-backend-router", Version: "v1.0.0", Parameters: &params}
}

// configRouterDefinition is a custom policy whose targetUpstream may also come from the gateway
// configuration: its systemParameters declare it, so the policy engine fills it in when an
// attachment leaves it out. annotateSystem puts the annotation on that entry instead.
func configRouterDefinition(annotateSystem bool) models.PolicyDefinition {
	param := map[string]interface{}{"type": "string", BackendRoutingAnnotation: BackendRoutingName}
	system := map[string]interface{}{"type": "string", "wso2/defaultValue": "${config.router.default_target}"}
	if annotateSystem {
		param, system = map[string]interface{}{"type": "string"}, param
		system["wso2/defaultValue"] = "${config.router.default_target}"
	}
	params := map[string]interface{}{"type": "object", "properties": map[string]interface{}{"targetUpstream": param}}
	systemParams := map[string]interface{}{"type": "object", "properties": map[string]interface{}{"targetUpstream": system}}
	return models.PolicyDefinition{Name: "config-router", Version: "v1.0.0", Parameters: &params, SystemParameters: &systemParams}
}

// A parameter the policy engine fills from the gateway configuration may route every request, so
// the route must be divertible even when the attachment leaves it out. The delete guard still
// counts only the API's own values.
func TestBackendRoutingIndex_GatewayConfigDefault(t *testing.T) {
	for _, annotateSystem := range []bool{false, true} {
		idx := BuildBackendRoutingIndex(map[string]models.PolicyDefinition{"config-router|v1.0.0": configRouterDefinition(annotateSystem)})
		assert.True(t, idx.RoutesToBackends("config-router", "v1", nil), "annotation on systemParameters: %v", annotateSystem)
		assert.True(t, idx.RoutesToBackends("config-router", "v1", map[string]interface{}{}))
		assert.Empty(t, idx.StaticBackendRefs("config-router", "v1", nil))
		assert.Equal(t, []StaticBackendRef{{Param: "targetUpstream", Backend: "tenant-a"}},
			idx.StaticBackendRefs("config-router", "v1", map[string]interface{}{"targetUpstream": "tenant-a"}))
	}

	idx := BuildBackendRoutingIndex(map[string]models.PolicyDefinition{"dynamic-backend-router|v1.0.0": customRouterDefinition()})
	assert.False(t, idx.RoutesToBackends("dynamic-backend-router", "v1", nil),
		"without a gateway-config default, an attachment that sets nothing keeps today's route shape")
}

func TestBackendRoutingIndex(t *testing.T) {
	idx := BuildBackendRoutingIndex(map[string]models.PolicyDefinition{
		"dynamic-endpoint|v1.1.0":       dynamicEndpointDefinition("v1.1.0", true),
		"dynamic-endpoint|v0.9.0":       dynamicEndpointDefinition("v0.9.0", false),
		"dynamic-backend-router|v1.0.0": customRouterDefinition(),
		"set-headers|v1.0.0":            {Name: "set-headers", Version: "v1.0.0"},
	})

	assert.True(t, idx.RoutesToBackends("dynamic-endpoint", "v1.1.0", map[string]interface{}{"targetUpstream": "tenant-a"}),
		"targetUpstream may name a Backend")
	assert.False(t, idx.RoutesToBackends("dynamic-endpoint", "v0", map[string]interface{}{"targetUpstream": "alt"}),
		"a version that does not annotate targetUpstream keeps today's route shape")
	assert.False(t, idx.RoutesToBackends("dynamic-endpoint", "v1", map[string]interface{}{"backendExpression": "x"}),
		"a parameter the definition doesn't annotate never diverts")

	assert.True(t, idx.RoutesToBackends("dynamic-backend-router", "v1", map[string]interface{}{"backendExpression": "request.Headers['x-backend'][0]"}),
		"any policy's annotated expression parameter diverts the route; no policy name is special")
	assert.False(t, idx.RoutesToBackends("dynamic-backend-router", "v1", map[string]interface{}{"backendExpression": "  "}))
	assert.False(t, idx.RoutesToBackends("set-headers", "v1", map[string]interface{}{"backendExpression": "x"}))

	refs := idx.StaticBackendRefs("dynamic-backend-router", "v1", map[string]interface{}{
		"targetUpstream": " tenant-a ", "backendExpression": "request.Headers['x-backend'][0]"})
	require.Len(t, refs, 1)
	assert.Equal(t, StaticBackendRef{Param: "targetUpstream", Backend: "tenant-a"}, refs[0])
	assert.Empty(t, idx.StaticBackendRefs("dynamic-backend-router", "v1", map[string]interface{}{"backendExpression": "x"}))
}

// A templated endpoint passes the template rules and then the checks every endpoint URL gets,
// with a sample key in place of the placeholder. Each broken rule is one error on the URL.
func TestBackendValidator_TemplatedEndpoint(t *testing.T) {
	for _, url := range []string{"https://url-{key}.url.fr", "http://env-{key}.testbench:3000", "https://{key}.internal",
		"https://url-{env}.url.fr", "https://{tenant}.svc.example"} {
		b := validBackend()
		b.Spec.Endpoints = []backendEndpoint{{Url: url}}
		assert.Empty(t, NewBackendValidator(nil).Validate(b), url)
	}

	for url, message := range map[string]string{
		"https://url.{key}.fr":           "first label",
		"https://{key}":                  "first label",
		"https://url-{key}.url.fr/api":   "no path",
		"https://url-{key}-{key}.url.fr": "exactly one placeholder",
		"https://url-{Env}.url.fr":       "a name in braces",
		"https://{key}.0.0.1":            "contain a letter",
		"https://url-{key}.url.fr:0":     "port",
		"ftp://url-{key}.url.fr":         "http:// or https://",
	} {
		b := validBackend()
		b.Spec.Endpoints = []backendEndpoint{{Url: url}}
		errs := NewBackendValidator(nil).Validate(b)
		require.Len(t, errs, 1, url)
		assert.Equal(t, "spec.endpoints[0].url", errs[0].Field, url)
		assert.Contains(t, errs[0].Message, message, url)
	}

	b := validBackend()
	b.Spec.Endpoints = []backendEndpoint{{Url: "https://url-{key}.url.fr"}, {Url: "https://other.url.fr"}}
	errs := NewBackendValidator(nil).Validate(b)
	require.Len(t, errs, 1)
	assert.Equal(t, "spec.endpoints", errs[0].Field)
	assert.Contains(t, errs[0].Message, "only endpoint")
}

// A DNS-cache setting outside its range is refused when the configuration loads. A value too
// large for Envoy's uint32 must not wrap around into range (4294967297 would become 1).
func TestLoadConfig_BackendDNSCacheRange(t *testing.T) {
	load := func(t *testing.T, setting string) (*Config, error) {
		t.Helper()
		path := writeTOML(t, t.TempDir(), "config.toml", "[router.upstream.backend_dns_cache]\n"+setting+"\n")
		return LoadConfig(path)
	}

	for _, setting := range []string{
		"max_hosts = 4294967297",
		"max_hosts = 65537",
		"max_hosts = -1",
		"host_ttl_ms = 4294968296",
		"host_ttl_ms = 3600001",
		"host_ttl_ms = 999",
		"host_ttl_ms = -1000",
	} {
		t.Run(setting, func(t *testing.T) {
			_, err := load(t, setting)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "router.upstream.backend_dns_cache.")
			if strings.HasPrefix(setting, "host_ttl_ms") {
				assert.Contains(t, err.Error(), "must be 0 (the default) or from 1000 to")
			}
		})
	}

	cfg, err := load(t, "max_hosts = 4096\nhost_ttl_ms = 60000")
	require.NoError(t, err)
	dnsCache := cfg.Router.Upstream.BackendDNSCache
	assert.Equal(t, uint32(4096), dnsCache.EffectiveMaxHosts())
	assert.Equal(t, time.Minute, dnsCache.EffectiveHostTTL())

	cfg, err = load(t, "max_hosts = 0\nhost_ttl_ms = 0")
	require.NoError(t, err, "0 keeps the default")
	dnsCache = cfg.Router.Upstream.BackendDNSCache
	assert.Equal(t, uint32(1024), dnsCache.EffectiveMaxHosts())
	assert.Equal(t, 5*time.Minute, dnsCache.EffectiveHostTTL())
}
