/*
 * Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

/*
 * The subscription dialogs of the API and MCP landing pages, run against a small DOM: subscribe
 * with a name, rename and switch plan in the Manage dialog, and the token, regenerate and suspend
 * actions. Each request can be held open, so a test can close the dialog or open another
 * subscription before it completes, as a user can. The page markup of the dialogs is the default
 * theme's own partial.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { pathToFileURL } = require('node:url');

/* ── A small DOM ───────────────────────────────────────────────────────────── */

const VOID_TAGS = new Set(['input', 'br', 'hr', 'img', 'meta', 'link']);
const kebab = (s) => s.replace(/[A-Z]/g, (c) => '-' + c.toLowerCase());

class FakeText {
    constructor(text) {
        this.nodeType = 3;
        this.parentNode = null;
        this.data = String(text);
    }
    get textContent() { return this.data; }
    set textContent(v) { this.data = String(v); }
    remove() { if (this.parentNode) this.parentNode.removeChild(this); }
}

class FakeElement {
    constructor(doc, tag) {
        this.ownerDocument = doc;
        this.nodeType = 1;
        this.tagName = String(tag).toUpperCase();
        this.childNodes = [];
        this.parentNode = null;
        this.attrs = {};
        this.listeners = [];
        this.observers = [];
        this.hidden = false;
        this.disabled = false;
        this.checked = false;
        this.value = '';
        const el = this;
        this.style = new Proxy({}, {
            set(target, key, value) {
                target[key] = value;
                el.notify();
                return true;
            },
        });
        this.dataset = new Proxy({}, {
            get(_, key) {
                const name = 'data-' + kebab(String(key));
                return name in el.attrs ? el.attrs[name] : undefined;
            },
            set(_, key, value) {
                el.attrs['data-' + kebab(String(key))] = String(value);
                return true;
            },
            deleteProperty(_, key) {
                delete el.attrs['data-' + kebab(String(key))];
                return true;
            },
        });
        this.classList = {
            add: (...names) => this.setClasses((set) => names.forEach((n) => set.add(n))),
            remove: (...names) => this.setClasses((set) => names.forEach((n) => set.delete(n))),
            contains: (name) => this.classSet().has(name),
            toggle: (name, on) => {
                const has = this.classSet().has(name);
                const want = on === undefined ? !has : !!on;
                this.setClasses((set) => (want ? set.add(name) : set.delete(name)));
                return want;
            },
        };
    }

    classSet() { return new Set((this.attrs.class || '').split(/\s+/).filter(Boolean)); }
    setClasses(change) {
        const set = this.classSet();
        change(set);
        this.attrs.class = Array.from(set).join(' ');
    }
    get className() { return this.attrs.class || ''; }
    set className(v) { this.attrs.class = String(v); }
    get id() { return this.attrs.id || ''; }
    set id(v) { this.attrs.id = String(v); }

    // Each style change is reported to the observers, as the style attribute changes.
    notify() {
        this.observers.forEach((o) => queueMicrotask(() => o.callback([{ type: 'attributes', attributeName: 'style' }])));
    }

    get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
    get nextSibling() {
        if (!this.parentNode) return null;
        const siblings = this.parentNode.childNodes;
        return siblings[siblings.indexOf(this) + 1] || null;
    }
    get textContent() { return this.childNodes.map((n) => n.textContent).join(''); }
    set textContent(v) {
        this.childNodes.forEach((n) => { n.parentNode = null; });
        this.childNodes = [];
        if (v !== '' && v != null) this.appendChild(new FakeText(v));
    }
    get innerHTML() { return ''; }
    set innerHTML(html) {
        this.textContent = '';
        parseInto(this, String(html));
    }

    insertBefore(node, ref) {
        if (node.parentNode) node.parentNode.removeChild(node);
        const i = ref ? this.childNodes.indexOf(ref) : -1;
        if (i === -1) this.childNodes.push(node);
        else this.childNodes.splice(i, 0, node);
        node.parentNode = this;
        return node;
    }
    appendChild(node) { return this.insertBefore(node, null); }
    prepend(node) { return this.insertBefore(node, this.childNodes[0] || null); }
    removeChild(node) {
        this.childNodes = this.childNodes.filter((n) => n !== node);
        node.parentNode = null;
        return node;
    }
    remove() { if (this.parentNode) this.parentNode.removeChild(this); }
    contains(node) {
        for (let n = node; n; n = n.parentNode) if (n === this) return true;
        return false;
    }

    setAttribute(name, value) { this.attrs[name] = String(value); }
    getAttribute(name) { return name in this.attrs ? this.attrs[name] : null; }
    hasAttribute(name) { return name in this.attrs; }
    removeAttribute(name) { delete this.attrs[name]; }

    addEventListener(type, fn, capture) {
        this.listeners.push({ type, fn, capture: capture === true || !!(capture && capture.capture) });
    }
    removeEventListener(type, fn, capture) {
        const c = capture === true || !!(capture && capture.capture);
        this.listeners = this.listeners.filter((l) => !(l.type === type && l.fn === fn && l.capture === c));
    }
    // Capture from the document down, then bubble back up, as a browser does.
    dispatchEvent(event) {
        event.target = this;
        const path = [];
        for (let n = this; n; n = n.parentNode) path.push(n);
        const run = (node, capture) => node.listeners
            .filter((l) => l.type === event.type && l.capture === capture)
            .forEach((l) => { if (!event.stopped) l.fn.call(node, event); });
        for (let i = path.length - 1; i > 0 && !event.stopped; i--) run(path[i], true);
        if (!event.stopped) {
            run(this, true);
            run(this, false);
        }
        for (let i = 1; event.bubbles && i < path.length && !event.stopped; i++) run(path[i], false);
        return !event.defaultPrevented;
    }
    click() {
        if (!this.disabled) this.dispatchEvent(makeEvent('click'));
    }
    focus() {
        const doc = this.ownerDocument;
        const previous = doc.activeElement;
        if (previous === this) return;
        doc.activeElement = this;
        if (previous && previous.dispatchEvent) previous.dispatchEvent(makeEvent('blur', { bubbles: false }));
    }
    select() {}

    matches(selector) { return parseSelector(selector).some((chain) => matchesChain(this, chain)); }
    closest(selector) {
        for (let n = this; n && n.nodeType === 1; n = n.parentNode) if (n.matches(selector)) return n;
        return null;
    }
    querySelectorAll(selector) {
        const chains = parseSelector(selector);
        const out = [];
        const walk = (node) => node.children.forEach((child) => {
            if (chains.some((chain) => matchesChain(child, chain))) out.push(child);
            walk(child);
        });
        walk(this);
        return out;
    }
    querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
}

