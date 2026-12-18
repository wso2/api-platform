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

import {
  Alert,
  Avatar,
  Box,
  Button,
  Checkbox,
  Chip,
  ListingTable,
  PageTitle,
  SearchBar,
  Stack,
  TablePagination,
  Tooltip,
  Typography,
} from '@wso2/oxygen-ui';
import { SearchX, Shield } from '@wso2/oxygen-ui-icons-react';
import { type ReactNode, useMemo, useState } from 'react';
import { defineMessages, FormattedMessage, useIntl } from 'react-intl';
import { useParams } from 'react-router-dom';

import {
  useGraphQLApi,
  useGraphQLApiSdl,
  useUpdateGraphQLApi,
  type GraphQLApiDetail,
} from '@/api/resources/graphqlApis';
import { useAllGatewayCustomPolicies } from '@/api/resources/gatewayCustomPolicies';
import { useMetersById } from '@/api/resources/meters';
import { usePolicyHubVersionsByName } from '@/api/resources/policyHub';
import { useRestApi, useUpdateRestApi, type Policy, type RestApi } from '@/api/resources/restApis';
import { useAllSubscriptionPlans, type SubscriptionPlan } from '@/api/resources/subscriptionPlans';
import { AppPage } from '@/components/AppPage';
import { EmptyResults } from '@/components/common/EmptyResults';
import { SecondaryText } from '@/components/common/SecondaryText';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { useNotifications } from '@/components/Notifications';
import { EmptyState, ErrorState, LoadingState } from '@/components/StateViews';
import { useCan } from '@/permissions';
import { routes } from '@/routes/paths';
import { useConsoleScope } from '@/scope/ConsoleScopeProvider';
import { ScopeGate } from '@/scope/ScopeGate';
import {
  type EditableOperation,
  toEditableOperations,
  withMajorPolicyVersion,
  withPolicyEdits,
} from '../../apis/utils/developEdit';
import { PlanConditionChips, tipSlotProps } from '../../orgManage/components/PlanConditionChips';
import { pricingSummary, summaryMeterIds } from '../../orgManage/components/pricingFormat';
import { SelectionSummary } from '../../portals/components/SelectionSummary';
import {
  type ApiKind,
  parsePolicyKey,
  policyAttachment,
  policyLabel,
  requiredPolicies,
  SUBSCRIPTION_VALIDATION,
  unavailablePolicies,
} from './planPolicies';
import { PolicyName } from '../policies/PolicyChip';
import { SaveBar } from '../SaveBar';
import { useDirtyTracking } from '../useDirtyTracking';
import {
  attachedPlanIdsOf,
  customPolicyConditions,
  defaultPolicy,
  deprecatedPlanIdsOf,
  isExpired,
  missingPolicies,
  policiesToAttach,
  policiesToRemove,
  validationMove,
  validationToMove,
  withAttachedPlans,
  withoutOperationValidation,
  withPoliciesAdded,
  withPoliciesRemoved,
} from './usagePlans';

