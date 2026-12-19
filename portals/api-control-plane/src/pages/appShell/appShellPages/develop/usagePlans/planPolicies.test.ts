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

import { describe, expect, it } from 'vitest';

import type { PlanCondition } from '../../orgManage/components/planConditions';
import {
  apiKindOf,
  appliesTo,
  attachedPolicyNames,
  CONDITION_POLICIES,
  enforcerOf,
  planEnforcement,
  policyAttachment,
  policyLabel,
  requiredPolicies,
  SUBSCRIPTION_VALIDATION,
  unavailablePolicies,
  unenforcedConditionTypes,
} from './planPolicies';

const limit = (type: PlanCondition['type'], id: string): PlanCondition => ({
  id,
  params: { limits: [{ count: 10, timeAmount: 1, timeUnit: 'MINUTE' }], onExceed: 'reject' },
  type,
});
const custom = (id: string): PlanCondition => ({ id, params: { tier: 'gold' }, type: 'custom' });

describe('CONDITION_POLICIES', () => {
  it('maps request-count to subscription-validation and nothing else to a policy yet', () => {
    expect(CONDITION_POLICIES.builtIn).toEqual({
      'request-count': SUBSCRIPTION_VALIDATION,
      'token-count': null,
      'tool-call-count': null,
    });
    expect(CONDITION_POLICIES.customById).toEqual({});
  });
});

describe('enforcerOf', () => {
  it("finds a custom condition's policy among its own IDs only", () => {
    for (const id of ['constructor', '__proto__', 'toString', 'hasOwnProperty']) {
      expect(enforcerOf({ id, type: 'custom' })).toBeNull();
      expect(enforcerOf({ id, type: id })).toBeNull();
    }
    expect(enforcerOf({ id: 'requests', type: 'request-count' })).toBe(SUBSCRIPTION_VALIDATION);
  });

  it('gives no policy row for a custom ID named after an Object property', () => {
    const { rows } = planEnforcement(
      [{ conditions: [custom('constructor')] }],
      new Set([SUBSCRIPTION_VALIDATION]),
    );
    expect(rows).toEqual([
      { id: 'constructor', partial: false, policy: null, status: 'noPolicy', type: 'custom' },
    ]);
    // No policy enforces it, so the plan is like an unlimited one: v2, which records its conditions.
    expect(requiredPolicies([{ conditions: [custom('constructor')] }])).toEqual([
      'subscription-validation@v2',
    ]);
  });
});

const sv = { name: SUBSCRIPTION_VALIDATION, version: 'v1' };

describe('policyAttachment', () => {
  it('counts a policy on the API, or on every operation in either shape, as attached', () => {
    const { attached, partial } = policyAttachment({
      operations: [
        { request: { policies: [sv, { name: 'cors', version: 'v1' }] } },
        { policies: [sv] },
      ],
      policies: [{ name: 'jwt-auth', version: 'v1' }],
    });
    // Each by name, and by name at its major version, for a custom condition that names one.
    expect([...attached].sort()).toEqual([
      'jwt-auth',
      'jwt-auth@v1',
      SUBSCRIPTION_VALIDATION,
      `${SUBSCRIPTION_VALIDATION}@v1`,
    ]);
    expect([...partial]).toEqual(['cors', 'cors@v1']);
  });

  it('counts a policy on some operations only as partial, not attached', () => {
    const api = { operations: [{ request: { policies: [sv] } }, {}] };
    expect(policyAttachment(api)).toEqual({
      attached: new Set(),
      partial: new Set([SUBSCRIPTION_VALIDATION, `${SUBSCRIPTION_VALIDATION}@v1`]),
    });
    expect(attachedPolicyNames(api).has(SUBSCRIPTION_VALIDATION)).toBe(false);
  });

  it('counts a global policy as attached whatever the operations hold', () => {
    const api = { operations: [{ policies: [sv] }, {}], policies: [sv] };
    expect(policyAttachment(api)).toEqual({
      attached: new Set([SUBSCRIPTION_VALIDATION, `${SUBSCRIPTION_VALIDATION}@v1`]),
      partial: new Set(),
    });
  });

  it('is empty for an API with no policies', () => {
    expect(attachedPolicyNames({}).size).toBe(0);
  });
});

