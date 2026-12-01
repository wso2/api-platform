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

// Renders publisher-written Markdown to HTML that is safe to put on a page, with no HTML sanitizer library.
//
// marked escapes the text it produces itself; the only ways in for markup are raw HTML, which marked passes
// through as written, and link and image URLs. So this renderer:
//   - escapes every raw HTML block and inline tag, so it shows as text and never becomes markup;
//   - keeps a link only for http, https, mailto or a relative URL, and an image only for http, https or a
//     raster data: image, dropping the URL (keeping the text) otherwise. Character references are decoded and
//     control characters and whitespace (which browsers ignore inside a scheme) removed before the check;
//   - escapes link titles and URLs, and marks every link rel="noopener noreferrer".

const { Marked } = require('marked');
const { safeHref } = require('./safeHref');

const HTML_ESCAPES = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
// eslint-disable-next-line no-control-regex
const IGNORED_IN_URL = /[\u0000-\u0020\u007F-\u009F]/g;
const HAS_SCHEME = /^[a-z][a-z0-9+.-]*:/i;
const RASTER_DATA_IMAGE = /^data:image\/(png|jpe?g|gif|webp);base64,[a-z0-9+/=]+$/i;
const WEB_PROTOCOLS = new Set(['http:', 'https:']);
// Character references that could spell a scheme (javascript&#58;, java&Tab;script:) are decoded before the check.
const CHAR_REFS = /&(#\d+|#x[0-9a-f]+|colon|tab|newline);?/gi;
const NAMED_REFS = { colon: ':', tab: '\t', newline: '\n' };

function decodeCharRefs(value) {
    return value.replace(CHAR_REFS, (match, ref) => {
        const name = ref.toLowerCase();
        if (NAMED_REFS[name]) return NAMED_REFS[name];
        const code = name.startsWith('#x') ? parseInt(name.slice(2), 16) : parseInt(name.slice(1), 10);
        return Number.isInteger(code) && code >= 0 && code <= 0x10FFFF ? String.fromCodePoint(code) : '';
    });
}

// The URL as a browser would read it: references decoded, ignored characters removed.
function normalizeUrl(value) {
    return decodeCharRefs(String(value || '')).replace(IGNORED_IN_URL, '');
}

function escapeHtml(value) {
    return String(value).replace(/[&<>"']/g, (ch) => HTML_ESCAPES[ch]);
}

// '' when the URL must not be used.
function linkUrl(href) {
    const cleaned = normalizeUrl(href);
    if (!cleaned) return '';
    if (HAS_SCHEME.test(cleaned)) return safeHref(cleaned);
    // Relative: a path, query or #fragment on this site. Two leading slashes (or backslashes, which browsers
    // read as slashes) would point at another host.
    return /^[/\\]{2}/.test(cleaned) ? '' : cleaned;
}

function imageUrl(src) {
    const cleaned = normalizeUrl(src);
    if (RASTER_DATA_IMAGE.test(cleaned)) return cleaned;
    const url = HAS_SCHEME.test(cleaned) ? safeHref(cleaned) : linkUrl(cleaned);
    if (!url) return '';
    return HAS_SCHEME.test(url) && !WEB_PROTOCOLS.has(new URL(url).protocol) ? '' : url;
}

const renderer = {
    html({ text, block }) {
        return block ? `<p>${escapeHtml(text.trim())}</p>\n` : escapeHtml(text);
    },
    link({ href, title, tokens }) {
        const text = this.parser.parseInline(tokens);
        const url = linkUrl(href);
        if (!url) return text;
        const titleAttr = title ? ` title="${escapeHtml(title)}"` : '';
        return `<a href="${escapeHtml(url)}"${titleAttr} rel="noopener noreferrer">${text}</a>`;
    },
    image({ href, title, text }) {
        const url = imageUrl(href);
        if (!url) return escapeHtml(text);
        const titleAttr = title ? ` title="${escapeHtml(title)}"` : '';
        return `<img src="${escapeHtml(url)}" alt="${escapeHtml(text)}"${titleAttr}>`;
    },
};

const markdown = new Marked({ renderer });

function renderSafeMarkdown(text) {
    if (text === null || text === undefined) return '';
    const source = String(text);
    return source.trim() ? markdown.parse(source) : '';
}

module.exports = { renderSafeMarkdown };
