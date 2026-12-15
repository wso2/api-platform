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

/*
 * Which service POST /oauth2-keys reaches, and what the agent key operations answer with agent keys
 * turned off. The services are stood in, so no database is opened.
 */

const test = require('node:test');
const assert = require('node:assert');

function stub(request, exports) {
    const filename = require.resolve(request);
    require.cache[filename] = { id: filename, filename, loaded: true, exports };
}

const reached = [];
let agentKeysOn = true;
stub('../../../services/oauth2KeyService', { createOAuth2Key: () => reached.push('application') });
stub('../../../services/agentKeyService', {
    createAgentKey: () => reached.push('agent'),
    rotateOAuth2KeySecret: () => reached.push('rotate'),
    updateOAuth2Key: () => reached.push('update'),
});
stub('../../../config/agentKeysSwitch', {
    agentKeysEnabled: () => agentKeysOn,
    AGENT_KEYS_OFF_MESSAGE: 'AI agent keys are not enabled in this portal.',
});
stub('../../../utils/util', { sendError: (res, status, message) => { res.sent = { status, message }; } });
stub('../../../services/agentKeys', { SUBJECT: { APPLICATION: 'APPLICATION', AGENT: 'AGENT' } });
stub('../../../middlewares/csrfProtection', { requireCsrfForMutatingApi: (req, res, next) => next() });

const { createOAuth2Key, rotateOAuth2KeySecret } = require('./oauth2KeysHandler');

async function post(body) {
    reached.length = 0;
    const res = {};
    await createOAuth2Key({ body }, res, (error) => { if (error) throw error; });
    return { reached: [...reached], sent: res.sent };
}

test('subjectType decides whether a key is an application\'s or an agent\'s', async () => {
    assert.deepStrictEqual((await post({ subjectType: 'AGENT' })).reached, ['agent']);
    assert.deepStrictEqual((await post({ subjectType: 'APPLICATION' })).reached, ['application']);
    assert.deepStrictEqual((await post({})).reached, ['application']);
});

test('with agent keys off, an agent key is refused and application keys are untouched', async () => {
    agentKeysOn = false;
    try {
        assert.deepStrictEqual(await post({ subjectType: 'AGENT' }),
            { reached: [], sent: { status: 400, message: 'AI agent keys are not enabled in this portal.' } });
        assert.deepStrictEqual(await post({ subjectType: 'APPLICATION' }), { reached: ['application'], sent: undefined });
        assert.deepStrictEqual(await post({}), { reached: ['application'], sent: undefined });
        // rotate-secret is for agent keys only: it isn't there while they are off.
        reached.length = 0;
        const res = {};
        await rotateOAuth2KeySecret({ params: { keyId: 'k1' } }, res, (error) => { if (error) throw error; });
        assert.deepStrictEqual(reached, []);
        assert.strictEqual(res.sent.status, 404);
    } finally {
        agentKeysOn = true;
    }
});

test('with agent keys on, rotate-secret reaches the agent key service', async () => {
    reached.length = 0;
    await rotateOAuth2KeySecret({ params: { keyId: 'k1' } }, {}, (error) => { if (error) throw error; });
    assert.deepStrictEqual(reached, ['rotate']);
});
