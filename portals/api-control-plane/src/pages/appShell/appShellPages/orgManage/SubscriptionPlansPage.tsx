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

import { useEffect, useState } from 'react';
import {
  Alert,
  Box,
  Button,
  Chip,
  chipClasses,
  IconButton,
  ListingTable,
  PageTitle,
  SearchBar,
  Stack,
  Switch,
  TablePagination,
  Tooltip,
  Typography,
} from '@wso2/oxygen-ui';
import { Archive, Eye, Pencil, Plus, SearchX } from '@wso2/oxygen-ui-icons-react';
import { defineMessages, FormattedMessage, useIntl } from 'react-intl';

import { useMetersById } from '@/api/resources/meters';
import {
  useDeprecateSubscriptionPlan,
  useSubscriptionPlan,
  useSubscriptionPlans,
  useUpdateSubscriptionPlan,
  type SubscriptionPlan,
} from '@/api/resources/subscriptionPlans';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { useNotifications } from '@/components/Notifications';
import { useTrackFeature } from '@/featureUsage';
import { SubscriptionPlanIllustration } from '@/components/illustrations/SubscriptionPlanIllustration';
import { EmptyResults } from '@/components/common/EmptyResults';
import { EmptyState, ErrorState, LoadingState } from '@/components/StateViews';
import { useDebouncedValue } from '@/hooks/useDebouncedValue';
import { Can } from '@/permissions';
import { PlanConditionChips } from './components/PlanConditionChips';
import { SubscriptionPlanFormDialog } from './components/SubscriptionPlanFormDialog';
import { pricingSummary, summaryMeterIds } from './components/pricingFormat';

const PAGE_SIZE_OPTIONS = [5, 10, 15, 20];

/** Fixed column widths, so the columns stay put whatever the page shows. Conditions takes the rest. */
const COLUMN_WIDTHS = { actions: 140, name: '24%', pricing: '16%', status: 144 } as const;

/** One action's slot, so the actions line up from row to row whichever of them a row has. */
const ACTION_SLOT = 40;

/** A status chip as the publication cards show one, without the dot. */
const statusChipSx = {
  typography: 'caption',
  [`& .${chipClasses.label}`]: { px: 1.25 },
} as const;
const SEARCH_DEBOUNCE_MS = 300;

