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

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-api-dto-'));
test.after(() => fs.rmSync(tmpDir, { recursive: true, force: true }));
const cfgFile = path.join(tmpDir, 'config.toml');
fs.writeFileSync(cfgFile, `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "test-portal"
`);
process.argv.push('--config', cfgFile);

const APIDTO = require('./apiDto');

const row = (extra = {}) => ({ handle: 'pets', name: 'Pets', version: 'v1', type: 'RestApi', ...extra });

test('an API with only an owner email returns it', () => {
    assert.deepEqual({ ...new APIDTO(row({ business_owner_email: 'biz@example.com' })).owners },
        { technicalOwner: undefined, businessOwner: undefined, businessOwnerEmail: 'biz@example.com' });
    assert.deepEqual({ ...new APIDTO(row({ technical_owner_email: 'tech@example.com' })).owners },
        { technicalOwner: undefined, businessOwner: undefined, technicalOwnerEmail: 'tech@example.com' });
});

test('owners are unchanged for an API with owner names, and absent without any owner field', () => {
    assert.deepEqual({ ...new APIDTO(row({ business_owner: 'Biz', technical_owner: 'Tech',
        business_owner_email: 'biz@example.com' })).owners },
    { technicalOwner: 'Tech', businessOwner: 'Biz', businessOwnerEmail: 'biz@example.com' });
    assert.equal(new APIDTO(row()).owners, undefined);
});