class FakeDocument extends FakeElement {
    constructor() {
        super(null, '#document');
        this.ownerDocument = this;
        this.readyState = 'complete';
        this.body = this.createElement('body');
        this.appendChild(this.body);
        this.activeElement = this.body;
    }
    createElement(tag) { return new FakeElement(this, tag); }
    createTextNode(text) { return new FakeText(text); }
    getElementById(id) { return this.querySelectorAll('*').find((el) => el.id === id) || null; }
    execCommand() { return true; }
}

function makeEvent(type, init) {
    return {
        type,
        bubbles: !init || init.bubbles !== false,
        key: init && init.key,
        defaultPrevented: false,
        stopped: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() { this.stopped = true; },
    };
}

class FakeMutationObserver {
    constructor(callback) { this.callback = callback; }
    observe(el) { el.observers.push(this); }
    disconnect() {}
}

// Builds elements from simple, well-formed markup: tags, attributes and text.
function parseInto(parent, html) {
    const doc = parent.ownerDocument;
    const stack = [parent];
    const re = /<!--[\s\S]*?-->|<\/([a-zA-Z0-9]+)\s*>|<([a-zA-Z0-9]+)((?:\s+[^\s=>]+(?:="[^"]*")?)*)\s*\/?>|([^<]+)/g;
    let m;
    while ((m = re.exec(html))) {
        const top = stack[stack.length - 1];
        if (m[1]) {
            stack.pop();
        } else if (m[2]) {
            const el = doc.createElement(m[2]);
            const attrRe = /([^\s=>]+)(?:="([^"]*)")?/g;
            let a;
            while ((a = attrRe.exec(m[3] || ''))) {
                const [, name, value = ''] = a;
                el.setAttribute(name, value);
                if (name === 'hidden') el.hidden = true;
                if (name === 'disabled') el.disabled = true;
                if (name === 'style') {
                    value.split(';').forEach((decl) => {
                        const [k, v] = decl.split(':').map((s) => s && s.trim());
                        if (k) el.style[k.replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = v;
                    });
                }
            }
            top.appendChild(el);
            if (!VOID_TAGS.has(m[2].toLowerCase())) stack.push(el);
        } else if (m[4] && m[4].trim()) {
            top.appendChild(new FakeText(m[4].replace(/&times;/g, '×')));
        }
    }
}

// Selectors: lists of descendant chains of compounds such as tag#id.class[attr="v"]:checked.
function parseSelector(selector) {
    return selector.split(',').map((alt) => alt.trim().split(/\s+/).map(parseCompound));
}

function parseCompound(text) {
    const c = { classes: [], attrs: [], nots: [] };
    const re = /^([a-zA-Z*][\w-]*)|#([\w-]+)|\.([\w-]+)|\[([\w-]+)(?:([*^]?=)["']?([^"'\]]*)["']?)?\]|:checked|:not\(([^)]*)\)/g;
    let m;
    while ((m = re.exec(text))) {
        if (m[1]) c.tag = m[1].toUpperCase();
        else if (m[2]) c.id = m[2];
        else if (m[3]) c.classes.push(m[3]);
        else if (m[4]) c.attrs.push({ name: m[4], op: m[5], value: m[6] });
        else if (m[7]) c.nots.push(parseCompound(m[7]));
        else c.checked = true;
    }
    return c;
}

function attrValue(el, name) {
    if (name === 'disabled') return el.disabled ? '' : null;
    if (name === 'style') return Object.entries(el.style).map(([k, v]) => k + ':' + v).join(';');
    return el.getAttribute(name);
}

function matchesCompound(el, c) {
    if (el.nodeType !== 1) return false;
    if (c.tag && c.tag !== '*' && el.tagName !== c.tag) return false;
    if (c.id && el.id !== c.id) return false;
    if (c.checked && !el.checked) return false;
    const classes = el.classSet();
    if (!c.classes.every((cls) => classes.has(cls))) return false;
    const attrsMatch = c.attrs.every(({ name, op, value }) => {
        const v = attrValue(el, name);
        if (v === null) return false;
        if (op === '=') return v === value;
        if (op === '*=') return v.indexOf(value) !== -1;
        return true;
    });
    return attrsMatch && !c.nots.some((n) => matchesCompound(el, n));
}

function matchesChain(el, chain) {
    if (!matchesCompound(el, chain[chain.length - 1])) return false;
    let i = chain.length - 2;
    for (let n = el.parentNode; n && i >= 0; n = n.parentNode) {
        if (matchesCompound(n, chain[i])) i--;
    }
    return i < 0;
}

/* ── The landing pages ─────────────────────────────────────────────────────── */

const PARTIALS = path.join(__dirname, '..', 'defaultContent', 'pages');

// The default theme's dialogs, from the token modal to the end of the partial, without the
// template expressions.
function dialogMarkup(kind) {
    const file = kind === 'api'
        ? path.join(PARTIALS, 'api-landing', 'partials', 'api-subscription-plans.hbs')
        : path.join(PARTIALS, 'mcp-landing', 'partials', 'mcp-subscription-plans.hbs');
    const hbs = fs.readFileSync(file, 'utf8');
    return hbs.slice(hbs.indexOf('<div id="' + kind + 'TokenModal"')).replace(/\{\{[\s\S]*?\}\}/g, '');
}

const PLANS = [
    { id: 'gold', name: 'Gold', limit: '100 requests / min' },
    { id: 'silver', name: 'Silver', limit: '10 requests / min' },
];

function planCards(plans) {
    return plans.map((p) => `
        <div class="aov-plan-card" data-policy-name="${p.id}"${p.paid ? ' data-paid' : ''}>
          <div class="aov-plan-ribbon"><div class="aov-plan-ribbon-label">SUBSCRIBED</div></div>
          <span class="aov-plan-name">${p.name}</span>
          <div class="aov-plan-limit">${p.limit || ''}</div>
          <div class="position-relative">
            <button class="subscribe-btn" data-org-id="org-1" data-api-id="api-1" data-plan-id="${p.id}"
              data-plan-name="${p.id}" data-display-name="${p.name}">Subscribe</button>
          </div>
          <div class="aov-plan-error"></div>
        </div>`).join('');
}

function json(status, body) {
    return { ok: status < 400, status, json: async () => body };
}

function deferred() {
    let resolve;
    let reject;
    const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
    return { promise, resolve, reject };
}

// Lets pending promises, microtasks and observers run.
async function flush() {
    for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r));
}

