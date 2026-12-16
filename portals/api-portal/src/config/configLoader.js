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

const path = require('path');
const fs = require('fs');
const crypto = require('crypto');
const toml = require('smol-toml');
const Handlebars = require('handlebars');
const { DEFAULTS } = require('./configDefaults');
const { snakeToCamelDeep, mergeOver, resolveConfigPaths } = require('./configMerge');
// Requires nothing from this module in return, so loading the grant table from the
// startup validation below cannot cycle.
const roleScopeMap = require('./roleScopeMap');
// Both are kept free of a top-level dependency back on this module, so they can
// participate in this bootstrap — see the note in keymanagers/core/httpClient.js.
require('../keymanagers/drivers'); // fills the driver registry before `type` is checked
const { validateKeyManagerConfig } = require('./keyManagerConfig');
const { assertDialable } = require('../keymanagers/core/httpClient');
const { compileAccessControl, setAccessControl } = require('../utils/destinationGuard');
// utils/constants.js imports nothing from this project, so pulling the route constants in here
// cannot create a cycle back through the config loader.
const routeConstants = require('../utils/constants');
// db/rebind.js is a pure helper module with no requires of its own (db/driver.js is
// what requires *this* module), so taking the dialect name table from it cannot cycle.
const { DIALECTS, DRIVER_ALIASES, normalizeDriver } = require('../db/rebind');
// Both health helpers are require-free apart from ipaddr.js, so neither can cycle.
const { parseDuration, formatDuration } = require('../health/duration');
const { parseAllowedClients } = require('../health/allowedClients');

// Load api-platform.env if present (silently ignored if absent)
try {
    require('dotenv').config({ path: path.join(process.cwd(), 'api-platform.env') });
} catch (_) {}

/**
 * Load and deep-merge one or more config.toml files, in the order given, with
 * last-wins precedence — the layered pattern the Go components already use via a
 * repeatable `-config` flag. Nested tables deep-merge; list/array values are
 * replaced wholesale (see mergeOver in configMerge.js). Interpolation of
 * {{ env }} / {{ file }} tokens is deliberately NOT done here — it runs once on
 * the fully merged tree (see below), so a token declared in a base file can be
 * overridden by a later overlay before either is resolved.
 *
 * Every key lives under the single [api_portal] table. That wrapper is
 * unwrapped here so the in-code config tree stays flat (config.server,
 * config.security, …); anything outside the [api_portal] table is ignored.
 *
 * There is NO silent fallback: a missing, unreadable, or unparseable file throws
 * — the module bootstrap turns that into a fatal, non-zero exit at startup
 * rather than booting on pure built-in DEFAULTS.
 */
// Keys written under [api_portal.health.database], in every --config file, exactly as
// spelled there. Captured before the snake_case-to-camelCase conversion so an unknown
// key can be rejected under the name the operator actually typed (see
// validateHealthConfig below).
const healthDatabaseKeys = new Set();
// Keys written directly under [api_portal.health], captured the same way. A misspelled
// allowed_clients would otherwise be ignored and leave the endpoints open to everyone.
const healthKeys = new Set();

function collectHealthDatabaseKeys(parsed) {
    const isTable = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);
    const health = parsed?.api_portal?.health;
    if (isTable(health)) {
        for (const key of Object.keys(health)) healthKeys.add(key);
    }
    const table = health?.database;
    if (isTable(table)) {
        for (const key of Object.keys(table)) healthDatabaseKeys.add(key);
    }
}

function loadConfigFiles(paths) {
    let merged = {};
    for (const p of paths) {
        const resolvedPath = path.resolve(p);
        let raw;
        try {
            raw = fs.readFileSync(resolvedPath, 'utf8');
        } catch (err) {
            throw new Error(`config file "${p}" could not be read: ${err.message}`, { cause: err });
        }
        let parsed;
        try {
            parsed = toml.parse(raw);
        } catch (err) {
            throw new Error(`config file "${p}" is not valid TOML: ${err.message}`, { cause: err });
        }
        collectHealthDatabaseKeys(parsed);
        const tree = snakeToCamelDeep(parsed).apiPortal || {};
        merged = mergeOver(merged, tree);
    }
    // Every --config file layered and nothing came out: no file carried a
    // [api_portal] table at all. Returning {} here would boot on pure
    // built-in DEFAULTS — the exact silent fallback this loader exists to
    // prevent — so fail here, where the cause is still nameable.
    if (Object.keys(merged).length === 0) {
        throw new Error(
            `config file(s) ${paths.map(p => `"${p}"`).join(', ')} produced an empty ` +
            'configuration: no [api_portal] table found. Refusing to start on ' +
            'built-in defaults alone.'
        );
    }
    return merged;
}

// ---------------------------------------------------------------------------
// Config value interpolation: {{ env "NAME" ["fallback"] }} / {{ file "/path" }}
// ---------------------------------------------------------------------------
//
// This is the JS counterpart to common/configinterpolate — the Go package
// platform-api uses for the same purpose (see platform-api/config/config.go) —
// and follows the exact same contract so the two config files read the same
// way to an operator:
//
//   {{ env "NAME" }}             -> value of NAME; FAILS CLOSED (aborts startup)
//                                    if NAME is unset or empty. A set-but-empty
//                                    variable counts as unset (bash ${NAME:?}
//                                    semantics).
//   {{ env "NAME" "fallback" }}  -> value of NAME if set and non-empty, else the
//                                    literal "fallback".
//   {{ file "/path" }}           -> the trimmed contents of /path. Always
//                                    required — missing, unreadable, oversize, or
//                                    disallowed is a hard startup error.
//
// There is no automatic APIP_AP_* prefix mapping anymore (removed the same way
// platform-api removed its koanf env-prefix mapping) — a variable only takes
// effect where config.toml explicitly references it via {{ env "..." }}.
//
// A dedicated Handlebars instance (Handlebars.create()) is used rather than the
// shared singleton src/helpers/handlebarsHelpers.js registers page-rendering
// helpers on, so config interpolation and page templates never share helpers.

const hb = Handlebars.create();

// Directories a {{ file "..." }} path may read from by default. Overridable via
// the APIP_CONFIG_FILE_SOURCE_ALLOWLIST env var — shared across every
// api-platform component (see common/configinterpolate.EnvFileSourceAllowlist),
// read directly rather than through {{ env }} since it gates interpolation
// itself and so can't be one of its own references.
const DEFAULT_FILE_ALLOWLIST = ['/etc/api-portal', '/secrets/api-portal'];
const FILE_ALLOWLIST_ENV_VAR = 'APIP_CONFIG_FILE_SOURCE_ALLOWLIST';

// Secret files (tokens, keys, passwords) are far smaller than this; the cap
// guards against accidentally reading a huge file into memory.
const MAX_FILE_BYTES = 1 << 20; // 1 MiB

function getFileAllowlist() {
    const raw = process.env[FILE_ALLOWLIST_ENV_VAR];
    if (!raw || !raw.trim()) return DEFAULT_FILE_ALLOWLIST;
    const dirs = raw.split(',').map(d => d.trim()).filter(Boolean);
    return dirs.length ? dirs : DEFAULT_FILE_ALLOWLIST;
}

function isAllowed(candidatePath, allowlist) {
    return allowlist.some(dir => candidatePath.startsWith(path.normalize(dir) + path.sep));
}

