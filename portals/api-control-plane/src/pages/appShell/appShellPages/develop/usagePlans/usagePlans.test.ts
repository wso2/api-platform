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
import { describe, expect, it } from 'vitest';

import {
  attachedPlanIdsOf,
  customPolicyConditions,
  deprecatedPlanIdsOf,
  isExpired,
  missingPolicies,
  policiesToAttach,
  policiesToRemove,
  validationMove,
  validationToMove,
  withoutOperationValidation,
  withAttachedPlans,
  withPoliciesAdded,
  withPoliciesRemoved,
} from './usagePlans';

const window10 = { limits: [{ count: 10, timeAmount: 1, timeUnit: 'MINUTE' }], onExceed: 'reject' };
const requests = { conditions: [{ id: 'requests', params: window10, type: 'request-count' }] };
const tools = { conditions: [{ id: 'tool-calls', params: window10, type: 'tool-call-count' }] };
const none = { attached: new Set<string>(), partial: new Set<string>() };

describe('isExpired', () => {
  it('is true once the expiry time has passed, and false without one', () => {
    const now = Date.parse('2026-12-08T10:00:00Z');
    expect(isExpired({ expiryTime: '2026-12-08T09:59:59Z' }, now)).toBe(true);
    expect(isExpired({ expiryTime: '2026-12-08T10:00:00Z' }, now)).toBe(true);
    expect(isExpired({ expiryTime: '2026-12-09T00:00:00Z' }, now)).toBe(false);
    expect(isExpired({ expiryTime: null }, now)).toBe(false);
    expect(isExpired({}, now)).toBe(false);
    expect(isExpired({ expiryTime: 'not a date' }, now)).toBe(false);
  });
});

