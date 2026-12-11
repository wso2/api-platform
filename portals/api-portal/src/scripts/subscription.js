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

// Show a loading state on a subscription/update button while the request is in flight.
window.showSubscribeButtonLoading = function(button) {
    if (button) {
        if (!button.dataset.originalText) {
            button.dataset.originalText = button.innerHTML;
        }
        button.disabled = true;

        const trimmed = (button.textContent || '').trim();
        if (trimmed === 'Subscribe') {
            button.textContent = 'Subscribing...';
        } else if (trimmed === 'Update') {
            button.textContent = 'Updating...';
        }
    }
};

// Restore a subscription button to its original label/enabled state.
window.resetSubscribeButtonState = function(button) {
    if (button && button.dataset.originalText) {
        button.innerHTML = button.dataset.originalText;
        button.disabled = false;
        delete button.dataset.originalText;
    }
};

// `planName` is the plan's id, which matches a subscription to its plan card; the token dialog shows
// `displayName`. `name` is the subscriber's optional name for the new subscription.
async function subscribe(orgId, apiId, planName, planId, displayName, name) {
    const planDisplayName = displayName || planName;
    try {
        const body = { artifactId: apiId, subscriptionPlanId: planId };
        if (name) body.name = name;

        const response = await fetch(apiPortalApi.root('/subscriptions'), {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
            body: JSON.stringify(body),
        });

        const responseData = await response.json();

        if (response.ok) {
            window.__subscriptionChanged = true;
            window.existingSubscriptions = window.existingSubscriptions || [];
            window.existingSubscriptions.push({
                subscriptionId: responseData.subscriptionId,
                subscriptionPlanName: responseData.subscriptionPlanName || planName,
                policyName: planId,
                name: responseData.name || null,
                createdAt: responseData.createdAt || new Date().toISOString(),
                status: 'ACTIVE'
            });
            const modalId = 'planModal-' + apiId;
            const modalEl = document.getElementById(modalId);
            const isTokenBased = (modalEl && modalEl.dataset.hasSubscriptionToken === 'true') || !!responseData.subscriptionToken;
            if (isTokenBased) {
                const token = responseData.subscriptionToken;
                if (modalEl && modalEl.style.display && modalEl.style.display !== 'none') {
                    try {
                        showSubscriptionTokenInModal(apiId, token, planDisplayName);
                    } catch (e) {
                        await showSubscriptionTokenModal(token, planDisplayName);
                    }
                } else {
                    await showSubscriptionTokenModal(token, planDisplayName);
                }
            } else {
                await refreshLandingPageSubscriptions();
            }
        } else {
            await showAlert(`Failed to subscribe: ${responseData.description || 'Unknown error'}`, 'error');
        }
    } catch (error) {
        await showAlert(`Error while subscribing: ${error.message}`, 'error');
    }
}

async function handlePlanSubscription(btnElement) {
    const orgId = btnElement.dataset.orgId;
    const apiId = btnElement.dataset.apiId;
    const planName = btnElement.dataset.planName;
    const planId = btnElement.dataset.planId;
    const displayName = btnElement.dataset.displayName;

    // If a modal exists for this API and the button is NOT inside it, open the modal.
    // If the button IS inside the modal, proceed directly to subscribe.
    const modalId = 'planModal-' + apiId;
    const modalEl = document.getElementById(modalId);
    if (modalEl && !btnElement.closest('#' + modalId)) {
        loadModal(modalId);
        return;
    }

    // A user may hold any number of subscriptions to the same API and plan, so Subscribe always
    // creates a new subscription with its own token. Changing the plan of an existing one is the
    // Switch plan action of its Manage dialog.
    let name = null;
    if (typeof window.askSubscriptionName === 'function') {
        const answer = await window.askSubscriptionName(btnElement);
        if (answer === undefined) {
            btnElement.classList.remove('aov-btn-loading');
            return;
        }
        name = answer;
    }
    showSubscribeButtonLoading(btnElement);
    await subscribe(orgId, apiId, planName, planId, displayName, name);
}

async function toggleSubscriptionStatus(orgId, subscriptionId, newStatus) {
    try {
        const response = await fetch(apiPortalApi.root(`/subscriptions/${encodeURIComponent(subscriptionId)}`), {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
            body: JSON.stringify({ status: newStatus }),
        });

        if (response.ok) {
            window.__subscriptionChanged = true;
            await showAlert(`Subscription ${newStatus === 'ACTIVE' ? 'activated' : 'deactivated'} successfully!`, 'success');
            refreshModalOrReload(orgId);
        } else {
            const responseData = await response.json();
            await showAlert(`Failed to update subscription: ${responseData.description || 'Unknown error'}`, 'error');
        }
    } catch (error) {
        await showAlert(`Error: ${error.message}`, 'error');
    }
}

function confirmDeleteSubscription(orgId, subscriptionId) {
    if (typeof openWarningModal !== 'function') {
        showAlert('Confirmation dialog is not available. Please refresh the page.', 'error');
        return;
    }
    openWarningModal('DeleteSubscription', orgId, subscriptionId, '', '', '', '');
}

async function executeDeleteSubscription(orgId, subscriptionId) {
    try {
        const response = await fetch(apiPortalApi.root(`/subscriptions/${encodeURIComponent(subscriptionId)}`), {
            method: 'DELETE',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
        });

        if (response.ok) {
            window.__subscriptionChanged = true;
            await showAlert('Subscription deleted successfully!', 'success');
            refreshModalOrReload(orgId);
        } else {
            const responseData = await response.json().catch(() => ({}));
            await showAlert(`Failed to delete subscription: ${responseData.description || 'Unknown error'}`, 'error');
        }
    } catch (error) {
        await showAlert(`Error: ${error.message}`, 'error');
    }
}