const messages = defineMessages({
  title: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.title',
    defaultMessage: 'Usage Plans',
    description:
      'Heading of the page where the subscription plans an API offers are attached. Noun.',
  },
  subtitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.subtitle',
    defaultMessage: 'Choose the subscription plans this API offers.',
  },
  loading: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.loading',
    defaultMessage: 'Loading API',
  },
  notFound: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.notFound',
    defaultMessage: 'API not found',
  },
  loadError: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.loadError',
    defaultMessage: 'Unable to load the API.',
  },
  scopePrompt: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.scopePrompt',
    defaultMessage: 'Usage plans are attached to a single API.',
    description: 'Explains why an API must be picked before this page can render.',
  },
  searchPlaceholder: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.searchPlaceholder',
    defaultMessage: 'Search plans',
  },
  clearSearch: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.clearSearch',
    defaultMessage: 'Clear search',
  },
  noMatchesTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.noMatches.title',
    defaultMessage: 'No matching plans',
  },
  noMatchesDescription: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.noMatches.description',
    defaultMessage: 'Try a different search term.',
  },
  plansLoading: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.plansLoading',
    defaultMessage: 'Loading subscription plans',
  },
  plansError: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.plansError',
    defaultMessage: 'Unable to load subscription plans.',
  },
  emptyTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.emptyTitle',
    defaultMessage: 'No subscription plans',
  },
  emptyDescription: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.emptyDescription',
    defaultMessage: 'Create subscription plans in Manage › Subscription Plans to attach them here.',
  },
  selectedSummary: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.selectedSummary',
    defaultMessage: '{count} of {total} plans attached',
    description:
      '{count} is a styled number rendered as a React element, not plain text; {total} is a plain number.',
  },
  attachedSummary: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.attachedSummary',
    defaultMessage: '{count, plural, one {<n>#</n> plan attached} other {<n>#</n> plans attached}}',
    description: '<n> wraps the number, which is styled.',
  },
  unavailablePolicies: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.unavailablePolicies',
    defaultMessage:
      'The attached plans have conditions enforced by these policies, which aren’t in the Policy Hub or synced from any gateway, so they can’t be attached. If a gateway runs one, sync it from that gateway’s Policies tab, then attach it here.',
    description: 'Followed by a bullet list of custom-condition policies that no source offers.',
  },
  missingOnPoliciesPage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.missingOnPoliciesPage',
    defaultMessage:
      'Some of the API’s resources already have these, so attach them on the Policies page, on every resource that needs them.',
    description:
      'Under the missing-policy list, when every missing policy is on only some resources, so Usage Plans can’t attach it.',
  },
  missingPolicies: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.missingPolicies',
    defaultMessage: 'You have not yet attached the following required policies:',
    description:
      'Followed by a bullet list of the policies the attached plans need that the API lacks.',
  },
  columnName: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.columnName',
    defaultMessage: 'Plan',
  },
  columnDescription: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.columnDescription',
    defaultMessage: 'Description',
  },
  columnConditions: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.columnConditions',
    defaultMessage: 'Conditions',
  },
  columnPricing: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.columnPricing',
    defaultMessage: 'Pricing',
  },
  deprecated: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.deprecated',
    defaultMessage: 'Deprecated',
    description: 'Status chip under the name of an attached plan that was deprecated.',
  },
  deprecatedHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.deprecatedHint',
    defaultMessage:
      'This plan is deprecated. It keeps serving the API’s subscribers, but once detached it can’t be attached again.',
    description: 'Tooltip on the Deprecated chip of an attached plan.',
  },
  inactive: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.inactive',
    defaultMessage: 'Inactive',
    description: 'Status chip under the name of an attached plan that is no longer active.',
  },
  expired: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.expired',
    defaultMessage: 'Expired',
    description: 'Status chip under the name of an attached plan whose expiry date has passed.',
  },
  expiredHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.expiredHint',
    defaultMessage:
      'This plan has expired. It keeps serving the API’s subscribers, but once detached it can’t be attached again.',
    description: 'Tooltip on the Expired chip of an attached plan.',
  },
  selectAll: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.selectAll',
    defaultMessage: 'Attach all plans',
  },
  clearAll: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.clearAll',
    defaultMessage: 'Detach all plans',
  },
  selectRow: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.selectRow',
    defaultMessage: 'Attach plan',
  },
  unselectRow: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.unselectRow',
    defaultMessage: 'Detach plan',
  },
  attachMissing: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.attachMissing',
    defaultMessage: 'Attach',
    description: 'Button in the missing-policies warning: opens the dialog that attaches them.',
  },
  selectedPlans: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.selectedPlans',
    defaultMessage: 'The selected plans',
    description:
      'Stands for a plan name in the attach dialog when several plans were attached at once.',
  },
  sdlError: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.sdlError',
    defaultMessage:
      'Unable to load the API’s schema, so the plans and policies can’t be saved yet.',
    description: 'GraphQL Usage Plans: the schema is resupplied on save and failed to load.',
  },
  sdlRetry: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.sdlRetry',
    defaultMessage: 'Retry',
  },
  attachTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.attachTitle',
    defaultMessage: 'Attach required policies?',
  },
  attachMessage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.attachMessage',
    defaultMessage:
      '{count, plural, one {{plan} needs} other {{plan} need}} these policies, which this API does not have yet.',
    description: '{plan} is a plan name (or "The selected plans"); the list of policies follows.',
  },
  attachQuestion: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.attachQuestion',
    defaultMessage:
      'They are added to the API’s global policies. Save and deploy the API for them to take effect.',
  },
  attachConfirm: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.attachConfirm',
    defaultMessage: 'Attach policies',
  },
  attachCancel: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.attachCancel',
    defaultMessage: 'Skip',
  },
  attachMoved: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.attachMoved',
    defaultMessage: 'Moved from the API’s resources to the API',
    description:
      'Under subscription-validation in the attach dialog: it moves rather than being added.',
  },
  blockedTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.blockedTitle',
    defaultMessage: 'Attach the policies on the Policies page',
  },
  blockedPartial: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.blockedPartial',
    defaultMessage:
      '{count, plural, one {{plan} needs} other {{plan} need}} these policies, which must run after Subscription Validation. Only some of this API’s resources have Subscription Validation, so they can’t be attached to the whole API here.',
    description: '{plan} is a plan name (or "The selected plans"); the list of policies follows.',
  },
  blockedDiffers: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.blockedDiffers',
    defaultMessage:
      '{count, plural, one {{plan} needs} other {{plan} need}} these policies, which must run after Subscription Validation. This API’s resources configure Subscription Validation differently, so they can’t be attached to the whole API here.',
    description: '{plan} is a plan name (or "The selected plans"); the list of policies follows.',
  },
  blockedQuestion: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.blockedQuestion',
    defaultMessage:
      'Attach them on the Policies page, to the resources that have Subscription Validation. The plans stay selected.',
  },
  blockedConfirm: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.blockedConfirm',
    defaultMessage: 'OK',
  },
  blockedCancel: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.blockedCancel',
    defaultMessage: 'Close',
  },
  removeTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.removeTitle',
    defaultMessage: 'Remove unused policies?',
  },
  removeMessage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.removeMessage',
    defaultMessage: 'No plan attached to this API uses these policies any more.',
    description: 'The list of policies follows.',
  },
  removeQuestion: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.removeQuestion',
    defaultMessage: 'They are removed from the API’s global policies when you save.',
  },
  removeConfirm: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.removeConfirm',
    defaultMessage: 'Remove policies',
  },
  removeCancel: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.removeCancel',
    defaultMessage: 'Keep',
  },
  policiesAttached: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.policiesAttached',
    defaultMessage: 'Policies attached. Save and deploy the API to apply them.',
  },
  policiesRemoved: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.policiesRemoved',
    defaultMessage: 'Policies removed. Save and deploy the API to apply the change.',
  },
  refreshError: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.refreshError',
    defaultMessage:
      'Couldn’t refresh this API. You are seeing it as last loaded; your unsaved changes are kept.',
  },
  changedElsewhere: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.changedElsewhere',
    defaultMessage:
      'This API’s plans or policies were changed elsewhere since you started. Discard your changes and make them again.',
  },
  saved: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.saved',
    defaultMessage: 'Usage plans saved. Deploy the API to apply them on the gateway.',
  },
  detachClosedTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.detachClosedTitle',
    defaultMessage: '{count, plural, one {Remove this plan?} other {Remove these plans?}}',
  },
  detachDeprecated: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.detachDeprecated',
    defaultMessage:
      '“{plan}” is deprecated. If you remove it and save, you can’t attach it to this API again.',
  },
  detachInactive: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.detachInactive',
    defaultMessage:
      '“{plan}” is inactive. If you remove it and save, you can’t attach it to this API again unless the plan is activated.',
  },
  detachExpired: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.detachExpired',
    defaultMessage:
      '“{plan}” has expired. If you remove it and save, you can’t attach it to this API again.',
  },
  detachSeveral: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.detachSeveral',
    defaultMessage:
      'These plans are inactive, expired or deprecated. If you remove them and save, you can’t attach them to this API again.',
    description: 'Followed by the list of plan names.',
  },
  detachUndo: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.detachUndo',
    defaultMessage: 'Until you save, Discard brings it back.',
  },
  detachConfirm: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.detachConfirm',
    defaultMessage: 'Remove',
  },
  detachCancel: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.detachCancel',
    defaultMessage: 'Cancel',
  },
  pageRange: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.pageRange',
    defaultMessage: '{from}–{to} of {count, number}',
    description: 'Pager summary: the plan rows shown on this page out of the total.',
  },
  rowsPerPage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.rowsPerPage',
    defaultMessage: 'Plans per page',
  },
  nextPage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.nextPage',
    defaultMessage: 'Next page',
  },
  previousPage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.develop.usagePlans.UsagePlansPage.previousPage',
    defaultMessage: 'Previous page',
  },
});

/** The gap the struck line leaves before the checkbox and after the price, in px. */
const STRIKE_GAP = 8;
/** Where the checkbox's box starts in its cell (measured: the cell's padding, the checkbox's own
 * padding, and the space inside its icon). */
const CHECKBOX_BOX_START = 28;

/** The line itself: one 1px rule at the middle of the row, drawn the same way in every cell so the
 * pieces meet as one line. */
const strikeLine = {
  // Width, style and colour apart: a `borderTop` shorthand would reset the colour to the text's.
  borderTopColor: 'text.primary',
  borderTopStyle: 'solid',
  borderTopWidth: 1,
  content: '""',
  pointerEvents: 'none',
  position: 'absolute',
  top: '50%',
} as const;

/** A plan to be removed on save: its cells faded, and one line struck through the row, from just
 * before the checkbox to just after the price, the same gap at both ends. */
