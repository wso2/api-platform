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
const { renderSafeMarkdown } = require('./safeMarkdown');

// Every tag in the output, so a test can say no tag carries something, whatever the escaped text shows.
const tags = (html) => html.match(/<[a-z][^>]*>/gi) || [];
const noTag = (html, pattern) => !tags(html).some((tag) => pattern.test(tag));

test('raw HTML is shown as text, never as markup', () => {
    const md = '# Title\n\n<script>alert(1)</script>\n\n<iframe src="https://x"></iframe>\n\n'
        + '<img src=x onerror="alert(1)">\n\n<svg><script>alert(1)</script></svg>\n\n'
        + '<form action="https://evil.example"><input name="p"></form>\n\n'
        + 'Inline <b onclick="alert(1)">tag</b> and <style>p{}</style> here.\n\n'
        + '<div class="position-fixed top-0 w-100 h-100">x</div>\n';
    const out = renderSafeMarkdown(md);
    for (const bad of [/^<script/i, /^<iframe/i, /^<svg/i, /^<form/i, /^<input/i, /^<style/i, /^<div/i, /onerror|onclick/i, /position-fixed/]) {
        assert.ok(noTag(out, bad), `kept ${bad}: ${out}`);
    }
    assert.ok(out.includes('&lt;script&gt;alert(1)&lt;/script&gt;'), out);
    assert.ok(out.includes('<h1>Title</h1>'), out);
});

test('keeps ordinary Markdown output', () => {
    const md = '## Intro\n\nText **bold** *it* `code`\n\n- one\n- two\n\n1. first\n\n```json\n{"a":1}\n```\n\n'
        + '> q\n\n| A | B |\n|:--|--:|\n| 1 | 2 |\n\n---\n\n- [x] done\n\n![A](https://example.com/a.png "t")\n';
    const out = renderSafeMarkdown(md);
    for (const good of ['<h2>Intro</h2>', '<strong>bold</strong>', '<em>it</em>', '<code>code</code>', '<li>one</li>',
        '<ol>', 'class="language-json"', '<blockquote>', '<th align="left">A</th>', '<td align="right">2</td>', '<hr>',
        'type="checkbox"', '<img src="https://example.com/a.png" alt="A" title="t">']) {
        assert.ok(out.includes(good), `dropped ${good}: ${out}`);
    }
});

test('keeps http, https, mailto and relative links, marked noopener', () => {
    const out = renderSafeMarkdown('[a](https://example.com) [m](mailto:a@b.c) [h](http://x.example/p?q=1&r=2) '
        + '[r](docs/setup.md) [f](#install) <https://auto.example>');
    for (const good of ['href="https://example.com/"', 'href="mailto:a@b.c"', 'href="http://x.example/p?q=1&amp;r=2"',
        'href="docs/setup.md"', 'href="#install"', 'href="https://auto.example/"']) {
        assert.ok(out.includes(good), `dropped ${good}: ${out}`);
    }
    assert.equal(tags(out).filter((t) => t.startsWith('<a ')).length, 6, out);
    assert.ok(tags(out).filter((t) => t.startsWith('<a ')).every((t) => t.includes('rel="noopener noreferrer"')), out);
});

test('drops dangerous link URLs but keeps the link text', () => {
    const md = '[j](javascript:alert(1)) [v](VBScript:x) [d](data:text/html,<script>alert(1)</script>) '
        + '[f](file:///etc/passwd) [p](//evil.example/x) [b](/\\evil.example/x) [e](javascript&#58;alert(1)) '
        + '[x](javascript&#x3A;alert(1)) [c](javascript&colon;alert(1)) [t](java&Tab;script:alert(1))';
    const out = renderSafeMarkdown(md);
    assert.ok(noTag(out, /^<a /), out);
    for (const text of ['j', 'v', 'd', 'f', 'p', 'b', 'e', 'x', 'c', 't']) {
        assert.ok(new RegExp(`\\b${text}\\b`).test(out), `lost text ${text}: ${out}`);
    }
});

test('image sources: web URLs and raster data: images only', () => {
    const ok = renderSafeMarkdown('![p](data:image/png;base64,iVBORw0KGgo=) ![w](https://example.com/w.webp)');
    assert.ok(ok.includes('src="data:image/png;base64,iVBORw0KGgo="'), ok);
    assert.ok(ok.includes('src="https://example.com/w.webp"'), ok);

    const bad = renderSafeMarkdown('![s](data:image/svg+xml;base64,PHN2Zz4=) ![j](javascript:alert(1)) '
        + '![m](mailto:a@b.c) ![f](file:///etc/passwd) ![p](//evil.example/x.png)');
    assert.ok(noTag(bad, /^<img/i), bad);
    for (const alt of ['s', 'j', 'm', 'f', 'p']) assert.ok(bad.includes(alt), `lost alt ${alt}: ${bad}`);
});

test('titles, alt text and code language names cannot break out of their attribute', () => {
    const out = renderSafeMarkdown('[x](https://ok.example "a\\" onmouseover=\\"alert(1)") '
        + '![a" onerror="alert(1)](https://ok.example/i.png)\n\n```bash" onclick="alert(1)\nls\n```\n');
    assert.ok(noTag(out, /\son\w+\s*=\s*["']/i), out);
});

test('returns an empty string for empty input', () => {
    assert.equal(renderSafeMarkdown(null), '');
    assert.equal(renderSafeMarkdown(undefined), '');
    assert.equal(renderSafeMarkdown('   \n'), '');
});