async function runPendingPlanSwitch(orgId, apiId, planName, displayName, subscriptionId) {
    const btnElement = window.__pendingPlanSwitchBtn;
    const planId = btnElement ? btnElement.dataset.planId : undefined;
    window.__pendingPlanSwitchBtn = null;

    if (btnElement && typeof showSubscribeButtonLoading === 'function') {
        showSubscribeButtonLoading(btnElement);
    }

    try {
        const response = await fetch(
            apiPortalApi.root(`/subscriptions/${encodeURIComponent(subscriptionId)}/change-plan`),
            {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
                body: JSON.stringify({ artifactId: apiId, planId }),
            }
        );

        if (response.ok) {
            window.__subscriptionChanged = true;
            await showAlert(`Switched to "${displayName}" successfully!`, 'success');
            refreshModalOrReload(orgId);
        } else {
            const errorData = await response.json().catch(() => ({}));
            await showAlert(`Failed to switch plan: ${errorData.description || 'Unknown error'}`, 'error');
        }
    } catch (error) {
        await showAlert(`Error during plan change: ${error.message}`, 'error');
    }
}

function refreshModalOrReload(orgId) {
    // If inside a visible modal, re-render its content instead of reloading the page
    var visibleModal = document.querySelector('.modal.custom-modal[style*="flex"]');
    if (visibleModal && visibleModal.id && typeof prepareSubscriptionModal === 'function') {
        prepareSubscriptionModal(visibleModal.id);
        return;
    }
    // On the landing page, refresh inline without full reload
    if (document.getElementById('subscriptionPlans')) {
        refreshLandingPageSubscriptions();
        return;
    }
    window.location.reload();
}

// GET /subscriptions returns one page at a time (20 items unless asked for more, 100 at
// most). A developer can hold any number of subscriptions to one API, so read every page:
// a page that replaced its list with only the first would drop the rest from view.
// The list is ordered by creation, oldest first. A subscription added or removed ahead of the
// rows already read shifts every later row by one, and the count can stay the same when one is
// added and another removed. So each later page starts one row early, on the last row already
// read: a page that does not start on that row, or whose total differs from the first page's,
// starts the read over. A set that keeps changing rejects after a few tries rather than
// returning a list with rows missing or repeated.
// Resolves to the first page's body with `list` holding every subscription; rejects if any
// page fails.
var SUBSCRIPTION_PAGE_SIZE = 100;
var SUBSCRIPTION_READ_ATTEMPTS = 3;
async function fetchAllSubscriptions(apiId) {
    for (var attempt = 0; attempt < SUBSCRIPTION_READ_ATTEMPTS; attempt++) {
        var read = await readSubscriptionPages(apiId);
        if (read) return read;
    }
    throw new Error('Subscriptions kept changing while they were read');
}

// One pass over every page. Resolves to null when the list changed partway.
async function readSubscriptionPages(apiId) {
    var first = null;
    var firstTotal;
    var all = [];
    for (;;) {
        var offset = first ? all.length - 1 : 0;
        var resp = await fetch(apiPortalApi.root('/subscriptions?artifactId=' + encodeURIComponent(apiId)
            + '&limit=' + SUBSCRIPTION_PAGE_SIZE + '&offset=' + offset),
            { headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() } });
        if (!resp.ok) throw new Error('Failed to fetch subscriptions');
        var page = await resp.json();
        var items = (page && page.list) || [];
        var total = page && page.pagination ? page.pagination.total : undefined;
        var fresh = items;
        if (!first) {
            first = page || {};
            firstTotal = total;
        } else {
            var last = all[all.length - 1];
            if (total !== firstTotal || !items[0] || items[0].subscriptionId !== last.subscriptionId) return null;
            fresh = items.slice(1);
        }
        all = all.concat(fresh);
        // A page with no new rows also ends the loop, so it cannot spin on a total it never reaches.
        if (fresh.length === 0 || typeof total !== 'number' || all.length >= total) break;
    }
    return Object.assign({}, first, { list: all });
}

