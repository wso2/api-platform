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
 * End-to-end tests for the billing catalog, against a real database with Moesif replaced by an
 * in-memory test client. A plan's pricing is given when the plan is created, before any API offers it.
 * The request that publishes a paid plan on an API (an API created or updated by the Platform API)
 * creates the plan in Moesif before it saves anything, and the plan is offered when it answers. When
 * Moesif fails or refuses any part, everything created is removed and the request fails, changing
 * nothing; doing it again creates the plan.
 *
 * Same setup as the other billing handler tests: a temporary SQLite file built from the shipped
 * schema, driven through one child process so later calls see what earlier ones did.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..', '..');
const SRC = path.join(PROJECT_ROOT, 'src');
const SCHEMA = path.join(PROJECT_ROOT, 'database', 'schema.sqlite.sql');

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

[api_portal.billing.moesif]
max_parallel_prices = 2
`;

const PROBE = `
const src = ${JSON.stringify(SRC)};
const meters = require(src + '/services/billing/meterService.js');
const pricing = require(src + '/services/billing/planPricingService.js');
const apis = require(src + '/services/apiMetadataService.js');
const subscriptions = require(src + '/services/subscriptionService.js');
const checkout = require(src + '/services/billing/checkoutService.js');
const planPresentation = require(src + '/services/billing/planPresentation.js');
const stripeConnector = require(src + '/billing/connectors/moesif/payments/stripe/index.js');
const apiDao = require(src + '/dao/apiDao.js');
const subscriptionPlanDao = require(src + '/dao/subscriptionPlanDao.js');
const billingConfigurationDao = require(src + '/dao/billingConfigurationDao.js');
const billingApiPlanDao = require(src + '/dao/billingApiPlanDao.js');
const planPricingDao = require(src + '/dao/planPricingDao.js');
const util = require(src + '/utils/util.js');
const { BillingProviderError } = require(src + '/billing/http.js');
const moesifConnector = require(src + '/billing/connectors/moesif/index.js');
const catalogService = require(src + '/services/billing/billingCatalogService.js');
// Here the cleanup does not wait out the provider's rate limit or outages.
catalogService.undoWaits.rateLimited = () => 0;
catalogService.undoWaits.unavailable = () => 0;
const db = require(src + '/db/driver.js');
const out = {};
const ORG = ${JSON.stringify(ORG)};
const PORTAL = ${JSON.stringify(PORTAL)};

// Moesif, with switches to refuse a call: 'plan', 'meter' (unavailable), 'plan-400' or 'archive-price-400'
// (refused) or 'flat-price-429' (rate limit), after letting \`skip\` such calls through.
const moesifCalls = [];
const meterBodies = [];
const fail = { next: null, skip: 0, cleanup: 0 };
// Run once, the next time Moesif is asked for a usage price or a billing meter.
const hooks = { price: null, meter: null };
async function runHook(kind) {
    const hook = hooks[kind];
    hooks[kind] = null;
    if (hook) await hook();
}
let seq = 0;
function maybeFail(kind) {
    if (fail.next === kind && fail.skip > 0) {
        fail.skip -= 1;
        return;
    }
    if (fail.next === kind) {
        fail.next = null;
        moesifCalls.push([kind + '-failed']);
        throw new BillingProviderError('Moesif', 503, 'Moesif: Service Unavailable');
    }
    if (fail.next === kind + '-400') {
        fail.next = null;
        moesifCalls.push([kind + '-refused']);
        throw new BillingProviderError('Moesif', 400, 'Moesif: Client error: An error occurred');
    }
    if (fail.next === kind + '-429') {
        fail.next = null;
        moesifCalls.push([kind + '-rate-limited']);
        throw new BillingProviderError('Moesif', 429, 'Moesif: Too Many Requests');
    }
}
// While \`measure\` is on, each Moesif plan takes a moment to create, and \`most\` records how many
// were being created at the same time.
const parallel = { measure: false, active: 0, most: 0 };
moesifConnector.clients.moesif = () => ({
    async listCatalogPlans() { return { hits: [] }; },
    async createCatalogPlan(provider, body) {
        maybeFail('plan');
        if (parallel.measure) {
            parallel.active += 1;
            parallel.most = Math.max(parallel.most, parallel.active);
            await new Promise((resolve) => setTimeout(resolve, 20));
            parallel.active -= 1;
        }
        moesifCalls.push(['plan', body.name]);
        return { id: 'prod_' + (++seq) };
    },
    async createCatalogPrice(provider, body) {
        const kind = body.pricing_model === 'flat' ? 'flat-price' : 'usage-price';
        maybeFail(kind);
        moesifCalls.push([kind, body.name]);
        if (kind === 'usage-price') await runHook('price');
        return { id: 'price_' + (++seq) };
    },
    async createBillingMeter(body) {
        maybeFail('meter');
        moesifCalls.push(['meter', body.name]);
        meterBodies.push(body);
        await runHook('meter');
        return { id: 'bm_' + (++seq) };
    },
    async archiveCatalogPlan(provider, id) {
        if (fail.cleanup > 0) {
            fail.cleanup -= 1;
            moesifCalls.push(['archive-plan-rate-limited', id]);
            throw new BillingProviderError('Moesif', 429, 'Moesif: Too Many Requests');
        }
        moesifCalls.push(['archive-plan', id]);
    },
    async archiveCatalogPrice(provider, id) {
        maybeFail('archive-price');
        moesifCalls.push(['archive-price', id]);
    },
    async deleteCatalogPrice(provider, id) { moesifCalls.push(['delete-price', id]); },
    async deleteBillingMeter(id) { moesifCalls.push(['delete-meter', id]); },
});

