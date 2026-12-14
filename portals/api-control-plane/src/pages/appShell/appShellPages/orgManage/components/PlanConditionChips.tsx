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

import { Box, Chip, Stack, Tooltip, Typography, type Theme } from '@wso2/oxygen-ui';
import { Fragment, useLayoutEffect, useRef, useState } from 'react';
import { defineMessages, useIntl, type IntlShape } from 'react-intl';

import {
  CUSTOM_POLICY_KEY,
  customPolicyOf,
  isBuiltInType,
  type ConditionLimits,
  type PlanCondition,
} from './planConditions';

/** The plans table shows a plan's first five conditions as chips; a "+N" chip lists the rest. */
export const MAX_CONDITION_CHIPS = 3;

const messages = defineMessages({
  allowed: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.components.PlanConditionChips.allowed',
    defaultMessage: 'Allowed past the limit',
    description: 'Tooltip line of a condition that lets requests through once a limit is used up.',
  },
  label: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.components.PlanConditionChips.label',
    defaultMessage:
      '{type, select, requests {Requests} toolCalls {Tool calls} total {Tokens} prompt {Prompt tokens} completion {Completion tokens} other {Custom}}',
    description: 'Name on a condition chip: what the condition counts, or Custom.',
  },
  moreAria: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.components.PlanConditionChips.moreAria',
    defaultMessage: '{count, plural, one {# more condition} other {# more conditions}}',
  },
  moreWindows: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.components.PlanConditionChips.moreWindows',
    defaultMessage: '+{count, number}',
    description: 'How many more limits (or conditions) there are than the chip shows.',
  },
  noLimit: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.components.PlanConditionChips.noLimit',
    defaultMessage: 'No limit',
  },
  noValues: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.components.PlanConditionChips.noValues',
    defaultMessage: 'No values',
  },
  policy: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.components.PlanConditionChips.policy',
    defaultMessage: 'policy = {name} {version}',
    description:
      'Tooltip line naming the policy that enforces a custom condition, e.g. "policy = region-guard v1".',
  },
  pair: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.components.PlanConditionChips.pair',
    defaultMessage: '{name} = {value}',
    description: 'One key-value pair of a custom condition.',
  },
  unlimited: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.components.PlanConditionChips.unlimited',
    defaultMessage: 'Unlimited',
    description: 'Shown for a plan with no conditions.',
  },
  window: {
    id: 'apiControlPlane.pages.appShell.appShellPages.orgManage.components.PlanConditionChips.window',
    defaultMessage:
      '{count} / {amount, plural, one {} other {# }}{unit, select, MINUTE {min} HOUR {hr} DAY {day} MONTH {mo} other {}}',
    description: 'One limit of a condition, e.g. "1,000 / min" or "5,000 / 2 hr".',
  },
});

/** What one chip shows, and its tooltip. */
export type ConditionChip = {
  label: string;
  first: string;
  more: number;
  details: string[];
  custom: boolean;
};

const LABEL_KEYS: Record<string, string> = {
  'request-count': 'requests',
  'tool-call-count': 'toolCalls',
};

/** One chip per condition window (a custom condition: one chip, its values for the tooltip). */
export const conditionChips = (intl: IntlShape, conditions: PlanCondition[]): ConditionChip[] =>
  conditions.flatMap((condition): ConditionChip[] => {
    const params = (condition.params ?? {}) as Record<string, unknown>;
    if (!isBuiltInType(condition.type)) {
      // The policy reads as its name and version, not as the JSON it is stored as.
      const policy = customPolicyOf(condition);
      const values = [
        ...(policy ? [intl.formatMessage(messages.policy, policy)] : []),
        ...Object.entries(params)
          .filter(([name]) => !(policy && name === CUSTOM_POLICY_KEY))
          .map(([name, value]) =>
            intl.formatMessage(messages.pair, {
              name,
              value: typeof value === 'string' ? value : JSON.stringify(value),
            }),
          ),
      ];
      return [
        {
          custom: true,
          details: values.length > 0 ? values : [intl.formatMessage(messages.noValues)],
          first: condition.id ?? '',
          label: intl.formatMessage(messages.label, { type: 'custom' }),
          more: 0,
        },
      ];
    }
    const limits = params as Partial<ConditionLimits>;
    const labelKey =
      condition.type === 'token-count' ? (limits.tokenType ?? 'total') : LABEL_KEYS[condition.type];
    const windows = (limits.limits ?? []).map((window) =>
      intl.formatMessage(messages.window, {
        amount: window.timeAmount ?? 1,
        count: intl.formatNumber(window.count),
        unit: window.timeUnit,
      }),
    );
    const label = intl.formatMessage(messages.label, { type: labelKey });
    const allowed = limits.onExceed === 'allow' ? [intl.formatMessage(messages.allowed)] : [];
    if (windows.length === 0) {
      const none = intl.formatMessage(messages.noLimit);
      return [{ custom: false, details: [none], first: none, label, more: 0 }];
    }
    // Each window is its own chip: two request windows read as two Requests chips.
    return windows.map((window) => ({
      custom: false,
      details: [window, ...allowed],
      first: window,
      label,
      more: 0,
    }));
  });

