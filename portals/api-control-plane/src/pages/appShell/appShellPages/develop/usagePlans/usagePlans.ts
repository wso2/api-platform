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

import type { Policy } from '@/api/resources/restApis';
import type { SubscriptionPlan } from '@/api/resources/subscriptionPlans';
import { customPolicyOf, isBuiltInType } from '../../orgManage/components/planConditions';
import {
  type ApiKind,
  appliesTo,
  parsePolicyKey,
  type PolicyAttachment,
  policyKey,
  requiredPolicies,
  SUBSCRIPTION_VALIDATION,
} from './planPolicies';

/**
 * The one place that reads and writes the plans an API offers (its usage plans). The Platform API
 * returns each as `{ id, displayName, sourceStatus }` in `subscriptionPlans` and takes `{ id }`
 * references (or bare handles) when the API is saved.
 */
/**
 * A plan as an API lists it: `{ id, displayName, sourceStatus }` (the Platform API's
 * SubscriptionPlanRef), or a bare plan handle from a Platform API that predates it.
 */
export type AttachedPlanRef =
  string | { readonly id?: string; readonly displayName?: string; readonly sourceStatus?: string };

/**
 * The ids of the plans attached to an API. A plan deleted since it was attached is left out; a
 * deprecated one stays until it is detached.
 */
export const attachedPlanIdsOf = (api: {
  subscriptionPlans?: readonly AttachedPlanRef[];
}): string[] =>
  (api.subscriptionPlans ?? []).flatMap((plan) => {
    if (typeof plan === 'string') return plan ? [plan] : [];
    return plan.id && plan.sourceStatus !== 'DELETED' ? [plan.id] : [];
  });

/**
 * The ids of the attached plans deprecated since they were attached (`sourceStatus` DEPRECATED).
 * They keep serving the API's subscribers, but once detached can't be attached again.
 */
/**
 * Whether a plan's expiry time has passed (at `now`). Like an inactive plan, an expired one stays where it is
 * already offered, but can't be attached or offered anew.
 */
export const isExpired = (
  plan: { readonly expiryTime?: string | null },
  now: number = Date.now(),
): boolean => {
  if (!plan.expiryTime) return false;
  const at = Date.parse(plan.expiryTime);
  return !Number.isNaN(at) && at <= now;
};

export const deprecatedPlanIdsOf = (api: {
  subscriptionPlans?: readonly AttachedPlanRef[];
}): string[] =>
  (api.subscriptionPlans ?? []).flatMap((plan) =>
    typeof plan !== 'string' && plan.id && plan.sourceStatus === 'DEPRECATED' ? [plan.id] : [],
  );

/** The update body with the API's usage plans replaced by `planIds`, as `{ id }` references. */
export const withAttachedPlans = <T extends object>(
  body: T,
  planIds: readonly string[],
): T & { subscriptionPlans: { id: string }[] } => ({
  ...body,
  subscriptionPlans: planIds.map((id) => ({ id })),
});

/**
 * How a policy is attached when a plan asks for it: its version as the Policies page stores it,
 * and the parameters it starts with. A policy not listed here is attached at `v1` with none.
 */
export const POLICY_DEFAULTS: Readonly<Record<string, Pick<Policy, 'version' | 'params'>>> = {
  [SUBSCRIPTION_VALIDATION]: {
    params: { subscriptionKeyHeader: 'Subscription-Key' },
    version: 'v1',
  },
};

/**
 * A policy as a plan attaches it, at API level, from its key: a name (a built-in condition's
 * policy, with its defaults) or `name@v<major>` (a custom condition's policy, with no params).
 */
export const defaultPolicy = (key: string): Policy => {
  const { name, version } = parsePolicyKey(key);
  if (version) return { name, params: { ...POLICY_DEFAULTS[name]?.params }, version };
  return { name, ...(POLICY_DEFAULTS[name] ?? { params: {}, version: 'v1' }) };
};