// Resolves an allowlist root's symlinks so it can be compared against a
// symlink-resolved candidate file path. A root that doesn't exist falls back to
// its cleaned form — harmless, since no readable file could live under it.
function resolveAllowlistRoot(dir) {
    const cleaned = path.resolve(dir);
    try {
        return fs.realpathSync(cleaned);
    } catch (_) {
        return cleaned;
    }
}

function isAllowedResolved(resolvedPath, allowlist) {
    return allowlist.some(dir => resolvedPath.startsWith(resolveAllowlistRoot(dir) + path.sep));
}

/**
 * Reads an allowlisted file for {{ file "..." }}, enforcing this project's
 * file-access rules: null-byte/traversal rejection, allowlist containment on the
 * input path, symlink resolution and a second containment check against the
 * resolved path (prevents a TOCTOU swap between the check and the read), and a
 * size cap. Error messages name the operator-supplied path only — never the
 * file contents or the allowlist.
 */
function readAllowedFile(inputPath) {
    if (inputPath.includes('\0')) {
        throw new Error(`file "${inputPath}" is not in an allowed source directory`);
    }
    const cleaned = path.normalize(inputPath);
    if (cleaned.includes('..')) {
        throw new Error(`file "${inputPath}" is not in an allowed source directory`);
    }

    const allowlist = getFileAllowlist();
    if (!allowlist.length) {
        throw new Error('file interpolation not permitted: no allowlist configured');
    }
    if (!isAllowed(cleaned, allowlist)) {
        throw new Error(`file "${inputPath}" is not in an allowed source directory`);
    }

    let resolved;
    try {
        resolved = fs.realpathSync(cleaned);
    } catch (err) {
        throw new Error(`required file "${inputPath}" is not found`, { cause: err });
    }
    if (!isAllowedResolved(resolved, allowlist)) {
        throw new Error(`file "${inputPath}" is not in an allowed source directory`);
    }

    let stat;
    try {
        stat = fs.statSync(resolved);
    } catch (err) {
        throw new Error(`required file "${inputPath}" is not found`, { cause: err });
    }
    if (stat.size > MAX_FILE_BYTES) {
        throw new Error(`file "${inputPath}" exceeds the maximum allowed size`);
    }

    let data;
    try {
        data = fs.readFileSync(resolved, 'utf8');
    } catch (err) {
        throw new Error(`required file "${inputPath}" is not found`, { cause: err });
    }
    return data.replace(/[ \t\r\n]+$/, '');
}

hb.registerHelper('env', function envHelper(...args) {
    args.pop(); // discard the Handlebars options object, always the last argument
    const [name, fallback] = args;
    if (typeof name !== 'string' || !name) {
        throw new Error('{{ env }} requires a variable name, e.g. {{ env "APIP_AP_X" }}');
    }
    envRefCount += 1;
    const value = process.env[name];
    if (value !== undefined && value !== '') return value;
    if (typeof fallback === 'string') return fallback;
    throw new Error(`required env var "${name}" is not found`);
});

hb.registerHelper('file', function fileHelper(...args) {
    args.pop();
    const [filePath] = args;
    if (typeof filePath !== 'string' || !filePath) {
        throw new Error('{{ file }} requires a path, e.g. {{ file "/secrets/x" }}');
    }
    fileRefCount += 1;
    return readAllowedFile(filePath);
});

/**
 * Coerce a string value (post-interpolation) to the most appropriate JS type.
 * Only ever applied to leaves that were actually templated — a plain TOML
 * literal keeps its native TOML type and is never passed through this.
 */
function coerceValue(value) {
    if (value === 'true') return true;
    if (value === 'false') return false;
    if (value !== '' && !isNaN(Number(value))) return Number(value);
    return value;
}

let envRefCount = 0;
let fileRefCount = 0;
let fieldCount = 0;

/**
 * Interpolate a single TOML leaf. fieldPath is a dotted/bracketed path (e.g.
 * "security.encryptionKey" or "idp.scopes[0]") used only to point at which
 * field failed if interpolation throws.
 */
function interpolateLeaf(value, fieldPath) {
    if (typeof value !== 'string' || !value.includes('{{')) {
        // No template syntax at all — a plain literal, passed through with its
        // native TOML type/value, never coerced.
        return value;
    }
    fieldCount += 1;
    try {
        const compiled = hb.compile(value, { noEscape: true, strict: true });
        return coerceValue(compiled({}));
    } catch (err) {
        throw new Error(`config interpolation failed at "${fieldPath}": ${err.message}`, { cause: err });
    }
}

/**
 * Recursively interpolate every string leaf of a parsed config.toml object
 * (including array elements), before it's merged over DEFAULTS.
 */
function interpolateTree(value, fieldPath) {
    if (Array.isArray(value)) {
        return value.map((item, i) => interpolateTree(item, `${fieldPath}[${i}]`));
    }
    if (value !== null && typeof value === 'object') {
        const out = {};
        for (const [k, v] of Object.entries(value)) {
            out[k] = interpolateTree(v, fieldPath ? `${fieldPath}.${k}` : k);
        }
        return out;
    }
    return interpolateLeaf(value, fieldPath);
}

// ---------------------------------------------------------------------------
// Startup config resolution
// ---------------------------------------------------------------------------
//
// Resolved once, at module load, from APIP_AP_CONFIG_PATH (the base file; the
// Docker image sets it) followed by the repeatable `--config` flag — the JS
// counterpart to the Go components' `-config`. At least one of the two is
// REQUIRED: there is no default path and no silent fallback to built-in
// DEFAULTS. Because env vars reach config only through explicit {{ env }} tokens
// in a file (there is no APIP_AP_* env-prefix provider), a missing config file
// means "running on pure built-in defaults" — unacceptable for a portal handling
// auth/session/secret config, so it fails fast with a non-zero exit here, before
// the server binds. process.exit is used (not a thrown error) because the logger
// is not yet initialised and several consumers require this module for its side
// effect of producing a ready `config`.

function fatalConfig(message) {
    // logger is not yet initialised at this point — write to stderr directly.
    process.stderr.write(`[FATAL] ${message}\n`);
    process.exit(1);
}

let configPaths;
try {
    configPaths = resolveConfigPaths(process.argv.slice(2), process.env);
} catch (err) {
    fatalConfig(err.message);
}

if (configPaths.length === 0) {
    fatalConfig(
        'no configuration file provided. Pass at least one --config <path> ' +
        '(repeatable; later files override earlier ones, key by key), e.g. ' +
        '--config configs/config.toml, or set APIP_AP_CONFIG_PATH to the base ' +
        'file. There is no default path and no silent-defaults fallback.'
    );
}

let rawTomlConfig;
try {
    rawTomlConfig = loadConfigFiles(configPaths);
} catch (err) {
    fatalConfig(err.message);
}

// {{ env }} / {{ file }} interpolation runs ONCE, here, on the fully merged tree
// — after every --config file has been layered — so a token can be declared in a
// base file and left in place (or overridden) by a later overlay before it is
// resolved.
let interpolatedTomlConfig;
try {
    interpolatedTomlConfig = interpolateTree(rawTomlConfig, '');
} catch (err) {
    fatalConfig(err.message);
}

// Precedence: DEFAULTS (source of truth) → merged --config files, with {{ env }}/
// {{ file }} references resolved before this final merge.
const config = mergeOver(JSON.parse(JSON.stringify(DEFAULTS)), interpolatedTomlConfig);

if (fieldCount > 0) {
    process.stderr.write(
        `[INFO] Config: resolved ${envRefCount} env reference(s), ${fileRefCount} file reference(s) across ${fieldCount} field(s).\n`
    );
}

