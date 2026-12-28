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
 * Page controllers for agents: listing, agent page and docs. Markdown is rendered by
 * renderPublisherMarkdown, as for APIs; the portal never fetches an agent URL.
 */

const constants = require('../utils/constants');
const util = require('../utils/util');
const logger = require('../config/logger');
const { logUserAction } = require('../middlewares/auditLogger');
const orgDao = require('../dao/organizationDao');
const apiDao = require('../dao/apiDao');
const apiFileDao = require('../dao/apiFileDao');
const subDao = require('../dao/subscriptionDao');
const planPresentation = require('../services/billing/planPresentation');
const apiMetadataService = require('../services/apiMetadataService');
const viewDao = require('../dao/viewDao');
const orgContext = require('../utils/orgContext');
const { buildAgentViewModel, kindBadges, parseDefinition, protocolsOf } = require('./agentViewModel');
const { replaceEndpointParams } = require('./apiContentController');
const { SPEC_VERSION, nameSlug, ardIdentifier, ardEntry } = require('./agentCatalog');
const { config } = require('../config/configLoader');
const { renderPublisherMarkdown } = require('../utils/publisherContent');
const fs = require('fs');
const sampleAgentLoader = require('../utils/sampleAgentLoader');
const yaml = require('../utils/yaml');

const AGENT = constants.API_TYPE.AGENT;
const KIND_FILTERS = new Set(['A2A', 'REST', 'EVENT', 'LOCAL']);
const TYPE_OPTIONS = [['A2A', 'A2A'], ['REST', 'REST'], ['EVENT', 'Events'], ['LOCAL', 'Run it yourself']];
const DEFINITION_DOC_TYPES = new Set([
    constants.DOC_TYPES.API_DEFINITION, constants.DOC_TYPES.AGENT_CARD,
    constants.DOC_TYPES.AGENT_EVENT_DEFINITION, constants.DOC_TYPES.AGENT_LOCAL_DEFINITION,
]);

const viewBaseUrl = (orgName, viewName) => `${constants.ROUTE.BASE_PATH}/${orgName}${constants.ROUTE.VIEWS_PATH}${viewName}`;

function profileOf(req) {
    if (!req.user) {
        return null;
    }
    return {
        imageURL: req.user.imageURL,
        firstName: req.user.firstName,
        lastName: req.user.lastName,
        email: req.user.email,
        isAdmin: req.user.isAdmin && !req.foreignOrgSession,
    };
}

function pageError(next, error) {
    if (Number(error?.statusCode) === 401) {
        return next(Object.assign(new Error(constants.ERROR_MESSAGE.COMMON_AUTH_ERROR_MESSAGE), { status: 401 }));
    }
    error.status = error.status || util.pageErrorStatus(error);
    return next(error);
}

const notFound = () => Object.assign(new Error('Agent not found'), { status: 404 });

function toCard(api) {
    const agent = api.agent || {};
    const skills = [...(agent.skills || []), ...(api.agentCardSkills || [])];
    return {
        ...api,
        badges: kindBadges(agent),
        kinds: kindBadges(agent).map((badge) => badge.key),
        protocols: protocolsOf(agent),
        skillNames: skills.map((skill) => skill?.name).filter(Boolean),
        skillTexts: skills.flatMap((skill) => [skill?.name, skill?.description, ...(skill?.tags || [])])
            .filter((text) => typeof text === 'string' && text),
    };
}

async function loadDefinitions(orgId, apiId) {
    const rows = await apiFileDao.listAgentDefinitions(orgId, apiId);
    return Object.fromEntries(rows.map((row) => [row.type, { type: row.type, content: row.file_content }]));
}

async function resolveAgent(orgId, handle, viewName) {
    const apiId = await apiDao.getIdInView(orgId, handle, viewName, { type: AGENT });
    if (!apiId) {
        throw notFound();
    }
    const metadata = JSON.parse(JSON.stringify(await apiMetadataService.getMetadataFromDB(orgId, apiId)));
    const definitions = await loadDefinitions(orgId, apiId);
    return { apiId, metadata, definitions, viewModel: buildAgentViewModel(metadata, definitions) };
}

async function listAgents(orgId, viewName) {
    // Tags are filtered in memory (filterListing), within the agents this view lists.
    const list = await apiMetadataService.getMetadataListFromDB(orgId, undefined, undefined, null, null, viewName,
        { include: AGENT });
    // toCard reads the card's skills before the copy drops them (they are not part of the REST view).
    return JSON.parse(JSON.stringify(list.map(toCard)));
}

const isHidden = (agent) => agent?.agentVisibility === constants.AGENT_VISIBILITY.HIDDEN;
const aiReadable = async (orgId, viewName) => !(await util.isAiDisabledForPortal(orgId, viewName));

const hasDetails = (view) => Boolean(view.models?.length || view.agentId);

