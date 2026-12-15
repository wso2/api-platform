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

import { isAnalyticsEnabledForOrg, readMoesifIngestUrl } from './runtimeFlags';

export type MoesifAnalytics = {
  ingestUrl: string;
  collectorKey: (environment: string) => Promise<string>;
};

/**
 * Reads an environment's Moesif collector key through `<proxyBase>/cloud`, which
 * forwards to core's `/cloud/analytics/internal/collector-key` with the session's token.
 */
export const readCollectorKey = async (proxyBase: string, environment: string): Promise<string> => {
  const base = proxyBase.replace(/\/+$/, '');
  const response = await fetch(
    `${base}/cloud/analytics/internal/collector-key?env=${encodeURIComponent(environment)}`,
    { credentials: 'include', headers: { accept: 'application/json' } }
  );
  if (!response.ok) {
    throw new Error(`Moesif collector key request failed (${response.status})`);
  }
  const body = (await response.json().catch(() => ({}))) as { moesifKey?: unknown };
  const key = typeof body.moesifKey === 'string' ? body.moesifKey.trim() : '';
  if (!key) throw new Error('Moesif collector key missing from the response');
  return key;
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
 * organization is in `analyticsEnabledOrgs` and `moesifIngestUrl` is set.
 */
export const moesifAnalyticsFor = (orgId: string | undefined, proxyBase: string): MoesifAnalytics | undefined => {
  const ingestUrl = readMoesifIngestUrl();
  if (!ingestUrl || !isAnalyticsEnabledForOrg(orgId)) return undefined;
  return { ingestUrl, collectorKey: collectorKeyReader(proxyBase) };
};
