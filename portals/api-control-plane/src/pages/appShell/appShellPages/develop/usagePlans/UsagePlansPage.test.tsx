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

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ApiScopeProvider } from '@/api/core/ApiScopeProvider';
import { resetHttpClient } from '@/api/core/http';
import {
  accepts,
  aCustomPolicy,
  aGraphQLApiDetail,
  aRestApi,
  aSubscriptionPlan,
  collection,
  failure,
  recorder,
  resource,
} from '@/test/msw';
import { policyHubHandlers, stubHubFetch } from '@/test/policyHub';
import { server } from '@/test/server';
import { renderWithProviders, screen, waitFor, within } from '@/test/utils';
import {
  GraphqlUsagePlansPanel,
  graphqlUsagePlansMetadata,
  UsagePlansPanel,
} from './UsagePlansPage';

const ORG = 'api-platform-demo';

const window10 = { limits: [{ count: 10, timeAmount: 1, timeUnit: 'MINUTE' }], onExceed: 'reject' };
const gold = aSubscriptionPlan({
  conditions: [{ id: 'requests', params: window10, type: 'request-count' }],
  description: 'For production traffic.',
  displayName: 'Gold',
  id: 'gold',
});
const silver = aSubscriptionPlan({
  conditions: [{ id: 'requests', params: window10, type: 'request-count' }],
  displayName: 'Silver',
  id: 'silver',
});
const legacy = aSubscriptionPlan({ displayName: 'Legacy', id: 'legacy', status: 'INACTIVE' });

const renderPanel = (overrides: Parameters<typeof aRestApi>[0] = {}) => {
  const api = aRestApi({ policies: [{ name: 'cors', params: {}, version: 'v1' }], ...overrides });
  return {
    api,
    ...renderWithProviders(
      <ApiScopeProvider orgId={ORG}>
        <UsagePlansPanel api={api} />
      </ApiScopeProvider>,
    ),
  };
};

beforeEach(() => {
  resetHttpClient();
  server.use(
    collection('/subscription-plans', [gold, silver, legacy]),
    collection('/api-publications', []),
    // region-guard, which the custom conditions below name, is not in the Policy Hub but is synced
    // from a gateway.
    ...policyHubHandlers([]),
    collection('/gateway-custom-policies', [
      aCustomPolicy({ name: 'region-guard', version: 'v1' }),
    ]),
  );
  stubHubFetch();
});

afterEach(() => {
  vi.restoreAllMocks();
});

const rowOf = (name: string) => screen.getByText(name).closest('tr') as HTMLElement;
/** Waits for the detach warning to close (its fade-out keeps the page hidden from queries). */
const warningClosed = () =>
  waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: /Remove (this plan|these plans)\?/ }),
    ).not.toBeInTheDocument(),
  );
const boxOf = async (name: string) => {
  await screen.findByText(name);
  return within(rowOf(name)).getByRole('checkbox');
};

