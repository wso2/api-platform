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
const yaml = require('../utils/yaml');
const db = require('../db/driver');
const { NotFoundError } = require('../utils/errors/customErrors');
const kmDao = require('../dao/keyManagerDao');
const kmRegistry = require('./keyManagerRegistry');
const kmConfigDao = require('../dao/keyManagerConfigurationDao');
const oauth2KeyDao = require('../dao/oauth2ConsumerKeyDao');
const { agentKeysEnabled, AGENT_KEYS_OFF_MESSAGE } = require('../config/agentKeysSwitch');
const agentMappingDao = require('../dao/oauth2KeyAgentMappingDao');
const { registeredTypes } = require('../keymanagers/core/registry');
const {
    declaredGrantTypes, agentOnlyGrantTypes, validateSettings, checkAgentSupport,
} = require('../keymanagers/core/settings');
const { assertDialable, buildClient } = require('../keymanagers/core/httpClient');
const { assertAllowedScheme } = require('../utils/destinationGuard');
const { DB_CLIENT_POLICY } = require('./keyManagerDriverBuilder');
const { KeyManagerDTO, KeyManagerPublicDTO } = require('../dto/keyManagerDto');
const userIdpReferenceDao = require('../dao/userIdpReferenceDao');
const constants = require('../utils/constants');
const util = require('../utils/util');
const logger = require('../config/logger');
const { logUserAction } = require('../middlewares/auditLogger');
const crypto = require('crypto');

// ---------------------------------------------------------------------------
// YAML ingestion helpers (mirrors parseIdentityProviderFromYamlFile pattern)
// ---------------------------------------------------------------------------

/**
 * Map a parsed KeyManager YAML document to the service-layer payload format.
 */
function mapYamlToKeyManager(yamlDoc) {
    const spec = yamlDoc.spec || {};
    return {
        handle: yamlDoc.metadata?.name || spec.name,
        displayName: spec.displayName || spec.name,
        enabled: spec.enabled !== undefined ? spec.enabled : true,
        tokenEndpoint: spec.tokenEndpoint,
    };
}

/**
 * Parse a single keymanager.yaml buffer into a service-layer payload.
 */
function parseKeyManagerFromYamlFile(buffer) {
    const yamlDoc = yaml.load(buffer.toString('utf8'));
    if (!yamlDoc) {
        const err = new Error('Empty YAML file');
        err.name = 'ValidationError';
        throw err;
    }
    if (yamlDoc.kind !== 'KeyManager') {
        const err = new Error(`Unexpected YAML kind: ${yamlDoc.kind}. Expected "KeyManager".`);
        err.name = 'ValidationError';
        throw err;
    }
    return mapYamlToKeyManager(yamlDoc);
}

/**
 * Parse a YAML buffer that may contain multiple KeyManager documents.
 * Supports the `---` multi-doc separator.
 */
