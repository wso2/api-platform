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
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

const Handlebars = require('handlebars');
const { config } = require('../config/configLoader');
const constants = require('../utils/constants');
const { ownValue } = require('../utils/handlebarsUtils');
const { typeLabel } = require('../keymanagers/core/registry');

/** The label a table gives for a value, or undefined when it has none. */
const labelOf = (labels, value) => (Object.hasOwn(labels, value) ? labels[value] : undefined);

const helpers = {
    // The portal's hardcoded URL prefix (constants.ROUTE.BASE_PATH). Every absolute
    // asset/link in a template is written as `{{basePath}}/styles/...` rather than a
    // bare `/styles/...` so the single source of truth lives in constants and the 40+
    // asset references can't drift out of sync with the mount point in app.js.
    basePath: () => constants.ROUTE.BASE_PATH,

    // True only when the portal is running in file-based design mode. Partials use
    // it to disable nav/action buttons whose routes aren't served in design mode
    // (login, subscriptions, api-keys, api-workflows) so they don't lead to a 404.
    // Read from config at render time so it's correct regardless of which render
    // path (design vs. normal) produced the context.
    designMode: () => config.designMode?.enabled === true,

    // Array helpers
    filterByStatus: (array, status) => {
        if (!Array.isArray(array)) return [];
        if (!status || status === 'ALL') return array;
        const s = status.toLowerCase();
        return array.filter(item => item.status && item.status.toLowerCase() === s);
    },
    isEmpty: (arr) => !arr || arr.length === 0,
    filter: (array, property, value, include) => {
        if (!Array.isArray(array)) return [];
        const shouldInclude = typeof include === 'boolean' ? include : true;
        return array.filter(item => item && (shouldInclude ? item[property] === value : item[property] !== value));
    },
    contains: (array, value) => (Array.isArray(array) || typeof array === 'string') && array.includes(value),
    getSubIDs: (subAPIs) => JSON.stringify(subAPIs.map(api => api.subId)),
    every: function (array, key, options) {
        if (!Array.isArray(array)) return options.inverse(this);
        return array.every(item => item[key]);
    },
    some: function (array, key, options) {
        if (!Array.isArray(array)) return options.inverse(this);
        return array.some(item => item[key]);
    },

    // URL helpers
    urlEncode: (value) => encodeURIComponent(value ?? ''),

    // JSON helpers
    // Replace tags and line separators
    json: (context) => JSON.stringify(context ?? null)
        .replace(/</g, '\\u003c')
        .replace(/\u2028/g, '\\u2028')
        .replace(/\u2029/g, '\\u2029'),
    // As `json`, for a value the caller has already serialised; serialising it
    // again would double-encode it.
    scriptJson: (context) => (typeof context === 'string' ? context : JSON.stringify(context ?? null))
        .replace(/</g, '\\u003c')
        .replace(/\u2028/g, '\\u2028')
        .replace(/\u2029/g, '\\u2029'),
    // For embedding JSON inside HTML double-quoted attributes
    jsonAttr: (context) => new Handlebars.SafeString(Handlebars.escapeExpression(JSON.stringify(context ?? null))),

    // Subscription plan limit display helpers
    limitTypeLabel: (type) => {
        const map = {
            REQUEST_COUNT: 'req', EVENT_COUNT: 'events', BANDWIDTH: 'bytes', TOTAL_TOKEN_COUNT: 'tokens',
            TOOL_CALL_COUNT: 'tool calls', PROMPT_TOKEN_COUNT: 'prompt tokens', COMPLETION_TOKEN_COUNT: 'completion tokens',
        };
        return labelOf(map, String(type)) || String(type || '').toLowerCase().replace(/_/g, ' ');
    },
    timeUnitLabel: (unit) => {
        const map = { MINUTE: 'min', HOUR: 'hr', DAY: 'day', MONTH: 'mo' };
        return labelOf(map, String(unit)) || String(unit || '').toLowerCase();
    },
    jsonBeautify: (context) => typeof context === 'string' ? context : JSON.stringify(context ?? {}, null, 2),
    jsonSafeSubscriptions: function (context) {
        try {
            if (!Array.isArray(context)) return JSON.stringify([]);
            const maskToken = (t) => (!t || String(t).length <= 4) ? '****' : '****' + String(t).slice(-4);
            const safe = context.map((s) => ({
                subscriptionId: s.subscriptionId,
                subscriptionPlanName: s.subscriptionPlanName,
                status: s.status,
                customerName: s.customerName || s.customer || null,
                maskedToken: maskToken(s.subscriptionToken),
            }));
            return JSON.stringify(safe);
        } catch (e) {
            return JSON.stringify([]);
        }
    },

    // String helpers
    lowercase: (str) => typeof str === 'string' ? str.toLowerCase() : str,
    // The kind of artifact, as subscribers read it: MCP, REST, GraphQL and so on.
    apiTypeLabel: (type) => {
        const map = { mcp: 'MCP', restapi: 'REST', rest: 'REST', graphql: 'GraphQL', soap: 'SOAP', ws: 'WebSocket', websubapi: 'WebSub' };
        if (!type) return 'Unknown';
        return labelOf(map, String(type).toLowerCase()) || String(type);
    },
    isMcpType: (type) => String(type || '').toLowerCase() === 'mcp',
    // A date without its time, for "since" columns.
    formatDate: (value) => {
        if (value == null || value === '') return '';
        const d = new Date(value);
        return Number.isNaN(d.getTime()) ? String(value) : d.toLocaleDateString(undefined, { dateStyle: 'medium' });
    },
    // Display only. Used for identifiers that are lowercase by contract — driver
    // type ids, for one — so it must never be applied to a value being sent back.
    // The product name for a key manager driver `type`. Looked up rather than
    // capitalized: a type is a config token typed into TOML, so `capitalize`
    // turns "wso2is" into "Wso2is". The registry holds the label next to the
    // type, so there is no second table to keep in step. Resolved per call, not
    // at module load, because drivers register after the helpers are built.
    keyManagerTypeLabel: (type) => typeLabel(type),
    capitalize: (str) => typeof str === 'string' && str.length
        ? str.charAt(0).toUpperCase() + str.slice(1)
        : str,
    firstTwoLetters: (text) => typeof text === 'string' ? text.substring(0, 2).toUpperCase() : '',
    beforeSeparator: (value, separator) => typeof value === 'string' && typeof separator === 'string' ? value.split(separator)[0] : value,
    stripMdExtension: (value) => typeof value === 'string' && value.endsWith('.md') ? value.slice(0, -3) : value,
    startsWith: function (str, includeStr, options) {
        return typeof str === 'string' && str.startsWith(includeStr) ? options.fn(this) : options.inverse(this);
    },

    // Comparison / logic helpers
    eq: (a, b) => a === b || (a != null && b != null && (a === b.toString() || a.toString() === b)),
    compare: function (a, operator, b, options) {
        if (arguments.length < 4) throw new Error('Handlebars Helper "compare" needs 3 parameters');
        const ops = { '===': a === b, '!==': a !== b, '<': a < b, '>': a > b, '<=': a <= b, '>=': a >= b };
        if (!(operator in ops)) throw new Error(`Handlebars Helper "compare" doesn't know the operator ${operator}`);
        return ops[operator] ? options.fn(this) : options.inverse(this);
    },
    conditionalIf: (condition, value1, value2) => condition ? value1 : value2,
    and: function () {
        const args = Array.prototype.slice.call(arguments);
        const options = args.pop();
        return args.every(Boolean) ? options.fn(this) : options.inverse(this);
    },
    or: function (...args) {
        const vals = args.slice(0, -1);
        return vals.find(v => v) || vals[vals.length - 1];
    },
    in: function (value, options) {
        const rawValues = Array.isArray(options.hash.values) ? options.hash.values : options.hash.values.split(',');
        const match = rawValues.map(v => v.trim()).some(valid => value?.trim()?.includes(valid));
        return match ? options.fn(this) : options.inverse(this);
    },
    let: function (name, value, options) {
        const data = Handlebars.createFrame(options.data);
        data[name] = value;
        return options.fn({ ...options.hash, ...data });
    },

    // Object helpers
    // An object's own property only; see utils/handlebarsUtils.js.
    getValue: ownValue,

    // Display / formatting helpers
    isMiddle: (index, length) => index === Math.floor(length / 2),
    maskToken: (token) => (typeof token !== 'string' || token.length <= 4) ? '****' : '****' + token.slice(-4),
    isCurrentPlan: (planName, subs) => Array.isArray(subs) && !!planName && subs.some(s => (s.policyName || s.subscriptionPlanName) === planName),
    // Markdown views only: text as a code span. HTML escaping would show in it literally, so the text is kept
    // as it is, on one line, inside more backticks than it contains.
    mdCode: (...args) => {
        const text = args.slice(0, -1).map((part) => String(part ?? '')).join(' ').replace(/\s+/g, ' ').trim();
        const longest = Math.max(0, ...(text.match(/`+/g) || []).map((run) => run.length));
        const fence = '`'.repeat(longest + 1);
        const pad = longest ? ' ' : '';
        return new Handlebars.SafeString(`${fence}${pad}${text}${pad}${fence}`);
    },
    // The plan the user is subscribed to on this API, or '' (the Subscribe / Switch plan dialog's data-current).
    currentPlanId: (subs) => (Array.isArray(subs) && subs.length ? (subs[0].policyName || subs[0].subscriptionPlanName || '') : ''),
    // What the Subscribe / Switch plan dialog needs of each plan: its name and description, and whether it is paid.
    // A deprecated plan, or one the API no longer offers (both shown only to their subscribers), can't be picked.
    pickerPlans: (plans) => (Array.isArray(plans) ? plans : [])
        .filter(p => p && p.id && !p.deprecated && !p.withdrawn)
        .map(p => ({ id: p.id, displayName: p.displayName || p.id, description: p.description || '', paid: !!p.paid })),
    // Whether the user's current plan on this API is paid, deprecated and withdrawn plans included: the
    // Switch plan dialog has to know even when that plan is not among those it lists.
    currentPlanPaid: (plans, subs) => {
        const current = Array.isArray(subs) && subs.length ? (subs[0].policyName || subs[0].subscriptionPlanName) : '';
        return Boolean(current) && (Array.isArray(plans) ? plans : []).some(p => p && p.id === current && p.paid);
    },
    // Whether any of the plans can be subscribed to: a deprecated or withdrawn plan can't.
    hasOfferedPlans: (plans) => Array.isArray(plans) && plans.some(p => p && p.id && !p.deprecated && !p.withdrawn),
    currentYear: () => new Date().getFullYear(),
    pageHead: function(options) {
        if (this.slots) {
            this.slots.head = (this.slots.head || '') + options.fn(this);
        }
        return '';
    },
    pageScripts: function(options) {
        if (this.slots) {
            this.slots.scripts = (this.slots.scripts || '') + options.fn(this);
        }
        return '';
    },
    formatExpiresAt:  function (value) {
        // Accepts ISO-8601 strings, Unix seconds, or Unix milliseconds
        if (value == null || value === '') return '';
        const s = String(value).trim();
        if (/^\d+$/.test(s)) {
            const n = parseInt(s, 10);
            if (Number.isNaN(n)) return s;
            const d = String(n).length <= 10 ? new Date(n * 1000) : new Date(n);
            return Number.isNaN(d.getTime()) ? s : d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
        }
        const d = new Date(s);
        return Number.isNaN(d.getTime()) ? s : d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
    },
};

/** @param {object} [instance] The Handlebars instance to register the helpers on. */
function registerHelpers(instance = Handlebars) {
    Object.entries(helpers).forEach(([name, fn]) => instance.registerHelper(name, fn));
}

module.exports = { registerHelpers };