const detachingRowSx = {
  '& td': { position: 'relative' },
  '& td::after': { ...strikeLine, left: 0, right: 0 },
  '& td > *': { opacity: 0.6 },
  '& td:first-of-type::after': { left: CHECKBOX_BOX_START - STRIKE_GAP },
  // The price cell: the line runs over the cell's 16px left padding and the price, then the gap. It is
  // drawn on the price, whose width it follows; the price is faded by colour so the line stays solid.
  '& td:last-of-type::after': { content: 'none' },
  '& td:last-of-type > *': {
    color: 'text.disabled',
    display: 'inline-block',
    maxWidth: '100%',
    opacity: 1,
    overflow: 'visible',
    position: 'relative',
    verticalAlign: 'middle',
    '&::after': { ...strikeLine, left: -16, right: -STRIKE_GAP },
  },
} as const;

// The same page sizes as Manage › Subscription Plans.
const PAGE_SIZE_OPTIONS = [5, 10, 15, 20];

/** A plan this page can render — `id` is optional on the generated type but always present. */
type DisplayablePlan = SubscriptionPlan & { id: string };

/** The dialog open after plans were ticked or unticked: the policies to attach or remove. */
type PolicyPrompt = {
  /** `blocked`: the policies need an operation-level subscription-validation that can't move to API
   * level (see validationMove); nothing is attached and they are attached on the Policies page. */
  action: 'attach' | 'remove' | 'blocked';
  count: number;
  names: string[];
  plan: string;
  /** Why a `blocked` prompt is blocked. */
  reason?: 'partial' | 'differs';
  /** The label of the subscription-validation that moves from the resources to API level. */
  moved?: string;
} | null;

/** One row of the plan list. */
type PlanRow = {
  conditions: SubscriptionPlan['conditions'];
  /** Saved as attached and unticked since: struck through, and gone once saved. */
  detaching: boolean;
  deprecated: boolean;
  description?: string;
  id: string;
  inactive: boolean;
  /** The plan's expiry date has passed. */
  expired: boolean;
  name: string;
  pricing: SubscriptionPlan['pricing'];
};

/** One line of text; the whole text on hover, only when it is cut short. */
function TruncatedText({ primary = false, text }: { primary?: boolean; text?: string }) {
  const [cut, setCut] = useState(false);
  return (
    <Tooltip disableHoverListener={!cut} slotProps={tipSlotProps} title={text ?? ''}>
      <Typography
        color={primary ? 'text.primary' : 'text.secondary'}
        noWrap
        onMouseEnter={(event) =>
          setCut(event.currentTarget.scrollWidth > event.currentTarget.clientWidth)
        }
        variant="body2"
      >
        {text}
      </Typography>
    </Tooltip>
  );
}

/** Condition chips a row shows before the rest fold into "+N". */
const MAX_ROW_CONDITIONS = 2;

/** A policy key's name and version, as `labelOf` reads it ("subscription-validation v2"). */
const policyParts = (label: string) => {
  const at = label.lastIndexOf(' ');
  return at > 0
    ? { name: label.slice(0, at), version: label.slice(at + 1) }
    : { name: label, version: '' };
};

/** Policies as the Policies page lists them: icon, display name from the Policy Hub, version. */
function PolicyRows({ labels, moved }: { labels: string[]; moved?: string }) {
  return (
    <Stack
      component="ul"
      sx={{
        border: 1,
        borderColor: 'divider',
        borderRadius: 1,
        listStyle: 'none',
        m: 0,
        overflow: 'hidden',
        p: 0,
      }}
      divider={<Box aria-hidden sx={{ borderTop: 1, borderColor: 'divider' }} />}
    >
      {labels
        .map((label) => ({ label, ...policyParts(label) }))
        .map(({ label, name, version }) => (
          <Stack
            alignItems="center"
            aria-label={[name, version].filter(Boolean).join(' ')}
            component="li"
            direction="row"
            key={label}
            spacing={1.25}
            sx={{ px: 1.5, py: 1 }}
          >
            <Avatar sx={{ borderRadius: 0.75, height: 28, width: 28 }} variant="rounded">
              <Shield size={14} />
            </Avatar>
            <Box sx={{ flex: 1, minWidth: 0 }}>
              <Typography noWrap sx={{ fontWeight: 600 }} variant="body2">
                <PolicyName name={name} />
              </Typography>
              <Typography
                color="text.secondary"
                noWrap
                sx={{ fontFamily: 'monospace' }}
                variant="caption"
              >
                {name}
              </Typography>
              {label === moved && (
                <Typography color="text.secondary" display="block" variant="caption">
                  <FormattedMessage {...messages.attachMoved} />
                </Typography>
              )}
            </Box>
            {version && <Chip label={version} size="small" variant="outlined" />}
          </Stack>
        ))}
    </Stack>
  );
}

/** The missing policies under the warning: display name and version, one per line. */
function PolicyBullets({ labels }: { labels: string[] }) {
  return (
    <Box component="ul" sx={{ m: 0, mt: 0.5, pl: 2.5 }}>
      {labels.map(policyParts).map(({ name, version }) => (
        <Typography
          aria-label={[name, version].filter(Boolean).join(' ')}
          component="li"
          key={name}
          variant="body2"
        >
          <PolicyName name={name} />
          {version && (
            <Box component="span" sx={{ color: 'text.secondary', ml: 0.75 }}>
              {version}
            </Box>
          )}
        </Typography>
      ))}
    </Box>
  );
}

/** How many plans and API-level policies differ from what was saved, at least one when dirty. */
const countChanges = (
  saved: { planIds: string[]; policies: Policy[] },
  current: { planIds: string[]; policies: Policy[] },
) => {
  const differ = (a: string[], b: string[]) =>
    a.filter((x) => !b.includes(x)).length + b.filter((x) => !a.includes(x)).length;
  const names = (policies: Policy[]) => policies.map((policy) => policy.name);
  return (
    differ(saved.planIds, current.planIds) + differ(names(saved.policies), names(current.policies))
  );
};

/** What the panel needs from an API, whatever its kind. */
type PlanAttachmentProps = {
  /** Plan ids the API offers now (its `subscriptionPlans`). */
  attachedPlanIds: string[];
  /** The attached plans deprecated since (`sourceStatus` DEPRECATED); a plan's own `deprecated`
   * says the same. They can be detached, never attached again. */
  deprecatedPlanIds?: string[];
  /** The API's own (API-level) policies. */
  apiPolicies: Policy[];
  /** Per-operation policies (a REST API's resources); they count towards what applies to every
   * request. They are edited only to move subscription-validation to API level (see validationToMove). */
  operations?: EditableOperation[];
  /** The kind of API: plan conditions it never counts ask for no policy. */
  kind: ApiKind;
  readOnly: boolean;
  saving: boolean;
  /** Save blocked for now (e.g. the API id, or a GraphQL schema not loaded). */
  saveDisabled?: boolean;
  /** Shown under the title, e.g. why Save is blocked. */
  notice?: ReactNode;
  /** Stores the plans, API-level policies and operations; calls `onSaved` once they are stored. */
  onSave: (
    planIds: string[],
    policies: Policy[],
    operations: EditableOperation[],
    onSaved: () => void,
  ) => void;
};

