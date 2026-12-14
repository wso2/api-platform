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
// The portal's logger needs a config file; these tests only need it silent.
require.cache[path.resolve(__dirname, '../config/logger.js')] = {
    id: 'logger', filename: 'logger', loaded: true,
    exports: { error() {}, warn() {}, info() {}, debug() {} },
};
const { validateTemplateAttributes, _allowedHandlers } = require('./themeTemplateCheck');

const DEFAULT_THEME_DIR = path.join(__dirname, '..', 'defaultContent');

function templates(dir) {
    let out = [];
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) out = out.concat(templates(full));
        else if (entry.name.endsWith('.hbs')) out.push(full);
    }
    return out;
}

const refused = (tpl) => assert.throws(() => validateTemplateAttributes(tpl), (err) => err.statusCode === 400);

test('every template of the packaged default theme passes', () => {
    const files = templates(DEFAULT_THEME_DIR);
    assert.ok(files.length > 10, 'default theme templates found');
    for (const file of files) {
        assert.doesNotThrow(() => validateTemplateAttributes(fs.readFileSync(file, 'utf8')), file);
    }
});

test('the default theme\'s own onclick handlers are allowed, as written', () => {
    assert.ok(_allowedHandlers().size > 0);
    assert.doesNotThrow(() => validateTemplateAttributes(
        '<div class="mc-accordion-head open" onclick="this.classList.toggle(\'open\')">x</div>'));
});

test('event handlers the default theme does not use are refused', () => {
    refused('<img src="/x.png" onerror="alert(1)">');
    refused('<img src="/x.png" ONERROR="alert(1)">');
    refused('<img/onerror=alert(1) src=x>');
    refused('<body onload="steal()">');
    refused('<div onclick="this.classList.toggle(\'open\'); fetch(\'/x\')">x</div>');
    refused('<svg><animate onbegin="alert(1)"/></svg>');
    refused('<a title="a > b" onmouseover="alert(1)">x</a>');
});

test('script URLs and srcdoc are refused', () => {
    refused('<a href="javascript:alert(1)">x</a>');
    refused('<a href=" JaVaScRiPt:alert(1)">x</a>');
    refused('<a href="jav&#x61;script:alert(1)">x</a>');
    refused('<a href="jav&#97;script&colon;alert(1)">x</a>');
    refused('<a href="java\tscript:alert(1)">x</a>');
    refused('<iframe src="data:text/html,<script>alert(1)</script>"></iframe>');
    refused('<form action="vbscript:x"></form>');
    refused('<iframe srcdoc="&lt;script&gt;alert(1)&lt;/script&gt;"></iframe>');
});

test('ordinary markup passes', () => {
    assert.doesNotThrow(() => validateTemplateAttributes([
        '<a href="{{baseUrl}}/apis" class="nav-link" title="Back > APIs">APIs</a>',
        '<img src="https://example.com/logo.svg" alt="logo">',
        '<a href="mailto:team@example.com">Mail</a>',
        '<button type="button" data-action="copy" aria-label="Copy">Copy</button>',
        '<p>Text mentioning onclick= and javascript: outside a tag</p>',
    ].join('\n')));
});

test('markup is read as a browser reads it', () => {
    // An apostrophe in a later unquoted value does not hide the tag.
    refused("<img src=x onerror=alert(1) title=it's>");
    // No space is needed between a quoted value and the next attribute.
    refused('<img src="x"onerror="alert(1)">');
    // A tag left open at the end of a file may be closed by the page around it.
    refused('<div>ok</div><img src=x onerror=alert(1)');
});

test('an out-of-range character reference is a client error, not a crash', () => {
    assert.doesNotThrow(() => validateTemplateAttributes('<a href="/docs?ref=&#x110000;">Docs</a>'));
});

