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
const { HealthChecker, formatTime } = require('./checker');
const { createTransitionLogger } = require('./transitionLog');

const T0 = Date.parse('2026-10-29T09:12:01.400Z');

function setup({ cacheTtlMs = 3000 } = {}) {
    const clock = { now: T0 };
    const lines = [];
    const logger = {
        error: (message, meta) => lines.push({ message, meta }),
        info: (message, meta) => lines.push({ message, meta }),
        warn: (message, meta) => lines.push({ message, meta }),
    };
    const checker = new HealthChecker({
        cacheTtlMs,
        now: () => clock.now,
        transitionLogger: createTransitionLogger({ logger }),
    });
    return { checker, clock, lines };
}

test('no checks is healthy with an empty checks object', async () => {
    const { checker } = setup();
    const result = await checker.evaluate();
    assert.deepStrictEqual(result, {
        healthy: true, status: 'ok', timestamp: '2026-10-29T09:12:01Z', checks: {},
    });
});

test('a check reporting a reason is down, and the result is unhealthy', async () => {
    const { checker } = setup();
    checker.register('database', async () => 'database unreachable');
    checker.register('other', async () => undefined);
    const result = await checker.evaluate();
    assert.equal(result.healthy, false);
    assert.equal(result.status, 'unhealthy');
    assert.deepStrictEqual(result.checks, {
        database: { status: 'down', error: 'database unreachable', since: '2026-10-29T09:12:01Z' },
        other: { status: 'up' },
    });
});

test('a check reporting a warning stays up and the result stays healthy', async () => {
    const { checker } = setup();
    checker.register('database', async () => ({ warning: 'database connection pool exhausted' }));
    const result = await checker.evaluate();
    assert.equal(result.healthy, true);
    assert.equal(result.status, 'ok');
    assert.deepStrictEqual(result.checks, {
        database: { status: 'up', warning: 'database connection pool exhausted' },
    });
});

test('since is kept while a check stays down and cleared when it recovers', async () => {
    const { checker, clock, lines } = setup({ cacheTtlMs: 0 });
    let reason = 'database unreachable';
    checker.register('database', async () => reason);

    await checker.evaluate();
    clock.now += 10000;
    const later = await checker.evaluate();
    assert.equal(later.checks.database.since, '2026-10-29T09:12:01Z');
    assert.equal(later.timestamp, '2026-10-29T09:12:11Z');

    reason = null;
    clock.now += 5000;
    assert.deepStrictEqual((await checker.evaluate()).checks.database, { status: 'up' });

    reason = 'database unreachable';
    clock.now += 1000;
    assert.equal((await checker.evaluate()).checks.database.since, '2026-10-29T09:12:17Z');

    assert.deepStrictEqual(lines.map((l) => l.message), [
        'health check failed', 'health check recovered', 'health check failed',
    ]);
    assert.deepStrictEqual(lines[1].meta, { check: 'database', down_for: '15s' });
});

test('a thrown error reports a generic reason, never its message', async () => {
    const { checker } = setup();
    checker.register('database', async () => {
        throw new Error('password authentication failed for user "admin" at db.internal:5432');
    });
    const result = await checker.evaluate();
    assert.equal(result.checks.database.error, 'check failed');
});

test('a slow check times out with a reason naming the timeout', async () => {
    const { checker } = setup();
    checker.register('database', () => new Promise(() => {}), { timeoutMs: 20 });
    const result = await checker.evaluate();
    assert.equal(result.checks.database.error, 'timed out after 20ms');
});

test('a check finishing within its timeout is not affected by it', async () => {
    const { checker } = setup();
    checker.register('database', async () => null, { timeoutMs: 1000 });
    assert.equal((await checker.evaluate()).healthy, true);
});

test('a result is reused within the cache lifetime and refreshed after it', async () => {
    const { checker, clock } = setup({ cacheTtlMs: 3000 });
    let runs = 0;
    checker.register('database', async () => { runs += 1; });

    const first = await checker.evaluate();
    clock.now += 2999;
    assert.strictEqual(await checker.evaluate(), first);
    assert.equal(runs, 1);

    clock.now += 1;
    await checker.evaluate();
    assert.equal(runs, 2);
});