/**
 * Develop › Usage Plans: which of the organization's subscription plans this API offers.
 * Ticking a plan offers to attach, at API level, the policies that enforce it that the API lacks
 * (subscription-validation first); unticking one offers to remove those no remaining plan needs.
 * A note lists the policies the attached plans need that the API lacks, as edited. One save stores
 * the plans and the policies on the API; nothing is deployed. A deprecated plan is never offered;
 * one already attached stays listed, marked Deprecated, until it is detached.
 */
function PlanAttachmentPanel({
  apiPolicies,
  attachedPlanIds,
  deprecatedPlanIds = [],
  kind,
  onSave,
  notice,
  operations = [],
  readOnly,
  saveDisabled = false,
  saving,
}: PlanAttachmentProps) {
  const intl = useIntl();
  const { notify } = useNotifications();
  const plansQuery = useAllSubscriptionPlans();

  const [planIds, setPlanIds] = useState<string[]>(attachedPlanIds);
  const [policies, setPolicies] = useState<Policy[]>(apiPolicies);
  const [ops, setOps] = useState<EditableOperation[]>(operations);
  const [prompt, setPrompt] = useState<PolicyPrompt>(null);
  /** A selection that detaches inactive, expired or deprecated plans, held until the warning is answered. */
  const [pendingDetach, setPendingDetach] = useState<{
    plans: DisplayablePlan[];
    /** The change that opened the warning, applied to the selection as it is when confirmed. */
    tick: readonly string[];
    untick: readonly string[];
  } | null>(null);
  // Bumped on each save, so the rows re-sort (and those detached since leave) at once.
  const [, setSaveCount] = useState(0);
  const [page, setPage] = useState(0);
  const [search, setSearch] = useState('');
  const [rowsPerPage, setRowsPerPage] = useState(PAGE_SIZE_OPTIONS[0]);

  // The resource policies too: a validation move edits them, and undoing the plan selection alone
  // would otherwise hide Discard while the move is still unsaved.
  const { dirty, markSaved, saved } = useDirtyTracking({ ops, planIds, policies });
  // The API as last received. When a refetch brings a different one (another session changed its
  // plans or policies), an unedited draft follows it, baseline included, so a later save starts
  // from what the API now holds; a draft with unsaved edits is left as the user has it.
  const received = { ops: operations, planIds: attachedPlanIds, policies: apiPolicies };
  const receivedKey = JSON.stringify(received);
  const [lastReceivedKey, setLastReceivedKey] = useState(receivedKey);
  if (receivedKey !== lastReceivedKey) {
    setLastReceivedKey(receivedKey);
    if (!dirty) {
      setPlanIds(attachedPlanIds);
      setPolicies(apiPolicies);
      setOps(operations);
      // An open attach prompt was worked out from the old API: closed, so it is reopened on the new.
      setPrompt(null);
      markSaved(received);
    }
  }
  const changeCount = dirty ? Math.max(1, countChanges(saved, { planIds, policies })) : 0;

  const allPlans = (plansQuery.data?.list ?? []).filter((plan): plan is DisplayablePlan =>
    Boolean(plan.id),
  );
  const plansById = new Map(allPlans.map((plan) => [plan.id, plan]));
  const isDeprecated = (plan: DisplayablePlan) =>
    plan.deprecated === true || deprecatedPlanIds.includes(plan.id);
  /** Can't be attached anew: inactive, expired or deprecated. */
  const isClosed = (plan: DisplayablePlan) =>
    plan.status !== 'ACTIVE' || isDeprecated(plan) || isExpired(plan);
  // The plans as saved: the order of the list follows them, so a row moves only once saved.
  const savedIds = saved.planIds;
  // The active current plans, and any attached plan made inactive, expired or deprecated since, so it can be
  // detached. Such a plan stays listed, struck through, until the detach is saved; then it is not listed
  // again: it can't be attached.
  const rank = (plan: DisplayablePlan) => {
    if (!savedIds.includes(plan.id)) return 3;
    if (isDeprecated(plan)) return 2;
    return isClosed(plan) ? 1 : 0;
  };
  // Attached first (active, then inactive or expired, then deprecated), then the rest in the order of
  // Manage › Subscription Plans. The sort is stable, so each group keeps that order.
  const shownPlans = allPlans
    .filter((plan) => !isClosed(plan) || planIds.includes(plan.id) || savedIds.includes(plan.id))
    .map((plan) => ({ plan, rank: rank(plan) }))
    .sort((a, b) => a.rank - b.rank)
    .map(({ plan }) => plan);
  // The unit a per-unit price counts (call or token) comes from its meter, as on the plans page.
  const { meters } = useMetersById(shownPlans.flatMap((plan) => summaryMeterIds(plan.pricing)));
  const attachment = policyAttachment({ operations: ops, policies });

  // A custom condition's policy can be attached only when the Policy Hub has it or a gateway synced
  // it (Gateways › Policies › Sync). One in neither is listed apart, with what to do, and never
  // attached: no gateway is known to run it.
  const customKeys = [...customPolicyConditions(shownPlans, kind).keys()];
  const hubVersions = usePolicyHubVersionsByName(customKeys.map((key) => parsePolicyKey(key).name));
  const canReadCustomPolicies = useCan('ListGatewayCustomPolicies');
  const customPoliciesQuery = useAllGatewayCustomPolicies({
    enabled: canReadCustomPolicies && customKeys.length > 0,
  });
  const unavailable = new Set(
    unavailablePolicies(customKeys, {
      customPolicies: customPoliciesQuery.data?.list,
      hubVersions,
    }),
  );
  const attachable = (keys: string[]) => keys.filter((key) => !unavailable.has(key));

  // Each as `name version`: a custom policy's key carries its version; a built-in one's comes from
  // the API (when removing) or its default (when attaching).
  const labelOf = (key: string) => {
    if (parsePolicyKey(key).version) return policyLabel(key);
    // Only subscription-validation moves, at the version the resources have; any other policy is
    // added at its own default version.
    const moved =
      key === SUBSCRIPTION_VALIDATION
        ? validationToMove(policies, ops, [key, 'any'])?.version
        : undefined;
    const version =
      policies.find((policy) => policy.name === key)?.version ??
      moved ??
      defaultPolicy(key).version;
    return `${key} ${version}`;
  };
  const allMissing = missingPolicies(
    planIds.flatMap((id) => plansById.get(id) ?? []),
    kind,
    attachment,
    policies,
  );
  const missing = attachable(allMissing);
  const missingUnavailable = allMissing.filter((key) => unavailable.has(key));

  /**
   * The dialog that attaches the policies `needed` for `count` plans named `plan`, or null when there are none:
   * blocked when they rely on a subscription-validation on only some resources, or configured differently on
   * them, since they can't go to API level then.
   */
  const attachPrompt = (needed: string[], count: number, plan: string): PolicyPrompt => {
    const move = validationMove(policies, ops, needed);
    if (move && move.kind !== 'move') {
      const dependents = needed.filter(
        (key) => parsePolicyKey(key).name !== SUBSCRIPTION_VALIDATION,
      );
      return { action: 'blocked', count, names: dependents, plan, reason: move.kind };
    }
    // subscription-validation that moves from the resources to API level is listed, marked moved.
    const names =
      move && !needed.includes(SUBSCRIPTION_VALIDATION)
        ? [SUBSCRIPTION_VALIDATION, ...needed]
        : needed;
    if (names.length === 0) return null;
    return {
      action: 'attach',
      count,
      names,
      plan,
      moved: move ? labelOf(SUBSCRIPTION_VALIDATION) : undefined,
    };
  };

  // The warning's Attach: the same dialog, for every attached plan's missing policies. A policy that is
  // on only some resources isn't one it can add, so with nothing to add the warning has no Attach.
  const attachedPlans = planIds.flatMap((id) => plansById.get(id) ?? []);
  const missingToAttach = attachable(
    policiesToAttach(attachedPlans, kind, attachment, policies, attachedPlans),
  );
  const attachMissingPolicies = () => {
    const attached = attachedPlans;
    setPrompt(
      attachPrompt(
        missingToAttach,
        attached.length,
        attached.length === 1
          ? attached[0].displayName
          : intl.formatMessage(messages.selectedPlans),
      ),
    );
  };

  /**
   * Applies the grid's new selection. A single tick (or a select-all) attaches plans and offers the
   * policies they need; an untick (or clearing all) detaches them and offers to remove the policies
   * no remaining plan needs. The grid reports a select-all as "every row but these".
   */
  const handleSelection = (tickedIds: ReadonlySet<string>, confirmed = false) => {
    if (readOnly || saving) return;
    // Detaching a plan that can't be attached anew asks first: once saved, it can't come back.
    const closing = shownPlans.filter(
      (plan) => isClosed(plan) && planIds.includes(plan.id) && !tickedIds.has(plan.id),
    );
    if (!confirmed && closing.length > 0) {
      // Only the change itself is kept: a refetch while the warning is open may change the
      // attached plans, and confirming must not undo that.
      setPendingDetach({
        plans: closing,
        tick: [...tickedIds].filter((id) => !planIds.includes(id)),
        untick: planIds.filter((id) => !tickedIds.has(id)),
      });
      return;
    }
    // Any plan can be detached, whether or not an API Portal offers it: detaching it takes it out of
    // the API's publication drafts, and the live listings drop it at their next publish.
    const ticked = (id: string) => tickedIds.has(id);
    const shownIds = new Set(shownPlans.map((plan) => plan.id));
    // An attached id the list does not show (a deleted plan) is not the grid's to change.
    const next = [
      ...planIds.filter((id) => !shownIds.has(id)),
      ...shownPlans.filter((plan) => ticked(plan.id)).map((plan) => plan.id),
    ];
    const added = shownPlans.filter((plan) => ticked(plan.id) && !planIds.includes(plan.id));
    const removed = shownPlans.filter((plan) => !ticked(plan.id) && planIds.includes(plan.id));
    setPlanIds(next);
    const nameOf = (plans: DisplayablePlan[]) =>
      plans.length === 1 ? plans[0].displayName : intl.formatMessage(messages.selectedPlans);
    if (added.length > 0) {
      const tickedPlans = next.flatMap((id) => plansById.get(id) ?? []);
      const prompt = attachPrompt(
        attachable(policiesToAttach(added, kind, attachment, policies, tickedPlans)),
        added.length,
        nameOf(added),
      );
      if (prompt) setPrompt(prompt);
    } else if (removed.length > 0) {
      const remaining = next.flatMap((id) => plansById.get(id) ?? []);
      const names = policiesToRemove(
        { conditions: removed.flatMap((plan) => plan.conditions ?? []) },
        remaining,
        kind,
        policies,
      );
      if (names.length > 0) {
        setPrompt({ action: 'remove', count: removed.length, names, plan: nameOf(removed) });
      }
    }
  };

  const confirmPrompt = () => {
    if (!prompt) return;
    if (prompt.action === 'blocked') {
      setPrompt(null);
      return;
    }
    if (prompt.action === 'attach') {
      // subscription-validation goes before the attached policies the ticked plans rely on.
      const ticked = planIds.flatMap((id) => plansById.get(id) ?? []);
      const moved = validationToMove(policies, ops, prompt.names);
      const base = moved ? [moved, ...policies] : policies;
      if (moved) setOps(withoutOperationValidation(ops));
      setPolicies(
        withPoliciesAdded(
          base,
          prompt.names,
          requiredPolicies(ticked, kind),
          customPolicyConditions(ticked, kind),
        ),
      );
      notify(intl.formatMessage(messages.policiesAttached), 'success');
    } else {
      setPolicies(withPoliciesRemoved(policies, prompt.names));
      notify(intl.formatMessage(messages.policiesRemoved), 'success');
    }
    setPrompt(null);
  };

  const dialogText =
    prompt?.action === 'remove'
      ? {
          cancel: messages.removeCancel,
          confirm: messages.removeConfirm,
          message: messages.removeMessage,
          question: messages.removeQuestion,
          title: messages.removeTitle,
        }
      : prompt?.action === 'blocked'
        ? {
            cancel: messages.blockedCancel,
            confirm: messages.blockedConfirm,
            message:
              prompt.reason === 'differs' ? messages.blockedDiffers : messages.blockedPartial,
            question: messages.blockedQuestion,
            title: messages.blockedTitle,
          }
        : {
            cancel: messages.attachCancel,
            confirm: messages.attachConfirm,
            message: messages.attachMessage,
            question: messages.attachQuestion,
            title: messages.attachTitle,
          };

  const cancel = () => {
    setPendingDetach(null);
    setPlanIds(attachedPlanIds);
    setPolicies(apiPolicies);
    setOps(operations);
    setPrompt(null);
    // The baseline follows what Discard restores: the API as last received, which a refetch may
    // have changed since the draft was edited.
    markSaved({ ops: operations, planIds: attachedPlanIds, policies: apiPolicies });
  };

  const save = () => {
    // The update replaces the API's plans, resource and API-level policies with what it sends. What this
    // draft did not change is sent as last received, so a save never undoes another session's
    // edit to it. What both changed can't be merged: the user reloads and redoes the change.
    const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);
    const opsEdited = !same(ops, saved.ops);
    const policiesEdited = !same(policies, saved.policies);
    const plansEdited = !same(planIds, saved.planIds);
    if (
      (opsEdited && !same(operations, saved.ops)) ||
      (policiesEdited && !same(apiPolicies, saved.policies)) ||
      (plansEdited && !same(attachedPlanIds, saved.planIds))
    ) {
      notify(intl.formatMessage(messages.changedElsewhere), 'error');
      return;
    }
    const sentOps = opsEdited ? ops : operations;
    const sentPolicies = policiesEdited ? policies : apiPolicies;
    const sentPlanIds = plansEdited ? planIds : attachedPlanIds;
    onSave(sentPlanIds, sentPolicies, sentOps, () => {
      setPlanIds(sentPlanIds);
      setPolicies(sentPolicies);
      setOps(sentOps);
      markSaved({ ops: sentOps, planIds: sentPlanIds, policies: sentPolicies });
      setSaveCount((count) => count + 1);
      notify(intl.formatMessage(messages.saved), 'success');
    });
  };

  const rows: PlanRow[] = shownPlans.map((plan) => ({
    conditions: plan.conditions,
    detaching: isClosed(plan) && savedIds.includes(plan.id) && !planIds.includes(plan.id),
    deprecated: isDeprecated(plan),
    description: plan.description,
    id: plan.id,
    inactive: plan.status !== 'ACTIVE',
    expired: isExpired(plan),
    name: plan.displayName,
    pricing: plan.pricing,
  }));
  // The search narrows the rows by name, description or id; the order and the selection are kept.
  const term = search.trim().toLowerCase();
  const matchedRows = term
    ? rows.filter((row) =>
        [row.name, row.description ?? '', row.id].some((text) => text.toLowerCase().includes(term)),
      )
    : rows;
  const lastPage = Math.max(0, Math.ceil(matchedRows.length / rowsPerPage) - 1);
  const currentPage = Math.min(page, lastPage);
  const pageRows = matchedRows.slice(currentPage * rowsPerPage, (currentPage + 1) * rowsPerPage);
  const searchBar = (
    <SearchBar
      fullWidth
      onChange={(event) => {
        setSearch(event.target.value);
        setPage(0);
      }}
      placeholder={intl.formatMessage(messages.searchPlaceholder)}
      value={search}
    />
  );
  let plansBody;
  if (plansQuery.isPending) {
    plansBody = <LoadingState label={intl.formatMessage(messages.plansLoading)} />;
  } else if (plansQuery.error) {
    plansBody = <ErrorState message={intl.formatMessage(messages.plansError)} />;
  } else if (shownPlans.length === 0) {
    plansBody = (
      <EmptyState
        description={intl.formatMessage(messages.emptyDescription)}
        title={intl.formatMessage(messages.emptyTitle)}
      />
    );
  } else if (matchedRows.length === 0) {
    plansBody = (
      <Stack spacing={2.5}>
        {searchBar}
        <EmptyResults
          actionLabel={intl.formatMessage(messages.clearSearch)}
          description={intl.formatMessage(messages.noMatchesDescription)}
          illustration={<SearchX size={34} strokeWidth={1.5} />}
          onAction={() => setSearch('')}
          title={intl.formatMessage(messages.noMatchesTitle)}
        />
      </Stack>
    );
  } else {
    const shownIds = shownPlans.map((plan) => plan.id);
    const tickedShown = new Set(planIds.filter((id) => shownIds.includes(id)));
    // Select all acts on the plans the search shows, keeping the selection of the others.
    const matchedIds = matchedRows.map((row) => row.id);
    const allTicked = matchedIds.every((id) => tickedShown.has(id));
    const someTicked = matchedIds.some((id) => tickedShown.has(id));
    const toggle = (id: string) => {
      const next = new Set(tickedShown);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      handleSelection(next);
    };
    plansBody = (
      <Stack spacing={2.5}>
        {searchBar}
        <ListingTable.Provider>
          <ListingTable.Container>
            {/* Fixed column widths: the table fits its container on any screen, and long text is cut short. */}
            <ListingTable sx={{ tableLayout: 'fixed', width: '100%' }}>
              <ListingTable.Head>
                <ListingTable.Row>
                  <ListingTable.Cell padding="checkbox" sx={{ width: 56 }}>
                    <Checkbox
                      checked={allTicked}
                      disabled={readOnly || saving}
                      indeterminate={someTicked && !allTicked}
                      inputProps={{
                        'aria-label': intl.formatMessage(
                          allTicked ? messages.clearAll : messages.selectAll,
                        ),
                      }}
                      onChange={() =>
                        handleSelection(
                          new Set(
                            allTicked
                              ? [...tickedShown].filter((id) => !matchedIds.includes(id))
                              : [...tickedShown, ...matchedIds],
                          ),
                        )
                      }
                    />
                  </ListingTable.Cell>
                  <ListingTable.Cell sx={{ width: '22%' }}>
                    <FormattedMessage {...messages.columnName} />
                  </ListingTable.Cell>
                  <ListingTable.Cell sx={{ width: '28%' }}>
                    <FormattedMessage {...messages.columnDescription} />
                  </ListingTable.Cell>
                  <ListingTable.Cell>
                    <FormattedMessage {...messages.columnConditions} />
                  </ListingTable.Cell>
                  <ListingTable.Cell sx={{ width: '14%' }}>
                    <FormattedMessage {...messages.columnPricing} />
                  </ListingTable.Cell>
                </ListingTable.Row>
              </ListingTable.Head>
              <ListingTable.Body>
                {pageRows.map((row) => {
                  const checked = tickedShown.has(row.id);
                  const label = intl.formatMessage(
                    checked ? messages.unselectRow : messages.selectRow,
                  );
                  return (
                    <ListingTable.Row
                      data-detaching={row.detaching || undefined}
                      key={row.id}
                      sx={row.detaching ? detachingRowSx : undefined}
                    >
                      <ListingTable.Cell padding="checkbox">
                        <Checkbox
                          checked={checked}
                          disabled={readOnly || saving}
                          inputProps={{ 'aria-label': `${label} ${row.name}` }}
                          onChange={() => toggle(row.id)}
                        />
                      </ListingTable.Cell>
                      <ListingTable.Cell sx={{ overflow: 'hidden' }}>
                        <Box sx={{ minWidth: 0 }}>
                          <TruncatedText primary text={row.name} />
                        </Box>
                        {/* An attached plan since deprecated or made inactive: a status chip under the name. */}
                        {(row.deprecated || row.inactive || row.expired) && (
                          <Tooltip
                            disableHoverListener={!row.deprecated && (row.inactive || !row.expired)}
                            slotProps={tipSlotProps}
                            title={
                              row.deprecated
                                ? intl.formatMessage(messages.deprecatedHint)
                                : !row.inactive && row.expired
                                  ? intl.formatMessage(messages.expiredHint)
                                  : ''
                            }
                          >
                            <Chip
                              color={row.deprecated ? 'error' : 'warning'}
                              label={
                                <FormattedMessage
                                  {...(row.deprecated
                                    ? messages.deprecated
                                    : row.inactive
                                      ? messages.inactive
                                      : messages.expired)}
                                />
                              }
                              size="small"
                              sx={{ mt: 0.5 }}
                              variant="outlined"
                            />
                          </Tooltip>
                        )}
                      </ListingTable.Cell>
                      <ListingTable.Cell sx={{ overflow: 'hidden' }}>
                        <TruncatedText text={row.description} />
                      </ListingTable.Cell>
                      <ListingTable.Cell sx={{ overflow: 'hidden' }}>
                        <PlanConditionChips
                          conditions={row.conditions}
                          max={MAX_ROW_CONDITIONS}
                          singleLine
                        />
                      </ListingTable.Cell>
                      <ListingTable.Cell sx={{ overflow: 'hidden' }}>
                        <Typography
                          color={row.pricing ? 'text.primary' : 'text.secondary'}
                          noWrap
                          variant="body2"
                        >
                          {pricingSummary(intl, row.pricing, meters)}
                        </Typography>
                      </ListingTable.Cell>
                    </ListingTable.Row>
                  );
                })}
              </ListingTable.Body>
            </ListingTable>
          </ListingTable.Container>
          {matchedRows.length > PAGE_SIZE_OPTIONS[0] && (
            <TablePagination
              component="div"
              count={matchedRows.length}
              getItemAriaLabel={(type) =>
                intl.formatMessage(type === 'next' ? messages.nextPage : messages.previousPage)
              }
              labelDisplayedRows={({ count, from, to }) =>
                intl.formatMessage(messages.pageRange, { count, from, to })
              }
              labelRowsPerPage={intl.formatMessage(messages.rowsPerPage)}
              onPageChange={(_, nextPage) => setPage(nextPage)}
              onRowsPerPageChange={(event) => {
                setRowsPerPage(parseInt(event.target.value, 10));
                setPage(0);
              }}
              page={currentPage}
              rowsPerPage={rowsPerPage}
              rowsPerPageOptions={PAGE_SIZE_OPTIONS}
            />
          )}
        </ListingTable.Provider>
      </Stack>
    );
  }

  const detachMessage = (() => {
    if (!pendingDetach) return '';
    const [plan] = pendingDetach.plans;
    if (pendingDetach.plans.length > 1) return intl.formatMessage(messages.detachSeveral);
    const message = isDeprecated(plan)
      ? messages.detachDeprecated
      : plan.status !== 'ACTIVE'
        ? messages.detachInactive
        : messages.detachExpired;
    return intl.formatMessage(message, { plan: plan.displayName });
  })();

  return (
    <Stack spacing={2}>
      <Stack alignItems="flex-start" direction="row" justifyContent="space-between" spacing={2}>
        <PageTitle>
          <PageTitle.Header>
            <FormattedMessage {...messages.title} />
          </PageTitle.Header>
          <PageTitle.SubHeader>
            <SecondaryText component="span" variant="inherit">
              <FormattedMessage {...messages.subtitle} />
            </SecondaryText>
          </PageTitle.SubHeader>
        </PageTitle>
        {plansQuery.data && shownPlans.length > 0 && (
          <Box sx={{ flexShrink: 0, pt: 1 }}>
            <SelectionSummary
              count={planIds.filter((id) => plansById.has(id)).length}
              published={messages.attachedSummary}
              readOnly={readOnly}
              selected={messages.selectedSummary}
              total={shownPlans.length}
            />
          </Box>
        )}
      </Stack>

      {/* Hidden while the attach dialog is open; shown once it is skipped. */}
      {plansQuery.data && missing.length > 0 && prompt === null && (
        <Alert
          action={
            readOnly || missingToAttach.length === 0 ? undefined : (
              <Button
                color="inherit"
                disabled={saving}
                onClick={attachMissingPolicies}
                size="small"
              >
                <FormattedMessage {...messages.attachMissing} />
              </Button>
            )
          }
          severity="warning"
        >
          <FormattedMessage {...messages.missingPolicies} />
          <PolicyBullets labels={missing.map(labelOf)} />
          {!readOnly && missingToAttach.length === 0 && (
            <FormattedMessage {...messages.missingOnPoliciesPage} />
          )}
        </Alert>
      )}
      {plansQuery.data && missingUnavailable.length > 0 && prompt === null && (
        <Alert severity="warning">
          <FormattedMessage {...messages.unavailablePolicies} />
          <PolicyBullets labels={missingUnavailable.map(labelOf)} />
        </Alert>
      )}
      {notice}
      {plansBody}

      {!readOnly && (
        <SaveBar
          changeCount={changeCount}
          dirty={dirty}
          disabled={saveDisabled}
          onCancel={cancel}
          onSave={save}
          saving={saving}
        />
      )}

      <ConfirmDialog
        cancelLabel={intl.formatMessage(dialogText.cancel)}
        confirmLabel={intl.formatMessage(dialogText.confirm)}
        maxWidth="sm"
        message={
          prompt
            ? intl.formatMessage(dialogText.message, { count: prompt.count, plan: prompt.plan })
            : ''
        }
        onCancel={() => setPrompt(null)}
        onConfirm={confirmPrompt}
        open={prompt !== null}
        title={intl.formatMessage(dialogText.title)}
      >
        {prompt && (
          <>
            <PolicyRows labels={prompt.names.map(labelOf)} moved={prompt.moved} />
            <Typography color="text.secondary" variant="caption">
              <FormattedMessage {...dialogText.question} />
            </Typography>
          </>
        )}
      </ConfirmDialog>

      <ConfirmDialog
        cancelLabel={intl.formatMessage(messages.detachCancel)}
        confirmColor="warning"
        confirmLabel={intl.formatMessage(messages.detachConfirm)}
        maxWidth="sm"
        message={detachMessage}
        // Cancel keeps the plans attached, as they were.
        onCancel={() => setPendingDetach(null)}
        onConfirm={() => {
          if (!pendingDetach) return;
          const { tick, untick } = pendingDetach;
          setPendingDetach(null);
          handleSelection(
            new Set([...planIds.filter((id) => !untick.includes(id)), ...tick]),
            true,
          );
        }}
        open={pendingDetach !== null}
        title={intl.formatMessage(messages.detachClosedTitle, {
          count: pendingDetach?.plans.length ?? 1,
        })}
      >
        {pendingDetach && pendingDetach.plans.length > 1 && (
          <Box component="ul" sx={{ m: 0, pl: 2.5 }}>
            {pendingDetach.plans.map((plan) => (
              <Typography component="li" key={plan.id} variant="body2">
                {plan.displayName}
              </Typography>
            ))}
          </Box>
        )}
        <Typography color="text.secondary" variant="caption">
          <FormattedMessage {...messages.detachUndo} />
        </Typography>
      </ConfirmDialog>
    </Stack>
  );
}