const DEFAULT_SUBS = [
    { subscriptionId: 'sub-1', subscriptionPlanName: 'Gold', policyName: 'gold', status: 'ACTIVE', maskedToken: 'tok1****', createdAt: '2026-01-01' },
    { subscriptionId: 'sub-2', subscriptionPlanName: 'Gold', policyName: 'gold', status: 'ACTIVE', maskedToken: 'tok2****', createdAt: '2026-01-02' },
];

/**
 * Loads a landing page: the plan cards, the default theme's dialogs, subscription.js and the
 * page's script (none with pageScript: null). Requests go to page.respond(url, options), which a
 * test replaces; alerts are recorded in page.alerts.
 */
function loadPage(opts) {
    const o = Object.assign({ kind: 'api', subs: DEFAULT_SUBS, names: true, plans: PLANS, pageScript: undefined, scripts: [], sharedScript: true }, opts);
    const doc = new FakeDocument();
    doc.body.innerHTML = `
      <div class="aov-body-main"></div>
      <section id="subscriptionPlans" data-org-id="org-1" data-subscription-names="${o.names}">
        <div class="container-fluid">
          <div class="container-header">Subscription plans</div>
          ${planCards(o.plans)}
        </div>
      </section>`;
    const data = doc.createElement('script');
    data.id = o.kind === 'mcp' ? 'mcp-existing-subs-data' : 'existing-subs-data';
    data.textContent = JSON.stringify(o.subs);
    doc.body.appendChild(data);
    const dialogs = doc.createElement('div');
    dialogs.innerHTML = dialogMarkup(o.kind);
    dialogs.children.slice().forEach((el) => doc.body.appendChild(el));
    if (o.extraHtml) {
        const extra = doc.createElement('div');
        extra.innerHTML = o.extraHtml;
        extra.children.slice().forEach((el) => doc.body.appendChild(el));
    }

    const page = {
        doc,
        kind: o.kind,
        alerts: [],
        requests: [],
        reloads: 0,
        clipboard: [],
        respond: async () => json(500, {}),
    };
    const win = {
        document: doc,
        console,
        setTimeout,
        clearTimeout,
        queueMicrotask,
        MutationObserver: FakeMutationObserver,
        navigator: { clipboard: { writeText: async (t) => { page.clipboard.push(t); } } },
        location: { reload: () => { page.reloads++; }, search: '', pathname: '/api-portal/default/views/default/api/api-1' },
        URLSearchParams,
        apiPortalApi: { root: (p) => p, csrfToken: () => 'csrf' },
        showAlert: async (message, type) => { page.alerts.push({ message, type }); },
        fetch: (url, options) => {
            page.requests.push({ url, options: options || {} });
            return page.respond(url, options || {});
        },
    };
    win.window = win;
    page.window = vm.createContext(win);
    // sharedScript: false loads a page as a theme that leaves out subscription.js.
    const scripts = (o.sharedScript ? ['subscription.js'] : []).concat(o.scripts);
    const pageScript = o.pageScript === undefined ? o.kind + '-subscription-plans.js' : o.pageScript;
    if (pageScript) scripts.push(pageScript);
    for (const file of scripts) {
        const abs = path.join(__dirname, file);
        vm.runInContext(fs.readFileSync(abs, 'utf8'), page.window, { filename: pathToFileURL(abs).href });
    }
    page.el = (suffix) => doc.getElementById(o.kind + suffix);
    page.modal = page.el('ManageModal');
    page.open = (id) => doc.querySelector(`.sub-list-manage[data-subscription-id="${id}"]`).click();
    // Closing is its own user action: the dialog's observers run before anything else happens.
    page.close = async () => {
        page.el('ManageClose').click();
        await flush();
    };
    page.title = () => page.el('ManagePlanName').textContent;
    page.token = () => page.el('ManageTokenVal').textContent;
    page.rowLabel = (id) => doc.querySelector(`#subscriptionList tr[data-subscription-id="${id}"] .sub-table-name`).textContent;
    page.sub = (id) => page.window.existingSubscriptions.find((s) => s.subscriptionId === id);
    page.key = (el, key) => el.dispatchEvent(makeEvent('keydown', { key }));
    return page;
}

/* ── Manage dialog actions, on both pages ──────────────────────────────────── */