const docSlug = (name) => (typeof name === 'string' && name.endsWith('.md') ? name.slice(0, -3) : name);

function docLinks(entries, linkBase) {
    return entries.map(({ type, name }) => ({
        type, name, url: `${linkBase}/docs/${encodeURIComponent(type)}/${encodeURIComponent(docSlug(name))}`,
    }));
}

function docNav(docs) {
    const byType = new Map();
    for (const doc of docs) {
        if (!byType.has(doc.type)) byType.set(doc.type, []);
        byType.get(doc.type).push(doc.name);
    }
    return [...byType].map(([type, names]) => ({ type, names }));
}

// The docs page's SPECIFICATION entries, one per stored definition file.
const SPEC_KINDS = [
    { key: 'agent-card', label: 'A2A · Agent Card', file: 'agent-card.json', docType: constants.DOC_TYPES.AGENT_CARD },
    { key: 'openapi', label: 'REST · OpenAPI', file: 'openapi.yaml', docType: constants.DOC_TYPES.API_DEFINITION },
    { key: 'asyncapi', label: 'Events · AsyncAPI', file: 'asyncapi.yaml', docType: constants.DOC_TYPES.AGENT_EVENT_DEFINITION },
    { key: 'run-it-yourself', label: 'Run it yourself · Setup guide', file: 'run-locally.md',
        docType: constants.DOC_TYPES.AGENT_LOCAL_DEFINITION },
];
const SPEC_PATH = 'specification';

function specSources(viewModel) {
    const sources = {};
    for (const tab of viewModel.tabs || []) {
        if (tab.isA2A && tab.rawDefinition) sources['agent-card'] = tab.rawDefinition.text;
        if (tab.isRest && tab.rawDefinition) sources.openapi = tab.rawDefinition.text;
        if (tab.isEvent && tab.events?.rawText) sources.asyncapi = tab.events.rawText;
        if (tab.isLocal && tab.localHtml) sources['run-it-yourself'] = tab.localHtml;
    }
    return sources;
}

