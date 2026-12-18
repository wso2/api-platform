/*
 * Copyright (c) 2024-2026, Choreo Labs LLC. (https://choreolabs.com).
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

/* eslint-disable no-undef */
const crypto = require('crypto');
const db = require('../db/driver');
const apiDao = require("../dao/apiDao");
const subDao = require('../dao/subscriptionDao');
const labelDao = require('../dao/labelDao');
const tagDao = require('../dao/tagDao');
const viewDao = require('../dao/viewDao');
const apiWorkflowDao = require('../dao/apiWorkflowDao');
const subscriptionPlanDao = require('../dao/subscriptionPlanDao');
const { resolveApiSubscriptionPlans } = require('./apiSubscriptionPlans');
const apiFileDao = require('../dao/apiFileDao');
const apiKeyDao = require("../dao/apiKeyDao");
const util = require("../utils/util");
const orgContext = require("../utils/orgContext");
const logger = require("../config/logger");
const path = require("path");
const fs = require("fs").promises;
const yaml = require('../utils/yaml');
const APIDTO = require("../dto/apiDto");
const ViewDTO = require("../dto/viewsDto");
const APIDocDTO = require("../dto/apiDocDto");
const constants = require("../utils/constants");
const subscriptionPlanDTO = require("../dto/subscriptionPlanDto");
const subscriptionPlanEvents = require("./subscriptionPlanEvents");
const planPricingService = require('./billing/planPricingService');
const { PricingValidationError } = require('./billing/planPricingValidation');
const billingCatalogService = require('./billing/billingCatalogService');
const checkoutService = require('./billing/checkoutService');
const sharedKeyAuth = require('../middlewares/sharedKeyAuth');
const { MONETIZATION_DISABLED, monetizationDisabled } = require('../billing/monetization');
const { BillingProviderError } = require('../billing/http');
const billingProvider = require('../billing/billingProvider');
const billingConfigurationDao = require('../dao/billingConfigurationDao');
const billingApiPlanDao = require('../dao/billingApiPlanDao');
const userIdpReferenceDao = require("../dao/userIdpReferenceDao");
const { logUserAction } = require('../middlewares/auditLogger');
const agentIntake = require("./agentIntake");
const { CustomError, ValidationError, NotFoundError, ConflictError } = require("../utils/errors/customErrors");
const apiContentRules = require('../utils/apiContentRules');
const LabelDTO = require("../dto/labelDto");

// The thumbnail slot holds one image keyed 'api-icon'. A replace also frees its target name,
// which an image from a content ZIP may already use.
const applyThumbnailChange = async (change, apiId, orgId, userId, t) => {
    if (change.action === 'none') return;
    await apiFileDao.deleteByKey(constants.API_ICON, apiId, t);
    if (change.action === 'replace') {
        await apiFileDao.delete(change.fileName, constants.DOC_TYPES.IMAGES, orgId, apiId, t);
        await apiFileDao.store(change.content, change.fileName, apiId, constants.DOC_TYPES.IMAGES, userId, t, constants.API_ICON);
    }
};

// A docsToRemove entry: a file name removes it from every category, { fileName, type } from that one.
const removeDoc = async (doc, orgId, apiId, t) => {
    if (typeof doc === 'string') {
        return apiFileDao.deleteByFileName(doc, orgId, apiId, t);
    }
    if (typeof doc?.fileName !== 'string' || typeof doc?.type !== 'string' || !constants.CONTENT_TYPES.DOC_PATTERN.test(doc.type)) {
        throw new ValidationError('docsToRemove entries must be a file name or { fileName, type }');
    }
    return apiFileDao.delete(doc.fileName, doc.type, orgId, apiId, t);
};

// The `metadata` form field sent as text: a JSON object, or a 400 naming the field (never a 500).
const parseMetadataText = (text) => {
    let parsed;
    try {
        parsed = JSON.parse(text);
    } catch {
        throw new ValidationError("Field 'metadata' is not valid JSON");
    }
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
        throw new ValidationError("Field 'metadata' must be a JSON object");
    }
    return parsed;
};

const createAPIMetadata = async (req, res) => {
    const orgId = req.orgId;
    const userId = util.resolveActor(req);
    logger.info('Creating API metadata...', {
        orgId
    });
    let apiMetadata;
    let apiDefinitionFile, apiFileName = "";
    let fullApiBundle;
    const apiArtifactFile = req.files?.artifact?.[0];
    // Single multipart field carrying the contract on a non-artifact upload; interpreted by type below.
    const definitionUpload = req.files?.definition?.[0] || null;

    try {
        let artifactApiContent = [];
        if (apiArtifactFile?.buffer) {
            fullApiBundle = await extractFullApiBundleFromUploadedZip(apiArtifactFile, orgId, 'new-api');
            apiMetadata = fullApiBundle.apiMetadata;
            // MCP bundles carry a schemaDefinition (handled by the MCP branch) and no apiDefinition.
            if (fullApiBundle.apiDefinitionFile) {
                const preparedDefinition = prepareApiDefinitionForStorage(
                    fullApiBundle.apiDefinitionFileName,
                    fullApiBundle.apiDefinitionFile
                );
                apiDefinitionFile = preparedDefinition.apiDefinitionFile;
                apiFileName = preparedDefinition.apiDefinitionFileName;
            }
            artifactApiContent = fullApiBundle.content;
            assignSlotsAndRejectDuplicates(artifactApiContent, {});
        } else if (req.files?.metadata?.[0]) {
            // `metadata` supplied as an uploaded YAML/JSON file (k8s-style artifact document).
            apiMetadata = parseApiMetadataFromYamlRequest(req);
        } else {
            if (!req.body.metadata) {
                throw new ValidationError("Missing or invalid fields in the request payload");
            }
            apiMetadata = parseMetadataText(req.body.metadata);
            if (req.__forceApiType === constants.API_TYPE.AGENT) {
                apiMetadata = agentIntake.mapAgentJsonMetadata(apiMetadata, mapArtifactYamlToApiMetadata);
            }
            // Type is resolved centrally below, using this raw (possibly omitted) value —
            // don't resolve here, or an omitted type on a /mcp-servers request can no
            // longer be told apart from an explicit REST.
            if (apiMetadata.id) {
                apiMetadata.handle = apiMetadata.id;
            }
        }

        apiMetadata.type = resolveTypeOrReject(apiMetadata.type, req.__forceApiType);

        // Validate input. A single `definition` multipart field carries the contract for a
        // non-artifact upload. Its meaning depends on the resolved type: for REST/SOAP/etc. it
        // is the OpenAPI/WSDL definition (prepared and stored as an apiDefinition here); for
        // GraphQL it is the SDL and for MCP it is the tools schema — both stored by their
        // type-specific branches below. An MCP server's contract IS its tools schema; it has no
        // OpenAPI-style apiDefinition (mirrors how sampleSeeder creates MCP servers from api.yaml
        // plus a definition file).
        const isMcp = apiMetadata.type === constants.API_TYPE.MCP;
        const isGraphQL = apiMetadata.type === constants.API_TYPE.GRAPHQL;
        const isAgent = apiMetadata.type === constants.API_TYPE.AGENT;
        if (definitionUpload && !fullApiBundle && !isMcp && !isGraphQL && !isAgent) {
            const preparedDefinition = prepareApiDefinitionForStorage(definitionUpload.originalname, definitionUpload.buffer);
            apiDefinitionFile = preparedDefinition.apiDefinitionFile;
            apiFileName = preparedDefinition.apiDefinitionFileName;
        }
        let agentPrepared = null;
        if (isAgent) {
            agentPrepared = agentIntake.prepareAgentArtifact(
                apiMetadata, agentIntake.collectAgentUploads(req.files, fullApiBundle), null);
            agentIntake.assertAgentMarkdownSize([...artifactApiContent, ...(req.files?.docs || [])]);
        } else {
            const hasGraphQLSchema = isGraphQL && (definitionUpload || fullApiBundle?.apiDefinitionFile);
            const hasMcpSchema = isMcp &&
                (definitionUpload || fullApiBundle?.schemaDefinitionFile);
            const hasContract = isMcp ? hasMcpSchema : (apiDefinitionFile || hasGraphQLSchema);
            if (!apiMetadata.name || !hasContract || !apiMetadata.endPoints) {
                throw new ValidationError(
                    "Missing or Invalid fields in the request payload"
                );
            }
        }
        const thumbnailChange = apiContentRules.readThumbnailChange(req.files, apiMetadata, true);
        apiContentRules.assertMarkdownDocParts(req.files);
        delete apiMetadata.removeThumbnail;
        const { status: apiStatus, agentVisibility } = apiMetadata;
        if (apiStatus && !Object.values(constants.API_STATUS).includes(apiStatus)) {
            throw new ValidationError(`Invalid status '${apiStatus}'. Must be one of: ${Object.values(constants.API_STATUS).join(', ')}.`);
        }
        // An API created without a status is published.
        if (!apiStatus) {
            apiMetadata.status = constants.API_STATUS.PUBLISHED;
        }
        if (agentVisibility) {
            const normalizedAgentVisibility = agentVisibility.toUpperCase();
            if (!Object.values(constants.AGENT_VISIBILITY).includes(normalizedAgentVisibility)) {
                throw new ValidationError(`Invalid agentVisibility '${agentVisibility}'. Must be one of: ${Object.values(constants.AGENT_VISIBILITY).join(', ')}.`);
            }
            apiMetadata.agentVisibility = normalizedAgentVisibility;
        }
        apiMetadata.endPoints.productionURL = changeEndpoint(apiMetadata.endPoints.productionURL);
        apiMetadata.endPoints.sandboxURL = changeEndpoint(apiMetadata.endPoints.sandboxURL);
        normalizeGraphQLEndpoints(apiMetadata);
        // The plans the request lists must exist. Checked before any billing work, so a request that
        // names an unknown plan never reaches the billing provider.
        if (apiMetadata.subscriptionPlans) {
            await resolveApiSubscriptionPlans(orgId, null, apiMetadata.subscriptionPlans);
        }
        await refuseDeprecatedPlansAdded(orgId, apiMetadata.subscriptionPlans, new Set());
        // Paid plans are created with the billing provider before anything is saved: when any part
        // fails, what was created is removed and the request fails, and the API is not created.
        const billing = await buildPaidPlans(orgId, billingApi(null, apiMetadata), apiMetadata.subscriptionPlans);
        let createdAPIRecord;
        await db.withTransaction(async (t) => {
            // Create apimetadata record
            const createdAPI = await apiDao.create(orgId, apiMetadata, userId, t);
            createdAPIRecord = createdAPI;
            const apiId = createdAPI.uuid;
            apiMetadata.handle = createdAPI.handle;
            if (apiMetadata.subscriptionPlans) {
                const subscriptionPlans = await resolveApiSubscriptionPlans(orgId, apiId, apiMetadata.subscriptionPlans, t);
                await subscriptionPlanDao.createApiMapping(subscriptionPlans, apiId, userId, t);
                await billingCatalogService.saveApiPlans(billing.apiPlans, t, apiId);
            }
            //store api labels
            if (apiMetadata.labels) {
                const labels = apiMetadata.labels;
                if (!Array.isArray(labels)) {
                    throw new ValidationError(
                        "Missing or Invalid fields in the request payload"
                    );
                }
                await labelDao.createApiMapping(orgId, apiId, labels, userId, t);
            } else {
                await labelDao.createApiMapping(orgId, apiId, ['default'], userId, t);
            }
            //store api tags
            if (apiMetadata.tags) {
                const tags = apiMetadata.tags;
                if (!Array.isArray(tags)) {
                    throw new ValidationError(
                        "Missing or Invalid fields in the request payload"
                    );
                }
                await tagDao.createApiMapping(orgId, apiId, tags, userId, t);
            }
            // store api definition file (skipped for GraphQL — schema stored below via the definition
            // field; and for MCP, whose contract is its tools schema — an MCP has no apiDefinition)
            if (apiDefinitionFile && !isMcp) {
                await apiFileDao.store(apiDefinitionFile, apiFileName, apiId, constants.DOC_TYPES.API_DEFINITION, userId, t);
            }
            if (isAgent) {
                await agentIntake.storeAgentDefinitions(agentPrepared, apiId, orgId, userId, t);
            }
            // store uploaded documentation files
            if (req.files?.docs) {
                for (const doc of req.files.docs) {
                    await apiFileDao.store(doc.buffer, doc.originalname, apiId, constants.DOC_TYPES.DOC_ID + constants.DOC_TYPES.DOCS.OTHER, userId, t);
                }
            }
            // Save MCP tools as schema definition if the API type is MCP
            if (constants.API_TYPE.MCP === apiMetadata.type) {
                let schemaFile;
                if (definitionUpload) {
                    schemaFile = definitionUpload;
                } else if (fullApiBundle?.schemaDefinitionFile) {
                    schemaFile = {
                        originalname: fullApiBundle.schemaDefinitionFileName,
                        buffer: fullApiBundle.schemaDefinitionFile
                    };
                }
                if (schemaFile) {
                    const schemaDefinition = prepareSchemaDefinitionForStorage(schemaFile.originalname, schemaFile.buffer);
                    logger.debug('Schema definition file received', {
                        apiId: apiId,
                        schemaDefinitionFileSize: schemaDefinition.schemaDefinitionFile.length,
                        schemaFileName: schemaDefinition.schemaDefinitionFileName
                    });
                    await apiFileDao.store(schemaDefinition.schemaDefinitionFile, schemaDefinition.schemaDefinitionFileName, apiId,
                        constants.DOC_TYPES.SCHEMA_DEFINITION, userId, t);
                    logger.info('Schema definition file stored', {
                        apiId: apiId,
                        schemaFileName: schemaDefinition.schemaDefinitionFileName
                    });
                }
            }

            if (constants.API_TYPE.GRAPHQL === apiMetadata.type && definitionUpload) {
                const file = definitionUpload;
                const schemaDefinitionFile = file.buffer;
                logger.debug('GraphQL schema definition file received', {
                    apiId: apiId,
                    schemaDefinitionFileSize: schemaDefinitionFile.length,
                    schemaFileName: file.originalname
                });
                const schemaFileName = constants.FILE_NAME.API_DEFINITION_GRAPHQL;
                await apiFileDao.store(schemaDefinitionFile, schemaFileName, apiId,
                    constants.DOC_TYPES.API_DEFINITION, userId, t);
                logger.info('GraphQL schema definition file stored', {
                    apiId: apiId,
                    schemaFileName
                });
            }

            if (apiArtifactFile?.buffer && artifactApiContent.length > 0) {
                await apiFileDao.storeMany(artifactApiContent, apiId, userId, t);
            }
            await applyThumbnailChange(thumbnailChange, apiId, orgId, userId, t);
            apiMetadata.id = apiMetadata.handle;
            delete apiMetadata.handle;
        }).catch(async (err) => {
            await billing.undo();
            throw err;
        });

        logUserAction('API_METADATA_CREATED', req, { orgId, apiId: createdAPIRecord.uuid, resourceUuid: createdAPIRecord.uuid, resourceType: 'rest_api' });
        let audit;
        try {
            audit = await userIdpReferenceDao.buildSingleAuditFields(createdAPIRecord);
        } catch (auditError) {
            logger.error('Audit field resolution failed after API creation', {
                error: auditError.message,
                apiId: createdAPIRecord.uuid
            });
            audit = { createdAt: createdAPIRecord.created_at, updatedAt: createdAPIRecord.updated_at };
        }
        const created = { ...apiMetadata, ...audit };
        if (created.type === constants.API_TYPE.AGENT) {
            created.agent = agentIntake.publicAgentView(created.agent);
        }
        res.status(201).send(created);
    } catch (error) {
        logger.error('API metadata creation failed', {
            error: error.message,
            stack: error.stack,
            orgId: req.orgId
        });
        util.handleError(res, billingCatalogFailure(error));
    }
};

