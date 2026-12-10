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
 * stop() on the webhook dispatcher and delivery worker must wait for the batch in
 * progress, so the shutdown sequence (src/shutdown.js) never closes the database under
 * a running batch, and must keep any later tick from starting another.
 */

const test = require('node:test');
const assert = require('node:assert');
const path = require('node:path');

const r = (p) => path.resolve(__dirname, p);

/** Loads `modulePath` against stubs whose db.runDetached() runs `batch`. */
function load(modulePath, batch) {
    const publishListeners = [];
    const stubs = {
        [r('../../config/configLoader.js')]: { config: { webhooks: { delivery: { pollIntervalMs: 5 } }, httpClient: {} } },
        [r('../../config/logger.js')]: { info: () => {}, warn: () => {}, error: () => {}, debug: () => {} },
        [r('../../db/driver.js')]: { runDetached: () => batch() },
        [r('../../dao/eventDao.js')]: {},
        [r('../../utils/orgContext.js')]: {},
        [r('./subscriberRegistry.js')]: {},
        [r('./eventPublisher.js')]: { onPublished: (listener) => publishListeners.push(listener) },
        [r('./signer.js')]: {},
        [r('./fieldAtRest.js')]: {},
    };
    for (const [p, exports] of Object.entries(stubs)) {
        require.cache[p] = { id: p, filename: p, loaded: true, exports };
    }
    delete require.cache[modulePath];
    try {
        return { worker: require(modulePath), publishListeners };
    } finally {
        for (const p of Object.keys(stubs)) delete require.cache[p];
        delete require.cache[modulePath];
    }
}

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

for (const [name, file] of [['dispatcher', './dispatcher.js'], ['delivery worker', './deliveryWorker.js']]) {
    test(`${name}: stop() resolves only after the batch in progress, and no batch starts after it`, async () => {
        let batches = 0;
        let finish;
        const { worker, publishListeners } = load(r(file), () => {
            batches += 1;
            return new Promise((resolve) => { finish = resolve; });
        });
        worker.start();
        while (batches === 0) await pause(2);

        let stopped = false;
        const stopping = worker.stop().then(() => { stopped = true; });
        await pause(20);
        assert.equal(stopped, false, 'stop() resolved while a batch was running');
        finish();
        await stopping;

        for (const listener of publishListeners) listener();
        await pause(20);
        assert.equal(batches, 1);
    });

    test(`${name}: stop() before any batch resolves at once`, async () => {
        const { worker } = load(r(file), () => Promise.resolve());
        await worker.stop();
    });
}
