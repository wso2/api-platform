/*
 * Copyright (c) 2024, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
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
/* eslint-disable no-undef */
const { CustomError, ValidationError } = require('../utils/errors/customErrors');
const orgDao = require('../dao/organizationDao');
const orgContext = require('../utils/orgContext');
const userIdpReferenceDao = require('../dao/userIdpReferenceDao');
const appDao = require('../dao/applicationDao');
const labelDao = require('../dao/labelDao');
const viewDao = require('../dao/viewDao');
const subscriptionPlanDao = require('../dao/subscriptionPlanDao');
const util = require('../utils/util');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');
const logger = require('../config/logger');
const { setAccessErrorCode } = require('../utils/accessErrorCode');
const { logUserAction } = require('../middlewares/auditLogger');
const constants = require('../utils/constants');
const db = require('../db/driver');
const { ApplicationDTO } = require('../dto/applicationDto');
const { config } = require('../config/configLoader');
const yaml = require('../utils/yaml');
const kmDao = require('../dao/keyManagerDao');

function mapYamlToOrganization(parsed) {
    const { metadata = {}, spec = {} } = parsed;
    return {
        handle: metadata.name,
        displayName: spec.displayName,
        idpRefId: spec.idpRefId,
        cpRefId: spec.cpRefId,
        businessOwner: spec.businessOwner,
        businessOwnerContact: spec.businessOwnerContact,
        businessOwnerEmail: spec.businessOwnerEmail,
        configuration: spec.configuration || null,
        labels: spec.labels || null,
        views: spec.views || null,
    };
}

function parseOrganizationFromYamlFile(fileBuffer) {
    let parsed;
    try {
        parsed = yaml.load(fileBuffer.toString(constants.CHARSET_UTF8));
    } catch (e) {
        throw new ValidationError(`Invalid organization YAML file: ${e.message}`);
    }
    if (!parsed || typeof parsed !== 'object') {
        throw new ValidationError('Organization YAML file is empty or invalid');
    }
    if (parsed.kind !== 'Organization') {
        throw new ValidationError(
            `Unknown organization YAML kind '${parsed.kind}'. Expected 'Organization'`
        );
    }
    const { spec = {} } = parsed;
    if (spec.labels !== undefined && spec.labels !== null) {
        if (!Array.isArray(spec.labels) || spec.labels.some(l => typeof l !== 'object' || !l.id)) {
            throw new ValidationError("Invalid organization YAML: 'spec.labels' must be an array of objects with an 'id' field");
        }
    }
    if (spec.views !== undefined && spec.views !== null) {
        if (!Array.isArray(spec.views) || spec.views.some(v => typeof v !== 'object' || typeof v.id !== 'string' || !v.id.trim())) {
            throw new ValidationError("Invalid organization YAML: 'spec.views' must be an array of objects with a non-empty 'id' field");
        }
    }
    const organization = mapYamlToOrganization(parsed);
    // Required-field validation for the YAML upload path. The OpenAPI validator only
    // checks that the multipart file field is present; it cannot inspect the file's
    // contents, so the required fields from OrganizationCreate/UpdateRequest are
    // enforced here. Keep this list in sync with those spec schemas.
    const requiredFields = ['displayName', 'handle', 'idpRefId'];
    const missingFields = requiredFields.filter((field) => !organization[field]);
    if (missingFields.length > 0) {
        throw new ValidationError(
            `Invalid organization YAML: missing required field(s): ${missingFields.join(', ')}`
        );
    }
    return organization;
}

