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

/**
 * Public surface of the API Publications feature (the `/api-publications`
 * rollup, plus one API's draft/publication on one portal and the publish/
 * unpublish/deprecate actions). Import from `api/resources/apiPublications` only;
 * deeper imports skip scope binding and gating.
 * @see ./apiPublications.hooks.ts for the hook contract.
 */

// ─── Types ──────────────────────────────────────────────────────────────────

export type {
  DefinitionText,
  DraftDefinitionBody,
  DraftDefinitionDocument,
  ListApiPublicationsQuery,
  ListApiPublicationsResponse,
  Publication,
  PublicationDraftDetails,
  PublicationDraftDetailsInput,
  PublicationStatus,
  PublicationSummaryItem,
  PublishableApiType,
} from './apiPublications.endpoints';

export type { ApiPublicationListFilters, PortalPlanSelections } from './apiPublications.hooks';

export { GRAPHQL_API_TYPE, REST_API_TYPE } from './apiPublications.endpoints';

// ─── Hooks ──────────────────────────────────────────────────────────────────

export {
  useApiPublication,
  useApiPublicationDefinition,
  useApiPublicationDraft,
  useApiPublicationDraftDefinition,
  useApiPublicationDraftLandingPage,
  useApiPublicationDraftThumbnail,
  useApiPublicationLandingPage,
  useApiPublicationThumbnail,
  useApiPublications,
  usePortalPlanSelections,
  useDeprecateApiOnApiPortal,
  usePublishApiToApiPortal,
  useSaveApiPublicationDraft,
  useSaveApiPublicationDraftDefinition,
  useSaveApiPublicationDraftLandingPage,
  useSaveApiPublicationDraftThumbnail,
  useUnpublishApiFromApiPortal,
} from './apiPublications.hooks';
