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

const { formatDuration } = require('./duration');
const { createTransitionLogger } = require('./transitionLog');

// Reason reported for a check that threw instead of returning one. The thrown error's
// own text is never reported: it may carry driver detail such as a host or a user.
const CHECK_FAILED = 'check failed';
// Reasons reported while the background refresher has no result that can be served:
// before its first run completes (or the first after invalidate()), and when its runs
// have stopped completing. Like every other reason, neither carries any detail.
const NOT_YET_EVALUATED = 'not yet checked';
const STALLED = 'health check stalled';

/** Renders epoch milliseconds in UTC as RFC 3339 with second precision. */
function formatTime(ms) {
    return new Date(Math.floor(ms / 1000) * 1000).toISOString().replace('.000Z', 'Z');
}

/**
 * Runs the registered health checks and turns them into one result shared by /health
 * and /ready.
 *
 * It works in one of two modes:
 *   - On demand (the default): a result is reused for `cacheTtlMs`, and callers
 *     arriving while an evaluation is running wait for that evaluation instead of
 *     starting another, so the probe rate never multiplies the work done by the checks.
 *   - In the background, once start() is called: the checks run on their own schedule
 *     and evaluate() only ever returns the latest result, so a request never waits on
 *     a dependency, however slow it is.
 *
 * A check is an async function that resolves to nothing when its dependency is up, to
 * a short, safe reason string when it is down, or to `{ warning }` when it is up but
 * under strain worth reporting. A warning never makes the result unhealthy. Each check
 * runs under its own timeout.
 */
class HealthChecker {
    constructor({ cacheTtlMs, now = Date.now, transitionLogger = createTransitionLogger() } = {}) {
        this.cacheTtlMs = cacheTtlMs;
        this.now = now;
        this.transitions = transitionLogger;
        this.checks = new Map();
        // When each check that is currently down went down, kept across evaluations.
        this.since = new Map();
        this.cached = null;
        this.inflight = null;
        // Bumped by invalidate(): a run that started under an older generation still
        // answers the callers already waiting for it, but its result is never stored.
        this.generation = 0;
        // The background refresher's state, set by start().
        this.refresh = null;
    }

    /** Registers a check under `name`, bounded by `timeoutMs` when one is given. */
    register(name, fn, { timeoutMs } = {}) {
        this.checks.set(name, { fn, timeoutMs });
    }

    /**
     * Resolves to `{ healthy, status: 'ok' | 'unhealthy', timestamp, checks }`, where
     * each check is `{ status: 'up' }`, `{ status: 'up', warning }` or
     * `{ status: 'down', error, since }`.
     *
     * Once start() has been called this never runs the checks: it resolves at once to
     * the latest background result, or to an unhealthy one when there is none yet or
     * the refresher has stalled.
     */
    evaluate() {
        if (this.refresh) {
            return Promise.resolve(this.latest());
        }
        if (this.cached && this.now() - this.cached.evaluatedAtMs < this.cacheTtlMs) {
            return Promise.resolve(this.cached.result);
        }
        if (!this.inflight) {
            this.inflight = this.trackInflight(this.runChecks());
        }
        return this.inflight;
    }

    /**
     * Runs the checks in the background: once now, then `intervalMs` after each run
     * finishes. Runs never overlap, so a dependency that hangs delays the next run
     * instead of stacking more of them up behind it. The timer does not hold the
     * process open. Calling it again while started does nothing.
     *
     * Resolves once the first run has finished, so a caller can wait until there is a
     * result to serve.
     */
    async start(intervalMs) {
        if (this.refresh) return;
        this.refresh = {
            intervalMs,
            timer: null,
            stopped: false,
            // The current run, and whether another is due as soon as it finishes.
            running: null,
            again: false,
            // Since when no servable result has existed (start, or the last invalidate()).
            pendingSinceMs: this.now(),
        };
        this.refreshNow();
        await this.refresh.running;
    }

    /**
     * Stops the background refresher and resolves once a run in progress, if any, has
     * finished. A run finishes when each check has settled or hit its timeout, so a
     * check's own work can still be running after this resolves: draining that work is
     * the dependency's job (db.close() waits for a health ping still in flight). A
     * stopped checker keeps answering with its last result.
     */
    async stop() {
        const refresh = this.refresh;
        if (!refresh) return;
        refresh.stopped = true;
        clearTimeout(refresh.timer);
        refresh.timer = null;
        if (refresh.running) await refresh.running;
    }

