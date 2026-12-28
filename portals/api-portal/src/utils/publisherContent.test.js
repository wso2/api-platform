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

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const { renderPublisherMarkdown, sanitizePublisherHtml } = require('./publisherContent');

// Markup that runs script when a browser renders it, and the part that must be gone.
const SCRIPT_PAYLOADS = [
    ['<script>alert(1)</script>', /<script/i],
    ['<img src="x" onerror="alert(1)">', /onerror/i],
    ['<svg onload="alert(1)"></svg>', /<svg|onload/i],
    ['<iframe src="https://example.com"></iframe>', /<iframe/i],
    ['<iframe srcdoc="<script>alert(1)</script>"></iframe>', /<iframe|srcdoc/i],
    ['<a href="javascript:alert(1)">x</a>', /javascript:/i],
    ['<a href="jav&#x61;script:alert(1)">x</a>', /script:/i],
    ['[x](javascript:alert(1))', /javascript:/i],
    ['<object data="x.swf"></object>', /<object/i],
    ['<form action="https://example.com"><button type="submit">go</button></form>', /<form|action=|type="submit"/i],
    ['<style>body{display:none}</style>', /<style/i],
    ['<details open ontoggle="alert(1)"><summary>s</summary></details>', /ontoggle/i],
    ['<div style="background:url(javascript:alert(1))">x</div>', /style=|javascript:/i],
    ['<input type="text" autofocus onfocus="alert(1)">', /<input|onfocus/i],
];

for (const [payload, mustNotMatch] of SCRIPT_PAYLOADS) {
    test(`publisher Markdown drops script: ${payload}`, () => {
        const html = renderPublisherMarkdown(`Intro\n\n${payload}\n\nOutro`);
        assert.doesNotMatch(html, mustNotMatch);
        assert.match(html, /Intro/);
        assert.match(html, /Outro/);
    });
}

test('publisher Markdown keeps formatting', () => {
    const md = [
        '# Title',
        '',
        'Some **bold**, _italic_ and `code`.',
        '',
        '| Name | Value |',
        '|:-----|------:|',
        '| a    | 1     |',
        '',
        '```json',
        '{"a": 1}',
        '```',
        '',
        '- [x] done',
        '- [ ] todo',
        '',
        '[Docs](https://example.com/docs) and <a href="https://example.com" target="_blank">new tab</a>',
        '',
        '![logo](https://example.com/logo.png)',
        '',
        '<details><summary>More</summary>Hidden text</details>',
    ].join('\n');
    const html = renderPublisherMarkdown(md);
    assert.match(html, /<h1>Title<\/h1>/);
    assert.match(html, /<strong>bold<\/strong>/);
    assert.match(html, /<table>/);
    assert.match(html, /<td align="left">a<\/td>/);
    assert.match(html, /<code class="language-json">/);
    assert.match(html, /<input checked disabled type="checkbox"/);
    assert.match(html, /<a href="https:\/\/example.com\/docs">Docs<\/a>/);
    assert.match(html, /target="_blank" rel="noopener noreferrer"/);
    assert.match(html, /<img src="https:\/\/example.com\/logo.png" alt="logo"/);
    assert.match(html, /<details><summary>More<\/summary>Hidden text<\/details>/);
});

test('publisher Markdown keeps data: images, which cannot run script in <img>', () => {
    const html = renderPublisherMarkdown('![dot](data:image/png;base64,iVBORw0KGgo=)');
    assert.match(html, /<img src="data:image\/png;base64,iVBORw0KGgo="/);
});

test('empty input renders empty', () => {
    for (const v of [undefined, null, '']) {
        assert.strictEqual(renderPublisherMarkdown(v), '');
        assert.strictEqual(sanitizePublisherHtml(v), '');
    }
});

test('publisher Markdown is rendered only through the sanitiser', () => {
    const root = path.join(__dirname, '..');
    for (const file of [
        'middlewares/registerPartials.js',
        'controllers/customContentController.js',
        'controllers/apiContentController.js',
    ]) {
        const src = fs.readFileSync(path.join(root, file), 'utf8');
        assert.doesNotMatch(src, /\bmarkdown\.parse\(/, `${file} must use renderPublisherMarkdown`);
        assert.match(src, /renderPublisherMarkdown\(/, `${file} must use renderPublisherMarkdown`);
    }
});

test('a Bootstrap collapse accordion keeps working, with its ids prefixed', () => {
    const html = renderPublisherMarkdown(
        '<div class="accordion" id="faq"><h2 class="accordion-header"><button class="accordion-button" type="button" '
        + 'data-bs-toggle="collapse" data-bs-target="#a1" aria-expanded="true" aria-controls="a1">Auth</button></h2>'
        + '<div id="a1" class="accordion-collapse collapse show" data-bs-parent="#faq"><div class="accordion-body">Body</div></div></div>');
    assert.match(html, /<div class="accordion" id="user-content-faq">/);
    assert.match(html, /<button class="accordion-button" type="button" data-bs-toggle="collapse" data-bs-target="#user-content-a1" aria-expanded="true" aria-controls="user-content-a1">Auth<\/button>/);
    assert.match(html, /<div id="user-content-a1" class="accordion-collapse collapse show" data-bs-parent="#user-content-faq">/);
});

test('a link-style collapse keeps its target', () => {
    const html = renderPublisherMarkdown('<a data-bs-toggle="collapse" href="#more">More</a><div class="collapse" id="more">Details</div>');
    assert.match(html, /<a data-bs-toggle="collapse" href="#user-content-more">More<\/a>/);
    assert.match(html, /<div class="collapse" id="user-content-more">Details<\/div>/);
});

test('heading and named anchors keep working', () => {
    assert.match(renderPublisherMarkdown('<h2 id="auth">Auth</h2>\n\n[Jump](#auth)'),
        /<h2 id="user-content-auth">Auth<\/h2>[\s\S]*<a href="#user-content-auth">Jump<\/a>/);
    assert.match(renderPublisherMarkdown('<a name="auth"></a>[Jump](#auth)'),
        /<a name="user-content-auth"><\/a><a href="#user-content-auth">Jump<\/a>/);
});

test('buttons only toggle, and only the collapse toggle is kept', () => {
    assert.match(renderPublisherMarkdown('<button type="submit" formaction="https://example.com">x</button>'), /<button type="button">x<\/button>/);
    assert.match(renderPublisherMarkdown('<button onclick="alert(1)">x</button>'), /<button type="button">x<\/button>/);
    // Tooltips and popovers can render their content as HTML.
    const tooltip = renderPublisherMarkdown('<span data-bs-toggle="tooltip" data-bs-html="true" data-bs-title="<img src=x onerror=alert(1)>">x</span>');
    assert.doesNotMatch(tooltip, /data-bs-|onerror/);
    // A target must be a plain id reference, not an arbitrary selector.
    assert.doesNotMatch(renderPublisherMarkdown('<button data-bs-toggle="collapse" data-bs-target="body *">x</button>'), /data-bs-target/);
});

test('a collapse toggle must target an id in the same content', () => {
    // Bootstrap falls back to href as a CSS selector; this would collapse the portal's layout.
    const html = renderPublisherMarkdown('<a data-bs-toggle="collapse" href=".main-container">More</a>');
    assert.doesNotMatch(html, /data-bs-toggle/);
    assert.match(html, /<a href=".main-container">More<\/a>/);
    assert.doesNotMatch(renderPublisherMarkdown('<button data-bs-toggle="collapse">x</button>'), /data-bs-toggle/);
});
