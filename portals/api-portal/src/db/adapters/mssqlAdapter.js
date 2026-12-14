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

const sql = require('mssql');
const { isBinaryParam } = require('../paramTypes');

/**
 * SQL Server adapter (`mssql`, Tedious-based). Unlike `pg`, the driver has no
 * positional-`?` query mode — parameters are bound by name and referenced as
 * `@p1, @p2, ...` in the SQL text. rebind() (see ../rebind.js) already
 * produces exactly that placeholder form for the mssql dialect, so binding
 * here just needs to name each incoming param `p1, p2, ...` in order.
 */
// node-mssql's own connect timeout when none is configured.
const MSSQL_DEFAULT_CONNECTION_TIMEOUT_MS = 15000;
// How much longer the pool waits than a connect attempt may take (see poolTimeoutMs).
const POOL_TIMEOUT_MARGIN_MS = 5000;

/*
 * The pool (tarn) times out its acquires and connection creates on its own clock,
 * 30s by default, and starts that clock just before the driver starts its connect
 * timer. Left at the default, a connect that hangs (a host that has gone dark rather
 * than refusing) is cut off by tarn first, with a TimeoutError that carries no code
 * and does not read as a connection failure, so the database check keeps counting
 * those operations as healthy. Waiting a little longer than the connect timeout lets
 * the driver's ConnectionError ETIMEOUT reach the caller instead.
 */
function poolTimeoutMs(connectionTimeoutMs) {
    return (connectionTimeoutMs || MSSQL_DEFAULT_CONNECTION_TIMEOUT_MS) + POOL_TIMEOUT_MARGIN_MS;
}

function buildConnectionConfig(config) {
    const db = config.database;
    // sslMode is shared with the postgres adapter's config.database.sslMode
    // (see ../dbSsl.js). SQL Server only supports 'disable' and 'verify-full';
    // 'require' and 'verify-ca' are PostgreSQL-only modes with no equivalent
    // in the SQL Server driver and must be rejected explicitly.
    const sslMode = db.sslMode || 'disable';
    if (sslMode !== 'disable' && sslMode !== 'verify-full') {
        throw new Error(
            `ssl_mode "${sslMode}" is not supported for SQL Server — use "disable" or "verify-full"`
        );
    }
    const poolTimeout = poolTimeoutMs(db.poolConnectionTimeoutMs);
    const verifyFull = sslMode === 'verify-full';
    return {
        server: db.host,
        port: db.port,
        database: db.name,
        user: db.user,
        password: db.password,
        options: {
            encrypt: verifyFull,
            trustServerCertificate: !verifyFull,
        },
        pool: {
            max: db.maxOpenConns,
            min: db.minOpenConns,
            idleTimeoutMillis: db.poolIdleTimeoutMs,
            acquireTimeoutMillis: poolTimeout,
            createTimeoutMillis: poolTimeout,
        },
        connectionTimeout: db.poolConnectionTimeoutMs,
        requestTimeout: db.poolRequestTimeoutMs,
    };
}

/*
 * The driver binds every JS string as NVARCHAR. Compared against a VARCHAR column —
 * every uuid/handle key in this schema — SQL Server has to CONVERT_IMPLICIT the
 * column side, which turns a primary-key seek into a full clustered-index scan. Inside
 * a transaction that scan takes update locks on every row, including other
 * transactions' uncommitted inserts, so concurrent writers deadlock on each other
 * (parallel API key generation hit this on `UPDATE events ... WHERE uuid = ?`).
 *
 * An ASCII-only string is byte-for-byte identical as VARCHAR and NVARCHAR, so binding
 * it as VARCHAR loses nothing: against a VARCHAR column it seeks directly, and against
 * an NVARCHAR column the parameter (not the column) is the side converted, which still
 * seeks. A string with any non-ASCII character keeps the driver's NVARCHAR binding —
 * as VARCHAR it would be squeezed into the database's code page. One fixed length
 * keeps every such parameter on the same cached plan; longer strings (document
 * bodies, not keys) also keep the default, since VARCHAR(MAX) would not seek anyway.
 */
const VARCHAR_PARAM_LENGTH = 8000;
const ASCII_ONLY = /^[\x00-\x7F]*$/; // eslint-disable-line no-control-regex

function isVarcharSafe(value) {
    return typeof value === 'string' && value.length <= VARCHAR_PARAM_LENGTH && ASCII_ONLY.test(value);
}

/**
 * `hooks.onPoolError(err)` receives every connection error the pool raises.
 * `hooks.logger` replaces the portal logger, which is loaded on first use otherwise.
 */