async function refreshLandingPageSubscriptions() {
    var planBtn = document.querySelector('#subscriptionPlans [data-api-id]');
    var orgId = window.__subscriptionOrgId || (planBtn && planBtn.dataset.orgId);
    if (!orgId) { window.location.reload(); return; }

    var apiId = planBtn ? planBtn.dataset.apiId : null;
    if (!apiId) { window.location.reload(); return; }

    try {
        var data = await fetchAllSubscriptions(apiId);
        var existing = data.list;

        // Update window state
        window.existingSubscriptions = existing.map(function(s) {
            return {
                subscriptionId: s.subscriptionId, subscriptionPlanName: s.subscriptionPlanName,
                policyName: s.subscriptionPlanId, name: s.name || null, createdAt: s.createdAt || null, status: s.status,
            };
        });
        window.__tokenMeta = window.__tokenMeta || {};
        existing.forEach(function(sub) {
            window.__tokenMeta[sub.subscriptionId] = { maskedToken: sub.maskedToken, subscriptionPlanName: sub.subscriptionPlanName, policyName: sub.subscriptionPlanId, status: sub.status };
        });

        // Re-render existing subscriptions table
        var existingSection = document.querySelector('#subscriptionPlans .existing-subscriptions');
        if (existing.length > 0) {
            if (!existingSection) {
                existingSection = document.createElement('div');
                existingSection.className = 'existing-subscriptions mb-4';
                var plansHeader = document.querySelector('#subscriptionPlans .container-header');
                if (plansHeader) {
                    plansHeader.parentNode.insertBefore(existingSection, plansHeader);
                } else {
                    document.querySelector('#subscriptionPlans .container-fluid').prepend(existingSection);
                }
            }
            var modalEl = document.getElementById('planModal-' + apiId);
            var isTokenBased = (modalEl && modalEl.dataset.hasSubscriptionToken === 'true') || existing.some(function(s) { return !!s.subscriptionToken; });

            existingSection.innerHTML = '<div class="container-header mb-4">Subscriptions</div>';
            var table = document.createElement('table');
            table.className = 'table';
            var headerHtml = '<thead><tr><th>Plan</th><th>Name</th><th>Status</th>';
            if (isTokenBased) headerHtml += '<th>Subscription Token</th>';
            headerHtml += '<th>Actions</th></tr></thead><tbody></tbody>';
            table.innerHTML = headerHtml;
            var tbody = table.querySelector('tbody');
            existing.forEach(function(sub) {
                var tr = document.createElement('tr');

                // Plan name cell
                var tdPlan = document.createElement('td');
                tdPlan.textContent = sub.subscriptionPlanName || '';
                tr.appendChild(tdPlan);

                // Name cell: a user may hold several subscriptions to one plan. User input, so text only.
                var tdName = document.createElement('td');
                tdName.textContent = sub.name || '\u2014';
                tr.appendChild(tdName);

                // Status cell
                var tdStatus = document.createElement('td');
                var badge = document.createElement('span');
                badge.className = 'badge ' + (sub.status === 'ACTIVE' ? 'bg-success' : 'bg-secondary');
                badge.textContent = sub.status || '';
                tdStatus.appendChild(badge);
                tr.appendChild(tdStatus);

                // Token cell — only for token-based subscription APIs
                if (isTokenBased) {
                    var tdToken = document.createElement('td');
                    var tokenDisplay = document.createElement('div');
                    tokenDisplay.className = 'token-display';
                    var code = document.createElement('code');
                    code.className = 'masked-token';
                    code.id = 'token-' + sub.subscriptionId;
                    code.dataset.revealed = 'false';
                    code.textContent = '****';
                    var revealBtn = document.createElement('button');
                    revealBtn.className = 'btn btn-sm btn-outline-secondary';
                    revealBtn.title = 'Reveal token';
                    revealBtn.innerHTML = '<i class="bi bi-eye"></i>';
                    revealBtn.dataset.subscriptionId = sub.subscriptionId;
                    revealBtn.addEventListener('click', function() { toggleTokenVisibility(this.dataset.subscriptionId); });
                    var copyBtn = document.createElement('button');
                    copyBtn.className = 'copy-btn';
                    copyBtn.title = 'Copy token';
                    copyBtn.innerHTML = '<span class="copy-btn-icon"><i class="bi bi-copy"></i></span><span class="copy-btn-check"><i class="bi bi-check"></i> Copied</span>';
                    copyBtn.dataset.subscriptionId = sub.subscriptionId;
                    copyBtn.addEventListener('click', function() { copySubscriptionToken(this, this.dataset.subscriptionId); });
                    tokenDisplay.appendChild(code);
                    tokenDisplay.appendChild(revealBtn);
                    tokenDisplay.appendChild(copyBtn);
                    tdToken.appendChild(tokenDisplay);
                    tr.appendChild(tdToken);
                }

                // Actions cell
                var tdActions = document.createElement('td');
                var newStatus = sub.status === 'ACTIVE' ? 'INACTIVE' : 'ACTIVE';
                var toggleBtn = document.createElement('button');
                toggleBtn.className = 'btn btn-sm btn-outline-warning';
                toggleBtn.innerHTML = sub.status === 'ACTIVE' ? '<i class="bi bi-pause-circle"></i>' : '<i class="bi bi-play-circle"></i>';
                toggleBtn.dataset.orgId = orgId;
                toggleBtn.dataset.subscriptionId = sub.subscriptionId;
                toggleBtn.dataset.newStatus = newStatus;
                toggleBtn.addEventListener('click', function() {
                    toggleSubscriptionStatus(this.dataset.orgId, this.dataset.subscriptionId, this.dataset.newStatus);
                });
                var deleteBtn = document.createElement('button');
                deleteBtn.className = 'btn btn-sm btn-outline-danger';
                deleteBtn.innerHTML = '<i class="bi bi-trash"></i>';
                deleteBtn.dataset.orgId = orgId;
                deleteBtn.dataset.subscriptionId = sub.subscriptionId;
                deleteBtn.addEventListener('click', function() {
                    confirmDeleteSubscription(this.dataset.orgId, this.dataset.subscriptionId);
                });
                tdActions.appendChild(toggleBtn);
                tdActions.appendChild(deleteBtn);
                tr.appendChild(tdActions);

                tbody.appendChild(tr);
            });
            existingSection.appendChild(table);
        } else if (existingSection) {
            existingSection.remove();
        }

        // Every plan keeps Subscribe, which adds another subscription; the ribbons count them.
        window.updatePlanCardCounts();
    } catch (e) {
        window.location.reload();
    }
}

function copySubscriptionToken(btn, subscriptionId) {
    (async function() {
        try {
            const token = await fetchTokenIfNeeded(subscriptionId);
            if (!token) return;
            try { navigator.clipboard.writeText(token).catch(function(){}); } catch(e) {}
            if (!btn) return;
            btn.classList.add('copy-btn--copied');
            if (btn._copyTimer) clearTimeout(btn._copyTimer);
            btn._copyTimer = setTimeout(function() { btn.classList.remove('copy-btn--copied'); }, 1600);
        } catch (e) {}
    })();
}

function toggleTokenVisibility(subscriptionId) {
    (async function() {
        const tokenEl = document.getElementById('token-' + subscriptionId);
        if (!tokenEl) return;
        if (tokenEl.dataset.revealed === 'true') {
            // hide and show masked value from token meta if available
            const meta = (window.__tokenMeta || {})[subscriptionId];
            tokenEl.textContent = meta && meta.maskedToken ? meta.maskedToken : '****';
            tokenEl.dataset.revealed = 'false';
            return;
        }

        try {
            const fullToken = await fetchTokenIfNeeded(subscriptionId);
            if (!fullToken) return;
            tokenEl.textContent = fullToken;
            tokenEl.dataset.revealed = 'true';
        } catch (e) {
            // noop
        }
    })();
}

const _tokenCache = {};

async function fetchTokenIfNeeded(subscriptionId) {
    if (_tokenCache[subscriptionId]) return _tokenCache[subscriptionId];
    const existing = (window.__tokenMap || {})[subscriptionId];
    if (existing && typeof existing === 'string' && !existing.startsWith('****')) {
        _tokenCache[subscriptionId] = existing;
        return existing;
    }
    const orgId = window.__subscriptionOrgId;
    if (!orgId) return null;
    try {
        const resp = await fetch(apiPortalApi.root(`/subscriptions/${encodeURIComponent(subscriptionId)}`), { headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() } });
        if (!resp.ok) return null;
        const data = await resp.json();
        const token = data.subscriptionToken;
        if (!token) return null;
        _tokenCache[subscriptionId] = token;
        window.__tokenMap = window.__tokenMap || {};
        window.__tokenMap[subscriptionId] = token;
        return token;
    } catch (e) {
        return null;
    }
}

