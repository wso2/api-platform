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

/*
 * The Portal Access Keys panel of Settings. A key is shown once, so the page must
 * show it, must not lose it to a stray click, and must forget it when its dialog is
 * closed. The browser journey (tests/framework/suites/ui) covers the panel against
 * a real portal; this covers the page's own rules.
 *
 * The DOM is a hand-rolled stub, as in oauth2-keys-page.test.js: every id the
 * script asks for exists, and a test reads what the script wrote to it.
 */

const test = require('node:test');
const assert = require('node:assert/strict');

class FakeEl {
    constructor(tag) {
        this.tagName = tag;
        this.value = '';
        this.text = '';
        this.disabled = false;
        this.dataset = {};
        this.style = {};
        this.children = [];
        this.attrs = {};
        this.listeners = {};
    }

    get textContent() { return this.text + this.children.map((c) => c.textContent).join(''); }

    set textContent(value) { this.text = String(value); this.children = []; }

    getAttribute(name) { return Object.prototype.hasOwnProperty.call(this.attrs, name) ? this.attrs[name] : null; }

    setAttribute(name, value) { this.attrs[name] = String(value); }

    appendChild(child) { this.children.push(child); return child; }

    addEventListener(type, handler) { (this.listeners[type] = this.listeners[type] || []).push(handler); }

    querySelector() { return new FakeEl('span'); }

    closest() { return null; }

    focus() {}

    select() {}

    /** Runs the click handlers with this element as the target, and waits for them. */
    async click(target) {
        for (const handler of this.listeners.click || []) await handler.call(this, { target: target || this });
        await settle();
    }

    find(tag) {
        return this.children.flatMap((c) => (c.tagName === tag ? [c] : []).concat(c.find(tag)));
    }
}

/** Lets the requests the script started, and what follows them, finish. */
const settle = () => new Promise((resolve) => setImmediate(resolve));

const OLD_KEY = 'a'.repeat(64);
const NEW_KEY = 'b'.repeat(64);
const key = (id, keyHint) => ({ id, keyHint, createdBy: 'admin', createdAt: '2026-12-01T10:00:00Z', lastUsedAt: null });
const GROUP = {
    id: 'group-1', displayName: 'AI Control Plane', createdBy: 'admin', createdAt: '2026-12-01T10:00:00Z',
    keys: [key('key-1', 'aaaa')],
};

/**
 * Loads the panel with the given keys. `answer(method, path)` returns the portal's
 * answer to each request: { status, body }.
 */
function openPanel({ groups = [], limit = 10, answer = () => ({ status: 500, body: {} }) } = {}) {
    const elements = new Map();
    const el = (id) => {
        if (!elements.has(id)) elements.set(id, new FakeEl('div'));
        return elements.get(id);
    };
    el('cfg-access-keys-data').textContent = JSON.stringify(groups);
    el('cfg-add-access-key-btn').dataset.limit = String(limit);
    const description = new FakeEl('p');

    const page = { el, alerts: [], requests: [], reloads: 0, description };
    global.showAlert = async (message, type) => { page.alerts.push({ message, type }); };
    global.withButtonBusy = async (button, label, work) => work();
    global.window = {
        apiPortalApi: { csrfToken: () => 'csrf', root: (path) => path },
        location: { hash: '', reload: () => { page.reloads += 1; } },
    };
    global.document = {
        hidden: false,
        getElementById: el,
        createElement: (tag) => new FakeEl(tag),
        querySelector: () => description,
        querySelectorAll: (selector) => (selector.includes('.cfg-access-key-row') ? groups.map(() => new FakeEl('tr')) : []),
        addEventListener: () => {},
        execCommand: () => page.legacyCopyWorks,
    };
    page.legacyCopyWorks = true;
    global.fetch = async (path, { method, body }) => {
        page.requests.push({ method, path, body: body && JSON.parse(body) });
        const { status, body: answered } = await answer(method, path);
        const res = {
            status, ok: status >= 200 && status < 300, statusText: String(status),
            json: async () => answered, clone: () => res,
        };
        return res;
    };

    // The script wires itself on load. Its interval would keep the test process alive.
    const realSetInterval = global.setInterval;
    global.setInterval = () => 0;
    try {
        delete require.cache[require.resolve('./settings-access-keys')];
        require('./settings-access-keys');
    } finally {
        global.setInterval = realSetInterval;
    }

    page.shown = (id) => el(id).style.display === 'flex';
    page.openKey = (id) => {
        const row = new FakeEl('tr');
        row.dataset.id = id;
        const target = new FakeEl('td');
        target.closest = (selector) => (selector === '.cfg-access-key-row' ? row : null);
        return el('cfg-access-keys-tbody').click(target);
    };
    page.trashButtons = () => el('cfg-access-key-detail-keys').find('button');
    return page;
}

