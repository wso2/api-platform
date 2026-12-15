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

import SelfHostedSetupDrawer, { type SelfHostedSetupDrawerProps } from './SelfHostedSetupDrawer';

const KEY = 'eyJhcHAiOiI1MjQ6NzIyIiwidmVyIjoiMi4xIn0.abc';

const collectorKey = vi.fn<(environment: string) => Promise<string>>();
const writeText = vi.fn<(text: string) => Promise<void>>();

const drawer = (props: Partial<SelfHostedSetupDrawerProps> = {}) => (
  <SelfHostedSetupDrawer
    open
    gatewayName="self-hosted-gateway"
    environment="development"
    versionEntry={{ type: 'regular', version: '1.2', latestVersion: 'v1.2.0', channel: 'LTS' }}
    controlPlaneHost="cp.example.com"
    initialToken="gw-token"
    isActive={false}
    onHasActiveToken={async () => true}
    onGenerateToken={async () => 'gw-token'}
    onReconfigureToken={async () => 'gw-token'}
    onError={() => {}}
    onClose={() => {}}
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

describe('SelfHostedSetupDrawer Moesif analytics', () => {
  it('adds the environment key and the address edit to the setup commands', async () => {
    render(drawer());

    expect(await screen.findByText(/MOESIF_KEY=<your-moesif-key>/)).toBeTruthy();
    expect(collectorKey).toHaveBeenCalledWith('development');
    expect(await copied('Configure command')).toContain(`APIP_GW_CONTROLLER_CONTROLPLANE_TOKEN=gw-token\nMOESIF_KEY=${KEY}\nENVFILE`);

    writeText.mockClear();
    expect(await copied('Analytics address command')).toContain(
      `moesif_base_url = "https://api-dev.moesif.net"' configs/config.toml`
    );
  });

  it('holds the configure command back while the key is loading', async () => {
    collectorKey.mockReturnValue(new Promise(() => {}));
    render(drawer());

    expect(await screen.findByText('Loading analytics settings…')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Copy Configure command' })).toBeNull();
  });

  it('keeps the plain commands and says so when the key cannot be read', async () => {
    collectorKey.mockRejectedValue(new Error('404'));
    render(drawer());

    expect(await screen.findByText(/Analytics settings could not be loaded/)).toBeTruthy();
    expect(screen.queryByText(/MOESIF_KEY/)).toBeNull();
  });

  it('changes nothing for an organization without analytics', async () => {
    render(drawer({ moesifAnalytics: undefined }));

    expect(await copied('Configure command')).not.toContain('MOESIF_KEY');
    expect(collectorKey).not.toHaveBeenCalled();
  });
});
