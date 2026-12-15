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

import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// Only the pure helpers are under test; keep the UI library out of the module graph.
vi.mock('@wso2/oxygen-ui', () => ({}));
vi.mock('@wso2/oxygen-ui-icons-react', () => ({}));

import {
  buildMoesifAddressCommand,
  DEFAULT_MOESIF_INGEST_URL,
  isGatewayV12OrAbove,
  isShellSafeMoesifKey,
} from './GatewaySetupSteps';

describe('isGatewayV12OrAbove', () => {
  it('is false for releases before 1.2', () => {
    expect(isGatewayV12OrAbove('1.0')).toBe(false);
    expect(isGatewayV12OrAbove('1.0.0')).toBe(false);
    expect(isGatewayV12OrAbove('1.1.9')).toBe(false);
    expect(isGatewayV12OrAbove('0.9.0')).toBe(false);
  });

  it('is true from 1.2 onwards', () => {
    expect(isGatewayV12OrAbove('1.2')).toBe(true);
    expect(isGatewayV12OrAbove('1.2.0')).toBe(true);
    expect(isGatewayV12OrAbove('1.10.0')).toBe(true);
    expect(isGatewayV12OrAbove('2.0.0')).toBe(true);
  });

  it('defaults to the current flow when the version cannot be parsed', () => {
    expect(isGatewayV12OrAbove('')).toBe(true);
    expect(isGatewayV12OrAbove('latest')).toBe(true);
    expect(isGatewayV12OrAbove('1')).toBe(true);
    expect(isGatewayV12OrAbove('2026.05.13')).toBe(true);
  });
});

describe('buildMoesifAddressCommand', () => {
  it('needs no edit for the gateway default address', () => {
    expect(buildMoesifAddressCommand('configs/config.toml', DEFAULT_MOESIF_INGEST_URL)).toBeNull();
  });

  it('builds one command that checks for the table, then replaces the address', () => {
    const command = buildMoesifAddressCommand('configs/config.toml', 'https://api-dev.moesif.net');

    expect(command).toMatch(
      /^grep -q '.+' configs\/config\.toml && \{ \[ -e configs\/config\.toml\.orig \] \|\| cp configs\/config\.toml configs\/config\.toml\.orig; \} && sed -i\.bak /
    );
    expect(command).toContain(`moesif_base_url = "https://api-dev.moesif.net"' configs/config.toml || echo`);
  });

  describe('run with this machine\'s sh and sed', () => {
    const TABLE = '[analytics.publishers.moesif]';
    const ADDRESS = 'moesif_base_url = "https://api-dev.moesif.net"';
    let dir: string;

    const runOn = (config: string): { config: string; output: string } => {
      const file = join(dir, 'config.toml');
      writeFileSync(file, config);
      const command = buildMoesifAddressCommand(file, 'https://api-dev.moesif.net') ?? '';
      let output = execFileSync('sh', ['-c', command], { encoding: 'utf8' });
      output += execFileSync('sh', ['-c', command], { encoding: 'utf8' });
      return { config: readFileSync(file, 'utf8'), output };
    };

    beforeEach(() => {
      dir = mkdtempSync(join(tmpdir(), 'moesif-address-'));
    });

    afterEach(() => {
      rmSync(dir, { recursive: true, force: true });
    });

    it('adds the address once under the table', () => {
      const { config } = runOn(`[analytics]\nenabled = true\n\n${TABLE}\napplication_id = "x"\n`);

      expect(config).toBe(`[analytics]\nenabled = true\n\n${TABLE}\n${ADDRESS}\napplication_id = "x"\n`);
    });

    it('accepts a table header with spaces and a comment', () => {
      const { config } = runOn(`  ${TABLE}   # publisher\napplication_id = "x"\n`);

      expect(config).toBe(`  ${TABLE}   # publisher\n${ADDRESS}\napplication_id = "x"\n`);
    });

    it('replaces an earlier address written without spaces', () => {
      const { config } = runOn(`${TABLE}\nmoesif_base_url="https://old.example"\napplication_id = "x"\n`);

      expect(config).toBe(`${TABLE}\n${ADDRESS}\napplication_id = "x"\n`);
    });

    it.each(['"moesif_base_url"', "'moesif_base_url'"])('replaces an earlier address written as %s', (key) => {
      const { config } = runOn(`${TABLE}\n${key} = "https://old.example"\napplication_id = "x"\n`);

      expect(config).toBe(`${TABLE}\n${ADDRESS}\napplication_id = "x"\n`);
    });

    it('keeps a different key that starts with the same name', () => {
      const { config } = runOn(`${TABLE}\nmoesif_base_url_note = "keep"\n`);

      expect(config).toBe(`${TABLE}\n${ADDRESS}\nmoesif_base_url_note = "keep"\n`);
    });

    it('keeps the original config once, however often the command runs', () => {
      const original = `${TABLE}\nmoesif_base_url = "https://old.example"\n`;
      runOn(original);

      expect(readFileSync(join(dir, 'config.toml.orig'), 'utf8')).toBe(original);
    });

    it('leaves a config without the table unchanged and says so', () => {
      const original = '[analytics]\nenabled = true\n';
      const { config, output } = runOn(original);

      expect(config).toBe(original);
      expect(output).toContain('No [analytics.publishers.moesif] table');
    });
  });
});

describe('isShellSafeMoesifKey', () => {
  it('accepts a collector key', () => {
    expect(isShellSafeMoesifKey('eyJhcHAiOiI1MjQ6NzIyIiwidmVyIjoiMi4xIn0.abc-def_123/+=')).toBe(true);
  });

  it.each(['', 'key with space', "key'quote", 'key$(id)', 'key\nENVFILE', 'key"'])('rejects %j', (key) => {
    expect(isShellSafeMoesifKey(key)).toBe(false);
  });
});