const fileNameOf = (kind, text) => (/\.yaml$/.test(kind.file) && /^\s*\{/.test(text)
    ? kind.file.replace(/\.yaml$/, '.json') : kind.file);

function specEntries(viewModel, agentUrl, withDownload) {
    const sources = specSources(viewModel);
    return SPEC_KINDS.filter((kind) => sources[kind.key]).map((kind) => ({
        key: kind.key,
        label: kind.label,
        file: fileNameOf(kind, sources[kind.key]),
        url: `${agentUrl}/docs/${SPEC_PATH}/${kind.key}`,
        downloadUrl: withDownload ? `${agentUrl}/docs/${SPEC_PATH}/${kind.key}/download` : null,
    }));
}

// The file behind a Download button: what the docs page shows, as a file. As for an API's
// specification download, the definition's addresses are the agent's public ones.
function specFile(viewModel, definitions, key) {
    const kind = SPEC_KINDS.find((k) => k.key === key);
    const source = kind && specSources(viewModel)[key];
    if (!source) return null;
    const file = fileNameOf(kind, source);
    if (key === 'agent-card') {
        return { file, contentType: constants.MIME_TYPES.JSON, body: source };
    }
    const raw = definitions[kind.docType]?.content;
    const text = Buffer.isBuffer(raw) ? raw.toString(constants.CHARSET_UTF8) : raw;
    if (typeof text !== 'string') return null;
    if (key === 'openapi') {
        const content = specContent(viewModel, key);
        if (content?.isOpenApi) {
            const parsed = JSON.parse(content.swagger);
            const isJson = /\.json$/.test(file);
            return isJson
                ? { file, contentType: constants.MIME_TYPES.JSON, body: JSON.stringify(parsed, null, 2) }
                : { file, contentType: constants.MIME_TYPES.YAML, body: yaml.dump(parsed) };
        }
    }
    const contentType = key === 'run-it-yourself' ? 'text/markdown; charset=utf-8'
        : (/\.json$/.test(file) ? constants.MIME_TYPES.JSON : constants.MIME_TYPES.YAML);
    return { file, contentType, body: text };
}

function specContent(viewModel, key) {
    const text = specSources(viewModel)[key];
    if (!text) return null;
    if (key === 'agent-card') return { isCard: true, cardText: text };
    // Already sanitized by the view model.
    if (key === 'run-it-yourself') return { isGuide: true, guideHtml: text };
    // Read as the view model and the upload check read it: JSON first, then YAML.
    let parsed = parseDefinition(text)?.parsed;
    if (!parsed || typeof parsed !== 'object') {
        return { isRaw: true, rawText: text };
    }
    if (key === 'openapi') {
        // As on an API's docs page: show the interface's endpoints, not the file's servers.
        const rest = (viewModel.tabs || []).find((tab) => tab.isRest);
        parsed = replaceEndpointParams(parsed, rest?.productionUrl || '', rest?.sandboxUrl || '');
    }
    return key === 'openapi'
        ? { isOpenApi: true, viewerType: constants.API_TYPE.REST, swagger: JSON.stringify(parsed) }
        : { isAsyncApi: true, viewerType: constants.API_TYPE.WEBSUB, asyncapi: JSON.stringify(parsed) };
}

const specItems = (specs, activeKey) => specs.map((spec) => ({
    label: spec.label, url: spec.url, active: spec.key === activeKey,
}));

function navGroups(specs, docs) {
    return [...(specs.length ? [{ type: 'Specification' }] : []), ...docNav(docs)];
}

const findDoc = (docs, docType, docName) =>
    docs.find((doc) => doc.type === docType && (doc.name === docName || docSlug(doc.name) === docName)) || null;

async function agentDocs(orgId, apiId, linkBase) {
    const entries = [];
    for (const docType of (await apiMetadataService.getAPIDocTypes(orgId, apiId)) || []) {
        if (!docType.type || DEFINITION_DOC_TYPES.has(docType.type)) {
            continue;
        }
        for (const name of docType.names || []) {
            entries.push({ type: docType.type, name });
        }
    }
    return docLinks(entries, linkBase);
}

async function subscribedHandles(req, orgId) {
    if (!req.user) {
        return new Set();
    }
    try {
        const subs = await subDao.list(orgId, { createdBy: util.resolveActor(req) });
        return new Set(subs.map((sub) => sub.api_metadata?.handle).filter(Boolean));
    } catch (error) {
        logger.warn('Failed to load subscriptions for the agent listing', { error: error.message, orgId });
        return new Set();
    }
}

function appendAgentImageUrls(list, orgId) {
    for (const agent of list) {
        for (const key of Object.keys(agent.apiImageMetadata || {})) {
            agent.apiImageMetadata[key] = `${constants.API_PORTAL_API.orgPath(orgId)}/agents/${encodeURIComponent(agent.id)}`
                + `${constants.API_TEMPLATE_FILE_NAME}${encodeURIComponent(agent.apiImageMetadata[key])}`
                + `${constants.ORG_ID_PARAM}${orgId}`;
        }
    }
}

function listingQuery(req) {
    return {
        searchTerm: typeof req.query.query === 'string' ? req.query.query : undefined,
        tags: typeof req.query.tags === 'string' ? req.query.tags : undefined,
        typeFilter: [...new Set([].concat(req.query.type || []))].filter((t) => KIND_FILTERS.has(t)),
    };
}

const searchTexts = (agent) => [agent.name, agent.description, ...(agent.tags || []), ...agent.skillTexts,
    ...agent.protocols.flatMap((p) => [p.raw, p.label])];

// Newest first; agents without a creation time (design-mode samples) keep their order.
const createdTime = (agent) => {
    const value = agent.createdAt || agent.created_at;
    const time = value ? new Date(value).getTime() : NaN;
    return Number.isNaN(time) ? null : time;
};
function newestFirst(agents) {
    return agents.map((agent, index) => ({ agent, index, time: createdTime(agent) }))
        .sort((a, b) => (a.time !== null && b.time !== null && a.time !== b.time ? b.time - a.time : a.index - b.index))
        .map(({ agent }) => agent);
}

function filterListing(all, { searchTerm, typeFilter, tags }) {
    let agents = newestFirst(all);
    const wantedTags = (tags || '').split(',').map((tag) => tag.trim()).filter(Boolean);
    if (wantedTags.length) {
        agents = agents.filter((a) => (a.tags || []).some((tag) => wantedTags.includes(tag)));
    }
    if (searchTerm) {
        const needle = searchTerm.toLowerCase();
        agents = agents.filter((a) => searchTexts(a).some((text) => typeof text === 'string'
            && text.toLowerCase().includes(needle)));
    }
    if (typeFilter.length) {
        agents = agents.filter((a) => typeFilter.some((t) => a.kinds.includes(t)));
    }
    // "Matches skill X" when a search hit only through a skill name.
    if (searchTerm) {
        const needle = searchTerm.toLowerCase();
        for (const agent of agents) {
            const inHeader = [agent.name, agent.description, ...(agent.tags || [])]
                .some((text) => typeof text === 'string' && text.toLowerCase().includes(needle));
            if (!inHeader) {
                agent.matchedSkill = agent.skillNames.find((n) => n.toLowerCase().includes(needle)) || null;
            }
        }
    }

    const active = Boolean(typeFilter.length || searchTerm || (tags && tags.length));
    return {
        apiMetadata: agents,
        noAgents: all.length === 0 && !active,
        filters: {
            query: searchTerm || '',
            active,
        },
        typeOptions: TYPE_OPTIONS.map(([value, label]) => ({ value, label, selected: typeFilter.includes(value) })),
        typeSummary: typeFilter.length
            ? TYPE_OPTIONS.filter(([value]) => typeFilter.includes(value)).map(([, label]) => label).join(', ')
            : 'All ways of use',
    };
}

const loadAgents = async (req, res, next) => {
    if (config.designMode?.enabled) {
        return loadAgentsDesign(req, res, next);
    }
    const { orgName, viewName } = req.params;
    try {
        const orgId = (await orgDao.get(orgName)).uuid;
        const query = listingQuery(req);
        // Search runs in memory so it also finds skills and protocol labels.
        const all = await listAgents(orgId, viewName);
        appendAgentImageUrls(all, orgId);
        const subscribed = await subscribedHandles(req, orgId);
        for (const agent of all) {
            agent.hasSubscription = Boolean(agent.subscriptionPlans?.length) && subscribed.has(agent.id);
        }
        const templateContent = {
            isAuthenticated: req.isAuthenticated(),
            baseUrl: viewBaseUrl(orgName, viewName),
            orgId,
            profile: req.isAuthenticated() ? profileOf(req) : null,
            ...filterListing(all, query),
        };
        res.send(await util.renderTemplateFromAPI(templateContent, orgId, orgName, 'pages/agents', viewName));
    } catch (error) {
        logger.error('Failed to load agent listing', { orgName, error: error.message });
        return pageError(next, error);
    }
};

const loadAgent = async (req, res, next) => {
    const { orgName, viewName, apiHandle } = req.params;
    try {
        const orgId = (await orgDao.get(orgName)).uuid;
        const { apiId, metadata, viewModel } = await resolveAgent(orgId, apiHandle, viewName);
        // Audit trail, as an API's or MCP server's page records it.
        logUserAction('API_ACCESS', req, { orgName, apiHandle, apiId });
        appendAgentImageUrls([metadata], orgId);
        const baseUrl = viewBaseUrl(orgName, viewName);
        const agentUrl = `${baseUrl}/agent/${encodeURIComponent(apiHandle)}`;
        const docs = await agentDocs(orgId, apiId, agentUrl);
        const specs = specEntries(viewModel, agentUrl, null);
        const landing = await apiFileDao.get(constants.FILE_NAME.API_MD_CONTENT_FILE_NAME, constants.DOC_TYPES.API_LANDING,
            orgId, apiId);

        const subscriptionPlans = viewModel.offersCredentials
            ? await util.appendSubscriptionPlanDetails(orgId, metadata.subscriptionPlans, apiId)
            : [];
        await planPresentation.decoratePlans(orgId, subscriptionPlans);
        let subscriptions = [];
        if (req.user && subscriptionPlans.length) {
            try {
                const localSubs = await subDao.list(orgId, { apiId, createdBy: util.resolveActor(req) });
                subscriptions = (localSubs || []).map((sub) => ({
                    subscriptionId: sub.uuid,
                    policyName: sub.subscription_plan?.handle || '',
                    subscriptionPlanName: sub.subscription_plan?.display_name || '',
                    status: sub.status,
                    subscriptionToken: sub.token,
                    maskedToken: sub.token ? `${sub.token.slice(0, 4)}****${sub.token.slice(-4)}` : '',
                    customerName: null,
                }));
            } catch (error) {
                logger.warn('Failed to load agent subscriptions', { error: error.message, orgId });
            }
        }

        const templateContent = {
            isAuthenticated: req.isAuthenticated(),
            apiMetadata: metadata,
            agentView: viewModel,
            subscriptionPlans,
            subscriptions,
            hasPaidPlans: subscriptionPlans.some((plan) => plan.paid),
            showSubscriptionsNav: subscriptionPlans.length > 0,
            documentationUrl: `${agentUrl}/docs/${SPEC_PATH}`,
            asyncApiUrl: specs.find((spec) => spec.key === 'asyncapi')?.url || null,
            // A custom landing page replaces the Run it yourself tab, so Install opens the setup guide.
            installUrl: landing ? specs.find((spec) => spec.key === 'run-it-yourself')?.url || null : '#agent-run',
            showDetails: hasDetails(viewModel),
            docs,
            landingHtml: landing
                ? renderPublisherMarkdown(landing.file_content.toString(constants.CHARSET_UTF8))
                : '',
            baseUrl,
            orgId,
            profile: req.isAuthenticated() ? profileOf(req) : null,
        };
        res.send(await util.renderTemplateFromAPI(templateContent, orgId, orgName, 'pages/agent-landing', viewName));
    } catch (error) {
        logger.error('Failed to load agent page', { orgName, error: error.message });
        return pageError(next, error);
    }
};

const loadAgentDocument = async (req, res, next) => {
    const { orgName, viewName, apiHandle, docType } = req.params;
    const docName = util.docNameParam(req);
    try {
        const orgId = (await orgDao.get(orgName)).uuid;
        if (DEFINITION_DOC_TYPES.has(docType)) {
            throw notFound();
        }
        const { apiId, metadata, viewModel } = await resolveAgent(orgId, apiHandle, viewName);
        const baseUrl = viewBaseUrl(orgName, viewName);
        const agentUrl = `${baseUrl}/agent/${encodeURIComponent(apiHandle)}`;
        const docs = await agentDocs(orgId, apiId, agentUrl);
        const specs = specEntries(viewModel, agentUrl, true);
        const shared = {
            isAuthenticated: req.isAuthenticated(),
            apiMetadata: metadata,
            agentView: viewModel,
            docs,
            docTypes: navGroups(specs, docs),
            baseDocUrl: agentUrl,
            baseUrl,
            orgId,
            profile: req.isAuthenticated() ? profileOf(req) : null,
        };
        if (docType === SPEC_PATH) {
            const spec = specs.find((entry) => entry.key === docName);
            const content = spec && specContent(viewModel, spec.key);
            if (!content) {
                throw notFound();
            }
            res.send(await util.renderTemplateFromAPI({
                ...shared, ...content, isSpec: true, spec, specItems: specItems(specs, spec.key),
            }, orgId, orgName, 'pages/agent-doc', viewName));
            return;
        }
        const listed = findDoc(docs, docType, docName);
        const doc = listed
            && await apiFileDao.getDocByName(constants.DOC_TYPES.DOC_ID + docType, listed.name, orgId, apiId);
        if (!doc) {
            throw notFound();
        }
        const source = doc.file_content.toString(constants.CHARSET_UTF8);
        const isMarkdown = /\.md$/i.test(listed.name);
        const templateContent = {
            ...shared,
            specItems: specItems(specs, null),
            docName: listed.name,
            currentDocName: docSlug(listed.name),
            docHtml: isMarkdown ? renderPublisherMarkdown(source) : '',
            docText: isMarkdown ? '' : source,
        };
        res.send(await util.renderTemplateFromAPI(templateContent, orgId, orgName, 'pages/agent-doc', viewName));
    } catch (error) {
        logger.error('Failed to load agent document', { orgName, error: error.message });
        return pageError(next, error);
    }
};

const loadAgentSpecificationFile = async (req, res, next) => {
    const { orgName, viewName, apiHandle, specKey } = req.params;
    try {
        const orgId = (await orgDao.get(orgName)).uuid;
        const { viewModel, definitions } = await resolveAgent(orgId, apiHandle, viewName);
        const file = specFile(viewModel, definitions, specKey);
        if (!file) {
            throw notFound();
        }
        res.setHeader('Content-Type', file.contentType);
        res.setHeader('Content-Disposition', `attachment; filename="${file.file}"`);
        res.status(200).send(file.body);
    } catch (error) {
        logger.error('Failed to load agent specification file', { orgName, error: error.message });
        return pageError(next, error);
    }
};

const loadAgentDocsHome = async (req, res, next) => {
    const { orgName, viewName, apiHandle } = req.params;
    try {
        const orgId = (await orgDao.get(orgName)).uuid;
        const { apiId, metadata, viewModel } = await resolveAgent(orgId, apiHandle, viewName);
        const baseUrl = viewBaseUrl(orgName, viewName);
        const agentUrl = `${baseUrl}/agent/${encodeURIComponent(apiHandle)}`;
        const docs = await agentDocs(orgId, apiId, agentUrl);
        const first = specEntries(viewModel, agentUrl, null)[0]?.url || docs[0]?.url;
        if (first) {
            res.redirect(first);
            return;
        }
        res.send(await util.renderTemplateFromAPI({
            isAuthenticated: req.isAuthenticated(),
            apiMetadata: metadata,
            agentView: viewModel,
            docs,
            docTypes: [],
            baseDocUrl: agentUrl,
            baseUrl,
            orgId,
            isEmpty: true,
            profile: req.isAuthenticated() ? profileOf(req) : null,
        }, orgId, orgName, 'pages/agent-doc', viewName));
    } catch (error) {
        logger.error('Failed to load agent documentation', { orgName, error: error.message });
        return pageError(next, error);
    }
};

function sendMarkdown(res, md) {
    res.setHeader('Content-Type', 'text/markdown; charset=utf-8');
    // Publisher text is passed through as Markdown; never let a browser sniff it as HTML.
    res.setHeader('X-Content-Type-Options', 'nosniff');
    res.setHeader('Cache-Control', 'no-cache, no-store, must-revalidate');
    res.send(md);
}

function markdownError(res, error) {
    res.setHeader('Content-Type', 'text/markdown; charset=utf-8');
    if (Number(error?.status) === 404 || util.pageErrorStatus(error) === 404) {
        return res.status(404).send('# Not Found\n\nThe requested resource does not exist.');
    }
    return res.status(500).send('# Error\n\nFailed to load agent details.');
}

const kindLabelOf = (badges) => badges.map((badge) => badge.label).join(', ');

// As on an API's or MCP server's .md view: agents the view lists, unless AI access is off or the agent is hidden.
const loadAgentsMd = async (req, res) => {
    const { orgName, viewName } = req.params;
    try {
        const orgId = (await orgDao.get(orgName)).uuid;
        if (!(await aiReadable(orgId, viewName))) {
            throw notFound();
        }
        const visible = (await listAgents(orgId, viewName)).filter((agent) => !isHidden(agent));
        const md = await util.renderMarkdownTemplateFromAPI({
            agents: visible.length ? visible.map((agent) => ({ ...agent, kindLabel: kindLabelOf(agent.badges) })) : null,
            baseUrl: viewBaseUrl(orgName, viewName),
        }, orgId, 'pages/agents', viewName);
        sendMarkdown(res, md);
    } catch (error) {
        logger.error('Failed to generate agents markdown', { orgName, error: error.message });
        markdownError(res, error);
    }
};

// As on an API's .md view: the REST definition names the interface's endpoints, not the file's servers.
function withPortalServers(tab) {
    if (!tab.isRest || !tab.rawDefinition) return tab;
    const parsed = parseDefinition(tab.rawDefinition.text)?.parsed;
    if (!parsed || typeof parsed !== 'object') return tab;
    const text = JSON.stringify(replaceEndpointParams(parsed, tab.productionUrl || '', tab.sandboxUrl || ''), null, 2);
    return { ...tab, rawDefinition: { ...tab.rawDefinition, text } };
}

const loadAgentMd = async (req, res) => {
    const { orgName, viewName, apiHandle } = req.params;
    try {
        const orgId = (await orgDao.get(orgName)).uuid;
        if (!(await aiReadable(orgId, viewName))) {
            throw notFound();
        }
        const { apiId, metadata, viewModel } = await resolveAgent(orgId, apiHandle, viewName);
        if (isHidden(metadata)) {
            throw notFound();
        }
        const baseUrl = viewBaseUrl(orgName, viewName);
        const agentUrl = `${baseUrl}/agent/${encodeURIComponent(apiHandle)}`;
        const md = await util.renderMarkdownTemplateFromAPI({
            apiMetadata: metadata,
            agentView: { ...viewModel, tabs: viewModel.tabs.map(withPortalServers), kindLabel: kindLabelOf(viewModel.badges) },
            subscriptionPlans: viewModel.offersCredentials
                ? await util.appendSubscriptionPlanDetails(orgId, metadata.subscriptionPlans, apiId)
                : [],
            docs: (await agentDocs(orgId, apiId, agentUrl)).map((doc) => ({ ...doc, url: `${doc.url}.md` })),
            baseUrl,
        }, orgId, 'pages/agent-landing', viewName);
        sendMarkdown(res, md);
    } catch (error) {
        logger.error('Failed to generate agent markdown', { orgName, error: error.message });
        markdownError(res, error);
    }
};

const loadAgentDocumentMd = async (req, res) => {
    const { orgName, viewName, apiHandle, docType } = req.params;
    const docName = util.docNameParam(req);
    try {
        const orgId = (await orgDao.get(orgName)).uuid;
        if (!(await aiReadable(orgId, viewName)) || DEFINITION_DOC_TYPES.has(docType)) {
            throw notFound();
        }
        const { apiId, metadata } = await resolveAgent(orgId, apiHandle, viewName);
        if (isHidden(metadata)) {
            throw notFound();
        }
        const listed = findDoc(await agentDocs(orgId, apiId, ''), docType, docName);
        const doc = listed && /\.md$/i.test(listed.name)
            && await apiFileDao.getDocByName(constants.DOC_TYPES.DOC_ID + docType, listed.name, orgId, apiId);
        if (!doc) {
            throw notFound();
        }
        sendMarkdown(res, doc.file_content.toString(constants.CHARSET_UTF8));
    } catch (error) {
        logger.error('Failed to load agent document markdown', { orgName, error: error.message });
        markdownError(res, error);
    }
};

const requestOrigin = (req) => `${req.protocol}://${req.get('host')}`;
const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '::1', '[::1]']);
const isLoopback = (host) => LOOPBACK_HOSTS.has(host) || host.endsWith('.localhost');
let warnedRequestHost = false;