describe('requiredPolicies', () => {
  it('always needs subscription-validation, once, and nothing for conditions no policy enforces', () => {
    expect(
      requiredPolicies([
        { conditions: [limit('request-count', 'requests'), limit('token-count', 'tokens')] },
        { conditions: [custom('business-hours')] },
        {},
      ]),
      // The plans with no condition a policy enforces are unlimited, so v2, which leaves the request
      // limits to subscription-request-ratelimit.
    ).toEqual(['subscription-validation@v2', 'subscription-request-ratelimit']);
  });
});

describe('planEnforcement', () => {
  const plans = [
    {
      conditions: [
        limit('token-count', 'tokens'),
        limit('request-count', 'requests'),
        custom('region'),
      ],
    },
    {
      conditions: [limit('request-count', 'requests'), custom('region'), custom('business-hours')],
    },
  ];

  it('lists each built-in type once in the API Portal order, then each custom ID once', () => {
    const { rows } = planEnforcement(plans, new Set([SUBSCRIPTION_VALIDATION]));
    expect(rows.map((row) => [row.type, row.id])).toEqual([
      ['request-count', 'requests'],
      ['token-count', 'tokens'],
      ['custom', 'region'],
      ['custom', 'business-hours'],
    ]);
  });

  it('marks request-count enforced by subscription-validation, and the rest as having no policy', () => {
    const result = planEnforcement(plans, new Set([SUBSCRIPTION_VALIDATION]));
    expect(result.validationMissing).toBe(false);
    expect(result.rows.map((row) => [row.id, row.status, row.policy])).toEqual([
      ['requests', 'enforced', SUBSCRIPTION_VALIDATION],
      ['tokens', 'noPolicy', null],
      ['region', 'noPolicy', null],
      ['business-hours', 'noPolicy', null],
    ]);
    expect(result.enforced).toBe(1);
  });

  it('marks request-count not enforced while subscription-validation is missing', () => {
    const result = planEnforcement(plans, new Set(['jwt-auth']));
    expect(result.validationMissing).toBe(true);
    expect(result.rows[0]).toMatchObject({ id: 'requests', status: 'notEnforced' });
    expect(result.enforced).toBe(0);
  });

  it('marks request-count not enforced, and why, while subscription-validation is on some resources only', () => {
    const result = planEnforcement(
      plans,
      new Set(['jwt-auth']),
      new Set([SUBSCRIPTION_VALIDATION]),
    );
    expect(result.validationMissing).toBe(false);
    expect(result.validationPartial).toBe(true);
    expect(result.rows[0]).toMatchObject({ id: 'requests', partial: true, status: 'notEnforced' });
    expect(result.enforced).toBe(0);
  });

  it('has no rows for plans with no conditions, but still says subscription-validation is missing', () => {
    const result = planEnforcement([{}, { conditions: [] }], new Set());
    expect(result.rows).toEqual([]);
    expect(result.validationMissing).toBe(true);
  });
});

describe('unenforcedConditionTypes', () => {
  it('lists the condition types no policy enforces yet, once each, custom last', () => {
    expect(
      unenforcedConditionTypes([
        { conditions: [custom('region'), limit('token-count', 'tokens')] },
        {
          conditions: [
            limit('request-count', 'requests'),
            limit('tool-call-count', 'tool-calls'),
            limit('token-count', 'tokens'),
          ],
        },
        {},
      ]),
    ).toEqual(['tool-call-count', 'token-count', 'custom']);
  });

  it('is empty for plans whose conditions are all enforced', () => {
    expect(
      unenforcedConditionTypes([{ conditions: [limit('request-count', 'requests')] }]),
    ).toEqual([]);
  });
});

