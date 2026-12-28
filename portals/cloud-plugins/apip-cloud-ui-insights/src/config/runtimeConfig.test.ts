/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

import { afterEach, describe, expect, it, vi } from 'vitest';

type TestWindow = Window & {
  config?: Record<string, unknown>;
  __RUNTIME_CONFIG__?: Record<string, unknown>;
};

const testWindow = window as TestWindow;

const loadRuntimeConfig = async () => {
  vi.resetModules();
  return (await import('./runtimeConfig')).insightsRuntimeConfig;
};

afterEach(() => {
  delete testWindow.config;
  delete testWindow.__RUNTIME_CONFIG__;
  vi.resetModules();
  vi.unstubAllEnvs();
});

describe('insightsRuntimeConfig', () => {
  it('leaves moesifAppUrl undefined when nothing is configured', async () => {
    const config = await loadRuntimeConfig();

    expect(config.moesifAppUrl).toBeUndefined();
  });

  it('accepts an allowlisted moesifAppUrl from window runtime config', async () => {
    testWindow.__RUNTIME_CONFIG__ = {
      moesifAppUrl: 'https://www.moesif.com/wrap',
    };

    const config = await loadRuntimeConfig();

    expect(config.moesifAppUrl).toBe('https://www.moesif.com');
  });

  it('rejects a non-allowlisted moesifAppUrl without falling back to web-dev', async () => {
    testWindow.__RUNTIME_CONFIG__ = {
      moesifAppUrl: 'https://evil.example.com',
    };

    const config = await loadRuntimeConfig();

    expect(config.moesifAppUrl).toBeUndefined();
  });

  it('accepts a moesifAppUrl listed in moesifAllowedOrigins', async () => {
    testWindow.__RUNTIME_CONFIG__ = {
      moesifAppUrl: 'https://moesif.example.com/wrap',
      moesifAllowedOrigins: 'http://plain.example.com, https://moesif.example.com',
    };

    const config = await loadRuntimeConfig();

    expect(config.moesifAppUrl).toBe('https://moesif.example.com');
  });

  it('keeps Insights disabled when insightsEnabled is not set', async () => {
    const config = await loadRuntimeConfig();

    expect(config.insightsEnabled).toBe(false);
  });

  it.each([true, 'true', ' TRUE '])(
    'enables Insights when insightsEnabled is %j',
    async (value) => {
      testWindow.config = { insightsEnabled: value };

      const config = await loadRuntimeConfig();

      expect(config.insightsEnabled).toBe(true);
    }
  );

  it.each([false, 'false', 'yes', ''])(
    'keeps Insights disabled when insightsEnabled is %j',
    async (value) => {
      testWindow.config = { insightsEnabled: value };

      const config = await loadRuntimeConfig();

      expect(config.insightsEnabled).toBe(false);
    }
  );

  it('reports configured when an allowlisted Moesif origin is present', async () => {
    testWindow.__RUNTIME_CONFIG__ = {
      APIP_AIW_MOESIF_WEB_URL: 'https://web-dev.moesif.com',
    };
    vi.resetModules();
    const { isInsightsMoesifConfigured } = await import('./runtimeConfig');
    expect(isInsightsMoesifConfigured()).toBe(true);
  });

  it('reports unconfigured when Moesif origin is missing', async () => {
    vi.resetModules();
    const { isInsightsMoesifConfigured } = await import('./runtimeConfig');
    expect(isInsightsMoesifConfigured()).toBe(false);
  });
});
