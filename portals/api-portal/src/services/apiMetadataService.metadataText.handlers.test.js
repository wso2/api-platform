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
 * The shared create and update handlers, for every kind (/apis, /mcp-servers, /agents):
 *  - the update response lists the saved tags, so a client that sends it back keeps them;
 *  - `metadata` text that is not a JSON object is a 400 naming the field, not a 500.
 *
 * Same setup as apiMetadataService.planCommit.handlers.test.js: a temporary SQLite file built
 * from the shipped schema, driven through one child process.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..');
const SERVICE = path.join(__dirname, 'apiMetadataService.js');
const API_DAO = path.join(__dirname, '..', 'dao', 'apiDao.js');
const CONSTANTS = path.join(__dirname, '..', 'utils', 'constants.js');
const SCHEMA = path.join(PROJECT_ROOT, 'database', 'schema.sqlite.sql');
const OPENAPI = path.join(PROJECT_ROOT, 'samples', 'apis', 'catalog-api-v1.0', 'definition.yaml');
const MCP_SCHEMA = path.join(PROJECT_ROOT, 'samples', 'mcps', 'mcp-everything-server-v1.0', 'definition.yaml');

const ORG = 'org-uuid-1';
const PORTAL = 'test-portal';
const BAD_METADATA = ['{"name": "x",', 'null', '[1,2]', '"text"', '42'];

let tmpDir;
test.after(() => {
    if (tmpDir) fs.rmSync(tmpDir, { recursive: true, force: true });
});

const CONFIG = (dbFile) => `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "${PORTAL}"

[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(dbFile)}
`;

const PROBE = `
const fs = require('fs');
const service = require(${JSON.stringify(SERVICE)});
const apiDao = require(${JSON.stringify(API_DAO)});
const constants = require(${JSON.stringify(CONSTANTS)});
const BAD_METADATA = ${JSON.stringify(BAD_METADATA)};
const file = (name, p) => [{ originalname: name, buffer: fs.readFileSync(p) }];

const KINDS = {
    apis: {
        forceType: undefined,
        files: { definition: file('openapi.yaml', ${JSON.stringify(OPENAPI)}) },
        metadata: { id: 'tag-api', name: 'Tag API', version: '1.0', type: 'REST',
            endPoints: { productionURL: 'https://t.example.com' } },
    },
    mcp: {
        forceType: constants.API_TYPE.MCP,
        files: { definition: file('definition.yaml', ${JSON.stringify(MCP_SCHEMA)}) },
        metadata: { id: 'tag-mcp', name: 'Tag MCP', version: '1.0', type: 'MCP',
            endPoints: { productionURL: 'https://m.example.com/mcp' } },
    },
    agent: {
        forceType: constants.API_TYPE.AGENT,
        files: { restDefinition: file('openapi.yaml', ${JSON.stringify(OPENAPI)}) },
        metadata: { id: 'tag-agent', name: 'Tag Agent', version: '1.0', agent: { types: ['API'],
            interfaces: [{ type: 'REST', protocol: 'Http', endpoints: { productionUrl: 'https://a.example.com/rest' } }] } },
    },
};

function call(fn, req) {
    return new Promise((resolve) => {
        const res = {
            statusCode: 200,
            setHeader() {},
            status(c) { this.statusCode = c; return this; },
            json(b) { resolve({ status: this.statusCode, body: b }); return this; },
            send(b) { resolve({ status: this.statusCode, body: JSON.parse(JSON.stringify(b === undefined ? null : b)) }); return this; },
        };
        Promise.resolve(fn(req, res)).catch((e) => resolve({ status: 'THREW', body: String(e && e.message) }));
    });
}

const as = (kind, extra) => Object.assign(
    { orgId: ${JSON.stringify(ORG)}, auth: { userId: 'admin-1' }, query: {}, params: {}, body: {}, files: {},
        __forceApiType: kind.forceType },
    extra
);
const storedTags = async (handle) => {
    const id = await apiDao.getId(${JSON.stringify(ORG)}, handle);
    const [row] = id ? await apiDao.getByCondition({ orgId: ${JSON.stringify(ORG)}, uuid: id }) : [];
    return row ? row.tags.map((tag) => tag.name).sort() : null;
};

(async () => {
    const out = {};
    for (const [name, kind] of Object.entries(KINDS)) {
        const handle = kind.metadata.id;
        const create = (metadata, files = kind.files) => call(service.createAPIMetadata,
            as(kind, { files, body: { metadata } }));
        const update = (metadata) => call(service.updateAPIMetadata,
            as(kind, { params: { apiId: handle }, body: { metadata } }));
        const r = out[name] = { bad: [] };

        const created = await create(JSON.stringify({ ...kind.metadata, tags: ['one', 'two'] }));
        r.created = created.status === 201 ? 201 : created;
        // An update that keeps the tags, then its response sent back with only the description changed.
        const first = await update(JSON.stringify({ ...kind.metadata, description: 'edited once', tags: ['one', 'two'] }));
        r.firstUpdate = { status: first.status, tags: first.body && first.body.tags };
        const echoed = await update(JSON.stringify({ ...first.body, description: 'edited twice' }));
        r.echoed = { status: echoed.status, tags: echoed.body && echoed.body.tags, stored: await storedTags(handle) };
        // Tags are still replaced and cleared on request.
        const replaced = await update(JSON.stringify({ ...kind.metadata, tags: ['three'] }));
        r.replaced = { tags: replaced.body && replaced.body.tags, stored: await storedTags(handle) };
        const cleared = await update(JSON.stringify({ ...kind.metadata, tags: [] }));
        r.cleared = { tags: cleared.body && cleared.body.tags, stored: await storedTags(handle) };

        for (const metadata of BAD_METADATA) {
            r.bad.push({ metadata, create: await create(metadata), update: await update(metadata) });
        }
    }
    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})();
`;

