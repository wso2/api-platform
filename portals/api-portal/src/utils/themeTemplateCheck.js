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
 * Checks an uploaded theme template (.hbs) for script that runs without a <script>
 * tag. validateScripts in util.js already vets <script> elements; this covers the
 * other two ways markup runs script:
 *
 *   - event-handler attributes (onclick, onerror, onload, ...), and
 *   - URL attributes whose value is a javascript:, vbscript: or data:text/html URL,
 *     and srcdoc, which is a whole HTML document.
 *
 * The markup is read with htmlparser2, which tokenizes the way browsers do: unquoted
 * values, attributes with no space between them and character references are read
 * as a browser reads them, and the scan is linear in the template's size.
 *
 * The template is checked as Handlebars will render it. Handlebars comments are
 * removed first, as Handlebars removes them. Inside a tag, outside a quoted
 * attribute value:
 *   - an output expression ({{x}}, {{{x}}}, {{> partial}}) is refused, since its
 *     output could form or complete an attribute name;
 *   - a block tag ({{#if}}, {{else}}, {{/if}}) may only wrap whole attributes, as the
 *     default theme's {{#if paid}}data-paid{{/if}} does. One that joins text into an
 *     attribute name (o{{#if a}}n{{/if}}click) is refused.
 * Inside a quoted value an expression is allowed, and the value is checked with the
 * expressions removed, so "java{{x}}script:" is refused.
 *
 * The packaged default theme uses a few onclick handlers of its own. Those exact
 * attributes, expressions included, are allowed, read from src/defaultContent, so
 * the default theme (or a theme built from it) can still be uploaded unchanged; any
 * other handler is refused.
 */

const fs = require('fs');
const path = require('path');
const { Parser } = require('htmlparser2');
const Handlebars = require('handlebars');
const logger = require('../config/logger');
const { CustomError } = require('./errors/customErrors');
const constants = require('./constants');

const DEFAULT_THEME_DIR = path.join(__dirname, '..', 'defaultContent');

const URL_ATTRIBUTES = new Set([
    'href', 'src', 'action', 'formaction', 'xlink:href', 'data', 'poster', 'background', 'srcset',
]);
const BLOCKED_ATTRIBUTES = new Set(['srcdoc']);

// Each statement is replaced by one private-use character, so the HTML tokenizer
// keeps it in place and it can be told apart from markup and restored. Block tags
// and output expressions use separate ranges.
const BLOCK_BASE = 0xE000;
const OUTPUT_BASE = 0xF000;
// Kept below U+FFF0, so a marker never collides with U+FFFD, which htmlparser2
// uses for an invalid character reference.
const MAX_STATEMENTS = 0xFEF;
// Stands in a URL rendering for a block that may render its body more than once
// (each, or a helper whose behaviour is not known); never a statement's marker.
const REPEAT_MARK = String.fromCharCode(OUTPUT_BASE + MAX_STATEMENTS);
// The Handlebars lexer re-reads the rest of the file for each {{!-- }} comment, so
// their number is capped before lexing. The default theme has at most 7 in a file.
const MAX_LONG_COMMENTS = 64;
// htmlparser2 moves its whole open-element stack for each new element, so nesting
// is capped. The default theme nests at most 10 deep.
const MAX_DEPTH = 256;
const OUTPUT_CHAR_RE = /[-￯]/;
const ANY_STATEMENT_RE = /[--￯]/g;
const HAS_STATEMENT_RE = /[--￯]/;
// "<{{x}}" or "</{{x}}": text to the parser, a tag once Handlebars fills it in.
const STATEMENT_AS_TAG_RE = /<\/?[--￯]/;
// A numeric character reference; one that decodes into the marker range is
// replaced before parsing.
const MARKER_REFERENCE_RE = /&#(?:[xX]0*([0-9a-fA-F]{1,6})(?![0-9a-fA-F])|0*([0-9]{1,7})(?![0-9]))/g;
// "&", optionally the start of a reference name or number, then an expression.
const SPLIT_REFERENCE_RE = /&[#\w]*[\uE000-\uEFFF\uF000-\uFFEF]/;
// An attribute name with block tags only at its two ends.
const WRAPPED_NAME_RE = /^[-]*([^--￯]*)[-]*$/;

function isBlockStatement(statement) {
    const inner = statement.replace(/^\{\{\{?~?\s*/, '');
    return /^[#/^]/.test(inner) || /^else\b/.test(inner);
}

/**
 * The template as Handlebars reads it, split by Handlebars' own lexer: comments
 * removed, escaped mustaches ("\\{{x}}") kept as text, and every statement ({{x}},
 * {{{x}}}, {{#if}}, {{else}}, {{/if}}, {{> p}}) replaced by a marker. Using the
 * lexer means a comment ends, and an escape applies, exactly where Handlebars says.
 * Raw blocks ({{{{x}}}}…{{{{/x}}}}) are refused: the default theme has none.
 * @returns {{ text: string, statements: string[] }}
 */
function markStatements(strContent) {
    const src = String(strContent);
    const statements = [];
    const out = [];
    // Handlebars whitespace control: "{{~" removes the whitespace before the
    // statement, "~}}" the whitespace after it, comments included. Applied here so
    // the attribute names checked are the ones the browser receives
    // (o{{!-- x --~}} nerror → onerror).
    const trimBefore = () => {
        while (out.length) {
            const last = out[out.length - 1];
            // A backward scan: /\s+$/ would retry from every space in a long run.
            let cut = last.length;
            while (cut > 0 && /\s/.test(last[cut - 1])) cut -= 1;
            if (cut === last.length) return;
            const trimmed = last.slice(0, cut);
            if (trimmed) { out[out.length - 1] = trimmed; return; }
            out.pop();
        }
    };
    let trimNext = false;
    const addStatement = (statement) => {
        if (statements.length >= MAX_STATEMENTS) reject('too many template expressions in one file');
        if (/^\{\{~/.test(statement)) trimBefore();
        const index = statements.push(statement) - 1;
        out.push(String.fromCharCode((isBlockStatement(statement) ? BLOCK_BASE : OUTPUT_BASE) + index));
        trimNext = /~\}\}$/.test(statement);
    };

    let longComments = 0;
    for (let at = src.indexOf('!--'); at >= 0; at = src.indexOf('!--', at + 3)) {
        if (src.startsWith('{{', at - 2) || src.startsWith('{{~', at - 3)) longComments += 1;
        if (longComments > MAX_LONG_COMMENTS) reject('too many {{!-- }} comments in one file');
    }

    // A "{{" with no "}}" after it makes the lexer try every position to the end of
    // the file. Handlebars cannot compile such a template either.
    // "\\{{" is text to Handlebars; "\\\\{{" is a backslash and then an expression.
    const lastClose = src.lastIndexOf('}}');
    for (let at = src.indexOf('{{', lastClose < 0 ? 0 : lastClose + 2); at >= 0; at = src.indexOf('{{', at + 2)) {
        const escaped = src[at - 1] === '\\' && src[at - 2] !== '\\';
        if (!escaped) reject('a template expression that is never closed');
    }

    const lexer = Handlebars.Parser.lexer;
    const names = Handlebars.Parser.terminals_;
    lexer.setInput(src);
    let open = -1;
    let prevEnd = 0;
    for (;;) {
        let token;
        try {
            token = lexer.lex();
        } catch {
            reject('template syntax that Handlebars cannot read');
        }
        const name = typeof token === 'number' ? names[token] : token;
        if (name === 'EOF') break;
        // The lexer's own "matched" count drifts after a comment; the input it has
        // not read yet does not.
        const begin = prevEnd;
        const end = src.length - lexer._input.length;
        prevEnd = end;
        if (name === 'INVALID') reject('template syntax that Handlebars cannot read');
        if (open >= 0) {
            if (name === 'CLOSE' || name === 'CLOSE_UNESCAPED') {
                addStatement(src.slice(open, end));
                open = -1;
            }
            continue;
        }
        if (name === 'CONTENT') {
            // A literal private-use character would read as a marker.
            let text = lexer.yytext.replace(/[\uE000-\uFFEF]/g, '\uFFFD');
            if (trimNext) text = text.replace(/^\s+/, '');
            trimNext = false;
            out.push(text);
        } else if (name === 'COMMENT') {
            if (/^\{\{~/.test(lexer.match)) trimBefore();
            trimNext = /~\}\}$/.test(lexer.match);
        } else if (name === 'INVERSE') {
            addStatement(src.slice(begin, end));
        } else if (name === 'OPEN_RAW_BLOCK') {
            reject('a raw block ({{{{ }}}})');
        } else if (name.startsWith('OPEN')) {
            open = begin;
        } else {
            reject('template syntax that Handlebars cannot read');
        }
    }
    if (open >= 0) reject('a template expression that is never closed');
    // A numeric reference into the marker range (&#xF000;) would also read as a
    // marker once decoded. Replaced in the joined text, so a reference that only
    // forms once a comment is removed (&#xF{{!c}}000;) is caught too. A reference
    // split by a real expression is not joined here, and is refused later.
    const text = out.join('').replace(MARKER_REFERENCE_RE, (ref, hex, dec) => {
        const code = hex ? parseInt(hex, 16) : parseInt(dec, 10);
        return code >= BLOCK_BASE && code < 0xFFF0 ? '&#xFFFD;' : ref;
    });
    return { text, statements };
}

/*
 * Every value an attribute can render to. A block inside a value
 * ("{{#if a}}java{{else}}x{{/if}}script:") yields one value per branch, plus an
 * empty one for a block that renders nothing. A block that can render its body
 * more than once (#each) is marked like an expression, so it may not come before
 * the point where the URL's scheme is decided. Output expressions stay in each
 * rendering as their markers, since what they output is decided at render time
 * (and can be the template's own literals, through #with, let or conditionalIf).
 * Too many combinations to check is refused.
 */
const MAX_RENDERINGS = 64;

function blockKind(statement) {
    const inner = statement.replace(/^\{\{\{?~?\s*/, '');
    if (inner.startsWith('/')) return 'close';
    if (/^else\b/.test(inner) || inner.startsWith('^') && /^\^\s*~?\}\}/.test(inner)) return 'else';
    return 'open';
}

// #if, #unless and {{^x}} render their body at most once; #each, or any other
// helper, may render it any number of times.
function rendersOnce(statement) {
    const inner = statement.replace(/^\{\{\{?~?\s*/, '');
    return inner.startsWith('^') || /^#\s*(if|unless)\b/.test(inner);
}

function parseValue(rawValue, statements) {
    const tokens = [];
    let textRun = '';
    for (const ch of rawValue) {
        const code = ch.charCodeAt(0);
        if (code >= BLOCK_BASE && code < OUTPUT_BASE) {
            if (textRun) { tokens.push({ kind: 'text', text: textRun }); textRun = ''; }
            const statement = statements[code - BLOCK_BASE] || '';
            tokens.push({ kind: blockKind(statement), once: rendersOnce(statement) });
        } else {
            textRun += ch;
        }
    }
    if (textRun) tokens.push({ kind: 'text', text: textRun });

    let i = 0;
    const sequence = () => {
        const nodes = [];
        while (i < tokens.length) {
            const t = tokens[i];
            if (t.kind === 'text') { nodes.push(t.text); i += 1; continue; }
            if (t.kind === 'else' || t.kind === 'close') return nodes;
            const { once } = t;
            i += 1; // open
            const branches = [sequence()];
            while (i < tokens.length && tokens[i].kind === 'else') { i += 1; branches.push(sequence()); }
            if (i < tokens.length && tokens[i].kind === 'close') i += 1;
            nodes.push({ branches, once });
        }
        return nodes;
    };
    const nodes = [];
    while (i < tokens.length) {
        nodes.push(...sequence());
        if (i < tokens.length) i += 1; // an else or close with no open block in this value
    }
    return nodes;
}

/*
 * A URL's scheme is decided by what comes before its first "/", "?" or "#". Only
 * literal text may decide it, or one of the expressions the default theme starts
 * its URLs with ({{baseUrl}}, {{basePath}}, ...), which render a portal path. Any
 * other expression there could output "javascript:".
 */
function checkUrlRendering(rendering, statements, allowedStarts) {
    // eslint-disable-next-line no-control-regex
    let r = rendering.replace(/^[\u0000-\u0020]+/, '');
    // An allowed start can render as empty (a missing ../baseUrl at the top level),
    // so it only settles the scheme when a path, query or fragment follows it, or
    // nothing does. Otherwise what follows is checked as if it started the URL.
    let started = false;
    for (;;) {
        const first = r.charCodeAt(0);
        if (!(first >= OUTPUT_BASE && first < OUTPUT_BASE + MAX_STATEMENTS)) break;
        if (!allowedStarts.has(normalizeStatement(statements[first - OUTPUT_BASE]))) break;
        r = r.slice(1);
        started = true;
    }
    if (started && (r === '' || /^[/?#]/.test(r))) return null;
    const cut = r.search(/[/?#]/);
    const schemeRegion = cut < 0 ? r : r.slice(0, cut);
    if (/[\uF000-\uFFEF]/.test(schemeRegion)) return 'a template expression where the URL scheme is decided';
    if (isScriptUrl(r.replace(/[\uF000-\uFFEF]/g, ''))) return 'script URL';
    return null;
}

function renderings(nodes) {
    let acc = [''];
    for (const node of nodes) {
        if (typeof node === 'string') { acc = acc.map((a) => a + node); continue; }
        const options = new Set(['']);
        for (const branch of node.branches) {
            for (const r of renderings(branch)) options.add(r && !node.once ? REPEAT_MARK + r : r);
        }
        const next = [];
        for (const a of acc) for (const o of options) next.push(a + o);
        if (next.length > MAX_RENDERINGS) {
            reject('a URL value with too many conditional parts to check');
        }
        acc = next;
    }
    return acc;
}

const restore = (value, statements) => value.replace(ANY_STATEMENT_RE, (ch) => {
    const code = ch.charCodeAt(0);
    return statements[code - (code >= OUTPUT_BASE ? OUTPUT_BASE : BLOCK_BASE)] || '';
});

const normalizeStatement = (statement) => String(statement || '').replace(/\s+/g, ' ').trim();
// Unescaped output: {{{x}}}, {{&x}}, and both with ~ whitespace control.
const isRawOutput = (statement) => /^\{\{~?[{&]/.test(statement);

const normalizeHandler = (name, value) => `${name.toLowerCase()}=${String(value).replace(/\s+/g, ' ').trim()}`;

// What a browser would read as the URL's scheme. htmlparser2 has already decoded
// character references; whitespace and control characters are ignored in a scheme.
function isScriptUrl(value) {
    // eslint-disable-next-line no-control-regex
    const v = String(value).replace(/[\u0000- \u007f-\u009f]/g, '').toLowerCase();
    return v.startsWith('javascript:') || v.startsWith('vbscript:') || v.startsWith('data:text/html');
}

/**
 * Every attribute of every tag in the template, as a browser will see it once
 * Handlebars has rendered it. Throws a CustomError for a template whose markup
 * cannot be checked: an expression that could form an attribute name, an unquoted
 * expression value, or a tag left open at the end of the file.
 */
function readAttributesWithStatements(strContent) {
    const { text, statements } = markStatements(strContent);
    if (STATEMENT_AS_TAG_RE.test(text)) reject('a template expression used as a tag name');
    const found = [];
    let problem = null;
    let openTag = null;
    let tagName = '';
    let depth = 0;

    const parser = new Parser({
        onopentagname(name) {
            depth += 1;
            if (depth > MAX_DEPTH) reject(`elements nested more than ${MAX_DEPTH} deep`);
            tagName = name;
            openTag = name;
            if (HAS_STATEMENT_RE.test(name)) problem = problem || `a template expression in the tag name <${restore(name, statements)}>`;
        },
        onattribute(rawName, rawValue, quote) {
            const shownName = restore(rawName, statements);
            if (OUTPUT_CHAR_RE.test(rawName)) {
                problem = problem || `a template expression in the attribute name ${shownName} of <${tagName}>`;
                return;
            }
            const wrapped = WRAPPED_NAME_RE.exec(rawName);
            if (!wrapped) {
                problem = problem || `a template block that joins into the attribute name ${shownName} of <${tagName}>`;
                return;
            }
            const name = wrapped[1].toLowerCase();
            if (!name) return; // a block tag on its own between attributes
            // The attribute as written, before character references are decoded.
            const source = text.slice(parser.startIndex, parser.endIndex);
            const eq = source.indexOf('=');
            const valueSource = eq < 0 ? '' : source.slice(eq + 1);
            if (!quote && HAS_STATEMENT_RE.test(valueSource)) {
                problem = problem || `an unquoted template expression in the ${name} attribute of <${tagName}>`;
                return;
            }
            found.push({
                name,
                rawValue,
                source,
                original: restore(rawValue, statements),
                tag: tagName,
            });
        },
        onopentag() {
            openTag = null;
        },
        onclosetag() {
            depth -= 1;
        },
    }, { decodeEntities: true, lowerCaseAttributeNames: false });
    parser.write(text);
    parser.end();

    if (problem) reject(problem);
    if (openTag !== null) reject(`a <${restore(openTag, statements)}> tag left open at the end of the file`);
    return { found, statements };
}

function listTemplates(dir) {
    let out = [];
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) out = out.concat(listTemplates(full));
        else if (entry.isFile() && entry.name.endsWith('.hbs')) out.push(full);
    }
    return out;
}

let defaults = null;

// The names an expression reads (baseUrl, ../baseUrl, @root.baseUrl → "baseUrl"),
// outside string literals.
function readNames(statement) {
    const inner = String(statement).replace(/^\{\{\{?~?/, '').replace(/~?\}\}\}?$/, '')
        .replace(/"[^"]*"|'[^']*'/g, ' ');
    const names = new Set();
    for (const m of inner.matchAll(/(?:\.\.\/)*(?:@root\.)?([A-Za-z_$][\w$-]*)/g)) names.add(m[1]);
    return names;
}

/**
 * What the packaged default theme does that a theme may do too: the event-handler
 * attributes it uses, the expressions it starts URLs with, and the names those
 * expressions read.
 * @returns {{ handlers: Set<string>, urlStarts: Set<string>, urlNames: Set<string> }}
 */
function defaultTheme() {
    if (defaults) return defaults;
    const handlers = new Set();
    const urlStarts = new Set();
    const rawInAttributes = new Set();
    try {
        for (const file of listTemplates(DEFAULT_THEME_DIR)) {
            const { found, statements } = readAttributesWithStatements(fs.readFileSync(file, 'utf8'));
            for (const { name, original, rawValue } of found) {
                if (name.startsWith('on')) handlers.add(normalizeHandler(name, original));
                for (const ch of rawValue) {
                    const code = ch.charCodeAt(0);
                    if (code >= OUTPUT_BASE && code < OUTPUT_BASE + MAX_STATEMENTS
                        && isRawOutput(statements[code - OUTPUT_BASE])) {
                        rawInAttributes.add(`${name}=${normalizeStatement(statements[code - OUTPUT_BASE])}`);
                    }
                }
                if (!URL_ATTRIBUTES.has(name)) continue;
                for (const r of renderings(parseValue(rawValue, statements))) {
                    const first = r.trimStart().charCodeAt(0);
                    if (first >= OUTPUT_BASE && first - OUTPUT_BASE < statements.length) {
                        urlStarts.add(normalizeStatement(statements[first - OUTPUT_BASE]));
                    }
                }
            }
        }
    } catch (error) {
        // Fail this upload and keep nothing: a partial policy would refuse what the
        // default theme allows until a restart. The next upload scans again.
        logger.error('Could not read the default theme for the template check', { error: error.message });
        throw new CustomError(500, constants.ERROR_CODE[500], 'Could not read the default theme to check the uploaded theme');
    }
    const urlNames = new Set();
    for (const start of urlStarts) for (const n of readNames(start)) urlNames.add(n);
    defaults = { handlers, urlStarts, urlNames, rawInAttributes };
    return defaults;
}

const allowedHandlers = () => defaultTheme().handlers;

/*
 * The expressions allowed to start a URL read portal values such as baseUrl. A
 * template must not redefine those names: let sets names from its arguments,
 * "as |name|" block parameters shadow them, and a partial's hash arguments
 * replace them in its context.
 */
// One statement's tokens from the Handlebars lexer, so strings with escaped quotes
// ("a\\" b=") are read as Handlebars reads them.
function statementTokens(statement) {
    const lexer = Handlebars.Parser.lexer;
    const names = Handlebars.Parser.terminals_;
    lexer.setInput(String(statement));
    const tokens = [];
    for (;;) {
        let token;
        try {
            token = lexer.lex();
        } catch {
            reject(`template syntax that Handlebars cannot read: ${statement}`);
        }
        const name = typeof token === 'number' ? names[token] : token;
        if (name === 'EOF') return tokens;
        tokens.push({ name, text: lexer.yytext });
    }
}

// The name Handlebars gives an identifier: one pair of brackets is removed
// ([baseUrl] is baseUrl). The lexer has already unescaped "\\]".
const idName = (text) => (/^\[.*\]$/.test(text) ? text.slice(1, -1) : text);

// A path argument starting at tokens[i], as its segments: { data, ids: [{ raw, name }] }
// with name as Handlebars reads each segment ([baseUrl] is baseUrl), or null.
function pathAt(tokens, i) {
    let j = i;
    const data = tokens[j]?.name === 'DATA';
    if (data) j += 1;
    if (tokens[j]?.name !== 'ID') return null;
    const ids = [{ raw: tokens[j].text, name: idName(tokens[j].text) }];
    j += 1;
    while (tokens[j]?.name === 'SEP' && tokens[j + 1]?.name === 'ID') {
        ids.push({ raw: tokens[j + 1].text, name: idName(tokens[j + 1].text) });
        j += 2;
    }
    return { data, ids };
}

// The path reads the same property as the name given: baseUrl, [baseUrl], one or
// more ../ before it, @root., this. or ./ before it. Scope segments count only
// unbracketed ([..] is a property named ".."); [baseUrl!] is a different property.
function forwardsSameName(path, name) {
    if (!path) return false;
    const { data, ids } = path;
    if (ids[ids.length - 1].name !== name) return false;
    const scope = ids.slice(0, -1).map((id) => id.raw);
    if (data) return scope.length === 1 && scope[0] === 'root';
    return scope.length === 0
        || scope.every((s) => s === '..')
        || (scope.length === 1 && (scope[0] === 'this' || scope[0] === '.'));
}

function redefinedUrlName(statement, urlNames) {
    const tokens = statementTokens(statement);
    const defined = [];
    // {{#let "name" …}} sets the name given as its first argument ({{#[let] …}} is
    // the same helper). A name decided at render time ((concat …), a path) could be
    // any name, so it must be a string literal.
    const opens = tokens[0]?.name === 'OPEN_BLOCK' || tokens[0]?.name === 'OPEN';
    if (opens && tokens[1]?.name === 'ID' && idName(tokens[1].text) === 'let') {
        if (tokens[2]?.name !== 'STRING') reject(`a let block whose name is not a string literal: ${statement}`);
        defined.push(tokens[2].text);
    }
    for (let i = 0; i < tokens.length; i += 1) {
        // Hash arguments: let sets them, and a partial's become its context
        // ({{> link baseUrl="…"}}). Passing the same value on (baseUrl=baseUrl, as
        // the default layout does) keeps it.
        if (tokens[i].name === 'ID' && tokens[i + 1]?.name === 'EQUALS') {
            const key = idName(tokens[i].text);
            if (!forwardsSameName(pathAt(tokens, i + 2), key)) defined.push(key);
        }
        // "as |a b|" block parameters shadow names inside the block.
        if (tokens[i].name === 'OPEN_BLOCK_PARAMS') {
            for (let j = i + 1; j < tokens.length && tokens[j].name === 'ID'; j += 1) defined.push(idName(tokens[j].text));
        }
    }
    return defined.find((name) => urlNames.has(name)) || null;
}

function reject(detail) {
    logger.error('Theme template validation failed', { detail });
    throw new CustomError(400, constants.ERROR_CODE[400], `Not allowed in uploaded themes: ${detail}`);
}

/**
 * Refuses a theme template that carries script outside a <script> tag.
 * @param {string} strContent the template text
 * @throws {CustomError} 400 naming the first thing refused
 */
function validateTemplateAttributes(strContent) {
    const { found, statements } = readAttributesWithStatements(strContent);
    const { handlers: allowed, urlStarts, urlNames, rawInAttributes } = defaultTheme();
    for (const statement of statements) {
        const name = redefinedUrlName(statement, urlNames);
        if (name) reject(`a template expression that redefines ${name}: ${statement}`);
    }
    for (const { name, rawValue, source, original, tag } of found) {
        // The parser decodes a reference even without its ";" ("&#11" is a control
        // character), so a reference split by an expression ("&#11{{#if a}}5{{/if}};")
        // is looked for in the attribute as written. The browser decodes the joined
        // reference only after Handlebars has rendered it.
        if (SPLIT_REFERENCE_RE.test(source)) {
            reject(`a template expression inside a character reference in the ${name} attribute of <${tag}>`);
        }
        // {{{ }}} is not escaped: a value containing a quote would end the attribute
        // and add another one. Only the default theme's own uses are allowed.
        for (const ch of rawValue) {
            const code = ch.charCodeAt(0);
            if (code < OUTPUT_BASE || code >= OUTPUT_BASE + MAX_STATEMENTS) continue;
            const statement = statements[code - OUTPUT_BASE];
            if (isRawOutput(statement) && !rawInAttributes.has(`${name}=${normalizeStatement(statement)}`)) {
                reject(`unescaped template output ${statement} in the ${name} attribute of <${tag}>; use {{ }}`);
            }
        }
        if (name.startsWith('on')) {
            if (!allowed.has(normalizeHandler(name, original))) {
                reject(`event handler attribute ${name} on <${tag}>`);
            }
        } else if (BLOCKED_ATTRIBUTES.has(name)) {
            reject(`${name} attribute on <${tag}>`);
        } else if (URL_ATTRIBUTES.has(name)) {
            for (const rendering of renderings(parseValue(rawValue, statements))) {
                const problem = checkUrlRendering(rendering, statements, urlStarts);
                if (problem) reject(`${problem} in the ${name} attribute of <${tag}>`);
            }
        }
    }
}

module.exports = { validateTemplateAttributes, _allowedHandlers: allowedHandlers };
