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
 * Publisher-supplied Markdown (API documents, API landing content, a view's custom
 * Markdown pages) is shown to every reader of the portal, so it is converted to
 * HTML and then passed through an allow-list before it reaches a page. Formatting
 * that Markdown and plain HTML produce is kept: headings, lists, tables, code,
 * links, images, <details>. Anything that can run script is removed: <script>,
 * <style>, <iframe>, <object>, <form>, event-handler attributes, and URLs whose
 * scheme is not http, https, mailto or tel (images may also use data: URLs, which
 * cannot run script inside <img>).
 */

const marked = require('marked');
const sanitizeHtml = require('sanitize-html');

const ALLOWED_TAGS = sanitizeHtml.defaults.allowedTags.concat([
    'img', 'details', 'summary', 'del', 'ins', 'input', 'button',
]);

/*
 * Ids and in-page references. Publishers use ids for heading anchors and for
 * Bootstrap collapse accordions (the portal loads Bootstrap on every page). An id
 * is kept with a "user-content-" prefix, as GitHub does, so publisher content can
 * never take over an id the portal's own scripts look up; every reference to an
 * id in the same content (href="#…", data-bs-target, data-bs-parent,
 * aria-controls, aria-labelledby, aria-describedby) is rewritten to match.
 */
const ID_PREFIX = 'user-content-';
const ID_RE = /^[A-Za-z][\w:.-]*$/;

function scopedId(value) {
    const id = String(value).trim();
    if (!ID_RE.test(id)) return null;
    return id.startsWith(ID_PREFIX) ? id : ID_PREFIX + id;
}

function scopedIdList(value) {
    const ids = String(value).trim().split(/\s+/).map(scopedId).filter(Boolean);
    return ids.length ? ids.join(' ') : null;
}

// "#name" → "#user-content-name". Anything that is not a plain id reference is dropped.
function scopedFragment(value) {
    const v = String(value).trim();
    if (!v.startsWith('#')) return null;
    const id = scopedId(v.slice(1));
    return id ? `#${id}` : null;
}

/*
 * Bootstrap collapse needs only data-bs-toggle="collapse" and a target. Other
 * toggles are not kept: tooltip and popover can render their content as HTML.
 */
function scopeAttributes(attribs) {
    const out = { ...attribs };
    const set = (name, value) => {
        if (value === null || value === undefined) delete out[name];
        else out[name] = value;
    };
    if ('id' in out) set('id', scopedId(out.id));
    for (const name of ['aria-controls', 'aria-labelledby', 'aria-describedby']) {
        if (name in out) set(name, scopedIdList(out[name]));
    }
    if ('aria-expanded' in out) set('aria-expanded', out['aria-expanded'] === 'true' ? 'true' : 'false');
    if ('data-bs-toggle' in out) set('data-bs-toggle', out['data-bs-toggle'] === 'collapse' ? 'collapse' : null);
    for (const name of ['data-bs-target', 'data-bs-parent']) {
        if (name in out) set(name, scopedFragment(out[name]));
    }
    return out;
}

/*
 * A collapse toggle with no data-bs-target falls back to its href, which Bootstrap
 * reads as any CSS selector (".main-container" would collapse the portal's own
 * layout). The toggle is kept only when it targets an id in the same content.
 */
function dropUntargetedToggle(attribs) {
    if (!('data-bs-toggle' in attribs)) return attribs;
    const targeted = typeof attribs['data-bs-target'] === 'string'
        || (typeof attribs.href === 'string' && attribs.href.startsWith(`#${ID_PREFIX}`));
    if (!targeted) delete attribs['data-bs-toggle'];
    return attribs;
}

const REFERENCE_ATTRIBUTES = [
    'id', 'aria-expanded', 'aria-controls', 'aria-labelledby', 'aria-describedby',
    'data-bs-toggle', 'data-bs-target', 'data-bs-parent',
];

const SANITIZE_OPTIONS = {
    allowedTags: ALLOWED_TAGS,
    allowedAttributes: {
        '*': ['class', 'title', 'align', ...REFERENCE_ATTRIBUTES],
        a: ['href', 'name', 'target', 'rel'],
        img: ['src', 'alt', 'title', 'width', 'height', 'loading'],
        td: ['colspan', 'rowspan', 'align'],
        th: ['colspan', 'rowspan', 'align', 'scope'],
        ol: ['start', 'type', 'reversed'],
        details: ['open'],
        // GitHub-style task lists render as disabled checkboxes.
        input: ['type', 'checked', 'disabled'],
        button: ['type'],
    },
    allowedSchemes: ['http', 'https', 'mailto', 'tel'],
    allowedSchemesByTag: { img: ['http', 'https', 'data'] },
    allowProtocolRelative: false,
    disallowedTagsMode: 'discard',
    transformTags: {
        '*': (tagName, attribs) => ({ tagName, attribs: dropUntargetedToggle(scopeAttributes(attribs)) }),
        a: (tagName, attribs) => {
            const out = scopeAttributes(attribs);
            // An in-page link follows its target's prefixed id; named anchors are prefixed too.
            if (typeof out.href === 'string' && out.href.trim().startsWith('#')) {
                const href = scopedFragment(out.href);
                if (href) out.href = href;
                else if (out.href.trim() !== '#') delete out.href;
            }
            if ('name' in out) {
                const name = scopedId(out.name);
                if (name) out.name = name;
                else delete out.name;
            }
            // Links that open a new tab must not hand the portal's window to the target.
            if (out.target === '_blank') out.rel = 'noopener noreferrer';
            return { tagName, attribs: dropUntargetedToggle(out) };
        },
        // A button in publisher content only ever toggles; it never submits.
        button: (tagName, attribs) => ({ tagName, attribs: dropUntargetedToggle({ ...scopeAttributes(attribs), type: 'button' }) }),
        // Only a disabled checkbox is kept; any other input is dropped by exclusiveFilter.
        input: (tagName, attribs) => ({ tagName, attribs: { ...scopeAttributes(attribs), disabled: '' } }),
    },
    exclusiveFilter: (frame) => frame.tag === 'input' && frame.attribs.type !== 'checkbox',
};

/**
 * Removes everything from publisher HTML that the allow-list does not keep.
 * @param {string} html
 * @returns {string}
 */
function sanitizePublisherHtml(html) {
    if (html === undefined || html === null || html === '') return '';
    return sanitizeHtml(String(html), SANITIZE_OPTIONS);
}

/**
 * Renders publisher Markdown to HTML that is safe to place on a portal page.
 * @param {string} markdownText
 * @returns {string}
 */
function renderPublisherMarkdown(markdownText) {
    if (markdownText === undefined || markdownText === null || markdownText === '') return '';
    return sanitizePublisherHtml(marked.parse(String(markdownText)));
}

module.exports = { sanitizePublisherHtml, renderPublisherMarkdown };
