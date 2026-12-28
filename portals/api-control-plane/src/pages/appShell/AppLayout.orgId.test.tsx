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
import { useEffect } from 'react';

import { makeAuthState } from '@/test/mockAuthState';
import { makeConsoleScope } from '@/test/mockScope';
import { collection } from '@/test/msw';
import { server } from '@/test/server';

import type { AuthOrg } from '../../contexts/auth/authTypes';
import { APP_GATE_SLOT, ExtensionsProvider, type ApiControlPlaneCloudEntry } from '../../extensions';
import { ResourceLimitsProvider } from '../../hooks/useResourceLimits';
import type { CloudHostPort } from '../../hostPort';
import { renderWithProviders, waitFor } from '../../test/utils';

import AppLayout from './AppLayout';

function PortProbe({ port, onPort }: { port: CloudHostPort; onPort: (port: CloudHostPort) => void }) {
  useEffect(() => {
    onPort(port);
  });
  return null;
}

const probe = (onPort: (port: CloudHostPort) => void): ApiControlPlaneCloudEntry => ({
  id: 'port-probe',
  slot: APP_GATE_SLOT,
  order: 10,
  render: (port) => <PortProbe port={port as CloudHostPort} onPort={onPort} />,
});

const renderWithOrg = (org: AuthOrg | undefined, onPort: (port: CloudHostPort) => void) =>
  renderWithProviders(
    <ResourceLimitsProvider>
      <ExtensionsProvider extensions={[probe(onPort)]}>
        <AppLayout />
      </ExtensionsProvider>
    </ResourceLimitsProvider>,
    {
      route: '/organizations/acme-org',
      scope: makeConsoleScope(),
      authState: makeAuthState({
        user: { name: 'Test User', email: 'test.user@example.com', org },
      }),
    }
  );

beforeEach(() => {
  vi.spyOn(console, 'error').mockImplementation(() => {});
  server.use(collection('/rest-apis', []), collection('/graphql-apis', []));
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('port orgId', () => {
  it('carries the session organization id when the session is in the organization on screen', async () => {
    const onPort = vi.fn();
    renderWithOrg({ id: '6f1c2a54-0000-4000-8000-000000000001', name: 'Acme', handle: 'acme-org' }, onPort);

    await waitFor(() => expect(onPort).toHaveBeenCalled());
    expect(onPort.mock.lastCall?.[0].orgHandle).toBe('acme-org');
    expect(onPort.mock.lastCall?.[0].orgId).toBe('6f1c2a54-0000-4000-8000-000000000001');
  });

  it('carries no id when the session is in another organization', async () => {
    const onPort = vi.fn();
    renderWithOrg({ id: '6f1c2a54-0000-4000-8000-000000000002', name: 'Globex', handle: 'globex' }, onPort);

    await waitFor(() => expect(onPort).toHaveBeenCalled());
    expect(onPort.mock.lastCall?.[0].orgId).toBeUndefined();
  });

  it('carries no id when the session has no organization', async () => {
    const onPort = vi.fn();
    renderWithOrg(undefined, onPort);

    await waitFor(() => expect(onPort).toHaveBeenCalled());
    expect(onPort.mock.lastCall?.[0].orgId).toBeUndefined();
  });
});
