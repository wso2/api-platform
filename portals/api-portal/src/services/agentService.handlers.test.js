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
 * The /agents handlers against a real database: creating an agent from JSON metadata,
 * a metadata file or a ZIP, the checks on what is uploaded, updating it, keeping it out
 * of /apis, and refusing to delete it while it has subscriptions or active keys.
 *
 * Same setup as apiMetadataService.planDelete.handlers.test.js: a temporary SQLite file
 * built from the shipped schema, driven through one child process so later calls see
 * what earlier ones did.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..');
const AGENT_SERVICE = path.join(__dirname, 'agentService.js');
const API_SERVICE = path.join(__dirname, 'apiMetadataService.js');
const DB_DRIVER = path.join(__dirname, '..', 'db', 'driver.js');
const ZIP_BUILDER = path.join(PROJECT_ROOT, 'test-support', 'zipBuilder.js');
const SCHEMA = path.join(PROJECT_ROOT, 'database', 'schema.sqlite.sql');
const CARD = path.join(PROJECT_ROOT, 'samples', 'agents', 'a2a', 'agent-card.json');

const ORG = 'org-uuid-1';
const PORTAL = 'test-portal';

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
const agents = require(${JSON.stringify(AGENT_SERVICE)});
const apis = require(${JSON.stringify(API_SERVICE)});
const portalDb = require(${JSON.stringify(DB_DRIVER)});
const { createZip } = require(${JSON.stringify(ZIP_BUILDER)});
const Database = require('node:sqlite').DatabaseSync;
const out = {};

function call(fn, req) {
    return new Promise((resolve) => {
        const res = {
            statusCode: 200,
            headers: {},
            setHeader() {},
            set(k, v) { this.headers[k] = v; return this; },
            type() { return this; },
            status(c) { this.statusCode = c; return this; },
            json(b) { resolve({ status: this.statusCode, body: b }); return this; },
            send(b) { resolve({ status: this.statusCode, headers: this.headers, body: b === undefined ? null : b }); return this; },
        };
        Promise.resolve(fn(req, res)).catch((e) => resolve({ status: 'THREW', body: String(e && e.message) }));
    });
}
const as = (extra) => Object.assign(
    { orgId: ${JSON.stringify(ORG)}, auth: { userId: 'admin-1' }, user: { sub: 'admin-1' },
      baseUrl: '/api/v0.9', query: {}, params: {}, body: {}, files: {} },
    extra || {}
);
const messages = (r) => (r.body && Array.isArray(r.body.errors) ? r.body.errors.map((e) => e.message) : r.body);
const short = (r) => ({ status: r.status, messages: messages(r) });
// For answers that carry one message rather than a list of errors.
const said = (r) => ({ status: r.status, message: r.body && r.body.message });

const card = fs.readFileSync(${JSON.stringify(CARD)});
// A second agent needs its own name: the name and version come from its card, and must be unique.
const zipCard = JSON.stringify({ ...JSON.parse(card), name: 'Zip Agent' });
const file = (name, content) => [{ originalname: name, buffer: Buffer.from(content) }];
const doc = (name, extra) => ({
    apiVersion: 'api-portal.api-platform.wso2.com/v1alpha1',
    kind: 'Agent',
    metadata: { name },
    spec: Object.assign({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: 'https://agents.example.com/' + name } }] }, extra || {}),
});
const yaml = (name, spec) => [
    'apiVersion: api-portal.api-platform.wso2.com/v1alpha1',
    'kind: Agent',
    'metadata:',
    '  name: ' + name,
    'spec:',
    ...spec,
].join('\\n');
const A2A_SPEC = ['  types: [API]', '  interfaces:', '    - type: A2A', '      endpoints:', '        productionUrl: https://agents.example.com/zip'];
const REST_SPEC = ['  types: [API]', '  displayName: Orders', '  version: v1', '  interfaces:', '    - type: REST', '      endpoints:', '        productionUrl: https://agents.example.com/orders'];
const zip = (entries) => file('agent.zip', '').map((f) => ({ ...f, buffer: createZip(entries) }));

