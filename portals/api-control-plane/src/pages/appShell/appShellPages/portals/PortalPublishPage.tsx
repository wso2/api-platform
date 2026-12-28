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

import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import { alpha, Box, PageTitle, Stack, Tab, Tabs } from '@wso2/oxygen-ui';
import { defineMessages, FormattedMessage, useIntl } from 'react-intl';
import { Link, useLocation, useNavigate, useParams } from 'react-router-dom';

import {
  useDeprecateApiOnApiPortal,
  usePublishApiToApiPortal,
  useSaveApiPublicationDraft,
  useSaveApiPublicationDraftDefinition,
  useSaveApiPublicationDraftLandingPage,
  useSaveApiPublicationDraftThumbnail,
  useUnpublishApiFromApiPortal,
  type DraftDefinitionBody,
} from '@/api/resources/apiPublications';
import { isApiError, isErrorCode } from '@/api/core/errors';
import { AppPage } from '@/components/AppPage';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { useTrackFeature } from '@/featureUsage';
import { useFillScrollArea } from '@/hooks/useFillScrollArea';
import { useFrozenWhile } from '@/hooks/useFrozenWhile';
import { useObjectUrl } from '@/api/core/objectUrl';
import { useFormatters } from '@/i18n/useFormatters';
import { useNotifications } from '@/components/Notifications';
import { useAllApiDocuments } from '@/api/resources/apiDocuments';
import { useAllSubscriptionPlans } from '@/api/resources/subscriptionPlans';
import { LoadingState } from '@/components/StateViews';
import { useConsoleScope } from '@/scope/ConsoleScopeProvider';
import { useCan } from '@/permissions';
import { parseGraphQLSdl } from '../apis/create/utils/graphqlSchema';
import { attachedPlanIdsOf, isExpired } from '../develop/usagePlans/usagePlans';
import { parseSpecText } from '../apis/create/utils/specText';
import { ApiDetailsTab } from './components/ApiDetailsTab';
import { DocumentsTab } from './components/DocumentsTab';
import { LandingPageTab } from './components/LandingPageTab';
import { PublicationLoadError } from './components/PublicationLoadError';
import {
  PublicationVersionCard,
  type PublicationVersionTone,
} from './components/PublicationVersionCard';
import { PublicationVersionToggle } from './components/PublicationVersionToggle';
import { PublishActionsBar, PublishedActionsBar } from './components/PublishActionsBar';
import { PublishedSpecificationTab } from './components/PublishedSpecificationTab';
import { SpecificationTab } from './components/SpecificationTab';
import { SubscriptionPlansTab } from './components/SubscriptionPlansTab';
import { restPublishTarget, type PublishTarget } from './publishTarget';
import { usePublishPageData } from './usePublishPageData';
import { buildLandingPageStarter } from './utils/landingPageStarter';
import {
  contentOf,
  reformatDefinition,
  sameDefinition,
  type DefinitionFormat,
  type StoredDefinition,
} from './utils/storedDefinition';
import {
  deletedDocumentsOf,
  deletedPlansOf,
  documentNamesOf,
  draftFormValuesToInput,
  editedDocIdsOf,
  editedPlanIdsOf,
  emptyDraftFormValues,
  planNamesOf,
  resolveDraftFormValues,
  sameDraftFormValues,
  validateDraftFormValues,
  validateThumbnailFile,
  type DraftFormField,
  type DraftFormValues,
} from './utils/publicationForm';

/** Below this the window is too short to fit the page without scrolling, so it scrolls instead. */
const MIN_PAGE_HEIGHT = 420;

/** The action bar's row, held open while it is hidden. */
const ACTION_BAR_HEIGHT = 40;

