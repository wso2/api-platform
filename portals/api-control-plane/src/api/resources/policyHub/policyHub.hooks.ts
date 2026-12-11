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

import { useInfiniteQuery, useQueries, useQuery } from '@tanstack/react-query';

import { ApiError } from '@/api/core/errors';
import { staleTimes } from '@/api/core/queryClient';
import { isPolicyHubConfigured, listPolicyVersions } from './policyHub.endpoints';
import { policyHubQueries } from './policyHub.queries';

/**
 * The public hook surface for the Policy Hub catalog.
 *
 * The hub is optional: a deployment without `policyHubBaseUrl` has no catalog
 * and the Policies page says so. Rather than make every caller remember that,
 * `isPolicyHubConfigured()` is folded into each `enabled` gate — an unconfigured
 * hub yields a query that never fires and never errors, so the UI branches on
 * the config flag alone and never on a failed request.
 *
 * As everywhere else, `query.error` is always an `ApiError` with `.kind` and
 * `.code`; components never see a raw `fetch` rejection.
 */

/** Whether an operator has configured a Policy Hub for this deployment. */
export const useIsPolicyHubConfigured = (): boolean => isPolicyHubConfigured();

/**
 * The catalog for an infinite-scroll list. `search` and `categories` are applied by
 * the hub across every policy, so the list is complete for the filter even before
 * the user has scrolled to it; `fetchNextPage` loads the following page.
 */
export const usePolicyHubInfinitePolicies = (
  pageSize: number,
  search: string,
  categories: string[] = [],
  enabled = true,
) =>
  useInfiniteQuery({
    ...policyHubQueries.policiesInfinite(pageSize, search, categories),
    enabled: enabled && isPolicyHubConfigured(),
  });

/** Category names, for the catalog's filter chips. */
export const usePolicyHubCategories = (enabled = true) =>
  useQuery({
    ...policyHubQueries.categories(),
    enabled: enabled && isPolicyHubConfigured(),
  });

/** Every published version of one policy. */
export const usePolicyVersions = (name: string | undefined, enabled = true) =>
  useQuery({
    ...policyHubQueries.versions(name!),
    enabled: enabled && isPolicyHubConfigured() && Boolean(name),
  });

/**
 * One policy version's definition — the parameter schema the config drawer
 * renders its form from. Gated on both parts of the identity, so the drawer can
 * mount before a policy has been picked.
 */
export const usePolicyDefinition = (
  name: string | undefined,
  version: string | undefined,
  enabled = true,
) =>
  useQuery({
    ...policyHubQueries.definition(name!, version!),
    enabled: enabled && isPolicyHubConfigured() && Boolean(name) && Boolean(version),
  });

/**
 * The versions the Policy Hub lists for each of `names`: `null` for a policy the hub does not
 * have (it answers 404, or no hub is configured); a name is absent while its answer is unknown
 * (loading, or the hub failed some other way). A 404 is an answer, not a failure, so it is cached
 * like one instead of being fetched again on every mount.
 */
export const usePolicyHubVersionsByName = (
  names: readonly string[],
): ReadonlyMap<string, readonly string[] | null> => {
  const configured = isPolicyHubConfigured();
  const unique = [...new Set(names.filter(Boolean))];
  const results = useQueries({
    queries: unique.map((name) => {
      const versions = policyHubQueries.versions(name);
      return {
        staleTime: staleTimes.static,
        queryKey: [...versions.queryKey, 'orMissing'] as const,
        queryFn: ({ signal }: { signal: AbortSignal }) =>
          listPolicyVersions(name, { signal }).then(
            (list) => (list.length > 0 ? list.map((policy) => policy.version) : null),
            (error: unknown) => {
              if (error instanceof ApiError && error.status === 404) return null;
              throw error;
            },
          ),
        enabled: configured,
      };
    }),
  });
  const byName = new Map<string, readonly string[] | null>();
  unique.forEach((name, index) => {
    const result = results[index];
    if (!configured) byName.set(name, null);
    else if (result?.isSuccess) byName.set(name, result.data);
  });
  return byName;
};
