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

import type { Storage as GraphiQLStorage } from '@graphiql/toolkit';

/**
 * Where the GraphQL Test console keeps GraphiQL's tab state (query, variables,
 * operation name) between visits, in `localStorage`.
 *
 * Every namespace the console hands to `createLocalStorage` starts with this
 * prefix (the toolkit then stores each entry as `<namespace>:<key>`). The
 * namespace names the signed-in account, organization and project as well as
 * the API (see graphqlConsoleNamespace), so the tabs one person saved are not
 * restored for anyone else who opens the same API's console in this browser
 * profile, however the earlier session ended. Sign-out also removes every entry
 * under the prefix, and stops the console persisting anything further, so the
 * queries do not stay in the browser after it (clearGraphqlConsoleStorage). Headers
 * are never persisted (GraphiQL's `shouldPersistHeaders` stays off), so the API
 * key is not among what is kept or cleared here.
 */
export const GRAPHQL_CONSOLE_STORAGE_PREFIX = 'wso2-graphql-console:';

/**
 * The namespace layout in use. Entries under any other version are no longer
 * read, and clearLegacyGraphqlConsoleStorage removes them. Bump it when the
 * console's DEFAULT_QUERY changes: GraphiQL restores a stored tab verbatim, so
 * a browser that already has one would keep showing the old default.
 */
const NAMESPACE_VERSION = 'v4';
const CURRENT_PREFIX = `${GRAPHQL_CONSOLE_STORAGE_PREFIX}${NAMESPACE_VERSION}:`;

export type GraphqlConsoleScope = {
  /** The signed-in account: the IdP subject, or the email or name without one. */
  account?: string;
  orgHandle?: string;
  projectHandler?: string;
  apiHandler?: string;
};

/**
 * The namespace one console's tabs are stored under, or undefined when the
 * account or API is not known: such a console keeps its tabs in memory only
 * (createMemoryStorage), so they are never stored where another account could
 * read them.
 */
export function graphqlConsoleNamespace(scope: GraphqlConsoleScope): string | undefined {
  if (!scope.account || !scope.apiHandler) return undefined;
  // Encoded so a ':' inside one part cannot make two scopes share a namespace.
  const part = (value: string | undefined) => encodeURIComponent(value ?? '');
  return (
    CURRENT_PREFIX +
    [scope.account, scope.orgHandle, scope.projectHandler, scope.apiHandler].map(part).join(':')
  );
}

/** A `Storage` held in memory, for a console whose tabs must not be persisted. */
export function createMemoryStorage(): Storage {
  const items = new Map<string, string>();
  return {
    get length() {
      return items.size;
    },
    clear: () => items.clear(),
    getItem: (key: string) => items.get(key) ?? null,
    key: (index: number) => Array.from(items.keys())[index] ?? null,
    removeItem: (key: string) => {
      items.delete(key);
    },
    setItem: (key: string, value: string) => {
      items.set(key, String(value));
    },
  };
}

/**
 * Whether console storages still persist what GraphiQL writes. False from the
 * moment sign-out begins: GraphiQL stores its tabs on a 500 ms debounce
 * (`@graphiql/react`'s editor store), so a write pending when the stored
 * entries are removed would otherwise land after the removal, while the
 * sign-out request is still in flight, and put the queries back. Sign-out ends
 * in a navigation that reloads the document, so persistence never has to be
 * turned on again.
 */
let persisting = true;

/**
 * The storage a console with a known account keeps its tabs in: `inner` (the
 * toolkit's `localStorage` adapter for the console's namespace), except that
 * it stops persisting once sign-out has begun (see `persisting`). Reads and
 * removals still work.
 */
export function persistUntilSignOut(inner: GraphiQLStorage): GraphiQLStorage {
  return {
    get length() {
      return inner.length;
    },
    clear: () => inner.clear(),
    getItem: (key: string) => inner.getItem(key),
    removeItem: (key: string) => inner.removeItem(key),
    setItem: (key: string, value: string) => {
      if (persisting) inner.setItem(key, value);
    },
  };
}

/**
 * Removes the `localStorage` entries whose key matches. Does nothing where
 * storage is unavailable (storage access disabled, no window): nothing was
 * persisted there either.
 */
function removeEntries(matches: (key: string) => boolean): void {
  let storage: Storage;
  try {
    storage = window.localStorage;
  } catch {
    return;
  }
  // Collect first: removing while iterating by index skips every other key.
  const keys: string[] = [];
  for (let i = 0; i < storage.length; i++) {
    const key = storage.key(i);
    if (key !== null && matches(key)) keys.push(key);
  }
  for (const key of keys) storage.removeItem(key);
}

/**
 * Ends persistence for every console storage, then removes every GraphQL Test
 * console entry from `localStorage` — in that order, so a write GraphiQL has
 * pending cannot recreate an entry after it is removed.
 */
export function clearGraphqlConsoleStorage(): void {
  persisting = false;
  removeEntries((key) => key.startsWith(GRAPHQL_CONSOLE_STORAGE_PREFIX));
}

/**
 * Removes console entries written under an earlier namespace layout. Up to v3
 * the namespace named only the API, so any account could read them.
 */
export function clearLegacyGraphqlConsoleStorage(): void {
  removeEntries(
    (key) => key.startsWith(GRAPHQL_CONSOLE_STORAGE_PREFIX) && !key.startsWith(CURRENT_PREFIX),
  );
}