// Stripe, for a checkout: the prices it is asked to charge.
const checkoutSessions = [];
const sessions = {};
stripeConnector.clients.stripe = () => ({
    async createCustomer() { return { id: 'cus_' + (++seq) }; },
    async createCheckoutSession(args) {
        checkoutSessions.push(args.lineItems.map((item) => item.price));
        const id = 'cs_' + (++seq);
        sessions[id] = { id, client_secret: id + '_secret', status: 'open', payment_status: 'unpaid', subscription: null,
            client_reference_id: args.clientReferenceId };
        return { id, client_secret: id + '_secret' };
    },
    async retrieveCheckoutSession(id) { return { ...sessions[id] }; },
    // A session marked paysOnExpire is paid just before it can be ended.
    async expireCheckoutSession(id) {
        const session = sessions[id];
        if (session.paysOnExpire) Object.assign(session, { status: 'complete', payment_status: 'paid', subscription: session.paysOnExpire });
        if (session.status !== 'open') {
            throw new BillingProviderError('Stripe', 400, 'Stripe: Only Checkout Sessions with a status in ["open"] can be expired.');
        }
        session.status = 'expired';
        return { ...session };
    },
    async retrieveSubscription(id) { return { id, status: 'active', current_period_start: 1760000000, current_period_end: 1762600000 }; },
});

function call(fn, req) {
    return new Promise((resolve) => {
        const headers = {};
        const res = {
            statusCode: 200,
            setHeader(k, v) { headers[k] = v; },
            status(c) { this.statusCode = c; return this; },
            json(b) { resolve({ status: this.statusCode, body: b }); return this; },
            send(b) { resolve({ status: this.statusCode, body: b === undefined ? null : b }); return this; },
        };
        Promise.resolve(fn(req, res)).catch((e) => resolve({ status: 'THREW', body: String(e && e.stack) }));
    });
}
const as = (extra) => Object.assign(
    { orgId: ORG, auth: { userId: 'admin-1' }, baseUrl: '/api-portal', path: '/api/v0.9/meters', query: {}, params: {}, body: {} },
    extra || {});

// The Platform API updating the API's listing with the plans it offers.
const offer = (...plans) => call(apis.updateAPIMetadata, as({ params: { apiId: 'weather' }, body: { metadata: JSON.stringify({
    name: 'Weather API', version: 'v1.0', type: 'RestApi', status: 'PUBLISHED',
    endPoints: { productionURL: 'https://backend.example.com' },
    subscriptionPlans: plans.map((id) => ({ id })),
}) } }));

// The Platform API publishing a new API with the plans it offers.
const publishNew = (...plans) => call(apis.createAPIMetadata, as({ body: { metadata: JSON.stringify({
    id: 'maps', name: 'Maps API', version: 'v1.0', type: 'RestApi', status: 'PUBLISHED', labels: [],
    endPoints: { productionURL: 'https://maps.example.com' },
    subscriptionPlans: plans.map((id) => ({ id })),
}) }, files: { definition: [{ originalname: 'openapi.json',
    buffer: Buffer.from(JSON.stringify({ openapi: '3.0.3', info: { title: 'Maps API', version: 'v1.0' }, paths: {} })) }] } }));
// A plan created with its pricing, as the Platform API or an administrator creates a paid plan.
const createPlan = (id, displayName, planPricing) => call(apis.addSubscriptionPlans, as({ body: {
    id, displayName, refId: id, pricing: planPricing } }));

const visiblePlans = async () => (await util.appendSubscriptionPlanDetails(ORG,
    [{ id: 'free' }, { id: 'gold' }, { id: 'silver' }, { id: 'platinum' }], 'api-1')).map((p) => p.id + (p.paid ? ':paid' : ''));