function changeEndpoint(endPoint) {

    if (endPoint !== undefined && endPoint !== null && endPoint.includes("choreoapis")) {
        return endPoint.replace("choreoapis", "bijiraapis");
    }
    return endPoint;
}

function normalizeGraphQLEndpoint(endPoint) {
    if (!endPoint || typeof endPoint !== 'string') {
        return endPoint;
    }
    if (endPoint.startsWith('ws://')) {
        return endPoint.replace('ws://', 'http://');
    }
    if (endPoint.startsWith('wss://')) {
        return endPoint.replace('wss://', 'https://');
    }
    return endPoint;
}

function normalizeGraphQLEndpoints(apiMetadata) {
    if (!apiMetadata?.name || !apiMetadata?.endPoints) {
        return;
    }
    if (constants.API_TYPE.GRAPHQL !== apiMetadata.type) {
        return;
    }
    apiMetadata.endPoints.productionURL = normalizeGraphQLEndpoint(apiMetadata.endPoints.productionURL);
    apiMetadata.endPoints.sandboxURL = normalizeGraphQLEndpoint(apiMetadata.endPoints.sandboxURL);
}

/**
 * Resolves a handle to its uuid, scoped by the resource family the caller is on:
 * `/apis` excludes every type with its own family (MCP servers, agents); `/mcp-servers`
 * and `/agents` match only their own type. `req.__forceApiType` is set by the family's
 * service when it delegates into these shared handlers so they can be reused without
 * duplicating their logic.
 */
async function resolveScopedApiId(req, orgId, apiHandle) {
    return constants.DEDICATED_FAMILY_TYPES.includes(req.__forceApiType)
        ? apiDao.getIdByType(orgId, apiHandle, req.__forceApiType)
        : apiDao.getIdExcludingType(orgId, apiHandle, constants.DEDICATED_FAMILY_TYPES);
}

const kindNoun = (req) => (req?.__forceApiType === constants.API_TYPE.AGENT ? 'Agent' : 'API');

/**
 * The type predicate resolveScopedApiId applies, in the form apiDao.getIdInView and
 * apiDao.getIdInAnyView take — for the lookups that also check view membership.
 */
function scopedTypeFilter(req) {
    return constants.DEDICATED_FAMILY_TYPES.includes(req.__forceApiType)
        ? { type: req.__forceApiType }
        : { excludeType: constants.DEDICATED_FAMILY_TYPES };
}

/**
 * Resolves a caller-supplied `type` against the resource family the request came in on,
 * requiring an explicit match rather than silently defaulting or coercing it — symmetric
 * with resolveScopedApiId's read-side scoping. `forceType` is `req.__forceApiType`:
 *  - /apis (forceType undefined): `type` is required; MCP and Agent types are rejected.
 *  - /mcp-servers and /agents (forceType set): `type` is required and must resolve to
 *    forceType; any other type is rejected.
 *
 * Applies to the JSON `apiMetadata` field path only. YAML/ZIP uploads resolve `type`
 * via mapArtifactYamlToApiMetadata before this ever runs, defaulting a missing one to
 * REST — real usage always states `type: MCP` explicitly there (see the api.yaml files
 * under samples/mcps), so this doesn't affect any current caller.
 */
function resolveTypeOrReject(rawType, forceType) {
    if (!rawType) {
        throw new ValidationError("Missing required field 'type'");
    }
    const resolved = util.resolveApiType(rawType);
    if (forceType) {
        if (resolved !== forceType) {
            throw new ValidationError(
                `Only type '${forceType}' is allowed via this endpoint — use /api/v0.9/apis for other API types`
            );
        }
        return forceType;
    }
    if (resolved === constants.API_TYPE.MCP) {
        throw new ValidationError(
            "MCP servers must be created via /api/v0.9/mcp-servers"
        );
    }
    if (resolved === constants.API_TYPE.AGENT) {
        throw new ValidationError(
            "Agents must be created via /api/v0.9/agents"
        );
    }
    return resolved;
}

const getAPIMetadata = async (req, res) => {

    const orgId = req.orgId;
    const { apiId: apiHandle } = req.params;
    try {
        const apiId = await resolveScopedApiId(req, orgId, apiHandle);
        const retrievedAPI = apiId ? await getMetadataFromDB(orgId, apiId) : "";
        if (retrievedAPI !== "") {
            // Create response object
            res.status(200).send(retrievedAPI);
        } else {
            util.sendError(res, 404, `${kindNoun(req)} not found`);
        }
    } catch (error) {
        logger.error('API metadata retrieval failed', {
            error: error.message,
            stack: error.stack,
            orgId,
            apiId: apiHandle
        });
        util.handleError(res, error);
    }
};

const getMetadataFromDB = async (orgId, apiId) => {

    return await db.withTransaction(async (t) => {
        const retrievedAPI = await apiDao.getByCondition({ orgId, uuid: apiId }, t);
        if (retrievedAPI.length > 0) {
            const audit = await userIdpReferenceDao.buildSingleAuditFields(retrievedAPI[0]);
            return new APIDTO(retrievedAPI[0], audit);
        } else {
            return "";
        }
    });
};

const getAllAPIMetadata = async (req, res) => {
    try {
        const orgId = req.orgId;
        const searchTerm = req.query.query;
        const apiName = req.query.name;
        const apiVersion = req.query.version;
        const tags = req.query.tags;
        const view = req.query.view;
        const retrievedAPIs = await getMetadataListFromDB(orgId, searchTerm, tags, apiName, apiVersion, view, { exclude: constants.DEDICATED_FAMILY_TYPES });
        res.status(200).json(util.toPaginatedList(retrievedAPIs, req));
    } catch (error) {
        logger.error('API metadata list retrieval failed', {
            error: error.message,
            stack: error.stack,
            orgId: req.orgId,
            searchTerm: req.query.query,
            apiName: req.query.name,
            apiVersion: req.query.version,
            tags: req.query.tags,
            view: req.query.view
        });
        util.handleError(res, error);
    }
};

const getMetadataListFromDB = async (orgId, searchTerm, tags, apiName, apiVersion, viewName, typeFilter) => {
    return await db.withTransaction(async (t) => {
        let retrievedAPIs;
        if (apiName || apiVersion || tags) {
            // getByCondition only supports {orgId, uuid, typeFilter} — name/version are no
            // longer arbitrary Sequelize `where` keys, so they're applied as an in-memory
            // post-filter here to keep the exact-match `name`/`version` query params working.
            retrievedAPIs = await apiDao.getByCondition({ orgId, typeFilter }, t, tags);
            if (apiName) {
                retrievedAPIs = retrievedAPIs.filter((api) => api.name === apiName);
            }
            if (apiVersion) {
                retrievedAPIs = retrievedAPIs.filter((api) => api.version === apiVersion);
            }
        } else if (searchTerm) {
            retrievedAPIs = await apiDao.search(orgId, searchTerm, viewName, t, typeFilter);
        } else if (viewName) {
            retrievedAPIs = await apiDao.list(orgId, viewName, t, typeFilter);
        } else {
            retrievedAPIs = await apiDao.listFromAllViews(orgId, t, typeFilter);
        }
        // Create response object
        let apiCreationResponse = [];
        if (retrievedAPIs) {
            const auditList = await userIdpReferenceDao.buildListAuditFields(retrievedAPIs);
            apiCreationResponse = retrievedAPIs.map((api, i) => new APIDTO(api, auditList[i]));
        }
        return apiCreationResponse;
    });
};

