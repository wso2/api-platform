/*
 * Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

'use strict';

/*
 * The unsubscribe dialog on the API and MCP pages shows a subscription's name,
 * which its subscriber chooses, or its plan's name, which a publisher chooses.
 * These tests run each page script, after the shared subscription.js as the page
 * loads them, against a small DOM stub and check that the name reaches the dialog
 * title as text, never as HTML: a name such as <img onerror=...> must not become
 * an element.
 *
 * The stub is hand-rolled, as in cfg-chip-input.test.js: the scripts touch a few
 * DOM members, and the stub records any innerHTML write so a test fails if the
 * title is ever built from markup again.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { pathToFileURL } = require('node:url');

const PAYLOAD = '<img src="x" onerror="window.__planNameCanary=1">';

class FakeEl {
    constructor(tag, id) {
        this.tagName = String(tag || 'div').toUpperCase();
        this.id = id || '';
        this.children = [];
        this.dataset = {};
        this.style = {};
        this.hidden = false;
        this.listeners = {};
        this.attrs = {};
        this.innerHTMLWrites = [];
        this._text = '';
        const classes = new Set();
        this.classList = {
            add: (c) => classes.add(c),
            remove: (c) => classes.delete(c),
            toggle: (c, on) => (on === undefined ? (classes.has(c) ? classes.delete(c) : classes.add(c)) : on ? classes.add(c) : classes.delete(c)),
            contains: (c) => classes.has(c),
        };
    }

    get textContent() {
        return this.children.length ? this.children.map((c) => c.textContent).join('') : this._text;
    }

    set textContent(v) {
        this.children = [];
        this._text = v == null ? '' : String(v);
    }

    set innerHTML(v) {
        this.innerHTMLWrites.push(String(v));
    }

    get innerHTML() {
        return this.innerHTMLWrites.join('');
    }

    appendChild(child) {
        this.children.push(child);
        return child;
    }

    addEventListener(type, fn) {
        (this.listeners[type] = this.listeners[type] || []).push(fn);
    }

    click() {
        (this.listeners.click || []).forEach((fn) => fn({ target: this }));
    }

    setAttribute(k, v) { this.attrs[k] = String(v); }
    getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
    hasAttribute(k) { return k in this.attrs; }
    removeAttribute(k) { delete this.attrs[k]; }
    querySelector(sel) { return new FakeEl(sel); }
    querySelectorAll() { return []; }
    closest() { return null; }
}

class FakeText {
    constructor(text) { this.textContent = String(text); }
}

// Runs subscription.js and one page script with the given subscriptions, by
// default one subscription on a plan named `planName`, and returns the DOM stub
// and the page's window.
function loadPage(script, prefix, planName, subs) {
    const byId = new Map();
    const el = (id) => {
        if (!byId.has(id)) byId.set(id, new FakeEl('div', id));
        return byId.get(id);
    };
    el(prefix === 'mcp' ? 'mcp-existing-subs-data' : 'existing-subs-data').textContent = JSON.stringify(subs || [
        { subscriptionId: 'sub-1', subscriptionPlanName: planName, policyName: planName, status: 'ACTIVE' },
    ]);
    const viewBtn = new FakeEl('button');
    viewBtn.dataset.policyName = planName;

    const document = {
        readyState: 'complete',
        getElementById: el,
        querySelector: () => null,
        querySelectorAll: (sel) => (sel.indexOf('view-sub-btn') !== -1 ? [viewBtn] : []),
        createElement: (tag) => new FakeEl(tag),
        createTextNode: (text) => new FakeText(text),
        addEventListener: () => {},
    };
    const window = {
        document,
        location: { reload: () => {} },
        apiPortalApi: { root: (p) => p, csrfToken: () => 't' },
    };
    window.window = window;
    const context = vm.createContext({
        window,
        document,
        apiPortalApi: window.apiPortalApi,
        fetch: async () => ({ ok: false, json: async () => ({}) }),
        setTimeout,
        clearTimeout,
        console,
    });
    for (const file of ['subscription.js', script]) {
        // A file URL as the name, so the test runner counts the script's coverage.
        const abs = path.join(__dirname, file);
        vm.runInContext(fs.readFileSync(abs, 'utf8'), context, { filename: pathToFileURL(abs).href });
    }
    return { el, window, viewBtn, title: el(prefix + 'UnsubTitle') };
}

// The name is the only element in the title, and it carries the name as text.
function assertNameIsText(title, before, name, after, tag) {
    assert.deepStrictEqual(title.innerHTMLWrites, [], 'the title must not be written as HTML');
    assert.strictEqual(title.textContent, before + name + after);
    const elements = title.children.filter((c) => c instanceof FakeEl);
    assert.strictEqual(elements.length, 1);
    assert.strictEqual(elements[0].tagName, tag);
    assert.strictEqual(elements[0].textContent, name);
    assert.deepStrictEqual(elements[0].children, [], 'the name must not contain elements');
}

for (const [script, prefix] of [['api-subscription-plans.js', 'api'], ['mcp-subscription-plans.js', 'mcp']]) {
    test(`${script}: the unsubscribe dialog shows the plan name as text`, () => {
        const page = loadPage(script, prefix, PAYLOAD);
        page.viewBtn.click();
        page.el(prefix + 'ManageUnsubBtn').click();
        assertNameIsText(page.title, 'Unsubscribe from ', PAYLOAD, ' plan?', 'SPAN');
        assert.strictEqual(page.title.children[1].id, prefix + 'UnsubPlanName');
        assert.strictEqual(page.window.__planNameCanary, undefined);
    });

    test(`${script}: the unsubscribe dialog shows a subscription's own name as text`, () => {
        const page = loadPage(script, prefix, 'Gold', [
            { subscriptionId: 'sub-1', subscriptionPlanName: 'Gold', policyName: 'Gold', name: PAYLOAD, status: 'ACTIVE' },
        ]);
        page.viewBtn.click();
        page.el(prefix + 'ManageUnsubBtn').click();
        assertNameIsText(page.title, 'Unsubscribe from ', PAYLOAD, '?', 'SPAN');
        assert.strictEqual(page.window.__planNameCanary, undefined);
    });

    test(`${script}: opening the dialog for another subscription replaces the title`, () => {
        const page = loadPage(script, prefix, 'Gold', [
            { subscriptionId: 'sub-1', subscriptionPlanName: 'Gold', policyName: 'Gold', name: PAYLOAD, status: 'ACTIVE' },
            { subscriptionId: 'sub-2', subscriptionPlanName: 'Silver', policyName: 'Silver', status: 'ACTIVE' },
        ]);
        page.viewBtn.click();
        page.el(prefix + 'ManageUnsubBtn').click();
        page.viewBtn.dataset.policyName = 'Silver';
        page.viewBtn.click();
        page.el(prefix + 'ManageUnsubBtn').click();
        assertNameIsText(page.title, 'Unsubscribe from ', 'Silver', ' plan?', 'SPAN');
    });

    test(`${script}: no HTML sinks remain`, () => {
        const src = fs.readFileSync(path.join(__dirname, script), 'utf8');
        assert.doesNotMatch(src, /\.(innerHTML|outerHTML)\s*=|insertAdjacentHTML\s*\(/);
    });
}
