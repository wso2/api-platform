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
      var _plansRoot = document.getElementById('subscriptionPlans');
      window.__subscriptionOrgId = window.__subscriptionOrgId || (_plansRoot && _plansRoot.dataset.orgId) || "";

      // The page's subscriptions, from the data the server rendered into it.
      function readExistingSubscriptions() {
        var raw = document.getElementById('existing-subs-data').textContent || '[]';
        try {
          var parsed = JSON.parse(raw);
          window.existingSubscriptions = parsed.map(function (s) {
            return { subscriptionId: s.subscriptionId, subscriptionPlanName: s.subscriptionPlanName, policyName: s.policyName, status: s.status };
          });
          window.__tokenMeta = window.__tokenMeta || {};
          parsed.forEach(function (s) {
            window.__tokenMeta[s.subscriptionId] = { maskedToken: s.maskedToken, subscriptionPlanName: s.subscriptionPlanName, policyName: s.policyName, status: s.status };
          });
        } catch (e) {
          window.existingSubscriptions = [];
        }
      }
      readExistingSubscriptions();

      /* ── Token modal close ── */
      function closeTokenModal() {
        var modal = document.getElementById('apiTokenModal');
        if (!modal) return;
        modal.style.display = 'none';
        var resolve = modal._resolvePromise;
        if (resolve) { modal._resolvePromise = null; resolve(); }
        if (window.__subscriptionChanged) {
          window.__subscriptionChanged = false;
          window.location.reload();
        }
      }

      /* ── Fetch full token on demand ── */
      async function fetchTokenIfNeeded(subscriptionId) {
        var meta = (window.__tokenMeta || {})[subscriptionId];
        if (meta && meta._fullToken) return meta._fullToken;
        try {
          var resp = await fetch(apiPortalApi.root('/subscriptions/' + encodeURIComponent(subscriptionId)), {
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
          });
          if (!resp.ok) return null;
          var data = await resp.json();
          var token = data.subscriptionToken || null;
          if (token && meta) meta._fullToken = token;
          return token;
        } catch (e) { return null; }
      }

      /* ── Manage modal state ── */
      var _sub = null;
      var _revealed = false;
      var _mCopyTimer = null;
      var _regenerateInFlight = false;

      // Switch plan from the popup: the policy it showed, so the popup opens again once the plan dialog
      // and its confirmation close without a switch, and after the page reloads with one.
      var _switchFrom = null;
      var REOPEN_KEY = 'apiPortal.reopenViewSubscription';

      function bindViewButtons() {
        document.querySelectorAll('#subscriptionPlans .api-view-sub-btn').forEach(function (btn) {
          btn.addEventListener('click', function () { openManage(btn.dataset.policyName); });
        });
      }

      // After a switch made from the popup: re-render what the switch changed (the plans, the header's
      // actions and the subscriptions data) from a fresh copy of the page, instead of reloading it, so
      // the popup comes back without the page blinking. False when the page can't be read: reload then.
      async function refreshInPlace() {
        try {
          var resp = await fetch(window.location.href, { credentials: 'same-origin', headers: { Accept: 'text/html' } });
          if (!resp.ok) return false;
          var fresh = new DOMParser().parseFromString(await resp.text(), 'text/html');
          var swaps = [['#subscriptionPlans'], ['#existing-subs-data'], ['.aov-hero-actions']].map(function (sel) {
            return [document.querySelector(sel[0]), fresh.querySelector(sel[0])];
          });
          if (swaps.some(function (pair) { return !pair[0] || !pair[1]; })) return false;
          swaps.forEach(function (pair) { pair[0].replaceWith(document.importNode(pair[1], true)); });
          _plansRoot = document.getElementById('subscriptionPlans');
          readExistingSubscriptions();
          bindViewButtons();
          // As when the page loads: the switch rules, and a suspended subscription's card (a switch
          // between free plans keeps the subscription's status).
          if (window.applyPlanSwitchRules) window.applyPlanSwitchRules();
          (window.existingSubscriptions || []).forEach(function (sub) {
            if (sub.status === 'INACTIVE') updateCardSuspendedState(sub.policyName || sub.subscriptionPlanName, true);
          });
          return true;
        } catch (_) {
          return false;
        }
      }

      function openManage(policyName) {
        var subs = window.existingSubscriptions || [];
        var sub = null;
        for (var i = 0; i < subs.length; i++) {
          if ((subs[i].policyName || subs[i].subscriptionPlanName) === policyName) { sub = subs[i]; break; }
        }
        if (!sub) return;
        _sub = sub;
        _revealed = false;

        // The plan's name as its card shows it, not its handle.
        var nameCard = Array.prototype.filter.call(
          document.querySelectorAll('#subscriptionPlans .aov-plan-card'),
          function (c) { return c.dataset && c.dataset.policyName === policyName; })[0];
        var nameEl = nameCard && nameCard.querySelector('.aov-plan-name');
        document.getElementById('apiManagePlanName').textContent = nameEl ? nameEl.textContent.trim() : policyName;
        updateManageStatus(sub.status);
        // A paid subscription is stopped by unsubscribing, not suspended.
        var card = document.querySelector('#subscriptionPlans .aov-plan-card[data-policy-name="' + policyName + '"]');
        sub.paid = !!(card && card.hasAttribute('data-paid'));
        document.getElementById('apiManageSuspendBtn').hidden = sub.paid;
        showEndDate(null);
        if (sub.paid) loadBilling(sub);
        var meta = (window.__tokenMeta || {})[sub.subscriptionId];
        document.getElementById('apiManageTokenVal').textContent = meta && meta.maskedToken ? meta.maskedToken : '•'.repeat(28);
        var revealIcon = document.getElementById('apiManageRevealIcon');
        if (revealIcon) revealIcon.className = 'bi bi-eye';
        resetManageCopyBtn();
        // Switch plan opens the page's plan dialog, when the page offers one to switch to.
        document.getElementById('apiManageSwitchBtn').hidden = !document.querySelector('[data-switch-plan]');
        document.getElementById('apiManageModal').style.display = 'flex';
      }

      function closeManage() {
        document.getElementById('apiManageModal').style.display = 'none';
        _sub = null;
        _revealed = false;
      }

      /* ── Paid subscription billing ── */
      function formatBillingDate(iso) {
        return new Date(iso).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
      }

      // A subscription already set to end shows when; it cannot be unsubscribed again, but it can be
      // ended immediately.
      function showEndDate(endsAt) {
        var ends = document.getElementById('apiManageEnds');
        ends.textContent = endsAt ? 'Your subscription has been cancelled. You will retain access until ' + formatBillingDate(endsAt) + '.' : '';
        ends.hidden = !endsAt;
        document.getElementById('apiManageUnsubBtn').hidden = Boolean(endsAt);
        document.getElementById('apiManageEndNowBtn').hidden = !endsAt;
      }

      // What unsubscribing does depends on how the plan is charged.
      async function loadBilling(sub) {
        try {
          var resp = await fetch(apiPortalApi.root('/subscriptions/' + encodeURIComponent(sub.subscriptionId) + '/billing'), {
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
          });
          if (!resp.ok) return;
          var billing = await resp.json();
          sub.byUsage = billing.byUsage;
          sub.periodEnd = billing.currentPeriod && billing.currentPeriod.end;
          sub.endsAt = billing.endsAt;
          if (_sub === sub) showEndDate(billing.endsAt);
        } catch (_) {
          // The unsubscribe dialog shows its general text.
        }
      }

      function updateManageStatus(status) {
        var isSusp = status === 'INACTIVE';
        var badge = document.getElementById('apiManageStatusBadge');
        badge.textContent = isSusp ? 'Suspended' : 'Active';
        badge.className = 'mc-manage-status-badge ' + (isSusp ? 'mc-manage-status-badge--suspended' : 'mc-manage-status-badge--active');

        var suspendBtn = document.getElementById('apiManageSuspendBtn');
        suspendBtn.querySelector('i').className = 'bi bi-' + (isSusp ? 'play-circle' : 'pause-circle');
        suspendBtn.querySelector('.api-suspend-label').textContent = isSusp ? 'Resume' : 'Suspend';
        suspendBtn.className = 'dp-btn mc-manage-action-btn ' + (isSusp ? 'mc-manage-action-btn--resume' : 'mc-manage-action-btn--suspend');
      }

      function resetManageCopyBtn() {
        var btn = document.getElementById('apiManageCopyBtn');
        if (btn) btn.classList.remove('copy-btn--copied');
      }

      async function revealToken() {
        if (!_sub) return;
        if (_revealed) {
          _revealed = false;
          var meta = (window.__tokenMeta || {})[_sub.subscriptionId];
          document.getElementById('apiManageTokenVal').textContent = meta && meta.maskedToken ? meta.maskedToken : '•'.repeat(28);
          var ri = document.getElementById('apiManageRevealIcon');
          if (ri) ri.className = 'bi bi-eye';
          return;
        }
        var token = await fetchTokenIfNeeded(_sub.subscriptionId);
        if (!token) return;
        _revealed = true;
        document.getElementById('apiManageTokenVal').textContent = token;
        var ri2 = document.getElementById('apiManageRevealIcon');
        if (ri2) ri2.className = 'bi bi-eye-slash';
      }

      async function copyManageToken() {
        if (!_sub) return;
        var token = await fetchTokenIfNeeded(_sub.subscriptionId);
        if (!token) return;
        try { await navigator.clipboard.writeText(token); } catch (e) {
          var ta = document.createElement('textarea');
          ta.value = token; ta.style.cssText = 'position:fixed;opacity:0';
          document.body.appendChild(ta); ta.select(); document.execCommand('copy'); document.body.removeChild(ta);
        }
        var btn = document.getElementById('apiManageCopyBtn');
        if (btn) btn.classList.add('copy-btn--copied');
        if (_mCopyTimer) clearTimeout(_mCopyTimer);
        _mCopyTimer = setTimeout(resetManageCopyBtn, 1600);
      }

      /* ── Regenerate token ── */
      var _regenTrigger = null;
      function askRegenerate() {
        if (!_sub) return;
        var dialog = document.getElementById('apiRegenerateDialog');
        if (!dialog) return;
        _regenTrigger = document.activeElement; // restore focus here on close
        dialog.style.display = 'flex';
        document.getElementById('apiRegenerateCancelBtn').focus();
      }
      function closeRegenerate() {
        var dialog = document.getElementById('apiRegenerateDialog');
        if (dialog) dialog.style.display = 'none';
        if (_regenTrigger && typeof _regenTrigger.focus === 'function') _regenTrigger.focus();
        _regenTrigger = null;
      }
      async function confirmRegenerate() {
        if (!_sub || _regenerateInFlight) return;
        var subId = _sub.subscriptionId;
        closeRegenerate();
        _regenerateInFlight = true;
        try {
          var resp = await fetch(apiPortalApi.root('/subscriptions/' + encodeURIComponent(subId) + '/regenerate-token'), {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
          });
          if (resp.ok) {
            var data = await resp.json();
            var newToken = data.subscriptionToken;
            var meta = (window.__tokenMeta || {})[subId];
            if (meta) { meta._fullToken = newToken || null; }
            /* Show the new token revealed so the user can copy it before closing. */
            _revealed = true;
            document.getElementById('apiManageTokenVal').textContent = newToken || '•'.repeat(28);
            var ri = document.getElementById('apiManageRevealIcon');
            if (ri) ri.className = 'bi bi-eye-slash';
            resetManageCopyBtn();
            showAlert('Token regenerated. Copy your new token before closing this window.', 'success');
          } else {
            var err = await resp.json().catch(function () { return {}; });
            showAlert('Failed to regenerate token: ' + (err.description || 'Unknown error'), 'error');
          }
        } catch (e) {
          showAlert('Error: ' + e.message, 'error');
        } finally {
          _regenerateInFlight = false;
        }
      }

      async function toggleSuspend() {
        if (!_sub) return;
        var orgId = window.__subscriptionOrgId;
        var newStatus = _sub.status === 'ACTIVE' ? 'INACTIVE' : 'ACTIVE';
        try {
          var resp = await fetch(apiPortalApi.root('/subscriptions/' + encodeURIComponent(_sub.subscriptionId)), {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
            body: JSON.stringify({ status: newStatus }),
          });
          if (resp.ok) {
            _sub.status = newStatus;
            (window.existingSubscriptions || []).forEach(function (s) {
              if (s.subscriptionId === _sub.subscriptionId) s.status = newStatus;
            });
            updateManageStatus(newStatus);
            updateCardSuspendedState(_sub.policyName || _sub.subscriptionPlanName, newStatus === 'INACTIVE');
          } else {
            var data = await resp.json().catch(function () { return {}; });
            showAlert('Failed to update subscription: ' + (data.description || 'Unknown error'), 'error');
          }
        } catch (e) {
          showAlert('Error: ' + e.message, 'error');
        }
      }

      function updateCardSuspendedState(planName, isSuspended) {
        var card = document.querySelector('#subscriptionPlans .aov-plan-card[data-policy-name="' + planName + '"]');
        if (!card) return;
        var label = card.querySelector('.api-ribbon-label');
        if (isSuspended) {
          card.classList.add('aov-plan-card--suspended');
          if (label) label.textContent = 'SUSPENDED';
        } else {
          card.classList.remove('aov-plan-card--suspended');
          if (label) label.textContent = 'SUBSCRIBED';
        }
      }

      /* ── Unsubscribe / plan-switch dialog ── */
      var _unsubAction = 'unsub';
      var _switchArgs = null;

      // Plan names are publisher input. The title is built from text nodes, so a
      // name is never parsed as HTML in the portal's origin. A title is either
      // plain text or { before, name, after, tag?, id? }, the name in its own
      // element (a <span> unless tag says otherwise) between two text runs.
      function setUnsubTitle(title) {
        var el = document.getElementById('apiUnsubTitle');
        el.textContent = '';
        if (typeof title === 'string') {
          el.textContent = title;
          return;
        }
        var name = document.createElement(title.tag || 'span');
        if (title.id) name.id = title.id;
        name.textContent = title.name == null ? '' : String(title.name);
        el.appendChild(document.createTextNode(title.before || ''));
        el.appendChild(name);
        el.appendChild(document.createTextNode(title.after || ''));
      }

      function showUnsubDialog(title, desc, confirmLabel) {
        setUnsubTitle(title);
        document.getElementById('apiUnsubDesc').textContent = desc;
        document.getElementById('apiUnsubConfirmBtn').textContent = confirmLabel;
        document.getElementById('apiUnsubDialog').style.display = 'flex';
      }

      // What unsubscribing leaves open: a plan the API no longer offers (deprecated or withdrawn) can't
      // be subscribed to again.
      function resubscribeNote(planName) {
        var card = Array.prototype.filter.call(document.querySelectorAll('#subscriptionPlans .aov-plan-card'),
          function (c) { return c.dataset && c.dataset.policyName === planName; })[0];
        var notOffered = card && card.querySelector('.aov-plan-badge--deprecated');
        return notOffered ? 'This plan is no longer offered, so you can\'t subscribe to it again.'
          : 'You can subscribe again at any time.';
      }

      // For a plan no longer offered, the note that it can't be subscribed to again; empty otherwise.
      function notOfferedNote(planName) {
        var note = resubscribeNote(planName);
        return note.indexOf('no longer offered') === -1 ? '' : ' ' + note;
      }

      function askUnsub() {
        if (!_sub) return;
        _unsubAction = 'unsub';
        _switchArgs = null;
        var desc;
        if (_sub.paid && _sub.byUsage === false) {
          desc = 'Your subscription will remain active until '
            + (_sub.periodEnd ? formatBillingDate(_sub.periodEnd) : 'the end of the period') + '.'
            + notOfferedNote(_sub.policyName || _sub.subscriptionPlanName);
        } else {
          desc = 'You\'ll lose access to this API, and its subscription token will stop working. '
            + (_sub.paid ? 'Usage up to now is billed on a final invoice. ' : '')
            + resubscribeNote(_sub.policyName || _sub.subscriptionPlanName);
        }
        showUnsubDialog(
          { before: 'Unsubscribe from ', name: _sub.subscriptionPlanName, after: ' plan?', id: 'apiUnsubPlanName' },
          desc,
          'Unsubscribe'
        );
      }

      function askEndNow() {
        if (!_sub || !_sub.endsAt) return;
        _unsubAction = 'immediate';
        _switchArgs = null;
        showUnsubDialog(
          'End your subscription now?',
          'Your subscription ends immediately instead of on ' + formatBillingDate(_sub.endsAt)
            + ', and you lose access to this API. The rest of the paid period is not refunded.',
          'End now'
        );
      }

      function closeUnsub() {
        document.getElementById('apiUnsubDialog').style.display = 'none';
        if (_unsubAction === 'switch' && _switchFrom) {
          var back = _switchFrom;
          _switchFrom = null;
          setTimeout(function () { openManage(back); }, 0);
        }
        if (_unsubAction === 'switch') {
          var pendingBtn = (_switchArgs && _switchArgs.btn) || window.__pendingPlanSwitchBtn;
          if (pendingBtn) pendingBtn.classList.remove('aov-btn-loading');
          window.__pendingPlanSwitchBtn = null;
          _activeSubCard = null;
        }
        _unsubAction = 'unsub';
        _switchArgs = null;
      }

      async function confirmUnsub() {
        if (_unsubAction === 'switch' && _switchArgs) {
          var args = _switchArgs;
          // Switching from the popup: the popup opens again on the new plan.
          var fromPopup = Boolean(_switchFrom);
          _switchFrom = null;
          closeUnsub();
          try {
            var resp = await fetch(
              apiPortalApi.root('/subscriptions/' + encodeURIComponent(args.subscriptionId) + '/change-plan'),
              {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
                body: JSON.stringify({ planId: args.policyId }),
              }
            );
            if (resp.ok) {
              window.__subscriptionChanged = true;
              if (fromPopup && await refreshInPlace()) {
                var view = document.querySelector('[data-view-subscription]');
                if (view) view.click();
                return;
              }
              if (fromPopup) {
                try { sessionStorage.setItem(REOPEN_KEY, '1'); } catch (_) { /* private mode */ }
              }
              window.location.reload();
            } else {
              var errData = await resp.json().catch(function () { return {}; });
              showAlert('Failed to switch plan: ' + (errData.description || 'Unknown error'), 'error');
            }
          } catch (e) {
            showAlert('Error during plan change: ' + e.message, 'error');
          }
          return;
        }
        if (!_sub) return;
        var immediate = _unsubAction === 'immediate';
        var orgId = window.__subscriptionOrgId;
        try {
          resp = await fetch(apiPortalApi.root('/subscriptions/' + encodeURIComponent(_sub.subscriptionId)
            + (immediate ? '?immediate=true' : '')), {
            method: 'DELETE',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
          });
          if (resp.ok) {
            // A flat rate plan runs to the end of its paid period: it stays subscribed until then.
            var ending = await resp.json().catch(function () { return {}; });
            closeUnsub();
            closeManage();
            if (ending.endsAt) {
              await showAlert(ending.message, 'success');
              return;
            }
            window.location.reload();
          } else {
            var data = await resp.json().catch(function () { return {}; });
            showAlert('Failed to delete subscription: ' + (data.description || 'Unknown error'), 'error');
          }
        } catch (e) {
          showAlert('Error: ' + e.message, 'error');
        }
      }

      /* ── Active card tracking (for error display) ── */
      var _activeSubCard = null;

      /* ── Wiring (runs after deferred scripts) ── */
      function init() {
        window.refreshLandingPageSubscriptions = function () {
          window.location.reload();
        };

        window.showSubscriptionTokenModal = function (token, planName) {
          return new Promise(function (resolve) {
            var modal = document.getElementById('apiTokenModal');
            if (!modal) { resolve(); return; }
            modal._resolvePromise = resolve;
            modal._token = token;
            document.getElementById('apiTokenPlanName').textContent = planName || '';
            document.getElementById('apiTokenValue').textContent = token || '';
            var copyBtn = document.getElementById('apiTokenCopyBtn');
            if (copyBtn) copyBtn.classList.remove('copy-btn--copied');
            modal.style.display = 'flex';
          });
        };

        window.openWarningModal = function (action, orgId, apiId, planName, displayName, subscriptionId, currentPlan) {
          if (action === 'SwitchSubscriptionPlan') {
            _unsubAction = 'switch';
            var pendingBtn = window.__pendingPlanSwitchBtn;
            _switchArgs = {
              orgId: orgId, apiId: apiId,
              planName: planName, displayName: displayName,
              subscriptionId: subscriptionId,
              policyId: pendingBtn ? pendingBtn.dataset.planId : undefined,
              btn: pendingBtn,
            };
            var label = displayName || planName;
            // Chosen in the plan dialog, which was the confirmation: switch without asking again.
            if (window.__planPickerConfirmed) {
              window.__planPickerConfirmed = false;
              confirmUnsub();
              return;
            }
            showUnsubDialog(
              { before: 'Switch to ', name: label, after: ' plan?', tag: 'strong' },
              'Switching from ' + (currentPlan || 'your current plan') + ' to ' + label + '. Your subscription token will remain the same.',
              'Switch plan'
            );
          }
        };

        /* Intercept showAlert to show per-card error and suppress toast */
        var _origShowAlert = window.showAlert;
        window.showAlert = function (message, type) {
          if (type === 'error' && _activeSubCard) {
            var card = _activeSubCard;
            _activeSubCard = null;
            var btn = card.querySelector('.subscribe-btn');
            if (btn) {
              btn.classList.remove('aov-btn-loading');
              if (typeof window.resetSubscribeButtonState === 'function') window.resetSubscribeButtonState(btn);
            }
            var errBlock = card.querySelector('.aov-plan-error');
            if (errBlock) {
              errBlock.classList.add('aov-plan-error--visible');
              setTimeout(function () { errBlock.classList.remove('aov-plan-error--visible'); }, 5000);
            }
            return Promise.resolve();
          }
          return _origShowAlert ? _origShowAlert(message, type) : Promise.resolve();
        };

        /* With a subscription, offer only the plan changes the server allows (subscription.js) */
        if (window.applyPlanSwitchRules) window.applyPlanSwitchRules();

        /* Mark initially suspended cards */
        (window.existingSubscriptions || []).forEach(function (sub) {
          if (sub.status === 'INACTIVE') {
            updateCardSuspendedState(sub.policyName || sub.subscriptionPlanName, true);
          }
        });

        /* View subscription buttons */
        bindViewButtons();

        /* Manage modal */
        var manageModal = document.getElementById('apiManageModal');
        if (manageModal) {
          document.getElementById('apiManageClose').addEventListener('click', closeManage);
          document.getElementById('apiManageRevealBtn').addEventListener('click', revealToken);
          document.getElementById('apiManageCopyBtn').addEventListener('click', copyManageToken);
          var regenBtn = document.getElementById('apiManageRegenerateBtn');
          if (regenBtn) regenBtn.addEventListener('click', askRegenerate);
          document.getElementById('apiManageSuspendBtn').addEventListener('click', toggleSuspend);
          document.getElementById('apiManageUnsubBtn').addEventListener('click', askUnsub);
          // The plan dialog closed without a plan chosen: back to the popup it was opened from.
          document.addEventListener('plan-picker:closed', function (e) {
            if (!_switchFrom || (e.detail && e.detail.confirmed)) return;
            var back = _switchFrom;
            _switchFrom = null;
            openManage(back);
          });
          // A switch made from the popup reloaded the page: show the popup again, on the new plan.
          try {
            if (sessionStorage.getItem(REOPEN_KEY)) {
              sessionStorage.removeItem(REOPEN_KEY);
              var view = document.querySelector('[data-view-subscription]');
              if (view) setTimeout(function () { view.click(); }, 0);
            }
          } catch (_) { /* private mode */ }
          document.getElementById('apiManageSwitchBtn').addEventListener('click', function () {
            var picker = document.querySelector('[data-switch-plan]');
            var shown = _sub && (_sub.policyName || _sub.subscriptionPlanName);
            closeManage();
            if (!picker) return;
            _switchFrom = shown || null;
            picker.click();
          });
          document.getElementById('apiManageEndNowBtn').addEventListener('click', askEndNow);
          manageModal.addEventListener('click', function (e) { if (e.target === manageModal) closeManage(); });
        }

        /* Regenerate confirmation dialog */
        var regenDialog = document.getElementById('apiRegenerateDialog');
        if (regenDialog) {
          document.getElementById('apiRegenerateCancelBtn').addEventListener('click', closeRegenerate);
          document.getElementById('apiRegenerateConfirmBtn').addEventListener('click', confirmRegenerate);
          regenDialog.addEventListener('click', function (e) { if (e.target === regenDialog) closeRegenerate(); });
        }

        /* Unsub dialog */
        var unsubDialog = document.getElementById('apiUnsubDialog');
        if (unsubDialog) {
          document.getElementById('apiUnsubKeepBtn').addEventListener('click', closeUnsub);
          document.getElementById('apiUnsubConfirmBtn').addEventListener('click', confirmUnsub);
          unsubDialog.addEventListener('click', function (e) { if (e.target === unsubDialog) closeUnsub(); });
        }

        /* Token modal */
        var tokenModal = document.getElementById('apiTokenModal');
        if (tokenModal) {
          document.getElementById('apiTokenModalClose').addEventListener('click', closeTokenModal);
          document.getElementById('apiTokenModalDone').addEventListener('click', closeTokenModal);
          document.getElementById('apiTokenCopyBtn').addEventListener('click', function () {
            if (!tokenModal._token) return;
            var btn = document.getElementById('apiTokenCopyBtn');
            try { navigator.clipboard.writeText(tokenModal._token).catch(function () {}); } catch (e) {}
            btn.classList.add('copy-btn--copied');
            if (btn._copyTimer) clearTimeout(btn._copyTimer);
            btn._copyTimer = setTimeout(function () { btn.classList.remove('copy-btn--copied'); }, 1600);
          });
          tokenModal.addEventListener('click', function (e) { if (e.target === tokenModal) closeTokenModal(); });
        }

        /* Subscribe button wiring */
        document.querySelectorAll('#subscriptionPlans .subscribe-btn:not([disabled])').forEach(function (btn) {
          if (btn.dataset.aovWired) return;
          btn.dataset.aovWired = '1';
          btn.addEventListener('click', function () {
            var card = btn.closest('.aov-plan-card');
            if (!card) return;
            var errBlock = card.querySelector('.aov-plan-error');
            if (errBlock) errBlock.classList.remove('aov-plan-error--visible');
            btn.classList.add('aov-btn-loading');
            _activeSubCard = card;
            setTimeout(function () {
              if (_activeSubCard === card) { _activeSubCard = null; btn.classList.remove('aov-btn-loading'); }
            }, 10000);
          });
        });

        /* Update subscribed card states from existingSubscriptions */
        var existing = window.existingSubscriptions || [];
        var subscribedNames = existing.map(function (s) { return s.policyName || s.subscriptionPlanName; });
        document.querySelectorAll('#subscriptionPlans .aov-plan-card').forEach(function (card) {
          var planName = card.dataset.policyName;
          if (!planName) return;
          if (subscribedNames.indexOf(planName) !== -1) {
            card.classList.add('aov-plan-card--subscribed');
          } else {
            card.classList.remove('aov-plan-card--subscribed');
          }
        });
      }

      if (document.readyState === 'complete') {
        init();
      } else {
        document.addEventListener('DOMContentLoaded', init);
      }
    }());
