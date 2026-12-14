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
 * Parameter binding for SQL Server. ASCII strings must bind as VARCHAR — as NVARCHAR
 * they force a CONVERT_IMPLICIT on every VARCHAR key column, turning primary-key seeks
 * into scans that deadlock concurrent writers — while any non-ASCII string must keep
 * NVARCHAR so it isn't squeezed into the database code page.
 */

const test = require('node:test');
const assert = require('node:assert');

const MSSQL_PATH = require.resolve('mssql');
const ADAPTER_PATH = require.resolve('./mssqlAdapter');
const { binaryParam } = require('../paramTypes');

/** Loads the adapter against a fake `mssql` that records every request.input() call. */
function loadAdapter() {
    const inputs = [];
    const fakeMssql = {
        MAX: 'MAX',
        VarChar: (len) => ({ type: 'VarChar', len }),
        VarBinary: (len) => ({ type: 'VarBinary', len }),
        ConnectionPool: class {
            connect() { return Promise.resolve(); }
            on() {}
            request() {
                return {
                    input: (...args) => inputs.push(args),
                    query: async () => ({ recordset: [], rowsAffected: [1] }),
                };
            }
        },
    };
    require.cache[MSSQL_PATH] = { id: MSSQL_PATH, filename: MSSQL_PATH, loaded: true, exports: fakeMssql };
    delete require.cache[ADAPTER_PATH];
    try {
        const { createMssqlAdapter } = require(ADAPTER_PATH);
        return { adapter: createMssqlAdapter({ database: {} }), inputs };
    } finally {
        delete require.cache[MSSQL_PATH];
        delete require.cache[ADAPTER_PATH];
    }
}

test('an ASCII string binds as VARCHAR(8000)', async () => {
    const { adapter, inputs } = loadAdapter();
    await adapter.execute('UPDATE events SET status = @p1 WHERE uuid = @p2', ['DISPATCHED', '3f6c2b1e-9d1a-4c1e-8a57-0e2f1b9d7c44']);
    assert.deepStrictEqual(inputs, [
        ['p1', { type: 'VarChar', len: 8000 }, 'DISPATCHED'],
        ['p2', { type: 'VarChar', len: 8000 }, '3f6c2b1e-9d1a-4c1e-8a57-0e2f1b9d7c44'],
    ]);
});

test('a string with any non-ASCII character keeps the driver\'s NVARCHAR inference', async () => {
    const { adapter, inputs } = loadAdapter();
    await adapter.execute('UPDATE organizations SET display_name = @p1', ['Défault 組織']);
    assert.deepStrictEqual(inputs, [['p1', 'Défault 組織']]);
});

test('an over-long string keeps the default binding', async () => {
    const { adapter, inputs } = loadAdapter();
    const long = 'x'.repeat(8001);
    await adapter.execute('UPDATE t SET body = @p1', [long]);
    assert.deepStrictEqual(inputs, [['p1', long]]);
});

test('non-string values are untouched, and an ASCII JSON object binds as VARCHAR', async () => {
    const { adapter, inputs } = loadAdapter();
    const when = new Date(0);
    const buf = Buffer.from('ab');
    await adapter.execute('X', [null, 7, when, buf, { a: 1 }, binaryParam(null)]);
    assert.deepStrictEqual(inputs, [
        ['p1', null],
        ['p2', 7],
        ['p3', when],
        ['p4', buf],
        ['p5', { type: 'VarChar', len: 8000 }, '{"a":1}'],
        ['p6', { type: 'VarBinary', len: 'MAX' }, null],
    ]);
});

test('pool errors reach the hook, and poolStats reports the pool counters', () => {
    const listeners = {};
    const fakeMssql = {
        ConnectionPool: class {
            constructor() {
                this.config = { pool: { max: 12 } };
                this.borrowed = 4;
                this.pending = 2;
            }
            connect() { return Promise.resolve(); }
            on(event, fn) { listeners[event] = fn; }
        },
    };
    require.cache[MSSQL_PATH] = { id: MSSQL_PATH, filename: MSSQL_PATH, loaded: true, exports: fakeMssql };
    delete require.cache[ADAPTER_PATH];
    let adapter;
    const seen = [];
    try {
        adapter = require(ADAPTER_PATH).createMssqlAdapter({ database: {} }, { onPoolError: (err) => seen.push(err) });
    } finally {
        delete require.cache[MSSQL_PATH];
        delete require.cache[ADAPTER_PATH];
    }
    const err = new Error('socket hang up');
    listeners.error(err);
    assert.deepStrictEqual(seen, [err]);
    assert.deepStrictEqual(adapter.poolStats(), { max: 12, borrowed: 4, pending: 2 });
});