// ARD identifiers are permanent, so they and the entry URLs use server.base_url, the portal's public
// address. While that is a loopback address (a local install), the request's address is used.
function ardOrigin(req) {
    let configured;
    try {
        configured = new URL(config.server?.baseUrl || '');
    } catch {
        configured = null;
    }
    if (configured && /^https?:$/.test(configured.protocol) && !isLoopback(configured.hostname.toLowerCase())) {
        return { origin: configured.origin, publisher: configured.hostname.toLowerCase() };
    }
    if (!warnedRequestHost) {
        warnedRequestHost = true;
        logger.warn('ARD identifiers use the request host because server.base_url is not a public address; '
            + 'set server.base_url to the portal\'s public URL so identifiers stay the same');
    }
    return { origin: requestOrigin(req), publisher: String(req.hostname || '').toLowerCase() };
}

/**
 * One organization's ARD manifest: its published agents in every view with AI access on, except those
 * hidden from AI, each listed once (through the default view first).
 *
 * @param {string} orgHandle the organization, already resolved (route param or the configured one)
 */
async function buildArdManifest(req, orgHandle) {
    const org = await orgDao.get(orgHandle);
    const orgId = org.uuid;
    const fallback = await orgContext.getFallbackViewHandle(orgId);
    const viewNames = (await viewDao.list(orgId)).map((view) => view.handle)
        .sort((a, b) => (a === fallback ? -1 : b === fallback ? 1 : String(a).localeCompare(String(b))));
    const { origin, publisher } = ardOrigin(req);
    const seenAgents = new Set();
    const seenIds = new Set();
    const entries = [];
    for (const viewName of viewNames) {
        if (!(await aiReadable(orgId, viewName))) {
            continue;
        }
        for (const agent of (await listAgents(orgId, viewName)).filter((a) => !isHidden(a))) {
            if (seenAgents.has(agent.id)) {
                continue;
            }
            const apiId = await apiDao.getIdInView(orgId, agent.id, viewName, { type: AGENT });
            if (!apiId) {
                continue;
            }
            seenAgents.add(agent.id);
            const definitions = await loadDefinitions(orgId, apiId);
            const markdownUrl = `${origin}${viewBaseUrl(org.handle, viewName)}/agent/${encodeURIComponent(agent.id)}.md`;
            const name = nameSlug(agent.name) || agent.id;
            const draft = ardEntry(agent, {
                identifier: ardIdentifier(publisher, org.handle, name),
                markdownUrl,
                storedCard: definitions[constants.DOC_TYPES.AGENT_CARD],
            });
            // Two agents with one name and version would read as one artifact (section 4.6): the later
            // one is named by its handle instead, numbered if another agent's name already took that.
            const keyOf = (identifier) => `${identifier}\n${draft.version || ''}`;
            let { identifier } = draft;
            for (let n = 1; seenIds.has(keyOf(identifier)); n += 1) {
                identifier = ardIdentifier(publisher, org.handle, n === 1 ? agent.id : `${agent.id}-${n}`);
            }
            seenIds.add(keyOf(identifier));
            entries.push({ ...draft, identifier });
        }
    }
    const host = { displayName: org.display_name || org.handle };
    return { specVersion: SPEC_VERSION, host, entries };
}