describe('usage plans helpers', () => {
  it('reads the API’s plan references (or older bare handles) and writes { id } references', () => {
    expect(attachedPlanIdsOf({})).toEqual([]);
    expect(attachedPlanIdsOf({ subscriptionPlans: ['gold'] })).toEqual(['gold']);
    expect(
      attachedPlanIdsOf({
        subscriptionPlans: [
          { displayName: 'Gold', id: 'gold', sourceStatus: 'UNCHANGED' },
          { displayName: 'Silver', id: 'silver', sourceStatus: 'UPDATED' },
          { displayName: 'Old', id: 'old', sourceStatus: 'DELETED' },
          'bronze',
        ],
      }),
    ).toEqual(['gold', 'silver', 'bronze']);
    expect(withAttachedPlans({ id: 'a', subscriptionPlans: ['x'] }, ['gold', 'silver'])).toEqual({
      id: 'a',
      subscriptionPlans: [{ id: 'gold' }, { id: 'silver' }],
    });
  });

  it('keeps a deprecated plan attached, and tells which attached plans are deprecated', () => {
    const api = {
      subscriptionPlans: [
        { displayName: 'Gold', id: 'gold', sourceStatus: 'UNCHANGED' },
        { displayName: 'Silver', id: 'silver', sourceStatus: 'DEPRECATED' },
        { displayName: 'Old', id: 'old', sourceStatus: 'DELETED' },
        'bronze',
      ],
    };
    expect(attachedPlanIdsOf(api)).toEqual(['gold', 'silver', 'bronze']);
    expect(deprecatedPlanIdsOf(api)).toEqual(['silver']);
    expect(deprecatedPlanIdsOf({})).toEqual([]);
  });

  it('offers subscription-validation first, and nothing already on every request', () => {
    expect(policiesToAttach([requests as never], 'rest', none)).toEqual([
      'subscription-validation@v2',
      'subscription-request-ratelimit',
    ]);
    expect(
      policiesToAttach([requests as never], 'rest', {
        attached: new Set(['subscription-validation']),
        partial: new Set(),
      }),
    ).toEqual([]);
  });

  it('offers v2 for an unlimited plan, and the version every ticked plan needs', () => {
    const unlimited = { conditions: [] };
    const region = {
      conditions: [
        {
          id: 'region-limit',
          params: { policy: { name: 'region-guard', version: 'v1' } },
          type: 'custom',
        },
      ],
    };
    expect(policiesToAttach([unlimited as never], 'rest', none)).toEqual([
      'subscription-validation@v2',
    ]);
    // An unlimited plan ticked after one that needs v2 (whose policies were skipped) is offered v2,
    // not v1, and not the other plan's policies.
    expect(
      policiesToAttach(
        [unlimited as never],
        'rest',
        none,
        [],
        [region as never, unlimited as never],
      ),
    ).toEqual(['subscription-validation@v2']);
    // A plan with request limits ticked next to one that needs v2: v2, and the rate-limit policy
    // that enforces request limits with v2.
    expect(
      policiesToAttach([requests as never], 'rest', none, [], [region as never, requests as never]),
    ).toEqual(['subscription-validation@v2', 'subscription-request-ratelimit']);
    // Alone, it gets v2 too: an API with no subscription-validation always gets v2.
    expect(policiesToAttach([requests as never], 'rest', none, [], [requests as never])).toEqual([
      'subscription-validation@v2',
      'subscription-request-ratelimit',
    ]);
  });

  it('does not offer a policy that is on some resources only', () => {
    expect(
      policiesToAttach([requests as never], 'rest', {
        attached: new Set(),
        partial: new Set(['subscription-validation']),
      }),
    ).toEqual([]);
  });

  it('offers removal only of what no remaining plan needs; subscription-validation once no plan is left', () => {
    const onApi = [{ name: 'subscription-validation', version: 'v1' }];
    expect(policiesToRemove(requests as never, [tools as never], 'rest', onApi)).toEqual([]);
    expect(policiesToRemove(requests as never, [], 'rest', onApi)).toEqual([
      'subscription-validation',
    ]);
    // Never offered when it is not an API-level policy.
    expect(policiesToRemove(requests as never, [], 'rest', [])).toEqual([]);
  });

  it('offers a custom condition’s own policy, attached at its version with no params', () => {
    const region = {
      conditions: [
        {
          id: 'region-limit',
          params: { policy: { name: 'region-guard', version: 'v2' } },
          type: 'custom',
        },
      ],
    };
    const keys = policiesToAttach([region as never], 'rest', none);
    // subscription-validation v2, which records the plan's conditions for region-guard to read.
    expect(keys).toEqual(['subscription-validation@v2', 'region-guard@v2']);
    expect(withPoliciesAdded([], keys)).toEqual([
      {
        name: 'subscription-validation',
        params: { subscriptionKeyHeader: 'Subscription-Key' },
        version: 'v2',
      },
      { name: 'region-guard', params: {}, version: 'v2' },
    ]);
    const onApi = withPoliciesAdded([], keys);
    expect(policiesToRemove(region as never, [], 'rest', onApi)).toEqual([
      'subscription-validation',
      'region-guard@v2',
    ]);
    expect(withPoliciesRemoved(onApi, ['region-guard@v2'])).toHaveLength(1);
  });

  it('adds missing policies at the end with their defaults, and removes by name', () => {
    const cors = { name: 'cors', params: {}, version: 'v1' };
    const added = withPoliciesAdded([cors], ['subscription-validation']);
    expect(added).toEqual([
      cors,
      {
        name: 'subscription-validation',
        params: { subscriptionKeyHeader: 'Subscription-Key' },
        version: 'v1',
      },
    ]);
    expect(withPoliciesAdded(added, ['subscription-validation'])).toHaveLength(2);
    expect(withPoliciesRemoved(added, ['subscription-validation'])).toEqual([cors]);
  });

  it('adds a policy two keys name only once, with the first key’s defaults', () => {
    const added = withPoliciesAdded([], ['subscription-validation', 'subscription-validation@v1']);
    expect(added).toEqual([
      {
        name: 'subscription-validation',
        params: { subscriptionKeyHeader: 'Subscription-Key' },
        version: 'v1',
      },
    ]);
  });

  it('adds each major version of a policy, and a built-in key at its default version', () => {
    const added = withPoliciesAdded(
      [],
      ['region-guard@v1', 'region-guard@v2', 'region-guard', 'region-guard@v1'],
    );
    expect(added.map((policy) => `${policy.name}@${policy.version}`)).toEqual([
      'region-guard@v1',
      'region-guard@v2',
    ]);
    // Already on the API at v1: only v2 is added.
    const onApi = [{ name: 'region-guard', params: {}, version: 'v1' }];
    expect(
      withPoliciesAdded(onApi, ['region-guard@v1', 'region-guard@v2']).map((p) => p.version),
    ).toEqual(['v1', 'v2']);
  });

  it('puts subscription-validation before the attached policies that depend on it', () => {
    const cors = { name: 'cors', params: {}, version: 'v1' };
    const guard = { name: 'region-guard', params: {}, version: 'v1' };
    const added = withPoliciesAdded(
      [cors, guard],
      ['subscription-validation'],
      ['subscription-validation', 'region-guard@v1'],
    );
    expect(added.map((policy) => policy.name)).toEqual([
      'cors',
      'subscription-validation',
      'region-guard',
    ]);
    // With nothing depending on it, it goes at the end.
    expect(withPoliciesAdded([cors], ['subscription-validation']).map((p) => p.name)).toEqual([
      'cors',
      'subscription-validation',
    ]);
  });

  it('moves subscription-validation from the operations to API level, first, when a plan policy is added', () => {
    const onOps = [
      {
        policies: [
          {
            name: 'subscription-validation',
            params: { subscriptionKeyHeader: 'X-Key' },
            version: 'v1',
          },
        ],
      },
      {
        policies: [
          { name: 'cors', params: {}, version: 'v1' },
          {
            name: 'subscription-validation',
            params: { subscriptionKeyHeader: 'X-Key' },
            version: 'v1',
          },
        ],
      },
    ];
    const moved = validationToMove([], onOps, ['subscription-request-ratelimit']);
    // As the operations had it: the same version and key header.
    expect(moved).toEqual({
      name: 'subscription-validation',
      params: { subscriptionKeyHeader: 'X-Key' },
      version: 'v1',
    });
    expect(
      withoutOperationValidation(onOps).map((op) => (op.policies ?? []).map((p) => p.name)),
    ).toEqual([[], ['cors']]);
    expect(
      withPoliciesAdded([moved as Policy], ['subscription-request-ratelimit']).map((p) => p.name),
    ).toEqual(['subscription-validation', 'subscription-request-ratelimit']);
    // Nothing moves when it is already at API level, on no operation, or nothing depends on it.
    const atApi: Policy[] = [{ name: 'subscription-validation', params: {}, version: 'v1' }];
    expect(validationToMove(atApi, onOps, ['subscription-request-ratelimit'])).toBeNull();
    expect(validationToMove([], [{ policies: [] }], ['subscription-request-ratelimit'])).toBeNull();
    expect(validationToMove([], onOps, ['subscription-validation'])).toBeNull();
    expect(validationMove([], onOps, ['region-guard@v1'])).toEqual({
      kind: 'move',
      policy: onOps[0].policies[0],
    });
  });

  it('moves nothing when subscription-validation is on only some operations', () => {
    const someOps = [
      {
        policies: [
          {
            name: 'subscription-validation',
            params: { subscriptionKeyHeader: 'X-Key' },
            version: 'v1',
          },
        ],
      },
      { policies: [{ name: 'cors', params: {}, version: 'v1' }] },
    ];
    expect(validationMove([], someOps, ['region-guard@v1'])).toEqual({ kind: 'partial' });
    expect(validationToMove([], someOps, ['region-guard@v1'])).toBeNull();
  });

  it('moves nothing when the operations configure subscription-validation differently', () => {
    const sv = (params: Record<string, unknown>, version = 'v1') => ({
      policies: [{ name: 'subscription-validation', params, version }],
    });
    expect(
      validationMove(
        [],
        [sv({ subscriptionKeyHeader: 'X-Key' }), sv({ subscriptionKeyHeader: 'Y-Key' })],
        ['region-guard@v1'],
      ),
    ).toEqual({ kind: 'differs' });
    expect(validationMove([], [sv({}, 'v1'), sv({}, 'v2')], ['region-guard@v1'])).toEqual({
      kind: 'differs',
    });
    // A resource with two copies has two configurations, even when every other resource agrees.
    const twice = {
      policies: [
        {
          name: 'subscription-validation',
          params: { subscriptionKeyHeader: 'X-Key' },
          version: 'v1',
        },
        {
          name: 'subscription-validation',
          params: { subscriptionKeyHeader: 'Y-Key' },
          version: 'v1',
        },
      ],
    };
    expect(
      validationMove([], [twice, sv({ subscriptionKeyHeader: 'X-Key' })], ['region-guard@v1']),
    ).toEqual({ kind: 'differs' });
    // Copies that run under different execution conditions are configured differently too.
    const when = (executionCondition: string) => ({
      policies: [
        { name: 'subscription-validation', params: {}, version: 'v1', executionCondition },
      ],
    });
    expect(validationMove([], [when('true'), when('false')], ['region-guard@v1'])).toEqual({
      kind: 'differs',
    });
    expect(validationMove([], [when('true'), sv({})], ['region-guard@v1'])).toEqual({
      kind: 'differs',
    });
    expect(validationMove([], [when('true'), when('true')], ['region-guard@v1'])?.kind).toBe(
      'move',
    );
    // The same parameters in another key order are the same configuration.
    const a = sv({ a: 1, b: { c: 2, d: 3 } });
    const b = sv({ b: { d: 3, c: 2 }, a: 1 });
    expect(validationMove([], [a, b], ['region-guard@v1'])?.kind).toBe('move');
    // Already at API level: nothing to decide.
    const atApi: Policy[] = [{ name: 'subscription-validation', params: {}, version: 'v1' }];
    expect(validationMove(atApi, [sv({ x: 1 }), { policies: [] }], ['region-guard@v1'])).toBeNull();
  });
});

