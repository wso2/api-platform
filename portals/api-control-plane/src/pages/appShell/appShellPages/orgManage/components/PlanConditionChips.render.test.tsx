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

import { describe, expect, it } from 'vitest';

import { renderWithProviders, screen } from '@/test/utils';

import { PlanConditionChips } from './PlanConditionChips';

describe('PlanConditionChips', () => {
  it("shows a custom condition's details on hovering its chip", async () => {
    const { user } = renderWithProviders(
      <PlanConditionChips
        conditions={[
          {
            id: 'requests',
            params: {
              limits: [{ count: 5, timeAmount: 1, timeUnit: 'MINUTE' }],
              onExceed: 'reject',
            },
            type: 'request-count',
          },
          {
            id: 'region-limit',
            params: { key: 'er', policy: { name: 'region-guard', version: 'v1' } },
            type: 'custom',
          },
        ]}
      />,
    );

    await user.hover(screen.getByText('region-limit'));
    expect(await screen.findByRole('tooltip')).toHaveTextContent('policy = region-guard v1');
    expect(screen.getByRole('tooltip')).toHaveTextContent('key = er');
  });
});
