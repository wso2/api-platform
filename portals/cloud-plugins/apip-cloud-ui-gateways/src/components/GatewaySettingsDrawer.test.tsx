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

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import GatewaySettingsDrawer from './GatewaySettingsDrawer';
import type { AIWorkspaceHostPort, ApiFetch, NotifySeverity } from '../hostPort';
import type { Gateway, GatewayConfiguration } from '../types';

const SERVER_HEADER = 'gateway.config.router.http_listener.server_header_value';

const gateway: Gateway = {
  id: 'development-default',
  name: 'Default',
  type: 'regular',
  environmentId: 'development',
  hosting: 'managed',
  url: 'https://gw.example.com',
  status: 'active',
  isCritical: false,
  isDefault: true,
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
};

const configuration = (serverHeader: string): GatewayConfiguration => ({
  id: gateway.id,
  values: { [SERVER_HEADER]: serverHeader },
  editable: [
    {
      path: SERVER_HEADER,
      type: 'string',
      format: 'header-value',
      label: 'Server header value',
      group: 'HTTP',
      max: '64',
    },
  ],
  status: { phase: 'healthy' },
});

/** The drawer against a platform that answers every save with `put`. */
const renderDrawer = (put: (body: unknown) => GatewayConfiguration) => {
  const toasts: { message: string; severity?: NotifySeverity }[] = [];
  const apiFetch = (async (method: string, _path: string, body?: unknown) =>
    method === 'PUT' ? put(body) : configuration('WSO2 API Platform')) as ApiFetch;
  const port = {
    orgHandle: 'acme',
    navigate: () => {},
    notify: (message: string, severity?: NotifySeverity) => toasts.push({ message, severity }),
    apiFetch,
    gatewayVersions: [],
  } as AIWorkspaceHostPort;
  render(
    <GatewaySettingsDrawer open onClose={() => {}} gateway={gateway} port={port} canWrite />
  );
  return toasts;
};

const editAndSave = async () => {
  fireEvent.change(await screen.findByDisplayValue('WSO2 API Platform'), {
    target: { value: 'Acme Edge' },
  });
  fireEvent.click(screen.getByRole('button', { name: 'Save and apply' }));
};

afterEach(cleanup);

describe('GatewaySettingsDrawer save errors', () => {
  // The host's toast opens over this drawer's footer and stays while the pointer
  // rests on it, which it does right after Save: it hid Discard. The form already
  // reports the failure, so a refused save raises no toast, and Discard is usable.
  it('reports a refusal naming a setting by its label under that setting, and Discard puts the value back', async () => {
    const toasts = renderDrawer(() => {
      throw new Error('Server header value must not contain "{{"');
    });

    await editAndSave();

    expect(await screen.findByText('Must not contain "{{"')).toBeTruthy();
    expect(screen.queryByText('Server header value must not contain "{{"')).toBeNull();
    expect(toasts).toEqual([]);

    const discard = screen.getByRole('button', { name: 'Discard' });
    expect((discard as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(discard);
    expect(screen.getByDisplayValue('WSO2 API Platform')).toBeTruthy();
    expect(screen.getByText('No changes')).toBeTruthy();
  });

  it('reports a refusal naming a setting by its path under that setting', async () => {
    const toasts = renderDrawer(() => {
      throw new Error(`${SERVER_HEADER} must be at most 64 characters`);
    });

    await editAndSave();

    expect(await screen.findByText('Must be at most 64 characters')).toBeTruthy();
    expect(toasts).toEqual([]);
  });

  it('reports a refusal naming no setting in the banner', async () => {
    const toasts = renderDrawer(() => {
      throw new Error('The gateway is still applying an earlier change.');
    });

    await editAndSave();

    expect(await screen.findByText('The gateway is still applying an earlier change.')).toBeTruthy();
    expect(toasts).toEqual([]);
  });

  // Positive control: a save that lands is still announced.
  it('still announces a save that landed', async () => {
    const toasts = renderDrawer(() => configuration('Acme Edge'));

    await editAndSave();

    await waitFor(() =>
      expect(toasts).toEqual([{ message: 'Configuration saved.', severity: 'success' }])
    );
  });
});