const updateAPIMetadata = async (req, res) => {
    const orgId = req.orgId;
    const { apiId: apiHandle } = req.params;
    const userId = util.resolveActor(req);
    let apiId;
    logger.info('Updating API metadata', {
        orgId,
        apiId: apiHandle
    });
    let apiMetadata;
    let apiDefinitionFile, apiFileName = "";
    let fullApiBundle;
    const apiArtifactFile = req.files?.artifact?.[0];
    // Single multipart field carrying the contract on a non-artifact upload; interpreted by type below.
    const definitionUpload = req.files?.definition?.[0] || null;

    try {
        apiId = await resolveScopedApiId(req, orgId, apiHandle);
        if (!apiId) {
            return util.sendError(res, 404, `${kindNoun(req)} not found`);
        }
        // `type` is immutable after creation — resolveTypeOrReject below only enforces the
        // /apis-vs-/mcp-servers family boundary, not that the value matches this specific
        // record's existing type, so that has to be checked separately once it's resolved.
        const [existingRecord] = await apiDao.getByCondition({ orgId, uuid: apiId });
        const existingType = existingRecord ? existingRecord.type : undefined;
        logger.debug('MCP API Definition file', {
            apiFileName,
            hasApiDefinitionFile: !!apiDefinitionFile,
            orgId,
            apiId
        });
        let artifactApiContent = [];
        let existingAgent = null;
        if (apiArtifactFile?.buffer) {
            fullApiBundle = await extractFullApiBundleFromUploadedZip(apiArtifactFile, orgId, apiId);
            apiMetadata = fullApiBundle.apiMetadata;
            // MCP bundles carry a schemaDefinition (handled by the MCP branch) and no apiDefinition.
            if (fullApiBundle.apiDefinitionFile) {
                const preparedDefinition = prepareApiDefinitionForStorage(
                    fullApiBundle.apiDefinitionFileName,
                    fullApiBundle.apiDefinitionFile
                );
                apiDefinitionFile = preparedDefinition.apiDefinitionFile;
                apiFileName = preparedDefinition.apiDefinitionFileName;
            }
            artifactApiContent = fullApiBundle.content;
            assignSlotsAndRejectDuplicates(artifactApiContent, {});
        } else if (req.files?.metadata?.[0]) {
            // `metadata` supplied as an uploaded YAML/JSON file (k8s-style artifact document).
            apiMetadata = parseApiMetadataFromYamlRequest(req);
        } else {
            if (!req.body.metadata) {
                throw new ValidationError("Missing or invalid fields in the request payload");
            }
            apiMetadata = parseMetadataText(req.body.metadata);
            if (req.__forceApiType === constants.API_TYPE.AGENT) {
                existingAgent = await agentIntake.loadExistingAgentState(orgId, apiId);
                apiMetadata = agentIntake.mapAgentJsonMetadata(apiMetadata, mapArtifactYamlToApiMetadata,
                    { id: existingRecord?.handle, stored: existingAgent, newCard: Boolean(req.files?.a2aDefinition?.[0]) });
            }
            // Type is resolved centrally below, using this raw (possibly omitted) value —
            // don't resolve here, or an omitted type on a /mcp-servers request can no
            // longer be told apart from an explicit REST.
            if (apiMetadata.id) {
                apiMetadata.handle = apiMetadata.id;
            }
        }

        apiMetadata.type = resolveTypeOrReject(apiMetadata.type, req.__forceApiType);
        if (existingType && apiMetadata.type !== existingType) {
            throw new CustomError(409, 'Conflict', `API type cannot be changed after creation (existing type is '${existingType}')`);
        }
        // An MCP server's contract is its tools schema (handled below); it has no apiDefinition.
        // The single `definition` field is prepared as an apiDefinition only for the types that
        // store one (not MCP, not GraphQL — those are handled by their branches below).
        const isMcp = apiMetadata.type === constants.API_TYPE.MCP;
        const isGraphQL = apiMetadata.type === constants.API_TYPE.GRAPHQL;
        const isAgent = apiMetadata.type === constants.API_TYPE.AGENT;
        if (definitionUpload && !fullApiBundle && !isMcp && !isGraphQL && !isAgent) {
            const preparedDefinition = prepareApiDefinitionForStorage(definitionUpload.originalname, definitionUpload.buffer);
            apiDefinitionFile = preparedDefinition.apiDefinitionFile;
            apiFileName = preparedDefinition.apiDefinitionFileName;
        }

        let agentPrepared = null;
        if (isAgent) {
            // The agent document has no field for docs to remove, so they come as a form field
            // or, in the flat JSON form, as a field of the metadata.
            let entries = apiMetadata.docsToRemove;
            if (req.body?.docsToRemove !== undefined) {
                try {
                    entries = JSON.parse(req.body.docsToRemove);
                } catch {
                    entries = null;
                }
            }
            if (entries !== undefined) {
                const validName = (name) => typeof name === 'string' && name && name.length <= 255;
                if (!Array.isArray(entries) || entries.some((entry) => !(validName(entry)
                    || (entry && typeof entry === 'object' && validName(entry.fileName) && typeof entry.type === 'string')))) {
                    throw new ValidationError("Field 'docsToRemove' must be a JSON list of document file names or { fileName, type } entries.");
                }
                apiMetadata.docsToRemove = entries;
            }
            if (req.body?.removeThumbnail !== undefined) {
                if (!['true', 'false'].includes(req.body.removeThumbnail)) {
                    throw new ValidationError("Field 'removeThumbnail' must be true or false.");
                }
                apiMetadata.removeThumbnail = req.body.removeThumbnail === 'true';
            }
            if (apiMetadata.handle !== undefined && existingRecord && apiMetadata.handle !== existingRecord.handle) {
                throw new ValidationError(`Field '${apiMetadata.agentFlat ? 'id' : 'metadata.name'}' must match the agent being updated.`);
            }
            existingAgent = existingAgent || await agentIntake.loadExistingAgentState(orgId, apiId);
            agentPrepared = agentIntake.prepareAgentArtifact(
                apiMetadata, agentIntake.collectAgentUploads(req.files, fullApiBundle), existingAgent);
            agentIntake.assertAgentMarkdownSize([...artifactApiContent, ...(req.files?.docs || [])]);
        } else if (!apiMetadata.name || !apiMetadata.endPoints) {
            // Validate input — spec file is optional on update (already stored from create)
            throw new ValidationError(
                "Missing or Invalid fields in the request payload"
            );
        }
        const thumbnailChange = apiContentRules.readThumbnailChange(req.files, apiMetadata, false);
        apiContentRules.assertMarkdownDocParts(req.files);
        delete apiMetadata.removeThumbnail;
        const { status: updateApiStatus, agentVisibility: updateAgentVisibility } = apiMetadata;
        if (updateApiStatus && !Object.values(constants.API_STATUS).includes(updateApiStatus)) {
            throw new ValidationError(`Invalid status '${updateApiStatus}'. Must be one of: ${Object.values(constants.API_STATUS).join(', ')}.`);
        }
        // An update without a status keeps the API's current one.
        if (!updateApiStatus && existingRecord) {
            apiMetadata.status = existingRecord.status;
        }
        if (updateAgentVisibility) {
            const normalizedUpdateAgentVisibility = updateAgentVisibility.toUpperCase();
            if (!Object.values(constants.AGENT_VISIBILITY).includes(normalizedUpdateAgentVisibility)) {
                throw new ValidationError(`Invalid agentVisibility '${updateAgentVisibility}'. Must be one of: ${Object.values(constants.AGENT_VISIBILITY).join(', ')}.`);
            }
            apiMetadata.agentVisibility = normalizedUpdateAgentVisibility;
        }

        // Compute added/removed labels diff against the record's current labels —
        // needed for every input format (JSON/YAML/artifact), not just YAML/artifact:
        // apiDao.update() has no `labels` column of its own, so without this diff a
        // `labels` array sent via the plain JSON apiMetadata field was silently a
        // no-op (unlike tags/subscriptionPlans, which apply on every update path).
        let existingAPI;
        if (orgId && apiId && Array.isArray(apiMetadata.labels)) {
            existingAPI = await getMetadataFromDB(orgId, apiId);
        }
        if (Array.isArray(apiMetadata.labels) && !apiMetadata.addedLabels && existingAPI !== undefined) {
            const desiredLabels = [...new Set(apiMetadata.labels.map(label => String(label)))];
            const currentLabels = new Set(existingAPI?.labels || []);
            apiMetadata.addedLabels = desiredLabels.filter(label => !currentLabels.has(label));
            apiMetadata.removedLabels = [...currentLabels].filter(label => !desiredLabels.includes(label));
        }

        apiMetadata.endPoints.productionURL = changeEndpoint(apiMetadata.endPoints.productionURL);
        apiMetadata.endPoints.sandboxURL = changeEndpoint(apiMetadata.endPoints.sandboxURL);
        normalizeGraphQLEndpoints(apiMetadata);
        // The plans the update lists must exist, and a deprecated plan the API doesn't offer yet can't be added.
        // A plan the update removes leaves the API's offer even while it has subscriptions to it: they stay on
        // it, and only the plans offered now can be subscribed to or moved onto.
        let removedPlans = [];
        if (Array.isArray(apiMetadata.subscriptionPlans)) {
            await resolveApiSubscriptionPlans(orgId, apiId, apiMetadata.subscriptionPlans);
            // A plan already offered stays even when deprecated; one added now must be current.
            const offered = await subscriptionPlanDao.listByApi(apiId);
            const offeredHandles = new Set(offered.map((plan) => plan.handle));
            await refuseDeprecatedPlansAdded(orgId, apiMetadata.subscriptionPlans, offeredHandles);
            const kept = new Set(apiMetadata.subscriptionPlans.map((plan) => plan && plan.id));
            removedPlans = offered.filter((plan) => !kept.has(plan.handle));
        }
        // Paid plans the update newly enables are created with the billing provider before anything
        // is saved: when any part fails, what was created is removed and the update fails.
        const billing = await buildPaidPlans(orgId, billingApi(apiId, {
            ...apiMetadata,
            name: apiMetadata.name || (existingRecord && existingRecord.name),
            version: apiMetadata.version || (existingRecord && existingRecord.version),
        }), apiMetadata.subscriptionPlans);
        // The removed plans' open checkouts are ended before the update is saved, and their paid plans
        // taken off sale once it is, except those with subscriptions to the API: their billing still needs them.
        let removedApiPlans = [];
        if (removedPlans.length > 0) {
            const planUuids = removedPlans.map((plan) => plan.uuid);
            try {
                await endOpenCheckouts(orgId, { apiUuid: apiId, planUuids });
                removedApiPlans = (await billingApiPlanDao.listByOrg(orgId, { apiUuid: apiId }))
                    .filter((apiPlan) => planUuids.includes(apiPlan.plan_uuid));
            } catch (err) {
                await billing.undo();
                throw err;
            }
        }
        let updated;
        await db.withTransaction(async (t) => {
            // Create apimetadata record
            logger.info('Updating API metadata in database', {
                orgId,
                apiId
            });
            let [updatedRows, updatedAPI] = await apiDao.update(orgId, apiId, apiMetadata, userId, t);
            if (!updatedRows) {
                throw new NotFoundError("No record found to update");
            }
            // An empty array is a valid "no labels to add/remove" diff result (e.g. the
            // same labels were resent) — `if (apiMetadata.addedLabels)` alone is truthy
            // for `[]` too, which used to call deleteApiMapping with nothing to delete
            // and misreport that as "API Labels not found to delete".
            if (apiMetadata.addedLabels?.length) {
                const labels = apiMetadata.addedLabels;
                if (!Array.isArray(labels)) {
                    throw new ValidationError(
                        "Missing or Invalid fields in the request payload"
                    );
                }
                await labelDao.createApiMapping(orgId, apiId, labels, userId, t);
                updatedAPI[0].addedLabels = apiMetadata.addedLabels;
            }
            if (apiMetadata.removedLabels?.length) {
                const labels = apiMetadata.removedLabels;
                if (!Array.isArray(labels)) {
                    throw new ValidationError(
                        "Missing or Invalid fields in the request payload"
                    );
                }
                const labelDelete = await labelDao.deleteApiMapping(orgId, apiId, labels, t);
                if (labelDelete === 0) {
                    throw new NotFoundError("API Labels not found to delete");
                }
                updatedAPI[0].removedLabels = apiMetadata.removedLabels;
            }
            // Tags are fully replaced on every update, matching the previous TAGS column's overwrite semantics
            await tagDao.replaceApiMapping(orgId, apiId, apiMetadata.tags || [], userId, t);
            // Answer with the saved tags: a client that sends this response back must not clear them.
            updatedAPI[0].tags = await tagDao.listByApi(apiId, t);
            if (apiMetadata.subscriptionPlans) {
                // Fails (400) naming every unknown plan id; a non-array value is rejected here too.
                const subscriptionPlans = await resolveApiSubscriptionPlans(orgId, apiId, apiMetadata.subscriptionPlans, t);
                // Counted with the plans locked, so a subscription made since is counted too.
                removedApiPlans = await withoutSubscriptions(orgId, apiId, removedApiPlans, t);
                await subscriptionPlanDao.updateApiMapping(subscriptionPlans, apiId, userId, t);
                await billingApiPlanDao.deleteApiPlans(orgId,
                    removedApiPlans.map((apiPlan) => ({ apiUuid: apiPlan.api_uuid, planUuid: apiPlan.plan_uuid })), t);
                await billingCatalogService.saveApiPlans(billing.apiPlans, t);
                updatedAPI[0]["subscription_plans"] = await subscriptionPlanDao.listByApi(apiId, t);
            }
            // update api definition file (only when a new file was uploaded; never for MCP,
            // whose contract is its schemaDefinition rather than an apiDefinition)
            if (apiDefinitionFile && !isMcp) {
                const updatedFileCount = await apiFileDao.update(apiDefinitionFile, apiFileName, apiId, orgId,
                    constants.DOC_TYPES.API_DEFINITION, userId, t);
                if (!updatedFileCount) {
                    throw new NotFoundError("No record found to update");
                }
            }
            if (isAgent) {
                await agentIntake.storeAgentDefinitions(agentPrepared, apiId, orgId, userId, t);
            }
            // remove docs the user deleted in the wizard
            if (Array.isArray(apiMetadata.docsToRemove)) {
                for (const doc of apiMetadata.docsToRemove) {
                    await removeDoc(doc, orgId, apiId, t);
                }
            }
            // upsert newly uploaded documentation files — use update (upsert by file_name+type)
            // rather than store (create), so re-uploading a doc with an existing name replaces it
            // instead of hitting the (api_uuid, type, file_name) unique index and aborting the PUT.
            if (req.files?.docs) {
                for (const doc of req.files.docs) {
                    await apiFileDao.update(doc.buffer, doc.originalname, apiId, orgId, constants.DOC_TYPES.DOC_ID + constants.DOC_TYPES.DOCS.OTHER, userId, t);
                }
            }
            // Update MCP tools schema definition if the API type is MCP
            const hasSchemaDefinitionFile = !!definitionUpload || !!fullApiBundle?.schemaDefinitionFile;
            logger.debug('Processing MCP API schema definition', {
                hasSchemaDefinition: hasSchemaDefinitionFile,
                apiType: apiMetadata.type,
                apiId
            });
            if (constants.API_TYPE.MCP === apiMetadata.type && hasSchemaDefinitionFile) {
                let schemaFile;
                if (definitionUpload) {
                    schemaFile = definitionUpload;
                } else if (fullApiBundle?.schemaDefinitionFile) {
                    schemaFile = {
                        originalname: fullApiBundle.schemaDefinitionFileName,
                        buffer: fullApiBundle.schemaDefinitionFile
                    };
                }
                if (schemaFile) {
                    const schemaDefinition = prepareSchemaDefinitionForStorage(schemaFile.originalname, schemaFile.buffer);
                    logger.debug('Schema definition file received for update', {
                        schemaDefinitionFileSize: schemaDefinition.schemaDefinitionFile.length,
                        schemaFileName: schemaDefinition.schemaDefinitionFileName,
                        apiId
                    });
                    await apiFileDao.upsert(schemaDefinition.schemaDefinitionFile, schemaDefinition.schemaDefinitionFileName, apiId, orgId,
                        constants.DOC_TYPES.SCHEMA_DEFINITION, userId, t);
                    logger.info('Schema definition file updated', {
                        schemaFileName: schemaDefinition.schemaDefinitionFileName,
                        apiId
                    });
                }
            }

            if (constants.API_TYPE.GRAPHQL === apiMetadata.type && definitionUpload) {
                const file = definitionUpload;
                const schemaDefinitionFile = file.buffer;
                const schemaFileName = constants.FILE_NAME.API_DEFINITION_GRAPHQL;
                logger.debug('GraphQL schema definition file received for update', {
                    schemaDefinitionFileSize: schemaDefinitionFile.length,
                    schemaFileName,
                    apiId
                });
                await apiFileDao.update(schemaDefinitionFile, schemaFileName, apiId, orgId,
                    constants.DOC_TYPES.API_DEFINITION, userId, t);
                logger.info('GraphQL schema definition file updated', {
                    schemaFileName,
                    apiId
                });
            }

            if (apiArtifactFile?.buffer && artifactApiContent.length > 0) {
                await apiFileDao.upsertMany(artifactApiContent, apiId, orgId, userId, t);
            }
            await applyThumbnailChange(thumbnailChange, apiId, orgId, userId, t);
            const audit = await userIdpReferenceDao.buildSingleAuditFields(updatedAPI[0]);
            updated = new APIDTO(updatedAPI[0], audit);
        }).catch(async (err) => {
            await billing.undo();
            throw err;
        });
        await takeOffSale(orgId, removedApiPlans);
        // Answered once the update is committed, so a failed commit is reported as a failure, not as a saved update.
        res.status(200).send(updated);
        // Fired only after the transaction above has committed and released its
        // connection — logUserAction's DB write is fire-and-forget on the shared
        // single-connection SQLite pool, and running it while that connection is
        // still checked out by an open transaction deadlocks against itself,
        // surfacing as "database is locked" after the busy_timeout expires.
        logUserAction('API_METADATA_UPDATED', req, { orgId, apiId, resourceUuid: apiId, resourceType: 'rest_api' });
    } catch (error) {
        logger.error('API metadata update failed', {
            error: error.message,
            stack: error.stack,
            orgId,
            apiId
        });
        util.handleError(res, billingCatalogFailure(error));
    }
};

