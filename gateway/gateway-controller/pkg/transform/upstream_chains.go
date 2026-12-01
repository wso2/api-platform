/*
 *  Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 */

package transform

import (
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// buildUpstreamPolicyChains compiles the per-attempt chain for every provider on an LlmProxy,
// keyed by the alias an attempt will be routed to.
//
// ORDER IS A SECURITY PROPERTY, not a preference (FR-039):
//
//  1. the author's own policies for this provider
//  2. that provider's transformer
//  3. that provider's authentication — ALWAYS last
//
// Authentication goes last so that no author-written policy ever observes the credential. An
// author policy placed after it could read the provider's key out of the request headers and
// copy it anywhere it liked; placed before, there is nothing yet to read. The ordering is fixed
// by the controller rather than authored, so a publisher cannot reorder their way into seeing it.
//
// The transformer sits between them because it reshapes the request body for the provider's API,
// and the credential must be applied to the request that is actually going to be sent.
// Keyed by CLUSTER NAME, not by provider alias. Envoy tells the engine which cluster an attempt
// is routed to (xds.cluster_name, confirmed per-attempt by Probe E), so keying by cluster makes
// the runtime lookup direct. Keying by alias would force the engine to carry a cluster-to-alias
// table and translate on every attempt, for no gain.
func buildUpstreamPolicyChains(spec *api.LLMProxyConfigData, clusters map[string]interface{},
	transformerFor, authFor func(alias string) *models.Policy,
	perAttempt []models.Policy) map[string]*models.PolicyChain {

	if spec == nil {
		return nil
	}

	chains := map[string]*models.PolicyChain{}

	// An alias with no cluster cannot receive an attempt, so a chain for it could never run.
	clusterFor := func(alias string) string {
		if cluster, ok := clusters[alias].(string); ok {
			return cluster
		}
		return ""
	}

	// Built from the NORMALISED attachments, never from a raw provider shape. Reading
	// spec.AdditionalProviders directly meant a proxy authored in the canonical
	// `providers` form got no per-attempt chain for any non-primary provider — so a
	// failover attempt reached that provider with neither its transformer nor its
	// credential, silently, which is the exact failure this feature exists to prevent.
	attachments, err := models.NormaliseLLMProxyAttachments(*spec)
	if err != nil {
		// A shape this malformed is rejected by validation before translation. Should
		// one reach here, no chains is the safe answer: a partial set built from a
		// half-understood shape would route attempts to providers whose credential and
		// transformer were silently dropped.
		return nil
	}

	for _, attachment := range attachments {
		// The primary provider is reached by a target that names no provider, which is the
		// empty alias — matching BuildProviderClusterMap's keying so the runtime can look
		// up either by the same string.
		// TWO keys, deliberately, because the two maps are keyed differently and conflating
		// them silently emptied the primary's chain.
		//
		// The CLUSTER map keys the primary under the empty alias, matching
		// BuildProviderClusterMap, because a target that names no provider means the primary.
		// The per-provider POLICY map keys every attachment under its EffectiveName, the
		// primary included — transformProxyWithUpstreamPolicies stores them in one loop with
		// no special case. Looking the policies up under the empty alias therefore found
		// nothing, and with failover attached the downstream copies are cleared, so a working
		// primary reached its provider with neither its transformer nor its credential.
		policyAlias := attachment.EffectiveName()

		clusterAlias := ""
		if !attachment.IsPrimary {
			clusterAlias = attachment.EffectiveName()
		}
		aliases := []string{clusterAlias}

		// With failover attached, the primary is reachable by TWO cluster names and needs its
		// chain under both. A target that names no provider means the primary and routes to
		// the empty alias — which, once failover is attached, is the API-scoped twin
		// RegisterMainFailoverCluster made. A target that spells the primary's own alias out
		// routes to its named definition cluster instead. Same provider, same credential, two
		// destinations; a chain under only one of them leaves the other running an attempt
		// with neither transformer nor credential.
		//
		// GATED ON perAttempt, the same predicate restapi.go registers the twin on. Without
		// failover nothing can be routed by a priority group, so the second key would be a
		// chain no attempt can reach — and the empty alias is still the primary's own named
		// cluster, so both entries would name it anyway.
		if attachment.IsPrimary && len(perAttempt) > 0 {
			aliases = append(aliases, attachment.EffectiveName())
		}
		seen := map[string]bool{}
		for _, alias := range aliases {
			cluster := clusterFor(alias)
			if cluster == "" || seen[cluster] {
				continue
			}
			seen[cluster] = true
			addChain(chains, cluster, attachment.Policies,
				transformerFor(policyAlias), authFor(policyAlias), perAttempt)
		}
	}

	if len(chains) == 0 {
		return nil
	}
	return chains
}

// buildsUpstreamChains reports whether this proxy's per-attempt chains must be compiled.
//
// It exists as a named decision rather than an inline condition because it has to agree with
// utils.ProxyUsesPerAttemptPlacement, which decides the other half: where the per-provider work
// is PLACED. Both directions of disagreement are bugs, with different shapes. Building a chain
// for work that also ran downstream DUPLICATES it: a provider's authored policies are read
// straight from the spec here rather than from the per-provider map the placement side clears,
// so they would run once downstream and once per attempt. Not building one for work the
// placement side removed DELETES it: off the downstream chain with nothing to receive it, so a
// provider's credential is absent from every request while the deployment reports success.
//
// So the predicate is read, not restated. perAttempt stays in front of it as a FLOOR rather than
// a duplicate: it reads the DERIVED api's policy lists while the predicate reads the proxy spec,
// and those two have diverged before — the deprecated `policies` field was folded into the
// derived operations while the proxy-side scan still reported no failover. Building when either
// says so keeps that disagreement on the harmless side.
func buildsUpstreamChains(spec api.LLMProxyConfigData, perAttempt []models.Policy) bool {
	return len(perAttempt) > 0 || utils.ProxyUsesPerAttemptPlacement(spec)
}

// addChain assembles one provider's chain in the fixed order and records it only when it has
// something to run — an upstream with no per-attempt work should generate no chain at all, so
// an attempt routed there pays nothing (FR-043).
func addChain(chains map[string]*models.PolicyChain, cluster string,
	authored *[]api.Policy, transformer, auth *models.Policy, perAttempt []models.Policy) {

	if cluster == "" {
		// No cluster resolved for this provider, so no attempt can be routed to it and the
		// chain could never run. Dropped rather than stored under an empty key, which would
		// collide across providers.
		return
	}

	policies := make([]models.Policy, 0, 4)

	// First, always. A per-attempt policy decides what this attempt is FOR -- the model it
	// asks for -- and everything after it, the author's own policies included, reads the
	// payload it leaves behind. A transformer translating before the model was substituted
	// would faithfully translate the wrong request.
	policies = append(policies, perAttempt...)

	if authored != nil {
		for _, p := range *authored {
			params := map[string]interface{}{}
			if p.Params != nil {
				params = *p.Params
			}
			policies = append(policies, models.Policy{
				Name:               p.Name,
				Version:            p.Version,
				Params:             params,
				ExecutionCondition: p.ExecutionCondition,
			})
		}
	}
	if transformer != nil {
		policies = append(policies, *transformer)
	}
	// Last, always.
	if auth != nil {
		policies = append(policies, *auth)
	}

	if len(policies) == 0 {
		return
	}
	chains[cluster] = &models.PolicyChain{Policies: policies}
}

// transformerFor and authFor adapt the LLM layer's per-provider policies to the lookups
// buildUpstreamPolicyChains expects. Named fields, not list positions: a provider with a
// credential and no transformer would otherwise have its credential applied as a translator.
func transformerFor(perProvider map[string]utils.ProviderPolicies) func(string) *models.Policy {
	return func(alias string) *models.Policy {
		return toModelPolicy(perProvider[alias].Transformer)
	}
}

func authFor(perProvider map[string]utils.ProviderPolicies) func(string) *models.Policy {
	return func(alias string) *models.Policy {
		return toModelPolicy(perProvider[alias].Auth)
	}
}

func toModelPolicy(p *api.Policy) *models.Policy {
	if p == nil {
		return nil
	}
	params := map[string]interface{}{}
	if p.Params != nil {
		params = *p.Params
	}
	return &models.Policy{Name: p.Name, Version: p.Version, Params: params}
}