test('concurrent callers share one evaluation', async () => {
    const { checker } = setup({ cacheTtlMs: 0 });
    let runs = 0;
    let release;
    checker.register('database', () => {
        runs += 1;
        return new Promise((resolve) => { release = resolve; });
    });

    const pending = [checker.evaluate(), checker.evaluate(), checker.evaluate()];
    await new Promise((resolve) => setImmediate(resolve));
    release();
    const results = await Promise.all(pending);
    assert.equal(runs, 1);
    assert.ok(results.every((r) => r === results[0]));

    const next = checker.evaluate();
    await new Promise((resolve) => setImmediate(resolve));
    release();
    await next;
    assert.equal(runs, 2);
});

test('formatTime renders UTC with second precision', () => {
    assert.equal(formatTime(Date.parse('2026-01-02T03:04:05.999Z')), '2026-01-02T03:04:05Z');
});

// Background refresher (start/stop/invalidate). These use real timers with short
// intervals; the clock the checker reads is the injected one, so the reported times and
// the stall guard are driven by the test rather than by how long the runs take.

/** Resolves once `condition()` holds, failing the test if it has not after `withinMs`. */
async function eventually(condition, withinMs = 2000) {
    const deadline = Date.now() + withinMs;
    while (!condition()) {
        if (Date.now() > deadline) assert.fail('condition not reached in time');
        await new Promise((resolve) => setTimeout(resolve, 2));
    }
}

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

test('a started checker answers at once even while its check never resolves', async (t) => {
    const { checker } = setup();
    checker.register('database', () => new Promise(() => {}), { timeoutMs: 50 });
    checker.start(10);
    t.after(() => checker.stop());

    const began = Date.now();
    const result = await checker.evaluate();
    assert.ok(Date.now() - began < 50, 'evaluate() waited on the check');
    assert.equal(result.healthy, false);
});

test('before its first run completes, a started checker reports every check not yet checked', async (t) => {
    const { checker } = setup();
    let release;
    checker.register('database', () => new Promise((resolve) => { release = resolve; }));
    checker.start(1000);
    t.after(() => checker.stop());

    const result = await checker.evaluate();
    assert.deepStrictEqual(result, {
        healthy: false,
        status: 'unhealthy',
        timestamp: '2026-10-29T09:12:01Z',
        checks: { database: { status: 'down', error: 'not yet checked', since: '2026-10-29T09:12:01Z' } },
    });

    release();
    await eventually(() => checker.cached);
    assert.equal((await checker.evaluate()).healthy, true);
});

test('start() resolves once the first run has completed', async (t) => {
    const { checker } = setup();
    let finish;
    checker.register('database', () => new Promise((resolve) => { finish = resolve; }));
    let started = false;
    const starting = checker.start(60000).then(() => { started = true; });
    t.after(() => checker.stop());
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(started, false);
    finish();
    await starting;
    assert.equal((await checker.evaluate()).healthy, true);
});

test('a started checker never runs the checks from evaluate()', async (t) => {
    const { checker } = setup({ cacheTtlMs: 0 });
    let runs = 0;
    checker.register('database', async () => { runs += 1; });
    checker.start(60000);
    t.after(() => checker.stop());
    await eventually(() => checker.cached);

    await Promise.all([checker.evaluate(), checker.evaluate(), checker.evaluate()]);
    assert.equal(runs, 1);
});

test('a check going down and coming back is seen one interval later, and logged once each way', async (t) => {
    const { checker, clock, lines } = setup();
    let reason = 'database unreachable';
    let runs = 0;
    checker.register('database', async () => { runs += 1; return reason; });
    checker.start(10);
    t.after(() => checker.stop());

    await eventually(() => runs >= 1 && checker.cached);
    const down = await checker.evaluate();
    assert.deepStrictEqual(down.checks.database,
        { status: 'down', error: 'database unreachable', since: '2026-10-29T09:12:01Z' });

    reason = null;
    clock.now += 5000;
    const seen = runs;
    await eventually(() => runs > seen && checker.cached.result.healthy);
    assert.deepStrictEqual((await checker.evaluate()).checks.database, { status: 'up' });
    assert.deepStrictEqual(lines.map((l) => l.message), ['health check failed', 'health check recovered']);
    assert.deepStrictEqual(lines[1].meta, { check: 'database', down_for: '5s' });
});

test('runs never overlap while a check hangs', async (t) => {
    const { checker } = setup();
    let active = 0;
    let maxActive = 0;
    let runs = 0;
    checker.register('database', async () => {
        runs += 1;
        active += 1;
        maxActive = Math.max(maxActive, active);
        await pause(15);
        active -= 1;
    });
    checker.start(1);
    t.after(() => checker.stop());
    await eventually(() => runs >= 4);
    assert.equal(maxActive, 1);
});