const deleteAPIMetadata = async (req, res) => {
    const orgId = req.orgId;
    const { apiId: apiHandle } = req.params;
    let apiId;
    let deleted = false;
    let apiPlans = [];
    try {
        // The API's open checkouts are ended before it is deleted, and its paid plans taken off sale once it is.
        const apiUuid = await resolveScopedApiId(req, orgId, apiHandle);
        if (apiUuid && (await subDao.listByApi(orgId, apiUuid)).length === 0
            && (await apiKeyDao.list(orgId, { apiId: apiUuid, status: 'ACTIVE' })).length === 0) {
            await endOpenCheckouts(orgId, { apiUuid });
            apiPlans = await billingApiPlanDao.listByOrg(orgId, { apiUuid });
        }
    } catch (error) {
        logger.error('API metadata deletion failed', { error: error.message, orgId, apiId: apiHandle });
        return util.handleError(res, billingCatalogFailure(error));
    }
    await db.withTransaction(async (t) => {
        try {
            apiId = await resolveScopedApiId(req, orgId, apiHandle);
            if (!apiId) {
                return util.sendError(res, 404, `${kindNoun(req)} not found`);
            }
            const subApis = await subDao.listByApi(orgId, apiId);
            if (subApis.length > 0) {
                throw new CustomError(409, constants.ERROR_MESSAGE.ERR_SUB_EXIST, `${kindNoun(req)} has subscriptions.`);
            }
            const activeKeys = await apiKeyDao.list(orgId, { apiId, status: 'ACTIVE' });
            if (activeKeys.length > 0) {
                throw new CustomError(409, constants.ERROR_MESSAGE.ERR_KEY_EXIST, `${kindNoun(req)} has active keys.`);
            }
            // Delete revoked/expired keys within the transaction before removing the API row
            await apiKeyDao.deleteByApi(orgId, apiId, t);
            const apiDeleteResponse = await apiDao.delete(orgId, apiId, t);
            if (apiDeleteResponse === 0) {
                throw new NotFoundError("Resource not found to delete");
            } else {
                deleted = true;
            }
        } catch (error) {
            logger.error('API metadata deletion failed', {
                error: error.message,
                stack: error.stack,
                orgId,
                apiId
            });
            util.handleError(res, error);
        }
    });
    // Fired only after the transaction above has committed and released its
    // connection — see the comment in updateAPIMetadata for why firing this
    // while the connection is still checked out deadlocks against itself.
    if (deleted) {
        await takeOffSale(orgId, apiPlans);
        res.status(200).send("Resouce Deleted Successfully");
        logUserAction('API_METADATA_DELETED', req, { orgId, apiId, resourceUuid: apiId, resourceType: 'rest_api' });
    }
};

const assignSlotsAndRejectDuplicates = (apiContent, imageMetadata) => {
    apiContentRules.assignImageSlots(apiContent, imageMetadata);
    const duplicates = apiContentRules.findDuplicateItems(apiContent);
    if (duplicates.length) {
        throw new ValidationError(`Duplicate content in upload: ${duplicates.map(apiContentRules.describeItem).join(', ')}`);
    }
};

const readContentUpload = async (req, uploadedFile, orgId, apiId) => {
    const docMetadata = apiContentRules.parseDocMetadata(req.body.docMetadata);
    const imageMetadata = apiContentRules.parseImageMetadata(req.body.imageMetadata);
    const apiContent = await extractApiContentFromUploadedZip(uploadedFile, orgId, apiId);
    apiContent.push(...util.getAPIDocLinks(docMetadata));
    assignSlotsAndRejectDuplicates(apiContent, imageMetadata);
    return apiContent;
};

const createAPIContent = async (req, res) => {
    const uploadedFile = req.files?.content?.[0] ?? req.file;
    logger.info('Creating API content...', {
        orgId: req.orgId,
        apiId: req.params.apiId,
        fileName: uploadedFile?.originalname,
    });
    try {
        const orgId = req.orgId;
        const { apiId: apiHandle } = req.params;
        const apiId = await resolveScopedApiId(req, orgId, apiHandle);
        if (!apiId) {
            return util.sendError(res, 404, `${kindNoun(req)} not found`);
        }
        const userId = util.resolveActor(req);
        const apiContent = await readContentUpload(req, uploadedFile, orgId, apiId);
        if (apiContent.length === 0) {
            throw new ValidationError('The upload has no content to add');
        }
        // Agents are reached only through /agents, which sets the forced type.
        if (req.__forceApiType === constants.API_TYPE.AGENT) {
            agentIntake.assertAgentMarkdownSize(apiContent);
        }
        await db.withTransaction(async (t) => {
            const apiMetadata = await apiDao.get(orgId, apiId, t);
            if (!apiMetadata) {
                throw new ValidationError(constants.ERROR_MESSAGE.API_NOT_IN_ORG);
            }
            const existing = await apiFileDao.findExisting(apiContent, apiId, t);
            if (existing.length) {
                throw new ConflictError(existing.map(item => ({ message: `Content already exists: ${apiContentRules.describeItem(item)}` })));
            }
            await apiFileDao.storeMany(apiContent, apiId, userId, t);
        });
        res.status(201).type("application/json").send({ message: "API content created successfully" });
        logUserAction('API_CONTENT_CREATED', req, { orgId, apiId, resourceUuid: apiId, resourceType: 'api_content' });
    } catch (error) {
        logger.error('API content creation failed', {
            error: error.message,
            stack: error.stack,
            orgId: req.orgId,
            apiId: req.params.apiId,
            fileName: uploadedFile?.originalname,
        });
        util.handleError(res, error);
    }
};

const updateAPIContent = async (req, res) => {
    const uploadedFile = req.files?.content?.[0] ?? req.file;
    logger.info('Replacing API content...', {
        orgId: req.orgId,
        apiId: req.params.apiId,
        fileName: uploadedFile?.originalname
    });
    try {
        const orgId = req.orgId;
        const { apiId: apiHandle } = req.params;
        const apiId = await resolveScopedApiId(req, orgId, apiHandle);
        if (!apiId) {
            return util.sendError(res, 404, `${kindNoun(req)} not found`);
        }
        const userId = util.resolveActor(req);
        const apiContent = await readContentUpload(req, uploadedFile, orgId, apiId);
        if (req.__forceApiType === constants.API_TYPE.AGENT) {
            agentIntake.assertAgentMarkdownSize(apiContent);
        }
        let removed = 0;
        await db.withTransaction(async (t) => {
            const apiMetadata = await apiDao.get(orgId, apiId, t);
            if (!apiMetadata) {
                throw new ValidationError(constants.ERROR_MESSAGE.API_NOT_IN_ORG);
            }
            removed = await apiFileDao.deleteAllContent(apiId, t);
            if (apiContent.length) {
                await apiFileDao.storeMany(apiContent, apiId, userId, t);
            }
        });
        if (removed === 0 && apiContent.length) {
            res.status(201).send({ message: "API content created successfully" });
        } else {
            res.status(200).send({ message: "API content replaced successfully" });
        }
        logUserAction('API_CONTENT_UPDATED', req, { orgId, apiId, resourceUuid: apiId, resourceType: 'api_content' });
    } catch (error) {
        logger.error('API content replace failed', {
            error: error.message,
            stack: error.stack,
            orgId: req.orgId,
            apiId: req.params.apiId,
            fileName: uploadedFile?.originalname
        });
        util.handleError(res, error);
    }
};

const getAPIFile = async (req, res) => {

    const { apiId: apiHandle } = req.params;
    const apiFileName = req.query.fileName;
    const type = req.query.type;
    // The endpoint is public (security: []) so an API icon renders on the public
    // listing/landing pages without a session. Anonymous access is limited to
    // images: the session org always wins, and only image reads fall back to this
    // instance's own organization. A request with no session org for any non-image
    // type is rejected — non-image content stays session-scoped. Mirrors getOrgAsset.
    //
    // In the default mode the fallback is the *configured* organization, never the
    // caller-supplied ?orgId. The database is shared across organizations, so on an
    // endpoint with no credential that query parameter would be an unauthenticated
    // selector for any tenant's API icons. It is still accepted (the portal's own
    // templates append it, and the spec declares it) and simply ignored.
    //
    // In multi-organization mode every organization's public pages are open to anonymous
    // visitors, so ?orgId does select the organization whose icons are read — any
    // organization under this portal_id (orgContext.resolvePublicContentOrg).
    const isImageType = type === constants.DOC_TYPES.IMAGES;
    res.set('X-Content-Type-Options', 'nosniff');
    let apiFileResponse;
    let apiFile;
    let contentType;
    let apiId;
    // Declared out here so the catch below can log it; resolved inside the try
    // because getOrgUuid() hits the database and can throw.
    let orgId;
    try {
        // In multi-organization mode an icon belongs to the organization whose page links it
        // (?orgId), which need not be the session's — see resolvePublicContentOrg.
        if (isImageType && orgContext.isMultiOrganizationEnabled()) {
            orgId = await orgContext.resolvePublicContentOrg(req.query.orgId, req.orgId);
        } else {
            orgId = req.orgId || (isImageType ? await orgContext.getOrgUuid() : undefined);
        }
        if (!orgId) {
            // No session org and a non-image type — non-image content is session-scoped.
            return util.sendError(res, 401, 'Authentication required');
        }
        // A session in the organization being read resolves the handle organization-wide,
        // as every signed-in route does. Anything else — no session, or a session in another
        // organization reading this one's icons in multi-organization mode — is a public
        // read, and a public read reaches only what the public pages show: an API that is
        // in one of the organization's views (apiDao.getIdInAnyView, the membership the
        // pages check through getIdInView). An API in no view is on no public page, so a
        // request naming its handle and filename gets the 404 an unknown handle gets.
        const sessionRead = Boolean(req.orgId) && req.orgId === orgId;
        apiId = sessionRead
            ? await resolveScopedApiId(req, orgId, apiHandle)
            : await apiDao.getIdInAnyView(orgId, apiHandle, scopedTypeFilter(req));
        if (!apiId) {
            return util.sendError(res, 404, `${kindNoun(req)} not found`);
        }
        const fileExtension = path.extname(apiFileName).toLowerCase();
        apiFileResponse = await apiFileDao.get(apiFileName, type, orgId, apiId);
        if (!apiFileResponse) {
            return util.sendError(res, 404, kindNoun(req) === 'Agent' ? 'Agent file not found' : 'API File not found');
        }
        apiFile = apiFileResponse.file_content;
        //convert to text to check if link
        const textContent = new TextDecoder().decode(apiFile);
        if (textContent.startsWith("http") || textContent.startsWith("https")) {
            apiFile = textContent;
            contentType = constants.MIME_TYPES.TEXT;
        } else if (util.isTextFile(fileExtension)) {
            contentType = util.retrieveContentType(apiFileName, constants.TEXT)
        } else {
            contentType = util.retrieveContentType(apiFileName, constants.IMAGE);
        }
        res.set(constants.MIME_TYPES.CONYEMT_TYPE, contentType);
        // An SVG can carry script: opened directly it is downloaded, while <img> tags still show it.
        if (contentType === constants.MIME_TYPES.SVG) {
            res.attachment(apiFileName);
        }
        // Send file content as text
        return res.status(200).send(apiFile);
    } catch (error) {
        logger.error('API content retrieval failed', {
            error: error.message,
            stack: error.stack,
            orgId,
            apiId,
            fileName: req.query.fileName
        });
        util.handleError(res, error);
    }
};

const getAPIDocTypes = async (orgId, apiId) => {

    try {
        const docTypeResponse = await apiFileDao.getDocTypes(orgId, apiId);
        const apiCreationResponse = docTypeResponse.map((doc) => new APIDocDTO(doc));
        return apiCreationResponse;
    } catch (error) {
        logger.error('API doc types retrieval failed', {
            error: error.message,
            stack: error.stack,
            orgId: orgId,
            apiId: apiId
        });
        // Note: This function doesn't have access to res, so we can't call util.handleError
        throw error;
    }
}

const deleteAPIFile = async (req, res) => {
    logger.info('Deleting API file...', {
        orgId: req.orgId,
        apiId: req.params.apiId,
        fileName: req.query.fileName,
        fileType: req.query.type
    });
    const orgId = req.orgId;
    const { apiId: apiHandle } = req.params;
    const apiFileName = req.query.fileName;
    const fileType = req.query.type;
    try {
        if (!fileType) {
            throw new ValidationError('Missing required query parameter: type');
        }
        if (!apiContentRules.isContentType(fileType)) {
            throw new ValidationError(`Invalid content type: ${fileType}`);
        }
        const apiId = await resolveScopedApiId(req, orgId, apiHandle);
        if (!apiId) {
            return util.sendError(res, 404, `${kindNoun(req)} not found`);
        }
        let apiFileResponse;
        if (apiFileName) {
            apiFileResponse = await apiFileDao.delete(apiFileName, fileType, orgId, apiId);
        } else {
            apiFileResponse = await apiFileDao.deleteAll(fileType, orgId, apiId);
        }
        if (apiFileResponse) {
            res.status(204).send();
            logUserAction('API_CONTENT_DELETED', req, { orgId, apiId, fileName: apiFileName, fileType, resourceUuid: apiId, resourceType: 'api_content' });
        } else {
            util.sendError(res, 404, kindNoun(req) === 'Agent' ? 'Agent content not found' : 'API Content not found');
        }
    } catch (error) {
        logger.error('API content deletion failed', {
            error: error.message,
            stack: error.stack,
            orgId: req.orgId,
            apiId: req.params?.apiId
        });
        util.handleError(res, error);
    }
};

