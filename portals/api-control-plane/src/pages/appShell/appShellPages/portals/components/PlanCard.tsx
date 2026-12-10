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

import { alpha, Box, Chip, Form, Tooltip, Typography, type Theme } from '@wso2/oxygen-ui';
import { Check } from '@wso2/oxygen-ui-icons-react';
import { useState, type MouseEvent } from 'react';
import { defineMessages, FormattedMessage, useIntl, type MessageDescriptor } from 'react-intl';

import { useFormatters } from '@/i18n/useFormatters';
import { isExpired } from '../../develop/usagePlans/usagePlans';
import { focusRingSx } from '@/theme/receipes';

const messages = defineMessages({
  deprecated: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.deprecated',
    defaultMessage: 'Deprecated',
    description: 'Chip after the name of a plan that was deprecated.',
  },
  deprecatedDraftHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.deprecatedDraftHint',
    defaultMessage:
      'Plan is deprecated. Its subscribers keep it, but once it is removed from the listing it can’t be offered again.',
    description: 'Tooltip on a draft plan card whose plan is deprecated.',
  },
  deprecatedPublishedHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.deprecatedPublishedHint',
    defaultMessage:
      'Plan is deprecated. Its subscribers keep it, but no one new can subscribe. Republish without it to remove it from the listing.',
    description: 'Tooltip on a published plan card whose plan is deprecated.',
  },
  inactive: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.inactive',
    defaultMessage: 'Inactive',
    description: 'Status chip after the name of a plan whose subscription plan is inactive.',
  },
  inactiveDraftHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.inactiveDraftHint',
    defaultMessage:
      'Plan is inactive. A listing that offers it keeps it while it is selected, but once removed it can’t be offered again until it is active.',
    description: 'Tooltip on a draft plan card whose plan is inactive.',
  },
  edited: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.edited',
    defaultMessage: 'Edited',
    description: 'Chip after the name of a published plan that was changed after it was last published.',
  },
  editedPublishedHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.editedPublishedHint',
    defaultMessage: 'Plan was edited after publishing. Republish to apply changes.',
    description: 'Tooltip on a published plan card whose plan was edited.',
  },
  expired: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.expired',
    defaultMessage: 'Expired',
    description: 'Status chip after the name of a plan whose expiry date has passed.',
  },
  expiredDraftHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.expiredDraftHint',
    defaultMessage:
      'Plan has expired. A listing that offers it keeps it while it is selected, but once removed it can’t be offered again.',
    description: 'Tooltip on a draft plan card whose plan has expired.',
  },
  expiredPublishedHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.expiredPublishedHint',
    defaultMessage:
      'Plan has expired. Its subscribers keep it, but no one new can subscribe. Republish without it to remove it from the listing.',
    description: 'Tooltip on a published plan card whose plan has expired.',
  },
  inactivePublishedHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.inactivePublishedHint',
    defaultMessage: 'Plan is inactive. Republish to remove it from the listing.',
    description: 'Tooltip on a published plan card whose plan is inactive.',
  },
  deletedPublishedHint: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.deletedPublishedHint',
    defaultMessage: 'This plan was deleted. Republish to remove it from the listing.',
    description: 'Tooltip on a published plan card whose plan no longer exists.',
  },
  editedSincePublish: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.editedSincePublish',
    defaultMessage: 'Edited since last publish',
    description: 'Helper text on a published plan card whose plan was changed after it was last published.',
  },
  deletedSincePublish: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.deletedSincePublish',
    defaultMessage: 'Deleted since last publish',
    description: 'Helper text on a published plan card whose plan was deleted after it was last published.',
  },
  expires: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.components.PlanCard.expires',
    defaultMessage: 'Expires {date}',
    description: 'Chip under the name of a plan that has an expiry. {date} is a formatted date.',
  },
});

type PlanCardProps = {
  /** Published view only: the plan no longer exists, so its name is struck through. */
  deleted?: boolean;
  /** The plan was deprecated: both views tag it. The draft shows it only while the selection holds it. */
  deprecated?: boolean;
  disabled?: boolean;
  displayName: string;
  /** The plan was changed after the listing was published. Only the published view shows it; the draft always reads the live plan. */
  edited?: boolean;
  /** The plan is inactive: both views tag it. The draft greys it, and lets it be unticked but not ticked. */
  inactive?: boolean;
  /** What the plan offers, as written in Settings. Absent for a deleted plan. */
  description?: string;
  /** When the plan expires, if it does. Absent for a deleted plan. */
  expiryTime?: string | null;
  onToggle?: () => void;
  readOnly?: boolean;
  selected: boolean;
};