/** Develop › Usage Plans for a REST API: its plans and API-level policies in one update. */
export function UsagePlansPanel({ api }: { api: RestApi }) {
  const update = useUpdateRestApi();
  // As on the Policies page: a gateway-owned API, or a caller who may not update it, sees the
  // page but cannot change it.
  const canUpdate = useCan('UpdateRESTAPI');
  // Resource policies are not edited here; they count towards what applies to every request.
  const operations = useMemo(() => toEditableOperations(api), [api]);
  return (
    <PlanAttachmentPanel
      apiPolicies={api.policies ?? []}
      attachedPlanIds={attachedPlanIdsOf(api)}
      deprecatedPlanIds={deprecatedPlanIdsOf(api)}
      kind="rest"
      onSave={(planIds, policies, editedOperations, onSaved) => {
        if (!api.id) return;
        update.mutate(
          {
            restApiId: api.id,
            body: withAttachedPlans(
              withPolicyEdits(api, { operations: editedOperations, policies }),
              planIds,
            ),
          },
          // No `onError`: the query client's `onMutationError` already notifies.
          { onSuccess: onSaved },
        );
      }}
      operations={operations}
      readOnly={api.readOnly === true || !canUpdate}
      saveDisabled={!api.id}
      saving={update.isPending}
    />
  );
}