/**
 * Sets req.body to the plans a POST or PUT /subscription-plans carries: the JSON body, or the YAML in
 * the `subscriptionPlan` part. Throws ValidationError (400) for a multipart request without that part
 * and for a plan without a displayName, which the plan cannot be saved without.
 */
function readSubscriptionPlanRequest(req) {
    const yamlFile = req.files?.subscriptionPlan?.[0];
    if (yamlFile) {
        const plans = parseSubscriptionPlansFromYamlFile(yamlFile.buffer);
        req.body = plans.length === 1 ? plans[0] : plans;
    } else if (/^multipart\/form-data/i.test(req.headers?.['content-type'] || '')) {
        throw new ValidationError("Send the plan YAML file in the 'subscriptionPlan' field");
    }
    const plans = Array.isArray(req.body) ? req.body : [req.body];
    const missing = plans
        .map((plan, i) => (plan && typeof plan === 'object' && typeof plan.displayName === 'string'
            && plan.displayName.trim() ? null : i))
        .filter((i) => i !== null);
    if (missing.length) {
        const field = yamlFile ? 'spec.displayName' : 'displayName';
        throw new ValidationError(`Subscription plan ${field} is required`, Array.isArray(req.body)
            ? missing.map((i) => ({ message: `[${i}]: ${field} is required` }))
            : undefined);
    }
}

const addSubscriptionPlans = async (req, res) => {
    try {
        readSubscriptionPlanRequest(req);
    } catch (error) {
        return util.handleError(res, error);
    }
    if (Array.isArray(req.body)) {
        await createSubscriptionPlans(req, res);
    } else {
        await createSubscriptionPlan(req, res);
    }
}

const putSubscriptionPlans = async (req, res) => {
    try {
        readSubscriptionPlanRequest(req);
    } catch (error) {
        return util.handleError(res, error);
    }
    if (Array.isArray(req.body)) {
        await updateSubscriptionPlans(req, res);
    } else {
        await updateSubscriptionPlan(req, res);
    }
}

// The plan's own `id` in the request body is what the client wants to become the stored handle.
// A YAML plan's metadata.name arrives as that `id` (mapYamlToSubscriptionPlan), as for APIs,
// applications and key managers.
function normalizePlanHandle(plan) {
    if (!plan) {
        return plan;
    }
    // Handle rule: use the caller-supplied `id` when present; otherwise generate a
    // UUID. The settings UI sends no id on create (so those get a UUID) but always
    // sends it on update (that's how the plan is located), so update never generates.
    plan.handle = (plan.id && String(plan.id).trim()) ? plan.id : crypto.randomUUID();
    return plan;
}

// The Platform API keeps a plan by its handle and takes at most 40 characters, so a new plan's handle is held to that.
// A plan that already has a longer handle keeps it.
const MAX_PLAN_HANDLE_CHARS = 40;

/** Refuses (400) a new plan whose handle the Platform API could not keep. */
function checkNewPlanHandle(plan) {
    const handle = String(plan.handle);
    if ([...handle].length > MAX_PLAN_HANDLE_CHARS) {
        throw new CustomError(400, constants.ERROR_CODE[400], `id must be at most ${MAX_PLAN_HANDLE_CHARS} characters`);
    }
    // "." and ".." are dot segments: URL clients drop them, so /subscription-plans/{id} would address the collection.
    if (/^\.+$/.test(handle)) {
        throw new CustomError(400, constants.ERROR_CODE[400], 'id must not consist only of dots');
    }
}

/**
 * A plan created with `pricing` gets it in the same transaction, so the plan and its pricing are
 * saved together or not at all. Pricing is set only when a plan is created: pricing sent for a plan
 * that already exists is refused (409 PLAN_PRICING_LOCKED), and a plan updated without pricing keeps
 * the pricing it has. With monetization disabled, only the Platform API creates a plan with pricing
 * (409 MONETIZATION_DISABLED otherwise). It runs before the plan's created event is published, which
 * carries the pricing (`plan.pricing`).
 */
async function applyNewPlanPricing(orgId, body, plan, created, userId, t, fromPlatformApi) {
    if (body.pricing === undefined || body.pricing === null) return;
    if (!created) {
        throw Object.assign(new CustomError(409, planPricingService.pricingLockedMessage(plan.handle)),
            { catalogCode: planPricingService.PRICING_LOCKED });
    }
    if (monetizationDisabled() && !fromPlatformApi) {
        throw Object.assign(new CustomError(409,
            'Monetization is disabled for this portal, so paid plans cannot be created. Create a free plan instead.'),
        { catalogCode: MONETIZATION_DISABLED });
    }
    try {
        plan.pricing = await planPricingService.setNewPlanPricing(orgId, plan, body.pricing, t);
    } catch (err) {
        if (err instanceof PricingValidationError) throw new CustomError(400, constants.ERROR_CODE[400], err.message);
        throw err;
    }
}