(async () => {
    const db = new Database(${JSON.stringify('DB_FILE')});
    const contents = (handle) => db.prepare(
        'SELECT c.type, c.file_name FROM api_contents c JOIN api_metadata m ON m.uuid = c.api_uuid WHERE m.handle = ? ORDER BY c.type, c.file_name'
    ).all(handle).map((r) => r.type + ':' + r.file_name);
    const uuidOf = (handle) => (db.prepare('SELECT uuid FROM api_metadata WHERE handle = ?').get(handle) || {}).uuid;

    // --- create -------------------------------------------------------------
    out.createJson = await call(agents.createAgent, as({
        body: { metadata: JSON.stringify(doc('json-agent')) },
        files: { a2aDefinition: file('card.json', card) },
    }));
    out.jsonContents = contents('json-agent');
    out.createWrongKind = short(await call(agents.createAgent, as({
        body: { metadata: JSON.stringify({ ...doc('x'), kind: 'RestApi' }) },
        files: { a2aDefinition: file('card.json', card) },
    })));
    out.createZip = (await call(agents.createAgent, as({ files: { artifact: zip([
        { name: 'agent.yaml', content: yaml('zip-agent', A2A_SPEC) },
        { name: 'agent-card.json', content: zipCard },
        { name: 'docs/Guide.md', content: '# Guide' },
    ]) } }))).status;
    out.zipContents = contents('zip-agent');
    out.zipTwoDefinitions = short(await call(agents.createAgent, as({ files: { artifact: zip([
        { name: 'agent.yaml', content: yaml('two-defs', REST_SPEC) },
        { name: 'openapi.yaml', content: 'openapi: 3.0.0' },
        { name: 'openapi.json', content: '{"openapi":"3.0.0"}' },
    ]) } })));
    out.zipNoMetadata = short(await call(agents.createAgent, as({ files: { artifact: zip([
        { name: 'agent-card.json', content: card.toString() },
    ]) } })));
    out.fileBadApiVersion = short(await call(agents.createAgent, as({
        files: { metadata: file('agent.yaml', yaml('v-agent', A2A_SPEC).replace('v1alpha1', 'v9')), a2aDefinition: file('card.json', card) },
    })));
    out.fileSpecList = short(await call(agents.createAgent, as({
        files: { metadata: file('agent.yaml', yaml('l-agent', ['  - not a map'])) },
    })));
    out.fileBadName = short(await call(agents.createAgent, as({
        files: { metadata: file('agent.txt', yaml('n-agent', A2A_SPEC)) },
    })));
    out.viaApis = short(await call(apis.createAPIMetadata, as({ body: { metadata: JSON.stringify({ name: 'Sneaky', version: 'v1', type: 'AGENT' }) } })));

    // --- /apis does not list agents -----------------------------------------
    // By version, which reads the table directly: the REST API is the positive control,
    // and both agents carry version 1.2.0 from their card.
    const listNames = async (version) => ((await call(apis.getAllAPIMetadata, as({ query: { version } }))).body.list || [])
        .map((a) => a.name);
    out.apisV1 = await listNames('v1');
    out.apisAgentVersion = await listNames('1.2.0');

    // --- read ----------------------------------------------------------------
    const got = await call(agents.getAgent, as({ params: { agentId: 'json-agent' } }));
    out.getStatus = got.status;
    out.getDocument = got.body && got.body.document;
    out.getMissing = said(await call(agents.getAgent, as({ params: { agentId: 'no-such-agent' } })));
    const list = async (query) => {
        const r = await call(agents.getAllAgentsForOrganization, as({ query }));
        return [r.status, (r.body.list || []).map((a) => a.id).sort()];
    };
    out.listByVersion = await list({ version: '1.2.0' });
    out.listA2A = await list({ version: '1.2.0', type: 'A2A' });
    out.listRest = await list({ version: '1.2.0', type: 'REST' });
    out.listProtocol = await list({ version: '1.2.0', protocol: 'graphql' });
    const fileOf = (agentId, query, extra) => call(agents.getAgentContentFile, as(Object.assign({ params: { agentId }, query }, extra || {})));
    const cardFile = await fileOf('json-agent', { type: 'AGENT_CARD' });
    out.cardFile = { status: cardFile.status, type: cardFile.headers['Content-Type'], nosniff: cardFile.headers['X-Content-Type-Options'],
        name: JSON.parse(Buffer.from(cardFile.body).toString()).name };
    out.cardFileMissingAgent = said(await fileOf('no-such-agent', { type: 'AGENT_CARD' }));
    out.restFileMissing = said(await fileOf('json-agent', { type: 'API_DEFINITION' }));
    out.docWithoutName = said(await fileOf('json-agent', { type: 'DOCUMENT' }));
    out.cardFileNoOrg = said(await fileOf('json-agent', { type: 'AGENT_CARD' }, { orgId: undefined }));
    out.docFile = (await fileOf('zip-agent', { type: 'DOC_Other', fileName: 'Guide.md' })).status;

    // --- content, through the agent routes -----------------------------------
    out.contentAdd = (await call(agents.createAgentContent, as({ params: { agentId: 'json-agent' },
        files: { content: zip([{ name: 'docs/Setup.md', content: '# Setup' }]) } }))).status;
    out.contentReplace = (await call(agents.replaceAgentContent, as({ params: { agentId: 'json-agent' },
        files: { content: zip([{ name: 'docs/Usage.md', content: '# Usage' }]) } }))).status;
    out.contentAfterReplace = contents('json-agent');
    out.contentDelete = (await call(agents.deleteAgentContentFile, as({ params: { agentId: 'json-agent' },
        query: { type: 'DOC_Other', fileName: 'Usage.md' } }))).status;
    out.contentAfterDelete = contents('json-agent');

    // --- update -------------------------------------------------------------
    const update = (body, files) => call(agents.updateAgent, as({ params: { agentId: 'zip-agent' }, body, files: files || {} }));
    const zipDoc = JSON.stringify({ ...doc('zip-agent'), spec: { ...doc('zip-agent').spec, interfaces: [{ type: 'A2A', endpoints: { productionUrl: 'https://agents.example.com/zip' } }] } });
    out.updateBadDocs = short(await update({ metadata: zipDoc, docsToRemove: 'not json' }));
    out.updateBadDocEntry = short(await update({ metadata: zipDoc, docsToRemove: JSON.stringify([{ fileName: 'Guide.md' }]) }));
    out.updateBadThumbnail = short(await update({ metadata: zipDoc, removeThumbnail: 'maybe' }));
    out.updateOtherName = short(await update({ metadata: JSON.stringify(doc('another-name')) }));
    out.updateWrongKind = short(await update({ metadata: JSON.stringify({ ...doc('zip-agent'), kind: 'Mcp' }) }));
    out.updateOk = (await update({ metadata: zipDoc, docsToRemove: JSON.stringify(['Guide.md']), removeThumbnail: 'false' })).status;
    out.zipContentsAfterUpdate = contents('zip-agent');

    // --- delete is refused while it is in use -------------------------------
    const agentUuid = uuidOf('json-agent');
    await portalDb.execute("INSERT INTO subscription_plans (uuid, org_uuid, portal_id, handle, display_name, ref_id, created_by, updated_by) VALUES ('plan-1', ?, ?, 'gold', 'Gold', 'gold', 'test', 'test')", [${JSON.stringify(ORG)}, ${JSON.stringify(PORTAL)}]);
    await portalDb.execute("INSERT INTO subscriptions (uuid, created_by, updated_by, api_uuid, plan_uuid, org_uuid, portal_id, status) VALUES ('sub-1', 'dev-1', 'dev-1', ?, 'plan-1', ?, ?, 'ACTIVE')", [agentUuid, ${JSON.stringify(ORG)}, ${JSON.stringify(PORTAL)}]);
    const remove = () => call(agents.deleteAgent, as({ params: { agentId: 'json-agent' } }));
    out.deleteWithSubscription = await remove();
    await portalDb.execute("DELETE FROM subscriptions WHERE uuid = 'sub-1'");
    await portalDb.execute("INSERT INTO api_keys (uuid, api_uuid, org_uuid, portal_id, handle, display_name, status, created_by, updated_by) VALUES ('key-1', ?, ?, ?, 'k1', 'Key 1', 'ACTIVE', 'dev-1', 'dev-1')", [agentUuid, ${JSON.stringify(ORG)}, ${JSON.stringify(PORTAL)}]);
    out.deleteWithKey = await remove();
    await portalDb.execute("DELETE FROM api_keys WHERE uuid = 'key-1'");
    out.deleteOk = (await remove()).status;
    out.deletedRows = db.prepare("SELECT COUNT(*) AS n FROM api_metadata WHERE handle = 'json-agent'").get().n;

    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})();
