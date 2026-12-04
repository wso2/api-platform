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

import { afterEach, describe, expect, it } from 'vitest';

import { clearGraphqlConsoleStorage, GRAPHQL_CONSOLE_STORAGE_PREFIX } from './consoleStorage';

afterEach(() => {
  window.localStorage.clear();
});

describe('clearGraphqlConsoleStorage', () => {
  it('removes every console entry and nothing else', () => {
    // Keys as @graphiql/toolkit's createLocalStorage writes them: `<namespace>:<key>`.
    window.localStorage.setItem(`${GRAPHQL_CONSOLE_STORAGE_PREFIX}v3:pets:tabState`, '{"tabs":[]}');
    window.localStorage.setItem(`${GRAPHQL_CONSOLE_STORAGE_PREFIX}v3:orders:tabState`, '{"tabs":[]}');
    window.localStorage.setItem(`${GRAPHQL_CONSOLE_STORAGE_PREFIX}v2:pets:tabState`, '{"tabs":[]}');
    window.localStorage.setItem('apicp.test.callMode', 'direct');
    window.localStorage.setItem('other', '1');

    clearGraphqlConsoleStorage();

    expect(window.localStorage.length).toBe(2);
    expect(window.localStorage.getItem('apicp.test.callMode')).toBe('direct');
    expect(window.localStorage.getItem('other')).toBe('1');
  });

  it('is a no-op on empty storage', () => {
    expect(() => clearGraphqlConsoleStorage()).not.toThrow();
    expect(window.localStorage.length).toBe(0);
  });
});
