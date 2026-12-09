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

/* Settings → Portal Access Keys (control plane key groups): create (key shown once),
   rotate (add a second key, shown once), remove one key, delete a group. */
(function () {
  var bindFormValidity = window.bindFormValidity || function () { return function () {}; };
  function el(id) { return document.getElementById(id); }
  if (!el('cfg-cpkeys')) return;

  var BASE = '/control-plane-key-groups';

  /* Times: relative ("3 days ago"), as on the OAuth2 Keys page. The
     server writes the full date as the text and the tooltip; this rewrites the text from
     the <time datetime> and keeps it fresh. */
  var DATE_FORMAT = { dateStyle: 'medium', timeStyle: 'short' };
  var RELATIVE_UNITS = [['year', 31536000], ['month', 2592000], ['day', 86400], ['hour', 3600], ['minute', 60]];
  function relativeTime(date) {
    var seconds = Math.round((date.getTime() - Date.now()) / 1000);
    if (Math.abs(seconds) < 60) return 'just now';
    for (var i = 0; i < RELATIVE_UNITS.length; i++) {
      var size = RELATIVE_UNITS[i][1];
      if (Math.abs(seconds) >= size) {
        var value = Math.round(seconds / size);
        try {
          return new Intl.RelativeTimeFormat(undefined, { numeric: 'auto' }).format(value, RELATIVE_UNITS[i][0]);
        } catch (e) {
          return Math.abs(value) + ' ' + RELATIVE_UNITS[i][0] + (Math.abs(value) === 1 ? '' : 's') + (value < 0 ? ' ago' : ' from now');
        }
      }
    }
    return 'just now';
  }
  function refreshTimestamps() {
    document.querySelectorAll('.cfg-cpkey-ts[datetime]').forEach(function (node) {
      var when = new Date(node.getAttribute('datetime'));
      if (!isNaN(when.getTime())) node.textContent = relativeTime(when);
    });
  }
  refreshTimestamps();
  setInterval(function () { if (!document.hidden) refreshTimestamps(); }, 60000);
  document.addEventListener('visibilitychange', function () { if (!document.hidden) refreshTimestamps(); });

  function show(id) { el(id).style.display = 'flex'; }
  function hide(id) { el(id).style.display = 'none'; }
  function reloadPanel() { window.location.hash = 'cfg-cpkeys'; window.location.reload(); }

  function api(method, path, body) {
    var headers = { 'X-CSRF-Token': window.apiPortalApi.csrfToken() };
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    return fetch(window.apiPortalApi.root(BASE + path), {
      method: method, headers: headers, body: body === undefined ? undefined : JSON.stringify(body),
    });
  }
  async function failMessage(res) {
    var err = await res.json().catch(function () { return {}; });
    return err.message || err.description || res.statusText;
  }

  /* Show a new raw key once. mode: 'create' | 'rotate'. */
  function showKey(name, key, mode) {
    /* The new key must be on top: close any other dialog of this panel first (e.g. the key's
       details, reopened by cancelling a rotation that was still saving). */
    ['cfg-cpkey-modal', 'cfg-cpkey-detail-modal', 'cfg-rotate-cpkey-modal', 'cfg-remove-cpkey-modal',
      'cfg-delete-cpkey-modal'].forEach(function (id) { if (el(id)) hide(id); });
    el('cpkey-created-name').textContent = name;
    el('cpkey-value').value = key || '';
    el('cpkey-created-next-create').style.display = mode === 'rotate' ? 'none' : '';
    el('cpkey-created-next-rotate').style.display = mode === 'rotate' ? '' : 'none';
    show('cfg-cpkey-created-modal');
    el('cpkey-value').select();
  }

  /* ── create ── */
  var syncSave = bindFormValidity(el('cfg-cpkey-modal-save'), ['cpkey-name'], function () {
    return el('cpkey-name').value.trim() !== '';
  });
  function openCreate() { el('cpkey-name').value = ''; syncSave(); show('cfg-cpkey-modal'); el('cpkey-name').focus(); }
  el('cfg-add-cpkey-btn').addEventListener('click', openCreate);
  /* At the per-organization limit, Create key is off and says why (the server refuses too). */
  (function () {
    var btn = el('cfg-add-cpkey-btn');
    var limit = parseInt(btn.dataset.limit, 10);
    var count = document.querySelectorAll('#cfg-cpkeys-tbody .cfg-cpkey-row').length;
    if (limit > 0 && count >= limit) {
      btn.disabled = true;
      btn.title = 'This organization has ' + limit + ' Portal Access Keys. Delete one you no longer use first.';
      /* Also as visible text: a disabled button can't be focused, and its tooltip isn't always shown. */
      var desc = document.querySelector('#cfg-cpkeys .cfg-panel-desc');
      if (desc) desc.textContent += ' This organization has reached the limit: delete a key you no longer use to create another.';
    }
  }());
  el('cfg-cpkey-modal-close').addEventListener('click', function () { hide('cfg-cpkey-modal'); });
  el('cfg-cpkey-modal-cancel').addEventListener('click', function () { hide('cfg-cpkey-modal'); });
  el('cfg-cpkey-modal').addEventListener('click', function (e) { if (e.target === this) hide('cfg-cpkey-modal'); });
  el('cpkey-name').addEventListener('keydown', function (e) { if (e.key === 'Enter') el('cfg-cpkey-modal-save').click(); });

  /* One change at a time (Create, Rotate, Remove, Delete), and none while a new key is on
     screen: a second Create or Rotate would replace the key shown once, and a Remove or Delete
     finishing would reload the page over it. (Typing in the name re-enables Save through
     bindFormValidity, so the button alone isn't enough.) Cleared when a request fails; after a
     key is issued it stays set until the page reloads on "I've copied the key". */
  var busy = false;
  el('cfg-cpkey-modal-save').addEventListener('click', async function () {
    if (busy) return;
    var name = el('cpkey-name').value.trim();
    if (!name) { await showAlert('Name is required.', 'error'); return; }
    busy = true;
    var issued = false;
    await withButtonBusy(this, 'Creating…', async function () {
      try {
        var res = await api('POST', '', { displayName: name });
        if (!res.ok) {
          await showAlert('Failed: ' + await failMessage(res), 'error');
          if (res.status === 404 || res.status === 409) reloadPanel(); // limit reached or keys off elsewhere
          return;
        }
        var body = await res.json().catch(function () { return {}; });
        hide('cfg-cpkey-modal');
        issued = true;
        showKey(body.displayName || name, body.key, 'create');
      } catch (e) { await showAlert('Error: ' + e.message, 'error'); }
      finally { if (!issued) busy = false; }
    });
  });

  /* ── show once: copy, then close (the page reloads to list the new key) ── */
  el('cfg-cpkey-copy').addEventListener('click', function () {
    var input = el('cpkey-value');
    var label = this.querySelector('span');
    function copied() { label.textContent = 'Copied'; setTimeout(function () { label.textContent = 'Copy'; }, 1600); }
    try {
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(input.value).then(copied, function () { input.select(); document.execCommand('copy'); copied(); });
      } else { input.select(); document.execCommand('copy'); copied(); }
    } catch (e) { input.select(); }
  });
  el('cfg-cpkey-created-done').addEventListener('click', function () {
    el('cpkey-value').value = '';
    hide('cfg-cpkey-created-modal');
    reloadPanel();
  });

  /* ── rotate: add a second key ── */
  var pendingRotate = null;
  /* Rotate is asked from the key's dialog: cancelling goes back to it. */
  function cancelRotate() {
    var target = pendingRotate;
    hide('cfg-rotate-cpkey-modal');
    pendingRotate = null;
    if (target) openDetail(target.id);
  }
  el('cfg-rot-cpkey-cancel').addEventListener('click', cancelRotate);
  el('cfg-rotate-cpkey-modal').addEventListener('click', function (e) { if (e.target === this) cancelRotate(); });
  el('cfg-rot-cpkey-confirm').addEventListener('click', function () {
    if (!pendingRotate || busy) return;
    var target = pendingRotate;
    busy = true;
    var issued = false;
    withButtonBusy(this, 'Adding…', async function () {
      try {
        var res = await api('POST', '/' + encodeURIComponent(target.id) + '/keys');
        hide('cfg-rotate-cpkey-modal');
        pendingRotate = null;
        if (!res.ok) {
          await showAlert('Rotate failed: ' + await failMessage(res), 'error');
          if (res.status === 404 || res.status === 409) reloadPanel(); // changed elsewhere: show it as it is now
          return;
        }
        var body = await res.json().catch(function () { return {}; });
        issued = true;
        showKey(body.displayName || target.name, body.key, 'rotate');
      } catch (e) { await showAlert('Error: ' + e.message, 'error'); }
      finally { if (!issued) busy = false; }
    });
  });

  /* ── remove one key ── */
  var pendingRemove = null;
  /* Remove is asked from the key's dialog: cancelling goes back to it. */
  function cancelRemove() {
    var target = pendingRemove;
    hide('cfg-remove-cpkey-modal');
    pendingRemove = null;
    if (target) openDetail(target.group);
  }
  el('cfg-rem-cpkey-cancel').addEventListener('click', cancelRemove);
  el('cfg-remove-cpkey-modal').addEventListener('click', function (e) { if (e.target === this) cancelRemove(); });
  el('cfg-rem-cpkey-confirm').addEventListener('click', function () {
    if (!pendingRemove || busy) return;
    var target = pendingRemove;
    busy = true;
    withButtonBusy(this, 'Removing…', async function () {
      try {
        var res = await api('DELETE', '/' + encodeURIComponent(target.group) + '/keys/' + encodeURIComponent(target.id));
        if (res.ok || res.status === 204) { await showAlert('Key removed.', 'success'); reloadPanel(); return; }
        await showAlert('Remove failed: ' + await failMessage(res), 'error');
        if (res.status === 404 || res.status === 409) { reloadPanel(); return; } // changed elsewhere
      } catch (e) { await showAlert('Error: ' + e.message, 'error'); }
      hide('cfg-remove-cpkey-modal');
      pendingRemove = null;
      busy = false;
    });
  });

  /* ── delete a group ── */
  var pendingDelId = null;
  el('cfg-del-cpkey-cancel').addEventListener('click', function () { hide('cfg-delete-cpkey-modal'); pendingDelId = null; });
  el('cfg-delete-cpkey-modal').addEventListener('click', function (e) { if (e.target === this) { hide('cfg-delete-cpkey-modal'); pendingDelId = null; } });
  el('cfg-del-cpkey-confirm').addEventListener('click', function () {
    if (!pendingDelId || busy) return;
    busy = true;
    withButtonBusy(this, 'Deleting…', async function () {
      try {
        var res = await api('DELETE', '/' + encodeURIComponent(pendingDelId));
        if (res.ok || res.status === 204) { await showAlert('Key deleted.', 'success'); reloadPanel(); return; }
        await showAlert('Delete failed: ' + await failMessage(res), 'error');
        if (res.status === 404) { reloadPanel(); return; } // already deleted elsewhere
      } catch (e) { await showAlert('Error: ' + e.message, 'error'); }
      hide('cfg-delete-cpkey-modal');
      pendingDelId = null;
      busy = false;
    });
  });

  /* ── details: the name opens its key's dialog ── */
  var groups = [];
  try { groups = JSON.parse((el('cfg-cpkeys-data') || {}).textContent || '[]') || []; } catch (e) { groups = []; }
  var current = null;

  function fmt(ts) {
    if (!ts) return null;
    var d = new Date(ts);
    return isNaN(d.getTime()) ? String(ts) : d.toLocaleString(undefined, DATE_FORMAT);
  }
  function cell(text, opts) {
    var td = document.createElement('td');
    td.style.whiteSpace = 'nowrap';
    td.style.fontSize = '.813rem';
    if (opts && opts.muted) td.style.color = '#637282';
    if (opts && opts.mono) {
      var chip = document.createElement('span');
      chip.className = 'cfg-name-chip cfg-form-input--mono';
      chip.textContent = text;
      td.appendChild(chip);
    } else {
      td.textContent = text;
    }
    return td;
  }
  /* A time cell like the panel's: relative text, the full date as the tooltip. */
  function timeCell(ts) {
    if (!ts) return cell('Never', { muted: true });
    var td = cell('');
    var t = document.createElement('time');
    t.className = 'cfg-cpkey-ts';
    t.setAttribute('datetime', ts);
    t.title = fmt(ts);
    var d = new Date(ts);
    t.textContent = isNaN(d.getTime()) ? String(ts) : relativeTime(d);
    td.appendChild(t);
    return td;
  }

  /* Opens a key's details from the page's data, then reads the key again so "Last used" is
     current (it tells the admin when a control plane has moved to a rotated key). */
  function openDetail(id) {
    var group = groups.find(function (g) { return g.id === id; });
    if (!group) return;
    renderDetail(group);
    api('GET', '/' + encodeURIComponent(id)).then(function (res) {
      return res.ok ? res.json() : null;
    }).then(function (fresh) {
      if (!fresh || !fresh.keys) return;
      fresh.lastUsedAt = fresh.keys.map(function (k) { return k.lastUsedAt; }).filter(Boolean).sort().pop() || null;
      groups = groups.map(function (g) { return g.id === id ? fresh : g; });
      var open = el('cfg-cpkey-detail-modal').style.display === 'flex';
      if (open && current && current.id === id) renderDetail(fresh);
    }).catch(function () { /* keep showing the page's data */ });
  }

  function renderDetail(group) {
    current = group;
    el('cfg-cpkey-detail-title').textContent = current.displayName;
    el('cfg-cpkey-detail-meta').textContent =
      'Created by ' + (current.createdBy || 'unknown') + ' on ' + (fmt(current.createdAt) || 'an unknown date') + '.';
    var tbody = el('cfg-cpkey-detail-keys');
    tbody.textContent = '';
    var two = current.keys.length > 1;
    current.keys.forEach(function (k) {
      var tr = document.createElement('tr');
      tr.appendChild(cell('••••' + k.keyHint, { mono: true }));
      tr.appendChild(cell(k.createdBy || 'unknown'));
      tr.appendChild(timeCell(k.createdAt));
      tr.appendChild(timeCell(k.lastUsedAt));
      var actions = document.createElement('td');
      var wrap = document.createElement('div');
      wrap.className = 'cfg-row-actions';
      var b = document.createElement('button');
      b.type = 'button';
      b.className = 'cfg-icon-btn cfg-icon-btn--danger';
      b.innerHTML = '<i class="bi bi-trash"></i>';
      b.setAttribute('aria-label', 'Remove key ••••' + k.keyHint);
      if (two) {
        b.title = 'Remove';
        b.addEventListener('click', function () {
          pendingRemove = { group: current.id, id: k.id };
          el('cfg-rem-cpkey-hint-txt').textContent = '••••' + k.keyHint;
          el('cfg-rem-cpkey-name-txt').textContent = current.displayName;
          hide('cfg-cpkey-detail-modal');
          show('cfg-remove-cpkey-modal');
        });
      } else {
        /* The only key can't be removed: deleting the whole key does that. */
        b.disabled = true;
        b.title = 'The only key. Delete the Portal Access Key instead';
      }
      wrap.appendChild(b);
      actions.appendChild(wrap);
      tr.appendChild(actions);
      tbody.appendChild(tr);
    });
    el('cfg-cpkey-detail-rotating').style.display = two ? '' : 'none';
    /* A group holds two keys at most: while it has two, remove the old one first. */
    el('cfg-cpkey-detail-rotate').style.display = two ? 'none' : '';
    show('cfg-cpkey-detail-modal');
  }

  el('cfg-cpkey-detail-close').addEventListener('click', function () { hide('cfg-cpkey-detail-modal'); });
  el('cfg-cpkey-detail-done').addEventListener('click', function () { hide('cfg-cpkey-detail-modal'); });
  el('cfg-cpkey-detail-modal').addEventListener('click', function (e) { if (e.target === this) hide('cfg-cpkey-detail-modal'); });

  el('cfg-cpkey-detail-rotate').addEventListener('click', function () {
    if (!current) return;
    pendingRotate = { id: current.id, name: current.displayName };
    el('cfg-rot-cpkey-name-txt').textContent = current.displayName;
    hide('cfg-cpkey-detail-modal');
    show('cfg-rotate-cpkey-modal');
  });

  /* ── rows: Delete on the row; anywhere else on it (or its name) opens the details ── */
  el('cfg-cpkeys-tbody').addEventListener('click', function (e) {
    var del = e.target.closest('.cfg-cpkey-delete-btn');
    if (del) {
      pendingDelId = del.dataset.id;
      el('cfg-del-cpkey-name-txt').textContent = del.dataset.name;
      show('cfg-delete-cpkey-modal');
      return;
    }
    var row = e.target.closest('.cfg-cpkey-row');
    if (row) openDetail(row.dataset.id);
  });
}());