describe('custom condition policies', () => {
  const custom = (id: string, version = 'v1') => ({
    id,
    params: { policy: { name: 'region-guard', version }, zone: 'eu' },
    type: 'custom' as const,
  });
  const plans = [{ conditions: [custom('region-limit'), custom('region-quota')] }];

  it('lists each named policy with the conditions it enforces', () => {
    expect([...customPolicyConditions(plans, 'rest')]).toEqual([
      ['region-guard@v1', ['region-limit', 'region-quota']],
    ]);
  });

  it('attaches one instance per condition, each told its condition name', () => {
    const added = withPoliciesAdded(
      [],
      ['region-guard@v1'],
      [],
      customPolicyConditions(plans, 'rest'),
    );
    expect(added).toEqual([
      { name: 'region-guard', params: { conditionName: 'region-limit' }, version: 'v1' },
      { name: 'region-guard', params: { conditionName: 'region-quota' }, version: 'v1' },
    ]);
  });

  it('adds only the condition an existing instance does not serve', () => {
    const onApi: Policy[] = [
      { name: 'region-guard', params: { conditionName: 'region-limit' }, version: 'v1' },
    ];
    const attachment = {
      attached: new Set(['region-guard', 'region-guard@v1']),
      partial: new Set<string>(),
    };
    expect(policiesToAttach(plans, 'rest', attachment, onApi)).toContain('region-guard@v1');
    expect(missingPolicies(plans, 'rest', attachment, onApi)).toContain('region-guard@v1');
    expect(
      withPoliciesAdded(onApi, ['region-guard@v1'], [], customPolicyConditions(plans, 'rest')),
    ).toEqual([
      ...onApi,
      { name: 'region-guard', params: { conditionName: 'region-quota' }, version: 'v1' },
    ]);
  });

  it('takes an instance without conditionName as serving every condition (it reads its own default)', () => {
    const onApi: Policy[] = [{ name: 'region-guard', params: {}, version: 'v1' }];
    const attachment = {
      attached: new Set(['region-guard', 'region-guard@v1']),
      partial: new Set<string>(),
    };
    expect(policiesToAttach(plans, 'rest', attachment, onApi)).not.toContain('region-guard@v1');
    expect(
      withPoliciesAdded(onApi, ['region-guard@v1'], [], customPolicyConditions(plans, 'rest')),
    ).toEqual(onApi);
  });
});
