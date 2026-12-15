/*
 * Copyright (c) 2026, WSO2 LLC (http://www.wso2.com). All Rights Reserved.
 *
 * This software is the property of WSO2 LLC and its suppliers, if any.
 * Dissemination of any information or reproduction of any material contained
 * herein in any form is strictly forbidden, unless permitted by WSO2 expressly.
 * You may not alter or remove any copyright or other notice from copies of this content.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  CLOUD_INSIGHTS_EXTENSION_IDS,
  filterExtensionsForRuntime,
  isAnalyticsEnabledForOrg,
  readMoesifIngestUrl,
} from './runtimeFlags';

const setRuntimeConfig = (config: Record<string, unknown>) => {
  (window as Window & { __RUNTIME_CONFIG__?: Record<string, unknown> }).__RUNTIME_CONFIG__ = config;
};

const ACME = '6f1c2a54-0000-4000-8000-000000000001';
const GLOBEX = '6f1c2a54-0000-4000-8000-000000000002';

beforeEach(() => {
  vi.stubGlobal('window', {
    __RUNTIME_CONFIG__: {},
    config: {},
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('filterExtensionsForRuntime', () => {
  const extensions = [
    { id: 'organization-insights' },
    { id: 'project-insights' },
    { id: 'other-feature' },
  ] as const;

  it('drops cloud Insights entries when cloudProxyEnabled is absent', () => {
    const filtered = filterExtensionsForRuntime([...extensions]);

    expect(filtered.map((entry) => entry.id)).toEqual(['other-feature']);
    for (const id of CLOUD_INSIGHTS_EXTENSION_IDS) {
      expect(filtered.some((entry) => entry.id === id)).toBe(false);
    }
  });

  it('keeps cloud Insights entries when cloudProxyEnabled is true', () => {
    (window as Window & { __RUNTIME_CONFIG__?: Record<string, string> })
      .__RUNTIME_CONFIG__ = { cloudProxyEnabled: 'true' };

    const filtered = filterExtensionsForRuntime([...extensions]);

    expect(filtered.map((entry) => entry.id)).toEqual([
      'organization-insights',
      'project-insights',
      'other-feature',
    ]);
  });
});

describe('isAnalyticsEnabledForOrg', () => {
  it('enables no organization when analyticsEnabledOrgs is unset', () => {
    expect(isAnalyticsEnabledForOrg(ACME)).toBe(false);
  });

  it('enables only the listed organizations', () => {
    setRuntimeConfig({ analyticsEnabledOrgs: ` ${ACME} , ${GLOBEX.toUpperCase()} ` });

    expect(isAnalyticsEnabledForOrg(ACME)).toBe(true);
    expect(isAnalyticsEnabledForOrg(GLOBEX)).toBe(true);
    expect(isAnalyticsEnabledForOrg('6f1c2a54-0000-4000-8000-000000000003')).toBe(false);
  });

  it('enables no organization without an id unless the list is a wildcard', () => {
    setRuntimeConfig({ analyticsEnabledOrgs: ACME });
    expect(isAnalyticsEnabledForOrg(undefined)).toBe(false);
    expect(isAnalyticsEnabledForOrg('')).toBe(false);

    setRuntimeConfig({ analyticsEnabledOrgs: '*' });
    expect(isAnalyticsEnabledForOrg(undefined)).toBe(true);
    expect(isAnalyticsEnabledForOrg(GLOBEX)).toBe(true);
  });

  it('ignores a list that is not a string', () => {
    setRuntimeConfig({ analyticsEnabledOrgs: [ACME] });

    expect(isAnalyticsEnabledForOrg(ACME)).toBe(false);
  });
});

describe('readMoesifIngestUrl', () => {
  it('is empty when moesifIngestUrl is unset', () => {
    expect(readMoesifIngestUrl()).toBe('');
  });

  it.each([
    ['https://api-dev.moesif.net', 'https://api-dev.moesif.net'],
    ['https://eu.api.moesif.net/', 'https://eu.api.moesif.net'],
    ['https://collector.example.com:9443/moesif', 'https://collector.example.com:9443/moesif'],
  ])('reads %j as %j', (configured, expected) => {
    setRuntimeConfig({ moesifIngestUrl: configured });

    expect(readMoesifIngestUrl()).toBe(expected);
  });

  it.each([
    'http://api-dev.moesif.net',
    'api-dev.moesif.net',
    'https://api-dev.moesif.net/$(id)',
    'https://api-dev.moesif.net" && id',
    'https://api-dev.moesif.net?x=1',
  ])('rejects %j', (configured) => {
    setRuntimeConfig({ moesifIngestUrl: configured });

    expect(readMoesifIngestUrl()).toBe('');
  });
});