const createOrganization = async (req, res) => {
    if (req.files?.organization?.[0]) {
        try {
            req.body = parseOrganizationFromYamlFile(req.files.organization[0].buffer);
        } catch (error) {
            return util.handleError(res, error);
        }
    }
    logger.info('Initiate organization creation...');

    const payload = req.body;
    if (payload.id) {
        payload.handle = payload.id;
    }
    payload.configuration = payload.configuration || {};
    const userId = util.resolveActor(req);
    payload.createdBy = userId;

    let organization = "";
    try {
        await db.withTransaction(async (t) => {
            organization = await orgDao.create(payload, t);
            const orgId = organization.uuid;
            logger.info('Organization created successfully', {
                orgId,
                orgName: organization.display_name
            });

            // Labels: use YAML-defined if provided, else fall back to default
            const labelDefs = payload.labels?.length
                ? payload.labels
                : [{ id: 'default', displayName: 'default' }];

            const createdLabels = await labelDao.createMany(orgId, labelDefs.map(l => ({ ...l, handle: l.id })), userId, t);
            logger.info('Labels created successfully', { orgId });

            // Build handle→UUID map for view→label linking
            const labelMap = {};
            createdLabels.forEach(l => { labelMap[l.handle] = l.uuid; });

            // Views: use YAML-defined if provided, else fall back to default
            if (payload.views?.length) {
                for (const viewDef of payload.views) {
                    if (!viewDef.id || typeof viewDef.id !== 'string') {
                        throw new ValidationError(
                            "Invalid organization payload: each entry in 'views' must have a non-empty 'id'"
                        );
                    }
                }
            }
            const viewDefs = (payload.views?.length
                ? payload.views
                : [{ id: 'default', displayName: 'default', labels: [labelDefs[0].id] }]
            ).map(v => ({ ...v, handle: v.id }));

            for (const viewDef of viewDefs) {
                const viewResponse = await viewDao.create(orgId, viewDef, userId, t);
                const viewId = viewResponse.uuid;
                for (const lName of (viewDef.labels || [])) {
                    const labelId = labelMap[lName];
                    if (!labelId) {
                        throw new ValidationError(
                            `Invalid organization YAML: view '${viewDef.id}' references unknown label '${lName}'`
                        );
                    }
                    await labelDao.addToView(orgId, labelId, viewId, userId, t);
                }
            }
            logger.info('Views created successfully', { orgId });

            //store default subscription plans
            if (config.organization.autoCreateSubscriptionPlans) {
                await subscriptionPlanDao.createMany(orgId, constants.DEFAULT_SUBSCRIPTION_PLANS, userId, t);
            }
            logger.info('Default subscription plans created successfully', {
                orgId
            });

        });

        let orgAudit;
        try {
            orgAudit = await userIdpReferenceDao.buildSingleAuditFields(organization);
        } catch (auditError) {
            logger.error('Audit field resolution failed after organization creation', {
                error: auditError.message,
                orgId: organization.handle
            });
            orgAudit = { createdAt: organization.created_at, updatedAt: organization.updated_at };
        }
        const orgCreationResponse = {
            id: organization.handle,
            displayName: organization.display_name,
            businessOwner: organization.business_owner,
            businessOwnerContact: organization.business_owner_contact,
            businessOwnerEmail: organization.business_owner_email,
            idpRefId: organization.idp_ref_id,
            cpRefId: organization.cp_ref_id,
            configuration: organization.configuration,
            ...orgAudit,
        };
        logger.info('Organization creation flow completed successfully', {
            orgId: orgCreationResponse.id,
            orgName: orgCreationResponse.displayName,
        });
        logUserAction('ORG_CREATED', req, {
            orgId: orgCreationResponse.id,
            orgName: orgCreationResponse.displayName,
            resourceUuid: organization.uuid,
            resourceType: 'organization',
            orgUuid: organization.uuid,
        });
        res.status(201).send(orgCreationResponse);
    } catch (error) {
        logger.error('Organization creation failed', {
            error: error.message,
            stack: error.stack
        });
        util.handleError(res, error);
    }
};

const getOrganizations = async (req, res) => {
    try {
        const orgList = await getAllOrganizations();
        res.status(200).json(util.toPaginatedList(orgList, req));
    } catch (error) {
        util.handleError(res, error);
    }
};

const getAllOrganizations = async () => {
    const organizations = await orgDao.list();
    const orgList = [];
    if (organizations.length > 0) {
        const auditList = await userIdpReferenceDao.buildListAuditFields(organizations);
        organizations.forEach((organization, i) => {
            orgList.push({
                displayName: organization.display_name,
                id: organization.handle,
                businessOwner: organization.business_owner,
                businessOwnerContact: organization.business_owner_contact,
                businessOwnerEmail: organization.business_owner_email,
                idpRefId: organization.idp_ref_id,
                cpRefId: organization.cp_ref_id,
                configuration: organization.configuration,
                ...auditList[i],
            });
        });
    }
    return orgList;
}

