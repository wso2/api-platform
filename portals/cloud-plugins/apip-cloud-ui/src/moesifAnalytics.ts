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

import { isAnalyticsEnabledForOrg } from './runtimeFlags';

export type MoesifAnalytics = {
  collectorKey: (environment: string) => Promise<string>;
};

/** How long a collector-key read may take before the setup commands go without analytics. */
export const COLLECTOR_KEY_TIMEOUT_MS = 10_000;

/**
 * Reads an environment's Moesif collector key through `<proxyBase>/cloud`, which
 * forwards to core's `/cloud/analytics/internal/collector-key` with the session's token.
 * Rejects after `COLLECTOR_KEY_TIMEOUT_MS`.
 */
export const readCollectorKey = async (proxyBase: string, environment: string): Promise<string> => {
  const base = proxyBase.replace(/\/+$/, '');
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), COLLECTOR_KEY_TIMEOUT_MS);
  try {
    const response = await fetch(
      `${base}/cloud/analytics/internal/collector-key?env=${encodeURIComponent(environment)}`,
      { credentials: 'include', headers: { accept: 'application/json' }, signal: controller.signal }
    );
    if (!response.ok) {
      throw new Error(`Moesif collector key request failed (${response.status})`);
    }
    const body = (await response.json()) as { moesifKey?: unknown };
    const key = typeof body.moesifKey === 'string' ? body.moesifKey.trim() : '';
    if (!key) throw new Error('Moesif collector key missing from the response');
    return key;
  } finally {
    clearTimeout(timer);
  }
};

const collectorKeyReaders = new Map<string, MoesifAnalytics['collectorKey']>();

/** One reader per proxy base, so the function keeps its identity across renders. */
const collectorKeyReader = (proxyBase: string): MoesifAnalytics['collectorKey'] => {
  let reader = collectorKeyReaders.get(proxyBase);
  if (!reader) {
    reader = (environment) => readCollectorKey(proxyBase, environment);
    collectorKeyReaders.set(proxyBase, reader);
  }
  return reader;
};

/**
 * Moesif analytics for the organization's self-hosted gateways: present only when the
 * organization is in `analyticsEnabledOrgs`.
 */
export const moesifAnalyticsFor = (orgId: string | undefined, proxyBase: string): MoesifAnalytics | undefined =>
  isAnalyticsEnabledForOrg(orgId) ? { collectorKey: collectorKeyReader(proxyBase) } : undefined;
