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
	"fmt"
	"log/slog"
	"slices"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// NewArtifactRouteKeys returns the function the route checks use to work out the routes a
// stored artifact publishes. The fresh keys are built the way startup builds them: a derived
// kind (MCP proxy, LLM provider/proxy) is hydrated into its RestApi form, the spec is
// rendered, and the kind's transformer builds the runtime configuration whose route keys are
// returned. It works on a copy, so the stored artifact is left as it was.
//
// With live set, the keys of the runtime configuration live serves for the artifact are added:
// those are the committed routes, which a fresh rendering can miss (a secret changed since the
// artifact was deployed) or fail to produce (a secret was deleted). A failed rendering is then
// an error only when nothing is live either, and that error wraps utils.ErrRoutesNotServed:
// the artifact publishes no routes on this gateway.
func NewArtifactRouteKeys(
	configStore *storage.ConfigStore,
	db storage.Storage,
	routerConfig *config.RouterConfig,
	policyDefinitions map[string]models.PolicyDefinition,
	policyVersionResolver utils.PolicyVersionResolver,
	secretResolver funcs.SecretResolver,
	transformer models.ConfigTransformer,
	live *storage.RuntimeConfigStore,
	log *slog.Logger,
) utils.ArtifactRouteKeysFunc {
	fresh := func(stored *models.StoredConfig) (map[string]bool, error) {
		cfg := *stored
		switch cfg.Kind {
		case models.KindMcp:
			if err := utils.HydrateStoredMCPConfig(&cfg, policyVersionResolver); err != nil {
				return nil, err
			}
		case models.KindLlmProvider, models.KindLlmProxy:
			if err := utils.HydrateLLMConfig(&cfg, configStore, db, routerConfig, policyDefinitions); err != nil {
				return nil, err
			}
		}
		if err := templateengine.RenderSpec(&cfg, secretResolver, log); err != nil {
			return nil, err
		}
		rdc, err := transformer.Transform(&cfg)
		if err != nil {
			return nil, err
		}
		keys := make(map[string]bool, len(rdc.Routes))
		for key := range rdc.Routes {
			keys[key] = true
		}
		return keys, nil
	}
	routedKinds := EnvoyTranslatorKinds()
	return func(stored *models.StoredConfig, includeLive bool) (map[string]bool, error) {
		keys := map[string]bool{}
		liveFound := false
		if includeLive && live != nil {
			if rdc, ok := live.Get(storage.Key(stored.Kind, stored.Handle)); ok && rdc != nil {
				liveFound = true
				for key := range rdc.Routes {
					keys[key] = true
				}
			}
		}
		// A kind whose routes the translator does not build from these transformers (WebSubApi
		// and the event gateway's WebBrokerApi take their own paths) is counted by what the
		// runtime store serves for it alone: there is nothing to render it with.
		if !slices.Contains(routedKinds, stored.Kind) {
			return keys, nil
		}
		freshKeys, err := fresh(stored)
		if err != nil {
			if liveFound {
				return keys, nil
			}
			if includeLive && live != nil {
				return nil, fmt.Errorf("%w: %w", utils.ErrRoutesNotServed, err)
			}
			return nil, err
		}
		for key := range freshKeys {
			keys[key] = true
		}
		return keys, nil
	}
}