/** A portal holding GROUP, whose rotation answers with `rotated`. */
const portalWith = (rotated) => (method, path) => {
    if (method === 'GET') return { status: 200, body: GROUP };
    if (path.endsWith('/rotate')) return rotated;
    return { status: 204, body: null };
};
const ROTATED = {
    status: 201,
    body: { ...GROUP, keys: [GROUP.keys[0], key('key-2', 'bbbb')], key: NEW_KEY, keyId: 'key-2' },
};

test('a created key is shown once, and forgotten when its dialog is closed', async () => {
    const page = openPanel({ answer: () => ({ status: 201, body: { ...GROUP, key: OLD_KEY, keyId: 'key-1' } }) });
    page.el('access-key-name').value = '  AI Control Plane  ';
    await page.el('cfg-access-key-modal-save').click();

    assert.deepEqual(page.requests, [{ method: 'POST', path: '/portal-access-keys', body: { displayName: 'AI Control Plane' } }]);
    assert.equal(page.shown('cfg-access-key-created-modal'), true);
    assert.equal(page.el('access-key-value').value, OLD_KEY);
    assert.equal(page.reloads, 0);

    await page.el('cfg-access-key-created-done').click();
    assert.equal(page.el('access-key-value').value, '');
    assert.equal(page.reloads, 1);
});

test('Save creates one key while the first is being shown', async () => {
    const page = openPanel({ answer: () => ({ status: 201, body: { ...GROUP, key: OLD_KEY, keyId: 'key-1' } }) });
    page.el('access-key-name').value = 'AI Control Plane';
    await page.el('cfg-access-key-modal-save').click();
    await page.el('cfg-access-key-modal-save').click();

    assert.equal(page.requests.length, 1);
});

test('Create is off, and says why, once the organization has the most keys it can have', () => {
    const full = openPanel({ groups: [GROUP, { ...GROUP, id: 'group-2' }], limit: 2 });
    assert.equal(full.el('cfg-add-access-key-btn').disabled, true);
    assert.match(full.description.textContent, /reached the limit/);

    const room = openPanel({ groups: [GROUP], limit: 2 });
    assert.equal(room.el('cfg-add-access-key-btn').disabled, false);
    assert.equal(room.description.textContent, '');
});

test('the only key cannot be removed', async () => {
    const page = openPanel({ groups: [GROUP], answer: portalWith(ROTATED) });
    await page.openKey('group-1');

    assert.equal(page.shown('cfg-access-key-detail-modal'), true);
    assert.deepEqual(page.trashButtons().map((b) => b.disabled), [true]);
});

test('a rotated key is shown in the dialog, survives a click outside, and is forgotten on Close', async () => {
    const page = openPanel({ groups: [GROUP], answer: portalWith(ROTATED) });
    await page.openKey('group-1');
    await page.el('cfg-access-key-detail-rotate').click();

    assert.equal(page.el('access-key-rotated-value').value, NEW_KEY);
    assert.equal(page.el('cfg-access-key-detail-issued').style.display, '');
    assert.deepEqual(page.trashButtons().map((b) => b.disabled), [false, false]);

    await page.el('cfg-access-key-detail-modal').click();
    assert.equal(page.shown('cfg-access-key-detail-modal'), true);
    assert.equal(page.el('access-key-rotated-value').value, NEW_KEY);

    await page.el('cfg-access-key-detail-done').click();
    assert.equal(page.shown('cfg-access-key-detail-modal'), false);
    assert.equal(page.el('access-key-rotated-value').value, '');
    await page.openKey('group-1');
    assert.equal(page.el('access-key-rotated-value').value, '');
    assert.equal(page.el('cfg-access-key-detail-issued').style.display, 'none');
});