/** The card's own colour: primary in the draft, success in the published view. State is carried by the chips, never the accent. */
type Accent = 'primary' | 'success';

/** The states of a card that get a chip. Deleted has none: its name is struck through. */
type Chipped = 'deprecated' | 'inactive' | 'expired' | 'edited';

/** Side of the leading checkbox square. */
const CHECK_SIZE = 20;

/** Room for two lines of description, so cards with and without one stay level. */
const BODY_MIN_HEIGHT = 40;
/** The height of the name's line, which the selection square is centred on. */
const NAME_LINE_HEIGHT = 28;

/** The plan's name on one line; the whole name on hover, only when it is cut short. */
function PlanName({ deleted, name, unavailable }: { deleted: boolean; name: string; unavailable: boolean }) {
  const [cut, setCut] = useState(false);
  return (
    <Tooltip describeChild disableHoverListener={!cut} title={name}>
      <Typography
        component={deleted ? 'del' : 'span'}
        noWrap
        onMouseEnter={(event: MouseEvent<HTMLElement>) =>
          setCut(event.currentTarget.scrollWidth > event.currentTarget.clientWidth)
        }
        sx={{ color: unavailable ? 'text.secondary' : undefined, fontSize: '1rem', fontWeight: 600, minWidth: 0 }}
        variant="subtitle1"
      >
        {name}
      </Typography>
    </Tooltip>
  );
}

/** The drawn checkbox at the card's left; a real checkbox cannot nest inside a button. A plan no longer available is drawn grey. */
function SelectionSquare({ accent, selected, unavailable }: { accent: Accent; selected: boolean; unavailable: boolean }) {
  return (
    <Box
      sx={(theme) => {
        const color = unavailable ? theme.palette.text.disabled : theme.palette[accent].main;
        return {
          alignItems: 'center',
          bgcolor: selected ? color : 'transparent',
          border: 1.5,
          borderColor: selected ? color : 'text.disabled',
          borderRadius: '6px', // explicit: the theme's base radius would make a 20px square nearly round
          display: 'flex',
          flexShrink: 0,
          height: CHECK_SIZE,
          justifyContent: 'center',
          width: CHECK_SIZE,
        };
      }}
    >
      {selected && <Check color="#fff" size={14} strokeWidth={3} />}
    </Box>
  );
}

/**
 * The card surface: selected border and tint in the accent, then layout, then the read-only block.
 * `Form.CardButton` paints its hover border primary, so a selected card restates it in the accent;
 * a `disabled` card keeps the component's own (suppressed) hover. An unavailable card is plain grey:
 * no tint or shadow, and its hover border stays the divider's.
 */
const planCardSx = (
  theme: Theme,
  {
    accent,
    disabled,
    readOnly,
    selected,
    unavailable,
  }: { accent: Accent; disabled?: boolean; readOnly?: boolean; selected: boolean; unavailable: boolean },
) => ({
  borderColor: selected ? `${accent}.main` : 'divider',
  ...(unavailable && { '&:hover': { borderColor: 'divider' } }),
  ...(selected && {
    backgroundColor: alpha(theme.palette[accent].main, 0.06),
    boxShadow: theme.shadows[1],
    ...(!disabled && { '&:hover': { borderColor: `${accent}.main` } }),
  }),
  ...focusRingSx(theme),
  display: 'flex',
  flexDirection: 'column',
  gap: 2.5,
  p: 3,
  width: '100%',
  ...(readOnly && { cursor: 'default' }),
});

/**
 * One plan in the grid: a single `Form.CardButton` with the `checkbox` role, so the whole card is the hit target
 * (the square is drawn; a real checkbox cannot nest in a button).
 * It shows the plan's name and description only, plus when it expires: what a subscriber chooses by, not its limits
 * or price, which Manage › Subscription Plans shows.
 * The published card (`readOnly`) shows what became of the plan since publish: a deleted or inactive plan goes grey
 * and keeps its tick; deleted is struck through; deprecated, inactive or edited gets an outlined chip (in that
 * order of precedence). A deprecated plan is tagged in the draft too. An edited
 * plan's description gives way to an "Edited since last publish" line, as it would be the current one.
 * `readOnly` never sets `disabled`, so hovering still shows the tooltip.
 */