/** The keys a list of policies answers to: each by name, and by name at its major version. */
const keysOf = (policies: readonly Policy[]) =>
  new Set(
    policies.flatMap((policy) => [policy.name, policyKey(policy.name, policy.version || 'v1')]),
  );

/**
 * The parameter a custom condition's policy reads to find its condition: the condition's name (its
 * ID). Every policy that enforces a custom condition declares it, and the console sets it when it
 * attaches the policy for a plan that names that policy.
 */
export const CONDITION_NAME_PARAM = 'conditionName';

/**
 * Each custom policy the plans name (`name@v<major>`), with the names of the conditions it enforces,
 * once each in the order the plans list them. The console attaches one instance per condition.
 */
export const customPolicyConditions = (
  plans: readonly Pick<SubscriptionPlan, 'conditions'>[],
  kind?: ApiKind,
): Map<string, string[]> => {
  const byKey = new Map<string, string[]>();
  for (const condition of plans.flatMap((plan) => plan.conditions ?? [])) {
    if (isBuiltInType(condition.type) || !condition.id || !appliesTo(condition, kind)) continue;
    const named = customPolicyOf(condition);
    if (!named) continue;
    const key = policyKey(named.name, named.version);
    const ids = byKey.get(key) ?? [];
    if (!ids.includes(condition.id)) ids.push(condition.id);
    byKey.set(key, ids);
  }
  return byKey;
};

/**
 * Which conditions the API-level instances of a custom policy already serve: the `conditionName`
 * each sets, or every condition when one sets none (it reads its own default).
 */
const servedConditions = (policies: readonly Policy[], key: string) => {
  const instances = policies.filter(
    (policy) => policyKey(policy.name, policy.version || 'v1') === key,
  );
  const names = instances.map(
    (policy) => (policy.params as Record<string, unknown> | undefined)?.[CONDITION_NAME_PARAM],
  );
  return {
    all: names.some((name) => typeof name !== 'string' || name === ''),
    names: new Set(names.filter((name): name is string => typeof name === 'string')),
  };
};

/** The custom policies on the API that some condition of the plans has no instance of yet. */
export const uncoveredCustomPolicies = (
  plans: readonly Pick<SubscriptionPlan, 'conditions'>[],
  kind: ApiKind | undefined,
  apiPolicies: readonly Policy[],
): string[] =>
  [...customPolicyConditions(plans, kind)]
    .filter(([key, ids]) => {
      const served = servedConditions(apiPolicies, key);
      const present = apiPolicies.some(
        (policy) => policyKey(policy.name, policy.version || 'v1') === key,
      );
      return present && !served.all && ids.some((id) => !served.names.has(id));
    })
    .map(([key]) => key);

/** Every policy key on the API, on all its resources or some: what decides which subscription-validation it has. */
const knownKeys = (attachment: PolicyAttachment) =>
  new Set([...attachment.attached, ...attachment.partial]);

/**
 * The policies to offer when `plans` are ticked: those they need that apply to no request of the
 * API yet, subscription-validation first, since the policies after it read what it records. A
 * policy on some resources only is not offered: attaching it to the API as well would run it twice
 * on those resources, so the notes ask for it to be moved instead.
 */
export const policiesToAttach = (
  plans: readonly Pick<SubscriptionPlan, 'conditions'>[],
  kind: ApiKind,
  attachment: PolicyAttachment,
  apiPolicies: readonly Policy[] = [],
  tickedPlans: readonly Pick<SubscriptionPlan, 'conditions'>[] = plans,
): string[] => {
  const uncovered = new Set(uncoveredCustomPolicies(plans, kind, apiPolicies));
  const known = knownKeys(attachment);
  // Which subscription-validation is decided by every ticked plan, not only the ones just ticked: a
  // plan with no conditions ticked next to one that needs v2 needs v2 as well.
  const isValidation = (key: string) => parsePolicyKey(key).name === SUBSCRIPTION_VALIDATION;
  const validation =
    requiredPolicies(tickedPlans, kind, known).find(isValidation) ?? SUBSCRIPTION_VALIDATION;
  const forPlans = requiredPolicies(plans, kind, new Set([...known, validation])).filter(
    (key) => !isValidation(key),
  );
  return [validation, ...forPlans].filter(
    (name) =>
      uncovered.has(name) || (!attachment.attached.has(name) && !attachment.partial.has(name)),
  );
};

