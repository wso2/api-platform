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
 * KIND, either express or implied.  See the License for the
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
  var loadError = readJson('cfg-subscriptions-load-error', false) === true;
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
  function isMcp(s) { return String(s.artifactType || '').toLowerCase() === MCP_TYPE.toLowerCase(); }
  // The Type column, by the subscription's artifactType, in the words the subscriber's own
  // Subscriptions page uses (the apiTypeLabel helper): MCP, REST, GraphQL and so on.
  var TYPE_LABELS = { mcp: 'MCP', restapi: 'REST', rest: 'REST', graphql: 'GraphQL', soap: 'SOAP', ws: 'WebSocket', websubapi: 'WebSub' };
  function typeLabel(s) {
    var type = String(s.artifactType || '');
    return TYPE_LABELS[type.toLowerCase()] || type || 'REST';
  }
  function typePill(s) {
    return '<span class="sub-kind-pill' + (isMcp(s) ? ' sub-kind-pill--mcp' : '') + '">' + esc(typeLabel(s)) + '</span>';
  }
  // The type filter offers the types there are, by the same words as the column.
  (function fillTypes() {
    var seen = {};
    subs.forEach(function (s) { seen[typeLabel(s)] = true; });
    Object.keys(seen).sort().forEach(function (label) {
      var opt = document.createElement('option');
      opt.value = label;
      opt.textContent = label;
      typeSel.appendChild(opt);
    });
  }());

  function matches(s) {
    var q = (search.value || '').trim().toLowerCase();
    if (q) {
      var hay = [s.createdBy, artifactLabel(s), s.artifactId, s.subscriptionPlanName].join(' ').toLowerCase();
      if (hay.indexOf(q) === -1) return false;
    }
    if (typeSel.value && typeLabel(s) !== typeSel.value) return false;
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

  // One kebab per row, like Manage APIs; its menu names each action in the colours of the
  // subscriber's own buttons (Switch plan, Suspend / Resume, Unsubscribe).
  function actionsCell(s) {
    var id = esc(s.subscriptionId);
    var paidNote = 'A paid subscription is changed by its subscriber through checkout; you can unsubscribe it.';
    var suspend = s.status === 'ACTIVE';
    var planItem = '<button type="button" role="menuitem" class="cfg-dropdown-item cfg-subs-menu-item--switch cfg-sub-plan-btn" data-id="' + id + '"'
      + (s.paid ? ' disabled title="' + esc(paidNote) + '"' : '') + '><i class="bi bi-arrow-left-right"></i> Switch plan</button>';
    var statusItem = '<button type="button" role="menuitem" class="cfg-dropdown-item cfg-sub-status-btn '
      + (suspend ? 'cfg-subs-menu-item--suspend' : 'cfg-subs-menu-item--resume') + '" data-id="' + id + '"'
      + (s.paid ? ' disabled title="A paid subscription can\'t be suspended; unsubscribe it to stop it."' : '')
      + '><i class="bi ' + (suspend ? 'bi-pause-circle' : 'bi-play-circle') + '"></i> ' + (suspend ? 'Suspend' : 'Resume') + '</button>';
    var delItem = s.endsAt ? '' : '<div class="cfg-dropdown-divider"></div>'
      + '<button type="button" role="menuitem" class="cfg-dropdown-item cfg-dropdown-item--danger cfg-sub-delete-btn" data-id="' + id + '">'
      + '<i class="bi bi-trash"></i> Unsubscribe</button>';
    return '<button type="button" class="cfg-action-btn cfg-subs-menu-trigger" aria-label="Subscription actions"'
      + ' aria-haspopup="menu" aria-expanded="false"><i class="bi bi-three-dots-vertical"></i></button>'
      + '<div class="cfg-dropdown cfg-subs-menu" role="menu">' + planItem + statusItem + delItem + '</div>';
  }

  function row(s) {
    var planName = s.subscriptionPlanName || s.subscriptionPlanId || '—';
    var plan = '<span class="cfg-subs-plan-name" title="' + esc(planName) + '">' + esc(planName) + '</span>'
      + (s.subscriptionPlanDeprecated ? ' <span class="cfg-plan-deprecated-badge" title="Kept for its subscriptions; not offered for new ones">Deprecated</span>' : '')
      + (s.paid ? ' <span class="cfg-plan-deprecated-badge">Paid</span>' : '');
    return '<tr data-id="' + esc(s.subscriptionId) + '">'
      + '<td><div class="cfg-cell-name" title="' + esc(s.createdBy || '') + '">' + esc(s.createdBy || '—') + '</div></td>'
      + '<td><div class="cfg-cell-name" title="' + esc(artifactLabel(s)) + '">' + esc(artifactLabel(s)) + '</div></td>'
      + '<td>' + typePill(s) + '</td>'
      + '<td><div class="cfg-subs-plan">' + plan + '</div></td>'
      + '<td>' + statusCell(s) + '</td>'
      + '<td>' + esc(dateText(s.createdAt)) + '</td>'
      + '<td class="cfg-cell-actions">' + actionsCell(s) + '</td>'
      + '</tr>';
  }

  function render() {
    closeMenu();
    var shown = subs.filter(matches);
    if (loadError) {
      tbody.innerHTML = '<tr><td colspan="7" class="cfg-tbl-empty">The subscriptions couldn\'t be loaded. '
        + '<button type="button" class="cfg-btn-secondary cfg-btn-sm" id="cfg-subs-reload">Reload</button></td></tr>';
      var reload = document.getElementById('cfg-subs-reload');
      if (reload) reload.addEventListener('click', function () { window.location.reload(); });
    } else if (subs.length === 0) {
      tbody.innerHTML = '<tr><td colspan="7" class="cfg-tbl-empty">No subscriptions yet. They appear here when someone subscribes to an API or MCP server.</td></tr>';
    } else if (shown.length === 0) {
      tbody.innerHTML = '<tr><td colspan="7" class="cfg-tbl-empty">No subscriptions match these filters.</td></tr>';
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

  /*
   * The filters as menus in the settings' own style, alike: a native select draws the browser's menu,
   * and for plans lists every plan of the organization at once. A menu shows about ten options and
   * scrolls; the plan one has a box to filter them (`noun`). The select stays (hidden) and keeps the
   * value; choosing an option sets it and sends its change event.
   */
  function filterPicker(select, noun) {
    var combo = document.createElement('div');
    combo.className = 'cfg-subs-filter-combo';
    var trigger = document.createElement('button');
    trigger.type = 'button';
    trigger.className = 'form-select cfg-subs-filter cfg-subs-filter-trigger';
    trigger.setAttribute('aria-haspopup', 'listbox');
    trigger.setAttribute('aria-expanded', 'false');
    trigger.setAttribute('aria-label', select.getAttribute('aria-label') || 'Filter');
    var menu = document.createElement('div');
    menu.className = 'cfg-view-combo-menu';
    menu.hidden = true;
    var searchRow = document.createElement('div');
    searchRow.className = 'cfg-view-combo-search';
    var icon = document.createElement('i');
    icon.className = 'bi bi-search';
    icon.setAttribute('aria-hidden', 'true');
    var filter = document.createElement('input');
    filter.type = 'text';
    filter.className = 'cfg-view-combo-input';
    filter.placeholder = 'Filter ' + noun + '…';
    filter.setAttribute('aria-label', 'Filter ' + noun);
    filter.autocomplete = 'off';
    searchRow.append(icon, filter);
    var list = document.createElement('div');
    list.className = 'cfg-view-combo-list';
    list.setAttribute('role', 'listbox');
    list.setAttribute('aria-label', trigger.getAttribute('aria-label'));
    list.id = select.id + '-listbox';
    trigger.setAttribute('aria-controls', list.id);
    var empty = document.createElement('div');
    empty.className = 'cfg-view-combo-empty';
    empty.textContent = 'No ' + noun + ' match';
    empty.hidden = true;
    if (noun) menu.append(searchRow, list, empty);
    else menu.append(list);

    var options = Array.prototype.map.call(select.options, function (o) {
      var item = document.createElement('div');
      item.className = 'cfg-view-combo-option';
      item.setAttribute('role', 'option');
      item.tabIndex = -1;
      item.dataset.value = o.value;
      var check = document.createElement('i');
      check.className = 'bi bi-check2';
      check.setAttribute('aria-hidden', 'true');
      var text = document.createElement('span');
      text.textContent = o.textContent;
      item.append(check, text);
      list.appendChild(item);
      return { item: item, label: o.textContent, value: o.value };
    });

    function sync() {
      var chosen = options.filter(function (o) { return o.value === select.value; })[0] || options[0];
      trigger.textContent = chosen ? chosen.label : '';
      options.forEach(function (o) {
        var on = o === chosen;
        o.item.classList.toggle('selected', on);
        o.item.setAttribute('aria-selected', on ? 'true' : 'false');
      });
    }
    function visible() { return options.filter(function (o) { return !o.item.hidden; }); }
    function applyFilter() {
      var q = filter.value.trim().toLowerCase();
      // The first option ("All …") stays, so a filter can always be cleared.
      options.forEach(function (o) { o.item.hidden = q !== '' && o.value !== '' && o.label.toLowerCase().indexOf(q) === -1; });
      empty.hidden = visible().length > 1 || q === '';
    }
    function open() {
      menu.hidden = false;
      trigger.setAttribute('aria-expanded', 'true');
      filter.value = '';
      applyFilter();
      var chosen = list.querySelector('.selected');
      if (chosen) chosen.scrollIntoView({ block: 'nearest' });
      if (noun) filter.focus();
      else if (chosen) chosen.focus();
    }
    function close(focusTrigger) {
      if (menu.hidden) return;
      menu.hidden = true;
      trigger.setAttribute('aria-expanded', 'false');
      if (focusTrigger) trigger.focus();
    }
    function choose(value) {
      close(true);
      if (select.value === value) return;
      select.value = value;
      sync();
      select.dispatchEvent(new Event('change'));
    }
    function move(from, step) {
      var shown = visible();
      if (!shown.length) return;
      var i = shown.findIndex(function (o) { return o.item === from; });
      shown[i === -1 ? (step > 0 ? 0 : shown.length - 1) : Math.max(0, Math.min(shown.length - 1, i + step))].item.focus();
    }

    trigger.addEventListener('click', function () { if (menu.hidden) open(); else close(true); });
    trigger.addEventListener('keydown', function (e) {
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); open(); }
    });
    filter.addEventListener('input', applyFilter);
    filter.addEventListener('keydown', function (e) {
      if (e.key === 'ArrowDown') { e.preventDefault(); move(null, 1); }
      else if (e.key === 'Enter') {
        e.preventDefault();
        // The first match, or with no search the first option. A search that matches no plan leaves only
        // "All plans" showing; Enter then keeps the current filter rather than clearing it.
        var first = filter.value.trim() ? visible()[1] : visible()[0];
        if (first) choose(first.value);
      }
      else if (e.key === 'Escape') { e.preventDefault(); close(true); }
    });
    list.addEventListener('click', function (e) {
      var item = e.target.closest('[role="option"]');
      if (item) choose(item.dataset.value);
    });
    list.addEventListener('keydown', function (e) {
      var item = e.target.closest('[role="option"]');
      if (!item) return;
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); move(item, e.key === 'ArrowDown' ? 1 : -1); }
      else if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); choose(item.dataset.value); }
      else if (e.key === 'Escape') { e.preventDefault(); close(true); }
    });
    combo.addEventListener('keydown', function (e) { if (e.key === 'Tab') close(false); });
    document.addEventListener('click', function (e) { if (!combo.contains(e.target)) close(false); });

    select.hidden = true;
    select.parentNode.insertBefore(combo, select);
    combo.append(trigger, menu, select);
    sync();
  }
  filterPicker(typeSel);
  filterPicker(planSel, 'plans');
  filterPicker(statusSel);

  /* ── REST calls: the same endpoints a subscriber uses ── */
  function subUrl(id, suffix) {
    return window.apiPortalApi.root('/subscriptions/' + encodeURIComponent(id) + (suffix || ''));
  }
  var REQUEST_TIMEOUT_MS = 30000;
  async function send(method, url, body) {
    var headers = { 'X-CSRF-Token': window.apiPortalApi.csrfToken() };
    if (body) headers['Content-Type'] = 'application/json';
    // The deadline covers the response body too, so a stalled answer ends the request and its dialog
    // can be closed. The server may still have made the change, so the message says to reload.
    var aborter = new AbortController();
    var timer = setTimeout(function () { aborter.abort(); }, REQUEST_TIMEOUT_MS);
    var res, data;
    try {
      res = await fetch(url, { method: method, headers: headers, body: body ? JSON.stringify(body) : undefined, signal: aborter.signal });
      data = await res.json().catch(function (err) {
        if (aborter.signal.aborted) throw err;
        return {};
      });
    } catch (err) {
      if (aborter.signal.aborted) {
        throw new Error('the server did not answer in time. Reload the page to see whether the change was made before trying again', { cause: err });
      }
      throw err;
    } finally {
      clearTimeout(timer);
    }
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

  var MODALS = ['cfg-sub-plan-modal', 'cfg-sub-status-modal', 'cfg-sub-delete-modal'];
  // The control that opened the dialog gets focus back when it closes.
  var opener = null;
  function modal(id) { return document.getElementById(id); }
  function focusables(el) {
    return Array.prototype.filter.call(
      el.querySelectorAll('button, select, input, textarea, a[href], [tabindex]:not([tabindex="-1"])'),
      function (f) { return !f.disabled && f.offsetParent !== null; });
  }
  function open(id) {
    opener = document.activeElement;
    modal(id).style.display = 'flex';
    var f = focusables(modal(id));
    // Start on the plan list, or on Cancel, so a stray Enter never suspends or unsubscribes.
    var start = f.filter(function (x) { return x.tagName === 'SELECT' || /-cancel$/.test(x.id); })[0] || f[0];
    if (start) start.focus();
  }
  // A dialog whose request is in flight stays open: Cancel, Escape and the backdrop do nothing until
  // the request ends, so its completion never closes or reloads over another dialog.
  var busy = false;
  function close(id, force) {
    if (busy && !force) return;
    modal(id).style.display = 'none';
    pending = null;
    if (opener && document.contains(opener)) opener.focus();
    opener = null;
  }
  function openModal() {
    return MODALS.filter(function (id) { return modal(id).style.display === 'flex'; })[0];
  }
  MODALS.forEach(function (id) {
    modal(id).addEventListener('click', function (e) { if (e.target === this) close(id); });
  });
  document.addEventListener('keydown', function (e) {
    var id = openModal();
    if (!id) return;
    if (e.key === 'Escape') { close(id); return; }
    if (e.key !== 'Tab') return;
    // Keep Tab inside the open dialog.
    var f = focusables(modal(id));
    if (!f.length) return;
    var first = f[0], last = f[f.length - 1];
    if (e.shiftKey && (document.activeElement === first || !modal(id).contains(document.activeElement))) {
      e.preventDefault(); last.focus();
    } else if (!e.shiftKey && (document.activeElement === last || !modal(id).contains(document.activeElement))) {
      e.preventDefault(); first.focus();
    }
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
          var why = p.deprecated ? ' (deprecated)'
            : (p.pricingUnknown ? ' (pricing unavailable)' : (p.paid ? ' (paid)' : ''));
          return '<option value="' + esc(p.id) + '"' + (why ? ' disabled' : '') + '>' + esc(p.name || p.id) + why + '</option>';
        }).join('')
      : '<option value="" disabled>This API offers no other plan</option>';
    var firstFree = options.filter(function (p) { return !p.deprecated && !p.paid && !p.pricingUnknown; })[0];
    planSelect.value = firstFree ? firstFree.id : '';
    planConfirm.disabled = !firstFree;
    document.getElementById('cfg-sub-plan-who').textContent = s.createdBy || 'this subscriber';
    document.getElementById('cfg-sub-plan-api').textContent = artifactLabel(s);
    pending = s;
    open('cfg-sub-plan-modal');
  }
  // While a request is in flight, Confirm stays disabled whatever is selected.
  planSelect.addEventListener('change', function () { if (!busy) planConfirm.disabled = !planSelect.value; });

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

  // The menu is placed against the window (position: fixed), so the table's sideways scroll
  // cannot clip it on the last rows. It opens above the trigger when there is no room below.
  var openMenu = null;
  function closeMenu() {
    if (!openMenu) return;
    openMenu.menu.style.display = 'none';
    openMenu.trigger.setAttribute('aria-expanded', 'false');
    openMenu = null;
  }
  function toggleMenu(trigger) {
    var menu = trigger.parentElement.querySelector('.cfg-subs-menu');
    var wasOpen = openMenu && openMenu.menu === menu;
    closeMenu();
    if (wasOpen || !menu) return;
    menu.style.display = 'flex';
    var r = trigger.getBoundingClientRect();
    var h = menu.offsetHeight;
    var below = r.bottom + 4 + h <= window.innerHeight;
    menu.style.top = (below ? r.bottom + 4 : Math.max(8, r.top - 4 - h)) + 'px';
    menu.style.left = Math.max(8, r.right - menu.offsetWidth) + 'px';
    trigger.setAttribute('aria-expanded', 'true');
    openMenu = { menu: menu, trigger: trigger };
    var first = menu.querySelector('.cfg-dropdown-item:not(:disabled)');
    if (first) first.focus({ preventScroll: true });
  }
  document.addEventListener('click', function (e) {
    if (openMenu && !openMenu.menu.contains(e.target) && !openMenu.trigger.contains(e.target)) closeMenu();
  });
  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape' && openMenu) { var t = openMenu.trigger; closeMenu(); t.focus(); }
  });
  window.addEventListener('resize', closeMenu);
  window.addEventListener('scroll', closeMenu, true);

  tbody.addEventListener('click', function (e) {
    var trigger = e.target.closest('.cfg-subs-menu-trigger');
    if (trigger) {
      // Kept from the page-wide handler in settings-apis.js, which closes every .cfg-dropdown.
      e.stopPropagation();
      if (!busy) toggleMenu(trigger);
      return;
    }
    // No new action while one is in flight, or while its success message and reload, or its
    // error message, are showing.
    if (busy) return;
    var btn = e.target.closest('button[data-id]');
    if (!btn || btn.disabled) return;
    // The menu item is about to be hidden, so hand focus to the row's trigger first: the dialog
    // records it as its opener and returns focus there on Cancel or Escape.
    var rowTrigger = openMenu && openMenu.trigger;
    closeMenu();
    if (rowTrigger) rowTrigger.focus({ preventScroll: true });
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
    if (busy || !s || !planSelect.value) return;
    withButtonBusy(this, 'Changing…', async function () {
      busy = true;
      try {
        await send('POST', subUrl(s.subscriptionId, '/change-plan'), { artifactId: s.artifactId, planId: planSelect.value });
        close('cfg-sub-plan-modal', true);
        await done('Plan changed.');
      } catch (err) { await showAlert('Plan change failed: ' + err.message, 'error'); busy = false; }
    });
  });

  document.getElementById('cfg-sub-status-confirm').addEventListener('click', function () {
    var s = pending;
    if (busy || !s) return;
    var suspend = s.status === 'ACTIVE';
    withButtonBusy(this, suspend ? 'Suspending…' : 'Resuming…', async function () {
      busy = true;
      try {
        await send('PUT', subUrl(s.subscriptionId), { status: suspend ? 'INACTIVE' : 'ACTIVE' });
        close('cfg-sub-status-modal', true);
        await done(suspend ? 'Subscription suspended.' : 'Subscription resumed.');
      } catch (err) { await showAlert((suspend ? 'Suspend' : 'Resume') + ' failed: ' + err.message, 'error'); busy = false; }
    });
  });

  document.getElementById('cfg-sub-delete-confirm').addEventListener('click', function () {
    var s = pending;
    if (busy || !s) return;
    withButtonBusy(this, 'Unsubscribing…', async function () {
      busy = true;
      try {
        var data = await send('DELETE', subUrl(s.subscriptionId));
        close('cfg-sub-delete-modal', true);
        await done(data.endsAt ? 'Cancelled. The subscription stays active until ' + dateText(data.endsAt) + '.' : 'Unsubscribed.');
      } catch (err) { await showAlert('Unsubscribe failed: ' + err.message, 'error'); busy = false; }
    });
  });

  render();
}());