function parseKeyManagersFromYamlFile(buffer) {
    const docs = yaml.loadAll(buffer.toString('utf8'));
    return docs
        .filter(doc => doc && doc.kind === 'KeyManager')
        .map(mapYamlToKeyManager);
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

/**
 * Resolve the payload from the request — either a JSON body or a YAML file upload.
 * When a `keymanager` file is attached, parse it; otherwise fall back to req.body.
 */
function _resolvePayload(req) {
    const file = req.files?.keymanager?.[0] || req.file;
    if (file) {
        return parseKeyManagerFromYamlFile(file.buffer);
    }
    const payload = req.body;
    if (payload && payload.id) {
        payload.handle = payload.id;
    }
    return payload;
}

// Handles are used to build route segments, so a caller-supplied id must be restricted
// to a safe character set. Generated handles are UUIDs, which already satisfy this.
const HANDLE_PATTERN = /^[a-zA-Z0-9_-]+$/;

function _validateRequiredFields(payload) {
    const missing = ['displayName', 'tokenEndpoint']
        .filter(f => !payload[f]);
    if (missing.length) {
        return `Missing required fields: ${missing.join(', ')}`;
    }
    const endpoint = payload.tokenEndpoint.trim();
    if (!endpoint) {
        return 'tokenEndpoint must not be blank';
    }
    try {
        new URL(endpoint);
    } catch {
        return 'tokenEndpoint must be a valid URL';
    }
    return null;
}

/**
 * Normalize and check the environment this key manager issues keys for.
 *
 * Returns the canonical value, or an error. Absent means PRODUCTION: that is the
 * column default and the behaviour every existing key manager already has.
 *
 * Accepted case-insensitively and normalized to upper case, the same treatment
 * HTTP methods get elsewhere, so a caller sending "sandbox" is not told their
 * perfectly clear request is invalid.
 */
function _resolveKeyType(raw) {
    if (raw === undefined || raw === null || raw === '') {
        return { keyType: constants.KEY_TYPE.PRODUCTION };
    }
    if (typeof raw !== 'string') {
        return { error: `keyType must be one of: ${Object.values(constants.KEY_TYPE).join(', ')}.` };
    }
    const keyType = raw.trim().toUpperCase();
    if (!Object.values(constants.KEY_TYPE).includes(keyType)) {
        return { error: `keyType must be one of: ${Object.values(constants.KEY_TYPE).join(', ')}.` };
    }
    return { keyType };
}

/*
 * A key manager's environment is fixed when it is created.
 *
 * The keys it has already issued were created as one kind and recorded as such;
 * relabelling the key manager cannot change what they are, and would leave its
 * list showing a sandbox key manager full of production keys. Same reasoning,
 * and the same 409, as the driver type above.
 */
const KEY_TYPE_IMMUTABLE_MESSAGE =
    'A key manager\'s key type is fixed when it is created. The keys it has already '
    + 'issued were created as that kind and cannot be reclassified — add a new key '
    + 'manager for the other environment instead.';

/*
 * A key manager declared in `[[api_portal.key_manager]]` is readable through
 * this API but not writable through it: its definition lives in the deployed
 * configuration, and the only way to change or remove it is to change that file.
 *
 * The refusal is 409 rather than 404 or 403. 404 would contradict the entry the
 * caller can see in GET /key-managers and read at GET /key-managers/{kmId}, and
 * would read as a bug. 403 would suggest a different caller could do it, which
 * no caller can. 409 says what is true: the resource exists, and its current
 * state is incompatible with the request.
 */
const CONFIG_DECLARED_MESSAGE =
    'This key manager is declared in the portal configuration and cannot be modified through the API. '
    + 'Change the deployed configuration instead.';

/*
 * Provisioning: the configuration that lets the portal register OAuth
 * applications on a key manager itself, rather than only proxying token requests
 * for one created elsewhere.
 *
 * Validated here, before anything is written, so a rejected payload leaves no
 * half-made key manager behind. Everything checkable without I/O is checked:
 * the driver type against what this build actually ships, and every endpoint
 * against the same address guard the outbound client will apply at dial time —
 * catching a private or plaintext endpoint at the point someone types it,
 * instead of on the first failed key generation.
 */
const PROVISIONING_AUTH_METHODS = ['client_credentials', 'basic', 'api_key'];

const TYPE_IMMUTABLE_ADD_MESSAGE =
    'This key manager was created without key generation, so its applications are created in the key '
    + 'manager and imported here. That cannot be changed after creation, because keys already imported '
    + 'against it are not the portal\'s to manage. Add a new key manager instead.';

const AGENT_SUPPORT_IN_USE_MESSAGE =
    'Developers hold AI agent keys on this key manager, so it must keep supporting AI agents. '
    + 'Delete those agent keys first.';

const AGENT_FIELD_NAME = (key) => (key === 'supportsAgents' ? 'supportsAgents' : `provisioning.${key}`);

// No provisioning config means an import key manager: the switch alone lets it link agents.
function _agentSupportProblem(supportsAgents, cfg) {
    if (!cfg) return null;
    return checkAgentSupport(cfg.type, supportsAgents, cfg.agentRegistrationEndpoint || '', AGENT_FIELD_NAME);
}

function _supportsAgentsTypeError(payload) {
    if (payload.supportsAgents !== undefined && typeof payload.supportsAgents !== 'boolean') {
        return 'supportsAgents must be true or false.';
    }
    // With agent keys off, agent settings are refused; supportsAgents: false asks for nothing and is accepted.
    if (!agentKeysEnabled() && (payload.supportsAgents === true
        || (payload.provisioning && payload.provisioning.agentRegistrationEndpoint))) {
        return AGENT_KEYS_OFF_MESSAGE;
    }
    return null;
}

// The stored configuration once agents are turned off: no agent endpoint, no agent-only grants.
function _withoutAgentSettings(cfg) {
    const agentOnly = agentOnlyGrantTypes(cfg.type);
    return {
        ...cfg,
        agentRegistrationEndpoint: '',
        supportedGrantTypes: (cfg.supportedGrantTypes || []).filter((g) => !agentOnly.includes(g)),
    };
}

const TYPE_IMMUTABLE_CHANGE_MESSAGE =
    'A key manager\'s type cannot be changed after it is created: clients already registered through it '
    + 'exist at the original key manager and a different driver cannot manage them. Add a new key manager instead.';


// Exported for tests.
const _declaredGrantTypes = declaredGrantTypes;

function _validateProvisioning(provisioning, { isUpdate = false, existing = null } = {}) {
    const type = typeof provisioning.type === 'string' ? provisioning.type.trim() : '';
    const types = registeredTypes();
    if (!types.includes(type)) {
        return { error: `Unknown key manager type "${type}". This build provides: ${types.join(', ')}.` };
    }

    const auth = provisioning.auth || {};
    if (!PROVISIONING_AUTH_METHODS.includes(auth.method)) {
        return { error: `auth.method must be one of: ${PROVISIONING_AUTH_METHODS.join(', ')}.` };
    }

    if (!provisioning.registrationEndpoint) {
        return { error: 'provisioning.registrationEndpoint is required.' };
    }
    try {
        // The driver dials the registration endpoint, so it is held to the same policy
        // the driver will be built with (address ranges and network access control):
        // what passes here is exactly what will be dialable later.
        assertDialable(provisioning.registrationEndpoint, 'provisioning.registrationEndpoint', DB_CLIENT_POLICY);
    } catch (err) {
        return { error: err.message };
    }
    if (provisioning.authorizeEndpoint) {
        // The portal never dials the authorize endpoint: it is published in the key
        // manager's metadata as where a user's browser is sent to log in. So it is not
        // subject to the address ranges or network access control, only to being a URL
        // with a permitted scheme.
        try {
            assertAllowedScheme(provisioning.authorizeEndpoint, { allowHttp: DB_CLIENT_POLICY.allowHttpEndpoints === true });
        } catch (err) {
            return { error: `provisioning.authorizeEndpoint: ${err.message}` };
        }
    }
    if (provisioning.agentRegistrationEndpoint) {
        try {
            assertDialable(provisioning.agentRegistrationEndpoint, 'provisioning.agentRegistrationEndpoint', DB_CLIENT_POLICY);
        } catch (err) {
            return { error: err.message };
        }
    }

    // A credential is required on create and optional on update, where omitting
    // it means "keep the stored one". Enforced against what is actually held, so
    // an update that switches method has to supply the new method's credential.
    const held = existing || {};
    const missing = [];
    if (auth.method === 'client_credentials') {
        if (!auth.clientId) missing.push('auth.clientId');
        const haveSecret = auth.clientSecret
            || (isUpdate && held.authMethod === 'client_credentials' && held.hasClientSecret);
        if (!haveSecret) missing.push('auth.clientSecret');
    } else if (auth.method === 'api_key') {
        const haveKey = auth.apiKey
            || (isUpdate && held.authMethod === 'api_key' && held.hasApiKey);
        if (!haveKey) missing.push('auth.apiKey');
        // Checked here for a message that names the field, and again in the
        // ApiKey constructor, which is what the config path goes through too.
        const headerError = _validateApiKeyHeader(auth.headerName);
        if (headerError) return { error: headerError };
    } else {
        if (!auth.username) missing.push('auth.username');
        const havePassword = auth.password
            || (isUpdate && held.authMethod === 'basic' && held.hasPassword);
        if (!havePassword) missing.push('auth.password');
    }
    if (missing.length) {
        return { error: `Missing required field(s) for auth.method "${auth.method}": ${missing.join(', ')}.` };
    }

    if (!kmConfigDao.encryptionAvailable()) {
        return {
            error: 'This portal cannot store key manager credentials: its encryption key is not configured. '
                + 'Set security.encryption_key and restart.',
        };
    }

    const checkedSettings = validateSettings(type, provisioning, { name: (key) => `provisioning.${key}` });
    if (checkedSettings.error) return { error: checkedSettings.error };
    const { supportedGrantTypes, agentRegistrationEndpoint } = checkedSettings.settings;

    return {
        cfg: {
            type,
            supportedGrantTypes,
            agentRegistrationEndpoint,
            registrationEndpoint: provisioning.registrationEndpoint,
            authorizeEndpoint: provisioning.authorizeEndpoint || '',
            authMethod: auth.method,
            authClientId: auth.clientId || '',
            authClientSecret: auth.clientSecret || '',
            authUsername: auth.username || '',
            authPassword: auth.password || '',
            authScopes: Array.isArray(auth.scopes) ? auth.scopes.filter(Boolean) : [],
            authResource: auth.resource || '',
            authHeaderName: auth.headerName || '',
            authScheme: auth.scheme || '',
            authApiKey: auth.apiKey || '',
        },
    };
}

/*
 * The header the API key travels in. Left blank it defaults to Authorization,
 * which is where most key managers want it.
 *
 * Rejected here rather than allowed through to a failed request: a header name
 * with a space or a colon in it produces an outbound request that is malformed
 * rather than unauthorised, and the resulting error would point at the key
 * manager instead of at the typo.
 */
const HEADER_NAME_TOKEN = /^[A-Za-z0-9!#$%&'*+.^_`|~-]+$/;
const RESERVED_HEADERS = new Set(['host', 'content-length', 'transfer-encoding', 'connection']);

function _validateApiKeyHeader(headerName) {
    if (!headerName) return null;
    if (typeof headerName !== 'string' || !HEADER_NAME_TOKEN.test(headerName)) {
        return 'auth.headerName must be a single HTTP header name, such as "Authorization" or "X-API-Key".';
    }
    if (RESERVED_HEADERS.has(headerName.toLowerCase())) {
        return `auth.headerName cannot be "${headerName}" — that header controls how the request is routed, not who is making it.`;
    }
    return null;
}

/**
 * The token endpoint is held to the same guard as the endpoints inside
 * `provisioning`, on every key manager rather than only the provisioning ones.
 *
 * It was previously checked only alongside a provisioning block, on the reading
 * that a key manager which merely proxies token requests is never dialled by the
 * portal. That is not so: `KeyManager.requestToken` POSTs to this endpoint from
 * the portal for every key manager type — it is how the "generate access token"
 * action works — and a provision-type key manager, which has no registration
 * endpoint at all, reaches it by exactly that path.
 *
 * The runtime is not the exposure here: every driver call goes through
 * `buildClient`, whose request interceptor runs `assertDialable` against the
 * resolved address at dial time, so an endpoint pointing somewhere it shouldn't
 * is refused on the wire regardless of what was saved. What the check buys is
 * telling the admin at save time, instead of leaving a key manager that looks
 * configured and fails as "unreachable" the first time a developer asks it for
 * a token.
 */
function _validateTokenEndpoint(tokenEndpoint) {
    try {
        assertDialable(tokenEndpoint, 'tokenEndpoint', DB_CLIENT_POLICY);
        return null;
    } catch (err) {
        return err.message;
    }
}

/**
 * Tag one registry entry with its provisioning state for the DTO.
 *
 * A config-declared key manager always can generate keys — its driver config is
 * in the deployed TOML — and has no row in `key_manager_configurations` to show.
 */
function _withProvisioning(entry, configs) {
    if (entry.source === kmRegistry.SOURCE_CONFIG) {
        return { ...entry, canGenerateKeys: true };
    }
    const cfg = configs.get(entry.uuid);
    return { ...entry, canGenerateKeys: Boolean(cfg), provisioning: cfg || undefined };
}

// ---------------------------------------------------------------------------
// CRUD service methods
// ---------------------------------------------------------------------------

const createKeyManager = async (req, res) => {
    try {
        const orgId = req.orgId;
        const payload = _resolvePayload(req);

        const validationError = _validateRequiredFields(payload);
        if (validationError) {
            return util.sendError(res, 400, validationError);
        }

        // Handle rule: use the caller-supplied handle (a body `id` or YAML metadata.name)
        // when present; otherwise generate a UUID. The settings UI sends none, so those
        // get a UUID. A handle collision is always a 409 — we never rewrite the caller's
        // id or invent a variant.
        // An explicit handle (body `id` or YAML metadata.name) must be a string; reject
        // other types with a 400 rather than crashing on .trim() — the YAML-upload path
        // isn't schema-validated, so a numeric metadata.name can reach here.
        if (payload.handle != null && typeof payload.handle !== 'string') {
            return util.sendError(res, 400, "Invalid 'id'. Must contain only letters, numbers, underscores, and hyphens.");
        }
        const hadExplicitHandle = typeof payload.handle === 'string' && !!payload.handle.trim();
        if (hadExplicitHandle && !HANDLE_PATTERN.test(payload.handle.trim())) {
            return util.sendError(res, 400, "Invalid 'id'. Must contain only letters, numbers, underscores, and hyphens.");
        }
        const handle = hadExplicitHandle ? payload.handle.trim() : crypto.randomUUID();

        // Handles from both sources share one namespace, and configuration wins the
        // tie-break, so a row created under a config-declared handle would be
        // permanently invisible — written, but shadowed on every read. Refuse it
        // here instead. A generated handle is a fresh UUID and cannot collide.
        if (hadExplicitHandle && await kmRegistry.isConfigDeclared(handle)) {
            return util.sendError(res, 409, `A key manager with that id already exists in this organization.`);
        }

        const keyTypeCheck = _resolveKeyType(payload.keyType);
        if (keyTypeCheck.error) return util.sendError(res, 400, keyTypeCheck.error);

        // Validated before any write: a rejected provisioning payload must not leave
        // a key manager behind that the caller then has to clean up by hand.
        // tokenEndpoint is checked for every type, not just the provisioning ones
        // — `requestToken` dials it from here whatever the driver is.
        const endpointError = _validateTokenEndpoint(payload.tokenEndpoint.trim());
        if (endpointError) return util.sendError(res, 400, endpointError);

        let provisioningCfg = null;
        if (payload.provisioning) {
            const checked = _validateProvisioning(payload.provisioning);
            if (checked.error) return util.sendError(res, 400, checked.error);
            provisioningCfg = checked.cfg;
        }
        const supportsTypeError = _supportsAgentsTypeError(payload);
        if (supportsTypeError) return util.sendError(res, 400, supportsTypeError);
        const supportsAgents = payload.supportsAgents === true;
        const agentProblem = _agentSupportProblem(supportsAgents, provisioningCfg);
        if (agentProblem) return util.sendError(res, 400, agentProblem);

        const userId = util.resolveActor(req);
        try {
            const record = await kmDao.create(
                orgId, { ...payload, handle, keyType: keyTypeCheck.keyType, supportsAgents }, userId
            );
            if (provisioningCfg) {
                try {
                    await kmConfigDao.create({
                        orgId, keyManagerUuid: record.uuid, cfg: provisioningCfg, createdBy: userId,
                    });
                } catch (cfgError) {
                    // Two writes, no transaction spanning them. Rather than leave a key
                    // manager that silently cannot do what the caller asked for, undo
                    // the first one and report the failure.
                    logger.error('Failed to store key manager provisioning; rolling back the key manager', {
                        error: cfgError.message, kmId: record.uuid,
                    });
                    try {
                        await kmDao.delete(orgId, record.uuid);
                    } catch (rollbackError) {
                        logger.error('Rollback of the key manager also failed; it exists without provisioning', {
                            error: rollbackError.message, kmId: record.uuid,
                        });
                    }
                    throw cfgError;
                }
            }
            logUserAction('KEY_MANAGER_CREATED', req, { orgId, kmId: record.uuid, resourceUuid: record.uuid, resourceType: 'key_manager' });
            let audit;
            try {
                audit = await userIdpReferenceDao.buildSingleAuditFields(record);
            } catch (auditError) {
                logger.error('Audit field resolution failed after key manager creation', {
                    error: auditError.message,
                    kmId: record.uuid
                });
                audit = { createdAt: record.created_at, updatedAt: record.updated_at };
            }
            const dto = new KeyManagerDTO({
                ...record,
                source: kmRegistry.SOURCE_API,
                canGenerateKeys: Boolean(provisioningCfg),
                provisioning: provisioningCfg ? await kmConfigDao.get(orgId, record.uuid) : undefined,
            }, audit);
            return res.status(201).json(dto);
        } catch (error) {
            if (db.isDuplicateKeyError(error)) {
                return util.sendError(res, 409, `A key manager with that id already exists in this organization.`);
            }
            throw error;
        }
    } catch (error) {
        if (db.isDuplicateKeyError(error)) {
            return util.sendError(res, 409, `A key manager with that id already exists in this organization.`);
        }
        if (error.name === 'YAMLException' || error.name === 'ValidationError') {
            return util.sendError(res, 400, 'Invalid payload format or validation failed.');
        }
        logger.error(constants.ERROR_MESSAGE.KEY_MANAGER_CREATE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.KEY_MANAGER_CREATE_ERROR);
    }
};

const updateKeyManager = async (req, res) => {
    try {
        const orgId = req.orgId;
        const { kmId: kmHandle } = req.params;
        const payload = _resolvePayload(req);

        if (await kmRegistry.isConfigDeclared(kmHandle)) {
            return util.sendError(res, 409, CONFIG_DECLARED_MESSAGE);
        }
        // The same shadowing problem as on create, reached by renaming instead:
        // a stored row moved onto a config-declared handle disappears behind the
        // config entry on every subsequent read.
        if (typeof payload?.handle === 'string' && await kmRegistry.isConfigDeclared(payload.handle.trim())) {
            return util.sendError(res, 409, `A key manager with that id already exists in this organization.`);
        }

        const kmId = await kmDao.getIdByHandle(orgId, kmHandle);
        if (!kmId) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.KEY_MANAGER_NOT_FOUND);
        }

        /*
         * Renaming is refused while keys still reference the old handle — the same
         * guard, and the same reason, as the delete path below.
         *
         * `oauth2_consumer_keys.key_manager_id` stores the handle as a plain string
         * with no foreign key, so a rename does not cascade: every existing key is
         * left pointing at an id that resolves to nothing, and its read, delete and
         * token operations all fail.
         *
         * It also reopens the bypass the delete guard exists to close. Rename a key
         * manager, then create a new one under the old handle with a provisioning
         * block, and the orphaned keys silently attach to a DCR driver — whose
         * delete would issue a real DCR delete for a client this portal never
         * created.
         */
        const newHandle = typeof payload?.handle === 'string' ? payload.handle.trim() : '';
        if (newHandle && newHandle !== kmHandle) {
            const referencing = await oauth2KeyDao.countByKeyManager(orgId, kmHandle);
            if (referencing > 0) {
                return util.sendError(res, 409,
                    `This key manager still has ${referencing} key${referencing === 1 ? '' : 's'} `
                    + 'recorded against its current id. Delete them before changing it — a rename '
                    + 'would leave them pointing at a key manager that no longer exists.');
            }
        }

        /*
         * A key manager's type is fixed when it is created, and this is where
         * that is enforced.
         *
         * Two moves are refused. Giving a provision-type key manager a
         * provisioning block would turn it into one that registers clients — and
         * every key already recorded against it was created by hand at the
         * identity server, so the next delete would destroy a client the portal
         * never owned. Changing one driver type for another is the same fault
         * with a different shape: the new driver would address existing clients
         * at a server that never issued them.
         *
         * Neither is a malformed request, so neither is a 400. The resource
         * exists and its current state is incompatible with what was asked.
         */
        /*
         * The environment is fixed at creation. Accepted in the payload rather than
         * rejected outright so an unchanged round-trip — read the key manager, edit
         * the name, send it all back — still works; only an actual change is refused.
         */
        if (payload.keyType !== undefined) {
            const requested = _resolveKeyType(payload.keyType);
            if (requested.error) return util.sendError(res, 400, requested.error);
            const current = await kmDao.get(orgId, kmId);
            const held = (current && current.key_type) || constants.KEY_TYPE.PRODUCTION;
            if (requested.keyType !== held) {
                return util.sendError(res, 409, KEY_TYPE_IMMUTABLE_MESSAGE);
            }
        }

        /*
         * Only an actual change is checked. A round-trip that sends the stored
         * value back unaltered has to keep working, or a key manager saved before
         * this guard existed could never be edited again — not even to correct the
         * endpoint that is the reason it fails.
         */
        const submittedEndpoint = typeof payload.tokenEndpoint === 'string'
            ? payload.tokenEndpoint.trim()
            : '';
        if (submittedEndpoint) {
            const stored = await kmDao.get(orgId, kmId);
            if (submittedEndpoint !== ((stored && stored.token_endpoint) || '')) {
                const changedEndpointError = _validateTokenEndpoint(submittedEndpoint);
                if (changedEndpointError) return util.sendError(res, 400, changedEndpointError);
            }
        }

        let provisioningCfg = null;
        const existingCfg = await kmConfigDao.get(orgId, kmId);
        if (payload.provisioning && !existingCfg) {
            return util.sendError(res, 409, TYPE_IMMUTABLE_ADD_MESSAGE);
        }
        if (payload.provisioning && existingCfg
            && typeof payload.provisioning.type === 'string'
            && payload.provisioning.type.trim() !== existingCfg.type) {
            return util.sendError(res, 409, TYPE_IMMUTABLE_CHANGE_MESSAGE);
        }
        const supportsTypeError = _supportsAgentsTypeError(payload);
        if (supportsTypeError) return util.sendError(res, 400, supportsTypeError);
        const current = await kmDao.get(orgId, kmId);
        const storedSupports = agentKeysEnabled() && Number(current.supports_agents) === 1;
        const supportsAgents = payload.supportsAgents !== undefined ? payload.supportsAgents : storedSupports;
        if (payload.provisioning) {
            // Omitted while agents stay on: the stored endpoint is kept, so a caller that doesn't
            // know the field can still edit the key manager.
            const provisioning = payload.provisioning.agentRegistrationEndpoint === undefined && supportsAgents
                ? { ...payload.provisioning, agentRegistrationEndpoint: existingCfg.agentRegistrationEndpoint || undefined }
                : payload.provisioning;
            const checked = _validateProvisioning(provisioning, {
                isUpdate: true, existing: existingCfg,
            });
            if (checked.error) return util.sendError(res, 400, checked.error);
            provisioningCfg = checked.cfg;
        } else if (storedSupports && !supportsAgents && existingCfg) {
            provisioningCfg = _withoutAgentSettings(existingCfg);
        }

        // Off would strand existing agent keys: created ones could no longer be rotated or deleted upstream.
        if (storedSupports && !supportsAgents) {
            const agentKeyCount = await agentMappingDao.countByKeyManager(orgId, current.handle);
            if (agentKeyCount > 0) {
                return util.sendError(res, 409, AGENT_SUPPORT_IN_USE_MESSAGE);
            }
        }
        if (payload.supportsAgents !== undefined || provisioningCfg) {
            const agentProblem = _agentSupportProblem(supportsAgents, provisioningCfg || existingCfg);
            if (agentProblem) return util.sendError(res, 400, agentProblem);
        }

        const userId = util.resolveActor(req);
        // Together: agent support is on the one row and its endpoint on the other.
        const [, updatedRows] = await db.withTransaction(async () => {
            const result = await kmDao.update(orgId, kmId, payload, userId);
            if (provisioningCfg) {
                if (existingCfg) {
                    await kmConfigDao.update({ orgId, keyManagerUuid: kmId, cfg: provisioningCfg, updatedBy: userId });
                } else {
                    await kmConfigDao.create({
                        orgId, keyManagerUuid: kmId, cfg: provisioningCfg, createdBy: userId,
                    });
                }
            }
            return result;
        });
        logUserAction('KEY_MANAGER_UPDATED', req, { orgId, kmId, resourceUuid: kmId, resourceType: 'key_manager' });
        let audit;
        try {
            audit = await userIdpReferenceDao.buildSingleAuditFields(updatedRows[0]);
        } catch (auditError) {
            logger.error('Audit field resolution failed after key manager update', {
                error: auditError.message,
                kmId
            });
            audit = { createdAt: updatedRows[0].created_at, updatedAt: updatedRows[0].updated_at };
        }
        const storedCfg = provisioningCfg || existingCfg
            ? await kmConfigDao.get(orgId, kmId)
            : null;
        const dto = new KeyManagerDTO({
            ...updatedRows[0],
            source: kmRegistry.SOURCE_API,
            canGenerateKeys: Boolean(storedCfg),
            provisioning: storedCfg || undefined,
        }, audit);
        return res.status(200).json(dto);
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.KEY_MANAGER_NOT_FOUND);
        }
        if (db.isDuplicateKeyError(error)) {
            return util.sendError(res, 409, `A key manager with that id already exists in this organization.`);
        }
        if (error.name === 'YAMLException' || error.name === 'ValidationError') {
            return util.sendError(res, 400, 'Invalid payload format or validation failed.');
        }
        logger.error(constants.ERROR_MESSAGE.KEY_MANAGER_UPDATE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.KEY_MANAGER_UPDATE_ERROR);
    }
};