/**
 * Fail-closed startup check: required security secrets must be present and
 * valid before the application is allowed to start. There is no ephemeral/
 * generated fallback — a missing or malformed secret aborts the process
 * immediately rather than starting with a weaker, silently-regenerated one.
 */
function requireHexSecret(value, fieldName) {
    if (!value || !/^[0-9a-fA-F]{64}$/.test(value)) {
        process.stderr.write(
            `[FATAL] security.${fieldName} did not resolve to a 64-character hex string. ` +
            'Refusing to start with a missing or malformed secret. ' +
            'Generate one with: openssl rand -hex 32 — then reference it from configs/config.toml, ' +
            `e.g. ${fieldName === 'encryptionKey' ? 'encryption_key' : 'session_secret'} = '{{ file "/etc/api-portal/keys/${fieldName === 'encryptionKey' ? 'encryption.key' : 'session-secret'}" }}'.\n`
        );
        process.exit(1);
    }
}

// Design mode renders entirely from disk: no database, so there are no stored
// secrets to encrypt (encryptionKey stays unused — createCryptoUtil is lazy and
// only throws if an encrypt/decrypt actually runs, which the disabled
// webhook/subscription paths never do here), and sessions use an in-memory store
// (see sessionStoreConfig.js). The session cookie is still signed, so mint an
// ephemeral secret when none was supplied rather than forcing an operator to
// configure secret files a local preview never persists anything with. This is
// the one place the fail-closed secret requirement is waived, gated on the
// explicit, off-by-default design_mode.enabled flag.
if (config.designMode?.enabled) {
    if (!config.security.sessionSecret) {
        config.security.sessionSecret = crypto.randomBytes(32).toString('hex');
    }
    // Validate whatever we ended up with — the freshly minted value passes, and an
    // operator-supplied one is held to the same format check as every other mode
    // rather than silently bypassing it. encryptionKey stays unchecked: it is
    // genuinely unused in design mode (no database, createCryptoUtil is lazy).
    requireHexSecret(config.security.sessionSecret, 'sessionSecret');
} else {
    requireHexSecret(config.security.encryptionKey, 'encryptionKey');
    requireHexSecret(config.security.sessionSecret, 'sessionSecret');
}

/**
 * Fail-closed check for internal_auth.hash: must be 64-char hex when set.
 * Empty means shared-key auth is disabled; OAuth and session paths keep working.
 */
function validateInternalAuthConfig(cfg) {
    const hash = cfg.internalAuth?.hash;
    // Empty string is the only disable signal; false / 0 / null fall through
    // to the shape check so a mistyped value fails at boot instead of silently
    // disabling shared-key auth.
    if (hash === undefined || hash === '') return;
    if (typeof hash !== 'string' || !/^[0-9a-fA-F]{64}$/.test(hash)) {
        process.stderr.write(
            '[FATAL] internal_auth.hash did not resolve to a 64-character hex string. ' +
            'Refusing to start with a malformed shared-key hash. Regenerate the hash file ' +
            'with portals/scripts/setup.sh (or --rotate-internal-key) and reference it from ' +
            "configs/config.toml, e.g. hash = '{{ file \"/etc/api-portal/keys/api-portal-internal-key-hash\" }}'. " +
            'Leave the value empty to disable the instance key.\n'
        );
        process.exit(1);
    }
}

validateInternalAuthConfig(config);

/**
 * Fail-closed startup check: database.driver must be a recognised spelling, and
 * is rewritten in place to its canonical dialect before anything reads it.
 *
 * This runs BEFORE validateDatabasePoolConfig below, and that ordering is
 * load-bearing: the pool check applies only to the server-backed dialects, so
 * against an un-normalized `sqlserver` it would take its early return and skip
 * validation entirely — an invalid pool setting would then reach
 * mssql.ConnectionPool() unchecked, which is exactly what that check exists to
 * prevent.
 *
 * An unrecognised driver aborts startup here rather than at the first query.
 * db/driver.js does throw on an unknown dialect, but only when the adapter is
 * first loaded — late enough to look like a runtime fault (and, in Kubernetes,
 * a crash-loop with the real cause buried) instead of a plain config error.
 */
function normalizeDatabaseDriver(database) {
    const canonical = normalizeDriver(database.driver);
    if (!canonical) {
        fatalConfig(
            `database.driver must be one of: ${Object.keys(DRIVER_ALIASES).join(', ')} ` +
            `(got ${JSON.stringify(database.driver)}). Aliases are accepted and normalized — ` +
            `sqlite3 -> ${DIALECTS.SQLITE}, postgresql/pgx -> ${DIALECTS.POSTGRES}, ` +
            `sqlserver -> ${DIALECTS.MSSQL} — so the same spelling works here and in platform-api.`
        );
    }
    database.driver = canonical;
}

normalizeDatabaseDriver(config.database);

/**
 * Fail-closed startup check: database connection-pool settings must resolve to
 * sane numbers before the application is allowed to start. coerceValue() only
 * converts a leaf to a Number when the *entire* string is numeric — a
 * malformed override (e.g. APIP_AP_DATABASE_MAX_OPEN_CONNS="abc") is left as
 * that raw string rather than becoming NaN, and would otherwise reach
 * pg.Pool()/mssql.ConnectionPool() unvalidated (see postgresAdapter.js /
 * mssqlAdapter.js), producing a silently broken or uncapped pool.
 */
function validateDatabasePoolConfig(database) {
    if (database.driver !== 'postgres' && database.driver !== 'mssql') return;

    const nonNegativeFields = [
        'poolIdleTimeoutMs', 'poolConnectionTimeoutMs', 'poolRequestTimeoutMs', 'minOpenConns',
    ];
    for (const field of nonNegativeFields) {
        const value = database[field];
        if (!Number.isInteger(value) || value < 0) {
            process.stderr.write(
                `[FATAL] database.${field} must resolve to a non-negative integer, got ${JSON.stringify(value)}. ` +
                'Refusing to start with an invalid database connection-pool setting.\n'
            );
            process.exit(1);
        }
    }

    const maxOpenConns = database.maxOpenConns;
    if (!Number.isInteger(maxOpenConns) || maxOpenConns < 1) {
        process.stderr.write(
            `[FATAL] database.maxOpenConns must resolve to an integer >= 1, got ${JSON.stringify(maxOpenConns)}. ` +
            'Refusing to start with an invalid database connection-pool setting.\n'
        );
        process.exit(1);
    }

    if (database.minOpenConns > maxOpenConns) {
        process.stderr.write(
            `[FATAL] database.minOpenConns (${database.minOpenConns}) must not exceed database.maxOpenConns (${maxOpenConns}).\n`
        );
        process.exit(1);
    }
}

validateDatabasePoolConfig(config.database);

// The keys [api_portal.health] accepts, in their config.toml spelling.
const HEALTH_KEYS = ['cache_ttl', 'allowed_clients', 'database'];

// The keys [api_portal.health.database] accepts, in their config.toml spelling.
const HEALTH_DATABASE_KEYS = [
    'check_timeout', 'failure_window', 'failure_ratio', 'min_attempts',
    'idle_period', 'pool_saturation', 'pool_wait_limit',
];

// A check_timeout at or above this still works, but holds a probe long enough that most
// probe timeouts give up first.
const SLOW_HEALTH_CHECK_TIMEOUT_MS = 5000;

