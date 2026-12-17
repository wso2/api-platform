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

'use strict';

/*
 * Subscription plan conditions, validated by the same rules as the Platform API. A built-in
 * condition (request-count, tool-call-count, token-count) has the id its type fixes and its
 * windows as params; a custom condition has an id of its own and key-value pairs as params.
 */

const { ValidationError } = require('./errors/customErrors');

const TYPE = Object.freeze({
    REQUEST_COUNT: 'request-count',
    TOOL_CALL_COUNT: 'tool-call-count',
    TOKEN_COUNT: 'token-count',
    CUSTOM: 'custom',
});

const BUILT_IN_IDS = Object.freeze({
    [TYPE.REQUEST_COUNT]: 'requests',
    [TYPE.TOOL_CALL_COUNT]: 'tool-calls',
    [TYPE.TOKEN_COUNT]: 'tokens',
});

const MAX_CONDITIONS = 20;
const MAX_WINDOWS = 10;
const MAX_CUSTOM_PARAMS_BYTES = 4096;
const TIME_UNITS = ['MINUTE', 'HOUR', 'DAY', 'MONTH'];
const ON_EXCEED = ['reject', 'allow'];
const TOKEN_TYPES = ['total', 'prompt', 'completion'];
const CUSTOM_ID_PATTERN = /^[a-z][a-z0-9-]{0,62}$/;
const WINDOW_MINUTES = { MINUTE: 1, HOUR: 60, DAY: 24 * 60 };
// The conditions older clients send and read as `limits`, and the limit type of each.
const LEGACY_LIMIT_TYPES = Object.freeze({ [TYPE.REQUEST_COUNT]: 'REQUEST_COUNT' });
// The limit type of each condition kept in subscription_plan_limits by earlier releases: also the
// TOTAL_TOKEN_COUNT limits, a token-count condition counting total tokens.
const STORED_LIMIT_TYPES = Object.freeze({ ...LEGACY_LIMIT_TYPES, [TYPE.TOKEN_COUNT]: 'TOTAL_TOKEN_COUNT' });

const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);
const isBuiltInId = (id) => Object.values(BUILT_IN_IDS).includes(id);

/**
 * Names a window by its length, so 60 MINUTE and 1 HOUR match. Months match only months. The length
 * is multiplied exactly (BigInt), so lengths past Number's exact range still compare by their real length.
 */
function windowKey(amount, unit) {
    if (!(unit in WINDOW_MINUTES)) return `M${amount}`;
    // A whole amount is multiplied exactly. A fractional one (an earlier release could store 1.5) is
    // only read, never written now, and stays readable with plain arithmetic.
    return Number.isInteger(amount)
        ? `m${BigInt(WINDOW_MINUTES[unit]) * BigInt(amount)}`
        : `m${WINDOW_MINUTES[unit] * amount}`;
}

function checkKnownKeys(field, obj, allowed) {
    const unknown = Object.keys(obj).find((k) => !allowed.includes(k));
    if (unknown !== undefined) {
        throw new ValidationError(`${field}: invalid params: unknown field "${unknown}"`);
    }
}

