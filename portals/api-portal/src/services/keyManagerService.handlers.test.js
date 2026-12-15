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
 * End-to-end tests for the key manager handlers, against a real database.
 *
 * The sibling file covers the validators in isolation. This one drives the
 * request handlers, because the rules that matter most here are about state
 * rather than payload shape: a key manager's environment and driver type are
 * fixed once it exists, its handle cannot move while keys reference it, and it
 * cannot be deleted out from under them. None of that is reachable without a
 * database holding the prior state.
 *
 * Same harness as oauth2KeyService.handlers.test.js: a throwaway sqlite file
 * built from the shipped schema, driven through one child process so that
 * later calls see what earlier ones did. Each test below asserts one step of
 * that run, so a failure names the behaviour rather than the batch.
 *
 * No key manager here needs a driver that dials: every operation under test is
 * the portal's own bookkeeping.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..');
const SERVICE_MODULE = path.join(__dirname, 'keyManagerService.js');
const SCHEMA = path.join(PROJECT_ROOT, 'database', 'schema.sqlite.sql');

const ORG = 'org-uuid-1';
const ADMIN = 'admin-1';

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
portal_id = "test-portal"

[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(dbFile)}

[api_portal.agent_keys]
enabled = true

# A config-declared key manager, so the "declared in configuration" branches have
# something real to collide with: those entries are not editable through the API.
[[api_portal.key_manager]]
id   = "from-config"
name = "Config KM"
type = "provision"
token_endpoint        = "https://idp.example.com/oauth2/token"
registration_endpoint = "https://idp.example.com/oauth2/register"

  [api_portal.key_manager.auth]
  method        = "client_credentials"
  client_id     = "inert"
  client_secret = "inert"
`;

const PROBE = `
const svc = require(${JSON.stringify(SERVICE_MODULE)});
const out = {};

function call(fn, req) {
    return new Promise((resolve) => {
        const res = {
            statusCode: 200,
            status(c) { this.statusCode = c; return this; },
            json(b) { resolve({ status: this.statusCode, body: b }); return this; },
            send(b) { resolve({ status: this.statusCode, body: b === undefined ? null : b }); return this; },
        };
        Promise.resolve(fn(req, res)).catch((e) => resolve({ status: 'THREW', body: String(e && e.message) }));
    });
}

const as = (extra) => Object.assign(
    { orgId: ${JSON.stringify(ORG)}, user: { sub: ${JSON.stringify(ADMIN)} }, query: {}, params: {}, body: {} },
    extra || {}
);

const base = {
    displayName: 'Primary KM',
    tokenEndpoint: 'https://idp.example.com/oauth2/token',
};