test('the pool waits longer than a connect attempt, so a hung connect fails as a connection error', () => {
    const { buildConnectionConfig } = require(ADAPTER_PATH);
    const { pool, connectionTimeout } = buildConnectionConfig({ database: { poolConnectionTimeoutMs: 30000 } });
    assert.strictEqual(connectionTimeout, 30000);
    assert.strictEqual(pool.acquireTimeoutMillis, 35000);
    assert.strictEqual(pool.createTimeoutMillis, 35000);
});

test('without a configured connect timeout, the pool waits longer than the driver default', () => {
    const { buildConnectionConfig } = require(ADAPTER_PATH);
    const { pool } = buildConnectionConfig({ database: {} });
    assert.strictEqual(pool.acquireTimeoutMillis, 20000);
    assert.strictEqual(pool.createTimeoutMillis, 20000);
});

test('require and verify-ca are rejected for SQL Server; disable and verify-full are accepted', () => {
    const { buildConnectionConfig } = require(ADAPTER_PATH);
    assert.throws(
        () => buildConnectionConfig({ database: { sslMode: 'require' } }),
        /ssl_mode.*not supported for SQL Server/
    );
    assert.throws(
        () => buildConnectionConfig({ database: { sslMode: 'verify-ca' } }),
        /ssl_mode.*not supported for SQL Server/
    );
    assert.doesNotThrow(() => buildConnectionConfig({ database: { sslMode: 'disable' } }));
    assert.doesNotThrow(() => buildConnectionConfig({ database: { sslMode: 'verify-full' } }));
});

test('queryOne returns null when the query produces no rows', async () => {
    const { adapter } = loadAdapter(); // fake pool returns recordset: []
    assert.strictEqual(await adapter.queryOne('SELECT 1', []), null);
});

test('queryOne returns the first row when results exist', async () => {
    const fakeMssql = {
        MAX: 'MAX',
        VarChar: (len) => ({ type: 'VarChar', len }),
        VarBinary: (len) => ({ type: 'VarBinary', len }),
        ConnectionPool: class {
            connect() { return Promise.resolve(); }
            on() {}
            request() {
                return {
                    input: () => {},
                    query: async () => ({ recordset: [{ id: 1 }, { id: 2 }] }),
                };
            }
        },
    };
    require.cache[MSSQL_PATH] = { id: MSSQL_PATH, filename: MSSQL_PATH, loaded: true, exports: fakeMssql };
    delete require.cache[ADAPTER_PATH];
    let adapter;
    try {
        adapter = require(ADAPTER_PATH).createMssqlAdapter({ database: {} });
    } finally {
        delete require.cache[MSSQL_PATH];
        delete require.cache[ADAPTER_PATH];
    }
    assert.deepStrictEqual(await adapter.queryOne('SELECT id FROM t', []), { id: 1 });
});

function loadAdapterForTransactions() {
    const events = [];
    const fakeMssql = {
        MAX: 'MAX',
        VarChar: (len) => ({ type: 'VarChar', len }),
        VarBinary: (len) => ({ type: 'VarBinary', len }),
        ConnectionPool: class {
            connect() { return Promise.resolve(); }
            on() {}
        },
        Transaction: class {
            begin()    { events.push('begin');    return Promise.resolve(); }
            commit()   { events.push('commit');   return Promise.resolve(); }
            rollback() { events.push('rollback'); return Promise.resolve(); }
        },
        Request: class {
            input() {}
            query() { return Promise.resolve({ recordset: [], rowsAffected: [1] }); }
        },
    };
    require.cache[MSSQL_PATH] = { id: MSSQL_PATH, filename: MSSQL_PATH, loaded: true, exports: fakeMssql };
    delete require.cache[ADAPTER_PATH];
    try {
        const { createMssqlAdapter } = require(ADAPTER_PATH);
        return { adapter: createMssqlAdapter({ database: {} }), events };
    } finally {
        delete require.cache[MSSQL_PATH];
        delete require.cache[ADAPTER_PATH];
    }
}