test('the template is checked as Handlebars will render it', () => {
    // Handlebars removes comments, joining what is around them.
    refused('<img src=x o{{!x}}nerror="alert(1)">');
    refused('<img src=x o{{!-- x --}}nerror="alert(1)">');
    refused('<a href="java{{!x}}script:alert(1)">x</a>');
    // An expression's output could complete an attribute name.
    refused('<img src=x o{{x}}nerror="alert(1)">');
    refused('<img src=x {{x}}>');
    // A block may wrap whole attributes, not join text into a name.
    refused('<img src=x {{#if a}}o{{else}}x{{/if}}nclick="alert(1)">');
    refused('<img src=x o{{#if a}}n{{/if}}click="alert(1)">');
    refused('<img src=x {{#if a}}onclick="alert(1)"{{/if}}>');
    // A value is checked with its expressions removed, and must be quoted.
    refused('<a href="java{{x}}script:alert(1)">x</a>');
    refused('<a href={{url}}>x</a>');
    // An expression that becomes a tag name.
    refused('<{{tag}} onclick="alert(1)">');
    // A default handler with a different expression in it is not the default handler.
    refused('<button type="button" class="copy-btn mc-config-copy" onclick="copyMcpConfig(this, \'{{{evil}}}\')" title="Copy configuration">x</button>');
});

test('the default theme\'s own template patterns pass', () => {
    assert.doesNotThrow(() => validateTemplateAttributes(
        '<div class="card" {{#if paid}}data-paid{{/if}} data-id="{{id}}"><a href="{{baseUrl}}/apis">APIs</a></div>'));
});

test('a large template with many unclosed tags is checked quickly', () => {
    // The old regex scan was quadratic here; the tokenizer is linear.
    const start = Date.now();
    try { validateTemplateAttributes('<a'.repeat(1000000)); } catch { /* refused or not, it must be quick */ }
    try { validateTemplateAttributes('<img src=x title="'.repeat(200000)); } catch { /* as above */ }
    assert.ok(Date.now() - start < 5000, `took ${Date.now() - start} ms`);
});

test('every value a conditional URL can render to is checked', () => {
    refused('<a href="{{#if true}}java{{else}}x{{/if}}script:alert(1)">Link</a>');
    refused('<a href="{{#unless a}}javascript{{/unless}}:alert(1)">Link</a>');
    refused('<a href="{{#if a}}{{#if b}}java{{/if}}{{/if}}script:alert(1)">Link</a>');
    // The default theme's own conditional link passes.
    assert.doesNotThrow(() => validateTemplateAttributes(
        '<a href="{{baseUrl}}{{#if @root.access.readInvoices}}/billing/invoices{{else}}/usage{{/if}}">Billing</a>'));
    // Too many combinations to check is refused rather than skipped.
    refused(`<a href="${'{{#if a}}x{{/if}}'.repeat(8)}">Link</a>`);
});

test('many unclosed template expressions are scanned quickly', () => {
    // The old regex rescanned the rest of the file from every "{{".
    const start = Date.now();
    for (const filler of ['{{', '{{!', '{{!--', '{{{']) {
        try { validateTemplateAttributes(filler.repeat(500000)); } catch { /* refused or not, it must be quick */ }
    }
    assert.ok(Date.now() - start < 5000, `took ${Date.now() - start} ms`);
});

test('only literal text or a portal base path may decide a URL scheme', () => {
    // An expression can output the template's own literals.
    refused('<a href="{{#with \'javascript:alert(1)\'}}{{this}}{{/with}}">Link</a>');
    refused('{{#with \'javascript:alert(1)\'}}<a href="{{this}}">Link</a>{{/with}}');
    refused('<a href="{{conditionalIf true \'javascript:alert(1)\' \'/x\'}}">Link</a>');
    refused('<a href="{{x}}:alert(1)">Link</a>');
    // A template must not redefine the names the default URL starts read.
    refused('{{#let "baseUrl" "javascript:alert(1)"}}<a href="{{baseUrl}}">Link</a>{{/let}}');
    refused('{{#let "x" "y" baseUrl="javascript:alert(1)"}}<a href="{{baseUrl}}">Link</a>{{/let}}');
    refused('{{#each items as |baseUrl|}}<a href="{{baseUrl}}">Link</a>{{/each}}');
    // Expressions after the scheme is decided, and the default URL starts, pass.
    assert.doesNotThrow(() => validateTemplateAttributes([
        '<a href="{{baseUrl}}/apis/{{apiMetadata.id}}">API</a>',
        '<a href="/docs/{{name}}?v={{version}}#{{anchor}}">Doc</a>',
        '<a href="https://example.com/{{path}}">Ext</a>',
        '<a href="{{../baseUrl}}/x">Up</a>',
        '{{#let "planName" name}}<span>{{planName}}</span>{{/let}}',
    ].join('\n')));
});