describe('UsagePlansPanel', () => {
  it('lists the active plans with their descriptions, ticking those the API offers', async () => {
    renderPanel({ subscriptionPlans: [{ id: 'silver' }] });

    expect(await boxOf('Silver')).toBeChecked();
    expect(await boxOf('Gold')).not.toBeChecked();
    expect(screen.queryByText('Legacy')).not.toBeInTheDocument();
    expect(screen.getByText('For production traffic.')).toBeInTheDocument();
    expect(screen.queryByText('Required by usage plans')).not.toBeInTheDocument();
    expect(screen.getByText('Choose the subscription plans this API offers.')).toBeInTheDocument();
    expect(screen.getByText(/of 2 plans attached/)).toBeInTheDocument();
  });

  describe('a deprecated plan', () => {
    const bronze = aSubscriptionPlan({ deprecated: true, displayName: 'Bronze', id: 'bronze' });

    it('is not offered for attaching', async () => {
      server.use(collection('/subscription-plans', [gold, silver, bronze]));
      renderPanel();

      await screen.findByText('Gold');
      expect(screen.queryByText('Bronze')).not.toBeInTheDocument();
      expect(screen.getByText(/of 2 plans attached/)).toBeInTheDocument();
    });

    it('stays listed while attached, marked Deprecated, and once detached is not offered again', async () => {
      const updates = recorder();
      server.use(collection('/subscription-plans', [gold, silver, bronze]));
      const { api, user } = renderPanel({
        subscriptionPlans: [
          { displayName: 'Gold', id: 'gold', sourceStatus: 'UNCHANGED' },
          { displayName: 'Bronze', id: 'bronze', sourceStatus: 'DEPRECATED' },
        ],
      });
      server.use(accepts('put', '/rest-apis/:restApiId', api, { record: updates }));

      expect(await boxOf('Bronze')).toBeChecked();
      expect(await boxOf('Bronze')).toBeEnabled();
      expect(within(rowOf('Bronze')).getByText('Deprecated')).toBeInTheDocument();
      expect(within(rowOf('Gold')).queryByText('Deprecated')).not.toBeInTheDocument();

      await user.click(await boxOf('Bronze'));
      // Unticking it warns first: once saved, it can't be attached again.
      const warning = await screen.findByRole('dialog');
      expect(warning).toHaveTextContent(
        '“Bronze” is deprecated. If you remove it and save, you can’t attach it to this API again.',
      );
      await user.click(within(warning).getByRole('button', { name: 'Remove' }));
      await warningClosed();
      // Struck through until saved; Bronze needs no policy Gold doesn't, so no removal is offered.
      expect(await boxOf('Bronze')).not.toBeChecked();
      expect(rowOf('Bronze')).toHaveAttribute('data-detaching', 'true');
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument();

      await user.click(await screen.findByRole('button', { name: 'Save changes' }));
      await waitFor(() => expect(updates.count()).toBe(1));
      expect(JSON.parse(updates.last()?.body ?? '{}')).toMatchObject({
        subscriptionPlans: [{ id: 'gold' }],
      });
      // Saved, it leaves the list.
      await waitFor(() => expect(screen.queryByText('Bronze')).not.toBeInTheDocument());
    });

    it('is recognized from the API’s reference alone', async () => {
      // The plan list may not say so yet: the API's reference does.
      server.use(
        collection('/subscription-plans', [gold, silver, { ...bronze, deprecated: undefined }]),
      );
      renderPanel({
        subscriptionPlans: [{ displayName: 'Bronze', id: 'bronze', sourceStatus: 'DEPRECATED' }],
      });

      expect(await boxOf('Bronze')).toBeChecked();
      expect(within(rowOf('Bronze')).getByText('Deprecated')).toBeInTheDocument();
    });
  });

  it('detaches any plan, also one an API Portal’s listing or draft offers', async () => {
    const portal = {
      apiPortalId: 'default',
      apiPortalName: 'Default API Portal',
      status: 'PUBLISHED',
    };
    server.use(
      collection('/api-publications', [portal]),
      resource('/api-portals/:apiPortalId/apis/:apiType/:apiId/draft', {
        subscriptionPlans: [{ displayName: 'Gold', id: 'gold' }],
      }),
      resource('/api-portals/:apiPortalId/apis/:apiType/:apiId/publication', {
        subscriptionPlans: [{ displayName: 'Silver', id: 'silver' }],
      }),
    );
    const { user } = renderPanel({ subscriptionPlans: [{ id: 'silver' }, { id: 'gold' }] });

    expect(await boxOf('Silver')).toBeEnabled();
    expect(await boxOf('Gold')).toBeEnabled();
    await user.click(await screen.findByRole('checkbox', { name: 'Detach all plans' }));
    expect(await boxOf('Silver')).not.toBeChecked();
    expect(await boxOf('Gold')).not.toBeChecked();
  });

  it('marks an attached plan since deprecated or made inactive with a status chip, and drops it once unticked', async () => {
    const retired = aSubscriptionPlan({ deprecated: true, displayName: 'Retired', id: 'retired' });
    const paused = aSubscriptionPlan({ displayName: 'Paused', id: 'paused', status: 'INACTIVE' });
    server.use(collection('/subscription-plans', [gold, retired, paused]));
    const { user } = renderPanel({ subscriptionPlans: [{ id: 'retired' }, { id: 'paused' }] });

    const chipOf = (name: string, label: string) => within(rowOf(name)).getByText(label);
    await screen.findByText('Retired');
    expect(chipOf('Retired', 'Deprecated')).toBeInTheDocument();
    expect(chipOf('Paused', 'Inactive')).toBeInTheDocument();
    expect(within(rowOf('Gold')).queryByText(/Deprecated|Inactive/)).not.toBeInTheDocument();

    // Unticking an inactive plan warns first; Cancel keeps it attached.
    await user.click(await boxOf('Paused'));
    let warning = await screen.findByRole('dialog');
    expect(warning).toHaveTextContent(
      '“Paused” is inactive. If you remove it and save, you can’t attach it to this API again unless the plan is activated.',
    );
    await user.click(within(warning).getByRole('button', { name: 'Cancel' }));
    await warningClosed();
    expect(await boxOf('Paused')).toBeChecked();

    // Remove strikes it through; Discard brings it back.
    await user.click(await boxOf('Retired'));
    warning = await screen.findByRole('dialog');
    await user.click(within(warning).getByRole('button', { name: 'Remove' }));
    await warningClosed();
    const policyPrompt = screen.queryByRole('dialog');
    if (policyPrompt) await user.click(within(policyPrompt).getByRole('button', { name: 'Keep' }));
    expect(await boxOf('Retired')).not.toBeChecked();
    expect(rowOf('Retired')).toHaveAttribute('data-detaching', 'true');
    await user.click(screen.getByRole('button', { name: 'Discard' }));
    expect(await boxOf('Retired')).toBeChecked();
    expect(rowOf('Retired')).not.toHaveAttribute('data-detaching');
  });

  it('searches the plans by name, description or id; select all acts on the matches only', async () => {
    const { user } = renderPanel({ subscriptionPlans: [{ id: 'silver' }] });
    await screen.findByText('Gold');
    const search = screen.getByPlaceholderText('Search plans');

    await user.type(search, 'production');
    expect(screen.getByText('Gold')).toBeInTheDocument();
    expect(screen.queryByText('Silver')).not.toBeInTheDocument();

    // Select all ticks Gold, the only match, and keeps Silver ticked.
    await user.click(screen.getByRole('checkbox', { name: 'Attach all plans' }));
    const prompt = screen.queryByRole('dialog');
    if (prompt) await user.click(within(prompt).getByRole('button', { name: 'Skip' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await user.clear(search);
    expect(await boxOf('Gold')).toBeChecked();
    expect(await boxOf('Silver')).toBeChecked();

    await user.type(search, 'nothing like this');
    expect(screen.getByText('No matching plans')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Clear search' }));
    expect(await boxOf('Silver')).toBeChecked();
  });

  it('lists the attached plans first (active, then inactive, then deprecated), then the rest in plan order, paginated', async () => {
    const retired = aSubscriptionPlan({ deprecated: true, displayName: 'Retired', id: 'retired' });
    const paused = aSubscriptionPlan({ displayName: 'Paused', id: 'paused', status: 'INACTIVE' });
    const extra = Array.from({ length: 8 }, (_, index) =>
      aSubscriptionPlan({ displayName: `Extra ${index + 1}`, id: `extra-${index + 1}` }),
    );
    server.use(collection('/subscription-plans', [gold, retired, ...extra, paused, silver]));
    const { user } = renderPanel({
      subscriptionPlans: [{ id: 'retired' }, { id: 'paused' }, { id: 'silver' }],
    });

    await screen.findByText('Silver');
    const names = () =>
      screen
        .getAllByRole('row')
        .slice(1)
        .map((row) => row.querySelectorAll('td')[1].querySelector('p')?.textContent);
    expect(names()).toEqual(['Silver', 'Paused', 'Retired', 'Gold', 'Extra 1']);
    expect(screen.getByText('1–5 of 12')).toBeInTheDocument();

    // A plan ticked stays where it is until saved.
    await user.click(await boxOf('Gold'));
    const prompt = screen.queryByRole('dialog');
    if (prompt) await user.click(within(prompt).getByRole('button', { name: 'Skip' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(names()[3]).toBe('Gold');

    await user.click(screen.getByRole('button', { name: 'Next page' }));
    expect(names()).toEqual(['Extra 2', 'Extra 3', 'Extra 4', 'Extra 5', 'Extra 6']);
  });

  it('treats an expired plan as inactive: not offered anew, chipped while attached, gone once unticked', async () => {
    const past = new Date(Date.now() - 24 * 60 * 60 * 1000).toISOString();
    const lapsed = aSubscriptionPlan({ displayName: 'Lapsed', expiryTime: past, id: 'lapsed' });
    const ended = aSubscriptionPlan({ displayName: 'Ended', expiryTime: past, id: 'ended' });
    server.use(collection('/subscription-plans', [gold, lapsed, ended]));
    const { api, user } = renderPanel({ subscriptionPlans: [{ id: 'lapsed' }] });
    server.use(accepts('put', '/rest-apis/:restApiId', api));

    await screen.findByText('Lapsed');
    expect(within(rowOf('Lapsed')).getByText('Expired')).toBeInTheDocument();
    // Not attached and expired: not offered.
    expect(screen.queryByText('Ended')).not.toBeInTheDocument();

    await user.click(await boxOf('Lapsed'));
    const warning = await screen.findByRole('dialog');
    expect(warning).toHaveTextContent(
      '“Lapsed” has expired. If you remove it and save, you can’t attach it to this API again.',
    );
    await user.click(within(warning).getByRole('button', { name: 'Remove' }));
    await warningClosed();
    const policyPrompt = screen.queryByRole('dialog');
    if (policyPrompt) await user.click(within(policyPrompt).getByRole('button', { name: 'Keep' }));
    expect(await boxOf('Lapsed')).not.toBeChecked();
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(screen.queryByText('Lapsed')).not.toBeInTheDocument());
  });

  it('lists only the required policies the API has not attached yet', async () => {
    renderPanel({ subscriptionPlans: [{ id: 'silver' }] });

    const note = (
      await screen.findByText('You have not yet attached the following required policies:')
    ).closest('[role="alert"]') as HTMLElement;
    expect(
      within(note)
        .getAllByRole('listitem')
        .map((item) => item.getAttribute('aria-label')),
    ).toEqual(['subscription-validation v2', 'subscription-request-ratelimit v1']);
  });

  it('shows no missing-policy note once the policies are attached', async () => {
    renderPanel({
      policies: [{ name: 'subscription-validation', params: {}, version: 'v1' }],
      subscriptionPlans: [{ id: 'silver' }],
    });

    await screen.findByText('Silver');
    expect(
      screen.queryByText('You have not yet attached the following required policies:'),
    ).not.toBeInTheDocument();
  });

  it('offers to attach the policies a ticked plan needs, as a list, and attaches them on confirm', async () => {
    const { user } = renderPanel();

    await user.click(await boxOf('Gold'));

    const dialog = await screen.findByRole('dialog');
    expect(dialog).toHaveTextContent(
      'Gold needs these policies, which this API does not have yet.',
    );
    expect(
      within(dialog)
        .getAllByRole('listitem')
        .map((item) => item.getAttribute('aria-label')),
    ).toEqual(['subscription-validation v2', 'subscription-request-ratelimit v1']);
    expect(dialog).toHaveTextContent(
      'They are added to the API’s global policies. Save and deploy the API for them to take effect.',
    );
    await user.click(within(dialog).getByRole('button', { name: 'Attach policies' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(
      screen.queryByText('You have not yet attached the following required policies:'),
    ).not.toBeInTheDocument();
  });

  it('does not offer a custom condition’s policy that is neither in the Policy Hub nor synced from a gateway', async () => {
    const regional = aSubscriptionPlan({
      conditions: [
        {
          id: 'region-limit',
          params: { policy: { name: 'region-guard', version: 'v1' } },
          type: 'custom',
        },
      ],
      displayName: 'Regional',
      id: 'regional',
    });
    server.use(
      collection('/subscription-plans', [regional, gold]),
      collection('/gateway-custom-policies', [
        aCustomPolicy({ name: 'region-guard', version: 'v2' }),
      ]),
    );
    renderPanel({ policies: [], subscriptionPlans: [{ id: 'regional' }] });

    expect(
      await screen.findByText(/aren’t in the Policy Hub or synced from any gateway/),
    ).toBeInTheDocument();
    const [missing, unavailable] = screen.getAllByRole('alert');
    expect(
      within(missing)
        .getAllByRole('listitem')
        .map((item) => item.getAttribute('aria-label')),
    ).toEqual(['subscription-validation v2']);
    expect(
      within(unavailable)
        .getAllByRole('listitem')
        .map((item) => item.getAttribute('aria-label')),
    ).toEqual(['region-guard v1']);
    expect(within(unavailable).queryByRole('button')).not.toBeInTheDocument();
  });

  it('offers v2 for an unlimited plan, also when it is ticked after a plan whose policies were skipped', async () => {
    const open = aSubscriptionPlan({ conditions: [], displayName: 'Open', id: 'open' });
    const regional = aSubscriptionPlan({
      conditions: [
        {
          id: 'region-limit',
          params: { policy: { name: 'region-guard', version: 'v1' } },
          type: 'custom',
        },
      ],
      displayName: 'Regional',
      id: 'regional',
    });
    server.use(collection('/subscription-plans', [open, regional, gold]));
    const { user } = renderPanel();
    const labels = (dialog: HTMLElement) =>
      within(dialog)
        .getAllByRole('listitem')
        .map((item) => item.getAttribute('aria-label'));

    await user.click(await boxOf('Regional'));
    let dialog = await screen.findByRole('dialog');
    expect(labels(dialog)).toEqual(['subscription-validation v2', 'region-guard v1']);
    await user.click(within(dialog).getByRole('button', { name: 'Skip' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    // Not v1: the ticked Regional plan needs v2, and Open needs nothing more.
    await user.click(await boxOf('Open'));
    dialog = await screen.findByRole('dialog');
    expect(dialog).toHaveTextContent(
      'Open needs these policies, which this API does not have yet.',
    );
    expect(labels(dialog)).toEqual(['subscription-validation v2']);
    await user.click(within(dialog).getByRole('button', { name: 'Skip' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    // Gold alone gets v1, which enforces its request limits itself; next to Regional it needs v2,
    // and with v2 the rate-limit policy for those limits.
    await user.click(await boxOf('Gold'));
    dialog = await screen.findByRole('dialog');
    expect(labels(dialog)).toEqual([
      'subscription-validation v2',
      'subscription-request-ratelimit v1',
    ]);
  });

  it('follows a refetched API while unedited, and keeps unsaved edits otherwise', async () => {
    const { api, rerender, user } = renderPanel({ subscriptionPlans: [{ id: 'silver' }] });
    expect(await boxOf('Silver')).toBeChecked();

    // Another session swapped Silver for Gold: the unedited panel shows what the API now holds.
    const swapped = { ...api, subscriptionPlans: [{ id: 'gold' }] };
    rerender(
      <ApiScopeProvider orgId={ORG}>
        <UsagePlansPanel api={swapped} />
      </ApiScopeProvider>,
    );
    expect(await boxOf('Gold')).toBeChecked();
    expect(await boxOf('Silver')).not.toBeChecked();
    expect(screen.queryByRole('button', { name: 'Discard' })).not.toBeInTheDocument();

    // With an unsaved edit, a refetch leaves the panel as the user has it.
    await user.click(await boxOf('Silver'));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', { name: 'Skip' }),
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    rerender(
      <ApiScopeProvider orgId={ORG}>
        <UsagePlansPanel api={{ ...api, subscriptionPlans: [] }} />
      </ApiScopeProvider>,
    );
    expect(await boxOf('Gold')).toBeChecked();
    expect(await boxOf('Silver')).toBeChecked();
  });

  it('keeps the plan ticked but adds no policy when the offer is declined', async () => {
    const { user } = renderPanel();

    await user.click(await boxOf('Gold'));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', { name: 'Skip' }),
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    expect(await boxOf('Gold')).toBeChecked();
    expect(
      await screen.findByText('You have not yet attached the following required policies:'),
    ).toBeInTheDocument();
  });

  it('offers the skipped policies again from the warning’s Attach, and attaches them on confirm', async () => {
    const { user } = renderPanel();

    await user.click(await boxOf('Gold'));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', { name: 'Skip' }),
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    const note = (
      await screen.findByText('You have not yet attached the following required policies:')
    ).closest('[role="alert"]') as HTMLElement;
    await user.click(within(note).getByRole('button', { name: 'Attach' }));

    const dialog = await screen.findByRole('dialog');
    expect(dialog).toHaveTextContent(
      'Gold needs these policies, which this API does not have yet.',
    );
    expect(
      within(dialog)
        .getAllByRole('listitem')
        .map((item) => item.getAttribute('aria-label')),
    ).toEqual(['subscription-validation v2', 'subscription-request-ratelimit v1']);
    // Hidden while the dialog is open.
    expect(
      screen.queryByText('You have not yet attached the following required policies:'),
    ).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Attach policies' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(
      screen.queryByText('You have not yet attached the following required policies:'),
    ).not.toBeInTheDocument();
  });

  it('offers removal, as a list, only once no ticked plan needs the policy', async () => {
    const { user } = renderPanel({
      policies: [{ name: 'subscription-validation', params: {}, version: 'v1' }],
      subscriptionPlans: [{ id: 'gold' }, { id: 'silver' }],
    });

    await user.click(await boxOf('Gold'));
    // Silver still needs subscription-validation.
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();

    await user.click(await boxOf('Silver'));
    const dialog = await screen.findByRole('dialog');
    expect(dialog).toHaveTextContent('No plan attached to this API uses these policies any more.');
    expect(
      within(dialog)
        .getAllByRole('listitem')
        .map((item) => item.getAttribute('aria-label')),
    ).toEqual(['subscription-validation v1']);
    expect(dialog).toHaveTextContent(
      'They are removed from the API’s global policies when you save.',
    );
    await user.click(within(dialog).getByRole('button', { name: 'Remove policies' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('attaching every plan at once asks once, for all of them', async () => {
    const { user } = renderPanel();

    await screen.findByText('Gold');
    await user.click(await screen.findByRole('checkbox', { name: 'Attach all plans' }));

    const dialog = await screen.findByRole('dialog');
    expect(dialog).toHaveTextContent(
      'The selected plans need these policies, which this API does not have yet.',
    );
    await user.click(within(dialog).getByRole('button', { name: 'Skip' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(await boxOf('Gold')).toBeChecked();
    expect(await boxOf('Silver')).toBeChecked();
  });

  it('saves what the draft did not change as last received, and Discard settles on it', async () => {
    const opA = { name: '/a', request: { method: 'GET' as const, path: '/a', policies: [] } };
    const opB = { name: '/b', request: { method: 'GET' as const, path: '/b', policies: [] } };
    const updates = recorder();
    const { api, rerender, user } = renderPanel({ operations: [opA] });
    server.use(accepts('put', '/rest-apis/:restApiId', api, { record: updates }));

    // A plan-only edit: the policy offer is skipped.
    await user.click(await boxOf('Gold'));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', { name: 'Skip' }),
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    // Meanwhile another session adds a resource and an API-level policy.
    const changed = {
      ...api,
      operations: [opA, opB],
      policies: [...(api.policies ?? []), { name: 'add-headers', params: {}, version: 'v1' }],
    };
    rerender(
      <ApiScopeProvider orgId={ORG}>
        <UsagePlansPanel api={changed} />
      </ApiScopeProvider>,
    );
    await user.click(await screen.findByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(updates.count()).toBe(1));
    const body = JSON.parse(updates.last()?.body ?? '{}');
    expect(body.subscriptionPlans).toEqual([{ id: 'gold' }]);
    expect(body.operations.map((op: { request: { path: string } }) => op.request.path)).toEqual([
      '/a',
      '/b',
    ]);
    expect(body.policies.map((policy: { name: string }) => policy.name)).toEqual([
      'cors',
      'add-headers',
    ]);
  });

  it('refuses a save whose plan edit conflicts with plans changed elsewhere', async () => {
    const updates = recorder();
    const { api, rerender, user } = renderPanel({ subscriptionPlans: [{ id: 'silver' }] });
    server.use(accepts('put', '/rest-apis/:restApiId', api, { record: updates }));
    await user.click(await boxOf('Gold'));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', { name: 'Skip' }),
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    rerender(
      <ApiScopeProvider orgId={ORG}>
        <UsagePlansPanel api={{ ...api, subscriptionPlans: [] }} />
      </ApiScopeProvider>,
    );

    await user.click(await screen.findByRole('button', { name: 'Save changes' }));
    expect(await screen.findByText(/were changed elsewhere since you started/)).toBeInTheDocument();
    expect(updates.count()).toBe(0);
  });

  it('settles on the API as last received when an edit is discarded after a refetch', async () => {
    const { api, rerender, user } = renderPanel({ subscriptionPlans: [{ id: 'silver' }] });
    await user.click(await boxOf('Gold'));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', { name: 'Skip' }),
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    rerender(
      <ApiScopeProvider orgId={ORG}>
        <UsagePlansPanel api={{ ...api, subscriptionPlans: [] }} />
      </ApiScopeProvider>,
    );

    await user.click(await screen.findByRole('button', { name: 'Discard' }));
    expect(await boxOf('Silver')).not.toBeChecked();
    expect(await boxOf('Gold')).not.toBeChecked();
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: 'Discard' })).not.toBeInTheDocument(),
    );
  });

  it('saves the plans and policies in one update of the API', async () => {
    const updates = recorder();
    const { api, user } = renderPanel();
    server.use(accepts('put', '/rest-apis/:restApiId', api, { record: updates }));

    await user.click(await boxOf('Gold'));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', { name: 'Attach policies' }),
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await user.click(await screen.findByRole('button', { name: 'Save changes' }));

    await waitFor(() => expect(updates.count()).toBe(1));
    expect(JSON.parse(updates.last()?.body ?? '{}')).toMatchObject({
      policies: [
        { name: 'cors', version: 'v1' },
        {
          name: 'subscription-validation',
          params: { subscriptionKeyHeader: 'Subscription-Key' },
          version: 'v2',
        },
        { name: 'subscription-request-ratelimit', version: 'v1' },
      ],
      subscriptionPlans: [{ id: 'gold' }],
    });
  });

  describe('subscription-validation on the resources', () => {
    const regional = aSubscriptionPlan({
      conditions: [
        {
          id: 'region',
          params: { policy: { name: 'region-guard', version: 'v1' } },
          type: 'custom',
        },
      ],
      displayName: 'Regional',
      id: 'regional',
    });
    const sv = (header: string) => ({
      name: 'subscription-validation',
      params: { subscriptionKeyHeader: header },
      version: 'v1',
    });
    const op = (
      path: string,
      policies: { name: string; params: Record<string, unknown>; version: string }[],
    ) => ({
      name: path,
      request: { method: 'GET' as const, path, policies },
    });
    beforeEach(() => server.use(collection('/subscription-plans', [regional])));

    it('moves it to the API, listed as moved, and saves it once with its key header', async () => {
      const updates = recorder();
      const { api, user } = renderPanel({
        operations: [
          op('/a', [sv('X-Key')]),
          op('/b', [{ name: 'cors', params: {}, version: 'v1' }, sv('X-Key')]),
        ],
      });
      server.use(accepts('put', '/rest-apis/:restApiId', api, { record: updates }));

      await user.click(await boxOf('Regional'));
      const dialog = await screen.findByRole('dialog');
      expect(
        within(dialog)
          .getAllByRole('listitem')
          .map((item) => item.getAttribute('aria-label')),
      ).toEqual(['subscription-validation v1', 'region-guard v1']);
      expect(within(dialog).getAllByRole('listitem')[0]).toHaveTextContent(
        'Moved from the API’s resources to the API',
      );
      expect(within(dialog).getAllByRole('listitem')[1]).not.toHaveTextContent('Moved');
      await user.click(within(dialog).getByRole('button', { name: 'Attach policies' }));
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
      await user.click(await screen.findByRole('button', { name: 'Save changes' }));

      await waitFor(() => expect(updates.count()).toBe(1));
      const body = JSON.parse(updates.last()?.body ?? '{}') as {
        operations: { request: { policies?: { name: string }[] } }[];
        policies: { name: string; params?: unknown }[];
      };
      // Validation first, before the policy that reads it; the header the resources used is kept.
      expect(body.policies.map((policy) => policy.name)).toEqual([
        'subscription-validation',
        'cors',
        'region-guard',
      ]);
      expect(body.policies[0].params).toEqual({ subscriptionKeyHeader: 'X-Key' });
      // The custom policy is told which condition it enforces.
      expect(body.policies[2].params).toEqual({ conditionName: 'region' });
      expect(
        body.operations.map((o) => (o.request.policies ?? []).map((policy) => policy.name)),
      ).toEqual([[], ['cors']]);
    });

    it('attaches nothing when only some resources have it, and points to the Policies page', async () => {
      const { user } = renderPanel({ operations: [op('/a', [sv('X-Key')]), op('/b', [])] });

      await user.click(await boxOf('Regional'));
      const dialog = await screen.findByRole('dialog');
      expect(dialog).toHaveTextContent('Attach the policies on the Policies page');
      expect(dialog).toHaveTextContent(
        'Only some of this API’s resources have Subscription Validation',
      );
      expect(
        within(dialog)
          .getAllByRole('listitem')
          .map((item) => item.getAttribute('aria-label')),
      ).toEqual(['region-guard v1']);
      await user.click(within(dialog).getByRole('button', { name: 'OK' }));
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
      expect(await boxOf('Regional')).toBeChecked();
      const note = (
        await screen.findByText('You have not yet attached the following required policies:')
      ).closest('[role="alert"]') as HTMLElement;
      // The warning's Attach points to the Policies page too.
      await user.click(within(note).getByRole('button', { name: 'Attach' }));
      expect(await screen.findByRole('dialog')).toHaveTextContent(
        'Attach the policies on the Policies page',
      );
    });

    it('attaches nothing when the resources configure it differently', async () => {
      const updates = recorder();
      const { api, user } = renderPanel({
        operations: [op('/a', [sv('X-Key')]), op('/b', [sv('Y-Key')])],
      });
      server.use(accepts('put', '/rest-apis/:restApiId', api, { record: updates }));

      await user.click(await boxOf('Regional'));
      const dialog = await screen.findByRole('dialog');
      expect(dialog).toHaveTextContent('configure Subscription Validation differently');
      await user.click(within(dialog).getByRole('button', { name: 'OK' }));
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
      await user.click(await screen.findByRole('button', { name: 'Save changes' }));

      await waitFor(() => expect(updates.count()).toBe(1));
      const body = JSON.parse(updates.last()?.body ?? '{}') as {
        operations: { request: { policies?: { params?: unknown }[] } }[];
        policies: { name: string }[];
      };
      expect(body.policies.map((policy) => policy.name)).toEqual(['cors']);
      expect(body.operations.map((o) => o.request.policies?.[0]?.params)).toEqual([
        { subscriptionKeyHeader: 'X-Key' },
        { subscriptionKeyHeader: 'Y-Key' },
      ]);
    });

    it('leaves the resources alone when the API already has it', async () => {
      const { user } = renderPanel({
        operations: [op('/a', [sv('X-Key')])],
        policies: [sv('Subscription-Key')],
      });

      await user.click(await boxOf('Regional'));
      const dialog = await screen.findByRole('dialog');
      expect(
        within(dialog)
          .getAllByRole('listitem')
          .map((item) => item.getAttribute('aria-label')),
      ).toEqual(['region-guard v1']);
      expect(dialog).not.toHaveTextContent('Moved');
    });
  });

  describe('subscription-validation v2 on the API', () => {
    const v2 = {
      name: 'subscription-validation',
      params: { subscriptionKeyHeader: 'Subscription-Key' },
      version: 'v2',
    };

    it('warns that request limits need subscription-request-ratelimit, since v2 enforces none', async () => {
      renderPanel({ policies: [v2], subscriptionPlans: [{ id: 'silver' }] });

      const note = (
        await screen.findByText('You have not yet attached the following required policies:')
      ).closest('[role="alert"]') as HTMLElement;
      expect(
        within(note)
          .getAllByRole('listitem')
          .map((item) => item.getAttribute('aria-label')),
      ).toEqual(['subscription-request-ratelimit v1']);
    });

    it('offers subscription-request-ratelimit when a plan with request limits is ticked, and attaches it after v2', async () => {
      const updates = recorder();
      const { api, user } = renderPanel({ policies: [v2] });
      server.use(accepts('put', '/rest-apis/:restApiId', api, { record: updates }));

      await user.click(await boxOf('Gold'));
      const dialog = await screen.findByRole('dialog');
      expect(
        within(dialog)
          .getAllByRole('listitem')
          .map((item) => item.getAttribute('aria-label')),
      ).toEqual(['subscription-request-ratelimit v1']);
      await user.click(within(dialog).getByRole('button', { name: 'Attach policies' }));
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
      await user.click(await screen.findByRole('button', { name: 'Save changes' }));

      await waitFor(() => expect(updates.count()).toBe(1));
      const body = JSON.parse(updates.last()?.body ?? '{}') as {
        policies: { name: string; version: string }[];
      };
      expect(body.policies.map((policy) => `${policy.name} ${policy.version}`)).toEqual([
        'subscription-validation v2',
        'subscription-request-ratelimit v1',
      ]);
    });
  });

  it('cannot change a gateway-owned API', async () => {
    renderPanel({ readOnly: true });
    expect(await boxOf('Gold')).toBeDisabled();
    expect(screen.queryByRole('button', { name: 'Save changes' })).not.toBeInTheDocument();
  });
});

describe('GraphqlUsagePlansPanel', () => {
  const renderGraphql = (
    overrides: Parameters<typeof aGraphQLApiDetail>[0] = {},
    sdl = resource('/graphql-apis/:graphqlApiId/sdl', { sdl: 'type Query { a: String }' }),
  ) => {
    const api = aGraphQLApiDetail({
      id: 'countries',
      policies: [],
      schemaSource: 'introspection',
      subscriptionPlans: [],
      ...overrides,
    });
    server.use(sdl);
    return {
      api,
      ...renderWithProviders(
        <ApiScopeProvider orgId={ORG}>
          <GraphqlUsagePlansPanel api={api} />
        </ApiScopeProvider>,
      ),
    };
  };

  it('lists the plans and offers the policies a ticked plan needs, as for a REST API', async () => {
    const { user } = renderGraphql();

    await user.click(await boxOf('Gold'));
    const dialog = await screen.findByRole('dialog');
    expect(
      within(dialog)
        .getAllByRole('listitem')
        .map((item) => item.getAttribute('aria-label')),
    ).toEqual(['subscription-validation v2', 'subscription-request-ratelimit v1']);
  });

  it('saves through the GraphQL update endpoint', async () => {
    const updates = recorder();
    const { api, user } = renderGraphql();
    server.use(accepts('put', '/graphql-apis/:graphqlApiId', api, { record: updates }));
    await user.click(await boxOf('Gold'));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', { name: 'Attach policies' }),
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await user.click(await screen.findByRole('button', { name: 'Save changes' }));

    await waitFor(() => expect(updates.count()).toBe(1));
    expect(updates.last()?.method).toBe('PUT');
  });

  it('builds the GraphQL update metadata with the plans, the policies and the schema resupplied', () => {
    const policies = [{ name: 'subscription-validation', params: {}, version: 'v1.0' }];
    const introspected = aGraphQLApiDetail({ id: 'countries', schemaSource: 'introspection' });
    expect(graphqlUsagePlansMetadata(introspected, ['gold'], policies, undefined)).toMatchObject({
      id: 'countries',
      policies: [{ name: 'subscription-validation', version: 'v1' }],
      schemaSource: 'introspection',
      subscriptionPlans: [{ id: 'gold' }],
    });
    const inline = aGraphQLApiDetail({ id: 'countries', schemaSource: 'inline' });
    expect(graphqlUsagePlansMetadata(inline, [], [], 'type Query { a: String }')).toMatchObject({
      schemaSource: 'inline',
      sdl: 'type Query { a: String }',
      subscriptionPlans: [],
    });
    // No SDL for an inline schema: nothing to send, rather than an empty schema.
    expect(graphqlUsagePlansMetadata(inline, [], [], undefined)).toBeNull();
    expect(graphqlUsagePlansMetadata(inline, [], [], '')).toBeNull();
  });

  it('keeps Save off and offers a retry while an inline schema can’t be loaded', async () => {
    const { user } = renderGraphql(
      { schemaSource: 'inline' },
      failure('get', '/graphql-apis/:graphqlApiId/sdl', 500, 'INTERNAL_ERROR'),
    );
    expect(
      await screen.findByText(
        'Unable to load the API’s schema, so the plans and policies can’t be saved yet.',
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument();
    await user.click(await boxOf('Gold'));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', { name: 'Skip' }),
    );
    expect(await screen.findByRole('button', { name: 'Save changes' })).toBeDisabled();
  });

  it('cannot change a gateway-owned GraphQL API', async () => {
    renderGraphql({ readOnly: true });
    expect(await boxOf('Gold')).toBeDisabled();
    expect(screen.queryByRole('button', { name: 'Save changes' })).not.toBeInTheDocument();
  });
});