const updateOrganization = async (req, res) => {
    const orgId = req.params.orgId;
    if (req.files?.organization?.[0]) {
        try {
            req.body = parseOrganizationFromYamlFile(req.files.organization[0].buffer);
        } catch (error) {
            return util.handleError(res, error);
        }
    }
    // The field names only: the values include the business owner's contact details.
    logger.info('Initiate update organization...', {
        orgId,
        fields: Object.keys(req.body || {})
    });
    try {
        // Only this instance's own organization is updatable, whatever else the
        // shared database holds — in multi-organization mode, only the caller's own.
        const targetOrgUuid = await orgContext.requireCallerOrg(orgId, req.orgId);

        const payload = req.body;
        if (payload.id) {
            payload.handle = payload.id;
        }
        payload.orgId = orgId;
        const userId = util.resolveActor(req);
        payload.updatedBy = userId;

        // The handle and idp_ref_id are what tie this organization to
        // organization.handle in config: the page routes match URLs against that
        // handle and authResolver matches token organization claims against this row.
        // Renaming either here would leave the running instance pointing at an
        // organization it can no longer find — every page 404ing and every login
        // 403ing until an operator edits config to match. Reject instead.
        //
        // In multi-organization mode the same holds for every organization, not just the
        // configured one: page URLs resolve by handle and token claims by idp_ref_id,
        // so both stay fixed to the target row's current values.
        const targetOrg = orgContext.isMultiOrganizationEnabled() ? await orgDao.getByUuid(targetOrgUuid) : null;
        const currentHandle = targetOrg ? targetOrg.handle : orgContext.getHandle();
        if (payload.handle !== undefined && String(payload.handle).toLowerCase() !== currentHandle) {
            return util.sendError(res, 400, targetOrg
                ? `The organization handle cannot be changed; it is fixed to '${currentHandle}'.`
                : `The organization handle cannot be changed; it is fixed to '${currentHandle}' by this ` +
                    "portal's organization.handle configuration.");
        }
        // idp_ref_id stays config-owned rather than immutable: auth.idp_org_id is
        // re-applied by the startup seeder (seederService.reconcileIdpOrgId), so a
        // write accepted here would be silently reverted on the next restart. Keeping
        // config the single writer also means the value cannot drift between the file an
        // operator reads and the row incoming token claims are matched against.
        if (payload.idpRefId !== undefined) {
            const existingIdpRefId = targetOrg ? targetOrg.idp_ref_id : (await orgDao.getByHandle(currentHandle)).idp_ref_id;
            if (payload.idpRefId !== existingIdpRefId) {
                // Only the configured organization's value comes from auth.idp_org_id; a
                // provisioned one's is the IDP organization claim it was created from.
                const provisioned = targetOrg && targetOrg.uuid !== await orgContext.getOrgUuid();
                return util.sendError(res, 400,
                    'The organization IDP reference cannot be changed through this API; it is what ' +
                    'incoming tokens are matched against and is ' + (provisioned
                        ? 'the IDP organization claim this organization was provisioned from.'
                        : "set by this portal's auth.idp_org_id configuration."));
            }
        }

        let updatedOrg;
        await db.withTransaction(async (t) => {
            const existingOrg = await orgDao.get(orgId, t);
            const resolvedOrgId = existingOrg.uuid;
            [, updatedOrg] = await orgDao.update(payload, t);
            logger.info('Organization update successful', { orgId });

            // Labels upsert — only if present in payload
            if (payload.labels?.length) {
                for (const label of payload.labels) {
                    await labelDao.update(resolvedOrgId, { ...label, handle: label.id }, userId, t);
                }
                logger.info('Labels upserted successfully', { orgId });
            }

            // Views upsert — only if present in payload
            if (payload.views?.length) {
                for (const viewDef of payload.views) {
                    if (!viewDef.id || typeof viewDef.id !== 'string') {
                        throw new ValidationError(
                            "Invalid organization payload: each entry in 'views' must have a non-empty 'id'"
                        );
                    }
                    const view = await viewDao.update(resolvedOrgId, viewDef.id, viewDef.displayName, userId, t);
                    if (Array.isArray(viewDef.labels)) {
                        await viewDao.replaceLabels(resolvedOrgId, view.uuid, viewDef.labels, userId, t);
                    }
                }
                logger.info('Views upserted successfully', { orgId });
            }
        });

        let updatedOrgAudit;
        try {
            updatedOrgAudit = await userIdpReferenceDao.buildSingleAuditFields(updatedOrg[0]);
        } catch (auditError) {
            logger.error('Audit field resolution failed after organization update', {
                error: auditError.message,
                orgId
            });
            updatedOrgAudit = { createdAt: updatedOrg[0].created_at, updatedAt: updatedOrg[0].updated_at };
        }
        res.status(200).json({
            id: updatedOrg[0].handle,
            displayName: updatedOrg[0].display_name,
            businessOwner: updatedOrg[0].business_owner,
            businessOwnerContact: updatedOrg[0].business_owner_contact,
            businessOwnerEmail: updatedOrg[0].business_owner_email,
            idpRefId: updatedOrg[0].idp_ref_id,
            cpRefId: updatedOrg[0].cp_ref_id,
            configuration: updatedOrg[0].configuration,
            ...updatedOrgAudit,
        });
    } catch (error) {
        logger.error('Organization update failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
};

const deleteOrganization = async (req, res) => {
    const orgId = req.params.orgId;
    logger.info('Initiate delete organization...', {
        orgId
    });
    try {
        // Resolved before delete: audit.org_uuid has ON DELETE CASCADE, so once the
        // org is gone this uuid can no longer satisfy that FK — the ORG_DELETED audit
        // insert below will be dropped (caught, logged, non-fatal), same limitation
        // platform-api's own audit table has for its own org-delete cascade.
        const orgUuid = await orgDao.getId(orgId);
        // Billing is removed first.
        if (orgUuid) {
            const billingConfiguration = require('./billing/billingConfigurationService');
            try {
                await billingConfiguration.removeBilling(orgUuid);
            } catch (error) {
                if (error instanceof billingConfiguration.SubscriptionsActiveError) {
                    throw new CustomError(409, 'Conflict', 'The organization has active paid subscriptions, so it '
                        + 'can\'t be deleted until they have ended.');
                }
                if (error instanceof billingConfiguration.RemovalStepError) {
                    throw new CustomError(error.retryable ? 502 : 400, 'Billing removal failed', error.message);
                }
                throw error;
            }
        }
        const deletedRowsCount = await db.withTransaction((t) => orgDao.delete(orgId, t));
        if (deletedRowsCount > 0) {
            logger.info('Organization deletion successful', {
                orgId
            });
            logUserAction('ORG_DELETED', req, { orgId, resourceUuid: orgUuid, resourceType: 'organization', orgUuid });
            res.status(204).send();
        } else {
            throw new CustomError(404, "Records Not Found", 'Organization not found');
        }
    } catch (error) {
        logger.error('Organization deletion failed', {
            error: error.message,
            stack: error.stack,
            orgId
        });
        util.handleError(res, error);
    }
};

const createContent = async (filePath, fileName, fileContent, fileType, orgId, viewName, userId, t) => {
    let content;
    // eslint-disable-next-line no-useless-catch
    try {
        if (fileName != null && !fileName.startsWith('.')) {
            content = await orgDao.createContent({
                fileType: fileType,
                fileName: fileName,
                fileContent: fileContent,
                filePath: filePath,
                orgId: orgId,
                viewName: viewName,
                createdBy: userId
            }, t);
        }
    } catch (error) {
        throw error;
    }
    return content;
};

const getOrgContent = async (orgId, viewName, fileType, fileName, filePath) => {

    return await orgDao.getContent({
        orgId: orgId,
        viewName: viewName,
        fileType: fileType,
        fileName: fileName,
        filePath: filePath
    });
};

function checkAdditionalValues(additionalValues) {

    let defaultConfigs = ["application_access_token_expiry_time", "user_access_token_expiry_time", "id_token_expiry_time", "refresh_token_expiry_time"];
    const props = additionalValues;
    for (const key in additionalValues) {
        if (defaultConfigs.includes(key)) {
            props[key] = parseInt(additionalValues[key]);
        }
    }
    return props;

}

const getApplicationKeyMap = async (orgId, appId, userId) => {

    const appIDResponse = await appDao.get(orgId, appId, userId);
    if (!appIDResponse) {
        throw new CustomError(404, "Records Not Found", 'Application not found');
    }
    const appKeyMappings = await appDao.getKeyMapping(orgId, appId);
    if (appKeyMappings) {
        const appMappingDTO = new ApplicationDTO(appKeyMappings);
        return appMappingDTO;
    } else {
        const application = await appDao.get(orgId, appId, userId);
        return new ApplicationDTO(application);
    }

}

const applyTheme = async (req, res) => {
    const orgId = req.orgId;
    const viewName = req.params.viewId;
    const zipFile = req.files?.file?.[0] ?? req.file;
    const userId = util.resolveActor(req);
    const extractPath = path.join(require('os').tmpdir(), `theme-extract-${crypto.randomUUID()}`);
    let tempZipPath;
    try {
        if (!zipFile) {
            throw new CustomError(400, 'Bad Request', 'Missing required zip file');
        }
        const maxUploadBytes = config.uploads?.maxBytes || 10485760;
        if (zipFile.size > maxUploadBytes) {
            throw new CustomError(413, 'Payload Too Large', 'Uploaded file exceeds the maximum allowed size.');
        }
        let zipPath = zipFile.path;
        if (!zipPath && zipFile.buffer) {
            tempZipPath = path.join(require('os').tmpdir(), `org-content-${orgId}-${Date.now()}.zip`);
            fs.writeFileSync(tempZipPath, zipFile.buffer);
            zipPath = tempZipPath;
        }
        await util.unzipDirectory(zipPath, extractPath);
        const files = await util.readFilesInDirectory(extractPath, orgId, req.protocol, req.get('host'), viewName);
        if (files.length === 0) {
            throw new CustomError(400, 'Bad Request',
                'The uploaded archive contains no theme files. Check that the zip has the theme '
                + 'directory at its root, and that it holds .hbs/.css/image files.');
        }
        await db.withTransaction(async (t) => {
            await orgDao.deleteThemeContent(orgId, viewName, t);
            for (const { filePath, fileName, fileContent, fileType } of files) {
                await createContent(filePath, fileName, fileContent, fileType, orgId, viewName, userId, t);
            }
        });
        fs.rmSync(extractPath, { recursive: true, force: true });
        if (tempZipPath) fs.rmSync(tempZipPath, { force: true });
        const organization = await orgDao.getByUuid(orgId);
        res.status(200).json({ id: organization.handle, fileName: zipFile.originalname });
        logUserAction('THEME_APPLIED', req, { orgId, viewId: viewName, fileName: zipFile.originalname, resourceUuid: orgId, resourceType: 'theme' });
    } catch (error) {
        logger.error('Apply theme failed', { error: error.message, stack: error.stack, orgId, viewName });
        // A 4xx here is the uploaded archive itself: empty, too large, or a template the theme check refused.
        if (error.statusCode >= 400 && error.statusCode < 500) setAccessErrorCode(res, 'THEME_INVALID');
        fs.rmSync(extractPath, { recursive: true, force: true });
        if (tempZipPath) fs.rmSync(tempZipPath, { force: true });
        util.handleError(res, error);
    }
};

const resetTheme = async (req, res) => {
    const orgId = req.orgId;
    const viewName = req.params.viewId;
    try {
        await orgDao.deleteThemeContent(orgId, viewName);
        res.status(204).send();
        logUserAction('THEME_RESET', req, { orgId, viewId: viewName, resourceUuid: orgId, resourceType: 'theme' });
    } catch (error) {
        logger.error('Reset theme failed', { error: error.message, stack: error.stack, orgId, viewName });
        util.handleError(res, error);
    }
};

// Bundles the view's theme assets into a ZIP for download. If the view has a custom theme,
// its stored assets are exported; otherwise the built-in default theme is bundled from disk
// (src/defaultContent) so a theme is always downloadable. The archive is wrapped in a
// top-level folder named after the view so it round-trips back through applyTheme (which
// strips the first path segment when re-importing).
const exportTheme = async (req, res) => {
    const orgId = req.orgId;
    const viewName = req.params.viewId;
    try {
        const rows = [];
        for (const fileType of constants.THEME_FILE_TYPES) {
            const content = await orgDao.getContent({ orgId, viewName, fileType });
            if (Array.isArray(content)) {
                rows.push(...content);
            } else if (content) {
                rows.push(content);
            }
        }
        const wrapper = viewName || 'theme';
        let entries;
        if (rows.length > 0) {
            entries = rows.map((row) => {
                const dir = row.file_path && row.file_path !== '/'
                    ? row.file_path.replace(/^\/+/, '').replace(/\/+$/, '')
                    : '';
                const zipPath = [wrapper, dir, row.file_name].filter(Boolean).join('/');
                return { path: zipPath, content: row.file_content };
            });
        } else {
            // No custom theme — bundle the built-in default theme from disk.
            const defaultRoot = path.join(process.cwd(), 'src', 'defaultContent');
            const files = util.readDirTree(defaultRoot);
            if (files.length === 0) {
                throw new CustomError(404, 'Not Found', 'No theme content available to download.');
            }
            entries = files.map((f) => ({ path: `${wrapper}/${f.relativePath}`, content: f.content }));
        }
        const zipBuffer = util.createZipBuffer(entries);
        res.setHeader(constants.MIME_TYPES.CONTENT_DISPOSITION,
            `attachment; filename="theme-${wrapper}.zip"`);
        res.setHeader(constants.MIME_TYPES.CONYEMT_TYPE, 'application/zip');
        res.status(200).send(zipBuffer);
    } catch (error) {
        logger.error('Export theme failed', { error: error.message, stack: error.stack, orgId, viewName });
        util.handleError(res, error);
    }
};

module.exports = {
    createOrganization,
    updateOrganization,
    deleteOrganization,
    getOrgContent,
    applyTheme,
    resetTheme,
    exportTheme,
    getOrganizations,
    getAllOrganizations,
    getApplicationKeyMap,
    checkAdditionalValues
};