`;

let _results;
function results() {
    if (_results) return _results;
    tmpDir = tmpDir || fs.mkdtempSync(path.join(os.tmpdir(), 'ap-agent-handlers-'));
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
        db.prepare('INSERT INTO api_metadata (uuid, org_uuid, portal_id, name, status, version, type, handle, created_by, updated_by) VALUES (?,?,?,?,?,?,?,?,?,?)')
            .run('api-1', ${JSON.stringify(ORG)}, ${JSON.stringify(PORTAL)}, 'Weather', 'PUBLISHED', 'v1', 'REST', 'weather-v1', 'test', 'test');
        db.prepare('INSERT INTO labels (uuid, org_uuid, portal_id, handle, display_name, created_by, updated_by) VALUES (?,?,?,?,?,?,?)')
            .run('label-1', ${JSON.stringify(ORG)}, ${JSON.stringify(PORTAL)}, 'default', 'Default', 'test', 'test');
    `);
    const seeded = spawnSync(process.execPath, [seed], { cwd: PROJECT_ROOT, encoding: 'utf8' });
    assert.equal(seeded.status, 0, `seeding failed: ${seeded.stderr}`);

    const cfgFile = path.join(tmpDir, 'config.toml');
    fs.writeFileSync(cfgFile, CONFIG(dbFile));
    const runner = path.join(tmpDir, 'probe.js');
    fs.writeFileSync(runner, PROBE.replaceAll(JSON.stringify('DB_FILE'), JSON.stringify(dbFile)));

    const run = spawnSync(process.execPath, [runner, '--config', cfgFile], {
        cwd: PROJECT_ROOT,
        encoding: 'utf8',
        env: { PATH: process.env.PATH, HOME: process.env.HOME },
    });
    assert.equal(run.status, 0, `probe failed: ${run.stderr}`);
    const line = run.stdout.split('\n').find((l) => l.startsWith('PROBE_JSON:'));
    assert.ok(line, `no PROBE_JSON in stdout: ${run.stdout}\n${run.stderr}`);
    _results = JSON.parse(line.slice('PROBE_JSON:'.length));
    return _results;
}

