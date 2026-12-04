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

/**
 * Where the GraphQL Test console keeps GraphiQL's tab state (query, variables,
 * operation name) between visits, in `localStorage`.
 *
 * Every namespace the console hands to `createLocalStorage` starts with this
 * prefix (the toolkit then stores each entry as `<namespace>:<key>`). The
 * namespace carries the API handle and nothing about who is signed in, so
 * sign-out removes every entry under the prefix: what one person typed into a
 * test query is not restored for the next person who opens the same API's
 * console in this browser profile. Headers are never persisted (GraphiQL's
 * `shouldPersistHeaders` stays off), so the API key is not among what is kept
 * or cleared here.
 */
export const GRAPHQL_CONSOLE_STORAGE_PREFIX = 'wso2-graphql-console:';

/**
 * Removes every GraphQL Test console entry from `localStorage`. Does nothing
 * where storage is unavailable (storage access disabled, no window): nothing
 * was persisted there either.
 */
export function clearGraphqlConsoleStorage(): void {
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
    if (key?.startsWith(GRAPHQL_CONSOLE_STORAGE_PREFIX)) keys.push(key);
  }
  for (const key of keys) storage.removeItem(key);
}