const messages = defineMessages({
  activated: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.notification.activated',
    defaultMessage: 'Activated plan "{name}".',
  },
  columnActions: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.column.actions',
    defaultMessage: 'Actions',
  },
  columnConditions: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.column.conditions',
    defaultMessage: 'Conditions',
  },
  columnName: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.column.name',
    defaultMessage: 'Name',
  },
  columnPricing: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.column.pricing',
    defaultMessage: 'Pricing',
  },
  columnStatus: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.column.status',
    defaultMessage: 'Status',
  },
  createButton: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.action.create',
    defaultMessage: 'Create plan',
  },
  deactivated: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.notification.deactivated',
    defaultMessage: 'Deactivated plan "{name}".',
  },
  deprecateAction: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.action.deprecate',
    defaultMessage: 'Deprecate {name}',
    description: 'Accessible name of the per-row deprecate icon button; {name} is the plan.',
  },
  deprecateHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.action.deprecateHint',
    defaultMessage:
      'Deprecate: permanently stops this plan from being attached to APIs or subscribed to. Current subscriptions keep working. This can’t be undone.',
    description: 'Tooltip on the per-row deprecate icon button.',
  },
  activeChip: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.activeChip',
    defaultMessage: 'Active',
    description: 'Status chip, in the Status column, of an active plan.',
  },
  inactiveChip: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.inactiveChip',
    defaultMessage: 'Inactive',
    description: 'Status chip, in the Status column, of an inactive plan.',
  },
  deactivateHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.action.deactivateHint',
    defaultMessage:
      'Deactivate: temporarily stops this plan from being attached to APIs. Current attachments and subscriptions keep working, and you can activate it again.',
    description: 'Tooltip on the per-row status switch of an active plan.',
  },
  activateHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.action.activateHint',
    defaultMessage: 'Activate: lets this plan be attached to APIs again.',
    description: 'Tooltip on the per-row status switch of an inactive plan.',
  },
  deprecateConfirmAction: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.deprecate.confirmAction',
    defaultMessage: 'Deprecate',
  },
  deprecateConfirmInputLabel: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.deprecate.confirmInputLabel',
    defaultMessage: 'Type the plan name to confirm',
  },
  deprecateFailed: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.deprecate.failed',
    defaultMessage: 'Failed to deprecate the plan.',
  },
  deprecateMessage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.deprecate.message',
    defaultMessage:
      'Deprecating "{name}" keeps it for its current subscribers, but it can no longer be attached to APIs, offered in publications or subscribed to. This can’t be undone.',
  },
  deprecateAttached: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.deprecate.attached',
    defaultMessage:
      '{count, plural, one {It is attached to # API, which can no longer publish it.} other {It is attached to # APIs, which can no longer publish it.}}',
    description:
      'Added to the deprecate message when APIs (REST APIs and MCP proxies) have the plan attached. # is how many.',
  },
  deprecateSucceeded: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.deprecate.succeeded',
    defaultMessage: 'Deprecated plan "{name}".',
  },
  deprecateUsageError: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.deprecateUsageError',
    defaultMessage: 'Couldn’t check which APIs offer this plan, so it can’t be deprecated yet.',
  },
  deprecateUsageRetry: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.deprecateUsageRetry',
    defaultMessage: 'Retry',
  },
  deprecateTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.deprecate.title',
    defaultMessage: 'Deprecate plan',
  },
  deprecatedChip: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.deprecated',
    defaultMessage: 'Deprecated',
    description: 'Status chip, in the Status column, of a deprecated plan.',
  },
  editAction: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.action.edit',
    defaultMessage: 'Edit {name}',
    description: 'Accessible name of the per-row edit icon button; {name} is the plan.',
  },
  viewAction: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.action.view',
    defaultMessage: 'View {name}',
    description:
      'Accessible name of the per-row view icon button of a deprecated plan, which opens it read-only; {name} is the plan.',
  },
  emptyAction: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.empty.action',
    defaultMessage: 'Create plan',
  },
  emptyDescription: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.empty.description',
    defaultMessage:
      'Plans set the conditions an app subscribes to, such as how many requests, tool calls or tokens it can use in a time window. Enable one on the APIs you publish.',
  },
  emptyTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.empty.title',
    defaultMessage: 'Create your first subscription plan',
  },
  errorMessage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.error.message',
    defaultMessage: 'Unable to load subscription plans',
  },
  loading: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.loading',
    defaultMessage: 'Loading subscription plans',
  },
  nextPage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.pagination.next',
    defaultMessage: 'Next page',
  },
  clearSearch: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.SubscriptionPlansPage.clearSearch',
    defaultMessage: 'Clear search',
  },
  noMatchesDescription: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.noMatches.description',
    defaultMessage: 'Try a different search term.',
  },
  noMatchesTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.noMatches.title',
    defaultMessage: 'No matching plans',
  },
  pageRange: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.pagination.range',
    defaultMessage: '{from}–{to} of {count, number}',
    description: 'Pager summary: the plan rows shown on this page out of the total.',
  },
  previousPage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.pagination.previous',
    defaultMessage: 'Previous page',
  },
  rowsPerPage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.pagination.rowsPerPage',
    defaultMessage: 'Plans per page',
  },
  searchPlaceholder: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.searchPlaceholder',
    defaultMessage: 'Search plans',
  },
  statusActive: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.status.active',
    defaultMessage: '{name}, active',
    description: 'Accessible name of the per-row status switch when the plan is active.',
  },
  statusInactive: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.status.inactive',
    defaultMessage: '{name}, inactive',
    description: 'Accessible name of the per-row status switch when the plan is inactive.',
  },
  subtitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.subtitle',
    defaultMessage:
      'Define the plans your APIs offer, and the limits and pricing each one gives a subscriber.',
  },
  title: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.title',
    defaultMessage: 'Subscription Plans',
  },
  updateFailed: {
    id: 'apiControlPlane.pages.appShell.appShellPages.settings.SubscriptionPlansPage.update.failed',
    defaultMessage: 'Failed to update the plan.',
  },
});