function normalizeLimitParams(field, type, params) {
    if (params === undefined || params === null) {
        throw new ValidationError(`${field}: params with at least one limit is required`);
    }
    if (!isObject(params)) {
        throw new ValidationError(`${field}: invalid params: params must be an object`);
    }
    checkKnownKeys(field, params, ['limits', 'onExceed', 'tokenType']);
    const { limits, onExceed, tokenType } = params;
    if (limits !== undefined && limits !== null && !Array.isArray(limits)) {
        throw new ValidationError(`${field}: invalid params: limits must be a list`);
    }
    if (!limits || limits.length === 0) {
        throw new ValidationError(`${field}: params.limits needs at least one limit`);
    }
    if (limits.length > MAX_WINDOWS) {
        throw new ValidationError(`${field}: a condition can have at most ${MAX_WINDOWS} limits`);
    }
    const seen = new Set();
    const windows = limits.map((w, j) => {
        const limitField = `${field}.params.limits[${j}]`;
        if (!isObject(w)) throw new ValidationError(`${limitField}: invalid params: a limit must be an object`);
        checkKnownKeys(field, w, ['count', 'timeAmount', 'timeUnit']);
        const count = w.count ?? 0;
        if (!Number.isSafeInteger(count)) throw new ValidationError(`${limitField}: count must be a whole number`);
        if (count < 1) throw new ValidationError(`${limitField}: count must be at least 1`);
        let timeAmount = w.timeAmount ?? 0;
        if (!Number.isSafeInteger(timeAmount)) throw new ValidationError(`${limitField}: timeAmount must be a whole number`);
        if (timeAmount === 0) timeAmount = 1;
        else if (timeAmount < 0) throw new ValidationError(`${limitField}: timeAmount must be at least 1`);
        if (w.timeUnit !== undefined && w.timeUnit !== null && typeof w.timeUnit !== 'string') {
            throw new ValidationError(`${limitField}: timeUnit must be one of MINUTE, HOUR, DAY or MONTH`);
        }
        const timeUnit = String(w.timeUnit ?? '').trim().toUpperCase();
        if (!TIME_UNITS.includes(timeUnit)) {
            throw new ValidationError(`${limitField}: timeUnit must be one of MINUTE, HOUR, DAY or MONTH`);
        }
        const key = windowKey(timeAmount, timeUnit);
        if (seen.has(key)) {
            throw new ValidationError(`${limitField}: the condition already has a limit over ${timeAmount} ${timeUnit}; each limit needs a window of its own length`);
        }
        seen.add(key);
        return { count, timeAmount, timeUnit };
    });
    // A value that is given is checked as it is: false or 0 is refused, not taken as the default.
    const out = { limits: windows, onExceed: onExceed ?? 'reject' };
    if (!ON_EXCEED.includes(out.onExceed)) {
        throw new ValidationError(`${field}: params.onExceed must be reject or allow`);
    }
    if (type === TYPE.TOKEN_COUNT) {
        out.tokenType = tokenType ?? 'total';
        if (!TOKEN_TYPES.includes(out.tokenType)) {
            throw new ValidationError(`${field}: params.tokenType must be total, prompt or completion`);
        }
    } else if (tokenType !== undefined && tokenType !== null) {
        throw new ValidationError(`${field}: params.tokenType is for token-count conditions only`);
    }
    return out;
}

/**
 * Sorts object keys at every level, so equal params are written as equal JSON. Every value written
 * takes at least one byte of JSON, so a walk past `maxNodes` values is over the size limit: it stops
 * there and returns null, before a value reached many times (a reused YAML alias) is copied out.
 */
function sortKeys(value, maxBytes = Infinity) {
    // Counts the bytes of every key and scalar as it walks, and stops once past maxBytes, so a YAML
    // value reused through many aliases is refused before it is ever expanded into a large string.
    let bytes = 0;
    const add = (n) => { bytes += n; if (bytes > maxBytes) throw sortKeys.TOO_LARGE; };
    const walk = (v) => {
        add(1);
        if (typeof v === 'number' && !Number.isFinite(v)) throw sortKeys.NOT_FINITE;
        if (typeof v === 'string') add(Buffer.byteLength(v, 'utf8'));
        if (Array.isArray(v)) return v.map(walk);
        if (!isObject(v)) return v;
        return Object.fromEntries(Object.keys(v).sort().map((k) => { add(Buffer.byteLength(k, 'utf8')); return [k, walk(v[k])]; }));
    };
    try {
        return walk(value);
    } catch (e) {
        if (e === sortKeys.TOO_LARGE) return null;
        throw e;
    }
}
sortKeys.TOO_LARGE = Symbol('too large');
sortKeys.NOT_FINITE = Symbol('not finite');

function normalizeCustomParams(field, params) {
    if (params === undefined || params === null) {
        throw new ValidationError(`${field}: params is required; send {} for a custom condition with no values`);
    }
    if (!isObject(params)) {
        throw new ValidationError(`${field}: params must be a JSON object of key-value pairs`);
    }
    if (Object.keys(params).some((k) => k.trim() === '')) {
        throw new ValidationError(`${field}: params has an empty key`);
    }
    let out;
    try {
        out = sortKeys(params, MAX_CUSTOM_PARAMS_BYTES);
    } catch (e) {
        if (e === sortKeys.NOT_FINITE) throw new ValidationError(`${field}: params can't hold an infinite or NaN number`);
        throw e;
    }
    if (out === null || Buffer.byteLength(JSON.stringify(out), 'utf8') > MAX_CUSTOM_PARAMS_BYTES) {
        throw new ValidationError(`${field}: params must be at most ${MAX_CUSTOM_PARAMS_BYTES} bytes`);
    }
    return out;
}