// Keep the token caches fetchTokenIfNeeded reads (the private _tokenCache, checked
// first, and window.__tokenMap) in sync after a token is regenerated, so a later
// reveal/copy returns the new token instead of the stale cached one. Pass a falsy
// token to invalidate the cached entry instead.
window.__updateSubscriptionTokenCache = function (subscriptionId, token) {
    if (!subscriptionId) return;
    window.__tokenMap = window.__tokenMap || {};
    if (token) {
        _tokenCache[subscriptionId] = token;
        window.__tokenMap[subscriptionId] = token;
    } else {
        delete _tokenCache[subscriptionId];
        delete window.__tokenMap[subscriptionId];
    }
};

function showSubscriptionTokenModal(token, planName) {
    return new Promise((resolve) => {
        const overlay = document.createElement('div');
        overlay.className = 'modal custom-modal';
        overlay.style.display = 'flex';

        const safeplanName = document.createElement('span');
        safeplanName.textContent = planName;

        const safeToken = document.createElement('code');
        safeToken.textContent = token;
        safeToken.className = 'flex-grow-1 p-2 bg-light border rounded';
        safeToken.style.wordBreak = 'break-all';

        overlay.innerHTML = `
            <div class="modal-dialog" role="document">
                <div class="modal-content custom-modal-content">
                    <div class="custom-modal-header">
                        <h2 class="custom-modal-title m-0">Subscription Created</h2>
                        <button type="button" class="btn-close" id="closeTokenModal"></button>
                    </div>
                    <div class="custom-modal-body">
                        <p>Your subscription to the <strong id="planNameDisplay"></strong> plan has been created successfully.</p>
                        <p class="mb-2"><strong>Subscription Token:</strong></p>
                        <div class="d-flex align-items-center gap-2 mb-3" id="tokenContainer"></div>
                        <div class="alert alert-warning mb-0">
                            <i class="bi bi-exclamation-triangle"></i>
                            Use this token as the <code>Subscription-Key</code> header when invoking the API.
                        </div>
                    </div>
                </div>
            </div>
        `;

        document.body.appendChild(overlay);

        overlay.querySelector('#planNameDisplay').textContent = planName;

        const tokenContainer = overlay.querySelector('#tokenContainer');
        tokenContainer.appendChild(safeToken);

        const copyBtn = document.createElement('button');
        copyBtn.className = 'copy-btn';
        copyBtn.title = 'Copy token';
        copyBtn.innerHTML = '<span class="copy-btn-icon"><i class="bi bi-copy"></i></span><span class="copy-btn-check"><i class="bi bi-check"></i> Copied</span>';
        copyBtn.addEventListener('click', function() {
            try { navigator.clipboard.writeText(token).catch(function(){}); } catch(e) {}
            this.classList.add('copy-btn--copied');
            if (this._copyTimer) clearTimeout(this._copyTimer);
            this._copyTimer = setTimeout(() => { this.classList.remove('copy-btn--copied'); }, 1600);
        });
        tokenContainer.appendChild(copyBtn);

        overlay.querySelector('#closeTokenModal').addEventListener('click', () => {
            overlay.remove();
            if (window.__subscriptionChanged) {
                window.__subscriptionChanged = false;
                if (document.getElementById('subscriptionPlans')) {
                    refreshLandingPageSubscriptions();
                } else {
                    window.location.reload();
                }
            }
            resolve();
        });
    });
}

function showSubscriptionTokenInModal(apiId, token, planName) {
    const area = document.getElementById('subscriptionTokenArea-' + apiId);
    if (!area) {
        return showSubscriptionTokenModal(token, planName);
    }

    area.innerHTML = '';
    const wrapper = document.createElement('div');
    wrapper.className = 'p-3 mb-3 border rounded bg-light';

    const title = document.createElement('div');
    title.innerHTML = `<strong>Subscription Created</strong> — ${escapeHtml(planName)}`;

    const tokenBlock = document.createElement('div');
    tokenBlock.className = 'd-flex gap-2 align-items-center mt-2';
    const code = document.createElement('code');
    code.textContent = token;
    code.style.wordBreak = 'break-all';
    code.className = 'p-2 bg-white border rounded flex-grow-1';

    const copyBtn = document.createElement('button');
    copyBtn.className = 'copy-btn';
    copyBtn.title = 'Copy token';
    copyBtn.innerHTML = '<span class="copy-btn-icon"><i class="bi bi-copy"></i></span><span class="copy-btn-check"><i class="bi bi-check"></i> Copied</span>';
    copyBtn.addEventListener('click', function() {
        try { navigator.clipboard.writeText(token).catch(function(){}); } catch(e) {}
        this.classList.add('copy-btn--copied');
        if (this._copyTimer) clearTimeout(this._copyTimer);
        this._copyTimer = setTimeout(() => { this.classList.remove('copy-btn--copied'); }, 1600);
    });

    tokenBlock.appendChild(code);
    tokenBlock.appendChild(copyBtn);
    wrapper.appendChild(title);
    wrapper.appendChild(tokenBlock);

    const info = document.createElement('div');
    info.className = 'alert alert-warning mt-2 mb-0';
    info.innerHTML = '<i class="bi bi-exclamation-triangle"></i> Use this token as the <code>Subscription-Key</code> header when invoking the API.';
    wrapper.appendChild(info);

    area.appendChild(wrapper);
    area.style.display = 'block';

    // Refresh the subscriptions/plans below the token with updated data
    const modalEl = area.closest('.modal');
    if (modalEl && modalEl.id && typeof prepareSubscriptionModal === 'function') {
        window.__preserveTokenArea = true;
        prepareSubscriptionModal(modalEl.id);
    }
}

function escapeHtml(unsafe) {
    return String(unsafe).replace(/[&<>"'`]/g, function (m) { return ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":"&#39;","`":"&#96;"})[m]; });
}


/* ── Several subscriptions per API ──────────────────────────────────────────────
 * A user may hold any number of subscriptions to the same API and plan. Each has an optional
 * name, a label the user chooses (not unique), shown in place of the plan name. These helpers
 * are shared by the API and MCP landing pages. Names are user input: they are only ever written
 * with textContent, never innerHTML.
 */

// The plan a subscription is on, as the plan cards' data-policy-name holds it.
function subscriptionMatchesPlan(sub, planId) {
    if (!sub || !planId) return false;
    return sub.policyName ? sub.policyName === planId : sub.subscriptionPlanName === planId;
}

