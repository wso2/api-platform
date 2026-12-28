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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { cardLocation, withCardUrls, withoutDefaultCardUrls } = require('./agentCardUrl');

const a2a = (productionUrl, cardUrl) => ({ type: 'A2A', ...(cardUrl ? { cardUrl } : {}), endpoints: { productionUrl } });
const REST = { type: 'REST', endpoints: { productionUrl: 'https://gw.example.com/rest' } };

test('without a card URL, an A2A interface uses the well-known path under its production address', () => {
    assert.equal(cardLocation(a2a('https://gw.example.com/sales/')), 'https://gw.example.com/sales/.well-known/agent-card.json');
    assert.equal(cardLocation(a2a('https://gw.example.com/sales', 'https://cards.example.com/s.json')),
        'https://cards.example.com/s.json');
    // The suffix goes on the path, not after a query or fragment.
    assert.equal(cardLocation(a2a('https://gw.example.com/sales/?region=us#x')),
        'https://gw.example.com/sales/.well-known/agent-card.json');
    assert.equal(cardLocation({ type: 'A2A' }), null);
    assert.equal(cardLocation(REST), null);
    assert.equal(cardLocation(a2a('javascript:alert(1)')), null);
});

test('a response shows the default card URL only where none was given', () => {
    assert.deepEqual(withCardUrls([a2a('https://gw.example.com/sales'), REST]), [
        a2a('https://gw.example.com/sales', 'https://gw.example.com/sales/.well-known/agent-card.json'), REST]);
    const typed = a2a('https://gw.example.com/sales', 'https://cards.example.com/s.json');
    assert.deepEqual(withCardUrls([typed]), [typed]);
});

test('a typed card URL is stored as typed, also when the production address changes', () => {
    const typed = a2a('https://gw.example.com/new', 'https://cards.example.com/s.json');
    assert.deepEqual(withoutDefaultCardUrls([typed], [a2a('https://gw.example.com/old', 'https://cards.example.com/s.json')]), [typed]);
});

test('the default card URL sent back is not stored, so it keeps following the production address', () => {
    // A GET response sent back unchanged.
    const stored = [a2a('https://gw.example.com/sales')];
    assert.deepEqual(withoutDefaultCardUrls(withCardUrls(stored), stored), stored);
    // The same, with the production address changed in that update.
    const sent = [a2a('https://gw.example.com/v2', 'https://gw.example.com/sales/.well-known/agent-card.json')];
    assert.deepEqual(withoutDefaultCardUrls(sent, stored), [a2a('https://gw.example.com/v2')]);
    // A typed URL that later equals the old default is still the publisher's when the stored one was typed.
    const typedBefore = [a2a('https://gw.example.com/sales', 'https://x.example.com/c.json')];
    assert.deepEqual(withoutDefaultCardUrls(sent, typedBefore), sent);
});
