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

 


(function () {
  /* ── a plan's name, description and handle are one line; the full text shows on hover only when cut ── */
  document.addEventListener('mouseover', function(e) {
    var el = e.target.closest && e.target.closest('.cfg-plan-name, .cfg-plan-desc, .cfg-plans-table .cfg-name-chip');
    if (!el) return;
    if (isCut(el)) el.title = el.textContent.trim();
    else el.removeAttribute('title');
  });
  // Whether the text is cut with "…". scrollWidth and clientWidth are whole pixels, so a text cut by
  // less than one pixel looks whole to them; the text's own width is compared with the box's instead.
  function isCut(el) {
    if (el.scrollWidth > el.clientWidth) return true;
    var range = document.createRange();
    range.selectNodeContents(el);
    var style = getComputedStyle(el);
    var inner = el.getBoundingClientRect().width
      - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
      - parseFloat(style.borderLeftWidth) - parseFloat(style.borderRightWidth);
    return range.getBoundingClientRect().width > inner + 0.01;
  }

  /* ── condition chips: the first two fit, or the ones that do not move into "+N" ── */
  function tipRow(title, details) {
    var row = document.createElement('span');
    row.className = 'cfg-cond-tip-row';
    row.dataset.moved = 'true';
    var t = document.createElement('span'); t.className = 'cfg-cond-tip-title'; t.textContent = title;
    var d = document.createElement('span'); d.className = 'cfg-cond-tip-line'; d.textContent = details;
    row.appendChild(t); row.appendChild(d);
    return row;
  }
  function moreChip(box) {
    var more = box.querySelector('.cfg-cond-chip--more');
    if (more) return more;
    more = document.createElement('span');
    more.className = 'cfg-cond-chip cfg-cond-chip--more';
    more.tabIndex = 0;
    more.dataset.added = 'true';
    more.innerHTML = '<span class="cfg-cond-chip-more"></span><span class="cfg-cond-tip" role="tooltip"></span>';
    box.appendChild(more);
    return more;
  }
  function setMoreCount(more) {
    var n = more.querySelectorAll('.cfg-cond-tip-row').length;
    more.querySelector('.cfg-cond-chip-more').textContent = '+' + n;
    more.setAttribute('aria-label', n + ' more conditions');
  }
  function fitChips(box) {
    // A hidden panel measures 0: fitting then would move nothing. The observer below fits it once shown.
    if (box.clientWidth === 0) return;
    // Back to what the server rendered, then move chips from the end while the row overflows.
    box.querySelectorAll('.cfg-cond-tip-row[data-moved]').forEach(function(r) { r.remove(); });
    box.querySelectorAll('.cfg-cond-chip[hidden]').forEach(function(c) { c.hidden = false; });
    var added = box.querySelector('.cfg-cond-chip--more[data-added]');
    // A keyboard user on the +N chip keeps their place when it is rebuilt.
    var hadFocus = Boolean(added && added.contains(document.activeElement));
    if (added) added.remove();
    var more = box.querySelector('.cfg-cond-chip--more');
    if (more) setMoreCount(more);
    box.classList.add('is-measuring');
    var chips = Array.prototype.slice.call(box.querySelectorAll('.cfg-cond-chip:not(.cfg-cond-chip--more)'));
    while (chips.length > 1 && box.scrollWidth > box.clientWidth) {
      var chip = chips.pop();
      chip.hidden = true;
      more = moreChip(box);
      more.querySelector('.cfg-cond-tip').prepend(tipRow(chip.dataset.tipTitle, chip.dataset.tipDetails));
      setMoreCount(more);
    }
    box.classList.remove('is-measuring');
    if (hadFocus) {
      var focusTo = box.querySelector('.cfg-cond-chip--more') || chips[0];
      if (focusTo) {
        if (focusTo.tabIndex < 0) focusTo.tabIndex = -1;
        focusTo.focus();
      }
    }
    // The first chip always stays, and is cut when it alone is wider than the column: its full value is
    // then given on hover and to a keyboard or screen reader user.
    var first = chips[0];
    var value = first && first.querySelector('.cfg-cond-chip-value');
    if (!first) return;
    if (value && value.scrollWidth > value.clientWidth) {
      var full = [first.dataset.tipTitle, first.dataset.tipDetails].filter(Boolean).join(': ');
      first.title = full;
      first.tabIndex = 0;
      first.setAttribute('aria-label', full);
    } else {
      first.removeAttribute('title');
      // A chip that has the focus (moved here from a "+N" this refit removed) keeps it; the next
      // refit clears its tabindex once the focus has moved on.
      if (document.activeElement !== first) first.removeAttribute('tabindex');
      first.removeAttribute('aria-label');
    }
  }
  function fitAllChips() { document.querySelectorAll('.cfg-plans-table .cfg-cond-chips').forEach(fitChips); }
  var fitTimer;
  function fitSoon() { clearTimeout(fitTimer); fitTimer = setTimeout(fitAllChips, 50); }
  function watchTable() {
    fitAllChips();
    // The table's size changes when the plans panel is shown (it is hidden behind the other settings
    // tabs at load) and when the window is resized; hiding chips doesn't change it (fixed layout).
    var table = document.querySelector('.cfg-plans-table');
    if (table && 'ResizeObserver' in window) new ResizeObserver(fitSoon).observe(table);
    else window.addEventListener('resize', fitSoon);
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', watchTable);
  else watchTable();
  // settings-nav.js shows a panel without a hashchange (replaceState) and says so with this event.
  document.addEventListener('cfg:panel-shown', function(e) {
    if (e.detail && e.detail.id === 'cfg-plans') fitSoon();
  });
  window.addEventListener('hashchange', fitSoon);

  /* ── deprecate; adding and editing a plan open its own page ── */
  // Deprecating keeps the plan for its subscriptions and offers, which keep working. The UI never deletes
  // a plan; DELETE is for the REST API, and only for a plan nothing uses.
  var pendingDelPlanId = null;
  // The button that opened the deprecation dialog, to give the focus back to when it closes.
  var deprecateOpener = null;
  document.addEventListener('click', function(e) {
    if (e.target.closest('.cfg-plan-delete-btn')) {
      var btn = e.target.closest('.cfg-plan-delete-btn');
      var name = btn.dataset.display || btn.dataset.name;
      var apis = Number(btn.dataset.apis) || 0;
      var subscriptions = Number(btn.dataset.subscriptions) || 0;
      document.getElementById('cfg-del-plan-name-txt').textContent = name;
      var inUse = document.getElementById('cfg-del-plan-in-use');
      if (apis > 0 || subscriptions > 0) {
        var parts = [];
        if (subscriptions > 0) {
          parts.push(subscriptions === 1 ? 'its subscription keeps working' : 'its ' + subscriptions + ' subscriptions keep working');
        }
        if (apis > 0) parts.push(apis === 1 ? 'the API that offers it keeps it' : 'the ' + apis + ' APIs that offer it keep it');
        inUse.textContent = parts.join(', and ').replace(/^./, function(c) { return c.toUpperCase(); }) + '.';
        inUse.style.display = '';
      } else {
        inUse.style.display = 'none';
      }
      pendingDelPlanId = btn.dataset.id;
      deprecateOpener = btn;
      document.getElementById('cfg-delete-plan-modal').style.display = 'flex';
      return;
    }
  });

  // While a deprecation is being sent, the dialog can't be dismissed: the reload it ends with would
  // discard whatever was started meanwhile.
  var deprecating = false;
  document.getElementById('cfg-del-plan-cancel').addEventListener('click', function() {
    if (deprecating) return;
    document.getElementById('cfg-delete-plan-modal').style.display = 'none';
  });
  document.getElementById('cfg-delete-plan-modal').addEventListener('click', function(e){
    if (e.target===this && !deprecating) this.style.display='none';
  });
  document.getElementById('cfg-del-plan-confirm').addEventListener('click', function() {
    if (!pendingDelPlanId) return;
    var cancel = document.getElementById('cfg-del-plan-cancel');
    var modal = document.getElementById('cfg-delete-plan-modal');
    // Everything behind the dialog is inert while the request runs, for the keyboard as for the mouse.
    // The dialog sits inside the page, so the siblings of each of its ancestors are what lies behind it.
    var behind = [];
    for (var node = modal; node && node.parentElement && node !== document.body; node = node.parentElement) {
      Array.prototype.forEach.call(node.parentElement.children, function (el) { if (el !== node) behind.push(el); });
    }
    var setInert = function (on) { behind.forEach(function (el) { el.inert = on; }); };
    deprecating = true;
    cancel.disabled = true;
    setInert(true);
    withButtonBusy(this, 'Deprecating…', async function() {
      try {
        var res = await fetch(window.apiPortalApi.root('/subscription-plans/deprecate'), {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
          body: JSON.stringify({ id: pendingDelPlanId }),
        });
        if (res.ok || res.status===204) {
          await showAlert('Plan deprecated.', 'success');
          window.location.reload();
          return;
        }
        var err = await res.json().catch(function(){ return {}; });
        await showAlert('Plan could not be deprecated: '+(err.message||err.description||res.statusText), 'error');
      } catch(e) { await showAlert('The portal could not be reached. Check your connection and try again.', 'error'); }
      deprecating = false;
      cancel.disabled = false;
      setInert(false);
      document.getElementById('cfg-delete-plan-modal').style.display = 'none';
      pendingDelPlanId = null;
      if (deprecateOpener && document.body.contains(deprecateOpener)) deprecateOpener.focus();
    });
  });
}());