// The plan card of a subscription, or null. Compares data-policy-name directly, so a plan id is
// never built into a selector.
function subscriptionPlanCard(sub) {
    var cards = document.querySelectorAll('#subscriptionPlans .aov-plan-card[data-policy-name]');
    for (var i = 0; i < cards.length; i++) {
        if (subscriptionMatchesPlan(sub, cards[i].dataset.policyName)) return cards[i];
    }
    return null;
}

// Whether a subscription is on a paid plan (its card has data-paid). A paid subscription is
// stopped by unsubscribing, and the server never switches it to another plan.
window.subscriptionOnPaidPlan = function (sub) {
    var card = subscriptionPlanCard(sub);
    return !!(card && card.hasAttribute('data-paid'));
};

// The name a subscription is shown with: its own name, or its plan's when it has none.
window.subscriptionLabel = function (sub) {
    return (sub && (sub.name || sub.subscriptionPlanName || sub.policyName)) || 'Subscription';
};

// True only when the page says naming works (data-subscription-names="true"): the default
// partials render it from the server's column check. A customised theme that predates names
// renders no attribute, and its database may lack the display_name column (Postgres or SQL
// Server without the updated schema script), where the server refuses any name. So a missing
// attribute means no naming UI at all, which is how such a theme behaved before.
window.subscriptionNamesEnabled = function () {
    var section = document.getElementById('subscriptionPlans');
    return !!section && section.dataset.subscriptionNames === 'true';
};

// The free plans of this API, from the plan cards: [{ value: planId, label: display name, detail:
// limit text }]. The server switches a subscription only between free plans, so a paid plan
// (data-paid) is never offered.
function landingPlanOptions() {
    var options = [];
    document.querySelectorAll('#subscriptionPlans .aov-plan-card[data-policy-name]').forEach(function (card) {
        if (card.hasAttribute('data-paid')) return;
        var id = card.dataset.policyName;
        var nameEl = card.querySelector('.aov-plan-name');
        var limitEl = card.querySelector('.aov-plan-limit');
        options.push({
            value: id,
            label: (nameEl && nameEl.textContent.trim()) || id,
            detail: limitEl ? limitEl.textContent.replace(/\s+/g, ' ').trim() : '',
        });
    });
    return options;
}

/**
 * Opens a small dialog with one text field. Resolves with the field's value, or undefined when
 * the user cancels.
 */
window.openSubscriptionFormDialog = function (opts) {
    return new Promise(function (resolve) {
        var overlay = document.createElement('div');
        overlay.className = 'mc-overlay sub-form-overlay';
        overlay.setAttribute('role', 'dialog');
        overlay.setAttribute('aria-modal', 'true');
        overlay.setAttribute('aria-label', opts.title);

        var box = document.createElement('div');
        box.className = 'mc-unsub-dialog sub-form-dialog';
        var title = document.createElement('h2');
        title.className = 'mc-unsub-title';
        title.textContent = opts.title;
        box.appendChild(title);
        if (opts.description) {
            var desc = document.createElement('p');
            desc.className = 'mc-unsub-desc';
            desc.textContent = opts.description;
            box.appendChild(desc);
        }

        var fieldId = 'subFormField-' + Math.random().toString(36).slice(2);
        if (opts.label) {
            var label = document.createElement('label');
            label.className = 'sub-form-label';
            label.htmlFor = fieldId;
            label.textContent = opts.label;
            box.appendChild(label);
        }
        var field = document.createElement('input');
        field.type = 'text';
        field.maxLength = opts.maxLength || 255;
        field.value = opts.value || '';
        field.placeholder = opts.placeholder || '';
        field.autocomplete = 'off';
        field.id = fieldId;
        field.className = 'form-control sub-form-field';
        box.appendChild(field);

        var actions = document.createElement('div');
        actions.className = 'mc-unsub-actions';
        var cancel = document.createElement('button');
        cancel.type = 'button';
        cancel.className = 'dp-btn dp-btn--outline';
        cancel.textContent = 'Cancel';
        var confirm = document.createElement('button');
        confirm.type = 'button';
        confirm.className = 'dp-btn dp-btn--primary';
        confirm.textContent = opts.confirmLabel || 'Save';
        actions.appendChild(cancel);
        actions.appendChild(confirm);
        box.appendChild(actions);
        overlay.appendChild(box);

        var previousFocus = document.activeElement;
        function close(value) {
            document.removeEventListener('keydown', onKey, true);
            overlay.remove();
            if (previousFocus && typeof previousFocus.focus === 'function') previousFocus.focus();
            resolve(value);
        }
        function onKey(e) {
            if (e.key === 'Escape') { e.stopPropagation(); close(undefined); }
            else if (e.key === 'Enter' && e.target === field) { e.preventDefault(); close(field.value); }
        }
        cancel.addEventListener('click', function () { close(undefined); });
        confirm.addEventListener('click', function () { close(field.value); });
        overlay.addEventListener('click', function (e) { if (e.target === overlay) close(undefined); });
        document.addEventListener('keydown', onKey, true);

        document.body.appendChild(overlay);
        field.focus();
        field.select();
    });
};

/**
 * Asks for the name of a new subscription, prefilled with the plan name ("Gold", then "Gold 2",
 * ...). Resolves with the name, null for none, or undefined when the user cancels.
 */
window.askSubscriptionName = async function (btn) {
    if (!window.subscriptionNamesEnabled()) return null;
    var planId = btn.dataset.planId || btn.dataset.planName;
    var planLabel = btn.dataset.displayName || planId || 'Subscription';
    var held = (window.existingSubscriptions || []).filter(function (s) {
        return subscriptionMatchesPlan(s, planId) || (!s.policyName && s.subscriptionPlanName === planLabel);
    }).length;
    var value = await window.openSubscriptionFormDialog({
        title: 'Subscribe to the ' + planLabel + ' plan',
        description: held > 0
            ? 'You already have ' + held + ' subscription' + (held > 1 ? 's' : '') + ' on this plan. A new subscription gets its own token.'
            : 'The name helps you tell your subscriptions apart. You can change it later.',
        label: 'Subscription name (optional)',
        value: held > 0 ? planLabel + ' ' + (held + 1) : planLabel,
        confirmLabel: 'Subscribe',
    });
    if (value === undefined) return undefined;
    value = value.trim();
    return value ? value.slice(0, 255) : null;
};

/**
 * Marks each plan card with how many of the user's subscriptions are on it: the ribbon reads
 * "SUBSCRIBED", "SUBSCRIBED ×2", or "SUSPENDED" when all of them are suspended.
 */
