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
 * Which service POST /oauth2-keys reaches. The services are stood in, so no database is opened.
 */

const test = require('node:test');
const assert = require('node:assert');

function stub(request, exports) {
    const filename = require.resolve(request);
    require.cache[filename] = { id: filename, filename, loaded: true, exports };
}

const reached = [];
stub('../../../services/oauth2KeyService', { createOAuth2Key: () => reached.push('application') });
stub('../../../services/agentKeyService', { createAgentKey: () => reached.push('agent') });
stub('../../../services/agentKeys', { SUBJECT: { APPLICATION: 'APPLICATION', AGENT: 'AGENT' } });
stub('../../../middlewares/csrfProtection', { requireCsrfForMutatingApi: (req, res, next) => next() });
stub('../../../utils/util', { sendError: (res, status, message) => { res.sent = { status, message }; } });

const { createOAuth2Key } = require('./oauth2KeysHandler');

async function post(body) {
    reached.length = 0;
    const res = {};
    await createOAuth2Key({ body }, res, (error) => { if (error) throw error; });
    return { reached: [...reached], sent: res.sent };
}

test('subjectType decides whether a key is an application\'s or an agent\'s', async () => {
    assert.deepStrictEqual((await post({ subjectType: 'AGENT' })).reached, ['agent']);
    assert.deepStrictEqual((await post({ subjectType: 'AGENT', link: { clientId: 'c' } })).reached, ['agent']);
    assert.deepStrictEqual((await post({ subjectType: 'APPLICATION' })).reached, ['application']);
    assert.deepStrictEqual((await post({})).reached, ['application']);
});

test('link without subjectType AGENT is refused, not registered as an application', async () => {
    const result = await post({ link: { clientId: 'c' } });
    assert.deepStrictEqual(result.reached, []);
    assert.deepStrictEqual(result.sent, {
        status: 400, message: '"link" is used only for an AI agent key (subjectType AGENT).',
    });
});
