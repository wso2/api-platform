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

import { Alert, Box, Button } from '@wso2/oxygen-ui';
import { defineMessages, FormattedMessage, useIntl } from 'react-intl';
import { Link as RouterLink } from 'react-router-dom';

import { useAllSubscriptionPlans, type SubscriptionPlan } from '@/api/resources/subscriptionPlans';
import { EmptyState, ErrorState, LoadingState } from '@/components/StateViews';
import {
  toggleSelection,
  type DeletedSelection,
  type DraftFormValues,
} from '../utils/publicationForm';
import { PlanCard } from './PlanCard';
import { isExpired } from '../../develop/usagePlans/usagePlans';
import { SelectionSummary } from './SelectionSummary';

const messages = defineMessages({
  loading: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.loading',
    defaultMessage: 'Loading subscription plans',
  },
  error: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.error',
    defaultMessage: 'Unable to load subscription plans.',
  },
  emptyTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.emptyTitle',
    defaultMessage: 'No subscription plans',
  },
  emptyDescription: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.emptyDescription',
    defaultMessage: 'Create subscription plans in Manage › Subscription Plans to choose from here.',
  },
  noUsagePlansTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.noUsagePlansTitle',
    defaultMessage: 'No usage plans attached',
    description: 'Empty publish tab: the API offers no plans yet.',
  },
  noUsagePlansDescription: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.noUsagePlansDescription',
    defaultMessage:
      'Attach plans to this API in Develop › Usage Plans, then choose here which ones this portal offers.',
  },
  attachUsagePlans: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.attachUsagePlans',
    defaultMessage: 'Attach plans in Develop › Usage Plans',
    description: 'Link to the Usage Plans page of the API.',
  },
  publishedEmptyTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.publishedEmptyTitle',
    defaultMessage: 'This listing has no subscription plans.',
  },
  selectedSummary: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.selectedSummary',
    defaultMessage: '{count} of {total} plans selected',
    description:
      '{count} is a styled number rendered as a React element, not plain text; {total} is a plain number.',
  },
  publishedSummary: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.publishedSummary',
    defaultMessage:
      '{count, plural, one {<n>#</n> plan published} other {<n>#</n> plans published}}',
    description: '<n> wraps the number, which is styled.',
  },
  liveNotSelected: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.liveNotSelected',
    defaultMessage:
      '{count, plural, one {The live listing offers {names}, which this draft does not select. Publishing the draft removes it from the API Portal, and developers can no longer subscribe to it.} other {The live listing offers {names}, which this draft does not select. Publishing the draft removes them from the API Portal, and developers can no longer subscribe to them.}}',
    description: 'Draft view warning. {names} is a comma-separated list of plan names.',
  },
  unpublishableSelected: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.unpublishableSelected',
    defaultMessage:
      '{count, plural, one {{names} is deprecated, inactive or expired. The draft keeps it selected, but it must be cleared before the listing can be published.} other {{names} are deprecated, inactive or expired. The draft keeps them selected, but they must be cleared before the listing can be published.}}',
    description: 'Draft view error. {names} is a comma-separated list of plan names.',
  },
  selectAll: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.selectAll',
    defaultMessage: 'Select all',
  },
  clearAll: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.SubscriptionPlansTab.clearAll',
    defaultMessage: 'Clear all',
  },
});

export type SubscriptionPlansTabProps = {
  /**
   * Draft view: the plans attached to the API in Develop › Usage Plans. When given, the draft lists
   * exactly these: the active ones can be ticked, an inactive or deprecated one is greyed and can only
   * be unticked. Absent, every active plan of the organization, and any the selection holds.
   */
  attachedPlanIds?: readonly string[];
  /**
   * Draft view: the plans the live listing offers. The draft warns when it does not select one, or one
   * is no longer attached to the API, since publishing it takes them off the API Portal.
   */
  publishedPlanIds?: readonly string[];
  /** Draft view: the API's Usage Plans page, linked from the empty state. */
  usagePlansPath?: string;
  /** Published view only: plans the listing holds whose subscription plan was deleted. They show struck through and count as published. */
  deletedPlans?: readonly DeletedSelection[];
  disabled?: boolean;
  /** Ids of selected plans changed in Settings since the listing was published; the published view tags them "Edited". */
  editedPlanIds?: readonly string[];
  /** The names stored at the last publish, by id. The published view shows these rather than the plan's current name. */
  storedNames?: Readonly<Record<string, string>>;
  /** Shows the live selection without letting it be changed; `onChange` is then never called. */
  readOnly?: boolean;
  onChange?: (values: DraftFormValues) => void;
  /** The selection as last saved (the draft's, or the live listing's). It orders the cards, so clicking one never moves it. Defaults to `values`. */
  savedPlanIds?: string[];
  values: DraftFormValues;
};