// Upper bounds. check_timeout becomes a timer, and Node clamps a timer above about 24.8
// days to 1ms, which would time out every ping at once. failure_window is kept in
// one-second buckets allocated at startup, so it is bounded like the Go components'.
const MAX_HEALTH_CHECK_TIMEOUT_MS = 60 * 1000;
const MAX_HEALTH_FAILURE_WINDOW_MS = 60 * 60 * 1000;

/**
 * Fail-closed startup check for [api_portal.health] and [api_portal.health.database],
 * with the same rules as the Go components' health settings. An invalid value aborts
 * startup rather than serving a health answer computed from a setting the operator did
 * not mean; so does an unknown key in the health table or its database table, which would otherwise be
 * ignored and leave its default in force.
 *
 * Each duration gains a parsed millisecond twin (cacheTtlMs, checkTimeoutMs, ...), and
 * allowedClients is normalized to an array, accepting a comma-separated string so the
 * list can come from a single env var.
 */
function validateHealthConfig(cfg, databaseKeys, keys = new Set()) {
    const fatal = (message) => {
        process.stderr.write(`[FATAL] ${message} Refusing to start with an invalid health setting.\n`);
        process.exit(1);
    };

    for (const key of keys) {
        if (!HEALTH_KEYS.includes(key)) {
            fatal(`api_portal.health: unknown key "${key}". Known keys: ${HEALTH_KEYS.join(', ')}.`);
        }
    }
    for (const key of databaseKeys) {
        if (!HEALTH_DATABASE_KEYS.includes(key)) {
            fatal(`api_portal.health.database: unknown key "${key}". Known keys: ${HEALTH_DATABASE_KEYS.join(', ')}.`);
        }
    }

    const isTable = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);
    if (!isTable(cfg.health) || !isTable(cfg.health.database)) {
        fatal('[api_portal.health] and [api_portal.health.database] must be tables.');
    }
    const health = cfg.health;
    const database = health.database;

    const duration = (table, field, key) => {
        const ms = parseDuration(table[field]);
        if (!(ms > 0) || !Number.isFinite(ms)) {
            fatal(`${key} must be a positive duration such as "3s" or "500ms", got ${JSON.stringify(table[field])}.`);
        }
        table[`${field}Ms`] = ms;
        return ms;
    };
    const ratio = (field, key) => {
        const value = database[field];
        if (typeof value !== 'number' || !(value > 0 && value <= 1)) {
            fatal(`${key} must be a number greater than 0 and at most 1, got ${JSON.stringify(value)}.`);
        }
    };

    const cacheTtl = duration(health, 'cacheTtl', 'api_portal.health.cache_ttl');
    const checkTimeout = duration(database, 'checkTimeout', 'api_portal.health.database.check_timeout');
    const failureWindow = duration(database, 'failureWindow', 'api_portal.health.database.failure_window');
    const idlePeriod = duration(database, 'idlePeriod', 'api_portal.health.database.idle_period');
    duration(database, 'poolWaitLimit', 'api_portal.health.database.pool_wait_limit');
    ratio('failureRatio', 'api_portal.health.database.failure_ratio');
    ratio('poolSaturation', 'api_portal.health.database.pool_saturation');
    if (!Number.isInteger(database.minAttempts) || database.minAttempts < 1) {
        fatal(`api_portal.health.database.min_attempts must be a whole number of at least 1, got ${JSON.stringify(database.minAttempts)}.`);
    }
    if (checkTimeout > MAX_HEALTH_CHECK_TIMEOUT_MS) {
        fatal(
            `api_portal.health.database.check_timeout must be at most ${formatDuration(MAX_HEALTH_CHECK_TIMEOUT_MS)}, ` +
            `got ${formatDuration(checkTimeout)}.`
        );
    }
    if (failureWindow > MAX_HEALTH_FAILURE_WINDOW_MS) {
        fatal(
            `api_portal.health.database.failure_window must be at most ${formatDuration(MAX_HEALTH_FAILURE_WINDOW_MS)}, ` +
            `got ${formatDuration(failureWindow)}.`
        );
    }
    if (failureWindow < cacheTtl) {
        fatal(
            `api_portal.health.database.failure_window (${formatDuration(failureWindow)}) must not be shorter than ` +
            `api_portal.health.cache_ttl (${formatDuration(cacheTtl)}).`
        );
    }
    if (idlePeriod > failureWindow) {
        fatal(
            `api_portal.health.database.idle_period (${formatDuration(idlePeriod)}) must not be longer than ` +
            `api_portal.health.database.failure_window (${formatDuration(failureWindow)}).`
        );
    }
    if (checkTimeout >= SLOW_HEALTH_CHECK_TIMEOUT_MS) {
        process.stderr.write(
            `[WARN] api_portal.health.database.check_timeout is ${formatDuration(checkTimeout)}; probes with a ` +
            'shorter timeout of their own give up before the check does.\n'
        );
    }

    const raw = health.allowedClients;
    let entries;
    if (typeof raw === 'string') {
        entries = raw.split(',').map((e) => e.trim()).filter(Boolean);
    } else if (Array.isArray(raw) && raw.every((e) => typeof e === 'string')) {
        entries = raw.map((e) => e.trim());
    } else {
        fatal(`api_portal.health.allowed_clients must be a list of IP addresses or CIDR ranges, got ${JSON.stringify(raw)}.`);
    }
    try {
        parseAllowedClients('api_portal.health', entries);
    } catch (err) {
        fatal(`${err.message}.`);
    }
    health.allowedClients = entries;
}

validateHealthConfig(config, healthDatabaseKeys, healthKeys);

/**
 * Resolves organization.handle and fails closed when it is missing or unusable.
 *
 * This portal instance serves exactly one organization, so an unresolvable handle
 * is not a degraded mode — every page route and REST request would reject with no
 * clear cause. Catch it at startup instead, following the same fail-closed pattern
 * as the secret/pool checks above.
 *
 * Design mode is the one exception: it renders from disk and never touches the
 * organization tables (see app.js's designMode branch), so it has no organization
 * to pin. That makes this a narrow, explicit opt-out rather than an implicit
 * fallback to "no organization configured".
 *
 * `tomlOrg` is the raw [api_portal.organization] table — needed to tell an
 * explicitly-configured handle apart from the DEFAULTS one, which is what makes
 * the deprecated default_name alias resolvable.
 */
// Permissive enough for any handle orgDao.create() would have accepted (it only
// lowercases), strict enough that the value is safe to interpolate into the
// redirect targets built from it — a handle containing '/' or '\' could otherwise
// turn a relative redirect into an off-site one, the same hazard authController's
// SAFE_HANDLE guards against for the URL-supplied value.
const ORG_HANDLE_PATTERN = /^[a-z0-9][a-z0-9._-]*$/;