for (const kind of ['api', 'mcp']) {
    test(`${kind}: revealing the token shows it, and hides it again`, async () => {
        const page = loadPage({ kind });
        page.respond = async () => json(200, { subscriptionToken: 'full-token-1' });
        page.open('sub-1');
        const masked = page.token();
        page.el('ManageRevealBtn').click();
        await flush();
        assert.strictEqual(page.token(), 'full-token-1');
        page.el('ManageRevealBtn').click();
        assert.strictEqual(page.token(), masked);
    });

    test(`${kind}: a token that arrives after the dialog moved on is not shown`, async () => {
        const page = loadPage({ kind });
        const pending = deferred();
        page.respond = () => pending.promise;
        page.open('sub-1');
        page.el('ManageRevealBtn').click();
        await page.close();
        page.open('sub-2');
        const masked = page.token();
        pending.resolve(json(200, { subscriptionToken: 'full-token-1' }));
        await flush();
        assert.strictEqual(page.title(), 'Gold');
        assert.strictEqual(page.token(), masked);
    });

    test(`${kind}: a regenerated token is shown in the dialog it was asked from`, async () => {
        const page = loadPage({ kind });
        page.respond = async () => json(200, { subscriptionToken: 'new-token-abcd' });
        page.open('sub-1');
        page.el('ManageRegenerateBtn').click();
        page.el('RegenerateConfirmBtn').click();
        await flush();
        assert.strictEqual(page.requests[0].url, '/subscriptions/sub-1/regenerate-token');
        assert.strictEqual(page.token(), 'new-token-abcd');
        assert.match(page.alerts[0].message, /Copy your new token/);
        assert.strictEqual(page.rowLabel('sub-1'), 'Gold');
    });

    test(`${kind}: a token regenerated after the dialog moved on is not shown in it`, async () => {
        const page = loadPage({ kind });
        const pending = deferred();
        page.respond = () => pending.promise;
        page.open('sub-1');
        page.el('ManageRegenerateBtn').click();
        page.el('RegenerateConfirmBtn').click();
        await page.close();
        page.open('sub-2');
        const masked = page.token();
        pending.resolve(json(200, { subscriptionToken: 'new-token-abcd' }));
        await flush();
        assert.strictEqual(page.token(), masked);
        assert.match(page.alerts[0].message, /Open the subscription's Manage dialog/);
        assert.strictEqual(page.window.__tokenMeta['sub-1'].maskedToken, 'new-****abcd');
    });

    test(`${kind}: confirming an unsubscribe after the dialog closed sends nothing`, async () => {
        const page = loadPage({ kind });
        page.open('sub-1');
        page.el('ManageUnsubBtn').click();
        assert.strictEqual(page.el('UnsubDialog').style.display, 'flex');
        await page.close();
        page.el('UnsubConfirmBtn').click();
        await flush();
        assert.strictEqual(page.requests.length, 0);
    });

    test(`${kind}: suspending updates the dialog that is still open`, async () => {
        const page = loadPage({ kind });
        page.respond = async () => json(200, {});
        page.open('sub-1');
        page.el('ManageSuspendBtn').click();
        await flush();
        assert.deepStrictEqual(JSON.parse(page.requests[0].options.body), { status: 'INACTIVE' });
        assert.strictEqual(page.el('ManageStatusBadge').textContent, 'Suspended');
        assert.strictEqual(page.sub('sub-1').status, 'INACTIVE');
    });

    test(`${kind}: a suspend that completes after the dialog moved on leaves it alone`, async () => {
        const page = loadPage({ kind });
        const pending = deferred();
        page.respond = () => pending.promise;
        page.open('sub-1');
        page.el('ManageSuspendBtn').click();
        await page.close();
        page.open('sub-2');
        pending.resolve(json(200, {}));
        await flush();
        assert.strictEqual(page.sub('sub-1').status, 'INACTIVE');
        assert.strictEqual(page.el('ManageStatusBadge').textContent, 'Active');
    });

    test(`${kind}: a suspend that completes after the dialog reopened on the same subscription updates it`, async () => {
        const page = loadPage({ kind });
        const pending = deferred();
        page.respond = () => pending.promise;
        page.open('sub-1');
        page.el('ManageSuspendBtn').click();
        await page.close();
        page.open('sub-1');
        pending.resolve(json(200, {}));
        await flush();
        assert.strictEqual(page.el('ManageStatusBadge').textContent, 'Suspended');
        page.respond = async () => json(200, {});
        page.el('ManageSuspendBtn').click();
        await flush();
        assert.deepStrictEqual(JSON.parse(page.requests[1].options.body), { status: 'ACTIVE' }, 'the button resumes, not suspends again');
        assert.strictEqual(page.sub('sub-1').status, 'ACTIVE');
    });

    test(`${kind}: a failed suspend is reported`, async () => {
        const page = loadPage({ kind });
        page.respond = async () => json(409, { description: 'Paid plan' });
        page.open('sub-1');
        page.el('ManageSuspendBtn').click();
        await flush();
        page.respond = async () => { throw new Error('offline'); };
        page.el('ManageSuspendBtn').click();
        await flush();
        assert.deepStrictEqual(page.alerts.map((a) => a.message), ['Failed to update subscription: Paid plan', 'Error: offline']);
        assert.strictEqual(page.sub('sub-1').status, 'ACTIVE');
    });

    test(`${kind}: renaming in the dialog updates its title and the list`, async () => {
        const page = loadPage({ kind });
        page.respond = async (url, options) => json(200, { name: JSON.parse(options.body).name });
        page.open('sub-1');
        page.modal.querySelector('.sub-rename-btn').click();
        const input = page.modal.querySelector('.sub-title-input');
        input.value = 'Production';
        page.key(input, 'Enter');
        await flush();
        assert.strictEqual(page.requests[0].options.method, 'PUT');
        assert.strictEqual(page.title(), 'Production');
        assert.strictEqual(page.rowLabel('sub-1'), 'Production');
        assert.strictEqual(page.modal.querySelector('.sub-title-editor').hidden, true);
    });

    test(`${kind}: a rename that completes after the dialog moved on only updates the list`, async () => {
        const page = loadPage({ kind });
        const pending = deferred();
        page.respond = () => pending.promise;
        page.open('sub-1');
        page.modal.querySelector('.sub-rename-btn').click();
        const input = page.modal.querySelector('.sub-title-input');
        input.value = 'Production';
        page.key(input, 'Enter');
        await page.close();
        await flush();
        assert.strictEqual(page.modal.querySelector('.sub-title-editor').hidden, true, 'closing drops the edit');
        page.open('sub-2');
        pending.resolve(json(200, { name: 'Production' }));
        await flush();
        assert.strictEqual(page.title(), 'Gold');
        assert.strictEqual(page.rowLabel('sub-1'), 'Production');
    });
}

/* ── Renaming in place ─────────────────────────────────────────────────────── */

function startRename(page, id) {
    page.open(id);
    page.modal.querySelector('.sub-rename-btn').click();
    return page.modal.querySelector('.sub-title-input');
}

test('rename: Escape, the cross and an unchanged name cancel without a request', async () => {
    const page = loadPage({});
    const editor = () => page.modal.querySelector('.sub-title-editor');
    const cancel = page.modal.querySelectorAll('.sub-title-editor .sub-rename-btn')[1];

    let input = startRename(page, 'sub-1');
    assert.strictEqual(editor().hidden, false);
    input.value = 'Something';
    page.key(input, 'Escape');
    assert.strictEqual(editor().hidden, true);

    startRename(page, 'sub-1');
    cancel.dispatchEvent(makeEvent('mousedown'));
    cancel.click();
    assert.strictEqual(editor().hidden, true);

    input = startRename(page, 'sub-1');
    input.value = '  ';
    page.key(input, 'Enter');
    assert.strictEqual(editor().hidden, true);
    assert.strictEqual(page.requests.length, 0);
});

test('rename: the save button and leaving the field save', async () => {
    const page = loadPage({});
    page.respond = async (url, options) => json(200, { name: JSON.parse(options.body).name });
    const save = page.modal.querySelector('.sub-rename-btn--save');

    let input = startRename(page, 'sub-1');
    input.value = 'Staging';
    save.click();
    await flush();
    assert.strictEqual(page.title(), 'Staging');

    input = startRename(page, 'sub-1');
    input.value = 'QA';
    input.dispatchEvent(makeEvent('blur', { bubbles: false }));
    await flush();
    assert.strictEqual(page.title(), 'QA');
    assert.strictEqual(page.requests.length, 2);
});

test('rename: closing the dialog while the field has focus cancels the edit', async () => {
    const page = loadPage({});
    const input = startRename(page, 'sub-1');
    input.value = 'Unsaved';
    page.el('ManageClose').dispatchEvent(makeEvent('mousedown'));
    input.dispatchEvent(makeEvent('blur', { bubbles: false }));
    await page.close();
    await flush();
    assert.strictEqual(page.requests.length, 0);
    assert.strictEqual(page.modal.querySelector('.sub-title-editor').hidden, true);
});

test('rename: a failed save keeps the field open, and clearing a name sends null', async () => {
    const page = loadPage({ subs: [Object.assign({}, DEFAULT_SUBS[0], { name: 'Old' })] });
    page.respond = async () => json(400, { description: 'Name too long' });
    const input = startRename(page, 'sub-1');
    input.value = 'New';
    page.key(input, 'Enter');
    await flush();
    assert.strictEqual(page.modal.querySelector('.sub-title-editor').hidden, false);
    assert.ok(page.doc.activeElement === input, 'the field keeps focus');
    assert.deepStrictEqual(page.alerts, [{ message: 'Failed to rename subscription: Name too long', type: 'error' }]);

    page.respond = async () => json(200, { name: null });
    input.value = '';
    page.key(input, 'Enter');
    await flush();
    assert.strictEqual(JSON.parse(page.requests[1].options.body).name, null);
    assert.strictEqual(page.title(), 'Gold');
});

test('rename: a save that fails after the dialog moved on leaves it alone', async () => {
    const page = loadPage({});
    const pending = deferred();
    page.respond = () => pending.promise;
    const input = startRename(page, 'sub-1');
    input.value = 'New';
    page.key(input, 'Enter');
    await page.close();
    page.open('sub-2');
    const closeBtn = page.el('ManageClose');
    closeBtn.focus();
    pending.reject(new Error('offline'));
    await flush();
    assert.deepStrictEqual(page.alerts, [{ message: 'Error: offline', type: 'error' }]);
    assert.ok(page.doc.activeElement === closeBtn, 'focus stays where the user put it');
    assert.strictEqual(page.modal.querySelector('.sub-title-editor').hidden, true);
});

test('rename: the pencil does nothing when the dialog shows no subscription', async () => {
    const page = loadPage({});
    page.open('sub-1');
    await page.close();
    page.modal.querySelector('.sub-rename-btn').click();
    assert.strictEqual(page.modal.querySelector('.sub-title-editor').hidden, true);
});

test('rename: a theme without names gets no rename control', () => {
    const page = loadPage({ names: false });
    page.open('sub-1');
    assert.strictEqual(page.modal.querySelector('.sub-rename-btn'), null);
});

/* ── Switch plan ───────────────────────────────────────────────────────────── */

function openPicker(page, id) {
    page.open(id);
    page.modal.querySelector('.sub-manage-action-btn').click();
    return page.modal.querySelector('.sub-plan-picker');
}

test('switch plan: offers the other free plans and moves the subscription', async () => {
    const page = loadPage({});
    page.respond = async () => json(200, { subscriptionPlanName: 'Silver' });
    const picker = openPicker(page, 'sub-1');
    assert.strictEqual(picker.hidden, false);
    const radios = picker.querySelectorAll('input');
    assert.deepStrictEqual(radios.map((r) => [r._plan.value, r.disabled, r.checked]), [['gold', true, false], ['silver', false, true]]);
    assert.deepStrictEqual(picker.querySelectorAll('.sub-plan-option-detail').map((d) => d.textContent), ['100 requests / min', '10 requests / min']);

    picker.querySelector('.dp-btn--primary').click();
    await flush();
    assert.deepStrictEqual(JSON.parse(page.requests[0].options.body), { planId: 'silver' });
    assert.strictEqual(picker.hidden, true);
    assert.strictEqual(page.sub('sub-1').policyName, 'silver');
    assert.strictEqual(page.window.__tokenMeta['sub-1'].subscriptionPlanName, 'Silver');
    assert.strictEqual(page.title(), 'Silver');
});

test('switch plan: a refused or unreachable switch shows its error in the picker', async () => {
    const page = loadPage({});
    const picker = openPicker(page, 'sub-1');
    const confirm = picker.querySelector('.dp-btn--primary');
    const error = picker.querySelector('.sub-plan-picker-error');

    page.respond = async () => json(409, { description: 'Plan is full' });
    confirm.click();
    await flush();
    assert.strictEqual(error.hidden, false);
    assert.strictEqual(error.textContent, 'Failed to switch plan: Plan is full');

    page.respond = async () => { throw new Error('offline'); };
    confirm.click();
    await flush();
    assert.strictEqual(error.textContent, 'Could not reach the server. Try again.');
    assert.strictEqual(picker.hidden, false);
    assert.strictEqual(page.sub('sub-1').policyName, 'gold');
});

test('switch plan: a switch that fails after the dialog closed is reported as an alert', async () => {
    const page = loadPage({});
    const pending = deferred();
    page.respond = () => pending.promise;
    const picker = openPicker(page, 'sub-1');
    picker.querySelector('.dp-btn--primary').click();
    await page.close();
    await flush();
    assert.strictEqual(picker.hidden, true, 'closing the dialog leaves the picker');
    pending.resolve(json(500, {}));
    await flush();
    assert.deepStrictEqual(page.alerts, [{ message: 'Failed to switch plan: Unknown error', type: 'error' }]);
});

test('switch plan: Back and Escape return to the dialog, but not while a switch is pending', async () => {
    const page = loadPage({});
    let picker = openPicker(page, 'sub-1');
    picker.querySelector('.dp-btn--outline').click();
    assert.strictEqual(picker.hidden, true);

    picker = openPicker(page, 'sub-1');
    page.key(picker, 'Escape');
    assert.strictEqual(picker.hidden, true);

    const pending = deferred();
    page.respond = () => pending.promise;
    picker = openPicker(page, 'sub-1');
    picker.querySelector('.dp-btn--primary').click();
    page.key(picker, 'Escape');
    assert.strictEqual(picker.hidden, false);
    pending.resolve(json(200, {}));
    await flush();
    assert.strictEqual(picker.hidden, true);
    assert.strictEqual(page.sub('sub-1').subscriptionPlanName, 'Silver');
});

test('switch plan: hidden for a paid subscription', async () => {
    const plans = PLANS.concat([{ id: 'platinum', name: 'Platinum', paid: true }]);
    const page = loadPage({ plans, subs: [Object.assign({}, DEFAULT_SUBS[0], { policyName: 'platinum', subscriptionPlanName: 'Platinum' })] });
    page.open('sub-1');
    await flush();
    assert.strictEqual(page.modal.querySelector('.sub-manage-extra').style.display, 'none');
});

/* ── Subscribe with a name ─────────────────────────────────────────────────── */

function subscribeButton(page, plan) {
    return page.doc.querySelector(`.aov-plan-card[data-policy-name="${plan}"] .subscribe-btn`);
}

test('subscribe: the name dialog suggests the next free name, and Enter subscribes with it', async () => {
    const page = loadPage({});
    page.respond = async (url, options) => json(201, Object.assign({ subscriptionId: 'sub-3', subscriptionToken: 'tok-3' }, JSON.parse(options.body)));
    const done = page.window.handlePlanSubscription(subscribeButton(page, 'gold'));
    await flush();
    const field = page.doc.querySelector('.sub-form-field');
    assert.strictEqual(field.value, 'Gold 3');
    assert.match(page.doc.querySelector('.sub-form-dialog .mc-unsub-desc').textContent, /already have 2 subscriptions/);
    page.key(field, 'Enter');
    await flush();
    assert.strictEqual(page.el('TokenValue').textContent, 'tok-3');
    page.el('TokenModalDone').click();
    await done;
    assert.deepStrictEqual(JSON.parse(page.requests[0].options.body), { artifactId: 'api-1', subscriptionPlanId: 'gold', name: 'Gold 3' });
    assert.strictEqual(page.doc.querySelector('.sub-form-overlay'), null);
});

test('subscribe: Escape, Cancel or the backdrop cancel without a request', async () => {
    const page = loadPage({});
    const btn = subscribeButton(page, 'silver');
    for (const dismiss of [
        () => page.key(page.doc.querySelector('.sub-form-field'), 'Escape'),
        () => page.doc.querySelector('.sub-form-dialog .dp-btn--outline').click(),
        () => page.doc.querySelector('.sub-form-overlay').click(),
    ]) {
        btn.classList.add('aov-btn-loading');
        const done = page.window.handlePlanSubscription(btn);
        await flush();
        assert.match(page.doc.querySelector('.sub-form-dialog .mc-unsub-desc').textContent, /helps you tell/);
        dismiss();
        await done;
        assert.strictEqual(btn.classList.contains('aov-btn-loading'), false);
    }
    assert.strictEqual(page.requests.length, 0);
});

test('subscribe: the confirm button subscribes, and a cleared name sends none', async () => {
    const page = loadPage({ subs: [] });
    page.respond = async () => json(201, { subscriptionId: 'sub-9', subscriptionToken: 'tok-9' });
    const done = page.window.handlePlanSubscription(subscribeButton(page, 'gold'));
    await flush();
    page.doc.querySelector('.sub-form-field').value = '   ';
    page.doc.querySelector('.sub-form-dialog .dp-btn--primary').click();
    await flush();
    page.el('TokenModalDone').click();
    await done;
    assert.deepStrictEqual(JSON.parse(page.requests[0].options.body), { artifactId: 'api-1', subscriptionPlanId: 'gold' });
});

test('subscribe: a theme without names asks for none', async () => {
    const page = loadPage({ names: false });
    assert.strictEqual(await page.window.askSubscriptionName(subscribeButton(page, 'gold')), null);
});

/* ── Refreshing the landing page without the page script ───────────────────── */

test('refresh: the landing page redraws its subscriptions with their names', async () => {
    const page = loadPage({ pageScript: null, subs: [] });
    page.doc.querySelector('#subscriptionPlans').appendChild(subscribeButton(page, 'gold'));
    page.respond = async () => json(200, {
        list: [{ subscriptionId: 'sub-5', subscriptionPlanName: 'gold', name: 'Prod', status: 'ACTIVE', maskedToken: 'tok5****' }],
    });
    await page.window.refreshLandingPageSubscriptions();
    assert.deepStrictEqual(page.requests.map((r) => r.url), ['/subscriptions?artifactId=api-1&limit=100&offset=0']);
    assert.deepStrictEqual(page.window.existingSubscriptions[0].name, 'Prod');
    const card = page.doc.querySelector('.aov-plan-card[data-policy-name="gold"]');
    assert.strictEqual(card.classList.contains('aov-plan-card--subscribed'), true);
    assert.strictEqual(page.reloads, 0);
});

test('refresh: a redrawn subscription keeps its plan ID, so a plan named apart from its ID keeps its ribbon', async () => {
    const page = loadPage({ pageScript: null, subs: [] });
    page.doc.querySelector('#subscriptionPlans').appendChild(subscribeButton(page, 'gold'));
    page.respond = async () => json(200, {
        list: [{ subscriptionId: 'sub-5', subscriptionPlanId: 'gold', subscriptionPlanName: 'Gold Tier', status: 'ACTIVE', maskedToken: 'tok5****' }],
    });
    await page.window.refreshLandingPageSubscriptions();
    assert.strictEqual(page.window.existingSubscriptions[0].policyName, 'gold');
    assert.strictEqual(page.window.__tokenMeta['sub-5'].policyName, 'gold');
    const card = page.doc.querySelector('.aov-plan-card[data-policy-name="gold"]');
    assert.strictEqual(card.classList.contains('aov-plan-card--subscribed'), true);
});

// The list endpoint serves one page at a time, as toPaginatedList does: `total` across every
// page, at most `limit` items from `offset`.
function pagedSubscriptions(count) {
    const all = Array.from({ length: count }, (_, i) => ({
        subscriptionId: 'sub-' + (i + 1), subscriptionPlanId: 'gold', subscriptionPlanName: 'gold',
        name: 'App ' + (i + 1), status: 'ACTIVE', maskedToken: 'tok' + (i + 1) + '****',
    }));
    return async (url) => {
        const q = new URL(url, 'http://portal').searchParams;
        const limit = Number(q.get('limit') || 20);
        const offset = Number(q.get('offset') || 0);
        const list = all.slice(offset, offset + limit);
        return json(200, { count: list.length, list, pagination: { limit, offset, total: all.length } });
    };
}

test('refresh: every page of subscriptions is read, so none past the first page drops from view', async () => {
    const page = loadPage({ pageScript: null, subs: [] });
    page.doc.querySelector('#subscriptionPlans').appendChild(subscribeButton(page, 'gold'));
    page.respond = pagedSubscriptions(205);
    await page.window.refreshLandingPageSubscriptions();
    assert.deepStrictEqual(page.requests.map((r) => r.url), [
        '/subscriptions?artifactId=api-1&limit=100&offset=0',
        '/subscriptions?artifactId=api-1&limit=100&offset=99',
        '/subscriptions?artifactId=api-1&limit=100&offset=198',
    ]);
    assert.strictEqual(page.window.existingSubscriptions.length, 205);
    assert.strictEqual(page.window.existingSubscriptions[204].name, 'App 205');
    assert.strictEqual(page.window.__tokenMeta['sub-205'].maskedToken, 'tok205****');
    assert.strictEqual(page.doc.querySelectorAll('#subscriptionPlans .existing-subscriptions tbody tr').length, 205);
    assert.strictEqual(page.reloads, 0);
});

test('refresh: the redrawn table names each subscription, so two on one plan can be told apart', async () => {
    const page = loadPage({ pageScript: null, subs: [] });
    page.doc.querySelector('#subscriptionPlans').appendChild(subscribeButton(page, 'gold'));
    page.respond = async () => json(200, {
        list: [
            { subscriptionId: 'sub-1', subscriptionPlanId: 'gold', subscriptionPlanName: 'Gold', name: 'Mobile app', status: 'ACTIVE' },
            { subscriptionId: 'sub-2', subscriptionPlanId: 'gold', subscriptionPlanName: 'Gold', status: 'INACTIVE' },
        ],
        pagination: { limit: 100, offset: 0, total: 2 },
    });
    await page.window.refreshLandingPageSubscriptions();
    const table = page.doc.querySelector('#subscriptionPlans .existing-subscriptions table');
    assert.deepStrictEqual(Array.from(table.querySelectorAll('thead th'), (th) => th.textContent), ['Plan', 'Name', 'Status', 'Actions']);
    assert.deepStrictEqual(Array.from(table.querySelectorAll('tbody tr'), (tr) => [tr.children[0].textContent, tr.children[1].textContent]),
        [['Gold', 'Mobile app'], ['Gold', '\u2014']]);
});

test('refresh: a subscription deleted between two pages starts the read over, so no surviving row is skipped', async () => {
    const page = loadPage({ pageScript: null, subs: [] });
    page.doc.querySelector('#subscriptionPlans').appendChild(subscribeButton(page, 'gold'));
    let all = Array.from({ length: 101 }, (_, i) => ({
        subscriptionId: 'sub-' + (i + 1), subscriptionPlanId: 'gold', subscriptionPlanName: 'gold', status: 'ACTIVE',
    }));
    page.respond = async (url) => {
        const offset = Number(new URL(url, 'http://portal').searchParams.get('offset'));
        // Another tab deletes the first subscription once the first page has been served.
        if (offset === 99 && all[0].subscriptionId === 'sub-1') all = all.slice(1);
        const list = all.slice(offset, offset + 100);
        return json(200, { count: list.length, list, pagination: { limit: 100, offset, total: all.length } });
    };
    await page.window.refreshLandingPageSubscriptions();
    assert.deepStrictEqual(page.requests.map((r) => r.url), [
        '/subscriptions?artifactId=api-1&limit=100&offset=0',
        '/subscriptions?artifactId=api-1&limit=100&offset=99',
        '/subscriptions?artifactId=api-1&limit=100&offset=0',
    ]);
    const ids = page.window.existingSubscriptions.map((s) => s.subscriptionId);
    assert.strictEqual(ids.length, 100);
    assert.strictEqual(ids.includes('sub-1'), false);
    assert.strictEqual(ids.includes('sub-101'), true);
    assert.strictEqual(page.reloads, 0);
});

test('refresh: a subscription removed and another added between two pages starts the read over, though the count is unchanged', async () => {
    const page = loadPage({ pageScript: null, subs: [] });
    page.doc.querySelector('#subscriptionPlans').appendChild(subscribeButton(page, 'gold'));
    const sub = (n) => ({ subscriptionId: 'sub-' + n, subscriptionPlanId: 'gold', subscriptionPlanName: 'gold', status: 'ACTIVE' });
    let all = Array.from({ length: 101 }, (_, i) => sub(i + 1));
    page.respond = async (url) => {
        const offset = Number(new URL(url, 'http://portal').searchParams.get('offset'));
        // Another tab deletes the first subscription and creates sub-102 once the first page has been served.
        if (offset === 99 && all[0].subscriptionId === 'sub-1') all = all.slice(1).concat([sub(102)]);
        const list = all.slice(offset, offset + 100);
        return json(200, { count: list.length, list, pagination: { limit: 100, offset, total: all.length } });
    };
    await page.window.refreshLandingPageSubscriptions();
    assert.deepStrictEqual(page.requests.map((r) => r.url), [
        '/subscriptions?artifactId=api-1&limit=100&offset=0',
        '/subscriptions?artifactId=api-1&limit=100&offset=99',
        '/subscriptions?artifactId=api-1&limit=100&offset=0',
        '/subscriptions?artifactId=api-1&limit=100&offset=99',
    ]);
    const ids = page.window.existingSubscriptions.map((s) => s.subscriptionId);
    // Copied out of the page's realm so deepStrictEqual compares the values, not the prototypes.
    assert.deepStrictEqual(Array.from(ids), Array.from({ length: 101 }, (_, i) => 'sub-' + (i + 2)));
    assert.strictEqual(page.reloads, 0);
});

test('refresh: subscriptions that keep changing while read reload the page after three tries', async () => {
    const page = loadPage({ pageScript: null, subs: [] });
    page.doc.querySelector('#subscriptionPlans').appendChild(subscribeButton(page, 'gold'));
    let count = 150;
    page.respond = async (url) => {
        const offset = Number(new URL(url, 'http://portal').searchParams.get('offset'));
        if (offset === 99) count += 1; // one more subscription arrives before every second page
        const list = Array.from({ length: Math.max(0, Math.min(100, count - offset)) }, (_, i) => ({
            subscriptionId: 'sub-' + (offset + i + 1), subscriptionPlanId: 'gold', subscriptionPlanName: 'gold', status: 'ACTIVE',
        }));
        return json(200, { count: list.length, list, pagination: { limit: 100, offset, total: count } });
    };
    await page.window.refreshLandingPageSubscriptions();
    assert.strictEqual(page.requests.length, 6);
    assert.strictEqual(page.reloads, 1);
});

test('refresh: a page that fails reloads instead of showing part of the list', async () => {
    const page = loadPage({ pageScript: null, subs: [] });
    page.doc.querySelector('#subscriptionPlans').appendChild(subscribeButton(page, 'gold'));
    const pages = pagedSubscriptions(150);
    page.respond = async (url) => (url.endsWith('offset=99') ? json(500, {}) : pages(url));
    await page.window.refreshLandingPageSubscriptions();
    assert.strictEqual(page.requests.length, 2);
    assert.strictEqual(page.reloads, 1);
});

/* ── Buying a paid plan ─────────────────────────────────────────────────────── */

// A paid plan card and the plan-checkout partial's dialogs, without the template expressions.
function paidCheckoutMarkup() {
    const hbs = fs.readFileSync(path.join(__dirname, '..', 'defaultContent', 'partials', 'plan-checkout.hbs'), 'utf8');
    const dialogs = hbs.slice(hbs.indexOf('<div id="paidSubscribeModal"'), hbs.indexOf('<script')).replace(/\{\{[\s\S]*?\}\}/g, '');
    return `
      <div class="aov-plan-card" data-policy-name="platinum" data-paid data-billing-period="MONTH" data-flat-fee>
        <span class="aov-plan-name">Platinum</span>
        <span class="aov-plan-price-amount">$10.00</span>
        <button class="paid-subscribe-btn" data-api-id="api-1" data-plan-id="platinum" data-display-name="Platinum">Subscribe</button>
      </div>
      ${dialogs}`;
}

const EARLIER_PAID = 'Your earlier payment for the Platinum plan went through, and its subscription is ready. '
    + 'Subscribe again to add another subscription.';

test('paid checkout: an earlier payment that went through is shown, and the page reloads to show its subscription', async () => {
    const page = loadPage({ pageScript: null, scripts: ['plan-checkout.js'], extraHtml: paidCheckoutMarkup() });
    page.respond = async () => json(409, { code: 'EARLIER_CHECKOUT_PAID', message: EARLIER_PAID });
    page.doc.querySelector('.paid-subscribe-btn').click();
    assert.strictEqual(page.doc.getElementById('paidSubscribeModal').style.display, 'flex');
    page.doc.getElementById('paidSubscribeContinue').click();
    await flush();
    assert.deepStrictEqual(page.requests.map((r) => [r.url, r.options.method]), [['/checkout-sessions', 'POST']]);
    assert.deepStrictEqual(page.alerts, [{ message: EARLIER_PAID, type: 'success' }]);
    assert.strictEqual(page.reloads, 1);
    assert.strictEqual(page.doc.getElementById('paidSubscribeModal').style.display, 'none');
    assert.strictEqual(page.doc.getElementById('checkoutPayModal').style.display, 'none');
});

test('paid checkout: any other refusal is shown as an error, without a reload', async () => {
    const page = loadPage({ pageScript: null, scripts: ['plan-checkout.js'], extraHtml: paidCheckoutMarkup() });
    page.respond = async () => json(409, { code: 'CONFLICT', message: 'A checkout for this API is being started. Try again in a moment.' });
    page.doc.querySelector('.paid-subscribe-btn').click();
    page.doc.getElementById('paidSubscribeContinue').click();
    await flush();
    assert.deepStrictEqual(page.alerts, [{
        message: 'Checkout could not be started: A checkout for this API is being started. Try again in a moment.', type: 'error',
    }]);
    assert.strictEqual(page.reloads, 0);
});

/* ── The subscription dialog of other pages ────────────────────────────────── */

test('subscription dialog: without subscription.js, it still lists the first page', async () => {
    // A theme page that loads the dialog's script alone.
    const page = loadPage({ pageScript: null, sharedScript: false, scripts: ['subscription-modal.js'], subs: [] });
    assert.strictEqual(typeof page.window.fetchAllSubscriptions, 'undefined');
    page.doc.body.innerHTML = `
      <div id="planModal-api-1" class="modal custom-modal" data-org-id="org-1">
        <div class="subscription-plans-body"></div>
        <div id="subscriptionContent-api-1"></div>
      </div>`;
    page.respond = async () => json(200, { list: [{ subscriptionId: 's-1', subscriptionPlanName: 'Gold', name: 'Prod', status: 'ACTIVE', maskedToken: 'a****' }] });
    await page.window.prepareSubscriptionModal('planModal-api-1');
    assert.deepStrictEqual(page.requests.map((r) => r.url), ['/subscriptions?artifactId=api-1']);
    const rows = page.doc.querySelectorAll('#subscriptionContent-api-1 tbody tr');
    assert.deepStrictEqual(rows.map((r) => r.children[1].textContent), ['Prod']);
});

test('subscription dialog: lists subscriptions from every page', async () => {
    const page = loadPage({ pageScript: null, scripts: ['subscription-modal.js'], subs: [] });
    page.doc.body.innerHTML = `
      <div id="planModal-api-1" class="modal custom-modal" data-org-id="org-1">
        <div class="subscription-plans-body"></div>
        <div id="subscriptionContent-api-1"></div>
      </div>`;
    page.respond = pagedSubscriptions(101);
    await page.window.prepareSubscriptionModal('planModal-api-1');
    assert.deepStrictEqual(page.requests.map((r) => r.url), [
        '/subscriptions?artifactId=api-1&limit=100&offset=0',
        '/subscriptions?artifactId=api-1&limit=100&offset=99',
    ]);
    const rows = page.doc.querySelectorAll('#subscriptionContent-api-1 tbody tr');
    assert.strictEqual(rows.length, 101);
    assert.strictEqual(rows[100].children[1].textContent, 'App 101');
    assert.strictEqual(page.window.existingSubscriptions.length, 101);
});

test('subscription dialog: lists each subscription with its name', async () => {
    const page = loadPage({ pageScript: null, scripts: ['subscription-modal.js'], subs: [] });
    page.doc.body.innerHTML = `
      <div id="planModal-api-1" class="modal custom-modal" data-org-id="org-1">
        <div class="subscription-plans-body"></div>
        <div id="subscriptionContent-api-1"></div>
      </div>`;
    page.respond = async () => json(200, {
        list: [
            { subscriptionId: 's-1', subscriptionPlanName: 'Gold', name: 'Prod', status: 'ACTIVE', maskedToken: 'a****' },
            { subscriptionId: 's-2', subscriptionPlanName: 'Gold', status: 'INACTIVE', maskedToken: 'b****' },
        ],
    });
    await page.window.prepareSubscriptionModal('planModal-api-1');
    const rows = page.doc.querySelectorAll('#subscriptionContent-api-1 tbody tr');
    assert.deepStrictEqual(rows.map((r) => r.children[1].textContent), ['Prod', '—']);
    // Array.from: the list is built in the page's context, whose Array is not this file's.
    assert.deepStrictEqual(Array.from(page.window.existingSubscriptions, (s) => s.name), ['Prod', null]);
});