describe('conditions by kind of API', () => {
  const plans = [
    {
      conditions: [
        limit('request-count', 'requests'),
        limit('tool-call-count', 'tool-calls'),
        limit('token-count', 'tokens'),
        custom('region'),
      ],
    },
  ];

  it('reads the kind from the publication {apiType}', () => {
    expect(apiKindOf('rest-api')).toBe('rest');
    expect(apiKindOf('graphql-api')).toBe('graphql');
    expect(apiKindOf('mcp-proxy')).toBe('mcp');
    expect(apiKindOf('llm-proxy')).toBe('llm');
    expect(apiKindOf('websub-api')).toBe('event');
  });

  it('applies each built-in condition only where it is counted, and custom ones everywhere', () => {
    expect(appliesTo({ type: 'tool-call-count' }, 'rest')).toBe(false);
    expect(appliesTo({ type: 'tool-call-count' }, 'mcp')).toBe(true);
    expect(appliesTo({ type: 'token-count' }, 'graphql')).toBe(false);
    expect(appliesTo({ type: 'token-count' }, 'llm')).toBe(true);
    expect(appliesTo({ type: 'request-count' }, 'event')).toBe(false);
    expect(appliesTo({ type: 'custom' }, 'rest')).toBe(true);
    expect(appliesTo({ type: 'tool-call-count' })).toBe(true);
  });

  it('marks conditions a REST API never counts as not applicable, out of the total', () => {
    const result = planEnforcement(plans, new Set([SUBSCRIPTION_VALIDATION]), new Set(), 'rest');
    expect(result.rows.map((row) => [row.id, row.status])).toEqual([
      ['requests', 'enforced'],
      ['tool-calls', 'notApplicable'],
      ['tokens', 'notApplicable'],
      ['region', 'noPolicy'],
    ]);
    expect(result.enforced).toBe(1);
    expect(result.applicable).toBe(2);
  });

  it('keeps tool-call-count on an MCP proxy', () => {
    const result = planEnforcement(plans, new Set([SUBSCRIPTION_VALIDATION]), new Set(), 'mcp');
    expect(result.rows.find((row) => row.id === 'tool-calls')?.status).toBe('noPolicy');
    expect(result.applicable).toBe(3);
  });

  it('needs no policy for a condition the kind never counts', () => {
    expect(requiredPolicies(plans, 'rest')).toEqual(['subscription-validation@v2', 'subscription-request-ratelimit']);
  });

  it('leaves out of the unenforced list the conditions the kind never counts', () => {
    expect(unenforcedConditionTypes(plans, 'rest')).toEqual(['custom']);
    expect(unenforcedConditionTypes(plans, 'llm')).toEqual(['token-count', 'custom']);
    expect(unenforcedConditionTypes(plans)).toEqual(['tool-call-count', 'token-count', 'custom']);
  });
});

