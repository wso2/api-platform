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

import { beforeEach, describe, expect, it } from 'vitest';

import { ApiScopeProvider } from '@/api/core/ApiScopeProvider';
import { resetHttpClient } from '@/api/core/http';
import {
  accepts,
  aSubscriptionPlan,
  collection,
  failure,
  noContent,
  recorder,
  resource,
  type Recorder,
  type SubscriptionPlanFixture,
} from '@/test/msw';
import { server } from '@/test/server';
import { makeConsoleScope } from '@/test/mockScope';
import { renderWithProviders, screen, waitFor, within } from '@/test/utils';
import { SubscriptionPlansPage } from './SubscriptionPlansPage';

const ORG = 'api-platform-demo';
const PLANS = '/subscription-plans';

const plans: SubscriptionPlanFixture[] = [
  aSubscriptionPlan({
    conditions: [
      {
        id: 'requests',
        params: {
          limits: [
            { count: 1000, timeAmount: 1, timeUnit: 'HOUR' },
            { count: 20000, timeAmount: 1, timeUnit: 'DAY' },
          ],
          onExceed: 'allow',
        },
        type: 'request-count',
      },
      {
        id: 'tokens',
        params: {
          limits: [{ count: 5000, timeAmount: 2, timeUnit: 'MINUTE' }],
          onExceed: 'reject',
          tokenType: 'prompt',
        },
        type: 'token-count',
      },
      { id: 'tier', params: { level: 'gold' }, type: 'custom' },
    ],
    description: 'For partners',
    displayName: 'Bronze',
    id: 'bronze',
  }),
  aSubscriptionPlan({ displayName: 'Gold', id: 'gold', status: 'INACTIVE' }),
];

let requests: Recorder;

/** The usage of a plan nothing offers or uses. */
const UNUSED = {
  conditionsLocked: false,
  drafts: 0,
  inUse: false,
  nameLocked: false,
  publications: 0,
  restApis: 0,
  subscriptions: 0,
};

/** The plan's own read, which carries its usage. */
const planRead = (plan: SubscriptionPlanFixture, usage = UNUSED) =>
  resource(`${PLANS}/${plan.id}`, { ...plan, usage });

const manyPlans = (count: number): SubscriptionPlanFixture[] =>
  Array.from({ length: count }, (_, index) =>
    aSubscriptionPlan({ displayName: `Plan ${index + 1}`, id: `plan-${index + 1}` }),
  );

/**
 * The page's hooks read `ApiScopeContext`, not the console scope, so the
 * provider has to be mounted here — without it the query stays
 * `enabled: false` and the page renders its loading state forever.
 */
function renderPage() {
  return renderWithProviders(
    <ApiScopeProvider orgId={ORG}>
      <SubscriptionPlansPage />
    </ApiScopeProvider>,
    {
      route: `/organizations/${ORG}/subscription-plans`,
      scope: makeConsoleScope(),
    },
  );
}

beforeEach(() => {
  requests = recorder();
  resetHttpClient();
  // The plan dialog's Paid plan section lists the organization's meters.
  server.use(collection('/meters', []));
});