export function PlanCard({
  deleted = false,
  deprecated = false,
  description,
  disabled,
  displayName,
  edited = false,
  expiryTime,
  inactive = false,
  onToggle,
  readOnly,
  selected,
}: PlanCardProps) {
  const intl = useIntl();
  const { shortDate } = useFormatters();
  const accent: Accent = readOnly ? 'success' : 'primary';
  // No longer available: a deleted or inactive plan the listing still holds, or, in the draft, an inactive or
  // deprecated plan. It goes grey; the draft keeps its tick until it is unticked, and can't tick it again.
  // An expired plan (its expiry date has passed) counts as inactive.
  const expired = !deleted && isExpired({ expiryTime });
  const unavailable = readOnly ? deleted || inactive || expired : inactive || deprecated || expired;

  let chip: Chipped | undefined;
  if (!deleted && deprecated) chip = 'deprecated';
  else if (!deleted && inactive) chip = 'inactive';
  else if (expired) chip = 'expired';
  else if (readOnly && !deleted && edited) chip = 'edited';

  let hint: MessageDescriptor | undefined;
  if (readOnly && deleted) hint = messages.deletedPublishedHint;
  else if (chip === 'deprecated')
    hint = readOnly ? messages.deprecatedPublishedHint : messages.deprecatedDraftHint;
  else if (chip === 'inactive') hint = readOnly ? messages.inactivePublishedHint : messages.inactiveDraftHint;
  else if (chip === 'expired') hint = readOnly ? messages.expiredPublishedHint : messages.expiredDraftHint;
  else if (chip === 'edited') hint = messages.editedPublishedHint;
  const tooltip = hint ? intl.formatMessage(hint) : '';

  // Where the description would sit: an edited or deleted plan has none to show, even when the chip says Inactive.
  const editedSincePublish = Boolean(readOnly) && !deleted && edited;
  let helper: MessageDescriptor | undefined;
  if (readOnly && deleted) helper = messages.deletedSincePublish;
  else if (editedSincePublish) helper = messages.editedSincePublish;

  return (
    // describeChild keeps the plan's name as the card's accessible name.
    <Tooltip describeChild title={tooltip}>
      <Form.CardButton
        alignItems="flex-start"
        aria-checked={selected}
        aria-disabled={readOnly || disabled}
        disabled={!readOnly && disabled}
        onClick={readOnly ? undefined : onToggle}
        role="checkbox"
        selected={selected && !unavailable}
        sx={(theme) =>
          planCardSx(theme, { accent, disabled: !readOnly && disabled, readOnly, selected: selected && !unavailable, unavailable })
        }
        tabIndex={readOnly ? -1 : 0}
      >
        <Box sx={{ alignItems: 'flex-start', display: 'flex', gap: 1.5, minWidth: 0, width: '100%' }}>
          <Box sx={{ alignItems: 'center', display: 'flex', flexShrink: 0, height: NAME_LINE_HEIGHT }}>
            <SelectionSquare accent={accent} selected={selected} unavailable={unavailable} />
          </Box>
          <Box sx={{ display: 'flex', flex: 1, flexDirection: 'column', gap: 0.75, minWidth: 0 }}>
            <Box sx={{ alignItems: 'center', display: 'flex', gap: 1, minHeight: NAME_LINE_HEIGHT, minWidth: 0 }}>
              <PlanName deleted={Boolean(readOnly) && deleted} name={displayName} unavailable={unavailable} />
              {chip && (
                <Chip
                  color="warning"
                  label={<FormattedMessage {...messages[chip]} />}
                  size="small"
                  sx={{ flexShrink: 0 }}
                  variant="outlined"
                />
              )}
            </Box>
            {expiryTime && !deleted && (
              <Chip
                label={<FormattedMessage {...messages.expires} values={{ date: shortDate(expiryTime) }} />}
                size="small"
                sx={{ alignSelf: 'flex-start' }}
              />
            )}
          </Box>
        </Box>

        <Box sx={{ minHeight: BODY_MIN_HEIGHT, textAlign: 'start', width: '100%' }}>
          {helper ? (
            <Typography color="text.secondary" variant="body2">
              <FormattedMessage {...helper} />
            </Typography>
          ) : (
            description && (
              <Typography
                color="text.secondary"
                sx={{ display: '-webkit-box', overflow: 'hidden', WebkitBoxOrient: 'vertical', WebkitLineClamp: 2 }}
                variant="body2"
              >
                {description}
              </Typography>
            )
          )}
        </Box>
      </Form.CardButton>
    </Tooltip>
  );
}