describe('a custom condition that names its policy', () => {
  const regionPlan = {
    conditions: [
      {
        id: 'region-limit',
        params: { policy: { name: 'region-guard', version: 'v1' }, region: 'eu' },
        type: 'custom',
      },
    ],
  } as never;

  it('is enforced only while that policy, at that major version, is attached with subscription-validation', () => {
    const attached = policyAttachment({
      policies: [
        { name: 'subscription-validation', version: 'v1' },
        { name: 'region-guard', version: 'v1.2.0' },
      ],
    }).attached;
    expect(planEnforcement([regionPlan], attached).rows[0]).toMatchObject({
      policy: 'region-guard@v1',
      status: 'enforced',
    });
    const wrongVersion = policyAttachment({
      policies: [
        { name: 'subscription-validation', version: 'v1' },
        { name: 'region-guard', version: 'v2' },
      ],
    }).attached;
    expect(planEnforcement([regionPlan], wrongVersion).rows[0].status).toBe('notEnforced');
  });

  it('asks for that policy among the required ones, after subscription-validation v2 when the API has none', () => {
    // Only v2 records the plan's conditions for the policies after it.
    expect(requiredPolicies([regionPlan], 'rest')).toEqual([
      'subscription-validation@v2',
      'region-guard@v1',
    ]);
    expect(policyLabel('region-guard@v1')).toBe('region-guard v1');
  });

  it('keeps the subscription-validation the API already has', () => {
    const v1 = new Set(['subscription-validation', 'subscription-validation@v1']);
    expect(requiredPolicies([regionPlan], 'rest', v1)).toEqual([
      'subscription-validation',
      'region-guard@v1',
    ]);
  });

  it('asks for v2 and the rate-limit policy for request limits next to a custom condition’s policy', () => {
    const plan = {
      conditions: [
        { id: 'requests', params: {}, type: 'request-count' },
        {
          id: 'custom-name',
          params: { policy: { name: 'subscription-request-ratelimit', version: 'v1' } },
          type: 'custom',
        },
      ],
    } as never;
    expect(requiredPolicies([plan], 'rest')).toEqual([
      'subscription-validation@v2',
      'subscription-request-ratelimit@v1',
    ]);
    // A plan with request limits only gets v2 too, and the rate-limit policy enforces them.
    const requestsOnly = {
      conditions: [{ id: 'requests', params: {}, type: 'request-count' }],
    } as never;
    expect(requiredPolicies([requestsOnly], 'rest')).toEqual([
      'subscription-validation@v2',
      'subscription-request-ratelimit',
    ]);
  });

  it('asks for v2 for unlimited plans, and keeps the version an API already has', () => {
    const unlimited = { conditions: [] } as never;
    const requestsOnly = {
      conditions: [{ id: 'requests', params: {}, type: 'request-count' }],
    } as never;
    // A tool-call limit is not counted on a REST API, so the plan is unlimited there.
    const toolsOnly = {
      conditions: [{ id: 'tool-calls', params: {}, type: 'tool-call-count' }],
    } as never;
    expect(requiredPolicies([unlimited], 'rest')).toEqual(['subscription-validation@v2']);
    expect(requiredPolicies([{} as never], 'rest')).toEqual(['subscription-validation@v2']);
    expect(requiredPolicies([toolsOnly], 'rest')).toEqual(['subscription-validation@v2']);
    // Next to a plan with request limits only, still v2: v1 is not for unlimited plans, and the request
    // limits are then enforced by subscription-request-ratelimit.
    expect(requiredPolicies([unlimited, requestsOnly], 'rest')).toEqual([
      'subscription-validation@v2',
      'subscription-request-ratelimit',
    ]);
    // Request limits alone get v2 too: an API with no subscription-validation always gets v2.
    expect(requiredPolicies([requestsOnly, requestsOnly], 'rest')).toEqual([
      'subscription-validation@v2',
      'subscription-request-ratelimit',
    ]);
    // An API that has v1 keeps it.
    expect(requiredPolicies([unlimited], 'rest', new Set([SUBSCRIPTION_VALIDATION]))).toEqual([
      SUBSCRIPTION_VALIDATION,
    ]);
  });
});

describe('unavailablePolicies', () => {
  const keys = ['region-guard@v1'];
  const hubMissing = new Map([['region-guard', null]]);

  it('allows a policy synced from a gateway, though the Policy Hub lacks it', () => {
    expect(
      unavailablePolicies(keys, {
        customPolicies: [{ name: 'region-guard', version: 'v1.0' }],
        hubVersions: hubMissing,
      }),
    ).toEqual([]);
  });

  it('allows a policy the Policy Hub has at that major version', () => {
    expect(
      unavailablePolicies(keys, {
        customPolicies: [],
        hubVersions: new Map([['region-guard', ['1.2']]]),
      }),
    ).toEqual([]);
  });

  it('lists a policy in neither, or at another major version only', () => {
    expect(unavailablePolicies(keys, { customPolicies: [], hubVersions: hubMissing })).toEqual(keys);
    expect(
      unavailablePolicies(keys, {
        customPolicies: [{ name: 'region-guard', version: 'v2.0' }],
        hubVersions: new Map([['region-guard', ['2.0']]]),
      }),
    ).toEqual(keys);
  });

  it('lists nothing while either source is unknown', () => {
    expect(unavailablePolicies(keys, { hubVersions: hubMissing })).toEqual([]);
    expect(unavailablePolicies(keys, { customPolicies: [], hubVersions: new Map() })).toEqual([]);
  });

  it('never lists a policy named without a version (a built-in condition’s)', () => {
    expect(
      unavailablePolicies(['subscription-validation'], {
        customPolicies: [],
        hubVersions: new Map([['subscription-validation', null]]),
      }),
    ).toEqual([]);
  });
});