test('many comments are checked quickly', () => {
    // The Handlebars lexer re-reads the rest of the file for each {{!-- }} comment.
    const start = Date.now();
    refused('{{!--x--}}'.repeat(500000));
    refused('{{!--x--~}}'.repeat(500000));
    assert.doesNotThrow(() => validateTemplateAttributes(`${'{{!--x--}}'.repeat(64)}${'<b>x</b>'.repeat(1000000)}`));
    assert.doesNotThrow(() => validateTemplateAttributes('{{!x}}'.repeat(500000)));
    assert.ok(Date.now() - start < 5000, `took ${Date.now() - start} ms`);
});

test('a portal base path that renders empty does not decide the scheme', () => {
    // ../baseUrl is empty at the top level; the URL then starts with what follows.
    refused('<a href="{{../baseUrl}}javascript:alert(1)">Link</a>');
    refused('<a href="{{baseUrl}}{{../baseUrl}}javascript:alert(1)">Link</a>');
    refused('<a href="{{baseUrl}}{{x}}:alert(1)">Link</a>');
    assert.doesNotThrow(() => validateTemplateAttributes([
        '<a href="{{baseUrl}}">Home</a>',
        '<a href="{{baseUrl}}?tab=1">Tab</a>',
        '<a href="{{baseUrl}}#top">Top</a>',
        '<a href="{{baseUrl}}/apis">APIs</a>',
    ].join('\n')));
});

test('whitespace control is applied as Handlebars applies it', () => {
    refused('<img src=x o{{!-- x --~}} nerror="alert(1)">');
    refused('<img src=x o {{~!-- x --}}nerror="alert(1)">');
    refused('<img src=x o {{~!x~}} nerror="alert(1)">');
    refused('<img src=x o {{~#if a}}{{/if}}nerror="alert(1)">');
});

test('unescaped output inside an attribute is refused, except the default theme\'s own', () => {
    refused('<a href="/x" title="{{{label}}}">Link</a>');
    refused('<div class="{{{cls}}}">x</div>');
    refused('<a href="{{{url}}}">Link</a>');
    refused('<a href="/x" title="{{~{label}~}}">Link</a>');
    refused('<a href="/x" title="{{& label}}">Link</a>');
    refused('<a href="/x" title="{{~&label}}">Link</a>');
    assert.doesNotThrow(() => validateTemplateAttributes('<a class="dp-btn" href="{{{schemaUrl}}}" download>Schema</a>'));
    assert.doesNotThrow(() => validateTemplateAttributes('<div>{{{content}}}</div>'));
});

test('a character reference split by an expression is refused', () => {
    refused('<a href="javascript&{{#if true}}colon{{/if}};alert(1)">Link</a>');
    refused('<a href="javascript&#{{#if true}}58{{/if}};alert(1)">Link</a>');
    refused('<a href="javascript&{{x}};alert(1)">Link</a>');
    // Digits before the expression: the parser alone would decode "&#11" early.
    refused('<a href="java&#11{{#if true}}5{{/if}};cript:alert(1)">Link</a>');
    refused('<a href="java&#x7{{#if true}}3{{/if}};cript:alert(1)">Link</a>');
    refused('<a href="java&#11{{!x}}5;cript:alert(1)">Link</a>');
    refused('<div title="&#11{{#if a}}5{{/if}};">x</div>');
    // A relative URL with a block, and an ordinary query string, still pass.
    assert.doesNotThrow(() => validateTemplateAttributes(
        '<a href="/apis?a=1&b={{#if x}}2{{else}}3{{/if}}&amp;c={{c}}">Link</a>'));
});