describe('SubscriptionPlansPage', () => {
  it('lists plans by name, conditions, pricing and status, with a chip per condition', async () => {
    server.use(collection(PLANS, plans, { record: requests }));
    renderPage();

    expect(await screen.findByText('Bronze')).toBeInTheDocument();
    expect(screen.getAllByRole('columnheader').map((header) => header.textContent)).toEqual([
      'Name',
      'Conditions',
      'Pricing',
      'Status',
      'Actions',
    ]);
    expect(
      screen.getByText(
        'Define the plans your APIs offer, and the limits and pricing each one gives a subscriber.',
      ),
    ).toBeInTheDocument();
    const bronze = screen.getByText('Bronze').closest('tr')!;
    // The description is for the plan's page, not the list.
    expect(within(bronze).queryByText('For partners')).not.toBeInTheDocument();
    // One chip per window: the request condition's two windows read as two Requests chips.
    // The Conditions cell's chips; the Status cell has its own.
    const chips = Array.from(
      bronze.querySelectorAll('td')[1].querySelectorAll('.MuiChip-root'),
    ).map((chip) => chip.textContent);
    expect(chips).toEqual([
      'Requests1,000 / hr',
      'Requests20,000 / day',
      'Prompt tokens5,000 / 2 min',
      '+1',
    ]);
    // Gold has no conditions — Unlimited, not an empty cell.
    const gold = screen.getByText('Gold').closest('tr')!;
    expect(within(gold).getByText('Unlimited')).toBeInTheDocument();
    // The Status column is text; the switch is an action.
    expect(within(bronze.querySelectorAll('td')[3]).getByText('Active')).toBeInTheDocument();
    expect(within(gold.querySelectorAll('td')[3]).getByText('Inactive')).toBeInTheDocument();
    expect(
      within(bronze.querySelectorAll('td')[4]).getByRole('checkbox', { name: 'Bronze, active' }),
    ).toBeInTheDocument();
  });

  it('says what the status switch and the deprecate action do', async () => {
    server.use(collection(PLANS, plans));
    const { user } = renderPage();

    await screen.findByText('Bronze');
    await user.hover(screen.getByRole('checkbox', { name: 'Bronze, active' }));
    expect(await screen.findByRole('tooltip')).toHaveTextContent(
      /temporarily stops this plan from being attached/,
    );
    await user.unhover(screen.getByRole('checkbox', { name: 'Bronze, active' }));
    await user.hover(screen.getByRole('button', { name: 'Deprecate Bronze' }));
    await waitFor(() =>
      expect(screen.getByRole('tooltip')).toHaveTextContent(
        /permanently stops this plan from being attached/,
      ),
    );
  });

  it('has no tooltip on a chip that shows its whole condition, and one when requests past it are allowed', async () => {
    server.use(collection(PLANS, plans));
    const { user } = renderPage();

    await screen.findByText('Bronze');
    // Prompt tokens rejects past its limit: the chip shows everything.
    await user.hover(screen.getByText('Prompt tokens'));
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();
    // Requests allows past its limit, which the chip doesn't show: its tooltip says so.
    await user.hover(screen.getAllByText('Requests')[0]);
    expect(await screen.findByRole('tooltip')).toHaveTextContent('Allowed past the limit');
  });

  it('shows three condition chips at most, and a "+N" chip listing the rest', async () => {
    const conditions = Array.from({ length: 7 }, (_, index) => ({
      id: `custom-${index + 1}`,
      params: { position: index + 1 },
      type: 'custom' as const,
    }));
    server.use(
      collection(PLANS, [
        aSubscriptionPlan({ conditions, displayName: 'Platinum', id: 'platinum' }),
      ]),
    );
    const { user } = renderPage();

    await screen.findByText('Platinum');
    expect(screen.getByText('custom-3')).toBeInTheDocument();
    expect(screen.queryByText('custom-4')).not.toBeInTheDocument();
    const more = screen.getByLabelText('4 more conditions');
    expect(more).toHaveTextContent('+4');

    await user.hover(more);
    const tip = await screen.findByRole('tooltip');
    expect(tip).toHaveTextContent(
      'Custom · custom-4position = 4Custom · custom-5position = 5Custom · custom-6position = 6Custom · custom-7position = 7',
    );
  });

  it('searches on the server, not only in the plans already loaded', async () => {
    server.use(collection(PLANS, plans, { record: requests }));
    const { user } = renderPage();

    await screen.findByText('Bronze');
    await user.type(screen.getByPlaceholderText('Search plans'), 'gold');

    await waitFor(() => expect(requests.last()!.params.get('query')).toBe('gold'));
    expect(await screen.findByText('Gold')).toBeInTheDocument();
    expect(screen.queryByText('Bronze')).not.toBeInTheDocument();
  });

  it('pages through plans on the server, 5 at a time by default', async () => {
    server.use(collection(PLANS, manyPlans(12), { record: requests }));
    const { user } = renderPage();

    expect(await screen.findByText('Plan 1')).toBeInTheDocument();
    expect(screen.queryByText('Plan 6')).not.toBeInTheDocument();
    expect(screen.getByText('1–5 of 12')).toBeInTheDocument();
    expect(requests.last()!.params.get('limit')).toBe('5');
    expect(requests.last()!.params.get('offset')).toBe('0');

    await user.click(screen.getByRole('button', { name: 'Next page' }));

    expect(await screen.findByText('Plan 6')).toBeInTheDocument();
    expect(screen.queryByText('Plan 1')).not.toBeInTheDocument();
    expect(screen.getByText('6–10 of 12')).toBeInTheDocument();
    expect(requests.last()!.params.get('offset')).toBe('5');
  });

  it('changes the page size from the selector and returns to the first page', async () => {
    server.use(collection(PLANS, manyPlans(30), { record: requests }));
    const { user } = renderPage();

    await screen.findByText('Plan 1');
    await user.click(screen.getByRole('button', { name: 'Next page' }));
    await screen.findByText('Plan 6');

    await user.click(screen.getByRole('combobox', { name: /Plans per page/ }));
    await user.click(await screen.findByRole('option', { name: '15' }));

    expect(await screen.findByText('1–15 of 30')).toBeInTheDocument();
    expect(requests.last()!.params.get('limit')).toBe('15');
    expect(requests.last()!.params.get('offset')).toBe('0');
  });

  it('starts a new search from the first page', async () => {
    server.use(collection(PLANS, manyPlans(12), { record: requests }));
    const { user } = renderPage();

    await screen.findByText('Plan 1');
    await user.click(screen.getByRole('button', { name: 'Next page' }));
    await screen.findByText('Plan 6');
    expect(requests.last()!.params.get('offset')).toBe('5');

    await user.type(screen.getByPlaceholderText('Search plans'), 'Plan 1');

    await waitFor(() => expect(requests.last()!.params.get('query')).toBe('Plan 1'));
    expect(requests.last()!.params.get('offset')).toBe('0');
  });

  it('hides the pager when everything fits on one page', async () => {
    server.use(collection(PLANS, plans));
    renderPage();

    await screen.findByText('Bronze');
    expect(screen.queryByRole('button', { name: 'Next page' })).not.toBeInTheDocument();
  });

  it('shows the create prompt when the organization has no plans', async () => {
    server.use(collection(PLANS, []));
    renderPage();

    expect(await screen.findByText('Create your first subscription plan')).toBeInTheDocument();
    // The prompt is the whole page: no search over a collection that doesn't exist.
    expect(screen.queryByPlaceholderText('Search plans')).not.toBeInTheDocument();
  });

  it('shows "No matching plans" for a search with no hits, not the create prompt', async () => {
    server.use(collection(PLANS, plans));
    const { user } = renderPage();

    await screen.findByText('Bronze');
    await user.type(screen.getByPlaceholderText('Search plans'), 'platinum');

    expect(await screen.findByText('No matching plans')).toBeInTheDocument();
    expect(screen.queryByText('Create your first subscription plan')).not.toBeInTheDocument();
  });

  it('shows the plan illustration with the create prompt when there are no plans', async () => {
    server.use(collection(PLANS, []));
    const { container } = renderPage();

    await screen.findByText('Create your first subscription plan');
    expect(container.querySelector('.api-plan-animation')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Create plan' })).toBeInTheDocument();
  });

  it('clears a search with no hits from the "No matching plans" prompt', async () => {
    server.use(collection(PLANS, plans, { record: requests }));
    const { user } = renderPage();

    await screen.findByText('Bronze');
    const search = screen.getByPlaceholderText('Search plans');
    await user.type(search, 'platinum');
    await screen.findByText('No matching plans');

    await user.click(screen.getByRole('button', { name: 'Clear search' }));

    expect(search).toHaveValue('');
    expect(await screen.findByText('Bronze')).toBeInTheDocument();
    expect(screen.queryByText('No matching plans')).not.toBeInTheDocument();
  });

  it("toggles a plan's status from the row switch, without resending its conditions", async () => {
    server.use(
      collection(PLANS, plans, { record: requests }),
      accepts(
        'put',
        `${PLANS}/bronze`,
        aSubscriptionPlan({ displayName: 'Bronze', id: 'bronze', status: 'INACTIVE' }),
        { record: requests },
      ),
    );
    const { user } = renderPage();

    await screen.findByText('Bronze');
    await user.click(screen.getByRole('checkbox', { name: 'Bronze, active' }));

    // Not `.last()`: the mutation's own success invalidation refetches the
    // list, and that GET can land after the PUT.
    await waitFor(() => expect(requests.calls.some((call) => call.method === 'PUT')).toBe(true));
    const putCall = requests.calls.find((call) => call.method === 'PUT');
    // Bronze has conditions; a stale cached copy of them must never be
    // resent, since the server would persist them verbatim, undoing whatever
    // their actual current value is.
    expect(JSON.parse(putCall!.body)).toEqual({
      displayName: 'Bronze',
      id: 'bronze',
      status: 'INACTIVE',
    });
  });

  it('opens the edit dialog only from the pencil icon, not the row itself', async () => {
    server.use(collection(PLANS, plans, { record: requests }), planRead(plans[0]));
    const { user } = renderPage();

    await screen.findByText('Bronze');
    await user.click(screen.getByText('Bronze'));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Edit Bronze' }));

    expect(await screen.findByRole('dialog')).toBeInTheDocument();
    expect(screen.getByText('Edit subscription plan')).toBeInTheDocument();
  });

  it('deprecates a plan once its name is typed to confirm, though it is in use, saying how many APIs it leaves', async () => {
    const bronzePlan = plans.find((plan) => plan.id === 'bronze');
    server.use(
      collection(PLANS, plans, { record: requests }),
      resource(`${PLANS}/bronze`, {
        ...bronzePlan,
        usage: {
          drafts: 0,
          inUse: true,
          mcpProxies: 1,
          publications: 1,
          restApis: 2,
          subscriptions: 4,
        },
      }),
      noContent('post', `${PLANS}/deprecate`, { record: requests }),
    );
    const { user } = renderPage();

    await screen.findByText('Bronze');
    await user.click(screen.getByRole('button', { name: 'Deprecate Bronze' }));

    const dialog = screen.getByRole('dialog');
    expect(within(dialog).getByText('Deprecate plan')).toBeInTheDocument();
    expect(
      within(dialog).getByText(
        'Deprecating "Bronze" keeps it for its current subscribers, but it can no longer be attached to APIs, offered in publications or subscribed to. This can’t be undone. It is attached to 3 APIs, which can no longer publish it.',
      ),
    ).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Deprecate' })).toBeDisabled();

    await user.type(within(dialog).getByRole('textbox'), 'Bronze');
    await user.click(within(dialog).getByRole('button', { name: 'Deprecate' }));

    // Not `.last()`: a successful deprecation also invalidates the list, and that
    // refetch's GET can land after the POST.
    await waitFor(() => expect(requests.calls.some((call) => call.method === 'POST')).toBe(true));
    expect(await screen.findByText('Deprecated plan "Bronze".')).toBeInTheDocument();
    // Deprecating is allowed whatever uses the plan: the usage only fills in the message.
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('keeps deprecation blocked while the plan’s usage can’t be loaded, offering a retry', async () => {
    const bronzePlan = plans.find((plan) => plan.id === 'bronze')!;
    server.use(collection(PLANS, plans), failure('get', `${PLANS}/bronze`, 500, 'INTERNAL_ERROR'));
    const { user } = renderPage();

    await screen.findByText('Bronze');
    await user.click(screen.getByRole('button', { name: 'Deprecate Bronze' }));
    const dialog = screen.getByRole('dialog');
    expect(
      await within(dialog).findByText(
        'Couldn’t check which APIs offer this plan, so it can’t be deprecated yet.',
      ),
    ).toBeInTheDocument();
    await user.type(within(dialog).getByRole('textbox'), 'Bronze');
    expect(within(dialog).getByRole('button', { name: 'Deprecate' })).toBeDisabled();

    // Once the usage loads, the plan can be deprecated.
    server.use(planRead(bronzePlan));
    await user.click(within(dialog).getByRole('button', { name: 'Retry' }));
    await waitFor(() =>
      expect(within(dialog).getByRole('button', { name: 'Deprecate' })).toBeEnabled(),
    );
  });

  it("shows the server's reason for refusing a deprecation", async () => {
    const message = 'The specified subscription plan could not be found.';
    server.use(
      collection(PLANS, plans),
      // The deprecate dialog reads the plan's usage for its message.
      planRead(plans.find((plan) => plan.id === 'bronze')!),
      failure('post', `${PLANS}/deprecate`, 404, 'SUBSCRIPTION_PLAN_NOT_FOUND', {
        message,
        record: requests,
      }),
    );
    const { user } = renderPage();

    await screen.findByText('Bronze');
    await user.click(screen.getByRole('button', { name: 'Deprecate Bronze' }));
    const dialog = screen.getByRole('dialog');
    await user.type(within(dialog).getByRole('textbox'), 'Bronze');
    await user.click(within(dialog).getByRole('button', { name: 'Deprecate' }));

    expect(await screen.findByText(message)).toBeInTheDocument();
    expect(requests.count()).toBe(1);
    expect(screen.getByText('Bronze')).toBeInTheDocument();
  });

  it('marks a deprecated plan and offers only to view it: no edit, deprecate or status switch', async () => {
    const silver = aSubscriptionPlan({
      deprecated: true,
      deprecatedAt: '2026-11-01T00:00:00Z',
      displayName: 'Silver',
      id: 'silver',
    });
    server.use(collection(PLANS, [...plans, silver]), planRead(silver));
    const { user } = renderPage();

    const row = (await screen.findByText('Silver')).closest('tr')!;
    expect(within(row).getByText('Deprecated')).toBeInTheDocument();
    expect(within(row).queryByRole('checkbox')).not.toBeInTheDocument();
    expect(within(row).queryByRole('button', { name: 'Edit Silver' })).not.toBeInTheDocument();
    expect(within(row).queryByRole('button', { name: 'Deprecate Silver' })).not.toBeInTheDocument();
    // A current plan keeps all three, and no chip.
    const bronze = screen.getByText('Bronze').closest('tr')!;
    expect(within(bronze).queryByText('Deprecated')).not.toBeInTheDocument();
    expect(within(bronze).getByRole('checkbox', { name: 'Bronze, active' })).toBeInTheDocument();
    expect(within(bronze).getByRole('button', { name: 'Edit Bronze' })).toBeInTheDocument();
    expect(within(bronze).getByRole('button', { name: 'Deprecate Bronze' })).toBeInTheDocument();

    await user.click(within(row).getByRole('button', { name: 'View Silver' }));

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('View subscription plan')).toBeInTheDocument();
    expect(within(dialog).queryByRole('button', { name: 'Save changes' })).not.toBeInTheDocument();
  });

  it("shows the server's reason for refusing a status change", async () => {
    const message = 'The specified subscription plan could not be found.';
    server.use(
      collection(PLANS, plans),
      failure('put', `${PLANS}/bronze`, 404, 'SUBSCRIPTION_PLAN_NOT_FOUND', { message }),
    );
    const { user } = renderPage();

    await screen.findByText('Bronze');
    await user.click(screen.getByRole('checkbox', { name: 'Bronze, active' }));

    expect(await screen.findByText(message)).toBeInTheDocument();
  });
});