const messages = defineMessages({
  back: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.back',
    defaultMessage: 'Back to API portals',
  },
  title: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.title',
    defaultMessage: 'Publish <name>{apiName}</name>',
    description:
      'Page heading. {apiName} is the API display name, user-supplied; do not translate it. <name> sets it in bold.',
  },
  subtitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.subtitle',
    defaultMessage: 'To <name>{portalName}</name>',
    description:
      'Byline under the heading, naming the portal being published to. {portalName} is the API Portal display name, user-supplied; do not translate it. <name> sets it in bold.',
  },
  loading: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.loading',
    defaultMessage: 'Loading publish details',
  },
  errorMessage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.errorMessage',
    defaultMessage: 'Unable to load the publish details.',
  },
  definitionNotAnObject: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.definitionNotAnObject',
    defaultMessage: 'The definition must be a JSON or YAML object.',
  },
  tabDetails: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.tabDetails',
    defaultMessage: 'API Details',
  },
  tabSpecification: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.tabSpecification',
    defaultMessage: 'Specification',
  },
  tabSubscriptionPlans: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.tabSubscriptionPlans',
    defaultMessage: 'Subscription Plans',
  },
  tabDocumentations: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.tabDocumentations',
    defaultMessage: 'Documentation',
  },
  tabLandingPage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.tabLandingPage',
    defaultMessage: 'Landing Page',
  },
  draftBannerMeta: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.draftBannerMeta',
    defaultMessage: 'Edited {time}',
    description: 'Banner byline. {time} is a relative time such as "5 minutes ago".',
  },
  draftBannerMetaUnsaved: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.draftBannerMetaUnsaved',
    defaultMessage: 'Edited {time} · <unsaved>Unsaved changes</unsaved>',
    description:
      'Banner byline when the fields on screen differ from the saved draft. {time} is a relative time such as "5 minutes ago". <unsaved> sets the warning in colour.',
  },
  unsavedBannerMeta: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.unsavedBannerMeta',
    defaultMessage: '<unsaved>Unsaved changes</unsaved>',
    description:
      'Banner byline when the fields on screen have been edited but no draft has been saved yet. <unsaved> sets the warning in colour.',
  },
  publishedBannerMeta: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.publishedBannerMeta',
    defaultMessage: 'Updated {time}',
    description: 'Banner byline. {time} is a relative time such as "2 days ago".',
  },
  deprecatedBannerMeta: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.deprecatedBannerMeta',
    defaultMessage: 'Deprecated {time}',
    description:
      'Banner byline when the live listing is flagged as deprecated. {time} is a relative time such as "2 days ago".',
  },
  draftMissing: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.draftMissing',
    defaultMessage: 'Unable to save the draft. Your changes are still on this page. Try again.',
  },
  draftSaved: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.draftSaved',
    defaultMessage: 'Draft saved.',
  },
  draftSavedDetailsOnly: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.draftSavedDetailsOnly',
    defaultMessage: 'Details saved. The specification has an error and was not saved.',
  },
  published: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.published',
    defaultMessage: 'Published to {portalName}.',
  },
  unpublishablePlansSelected: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.unpublishablePlansSelected',
    defaultMessage:
      '{count, plural, one {{names} is deprecated, inactive or expired. Clear it in Subscription Plans to publish.} other {{names} are deprecated, inactive or expired. Clear them in Subscription Plans to publish.}}',
    description: 'Publish refused. {names} is a comma-separated list of plan names.',
  },
  unpublished: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.unpublished',
    defaultMessage: 'Unpublished from {portalName}.',
  },
  unpublishConfirmTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.unpublishConfirmTitle',
    defaultMessage: 'Unpublish this API?',
  },
  unpublishConfirmMessage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.unpublishConfirmMessage',
    defaultMessage:
      'This removes the API "{name}" from {portalName}. You can publish it again later.',
  },
  confirmAction: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.confirmAction',
    defaultMessage: 'Confirm',
    description: 'Button on the unpublish and deprecate confirmation dialogs. Verb.',
  },
  confirmInputLabel: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.confirmInputLabel',
    defaultMessage: 'Type "{name}" to confirm',
    description:
      'Label for the type-to-confirm field. {name} is the API name; do not translate it.',
  },
  deprecated: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.deprecated',
    defaultMessage: 'Deprecated on {portalName}.',
  },
  deprecateConfirmTitle: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.deprecateConfirmTitle',
    defaultMessage: 'Deprecate this API?',
  },
  deprecateConfirmMessage: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.deprecateConfirmMessage',
    defaultMessage:
      'The API "{name}" will be marked as deprecated on {portalName}. It will remain listed.',
  },
  apiThumbnailFailed: {
    id: 'apiControlPlane.pages.appShell.appShellPages.portals.PortalPublishPage.apiThumbnailFailed',
    defaultMessage: 'The API\u2019s thumbnail could not be loaded.',
    description:
      'Shown when the publisher asks for the API\u2019s own thumbnail and reading it failed, so nothing changed.',
  },
});

/** Tinted highlight on the text; an inline span's padding does not affect line layout, so it can't grow the banner. */
const unsaved = (text: ReactNode) => (
  <Box
    component="span"
    sx={(theme) => ({
      bgcolor: alpha(theme.palette.warning.main, 0.16),
      borderRadius: 1,
      color: 'warning.dark',
      fontWeight: 600,
      mx: 0.5,
      px: 1,
      py: 0.25,
    })}
  >
    {text}
  </Box>
);

const bold = (name: ReactNode) => (
  <Box component="span" sx={{ fontWeight: 700 }}>
    {name}
  </Box>
);

/**
 * Whether a failed publish is about the definition: only when the server names it. Every other
 * validation failure (thumbnail, documents, size) names no field, and must not move the user.
 */
const definitionAtFault = (error: unknown): boolean =>
  isApiError(error) && error.fieldErrors.some((fieldError) => fieldError.field === 'definition');

/**
 * A failed API call is already reported by the global mutation snackbar, so the
 * action handlers only need to stop it from surfacing again as an unhandled
 * rejection. Anything that is not an `ApiError` is a real bug and still throws.
 */
const rethrowUnreported = (error: unknown): void => {
  if (!isApiError(error)) throw error;
};

/** Takes out of one selection the ids the draft cannot offer: ones the server no longer knows, or plans that are not active. */
const withoutUnusableIds =
  (field: 'docIds' | 'subscriptionPlanIds', isUsable: (id: string) => boolean) =>
  (current: DraftFormValues): DraftFormValues => ({
    ...current,
    [field]: current[field].filter(isUsable),
  });

/** The fields that show a validation message. */
const FORM_FIELDS: DraftFormField[] = ['displayName', 'version', 'productionUrl', 'sandboxUrl'];

type PublishTab =
  'details' | 'specification' | 'subscriptionPlans' | 'documentations' | 'landingPage';

/** Which action is currently in flight, so the right button (and only that one) shows busy. */
type PendingAction = 'idle' | 'saving' | 'publishing' | 'unpublishing' | 'deprecating';

/** A part of the publication draft, saved by its own request. */
type DraftPart = 'metadata' | 'definition' | 'thumbnail' | 'landing-page';

/** Told about each part of the draft just before it is sent. */
type ReportDraftPart = (part: DraftPart) => void;

/**
 * The publish/unpublish/deprecate flow for one API on one API Portal. Publish takes no body and
 * publishes what the draft already holds, so every save must succeed first.
 * No `ScopeGate`: only reachable from the Portals listing's card, which is already API-scoped.
 */
export function PortalPublishPage() {
  return (
    // Less room under the buttons than the standard page, so the tab area gets the height.
    <AppPage sx={{ pb: 2 }}>
      <RestPortalPublish />
    </AppPage>
  );
}