test('a full Portal Access Key says to remove an old key; any other failure shows its own message', async () => {
    const full = openPanel({
        groups: [GROUP],
        answer: portalWith({ status: 409, body: { code: 'PORTAL_ACCESS_KEY_ROTATION_LIMIT', message: 'server text' } }),
    });
    await full.openKey('group-1');
    await full.el('cfg-access-key-detail-rotate').click();
    assert.deepEqual(full.alerts, [{
        message: 'This Portal Access Key has the most keys it can hold. Remove an old key, then rotate.', type: 'error',
    }]);
    assert.equal(full.el('access-key-rotated-value').value, '');

    const other = openPanel({ groups: [GROUP], answer: portalWith({ status: 500, body: { message: 'server text' } }) });
    await other.openKey('group-1');
    await other.el('cfg-access-key-detail-rotate').click();
    assert.deepEqual(other.alerts, [{ message: 'Rotate failed: server text', type: 'error' }]);
});

test('Remove deletes only the key it was asked for', async () => {
    const two = { ...GROUP, keys: [GROUP.keys[0], key('key-2', 'bbbb')] };
    const page = openPanel({
        groups: [two], answer: (method) => (method === 'GET' ? { status: 200, body: two } : { status: 204, body: null }),
    });
    await page.openKey('group-1');
    await page.trashButtons()[1].click();
    assert.equal(page.el('cfg-rem-access-key-hint-txt').textContent, '••••bbbb');
    await page.el('cfg-rem-access-key-confirm').click();

    assert.deepEqual(page.requests.filter((r) => r.method === 'DELETE').map((r) => r.path),
        ['/portal-access-keys/group-1/keys/key-2']);
});

test('a name is written as text, never as markup', async () => {
    const name = '<img src=x onerror=alert(1)>';
    const named = { ...GROUP, displayName: name };
    const page = openPanel({ groups: [named], answer: () => ({ status: 200, body: named }) });
    await page.openKey('group-1');

    assert.equal(page.el('cfg-access-key-detail-title').textContent, name);
    assert.equal(page.el('cfg-access-key-detail-title').innerHTML, undefined);
});

test('Copied is shown only when the key was copied', async () => {
    const page = openPanel({ answer: () => ({ status: 201, body: { ...GROUP, key: OLD_KEY, keyId: 'key-1' } }) });
    const label = new FakeEl('span');
    label.textContent = 'Copy';
    page.el('cfg-access-key-copy').querySelector = () => label;
    page.el('access-key-name').value = 'AI Control Plane';
    await page.el('cfg-access-key-modal-save').click();

    page.legacyCopyWorks = false;
    await page.el('cfg-access-key-copy').click();
    assert.equal(label.textContent, 'Copy');

    page.legacyCopyWorks = true;
    await page.el('cfg-access-key-copy').click();
    assert.equal(label.textContent, 'Copied');
});

test('an older read of a key that answers last does not replace a newer one', async () => {
    const pending = [];
    const page = openPanel({
        groups: [GROUP],
        answer: (method) => (method === 'GET' ? new Promise((resolve) => pending.push(resolve)) : { status: 204, body: null }),
    });
    await page.openKey('group-1');
    await page.el('cfg-access-key-detail-done').click();
    await page.openKey('group-1');
    assert.equal(pending.length, 2);

    const used = { ...GROUP, keys: [{ ...GROUP.keys[0], lastUsedAt: '2026-12-16T10:00:00Z' }] };
    pending[1]({ status: 200, body: used });
    await settle(); await settle();
    pending[0]({ status: 200, body: GROUP });
    await settle(); await settle();

    const times = page.el('cfg-access-key-detail-keys').find('time').map((t) => t.getAttribute('datetime'));
    assert.deepEqual(times, ['2026-12-01T10:00:00Z', '2026-12-16T10:00:00Z']);
});

test('a rotation answered without its key list still shows the new key, then reads the list', async () => {
    const page = openPanel({
        groups: [GROUP],
        answer: portalWith({ status: 201, body: { id: 'group-1', key: NEW_KEY, keyId: 'key-2' } }),
    });
    await page.openKey('group-1');
    const before = page.requests.filter((r) => r.method === 'GET').length;
    await page.el('cfg-access-key-detail-rotate').click();

    assert.equal(page.el('access-key-rotated-value').value, NEW_KEY);
    assert.equal(page.el('cfg-access-key-detail-issued').style.display, '');
    assert.equal(page.requests.filter((r) => r.method === 'GET').length, before + 1);
});

test('each key row carries its id', async () => {
    const page = openPanel({ groups: [GROUP], answer: portalWith(ROTATED) });
    await page.openKey('group-1');
    assert.deepEqual(page.el('cfg-access-key-detail-keys').find('tr').map((r) => r.dataset.keyId), ['key-1']);
});