const chipSx = {
  '& .MuiChip-label': { display: 'flex', gap: 0.75, alignItems: 'center' },
  height: 24,
  typography: 'caption',
} as const;

const chipTitle = (chip: ConditionChip) =>
  chip.custom ? `${chip.label} · ${chip.first}` : chip.label;

/** The tooltip surface: a solid card, not the default grey. Solid because the theme's paper is
 * see-through (it is meant to sit on a blur), which let the table show through the tooltip. */
export const tipSlotProps = {
  tooltip: {
    sx: {
      bgcolor: (theme: Theme) =>
        theme.palette.mode === 'dark' ? theme.palette.grey[900] : theme.palette.common.white,
      border: 1,
      borderColor: 'divider',
      boxShadow: 3,
      color: 'text.primary',
      maxWidth: 360,
      px: 1.5,
      py: 1,
    },
  },
} as const;

/** Whether a chip shows less than its condition: a custom condition shows only its ID, not its values,
 * and a limit chip shows its window but not that requests past it are allowed. */
const hasMore = (chip: ConditionChip) => chip.custom || chip.details.length > 1;

/** Conditions as a compact two-column list: the condition, then its limits (or values). */
const ConditionTip = ({ chips }: { chips: ConditionChip[] }) => (
  <Box
    sx={{
      alignItems: 'baseline',
      columnGap: 1.5,
      display: 'grid',
      gridTemplateColumns: 'auto 1fr',
      rowGap: 0.5,
    }}
  >
    {chips.map((chip, index) => (
      <Fragment key={index}>
        <Typography component="div" noWrap sx={{ fontWeight: 600 }} variant="caption">
          {chipTitle(chip)}
        </Typography>
        <Typography
          color="text.secondary"
          component="div"
          sx={{ fontFamily: 'monospace', whiteSpace: 'pre-line' }}
          variant="caption"
        >
          {/* A custom condition's values one per line; a limit's details on one. */}
          {chip.details.join(chip.custom ? '\n' : ', ')}
        </Typography>
      </Fragment>
    ))}
  </Box>
);

/** A chip's label: what it limits, then the window (or a custom condition's ID). */
const ChipLabel = ({ chip }: { chip: ConditionChip }) => (
  <>
    <Box component="span" sx={{ fontWeight: 600 }}>
      {chip.label}
    </Box>
    <Box component="span" sx={{ fontFamily: 'monospace' }}>
      {chip.first}
    </Box>
  </>
);

/** The gap between chips, in px (`gap={0.75}` at the 8px spacing unit). */
const CHIP_GAP = 6;

/**
 * How many chips fit in a single line `width` px wide, leaving room for a "+N" chip when some are
 * left out. `widths` are the chips' natural widths; `moreWidth` is the "+N" chip's.
 */
export const chipsThatFit = (
  widths: number[],
  moreWidth: number,
  width: number,
  max: number,
): number => {
  const limit = Math.min(max, widths.length);
  let used = 0;
  for (let count = 0; count < limit; count += 1) {
    const next = used + (count > 0 ? CHIP_GAP : 0) + widths[count];
    const reserve = count + 1 < widths.length ? CHIP_GAP + moreWidth : 0;
    if (next + reserve > width) return count;
    used = next;
  }
  return limit;
};

/** The Conditions cell of a plans table: one chip per condition window (a condition with two
 * windows shows two chips), at most `max` (three by default), and a "+N" chip whose tooltip lists the
 * rest; a plan with none is Unlimited. On a single line, only the chips that fit whole are shown: the
 * rest go into "+N", so a narrow column never cuts a chip in half. */