window.updatePlanCardCounts = function () {
    var subs = window.existingSubscriptions || [];
    document.querySelectorAll('#subscriptionPlans .aov-plan-card[data-policy-name]').forEach(function (card) {
        var planId = card.dataset.policyName;
        var onPlan = subs.filter(function (s) { return subscriptionMatchesPlan(s, planId); });
        var allSuspended = onPlan.length > 0 && onPlan.every(function (s) { return s.status === 'INACTIVE'; });
        card.classList.toggle('aov-plan-card--subscribed', onPlan.length > 0);
        card.classList.toggle('aov-plan-card--suspended', allSuspended);
        var label = card.querySelector('.aov-plan-ribbon-label');
        if (label && onPlan.length > 0) {
            label.textContent = allSuspended ? 'SUSPENDED' : 'SUBSCRIBED' + (onPlan.length > 1 ? ' ×' + onPlan.length : '');
        }
    });
};

/**
 * Lists the user's subscriptions to this API as a table section at the bottom of the page's main
 * column (below Endpoints and the API content): name, plan, status, masked token, and a Manage
 * button that calls onManage(subscriptionId), where the subscription can be renamed. A theme
 * without a main column gets it below the plan cards instead.
 */
window.renderSubscriptionList = function (onManage) {
    var plans = document.getElementById('subscriptionPlans');
    var main = document.querySelector('.aov-body-main');
    if (!plans && !main) return;
    var subs = (window.existingSubscriptions || []).slice();
    var list = document.getElementById('subscriptionList');
    if (subs.length === 0) {
        if (list) list.remove();
        return;
    }
    if (!list) {
        list = document.createElement('section');
        list.id = 'subscriptionList';
        list.className = 'aov-section sub-list';
        (main || plans).appendChild(list);
    }
    list.textContent = '';

    var header = document.createElement('div');
    header.className = 'aov-section-header';
    var heading = document.createElement('h2');
    heading.className = 'aov-section-title';
    heading.textContent = 'Your subscriptions';
    var count = document.createElement('span');
    count.className = 'aov-section-count';
    count.textContent = subs.length + (subs.length === 1 ? ' subscription' : ' subscriptions');
    header.appendChild(heading);
    header.appendChild(count);
    list.appendChild(header);

    var wrap = document.createElement('div');
    wrap.className = 'sub-table-wrap';
    var table = document.createElement('table');
    table.className = 'sub-table';
    var thead = document.createElement('thead');
    var headRow = document.createElement('tr');
    ['Name', 'Plan', 'Status', 'Token', ''].forEach(function (label) {
        var th = document.createElement('th');
        th.textContent = label;
        headRow.appendChild(th);
    });
    thead.appendChild(headRow);
    table.appendChild(thead);
    var tbody = document.createElement('tbody');

    subs.sort(function (a, b) { return String(a.createdAt || '').localeCompare(String(b.createdAt || '')); });
    subs.forEach(function (sub) {
        var tr = document.createElement('tr');
        tr.dataset.subscriptionId = sub.subscriptionId;

        var tdName = document.createElement('td');
        var nameCell = document.createElement('div');
        nameCell.className = 'sub-name-cell';
        var name = document.createElement('span');
        name.className = 'sub-table-name' + (sub.name ? '' : ' sub-table-name--unnamed');
        name.textContent = window.subscriptionLabel(sub);
        nameCell.appendChild(name);
        tdName.appendChild(nameCell);

        var tdPlan = document.createElement('td');
        tdPlan.textContent = sub.subscriptionPlanName || sub.policyName || '';

        var tdStatus = document.createElement('td');
        var badge = document.createElement('span');
        var suspended = sub.status === 'INACTIVE';
        badge.className = 'mc-manage-status-badge ' + (suspended ? 'mc-manage-status-badge--suspended' : 'mc-manage-status-badge--active');
        badge.textContent = suspended ? 'Suspended' : 'Active';
        tdStatus.appendChild(badge);

        var tdToken = document.createElement('td');
        var meta = (window.__tokenMeta || {})[sub.subscriptionId];
        var code = document.createElement('code');
        code.className = 'mc-inline-code';
        code.textContent = (meta && meta.maskedToken) || '••••';
        tdToken.appendChild(code);

        var tdAction = document.createElement('td');
        tdAction.className = 'sub-table-action';
        var manage = document.createElement('button');
        manage.type = 'button';
        manage.className = 'dp-btn dp-btn--outline sub-list-manage';
        manage.textContent = 'Manage';
        manage.dataset.subscriptionId = sub.subscriptionId;
        manage.addEventListener('click', function () { onManage(sub.subscriptionId); });
        tdAction.appendChild(manage);

        [tdName, tdPlan, tdStatus, tdToken, tdAction].forEach(function (td) { tr.appendChild(td); });
        tbody.appendChild(tr);
    });
    table.appendChild(tbody);
    wrap.appendChild(table);
    list.appendChild(wrap);
};

// Saves a subscription's name; an empty value clears it. Resolves with the subscription, or null.
window.saveSubscriptionName = async function (sub, value) {
    value = String(value || '').trim().slice(0, 255);
    try {
        var resp = await fetch(apiPortalApi.root('/subscriptions/' + encodeURIComponent(sub.subscriptionId)), {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
            body: JSON.stringify({ name: value || null }),
        });
        if (!resp.ok) {
            var err = await resp.json().catch(function () { return {}; });
            await showAlert('Failed to rename subscription: ' + (err.description || err.message || 'Unknown error'), 'error');
            return null;
        }
        var data = await resp.json();
        sub.name = data.name || null;
        (window.existingSubscriptions || []).forEach(function (s) {
            if (s.subscriptionId === sub.subscriptionId) s.name = sub.name;
        });
        return sub;
    } catch (e) {
        await showAlert('Error: ' + e.message, 'error');
        return null;
    }
};

/**
 * Moves a subscription to another plan of the same API; its token stays the same. Updates the
 * subscription in existingSubscriptions and resolves with it, or rejects with a message to show.
 */