type PlanStatusSwitchProps = {
  busy: boolean;
  checked: boolean;
  /** Set by Can when the user may not change the plan; Can then shows its own explanation. */
  disabled?: boolean;
  hint: string;
  label: string;
  onToggle: () => void;
};

/** A plan's Active switch with its hint. Disabled by Can, it is a plain disabled switch. */
function PlanStatusSwitch({
  busy,
  checked,
  disabled,
  hint,
  label,
  onToggle,
}: PlanStatusSwitchProps) {
  const control = (
    <Switch
      checked={checked}
      disabled={disabled || busy}
      onChange={onToggle}
      size="small"
      slotProps={{ input: { 'aria-label': label } }}
    />
  );
  if (disabled) return control;
  return (
    <Tooltip title={hint}>
      {/* A span, so the tooltip still shows while the switch is busy. */}
      <span>{control}</span>
    </Tooltip>
  );
}

export function SubscriptionPlansPage() {
  const intl = useIntl();
  const { notify } = useNotifications();
  const [search, setSearch] = useState('');
  const [page, setPage] = useState(0);
  const [rowsPerPage, setRowsPerPage] = useState(PAGE_SIZE_OPTIONS[0]);

  const debouncedSearch = useDebouncedValue(search.trim(), SEARCH_DEBOUNCE_MS);

  const plansQuery = useSubscriptionPlans({
    limit: rowsPerPage,
    offset: page * rowsPerPage,
    query: debouncedSearch || undefined,
  });
  // The unit a per-unit price counts (call or token) comes from its meter: only the page's are
  // read.
  const { meters } = useMetersById(
    (plansQuery.data?.list ?? []).flatMap((plan) => summaryMeterIds(plan.pricing)),
  );
  const updateMutation = useUpdateSubscriptionPlan();
  const deprecateMutation = useDeprecateSubscriptionPlan();
  const trackFeature = useTrackFeature();

  const [dialogTarget, setDialogTarget] = useState<'create' | SubscriptionPlan | null>(null);
  const [deprecateTarget, setDeprecateTarget] = useState<SubscriptionPlan | null>(null);
  // How many APIs have the plan attached: they can no longer publish it once it is deprecated.
  // Only the plan's detail carries it, so the deprecation waits for that, and the warning with it.
  const deprecateUsageQuery = useSubscriptionPlan(deprecateTarget?.id ?? undefined);
  const deprecateUsage = deprecateUsageQuery.data?.usage;
  const deprecateAttachedCount =
    (deprecateUsage?.restApis ?? 0) + (deprecateUsage?.mcpProxies ?? 0);

  const plans = plansQuery.data?.list ?? [];
  const total = plansQuery.data?.pagination.total ?? 0;
  const lastPage = Math.max(0, Math.ceil(total / rowsPerPage) - 1);
  const currentPage = Math.min(page, lastPage);
  // The create prompt is for an organization with no plans, not for an empty search.
  const isFirstRun = total === 0 && debouncedSearch === '';

  // A new search starts from the first page.
  useEffect(() => setPage(0), [debouncedSearch]);

  // A search or page-size change can leave `page` past the end.
  useEffect(() => {
    if (page > lastPage) setPage(lastPage);
  }, [page, lastPage]);

  const toggleStatus = (plan: SubscriptionPlan) => {
    if (!plan.id) return;
    const nextStatus = plan.status === 'ACTIVE' ? 'INACTIVE' : 'ACTIVE';
    trackFeature('apip.monetization.subscription-plan-status-change-click', {
      status: nextStatus === 'ACTIVE' ? 'active' : 'inactive',
    });
    updateMutation.mutate(
      {
        // Sends a partial update so a stale plan can't overwrite its conditions.
        body: { displayName: plan.displayName, id: plan.id, status: nextStatus },
        subscriptionPlanId: plan.id,
      },
      {
        onError: (error) =>
          notify(error.message || intl.formatMessage(messages.updateFailed), 'error'),
        onSuccess: () =>
          notify(
            intl.formatMessage(
              nextStatus === 'ACTIVE' ? messages.activated : messages.deactivated,
              {
                name: plan.displayName,
              },
            ),
            'success',
          ),
      },
    );
  };

  // Deprecating keeps the plan (listed after the current ones), so it is always allowed.
  const confirmDeprecate = () => {
    if (!deprecateTarget?.id) return;
    const { displayName, id } = deprecateTarget;
    // The feature code predates deprecation: DELETE /subscription-plans/{id} now deprecates.
    trackFeature('apip.monetization.subscription-plan-delete-click', {});
    deprecateMutation.mutate(
      { subscriptionPlanId: id },
      {
        onError: (error) =>
          notify(error.message || intl.formatMessage(messages.deprecateFailed), 'error'),
        onSuccess: () => {
          notify(intl.formatMessage(messages.deprecateSucceeded, { name: displayName }), 'success');
          setDeprecateTarget(null);
        },
      },
    );
  };

  if (plansQuery.isPending) return <LoadingState label={intl.formatMessage(messages.loading)} />;
  if (plansQuery.error) return <ErrorState message={intl.formatMessage(messages.errorMessage)} />;

  return (
    <>
      <PageTitle>
        <PageTitle.Header>
          <FormattedMessage {...messages.title} />
        </PageTitle.Header>
        <PageTitle.SubHeader>
          <FormattedMessage {...messages.subtitle} />
        </PageTitle.SubHeader>
        {!isFirstRun && (
          <PageTitle.Actions>
            <Can do="CreateSubscriptionPlan" denied="disable">
              <Button
                onClick={() => setDialogTarget('create')}
                startIcon={<Plus size={18} />}
                variant="contained"
              >
                <FormattedMessage {...messages.createButton} />
              </Button>
            </Can>
          </PageTitle.Actions>
        )}
      </PageTitle>

      {isFirstRun ? (
        <EmptyState
          actionIcon={<Plus size={18} />}
          actionLabel={intl.formatMessage(messages.emptyAction)}
          description={intl.formatMessage(messages.emptyDescription)}
          illustration={<SubscriptionPlanIllustration />}
          onAction={() => setDialogTarget('create')}
          operationId="CreateSubscriptionPlan"
          title={intl.formatMessage(messages.emptyTitle)}
        />
      ) : (
        <Stack spacing={2.5}>
          <SearchBar
            fullWidth
            onChange={(event) => setSearch(event.target.value)}
            placeholder={intl.formatMessage(messages.searchPlaceholder)}
            value={search}
          />

          {plans.length === 0 ? (
            <EmptyResults
              actionLabel={intl.formatMessage(messages.clearSearch)}
              description={intl.formatMessage(messages.noMatchesDescription)}
              illustration={<SearchX size={34} strokeWidth={1.5} />}
              onAction={() => setSearch('')}
              title={intl.formatMessage(messages.noMatchesTitle)}
            />
          ) : (
            <ListingTable.Provider>
              <ListingTable.Container>
                <ListingTable sx={{ tableLayout: 'fixed', width: '100%' }}>
                  <ListingTable.Head>
                    <ListingTable.Row>
                      <ListingTable.Cell sx={{ width: COLUMN_WIDTHS.name }}>
                        <FormattedMessage {...messages.columnName} />
                      </ListingTable.Cell>
                      <ListingTable.Cell>
                        <FormattedMessage {...messages.columnConditions} />
                      </ListingTable.Cell>
                      <ListingTable.Cell sx={{ width: COLUMN_WIDTHS.pricing }}>
                        <FormattedMessage {...messages.columnPricing} />
                      </ListingTable.Cell>
                      <ListingTable.Cell align="center" sx={{ width: COLUMN_WIDTHS.status }}>
                        <FormattedMessage {...messages.columnStatus} />
                      </ListingTable.Cell>
                      <ListingTable.Cell align="center" sx={{ width: COLUMN_WIDTHS.actions }}>
                        <FormattedMessage {...messages.columnActions} />
                      </ListingTable.Cell>
                    </ListingTable.Row>
                  </ListingTable.Head>
                  <ListingTable.Body>
                    {plans.map((plan) => (
                      <ListingTable.Row key={plan.id ?? plan.displayName}>
                        <ListingTable.Cell>
                          <Stack
                            alignItems="center"
                            direction="row"
                            spacing={1}
                            sx={{ minWidth: 0 }}
                          >
                            <Typography
                              noWrap
                              sx={{ fontWeight: 600 }}
                              title={plan.displayName}
                              variant="body2"
                            >
                              {plan.displayName}
                            </Typography>
                          </Stack>
                        </ListingTable.Cell>
                        <ListingTable.Cell sx={{ overflow: 'hidden' }}>
                          {/* One line in every row: three chips at most, the rest in "+N". */}
                          <PlanConditionChips conditions={plan.conditions} singleLine />
                        </ListingTable.Cell>
                        <ListingTable.Cell>
                          <Typography
                            color={plan.pricing ? 'text.primary' : 'text.secondary'}
                            noWrap
                            variant="body2"
                          >
                            {pricingSummary(intl, plan.pricing, meters)}
                          </Typography>
                        </ListingTable.Cell>
                        <ListingTable.Cell align="center">
                          {/* Active green, Inactive yellow, Deprecated red. */}
                          <Chip
                            color={
                              plan.deprecated
                                ? 'error'
                                : plan.status === 'ACTIVE'
                                  ? 'success'
                                  : 'warning'
                            }
                            label={
                              <FormattedMessage
                                {...(plan.deprecated
                                  ? messages.deprecatedChip
                                  : plan.status === 'ACTIVE'
                                    ? messages.activeChip
                                    : messages.inactiveChip)}
                              />
                            }
                            size="small"
                            sx={statusChipSx}
                            variant="outlined"
                          />
                        </ListingTable.Cell>
                        <ListingTable.Cell align="center">
                          <Stack alignItems="center" direction="row" justifyContent="center">
                            {/* A deprecated plan can't change, its status included: it can only be viewed. */}
                            <Box
                              sx={{
                                display: 'flex',
                                justifyContent: 'center',
                                width: ACTION_SLOT + 8,
                              }}
                            >
                              {!plan.deprecated && (
                                // Can disables its direct child when the permission is denied (or the
                                // organization is read-only), so the switch itself is that child.
                                <Can do="UpdateSubscriptionPlan" denied="disable">
                                  <PlanStatusSwitch
                                    busy={updateMutation.isPending}
                                    checked={plan.status === 'ACTIVE'}
                                    hint={intl.formatMessage(
                                      plan.status === 'ACTIVE'
                                        ? messages.deactivateHint
                                        : messages.activateHint,
                                    )}
                                    label={intl.formatMessage(
                                      plan.status === 'ACTIVE'
                                        ? messages.statusActive
                                        : messages.statusInactive,
                                      { name: plan.displayName },
                                    )}
                                    onToggle={() => toggleStatus(plan)}
                                  />
                                </Can>
                              )}
                            </Box>
                            <Box
                              sx={{ display: 'flex', justifyContent: 'center', width: ACTION_SLOT }}
                            >
                              {plan.deprecated ? (
                                // Read-only, so anyone who can list the plans can open it.
                                <Tooltip
                                  title={intl.formatMessage(messages.viewAction, {
                                    name: plan.displayName,
                                  })}
                                >
                                  <IconButton
                                    aria-label={intl.formatMessage(messages.viewAction, {
                                      name: plan.displayName,
                                    })}
                                    onClick={() => setDialogTarget(plan)}
                                    size="small"
                                  >
                                    <Eye size={16} />
                                  </IconButton>
                                </Tooltip>
                              ) : (
                                <Can do="UpdateSubscriptionPlan" denied="hide">
                                  <Tooltip
                                    title={intl.formatMessage(messages.editAction, {
                                      name: plan.displayName,
                                    })}
                                  >
                                    <IconButton
                                      aria-label={intl.formatMessage(messages.editAction, {
                                        name: plan.displayName,
                                      })}
                                      onClick={() => setDialogTarget(plan)}
                                      size="small"
                                    >
                                      <Pencil size={16} />
                                    </IconButton>
                                  </Tooltip>
                                </Can>
                              )}
                            </Box>
                            <Box
                              sx={{ display: 'flex', justifyContent: 'center', width: ACTION_SLOT }}
                            >
                              {!plan.deprecated && (
                                <Can do="DeprecateSubscriptionPlan" denied="hide">
                                  <Tooltip title={intl.formatMessage(messages.deprecateHint)}>
                                    <IconButton
                                      aria-label={intl.formatMessage(messages.deprecateAction, {
                                        name: plan.displayName,
                                      })}
                                      color="error"
                                      onClick={() => setDeprecateTarget(plan)}
                                      size="small"
                                    >
                                      <Archive size={16} />
                                    </IconButton>
                                  </Tooltip>
                                </Can>
                              )}
                            </Box>
                          </Stack>
                        </ListingTable.Cell>
                      </ListingTable.Row>
                    ))}
                  </ListingTable.Body>
                </ListingTable>
              </ListingTable.Container>
            </ListingTable.Provider>
          )}

          {total > PAGE_SIZE_OPTIONS[0] && (
            <TablePagination
              component="div"
              count={total}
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
        </Stack>
      )}

      <SubscriptionPlanFormDialog
        onClose={() => setDialogTarget(null)}
        open={dialogTarget !== null}
        plan={dialogTarget === 'create' ? null : dialogTarget}
      />

      <ConfirmDialog
        confirmInputLabel={intl.formatMessage(messages.deprecateConfirmInputLabel)}
        // Confirmable only once the usage has loaded, so the warning below is never missing.
        confirmDisabled={deprecateTarget !== null && !deprecateUsageQuery.isSuccess}
        confirmLabel={intl.formatMessage(messages.deprecateConfirmAction)}
        confirmPhrase={deprecateTarget?.displayName ?? ''}
        destructive
        loading={deprecateMutation.isPending}
        message={
          deprecateTarget
            ? [
                intl.formatMessage(messages.deprecateMessage, {
                  name: deprecateTarget.displayName,
                }),
                deprecateAttachedCount > 0
                  ? intl.formatMessage(messages.deprecateAttached, {
                      count: deprecateAttachedCount,
                    })
                  : '',
              ]
                .filter(Boolean)
                .join(' ')
            : ''
        }
        onCancel={() => setDeprecateTarget(null)}
        onConfirm={confirmDeprecate}
        open={deprecateTarget !== null}
        title={intl.formatMessage(messages.deprecateTitle)}
      >
        {deprecateTarget && deprecateUsageQuery.isError && (
          <Alert
            action={
              <Button
                color="inherit"
                onClick={() => void deprecateUsageQuery.refetch()}
                size="small"
              >
                <FormattedMessage {...messages.deprecateUsageRetry} />
              </Button>
            }
            severity="error"
          >
            <FormattedMessage {...messages.deprecateUsageError} />
          </Alert>
        )}
      </ConfirmDialog>
    </>
  );
}