/**
 * Admins get the full configuration for every key manager; other callers get the
 * minimal, developer-facing view of enabled key managers only (no admin creds).
 */
const getKeyManagers = async (req, res) => {
    try {
        const orgId = req.orgId;
        const isAdmin = req.user?.isAdmin;
        // Config-declared entries appear alongside the stored ones. Without this a
        // developer choosing where to generate a key would be shown only the rows
        // in `key_managers` — never the config entries, which are precisely the
        // ones POST /oauth2-keys can actually register a client on.
        const records = await kmRegistry.list(orgId, { includeDisabled: isAdmin });

        // Audit fields are resolved only for stored rows. A config entry has no
        // created_by, and passing it to the audit builder would report its author
        // as `deleted_user` — a fabricated answer to a question that has none.
        const stored = records.filter((r) => r.source !== kmRegistry.SOURCE_CONFIG);
        const auditByHandle = new Map();
        if (isAdmin && stored.length) {
            const auditList = await userIdpReferenceDao.buildListAuditFields(stored);
            stored.forEach((r, i) => auditByHandle.set(r.handle, auditList[i]));
        }

        // One query for the whole page rather than a lookup per row. Admin-only:
        // the public view carries no provisioning detail, so fetching it for a
        // developer would be work whose result is thrown away.
        let configs = new Map();
        if (isAdmin && stored.length) {
            try {
                configs = await kmConfigDao.listByOrg(orgId);
            } catch (cfgError) {
                logger.warn('Could not load key manager provisioning for the listing', {
                    error: cfgError.message, orgId,
                });
            }
        }

        const dtos = records.map((r) => (isAdmin
            ? new KeyManagerDTO(_withProvisioning(r, configs), auditByHandle.get(r.handle))
            : new KeyManagerPublicDTO(r)));
        return res.status(200).json(util.toPaginatedList(dtos, req));
    } catch (error) {
        logger.error(constants.ERROR_MESSAGE.KEY_MANAGER_RETRIEVE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.KEY_MANAGER_RETRIEVE_ERROR);
    }
};