export function PlanConditionChips({
  conditions,
  max = MAX_CONDITION_CHIPS,
  singleLine = false,
}: {
  conditions: PlanCondition[] | undefined;
  max?: number;
  /** Keep the chips on one line (a fixed-height table row), never wrapping. */
  singleLine?: boolean;
}) {
  const intl = useIntl();
  const chips = conditionChips(intl, conditions ?? []);
  const containerRef = useRef<HTMLDivElement>(null);
  const measureRef = useRef<HTMLDivElement>(null);
  const [fitting, setFitting] = useState<number | null>(null);
  // The measuring copies are drawn only once the cell has a width (never in a test, a hidden tab).
  const [measurable, setMeasurable] = useState(false);
  const chipsKey = chips.map((chip) => `${chip.label}\u0000${chip.first}`).join('\u0001');

  // Measure the chips (rendered out of sight at their natural width) against the cell, again whenever
  // the cell changes size. Without layout (a test, a hidden tab) every chip up to `max` is shown.
  useLayoutEffect(() => {
    const container = containerRef.current;
    if (!singleLine || !container) return undefined;
    if (!measurable) {
      if (container.clientWidth > 0) {
        setMeasurable(true);
        return undefined;
      }
      // Laid out later (a tab shown afterwards): start measuring once the cell has a width.
      if (typeof ResizeObserver === 'undefined') return undefined;
      const waiting = new ResizeObserver(() => {
        if (container.clientWidth > 0) setMeasurable(true);
      });
      waiting.observe(container);
      return () => waiting.disconnect();
    }
    const fit = () => {
      const measure = measureRef.current;
      const width = container.clientWidth;
      const items = measure ? (Array.from(measure.children) as HTMLElement[]) : [];
      const more = items.pop();
      if (width === 0 || !more) {
        setFitting(null);
        return;
      }
      setFitting(
        chipsThatFit(
          items.map((item) => item.offsetWidth),
          more.offsetWidth,
          width,
          max,
        ),
      );
    };
    fit();
    if (typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(fit);
    observer.observe(container);
    return () => observer.disconnect();
  }, [singleLine, max, chipsKey, measurable]);

  if (chips.length === 0) {
    return (
      <Typography color="text.secondary" variant="body2">
        {intl.formatMessage(messages.unlimited)}
      </Typography>
    );
  }
  const count = Math.min(max, fitting ?? max);
  const shown = chips.slice(0, count);
  const rest = chips.slice(count);
  return (
    <Stack
      direction="row"
      flexWrap={singleLine ? 'nowrap' : 'wrap'}
      gap={0.75}
      ref={containerRef}
      sx={
        singleLine
          ? { m: '-1px', minWidth: 0, overflow: 'hidden', p: '1px', position: 'relative' }
          : undefined
      }
    >
      {singleLine && measurable && (
        // Every chip, and a "+N", at natural width and out of sight, to measure what fits.
        <Stack
          aria-hidden
          direction="row"
          ref={measureRef}
          sx={{
            height: 0,
            left: 0,
            overflow: 'hidden',
            position: 'absolute',
            top: 0,
            visibility: 'hidden',
          }}
        >
          {chips.map((chip, index) => (
            <Chip
              key={index}
              label={<ChipLabel chip={chip} />}
              size="small"
              sx={{ ...chipSx, flexShrink: 0 }}
              variant="outlined"
            />
          ))}
          <Chip
            label={intl.formatMessage(messages.moreWindows, { count: chips.length })}
            size="small"
            sx={{ ...chipSx, flexShrink: 0 }}
            variant="outlined"
          />
        </Stack>
      )}
      {shown.map((chip, index) => {
        const label = (
          <Chip
            label={<ChipLabel chip={chip} />}
            size="small"
            sx={{ ...chipSx, flexShrink: 0 }}
            tabIndex={hasMore(chip) ? 0 : undefined}
            variant="outlined"
          />
        );
        // A custom condition's chip has a tooltip with its values; a limit chip says it all.
        return hasMore(chip) ? (
          <Tooltip key={index} slotProps={tipSlotProps} title={<ConditionTip chips={[chip]} />}>
            {label}
          </Tooltip>
        ) : (
          <Fragment key={index}>{label}</Fragment>
        );
      })}
      {rest.length > 0 && (
        <Tooltip slotProps={tipSlotProps} title={<ConditionTip chips={rest} />}>
          <Chip
            aria-label={intl.formatMessage(messages.moreAria, { count: rest.length })}
            label={intl.formatMessage(messages.moreWindows, { count: rest.length })}
            size="small"
            sx={{ ...chipSx, flexShrink: 0 }}
            tabIndex={0}
            variant="outlined"
          />
        </Tooltip>
      )}
    </Stack>
  );
}
