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

import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import GatewayOverview, { type GatewayOverviewProps } from './GatewayOverview';
import type { Gateway } from '../types';

const KEY = 'eyJhcHAiOiI1MjQ6NzIyIiwidmVyIjoiMi4xIn0.abc';

const selfHosted: Gateway = {
  id: 'dev-self-hosted',
  name: 'Self-Hosted',
  type: 'regular',
  environmentId: 'development',
  hosting: 'self-hosted',
  url: 'https://gw.example.com',
  status: 'inactive',
  isCritical: false,
  isDefault: false,
  version: '1.2',
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
};

const collectorKey = vi.fn<(environment: string) => Promise<string>>();
const writeText = vi.fn<(text: string) => Promise<void>>();

const overview = (props: Partial<GatewayOverviewProps> = {}) => (
  <GatewayOverview
    gateway={selfHosted}
    environmentNames={new Map([['development', 'Development']])}
    controlPlaneHost="cp.example.com"
    gatewayVersions={[]}
    initialRegistrationToken="gw-token"
    onBack={() => {}}
    onEditClick={() => {}}
    onHasActiveRegistrationToken={async () => true}
    onGenerateRegistrationToken={async () => 'gw-token'}
    onReconfigureRegistrationToken={async () => 'gw-token'}
    notify={() => {}}
    moesifAnalytics={{ ingestUrl: 'https://api-dev.moesif.net', collectorKey }}
    {...props}
  />
);

const copied = async (label: string): Promise<string> => {
  fireEvent.click(screen.getByRole('button', { name: `Copy ${label}` }));
  await waitFor(() => expect(writeText).toHaveBeenCalled());
  return writeText.mock.lastCall?.[0] ?? '';
};

beforeEach(() => {
  collectorKey.mockReset().mockResolvedValue(KEY);
  writeText.mockReset().mockResolvedValue(undefined);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('GatewayOverview Moesif analytics', () => {
  it('reads the collector key of the gateway environment', async () => {
    render(overview());

    await waitFor(() => expect(collectorKey).toHaveBeenCalledWith('development'));
  });

  it('adds the key to the v1.2 env file and asks for the address edit', async () => {
    render(overview());

    expect(await screen.findByText(/MOESIF_KEY=<your-moesif-key>/)).toBeTruthy();
    expect(await copied('Configure command')).toContain(`APIP_GW_CONTROLLER_CONTROLPLANE_TOKEN=gw-token\nMOESIF_KEY=${KEY}\nENVFILE`);

    writeText.mockClear();
    expect(await copied('Analytics address command')).toContain(
      `moesif_base_url = "https://api-dev.moesif.net"' configs/config.toml`
    );
  });

  it('writes the key to keys.env and edits the folder config before v1.2', async () => {
    render(overview({ gateway: { ...selfHosted, version: '1.1' } }));

    expect(await screen.findByText(/MOESIF_KEY=<your-moesif-key>/)).toBeTruthy();
    expect(await copied('Configure command')).toContain(`GATEWAY_REGISTRATION_TOKEN=gw-token\nMOESIF_KEY=${KEY}\nENVFILE`);

    writeText.mockClear();
    expect(await copied('Analytics address command')).toContain(
      `' wso2apip-api-gateway-1.1/configs/config.toml`
    );
  });

  it('turns on analytics in the Helm install', async () => {
    render(overview());
    fireEvent.click(await screen.findByText('Kubernetes'));

    await screen.findByText(/moesifKey="your-moesif-key"/);
    const command = await copied('Helm install command');
    expect(command).toContain('--set gateway.config.analytics.enabled=true');
    expect(command).toContain(
      '--set gateway.config.analytics.publishers.moesif.moesif_base_url="https://api-dev.moesif.net"'
    );
    expect(command).toContain(`--set gateway.gatewayRuntime.deployment.env.moesifKey="${KEY}"`);
  });

  it('leaves the address alone where the gateway default already matches', async () => {
    render(overview({ moesifAnalytics: { ingestUrl: 'https://api.moesif.net', collectorKey } }));

    expect(await screen.findByText(/MOESIF_KEY=<your-moesif-key>/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Copy Analytics address command' })).toBeNull();
  });

  it('holds the Helm install back while the key is loading', async () => {
    collectorKey.mockReturnValue(new Promise(() => {}));
    render(overview());
    fireEvent.click(await screen.findByText('Kubernetes'));

    expect(await screen.findByText('Loading analytics settings…')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Copy Helm install command' })).toBeNull();
  });

  it('holds the configure command back while the key is loading', async () => {
    collectorKey.mockReturnValue(new Promise(() => {}));
    render(overview());

    expect(await screen.findByText('Loading analytics settings…')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Copy Configure command' })).toBeNull();
  });

  it('keeps the plain commands and says so when the key cannot be read', async () => {
    collectorKey.mockRejectedValue(new Error('404'));
    render(overview());

    expect(await screen.findByText(/Analytics settings could not be loaded/)).toBeTruthy();
    expect(screen.queryByText(/MOESIF_KEY/)).toBeNull();
    expect(screen.queryByRole('button', { name: 'Copy Analytics address command' })).toBeNull();
  });

  it('refuses a key that is not safe to paste into a shell', async () => {
    collectorKey.mockResolvedValue("key'\nENVFILE");
    render(overview());

    expect(await screen.findByText(/Analytics settings could not be loaded/)).toBeTruthy();
    expect(screen.queryByText(/MOESIF_KEY/)).toBeNull();
  });

  it('reads no key for a managed gateway', async () => {
    render(overview({ gateway: { ...selfHosted, hosting: 'managed' } }));

    await screen.findByText(/APIP_GW_CONTROLLER_CONTROLPLANE_TOKEN/);
    expect(collectorKey).not.toHaveBeenCalled();
    expect(screen.queryByText(/MOESIF_KEY/)).toBeNull();
  });

  it('changes nothing for an organization without analytics', async () => {
    render(overview({ moesifAnalytics: undefined }));

    expect(await copied('Configure command')).not.toContain('MOESIF_KEY');
    expect(screen.queryByText(/Analytics settings could not be loaded/)).toBeNull();
  });
});