window.switchSubscriptionPlan = async function (sub, plan) {
    var resp;
    try {
        resp = await fetch(apiPortalApi.root('/subscriptions/' + encodeURIComponent(sub.subscriptionId) + '/change-plan'), {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
            body: JSON.stringify({ planId: plan.value }),
        });
    } catch (e) {
        throw new Error('Could not reach the server. Try again.', { cause: e });
    }
    if (!resp.ok) {
        var err = await resp.json().catch(function () { return {}; });
        throw new Error('Failed to switch plan: ' + (err.description || err.message || 'Unknown error'));
    }
    var data = await resp.json().catch(function () { return {}; });
    var planName = data.subscriptionPlanName || plan.label;
    [sub].concat(window.existingSubscriptions || []).forEach(function (s) {
        if (s.subscriptionId !== sub.subscriptionId) return;
        s.policyName = plan.value;
        s.subscriptionPlanName = planName;
    });
    var meta = (window.__tokenMeta || {})[sub.subscriptionId];
    if (meta) {
        meta.policyName = plan.value;
        meta.subscriptionPlanName = planName;
    }
    return sub;
};

function iconButton(className, icon, label) {
    var btn = document.createElement('button');
    btn.type = 'button';
    btn.className = className;
    btn.title = label;
    btn.setAttribute('aria-label', label);
    var i = document.createElement('i');
    i.className = 'bi bi-' + icon;
    btn.appendChild(i);
    return btn;
}

/**
 * Makes a manage modal's title editable in place and adds a Switch plan action, once. The pencil
 * beside the title turns it into a text field: Enter, the check button or leaving the field saves;
 * Escape or the cross cancels; an empty name clears it, so the plan name shows again. The landing
 * page passes the modal, a function returning the subscription it currently shows, and a
 * callback for after a rename or a plan switch.
 */
window.addSubscriptionManageActions = function (modal, currentSub, onChanged) {
    if (!modal || modal.querySelector('.sub-manage-extra, .sub-title-row')) return;

    var title = modal.querySelector('.mc-manage-plan-name');
    if (title && window.subscriptionNamesEnabled()) {
        var row = document.createElement('div');
        row.className = 'sub-title-row';
        title.parentNode.insertBefore(row, title);
        row.appendChild(title);
        var pencil = iconButton('sub-rename-btn', 'pencil', 'Rename subscription');
        row.appendChild(pencil);

        var editor = document.createElement('div');
        editor.className = 'sub-title-editor';
        editor.hidden = true;
        var input = document.createElement('input');
        input.type = 'text';
        input.className = 'sub-title-input';
        input.maxLength = 255;
        input.autocomplete = 'off';
        input.setAttribute('aria-label', 'Subscription name');
        var save = iconButton('sub-rename-btn sub-rename-btn--save', 'check-lg', 'Save name');
        var cancel = iconButton('sub-rename-btn', 'x-lg', 'Cancel');
        editor.appendChild(input);
        editor.appendChild(save);
        editor.appendChild(cancel);
        row.parentNode.insertBefore(editor, row.nextSibling);

        var editing = null;
        var saving = false;
        function stopEditing() {
            editing = null;
            editor.hidden = true;
            row.hidden = false;
        }
        async function finish(commit) {
            if (!editing || saving) return;
            var sub = editing;
            var value = input.value.trim();
            if (!commit || value === (sub.name || '')) {
                stopEditing();
                if (commit) pencil.focus();
                return;
            }
            saving = true;
            input.disabled = true;
            var saved = await window.saveSubscriptionName(sub, value);
            saving = false;
            input.disabled = false;
            // The dialog may have closed meanwhile, or now show another subscription: then the
            // editor is left alone, and onChanged only redraws the list for this one.
            var stillEditing = editing === sub;
            if (!saved) {
                if (stillEditing) input.focus();
                return;
            }
            if (stillEditing) stopEditing();
            onChanged(saved);
            if (stillEditing) pencil.focus();
        }

        pencil.addEventListener('click', function () {
            var sub = currentSub();
            if (!sub) return;
            editing = sub;
            input.value = sub.name || '';
            input.placeholder = sub.subscriptionPlanName || sub.policyName || '';
            row.hidden = true;
            editor.hidden = false;
            input.focus();
            input.select();
        });
        input.addEventListener('keydown', function (e) {
            if (e.key === 'Enter') { e.preventDefault(); finish(true); }
            else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); finish(false); pencil.focus(); }
        });
        // Pressing the dialog's close button or its backdrop blurs the field before the click that
        // closes the dialog: that blur cancels the edit instead of saving it.
        var closing = false;
        modal.addEventListener('mousedown', function (e) {
            closing = !!editing && (e.target === modal
                || !!(e.target.closest && e.target.closest('.mc-modal-close')));
        }, true);
        input.addEventListener('blur', function () {
            var cancelled = closing;
            closing = false;
            finish(!cancelled);
        });
        // mousedown would blur the field first and save; keep focus so the button decides.
        [save, cancel].forEach(function (b) { b.addEventListener('mousedown', function (e) { e.preventDefault(); }); });
        save.addEventListener('click', function () { finish(true); });
        cancel.addEventListener('click', function () { finish(false); pencil.focus(); });

        // Closing the dialog drops the edit, even one being saved: the save still completes for
        // its own subscription, but the dialog may be opened for another one before it does.
        new MutationObserver(function () {
            if (modal.style.display === 'none' && editing) stopEditing();
        }).observe(modal, { attributes: true, attributeFilter: ['style'] });
    }

    var actions = modal.querySelector('.mc-manage-actions');
    if (actions && landingPlanOptions().length > 1) {
        var extra = document.createElement('div');
        extra.className = 'mc-manage-actions sub-manage-extra';
        var btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'dp-btn mc-manage-action-btn sub-manage-action-btn';
        var i = document.createElement('i');
        i.className = 'bi bi-arrow-left-right';
        btn.appendChild(i);
        btn.appendChild(document.createTextNode(' Switch plan'));
        extra.appendChild(btn);
        actions.parentNode.insertBefore(extra, actions.nextSibling);
        addPlanPicker(modal, actions.parentNode, btn, currentSub, onChanged);

        // A paid subscription is never switched to another plan, so the action shows only for a
        // free one. Checked each time the dialog opens. An inline style, because the row's
        // display rule would override the hidden attribute.
        var updateSwitchAction = function () {
            var sub = currentSub();
            extra.style.display = sub && !window.subscriptionOnPaidPlan(sub) ? '' : 'none';
        };
        new MutationObserver(function () {
            if (modal.style.display !== 'none') updateSwitchAction();
        }).observe(modal, { attributes: true, attributeFilter: ['style'] });
        updateSwitchAction();
    }
};