/**
 * The API-level policies to offer for removal when `removed` is unticked: those it needed that no
 * plan still ticked needs. subscription-validation is among them only when no plan is left.
 */
export const policiesToRemove = (
  removed: Pick<SubscriptionPlan, 'conditions'>,
  remaining: readonly Pick<SubscriptionPlan, 'conditions'>[],
  kind: ApiKind,
  apiPolicies: readonly Policy[],
): string[] => {
  const onApiKeys = keysOf(apiPolicies);
  const stillNeeded = new Set(
    remaining.length > 0 ? requiredPolicies(remaining, kind, onApiKeys) : [],
  );
  const onApi = keysOf(apiPolicies);
  return requiredPolicies([removed], kind, onApiKeys).filter(
    (name) => onApi.has(name) && !stillNeeded.has(name),
  );
};

/**
 * The policies the ticked `plans` need that do not apply to every request of the API yet (missing,
 * or on some resources only), subscription-validation first.
 */
export const missingPolicies = (
  plans: readonly Pick<SubscriptionPlan, 'conditions'>[],
  kind: ApiKind,
  attachment: PolicyAttachment,
  apiPolicies: readonly Policy[] = [],
): string[] => {
  if (plans.length === 0) return [];
  const uncovered = new Set(uncoveredCustomPolicies(plans, kind, apiPolicies));
  return requiredPolicies(plans, kind, knownKeys(attachment)).filter(
    (name) => uncovered.has(name) || !attachment.attached.has(name),
  );
};

/**
 * `policies` with the policies of `keys` added, each once: two keys for the same policy at the same
 * major version (a custom condition naming `subscription-validation@v1` next to the built-in
 * `subscription-validation`) add it once, with the first key's defaults; different major versions
 * (`region-guard@v1` and `region-guard@v2`) are different policies and are both added. subscription-validation goes before the first attached
 * policy in `dependents` (the policies the plans need, which read what it records); the others are
 * added at the end, in order.
 */
export const withPoliciesAdded = (
  policies: readonly Policy[],
  keys: readonly string[],
  dependents: readonly string[] = [],
  conditionsByKey: ReadonlyMap<string, readonly string[]> = new Map(),
): Policy[] => {
  const present = keysOf(policies);
  const addedIdentities = new Set<string>();
  const added: Policy[] = [];
  for (const key of keys) {
    // A custom condition's policy: one instance per condition, each told its condition's name.
    const conditions = conditionsByKey.get(key);
    if (conditions && conditions.length > 0) {
      const served = servedConditions([...policies, ...added], key);
      if (served.all) continue;
      for (const conditionName of conditions) {
        if (served.names.has(conditionName)) continue;
        added.push({ ...defaultPolicy(key), params: { [CONDITION_NAME_PARAM]: conditionName } });
      }
      addedIdentities.add(key);
      continue;
    }
    if (present.has(key)) continue;
    const policy = defaultPolicy(key);
    const identity = policyKey(policy.name, policy.version || 'v1');
    if (addedIdentities.has(identity) || present.has(identity)) continue;
    addedIdentities.add(identity);
    added.push(policy);
  }
  const validation = added.find((policy) => policy.name === SUBSCRIPTION_VALIDATION);
  const rest = added.filter((policy) => policy !== validation);
  if (!validation) return [...policies, ...rest];
  const dependent = new Set(
    dependents.filter((key) => parsePolicyKey(key).name !== SUBSCRIPTION_VALIDATION),
  );
  const at = policies.findIndex((policy) =>
    [...keysOf([policy])].some((key) => dependent.has(key)),
  );
  if (at < 0) return [...policies, validation, ...rest];
  return [...policies.slice(0, at), validation, ...policies.slice(at), ...rest];
};