(async () => {
    // --- create -----------------------------------------------------------
    out.created = await call(svc.createKeyManager, as({ body: { ...base, id: 'primary' } }));
    out.createdSandbox = await call(svc.createKeyManager, as({
        body: { ...base, id: 'sandbox-km', displayName: 'Sandbox KM', keyType: 'SANDBOX' },
    }));
    out.duplicate = await call(svc.createKeyManager, as({ body: { ...base, id: 'primary' } }));
    out.badKeyType = await call(svc.createKeyManager, as({
        body: { ...base, id: 'bad-type', keyType: 'STAGING' },
    }));
    out.shadowsConfig = await call(svc.createKeyManager, as({
        body: { ...base, id: 'from-config', displayName: 'Shadow' },
    }));

    // --- read -------------------------------------------------------------
    out.list = await call(svc.getKeyManagers, as());
    out.get = await call(svc.getKeyManager, as({ params: { kmId: 'primary' } }));
    out.getMissing = await call(svc.getKeyManager, as({ params: { kmId: 'no-such-km' } }));

    // --- update -----------------------------------------------------------
    out.renamed = await call(svc.updateKeyManager, as({
        params: { kmId: 'primary' }, body: { ...base, displayName: 'Renamed KM' },
    }));
    out.afterRename = await call(svc.getKeyManager, as({ params: { kmId: 'primary' } }));

    out.keyTypeChange = await call(svc.updateKeyManager, as({
        params: { kmId: 'primary' }, body: { ...base, displayName: 'Renamed KM', keyType: 'SANDBOX' },
    }));
    out.keyTypeUnchanged = await call(svc.updateKeyManager, as({
        params: { kmId: 'primary' }, body: { ...base, displayName: 'Renamed KM', keyType: 'PRODUCTION' },
    }));

    out.updateConfigDeclared = await call(svc.updateKeyManager, as({
        params: { kmId: 'from-config' }, body: { ...base, displayName: 'nope' },
    }));
    out.updateMissing = await call(svc.updateKeyManager, as({
        params: { kmId: 'no-such-km' }, body: { ...base, displayName: 'nope' },
    }));

    // --- delete, with and without keys referencing it ----------------------
    out.deleteConfigDeclared = await call(svc.deleteKeyManager, as({ params: { kmId: 'from-config' } }));
    out.deleteMissing = await call(svc.deleteKeyManager, as({ params: { kmId: 'no-such-km' } }));
    out.deleteSandbox = await call(svc.deleteKeyManager, as({ params: { kmId: 'sandbox-km' } }));
    out.getAfterDelete = await call(svc.getKeyManager, as({ params: { kmId: 'sandbox-km' } }));

    // A key recorded against "primary" blocks both its rename and its deletion.
    new (require('node:sqlite').DatabaseSync)(${JSON.stringify('DB_FILE')}).prepare(
        \`INSERT INTO oauth2_consumer_keys
         (uuid, org_uuid, portal_id, key_manager_id, consumer_key, name, key_type, status, created_by, updated_by)
         VALUES (?,?,?,?,?,?,?,?,?,?)\`
    ).run('key-1', ${JSON.stringify(ORG)}, 'test-portal', 'primary', 'ck-1', 'a key',
          'PRODUCTION', 'ACTIVE', 'dev', 'dev');

    out.renameWithKeys = await call(svc.updateKeyManager, as({
        params: { kmId: 'primary' }, body: { ...base, id: 'primary-renamed', displayName: 'Renamed KM' },
    }));
    out.nameOnlyWithKeys = await call(svc.updateKeyManager, as({
        params: { kmId: 'primary' }, body: { ...base, displayName: 'Still Editable' },
    }));
    out.deleteWithKeys = await call(svc.deleteKeyManager, as({ params: { kmId: 'primary' } }));

    // --- "Supports AI agents": one key manager for app and agent keys ---
    const provisioning = (extra) => Object.assign({
        type: 'thunderid',
        registrationEndpoint: 'https://idp.example.com/oauth2/dcr/register',
        auth: { method: 'client_credentials', clientId: 'cid', clientSecret: 'secret' },
    }, extra || {});
    const agentsBody = (extra) => ({ ...base, id: 'thunder', displayName: 'Thunder',
        provisioning: provisioning(extra) });
    const AGENTS_URL = 'https://idp.example.com/agents';
    // The switch and the endpoint go together.
    out.agentsNoEndpoint = await call(svc.createKeyManager, as({
        body: { ...agentsBody(), id: 'thunder-x', supportsAgents: true },
    }));
    out.agentsEndpointOnly = await call(svc.createKeyManager, as({
        body: { ...agentsBody({ agentRegistrationEndpoint: AGENTS_URL }), id: 'thunder-y' },
    }));
    out.agentsNotBoolean = await call(svc.createKeyManager, as({
        body: { ...agentsBody({ agentRegistrationEndpoint: AGENTS_URL }), id: 'thunder-z', supportsAgents: 'yes' },
    }));
    out.agentsCreated = await call(svc.createKeyManager, as({
        body: { ...agentsBody({ agentRegistrationEndpoint: AGENTS_URL }), supportsAgents: true },
    }));
    out.agentsGet = await call(svc.getKeyManager, as({ params: { kmId: 'thunder' } }));
    out.agentsList = await call(svc.getKeyManagers, as({ user: { sub: ${JSON.stringify(ADMIN)}, isAdmin: true } }));
    // Token exchange is an agent-only grant: nameable here, and application keys keep one of theirs.
    const TX = 'urn:ietf:params:oauth:grant-type:token-exchange';
    out.grantsWithAgents = await call(svc.updateKeyManager, as({ params: { kmId: 'thunder' }, body: {
        provisioning: provisioning({ supportedGrantTypes: ['client_credentials', TX] }) } }));
    out.grantsAgentOnly = await call(svc.updateKeyManager, as({ params: { kmId: 'thunder' }, body: {
        provisioning: provisioning({ supportedGrantTypes: [TX] }) } }));
    out.grantsNoAgents = await call(svc.createKeyManager, as({ body: { ...base, id: 'no-agents', displayName: 'No Agents',
        provisioning: provisioning({ supportedGrantTypes: ['client_credentials', TX] }) } }));
    // The switch alone turns agents off, and takes the endpoint and the agent-only grant with it.
    out.agentsOffAlone = await call(svc.updateKeyManager, as({
        params: { kmId: 'thunder' }, body: { supportsAgents: false },
    }));
    out.agentsOffAloneAgain = await call(svc.updateKeyManager, as({
        params: { kmId: 'thunder' }, body: { displayName: 'Thunder' },
    }));
    out.agentsOnAgain = await call(svc.updateKeyManager, as({
        params: { kmId: 'thunder' }, body: { ...agentsBody({ agentRegistrationEndpoint: AGENTS_URL }), supportsAgents: true },
    }));
    // No agent keys yet: it can be switched off (with the endpoint), and on again.
    out.agentsCleared = await call(svc.updateKeyManager, as({
        params: { kmId: 'thunder' }, body: { ...agentsBody(), supportsAgents: false },
    }));
    out.agentsSetAgain = await call(svc.updateKeyManager, as({
        params: { kmId: 'thunder' }, body: { ...agentsBody({ agentRegistrationEndpoint: AGENTS_URL }), supportsAgents: true },
    }));
    // An agent key on it: removing the endpoint is refused; changing it is not.
    const seedDb = new (require('node:sqlite').DatabaseSync)(${JSON.stringify('DB_FILE')});
    seedDb.prepare(
        \`INSERT INTO oauth2_consumer_keys
         (uuid, org_uuid, portal_id, key_manager_id, consumer_key, name, key_type, status, created_by, updated_by)
         VALUES (?,?,?,?,?,?,?,?,?,?)\`
    ).run('agent-key-1', ${JSON.stringify(ORG)}, 'test-portal', 'thunder', 'agent-ck', 'bot',
          'PRODUCTION', 'ACTIVE', 'dev', 'dev');
    seedDb.prepare(
        \`INSERT INTO oauth2_consumer_key_agent_mappings (key_uuid, portal_id, agent_id, created_by)
         VALUES (?,?,?,?)\`
    ).run('agent-key-1', 'test-portal', 'agent-1', 'dev');
    out.agentsClearInUse = await call(svc.updateKeyManager, as({
        params: { kmId: 'thunder' }, body: { ...agentsBody(), supportsAgents: false },
    }));
    // Only the switch sent: still the keys that stop it, not the stored endpoint.
    out.agentsOffOnlyInUse = await call(svc.updateKeyManager, as({
        params: { kmId: 'thunder' }, body: { supportsAgents: false },
    }));
    // Switch kept (omitted): an endpoint left out is kept, an emptied one is refused.
    out.agentsOmitEndpoint = await call(svc.updateKeyManager, as({ params: { kmId: 'thunder' }, body: agentsBody() }));
    out.agentsDropEndpoint = await call(svc.updateKeyManager, as({
        params: { kmId: 'thunder' }, body: agentsBody({ agentRegistrationEndpoint: '' }),
    }));
    out.agentsMoved = await call(svc.updateKeyManager, as({
        params: { kmId: 'thunder' }, body: agentsBody({ agentRegistrationEndpoint: 'https://idp2.example.com/agents' }),
    }));
    out.agentsWrongType = await call(svc.createKeyManager, as({
        body: { ...base, id: 'wso2', displayName: 'IS', supportsAgents: true, provisioning: provisioning({
            type: 'wso2is', agentRegistrationEndpoint: AGENTS_URL }) },
    }));
    // A key manager whose applications are created in the identity server: the switch alone.
    out.linkKmCreated = await call(svc.createKeyManager, as({
        body: { ...base, id: 'linker', displayName: 'Linker', supportsAgents: true },
    }));
    out.linkKmOff = await call(svc.updateKeyManager, as({
        params: { kmId: 'linker' }, body: { ...base, displayName: 'Linker', supportsAgents: false },
    }));
    out.linkKmGet = await call(svc.getKeyManager, as({ params: { kmId: 'linker' } }));

    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})();
`;

let _results;
function results() {
    if (_results) return _results;
    tmpDir = tmpDir || fs.mkdtempSync(path.join(os.tmpdir(), 'ap-kmh-'));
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
            .run(${JSON.stringify(ORG)}, 'test-portal', 'Default', 'default', 'idp-1', '{}', 'test', 'test');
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

// ---------------------------------------------------------------------------
// create
// ---------------------------------------------------------------------------

test('createKeyManager stores one and answers 201', () => {
    const r = results().created;
    assert.equal(r.status, 201);
    assert.equal(r.body.id, 'primary');
    assert.equal(r.body.displayName, 'Primary KM');
});

test('createKeyManager records the environment it was created for', () => {
    assert.equal(results().created.body.keyType, 'PRODUCTION');
    assert.equal(results().createdSandbox.status, 201);
    assert.equal(results().createdSandbox.body.keyType, 'SANDBOX');
});

test('createKeyManager refuses a duplicate id with 409', () => {
    // The id is how a caller selects a key manager, so a second one under the
    // same id is a conflict rather than an update.
    assert.equal(results().duplicate.status, 409);
});

test('createKeyManager refuses an unknown environment with 400', () => {
    assert.equal(results().badKeyType.status, 400);
});

test('createKeyManager refuses an id already declared in configuration', () => {
    /*
     * A stored row on a config-declared handle would disappear behind the config
     * entry on every later read — created successfully and then invisible, which
     * is worse than being refused.
     */
    assert.equal(results().shadowsConfig.status, 409);
});

// ---------------------------------------------------------------------------
// read
// ---------------------------------------------------------------------------

test('getKeyManagers lists stored and config-declared key managers together', () => {
    const r = results().list;
    assert.equal(r.status, 200);
    const ids = (r.body.list || r.body).map((k) => k.id);
    assert.ok(ids.includes('primary'), 'the stored one is listed');
    assert.ok(ids.includes('from-config'), 'the config-declared one is listed beside it');
});

test('getKeyManager returns one by its handle', () => {
    assert.equal(results().get.status, 200);
    assert.equal(results().get.body.id, 'primary');
});

test('getKeyManager answers 404 for an unknown handle', () => {
    assert.equal(results().getMissing.status, 404);
});

// ---------------------------------------------------------------------------
// update
// ---------------------------------------------------------------------------

test('updateKeyManager renames a key manager that has no keys', () => {
    assert.equal(results().renamed.status, 200);
    assert.equal(results().afterRename.body.displayName, 'Renamed KM');
});

test('updateKeyManager refuses to change the environment, with 409', () => {
    /*
     * The keys already issued were recorded as one kind; relabelling the key
     * manager cannot change what they are. Refused as a conflict rather than a
     * 400 — the request is well formed, the current state is incompatible.
     */
    assert.equal(results().keyTypeChange.status, 409);
});

test('updateKeyManager accepts an unchanged environment in the payload', () => {
    // A read-modify-write round trip sends the whole object back. Only an actual
    // change is refused, or editing the display name would mean stripping fields.
    assert.equal(results().keyTypeUnchanged.status, 200);
});

test('updateKeyManager refuses to edit a config-declared key manager', () => {
    assert.equal(results().updateConfigDeclared.status, 409);
});

test('updateKeyManager answers 404 for an unknown handle', () => {
    assert.equal(results().updateMissing.status, 404);
});

// ---------------------------------------------------------------------------
// delete
// ---------------------------------------------------------------------------

test('deleteKeyManager removes one that nothing references', () => {
    assert.equal(results().deleteSandbox.status, 204);
    assert.equal(results().getAfterDelete.status, 404);
});

test('deleteKeyManager refuses a config-declared key manager', () => {
    assert.equal(results().deleteConfigDeclared.status, 409);
});

test('deleteKeyManager answers 404 for an unknown handle', () => {
    assert.equal(results().deleteMissing.status, 404);
});

// ---------------------------------------------------------------------------
// The guards that need keys to exist
// ---------------------------------------------------------------------------

test('a key manager with keys cannot be renamed', () => {
    /*
     * `oauth2_consumer_keys.key_manager_id` stores the handle as plain text with
     * no foreign key, so a rename does not cascade: every existing key would be
     * left pointing at an id that resolves to nothing.
     */
    const r = results().renameWithKeys;
    assert.equal(r.status, 409);
    assert.match(JSON.stringify(r.body), /key/i);
});

test('a key manager with keys can still be edited in every other way', () => {
    // Only the id is frozen. Refusing the whole update would make a key manager
    // uneditable the moment a developer created a key on it.
    assert.equal(results().nameOnlyWithKeys.status, 200);
});

test('a key manager with keys cannot be deleted', () => {
    // Deleting it would strand the keys and the clients they stand for at the
    // identity server, reachable by nothing.
    const r = results().deleteWithKeys;
    assert.equal(r.status, 409);
    assert.match(JSON.stringify(r.body), /still has 1 key/);
});

// ---------------------------------------------------------------------------
// agent registration endpoint
// ---------------------------------------------------------------------------

test('"Supports AI agents" on a key manager that registers clients needs its agent registration endpoint', () => {
    const r = results();
    assert.equal(r.agentsNoEndpoint.status, 400);
    assert.match(JSON.stringify(r.agentsNoEndpoint.body), /agentRegistrationEndpoint is required when supportsAgents is on/);
    assert.equal(r.agentsEndpointOnly.status, 400);
    assert.match(JSON.stringify(r.agentsEndpointOnly.body), /used only when supportsAgents is on/);
    assert.equal(r.agentsNotBoolean.status, 400);
    assert.match(JSON.stringify(r.agentsNotBoolean.body), /supportsAgents must be true or false/);
});

test('a key manager stores "Supports AI agents" and its agent registration endpoint and shows them', () => {
    const r = results();
    assert.equal(r.agentsCreated.status, 201, JSON.stringify(r.agentsCreated.body));
    assert.equal(r.agentsCreated.body.supportsAgents, true);
    assert.equal(r.agentsGet.body.supportsAgents, true);
    assert.equal(r.agentsGet.body.provisioning.agentRegistrationEndpoint, 'https://idp.example.com/agents');
    const listed = r.agentsList.body.list.find((km) => km.id === 'thunder');
    assert.equal(listed.supportsAgents, true);
});

test('"Supports AI agents" can be turned off while no agent keys use it', () => {
    const r = results();
    assert.equal(r.agentsCleared.status, 200, JSON.stringify(r.agentsCleared.body));
    assert.equal(r.agentsCleared.body.supportsAgents, false);
    assert.equal(r.agentsCleared.body.provisioning.agentRegistrationEndpoint, undefined);
    assert.equal(r.agentsSetAgain.status, 200, JSON.stringify(r.agentsSetAgain.body));
    assert.equal(r.agentsSetAgain.body.supportsAgents, true);
});

test('"Supports AI agents" sent alone turns agents off and clears what only agents use', () => {
    const r = results();
    for (const name of ['agentsOffAlone', 'agentsOffAloneAgain']) {
        assert.equal(r[name].status, 200, JSON.stringify(r[name].body));
        assert.equal(r[name].body.supportsAgents, false);
        assert.equal(r[name].body.provisioning.agentRegistrationEndpoint, undefined);
        assert.deepEqual(r[name].body.provisioning.supportedGrantTypes, ['client_credentials']);
        assert.equal(r[name].body.provisioning.hasClientSecret, true);
    }
    assert.equal(r.agentsOnAgain.status, 200, JSON.stringify(r.agentsOnAgain.body));
});

test('supportedGrantTypes may name token exchange only with agents, and leaves application keys a grant', () => {
    const r = results();
    const TX = 'urn:ietf:params:oauth:grant-type:token-exchange';
    assert.equal(r.grantsWithAgents.status, 200, JSON.stringify(r.grantsWithAgents.body));
    assert.deepEqual(r.grantsWithAgents.body.provisioning.supportedGrantTypes, ['client_credentials', TX]);
    assert.equal(r.grantsAgentOnly.status, 400);
    assert.match(JSON.stringify(r.grantsAgentOnly.body), /must include at least one grant type application keys can use/);
    assert.equal(r.grantsNoAgents.status, 400);
    assert.match(JSON.stringify(r.grantsNoAgents.body), /does not offer: urn:ietf:params:oauth:grant-type:token-exchange/);
});

test('"Supports AI agents" cannot be turned off while agent keys use it; the endpoint can change', () => {
    const r = results();
    assert.equal(r.agentsClearInUse.status, 409);
    assert.match(JSON.stringify(r.agentsClearInUse.body), /must keep supporting AI agents/);
    assert.equal(r.agentsOffOnlyInUse.status, 409, JSON.stringify(r.agentsOffOnlyInUse.body));
    assert.equal(r.agentsOmitEndpoint.status, 200, JSON.stringify(r.agentsOmitEndpoint.body));
    assert.equal(r.agentsOmitEndpoint.body.provisioning.agentRegistrationEndpoint, 'https://idp.example.com/agents');
    assert.equal(r.agentsDropEndpoint.status, 400);
    assert.equal(r.agentsMoved.status, 200, JSON.stringify(r.agentsMoved.body));
    assert.equal(r.agentsMoved.body.supportsAgents, true);
    assert.equal(r.agentsMoved.body.provisioning.agentRegistrationEndpoint, 'https://idp2.example.com/agents');
});

test('a key manager whose applications are created in the identity server takes "Supports AI agents" alone', () => {
    const r = results();
    assert.equal(r.linkKmCreated.status, 201, JSON.stringify(r.linkKmCreated.body));
    assert.equal(r.linkKmCreated.body.supportsAgents, true);
    assert.equal(r.linkKmCreated.body.type, 'provision');
    assert.equal(r.linkKmOff.status, 200, JSON.stringify(r.linkKmOff.body));
    assert.equal(r.linkKmGet.body.supportsAgents, false);
});

test('a key manager type that cannot make agent keys refuses an agent registration endpoint', () => {
    const r = results().agentsWrongType;
    assert.equal(r.status, 400);
    assert.match(JSON.stringify(r.body), /not available for this key manager type/);
});
