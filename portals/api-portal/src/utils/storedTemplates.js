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
 * Renders the templates that organizations and API publishers store in the portal: theme
 * partials, the theme layout and API landing pages (api-content.hbs).
 *
 * They have their own Handlebars instance. It supports the syntax the default theme uses:
 * expressions, blocks, the portal's helpers and the partials of the page (pagePartials.js).
 * The portal's own pages and partials are rendered with the default instance.
 */

const Handlebars = require('handlebars');
const { registerHelpers } = require('../helpers/handlebarsHelpers');

const storedTemplates = Handlebars.create();
registerHelpers(storedTemplates);
storedTemplates.unregisterHelper('log');

// Helpers give a stored template data to show or to loop over, nothing else.
for (const [name, helper] of Object.entries(storedTemplates.helpers)) {
    storedTemplates.registerHelper(name, function (...args) {
        const result = helper.apply(this, args);
        const options = args[args.length - 1];
        return typeof result === 'function' || result === options ? undefined : result;
    });
}
const knownHelpers = Object.fromEntries(Object.keys(storedTemplates.helpers).map((name) => [name, true]));

const SUPPORTED_NODES = new Set([
    'Program', 'ContentStatement', 'CommentStatement', 'MustacheStatement', 'BlockStatement',
    'PartialStatement', 'SubExpression', 'PathExpression', 'Hash', 'HashPair', 'StringLiteral',
    'NumberLiteral', 'BooleanLiteral', 'UndefinedLiteral', 'NullLiteral',
]);
const DATA_VARIABLES = new Set(['root', 'index', 'key', 'first', 'last']);
// Blocks that render their body once at most. Any other block may be a loop.
const SINGLE_BLOCKS = new Set([
    'if', 'unless', 'with', 'let', 'in', 'compare', 'and', 'startsWith', 'pageHead', 'pageScripts',
]);
// The default theme nests loops four deep.
const MAX_LOOP_DEPTH = 5;

/**
 * Checks that a stored template uses supported syntax only.
 *
 * @param {object} node A node of the parsed template.
 * @param {Set<string>} partialNames Collects the partials the template includes.
 * @param {number} [loopDepth]
 * @throws {Error} When it uses anything else.
 */
function checkSyntax(node, partialNames, loopDepth = 0) {
    if (!SUPPORTED_NODES.has(node.type)) {
        throw new Error(`${node.type} is not supported in stored templates`);
    }
    if (node.type === 'PartialStatement') {
        if (typeof node.name.original !== 'string') {
            throw new Error('A partial must be included by its name in stored templates');
        }
        partialNames.add(node.name.original);
    }
    if (node.type === 'PathExpression' && node.data && !DATA_VARIABLES.has(node.parts[0])) {
        throw new Error(`@${node.parts[0]} is not available in stored templates`);
    }
    let depth = loopDepth;
    if (node.type === 'BlockStatement' && !SINGLE_BLOCKS.has(node.path.original)) {
        depth += 1;
        if (depth > MAX_LOOP_DEPTH) {
            throw new Error('Too many nested blocks in a stored template');
        }
    }
    for (const value of Object.values(node)) {
        for (const child of Array.isArray(value) ? value : [value]) {
            if (child && typeof child.type === 'string' && child.loc) {
                checkSyntax(child, partialNames, depth);
            }
        }
    }
}

/** Renders one of the page's partials for a stored template. */
function includePartial(name, context, { data, partials }) {
    if (!Object.hasOwn(partials, name)) {
        throw new Error(`Partial "${name}" is not available in stored templates`);
    }
    const partial = typeof partials[name] === 'function' ? partials[name] : Handlebars.compile(partials[name]);
    return partial(context, { data, partials });
}

/**
 * Renders a stored template. When it cannot be rendered, what it added to the page's slots
 * (pageHead, pageScripts) is taken out again, so that something else can be rendered instead.
 *
 * @param {string} source The template.
 * @param {object} context
 * @param {object} [page]
 * @param {object} [page.data] The data frame of the page that includes the template (@root).
 * @param {Object<string, string|Function>} [page.partials] The partials it can include.
 * @returns {string} The rendered text.
 * @throws {Error} When the template cannot be rendered.
 */
function renderStoredTemplate(source, context, { data, partials = {} } = {}) {
    const template = Handlebars.parse(source);
    const partialNames = new Set();
    checkSyntax(template, partialNames);
    const included = Object.fromEntries([...partialNames].map((name) => [
        name, (partialContext, options) => includePartial(name, partialContext, { data: options.data, partials }),
    ]));
    const slots = (data?.root ?? context)?.slots;
    const { head, scripts } = slots ?? {};
    try {
        return storedTemplates.compile(template, { knownHelpers, knownHelpersOnly: true })(context, { data, partials: included });
    } catch (error) {
        if (slots) {
            Object.assign(slots, { head, scripts });
        }
        throw error;
    }
}

// Stored partials being rendered. Rendering is synchronous, so this never holds those of
// another request.
const rendering = new Set();

/**
 * A partial that renders a stored template. The default template is rendered instead when
 * the stored one cannot be, or includes itself.
 *
 * @param {string} name The name of the partial.
 * @param {string} source The stored template.
 * @param {Function} defaultSource Returns the template that ships with the portal.
 * @param {Function} onError Called with the error when the default one is used.
 * @returns {Function} The partial.
 */
function storedPartial(name, source, defaultSource, onError) {
    return (context, { data, partials }) => {
        if (rendering.has(name)) {
            throw new Error(`Partial "${name}" includes itself`);
        }
        rendering.add(name);
        try {
            return renderStoredTemplate(source, context, { data, partials });
        } catch (error) {
            onError(error);
        } finally {
            rendering.delete(name);
        }
        return Handlebars.compile(defaultSource())(context, { data, partials });
    };
}

module.exports = { renderStoredTemplate, storedPartial };
