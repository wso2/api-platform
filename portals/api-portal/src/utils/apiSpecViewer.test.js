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

const test = require('node:test');
const assert = require('node:assert');
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');

// The REST API specification page uses the viewer kept in this repository, at a known
// version. Follow src/scripts/stoplight-elements/README.md when updating the bundle.
const SRC_ROOT = path.resolve(__dirname, '..');
const PARTIAL = path.join(SRC_ROOT, 'pages', 'partials', 'api-specification.hbs');
const VIEWER = path.join(SRC_ROOT, 'scripts', 'stoplight-elements', 'web-components.min.js');
const VIEWER_SHA256 = '3a7b02e9b69e9630c1593e935ec94760d82f0d6290e72f41c5bddd9836332167';

test('the specification page loads the viewer from the portal', () => {
    const template = fs.readFileSync(PARTIAL, 'utf8');
    assert.match(template, /<elements-api /);
    assert.doesNotMatch(template, /https?:\/\/[^"']*@stoplight\/elements/);

    const assets = [...template.matchAll(
        /(?:src|href)="\{\{basePath\}\}\/technical-scripts\/(stoplight-elements\/[^"]+)"/g)].map((m) => m[1]);
    assert.deepStrictEqual(assets.map((f) => path.extname(f)).sort(), ['.css', '.js']);
    for (const file of assets) {
        assert.ok(fs.existsSync(path.join(SRC_ROOT, 'scripts', file)), `missing ${file}`);
    }
});

test('the viewer is the version described in its README', () => {
    const actual = crypto.createHash('sha256').update(fs.readFileSync(VIEWER)).digest('hex');
    assert.strictEqual(actual, VIEWER_SHA256);
});

test('the viewer shows links in descriptions as links', () => {
    // The embed step is one plugin in the Markdown pipeline, right after the schema step.
    const source = fs.readFileSync(VIEWER, 'utf8');
    assert.ok(source.includes(',HE)).use(e.rehypePlugins||[])'));
    assert.ok(!source.includes('.use(BE)'));
});