const offered = async () => (await subscriptionPlanDao.listByApi('api-1')).map((p) => p.handle).sort();
// The calls so far, by kind, sorted: prices are created side by side, so their calls interleave.
const calls = () => moesifCalls.splice(0).map((c) => c[0]).sort();
(async () => {
    const statusField = [{ field: 'Status code', eventKey: 'response.status' }];
    await call(meters.createMeter, as({ body: {
        displayName: 'Successful calls', type: 'REQUEST_COUNT', filterFields: statusField,
    } }));
    const goldPricing = { pricingType: 'USAGE_BASED', currency: 'USD', billingPeriod: 'MONTH', prices: [{ pricingModel: 'PER_UNIT',
        unitAmount: '0.01', meterId: 'successful-calls',
        filters: [{ field: 'Status code', operator: 'IN', values: ['200'] }] }] };
    // Paid plans created before billing is set up: nothing is created in Moesif.
    out.goldWithoutBilling = await createPlan('gold', 'Gold', goldPricing);
    out.silverWithoutBilling = await createPlan('silver', 'Silver',
        { pricingType: 'FLAT_RATE', currency: 'USD', billingPeriod: 'MONTH', flatAmount: '49.00' });
    out.callsWithoutBilling = calls();

    await billingConfigurationDao.create(ORG, {
        billing_provider: 'MOESIF', payment_provider: 'STRIPE',
        settings: { stripe: { publishableKey: 'pk_test_demo1234' } },
        secrets: { moesif: { collectorApplicationId: 'app', managementKey: 'mk' },
            stripe: { apiKey: 'rk_test_abcd1234', webhookSecret: 'whsec_x' } },
    }, 'admin-1');

    // Enabling gold creates it in Moesif in the request. Moesif fails half-way: what was created is
    // removed, the update fails, and the API's plans stay as they were.
    fail.next = 'meter';
    out.enableFailed = await offer('free', 'gold');
    out.enableFailedCalls = calls();
    out.offeredAfterFailure = await offered();
    out.visibleAfterFailure = await visiblePlans();
    out.entriesAfterFailure = (await billingApiPlanDao.listByOrg(ORG)).length;

    // Doing it again creates the plan, saves it and offers it by the time the update answers.
    out.enabled = await offer('free', 'gold');
    out.enabledCalls = calls();
    out.offeredAfterEnable = await offered();
    out.visibleAfterEnable = await visiblePlans();

    // Sending the same plans again creates nothing.
    out.again = await offer('free', 'gold');
    out.againCalls = calls();

    // A new API published with a paid plan: when Moesif fails, the API is not created; publishing
    // again creates it with an API plan of its own.
    fail.next = 'plan';
    out.publishFailed = await publishNew('free', 'gold');
    out.publishFailedCalls = calls();
    out.mapsAfterFailure = Boolean(await apiDao.getId(ORG, 'maps'));
    out.published = await publishNew('free', 'gold');
    out.publishedCalls = calls();
    const mapsUuid = await apiDao.getId(ORG, 'maps');
    out.mapsEntries = (await billingApiPlanDao.listByOrg(ORG, { apiUuid: mapsUuid })).length;

    // A plan Moesif refuses: the update fails, naming the plan, and changes nothing.
    fail.next = 'plan-400';
    out.refused = await offer('free', 'gold', 'silver');
    out.refusedCalls = calls();
    out.offeredAfterRefusal = await offered();

    // Moesif's rate limit: the update fails immediately, without waiting, and what was created is removed.
    fail.next = 'flat-price-429';
    out.rateLimited = await offer('free', 'gold', 'silver');
    out.rateLimitedCalls = calls();
    out.offeredAfterRateLimit = await offered();

    // The cleanup after a failure waits out Moesif's rate limit: refused once, the plan is still removed.
    fail.next = 'flat-price';
    fail.cleanup = 1;
    out.cleanupRetried = await offer('free', 'gold', 'silver');
    out.cleanupRetriedCalls = calls();

    // A free plan needs nothing from Moesif.
    out.offerFree = await offer('free', 'gold', 'platinum');
    out.offerFreeCalls = calls();

    // An AI plan: an input token price and an output token price for one HTTP method, on a meter each.
    // Its build fails at the second billing meter, then works. The two meters read the method from
    // different event keys, as for gateways that name their fields differently.
    await call(meters.createMeter, as({ body: { displayName: 'LLM input tokens', type: 'TOKENS',
        typeKey: 'metadata.aiTokenUsage.promptTokens', filterFields: [{ field: 'HTTP method', eventKey: 'request.verb' }] } }));
    await call(meters.createMeter, as({ body: { displayName: 'LLM output tokens', type: 'TOKENS',
        typeKey: 'metadata.usage.outputTokens', filterFields: [{ field: 'HTTP method', eventKey: 'metadata.llm.method' }] } }));
    const llm = (meterId, unitAmount, method = 'POST') => ({ meterId, pricingModel: 'PER_UNIT', unitAmount, unitQuantity: 1000000,
        filters: [{ field: 'HTTP method', operator: 'EQUALS', values: [method] }] });
    const aiPrices = [llm('llm-input-tokens', '2.50'), llm('llm-output-tokens', '10.00')];
    out.aiWithFee = await createPlan('ai', 'AI', { pricingType: 'USAGE_BASED',
        currency: 'USD', billingPeriod: 'MONTH', flatAmount: '10.00', prices: aiPrices });
    out.aiOverlap = await createPlan('ai', 'AI', { pricingType: 'USAGE_BASED',
        currency: 'USD', billingPeriod: 'MONTH', prices: [aiPrices[0], llm('llm-input-tokens', '3.00')] });
    out.aiPerMethod = await createPlan('ai-methods', 'AI methods', { pricingType: 'USAGE_BASED',
        currency: 'USD', billingPeriod: 'MONTH', prices: [aiPrices[0], llm('llm-input-tokens', '0.15', 'GET')] });
    out.aiPricing = await createPlan('ai', 'AI', { pricingType: 'USAGE_BASED',
        currency: 'USD', billingPeriod: 'MONTH', prices: aiPrices });
    fail.next = 'meter';
    fail.skip = 1;
    out.aiFailed = await offer('free', 'gold', 'platinum', 'ai');
    out.aiFailedCalls = calls();
    out.aiEnabled = await offer('free', 'gold', 'platinum', 'ai');
    out.aiEnabledCalls = moesifCalls.splice(0);
    const aiPlan = await subscriptionPlanDao.getByName(ORG, 'ai');
    const aiFlatPrice = (await planPricingDao.getByPlan(ORG, aiPlan.uuid)).flat_price_uuid;
    out.aiItems = (await billingApiPlanDao.listItems(ORG, 'api-1', aiPlan.uuid))
        .map((i) => (i.price_uuid === aiFlatPrice ? 'flat' : 'price'));
    const meterQuery = (name) => meterBodies.filter((b) => b.name === name).pop().es_query;
    out.aiInputQuery = meterQuery('Weather API v1.0 - AI - LLM input tokens · POST');
    out.aiOutputQuery = meterQuery('Weather API v1.0 - AI - LLM output tokens · POST');
    out.aiMeterLocked = await call(meters.updateMeter, as({ params: { meterId: 'llm-output-tokens' }, body: {
        displayName: 'LLM output tokens', type: 'TOKENS', typeKey: 'metadata.aiTokenUsage.totalTokens',
        filterFields: [{ field: 'HTTP method', eventKey: 'metadata.llm.method' }],
    } }));

    // A sold plan's pricing and its meter stay as they are.
    out.pricingLocked = await call(apis.putSubscriptionPlans, as({ body: { id: 'gold', displayName: 'Gold',
        pricing: { ...goldPricing, prices: [{ ...goldPricing.prices[0], unitAmount: '0.02' }] } } }));
    out.pricingAfterLock = await call(pricing.getPlanPricing, as({ params: { planId: 'gold' } }));
    out.meterCountingLocked = await call(meters.updateMeter, as({ params: { meterId: 'successful-calls' }, body: {
        displayName: 'Successful calls', type: 'TOKENS', typeKey: 'metadata.aiTokenUsage.promptTokens',
        filterFields: statusField,
    } }));
    out.meterRenamed = await call(meters.updateMeter, as({ params: { meterId: 'successful-calls' }, body: {
        displayName: 'Billed calls', type: 'REQUEST_COUNT', filterFields: statusField,
    } }));

    out.subscribePaid = await call(subscriptions.createSubscription, as({ body: { artifactId: 'weather', subscriptionPlanId: 'gold' } }));

    // An update that lists a plan that does not exist is refused before anything is created.
    await createPlan('bronze', 'Bronze', { pricingType: 'FLAT_RATE', currency: 'USD', billingPeriod: 'MONTH', flatAmount: '5.00' });
    out.unknownPlan = await offer('free', 'gold', 'platinum', 'ai', 'bronze', 'no-such-plan');
    out.unknownPlanCalls = moesifCalls.splice(0).map((c) => c[0]);
    // The same for a new API: the plans it lists are checked before any paid plan is created with the provider.
    out.unknownPlanCreate = await publishNew('free', 'gold', 'platinum', 'ai', 'bronze', 'no-such-plan');
    out.unknownPlanCreateCalls = moesifCalls.splice(0).map((c) => c[0]);
    // A request whose own save fails after its paid plans were created removes them.
    const updateApiMapping = subscriptionPlanDao.updateApiMapping;
    subscriptionPlanDao.updateApiMapping = async () => { throw new Error('save failed'); };
    out.saveFailed = await offer('free', 'gold', 'platinum', 'ai', 'bronze');
    subscriptionPlanDao.updateApiMapping = updateApiMapping;
    out.saveFailedCalls = moesifCalls.splice(0).map((c) => c[0]);
    const bronze = await subscriptionPlanDao.getByName(ORG, 'bronze');
    out.bronzeEntry = Boolean(await billingApiPlanDao.getApiPlan(ORG, 'api-1', bronze.uuid));

    // --- every price of a plan is sold on each API that offers it ---------------
    // Prices that filter on the API type, on two meters that read it from different event keys.
    await call(meters.createMeter, as({ body: { displayName: 'Typed calls', type: 'REQUEST_COUNT',
        filterFields: [{ field: 'API type', eventKey: 'metadata.apiType' }] } }));
    await call(meters.createMeter, as({ body: { displayName: 'Kind calls', type: 'REQUEST_COUNT',
        filterFields: [{ field: 'API type', eventKey: 'metadata.kind' }] } }));
    const typed = (meterId, operator, values, unitAmount) => ({ pricingModel: 'PER_UNIT', unitAmount, meterId,
        filters: [{ field: 'API type', operator, values }] });
    const usagePlan = (prices) => ({ pricingType: 'USAGE_BASED', currency: 'USD', billingPeriod: 'MONTH', prices });
    out.mixedPlan = await createPlan('mixed', 'Mixed', usagePlan([
        typed('typed-calls', 'EQUALS', ['RestApi'], '0.01'),
        typed('typed-calls', 'IN', ['LlmProvider', 'LlmProxy'], '0.02'),
    ]));
    out.notInPlan = await createPlan('not-rest', 'Not REST', usagePlan([
        typed('typed-calls', 'NOT_IN', ['RestApi', 'Mcp'], '0.03'),
        typed('kind-calls', 'IN', ['LlmProvider'], '0.04'),
    ]));
    moesifCalls.splice(0);
    const publishApi = (id, type, ...plans) => call(apis.createAPIMetadata, as({ body: { metadata: JSON.stringify({
        id, name: id + ' API', version: 'v1', type, status: 'PUBLISHED', labels: [],
        endPoints: { productionURL: 'https://' + id + '.example.com' },
        subscriptionPlans: plans.map((plan) => ({ id: plan })),
    }) }, files: { definition: [{ originalname: 'openapi.json',
        buffer: Buffer.from(JSON.stringify({ openapi: '3.0.3', info: { title: id, version: 'v1' }, paths: {} })) }] } }));
    out.typedPublished = await publishApi('shop', 'RestApi', 'mixed', 'not-rest');
    out.typedCalls = moesifCalls.splice(0).sort((a, b) => a[1].localeCompare(b[1]) || 0);
    const shopUuid = await apiDao.getId(ORG, 'shop');
    const shopEntries = await billingApiPlanDao.listByOrg(ORG, { apiUuid: shopUuid });
    const planIds = new Map();
    for (const handle of ['mixed', 'not-rest']) planIds.set((await subscriptionPlanDao.getByName(ORG, handle)).uuid, handle);
    out.typedItems = {};
    for (const entry of shopEntries) {
        out.typedItems[planIds.get(entry.plan_uuid)] = entry.items.map((i) => i.price_ref);
    }
    // A checkout charges every price of the plan.
    out.typedCheckout = await call(checkout.createCheckoutSession, as({ auth: { userId: 'buyer-1' },
        body: { artifactId: 'shop', subscriptionPlanId: 'mixed' } }));
    out.typedCheckoutPrices = checkoutSessions.splice(0);
    // Plan cards on an API's page show every price of each plan.
    const plansShown = await util.appendSubscriptionPlanDetails(ORG, [{ id: 'mixed' }, { id: 'not-rest' }], shopUuid);
    await planPresentation.decoratePlans(ORG, plansShown);
    out.cards = plansShown.map((p) => ({ id: p.id, pricePrefix: p.pricePrefix, priceAmount: p.priceAmount, priceUnit: p.priceUnit,
        items: (p.priceItems || []).map((i) => i.name + ': ' + i.text) }));

    // An API's status is optional in a request: a create without one publishes the API, and an
    // update without one keeps its current status, whether or not the API has subscriptions.
    const apiStatus = async (handle) => (await db.queryOne(
        "SELECT status FROM api_metadata WHERE handle = ? AND org_uuid = ?", [handle, ORG])).status;
    const statusApiBody = (status) => ({ name: 'Status API', version: 'v1', type: 'RestApi', labels: [],
        endPoints: { productionURL: 'https://status.example.com' }, subscriptionPlans: [{ id: 'free' }],
        ...(status ? { status } : {}) });
    const updateStatusApi = (status) => call(apis.updateAPIMetadata, as({ params: { apiId: 'status-api' },
        body: { metadata: JSON.stringify(statusApiBody(status)) } }));
    out.createdWithoutStatus = await call(apis.createAPIMetadata, as({ body: { metadata: JSON.stringify({
        id: 'status-api', ...statusApiBody(null) }) }, files: { definition: [{ originalname: 'openapi.json',
        buffer: Buffer.from(JSON.stringify({ openapi: '3.0.3', info: { title: 'Status API', version: 'v1' }, paths: {} })) }] } }));
    out.statusAfterCreate = await apiStatus('status-api');
    out.statusSubscribed = await call(subscriptions.createSubscription, as({ auth: { userId: 'status-user' },
        body: { artifactId: 'status-api', subscriptionPlanId: 'free' } }));
    out.updatedWithoutStatus = await updateStatusApi(null);
    out.statusAfterUpdate = await apiStatus('status-api');
    out.deprecated = await updateStatusApi('DEPRECATED');
    out.updatedDeprecatedWithoutStatus = await updateStatusApi(null);
    out.statusAfterDeprecatedUpdate = await apiStatus('status-api');

    // A plan taken off an API is taken off sale with Moesif once the update is saved: its meter is
    // deleted, its price and plan archived, and its API plan deleted. When Moesif refuses, the update
    // stands and the refusal is logged.
    const updateShop = (...plans) => call(apis.updateAPIMetadata, as({ params: { apiId: 'shop' }, body: { metadata: JSON.stringify({
        name: 'shop API', version: 'v1', type: 'RestApi', status: 'PUBLISHED', labels: [],
        endPoints: { productionURL: 'https://shop.example.com' },
        subscriptionPlans: plans.map((id) => ({ id })),
    }) } }));
    const shopPlans = async () => (await subscriptionPlanDao.listByApi(shopUuid)).map((p) => p.handle).sort();
    const notRest = await subscriptionPlanDao.getByName(ORG, 'not-rest');
    moesifCalls.splice(0);
    out.retired = await updateShop('mixed');
    out.retiredCalls = calls();
    out.retiredPlans = await shopPlans();
    out.retiredEntry = Boolean(await billingApiPlanDao.getApiPlan(ORG, shopUuid, notRest.uuid));
    const silver = await subscriptionPlanDao.getByName(ORG, 'silver');
    out.silverAdded = await updateShop('mixed', 'silver');
    moesifCalls.splice(0);
    fail.next = 'archive-price-400';
    out.retireRefused = await updateShop('mixed');
    out.retireRefusedCalls = calls();
    out.retireRefusedPlans = await shopPlans();
    out.retireRefusedEntry = Boolean(await billingApiPlanDao.getApiPlan(ORG, shopUuid, silver.uuid));
    // A checkout paid as it is ended makes a subscription: the update is refused before anything is
    // taken off sale.
    Object.values(sessions).find((session) => session.client_reference_id === out.typedCheckout.body.id).paysOnExpire = 'sub_mixed';
    out.paidWhileEnding = await updateShop();
    out.paidWhileEndingCalls = calls();
    out.paidWhileEndingPlans = await shopPlans();

    // At most [api_portal.billing.moesif] max_parallel_prices prices (2 here) are created at a time:
    // a plan of four prices is built two by two.
    moesifCalls.splice(0);
    out.quadPlan = await createPlan('quad', 'Quad', usagePlan(['200', '201', '202', '204'].map((code) => ({
        pricingModel: 'PER_UNIT', unitAmount: '0.01', meterId: 'successful-calls',
        filters: [{ field: 'Status code', operator: 'EQUALS', values: [code] }] }))));
    parallel.measure = true;
    out.quadPublished = await publishApi('quad-api', 'RestApi', 'quad');
    parallel.measure = false;
    out.quadMostAtOnce = parallel.most;
    out.quadPlansCreated = moesifCalls.splice(0).filter((c) => c[0] === 'plan').length;
    // A deleted API's paid plans are taken off sale once it is deleted.
    out.quadDeleted = await call(apis.deleteAPIMetadata, as({ params: { apiId: 'quad-api' } }));
    out.quadDeleteCalls = calls();

    // A paid plan listed twice is created once with the provider, on create and on update.
    out.dupCreate = await call(apis.createAPIMetadata, as({ body: { metadata: JSON.stringify({
        id: 'dup-maps', name: 'Dup Maps API', version: 'v1.0', type: 'RestApi', status: 'PUBLISHED', labels: [],
        endPoints: { productionURL: 'https://maps.example.com' },
        subscriptionPlans: ['bronze', 'bronze'].map((id) => ({ id })),
    }) }, files: { definition: [{ originalname: 'openapi.json',
        buffer: Buffer.from(JSON.stringify({ openapi: '3.0.3', info: { title: 'Dup Maps API', version: 'v1.0' }, paths: {} })) }] } }));
    out.dupCreateCalls = moesifCalls.splice(0).map((c) => c[0]);
    out.dupUpdate = await offer('free', 'bronze', 'bronze');
    out.dupUpdateCalls = moesifCalls.splice(0).map((c) => c[0]);
    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})();
