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

/* Settings → Portal Access Keys (Portal Access Key groups): create (key shown once),
   rotate (add a new key, shown once in the key's dialog), remove one key, delete a group. */
(function () {
  var bindFormValidity = window.bindFormValidity || function () { return function () {}; };
  function el(id) { return document.getElementById(id); }
  if (!el('cfg-access-keys')) return;

  var BASE = '/portal-access-keys';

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
    document.querySelectorAll('.cfg-access-key-ts[datetime]').forEach(function (node) {
      var when = new Date(node.getAttribute('datetime'));
      if (!isNaN(when.getTime())) node.textContent = relativeTime(when);
    });
  }
  refreshTimestamps();
  setInterval(function () { if (!document.hidden) refreshTimestamps(); }, 60000);
  document.addEventListener('visibilitychange', function () { if (!document.hidden) refreshTimestamps(); });

  function show(id) { el(id).style.display = 'flex'; }
  function hide(id) { el(id).style.display = 'none'; }
  function reloadPanel() { window.location.hash = 'cfg-access-keys'; window.location.reload(); }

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

  /* Show a created key once. */
  function showKey(name, key) {
    el('access-key-created-name').textContent = name;
    el('access-key-value').value = key || '';
    show('cfg-access-key-created-modal');
    el('access-key-value').select();
  }
  function bindCopy(buttonId, inputId) {
    el(buttonId).addEventListener('click', function () {
      var input = el(inputId);
      var label = this.querySelector('span');
      function copied() { label.textContent = 'Copied'; setTimeout(function () { label.textContent = 'Copy'; }, 1600); }
      /* The older copy reports failure by returning false: say "Copied" only when it worked, and
         otherwise leave the key selected for the admin to copy. */
      function legacyCopy() {
        input.select();
        var ok;
        try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
        if (ok) copied();
      }
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(input.value).then(copied, legacyCopy);
      } else { legacyCopy(); }
    });
  }
  bindCopy('cfg-access-key-copy', 'access-key-value');
  bindCopy('cfg-access-key-rotated-copy', 'access-key-rotated-value');

  /* ── create ── */
  var syncSave = bindFormValidity(el('cfg-access-key-modal-save'), ['access-key-name'], function () {
    return el('access-key-name').value.trim() !== '';
  });
  function openCreate() { el('access-key-name').value = ''; syncSave(); show('cfg-access-key-modal'); el('access-key-name').focus(); }
  el('cfg-add-access-key-btn').addEventListener('click', openCreate);
  /* At the per-organization limit, Create key is off and says why (the server refuses too). */
  (function () {
    var btn = el('cfg-add-access-key-btn');
    var limit = parseInt(btn.dataset.limit, 10);
    var count = document.querySelectorAll('#cfg-access-keys-tbody .cfg-access-key-row').length;
    if (limit > 0 && count >= limit) {
      btn.disabled = true;
      btn.title = 'This organization has ' + limit + ' Portal Access Keys. Delete one you no longer use first.';
      /* Also as visible text: a disabled button can't be focused, and its tooltip isn't always shown. */
      var desc = document.querySelector('#cfg-access-keys .cfg-panel-desc');
      if (desc) desc.textContent += ' This organization has reached the limit: delete a key you no longer use to create another.';
    }
  }());
  el('cfg-access-key-modal-close').addEventListener('click', function () { hide('cfg-access-key-modal'); });
  el('cfg-access-key-modal-cancel').addEventListener('click', function () { hide('cfg-access-key-modal'); });
  el('cfg-access-key-modal').addEventListener('click', function (e) { if (e.target === this) hide('cfg-access-key-modal'); });
  el('access-key-name').addEventListener('keydown', function (e) { if (e.key === 'Enter') el('cfg-access-key-modal-save').click(); });

  /* One change at a time (Create, Rotate, Remove, Delete). (Typing in the name re-enables Save
     through bindFormValidity, so the button alone isn't enough.) Cleared when a request ends;
     after a key is created it stays set until the page reloads on "I've copied the key". */
  var busy = false;
  el('cfg-access-key-modal-save').addEventListener('click', async function () {
    if (busy) return;
    var name = el('access-key-name').value.trim();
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
        hide('cfg-access-key-modal');
        issued = true;
        showKey(body.displayName || name, body.key);
      } catch (e) { await showAlert('Error: ' + e.message, 'error'); }
      finally { if (!issued) busy = false; }
    });
  });

  /* ── show a created key once: copy, then close (the page reloads to list the new key) ── */
  el('cfg-access-key-created-done').addEventListener('click', function () {
    el('access-key-value').value = '';
    hide('cfg-access-key-created-modal');
    reloadPanel();
  });

  /* ── remove one key ── */
  var pendingRemove = null;
  /* Remove is asked from the key's dialog: cancelling, or finishing, goes back to it. */
  function cancelRemove() {
    var target = pendingRemove;
    hide('cfg-remove-access-key-modal');
    pendingRemove = null;
    if (target) openDetail(target.group);
  }
  el('cfg-rem-access-key-cancel').addEventListener('click', cancelRemove);
  el('cfg-remove-access-key-modal').addEventListener('click', function (e) { if (e.target === this) cancelRemove(); });
  el('cfg-rem-access-key-confirm').addEventListener('click', function () {
    if (!pendingRemove || busy) return;
    var target = pendingRemove;
    busy = true;
    withButtonBusy(this, 'Removing…', async function () {
      try {
        var res = await api('DELETE', '/' + encodeURIComponent(target.group) + '/keys/' + encodeURIComponent(target.id));
        if (res.ok) {
          showAlert('Key removed.', 'success');
          dropKey(target.group, target.id);
        } else {
          showAlert('Remove failed: ' + await failMessage(res), 'error');
        }
      } catch (e) { showAlert('Error: ' + e.message, 'error'); }
      busy = false;
      cancelRemove(); // back to the key's dialog, which reads the key again
    });
  });

  /* ── delete a group ── */
  var pendingDelId = null;
  el('cfg-del-access-key-cancel').addEventListener('click', function () { hide('cfg-delete-access-key-modal'); pendingDelId = null; });
  el('cfg-delete-access-key-modal').addEventListener('click', function (e) { if (e.target === this) { hide('cfg-delete-access-key-modal'); pendingDelId = null; } });
  el('cfg-del-access-key-confirm').addEventListener('click', function () {
    if (!pendingDelId || busy) return;
    busy = true;
    withButtonBusy(this, 'Deleting…', async function () {
      try {
        var res = await api('DELETE', '/' + encodeURIComponent(pendingDelId));
        if (res.ok || res.status === 204) { await showAlert('Key deleted.', 'success'); reloadPanel(); return; }
        await showAlert('Delete failed: ' + await failMessage(res), 'error');
        if (res.status === 404) { reloadPanel(); return; } // already deleted elsewhere
      } catch (e) { await showAlert('Error: ' + e.message, 'error'); }
      hide('cfg-delete-access-key-modal');
      pendingDelId = null;
      busy = false;
    });
  });

  /* ── details: a key's row opens its dialog ── */
  var groups = [];
  try { groups = JSON.parse((el('cfg-access-keys-data') || {}).textContent || '[]') || []; } catch (e) { groups = []; }
  var current = null;

  /* The key a rotation just made, shown in its dialog until that is closed: { group, id, key }. */
  var issued = null;
  /* Counts changes made here: a read started before one is out of date. */
  var changes = 0;
  /* Counts reads of a key: only the latest one's answer is shown, so an older read that answers
     later can't put back an older Last used. */
  var reads = 0;
  function dropKey(groupId, keyId) {
    changes++;
    if (issued && issued.id === keyId) issued = null;
    groups = groups.map(function (g) {
      return g.id !== groupId ? g : Object.assign({}, g, { keys: g.keys.filter(function (k) { return k.id !== keyId; }) });
    });
  }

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
    t.className = 'cfg-access-key-ts';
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
    var started = changes;
    var read = ++reads;
    api('GET', '/' + encodeURIComponent(id)).then(function (res) {
      if (read !== reads) return null;
      if (res.status === 404) { reloadPanel(); return null; } // deleted elsewhere
      return res.ok ? res.json() : null;
    }).then(function (fresh) {
      if (!fresh || !fresh.keys || started !== changes || read !== reads) return;
      fresh.lastUsedAt = fresh.keys.map(function (k) { return k.lastUsedAt; }).filter(Boolean).sort().pop() || null;
      groups = groups.map(function (g) { return g.id === id ? fresh : g; });
      var open = el('cfg-access-key-detail-modal').style.display === 'flex';
      if (open && current && current.id === id) renderDetail(fresh);
    }).catch(function () { /* keep showing the page's data */ });
  }

  function renderDetail(group) {
    current = group;
    el('cfg-access-key-detail-title').textContent = current.displayName;
    el('cfg-access-key-detail-meta').textContent =
      'Created by ' + (current.createdBy || 'unknown') + ' on ' + (fmt(current.createdAt) || 'an unknown date') + '.';
    var tbody = el('cfg-access-key-detail-keys');
    tbody.textContent = '';
    var several = current.keys.length > 1;
    current.keys.forEach(function (k) {
      var tr = document.createElement('tr');
      tr.dataset.keyId = k.id;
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
      if (several) {
        b.title = 'Remove';
        b.addEventListener('click', function () {
          if (busy) return;
          pendingRemove = { group: current.id, id: k.id };
          el('cfg-rem-access-key-hint-txt').textContent = '••••' + k.keyHint;
          el('cfg-rem-access-key-name-txt').textContent = current.displayName;
          hide('cfg-access-key-detail-modal');
          show('cfg-remove-access-key-modal');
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
    el('cfg-access-key-detail-rotating').style.display = several ? '' : 'none';
    var showIssued = Boolean(issued && issued.group === current.id);
    el('cfg-access-key-detail-issued').style.display = showIssued ? '' : 'none';
    el('access-key-rotated-value').value = showIssued ? issued.key : '';
    show('cfg-access-key-detail-modal');
  }

  function closeDetail() {
    if (busy) return; // a rotation being saved shows its key here, once
    hide('cfg-access-key-detail-modal');
    issued = null;
    el('access-key-rotated-value').value = '';
  }
  el('cfg-access-key-detail-close').addEventListener('click', closeDetail);
  el('cfg-access-key-detail-done').addEventListener('click', closeDetail);
  /* A stray click outside must not lose a key that is shown once. */
  el('cfg-access-key-detail-modal').addEventListener('click', function (e) { if (e.target === this && !issued) closeDetail(); });

  /* The API holds the limit; its code gets its own message, as the control plane does for a
     webhook secret with all its versions. */
  async function rotateFailMessage(res) {
    var body = await res.clone().json().catch(function () { return null; });
    if (body && body.code === 'PORTAL_ACCESS_KEY_ROTATION_LIMIT') {
      return 'This Portal Access Key has the most keys it can hold. Remove an old key, then rotate.';
    }
    return 'Rotate failed: ' + await failMessage(res);
  }

  /* ── rotate: add a new key; every key works, so nothing to confirm ── */
  el('cfg-access-key-detail-rotate').addEventListener('click', async function () {
    if (!current || busy) return;
    var target = current;
    busy = true;
    var body = null;
    await withButtonBusy(this, 'Rotating…', async function () {
      try {
        var res = await api('POST', '/' + encodeURIComponent(target.id) + '/rotate');
        if (res.ok) body = await res.json();
        else showAlert(await rotateFailMessage(res), 'error');
      } catch (e) { showAlert('Error: ' + e.message, 'error'); }
    });
    busy = false;
    if (!body) { openDetail(target.id); return; } // it may have changed elsewhere: read it again
    changes++;
    issued = { group: target.id, id: body.keyId, key: body.key };
    /* The key is made even if the portal couldn't read the key list back: show the new key with
       the list as it was, then read the list again. */
    var complete = Array.isArray(body.keys);
    var rotated = complete ? Object.assign({}, target, { keys: body.keys }) : target;
    groups = groups.map(function (g) { return g.id === target.id ? rotated : g; });
    renderDetail(rotated);
    el('access-key-rotated-value').select();
    if (!complete) openDetail(target.id);
  });

  /* ── rows: Delete on the row; anywhere else on it (or its name) opens its dialog ── */
  el('cfg-access-keys-tbody').addEventListener('click', function (e) {
    var del = e.target.closest('.cfg-access-key-delete-btn');
    if (del) {
      pendingDelId = del.dataset.id;
      el('cfg-del-access-key-name-txt').textContent = del.dataset.name;
      show('cfg-delete-access-key-modal');
      return;
    }
    var row = e.target.closest('.cfg-access-key-row');
    if (row) openDetail(row.dataset.id);
  });
}());