test('invalidate() starts a run now instead of waiting for the interval', async (t) => {
    const { checker } = setup();
    let runs = 0;
    checker.register('database', async () => { runs += 1; });
    checker.start(60000);
    t.after(() => checker.stop());
    await eventually(() => runs === 1 && checker.cached);

    checker.invalidate();
    assert.equal((await checker.evaluate()).checks.database.error, 'not yet checked');
    await eventually(() => runs === 2 && checker.cached);
    assert.equal((await checker.evaluate()).healthy, true);
});

test('invalidate() during a run reruns right after it, and never serves the earlier run\'s result', async (t) => {
    const { checker } = setup();
    let runs = 0;
    const releases = [];
    let reason = 'database unreachable';
    checker.register('database', () => {
        runs += 1;
        const answer = reason;
        return new Promise((resolve) => releases.push(() => resolve(answer)));
    });
    checker.start(60000);
    t.after(() => checker.stop());
    await eventually(() => runs === 1);

    reason = null;
    checker.invalidate();
    releases[0]();
    await eventually(() => runs === 2);
    // The first run finished after invalidate(): its "down" result must not be served.
    assert.equal(checker.cached, null);
    assert.equal((await checker.evaluate()).checks.database.error, 'not yet checked');

    releases[1]();
    await eventually(() => checker.cached);
    assert.equal((await checker.evaluate()).healthy, true);
});

test('invalidate() on a checker that was never started makes the next evaluate() run the checks', async () => {
    const { checker } = setup({ cacheTtlMs: 60000 });
    let runs = 0;
    checker.register('database', async () => { runs += 1; });
    await checker.evaluate();
    await checker.evaluate();
    assert.equal(runs, 1);

    checker.invalidate();
    await checker.evaluate();
    assert.equal(runs, 2);
});

test('invalidate() during an on-demand run makes later callers wait for a fresh run', async () => {
    const { checker } = setup({ cacheTtlMs: 60000 });
    let runs = 0;
    const releases = [];
    checker.register('database', () => {
        runs += 1;
        return new Promise((resolve) => releases.push(resolve));
    });

    const early = checker.evaluate();
    await new Promise((resolve) => setImmediate(resolve));
    checker.invalidate();
    const late = checker.evaluate();
    releases[0]();
    await early;
    await eventually(() => runs === 2);
    releases[1]();
    await late;
    assert.notStrictEqual(await late, await early);
    assert.strictEqual(await checker.evaluate(), await late);
});

test('a result older than two intervals plus the longest check timeout is reported as stalled', async (t) => {
    const { checker, clock } = setup();
    checker.register('database', async () => undefined, { timeoutMs: 1000 });
    checker.register('other', async () => undefined);
    // The next run is due 3s of real time from now, so as far as the injected clock
    // can tell, runs stop completing after the first one.
    checker.start(3000);
    t.after(() => checker.stop());
    await eventually(() => checker.cached);

    // 2 × 3s + 1s = 7s.
    clock.now += 7000;
    assert.equal((await checker.evaluate()).healthy, true);
    clock.now += 1;
    assert.deepStrictEqual(await checker.evaluate(), {
        healthy: false,
        status: 'unhealthy',
        timestamp: '2026-10-29T09:12:08Z',
        checks: {
            database: { status: 'down', error: 'health check stalled', since: '2026-10-29T09:12:01Z' },
            other: { status: 'down', error: 'health check stalled', since: '2026-10-29T09:12:01Z' },
        },
    });
});

test('stop() waits for the run in progress, leaves no timer and prevents further runs', async () => {
    const { checker } = setup();
    let runs = 0;
    let release;
    checker.register('database', () => {
        runs += 1;
        return new Promise((resolve) => { release = resolve; });
    });
    checker.start(1);
    await eventually(() => runs === 1);

    let stopped = false;
    const stopping = checker.stop().then(() => { stopped = true; });
    await pause(5);
    assert.equal(stopped, false, 'stop() resolved before the run in progress finished');
    release();
    await stopping;

    assert.equal(checker.refresh.timer, null);
    assert.equal(checker.refresh.running, null);
    // A stopped checker still answers, with its last result.
    assert.equal((await checker.evaluate()).healthy, true);
    await pause(20);
    checker.invalidate();
    await pause(5);
    assert.equal(runs, 1);
    assert.equal(checker.refresh.timer, null);
});
