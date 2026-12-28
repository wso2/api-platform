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

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { COLLECTOR_KEY_TIMEOUT_MS, readCollectorKey } from './moesifAnalytics';

const fetchMock = vi.fn<typeof fetch>();

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal('fetch', fetchMock);
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('readCollectorKey', () => {
  it('reads the environment key through the proxy base', async () => {
    fetchMock.mockResolvedValue(json({ moesifKey: ' key-1 ' }));

    await expect(readCollectorKey('/_api/api-management/', 'development')).resolves.toBe('key-1');
    expect(fetchMock.mock.calls[0][0]).toBe('/_api/api-management/cloud/analytics/internal/collector-key?env=development');
  });

  it('rejects an error status or a response without a key', async () => {
    fetchMock.mockResolvedValueOnce(json({ error: 'not found' }, 404));
    await expect(readCollectorKey('/p', 'development')).rejects.toThrow('404');

    fetchMock.mockResolvedValueOnce(json({}));
    await expect(readCollectorKey('/p', 'development')).rejects.toThrow('missing');
  });

  it('gives up when the read stalls', async () => {
    vi.useFakeTimers();
    fetchMock.mockImplementation(
      (_input, init) =>
        new Promise((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')));
        })
    );

    const read = readCollectorKey('/p', 'development');
    const settled = expect(read).rejects.toThrow('aborted');
    await vi.advanceTimersByTimeAsync(COLLECTOR_KEY_TIMEOUT_MS);
    await settled;
  });
});