function createMssqlAdapter(config, hooks = {}) {
    const warn = (message, meta) => (hooks.logger || require('../../config/logger')).warn(message, meta);
    const pool = new sql.ConnectionPool(buildConnectionConfig(config));
    const ready = pool.connect();
    // Every caller awaits `ready` before issuing a query (see run()/withTransaction()
    // below), so a connect() failure still surfaces correctly to the first caller —
    // but until that first await happens, an unhandled rejection here would crash
    // the process. Attach a no-op catch immediately to prevent that; the real error
    // still propagates through every `await ready` call site.
    ready.catch(() => { /* surfaced to callers via query rejections */ });
    // Surface pool-level errors instead of letting them crash the process as unhandled
    // 'error' events (mssql/tedious convention). The pool raises one for every failed
    // acquire, which the caller also sees through its own rejection, so the hook must
    // not count it as another outcome (see OutcomeWindow.notePoolError).
    pool.on('error', (err) => {
        if (hooks.onPoolError) hooks.onPoolError(err);
    });

    // Unlike `pg`, the `mssql` package does not serialize plain JS objects for
    // NVARCHAR(MAX) "JSON column" storage (this schema has no native JSON type on
    // SQL Server) — it infers a SQL type from the JS value and has no case for a
    // generic object, so an un-stringified object would fail to bind. Arrays,
    // Dates, and Buffers are left alone (mssql/tedious handle those natively).
    function coerceParamValue(value) {
        if (value !== null && typeof value === 'object' &&
            !(value instanceof Date) && !Buffer.isBuffer(value) && !Array.isArray(value)) {
            return JSON.stringify(value);
        }
        return value;
    }

    function bindParams(request, params) {
        (params || []).forEach((value, idx) => {
            const name = `p${idx + 1}`;
            // A value wrapped with paramTypes.binaryParam() targets a nullable
            // VARBINARY(MAX) column — bind it with an explicit type instead of
            // letting the driver infer one, since it can't infer anything
            // useful from a bare `null` (see paramTypes.js for the full story).
            if (isBinaryParam(value)) {
                request.input(name, sql.VarBinary(sql.MAX), value.value);
                return;
            }
            const coerced = coerceParamValue(value);
            if (isVarcharSafe(coerced)) {
                request.input(name, sql.VarChar(VARCHAR_PARAM_LENGTH), coerced);
                return;
            }
            request.input(name, coerced);
        });
    }

    async function run(requestFactory, sqlText, params) {
        await ready;
        const request = requestFactory();
        bindParams(request, params);
        return request.query(sqlText);
    }

    // `track` sees every statement's promise, so a transaction can wait for its own
    // statements before it commits or rolls back.
    function makeHandle(requestFactory, track = (pending) => pending) {
        const exec = (sqlText, params) => track(run(requestFactory, sqlText, params));
        return {
            getDialect: () => 'mssql',
            query: async (sqlText, params) => (await exec(sqlText, params)).recordset || [],
            queryOne: async (sqlText, params) => {
                const rows = (await exec(sqlText, params)).recordset || [];
                return rows[0] || null;
            },
            execute: async (sqlText, params) => {
                const result = await exec(sqlText, params);
                return { rowCount: result.rowsAffected?.[0] ?? 0, insertId: null };
            },
        };
    }

    const handle = makeHandle(() => pool.request());

    /*
     * A transaction holds one pooled connection from begin() until a commit() or
     * rollback() succeeds. Both refuse to run while one of the transaction's statements
     * is still in flight (EREQINPROG), which is exactly the state a callback leaves
     * behind when it throws without awaiting every statement it started, and a refused
     * rollback leaves the connection checked out for good. So the transaction waits for
     * its own statements to settle first, and refuses new ones from then on.
     */
    handle.withTransaction = async (fn) => {
        await ready;
        const transaction = new sql.Transaction(pool);
        await transaction.begin();
        const inflight = new Set();
        let finishing = false;
        const track = (pending) => {
            inflight.add(pending);
            const settled = () => inflight.delete(pending);
            pending.then(settled, settled);
            return pending;
        };
        const txHandle = makeHandle(() => {
            if (finishing) {
                throw Object.assign(new Error('The transaction has already finished.'), { code: 'ETXFINISHED' });
            }
            return new sql.Request(transaction);
        }, track);
        const settle = async () => {
            finishing = true;
            await Promise.allSettled([...inflight]);
        };
        try {
            const result = await fn(txHandle);
            await settle();
            await transaction.commit();
            return result;
        } catch (err) {
            await settle();
            try {
                await transaction.rollback();
            } catch (rollbackErr) {
                // The code only: the error can carry the failed statement's detail.
                warn('SQL Server transaction rollback failed', { code: rollbackErr?.code });
                releaseHeldConnection(transaction);
            }
            throw err;
        }
    };

    /*
     * Gives back the connection of a transaction whose rollback failed while still
     * holding it. Most failed rollbacks have already let go of it: SQL Server aborted
     * the transaction itself (EABORT; the driver released the connection when it saw
     * the abort), or the ROLLBACK statement failed (the driver releases the connection
     * in either outcome). What remains is a rollback refused before it reached the
     * server, after which nothing else would ever release the connection.
     *
     * mssql 12.7 has no public call for this: a transaction's connection is released
     * only by a successful commit() or rollback(), or by the driver's own abort handler
     * (lib/tedious/transaction.js, _abort). This does what that handler does: detach
     * the transaction's abort listener, drop its hold on the connection, and hand the
     * connection to the pool's public release(). It closes the connection first: its
     * transaction is still open on the server, and ending the session is what rolls it
     * back. The pool then discards the closed connection instead of lending it out
     * again, as its validation rejects a closed one (lib/tedious/connection-pool.js,
     * _poolValidate).
     */
    function releaseHeldConnection(transaction) {
        const connection = transaction._acquiredConnection;
        if (!connection) return;
        connection.removeListener('rollbackTransaction', transaction._abort);
        transaction._acquiredConnection = null;
        transaction._acquiredConfig = null;
        try {
            connection.close();
        } catch (closeErr) {
            warn('SQL Server connection close failed', { code: closeErr?.code });
        }
        pool.release(connection);
    }

    handle.close = async () => pool.close();

    handle.poolStats = () => ({
        max: pool.config?.pool?.max,
        borrowed: pool.borrowed,
        pending: pool.pending,
    });

    return handle;
}

module.exports = { createMssqlAdapter, buildConnectionConfig };