/** A plan this tab can actually render — `id` is optional on the generated type but always present in practice. */
type DisplayablePlan = SubscriptionPlan & { id: string };

/**
 * "Subscription Plans": which of the plans attached to the API (its usage plans) this portal
 * offers. A plan's active/inactive status is set in Settings, not here. The policies the plans need
 * are attached and checked on Develop › Usage Plans, so this tab carries no policy note.
 *
 * The draft lists the plans attached to the API. An active one can be ticked; an inactive or deprecated
 * one is greyed and tagged, keeps its tick when the listing already offers it (so republishing keeps it),
 * and can be unticked but not ticked again. A deleted plan never shows there.
 * The published view lists exactly the plans the live listing holds, under the names stored at the
 * last publish, with deleted plans struck through and inactive or edited ones tagged by an outlined chip.
 */
export function SubscriptionPlansTab({
  attachedPlanIds,
  deletedPlans = [],
  disabled,
  editedPlanIds = [],
  onChange,
  publishedPlanIds = [],
  readOnly,
  savedPlanIds,
  storedNames,
  usagePlansPath,
  values,
}: SubscriptionPlansTabProps) {
  const intl = useIntl();
  const plansQuery = useAllSubscriptionPlans();
  const selectedIds = values.subscriptionPlanIds;
  const selectedSet = new Set(selectedIds);
  const editedSet = new Set(editedPlanIds);
  const savedSet = new Set(savedPlanIds ?? selectedIds);
  const allPlans = (plansQuery.data?.list ?? []).filter((plan): plan is DisplayablePlan =>
    Boolean(plan.id),
  );
  const attachedSet = attachedPlanIds ? new Set(attachedPlanIds) : undefined;
  const liveSet = new Set(readOnly ? [] : publishedPlanIds);
  // A plan that can be newly ticked: active and not deprecated.
  const isAvailable = (plan: DisplayablePlan) =>
    plan.status === 'ACTIVE' && !plan.deprecated && !isExpired(plan);
  // The plans the draft lists: the API's usage plans when known (a draft offers only what the API has),
  // otherwise every available plan and any the selection, current or saved, holds.
  const listedPlans = allPlans.filter((plan) =>
    attachedSet
      ? attachedSet.has(plan.id)
      : isAvailable(plan) || selectedSet.has(plan.id) || savedSet.has(plan.id),
  );
  const availablePlans = listedPlans.filter(isAvailable);
  // Held but no longer available: ticked until unticked, then not offered again.
  const heldUnavailable = listedPlans.filter((plan) => !isAvailable(plan) && selectedSet.has(plan.id));
  const shownDeleted = readOnly ? deletedPlans : [];
  const rank = (plan: DisplayablePlan) => {
    if (!readOnly) return savedSet.has(plan.id) ? 0 : 1;
    if (plan.status !== 'ACTIVE' || isExpired(plan)) return 0;
    return editedSet.has(plan.id) ? 1 : 2;
  };
  // The published view lists whatever the listing holds, active or not; the draft lists the plans above.
  const shownPlans = (
    readOnly ? allPlans.filter((plan) => selectedSet.has(plan.id)) : [...listedPlans]
  ).sort((a, b) => rank(a) - rank(b));
  // Live plans this draft leaves out, or that are no longer attached to the API: publishing it takes them
  // off the API Portal.
  const listedIds = new Set(listedPlans.map((plan) => plan.id));
  const liveDropped = allPlans.filter(
    (plan) => liveSet.has(plan.id) && (!listedIds.has(plan.id) || !selectedSet.has(plan.id)),
  );
  const liveDroppedAlert = liveDropped.length > 0 && (
    <Alert severity="warning">
      <FormattedMessage
        {...messages.liveNotSelected}
        values={{
          count: liveDropped.length,
          names: intl.formatList(liveDropped.map((plan) => plan.displayName)),
        }}
      />
    </Alert>
  );
  // Ticked although deprecated, or inactive and not offered by the live listing: kept until cleared,
  // which a publish needs.
  const unpublishableHeld = readOnly
    ? []
    : heldUnavailable.filter((plan) => plan.deprecated || !liveSet.has(plan.id));
  const unpublishableAlert = unpublishableHeld.length > 0 && (
    <Alert severity="error">
      <FormattedMessage
        {...messages.unpublishableSelected}
        values={{
          count: unpublishableHeld.length,
          names: intl.formatList(unpublishableHeld.map((plan) => plan.displayName)),
        }}
      />
    </Alert>
  );
  if (plansQuery.isPending) {
    return <LoadingState label={intl.formatMessage(messages.loading)} />;
  }
  if (plansQuery.error) {
    return <ErrorState message={intl.formatMessage(messages.error)} />;
  }
  if (shownPlans.length === 0 && shownDeleted.length === 0 && !readOnly && attachedSet) {
    return (
      <Box component="section" sx={{ p: 3 }}>
        {liveDroppedAlert}
        <EmptyState
          description={intl.formatMessage(messages.noUsagePlansDescription)}
          title={intl.formatMessage(messages.noUsagePlansTitle)}
        />
        {usagePlansPath && (
          <Box sx={{ display: 'flex', justifyContent: 'center', mt: 1 }}>
            <Button component={RouterLink} size="small" to={usagePlansPath} variant="outlined">
              <FormattedMessage {...messages.attachUsagePlans} />
            </Button>
          </Box>
        )}
      </Box>
    );
  }
  if (shownPlans.length === 0 && shownDeleted.length === 0) {
    return (
      <Box component="section" sx={{ p: 3 }}>
        <EmptyState
          description={readOnly ? undefined : intl.formatMessage(messages.emptyDescription)}
          title={intl.formatMessage(readOnly ? messages.publishedEmptyTitle : messages.emptyTitle)}
        />
      </Box>
    );
  }

  const selectedListedCount = listedPlans.filter((plan) => selectedSet.has(plan.id)).length;
  const selectableCount = availablePlans.length + heldUnavailable.length;
  const allActiveSelected =
    availablePlans.length > 0 && availablePlans.every((plan) => selectedSet.has(plan.id));

  const commitSelection = (nextIds: string[]) => {
    onChange?.({ ...values, subscriptionPlanIds: nextIds });
  };

  const canTick = (plan: DisplayablePlan) => isAvailable(plan) || selectedSet.has(plan.id);
  const toggle = (plan: DisplayablePlan) => {
    if (!canTick(plan)) return;
    commitSelection(toggleSelection(selectedIds, plan.id));
  };

  // Select all ticks every available plan and keeps the held ones; clear all unticks everything.
  const toggleAll = () =>
    commitSelection(
      allActiveSelected ? [] : [...heldUnavailable, ...availablePlans].map((plan) => plan.id),
    );

  return (
    <Box
      component="section"
      sx={{
        containerType: 'inline-size',
        display: 'flex',
        flexDirection: 'column',
        gap: 2.5,
        p: 3,
      }}
    >
      <Box
        sx={{
          alignItems: 'center',
          display: 'flex',
          gap: 2,
          justifyContent: 'space-between',
          minHeight: 32,
        }}
      >
        <SelectionSummary
          count={readOnly ? shownPlans.length + shownDeleted.length : selectedListedCount}
          published={messages.publishedSummary}
          readOnly={readOnly}
          selected={messages.selectedSummary}
          total={selectableCount}
        />
        {!readOnly && (
          <Button
            disabled={disabled || availablePlans.length === 0}
            onClick={toggleAll}
            size="small"
            variant="text"
          >
            <FormattedMessage {...(allActiveSelected ? messages.clearAll : messages.selectAll)} />
          </Button>
        )}
      </Box>

      {unpublishableAlert}
      {liveDroppedAlert}

      <Box
        sx={{
          display: 'grid',
          gap: 2,
          gridAutoRows: '1fr', // every row as tall as its tallest card
          // Four per row, stepping down only when a card would drop below ~250px wide.
          gridTemplateColumns: 'repeat(4, minmax(0, 1fr))',
          '@container (max-width: 1059px)': { gridTemplateColumns: 'repeat(3, minmax(0, 1fr))' },
          '@container (max-width: 809px)': { gridTemplateColumns: 'repeat(2, minmax(0, 1fr))' },
          '@container (max-width: 519px)': { gridTemplateColumns: 'minmax(0, 1fr)' },
        }}
      >
        {shownDeleted.map((plan) => (
          <PlanCard deleted displayName={plan.displayName} key={plan.id} readOnly selected />
        ))}
        {shownPlans.map((plan) => (
          <PlanCard
            deprecated={plan.deprecated === true}
            description={plan.description}
            // An inactive or deprecated plan can be unticked, never ticked anew.
            disabled={disabled || (!readOnly && !canTick(plan))}
            displayName={(readOnly && storedNames?.[plan.id]) || plan.displayName}
            edited={editedSet.has(plan.id)}
            expiryTime={plan.expiryTime}
            inactive={plan.status !== 'ACTIVE'}
            key={plan.id}
            onToggle={() => toggle(plan)}
            readOnly={readOnly}
            selected={selectedSet.has(plan.id)}
          />
        ))}
      </Box>
    </Box>
  );
}