/**
 * Validates a plan's conditions and returns them with the defaults filled in. Throws a
 * ValidationError with the Platform API's message for the first problem found.
 */
// A plan's conditions are kept in one order: the request-count condition, the tool-call-count one,
// the token-count one, then the custom conditions by id, A to Z.
const CONDITION_TYPE_RANK = Object.freeze({ [TYPE.REQUEST_COUNT]: 0, [TYPE.TOOL_CALL_COUNT]: 1, [TYPE.TOKEN_COUNT]: 2 });

/** The conditions in their one order (a new array; the given one is left as it is). */
function sortConditions(conditions) {
    const rank = (c) => (Object.prototype.hasOwnProperty.call(CONDITION_TYPE_RANK, c.type) ? CONDITION_TYPE_RANK[c.type] : 3);
    return [...conditions].sort((a, b) => rank(a) - rank(b)
        || String(a.id).toLowerCase().localeCompare(String(b.id).toLowerCase(), 'en')
        || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
}

function normalizeConditions(conditions) {
    if (!Array.isArray(conditions)) {
        throw new ValidationError('conditions must be a list');
    }
    if (conditions.length > MAX_CONDITIONS) {
        throw new ValidationError(`a plan can have at most ${MAX_CONDITIONS} conditions`);
    }
    const seenIds = new Set();
    return sortConditions(conditions.map((c, i) => {
        const field = `conditions[${i}]`;
        if (!isObject(c)) throw new ValidationError(`${field}: a condition must be an object`);
        const type = typeof c.type === 'string' ? c.type.trim() : '';
        let id = typeof c.id === 'string' ? c.id.trim() : '';
        let params;
        if (Object.prototype.hasOwnProperty.call(BUILT_IN_IDS, type)) {
            const fixedId = BUILT_IN_IDS[type];
            if (id !== '' && id !== fixedId) {
                throw new ValidationError(`${field}: the id of a ${type} condition is ${fixedId}`);
            }
            if (seenIds.has(fixedId)) {
                throw new ValidationError(`${field}: a plan can have only one ${type} condition`);
            }
            id = fixedId;
            params = normalizeLimitParams(field, type, c.params);
        } else if (type === TYPE.CUSTOM) {
            if (!CUSTOM_ID_PATTERN.test(id)) {
                throw new ValidationError(`${field}: a custom condition needs an id of lowercase letters, digits and hyphens, starting with a letter (at most 63 characters)`);
            }
            if (isBuiltInId(id)) {
                throw new ValidationError(`${field}: ${id} is the id of a built-in condition`);
            }
            if (seenIds.has(id)) {
                throw new ValidationError(`${field}: the plan already has a condition ${id}`);
            }
            params = normalizeCustomParams(field, c.params);
        } else if (type === '') {
            throw new ValidationError(`${field}: type is required`);
        } else {
            throw new ValidationError(`${field}: type must be one of request-count, tool-call-count, token-count or custom`);
        }
        seenIds.add(id);
        return { id, type, params };
    }));
}

/**
 * The windows of a plan's limits (DAO rows or request limits) for a request-count or token-count
 * condition: its REQUEST_COUNT or TOTAL_TOKEN_COUNT limits. Unit-less limits are per minute. Unlimited
 * and unsupported limits are left out, and limits of the same length keep the strictest count. A client's
 * update (strict) with more than ten lengths is refused; stored rows are all kept, so a plan saved with
 * more than ten before the limit existed loses none of them: saving it back is refused until it has ten.
 */
function windowsFromLimits(limits, type = TYPE.REQUEST_COUNT, { strict = false } = {}) {
    const windows = [];
    const seen = new Map();
    for (const l of limits || []) {
        const limitType = String(l.limit_type ?? l.limitType ?? 'REQUEST_COUNT').toUpperCase();
        const count = Number(l.limit_count ?? l.limitCount);
        if (limitType !== STORED_LIMIT_TYPES[type] || !Number.isInteger(count) || count < 1) continue;
        // A stored limit with no unit came from the YAML shorthand (requestCount), which is per minute.
        const unit = String(l.time_unit ?? l.timeUnit ?? '').trim().toUpperCase() || 'MINUTE';
        if (!TIME_UNITS.includes(unit)) {
            // A client's update is refused rather than storing the plan without this quota.
            if (strict) {
                throw new ValidationError(`limits: timeUnit must be ${TIME_UNITS.join(', ')}; ${unit} is not supported`);
            }
            continue;
        }
        const amount = Math.max(1, Number(l.time_amount ?? l.timeAmount) || 1);
        const key = windowKey(amount, unit);
        // Two limits over the same length: the stricter one is kept.
        if (seen.has(key)) { const w = seen.get(key); w.count = Math.min(w.count, count); continue; }
        // A client's update is refused rather than losing a quota.
        if (strict && windows.length === MAX_WINDOWS) {
            throw new ValidationError(`limits: a plan can have at most ${MAX_WINDOWS} request limits of different lengths`);
        }
        const w = { count, timeAmount: amount, timeUnit: unit };
        seen.set(key, w);
        windows.push(w);
    }
    return windows;
}

/** The `type` condition (request-count or token-count) of the windows, or null when there are none (unlimited). */
function limitCondition(type, windows, onExceed = 'reject') {
    if (!windows || windows.length === 0) return null;
    return { id: BUILT_IN_IDS[type], type, params: { limits: windows, onExceed } };
}

/** Replaces the `type` condition with `condition`, or removes it when null; keeps the others. */
function withCondition(conditions, type, condition) {
    const index = conditions.findIndex((c) => c.type === type);
    const others = conditions.filter((c) => c.type !== type);
    if (!condition) return others;
    if (index === -1) return [condition, ...others];
    others.splice(index, 0, condition);
    return others;
}

/**
 * The conditions after `limits` sent alone, by a client that predates conditions: they set the
 * request-count condition, keeping its onExceed, and keep the others. A new one goes first. Other
 * limit types (EVENT_COUNT, BANDWIDTH) have no condition.
 */
function conditionsFromLimits(current, limits, { strict = false } = {}) {
    const type = TYPE.REQUEST_COUNT;
    const onExceed = current.find((c) => c.type === type)?.params?.onExceed;
    return withCondition(current, type, limitCondition(type, windowsFromLimits(limits, type, { strict }), onExceed));
}

/**
 * The conditions of a plan saved before conditions, from its subscription_plan_limits rows: request-count
 * and a total token-count. Other limit types (EVENT_COUNT, BANDWIDTH) have no condition.
 */
function conditionsFromStoredLimits(limits) {
    const tokens = limitCondition(TYPE.TOKEN_COUNT, windowsFromLimits(limits, TYPE.TOKEN_COUNT));
    const conditions = conditionsFromLimits([], limits);
    if (tokens) conditions.push({ ...tokens, params: { ...tokens.params, tokenType: 'total' } });
    return conditions;
}

/**
 * The subscription_plan_limits rows that hold a plan's conditions in a database not upgraded yet, or
 * null when a condition can't be kept there (another type, a token type other than total, or onExceed: allow).
 */
function storedLimitsFromConditions(conditions) {
    const storable = (c) => STORED_LIMIT_TYPES[c.type] && c.params?.onExceed !== 'allow'
        && (c.type !== TYPE.TOKEN_COUNT || (c.params?.tokenType ?? 'total') === 'total');
    if (!conditions.every(storable)) return null;
    return conditions.flatMap((c) => c.params.limits.map((w) => ({
        limitType: STORED_LIMIT_TYPES[c.type],
        limitCount: w.count,
        timeUnit: w.timeUnit,
        timeAmount: w.timeAmount,
    })));
}

/** The REQUEST_COUNT limits that mirror a plan's request-count condition. */
function legacyLimitsFromConditions(conditions) {
    return conditions.filter((c) => LEGACY_LIMIT_TYPES[c.type]).flatMap((c) => c.params.limits.map((w) => ({
        limitType: LEGACY_LIMIT_TYPES[c.type],
        limitCount: w.count,
        timeUnit: w.timeUnit,
        timeAmount: w.timeAmount,
    })));
}

const DISPLAY_LIMIT_TYPES = Object.freeze({
    [TYPE.REQUEST_COUNT]: () => 'REQUEST_COUNT',
    [TYPE.TOOL_CALL_COUNT]: () => 'TOOL_CALL_COUNT',
    [TYPE.TOKEN_COUNT]: (params) => ({ prompt: 'PROMPT_TOKEN_COUNT', completion: 'COMPLETION_TOKEN_COUNT' }[params.tokenType] || 'TOTAL_TOKEN_COUNT'),
});

/**
 * The limits to show for a plan, in the {limitType, limitCount, timeAmount, timeUnit} shape the
 * plan cards render: each window of its built-in conditions.
 */
function displayLimits(conditions) {
    const out = [];
    for (const c of conditions || []) {
        const limitType = DISPLAY_LIMIT_TYPES[c.type];
        if (!limitType) continue;
        for (const w of c.params?.limits || []) {
            out.push({ limitType: limitType(c.params), limitCount: w.count, timeAmount: w.timeAmount, timeUnit: w.timeUnit });
        }
    }
    return out;
}

const CHIP_NAMES = { [TYPE.REQUEST_COUNT]: 'Requests', [TYPE.TOOL_CALL_COUNT]: 'Tool calls', [TYPE.TOKEN_COUNT]: 'Tokens' };
const TOKEN_NAMES = { total: 'Tokens', prompt: 'Prompt tokens', completion: 'Completion tokens' };
const SHORT_UNITS = { MINUTE: 'min', HOUR: 'hr', DAY: 'day', MONTH: 'mo' };

/**
 * One chip per limit window for the plans table (a request count with two windows is two chips), and
 * one per custom condition, with its values for the "+N" hover card.
 */
const conditionChips = (conditions) => (conditions || []).flatMap((c) => {
    const params = c.params || {};
    if (c.type === TYPE.CUSTOM) {
        // The reserved "policy" key names the policy that enforces the condition: shown as "policy = name version".
        const values = Object.entries(params).map(([k, v]) => (k === 'policy' && v && typeof v === 'object' && typeof v.name === 'string'
            ? `policy = ${v.name} ${v.version || 'v1'}`
            : `${k} = ${typeof v === 'string' ? v : JSON.stringify(v)}`));
        return [{ label: 'Custom', first: c.id, details: values.length ? values : ['No values'], custom: true }];
    }
    const name = c.type === TYPE.TOKEN_COUNT ? TOKEN_NAMES[params.tokenType] || 'Tokens' : CHIP_NAMES[c.type] || c.type;
    const windows = (params.limits || []).map((w) =>
        `${Number(w.count).toLocaleString('en-US')} / ${w.timeAmount > 1 ? w.timeAmount + ' ' : ''}${SHORT_UNITS[w.timeUnit] || String(w.timeUnit).toLowerCase()}`);
    const allowed = params.onExceed === 'allow' ? ['Allowed past the limit'] : [];
    if (windows.length === 0) return [{ label: name, first: 'No limit', details: ['No limit'] }];
    return windows.map((window) => ({ label: name, first: window, details: [window, ...allowed] }));
});

const UNIT_WORDS = { MINUTE: 'minute', HOUR: 'hour', DAY: 'day', MONTH: 'month' };
const LINE_WHAT = { [TYPE.REQUEST_COUNT]: 'requests', [TYPE.TOOL_CALL_COUNT]: 'tool calls' };
const TOKEN_WHAT = { total: 'tokens', prompt: 'prompt tokens', completion: 'completion tokens' };

/**
 * One line per limit, as plan cards show them to subscribers ("1,000 requests / hour"), flagged when
 * the plan lets calls through past it. Custom conditions are for policies, not subscribers, so they
 * have no line.
 */
const limitLines = (conditions) => {
    const lines = builtInLimitLines(conditions);
    // A plan with only custom conditions still has rules a policy applies: not "Unlimited".
    if ((conditions || []).some((c) => c.type === TYPE.CUSTOM)) lines.push({ text: 'Additional conditions apply' });
    return lines;
};

const builtInLimitLines = (conditions) => (conditions || []).flatMap((c) => {
    if (c.type === TYPE.CUSTOM) return [];
    const params = c.params || {};
    const what = c.type === TYPE.TOKEN_COUNT ? TOKEN_WHAT[params.tokenType] || 'tokens' : LINE_WHAT[c.type] || c.type;
    return (params.limits || []).map((w) => {
        const word = UNIT_WORDS[w.timeUnit] || String(w.timeUnit).toLowerCase();
        const window = w.timeAmount > 1 ? `${w.timeAmount} ${word}s` : word;
        return { text: `${Number(w.count).toLocaleString('en-US')} ${what} / ${window}`, allow: params.onExceed === 'allow' };
    });
});

module.exports = {
    conditionChips,
    limitLines,
    displayLimits,
    TYPE,
    BUILT_IN_IDS,
    STORED_LIMIT_TYPES,
    normalizeConditions,
    sortConditions,
    windowsFromLimits,
    limitCondition,
    withCondition,
    conditionsFromLimits,
    conditionsFromStoredLimits,
    storedLimitsFromConditions,
    legacyLimitsFromConditions,
};
