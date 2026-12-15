/*
 * Copyright (c) 2026, WSO2 LLC (http://www.wso2.com). All Rights Reserved.
 *
 * This software is the property of WSO2 LLC and its suppliers, if any.
 * Dissemination of any information or reproduction of any material contained
 * herein in any form is strictly forbidden, unless permitted by WSO2 expressly.
 * You may not alter or remove any copyright or other notice from copies of this content.
 */

const runtimeBag = (): Record<string, unknown> | undefined => {
  if (typeof window === 'undefined') return undefined;
  const runtimeWindow = window as Window & {
    __RUNTIME_CONFIG__?: object;
    config?: object;
  };
  return (runtimeWindow.__RUNTIME_CONFIG__ ?? runtimeWindow.config) as
    | Record<string, unknown>
    | undefined;
};

export const readRuntimeBoolean = (key: string): boolean => {
  const value = runtimeBag()?.[key];
  return value === true || value === 'true';
};

const readRuntimeString = (key: string): string => {
  const value = runtimeBag()?.[key];
  return typeof value === 'string' ? value.trim() : '';
};

/**
 * Whether the organization is listed in `analyticsEnabledOrgs`: comma-separated
 * organization ids, or `*` for every organization. Unset lists none.
 */
export const isAnalyticsEnabledForOrg = (orgId: string | undefined): boolean => {
  const orgs = readRuntimeString('analyticsEnabledOrgs')
    .toLowerCase()
    .split(',')
    .map((org) => org.trim())
    .filter(Boolean);
  const id = orgId?.trim().toLowerCase();
  return orgs.includes('*') || (!!id && orgs.includes(id));
};

const MOESIF_INGEST_URL = /^https:\/\/[A-Za-z0-9.-]+(:\d{1,5})?(\/[A-Za-z0-9._~-]+)*$/;

/**
 * The Moesif address self-hosted gateways publish analytics to
 * (`moesifIngestUrl`), without a trailing slash. Empty when unset or not a
 * plain https URL, since it is copied into shell commands.
 */
export const readMoesifIngestUrl = (): string => {
  const url = readRuntimeString('moesifIngestUrl').replace(/\/+$/, '');
  return MOESIF_INGEST_URL.test(url) ? url : '';
};

/** Cloud Insights sidebar entries require the BFF "cloud" named upstream. */
export const CLOUD_INSIGHTS_EXTENSION_IDS = new Set([
  'organization-insights',
  'project-insights',
]);

export const filterExtensionsForRuntime = <
  TExtension extends { id: string },
>(
  extensions: readonly TExtension[]
): TExtension[] =>
  extensions.filter(
    (extension) =>
      !CLOUD_INSIGHTS_EXTENSION_IDS.has(extension.id) ||
      readRuntimeBoolean('cloudProxyEnabled')
  );