    /**
     * Discards the current result, so that nothing evaluated before this call is served
     * after it. In the background, a fresh run starts now, or right after the run in
     * progress; until it completes, evaluate() reports the result as not yet evaluated.
     * On demand, the next evaluate() runs the checks again, after any run in progress.
     */
    invalidate() {
        this.generation += 1;
        this.cached = null;
        if (this.refresh) {
            this.refresh.pendingSinceMs = this.now();
            this.refreshNow();
            return;
        }
        if (this.inflight) {
            // Callers already waiting keep the answer they asked for; later callers wait
            // for a run that starts after it, so two runs never overlap.
            this.inflight = this.trackInflight(this.inflight.then(() => this.runChecks()));
        }
    }

    /** Clears `inflight` when `promise` settles, unless a newer run has replaced it. */
    trackInflight(promise) {
        const tracked = promise.finally(() => {
            if (this.inflight === tracked) this.inflight = null;
        });
        return tracked;
    }

    /** Starts a background run now, or right after the run in progress. */
    refreshNow() {
        const refresh = this.refresh;
        if (!refresh || refresh.stopped) return;
        if (refresh.running) {
            refresh.again = true;
            return;
        }
        clearTimeout(refresh.timer);
        refresh.timer = null;
        // runChecks() turns every check failure into a reason, so the catch only keeps
        // the schedule going should the transition log itself throw.
        refresh.running = this.runChecks().catch(() => {}).then(() => {
            refresh.running = null;
            if (refresh.stopped) return;
            if (refresh.again) {
                refresh.again = false;
                this.refreshNow();
                return;
            }
            refresh.timer = setTimeout(() => this.refreshNow(), refresh.intervalMs);
            refresh.timer.unref?.();
        });
    }

    /**
     * The result the background refresher serves now. A result older than two
     * intervals plus the longest check timeout means runs have stopped completing
     * (each one is bounded by its checks' timeouts), so it is no longer reported as
     * the dependencies' state.
     */
    latest() {
        const refresh = this.refresh;
        if (!this.cached) {
            return this.unhealthyResult(NOT_YET_EVALUATED, refresh.pendingSinceMs);
        }
        let longestTimeoutMs = 0;
        for (const { timeoutMs } of this.checks.values()) {
            longestTimeoutMs = Math.max(longestTimeoutMs, timeoutMs || 0);
        }
        const maxAgeMs = 2 * refresh.intervalMs + longestTimeoutMs;
        if (this.now() - this.cached.evaluatedAtMs > maxAgeMs) {
            return this.unhealthyResult(STALLED, this.cached.evaluatedAtMs);
        }
        return this.cached.result;
    }

    /** An unhealthy result reporting every registered check down for `reason`. */
    unhealthyResult(reason, sinceMs) {
        const checks = {};
        for (const name of this.checks.keys()) {
            checks[name] = { status: 'down', error: reason, since: formatTime(sinceMs) };
        }
        return { healthy: false, status: 'unhealthy', timestamp: formatTime(this.now()), checks };
    }

    async runChecks() {
        const generation = this.generation;
        const names = [...this.checks.keys()];
        const reasons = await Promise.all(names.map((name) => this.runOne(this.checks.get(name))));
        const nowMs = this.now();

        const observed = {};
        const checks = {};
        let healthy = true;
        names.forEach((name, i) => {
            const reason = reasons[i];
            if (!reason || typeof reason === 'object') {
                this.since.delete(name);
                const warning = reason?.warning;
                observed[name] = warning ? { status: 'up', warning } : { status: 'up' };
                checks[name] = warning ? { status: 'up', warning } : { status: 'up' };
                return;
            }
            healthy = false;
            if (!this.since.has(name)) this.since.set(name, nowMs);
            const sinceMs = this.since.get(name);
            observed[name] = { status: 'down', error: reason, sinceMs };
            checks[name] = { status: 'down', error: reason, since: formatTime(sinceMs) };
        });

        this.transitions.observe(observed, nowMs);
        const result = {
            healthy,
            status: healthy ? 'ok' : 'unhealthy',
            timestamp: formatTime(nowMs),
            checks,
        };
        if (generation === this.generation) {
            this.cached = { evaluatedAtMs: nowMs, result };
        }
        return result;
    }

    /**
     * Runs one check and resolves to its failure reason, to `{ warning }` when it is up
     * with a warning, or to null when it is simply up.
     */
    async runOne({ fn, timeoutMs }) {
        let timer;
        const attempt = Promise.resolve()
            .then(fn)
            .then((reason) => reason || null, () => CHECK_FAILED);
        if (!timeoutMs) return attempt;
        const timeout = new Promise((resolve) => {
            timer = setTimeout(() => resolve(`timed out after ${formatDuration(timeoutMs)}`), timeoutMs);
            timer.unref?.();
        });
        try {
            return await Promise.race([attempt, timeout]);
        } finally {
            clearTimeout(timer);
        }
    }
}

module.exports = { HealthChecker, formatTime };