test('comments, escapes and raw blocks are read as Handlebars reads them', () => {
    // An escaped mustache is text: Handlebars outputs the <img> inside it.
    refused('\\{{!-- <img src=x onerror=alert(1)> --}}');
    // {{!--}} is a whole comment; the markup after it is rendered.
    refused('{{!--}}<img src=x onerror=alert(1)>{{!-- x --}}');
    refused('{{!---}}<img src=x onerror=alert(1)>{{!-- x --}}');
    refused('{{~!--}}<img src=x onerror=alert(1)>{{!-- x --}}');
    // Raw blocks output their content as text; the default theme has none.
    refused('{{{{if true}}}}{{!--{{{{/if}}}}<img src=x onerror=alert(1)>{{!-- x --}}');
    refused('{{{{raw}}}}<b>x</b>{{{{/raw}}}}');
    // An escaped backslash before a mustache, and an ordinary comment, still pass.
    assert.doesNotThrow(() => validateTemplateAttributes('\\\\{{x}}<b>ok</b>'));
    assert.doesNotThrow(() => validateTemplateAttributes('{{!-- ok --}}<b>x</b>'));
});

test('a block that can repeat may not decide a URL scheme', () => {
    refused('<a href="{{#each items}}a{{/each}}/docs">Docs</a>');
    refused('<a href="{{#each a}}{{#if @first}}java{{else}}script{{/if}}{{/each}}:alert(1)">x</a>');
    refused('<a href="{{#myHelper}}java{{/myHelper}}script:alert(1)">x</a>');
    // After the scheme is decided, and #if / #unless / inverse sections, still pass.
    assert.doesNotThrow(() => validateTemplateAttributes([
        '<a href="/docs/{{#each parts}}{{this}}/{{/each}}">Docs</a>',
        '<a href="{{#if a}}/x{{else}}/y{{/if}}">Docs</a>',
        '<a href="{{^a}}/x{{/a}}">Docs</a>',
    ].join('\n')));
});

test('a partial may not be given its own portal base path', () => {
    refused('{{> link baseUrl="javascript:alert(1)//"}}');
    refused('{{> link baseUrl=evil}}');
    refused('{{#> layout basePath="javascript:alert(1)//"}}x{{/layout}}');
    assert.doesNotThrow(() => validateTemplateAttributes('{{> link title="baseUrl=x" label=name}}'));
});

test('escaped braces, long whitespace and deep nesting are handled', () => {
    // "\{{" is text to Handlebars, so it is not an unclosed expression.
    assert.doesNotThrow(() => validateTemplateAttributes('<p>use <code>\\{{</code> to open</p>'));
    refused('<p>\\\\{{</p>');
    // Trimming before a "~" statement is linear in the whitespace.
    let start = Date.now();
    validateTemplateAttributes(`a${' '.repeat(2000000)}b{{~x}}`);
    assert.ok(Date.now() - start < 2000, `took ${Date.now() - start} ms`);
    // Nesting deeper than any real template is refused before the parser slows.
    start = Date.now();
    refused('<div>'.repeat(320000));
    assert.ok(Date.now() - start < 2000, `took ${Date.now() - start} ms`);
    assert.doesNotThrow(() => validateTemplateAttributes(`${'<div>'.repeat(200)}x${'</div>'.repeat(200)}`));
});

test('a partial may be given the portal base path as it is', () => {
    // The default layout passes baseUrl=baseUrl to its header.
    assert.doesNotThrow(() => validateTemplateAttributes('{{> header baseUrl=baseUrl}}{{> header baseUrl=../baseUrl}}{{> header baseUrl=@root.baseUrl}}'));
    refused('{{> header baseUrl=profile.name}}');
    refused('{{> header baseUrl=(concat "javascript:" x)}}');
});