/** An operation as far as its policies go (a REST API's resource, flattened for editing). */
export type OperationPolicies = { readonly policies?: Policy[] };

/**
 * The subscription-validation to move to API level when plan policies (`names`) are attached there.
 * Route chains run API-level policies before operation-level ones, so while subscription-validation
 * is only on operations, a plan policy added at API level would run before it. It then moves to API
 * level, first, as the operations had it (version and params, so the same key header): it runs once,
 * before the policies that read what it records. Null when it is already at API level, on no
 * operation, or nothing that depends on it is attached.
 */
export const validationToMove = (
  apiPolicies: readonly Policy[],
  operations: readonly OperationPolicies[],
  names: readonly string[],
): Policy | null => {
  const move = validationMove(apiPolicies, operations, names);
  return move?.kind === 'move' ? move.policy : null;
};

/**
 * A policy's version, execution condition and parameters, with object keys sorted, to compare two
 * configurations: copies that run under different conditions are configured differently.
 */
const configOf = (policy: Policy): string => {
  const sorted = (value: unknown): unknown =>
    Array.isArray(value)
      ? value.map(sorted)
      : value && typeof value === 'object'
        ? Object.fromEntries(
            Object.keys(value as object)
              .sort()
              .map((key) => [key, sorted((value as Record<string, unknown>)[key])]),
          )
        : value;
  return JSON.stringify([
    policy.version || 'v1',
    policy.executionCondition ?? null,
    sorted(policy.params ?? {}),
  ]);
};

/**
 * What happens to an operation-level subscription-validation when plan policies (`names`) are
 * attached at API level:
 * - `move`: it is on every operation, configured the same way: it moves to API level as it was;
 * - `partial`: it is on some operations only: moving it would check every request, so nothing moves
 *   and the plan policies are attached on the Policies page instead;
 * - `differs`: the operations configure it differently (key header, version, execution condition),
 *   or one operation has it more than once: one API-level copy would lose the others, so nothing
 *   moves either.
 * Null when it is already at API level, on no operation, or nothing that depends on it is attached.
 */
export type ValidationMove =
  { kind: 'move'; policy: Policy } | { kind: 'partial' } | { kind: 'differs' } | null;

export const validationMove = (
  apiPolicies: readonly Policy[],
  operations: readonly OperationPolicies[],
  names: readonly string[],
): ValidationMove => {
  if (apiPolicies.some((policy) => policy.name === SUBSCRIPTION_VALIDATION)) return null;
  if (!names.some((key) => parsePolicyKey(key).name !== SUBSCRIPTION_VALIDATION)) return null;
  const found = operations.map(
    (operation) =>
      operation.policies?.filter((policy) => policy.name === SUBSCRIPTION_VALIDATION) ?? [],
  );
  if (found.every((copies) => copies.length === 0)) return null;
  if (found.some((copies) => copies.length === 0)) return { kind: 'partial' };
  // A resource with several copies has several configurations: one API-level copy would lose the
  // others, so nothing moves.
  if (found.some((copies) => copies.length > 1)) return { kind: 'differs' };
  const present = found.map(([policy]) => policy);
  if (new Set(present.map(configOf)).size > 1) return { kind: 'differs' };
  return { kind: 'move', policy: present[0] };
};

/** `operations` without subscription-validation, once it has moved to API level. */
export const withoutOperationValidation = <T extends OperationPolicies>(
  operations: readonly T[],
): T[] =>
  operations.map((operation) =>
    operation.policies?.some((policy) => policy.name === SUBSCRIPTION_VALIDATION)
      ? {
          ...operation,
          policies: operation.policies.filter((policy) => policy.name !== SUBSCRIPTION_VALIDATION),
        }
      : operation,
  );

/** `policies` without any matching `keys` (a name, or `name@v<major>`). */
export const withPoliciesRemoved = (
  policies: readonly Policy[],
  keys: readonly string[],
): Policy[] => {
  const drop = new Set(keys);
  return policies.filter(
    (policy) => !drop.has(policy.name) && !drop.has(policyKey(policy.name, policy.version || 'v1')),
  );
};
