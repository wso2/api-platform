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

// Settings > Subscriptions: every subscription in the organization, for an admin. The rows come from
// #cfg-subscriptions-data (the page is rendered for admins only); the actions call the same REST
// endpoints a subscriber uses, which let an admin act on any subscription in the organization.
(function () {
  var tbody = document.getElementById('cfg-subs-tbody');
  if (!tbody) return;

  function readJson(id, fallback) {
    try {
      var el = document.getElementById(id);
      return el ? JSON.parse(el.textContent || '') : fallback;
    } catch (e) { return fallback; }
  }

  var subs = readJson('cfg-subscriptions-data', []) || [];
  var offers = readJson('cfg-subscription-offers-data', {}) || {};
  var byId = {};
  subs.forEach(function (s) { byId[s.subscriptionId] = s; });

  var MCP_TYPE = 'Mcp';
  var search = document.getElementById('cfg-subs-search');
  var typeSel = document.getElementById('cfg-subs-type');
  var planSel = document.getElementById('cfg-subs-plan');
  var statusSel = document.getElementById('cfg-subs-status');
  var countEl = document.getElementById('cfg-subs-count');

  function esc(v) {
    return String(v == null ? '' : v).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }
  function dateText(iso) {
    if (!iso) return '';
    var d = new Date(iso);
    return isNaN(d) ? '' : d.toLocaleDateString('en-US', { year: 'numeric', month: 'short', day: 'numeric' });
  }
  function artifactLabel(s) { return s.artifactName || s.artifactId || ''; }
  function isMcp(s) { return s.artifactType === MCP_TYPE; }

  function matches(s) {
    var q = (search.value || '').trim().toLowerCase();
    if (q) {
      var hay = [s.createdBy, artifactLabel(s), s.artifactId, s.subscriptionPlanName].join(' ').toLowerCase();
      if (hay.indexOf(q) === -1) return false;
    }
    if (typeSel.value === 'mcp' && !isMcp(s)) return false;
    if (typeSel.value === 'api' && isMcp(s)) return false;
    if (planSel.value && s.subscriptionPlanId !== planSel.value) return false;
    if (statusSel.value && s.status !== statusSel.value) return false;
    return true;
  }

  function statusCell(s) {
    if (s.endsAt) {
      return '<span class="cfg-status-badge cfg-status-draft" title="Cancelled with the billing provider">'
        + '<span class="cfg-status-dot"></span>Ends ' + esc(dateText(s.endsAt)) + '</span>';
    }
    return s.status === 'ACTIVE'
      ? '<span class="cfg-status-badge cfg-status-published"><span class="cfg-status-dot"></span>Active</span>'
      : '<span class="cfg-status-badge cfg-status-draft"><span class="cfg-status-dot"></span>Suspended</span>';
  }

  function actionsCell(s) {
    var id = esc(s.subscriptionId);
    var paidNote = 'A paid subscription is changed by its subscriber through checkout; you can unsubscribe it.';
    var planBtn = '<button type="button" class="cfg-icon-btn cfg-sub-plan-btn" data-id="' + id + '"'
      + (s.paid ? ' disabled title="' + esc(paidNote) + '"' : ' title="Change plan"')
      + ' aria-label="Change plan"><i class="bi bi-arrow-left-right"></i></button>';
    var suspend = s.status === 'ACTIVE';
    var statusBtn = '<button type="button" class="cfg-icon-btn cfg-sub-status-btn" data-id="' + id + '"'
      + (s.paid ? ' disabled title="A paid subscription can\'t be suspended; unsubscribe it to stop it."'
                : ' title="' + (suspend ? 'Suspend' : 'Resume') + '"')
      + ' aria-label="' + (suspend ? 'Suspend' : 'Resume') + '"><i class="bi ' + (suspend ? 'bi-pause-circle' : 'bi-play-circle') + '"></i></button>';
    var delBtn = s.endsAt ? '' : '<button type="button" class="cfg-icon-btn cfg-icon-btn--danger cfg-sub-delete-btn" data-id="' + id + '"'
      + ' title="Unsubscribe" aria-label="Unsubscribe"><i class="bi bi-x-circle"></i></button>';
    return '<div class="cfg-row-actions">' + planBtn + statusBtn + delBtn + '</div>';
  }

  function row(s) {
    var plan = esc(s.subscriptionPlanName || s.subscriptionPlanId || '—')
      + (s.subscriptionPlanDeprecated ? ' <span class="cfg-plan-deprecated-badge" title="Kept for its subscriptions; not offered for new ones">Deprecated</span>' : '')
      + (s.paid ? ' <span class="cfg-plan-deprecated-badge">Paid</span>' : '');
    return '<tr data-id="' + esc(s.subscriptionId) + '">'
      + '<td><div class="cfg-cell-name">' + esc(s.createdBy || '—') + '</div></td>'
      + '<td><div class="cfg-cell-name">' + esc(artifactLabel(s)) + '</div>'
      + '<div class="cfg-subs-type">' + (isMcp(s) ? 'MCP server' : 'API') + '</div></td>'
      + '<td><div class="cfg-subs-plan">' + plan + '</div></td>'
      + '<td>' + statusCell(s) + '</td>'
      + '<td>' + esc(dateText(s.createdAt)) + '</td>'
      + '<td>' + actionsCell(s) + '</td>'
      + '</tr>';
  }

  function render() {
    var shown = subs.filter(matches);
    if (subs.length === 0) {
      tbody.innerHTML = '<tr><td colspan="6" class="cfg-tbl-empty">No subscriptions yet. They appear here when someone subscribes to an API or MCP server.</td></tr>';
    } else if (shown.length === 0) {
      tbody.innerHTML = '<tr><td colspan="6" class="cfg-tbl-empty">No subscriptions match these filters.</td></tr>';
    } else {
      tbody.innerHTML = shown.map(row).join('');
    }
    countEl.textContent = subs.length === 0 ? ''
      : (shown.length === subs.length ? subs.length + (subs.length === 1 ? ' subscription' : ' subscriptions')
        : shown.length + ' of ' + subs.length + ' subscriptions');
  }

  [search, typeSel, planSel, statusSel].forEach(function (el) {
    el.addEventListener(el === search ? 'input' : 'change', render);
  });

  /* ── REST calls: the same endpoints a subscriber uses ── */
  function subUrl(id, suffix) {
    return window.apiPortalApi.root('/subscriptions/' + encodeURIComponent(id) + (suffix || ''));
  }
  async function send(method, url, body) {
    var headers = { 'X-CSRF-Token': window.apiPortalApi.csrfToken() };
    if (body) headers['Content-Type'] = 'application/json';
    var res = await fetch(url, { method: method, headers: headers, body: body ? JSON.stringify(body) : undefined });
    var data = await res.json().catch(function () { return {}; });
    if (!res.ok) {
      var detail = data.message || data.description || (data.errors && data.errors[0] && data.errors[0].message) || data.error || res.statusText;
      throw new Error(detail);
    }
    return data;
  }
  // Each action reloads the page, which reopens this panel (the URL keeps #cfg-subscriptions).
  async function done(message) {
    await showAlert(message, 'success');
    window.location.reload();
  }

  function modal(id) { return document.getElementById(id); }
  function open(id) { modal(id).style.display = 'flex'; }
  function close(id) { modal(id).style.display = 'none'; pending = null; }
  ['cfg-sub-plan-modal', 'cfg-sub-status-modal', 'cfg-sub-delete-modal'].forEach(function (id) {
    modal(id).addEventListener('click', function (e) { if (e.target === this) close(id); });
  });
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') return;
    ['cfg-sub-plan-modal', 'cfg-sub-status-modal', 'cfg-sub-delete-modal'].forEach(function (id) {
      if (modal(id).style.display === 'flex') close(id);
    });
  });

  var pending = null;
  var planSelect = document.getElementById('cfg-sub-plan-select');
  var planConfirm = document.getElementById('cfg-sub-plan-confirm');

  function openPlanModal(s) {
    // The plans the API offers that it can move to: current and free. A deprecated plan or a paid one is
    // listed but disabled, so the admin sees why it is not a choice.
    var options = (offers[s.artifactId] || []).filter(function (p) { return p.id !== s.subscriptionPlanId; });
    planSelect.innerHTML = options.length
      ? options.map(function (p) {
          var why = p.deprecated ? ' (deprecated)' : (p.paid ? ' (paid)' : '');
          return '<option value="' + esc(p.id) + '"' + (why ? ' disabled' : '') + '>' + esc(p.name || p.id) + why + '</option>';
        }).join('')
      : '<option value="" disabled>This API offers no other plan</option>';
    var firstFree = options.filter(function (p) { return !p.deprecated && !p.paid; })[0];
    planSelect.value = firstFree ? firstFree.id : '';
    planConfirm.disabled = !firstFree;
    document.getElementById('cfg-sub-plan-who').textContent = s.createdBy || 'this subscriber';
    document.getElementById('cfg-sub-plan-api').textContent = artifactLabel(s);
    pending = s;
    open('cfg-sub-plan-modal');
  }
  planSelect.addEventListener('change', function () { planConfirm.disabled = !planSelect.value; });

  function openStatusModal(s) {
    var suspend = s.status === 'ACTIVE';
    document.getElementById('cfg-sub-status-title').textContent = suspend ? 'Suspend subscription' : 'Resume subscription';
    document.getElementById('cfg-sub-status-icon').className = 'bi ' + (suspend ? 'bi-pause-circle' : 'bi-play-circle');
    var body = document.getElementById('cfg-sub-status-body');
    body.textContent = '';
    body.append(suspend ? 'Suspend ' : 'Resume ');
    var who = document.createElement('strong'); who.textContent = s.createdBy || 'this subscriber';
    var api = document.createElement('strong'); api.textContent = artifactLabel(s);
    body.append(who, "'s subscription to ", api, suspend
      ? '? Its token stops working at the gateways until you resume it. Nothing is deleted.'
      : '? Its token works at the gateways again.');
    var confirm = document.getElementById('cfg-sub-status-confirm');
    confirm.textContent = suspend ? 'Suspend' : 'Resume';
    confirm.className = suspend ? 'cfg-btn-danger' : 'cfg-btn-primary';
    pending = s;
    open('cfg-sub-status-modal');
  }

  function openDeleteModal(s) {
    var body = document.getElementById('cfg-sub-delete-body');
    body.textContent = '';
    var who = document.createElement('strong'); who.textContent = s.createdBy || 'this subscriber';
    var api = document.createElement('strong'); api.textContent = artifactLabel(s);
    body.append('Unsubscribe ', who, ' from ', api, s.paid
      ? '? The subscription is cancelled with the billing provider. A plan charged a flat fee stays active until the end of the period already paid for; a plan charged by usage ends now.'
      : "? Its token stops working at the gateways and the subscription is removed. This can't be undone.");
    pending = s;
    open('cfg-sub-delete-modal');
  }

  tbody.addEventListener('click', function (e) {
    var btn = e.target.closest('button[data-id]');
    if (!btn || btn.disabled) return;
    var s = byId[btn.dataset.id];
    if (!s) return;
    if (btn.classList.contains('cfg-sub-plan-btn')) openPlanModal(s);
    else if (btn.classList.contains('cfg-sub-status-btn')) openStatusModal(s);
    else if (btn.classList.contains('cfg-sub-delete-btn')) openDeleteModal(s);
  });

  document.getElementById('cfg-sub-plan-cancel').addEventListener('click', function () { close('cfg-sub-plan-modal'); });
  document.getElementById('cfg-sub-status-cancel').addEventListener('click', function () { close('cfg-sub-status-modal'); });
  document.getElementById('cfg-sub-delete-cancel').addEventListener('click', function () { close('cfg-sub-delete-modal'); });

  planConfirm.addEventListener('click', function () {
    var s = pending;
    if (!s || !planSelect.value) return;
    withButtonBusy(this, 'Changing…', async function () {
      try {
        await send('POST', subUrl(s.subscriptionId, '/change-plan'), { artifactId: s.artifactId, planId: planSelect.value });
        close('cfg-sub-plan-modal');
        await done('Plan changed.');
      } catch (err) { await showAlert('Plan change failed: ' + err.message, 'error'); }
    });
  });

  document.getElementById('cfg-sub-status-confirm').addEventListener('click', function () {
    var s = pending;
    if (!s) return;
    var suspend = s.status === 'ACTIVE';
    withButtonBusy(this, suspend ? 'Suspending…' : 'Resuming…', async function () {
      try {
        await send('PUT', subUrl(s.subscriptionId), { status: suspend ? 'INACTIVE' : 'ACTIVE' });
        close('cfg-sub-status-modal');
        await done(suspend ? 'Subscription suspended.' : 'Subscription resumed.');
      } catch (err) { await showAlert((suspend ? 'Suspend' : 'Resume') + ' failed: ' + err.message, 'error'); }
    });
  });

  document.getElementById('cfg-sub-delete-confirm').addEventListener('click', function () {
    var s = pending;
    if (!s) return;
    withButtonBusy(this, 'Unsubscribing…', async function () {
      try {
        var data = await send('DELETE', subUrl(s.subscriptionId));
        close('cfg-sub-delete-modal');
        await done(data.endsAt ? 'Cancelled. The subscription stays active until ' + dateText(data.endsAt) + '.' : 'Unsubscribed.');
      } catch (err) { await showAlert('Unsubscribe failed: ' + err.message, 'error'); }
    });
  });

  render();
}());
