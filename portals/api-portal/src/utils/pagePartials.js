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

/*
 * The partials that a page is rendered with, by name.
 *
 * Each page request has its own: the ones that ship with the portal, then those of the view's
 * theme and those made for the page, such as an API's landing content (registerPartials.js).
 * They are never registered on the shared Handlebars instance, so pages that are rendered at
 * the same time do not affect each other.
 */

const fs = require('fs');
const path = require('path');
const constants = require('./constants');
const { currentRequest } = require('./requestContext');

const PORTAL_PAGES = path.join(__dirname, '..', 'pages');
const DEFAULT_THEME = './src/defaultContent';

// Where a theme keeps its partials. A later one replaces an earlier one of the same name.
const THEME_PARTIAL_DIRS = [
    'partials',
    'pages/home/partials',
    'pages/api-landing/partials',
    'pages/apis/partials',
    'pages/docs/partials',
    'pages/mcp/partials',
    'pages/mcp-landing/partials',
    'pages/agents/partials',
    'pages/agent-landing/partials',
    'pages/api-workflows/partials',
    'pages/api-workflows/detail/partials',
];

const partialsOfRequest = new WeakMap();
let portalPartials;

/** The templates in the given directories, by name. Directories that do not exist are skipped. */
function readPartials(dirs) {
    const partials = {};
    for (const dir of dirs.filter((candidate) => fs.existsSync(candidate))) {
        for (const file of fs.readdirSync(dir).filter((name) => name.endsWith('.hbs'))) {
            partials[path.basename(file, '.hbs')] = fs.readFileSync(path.join(dir, file), constants.CHARSET_UTF8);
        }
    }
    return partials;
}

/** The partials of the theme in the given directory, relative to the working directory or absolute. */
function readThemePartials(themeDir) {
    return readPartials(THEME_PARTIAL_DIRS.map((dir) => path.resolve(themeDir, dir)));
}

/** The partials that ship with the portal: those of its own pages and of the default theme. */
function readPortalPartials() {
    const pageDirs = fs.readdirSync(PORTAL_PAGES, { withFileTypes: true })
        .filter((entry) => entry.isDirectory())
        .map((entry) => path.join(PORTAL_PAGES, entry.name, 'partials'));
    return {
        ...readPartials([path.join(PORTAL_PAGES, 'partials'), ...pageDirs]),
        ...readThemePartials(DEFAULT_THEME),
    };
}

/**
 * Gives a page request its own partials, starting with the ones that ship with the portal.
 *
 * @param {object} req
 * @returns {Object<string, string|Function>} The partials. Add to or replace them for this request.
 */
function startPagePartials(req) {
    const partials = readPortalPartials();
    partialsOfRequest.set(req, partials);
    return partials;
}

/**
 * The partials to render a page with: those of its request, or the ones that ship with the
 * portal when it has none (text pages, and errors before a page is reached).
 *
 * @param {object} [req] The page request, by default the one being handled.
 * @returns {Object<string, string|Function>}
 */
function pagePartials(req = currentRequest()) {
    const partials = partialsOfRequest.get(req);
    if (partials) {
        return partials;
    }
    portalPartials ??= readPortalPartials();
    return portalPartials;
}

module.exports = { startPagePartials, readThemePartials, pagePartials };