test('withTransaction commits and returns the result on success', async () => {
    const { adapter, events } = loadAdapterForTransactions();
    const result = await adapter.withTransaction(async () => 'ok');
    assert.strictEqual(result, 'ok');
    assert.deepStrictEqual(events, ['begin', 'commit']);
});

test('withTransaction rolls back and rethrows on error', async () => {
    const { adapter, events } = loadAdapterForTransactions();
    const boom = new Error('DB error');
    await assert.rejects(() => adapter.withTransaction(async () => { throw boom; }), boom);
    assert.deepStrictEqual(events, ['begin', 'rollback']);
});

test('withTransaction logs a rollback error by its code only and still rethrows the original', async () => {
    const fakeMssql = {
        MAX: 'MAX',
        VarChar: (len) => ({ type: 'VarChar', len }),
        VarBinary: (len) => ({ type: 'VarBinary', len }),
        ConnectionPool: class {
            connect() { return Promise.resolve(); }
            on() {}
        },
        Transaction: class {
            begin()    { return Promise.resolve(); }
            commit()   { return Promise.resolve(); }
            rollback() {
                return Promise.reject(Object.assign(new Error('Transaction has been aborted.'), { code: 'EABORT' }));
            }
        },
        Request: class {
            input() {}
            query() { return Promise.resolve({ recordset: [], rowsAffected: [1] }); }
        },
    };
    require.cache[MSSQL_PATH] = { id: MSSQL_PATH, filename: MSSQL_PATH, loaded: true, exports: fakeMssql };
    delete require.cache[ADAPTER_PATH];
    let adapter;
    const warnings = [];
    try {
        adapter = require(ADAPTER_PATH).createMssqlAdapter({ database: {} }, {
            logger: { warn: (message, meta) => warnings.push({ message, meta }) },
        });
    } finally {
        delete require.cache[MSSQL_PATH];
        delete require.cache[ADAPTER_PATH];
    }
    const boom = new Error('original error');
    await assert.rejects(() => adapter.withTransaction(async () => { throw boom; }), boom);
    assert.deepStrictEqual(warnings, [{ message: 'SQL Server transaction rollback failed', meta: { code: 'EABORT' } }]);
});

/*
 * A transaction's connection must always go back to the pool. The fakes below follow
 * mssql 12.7's rules: a transaction holds its connection from begin(); a statement on
 * it occupies it until the statement settles, and commit()/rollback() refuse with
 * EREQINPROG meanwhile; a successful commit()/rollback() releases the connection to
 * the pool.
 */
function loadAdapterWithRealisticTransactions({ rollbackFails = null } = {}) {
    const events = [];
    const released = [];
    const warnings = [];
    const statements = [];
    const connection = {
        closed: false,
        listeners: ['abort-listener'],
        close() { this.closed = true; events.push('close'); },
        removeListener(event, fn) {
            events.push(`removeListener:${event}`);
            this.listeners = this.listeners.filter((l) => l !== fn);
        },
    };
    const busy = (op) => Object.assign(new Error(`Can't ${op} transaction. There is a request in progress.`), { code: 'EREQINPROG' });
    let pool;
    const fakeMssql = {
        MAX: 'MAX',
        VarChar: (len) => ({ type: 'VarChar', len }),
        VarBinary: (len) => ({ type: 'VarBinary', len }),
        ConnectionPool: class {
            constructor() { pool = this; }
            connect() { return Promise.resolve(); }
            on() {}
            release(conn) { released.push(conn); events.push('release'); }
        },
        Transaction: class {
            constructor(parent) {
                this.parent = parent;
                this._abort = 'abort-listener';
                this._activeRequests = 0;
            }
            begin() { this._acquiredConnection = connection; events.push('begin'); return Promise.resolve(); }
            commit() {
                if (this._activeRequests) return Promise.reject(busy('commit'));
                events.push('commit');
                this.parent.release(this._acquiredConnection);
                this._acquiredConnection = null;
                return Promise.resolve();
            }
            rollback() {
                if (this._activeRequests) return Promise.reject(busy('rollback'));
                if (rollbackFails) return Promise.reject(rollbackFails);
                events.push('rollback');
                this.parent.release(this._acquiredConnection);
                this._acquiredConnection = null;
                return Promise.resolve();
            }
        },
        Request: class {
            constructor(transaction) { this.transaction = transaction; }
            input() {}
            query(sqlText) {
                this.transaction._activeRequests += 1;
                events.push(`query:${sqlText}`);
                return new Promise((resolve) => {
                    statements.push(() => {
                        this.transaction._activeRequests -= 1;
                        events.push(`settled:${sqlText}`);
                        resolve({ recordset: [], rowsAffected: [1] });
                    });
                });
            }
        },
    };
    require.cache[MSSQL_PATH] = { id: MSSQL_PATH, filename: MSSQL_PATH, loaded: true, exports: fakeMssql };
    delete require.cache[ADAPTER_PATH];
    try {
        const adapter = require(ADAPTER_PATH).createMssqlAdapter({ database: {} }, {
            logger: { warn: (message, meta) => warnings.push({ message, meta }) },
        });
        return { adapter, events, released, warnings, statements, connection, pool: () => pool };
    } finally {
        delete require.cache[MSSQL_PATH];
        delete require.cache[ADAPTER_PATH];
    }
}