function sendArdManifest(res, manifest) {
    // ARD section 5.1: the document is served as application/ai-catalog+json.
    res.setHeader('Content-Type', 'application/ai-catalog+json; charset=utf-8');
    res.setHeader('Cache-Control', 'public, max-age=300');
    // Public and credential-free, so any origin may read it.
    res.setHeader('Access-Control-Allow-Origin', '*');
    res.send(JSON.stringify(manifest));
}

const ardError = (res, error) => {
    const missing = Number(error?.status) === 404 || error?.name === 'NotFoundError' || util.pageErrorStatus(error) === 404;
    if (!missing) {
        logger.error('Failed to generate ARD manifest', { error: error.message });
    }
    res.status(missing ? 404 : 500).json({ error: missing ? 'not_found' : 'internal_error' });
};

// /{org}/.well-known/ard.json
const loadOrgArdManifest = async (req, res) => {
    try {
        sendArdManifest(res, await buildArdManifest(req, req.params.orgName));
    } catch (error) {
        ardError(res, error);
    }
};

// /.well-known/ard.json: the one organization's manifest; a portal of several organizations has none here.
const loadRootArdManifest = async (req, res) => {
    if (orgContext.isMultiOrganizationEnabled()) {
        return res.status(404).json({ error: 'not_found' });
    }
    try {
        sendArdManifest(res, await buildArdManifest(req, orgContext.getHandle()));
    } catch (error) {
        ardError(res, error);
    }
};