test('arguments are read as Handlebars reads them', () => {
    // An escaped quote does not hide the argument after it.
    refused('{{> link label="a\\" foo=" baseUrl="javascript:alert(1)//"}}');
    refused("{{> link label='a\\' foo=' baseUrl='javascript:alert(1)//'}}");
    refused('{{#let "x" label="a\\" y=" baseUrl="javascript:alert(1)//"}}{{/let}}');
    // A string that only mentions a name is not an argument.
    assert.doesNotThrow(() => validateTemplateAttributes('{{> link title="baseUrl=x as |baseUrl|"}}'));
});

test('only the same property may be passed on to a partial', () => {
    // [baseUrl!] is the property "baseUrl!", which let can set.
    refused('{{#let "baseUrl!" "javascript:alert(1)//"}}{{> link baseUrl=[baseUrl!]}}{{/let}}');
    refused('{{> link baseUrl=baseUrl.[x]}}');
    refused('{{> link baseUrl=xbaseUrl}}');
    refused('{{> link baseUrl=../x/baseUrl}}');
    assert.doesNotThrow(() => validateTemplateAttributes(
        '{{> link baseUrl=baseUrl}}{{> link baseUrl=../baseUrl}}{{> link baseUrl=../../baseUrl}}{{> link baseUrl=@root.baseUrl}}{{> link baseUrl=this.baseUrl}}'));
});

test('a bracketed name is the same name', () => {
    refused('{{> link [baseUrl]="javascript:alert(1)//"}}');
    refused('{{#let "x" [baseUrl]="javascript:alert(1)//"}}{{/let}}');
    refused('{{#each items as |[baseUrl]|}}{{/each}}');
    assert.doesNotThrow(() => validateTemplateAttributes('{{> link [baseUrl]=baseUrl}}{{> link [title]="x"}}'));
});

test('let must name what it sets', () => {
    refused('{{#[let] "baseUrl" "javascript:alert(1)//"}}<a href="{{baseUrl}}/x">x</a>{{/[let]}}');
    refused('{{#let (concat "base" "Url") "javascript:alert(1)//"}}<a href="{{baseUrl}}/x">x</a>{{/let}}');
    refused('{{#let name "x"}}{{/let}}');
    assert.doesNotThrow(() => validateTemplateAttributes('{{#let "planName" name}}<span>{{planName}}</span>{{/let}}'));
});

test('names are compared as Handlebars reads them, and references are not expressions', () => {
    // [baseUrl] is the same property as baseUrl.
    assert.doesNotThrow(() => validateTemplateAttributes('{{> link baseUrl=[baseUrl]}}{{> link baseUrl=../[baseUrl]}}{{> link baseUrl=@root.[baseUrl]}}'));
    // [..] is a property named "..", not the parent scope.
    refused('{{> link baseUrl=[..]/baseUrl}}');
    refused('{{> link baseUrl=@other.baseUrl}}');
    // A character reference is text, even if it decodes to a private-use character.
    assert.doesNotThrow(() => validateTemplateAttributes('<span title=&#xE000;>Info</span><a href="&#xF000;/x">x</a>'));
    // ... also next to a real expression whose marker it would equal.
    assert.doesNotThrow(() => validateTemplateAttributes('<a href="&#xF000;/x{{x}}">x</a><a href="&#61440;/y{{x}}">y</a><a href="&#xf000/z{{x}}">z</a><a href="&#61440a/w{{x}}">w</a>'));
    // ... and one that only forms once a comment, or whitespace control, is removed.
    assert.doesNotThrow(() => validateTemplateAttributes('<a href="&#xF{{!c}}000;/x{{someUnknownLocalValue}}">x</a><a href="&#xF {{~!c~}} 000;/y{{z}}">y</a>'));
    // A reference split by a real expression is still refused.
    refused('<a href="&#xF{{x}}000;/x">x</a>');
    refused('<a href={{x}}>x</a>');
    // Syntax Handlebars cannot read is refused at once.
    refused('{{a % b}}');
});
