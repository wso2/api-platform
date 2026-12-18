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

import { createIntl } from 'react-intl';
import { describe, expect, it } from 'vitest';

import { chipsThatFit, conditionChips } from './PlanConditionChips';

const intl = createIntl({ locale: 'en' });

describe('conditionChips', () => {
  it("names a custom condition's policy by name and version, then lists its other values", () => {
    const [chip] = conditionChips(intl, [
      {
        id: 'region-limit',
        params: { key: 'er', policy: { name: 'bla-bla-bla', version: 'v1.2.0' } },
        type: 'custom',
      },
    ]);

    expect(chip.details).toEqual(['policy = bla-bla-bla v1', 'key = er']);
  });

  it('shows the values of a custom condition with no policy as they are', () => {
    const [chip] = conditionChips(intl, [
      { id: 'tier', params: { level: 2, region: 'eu' }, type: 'custom' },
    ]);

    expect(chip.details).toEqual(['level = 2', 'region = eu']);
  });
});

describe('chipsThatFit', () => {
  // Chips 100px wide, 6px apart, and a 30px "+N".
  it('shows every chip when they all fit, with no room kept for "+N"', () => {
    expect(chipsThatFit([100, 100], 30, 206, 3)).toBe(2);
  });

  it('keeps room for "+N" when some chips are left out', () => {
    // Two chips need 206px and "+N" 36px more: 230px fits only one chip and "+N".
    expect(chipsThatFit([100, 100, 100], 30, 230, 3)).toBe(1);
    expect(chipsThatFit([100, 100, 100], 30, 242, 3)).toBe(2);
  });

  it('shows only "+N" when not even the first chip fits beside it', () => {
    expect(chipsThatFit([100, 100], 30, 120, 3)).toBe(0);
  });

  it('never shows more than max', () => {
    expect(chipsThatFit([10, 10, 10, 10], 30, 1000, 3)).toBe(3);
  });
});