const designBaseUrl = (viewName) => constants.ROUTE.BASE_PATH + constants.ROUTE.VIEWS_PATH + viewName;
const designPage = (page) => {
    const layoutPath = config.designMode.pathToLayout;
    return [`${layoutPath}pages/${page}/page.hbs`, `${layoutPath}layout/main.hbs`];
};

const loadAgentsDesign = (req, res, next) => {
    try {
        const query = listingQuery(req);
        const all = sampleAgentLoader.loadAll().map((sample) => toCard(sample.metadata));
        const [page, layout] = designPage('agents');
        res.send(util.renderTemplate(page, layout, {
            devMode: true, baseUrl: designBaseUrl(req.params.viewName), ...filterListing(all, query),
        }, false));
    } catch (error) {
        return pageError(next, error);
    }
};

const loadAgentDesign = (req, res, next) => {
    try {
        const sample = sampleAgentLoader.loadOne(req.params.apiHandle);
        if (!sample) throw notFound();
        const { metadata } = sample;
        const viewModel = buildAgentViewModel(metadata, sample.definitions);
        const baseUrl = designBaseUrl(req.params.viewName);
        const agentUrl = `${baseUrl}/agent/${encodeURIComponent(metadata.handle)}`;
        const subscriptionPlans = viewModel.offersCredentials ? metadata.subscriptionPlans : [];
        const docs = docLinks(sample.docs, agentUrl);
        const specs = specEntries(viewModel, agentUrl, null);
        const [page, layout] = designPage('agent-landing');
        res.send(util.renderTemplate(page, layout, {
            devMode: true,
            isAuthenticated: false,
            apiMetadata: metadata,
            agentView: viewModel,
            subscriptionPlans,
            subscriptions: [],
            showSubscriptionsNav: subscriptionPlans.length > 0,
            documentationUrl: `${agentUrl}/docs/${SPEC_PATH}`,
            asyncApiUrl: specs.find((spec) => spec.key === 'asyncapi')?.url || null,
            installUrl: '#agent-run',
            showDetails: hasDetails(viewModel),
            docs,
            landingHtml: '',
            baseUrl,
        }, false));
    } catch (error) {
        return pageError(next, error);
    }
};