let _results;
let _failure;
function results() {
    if (_failure) throw _failure;
    if (_results) return _results;
    try {
        _results = runProbe();
    } catch (error) {
        _failure = error;
        throw error;
    }
    return _results;
}

function runProbe() {
    tmpDir = tmpDir || fs.mkdtempSync(path.join(os.tmpdir(), 'ap-metadata-text-'));
    const dbFile = path.join(tmpDir, 'portal.db');

    const seed = path.join(tmpDir, 'seed.js');
    fs.writeFileSync(seed, `
        const fs = require('fs');
        const Database = require('node:sqlite').DatabaseSync;
        const db = new Database(${JSON.stringify(dbFile)});
        db.exec(fs.readFileSync(${JSON.stringify(SCHEMA)}, 'utf8'));
        db.prepare(\`INSERT INTO organizations
            (uuid, portal_id, display_name, handle, idp_ref_id, configuration, created_by, updated_by)
            VALUES (?,?,?,?,?,?,?,?)\`)
            .run(${JSON.stringify(ORG)}, ${JSON.stringify(PORTAL)}, 'Default', 'default', 'idp-1', '{}', 'test', 'test');
        // Every new item is mapped to the organization's default label.
        db.prepare(\`INSERT INTO labels (uuid, org_uuid, portal_id, handle, display_name, created_by, updated_by)
            VALUES (?,?,?,?,?,?,?)\`)
            .run('label-1', ${JSON.stringify(ORG)}, ${JSON.stringify(PORTAL)}, 'default', 'Default', 'test', 'test');
    `);
    const seeded = spawnSync(process.execPath, [seed], { cwd: PROJECT_ROOT, encoding: 'utf8' });
    assert.equal(seeded.status, 0, `seeding failed: ${seeded.stderr}`);

    const cfgFile = path.join(tmpDir, 'config.toml');
    fs.writeFileSync(cfgFile, CONFIG(dbFile));
    const runner = path.join(tmpDir, 'probe.js');
    fs.writeFileSync(runner, PROBE);

    const run = spawnSync(process.execPath, [runner, '--config', cfgFile], {
        cwd: PROJECT_ROOT,
        encoding: 'utf8',
        env: { PATH: process.env.PATH, HOME: process.env.HOME },
    });
    assert.equal(run.status, 0, `probe failed: ${run.stderr}`);
    const line = run.stdout.split('\n').find((l) => l.startsWith('PROBE_JSON:'));
    assert.ok(line, `no PROBE_JSON in stdout: ${run.stdout}\n${run.stderr}`);
    return JSON.parse(line.slice('PROBE_JSON:'.length));
}

for (const kind of ['apis', 'mcp', 'agent']) {
    test(`${kind}: the update response lists the saved tags`, () => {
        const r = results()[kind];
        assert.equal(r.created, 201);
        assert.equal(r.firstUpdate.status, 200);
        assert.deepEqual([...r.firstUpdate.tags].sort(), ['one', 'two']);
    });

    test(`${kind}: an update response sent back keeps the tags`, () => {
        const r = results()[kind].echoed;
        assert.equal(r.status, 200);
        assert.deepEqual([...r.tags].sort(), ['one', 'two']);
        assert.deepEqual(r.stored, ['one', 'two']);
    });

    test(`${kind}: an update still replaces and clears the tags`, () => {
        const r = results()[kind];
        assert.deepEqual(r.replaced.tags, ['three']);
        assert.deepEqual(r.replaced.stored, ['three']);
        assert.deepEqual(r.cleared.tags, []);
        assert.deepEqual(r.cleared.stored, []);
    });

    test(`${kind}: metadata text that is not a JSON object is a 400 naming the field`, () => {
        for (const { metadata, create, update } of results()[kind].bad) {
            const expected = metadata === '{"name": "x",'
                ? "Field 'metadata' is not valid JSON"
                : "Field 'metadata' must be a JSON object";
            for (const [op, r] of [['create', create], ['update', update]]) {
                assert.equal(r.status, 400, `${op} ${metadata}: ${JSON.stringify(r.body)}`);
                assert.deepEqual(r.body.errors, [{ message: expected }], `${op} ${metadata}`);
            }
        }
    });
}