`;

let _results;
function results() {
    if (_results) return _results;
    tmpDir = tmpDir || fs.mkdtempSync(path.join(os.tmpdir(), 'ap-catalog-'));
    const dbFile = path.join(tmpDir, 'portal.db');
    const seed = path.join(tmpDir, 'seed.js');
    fs.writeFileSync(seed, `
        const fs = require('fs');
        const Database = require('node:sqlite').DatabaseSync;
        const db = new Database(${JSON.stringify(dbFile)});
        db.exec(fs.readFileSync(${JSON.stringify(SCHEMA)}, 'utf8'));
        const ORG = ${JSON.stringify(ORG)}, P = ${JSON.stringify(PORTAL)};
        db.prepare('INSERT INTO organizations (uuid, portal_id, display_name, handle, idp_ref_id, configuration, created_by, updated_by) VALUES (?,?,?,?,?,?,?,?)')
            .run(ORG, P, 'Default', 'default', 'idp-1', '{}', 'test', 'test');
        db.prepare('INSERT INTO api_metadata (uuid, org_uuid, portal_id, name, status, version, type, handle, created_by, updated_by) VALUES (?,?,?,?,?,?,?,?,?,?)')
            .run('api-1', ORG, P, 'Weather API', 'PUBLISHED', 'v1.0', 'RestApi', 'weather', 'test', 'test');
        // Two free plans; the paid ones are created with their pricing in the probe.
        for (const [uuid, handle, name] of [['plan-free', 'free', 'Free'], ['plan-platinum', 'platinum', 'Platinum']]) {
            db.prepare('INSERT INTO subscription_plans (uuid, org_uuid, portal_id, handle, display_name, ref_id, created_by, updated_by) VALUES (?,?,?,?,?,?,?,?)')
                .run(uuid, ORG, P, handle, name, handle, 'test', 'test');
        }
        db.prepare('INSERT INTO api_subscription_plan_mappings (uuid, api_uuid, plan_uuid, portal_id, created_by) VALUES (?,?,?,?,?)')
            .run('map-free', 'api-1', 'plan-free', P, 'test');
    `);
    const seeded = spawnSync(process.execPath, [seed], { cwd: PROJECT_ROOT, encoding: 'utf8' });
    assert.equal(seeded.status, 0, `seeding failed: ${seeded.stderr}`);
    const cfgFile = path.join(tmpDir, 'config.toml');
    fs.writeFileSync(cfgFile, CONFIG(dbFile));
    const runner = path.join(tmpDir, 'probe.js');
    fs.writeFileSync(runner, PROBE);
    const run = spawnSync(process.execPath, [runner, '--config', cfgFile], {
        cwd: PROJECT_ROOT, encoding: 'utf8', env: { PATH: process.env.PATH, HOME: process.env.HOME },
    });
    assert.equal(run.status, 0, `probe failed: ${run.stderr}`);
    const line = run.stdout.split('\n').find((l) => l.startsWith('PROBE_JSON:'));
    assert.ok(line, `no PROBE_JSON in stdout: ${run.stdout}\n${run.stderr}`);
    _results = JSON.parse(line.slice('PROBE_JSON:'.length));
    return _results;
}

// The message of a refusal: handleError puts a validation message in errors[0].
const refusal = (r) => (r.body.errors && r.body.errors[0] ? r.body.errors[0].message : r.body.message);

test('paid plans created before billing is set up create nothing in Moesif', () => {
    assert.equal(results().goldWithoutBilling.status, 201, JSON.stringify(results().goldWithoutBilling.body));
    assert.equal(results().goldWithoutBilling.body.paid, true);
    assert.equal(results().silverWithoutBilling.status, 201, JSON.stringify(results().silverWithoutBilling.body));
    assert.deepEqual(results().callsWithoutBilling, []);
});

test('a paid plan Moesif fails to create fails the update; what was created is removed and nothing changes', () => {
    const r = results();
    assert.equal(r.enableFailed.status, 409, JSON.stringify(r.enableFailed.body));
    assert.equal(refusal(r.enableFailed), 'The paid plan "Gold" could not be set up for sale on Weather API v1.0 right now. Try again.',
        'the provider\'s own reason is only logged');
    assert.deepEqual(r.enableFailedCalls, ['archive-plan', 'delete-price', 'meter-failed', 'plan', 'usage-price']);
    assert.deepEqual(r.offeredAfterFailure, ['free'], 'the update was not applied');
    assert.deepEqual(r.visibleAfterFailure, ['free', 'platinum']);
    assert.equal(r.entriesAfterFailure, 0);
});

test('doing it again creates the plan, its price and meter, and the plan is offered when the update answers', () => {
    const r = results();
    assert.equal(r.enabled.status, 200, JSON.stringify(r.enabled.body));
    assert.deepEqual(r.enabledCalls, ['meter', 'plan', 'usage-price']);
    assert.deepEqual(r.offeredAfterEnable, ['free', 'gold']);
    // silver is paid but cannot be bought on this API, so it is not shown; platinum is free.
    assert.deepEqual(r.visibleAfterEnable, ['free', 'gold:paid', 'platinum']);
});

test('sending the same plans again creates nothing more', () => {
    assert.equal(results().again.status, 200);
    assert.deepEqual(results().againCalls, []);
});

test('a new API published with a paid plan Moesif fails to create is not created; publishing again creates both', () => {
    const r = results();
    assert.equal(r.publishFailed.status, 409, JSON.stringify(r.publishFailed.body));
    assert.deepEqual(r.publishFailedCalls, ['plan-failed']);
    assert.equal(r.mapsAfterFailure, false);
    assert.equal(r.published.status, 201, JSON.stringify(r.published.body));
    // The plan is sold on Weather API already; Maps API gets its own.
    assert.deepEqual(r.publishedCalls, ['meter', 'plan', 'usage-price']);
    assert.equal(r.mapsEntries, 1);
});

test('a plan Moesif refuses fails the update, naming the plan, and changes nothing', () => {
    const r = results();
    assert.equal(r.refused.status, 409, JSON.stringify(r.refused.body));
    assert.equal(refusal(r.refused), 'Moesif could not create the paid plan "Silver" for Weather API v1.0.');
    assert.deepEqual(r.refusedCalls, ['plan-refused']);
    assert.deepEqual(r.offeredAfterRefusal, ['free', 'gold']);
});

test('Moesif\'s rate limit fails the update immediately, saying to try again, and removes what was created', () => {
    const r = results();
    assert.equal(r.rateLimited.status, 409, JSON.stringify(r.rateLimited.body));
    assert.equal(refusal(r.rateLimited), 'The paid plan "Silver" could not be set up for sale on Weather API v1.0 right now. Try again.');
    assert.deepEqual(r.rateLimitedCalls, ['archive-plan', 'flat-price-rate-limited', 'plan']);
    assert.deepEqual(r.offeredAfterRateLimit, ['free', 'gold']);
});

test('the cleanup after a failure waits out Moesif\'s rate limit, so nothing is left behind', () => {
    const r = results();
    assert.equal(r.cleanupRetried.status, 409, JSON.stringify(r.cleanupRetried.body));
    assert.deepEqual(r.cleanupRetriedCalls, ['archive-plan', 'archive-plan-rate-limited', 'flat-price-failed', 'plan']);
});

test('a free plan needs nothing from Moesif', () => {
    assert.equal(results().offerFree.status, 200, JSON.stringify(results().offerFree.body));
    assert.deepEqual(results().offerFreeCalls, []);
});

test('a usage based plan with token prices is created price by price, side by side, or not at all', () => {
    const r = results();
    assert.equal(r.aiWithFee.status, 400);
    assert.match(refusal(r.aiWithFee), /A usage based plan has no flat amount/);
    // One meter priced per method; the same method twice would count a request twice.
    assert.equal(r.aiOverlap.status, 400);
    assert.match(refusal(r.aiOverlap), /Prices 1 and 2 both count the same requests of the meter llm-input-tokens/);
    assert.equal(r.aiPerMethod.status, 201, JSON.stringify(r.aiPerMethod.body));
    assert.equal(r.aiPricing.status, 201, JSON.stringify(r.aiPricing.body));
    assert.equal(r.aiPricing.body.pricing.pricingType, 'USAGE_BASED');

    assert.equal(r.aiFailed.status, 409, JSON.stringify(r.aiFailed.body));
    // Both prices were under way when the second meter failed: everything created is removed.
    assert.deepEqual(r.aiFailedCalls, ['archive-plan', 'archive-plan', 'delete-meter', 'delete-price', 'delete-price',
        'meter', 'meter-failed', 'plan', 'plan', 'usage-price', 'usage-price']);
    // Each price is created plan, price, meter, in that order.
    const input = 'Weather API v1.0 - AI - LLM input tokens · POST';
    const output = 'Weather API v1.0 - AI - LLM output tokens · POST';
    for (const name of [input, output]) {
        assert.deepEqual(r.aiEnabledCalls.filter((c) => c[1] === name).map((c) => c[0]), ['plan', 'usage-price', 'meter']);
    }
    assert.equal(r.aiEnabledCalls.length, 6);
    assert.equal(r.aiEnabled.status, 200, JSON.stringify(r.aiEnabled.body));
    assert.deepEqual(r.aiItems, ['price', 'price']);
    // Each price's billing meter sums its meter's event key over the method, read from the key of the
    // meter's property.
    assert.deepEqual(r.aiInputQuery.query.bool.must.slice(2), [
        { terms: { 'request.verb.raw': ['POST'] } },
    ]);
    assert.deepEqual(r.aiInputQuery.aggs.seg.aggs.usage_value, { sum: { field: 'metadata.aiTokenUsage.promptTokens', missing: 0 } });
    assert.deepEqual(r.aiOutputQuery.query.bool.must.slice(2), [
        { terms: { 'metadata.llm.method.raw': ['POST'] } },
    ]);
    assert.deepEqual(r.aiOutputQuery.aggs.seg.aggs.usage_value, { sum: { field: 'metadata.usage.outputTokens', missing: 0 } });
    assert.equal(r.aiMeterLocked.status, 409, 'what a sold price counts can no longer change');
});

test('an update that lists an unknown plan is refused before anything is created', () => {
    const r = results().unknownPlan;
    assert.equal(r.status, 400, JSON.stringify(r.body));
    assert.equal(r.body.code, 'COMMON_VALIDATION_ERROR');
    // The answer names the unknown plan, and says plan ids (not display names) are expected.
    assert.match(r.body.errors[0].message, /Subscription plans not found: no-such-plan\./);
    assert.match(r.body.errors[0].message, /plan IDs \(not display names\)/);
    assert.deepEqual(results().unknownPlanCalls, []);
});

test('a new API that lists an unknown plan is refused before any paid plan is created', () => {
    const r = results().unknownPlanCreate;
    assert.equal(r.status, 400, JSON.stringify(r.body));
    assert.equal(r.body.code, 'COMMON_VALIDATION_ERROR');
    assert.match(r.body.errors[0].message, /Subscription plans not found: no-such-plan\./);
    // Nothing reached the billing provider (not even the create-then-undo of the paid plan it also lists).
    assert.deepEqual(results().unknownPlanCreateCalls, []);
});

test('a paid plan listed twice in one request is created with the provider once', () => {
    const r = results();
    assert.equal(r.dupCreate.status, 201, JSON.stringify(r.dupCreate.body));
    assert.equal(r.dupCreateCalls.filter((c) => c === 'plan').length, 1, JSON.stringify(r.dupCreateCalls));
    assert.equal(r.dupUpdate.status, 200, JSON.stringify(r.dupUpdate.body));
    assert.equal(r.dupUpdateCalls.filter((c) => c === 'plan').length, 1, JSON.stringify(r.dupUpdateCalls));
});

test('a request whose own save fails after its paid plans were created removes them', () => {
    assert.equal(results().saveFailed.status, 500, JSON.stringify(results().saveFailed.body));
    assert.deepEqual(results().saveFailedCalls, ['plan', 'flat-price', 'delete-price', 'archive-plan']);
    assert.equal(results().bronzeEntry, false);
});

test('a sold plan\'s pricing cannot change, nor anything about its meter, the name included', () => {
    assert.equal(results().pricingLocked.status, 409);
    assert.equal(results().pricingLocked.body.code, 'PLAN_PRICING_LOCKED');
    assert.equal(results().pricingAfterLock.body.prices[0].unitAmount, '0.01');
    assert.equal(results().meterCountingLocked.status, 409);
    assert.equal(results().meterCountingLocked.body.code, 'METER_IN_USE');
    assert.equal(results().meterRenamed.status, 409);
    assert.equal(results().meterRenamed.body.code, 'METER_IN_USE');
    assert.equal(results().meterRenamed.body.message, 'The meter is in use, so it can\'t be updated.');
});

test('a paid plan cannot be subscribed to directly', () => {
    assert.equal(results().subscribePaid.status, 409);
    assert.equal(results().subscribePaid.body.code, 'PAID_PLAN_REQUIRES_CHECKOUT');
});

// ---------------------------------------------------------------------------
// every price of a plan is sold on each API that offers it
// ---------------------------------------------------------------------------

test('every price of a plan is created in Moesif for an API, whatever its filters, and checkout charges them all', () => {
    const r = results();
    for (const key of ['mixedPlan', 'notInPlan']) assert.equal(r[key].status, 201, JSON.stringify(r[key].body));
    assert.equal(r.typedPublished.status, 201, JSON.stringify(r.typedPublished.body));
    const names = [
        'shop API v1 - Mixed - Typed calls · LlmProvider, LlmProxy',
        'shop API v1 - Mixed - Typed calls · RestApi',
        'shop API v1 - Not REST - Kind calls · LlmProvider',
        'shop API v1 - Not REST - Typed calls · not RestApi, Mcp',
    ];
    assert.deepEqual(r.typedCalls, names.flatMap((name) => ['plan', 'usage-price', 'meter'].map((kind) => [kind, name])));
    assert.equal(r.typedItems.mixed.length, 2);
    assert.equal(r.typedItems['not-rest'].length, 2);
    assert.equal(r.typedCheckout.status, 201, JSON.stringify(r.typedCheckout.body));
    assert.deepEqual(r.typedCheckoutPrices.map((prices) => [...prices].sort()), [[...r.typedItems.mixed].sort()]);
});

test('a plan taken off an API is taken off sale with Moesif once the update is saved; a refusal does not undo the update', () => {
    const r = results();
    assert.equal(r.retired.status, 200, JSON.stringify(r.retired.body));
    assert.deepEqual(r.retiredCalls, ['archive-plan', 'archive-plan', 'archive-price', 'archive-price',
        'delete-meter', 'delete-meter']);
    assert.deepEqual(r.retiredPlans, ['mixed']);
    assert.equal(r.retiredEntry, false);
    assert.equal(r.silverAdded.status, 200, JSON.stringify(r.silverAdded.body));
    assert.equal(r.retireRefused.status, 200, JSON.stringify(r.retireRefused.body));
    assert.deepEqual(r.retireRefusedCalls, ['archive-price-refused']);
    assert.deepEqual(r.retireRefusedPlans, ['mixed']);
    assert.equal(r.retireRefusedEntry, false);
});

test('a deleted API\'s paid plans are taken off sale with Moesif', () => {
    assert.equal(results().quadDeleted.status, 200, JSON.stringify(results().quadDeleted.body));
    assert.deepEqual(results().quadDeleteCalls, [...Array(4).fill('archive-plan'), ...Array(4).fill('archive-price'),
        ...Array(4).fill('delete-meter')]);
});

test('a checkout paid as the plan is taken off an API refuses the update, and nothing is taken off sale', () => {
    const r = results().paidWhileEnding;
    assert.equal(r.status, 409, JSON.stringify(r.body));
    assert.equal(r.body.errors[0].message,
        'The plan Mixed has subscriptions to this API, so it can\'t be removed from the API until they have ended.');
    assert.deepEqual(results().paidWhileEndingCalls, []);
    assert.deepEqual(results().paidWhileEndingPlans, ['mixed']);
});

test('plan cards on an API\'s page show every price of each plan', () => {
    assert.deepEqual(results().cards, [
        { id: 'mixed', pricePrefix: 'From', priceAmount: '$0.01', priceUnit: '/ request', items: [
            'Typed calls · LlmProvider, LlmProxy: $0.02 per request',
            'Typed calls · RestApi: $0.01 per request',
        ] },
        { id: 'not-rest', pricePrefix: 'From', priceAmount: '$0.03', priceUnit: '/ request', items: [
            'Kind calls · LlmProvider: $0.04 per request',
            'Typed calls · not RestApi, Mcp: $0.03 per request',
        ] },
    ]);
});

test('an API created without a status is published, and an update without one keeps its status, subscriptions or not', () => {
    const r = results();
    assert.equal(r.createdWithoutStatus.status, 201, JSON.stringify(r.createdWithoutStatus.body));
    assert.equal(r.statusAfterCreate, 'PUBLISHED');
    assert.equal(r.statusSubscribed.status, 201, JSON.stringify(r.statusSubscribed.body));
    assert.equal(r.updatedWithoutStatus.status, 200, JSON.stringify(r.updatedWithoutStatus.body));
    assert.equal(r.statusAfterUpdate, 'PUBLISHED');
    assert.equal(r.deprecated.status, 200, JSON.stringify(r.deprecated.body));
    assert.equal(r.updatedDeprecatedWithoutStatus.status, 200, JSON.stringify(r.updatedDeprecatedWithoutStatus.body));
    assert.equal(r.statusAfterDeprecatedUpdate, 'DEPRECATED');
});

test('at most max_parallel_prices prices are created in Moesif at a time', () => {
    const r = results();
    assert.equal(r.quadPlan.status, 201, JSON.stringify(r.quadPlan.body));
    assert.equal(r.quadPublished.status, 201, JSON.stringify(r.quadPublished.body));
    assert.equal(r.quadPlansCreated, 4);
    assert.equal(r.quadMostAtOnce, 2);
});