const loadAgentDocsHomeDesign = (req, res, next) => {
    try {
        const { viewName, apiHandle } = req.params;
        const sample = sampleAgentLoader.loadOne(apiHandle);
        if (!sample) throw notFound();
        const baseUrl = designBaseUrl(viewName);
        const agentUrl = `${baseUrl}/agent/${encodeURIComponent(apiHandle)}`;
        const docs = docLinks(sample.docs, agentUrl);
        const viewModel = buildAgentViewModel(sample.metadata, sample.definitions);
        const first = specEntries(viewModel, agentUrl, null)[0]?.url || docs[0]?.url;
        if (first) {
            res.redirect(first);
            return;
        }
        const [page, layout] = designPage('agent-doc');
        res.send(util.renderTemplate(page, layout, {
            devMode: true, isAuthenticated: false, apiMetadata: sample.metadata, agentView: viewModel,
            docs, docTypes: [], baseDocUrl: agentUrl, baseUrl, isEmpty: true,
        }, false));
    } catch (error) {
        return pageError(next, error);
    }
};

const loadAgentDocumentDesign = (req, res, next) => {
    try {
        const { viewName, apiHandle, docType } = req.params;
        const docName = util.docNameParam(req);
        const sample = sampleAgentLoader.loadOne(apiHandle);
        if (!sample) throw notFound();
        const baseUrl = designBaseUrl(viewName);
        const agentUrl = `${baseUrl}/agent/${encodeURIComponent(apiHandle)}`;
        const docs = docLinks(sample.docs, agentUrl);
        const viewModel = buildAgentViewModel(sample.metadata, sample.definitions);
        const specs = specEntries(viewModel, agentUrl, null);
        const shared = {
            devMode: true,
            isAuthenticated: false,
            apiMetadata: sample.metadata,
            agentView: viewModel,
            docs,
            docTypes: navGroups(specs, docs),
            baseDocUrl: agentUrl,
            baseUrl,
        };
        const [page, layout] = designPage('agent-doc');
        if (docType === SPEC_PATH) {
            const spec = specs.find((entry) => entry.key === docName);
            const content = spec && specContent(viewModel, spec.key);
            if (!content) throw notFound();
            res.send(util.renderTemplate(page, layout, {
                ...shared, ...content, isSpec: true, spec, specItems: specItems(specs, spec.key),
            }, false));
            return;
        }
        const doc = findDoc(sample.docs, docType, docName);
        if (!doc) throw notFound();
        const source = fs.readFileSync(doc.file, constants.CHARSET_UTF8);
        const isMarkdown = /\.md$/i.test(doc.name);
        res.send(util.renderTemplate(page, layout, {
            ...shared,
            specItems: specItems(specs, null),
            docName: doc.name,
            currentDocName: docSlug(doc.name),
            docHtml: isMarkdown ? renderPublisherMarkdown(source) : '',
            docText: isMarkdown ? '' : source,
        }, false));
    } catch (error) {
        return pageError(next, error);
    }
};

module.exports = {
    loadAgents,
    loadAgent,
    loadAgentDocument,
    loadAgentDocsHome,
    loadAgentSpecificationFile,
    loadAgentDesign,
    loadAgentDocumentDesign,
    loadAgentDocsHomeDesign,
    loadAgentsMd,
    loadAgentMd,
    loadAgentDocumentMd,
    loadOrgArdManifest,
    loadRootArdManifest,
};
