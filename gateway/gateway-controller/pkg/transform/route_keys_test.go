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

package transform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// NewArtifactRouteKeys returns the keys the kind's own transformer publishes, from the
// rendered spec, and leaves the stored artifact as it was.
func TestNewArtifactRouteKeys(t *testing.T) {
	routerCfg := testRouterCfg()
	sysCfg := &config.Config{}
	registry := restAndSoapRegistry(routerCfg, sysCfg)
	keysOf := NewArtifactRouteKeys(nil, nil, routerCfg, soapDefs(nil), nil, nil, registry, nil, nil)

	t.Run("SoapApi", func(t *testing.T) {
		keys, err := keysOf(makeSoapAPIStoredConfig(nil, nil), false)
		require.NoError(t, err)
		assert.Equal(t, map[string]bool{
			"POST|/stockquote/v1.0/*|main.local": true,
			"GET|/stockquote/v1.0/*|main.local":  true,
		}, keys)
	})

	t.Run("RestApi with a templated context", func(t *testing.T) {
		rest := api.RestAPI{Kind: api.RestAPIKindRestApi, Metadata: api.Metadata{Name: "calc"}}
		rest.Spec.DisplayName = "calc"
		rest.Spec.Version = "v1.0"
		rest.Spec.Context = `{{ lower "/CALC" }}`
		rest.Spec.Upstream.Main = api.Upstream{Url: api.Ptr("http://backend:8080")}
		rest.Spec.Operations = []api.Operation{{Method: api.Ptr(api.OperationMethod("POST")), Path: api.Ptr("/*")}}
		stored := &models.StoredConfig{UUID: "rest-1", Kind: models.KindRestApi, Handle: "calc",
			Configuration: rest, SourceConfiguration: rest, DesiredState: models.StateDeployed}

		keys, err := keysOf(stored, false)
		require.NoError(t, err)
		assert.True(t, keys["POST|/calc/*|main.local"], "keys: %v", keys)
		assert.Equal(t, `{{ lower "/CALC" }}`, stored.Configuration.(api.RestAPI).Spec.Context, "the stored artifact is unchanged")
	})
}

// With live set, the routes the runtime store serves for an artifact count as well: they are
// the committed routes, which a fresh rendering can miss or fail to produce.
func TestNewArtifactRouteKeys_IncludesLiveRoutes(t *testing.T) {
	routerCfg := testRouterCfg()
	sysCfg := &config.Config{}
	registry := restAndSoapRegistry(routerCfg, sysCfg)
	live := storage.NewRuntimeConfigStore()
	keysOf := NewArtifactRouteKeys(nil, nil, routerCfg, soapDefs(nil), nil, nil, registry, live, nil)

	stored := makeSoapAPIStoredConfig(nil, nil)
	live.Set(storage.Key(stored.Kind, stored.Handle), &models.RuntimeDeployConfig{
		Routes: map[string]*models.Route{"POST|/stockquote-old/*|main.local": {}},
	})

	keys, err := keysOf(stored, true)
	require.NoError(t, err)
	assert.True(t, keys["POST|/stockquote-old/*|main.local"], "the live route counts")
	assert.True(t, keys["POST|/stockquote/v1.0/*|main.local"], "and so does the fresh one")

	fresh, err := keysOf(stored, false)
	require.NoError(t, err)
	assert.False(t, fresh["POST|/stockquote-old/*|main.local"], "the candidate is worked out without live routes")

	// A rendering that fails is no error while something is live.
	broken := *stored
	broken.Configuration = api.SoapAPI{Kind: api.SoapAPIKindSoapApi, Spec: api.SoapAPIData{Context: `{{ nosuchfunc }}`}}
	keys, err = keysOf(&broken, true)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"POST|/stockquote-old/*|main.local": true}, keys)

	// With nothing live, it is, and it says the artifact serves no routes, which the route
	// check skips. The candidate, worked out without live routes, gets the plain error.
	broken.Handle = "not-live"
	_, err = keysOf(&broken, true)
	require.Error(t, err)
	assert.ErrorIs(t, err, utils.ErrRoutesNotServed)
	_, err = keysOf(&broken, false)
	require.Error(t, err)
	assert.NotErrorIs(t, err, utils.ErrRoutesNotServed)

	// Without a runtime store, what is live is unknown, so the error does not claim it.
	noStore := NewArtifactRouteKeys(nil, nil, routerCfg, soapDefs(nil), nil, nil, registry, nil, nil)
	_, err = noStore(&broken, true)
	require.Error(t, err)
	assert.NotErrorIs(t, err, utils.ErrRoutesNotServed)
}

// A kind the translator does not build from these transformers — the event gateway's
// WebBrokerApi, or WebSubApi on its legacy path — is counted by what the runtime store serves
// for it alone, and is no error when nothing is live: it must not block unrelated deployments.
func TestNewArtifactRouteKeys_KindsOutsideTheTransformers(t *testing.T) {
	routerCfg := testRouterCfg()
	sysCfg := &config.Config{}
	registry := restAndSoapRegistry(routerCfg, sysCfg)
	live := storage.NewRuntimeConfigStore()
	keysOf := NewArtifactRouteKeys(nil, nil, routerCfg, soapDefs(nil), nil, nil, registry, live, nil)

	for _, kind := range []string{models.KindWebBrokerApi, models.KindWebSubApi} {
		stored := &models.StoredConfig{UUID: kind + "-1", Kind: kind, Handle: kind + "-handle"}
		keys, err := keysOf(stored, true)
		require.NoError(t, err, kind)
		assert.Empty(t, keys, kind)

		live.Set(storage.Key(kind, stored.Handle), &models.RuntimeDeployConfig{
			Routes: map[string]*models.Route{"POST|/events/*|main.local": {}},
		})
		keys, err = keysOf(stored, true)
		require.NoError(t, err, kind)
		assert.Equal(t, map[string]bool{"POST|/events/*|main.local": true}, keys, kind)
	}
}

// A Model is compiled into its model endpoints' routes and publishes none of its own, so it
// has no keys and is no error: a deployed Model must not block a SoapApi deployment. Its
// endpoints are counted on their own.
func TestNewArtifactRouteKeys_ModelPublishesNoRoutes(t *testing.T) {
	routerCfg := testRouterCfg()
	sysCfg := &config.Config{}
	registry := restAndSoapRegistry(routerCfg, sysCfg)
	keysOf := NewArtifactRouteKeys(nil, nil, routerCfg, soapDefs(nil), nil, nil, registry,
		storage.NewRuntimeConfigStore(), nil)

	keys, err := keysOf(&models.StoredConfig{UUID: "model-1", Kind: models.KindModel, Handle: "gpt",
		DesiredState: models.StateDeployed}, true)
	require.NoError(t, err)
	assert.Empty(t, keys)
}

// restAndSoapRegistry builds a registry that renders RestApi and SoapApi artifacts.
func restAndSoapRegistry(routerCfg *config.RouterConfig, sysCfg *config.Config) *Registry {
	registry := NewRegistry(NewRestAPITransformer(routerCfg, sysCfg, soapDefs(nil)), nil, nil, nil)
	registry.SetSoapAPITransformer(NewSoapAPITransformer(routerCfg, sysCfg, soapDefs(nil)))
	return registry
}