const statusAndMessages = (r) => [r.status, r.messages];

test('an agent is created from JSON metadata and its Agent Card is stored under its fixed name', () => {
    const r = results();
    assert.equal(r.createJson.status, 201);
    assert.equal(r.createJson.body.id, 'json-agent');
    assert.equal(r.createJson.body.displayName, 'Invoice Triage Agent', 'the name comes from the card');
    assert.deepEqual(r.createJson.body.interfaces.map((i) => [i.type, i.hasDefinition]), [['A2A', true]]);
    assert.deepEqual(r.jsonContents, ['AGENT_CARD:agent-card.json']);
});

test('JSON metadata that is not an Agent document is refused, on create and on update', () => {
    const message = "Field 'kind' must be 'Agent'.";
    assert.deepEqual(statusAndMessages(results().createWrongKind), [400, [message]]);
    assert.deepEqual(statusAndMessages(results().updateWrongKind), [400, [message]]);
});

test('an agent ZIP stores its card and documents', () => {
    assert.equal(results().createZip, 201);
    assert.deepEqual(results().zipContents, ['AGENT_CARD:agent-card.json', 'DOC_Other:Guide.md']);
});

test('an agent ZIP with two files for one definition is refused, naming the choices', () => {
    assert.deepEqual(statusAndMessages(results().zipTwoDefinitions), [400,
        ["The agent ZIP has more than one file for 'restDefinition'. Keep one of openapi.yaml, openapi.yml, openapi.json."]]);
});

test('an agent ZIP without agent.yaml is refused', () => {
    assert.deepEqual(statusAndMessages(results().zipNoMetadata), [400, ['agent-card.json: unknown top-level entry']]);
});

test('an agent.yaml with another apiVersion, or a spec that is not a map, is refused', () => {
    assert.deepEqual(statusAndMessages(results().fileBadApiVersion), [400, ["Field 'apiVersion' is invalid."]]);
    assert.deepEqual(statusAndMessages(results().fileSpecList), [400, ["Field 'spec' is invalid."]]);
});