// Path segments the portal owns in the namespace `/:orgName` is matched in — i.e. the
// first segment after ROUTE.BASE_PATH. A handle equal to any of these would shadow, or be
// shadowed by, a real endpoint: a handle mounted before the org router makes the org
// silently unreachable, one mounted after silently shadows the platform path. Enforced
// fail-closed at startup so the collision surfaces as a refused boot rather than a page
// that simply never loads. Compared against the already-lowercased handle. (View handles
// need no such list — they sit behind a literal `views/` segment and so can't collide.)
//
// The ones that actually collide today are the sibling mounts on the portal router in
// app.js — the API base (`api`), the static asset mounts, `mock`, `registry`, the dev
// live-reload endpoint — plus the two bare page routes that authRoute registers AHEAD of
// orgContentRoute: `signin` (the IdP callback) and `logout` (the post-logout landing).
// Those two are the reason this is a list and not just "the static mounts": a handle of
// `logout` boots fine and then answers the org's own front door by destroying the
// session. The true-root paths (BASE_PATH itself, health/metrics, robots.txt) can no
// longer collide now that the org router sits under the prefix, but they stay listed:
// they are still reserved words operationally, and a handle matching one of them would
// make every URL in the deployment confusing to read.
// The mount prefix and the API base segment are derived from the route constants rather
// than spelled out, so renaming either can't leave a stale word reserved and the real one
// unguarded.
const RESERVED_ORG_HANDLES = new Set([
    routeConstants.ROUTE.BASE_PATH.replace(/^\//, ''),
    routeConstants.API_PORTAL_API.BASE_SEGMENT,
    'health', 'metrics', 'favicon.ico', 'styles', 'images',
    'scripts', 'technical-styles', 'technical-scripts', 'mock', 'registry', 'portal',
    'signin', 'logout', '__dev_reload', '.well-known', 'robots.txt',
]);

function resolveOrganizationConfig(cfg, tomlOrg) {
    const org = cfg.organization;
    // Read `handle` from the raw config.toml table, not from cfg: DEFAULTS always
    // supplies a handle, so the merged value can't distinguish "the operator set
    // this" from "nobody set anything". Only an explicitly-configured handle may
    // take precedence over the deprecated default_name.
    const trimmed = (v) => (typeof v === 'string' ? v.trim() : '');
    const explicit = trimmed(tomlOrg?.handle);
    const legacy = trimmed(tomlOrg?.defaultName);

    if (!explicit && legacy) {
        process.stderr.write(
            `[WARN] Config: organization.default_name ("${legacy}") is deprecated — rename it to ` +
            'organization.handle. Using its value for this run.\n'
        );
        org.handle = legacy;
    } else if (legacy && legacy !== explicit) {
        process.stderr.write(
            `[WARN] Config: organization.default_name ("${legacy}") is deprecated and ignored ` +
            `because organization.handle ("${explicit}") is set. Remove default_name.\n`
        );
    }

    if (cfg.designMode?.enabled) {
        // Nothing to pin — design mode renders from disk. Leave whatever resolved
        // above in place (unused) rather than validating it.
        return;
    }

    if (!org.handle) {
        process.stderr.write(
            '[FATAL] organization.handle is not configured. This portal serves a single ' +
            'organization and cannot start without knowing which one. Set it in ' +
            "configs/config.toml, e.g. handle = '{{ env \"APIP_AP_ORGANIZATION_HANDLE\" \"default\" }}'.\n"
        );
        process.exit(1);
    }

    // Handles are stored lowercase (orgDao.create lowercases on insert and
    // findOrgByIdentifier lowercases on lookup), so normalize here too — otherwise
    // a config value of "Acme" would never match the stored "acme".
    org.handle = org.handle.toLowerCase();

    if (!ORG_HANDLE_PATTERN.test(org.handle)) {
        process.stderr.write(
            `[FATAL] organization.handle ("${org.handle}") is not a valid handle. ` +
            'Expected a URL-safe slug starting with a letter or digit and containing only ' +
            'letters, digits, dots, underscores, and hyphens.\n'
        );
        process.exit(1);
    }

    if (RESERVED_ORG_HANDLES.has(org.handle)) {
        process.stderr.write(
            `[FATAL] organization.handle ("${org.handle}") is a reserved word. It collides with a ` +
            'path the portal owns (the mount prefix, the API base, health/metrics, the static asset ' +
            'mounts, the MCP registry, the signin/logout routes, or a dev/well-known endpoint), ' +
            'which would make the organization silently unreachable. Choose a different handle. Reserved: ' +
            `${[...RESERVED_ORG_HANDLES].join(', ')}.\n`
        );
        process.exit(1);
    }
}

resolveOrganizationConfig(config, interpolatedTomlConfig.organization);

/**
 * Validates the portal identifier this instance will be pinned to, and fails
 * closed when it is empty or malformed.
 * Design mode renders from disk and uses no database, so portal_id is unused
 * and validation is skipped.
 */
function resolvePortalIdConfig(cfg) {
    if (cfg.designMode?.enabled) return;

    const portalId = cfg.organization?.portalId;
    const trimmed = typeof portalId === 'string' ? portalId.trim() : '';

    if (!trimmed) {
        process.stderr.write(
            '[FATAL] organization.portal_id is not configured or resolves to an empty string. ' +
            'Set APIP_AP_ORGANIZATION_PORTAL_ID in your environment, or organization.portal_id ' +
            "in configs/config.toml, e.g. portal_id = '{{ env \"APIP_AP_ORGANIZATION_PORTAL_ID\" \"portal_id\" }}'.\n"
        );
        process.exit(1);
    }
    if (/\s/.test(portalId)) {
        process.stderr.write(
            '[FATAL] organization.portal_id contains whitespace. API Portal identifiers ' +
            'must not contain spaces or tabs.\n'
        );
        process.exit(1);
    }
}

resolvePortalIdConfig(config);

/**
 * JWKS fetches feed the signature-verification path directly, so a plain http:// URL
 * would let a network attacker swap the key set and sign accepted tokens. jose's
 * createRemoteJWKSet does not enforce HTTPS itself. Refuses to start unless `raw` is
 * https://, or plain http:// to a localhost host with the development-only
 * auth.idp.allow_local_http_jwks opt-in.
 */
function requireSecureJwksUrl(cfg, raw, setting) {
    let jwksProtocol;
    let jwksHostname;
    try {
        ({ protocol: jwksProtocol, hostname: jwksHostname } = new URL(raw));
    } catch (_) {
        process.stderr.write(
            `[FATAL] ${setting} is not a valid URL: ${raw}\n`
        );
        process.exit(1);
    }
    if (jwksProtocol !== 'https:') {
        // Development-only opt-in. Limited to localhost hosts so the flag can
        // never expose a remote key set to an on-path attacker.
        const devHttpAllowed =
            cfg.auth.idp.allowLocalHttpJwks === true &&
            jwksProtocol === 'http:' &&
            (jwksHostname === 'localhost' || jwksHostname.endsWith('.localhost'));
        if (!devHttpAllowed) {
            process.stderr.write(
                `[FATAL] ${setting} must use https:// (got ${jwksProtocol}//${raw.replace(/^\S+?:\/\//, '')}). ` +
                'A plain http:// JWKS URL lets a network attacker substitute the key set and sign accepted tokens.\n'
            );
            process.exit(1);
        }
        process.stderr.write(
            `[WARN] ${setting} is plain http:// (${raw}); allowed because auth.idp.allow_local_http_jwks=true and the host is local. Development only.\n`
        );
    }
}

/**
 * Refuses to start when auth.mode = "idp" is selected without the settings OIDC login
 * actually needs.
 *
 * These have no default (see configDefaults.js) because no default could be right, and
 * passport-oauth2 / the login callback throw on each of them anyway — this only turns
 * that into a message that names the missing key instead of a constructor stack trace or
 * a runtime rejection on the first login. Validating the *effective* config rather than
 * trusting a per-field default is the same fail-closed rule the Go services follow
 * (authentication_authorization.md, GO-AUTH-011).
 *
 * jwks_url is required because the login callback and the REST bearer-token path both
 * verify tokens against it (passportConfig.js's verifyIdpJwt; authMiddleware.js's
 * verifyJwksWithRefresh). Without it, the callback and every subsequent request would
 * fail at runtime with an "IDP jwksUrl is not configured" error — surface that at
 * startup instead.
 *
 * Deliberately not required here: logout_url / sign_up_url, which are optional features
 * rather than prerequisites for logging in.
 */
function validateIdpConfig(cfg) {
    if (cfg.auth?.mode !== 'idp') return;
    const required = {
        'auth.idp.client_id': cfg.auth.idp?.clientId,
        'auth.idp.authorization_url': cfg.auth.idp?.authorizationUrl,
        'auth.idp.token_url': cfg.auth.idp?.tokenUrl,
        'auth.idp.callback_url': cfg.auth.idp?.callbackUrl,
        'auth.idp.jwks_url': cfg.auth.idp?.jwksUrl,
    };
    const missing = Object.entries(required)
        .filter(([, value]) => !String(value ?? '').trim())
        .map(([key]) => key);
    if (missing.length > 0) {
        process.stderr.write(
            `[FATAL] auth.mode is "idp" but required OIDC settings are missing: ${missing.join(', ')}. ` +
            'These describe your identity provider and have no default. Set them in ' +
            'configs/config.toml (see configs/config-template.toml), or switch to ' +
            'auth.mode = "local" to sign in against the Platform API instead.\n'
        );
        process.exit(1);
    }
    requireSecureJwksUrl(cfg, String(cfg.auth.idp.jwksUrl).trim(), 'auth.idp.jwks_url');
}

validateIdpConfig(config);

/**
 * Compiles [api_portal.server.network_security.access_control] and installs it for
 * every outbound call to a tenant- or user-supplied destination (see
 * utils/destinationGuard.js). An invalid section — an unknown mode, allow mode with no
 * hostnames, or a pattern that is not valid RE2 — refuses startup.
 */
function validateAccessControlConfig(cfg) {
    try {
        setAccessControl(compileAccessControl(cfg.server && cfg.server.networkSecurity
            ? cfg.server.networkSecurity.accessControl
            : undefined));
    } catch (err) {
        fatalConfig(`server.network_security.access_control: ${err.message}`);
    }
}

validateAccessControlConfig(config);

/**
 * Normalizes multi_organization.enabled to a boolean and refuses anything that isn't
 * one — a misspelt value silently reading as "off" (or "on") would change which
 * organizations this portal serves. Warns when it is set outside IDP mode, where it has
 * no effect.
 */
function validateMultiOrganizationConfig(cfg) {
    const raw = cfg.multiOrganization?.enabled;
    if (typeof raw !== 'boolean') {
        process.stderr.write(`[FATAL] multi_organization.enabled must be true or false, got ${JSON.stringify(raw)}.\n`);
        process.exit(1);
    }
    if (raw && cfg.auth?.mode !== 'idp') {
        process.stderr.write(
            '[WARN] multi_organization.enabled = true has no effect with auth.mode = "' + cfg.auth?.mode +
            '" — multi-organization mode needs an IDP whose tokens carry the organization claim. ' +
            'Serving only organization.handle.\n'
        );
    }
}

validateMultiOrganizationConfig(config);

/**
 * portal_access_keys.enabled must be true or false: a misspelt value silently reading as
 * "off" (or "on") would change which keys this portal accepts. max_keys_per_group must be
 * a whole number, at least 2: with 1 a key could never be rotated without downtime.
 */
function validatePortalAccessKeysConfig(cfg) {
    const raw = cfg.portalAccessKeys?.enabled;
    if (typeof raw !== 'boolean') {
        process.stderr.write(`[FATAL] portal_access_keys.enabled must be true or false, got ${JSON.stringify(raw)}.\n`);
        process.exit(1);
    }
    const maxKeys = cfg.portalAccessKeys.maxKeysPerGroup;
    if (!Number.isInteger(maxKeys) || maxKeys < 2) {
        process.stderr.write(`[FATAL] portal_access_keys.max_keys_per_group must be a whole number, at least 2, got ${JSON.stringify(maxKeys)}.\n`);
        process.exit(1);
    }
}

validatePortalAccessKeysConfig(config);

// The Settings sections that settings.hidden_sections can hide.
const SETTINGS_SECTIONS = ['webhooks', 'portal-access-keys'];

/**
 * settings.hidden_sections: a TOML array, or a comma-separated string (from an environment
 * variable); kept as an array. An unknown entry aborts startup, so a typo can't leave a
 * section showing that was meant to be hidden.
 */
function normalizeHiddenSections(cfg) {
    const raw = cfg.settings?.hiddenSections;
    const list = typeof raw === 'string' ? raw.split(',').map((s) => s.trim()).filter(Boolean) : raw;
    const valid = SETTINGS_SECTIONS.map((s) => `"${s}"`).join(', ');
    if (!Array.isArray(list)) {
        process.stderr.write(`[FATAL] settings.hidden_sections must be a list, got ${JSON.stringify(raw)}. Valid entries are ${valid}.\n`);
        process.exit(1);
    }
    const unknown = list.filter((s) => !SETTINGS_SECTIONS.includes(s));
    if (unknown.length) {
        process.stderr.write(
            `[FATAL] settings.hidden_sections contains unknown ${unknown.length === 1 ? 'entry' : 'entries'}: ` +
            `${unknown.map((s) => JSON.stringify(s)).join(', ')}. Valid entries are ${valid}.\n`
        );
        process.exit(1);
    }
    cfg.settings.hiddenSections = list;
}

normalizeHiddenSections(config);

/**
 * auth.idp.issuer_template / jwks_url_template: each, when set, must
 * carry exactly one {org} placeholder — without it every organization would share one
 * key set (or one issuer), and with two the extracted organization would be ambiguous.
 * The template must be an absolute URL once {org} is filled in, since it is fetched.
 */
function validateOrgIssuerConfig(cfg) {
    const idp = cfg.auth?.idp || {};
    const placeholders = (v) => (String(v).match(/\{org\}/g) || []).length;
    for (const [key, value] of [['issuer_template', idp.issuerTemplate], ['jwks_url_template', idp.jwksUrlTemplate]]) {
        if (!value) continue;
        if (placeholders(value) !== 1) {
            process.stderr.write(`[FATAL] auth.idp.${key} must contain exactly one {org} placeholder, got "${value}".\n`);
            process.exit(1);
        }
    }
    if (idp.jwksUrlTemplate && cfg.auth?.mode === 'idp') {
        requireSecureJwksUrl(cfg, idp.jwksUrlTemplate.replace('{org}', 'org'), 'auth.idp.jwks_url_template');
    }
    if (idp.jwksUrlTemplate && !idp.issuerTemplate) {
        process.stderr.write('[WARN] auth.idp.jwks_url_template is set without issuer_template — it is never used.\n');
    }
    if (idp.issuerTemplate && !cfg.multiOrganization?.enabled) {
        process.stderr.write('[WARN] auth.idp.issuer_template has no effect unless multi_organization.enabled = true.\n');
    }
}

validateOrgIssuerConfig(config);

/**
 * auth.idp.audience may name several accepted audiences — a comma-separated string or a
 * TOML array — for IDPs that issue an organization's tokens to its own copy of the
 * client (WSO2 IS / Asgardeo sub-organizations). Normalized once here to what jose's
 * jwtVerify takes: a single value stays a string, as before; several become an array.
 *
 * In multi-organization mode it is required: without an audience check, a token the
 * same IDP issued to any other application would be accepted — and with every
 * organization under this portal_id reachable (and provisionable) that reaches far more
 * than the one organization it would in single-organization mode.
 */
function normalizeIdpAudience(cfg) {
    const idp = cfg.auth?.idp;
    if (!idp) return;
    const raw = idp.audience;
    const list = (Array.isArray(raw) ? raw : String(raw ?? '').split(','))
        .map((a) => String(a).trim())
        .filter(Boolean);
    idp.audience = list.length > 1 ? list : (list[0] || '');
    if (cfg.multiOrganization?.enabled && cfg.auth.mode === 'idp' && list.length === 0) {
        process.stderr.write(
            '[FATAL] multi_organization.enabled = true requires auth.idp.audience — the audience (usually the client id) ' +
            'bearer tokens must be issued for. Without it a token the IDP issued to any other application would ' +
            'be accepted for every organization. Several values may be given, comma-separated or as an array.\n'
        );
        process.exit(1);
    }
}

normalizeIdpAudience(config);

// Every artifact type this portal knows how to serve. `artifacts.enabled_types`
// is an allowlist drawn from this set.
const KNOWN_ARTIFACT_TYPES = ['apis', 'mcp-servers', 'api-workflows'];

/**
 * Validates artifacts.enabledTypes against KNOWN_ARTIFACT_TYPES and aborts on
 * anything else.
 *
 * An allowlist fails differently from a set of booleans: a misspelt boolean key
 * is ignored and its default still applies, but a misspelt array entry silently
 * drops that artifact type — the portal starts, serves fewer pages than intended,
 * and 404s look like a routing bug. Fail at startup instead, consistent with how
 * the other required config is checked above.
 */
function validateArtifactConfig(artifacts) {
    const enabled = artifacts?.enabledTypes;
    if (enabled === undefined) return; // section omitted — defaults apply

    if (!Array.isArray(enabled)) {
        process.stderr.write(
            '[FATAL] artifacts.enabled_types must be an array, e.g. ' +
            'enabled_types = ["apis", "mcp-servers"].\n'
        );
        process.exit(1);
    }
    const unknown = enabled.filter((t) => !KNOWN_ARTIFACT_TYPES.includes(t));
    if (unknown.length) {
        process.stderr.write(
            `[FATAL] artifacts.enabled_types contains unknown ${unknown.length === 1 ? 'entry' : 'entries'}: ` +
            `${unknown.map((t) => `"${t}"`).join(', ')}. Valid entries are ` +
            `${KNOWN_ARTIFACT_TYPES.map((t) => `"${t}"`).join(', ')}.\n`
        );
        process.exit(1);
    }
    if (!enabled.length) {
        process.stderr.write(
            '[WARN] artifacts.enabled_types is empty — this portal serves no artifacts.\n'
        );
    }
}

validateArtifactConfig(config.artifacts);

/**
 * Fail-closed startup check: monetization.disabled must be true or false, and the billing settings
 * below must be whole numbers of at least 1. Moesif keys set in config that can't be used are
 * ignored with a warning (see moesifKeysProblem); the portal starts without them.
 */
function validateBillingConfig(cfg) {
    const disabled = cfg.monetization?.disabled;
    if (typeof disabled !== 'boolean') {
        process.stderr.write(`[FATAL] monetization.disabled must be true or false, got ${JSON.stringify(disabled)}.\n`);
        process.exit(1);
    }
    const billing = cfg.billing;
    const settings = {
        'billing.stripe.webhook_signature_tolerance_sec': billing?.stripe?.webhookSignatureToleranceSec,
        'billing.moesif.max_parallel_prices': billing?.moesif?.maxParallelPrices,
    };
    for (const [name, value] of Object.entries(settings)) {
        if (!Number.isInteger(value) || value < 1) {
            process.stderr.write(
                `[FATAL] ${name} must be a whole number of at least 1, got ${JSON.stringify(value)}. ` +
                'Refusing to start with an invalid billing setting.\n'
            );
            process.exit(1);
        }
    }

    const moesif = billing.moesif;
    const problem = moesifKeysProblem(cfg, moesif);
    if (problem) {
        process.stderr.write(`[WARN] ${problem} The portal starts without the Moesif keys set in config.\n`);
        moesif.collectorApplicationId = '';
        moesif.managementKey = '';
    }
}

/**
 * Why the Moesif keys set in config can't be used, or '' when they can or none are set. The keys
 * must be strings, come as a pair, be for one Moesif application, and be set only outside
 * multi-organization mode. Trims them.
 */
function moesifKeysProblem(cfg, moesif) {
    const keys = {
        'billing.moesif.collector_application_id': 'collectorApplicationId',
        'billing.moesif.management_key': 'managementKey',
    };
    for (const [name, field] of Object.entries(keys)) {
        if (typeof moesif[field] !== 'string') {
            return `${name} must be a string.`;
        }
        moesif[field] = moesif[field].trim();
    }
    const set = Object.keys(keys).filter((name) => moesif[keys[name]] !== '');
    if (set.length === 0) {
        return '';
    }
    if (set.length === 1) {
        return 'billing.moesif.collector_application_id and billing.moesif.management_key must be set together.';
    }
    if (cfg.multiOrganization.enabled && cfg.auth?.mode === 'idp') {
        return 'billing.moesif.collector_application_id and billing.moesif.management_key are not allowed in ' +
            'multi-organization mode. Each organization enters its own in Settings › Billing.';
    }
    const { collectorApplication, keyForOtherApplication } = require('../billing/connectors/moesif/application');
    const application = collectorApplication(moesif.collectorApplicationId);
    if (!application) {
        return 'billing.moesif.collector_application_id is not a Moesif Collector Application Id.';
    }
    if (keyForOtherApplication(moesif.managementKey, application)) {
        return 'billing.moesif.management_key is for a different Moesif application than ' +
            'billing.moesif.collector_application_id.';
    }
    return '';
}

validateBillingConfig(config);

// ---------------------------------------------------------------------------
// Authorization config (auth.authorization)
// ---------------------------------------------------------------------------

const AUTHORIZATION_MODES = ['scope', 'role'];

// The OpenAPI document apiPortalRouter serves /api/v0.9 from — the authority on
// which dp:* scopes exist, so a grant table naming one that isn't declared there
// can be rejected at startup rather than denying requests later.
const PORTAL_SPEC_PATH = routeConstants.OPENAPI_SPEC_PATH;

/**
 * Rejects config keys retired when authentication and authorization were split into
 * separate sections.
 *
 * A retired key no longer maps to anything, so leaving it in place would silently
 * apply the DEFAULTS value instead of what the file says — `role_validation = true`
 * would read as "page gating on" to the operator and mean "off" to the portal. Both
 * of these keys govern authorization, so failing here is what keeps a half-migrated
 * config from starting and enforcing something other than what it states.
 *
 * Checked against the raw config.toml tree, not the merged one: DEFAULTS no longer
 * carries either key, so a hit here can only be operator-supplied.
 */
function rejectRetiredAuthKeys(tomlAuth) {
    if (!tomlAuth) return;
    const retired = [];
    if (tomlAuth.roleValidation !== undefined) {
        retired.push(
            'auth.role_validation is retired — it is now ' +
            'auth.authorization.page_role_validation (per-page role gating). Note that ' +
            'REST-API scope enforcement is a separate switch, auth.authorization.enabled, ' +
            'which is on by default'
        );
    }
    if (tomlAuth.idp?.roles !== undefined) {
        retired.push(
            'auth.idp.roles is retired — it is now auth.authorization.portal_roles, ' +
            'outside the idp block, because the portal reads these role names in local ' +
            'auth mode as well'
        );
    }
    if (retired.length) {
        process.stderr.write(
            `[FATAL] Retired authorization config key(s):\n  - ${retired.join('\n  - ')}\n` +
            'Refusing to start: a retired key is ignored, so the effective setting would ' +
            'be the default rather than what the config file says.\n'
        );
        process.exit(1);
    }
}

/**
 * Fail-closed startup check for the authorization section.
 *
 * Runs in every auth mode, not inside a per-mode branch: a token carries the same
 * roles claim whether it was verified against a JWKS endpoint (idp) or the Platform
 * API's public key (local), so role authorization is configurable — and must be
 * validated — in both.
 *
 * `mode` is checked even when `enabled = false`, so a typo surfaces when it is
 * written rather than months later when enforcement is switched back on.
 */
function validateAuthorizationConfig(cfg) {
    const authz = cfg.auth?.authorization;
    if (!authz) {
        process.stderr.write('[FATAL] auth.authorization is missing from the resolved config.\n');
        process.exit(1);
    }

    if (!AUTHORIZATION_MODES.includes(authz.mode)) {
        process.stderr.write(
            `[FATAL] auth.authorization.mode must be one of ${AUTHORIZATION_MODES.map(m => `"${m}"`).join(' | ')}, ` +
            `got ${JSON.stringify(authz.mode)}.\n`
        );
        process.exit(1);
    }

    if (authz.mode === 'role') {
        // Without a roles claim mapping there is nothing to expand; without the grant
        // table the role names would be used verbatim as scope values, which matches no
        // operation and denies every request.
        if (!cfg.auth?.claimMappings?.roles) {
            process.stderr.write(
                '[FATAL] auth.authorization.mode = "role" requires auth.claim_mappings.roles — ' +
                'the token claim carrying the roles to expand (e.g. "roles", or ' +
                '"realm_access.roles" for Keycloak).\n'
            );
            process.exit(1);
        }
        if (!authz.roleToScopeMapping) {
            process.stderr.write(
                '[FATAL] auth.authorization.mode = "role" requires ' +
                'auth.authorization.role_to_scope_mapping — the path to the YAML grant table ' +
                'defining what each role may do. Without it, role names would be used as ' +
                'scope values and every request would be denied.\n'
            );
            process.exit(1);
        }
    }

    // Loaded whenever a path is configured, regardless of mode: an operator switching
    // to role mode should find out at the next restart that their grant table is
    // valid, not the first time a request is authorized against it.
    if (authz.roleToScopeMapping) {
        try {
            const map = roleScopeMap.init(authz.roleToScopeMapping, PORTAL_SPEC_PATH);
            process.stderr.write(
                `[INFO] Authorization: loaded ${map.size} role(s) from ` +
                `"${authz.roleToScopeMapping}" (mode = "${authz.mode}").\n`
            );
        } catch (err) {
            process.stderr.write(`[FATAL] ${err.message}\n`);
            process.exit(1);
        }
    }

    if (!authz.enabled) {
        process.stderr.write(
            '[WARN] auth.authorization.enabled = false — REST API operations accept any ' +
            'authenticated caller regardless of the scopes they declare. Development only.\n'
        );
    }
}

/**
 * Fail-closed startup validation for the [[api_portal.key_manager]] entries that
 * back OAuth2 key generation (GET /key-managers/metadata, POST /oauth2-keys).
 *
 * Everything checkable without I/O is checked here rather than on the first
 * request: required fields, unknown driver `type`, duplicate ids, unknown
 * auth.method, and — via assertDialable — that each endpoint's scheme and
 * address range are permitted. A key manager the portal could never reach, or a
 * secret whose {{ env }} reference is unset, should stop the boot while the
 * cause is still nameable.
 *
 * Minting the provisioning token and reading mTLS certificates stay deferred to
 * first use: both are async, and this bootstrap is synchronous.
 */
function validateKeyManagers(cfg) {
    let instances;
    try {
        instances = validateKeyManagerConfig(cfg);
    } catch (err) {
        process.stderr.write(`[FATAL] key manager configuration: ${err.message}\n`);
        process.exit(1);
    }

    if (instances.length === 0) {
        // Not an error: a portal with no key manager configured simply offers no
        // OAuth2 key generation. The endpoints answer with an empty list.
        return;
    }

    for (const km of instances) {
        for (const [field, url] of [
            ['registration_endpoint', km.registrationEndpoint],
            ['token_endpoint', km.tokenEndpoint],
            ['authorize_endpoint', km.authorizeEndpoint],
            /*
             * The fourth URL. `auth.token_endpoint` overrides where the portal
             * fetches its OWN provisioning token, and that request is the one
             * carrying the provisioning credential — Basic by default, or in the
             * form body under send_credentials_in_body. Either way, an http://
             * override on a key manager configured with allow_http_endpoints =
             * false would put that credential on the wire in the clear.
             *
             * Only ClientCredentials has one; every other authenticator leaves it
             * undefined and the `!url` guard below skips it. Unset it defaults to
             * km.tokenEndpoint, which is the line above — revalidating the same
             * value under the same policy is a no-op, so there is no need to
             * distinguish the two cases here.
             *
             * The request itself is already refused by the dial-time interceptor
             * in buildClient. This is about WHEN: a mistake here should fail the
             * boot like the other three, not the first key generation an hour
             * later with an error that points at the key manager.
             */
            ['auth.token_endpoint', km.auth && km.auth.tokenEndpoint],
        ]) {
            if (!url) continue;
            try {
                assertDialable(url, `key_manager "${km.id}" ${field}`, km.clientPolicy);
            } catch (err) {
                process.stderr.write(`[FATAL] key manager configuration: ${err.message}\n`);
                process.exit(1);
            }
        }
        if (km.clientPolicy.insecureSkipVerify) {
            process.stderr.write(
                `[WARN] key manager "${km.id}" has insecure_skip_verify = true — its TLS ` +
                'certificate is not verified, so the connection is open to interception. ' +
                'Development only.\n'
            );
        }
    }

    process.stderr.write(
        `[INFO] Key managers: ${instances.length} configured ` +
        `(${instances.map(k => `${k.id} [${k.type}]`).join(', ')}).\n`
    );
}

rejectRetiredAuthKeys(interpolatedTomlConfig.auth);
validateAuthorizationConfig(config);
validateKeyManagers(config);

/** Surfaces webhooks.delivery.tls_skip_verify in the startup log whenever it is on. */
function warnWebhookDeliveryTlsSkip(cfg) {
    if (cfg.webhooks?.delivery?.tlsSkipVerify === true) {
        process.stderr.write(
            '[WARN] webhooks.delivery.tls_skip_verify = true: webhook deliveries do not verify ' +
            "the subscriber's TLS certificate. Development only.\n"
        );
    }
}

warnWebhookDeliveryTlsSkip(config);

/**
 * Surfaces auth.local.tls_skip_verify in the startup log whenever it is on. Local auth is
 * the first-run mode; skipping certificate checks for the Platform API is for that setup only.
 */
function warnLocalAuthTlsSkip(cfg) {
    if (cfg.auth?.mode === 'local' && cfg.auth?.local?.tlsSkipVerify === true) {
        process.stderr.write(
            '[WARN] auth.local.tls_skip_verify = true: logins do not verify the Platform ' +
            "API's TLS certificate. First-run / development only.\n"
        );
    }
}

warnLocalAuthTlsSkip(config);

module.exports = { config, KNOWN_ARTIFACT_TYPES, AUTHORIZATION_MODES, ORG_HANDLE_PATTERN, RESERVED_ORG_HANDLES };
