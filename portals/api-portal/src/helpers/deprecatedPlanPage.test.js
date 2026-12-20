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

'use strict';

// An API or MCP page shows a subscriber's deprecated plan, so View subscription and Switch plan keep
// working, but never offers it.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const configFile = path.resolve(__dirname, '../config/configLoader.js');
require.cache[configFile] = { id: configFile, filename: configFile, loaded: true,
    exports: { config: { designMode: { enabled: false } } } };
const Handlebars = require('handlebars');
const { registerHelpers } = require('./handlebarsHelpers');

registerHelpers();
for (const name of ['plan-price', 'plan-limits', 'plan-checkout']) {
    Handlebars.registerPartial(name, fs.readFileSync(path.resolve(__dirname, `../defaultContent/partials/${name}.hbs`), 'utf8'));
}
const render = (relative, context) =>
    Handlebars.compile(fs.readFileSync(path.resolve(__dirname, '../defaultContent/pages', relative), 'utf8'))(context);

const gold = { id: 'gold', displayName: 'Gold', deprecated: true };
const free = { id: 'free', displayName: 'Free', deprecated: false };
const goldSub = [{ subscriptionId: 'sub-1', policyName: 'gold', subscriptionPlanName: 'Gold', status: 'ACTIVE' }];
const page = (plans, subscriptions) => ({
    isAuthenticated: true,
    access: { subscribe: true, checkout: true },
    apiMetadata: { id: 'api-1', name: 'Weather' },
    orgId: 'org-1',
    subscriptionPlans: plans,
    subscriptions,
});
const pickerPlans = (html) => {
    const m = html.match(/data-plans="([^"]*)"/);
    return m ? JSON.parse(m[1].replace(/&quot;/g, '"').replace(/&#x27;/g, "'").replace(/&amp;/g, '&')).map((p) => p.id) : null;
};

test('pickerPlans and hasOfferedPlans leave a deprecated plan out', () => {
    const helpers = Handlebars.helpers;
    assert.deepEqual(helpers.pickerPlans([free, gold]).map((p) => p.id), ['free']);
    assert.equal(helpers.hasOfferedPlans([free, gold]), true);
    assert.equal(helpers.hasOfferedPlans([gold]), false);
    assert.equal(helpers.hasOfferedPlans(undefined), false);
});

for (const kind of ['api', 'mcp']) {
    const cards = `${kind}-landing/partials/${kind}-subscription-plans.hbs`;
    const banner = `${kind}-landing/partials/${kind}-detail-banner.hbs`;

    test(`${kind} page: a subscriber's deprecated plan has its card, marked Deprecated, with View subscription`, () => {
        const html = render(cards, page([free, gold], goldSub));
        const freeCard = html.slice(html.indexOf('id="subscriptionCard-free"'), html.indexOf('id="subscriptionCard-gold"'));
        const goldCard = html.slice(html.indexOf('id="subscriptionCard-gold"'), html.indexOf('existing-subs-data'));
        assert.ok(freeCard && goldCard);
        assert.match(goldCard, /aov-plan-badge--deprecated[^>]*>Deprecated</);
        assert.match(goldCard, /View subscription/);
        assert.doesNotMatch(goldCard, /Subscribe<\/button>/);
        assert.doesNotMatch(freeCard, /Deprecated/);
    });

    test(`${kind} page: Switch plan offers only the current plans; View subscription points at the deprecated one`, () => {
        const html = render(banner, page([free, gold], goldSub));
        assert.deepEqual(pickerPlans(html), ['free']);
        assert.match(html, /data-current="gold"/);
        assert.match(html, /data-view-subscription="gold"/);
    });

    test(`${kind} page: Switch plan knows the subscriber's deprecated plan is paid, though it doesn't list it`, () => {
        const paidGold = { ...gold, paid: true };
        assert.match(render(banner, page([free, paidGold], goldSub)), /data-current-paid="true"/);
        assert.match(render(banner, page([free, gold], goldSub)), /data-current-paid=""/);
    });

    test(`${kind} page: when every plan the API offers is deprecated, a subscriber keeps View subscription but not Switch plan`, () => {
        const html = render(banner, page([gold], goldSub));
        assert.equal(pickerPlans(html), null);
        assert.match(html, /data-view-subscription="gold"/);
    });
}

// A plan the API no longer offers, which the user is still subscribed to (appendSubscriptionPlanDetails adds it
// as withdrawn): shown to them with View subscription, never offered.
const silver = { id: 'silver', displayName: 'Silver', deprecated: false, withdrawn: true };
const silverSub = [{ subscriptionId: 'sub-2', policyName: 'silver', subscriptionPlanName: 'Silver', status: 'ACTIVE' }];

test('pickerPlans and hasOfferedPlans leave a withdrawn plan out', () => {
    const helpers = Handlebars.helpers;
    assert.deepEqual(helpers.pickerPlans([free, silver]).map((p) => p.id), ['free']);
    assert.equal(helpers.hasOfferedPlans([silver]), false);
});

for (const kind of ['api', 'mcp']) {
    test(`${kind} page: a subscriber's plan the API no longer offers has its card, marked No longer offered and Subscribed`, () => {
        const html = render(`${kind}-landing/partials/${kind}-subscription-plans.hbs`, page([free, silver], silverSub));
        const silverCard = html.slice(html.indexOf('id="subscriptionCard-silver"'), html.indexOf('existing-subs-data'));
        assert.match(html, /aov-plan-card--subscribed"\s+id="subscriptionCard-silver"/);
        assert.match(silverCard, />No longer offered</);
        assert.match(silverCard, /View subscription/);
        assert.doesNotMatch(silverCard, /Subscribe<\/button>/);
    });

    test(`${kind} page: Switch plan leaves the withdrawn plan out; View subscription points at it`, () => {
        const html = render(`${kind}-landing/partials/${kind}-detail-banner.hbs`, page([free, silver], silverSub));
        assert.deepEqual(pickerPlans(html), ['free']);
        assert.match(html, /data-view-subscription="silver"/);
    });
}