/**
 * The `metadata` of a GraphQL API update that stores its plans and API-level policies: the whole
 * API, with the schema resupplied (introspection as is, anything else as the resolved SDL inline)
 * so the update does not re-derive it.
 */
export const graphqlUsagePlansMetadata = (
  api: GraphQLApiDetail,
  planIds: string[],
  policies: Policy[],
  sdl: string | undefined,
) => {
  const needsSdl = api.schemaSource !== 'introspection' && api.schemaSource !== undefined;
  // Never resupply an empty schema in place of the API's own: no SDL, no update.
  if (needsSdl && !sdl) return null;
  return {
    ...withAttachedPlans(api, planIds),
    policies: policies.map(withMajorPolicyVersion),
    ...(needsSdl
      ? { schemaSource: 'inline' as const, sdl: sdl as string }
      : { schemaSource: 'introspection' as const }),
  };
};

/**
 * Develop › Usage Plans for a GraphQL API. Saved as the GraphQL Policies page saves: the whole API
 * as metadata, with the schema resupplied (introspection as is, anything else as the resolved SDL
 * inline) so the update does not re-derive it.
 */
export function GraphqlUsagePlansPanel({ api }: { api: GraphQLApiDetail }) {
  const update = useUpdateGraphQLApi();
  const sdlQuery = useGraphQLApiSdl(api.id);
  const needsSdlForSave = api.schemaSource !== 'introspection' && api.schemaSource !== undefined;
  const canUpdate = useCan('UpdateGraphQLAPI');
  const intl = useIntl();
  return (
    <PlanAttachmentPanel
      apiPolicies={api.policies ?? []}
      attachedPlanIds={attachedPlanIdsOf(api)}
      deprecatedPlanIds={deprecatedPlanIdsOf(api)}
      kind="graphql"
      notice={
        needsSdlForSave && sdlQuery.error ? (
          <Alert
            action={
              <Button color="inherit" onClick={() => void sdlQuery.refetch()} size="small">
                <FormattedMessage {...messages.sdlRetry} />
              </Button>
            }
            severity="error"
          >
            {intl.formatMessage(messages.sdlError)}
          </Alert>
        ) : undefined
      }
      onSave={(planIds, policies, _operations, onSaved) => {
        if (!api.id) return;
        const graphqlApiId = api.id;
        // The update replaces the stored schema with the SDL it carries, so the SDL is read again
        // at save time: a cached copy would bring back a schema another session has replaced.
        const send = (sdl: string | undefined) => {
          const metadata = graphqlUsagePlansMetadata(api, planIds, policies, sdl);
          if (!metadata) return;
          update.mutate({ graphqlApiId, body: { metadata } }, { onSuccess: onSaved });
        };
        if (!needsSdlForSave) {
          send(undefined);
          return;
        }
        void sdlQuery.refetch().then((fresh) => {
          // A failed read shows its error (and retry) above the panel; nothing is saved.
          if (fresh.isSuccess) send(fresh.data);
        });
      }}
      readOnly={Boolean(api.readOnly) || !canUpdate}
      // A schema stored inline or from a file is resupplied as SDL: no save until it has loaded.
      saveDisabled={!api.id || (needsSdlForSave && (!sdlQuery.data || sdlQuery.isError))}
      saving={update.isPending || (needsSdlForSave && sdlQuery.isFetching)}
    />
  );
}