const getKeyManager = async (req, res) => {
    try {
        const orgId = req.orgId;
        const { kmId: kmHandle } = req.params;
        const record = await kmRegistry.findByHandle(orgId, kmHandle);
        if (!record) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.KEY_MANAGER_NOT_FOUND);
        }
        // As in the list: no audit fields for a config entry, rather than
        // attributing it to a user who never created it.
        const audit = record.source === kmRegistry.SOURCE_CONFIG
            ? undefined
            : await userIdpReferenceDao.buildSingleAuditFields(record);
        let provisioning;
        if (record.source === kmRegistry.SOURCE_API) {
            try {
                provisioning = await kmConfigDao.get(orgId, record.uuid);
            } catch (cfgError) {
                logger.warn('Could not load key manager provisioning', {
                    error: cfgError.message, kmId: record.uuid,
                });
            }
        }
        const dto = new KeyManagerDTO({
            ...record,
            canGenerateKeys: record.source === kmRegistry.SOURCE_CONFIG || Boolean(provisioning),
            provisioning: provisioning || undefined,
        }, audit);
        return res.status(200).json(dto);
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.KEY_MANAGER_NOT_FOUND);
        }
        logger.error(constants.ERROR_MESSAGE.KEY_MANAGER_RETRIEVE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.KEY_MANAGER_RETRIEVE_ERROR);
    }
};