const createSubscriptionPlan = async (req, res) => {
    // A change the Platform API made is not sent back to it (sharedKeyAuth.madeByPlatformApi).
    const echo = !sharedKeyAuth.madeByPlatformApi(req);
    const orgId = req.orgId;
    const subscriptionPlan = normalizePlanHandle(req.body);
    const userId = util.resolveActor(req);
    logger.info('Creating subscription plan...', {
        orgId
    });

    if (!subscriptionPlan || typeof subscriptionPlan !== "object") {
        return util.sendError(res, 400, "Request body is missing or invalid");
    }

    try {
        checkNewPlanHandle(subscriptionPlan);
        let createdPlanUuid;
        let created;
        await db.withTransaction(async (t) => {
            const subscriptionPlanResponse = await subscriptionPlanDao.create(orgId, subscriptionPlan, userId, t);
            if (subscriptionPlanResponse) {
                createdPlanUuid = subscriptionPlanResponse.uuid;
                await applyNewPlanPricing(orgId, subscriptionPlan, subscriptionPlanResponse, true, userId, t, sharedKeyAuth.madeByPlatformApi(req));
                if (echo) {
                    await subscriptionPlanEvents.publishPlanUpsert(
                        subscriptionPlanEvents.EVENT.CREATED, orgId, subscriptionPlanResponse, t);
                }
                logger.info('Created subscription plan', {
                    orgId
                });
                const audit = await userIdpReferenceDao.buildSingleAuditFields(subscriptionPlanResponse);
                created = new subscriptionPlanDTO(subscriptionPlanResponse, audit);
            } else {
                throw new CustomError(500, constants.ERROR_CODE[500], constants.ERROR_MESSAGE.SUBSCRIPTION_PLAN_CREATE_ERROR);
            }
        });
        res.status(201).send(created);
        logUserAction('SUBSCRIPTION_PLAN_CREATED', req, { orgId, resourceUuid: createdPlanUuid, resourceType: 'subscription_plan' });
    } catch (error) {
        logger.error('subscription plan create error failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
};

const createSubscriptionPlans = async (req, res) => {
    // A change the Platform API made is not sent back to it (sharedKeyAuth.madeByPlatformApi).
    const echo = !sharedKeyAuth.madeByPlatformApi(req);
    try {
        const orgId = req.orgId;
        const subscriptionPlans = req.body;
        const userId = util.resolveActor(req);

        if (!Array.isArray(subscriptionPlans) || subscriptionPlans.length === 0) {
            return util.sendError(res, 400, "Missing or invalid fields in the request payload");
        }

        const createdRecords = [];

        await db.withTransaction(async (t) => {
            for (const plan of subscriptionPlans) {
                normalizePlanHandle(plan);
                checkNewPlanHandle(plan);
                const created = await subscriptionPlanDao.create(orgId, plan, userId, t);
                if (!created) {
                    throw new CustomError(
                        500,
                        constants.ERROR_CODE[500],
                        `Failed to create plan: ${plan.handle || "unknown"}`
                    );
                }
                await applyNewPlanPricing(orgId, plan, created, true, userId, t, sharedKeyAuth.madeByPlatformApi(req));
                if (echo) await subscriptionPlanEvents.publishPlanUpsert(subscriptionPlanEvents.EVENT.CREATED, orgId, created, t);
                createdRecords.push(created);
            }
        });
        const audits = await userIdpReferenceDao.buildListAuditFields(createdRecords);
        const createdPlans = createdRecords.map((created, i) => new subscriptionPlanDTO(created, audits[i]));
        logger.info('Created subscription plans', {
            orgId
        });
        res.status(201).send(createdPlans);
        createdRecords.forEach((created) => logUserAction('SUBSCRIPTION_PLAN_CREATED', req,
            { orgId, resourceUuid: created.uuid, resourceType: 'subscription_plan' }));
    } catch (error) {
        logger.error('subscription plan create error failed', {
            error: error.message,
            stack: error.stack,
            orgId: req.orgId
        });
        util.handleError(res, error);
    }
};

const updateSubscriptionPlan = async (req, res) => {
    // A change the Platform API made is not sent back to it (sharedKeyAuth.madeByPlatformApi).
    const echo = !sharedKeyAuth.madeByPlatformApi(req);
    const orgId = req.orgId;
    logger.info('Updating subscription plan...', {
        orgId
    });
    const subscriptionPlan = normalizePlanHandle(req.body);
    const userId = util.resolveActor(req);

    if (!subscriptionPlan || typeof subscriptionPlan !== "object") {
        return util.sendError(res, 400, "Request body is missing or invalid");
    }

    try {
        let updatedPlanUuid;
        let saved;
        await db.withTransaction(async (t) => {
            await refuseDeprecatedPlanEdit(orgId, subscriptionPlan, !echo, t);
            await refuseSubscribedPlanEdit(orgId, subscriptionPlan, !echo, t);
            const { subscriptionPlanResponse, statusCode, deprecated } =  await subscriptionPlanDao.put(orgId, subscriptionPlan, userId, t, { refuseDeprecated: echo });
            if (deprecated) throw planDeprecatedError(deprecated, 'can\'t be edited');
            if (statusCode === 201) checkNewPlanHandle(subscriptionPlan);
            if (subscriptionPlanResponse) {
                updatedPlanUuid = subscriptionPlanResponse.uuid;
                await applyNewPlanPricing(orgId, subscriptionPlan, subscriptionPlanResponse, statusCode === 201, userId, t, sharedKeyAuth.madeByPlatformApi(req));
                if (echo) {
                    await subscriptionPlanEvents.publishPlanUpsert(
                        statusCode === 201 ? subscriptionPlanEvents.EVENT.CREATED : subscriptionPlanEvents.EVENT.UPDATED,
                        orgId, subscriptionPlanResponse, t);
                }
                const audit = await userIdpReferenceDao.buildSingleAuditFields(subscriptionPlanResponse);
                saved = { statusCode, plan: new subscriptionPlanDTO(subscriptionPlanResponse, audit) };
            } else {
                throw new CustomError(404, constants.ERROR_CODE[404], constants.ERROR_MESSAGE.SUBSCRIPTION_PLAN_NOT_FOUND);
            }
        });
        res.status(saved.statusCode).send(saved.plan);
        logUserAction('SUBSCRIPTION_PLAN_UPDATED', req, { orgId, resourceUuid: updatedPlanUuid, resourceType: 'subscription_plan' });
    } catch (error) {
        logger.error('subscription plan not found failed', {
            error: error.message,
            stack: error.stack,
            orgId: req.orgId
        });
        util.handleError(res, error);
    }
};

const updateSubscriptionPlans = async (req, res) => {
    // A change the Platform API made is not sent back to it (sharedKeyAuth.madeByPlatformApi).
    const echo = !sharedKeyAuth.madeByPlatformApi(req);
    try {
        const orgId = req.orgId;
        const subscriptionPlans = req.body;
        const userId = util.resolveActor(req);

        if (!Array.isArray(subscriptionPlans) || subscriptionPlans.length === 0) {
            return util.sendError(res, 400, "Missing or invalid fields in the request payload");
        }

        const updatedRecords = [];
        let anyCreated = false;

        await db.withTransaction(async (t) => {
            for (const plan of subscriptionPlans) {
                normalizePlanHandle(plan);
                await refuseDeprecatedPlanEdit(orgId, plan, !echo, t);
                await refuseSubscribedPlanEdit(orgId, plan, !echo, t);
                const result = await subscriptionPlanDao.put(orgId, plan, userId, t, { refuseDeprecated: echo });
                if (result?.deprecated) throw planDeprecatedError(result.deprecated, 'can\'t be edited');
                if (result?.statusCode === 201) checkNewPlanHandle(plan);
                if (!result?.subscriptionPlanResponse) {
                    throw new CustomError(
                        500,
                        constants.ERROR_CODE[500],
                        `Failed to upsert plan: ${plan.handle || "unknown"}`
                    );
                }
                await applyNewPlanPricing(orgId, plan, result.subscriptionPlanResponse, result.statusCode === 201, userId, t, sharedKeyAuth.madeByPlatformApi(req));
                if (echo) {
                    await subscriptionPlanEvents.publishPlanUpsert(
                        result.statusCode === 201 ? subscriptionPlanEvents.EVENT.CREATED : subscriptionPlanEvents.EVENT.UPDATED,
                        orgId, result.subscriptionPlanResponse, t);
                }
                updatedRecords.push(result.subscriptionPlanResponse);
                if (result.statusCode === 201) anyCreated = true;
            }
        });
        const audits = await userIdpReferenceDao.buildListAuditFields(updatedRecords);
        const updatedPlans = updatedRecords.map((record, i) => new subscriptionPlanDTO(record, audits[i]));

        res.status(anyCreated ? 201 : 200).send(updatedPlans);
        updatedRecords.forEach((record) => logUserAction('SUBSCRIPTION_PLAN_UPDATED', req,
            { orgId, resourceUuid: record.uuid, resourceType: 'subscription_plan' }));
    } catch (error) {
        logger.error('subscription plan create error failed', {
            error: error.message,
            stack: error.stack,
            orgId: req.orgId
        });
        util.handleError(res, error);
    }
};

const PLAN_DEPRECATED = 'PLAN_DEPRECATED';
const DEPRECATED_PLAN_NOT_ADDED = 'can\'t be added to an API';

/** The refusal (409 PLAN_DEPRECATED) for using a deprecated plan as `action` describes, such as "can't be edited". */
function planDeprecatedError(plan, action) {
    return Object.assign(
        new CustomError(409, `The plan ${plan.display_name || plan.handle} is deprecated and ${action}.`),
        { catalogCode: PLAN_DEPRECATED });
}

/**
 * Refuses (409 PLAN_DEPRECATED) an edit of a deprecated plan, which is kept read-only for its
 * subscriptions. The Platform API's own updates are applied: they never undo the deprecation
 * (subscriptionPlanDao.update leaves deprecated_at as it is).
 */
async function refuseDeprecatedPlanEdit(orgId, plan, fromPlatformApi, t) {
    if (fromPlatformApi || !plan || !plan.handle) return;
    const current = await subscriptionPlanDao.getByName(orgId, plan.handle, t);
    if (subscriptionPlanDao.isDeprecated(current)) throw planDeprecatedError(current, 'can\'t be edited');
}

const PLAN_SUBSCRIBED = 'PLAN_SUBSCRIBED';

/**
 * Refuses (409 PLAN_SUBSCRIBED) an edit of a plan that has subscriptions unless it changes only the
 * description: its subscribers keep the name, conditions and reference they subscribed to. The
 * Platform API's own updates are applied: it locks the same fields on its side.
 */
async function refuseSubscribedPlanEdit(orgId, plan, fromPlatformApi, t) {
    if (fromPlatformApi || !plan || !plan.handle) return;
    const current = await subscriptionPlanDao.getByName(orgId, plan.handle, t);
    if (!current) return;
    const changed = subscriptionPlanDao.changedBeyondDescription(current, plan);
    if (changed.length === 0) return;
    if (await subscriptionPlanDao.countPlanSubscriptions(orgId, current.uuid, t) === 0) return;
    throw Object.assign(new CustomError(409,
        `The plan ${current.display_name || current.handle} has subscriptions, so only its description can be changed.`),
    { catalogCode: PLAN_SUBSCRIBED });
}

/**
 * Refuses (409 PLAN_DEPRECATED) a request that has an API offer a deprecated plan it doesn't offer yet
 * (`plans` as the request lists them, { id }; `offeredHandles`, the handles of the plans the API
 * offers). An API keeps offering a plan deprecated since it was added. A plan that is not found is left
 * to the request, which fails on it.
 */
async function refuseDeprecatedPlansAdded(orgId, plans, offeredHandles) {
    for (const plan of Array.isArray(plans) ? plans : []) {
        if (!plan || !plan.id || offeredHandles.has(plan.id)) continue;
        const found = await subscriptionPlanDao.getByName(orgId, plan.id);
        if (subscriptionPlanDao.isDeprecated(found)) throw planDeprecatedError(found, DEPRECATED_PLAN_NOT_ADDED);
    }
}

const PLAN_IN_USE = 'PLAN_IN_USE';

/** Refuses deleting a plan in use, for example "The plan Gold is in use and can't be deleted. Deprecate it instead." */
function planInUseMessage(name) {
    return `The plan ${name} is in use and can't be deleted. Deprecate it instead.`;
}

/**
 * Deletes a plan, only while nothing uses it: no API offers it and it has no subscriptions (409
 * PLAN_IN_USE otherwise; deprecate such a plan instead). A plan made here is reported with a
 * subscription_plan.deleted event. A request from the Platform API is the undo of a failed publish:
 * it removes the plan it created, and nothing is published, since the Platform API made the request.
 */
const deleteSubscriptionPlan = async (req, res) => {
    const orgId = req.orgId;
    const { planId } = req.params;
    logger.info('Deleting subscription plan...', {
        orgId,
        planId
    });
    try {
        const existing = await subscriptionPlanDao.getByName(orgId, planId);
        if (!existing) {
            throw new CustomError(404, constants.ERROR_CODE[404], constants.ERROR_MESSAGE.SUBSCRIPTION_PLAN_NOT_FOUND);
        }
        const madeByPlatformApi = sharedKeyAuth.madeByPlatformApi(req);
        const { deleted, inUse } = await db.withTransaction(async (t) => {
            const result = await subscriptionPlanDao.deleteUnused(orgId, planId, t);
            if (result.deleted > 0 && !madeByPlatformApi) {
                await subscriptionPlanEvents.publishPlanDeleted(orgId, existing, t);
            }
            return result;
        });
        if (inUse) {
            const name = existing.display_name || existing.handle;
            throw Object.assign(new CustomError(409, madeByPlatformApi
                ? `The plan ${name} is offered by an API or has subscriptions, so it is kept.`
                : planInUseMessage(name)), { catalogCode: PLAN_IN_USE });
        }
        if (deleted === 0) {
            throw new CustomError(404, constants.ERROR_CODE[404], constants.ERROR_MESSAGE.SUBSCRIPTION_PLAN_NOT_FOUND);
        }
        // A deleted plan can no longer be bought: any checkout opened for it meanwhile is ended.
        await endOpenCheckouts(orgId, { planUuid: existing.uuid });
        res.status(204).send();
        logUserAction('SUBSCRIPTION_PLAN_DELETED', req, { orgId, planId, resourceUuid: existing.uuid, resourceType: 'subscription_plan' });
    } catch (error) {
        logger.error('subscription plan delete failed', {
            error: error.message,
            stack: error.stack,
            orgId,
            planId
        });
        util.handleError(res, error);
    }
};

/**
 * Deprecates a plan (POST /subscription-plans/deprecate, with the plan's id in the body: the planId
 * GET and DELETE /subscription-plans/{planId} take). The plan is kept with its conditions, pricing,
 * API offers and subscriptions, which keep working, and it can no longer be edited, subscribed to or
 * newly offered by an API. The deprecation is reported with a subscription_plan.deprecated event, and
 * the Platform API deprecates the plan too. Deprecating a deprecated plan changes nothing and publishes
 * nothing.
 */
const deprecateSubscriptionPlan = async (req, res) => {
    const orgId = req.orgId;
    const planId = typeof req.body?.id === 'string' ? req.body.id.trim() : '';
    logger.info('Deprecating subscription plan...', {
        orgId,
        planId
    });
    try {
        if (!planId) {
            throw new CustomError(400, constants.ERROR_CODE[400], 'id is required: the id of the plan to deprecate');
        }
        const existing = await subscriptionPlanDao.getByName(orgId, planId);
        if (!existing) {
            throw new CustomError(404, constants.ERROR_CODE[404], constants.ERROR_MESSAGE.SUBSCRIPTION_PLAN_NOT_FOUND);
        }
        if (!subscriptionPlanDao.isDeprecated(existing)) {
            // The database must be able to record the deprecation before any checkout is ended: on one
            // not upgraded yet, deprecate answers 503, and the open checkouts are left as they are.
            if (!(await subscriptionPlanDao.deprecatedAtExists(db))) {
                throw new CustomError(503, 'Service Unavailable',
                    'The database has no subscription_plans.deprecated_at column; apply this release\'s database migration steps to deprecate plans.');
            }
            // A deprecated plan can no longer be bought: its open checkouts are ended first, so a
            // billing provider that can't be reached leaves the plan as it was.
            await endOpenCheckouts(orgId, { planUuid: existing.uuid });
            await db.withTransaction(async (t) => {
                const deprecated = await subscriptionPlanDao.deprecate(orgId, existing.uuid, util.resolveActor(req), t);
                if (deprecated && !sharedKeyAuth.madeByPlatformApi(req)) {
                    await subscriptionPlanEvents.publishPlanDeprecated(orgId, existing, t);
                }
            });
        }
        // A checkout started after that sweep, but before the deprecation, would stay payable: the
        // plan's open checkouts are ended again now that none can start. Deprecating the plan again
        // repeats this, so a sweep that fails here can be retried.
        await endCheckoutsOfDeprecatedPlan(orgId, existing.uuid);
        res.status(204).send();
        logUserAction('SUBSCRIPTION_PLAN_DEPRECATED', req, { orgId, planId, resourceUuid: existing.uuid, resourceType: 'subscription_plan' });
    } catch (error) {
        logger.error('subscription plan deprecate failed', {
            error: error.message,
            stack: error.stack,
            orgId,
            planId
        });
        util.handleError(res, error);
    }
};

const getSubscriptionPlan = async (req, res) => {

    const orgId = req.orgId;

    const { planId } = req.params;

    try {
        const subscriptionPlanResponse = await subscriptionPlanDao.getByName(orgId, planId);
        if (subscriptionPlanResponse) {
            const audit = await userIdpReferenceDao.buildSingleAuditFields(subscriptionPlanResponse);
            res.status(200).send(new subscriptionPlanDTO(subscriptionPlanResponse, audit));
        } else {
            throw new CustomError(404, constants.ERROR_CODE[404], constants.ERROR_MESSAGE.SUBSCRIPTION_PLAN_NOT_FOUND);
        }
    } catch (error) {
        logger.error('subscription plan not found failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
};

// Lists subscription plans for an org. With ?name=<exact>, returns an array
// containing the single matching plan (or empty array) — name is unique per
// org. Without it, returns all plans for the org.
const listSubscriptionPlans = async (req, res) => {

    const orgId = req.orgId;
    const { name } = req.query;

    try {
        let plans;
        if (name) {
            const plan = await subscriptionPlanDao.getByName(orgId, name);
            plans = plan ? [plan] : [];
        } else {
            plans = await subscriptionPlanDao.list(orgId);
        }
        const auditList = await userIdpReferenceDao.buildListAuditFields(plans);
        res.status(200).json(util.toPaginatedList(plans.map((plan, i) => new subscriptionPlanDTO(plan, auditList[i])), req));
    } catch (error) {
        logger.error('subscription plan list failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
};

const createLabel = async (req, res) => {

    const orgId = req.orgId;
    const label = req.body;
    if (label && label.id) {
        label.handle = label.id;
    }
    const userId = util.resolveActor(req);
    try {
        const record = await labelDao.create(orgId, label, userId);
        res.status(201).json(new LabelDTO(record));
        logUserAction('LABEL_CREATED', req, { orgId, resourceUuid: record?.uuid, resourceType: 'label' });
    } catch (error) {
        logger.error('label create failed', { error: error.message, stack: error.stack, orgId });
        util.handleError(res, error);
    }
}

const getLabel = async (req, res) => {

    const orgId = req.orgId;
    const { labelId: labelHandle } = req.params;
    try {
        const labelId = await labelDao.getIdByHandle(orgId, labelHandle);
        if (!labelId) {
            return util.sendError(res, 404, 'Not Found', { errors: [{ message: 'Label not found' }] });
        }
        const record = await labelDao.findById(orgId, labelId);
        res.status(200).json(new LabelDTO(record));
    } catch (error) {
        logger.error('label get failed', { error: error.message, stack: error.stack, orgId });
        util.handleError(res, error);
    }
}

const updateLabel = async (req, res) => {

    const orgId = req.orgId;
    const { labelId: labelHandle } = req.params;
    const label = req.body;
    const userId = util.resolveActor(req);
    try {
        const labelId = await labelDao.getIdByHandle(orgId, labelHandle);
        if (!labelId) {
            return util.sendError(res, 404, 'Not Found', { errors: [{ message: 'Label not found' }] });
        }
        const record = await labelDao.updateById(orgId, labelId, label, userId);
        res.status(200).json(new LabelDTO(record));
        logUserAction('LABEL_UPDATED', req, { orgId, resourceUuid: labelId, resourceType: 'label' });
    } catch (error) {
        logger.error('label update failed', { error: error.message, stack: error.stack, orgId });
        util.handleError(res, error);
    }
}

const deleteLabel = async (req, res) => {

    const orgId = req.orgId;
    const { labelId: labelHandle } = req.params;
    try {
        const labelId = await labelDao.getIdByHandle(orgId, labelHandle);
        if (!labelId) {
            return util.sendError(res, 404, 'Not Found', { errors: [{ message: 'Label not found' }] });
        }
        await labelDao.deleteById(orgId, labelId);
        res.status(204).send();
        logUserAction('LABEL_DELETED', req, { orgId, resourceUuid: labelId, resourceType: 'label' });
    } catch (error) {
        logger.error('label delete failed', { error: error.message, stack: error.stack, orgId });
        util.handleError(res, error);
    }
}

const listLabels = async (req, res) => {

    const orgId = req.orgId;
    try {
        const labels = await getOrgLabels(orgId);
        res.status(200).json(util.toPaginatedList(labels, req));
    } catch (error) {
        logger.error('label list failed', { error: error.message, stack: error.stack, orgId });
        util.handleError(res, error);
    }
}

const getOrgLabels = async (orgId) => {

    try {
        const labels = await labelDao.list(orgId);
        return labels.map((label) => new LabelDTO(label));
    } catch (error) {
        logger.error('label update error failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
}

const addView = async (req, res) => {

    const orgId = req.orgId;
    // labels is optional — a view with none is valid, it just surfaces no APIs
    // until labels are attached later. getLabelId() iterates the list, so an
    // absent one has to become [] here rather than reaching the DAO undefined.
    const labels = Array.isArray(req.body.labels) ? req.body.labels : [];
    const userId = util.resolveActor(req);
    if (req.body.id) {
        req.body.handle = req.body.id;
    }
    try {
        let createdViewUuid;
        await db.withTransaction(async (t) => {
            const viewResponse = await viewDao.create(orgId, req.body, userId, t);
            await viewDao.addLabels(orgId, viewResponse.uuid, labels, userId, t);
            createdViewUuid = viewResponse.uuid;
        });
        // Responded to only after the transaction has COMMITTED. Sending from inside
        // the callback is wrong twice over: a client that reads the view back can beat
        // the commit it was just told succeeded (visible on Postgres, where the read
        // takes a different pooled connection and cannot see uncommitted rows), and a
        // COMMIT that then fails leaves the caller holding a 2xx for work that was
        // rolled back. The catch also has to live out here — inside the callback it
        // swallowed the error, so withTransaction saw the callback resolve and
        // committed the partial write instead of rolling it back.
        res.status(201).send({ message: "View added successfully" });
        logUserAction('VIEW_CREATED', req, { orgId, resourceUuid: createdViewUuid, resourceType: 'view' });
    } catch (error) {
        logger.error('view create error failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
}

const updateView = async (req, res) => {

    const orgId = req.orgId;
    const labels = req.body.labels;
    const viewHandle = req.params.viewId;
    const userId = util.resolveActor(req);
    let updatedViewId;
    try {
        await db.withTransaction(async (t) => {

            let viewId = "";
            if (req.body.displayName) {
                let viewResponse = await viewDao.update(orgId, viewHandle, req.body.displayName, userId, t);
                viewId = viewResponse.uuid;
            }
            if (Array.isArray(labels)) {
                viewId = viewId ? viewId : await viewDao.getId(orgId, viewHandle, t);
                await viewDao.replaceLabels(orgId, viewId, labels, userId, t);
            }
            viewId = viewId ? viewId : await viewDao.getId(orgId, viewHandle, t);
            // A handle rename keeps the uuid, so labels, assets and workflows (all
            // view_uuid-keyed) follow the view; only URLs built from the old handle stop
            // resolving, which the settings UI warns about before it sends this. Applied
            // last so the display-name/label writes above still address the view by the
            // handle the caller used. 409 on a collision with another view's handle.
            if (req.body.id && req.body.id !== viewHandle) {
                await viewDao.rename(orgId, viewHandle, req.body.id, userId, t);
            }
            updatedViewId = viewId;
        });
        // After COMMIT, not inside the callback — see the note in addView. This is
        // what the "updates a view" spec's read-back depends on: it GETs the view
        // immediately after this 200, and on Postgres that read runs on a different
        // pooled connection, so a response sent pre-commit can be answered from the
        // pre-update snapshot.
        res.status(200).send(req.body);
        // Fired only after the transaction above has committed and released its
        // connection — see the comment in updateAPIMetadata for why firing this
        // while the connection is still checked out deadlocks against itself.
        logUserAction('VIEW_UPDATED', req, { orgId, viewId: viewHandle, resourceUuid: updatedViewId, resourceType: 'view' });
    } catch (error) {
        logger.error('view update error failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
}

const deleteView = async (req, res) => {

    const orgId = req.orgId;
    const name = req.params.viewId;
    try {
        let viewUuid;
        // Any view may be deleted, including 'default' — the portal resolves its
        // fallback view (viewDao.getFallbackHandle) instead of assuming that handle
        // exists. What is protected is the LAST one: an organization with zero views
        // has no page to serve, and nothing in the UI could create one back without a
        // view-scoped URL to get to.
        //
        // Count and delete inside one transaction so two concurrent deletes cannot both
        // read a count of 2 and leave the organization with none.
        await db.withTransaction(async (t) => {
            // Resolve first, so a handle that doesn't exist answers 404 rather than being
            // pre-empted by the last-view 400 whenever the org happens to hold one view.
            viewUuid = await viewDao.getId(orgId, name, t);
            if (await viewDao.count(orgId, t) <= 1) {
                throw new CustomError(400, constants.ERROR_CODE[400], "The last view cannot be deleted");
            }
            // Takes no explicit handle — its bare db.query joins the ambient
            // transaction opened above (see driver.js's `ambient` wrapper).
            const workflows = await apiWorkflowDao.list(orgId, viewUuid);
            if (workflows.length > 0) {
                throw new CustomError(409, constants.ERROR_MESSAGE.ERR_WORKFLOW_EXIST, "View has API workflows.");
            }
            const viewDelete = await viewDao.delete(orgId, name, t);
            if (viewDelete === 0) {
                throw new NotFoundError("Resource not found to delete");
            }
        });
        logUserAction('VIEW_DELETED', req, { orgId, viewId: name, resourceUuid: viewUuid, resourceType: 'view' });
        res.status(204).send("View Deleted Successfully");
    } catch (error) {
        logger.error('view delete error failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
}

const getView = async (req, res) => {

    const orgId = req.orgId;
    const name = req.params.viewId;
    try {
        const view = await getViewInfo(orgId, name);
        if (view) {
            res.status(200).send(view);
        } else {
            util.sendError(res, 404, `View ${name} not found`);
        }
    } catch (error) {
        logger.error('view retrieve error failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
}

const getViewInfo = async (orgId, name) => {

    const view = await viewDao.get(orgId, name);
    if (view) {
        const audit = await userIdpReferenceDao.buildSingleAuditFields(view);
        return new ViewDTO(view, audit);
    } else {
        return null;
    }
}

const getAllViews = async (req, res) => {

    const orgId = req.orgId;
    try {
        const views = await getViewsFromDB(orgId);
        return res.status(200).json(util.toPaginatedList(views, req));
    } catch (error) {
        logger.error('view retrieve error failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
}

const getViewsFromDB = async (orgId) => {

    const views = await viewDao.list(orgId);
    if (views.length > 0) {
        const auditList = await userIdpReferenceDao.buildListAuditFields(views);
        return views.map((view, i) => new ViewDTO(view, auditList[i]));
    } else {
        return [];
    }
}

/**
 * Reads a content ZIP (kind 'content') or a full API ZIP (kind 'artifact') by the content ZIP
 * entry rules: extracts it once, rejects every entry the rules don't accept in one 400, and reads
 * only the accepted files. Returns the content items and, for an artifact, its metadata file and
 * definition as { fileName, buffer }.
 */
async function readContentZip(zipFile, orgId, apiId, kind) {
    const extractionKey = `${orgId || 'org'}-${apiId || 'api'}-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
    const tempBasePath = path.join('/tmp', 'api-content-upload', extractionKey);
    const extractPath = path.join(tempBasePath, 'extracted');
    const tempZipPath = path.join(tempBasePath, `${extractionKey}.zip`);
    try {
        await fs.mkdir(extractPath, { recursive: true });
        let zipPath = zipFile.path;
        if (!zipPath) {
            if (!zipFile.buffer) {
                throw new ValidationError('Invalid zip input. Missing file path or buffer');
            }
            await fs.writeFile(tempZipPath, zipFile.buffer);
            zipPath = tempZipPath;
        }
        const extracted = await util.unzipDirectory(zipPath, extractPath, { allowEmpty: true });
        const toZipPath = (file) => path.relative(extractPath, file).split(path.sep).join('/');
        const folders = (await fs.readdir(extractPath, { recursive: true, withFileTypes: true }))
            .filter((entry) => entry.isDirectory())
            .map((entry) => toZipPath(path.join(entry.parentPath, entry.name)));
        const { items, metadataPath, definitionPath, agentFiles, rejected } =
            apiContentRules.classifyContentZip(extracted.map(toZipPath), kind, folders);
        if (rejected.length) {
            throw new ValidationError('Content ZIP has entries the portal does not accept',
                rejected.map((entry) => ({ message: `${entry.path}: ${entry.reason}` })));
        }
        const read = (zipEntryPath, encoding) => fs.readFile(path.join(extractPath, ...zipEntryPath.split('/')), encoding);
        const readNamed = async (zipEntryPath) => zipEntryPath
            ? { fileName: path.posix.basename(zipEntryPath), buffer: await read(zipEntryPath) }
            : null;
        const content = [];
        for (const item of items) {
            const encoding = item.type === constants.DOC_TYPES.API_LANDING ? constants.CHARSET_UTF8 : undefined;
            content.push({ fileName: item.fileName, content: await read(item.path, encoding), type: item.type });
        }
        const agentDefinitionFiles = [];
        for (const agentFilePath of agentFiles || []) {
            agentDefinitionFiles.push(await readNamed(agentFilePath));
        }
        return {
            content,
            metadata: await readNamed(metadataPath),
            definition: await readNamed(definitionPath),
            agentFiles: agentDefinitionFiles,
        };
    } finally {
        await fs.rm(tempBasePath, { recursive: true, force: true });
        // Multer may have saved the upload to disk (zipFile.path).
        if (zipFile.path) {
            await fs.rm(zipFile.path, { force: true });
        }
    }
}

async function extractApiContentFromUploadedZip(zipFile, orgId, apiId) {
    if (!zipFile) {
        throw new ValidationError('Missing required file: content');
    }
    const zipFileName = path.basename(String(zipFile.originalname || ''));
    if (!zipFileName.toLowerCase().endsWith('.zip')) {
        throw new ValidationError('content must be a .zip file');
    }
    try {
        const { content } = await readContentZip(zipFile, orgId, apiId, apiContentRules.ZIP_KIND.CONTENT);
        return content;
    } catch (error) {
        if (error instanceof ValidationError) {
            throw error;
        }
        logger.warn('Content ZIP could not be read', { error: error.message, orgId, apiId });
        throw new ValidationError('Invalid zip file');
    }
}

function readAgentDefinitionsFromZip(agentFiles) {
    const files = {};
    for (const [field, names] of Object.entries(apiContentRules.AGENT_ZIP_FILES)) {
        const found = agentFiles.filter((file) => names.includes(String(file.fileName).toLowerCase()));
        if (found.length > 1) {
            throw new ValidationError(`The agent ZIP has more than one file for '${field}'. Keep one of ${names.join(', ')}.`);
        }
        if (found.length) {
            files[field] = found[0];
        }
    }
    return files;
}

async function extractFullApiBundleFromUploadedZip(zipFile, orgId, apiId) {
    if (!zipFile?.buffer) {
        throw new ValidationError("Missing required multipart file field: 'artifact'");
    }

    if (!zipFile.originalname?.toLowerCase().endsWith('.zip')) {
        throw new ValidationError("Invalid artifact file. Expected a .zip file");
    }

    try {
        const { content, metadata, definition, agentFiles } =
            await readContentZip(zipFile, orgId, apiId, apiContentRules.ZIP_KIND.ARTIFACT);
        if (!metadata) {
            throw new ValidationError("Invalid full API zip: missing metadata.yaml, metadata.yml, api.yaml, mcp.yaml or agent.yaml");
        }
        const apiMetadata = parseApiMetadataFromYamlFile(metadata.fileName, metadata.buffer);
        if (apiMetadata.type === constants.API_TYPE.AGENT) {
            return {
                apiMetadata,
                content,
                agentDefinitions: readAgentDefinitionsFromZip(agentFiles),
            };
        }
        const isMcp = apiMetadata.type === constants.API_TYPE.MCP;
        if (!definition) {
            throw new ValidationError(isMcp
                ? "Invalid MCP server zip: missing definition file (definition.yaml/yml/json)"
                : "Invalid full API zip: missing definition file (definition.yaml/yml/json)");
        }

        // An MCP server's contract IS its tools schema (returned as schemaDefinitionFile so the MCP
        // branch stores it under SCHEMA_DEFINITION); every other type carries an OpenAPI/WSDL/SDL
        // definition (returned as apiDefinitionFile). The resolved API type decides which.
        return {
            apiMetadata,
            content,
            ...(isMcp
                ? { schemaDefinitionFile: definition.buffer, schemaDefinitionFileName: definition.fileName }
                : { apiDefinitionFile: definition.buffer, apiDefinitionFileName: definition.fileName }),
        };
    } catch (error) {
        if (error instanceof ValidationError) {
            throw error;
        }
        logger.warn('Artifact ZIP could not be read', { error: error.message, orgId, apiId });
        throw new ValidationError('Invalid artifact zip file');
    }
}

// The text items of an agent list. Other items are never turned into text here: an object can
// throw, and nested lists can expand to a huge string.
function agentTextList(value) {
    if (!Array.isArray(value)) {
        return [];
    }
    return value.filter((item) => typeof item === 'string' && item.trim() !== '').map((item) => item.trim());
}

function mapArtifactYamlToApiMetadata(parsedYaml) {
    if (!parsedYaml || typeof parsedYaml !== 'object') {
        throw new ValidationError('Invalid API YAML content');
    }
    const metadata = parsedYaml.metadata || {};
    const spec = parsedYaml.spec || {};
    const isAgent = parsedYaml.kind === constants.API_TYPE.AGENT;
    if (isAgent && parsedYaml.apiVersion !== constants.AGENT_API_VERSION) {
        throw new ValidationError("Field 'apiVersion' is invalid.");
    }
    if (isAgent && (typeof metadata !== 'object' || typeof spec !== 'object' || Array.isArray(spec))) {
        throw new ValidationError("Field 'spec' is invalid.");
    }
    const apiType = isAgent ? constants.API_TYPE.AGENT : util.resolveApiType(spec.type);
    // A missing status is left out: a create publishes the API, an update keeps its status.
    const apiStatus = spec.status;
    // The agent validator checks status and visibility without echoing the value.
    if (!isAgent && apiStatus !== undefined && !Object.values(constants.API_STATUS).includes(apiStatus)) {
        throw new ValidationError(`Invalid API status '${apiStatus}'. Must be one of: ${Object.values(constants.API_STATUS).join(', ')}.`);
    }
    let agentVisibility;
    if (isAgent) {
        // Any other value is refused by the agent validator, which runs later.
        agentVisibility = typeof spec.agentVisibility === 'string' && spec.agentVisibility.trim()
            ? spec.agentVisibility.toUpperCase()
            : constants.AGENT_VISIBILITY.VISIBLE;
    } else {
        agentVisibility = (spec.agentVisibility || constants.AGENT_VISIBILITY.VISIBLE).toUpperCase();
        if (!Object.values(constants.AGENT_VISIBILITY).includes(agentVisibility)) {
            throw new ValidationError(`Invalid agentVisibility '${spec.agentVisibility}'. Must be one of: ${Object.values(constants.AGENT_VISIBILITY).join(', ')}.`);
        }
    }
    // An agent's lists keep only their text items here; the agent validator refuses any other item.
    const stringList = isAgent ? agentTextList : util.normalizeStringArray;
    const endpoints = spec.endpoints || {};
    const businessInformation = spec.businessInformation || {};

    const subscriptionPlans = stringList(spec.subscriptionPlans)
        .map(planName => ({ id: planName }));

    const mapped = {
        name: spec.displayName,
        version: spec.version,
        description: spec.description,
        referenceId: spec.referenceId,
        handle: metadata.name,
        type: apiType,
        status: apiStatus,
        agentVisibility,
        tags: stringList(spec.tags),
        // Unlike tags (always fully replaced on update — apiMetadata.tags || [] runs
        // unconditionally), labels are add/remove-diffed against the record's current
        // labels, and that diff only runs when `labels` is an array at all — so this
        // must stay `undefined` when the YAML omits `labels` entirely, not `[]`
        // (normalizeStringArray's default), or every YAML/artifact update would compute
        // "remove everything currently attached" even when labels were never mentioned.
        // Matches the JSON apiMetadata field path, where an omitted `labels` key is
        // already `undefined` with no coercion.
        labels: spec.labels !== undefined ? stringList(spec.labels) : undefined,
        owners: {
            businessOwner: businessInformation.businessOwner,
            businessOwnerEmail: businessInformation.businessOwnerEmail,
            technicalOwner: businessInformation.technicalOwner,
            technicalOwnerEmail: businessInformation.technicalOwnerEmail,
        },
        endPoints: {
            sandboxURL: endpoints.sandboxUrl,
            productionURL: endpoints.productionUrl,
        },
        subscriptionPlans,
    };
    if (isAgent) {
        // Non-enumerable so the raw document never reaches metadata_search or a response.
        Object.defineProperty(mapped, 'agentSpec', { value: spec, enumerable: false });
        Object.defineProperty(mapped, 'agentDocumentMetadata', { value: metadata, enumerable: false });
    }
    return mapped;
}

function parseApiMetadataFromYamlFile(fileName, fileBuffer) {
    const allowedMetadataFileNames = new Set([
        'metadata.yaml', 'metadata.yml', 'metadata.json',
        'api.yaml', 'mcp.yaml', 'agent.yaml', 'agent.yml',
    ]);
    if (!allowedMetadataFileNames.has(String(fileName).toLowerCase())) {
        throw new ValidationError("Invalid metadata file name. Expected 'metadata.yaml', 'metadata.yml', 'metadata.json', 'api.yaml', 'mcp.yaml' or 'agent.yaml'");
    }

    let parsedYaml;
    try {
        parsedYaml = yaml.load(fileBuffer.toString(constants.CHARSET_UTF8));
    } catch (e) {
        throw new ValidationError(`Invalid API YAML file: ${e.message}`);
    }

    return mapArtifactYamlToApiMetadata(parsedYaml);
}

/** The API a request saves, as the billing catalog needs it. */
function billingApi(apiUuid, apiMetadata) {
    return { uuid: apiUuid, name: apiMetadata.name, version: apiMetadata.version };
}

/**
 * Creates with the billing provider the paid plans a request enables for the API (`plans` as the
 * request lists them, { id }), before the request saves anything (see billingCatalogService.build).
 * A plan that is not found is left to the request, which fails on it. Throws BillingCatalogError
 * when a plan cannot be sold on the API or the provider fails; resolves to { apiPlans, undo }.
 */
async function buildPaidPlans(orgId, api, plans) {
    const pairs = [];
    const seenPlanUuids = new Set();
    for (const plan of Array.isArray(plans) ? plans : []) {
        const found = plan && plan.id ? await subscriptionPlanDao.getByName(orgId, plan.id) : null;
        // One billing pair per plan, however many times the request lists it.
        if (found && !seenPlanUuids.has(found.uuid)) {
            seenPlanUuids.add(found.uuid);
            pairs.push({ api, planUuid: found.uuid });
        }
    }
    const conn = pairs.length > 0 ? await billingConfigurationDao.getWithSecrets(orgId) : null;
    return billingCatalogService.build(orgId, conn, pairs);
}

/**
 * Takes API plans (billingApiPlanDao rows) off sale with the billing provider, once the change that
 * removed them is saved.
 */
async function takeOffSale(orgId, apiPlans) {
    if (apiPlans.length === 0) return;
    let connector;
    try {
        const conn = await billingConfigurationDao.getWithSecrets(orgId);
        if (!conn) return;
        connector = billingProvider.forConfiguration(conn);
    } catch (error) {
        logger.error('Paid plans could not be taken off sale', { orgId, error: error.message });
        return;
    }
    for (const apiPlan of apiPlans) {
        try {
            await billingCatalogService.retire(orgId, connector, [apiPlan]);
        } catch (_error) {
            // Logged by retire.
        }
    }
}

/**
 * Ends the open checkouts of a plan that is deprecated. The plan is deprecated whatever happens here: a
 * failure is logged, and deprecating the plan again retries it.
 */
async function endCheckoutsOfDeprecatedPlan(orgId, planUuid) {
    try {
        await checkoutService.endOpenCheckoutsFor(orgId, { planUuid });
    } catch (error) {
        logger.warn('Open checkouts of a deprecated plan could not be ended; deprecate it again to retry',
            { orgId, planUuid, error: error.message });
    }
}

/**
 * Ends the open checkouts a change would leave payable, before the change is saved
 * (checkoutService.endOpenCheckoutsFor; `which` is { apiUuid }, { apiUuid, planUuids } or { planUuid }).
 * A checkout Stripe would not end, or Stripe failing, fails the change with 409 and nothing is saved.
 */
async function endOpenCheckouts(orgId, which) {
    try {
        await checkoutService.endOpenCheckoutsFor(orgId, which);
    } catch (error) {
        if (!(error instanceof checkoutService.CheckoutError) && !(error instanceof BillingProviderError)) throw error;
        logger.warn('Open checkouts could not be ended before the change', { orgId, ...which, error: error.message });
        const message = error instanceof checkoutService.CheckoutError ? error.message
            : 'Stripe could not be reached to end a subscriber\'s open checkout, so nothing was changed. '
                + 'Try again in a few minutes.';
        throw new CustomError(409, message);
    }
}

/**
 * The API plans (billing) of plans removed from the API that have no subscriptions to it. A removed plan's
 * subscriptions stay on it, and their billing still reads its API plan, so that one is kept.
 */
async function withoutSubscriptions(orgId, apiId, apiPlans, t) {
    if (apiPlans.length === 0) return apiPlans;
    const counts = await subscriptionPlanDao.countApiSubscriptions(orgId, apiId,
        apiPlans.map((apiPlan) => apiPlan.plan_uuid), t);
    return apiPlans.filter((apiPlan) => !counts.has(apiPlan.plan_uuid));
}

/**
 * The error to answer with: a paid plan that cannot be sold on the API becomes ERR_BILLING_CATALOG
 * (409), which the Platform API turns into its own message. The answer says which plan failed and why.
 */
function billingCatalogFailure(error) {
    if (!(error instanceof billingCatalogService.BillingCatalogError)) return error;
    logger.warn('A paid plan cannot be sold on the API', { reason: error.message });
    return new CustomError(409, constants.ERROR_MESSAGE.ERR_BILLING_CATALOG, error.message);
}

function parseApiMetadataFromYamlRequest(req) {
    const metadataFile = req.files?.metadata?.[0];
    if (!metadataFile?.buffer) {
        throw new ValidationError(
            "Missing required multipart file field: 'metadata'"
        );
    }

    return parseApiMetadataFromYamlFile(metadataFile.originalname, metadataFile.buffer);
}

/*
 * The YAML shorthand `requestCount` as a limit, which sets the plan's request-count condition. It names
 * no window, and the portal has always shown it per minute, so it is a per-minute limit. Undefined when
 * the YAML has no shorthand; `eventCount` has no condition and is not read.
 */
function legacyLimitsFromSpec(spec) {
    const type = (spec.type || '').toLowerCase();
    if (type === 'requestcount' && spec.requestCount != null)
        return [{ limitType: 'REQUEST_COUNT', limitCount: spec.requestCount, timeUnit: 'MINUTE', timeAmount: 1 }];
    return undefined;
}

/**
 * A plan in a YAML file as the JSON body the plan handlers take. `spec.pricing` is the JSON `pricing`
 * shape, so a paid plan from YAML is checked, saved and sent on exactly as one from JSON.
 */
function mapYamlToSubscriptionPlan(item) {
    const { metadata = {}, spec = {} } = item;
    const plan = {
        id: metadata.name,
        displayName: spec.displayName,
        description: spec.description,
        refId: spec.refId,
        conditions: spec.conditions,
        pricing: spec.pricing,
    };
    // Only limits the YAML gives: an empty list would remove the plan's request-count condition.
    const limits = Array.isArray(spec.limits) ? spec.limits : legacyLimitsFromSpec(spec);
    if (limits !== undefined) plan.limits = limits;
    return plan;
}

function parseSubscriptionPlansFromYamlFile(fileBuffer) {
    let parsed;
    try {
        parsed = yaml.load(fileBuffer.toString(constants.CHARSET_UTF8));
    } catch (e) {
        throw new ValidationError(`Invalid subscription plan YAML file: ${e.message}`);
    }

    if (!parsed || typeof parsed !== 'object') {
        throw new ValidationError('Subscription plan YAML file is empty or invalid');
    }

    const kind = parsed.kind;
    if (kind === 'SubscriptionPlan') {
        return [mapYamlToSubscriptionPlan(parsed)];
    } else if (kind === 'SubscriptionPlanList') {
        if (!Array.isArray(parsed.items) || parsed.items.length === 0) {
            throw new ValidationError("SubscriptionPlanList must have a non-empty 'items' array");
        }
        return parsed.items.map(mapYamlToSubscriptionPlan);
    } else {
        throw new ValidationError(
            `Unknown subscription plan YAML kind '${kind}'. Expected 'SubscriptionPlan' or 'SubscriptionPlanList'`
        );
    }
}

function prepareApiDefinitionForStorage(fileName, fileBuffer) {
    const sanitizedFileName = path.basename(String(fileName || ''));
    const extension = path.extname(String(fileName || '')).toLowerCase();
    const fileContent = fileBuffer.toString(constants.CHARSET_UTF8);
    if (!sanitizedFileName) {
        throw new ValidationError('Invalid API definition file name');
    }

    if (extension === '.json') {
        try {
            JSON.parse(fileContent);
        } catch (e) {
            throw new ValidationError(`Invalid API definition JSON file: ${e.message}`);
        }
    } else if (extension === '.yaml' || extension === '.yml') {
        try {
            const parsedDefinition = yaml.load(fileContent);
            if (parsedDefinition === undefined) {
                throw new ValidationError('Invalid API definition YAML file: empty content');
            }
        } catch (e) {
            if (e instanceof ValidationError) {
                throw e;
            }
            throw new ValidationError(`Invalid API definition YAML file: ${e.message}`);
        }
    } else if (extension === '.xml' || extension === '.wsdl') {
        if (!fileContent || fileContent.trim() === '') {
            throw new ValidationError('Invalid API definition XML file: empty content');
        }
    } else {
        throw new ValidationError("Invalid API definition file type. Expected '.json', '.yaml', '.yml', '.xml', or '.wsdl'");
    }

    return {
        apiDefinitionFile: fileBuffer,
        apiDefinitionFileName: sanitizedFileName,
    };
}

function validateSchemaDefinitionFileName(fileName) {
    const sanitizedFileName = path.basename(String(fileName || ''));
    const extension = path.extname(sanitizedFileName).toLowerCase();
    if (extension !== '.json' && extension !== '.yaml' && extension !== '.yml') {
        throw new ValidationError("Invalid schema definition file type. Expected '.json', '.yaml' or '.yml'");
    }
    return sanitizedFileName;
}

function prepareSchemaDefinitionForStorage(fileName, fileBuffer) {
    const sanitizedFileName = validateSchemaDefinitionFileName(fileName);
    const fileContent = fileBuffer.toString(constants.CHARSET_UTF8);
    if (sanitizedFileName.toLowerCase().endsWith('.json')) {
        try {
            JSON.parse(fileContent);
        } catch (e) {
            throw new ValidationError(`Invalid schema definition JSON file: ${e.message}`);
        }
    } else {
        try {
            const parsedDefinition = yaml.load(fileContent);
            if (parsedDefinition === undefined) {
                throw new ValidationError('Invalid schema definition YAML file: empty content');
            }
        } catch (e) {
            if (e instanceof ValidationError) {
                throw e;
            }
            throw new ValidationError(`Invalid schema definition YAML file: ${e.message}`);
        }
    }

    return {
        schemaDefinitionFile: fileBuffer,
        schemaDefinitionFileName: sanitizedFileName,
    };
}

module.exports = {
    createAPIMetadata,
    getAPIMetadata,
    getAllAPIMetadata,
    updateAPIMetadata,
    deleteAPIMetadata,
    createAPIContent,
    updateAPIContent,
    getAPIFile,
    getAPIDocTypes,
    deleteAPIFile,
    extractApiContentFromUploadedZip,
    getMetadataListFromDB,
    getMetadataFromDB,
    addSubscriptionPlans,
    putSubscriptionPlans,
    deleteSubscriptionPlan,
    deprecateSubscriptionPlan,
    getSubscriptionPlan,
    listSubscriptionPlans,
    createLabel,
    getLabel,
    listLabels,
    deleteLabel,
    getOrgLabels,
    updateLabel,
    addView,
    updateView,
    deleteView,
    getView,
    getAllViews,
    getViewsFromDB,
    getViewInfo,
    parseApiMetadataFromYamlFile,
    prepareApiDefinitionForStorage,
};
