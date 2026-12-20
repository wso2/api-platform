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

/* The Try with AI prompt: an agent's own prompt names it and how it is used; other pages keep the API prompt. */

const test = require('node:test');
const assert = require('node:assert/strict');

const MD_URL = 'https://portal.example.com/api-portal/acme/views/default/agent/helper.md';
let element;
global.document = { addEventListener: () => {}, getElementById: (id) => (id === 'agentPromptData' ? element : null) };
const { buildAgentPrompt } = require('./api-agent-prompt');
test.after(() => { delete global.document; });

test('an agent page asks the assistant about the agent, by name and way of use', () => {
    element = { dataset: { name: 'Invoice helper', kinds: 'A2A, REST' } };
    const prompt = buildAgentPrompt(MD_URL);
    assert.ok(prompt.startsWith('Please fetch the details of the "Invoice helper" agent'));
    assert.ok(prompt.includes(MD_URL));
    assert.ok(prompt.includes('It can be used via: A2A, REST.'));
    assert.ok(prompt.includes('An example request for one of its skills'));
});

test('an agent with no ways of use listed leaves that sentence out', () => {
    element = { dataset: {} };
    const prompt = buildAgentPrompt(MD_URL);
    assert.ok(prompt.includes('Please fetch the details of the "" agent'));
    assert.ok(!prompt.includes('It can be used via'));
});

test('an API or MCP server page keeps the API prompt', () => {
    element = null;
    const prompt = buildAgentPrompt(MD_URL);
    assert.ok(prompt.startsWith('Please fetch the API details'));
    assert.ok(prompt.includes(MD_URL));
});