const deleteKeyManager = async (req, res) => {
    try {
        const orgId = req.orgId;
        const { kmId: kmHandle } = req.params;
        if (await kmRegistry.isConfigDeclared(kmHandle)) {
            return util.sendError(res, 409, CONFIG_DECLARED_MESSAGE);
        }
        const kmId = await kmDao.getIdByHandle(orgId, kmHandle);
        if (!kmId) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.KEY_MANAGER_NOT_FOUND);
        }

        /*
         * Refuse while keys still reference this key manager.
         *
         * `oauth2_consumer_keys.key_manager_id` holds the handle and carries no
         * foreign key, so deleting the row here would not cascade — it would
         * leave keys pointing at a handle that resolves to nothing, failing every
         * later operation with no hint as to why.
         *
         * It also closes the way around type immutability: delete a
         * provision-type key manager, recreate it with the same `id` and a
         * provisioning block, and its orphaned keys would silently acquire a
         * driver that issues real deletes against clients the portal never made.
         * Requiring the keys to go first makes that sequence deliberate.
         */
        const keyCount = await oauth2KeyDao.countByKeyManager(orgId, kmHandle);
        if (keyCount > 0) {
            return util.sendError(res, 409,
                `This key manager still has ${keyCount} key${keyCount === 1 ? '' : 's'}. `
                + 'Delete them first — removing the key manager would leave them unusable.');
        }

        await kmDao.delete(orgId, kmId);
        logUserAction('KEY_MANAGER_DELETED', req, { orgId, kmId, resourceUuid: kmId, resourceType: 'key_manager' });
        return res.status(204).send();
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.KEY_MANAGER_NOT_FOUND);
        }
        logger.error(constants.ERROR_MESSAGE.KEY_MANAGER_DELETE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.KEY_MANAGER_DELETE_ERROR);
    }
};