const flush = () => new Promise((resolve) => setImmediate(resolve));

test('a callback that throws with a statement in flight: rollback waits for it, and the connection is released', async () => {
    const { adapter, events, released, statements, connection } = loadAdapterWithRealisticTransactions();
    const boom = new Error('callback failed');
    const outcome = adapter.withTransaction(async (tx) => {
        tx.execute('UPDATE a', []); // deliberately not awaited
        await flush();
        throw boom;
    });
    await flush();
    await flush();
    assert.ok(!events.includes('rollback'), 'rollback ran while the statement was in flight');

    statements[0]();
    await assert.rejects(outcome, boom);
    assert.deepStrictEqual(events, ['begin', 'query:UPDATE a', 'settled:UPDATE a', 'rollback', 'release']);
    assert.deepStrictEqual(released, [connection]);
});

test('a callback that returns with a statement in flight: commit waits for it', async () => {
    const { adapter, events, released, statements, connection } = loadAdapterWithRealisticTransactions();
    const outcome = adapter.withTransaction(async (tx) => {
        tx.execute('UPDATE a', []); // deliberately not awaited
        await flush();
        return 'done';
    });
    await flush();
    await flush();
    assert.ok(!events.includes('commit'));

    statements[0]();
    assert.strictEqual(await outcome, 'done');
    assert.deepStrictEqual(events, ['begin', 'query:UPDATE a', 'settled:UPDATE a', 'commit', 'release']);
    assert.deepStrictEqual(released, [connection]);
});

test('a statement started after the transaction finished is refused, not run on its connection', async () => {
    const { adapter, events } = loadAdapterWithRealisticTransactions();
    let leaked;
    await adapter.withTransaction(async (tx) => { leaked = tx; });
    await assert.rejects(() => leaked.execute('UPDATE late', []), { code: 'ETXFINISHED' });
    assert.ok(!events.includes('query:UPDATE late'));
});

test('a rollback that fails while still holding the connection closes it and releases it to the pool', async () => {
    const refused = Object.assign(new Error('Can\'t rollback transaction. There is a request in progress.'), {
        code: 'EREQINPROG', number: 0, sql: 'SELECT secret FROM t WHERE id = @p1',
    });
    const { adapter, events, released, warnings, connection } = loadAdapterWithRealisticTransactions({ rollbackFails: refused });
    const boom = new Error('callback failed');
    await assert.rejects(() => adapter.withTransaction(async () => { throw boom; }), boom);

    assert.deepStrictEqual(events, ['begin', 'removeListener:rollbackTransaction', 'close', 'release']);
    assert.deepStrictEqual(released, [connection]);
    assert.strictEqual(connection.closed, true);
    assert.deepStrictEqual(connection.listeners, []);
    assert.deepStrictEqual(warnings, [{ message: 'SQL Server transaction rollback failed', meta: { code: 'EREQINPROG' } }]);
});
