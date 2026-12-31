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

const test = require('node:test');
const assert = require('node:assert');
const { createShutdown } = require('./shutdown');

const flush = () => new Promise((resolve) => setImmediate(resolve));

/**
 * Fakes for everything the shutdown touches, each recording into `events`. A step
 * whose name is in `hold` does not finish until `release(name)` is called.
 */
function setup({ hold = [], server = true } = {}) {
    const events = [];
    const waiting = new Map();
    const step = (name) => () => {
        events.push(`${name}:start`);
        if (!hold.includes(name)) {
            events.push(`${name}:done`);
            return Promise.resolve();
        }
        return new Promise((resolve) => waiting.set(name, () => { events.push(`${name}:done`); resolve(); }));
    };
    const release = (name) => waiting.get(name)();
    const logs = [];
    const exits = [];
    const fakeServer = {
        closeAllConnections: () => events.push('server:closeAllConnections'),
        close: (cb) => {
            events.push('server:close');
            if (hold.includes('server')) waiting.set('server', () => { events.push('server:closed'); cb(); });
            else { events.push('server:closed'); cb(); }
        },
    };
    const shutdown = createShutdown({
        getServer: () => (server ? fakeServer : undefined),
        healthChecker: { stop: step('health') },
        dispatcher: { stop: step('dispatcher') },
        deliveryWorker: { stop: step('deliveryWorker') },
        sessionStore: { close: () => events.push('sessionStore:close') },
        db: { close: step('db') },
        logger: {
            info: (message, meta) => logs.push({ level: 'info', message, meta }),
            warn: (message, meta) => logs.push({ level: 'warn', message, meta }),
            error: (message, meta) => logs.push({ level: 'error', message, meta }),
        },
        exit: (code) => { events.push(`exit:${code}`); exits.push(code); },
    });
    return { shutdown, events, release, logs, exits };
}

test('shutdown closes the server, stops the background work, closes the database, then exits 0', async () => {
    const { shutdown, events, exits } = setup();
    await shutdown('SIGTERM');
    assert.deepStrictEqual(events, [
        'server:closeAllConnections', 'server:close', 'server:closed',
        'health:start', 'health:done',
        'dispatcher:start', 'dispatcher:done',
        'deliveryWorker:start', 'deliveryWorker:done',
        'sessionStore:close',
        'db:start', 'db:done',
        'exit:0',
    ]);
    assert.deepStrictEqual(exits, [0]);
});

test('the database is closed only after every background stop has finished, and exit waits for it', async () => {
    const { shutdown, events, release } = setup({ hold: ['dispatcher', 'db'] });
    const done = shutdown('SIGTERM');
    await flush();
    // The other stops are not held up by the dispatcher's batch.
    assert.ok(events.includes('health:done') && events.includes('deliveryWorker:done'));
    assert.ok(!events.includes('db:start'), 'database closed while the dispatcher was still running');

    release('dispatcher');
    await flush();
    assert.ok(events.includes('db:start'));
    assert.ok(!events.some((e) => e.startsWith('exit:')), 'exited before the database had closed');

    release('db');
    await done;
    assert.deepStrictEqual(events.slice(-2), ['db:done', 'exit:0']);
});

test('nothing is stopped before the server has closed', async () => {
    const { shutdown, events, release } = setup({ hold: ['server'] });
    const done = shutdown('SIGTERM');
    await flush();
    assert.deepStrictEqual(events, ['server:closeAllConnections', 'server:close']);
    release('server');
    await done;
    assert.equal(events.at(-1), 'exit:0');
});

test('isShuttingDown tells whether a shutdown has begun', async () => {
    const { shutdown } = setup();
    assert.equal(shutdown.isShuttingDown(), false);
    const done = shutdown('SIGTERM');
    assert.equal(shutdown.isShuttingDown(), true);
    await done;
});

test('a second signal during shutdown runs nothing again', async () => {
    const { shutdown, events, release, exits, logs } = setup({ hold: ['db'] });
    const first = shutdown('SIGTERM');
    await flush();
    await shutdown('SIGINT');
    release('db');
    await first;

    for (const name of ['server:close', 'health:start', 'dispatcher:start', 'deliveryWorker:start', 'sessionStore:close', 'db:start']) {
        assert.equal(events.filter((e) => e === name).length, 1, `${name} ran more than once`);
    }
    assert.deepStrictEqual(exits, [0]);
    assert.ok(logs.some((l) => l.message === 'Shutdown already in progress' && l.meta.signal === 'SIGINT'));
});

test('without a server (stopped before listening) the rest still runs', async () => {
    const { shutdown, events } = setup({ server: false });
    await shutdown('SIGTERM');
    assert.equal(events[0], 'health:start');
    assert.deepStrictEqual(events.slice(-3), ['db:start', 'db:done', 'exit:0']);
});

test('a failing stop is logged by its code and does not keep the database open', async () => {
    const { events, logs, exits } = setup();
    const shutdown = createShutdown({
        healthChecker: {
            stop: () => Promise.reject(Object.assign(new Error('connect ECONNREFUSED db.internal:5432'), { code: 'ECONNREFUSED' })),
        },
        db: { close: async () => { events.push('db:closed'); } },
        logger: {
            info: () => {},
            warn: (message, meta) => logs.push({ level: 'warn', message, meta }),
            error: (message, meta) => logs.push({ level: 'error', message, meta }),
        },
        exit: (code) => exits.push(code),
    });
    await shutdown('SIGTERM');
    assert.deepStrictEqual(events, ['db:closed']);
    assert.deepStrictEqual(exits, [0]);
    assert.deepStrictEqual(logs, [{
        level: 'warn', message: 'Could not stop service cleanly', meta: { service: 'health checker', error: 'ECONNREFUSED' },
    }]);
});

test('a hung shutdown exits 1 once the force-exit timer fires', async () => {
    const exits = [];
    const shutdown = createShutdown({
        db: { close: () => new Promise(() => {}) },
        logger: { info: () => {}, warn: () => {}, error: () => {} },
        exit: (code) => exits.push(code),
        forceExitAfterMs: 10,
    });
    shutdown('SIGTERM');
    await new Promise((resolve) => setTimeout(resolve, 30));
    assert.deepStrictEqual(exits, [1]);
});