// ---------------------------------------------------------------------------
// Discovery
// ---------------------------------------------------------------------------

/*
 * The members of a discovery document this reads, mapped to the names the key
 * manager payload uses. Everything else in the document is ignored: the portal
 * configures three endpoints, and returning more would only invite a caller to
 * expect the portal to do something with them.
 */
const DISCOVERY_FIELDS = Object.freeze({
    token_endpoint: 'tokenEndpoint',
    authorization_endpoint: 'authorizeEndpoint',
    registration_endpoint: 'registrationEndpoint',
});

const DISCOVERY_FAILED_MESSAGE =
    'The discovery document could not be read from that URL. Check the address, '
    + 'or enter the endpoints by hand.';

/**
 * Keep a discovered value only if it is an absolute http(s) URL.
 *
 * The document comes from a host the operator named but the portal does not
 * control, and these values land in form fields the admin then submits. A
 * relative path, a `javascript:` URI or a non-string would be meaningless here
 * and is dropped rather than echoed back — the field is simply left for the
 * operator to fill in. Whether the URL may actually be dialled is not decided
 * here: `POST /key-managers` validates that when it is asked to save it.
 */
function _usableDiscoveredUrl(value) {
    if (typeof value !== 'string' || !value.trim()) return null;
    let parsed;
    try {
        parsed = new URL(value.trim());
    } catch {
        return null;
    }
    if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') return null;
    return parsed.toString();
}

