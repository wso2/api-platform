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

import { createLocalStorage } from '@graphiql/toolkit';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  clearGraphqlConsoleStorage,
  clearLegacyGraphqlConsoleStorage,
  createMemoryStorage,
  GRAPHQL_CONSOLE_STORAGE_PREFIX,
  graphqlConsoleNamespace,
} from './consoleStorage';

afterEach(() => {
  window.localStorage.clear();
});

describe('clearGraphqlConsoleStorage', () => {
  it('removes every console entry and nothing else', () => {
    // Keys as @graphiql/toolkit's createLocalStorage writes them: `<namespace>:<key>`.
    window.localStorage.setItem(`${GRAPHQL_CONSOLE_STORAGE_PREFIX}v3:pets:tabState`, '{"tabs":[]}');
    window.localStorage.setItem(
      `${GRAPHQL_CONSOLE_STORAGE_PREFIX}v3:orders:tabState`,
      '{"tabs":[]}',
    );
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

describe('persistUntilSignOut', () => {
  // The module remembers that sign-out began, so each case gets a fresh copy.
  let fresh: typeof import('./consoleStorage');
  beforeEach(async () => {
    vi.resetModules();
    fresh = await import('./consoleStorage');
  });

  const namespace = `${GRAPHQL_CONSOLE_STORAGE_PREFIX}v4:alice:acme:retail:pets`;
  const consoleKeys = () =>
    Object.keys(window.localStorage).filter((key) =>
      key.startsWith(GRAPHQL_CONSOLE_STORAGE_PREFIX),
    );

  it('persists under the namespace while signed in', () => {
    const storage = fresh.persistUntilSignOut(createLocalStorage({ namespace }));
    storage.setItem('tabState', '{"tabs":[]}');
    expect(window.localStorage.getItem(`${namespace}:tabState`)).toBe('{"tabs":[]}');
    expect(storage.getItem('tabState')).toBe('{"tabs":[]}');
    storage.removeItem('tabState');
    expect(consoleKeys()).toEqual([]);
  });

  it('does not persist a write pending at sign-out', () => {
    const storage = fresh.persistUntilSignOut(createLocalStorage({ namespace }));
    storage.setItem('tabState', '{"tabs":[{"query":"{ pets }"}]}');
    fresh.clearGraphqlConsoleStorage();
    // GraphiQL's debounced write, landing after the entries were removed.
    storage.setItem('tabState', '{"tabs":[{"query":"{ pets }"}]}');
    expect(consoleKeys()).toEqual([]);
    expect(storage.getItem('tabState')).toBeNull();
  });
});

describe('graphqlConsoleNamespace', () => {
  const scope = {
    account: 'alice@example.com',
    orgHandle: 'acme',
    projectHandler: 'retail',
    apiHandler: 'pets',
  };

  it('names the account, organization, project and API', () => {
    expect(graphqlConsoleNamespace(scope)).toBe(
      `${GRAPHQL_CONSOLE_STORAGE_PREFIX}v4:alice%40example.com:acme:retail:pets`,
    );
  });

  it('gives another account, organization or project its own namespace', () => {
    const own = graphqlConsoleNamespace(scope);
    expect(graphqlConsoleNamespace({ ...scope, account: 'bob@example.com' })).not.toBe(own);
    expect(graphqlConsoleNamespace({ ...scope, orgHandle: 'other' })).not.toBe(own);
    expect(graphqlConsoleNamespace({ ...scope, projectHandler: 'other' })).not.toBe(own);
  });

  it('does not let a colon in one part make two scopes share a namespace', () => {
    expect(graphqlConsoleNamespace({ ...scope, account: 'a:acme', orgHandle: 'retail' })).not.toBe(
      graphqlConsoleNamespace({ ...scope, account: 'a', orgHandle: 'acme:retail' }),
    );
  });

  it('has no namespace without an account or API', () => {
    expect(graphqlConsoleNamespace({ ...scope, account: undefined })).toBeUndefined();
    expect(graphqlConsoleNamespace({ ...scope, account: '' })).toBeUndefined();
    expect(graphqlConsoleNamespace({ ...scope, apiHandler: undefined })).toBeUndefined();
  });
});

describe('clearLegacyGraphqlConsoleStorage', () => {
  it('removes entries keyed on the API alone and keeps current ones', () => {
    const current = `${GRAPHQL_CONSOLE_STORAGE_PREFIX}v4:alice%40example.com:acme:retail:pets:tabState`;
    window.localStorage.setItem(`${GRAPHQL_CONSOLE_STORAGE_PREFIX}v3:pets:tabState`, '{"tabs":[]}');
    window.localStorage.setItem(`${GRAPHQL_CONSOLE_STORAGE_PREFIX}v2:pets:tabState`, '{"tabs":[]}');
    window.localStorage.setItem(current, '{"tabs":[]}');
    window.localStorage.setItem('other', '1');

    clearLegacyGraphqlConsoleStorage();

    expect(window.localStorage.length).toBe(2);
    expect(window.localStorage.getItem(current)).toBe('{"tabs":[]}');
    expect(window.localStorage.getItem('other')).toBe('1');
  });
});

describe('createMemoryStorage', () => {
  it('keeps values in memory only', () => {
    const storage = createMemoryStorage();
    storage.setItem('tabState', 'x');
    storage.setItem('query', 'y');

    expect(storage.getItem('tabState')).toBe('x');
    expect(storage.length).toBe(2);
    expect(storage.key(1)).toBe('query');
    expect(window.localStorage.length).toBe(0);

    storage.removeItem('tabState');
    expect(storage.getItem('tabState')).toBeNull();
    storage.clear();
    expect(storage.length).toBe(0);
  });
});
