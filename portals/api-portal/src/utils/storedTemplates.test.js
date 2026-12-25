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
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const Handlebars = require('handlebars');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-stored-templates-'));
test.after(() => fs.rmSync(tmpDir, { recursive: true, force: true }));

const cfgFile = path.join(tmpDir, 'config.toml');
fs.writeFileSync(cfgFile, `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "test-portal"

[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(path.join(tmpDir, 'portal.db'))}
`);
process.argv.push('--config', cfgFile);

require('../helpers/handlebarsHelpers').registerHelpers();
const { renderStoredTemplate, storedPartial } = require('./storedTemplates');

const DEFAULT_CONTENT = path.join(__dirname, '..', 'defaultContent');
const read = (file) => fs.readFileSync(path.join(DEFAULT_CONTENT, file), 'utf8');
const PORTAL_PARTIALS = {
    header: read('partials/header.hbs'),
    sidebar: '<nav>{{baseUrl}}</nav>',
    footer: read('partials/footer.hbs'),
    'delete-confirmation': '<div>{{modalTitle}}</div>',
};
test.beforeEach(() => Handlebars.registerPartial(PORTAL_PARTIALS));

const API = {
    id: 'pets', name: 'Pets', version: '1.0', type: 'RestApi', description: "Ann's <b>API</b>", tags: ['a', 'b'],
    endPoints: { productionURL: 'https://api.example.com' }, subscriptionPlans: [{ id: 'gold', displayName: 'Gold' }],
};

test('the default theme renders the same when it is stored', () => {
    const page = {
        baseUrl: '/api-portal/default/views/default', orgId: 'org', portalMode: 'DEFAULT', isAuthenticated: true,
        profile: { firstName: "Ann O'Brien", email: 'ann@example.com' }, showApisNav: true, aiEnabled: true,
        apiMetadata: API, subscriptionPlans: API.subscriptionPlans, body: '<p>{{page}}</p>', slots: { head: '<meta name="x">' },
    };
    const lists = { ...page, apiMetadata: [API, { ...API, id: 'cats', name: 'Cats' }], tags: ['a'], restAPIs: [API] };
    const files = {
        'layout/main.hbs': page,
        'partials/header.hbs': page,
        'partials/footer.hbs': page,
        'pages/home/partials/home.hbs': page,
        'pages/apis/partials/api-listing.hbs': lists,
        'pages/apis/partials/apis-md.hbs': lists,
        'pages/api-landing/partials/api-detail-banner.hbs': page,
        'pages/api-landing/partials/api-landing-md.hbs': page,
        'pages/agent-landing/partials/agent-landing-md.hbs': page,
        'pages/llms-txt/partials/llms-txt.hbs': lists,
    };
    for (const [file, context] of Object.entries(files)) {
        const expected = Handlebars.compile(read(file))(context);
        assert.strictEqual(renderStoredTemplate(read(file), context), expected, file);
        assert.ok(expected.trim().length > 0, file);
    }
});

test('expressions, blocks, helpers and @ variables work', () => {
    const data = { items: [{ name: 'a' }, { name: 'b' }], type: 'REST', html: '<b>x</b>', base: '/p' };
    assert.strictEqual(renderStoredTemplate('{{#each items}}{{@index}}{{name}}{{@root.base}} {{/each}}{{#if (eq type "REST")}}!{{/if}}', data), '0a/p 1b/p !');
    assert.strictEqual(renderStoredTemplate('{{html}} {{{html}}} [{{missing}}]', data), '&lt;b&gt;x&lt;/b&gt; <b>x</b> []');
});

test('other syntax is not supported', () => {
    const nested = '{{#each items}}'.repeat(6) + 'x' + '{{/each}}'.repeat(6);
    for (const source of ['{{#*inline "a"}}x{{/inline}}', '{{> (lookup . "type") }}', '{{> no-such-partial }}', '{{log "x"}}', '{{unknown "x"}}', nested, '{{#each']) {
        assert.throws(() => renderStoredTemplate(source, { items: [1], type: 'header' }), undefined, source);
    }
});

test('helpers return data, or nothing', () => {
    const render = (source) => renderStoredTemplate(source, { list: ['a'], name: 'x', text: 'abc', fn: () => 'called' });
    assert.strictEqual(render('{{getValue this "name"}} {{contains list "a"}} {{contains text "b"}} {{lookup list 0}}'), 'x true true a');
    assert.strictEqual(render('[{{getValue this "fn"}}{{lookup this "fn"}}{{conditionalIf true}}{{getValue this "missing"}}]'), '[]');
    assert.strictEqual(render('{{contains this "x"}} {{contains missing "x"}}'), 'false false');
});

test('label helpers show a value they have no label for as it is', () => {
    const labels = Handlebars.compile('{{limitTypeLabel a}} {{timeUnitLabel a}} {{apiTypeLabel a}}');
    assert.strictEqual(labels({ a: 'toString' }), 'tostring tostring toString');
    assert.strictEqual(Handlebars.compile('{{limitTypeLabel "REQUEST_COUNT"}} {{timeUnitLabel "MINUTE"}} {{apiTypeLabel "RestApi"}}')({}), 'req min REST');
});

test('a stored partial keeps @root of the page, and falls back to the default one', () => {
    const errors = [];
    const stored = (source) => storedPartial(source, () => 'default {{name}}', (error) => errors.push(error.message));
    const page = Handlebars.compile('{{#each items}}{{> card}};{{/each}}');
    const context = { base: '/p', items: [{ name: 'a' }, { name: 'b' }] };
    assert.strictEqual(page(context, { partials: { card: stored('{{name}}{{@root.base}}') } }), 'a/p;b/p;');
    assert.deepStrictEqual(errors, []);
    assert.strictEqual(page(context, { partials: { card: stored('{{unknown "x"}}') } }), 'default a;default b;');
    assert.strictEqual(errors.length, 2);
});

test('a stored template includes the portal partials, but not itself', () => {
    assert.strictEqual(renderStoredTemplate('{{> sidebar baseUrl="/x" }}', {}), '<nav>/x</nav>');
    Handlebars.registerPartial('header', storedPartial('mine {{> header }}', () => 'default', () => {}));
    assert.strictEqual(renderStoredTemplate('{{> header }}', {}), 'default');
});

test('a partial is found by its exact name', () => {
    Handlebars.registerPartial('a]b', 'found {{name}}');
    test.after(() => Handlebars.unregisterPartial('a]b'));
    assert.strictEqual(renderStoredTemplate('{{> "a]b" }}', { name: 'x' }), 'found x');
    assert.throws(() => renderStoredTemplate('{{> "a]c" }}', {}), /"a\]c" is not available/);
    assert.throws(() => renderStoredTemplate('{{> toString }}', {}), /"toString" is not available/);
});