/** The GraphQL route's page: it lives outside the REST API scope, so it reads its own param. */
export function GraphqlUsagePlansPage() {
  const intl = useIntl();
  const { graphqlApiHandler } = useParams();
  const apiQuery = useGraphQLApi(graphqlApiHandler);
  // A failed background refresh keeps the editor, and its unsaved edits, on the last API loaded.
  const content = apiQuery.data ? (
    <Stack spacing={2}>
      {apiQuery.error && (
        <Alert severity="warning">{intl.formatMessage(messages.refreshError)}</Alert>
      )}
      <GraphqlUsagePlansPanel api={apiQuery.data} key={apiQuery.data.id} />
    </Stack>
  ) : apiQuery.isPending ? (
    <LoadingState label={intl.formatMessage(messages.loading)} />
  ) : (
    <ErrorState title={intl.formatMessage(messages.notFound)} />
  );
  return <AppPage>{content}</AppPage>;
}

export function UsagePlansPage() {
  const intl = useIntl();
  const { params } = useConsoleScope();
  const apiQuery = useRestApi(params.apiHandler);

  // A failed background refresh keeps the editor, and its unsaved edits, on the last API loaded.
  const content = apiQuery.data ? (
    <Stack spacing={2}>
      {apiQuery.error && (
        <Alert severity="warning">{intl.formatMessage(messages.refreshError)}</Alert>
      )}
      {/* Keyed by the API, so moving to another API starts from its own plans and policies. */}
      <UsagePlansPanel api={apiQuery.data} key={apiQuery.data.id} />
    </Stack>
  ) : apiQuery.isPending ? (
    <LoadingState label={intl.formatMessage(messages.loading)} />
  ) : apiQuery.error ? (
    <ErrorState title={intl.formatMessage(messages.loadError)} />
  ) : (
    <ErrorState title={intl.formatMessage(messages.notFound)} />
  );

  return (
    <AppPage>
      <ScopeGate
        prompt={intl.formatMessage(messages.scopePrompt)}
        requires="api"
        to={routes.apiDevelopUsagePlans}
      >
        {content}
      </ScopeGate>
    </AppPage>
  );
}