test('a metadata file with an unexpected name is refused, listing agent.yaml', () => {
    const [status, messages] = statusAndMessages(results().fileBadName);
    assert.equal(status, 400);
    assert.match(messages[0], /'agent\.yaml'/);
});

test('/apis refuses to create an agent and never lists one', () => {
    assert.deepEqual(statusAndMessages(results().viaApis), [400, ['Agents must be created via /api/v0.9/agents']]);
    assert.deepEqual(results().apisV1, ['Weather'], 'the REST API is listed');
    assert.deepEqual(results().apisAgentVersion, [], 'agents with that version are not');
});

test('an update checks docsToRemove, removeThumbnail and the agent name', () => {
    const docsMessage = "Field 'docsToRemove' must be a JSON list of document file names or { fileName, type } entries.";
    const r = results();
    assert.deepEqual(statusAndMessages(r.updateBadDocs), [400, [docsMessage]]);
    assert.deepEqual(statusAndMessages(r.updateBadDocEntry), [400, [docsMessage]]);
    assert.deepEqual(statusAndMessages(r.updateBadThumbnail), [400, ["Field 'removeThumbnail' must be true or false."]]);
    assert.deepEqual(statusAndMessages(r.updateOtherName), [400, ["Field 'metadata.name' must match the agent being updated."]]);
});

test('an update without new files keeps the stored card and removes the listed documents', () => {
    assert.equal(results().updateOk, 200);
    assert.deepEqual(results().zipContentsAfterUpdate, ['AGENT_CARD:agent-card.json']);
});

test('an agent is not deleted while it has subscriptions or active keys, and is once it has neither', () => {
    const r = results();
    assert.equal(r.deleteWithSubscription.status, 409);
    assert.deepEqual(r.deleteWithSubscription.body.errors, [{ message: 'Agent has subscriptions.' }]);
    assert.equal(r.deleteWithKey.status, 409);
    assert.deepEqual(r.deleteWithKey.body.errors, [{ message: 'Agent has active keys.' }]);
    assert.equal(r.deleteOk, 200);
    assert.equal(r.deletedRows, 0);
});

test('an agent reads back with its document as written, and an unknown one is a 404', () => {
    const r = results();
    assert.equal(r.getStatus, 200);
    assert.equal(r.getDocument.kind, 'Agent');
    assert.equal(r.getDocument.metadata.name, 'json-agent');
    assert.deepEqual(r.getDocument.spec.interfaces, [{ type: 'A2A', endpoints: { productionUrl: 'https://agents.example.com/json-agent' } }]);
    assert.deepEqual(r.getMissing, { status: 404, message: 'Agent not found' });
});

test('the agent list filters by way of use and by REST protocol', () => {
    const r = results();
    assert.deepEqual(r.listByVersion, [200, ['json-agent', 'zip-agent']]);
    assert.deepEqual(r.listA2A, [200, ['json-agent', 'zip-agent']]);
    assert.deepEqual(r.listRest, [200, []]);
    assert.deepEqual(r.listProtocol, [200, []]);
});

test('a stored Agent Card is served as JSON, not sniffed; a missing one is a 404', () => {
    const r = results();
    assert.deepEqual(r.cardFile, { status: 200, type: 'application/json', nosniff: 'nosniff', name: 'Invoice Triage Agent' });
    assert.deepEqual(r.cardFileMissingAgent, { status: 404, message: 'Agent definition not found' });
    assert.deepEqual(r.restFileMissing, { status: 404, message: 'Agent definition not found' });
    assert.equal(r.cardFileNoOrg.status, 401);
});

test('documents are read by name, and the name is required', () => {
    const r = results();
    assert.equal(r.docFile, 200);
    assert.deepEqual(r.docWithoutName, { status: 400, message: "Query parameter 'fileName' is required for this type." });
});

test('agent content is added, replaced and deleted through the agent routes, keeping the card', () => {
    const r = results();
    assert.equal(r.contentAdd, 201);
    assert.equal(r.contentReplace, 200);
    assert.deepEqual(r.contentAfterReplace, ['AGENT_CARD:agent-card.json', 'DOC_Other:Usage.md']);
    assert.equal(r.contentDelete, 204);
    assert.deepEqual(r.contentAfterDelete, ['AGENT_CARD:agent-card.json']);
});
