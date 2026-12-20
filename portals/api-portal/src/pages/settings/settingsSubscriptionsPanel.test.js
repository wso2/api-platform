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

// Settings has a MANAGE section, after ORGANIZATION, with Subscription Plans and Subscriptions; the
// Subscriptions panel, its modals and its script are on the page.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const Handlebars = require('handlebars');

const partial = (name) => fs.readFileSync(path.join(__dirname, 'partials', `${name}.hbs`), 'utf8');
const render = (name, context) => Handlebars.compile(partial(name))(context || {});
const navOrder = (html) => [...html.matchAll(/cfg-nav-section">([^<]+)<|data-panel="([^"]+)"/g)].map((m) => m[1] || m[2]);

test('Settings nav: MANAGE follows ORGANIZATION and holds Subscription Plans, then Subscriptions', () => {
    const order = navOrder(render('cfg-nav', { showMonetization: false }));
    const manage = order.indexOf('MANAGE');
    assert.equal(order[manage + 1], 'cfg-plans');
    assert.equal(order[manage + 2], 'cfg-subscriptions');
    assert.equal(order[manage + 3], 'CONTENT');
    assert.equal(order.filter((x) => x === 'cfg-plans').length, 1, 'Subscription Plans is listed once');
    const organization = order.indexOf('ORGANIZATION');
    const keyManagers = order.indexOf('cfg-keymanagers');
    assert.ok(organization !== -1, 'ORGANIZATION is listed');
    assert.ok(manage > organization, 'MANAGE is after ORGANIZATION');
    assert.ok(keyManagers > organization && keyManagers < manage, 'Key Managers stays under ORGANIZATION');
});

test('the nav script knows the Subscriptions panel', () => {
    const nav = fs.readFileSync(path.join(__dirname, '..', '..', 'scripts', 'settings-nav.js'), 'utf8');
    assert.match(nav, /'cfg-subscriptions'/);
});

test('the Subscriptions panel filters by plan, type and status, and its plan filter lists every plan', () => {
    const html = render('cfg-subscriptions-panel', { orgPlans: [
        { planId: 'free', displayName: 'Free', deprecated: false },
        { planId: 'gold', displayName: 'Gold', deprecated: true },
    ] });
    assert.match(html, /id="cfg-subscriptions"/);
    assert.match(html, /id="cfg-subs-tbody"/);
    for (const id of ['cfg-subs-search', 'cfg-subs-type', 'cfg-subs-plan', 'cfg-subs-status']) assert.match(html, new RegExp(`id="${id}"`));
    assert.match(html, /<option value="free">Free<\/option>/);
    assert.match(html, /<option value="gold">Gold \(deprecated\)<\/option>/);
    assert.match(html, /<option value="INACTIVE">Suspended<\/option>/);
});

test('the change plan, suspend and unsubscribe modals are on the page', () => {
    const html = partial('cfg-modals');
    for (const id of ['cfg-sub-plan-modal', 'cfg-sub-plan-select', 'cfg-sub-plan-confirm',
        'cfg-sub-status-modal', 'cfg-sub-status-confirm', 'cfg-sub-delete-modal', 'cfg-sub-delete-confirm']) {
        assert.match(html, new RegExp(`id="${id}"`), id);
    }
});

test('the settings page includes the panel, its data and its script', () => {
    const page = fs.readFileSync(path.join(__dirname, 'page.hbs'), 'utf8');
    assert.match(page, /\{\{> cfg-subscriptions-panel\}\}/);
    assert.match(page, /id="cfg-subscriptions-data">\{\{\{ json orgSubscriptions \}\}\}/);
    assert.match(page, /id="cfg-subscription-offers-data">\{\{\{ json subscriptionPlanOffers \}\}\}/);
    assert.match(page, /technical-scripts\/settings-subscriptions\.js/);
});