/**
 * The Switch plan step of a manage modal. It replaces the modal's body in place, so no second
 * dialog opens on top: the plans as radio options with the current one marked and disabled, then
 * Back and Switch plan. Back, Escape or closing the modal returns to the normal body.
 */
function addPlanPicker(modal, body, openBtn, currentSub, onChanged) {
    var picker = document.createElement('div');
    picker.className = 'sub-plan-picker';
    picker.hidden = true;
    var heading = document.createElement('h3');
    heading.className = 'sub-plan-picker-title';
    heading.id = 'subPlanPickerTitle-' + (modal.id || 'manage');
    heading.textContent = 'Switch plan';
    var desc = document.createElement('p');
    desc.className = 'sub-plan-picker-desc';
    desc.textContent = 'Moves this subscription to another plan. Its token stays the same.';
    var list = document.createElement('div');
    list.className = 'sub-plan-options';
    list.style.display = 'flex';
    list.style.flexDirection = 'column';
    list.style.gap = '0.5rem';
    list.setAttribute('role', 'radiogroup');
    list.setAttribute('aria-labelledby', heading.id);
    var error = document.createElement('p');
    error.className = 'sub-plan-picker-error';
    error.setAttribute('role', 'alert');
    error.hidden = true;
    var buttons = document.createElement('div');
    buttons.className = 'sub-plan-picker-actions';
    buttons.style.display = 'flex';
    buttons.style.justifyContent = 'flex-end';
    buttons.style.gap = '0.75rem';
    buttons.style.marginTop = '1.25rem';
    var back = document.createElement('button');
    back.type = 'button';
    back.className = 'dp-btn dp-btn--outline';
    back.textContent = 'Back';
    var confirm = document.createElement('button');
    confirm.type = 'button';
    confirm.className = 'dp-btn dp-btn--primary';
    confirm.textContent = 'Switch plan';
    buttons.appendChild(back);
    buttons.appendChild(confirm);
    [heading, desc, list, error, buttons].forEach(function (el) { picker.appendChild(el); });
    body.appendChild(picker);

    var open = false;
    var busy = false;
    var pickerSub = null; // the subscription the open picker switches
    var session = 0; // counts each show and hide, so a late result knows the picker moved on
    var hiddenSiblings = [];
    var radioName = 'subPlanChoice-' + (modal.id || 'manage');

    function selected() {
        var checked = list.querySelector('input:checked');
        return checked ? checked._plan : null;
    }
    function show() {
        var sub = currentSub();
        if (!sub) return;
        pickerSub = sub;
        session++;
        var current = sub.policyName || '';
        list.textContent = '';
        var first = null;
        landingPlanOptions().forEach(function (plan) {
            var isCurrent = plan.value === current;
            var option = document.createElement('label');
            option.className = 'sub-plan-option' + (isCurrent ? ' sub-plan-option--current' : '');
            // Layout basics inline as well, so the options stay one per line and readable on a
            // theme whose own landing stylesheet lacks the sub-plan-option rules.
            option.style.display = 'flex';
            option.style.alignItems = 'center';
            option.style.gap = '0.75rem';
            var radio = document.createElement('input');
            radio.type = 'radio';
            radio.name = radioName;
            radio.disabled = isCurrent;
            radio._plan = plan;
            if (!isCurrent && !first) { first = radio; radio.checked = true; }
            var name = document.createElement('span');
            name.className = 'sub-plan-option-name';
            name.textContent = plan.label;
            option.appendChild(radio);
            option.appendChild(name);
            if (isCurrent) {
                var tag = document.createElement('span');
                tag.className = 'sub-plan-option-tag';
                tag.textContent = 'Current';
                option.appendChild(tag);
            }
            if (plan.detail) {
                var detail = document.createElement('span');
                detail.className = 'sub-plan-option-detail';
                detail.style.marginLeft = 'auto';
                detail.textContent = plan.detail;
                option.appendChild(detail);
            }
            list.appendChild(option);
        });
        error.hidden = true;
        confirm.disabled = !first;
        open = true;
        // Hide the normal body with inline styles rather than a stylesheet rule, so the step
        // still replaces it on a theme that overrides the landing stylesheet.
        hiddenSiblings = [];
        Array.prototype.forEach.call(body.children, function (el) {
            if (el === picker) return;
            hiddenSiblings.push({ el: el, display: el.style.display });
            el.style.display = 'none';
        });
        picker.hidden = false;
        (first || back).focus();
    }
    function hide(refocus) {
        if (!open) return;
        open = false;
        pickerSub = null;
        session++;
        picker.hidden = true;
        hiddenSiblings.forEach(function (h) { h.el.style.display = h.display; });
        hiddenSiblings = [];
        if (refocus) openBtn.focus();
    }
    // The picker switches the subscription it was opened for, never whichever one the dialog
    // shows later. If the dialog closes while a switch is pending, the result still updates that
    // subscription's row, but the picker, the heading and focus belong to whatever is open now.
    async function submit() {
        var sub = pickerSub;
        var plan = selected();
        if (busy || !sub || !plan) return;
        var started = session;
        busy = true;
        confirm.disabled = true;
        back.disabled = true;
        error.hidden = true;
        try {
            await window.switchSubscriptionPlan(sub, plan);
            if (session === started) hide(true);
            onChanged(sub);
        } catch (e) {
            if (session === started) {
                error.textContent = e.message;
                error.hidden = false;
            } else {
                await showAlert(e.message, 'error');
            }
        } finally {
            busy = false;
            confirm.disabled = false;
            back.disabled = false;
        }
    }

    openBtn.addEventListener('click', show);
    back.addEventListener('click', function () { hide(true); });
    confirm.addEventListener('click', submit);
    picker.addEventListener('keydown', function (e) {
        if (e.key === 'Escape' && !busy) { e.preventDefault(); e.stopPropagation(); hide(true); }
    });
    // Closing the modal leaves the picker, even with a switch pending.
    new MutationObserver(function () {
        if (modal.style.display === 'none') hide(false);
    }).observe(modal, { attributes: true, attributeFilter: ['style'] });
}