/**
 * Read an identity server's endpoints out of its discovery document.
 *
 * Stores nothing. This exists so an admin can paste one well-known URL instead
 * of transcribing three endpoints, and the result is handed straight back to the
 * form they are filling in.
 *
 * The fetch runs through the same guarded client and the same address policy as
 * the key manager that is about to be created, for two reasons. It keeps this
 * from being a softer way to make the portal dial an arbitrary host than the
 * create path already allows (js-ssrf-prevention.md, directive 1 — the URL is
 * admin-supplied, which is exactly the case that rule covers). And it means a
 * document this reads is one the resulting key manager could reach too, so the
 * form never fills itself in with endpoints that the save would then refuse.
 */
const discoverKeyManagerEndpoints = async (req, res) => {
    const rawUrl = typeof req.body?.url === 'string' ? req.body.url.trim() : '';
    if (!rawUrl) {
        return util.sendError(res, 400, 'url is required.');
    }

    // Reported with its own message rather than the generic one: this failure is
    // about the address the admin typed and the deployment's configured policy,
    // both of which they can act on, and it names nothing they did not supply.
    try {
        assertDialable(rawUrl, 'url', DB_CLIENT_POLICY);
    } catch (err) {
        return util.sendError(res, 400, err.message);
    }

    let response;
    try {
        const client = buildClient(DB_CLIENT_POLICY);
        response = await client.request({
            url: rawUrl,
            method: 'GET',
            headers: { Accept: 'application/json' },
        });
    } catch (error) {
        // A refused address, a TLS failure and a timeout all land here. The
        // reason describes the deployment's own network, so it is logged and not
        // returned (js-ssrf-prevention.md, directive 6).
        logger.warn('Key manager discovery fetch failed', { error: error.message });
        return util.sendError(res, 400, DISCOVERY_FAILED_MESSAGE);
    }

    // The client is built with maxRedirects: 0 and validateStatus: () => true, so
    // a 3xx arrives here as a response rather than being followed to a host that
    // never passed the check above. Anything but 200 is a document we do not have.
    if (response.status !== 200) {
        logger.warn('Key manager discovery returned a non-200 status', { status: response.status });
        return util.sendError(res, 400, DISCOVERY_FAILED_MESSAGE);
    }

    // axios parses JSON by content type; a server answering HTML or text/plain
    // leaves a string here, which is not a document either.
    const doc = response.data;
    if (!doc || typeof doc !== 'object' || Array.isArray(doc)) {
        logger.warn('Key manager discovery returned a non-JSON document');
        return util.sendError(res, 400, DISCOVERY_FAILED_MESSAGE);
    }

    /*
     * Only the three endpoints, and only after each parses as an absolute
     * http(s) URL. `issuer` is deliberately not returned: nothing on the form
     * uses it, and passing a document-supplied string through unvalidated — this
     * one is neither length-bounded nor shape-checked — leaves an
     * attacker-controlled value in an API response for some later caller to
     * render. A field no one reads is not worth that.
     */
    const result = {};
    for (const [member, field] of Object.entries(DISCOVERY_FIELDS)) {
        const usable = _usableDiscoveredUrl(doc[member]);
        if (usable) result[field] = usable;
    }

    // A JSON object with none of the three endpoints is some other document that
    // happened to parse — reported as a failed discovery rather than as an empty
    // success, which would read on the form as "this server declares nothing".
    if (!result.tokenEndpoint && !result.authorizeEndpoint && !result.registrationEndpoint) {
        logger.warn('Key manager discovery document declared none of the expected endpoints');
        return util.sendError(res, 400, DISCOVERY_FAILED_MESSAGE);
    }

    return res.status(200).json(result);
};

module.exports = {
    /*
     * Exported for tests, on the same reasoning as oauth2KeyService's two: these
     * decide whether a key manager may be stored at all, they are where the
     * environment and the grant-type restriction are settled, and each has more
     * branches than a route test can reach without a live identity server.
     */
    _resolveKeyType,
    _validateProvisioning,
    _validateTokenEndpoint,
    _declaredGrantTypes,
    createKeyManager,
    updateKeyManager,
    getKeyManagers,
    getKeyManager,
    deleteKeyManager,
    discoverKeyManagerEndpoints,
    // Exported for use in org creation YAML ingestion
    mapYamlToKeyManager,
    parseKeyManagerFromYamlFile,
    parseKeyManagersFromYamlFile,
};