/** A REST API in console scope, published through the shared page body. */
function RestPortalPublish() {
  const { params } = useConsoleScope();
  const orgHandle = params.orgHandle ?? '';
  const projectHandler = params.projectHandler ?? '';
  const apiHandler = params.apiHandler ?? '';
  const target = useMemo(
    () => restPublishTarget(orgHandle, projectHandler, apiHandler),
    [apiHandler, orgHandle, projectHandler],
  );
  return <PortalPublishPageContent target={target} />;
}

/**
 * The page body for one API on one portal, shared by every API kind: each
 * supplies a `PublishTarget` naming the API, its type and where it links.
 */
export function PortalPublishPageContent({ target }: { target: PublishTarget }) {
  const { apiPortalId = '' } = useParams();
  const location = useLocation();
  const navigate = useNavigate();
  const intl = useIntl();
  const { relativeTime } = useFormatters();
  // The page fills the visible area and only its middle scrolls, so switching tabs
  // or opening the editor never moves the header or the action buttons.
  const fill = useFillScrollArea<HTMLDivElement>(MIN_PAGE_HEIGHT);
  const { notify } = useNotifications();
  const trackFeature = useTrackFeature();
  const { apiHandle: apiHandler, apiType } = target;
  const isGraphQL = target.definitionKind === 'graphql';
  const defaultFormat: DefinitionFormat = isGraphQL ? 'graphql' : 'json';
  // Publish, unpublish and deprecate share one scope per API kind; saving the
  // draft has its own. Without them the page is a read-only view of the
  // publication, with no action bar.
  // Both kinds are asked unconditionally (hooks), then the target's is used.
  const canManageRest = useCan('publishRestApiToApiPortal');
  const canManageGraphQL = useCan('publishGraphQLApiToApiPortal');
  const canManagePublication = isGraphQL ? canManageGraphQL : canManageRest;
  const canSaveDraftPermission = useCan('saveApiPublicationDraft');

  // Passed by the portal card that linked here; falls back to the handle on a
  // direct link or refresh, where there is no navigation state.
  const portalName = (location.state as { portalName?: string } | null)?.portalName ?? apiPortalId;

  const [tab, setTab] = useState<PublishTab>('details');
  // Which version the user picked; until they pick, the live version if there is one, else the draft.
  const [chosenView, setChosenView] = useState<PublicationVersionTone>();
  const data = usePublishPageData(
    apiPortalId,
    target,
    chosenView !== 'draft' && tab === 'specification',
  );

  const plansQuery = useAllSubscriptionPlans();

  const saveDraftMutation = useSaveApiPublicationDraft();
  const saveDefinitionMutation = useSaveApiPublicationDraftDefinition({ handlesErrors: true });
  const saveThumbnailMutation = useSaveApiPublicationDraftThumbnail({ handlesErrors: true });
  const saveLandingPageMutation = useSaveApiPublicationDraftLandingPage({ handlesErrors: true });
  const publishMutation = usePublishApiToApiPortal();
  const unpublishMutation = useUnpublishApiFromApiPortal();
  const deprecateMutation = useDeprecateApiOnApiPortal();

  const [values, setValues] = useState<DraftFormValues>(emptyDraftFormValues);
  const [touched, setTouched] = useState<Partial<Record<DraftFormField, boolean>>>({});
  const [definitionText, setDefinitionText] = useState('');
  const [definitionFormat, setDefinitionFormat] = useState<DefinitionFormat>(defaultFormat);
  const [definitionParseError, setDefinitionParseError] = useState<string>();
  // The definition the page opened with, last loaded from the API or last saved, so the API's is compared with that, not each edit.
  const [specBaseline, setSpecBaseline] = useState<StoredDefinition>();
  // The thumbnail shown, and the draft's own; saving sends it only when they differ.
  const [thumbnail, setThumbnail] = useState<Blob>();
  const [storedThumbnail, setStoredThumbnail] = useState<Blob>();
  // The landing page's Markdown, and the draft's own; `undefined` until one exists.
  const [landingPage, setLandingPage] = useState<string>();
  const [storedLandingPage, setStoredLandingPage] = useState<string>();
  // The generated starter, to tell it apart from a page edited since.
  const [generatedLandingPage, setGeneratedLandingPage] = useState<string>();
  // Set once when the page opens, so a later refetch can't turn a loaded page into an error.
  const [landingPageFailed, setLandingPageFailed] = useState(false);
  // What the server holds for the fields shown, so edits made since can be told apart.
  const [saved, setSaved] = useState<{
    definition: StoredDefinition;
    landingPage?: string;
    thumbnail?: Blob;
    values: DraftFormValues;
  }>({
    definition: { format: defaultFormat, text: '' },
    values: emptyDraftFormValues,
  });
  const [pendingAction, setPendingAction] = useState<PendingAction>('idle');
  const busy = pendingAction !== 'idle';
  // An action saves in steps, each refetching these; they are shown once, when it ends.
  const draft = useFrozenWhile(data.draft, busy);
  const publication = useFrozenWhile(data.publication, busy);
  const [confirmingUnpublish, setConfirmingUnpublish] = useState(false);
  const [confirmingDeprecate, setConfirmingDeprecate] = useState(false);
  const [initialized, setInitialized] = useState(false);

  // Seeds the editor once, when every tier has settled (success or the expected
  // 404), so a later refetch can't overwrite edits in progress.
  useEffect(() => {
    if (initialized || !data.seed) return;
    setValues(data.seed.values);
    setDefinitionText(data.seed.definition?.text ?? '');
    setThumbnail(data.seed.thumbnail?.blob);
    setStoredThumbnail(data.seed.thumbnail?.inDraft ? data.seed.thumbnail.blob : undefined);
    setLandingPage(data.seed.landingPage?.text);
    setStoredLandingPage(data.seed.landingPage?.inDraft ? data.seed.landingPage.text : undefined);
    setLandingPageFailed(data.seed.landingPageFailed);
    setSaved({
      definition: {
        format: data.seed.definition?.format ?? defaultFormat,
        text: data.seed.definition?.text ?? '',
      },
      landingPage: data.seed.landingPage?.text,
      thumbnail: data.seed.thumbnail?.blob,
      values: data.seed.values,
    });
    setDefinitionFormat(data.seed.definition?.format ?? defaultFormat);
    // An empty editor is the baseline too, so a stored specification that can't be read still offers the API's.
    setSpecBaseline(data.seed.definition ?? { format: defaultFormat, text: '' });
    setInitialized(true);
  }, [initialized, data.seed, defaultFormat]);

  // Not an edit to save: the draft never shows a dropped id, and the next save or publish leaves it out.
  const dropFromSelection = useCallback(
    (field: 'docIds' | 'subscriptionPlanIds', isUsable: (id: string) => boolean) => {
      const without = withoutUnusableIds(field, isUsable);
      setValues(without);
      setSaved((current) => ({ ...current, values: without(current.values) }));
    },
    [],
  );

  // The selection holds only plans the server takes, so the others are dropped quietly rather than submitted:
  // - a plan attached to the API (when it has Usage Plans): a draft offers only what the API has;
  // - an active, non-deprecated plan, or an inactive or deprecated one the live listing offers or, once the
  //   API is published there, the draft already selects: it stays ticked until it is cleared (the server
  //   keeps those and refuses the rest).
  // A first publish therefore starts with the API's available plans ticked.
  // Not while the plans are being read again (an older cached list may predate a plan activated since),
  // nor when the list was cut short.
  const plansCutShort =
    plansQuery.isSuccess && plansQuery.data.list.length < plansQuery.data.pagination.total;
  const plansListed = plansQuery.isSuccess && !plansQuery.isFetching && !plansCutShort;
  const availablePlanIds = useMemo(
    () =>
      plansListed
        ? new Set(
            plansQuery.data.list
              .filter((plan) => plan.status === 'ACTIVE' && !plan.deprecated && !isExpired(plan))
              .map((plan) => plan.id),
          )
        : undefined,
    [plansListed, plansQuery.data],
  );
  const knownPlanIds = useMemo(
    () => new Set(plansListed ? plansQuery.data.list.map((plan) => plan.id) : []),
    [plansListed, plansQuery.data],
  );
  const attachedIds = useMemo(
    () => (target.usagePlansPath && data.api ? new Set(attachedPlanIdsOf(data.api)) : undefined),
    [data.api, target.usagePlansPath],
  );
  const livePlanIds = useMemo(
    () => new Set((publication?.subscriptionPlans ?? []).flatMap((plan) => (plan.id ? [plan.id] : []))),
    [publication],
  );
  // Once the API is published on the portal, the draft keeps what it selects; a first draft keeps nothing.
  const draftPlanIds = useMemo(
    () =>
      new Set(
        publication
          ? (draft?.subscriptionPlans ?? []).flatMap((plan) => (plan.id ? [plan.id] : []))
          : [],
      ),
    [draft, publication],
  );
  const isOfferablePlan = useCallback(
    (id: string) =>
      (!attachedIds || attachedIds.has(id)) &&
      (availablePlanIds === undefined ||
        availablePlanIds.has(id) ||
        livePlanIds.has(id) ||
        (draftPlanIds.has(id) && knownPlanIds.has(id))),
    [attachedIds, availablePlanIds, draftPlanIds, knownPlanIds, livePlanIds],
  );
  // A deprecated plan, or an inactive one the live listing doesn't offer, may stay ticked in the draft, but
  // the listing can't be published with it (the server refuses it too).
  const unpublishableSelectedNames = (plansQuery.data?.list ?? [])
    .filter(
      (plan) =>
        plan.id &&
        values.subscriptionPlanIds.includes(plan.id) &&
        (plan.deprecated ||
          ((plan.status !== 'ACTIVE' || isExpired(plan)) && !livePlanIds.has(plan.id))),
    )
    .map((plan) => plan.displayName);
  const unusablePlanSelected =
    availablePlanIds !== undefined && values.subscriptionPlanIds.some((id) => !isOfferablePlan(id));
  useEffect(() => {
    if (!initialized || !availablePlanIds || !unusablePlanSelected) return;
    dropFromSelection('subscriptionPlanIds', isOfferablePlan);
  }, [availablePlanIds, dropFromSelection, initialized, isOfferablePlan, unusablePlanSelected]);

  // A document deleted elsewhere is not listed but would still be submitted, so drop it quietly.
  // Read only while a selection is held; the Documentation tab shares this query.
  const documentsQuery = useAllApiDocuments(
    apiType,
    values.docIds.length > 0 ? apiHandler : undefined,
  );
  // A list cut short can't be trusted to hold every document, nor tell a deleted one from one it never loaded.
  const documentsCutShort =
    documentsQuery.isSuccess &&
    documentsQuery.data.list.length < documentsQuery.data.pagination.total;
  // Not while it is being read again: an older cached list may predate a document added since.
  const knownDocIds = useMemo(
    () =>
      documentsQuery.isSuccess && !documentsQuery.isFetching && !documentsCutShort
        ? new Set(documentsQuery.data.list.map((doc) => doc.id))
        : undefined,
    [documentsCutShort, documentsQuery.data, documentsQuery.isFetching, documentsQuery.isSuccess],
  );
  const unknownDocumentSelected =
    knownDocIds !== undefined && values.docIds.some((id) => !knownDocIds.has(id));
  useEffect(() => {
    if (!initialized || !knownDocIds || !unknownDocumentSelected) return;
    dropFromSelection('docIds', (id) => knownDocIds.has(id));
  }, [dropFromSelection, initialized, knownDocIds, unknownDocumentSelected]);

  const thumbnailUrl = useObjectUrl(thumbnail);
  const publishedThumbnailUrl = useObjectUrl(data.publishedThumbnail);

  const hasSaved = Boolean(draft || publication);
  const apiDefinitionDiffers = useMemo(
    () =>
      hasSaved &&
      data.apiDefinition !== undefined &&
      specBaseline !== undefined &&
      !sameDefinition(data.apiDefinition, specBaseline),
    [data.apiDefinition, hasSaved, specBaseline],
  );

  // By content: a JSON/YAML switch re-prints the text without changing what would be saved.
  // Each side is parsed only when it changes, not on every render.
  const savedDefinitionContent = useMemo(() => contentOf(saved.definition), [saved.definition]);
  const definitionContentNow = useMemo(
    () => contentOf({ format: definitionFormat, text: definitionText }),
    [definitionFormat, definitionText],
  );

  if (data.isLoading) {
    return <LoadingState label={intl.formatMessage(messages.loading)} />;
  }
  if (data.error || !data.api) {
    return (
      <PublicationLoadError
        error={data.error}
        fallbackMessage={intl.formatMessage(messages.errorMessage)}
      />
    );
  }

  const { api } = data;
  const isPublished = Boolean(publication);
  const canDeprecate = publication?.status === 'PUBLISHED';
  // Published is off the switch while there is nothing live, so an unpublish that lands
  // while the published version is on screen falls back to the draft.
  const pick = chosenView === 'published' && !isPublished ? undefined : chosenView;
  const view: PublicationVersionTone = pick ?? (isPublished ? 'published' : 'draft');
  const showingPublished = view === 'published';
  const hasUnsavedChanges =
    definitionContentNow !== savedDefinitionContent ||
    thumbnail !== saved.thumbnail ||
    landingPage !== saved.landingPage ||
    !sameDraftFormValues(values, saved.values);
  const errors = validateDraftFormValues(values);
  const errorFor = (field: DraftFormField) => (touched[field] ? errors[field] : undefined);
  const formInvalid = Object.keys(errors).length > 0;

  const markTouched = (field: DraftFormField) =>
    setTouched((current) => ({ ...current, [field]: true }));

  const touchAllFields = () =>
    setTouched(Object.fromEntries(FORM_FIELDS.map((field) => [field, true])));

  /** An edited field's message waits for its next blur, so it never flashes while the user is still typing. */
  const handleChange = (next: DraftFormValues) => {
    const edited = FORM_FIELDS.filter((field) => next[field] !== values[field]);
    setTouched((current) => ({
      ...current,
      ...Object.fromEntries(edited.map((field) => [field, false])),
    }));
    setValues(next);
  };

  /** The definition as the server expects it. Only unparseable JSON/YAML (or SDL) blocks the save; completeness is checked at publish. */
  const parseDefinition = (): DraftDefinitionBody | undefined => {
    if (definitionFormat === 'graphql') {
      const sdlResult = definitionText.trim() === '' ? undefined : parseGraphQLSdl(definitionText);
      if (sdlResult && 'error' in sdlResult) {
        setDefinitionParseError(sdlResult.error);
        setChosenView('draft');
        setTab('specification');
        return undefined;
      }
      setDefinitionParseError(undefined);
      return { sdl: definitionText };
    }
    if (definitionText.trim() === '') return {};
    const result = parseSpecText(definitionText, definitionFormat);
    if (result.status !== 'parsed') {
      setDefinitionParseError(
        result.status === 'malformed'
          ? result.reason
          : intl.formatMessage(messages.definitionNotAnObject),
      );
      setChosenView('draft');
      setTab('specification');
      return undefined;
    }
    setDefinitionParseError(undefined);
    return result.spec;
  };

  /** A draft that is gone (published from another tab) gets a clearer message than the server's 404 text; the mutations opt out of the global snackbar, so other failures are reported here. */
  const reportingMissingDraft = async <T,>(call: Promise<T>): Promise<T> => {
    try {
      return await call;
    } catch (error) {
      if (isApiError(error)) {
        const missing = error.code === 'DRAFT_NOT_FOUND';
        notify(missing ? intl.formatMessage(messages.draftMissing) : error.message, 'error');
      }
      throw error;
    }
  };

  /** Whether the API Details fields can be saved. If not, shows every message and takes the user to them. */
  const detailsValid = (): boolean => {
    if (!formInvalid) return true;
    touchAllFields();
    setChosenView('draft');
    setTab('details');
    return false;
  };

  /** Saves the API Details fields alone; `detailsValid()` is checked first. */
  const saveDetails = async (report?: ReportDraftPart) => {
    report?.('metadata');
    await saveDraftMutation.mutateAsync({
      apiPortalId,
      apiType,
      apiId: apiHandler,
      body: draftFormValuesToInput(values),
    });
    setSaved((current) => ({ ...current, values }));
  };

  /** Saves the Specification definition alone. False, untouched, when the buffer doesn't parse. */
  const saveDefinition = async (report?: ReportDraftPart): Promise<boolean> => {
    const definitionDocument = parseDefinition();
    if (!definitionDocument) return false;
    report?.('definition');
    await reportingMissingDraft(
      saveDefinitionMutation.mutateAsync({
        apiPortalId,
        apiType,
        apiId: apiHandler,
        body: definitionDocument,
      }),
    );
    setSaved((current) => ({
      ...current,
      definition: { format: definitionFormat, text: definitionText },
    }));
    setSpecBaseline({ format: definitionFormat, text: definitionText });
    return true;
  };

  /** Saves the thumbnail unless the draft already stores it. A refused image reverts to the last saved one so it can't fail every later save; any other failure keeps it for retry. */
  const saveThumbnail = async (report?: ReportDraftPart) => {
    if (!thumbnail || thumbnail === storedThumbnail) return;
    report?.('thumbnail');
    try {
      await reportingMissingDraft(
        saveThumbnailMutation.mutateAsync({
          apiPortalId,
          apiType,
          apiId: apiHandler,
          file: thumbnail,
        }),
      );
    } catch (error) {
      if (isApiError(error) && (error.isValidation || error.status === 413))
        setThumbnail(saved.thumbnail);
      throw error;
    }
    setStoredThumbnail(thumbnail);
    setSaved((current) => ({ ...current, thumbnail }));
  };

  /** Saves the landing page unless the draft already stores it. */
  const saveLandingPage = async (report?: ReportDraftPart) => {
    if (landingPage === undefined || landingPage === storedLandingPage) return;
    report?.('landing-page');
    await reportingMissingDraft(
      saveLandingPageMutation.mutateAsync({
        apiPortalId,
        apiType,
        apiId: apiHandler,
        markdown: landingPage,
      }),
    );
    setStoredLandingPage(landingPage);
    setSaved((current) => ({ ...current, landingPage }));
  };

  /**
   * Saves the thumbnail and the landing page, each on its own: one failing must not leave the other unsaved.
   * The first failure is rethrown once both have been tried, so the caller still stops.
   */
  const saveAssets = async (report?: ReportDraftPart) => {
    const results = await Promise.allSettled([saveThumbnail(report), saveLandingPage(report)]);
    const failed = results.find(
      (result): result is PromiseRejectedResult => result.status === 'rejected',
    );
    if (failed) throw failed.reason;
  };

  /** Starts the landing page from the details and the definition as they stand now. */
  const createLandingPage = () => {
    const starter = buildLandingPageStarter(
      values,
      definitionText.trim() ? { format: definitionFormat, text: definitionText } : undefined,
    );
    setLandingPage(starter);
    setGeneratedLandingPage(starter);
  };

  /** Replaces the specification on the page with the API's own, as an unsaved change, in the format shown. */
  const loadApiDefinition = () => {
    if (!data.apiDefinition) return;
    setDefinitionText(reformatDefinition(data.apiDefinition, definitionFormat));
    setDefinitionParseError(undefined);
    setSpecBaseline(data.apiDefinition);
  };

  /** Replaces the thumbnail with the API's own, as an unsaved change; says why when it could not be read. */
  const reloadApiThumbnail = () => {
    const { blob, error } = data.apiThumbnail;
    if (error) notify(intl.formatMessage(messages.apiThumbnailFailed), 'error');
    else if (blob) pickThumbnail(blob);
  };
  // Offered once something is saved, unless the API turned out to have no thumbnail.
  const offerThumbnailReload =
    hasSaved &&
    (data.apiThumbnail.isPending ||
      Boolean(data.apiThumbnail.blob) ||
      Boolean(data.apiThumbnail.error));

  /** Takes an image as the thumbnail, unless the server would refuse it. */
  const pickThumbnail = (file: Blob) => {
    const problem = validateThumbnailFile(file);
    if (problem) {
      notify(intl.formatMessage(problem), 'error');
      return;
    }
    setThumbnail(file);
  };

  /** Runs one action with its button shown busy; API failures are already reported globally. */
  const runAction = async (action: PendingAction, perform: () => Promise<void>) => {
    setPendingAction(action);
    try {
      await perform();
    } catch (error) {
      rethrowUnreported(error);
    } finally {
      setPendingAction('idle');
    }
  };

  // One Save Draft click is one action, reported once with the parts it sent
  // (the details are always sent). Reported when the save ends, even on a
  // failure, since which parts go out is only known as each one is decided.
  // Publish's own saves on the way to publishing report nothing.
  const handleSaveDraft = () =>
    runAction('saving', async () => {
      if (!detailsValid()) return;
      const sent = new Set<DraftPart>();
      const recordPart: ReportDraftPart = (part) => sent.add(part);
      const flag = (part: DraftPart) => (sent.has(part) ? 'yes' : 'no');
      try {
        await saveDetails(recordPart);
        const definitionSaved = await saveDefinition(recordPart);
        await saveAssets(recordPart);
        notify(
          intl.formatMessage(
            definitionSaved ? messages.draftSaved : messages.draftSavedDetailsOnly,
          ),
          definitionSaved ? 'success' : 'warning',
        );
      } finally {
        trackFeature('apip.lifecycle.publication-draft-save-click', {
          api_type: apiType,
          definition_saved: flag('definition'),
          landing_page_changed: flag('landing-page'),
          thumbnail_changed: flag('thumbnail'),
        });
      }
    });

  // Each terminal action leaves this one portal's page behind for the listing,
  // where the card now reflects the new status — there's nothing left to do
  // on this page once the action the user came here for has gone through.
  const backToPortalsList = () => navigate(target.portalsPath);

  const handlePublish = () =>
    runAction('publishing', async () => {
      if (!detailsValid()) return;
      trackFeature('apip.lifecycle.api-publish-click', { api_type: apiType });
      await saveDetails();
      // Publish requires a saved, parseable definition — never proceed on a
      // partial save, which would publish whatever definition was already
      // there rather than what the user is looking at.
      if (!(await saveDefinition())) return;
      await saveAssets();
      // Saved, but not published: the selection holds a plan a listing can't offer.
      if (unpublishableSelectedNames.length > 0) {
        setChosenView('draft');
        setTab('subscriptionPlans');
        notify(
          intl.formatMessage(messages.unpublishablePlansSelected, {
            count: unpublishableSelectedNames.length,
            names: intl.formatList(unpublishableSelectedNames),
          }),
          'error',
        );
        return;
      }
      try {
        await publishMutation.mutateAsync({ apiPortalId, apiType, apiId: apiHandler });
      } catch (error) {
        // The message is already reported by the global snackbar; this only sends the user to
        // the definition when it is the one at fault.
        if (isErrorCode(error, 'PUBLICATION_VALIDATION_FAILED') && definitionAtFault(error)) {
          setChosenView('draft');
          setTab('specification');
        }
        throw error;
      }
      notify(intl.formatMessage(messages.published, { portalName }), 'success');
      backToPortalsList();
    });

  const confirmUnpublish = () => {
    setConfirmingUnpublish(false);
    trackFeature('apip.lifecycle.api-unpublish-click', { api_type: apiType });
    return runAction('unpublishing', async () => {
      await unpublishMutation.mutateAsync({ apiPortalId, apiType, apiId: apiHandler });
      notify(intl.formatMessage(messages.unpublished, { portalName }), 'success');
      backToPortalsList();
    });
  };

  const confirmDeprecate = () => {
    setConfirmingDeprecate(false);
    trackFeature('apip.lifecycle.api-deprecate-click', { api_type: apiType });
    return runAction('deprecating', async () => {
      await deprecateMutation.mutateAsync({ apiPortalId, apiType, apiId: apiHandler });
      notify(intl.formatMessage(messages.deprecated, { portalName }), 'success');
      backToPortalsList();
    });
  };

  const publishedValues = resolveDraftFormValues(undefined, publication, undefined);
  // Only when it last changed: the switch already says which version this is, and the form shows its number.
  const draftBannerMeta = (() => {
    if (!hasUnsavedChanges)
      return (
        draft &&
        intl.formatMessage(messages.draftBannerMeta, { time: relativeTime(draft.updatedAt) })
      );
    return draft
      ? intl.formatMessage(messages.draftBannerMetaUnsaved, {
          time: relativeTime(draft.updatedAt),
          unsaved,
        })
      : intl.formatMessage(messages.unsavedBannerMeta, { unsaved });
  })();
  const savedPlanIds = resolveDraftFormValues(draft, publication, undefined).subscriptionPlanIds;
  const publishedDeletedPlans = deletedPlansOf(publication);
  const publishedEditedPlanIds = editedPlanIdsOf(publication);
  const publishedDeletedDocuments = deletedDocumentsOf(publication);
  const publishedEditedDocIds = editedDocIdsOf(publication);
  const banner = showingPublished
    ? {
        meta: intl.formatMessage(
          canDeprecate ? messages.publishedBannerMeta : messages.deprecatedBannerMeta,
          {
            time: relativeTime(publication?.updatedAt),
          },
        ),
      }
    : draftBannerMeta
      ? { meta: draftBannerMeta }
      : undefined;

  /** The live listing's tab, read-only and from what is already loaded. */
  const renderPublishedContent = () => {
    switch (tab) {
      case 'details':
        return (
          <ApiDetailsTab readOnly thumbnailUrl={publishedThumbnailUrl} values={publishedValues} />
        );
      case 'subscriptionPlans':
        return (
          <SubscriptionPlansTab
            deletedPlans={publishedDeletedPlans}
            editedPlanIds={publishedEditedPlanIds}
            readOnly
            storedNames={planNamesOf(publication)}
            values={publishedValues}
          />
        );
      case 'documentations':
        return (
          <DocumentsTab
            apiHandle={apiHandler}
            apiType={apiType}
            deletedDocuments={publishedDeletedDocuments}
            editedDocIds={publishedEditedDocIds}
            readOnly
            storedNames={documentNamesOf(publication)}
            values={publishedValues}
          />
        );
      case 'landingPage':
        return (
          <LandingPageTab
            failed={data.publishedLandingPage.failed}
            isLoading={data.publishedLandingPage.isLoading}
            readOnly
            text={data.publishedLandingPage.text}
          />
        );
      case 'specification':
        return (
          <PublishedSpecificationTab
            definition={data.publishedDefinition.definition}
            failed={data.publishedDefinition.failed}
            isLoading={data.publishedDefinition.isLoading}
          />
        );
    }
  };

  /** The draft's tab, editable. */
  const renderDraftContent = () => {
    switch (tab) {
      case 'details':
        return (
          <ApiDetailsTab
            disabled={busy}
            errors={{
              displayName: errorFor('displayName'),
              version: errorFor('version'),
              productionUrl: errorFor('productionUrl'),
              sandboxUrl: errorFor('sandboxUrl'),
            }}
            onBlurField={markTouched}
            onChange={handleChange}
            onThumbnailPick={pickThumbnail}
            onThumbnailReload={offerThumbnailReload ? reloadApiThumbnail : undefined}
            productionUrlOptions={data.productionUrlOptions}
            thumbnailReloadDisabled={data.apiThumbnail.isPending}
            thumbnailUrl={thumbnailUrl}
            values={values}
          />
        );
      case 'subscriptionPlans':
        return (
          <SubscriptionPlansTab
            // An API offers the plans attached in its Develop › Usage Plans.
            attachedPlanIds={target.usagePlansPath ? attachedPlanIdsOf(api) : undefined}
            disabled={busy}
            onChange={handleChange}
            publishedPlanIds={publishedValues.subscriptionPlanIds}
            savedPlanIds={savedPlanIds}
            usagePlansPath={target.usagePlansPath}
            values={values}
          />
        );
      case 'documentations':
        return (
          <DocumentsTab
            apiHandle={apiHandler}
            apiType={apiType}
            disabled={busy}
            onChange={handleChange}
            values={values}
          />
        );
      case 'landingPage':
        return (
          <LandingPageTab
            disabled={busy}
            failed={landingPageFailed}
            generated={generatedLandingPage !== undefined && landingPage === generatedLandingPage}
            onChange={setLandingPage}
            onCreate={createLandingPage}
            text={landingPage}
          />
        );
      case 'specification':
        return (
          <SpecificationTab
            disabled={busy}
            format={definitionFormat}
            onFormatChange={setDefinitionFormat}
            onChange={(text) => {
              setDefinitionText(text);
              if (definitionParseError) setDefinitionParseError(undefined);
            }}
            onLoadApiDefinition={apiDefinitionDiffers ? loadApiDefinition : undefined}
            parseError={definitionParseError}
            text={definitionText}
          />
        );
    }
  };

  return (
    <>
      <Box
        ref={fill.ref}
        sx={{ display: 'flex', flexDirection: 'column', height: fill.height, minHeight: 0 }}
      >
        <PageTitle sx={{ mb: 3 }}>
          <PageTitle.BackButton component={<Link to={target.portalsPath} />}>
            <FormattedMessage {...messages.back} />
          </PageTitle.BackButton>
          <PageTitle.Header>
            <FormattedMessage
              {...messages.title}
              values={{ apiName: api.displayName, name: bold }}
            />
          </PageTitle.Header>
          <PageTitle.SubHeader>
            <FormattedMessage {...messages.subtitle} values={{ name: bold, portalName }} />
          </PageTitle.SubHeader>
        </PageTitle>

        <Stack spacing={3} sx={{ flex: 1, minHeight: 0 }}>
          <Stack
            alignItems="flex-end"
            direction="row"
            justifyContent="space-between"
            sx={{ borderBottom: 1, borderColor: 'divider', flexShrink: 0 }}
          >
            {/* Takes the row's spare width and scrolls within it, so the version toggle is never pushed off. */}
            <Tabs
              allowScrollButtonsMobile
              onChange={(_event, next: PublishTab) => setTab(next)}
              scrollButtons="auto"
              sx={{ flex: 1, minWidth: 0 }}
              value={tab}
              variant="scrollable"
            >
              <Tab label={intl.formatMessage(messages.tabDetails)} value="details" />
              <Tab label={intl.formatMessage(messages.tabSpecification)} value="specification" />
              <Tab
                label={intl.formatMessage(messages.tabSubscriptionPlans)}
                value="subscriptionPlans"
              />
              <Tab label={intl.formatMessage(messages.tabDocumentations)} value="documentations" />
              <Tab label={intl.formatMessage(messages.tabLandingPage)} value="landingPage" />
            </Tabs>
            <PublicationVersionToggle
              disabled={busy}
              onChange={setChosenView}
              publishedAvailable={isPublished}
              value={view}
            />
          </Stack>

          <PublicationVersionCard banner={banner} tone={view}>
            {showingPublished ? renderPublishedContent() : renderDraftContent()}
          </PublicationVersionCard>

          {/* Reserves the bar's row while the published version is on screen, so the card doesn't resize. */}
          <Box sx={{ minHeight: ACTION_BAR_HEIGHT }}>
            {canManagePublication && showingPublished && isPublished && (
              <PublishedActionsBar
                canDeprecate={canDeprecate}
                deprecating={pendingAction === 'deprecating'}
                onDeprecate={() => setConfirmingDeprecate(true)}
                onUnpublish={() => setConfirmingUnpublish(true)}
                unpublishing={pendingAction === 'unpublishing'}
              />
            )}
            {canManagePublication && !showingPublished && (
              <PublishActionsBar
                canDeprecate={canDeprecate}
                canSaveDraft={hasUnsavedChanges && canSaveDraftPermission}
                deprecating={pendingAction === 'deprecating'}
                isPublished={isPublished}
                onDeprecate={() => setConfirmingDeprecate(true)}
                onPublish={handlePublish}
                onSaveDraft={handleSaveDraft}
                onUnpublish={() => setConfirmingUnpublish(true)}
                publishing={pendingAction === 'publishing'}
                savingDraft={pendingAction === 'saving'}
                unpublishing={pendingAction === 'unpublishing'}
              />
            )}
          </Box>
        </Stack>
      </Box>

      <ConfirmDialog
        confirmInputLabel={intl.formatMessage(messages.confirmInputLabel, {
          name: api.displayName,
        })}
        confirmLabel={intl.formatMessage(messages.confirmAction)}
        confirmPhrase={api.displayName}
        destructive
        loading={pendingAction === 'unpublishing'}
        message={intl.formatMessage(messages.unpublishConfirmMessage, {
          name: api.displayName,
          portalName,
        })}
        onCancel={() => setConfirmingUnpublish(false)}
        onConfirm={confirmUnpublish}
        open={confirmingUnpublish}
        title={intl.formatMessage(messages.unpublishConfirmTitle)}
      />

      <ConfirmDialog
        confirmColor="warning"
        confirmInputLabel={intl.formatMessage(messages.confirmInputLabel, {
          name: api.displayName,
        })}
        confirmLabel={intl.formatMessage(messages.confirmAction)}
        confirmPhrase={api.displayName}
        loading={pendingAction === 'deprecating'}
        message={intl.formatMessage(messages.deprecateConfirmMessage, {
          name: api.displayName,
          portalName,
        })}
        onCancel={() => setConfirmingDeprecate(false)}
        onConfirm={confirmDeprecate}
        open={confirmingDeprecate}
        title={intl.formatMessage(messages.deprecateConfirmTitle)}
      />
    </>
  );
}
