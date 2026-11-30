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
 

(function () {
  var _cfg = document.getElementById('cfg-page-config') || { dataset: {} };
  var ORG_ID      = _cfg.dataset.orgId || '';
  var BASE_URL    = _cfg.dataset.baseUrl || '';
  var currentStep = 0;
  var specFile    = null;
  var docFiles    = [];
  var editingId   = null;
  var editMode    = false;
  var existingDocs  = [];
  var docsToRemove  = [];
  var agentVis    = 'Visible';
  var allPolicies = [];
  var policyChips = [];
  var contentZipFile = null;
  var assetsMode = 'docs';       /* Assets view: 'docs' (upload documents) or 'import' (import a content ZIP) */
  var thumbnailChange = { action: 'none' }; /* 'none', 'replace' (with file) or 'remove'; the last choice wins */
  var currentThumb = null;                  /* { name, src } of the saved thumbnail, or null */
  var thumbObjectUrl = null;
  var skipImportConfirm = false; /* the API was created in this wizard run; its first import replaces nothing */
  var wizardOrigin = 'cfg-apis'; /* tab that launched the wizard: 'cfg-apis' or 'cfg-mcps' */
  /* MCP is created via its own flow (type field hidden, always 'Mcp'); the API-type
     dropdown only offers the user-selectable API types. wizardEditType preserves the
     original type on edit for types the dropdown no longer lists (Mcp, WebSub, SOAP). */
  var TYPE_DROPDOWN_VALUES = { RestApi: 1, WS: 1, GRAPHQL: 1 };
  var wizardIsMcp = false;
  var wizardEditType = null;

  /* The reason a refusal gives. A coded refusal, such as ERR_BILLING_CATALOG, ERR_PLAN_SUB_EXIST or ERR_SUB_EXIST,
     carries only its code as the message, and its reason as the first error. */
  function reasonOf(err, fallback) {
    var first = err && err.errors && err.errors[0];
    if (first && first.message && /^ERR_[A-Z_]+$/.test(err.message || '')) return first.message;
    return err.description || err.message || fallback;
  }

  /* build id→api lookup and load all policies from server-rendered data blobs */
  var apiMap = {};
  (function() {
    try {
      var el = document.getElementById('cfg-org-apis-data');
      if (el) {
        var list = JSON.parse(el.textContent);
        list.forEach(function(api) { apiMap[api.apiId] = api; });
      }
    } catch(e) {}
    try {
      var pe = document.getElementById('cfg-plans-data');
      if (pe) allPolicies = JSON.parse(pe.textContent) || [];
    } catch(e) {}
  }());

  /* ── helpers ── */
  function esc(s) {
    return String(s||'').replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;');
  }
  function v(id)   { var e=document.getElementById(id); return e?e.value.trim():''; }
  function sv(id,val){ var e=document.getElementById(id); if(e) e.value=val||''; }
  function sel(id,val){ var e=document.getElementById(id); if(e) e.value=val; }

  /* type-color map */
  var typeMap = {
    RestApi:   { av:'cfg-api-avatar--rest',    tb:'cfg-type-badge--rest',    label:'REST' },
    WS:        { av:'cfg-api-avatar--ws',      tb:'cfg-type-badge--ws',      label:'WebSocket' },
    GRAPHQL:   { av:'cfg-api-avatar--graphql', tb:'cfg-type-badge--graphql', label:'GraphQL' },
    SOAP:      { av:'cfg-api-avatar--soap',    tb:'cfg-type-badge--soap',    label:'SOAP' },
    WebSubApi: { av:'cfg-api-avatar--websub',  tb:'cfg-type-badge--websub',  label:'WebSub' },
    Mcp:       { av:'cfg-api-avatar--mcp',     tb:'cfg-type-badge--mcp',     label:'MCP' },
  };
  function typeInfo(t) { return typeMap[t] || typeMap['RestApi']; }
  function fmtSize(bytes) {
    if (bytes < 1024) return bytes + ' B';
    if (bytes < 1024 * 1024) return Math.round(bytes / 1024) + ' KB';
    return (bytes / (1024 * 1024)).toFixed(1) + ' MB';
  }
  function noun() { return wizardIsMcp ? 'MCP server' : 'API'; }
  function initials(name) { var w=String(name||'').trim().split(/\s+/); return (w[0]?w[0][0]:'') + (w[1]?w[1][0]:''); }

  /* ── org-label picker (toggle chips), same UX as the Views modal ── */
  var labelPicker = document.getElementById('wz-labels');
  if (labelPicker) {
    labelPicker.addEventListener('click', function (e) {
      var chip = e.target.closest('.cfg-label-toggle');
      if (!chip) return;
      var on = chip.getAttribute('aria-pressed') === 'true';
      chip.setAttribute('aria-pressed', on ? 'false' : 'true');
      chip.classList.toggle('selected', !on);
    });
  }
  function setSelectedLabels(labels) {
    if (!labelPicker) return;
    var set = {}; (labels || []).forEach(function (l) { set[l] = true; });
    labelPicker.querySelectorAll('.cfg-label-toggle').forEach(function (chip) {
      var on = !!set[chip.dataset.value];
      chip.setAttribute('aria-pressed', on ? 'true' : 'false');
      chip.classList.toggle('selected', on);
    });
  }
  function getSelectedLabels() {
    if (!labelPicker) return [];
    return Array.prototype.map.call(
      labelPicker.querySelectorAll('.cfg-label-toggle[aria-pressed="true"]'),
      function (chip) { return chip.dataset.value; }
    );
  }

  /* ── handle auto-generate ── */
  var handleTouched = false;
  document.getElementById('wz-handle').addEventListener('input', function() { handleTouched = true; });
  function autoHandle() {
    if (handleTouched) return;
    var nm  = v('wz-name').toLowerCase().replace(/[^a-z0-9]+/g,'-').replace(/^-|-$/g,'');
    var ver = v('wz-version').toLowerCase().replace(/[^a-z0-9.]+/g,'-').replace(/^-|-$/g,'');
    sv('wz-handle', nm && ver ? nm + '-' + ver : nm || ver);
  }
  document.getElementById('wz-name').addEventListener('input', autoHandle);
  document.getElementById('wz-version').addEventListener('input', autoHandle);

  /* ── keep the step-0 Next button disabled until Name, Version and Handle are filled ──
     Once past step 0 they can't be empty, so the button only ever disables while on step 0.
     The API type is required too, but validateStep0 reports that when Next is clicked. */
  function step0Valid() {
    return v('wz-name') !== '' && v('wz-version') !== '' && v('wz-handle') !== '';
  }
  function syncWizardNext() {
    var nextBtn = document.getElementById('cfg-wizard-next');
    if (nextBtn) nextBtn.disabled = (currentStep === 0) && !step0Valid();
  }
  ['wz-name', 'wz-version', 'wz-handle'].forEach(function(id) {
    var el = document.getElementById(id);
    if (el) el.addEventListener('input', syncWizardNext);
  });

  /* ── agent visibility toggle ── */
  document.getElementById('wz-vis-visible').addEventListener('click', function() {
    agentVis = 'Visible';
    document.getElementById('wz-vis-visible').classList.add('active');
    document.getElementById('wz-vis-hidden').classList.remove('active');
  });
  document.getElementById('wz-vis-hidden').addEventListener('click', function() {
    agentVis = 'Hidden';
    document.getElementById('wz-vis-hidden').classList.add('active');
    document.getElementById('wz-vis-visible').classList.remove('active');
  });

  /* ── subscription policy chip input ── */
  function renderPolicyChips() {
    var container = document.getElementById('wz-policy-chips');
    if (!container) return;
    container.innerHTML = '';
    policyChips.forEach(function(pol) {
      var chip = document.createElement('span');
      chip.className = 'cfg-chip';
      chip.innerHTML = esc(pol.displayName || pol.planName) +
        '<button type="button" class="cfg-chip-remove" data-name="'+esc(pol.planName)+'" title="Remove"><i class="bi bi-x"></i></button>';
      chip.querySelector('.cfg-chip-remove').addEventListener('click', function(e) {
        e.stopPropagation();
        var name = e.currentTarget.dataset.name;
        policyChips = policyChips.filter(function(p){ return p.planName !== name; });
        renderPolicyChips();
      });
      container.appendChild(chip);
    });
  }

  function showPolicyDropdown(query) {
    var dd = document.getElementById('wz-policy-dropdown');
    if (!dd) return;
    var q = (query||'').toLowerCase().trim();
    var matches = allPolicies.filter(function(p) {
      if (policyChips.some(function(c){ return c.planName === p.planName; })) return false;
      if (!q) return true;
      return (p.displayName||'').toLowerCase().indexOf(q) >= 0 ||
             (p.planName||'').toLowerCase().indexOf(q) >= 0 ||
             (p.description||'').toLowerCase().indexOf(q) >= 0;
    });
    dd.textContent = '';
    if (!matches.length) {
      var empty = document.createElement('div');
      empty.className = 'cfg-chip-dd-empty';
      empty.textContent = 'No matching plans';
      dd.appendChild(empty);
    } else {
      matches.forEach(function(p) {
        var item = document.createElement('div');
        item.className = 'cfg-chip-dd-item';
        item.dataset.name = String(p.planName || '');
        var nameEl = document.createElement('div');
        nameEl.className = 'cfg-chip-dd-name';
        nameEl.textContent = p.displayName || p.planName;
        item.appendChild(nameEl);
        if (p.description) {
          var descEl = document.createElement('div');
          descEl.className = 'cfg-chip-dd-desc';
          descEl.textContent = p.description;
          item.appendChild(descEl);
        }
        item.addEventListener('mousedown', function(e) {
          e.preventDefault();
          var name = item.dataset.name;
          var pol = allPolicies.find(function(x){ return x.planName === name; });
          if (pol && !policyChips.some(function(c){ return c.planName === name; })) {
            policyChips.push(pol);
            renderPolicyChips();
          }
          document.getElementById('wz-policy-search').value = '';
          dd.style.display = 'none';
        });
        dd.appendChild(item);
      });
    }
    dd.style.display = 'block';
  }

  function hidePolicyDropdown() {
    var dd = document.getElementById('wz-policy-dropdown');
    if (dd) dd.style.display = 'none';
  }

  function selectedPolicies() {
    return policyChips.map(function(p){ return p.planName; });
  }

  function setSelectedPolicies(namesOrObjs) {
    policyChips = [];
    if (namesOrObjs && namesOrObjs.length) {
      namesOrObjs.forEach(function(item) {
        var name = typeof item === 'string' ? item : (item.planName || item.displayName || '');
        if (!name) return;
        // Plans are identified by planName (the plan id). A bare string falls back to a
        // display-name match only when exactly one plan has that display name, since display
        // names are not unique.
        var pol = allPolicies.find(function(p){ return p.planName === name; });
        if (!pol && typeof item === 'string') {
          var byDisplay = allPolicies.filter(function(p){ return p.displayName === name; });
          if (byDisplay.length === 1) pol = byDisplay[0];
        }
        policyChips.push(pol || { planName: name, displayName: (typeof item === 'object' && item.displayName) || name, description: '' });
      });
    }
    renderPolicyChips();
  }

  (function() {
    var wrap = document.getElementById('wz-policy-chip-wrap');
    var searchEl = document.getElementById('wz-policy-search');
    if (!searchEl) return;
    if (wrap) wrap.addEventListener('click', function() { searchEl.focus(); });
    searchEl.addEventListener('focus', function() { showPolicyDropdown(this.value); });
    searchEl.addEventListener('input', function() { showPolicyDropdown(this.value); });
    searchEl.addEventListener('blur', function() { setTimeout(hidePolicyDropdown, 160); });
    searchEl.addEventListener('keydown', function(e) {
      if (e.key === 'Escape') { hidePolicyDropdown(); searchEl.blur(); }
    });
  }());

  /* ── tag chip input ──
     Free-text chips. The behaviour lives in cfg-chip-input.js, shared with the key
     manager scopes field — it was duplicated the moment a second field wanted it,
     and the markup and CSS (.cfg-chip-input-wrap and friends) were already common. */
  var tagChips = window.cfgChipInput ? window.cfgChipInput.create({
    wrapId: 'wz-tags-wrap',
    chipsId: 'wz-tags-chips',
    inputId: 'wz-tags-input',
  }) : null;

  function getTags() { return tagChips ? tagChips.get() : []; }
  function setTags(list) { if (tagChips) tagChips.set(list); }

  /* ── wizard show/hide ── */
  function showWizard(api, kindHint) {
    /* MCP servers and APIs share this wizard. Derive the "kind" from the record being
       edited, or from the launching button (kindHint) when adding. */
    var isMcp = api ? (api.apiType === 'Mcp') : (kindHint === 'mcp');
    wizardOrigin = isMcp ? 'cfg-mcps' : 'cfg-apis';
    wizardIsMcp = isMcp;
    wizardEditType = api ? api.apiType : null;

    /* The API-type field is only meaningful for the user-selectable API types. Hide it
       for MCP (always 'Mcp') and when editing a type the dropdown no longer lists
       (WebSub/SOAP) — the original type is preserved on save via wizardEditType. */
    var hideTypeField = isMcp || (!!api && !TYPE_DROPDOWN_VALUES[api.apiType]);
    var typeGroup = document.getElementById('wz-type-group');
    if (typeGroup) typeGroup.style.display = hideTypeField ? 'none' : '';

    /* The wizard markup lives inside #cfg-apis; reveal that panel (with its list hidden)
       regardless of which tab launched it, and keep the launching tab highlighted. */
    document.querySelectorAll('.cfg-panel').forEach(function(p) { p.style.display = p.id === 'cfg-apis' ? 'flex' : 'none'; });
    document.querySelectorAll('.cfg-nav-item').forEach(function(a) { a.classList.toggle('active', a.dataset.panel === wizardOrigin); });
    document.getElementById('cfg-apis-list').style.display = 'none';
    document.getElementById('cfg-apis-wizard').style.display = 'flex';

    var backLink = document.getElementById('cfg-wizard-back-link');
    if (backLink) backLink.innerHTML = '<i class="bi bi-arrow-left"></i> ' + (isMcp ? 'Back to MCP Servers' : 'Back to Manage APIs');

    /* MCP servers carry a tools schema instead of an API contract — relabel the Spec step. */
    var specStepLabel = document.querySelector('#cfg-apis-wizard .cfg-step[data-step="1"] .cfg-step-label');
    if (specStepLabel) specStepLabel.textContent = isMcp ? 'Tools Schema' : 'Spec';
    document.querySelectorAll('#cfg-apis-wizard .wz-noun').forEach(function(el) { el.textContent = noun(); });

    currentStep = 0; specFile = null; docFiles = []; handleTouched = false;
    editMode = !!api; existingDocs = []; docsToRemove = []; skipImportConfirm = false;
    thumbnailChange = { action: 'none' };
    currentThumb = api && api.thumbnailFileName
      ? { name: api.thumbnailFileName, src: api.thumbnailUrl }
      : null;

    if (api) {
      /* edit mode */
      editingId = api.apiId;
      document.getElementById('cfg-wizard-title').textContent = isMcp ? 'Edit MCP Server' : 'Edit API';
      sv('wz-name',       api.apiName);
      sv('wz-handle',     api.apiHandle);   handleTouched = true;
      /* The handle is the API's identity in every portal URL and apiDao.update
         never writes it — leaving the field editable let a change look accepted
         while being silently discarded. */
      document.getElementById('wz-handle').readOnly = true;
      sv('wz-version',    api.apiVersion);
      sel('wz-type',      api.apiType);
      document.getElementById('wz-type').disabled = true; /* the server refuses a type change */
      sel('wz-status',    api.apiStatus === 'DEPRECATED' ? 'DEPRECATED' : 'PUBLISHED');
      sv('wz-desc',       api.apiDescription);
      setTags(api.tags);
      sv('wz-prod',       api.productionUrl);
      sv('wz-sandbox',    api.sandboxUrl);
      sv('wz-tech-owner', (api.owners && api.owners.technicalOwner)      || api.technicalOwner      || '');
      sv('wz-tech-email', (api.owners && api.owners.technicalOwnerEmail) || api.technicalOwnerEmail || '');
      sv('wz-biz-owner',  (api.owners && api.owners.businessOwner)       || api.businessOwner       || '');
      sv('wz-biz-email',  (api.owners && api.owners.businessOwnerEmail)  || api.businessOwnerEmail  || '');
      agentVis = String(api.agentVisibility || '').toUpperCase() === 'HIDDEN' ? 'Hidden' : 'Visible';
      document.getElementById('wz-vis-visible').classList.toggle('active', agentVis !== 'Hidden');
      document.getElementById('wz-vis-hidden').classList.toggle('active',  agentVis === 'Hidden');
      setSelectedPolicies(api.subscriptionPlans || []);
      setSelectedLabels(api.labels || []);
      /* existing docs are embedded server-side in cfg-org-apis-data */
      existingDocs = api.existingDocs || [];
    } else {
      /* add mode */
      editingId = null;
      document.getElementById('cfg-wizard-title').textContent = isMcp ? 'Create MCP Server' : 'Create API';
      ['wz-name','wz-version','wz-handle','wz-desc','wz-prod','wz-sandbox','wz-tech-owner','wz-tech-email','wz-biz-owner','wz-biz-email'].forEach(function(id){ sv(id,''); });
      setTags([]);
      document.getElementById('wz-handle').readOnly = false;
      /* MCP has no dropdown entry — its type is forced to 'Mcp' on save (wizardIsMcp). */
      sel('wz-type', ''); sel('wz-status','PUBLISHED');
      document.getElementById('wz-type').disabled = false;
      agentVis = 'Visible';
      document.getElementById('wz-vis-visible').classList.add('active');
      document.getElementById('wz-vis-hidden').classList.remove('active');
      setSelectedPolicies([]);
      /* Pre-select the 'default' label so a new API lands in the default view,
         matching the prior behavior where create defaulted to ['default']. */
      setSelectedLabels(['default']);
    }

    /* clear any leftover validation errors */
    ['wz-name-error','wz-version-error','wz-handle-error','wz-type-error','wz-desc-error','wz-prod-error','wz-sandbox-error','wz-tech-email-error','wz-biz-email-error'].forEach(function(eid) {
      var el = document.getElementById(eid); if (el) el.style.display = 'none';
    });
    ['wz-name','wz-version','wz-handle','wz-type','wz-desc','wz-prod','wz-sandbox','wz-tech-email','wz-biz-email'].forEach(function(fid) {
      var el = document.getElementById(fid); if (el) el.classList.remove('cfg-form-input--error');
    });

    document.getElementById('wz-spec-input').value = '';
    var specErrEl = document.getElementById('wz-spec-error');
    if (specErrEl) specErrEl.style.display = 'none';
    renderSpecStep();
    showThumbError('');
    renderThumbnail();
    updateSubtitle();
    renderDocs();
    resetContentUpload();
    setAssetsMode('docs');

    updateWizardStep(0);
  }

  function hideWizard() {
    document.getElementById('cfg-apis-wizard').style.display = 'none';
    document.getElementById('cfg-apis-list').style.display = '';
    editingId = null;
    /* Return to the tab that launched the wizard (activate() also clears wizard state). */
    if (window.cfgActivatePanel) window.cfgActivatePanel(wizardOrigin || 'cfg-apis');
  }

  /* ── step navigation ── */
  function updateWizardStep(step) {
    currentStep = step;
    var lastStep = 2;
    for (var i=0; i<3; i++) {
      var p = document.getElementById('cfg-wstep-'+i);
      if (p) p.style.display = i===step ? 'flex' : 'none';
    }
    var stepEls = document.querySelectorAll('#cfg-apis-wizard .cfg-step');
    var connEls = document.querySelectorAll('#cfg-apis-wizard .cfg-step-connector');
    stepEls.forEach(function(el,i) {
      el.classList.remove('cfg-step--active','cfg-step--done');
      var circ = el.querySelector('.cfg-step-circle');
      if (i < step) { el.classList.add('cfg-step--done'); circ.innerHTML='<i class="bi bi-check" style="font-size:.75rem;line-height:1;"></i>'; }
      else          { if(i===step) el.classList.add('cfg-step--active'); circ.textContent=String(i+1); }
    });
    connEls.forEach(function(el,i) { el.classList.toggle('cfg-step-connector--done', i < step); });
    var backBtn = document.getElementById('cfg-wizard-back-step');
    var nextBtn = document.getElementById('cfg-wizard-next');
    backBtn.style.display = step > 0 ? 'inline-flex' : 'none';
    nextBtn.textContent = step === lastStep ? (editingId ? 'Save changes' : 'Create ' + noun()) : 'Next';
    if (step === 1) renderSpecStep();
    syncWizardNext(); /* step-0 stays disabled until Name/Version/Handle are filled */
    nextBtn.title = '';
  }

  /* ── save API (create / update) ── */
  async function saveApi() {
    /* Belt and braces: the tag input commits on blur, which normally fires before the
       Save click lands. Committing here too means a tag typed but never Entered is
       saved rather than quietly discarded, whatever order those events arrive in. */
    if (tagChips) tagChips.commit();
    var name    = v('wz-name');
    var version = v('wz-version');
    var handle  = v('wz-handle');
    if (!name || !version || !handle) {
      showAlert('Name, version, and handle are required.', 'error');
      return;
    }

    var importing = assetsMode === 'import' && !!contentZipFile;
    if (importing && editingId && !skipImportConfirm && !(await confirmReplaceContent())) return;
    var removeOnSave = assetsMode === 'docs' ? docsToRemoveOnSave() : [];

    var meta = {
      name:        name,
      version:     version,
      handle:      handle,
      type:        selectedApiType(),
      status:      document.getElementById('wz-status').value,
      description: v('wz-desc'),
      tags:           getTags(),
      labels:         getSelectedLabels(),
      agentVisibility: agentVis,
      owners: {
        technicalOwner:      v('wz-tech-owner') || undefined,
        technicalOwnerEmail: v('wz-tech-email') || undefined,
        businessOwner:       v('wz-biz-owner') || undefined,
        businessOwnerEmail:  v('wz-biz-email') || undefined,
      },
      endPoints: {
        productionURL: v('wz-prod') || undefined,
        sandboxURL:    v('wz-sandbox') || undefined,
      },
      subscriptionPlans: selectedPolicies().map(function(n){ return { id: n }; }),
      docsToRemove: removeOnSave.length ? removeOnSave : undefined,
      removeThumbnail: editingId && thumbnailChange.action === 'remove' ? true : undefined,
    };

    var fd = new FormData();
    fd.append('metadata', JSON.stringify(meta));
    /* The single `definition` field carries the contract for every type. For MCP servers it is
       the tools schema (stored as SCHEMA_DEFINITION); for other types it is the API definition. */
    if (specFile) fd.append('definition', specFile);
    if (assetsMode === 'docs') docFiles.forEach(function(f) { fd.append('docs', f); });
    if (thumbnailChange.action === 'replace') fd.append('thumbnail', thumbnailChange.file);

    /* MCP servers are created/updated via /mcp-servers (which requires type MCP and rejects
       non-MCP); everything else goes through /apis (which rejects MCP). */
    var base   = meta.type === 'Mcp' ? '/mcp-servers' : '/apis';
    var url    = editingId
      ? window.apiPortalApi.root(base + '/' + encodeURIComponent(editingId))
      : window.apiPortalApi.root(base);
    var method = editingId ? 'PUT' : 'POST';

    /* The page stays locked until the save ends, so the wizard can't change under it. */
    var page = document.querySelector('.cfg-layout');
    page.inert = true;
    try {
      var res = await fetch(url, {
        method: method,
        headers: { 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
        body: fd,
      });
      if (res.ok) {
        var savedNoun = meta.type === 'Mcp' ? 'MCP server' : 'API';
        var created = !editingId;
        if (importing) {
          var contentError = await importContent(base, editingId || handle, contentZipFile);
          if (contentError) {
            applySavedThumbnail();
            if (created) switchToEditAfterCreate(handle);
            showContentError(contentError);
            markContentRejected();
            showAlert(savedNoun + (created ? ' created' : ' updated') + ', but the content was not imported: ' + contentError, 'error');
            return;
          }
        }
        await showAlert(savedNoun + (created ? ' created successfully.' : ' updated successfully.'), 'success');
        window.location.reload();
      } else {
        var err = await res.json().catch(function(){ return {}; });
        var firstError = err.errors && err.errors[0] && err.errors[0].message;
        if (thumbnailChange.action === 'replace' && firstError === THUMBNAIL_TYPE_MESSAGE) {
          showThumbError(firstError);
          updateWizardStep(0);
          return;
        }
        showAlert('Failed: ' + reasonOf(err, res.statusText), 'error');
      }
    } catch(e) {
      showAlert('Error: ' + e.message, 'error');
    } finally {
      page.inert = false;
    }
  }

  /* Replaces all content of the API with the given package. Returns the reason on failure. */
  async function importContent(base, handle, file) {
    try {
      var fd = new FormData();
      fd.append('content', file);
      var res = await fetch(window.apiPortalApi.root(base + '/' + encodeURIComponent(handle) + '/assets'), {
        method: 'PUT',
        headers: { 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
        credentials: 'same-origin',
        body: fd,
      });
      if (res.ok) return '';
      var err = await res.json().catch(function(){ return {}; });
      /* A rejected package lists every entry the portal does not accept; show them all. */
      var reasons = (err.errors || []).map(function(e) { return e && e.message; }).filter(Boolean);
      return reasons.length ? reasons.join('\n') : (err.message || res.statusText);
    } catch (e) {
      return e.message;
    }
  }

  /* The save committed the thumbnail change, so a retry must not offer or send it again. */
  function applySavedThumbnail() {
    if (thumbnailChange.action === 'none') return;
    currentThumb = thumbnailChange.action === 'replace'
      ? { name: 'api-icon.' + (thumbnailChange.file.type === 'image/png' ? 'png' : 'jpg'), src: thumbObjectUrl }
      : null;
    thumbnailChange = { action: 'none' };
    renderThumbnail();
  }

  /* The API now exists, so the next Save updates it and retries only the import. */
  function switchToEditAfterCreate(handle) {
    editingId = handle;
    editMode = true;
    skipImportConfirm = true;
    specFile = null;
    document.getElementById('wz-spec-input').value = '';
    renderSpecStep();
    document.getElementById('wz-handle').readOnly = true;
    document.getElementById('wz-type').disabled = true;
    document.getElementById('cfg-wizard-title').textContent = wizardIsMcp ? 'Edit MCP Server' : 'Edit API';
    renderAssetsView();
    updateWizardStep(2);
  }

  /* ── bulk selection (shared by the APIs and MCP tables, each scoped to its own tbody) ── */
  var pendingBulkIds = null;

  function initBulkSelect(cfg) {
    var tbody = document.getElementById(cfg.tbodyId);
    if (!tbody) return;

    function selected() {
      return Array.prototype.slice.call(tbody.querySelectorAll('.cfg-row-check:checked'));
    }
    function sync() {
      var checks = selected();
      var bar = document.getElementById(cfg.barId);
      var countEl = document.getElementById(cfg.countId);
      if (bar) bar.style.display = checks.length > 0 ? 'flex' : 'none';
      if (countEl) countEl.textContent = checks.length + ' ' + cfg.noun + (checks.length === 1 ? '' : 's') + ' selected';
      var allChecks = tbody.querySelectorAll('.cfg-row-check');
      var selectAll = document.getElementById(cfg.selectAllId);
      if (selectAll) {
        selectAll.checked = allChecks.length > 0 && checks.length === allChecks.length;
        selectAll.indeterminate = checks.length > 0 && checks.length < allChecks.length;
      }
    }

    var selectAll = document.getElementById(cfg.selectAllId);
    if (selectAll) selectAll.addEventListener('change', function() {
      var checked = this.checked;
      tbody.querySelectorAll('.cfg-row-check').forEach(function(c) { c.checked = checked; });
      sync();
    });

    tbody.addEventListener('change', function(e) {
      if (e.target.classList.contains('cfg-row-check')) sync();
    });

    var delBtn = document.getElementById(cfg.deleteBtnId);
    if (delBtn) delBtn.addEventListener('click', function() {
      var checks = selected();
      if (!checks.length) return;
      pendingBulkIds = checks.map(function(c) { return { id: c.dataset.id, name: c.dataset.name }; });
      pendingDelId = null;
      var label = checks.length + ' selected ' + cfg.noun + (checks.length === 1 ? '' : 's');
      document.getElementById('cfg-del-api-name-txt').textContent = label;
      document.getElementById('cfg-delete-api-modal').style.display = 'flex';
    });
  }

  initBulkSelect({ tbodyId: 'cfg-apis-tbody', selectAllId: 'cfg-select-all',      barId: 'cfg-bulk-bar',      countId: 'cfg-bulk-bar-count',      deleteBtnId: 'cfg-bulk-delete-btn',      noun: 'API' });
  initBulkSelect({ tbodyId: 'cfg-mcps-tbody', selectAllId: 'cfg-mcps-select-all', barId: 'cfg-mcps-bulk-bar', countId: 'cfg-mcps-bulk-bar-count', deleteBtnId: 'cfg-mcps-bulk-delete-btn', noun: 'MCP server' });

  /* ── delete ── */
  var pendingDelId = null;
  document.getElementById('cfg-del-api-cancel').addEventListener('click', function() {
    document.getElementById('cfg-delete-api-modal').style.display = 'none';
  });
  document.getElementById('cfg-delete-api-modal').addEventListener('click', function(e) {
    if (e.target===this) this.style.display='none';
  });
  document.getElementById('cfg-del-api-confirm').addEventListener('click', async function() {
    document.getElementById('cfg-delete-api-modal').style.display = 'none';

    if (pendingBulkIds && pendingBulkIds.length) {
      var ids = pendingBulkIds.slice();
      pendingBulkIds = null;
      var failCount = 0;
      await Promise.all(ids.map(async function(item) {
        try {
          var r = await fetch(window.apiPortalApi.root(mutationBasePath(item.id)+'/'+encodeURIComponent(item.id)), {
            method: 'DELETE',
            headers: { 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
          });
          if (r.ok || r.status===204) {
            var row = document.getElementById('cfg-api-row-'+item.id);
            if (row) row.remove();
          } else { failCount++; }
        } catch(e) { failCount++; }
      }));
      document.querySelectorAll('.cfg-row-check').forEach(function(c){ c.checked = false; });
      document.querySelectorAll('#cfg-select-all, #cfg-mcps-select-all').forEach(function(sa){ sa.checked = false; sa.indeterminate = false; });
      document.querySelectorAll('.cfg-bulk-bar').forEach(function(b){ b.style.display = 'none'; });
      await showAlert(
        failCount > 0 ? failCount + ' record(s) could not be deleted.' : 'Deleted.',
        failCount > 0 ? 'error' : 'success'
      );
      return;
    }

    if (!pendingDelId) return;
    try {
      var res = await fetch(window.apiPortalApi.root(mutationBasePath(pendingDelId)+'/'+encodeURIComponent(pendingDelId)), {
        method: 'DELETE',
        headers: { 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
      });
      if (res.ok || res.status===204) {
        await showAlert(mutationBasePath(pendingDelId) === '/mcp-servers' ? 'MCP server deleted.' : 'API deleted.', 'success');
        var row = document.getElementById('cfg-api-row-'+pendingDelId);
        if (row) row.remove();
        pendingDelId = null;
      } else {
        var err = await res.json().catch(function(){ return {}; });
        await showAlert('Delete failed: ' + reasonOf(err, res.statusText), 'error');
      }
    } catch(e) { await showAlert('Error: ' + e.message, 'error'); }
  });

  /* ── deprecate confirmation modal ── */
  var pendingDeprecateId   = null;
  var pendingDeprecateName = null;
  document.getElementById('cfg-dep-api-cancel').addEventListener('click', function() {
    document.getElementById('cfg-deprecate-api-modal').style.display = 'none';
    pendingDeprecateId = pendingDeprecateName = null;
  });
  document.getElementById('cfg-deprecate-api-modal').addEventListener('click', function(e) {
    if (e.target === this) { this.style.display = 'none'; pendingDeprecateId = pendingDeprecateName = null; }
  });
  document.getElementById('cfg-dep-api-confirm').addEventListener('click', async function() {
    document.getElementById('cfg-deprecate-api-modal').style.display = 'none';
    if (!pendingDeprecateId) return;
    await setApiStatus(pendingDeprecateId, pendingDeprecateName, 'DEPRECATED');
    pendingDeprecateId = pendingDeprecateName = null;
  });

  /* ── publish/unpublish ── */
  async function setApiStatus(apiId, apiName, newStatus) {
    /* fetch current metadata, patch status, PUT back — MCP records use /mcp-servers */
    var base = mutationBasePath(apiId);
    try {
      var res = await fetch(window.apiPortalApi.root(base+'/'+encodeURIComponent(apiId)), {
        headers: { 'Content-Type':'application/json', 'X-CSRF-Token': window.apiPortalApi.csrfToken() }
      });
      if (!res.ok) throw new Error(res.statusText);
      var apiData = await res.json();
      /* rebuild minimal meta with new status */
      var meta = Object.assign({}, apiData, {
        status: newStatus,
        endPoints: apiData.endPoints || {},
        subscriptionPlans: apiData.subscriptionPlans || [],
      });
      var fd = new FormData();
      fd.append('metadata', JSON.stringify(meta));
      var putRes = await fetch(window.apiPortalApi.root(base+'/'+encodeURIComponent(apiId)), {
        method: 'PUT',
        headers: { 'X-CSRF-Token': window.apiPortalApi.csrfToken() },
        body: fd,
      });
      if (putRes.ok) {
        await showAlert(newStatus === 'PUBLISHED' ? apiName+' published.' : apiName+' deprecated.', 'success');
        window.location.reload();
      } else {
        var e2 = await putRes.json().catch(function(){ return {}; });
        await showAlert('Failed: '+reasonOf(e2, putRes.statusText), 'error');
      }
    } catch(e) { await showAlert('Error: '+e.message, 'error'); }
  }

  /* ── load API data from pre-built map ── */
  function apiDataFromRow(id) { return apiMap[id] || null; }

  /* Which REST resource family owns this handle — MCP servers are managed via /mcp-servers,
     everything else via /apis. Falls back to /apis for unknown ids. */
  function mutationBasePath(id) {
    var api = apiMap[id];
    return (api && api.apiType === 'Mcp') ? '/mcp-servers' : '/apis';
  }

  /* ── event delegation for table actions ── */
  document.addEventListener('click', function(e) {
    /* open dropdown */
    if (e.target.closest('.cfg-menu-trigger')) {
      e.stopPropagation();
      var t  = e.target.closest('.cfg-menu-trigger');
      var dd = t.parentElement.querySelector('.cfg-dropdown');
      var open = dd.style.display === 'flex';
      document.querySelectorAll('.cfg-dropdown').forEach(function(d){ d.style.display='none'; });
      if (!open) dd.style.display = 'flex';
      return;
    }
    if (!e.target.closest('.cfg-dropdown')) {
      document.querySelectorAll('.cfg-dropdown').forEach(function(d){ d.style.display='none'; });
    }

    /* view details */
    if (e.target.closest('.cfg-view-trigger')) {
      var btn = e.target.closest('.cfg-view-trigger');
      document.querySelectorAll('.cfg-dropdown').forEach(function(d){ d.style.display='none'; });
      openDrawer(apiDataFromRow(btn.dataset.id));
      return;
    }

    /* edit */
    if (e.target.closest('.cfg-edit-trigger')) {
      btn = e.target.closest('.cfg-edit-trigger');
      document.querySelectorAll('.cfg-dropdown').forEach(function(d){ d.style.display='none'; });
      var api = apiDataFromRow(btn.dataset.id);
      if (api) showWizard(api);
      return;
    }

    /* publish */
    if (e.target.closest('.cfg-publish-trigger')) {
      btn = e.target.closest('.cfg-publish-trigger');
      document.querySelectorAll('.cfg-dropdown').forEach(function(d){ d.style.display='none'; });
      setApiStatus(btn.dataset.id, btn.dataset.name, 'PUBLISHED');
      return;
    }

    /* deprecate */
    if (e.target.closest('.cfg-unpublish-trigger')) {
      btn = e.target.closest('.cfg-unpublish-trigger');
      document.querySelectorAll('.cfg-dropdown').forEach(function(d){ d.style.display='none'; });
      pendingDeprecateId   = btn.dataset.id;
      pendingDeprecateName = btn.dataset.name;
      document.getElementById('cfg-dep-api-name-txt').textContent = btn.dataset.name;
      document.getElementById('cfg-deprecate-api-modal').style.display = 'flex';
      return;
    }

    /* delete */
    if (e.target.closest('.cfg-delete-trigger')) {
      btn = e.target.closest('.cfg-delete-trigger');
      e.stopPropagation();
      document.querySelectorAll('.cfg-dropdown').forEach(function(d){ d.style.display='none'; });
      pendingDelId = btn.dataset.id;
      document.getElementById('cfg-del-api-name-txt').textContent = btn.dataset.name;
      document.getElementById('cfg-delete-api-modal').style.display = 'flex';
      return;
    }
  });

  /* ── Add API btn ── */
  /* ── step 0 validation ── */
  function setFieldError(inputId, errorId, msg) {
    var errEl   = document.getElementById(errorId);
    var inputEl = document.getElementById(inputId);
    if (errEl)   { errEl.textContent = msg; errEl.style.display = msg ? 'block' : 'none'; }
    if (inputEl) { inputEl.classList.toggle('cfg-form-input--error', !!msg); }
  }

  /* Frontend-only URL check for the endpoint fields — a valid http/https URL, or a
     ws/wss URL when the API is a WebSocket type. */
  function isValidHttpUrl(s, allowWs) {
    var u;
    try { u = new URL(s); } catch (e) { return false; }
    if (allowWs && (u.protocol === 'ws:' || u.protocol === 'wss:')) return true;
    return u.protocol === 'http:' || u.protocol === 'https:';
  }

  /* The type being saved: MCP when the field is hidden, the original type when editing
     a type the dropdown doesn't list (WebSub/SOAP), otherwise the dropdown selection. */
  function selectedApiType() {
    if (wizardIsMcp) return 'Mcp';
    if (editMode && wizardEditType && !TYPE_DROPDOWN_VALUES[wizardEditType]) return wizardEditType;
    var el = document.getElementById('wz-type');
    return el ? el.value : 'RestApi';
  }

  function validateStep0() {
    var ok = true;
    var emailRe = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

    var name = v('wz-name');
    setFieldError('wz-name', 'wz-name-error', name ? '' : 'Name is required.');
    if (!name) ok = false;

    var version = v('wz-version');
    setFieldError('wz-version', 'wz-version-error', version ? '' : 'Version is required.');
    if (!version) ok = false;

    // Description is optional — api_metadata.description is nullable and the
    // create/update API never required it.
    setFieldError('wz-desc', 'wz-desc-error', '');

    var handle = v('wz-handle');
    if (!handle) {
      setFieldError('wz-handle', 'wz-handle-error', 'Handle is required.');
      ok = false;
    } else if (!/^[a-z0-9][a-z0-9\-.]*[a-z0-9]$|^[a-z0-9]$/.test(handle)) {
      setFieldError('wz-handle', 'wz-handle-error', 'Must be lowercase letters, numbers, hyphens, and dots only.');
      ok = false;
    } else {
      setFieldError('wz-handle', 'wz-handle-error', '');
    }

    var typeMissing = !selectedApiType();
    setFieldError('wz-type', 'wz-type-error', typeMissing ? 'API type is required.' : '');
    if (typeMissing) ok = false;

    var allowWs = selectedApiType() === 'WS';
    var urlErrMsg = allowWs
      ? 'Enter a valid ws://, wss://, http://, or https:// URL.'
      : 'Enter a valid http:// or https:// URL.';

    var prodUrl = v('wz-prod');
    if (prodUrl && !isValidHttpUrl(prodUrl, allowWs)) {
      setFieldError('wz-prod', 'wz-prod-error', urlErrMsg);
      ok = false;
    } else {
      setFieldError('wz-prod', 'wz-prod-error', '');
    }

    var sandboxUrl = v('wz-sandbox');
    if (sandboxUrl && !isValidHttpUrl(sandboxUrl, allowWs)) {
      setFieldError('wz-sandbox', 'wz-sandbox-error', urlErrMsg);
      ok = false;
    } else {
      setFieldError('wz-sandbox', 'wz-sandbox-error', '');
    }

    var techEmail = v('wz-tech-email');
    if (techEmail && !emailRe.test(techEmail)) {
      setFieldError('wz-tech-email', 'wz-tech-email-error', 'Invalid email address.');
      ok = false;
    } else {
      setFieldError('wz-tech-email', 'wz-tech-email-error', '');
    }

    var bizEmail = v('wz-biz-email');
    if (bizEmail && !emailRe.test(bizEmail)) {
      setFieldError('wz-biz-email', 'wz-biz-email-error', 'Invalid email address.');
      ok = false;
    } else {
      setFieldError('wz-biz-email', 'wz-biz-email-error', '');
    }

    return ok;
  }

  document.getElementById('cfg-add-api-btn').addEventListener('click', function() { showWizard(null); });
  document.getElementById('cfg-add-mcp-btn').addEventListener('click', function() { showWizard(null, 'mcp'); });

  document.getElementById('cfg-wizard-back-link').addEventListener('click', function(e) { e.preventDefault(); hideWizard(); });
  document.getElementById('cfg-wizard-cancel').addEventListener('click', function() { hideWizard(); });
  document.getElementById('cfg-wizard-back-step').addEventListener('click', function() { if(currentStep>0) updateWizardStep(currentStep-1); });
  document.getElementById('cfg-wizard-next').addEventListener('click', async function() {
    if (currentStep === 0) {
      if (!validateStep0()) return;
      updateWizardStep(1);
    } else if (currentStep === 1) {
      if (!specFile && !editMode) {
        var errEl = document.getElementById('wz-spec-error');
        if (errEl) errEl.style.display = 'block';
        return;
      }
      updateWizardStep(2);
    } else {
      await saveApi();
    }
  });

  document.querySelectorAll('#cfg-apis-wizard .cfg-step').forEach(function(el) {
    el.addEventListener('click', function() {
      var s = parseInt(el.getAttribute('data-step'),10);
      if (s < currentStep) updateWizardStep(s);
    });
  });

  /* ── Spec ── */
  var SPEC_FORMATS = { RestApi: 'OpenAPI', WS: 'AsyncAPI', WebSubApi: 'AsyncAPI', GRAPHQL: 'GraphQL SDL', SOAP: 'WSDL' };
  var JSON_OR_YAML = ['.json', '.yaml', '.yml'];
  var SPEC_EXTENSIONS = {
    RestApi: JSON_OR_YAML, WS: JSON_OR_YAML, WebSubApi: JSON_OR_YAML, Mcp: JSON_OR_YAML,
    GRAPHQL: ['.graphql', '.gql'], SOAP: ['.wsdl', '.xml']
  };

  function specExtensions() { return SPEC_EXTENSIONS[selectedApiType()] || JSON_OR_YAML; }

  function specFileFits(f) {
    var name = f.name.toLowerCase();
    return specExtensions().some(function(ext) { return name.slice(-ext.length) === ext; });
  }

  function specTypeMessage() {
    var exts = specExtensions();
    var list = exts.length > 1 ? exts.slice(0, -1).join(', ') + ' or ' + exts[exts.length - 1] : exts[0];
    return (wizardIsMcp ? 'The tools schema' : 'The ' + specFormatLabel() + ' spec') + ' must be a ' + list + ' file.';
  }

  /* The format follows the API type chosen on Details; the file itself is not parsed. */
  function specFormatLabel() {
    if (wizardIsMcp) return 'Tools schema';
    return SPEC_FORMATS[selectedApiType()] || 'OpenAPI';
  }

  function renderSpecStep() {
    var desc = document.getElementById('wz-spec-desc');
    if (wizardIsMcp) {
      desc.innerHTML = 'Upload the MCP tools schema that defines this server’s tools. <span class="required">*</span> Required. Accepted: YAML or JSON (e.g. <code>definition.yaml</code>).';
    } else {
      desc.textContent = editMode ? 'Upload a new spec to replace the current one.' : 'The contract that defines this API. Required.';
    }
    document.getElementById('wz-spec-onfile').style.display = editMode ? 'flex' : 'none';
    document.getElementById('wz-spec-current-title').textContent = wizardIsMcp ? 'Current tools schema' : 'Current spec';
    document.getElementById('wz-spec-current-sub').textContent = 'On file for this ' + noun();
    document.getElementById('wz-spec-replaced-tag').hidden = !specFile;
    document.getElementById('wz-spec-formats').hidden = wizardIsMcp;
    var exts = specExtensions();
    document.getElementById('wz-spec-input').accept = exts.join(',');
    document.getElementById('wz-spec-format-name').textContent = specFormatLabel();
    var extCell = document.getElementById('wz-spec-format-exts');
    extCell.textContent = '';
    exts.forEach(function(ext, i) {
      if (i) extCell.appendChild(document.createTextNode(' '));
      var code = document.createElement('code');
      code.textContent = ext;
      extCell.appendChild(code);
    });

    var chip = document.getElementById('wz-spec-chip');
    chip.classList.toggle('visible', !!specFile);
    if (specFile) {
      document.getElementById('wz-spec-name').textContent = specFile.name;
      document.getElementById('wz-spec-sub').textContent =
        fmtSize(specFile.size) + ' · ' + specFormatLabel() + ' · uploaded when you save';
    }
  }

  function handleSpecFile(f) {
    if (!f) return;
    if (!specFileFits(f)) {
      showAlert(specTypeMessage(), 'error');
      return;
    }
    specFile = f;
    var errEl = document.getElementById('wz-spec-error');
    if (errEl) errEl.style.display = 'none';
    renderSpecStep();
  }

  document.getElementById('wz-spec-input').addEventListener('change', function(e) {
    handleSpecFile(e.target.files && e.target.files[0]);
  });
  document.getElementById('wz-spec-remove').addEventListener('click', function() {
    specFile = null;
    document.getElementById('wz-spec-input').value = '';
    renderSpecStep();
  });

  /* ── Thumbnail (Details) ── */
  var THUMBNAIL_TYPE_MESSAGE = 'Thumbnail must be a PNG or JPEG image.';

  function setThumbPreview(src) {
    var box = document.getElementById('wz-thumb-preview');
    box.className = 'cfg-thumb-preview';
    box.textContent = '';
    if (src) {
      var img = document.createElement('img');
      img.src = src;
      img.alt = '';
      box.appendChild(img);
      return;
    }
    box.classList.add('cfg-api-avatar', typeInfo(selectedApiType()).av);
    box.textContent = initials(v('wz-name')) || '?';
  }

  function renderThumbnail() {
    var action = thumbnailChange.action;
    var tag = document.getElementById('wz-thumb-tag');
    var name = document.getElementById('wz-thumb-name');
    if (action === 'replace') {
      setThumbPreview(thumbObjectUrl);
      name.textContent = thumbnailChange.file.name;
      tag.textContent = 'Replaced when you save';
    } else if (action === 'remove') {
      setThumbPreview(null);
      name.textContent = currentThumb.name;
      tag.textContent = 'Removed when you save';
    } else {
      setThumbPreview(currentThumb && currentThumb.src);
      name.textContent = currentThumb ? currentThumb.name : 'No thumbnail';
    }
    tag.hidden = action === 'none';
    name.classList.toggle('cfg-thumb-name--removed', action === 'remove');
    document.getElementById('wz-thumb-undo').hidden = action !== 'remove';
    document.getElementById('wz-thumb-remove').hidden = action === 'remove' || (action === 'none' && !currentThumb);
  }

  function showThumbError(message) {
    var el = document.getElementById('wz-thumb-error');
    el.textContent = message || '';
    el.style.display = message ? 'block' : 'none';
  }

  document.getElementById('wz-thumb-input').addEventListener('change', function(e) {
    var f = e.target.files && e.target.files[0];
    e.target.value = '';
    if (!f) return;
    if (thumbObjectUrl && !(currentThumb && currentThumb.src === thumbObjectUrl)) URL.revokeObjectURL(thumbObjectUrl);
    thumbObjectUrl = URL.createObjectURL(f);
    thumbnailChange = { action: 'replace', file: f };
    showThumbError('');
    renderThumbnail();
  });
  document.getElementById('wz-thumb-remove').addEventListener('click', function() {
    thumbnailChange = currentThumb ? { action: 'remove' } : { action: 'none' };
    showThumbError('');
    renderThumbnail();
  });
  document.getElementById('wz-thumb-undo').addEventListener('click', function() {
    thumbnailChange = { action: 'none' };
    renderThumbnail();
  });
  /* The default badge shows the name's initials and the type's colour. */
  document.getElementById('wz-name').addEventListener('input', function() { if (!thumbnailChange.file) renderThumbnail(); });
  document.getElementById('wz-type').addEventListener('change', function() {
    setFieldError('wz-type', 'wz-type-error', '');
    if (specFile && !specFileFits(specFile)) {
      specFile = null;
      document.getElementById('wz-spec-input').value = '';
    }
    if (!thumbnailChange.file) renderThumbnail();
  });

  function updateSubtitle() {
    document.getElementById('cfg-wizard-subtitle').textContent =
      [v('wz-name'), v('wz-version')].filter(Boolean).join(' · ');
  }
  document.getElementById('wz-name').addEventListener('input', updateSubtitle);
  document.getElementById('wz-version').addEventListener('input', updateSubtitle);

  /* drag & drop on the upload zone */
  (function() {
    var zone = document.getElementById('wz-spec-zone');
    if (!zone) return;
    zone.addEventListener('dragover', function(e) {
      e.preventDefault();
      e.stopPropagation();
      zone.classList.add('cfg-upload-zone--active');
    });
    zone.addEventListener('dragleave', function(e) {
      if (!zone.contains(e.relatedTarget)) {
        zone.classList.remove('cfg-upload-zone--active');
      }
    });
    zone.addEventListener('drop', function(e) {
      e.preventDefault();
      e.stopPropagation();
      zone.classList.remove('cfg-upload-zone--active');
      var files = e.dataTransfer && e.dataTransfer.files;
      if (files && files.length) handleSpecFile(files[0]);
    });
  }());

  /* ── Assets: Upload documents ──
     An uploaded file is stored in category Other, so it replaces the Other document of its
     name, and a document of that name in another category stays. */
  var DOC_TYPE_OTHER = 'DOC_Other';

  function isReplaced(doc) {
    return doc.type === DOC_TYPE_OTHER && docFiles.some(function(f) { return f.name === doc.name; });
  }

  function replacesExisting(file) {
    return existingDocs.some(function(doc) { return doc.type === DOC_TYPE_OTHER && doc.name === file.name; });
  }

  function isSameDoc(a, b) {
    return a.name === b.name && a.type === b.type;
  }

  function docLabel(doc) {
    return doc.type === DOC_TYPE_OTHER ? doc.name : doc.type.replace(/^DOC_/, '') + '/' + doc.name;
  }

  function docItem(name, tag, action, size) {
    var item = document.createElement('div');
    item.className = 'cfg-docs-item';
    item.innerHTML = '<span class="cfg-docs-icon"><i class="bi bi-file-text"></i></span>' +
      '<span class="cfg-docs-name">' + esc(name) + '</span>' +
      (size !== undefined ? '<span class="cfg-docs-size">' + esc(fmtSize(size)) + '</span>' : '') +
      (tag ? '<span class="cfg-docs-tag' + (tag === 'New' ? ' cfg-docs-tag--new' : '') + '">' + esc(tag) + '</span>' : '') +
      (action === 'undo'
        ? '<button type="button" class="cfg-docs-undo">Undo</button>'
        : action === 'remove' ? '<button type="button" class="cfg-docs-remove" title="Remove"><i class="bi bi-trash"></i></button>' : '');
    return item;
  }

  function renderDocs() {
    var existingList = document.getElementById('wz-existing-docs-list');
    var newList = document.getElementById('wz-docs-list');
    if (!existingList || !newList) return;
    existingList.innerHTML = '';
    newList.innerHTML = '';

    var shownExisting = 0;
    existingDocs.forEach(function(doc) {
      if (isReplaced(doc)) return;
      shownExisting++;
      var removed = docsToRemove.some(function(d) { return isSameDoc(d, doc); });
      var item = docItem(docLabel(doc), removed ? 'Will be removed' : '', removed ? 'undo' : 'remove');
      if (removed) item.classList.add('cfg-docs-item--removed');
      item.querySelector('button').addEventListener('click', function() {
        docsToRemove = removed
          ? docsToRemove.filter(function(d) { return !isSameDoc(d, doc); })
          : docsToRemove.concat(doc);
        renderDocs();
      });
      existingList.appendChild(item);
    });

    docFiles.forEach(function(f) {
      var item = docItem(f.name, replacesExisting(f) ? 'Replaces existing' : 'New', 'remove', f.size);
      item.querySelector('button').addEventListener('click', function() {
        docFiles = docFiles.filter(function(x) { return x !== f; });
        renderDocs();
      });
      newList.appendChild(item);
    });

    document.getElementById('wz-existing-docs-section').hidden = shownExisting === 0;
    document.getElementById('wz-new-docs-section').hidden = docFiles.length === 0;
    renderDocsSummary();
  }

  function renderDocsSummary() {
    var el = document.getElementById('wz-docs-summary');
    if (!el) return;
    var replaced = docFiles.filter(replacesExisting).length;
    var added = docFiles.length - replaced;
    var removed = docsToRemove.filter(function(d) { return !isReplaced(d); }).length;
    var parts = [[added, 'added'], [replaced, 'replaced'], [removed, 'removed']]
      .filter(function(p) { return p[0] > 0; })
      .map(function(p, i) {
        return i === 0 ? p[0] + (p[0] === 1 ? ' document will be ' : ' documents will be ') + p[1] : p[0] + ' ' + p[1];
      });
    var text = parts.length > 1 ? parts.slice(0, -1).join(', ') + ' and ' + parts[parts.length - 1] : parts.join('');
    el.textContent = text ? 'When you save: ' + text + '.' : '';
  }

  /* The documents the API save removes; an uploaded file overwrites its own name without being listed. */
  function docsToRemoveOnSave() {
    return docsToRemove.map(function(doc) { return { fileName: doc.name, type: doc.type }; });
  }

  /* The docs page opens a document as <name>.md, so only .md files are accepted. */
  function handleDocsFiles(files) {
    var refused = [];
    Array.prototype.slice.call(files || []).forEach(function(f) {
      if (f.name.slice(-3) !== '.md') { refused.push(f.name); return; }
      docFiles = docFiles.filter(function(x) { return x.name !== f.name; });
      docFiles.push(f);
    });
    renderDocs();
    if (refused.length) showAlert('Only Markdown (.md) documents are supported: ' + refused.join(', '), 'error');
  }

  document.getElementById('wz-docs-input').addEventListener('change', function(e) {
    handleDocsFiles(e.target.files);
    e.target.value = '';
  });

  (function() {
    var zone = document.getElementById('wz-docs-zone');
    if (!zone) return;
    zone.addEventListener('dragover', function(e) {
      e.preventDefault();
      e.stopPropagation();
      zone.classList.add('cfg-upload-compact--active');
    });
    zone.addEventListener('dragleave', function(e) {
      if (!zone.contains(e.relatedTarget)) {
        zone.classList.remove('cfg-upload-compact--active');
      }
    });
    zone.addEventListener('drop', function(e) {
      e.preventDefault();
      e.stopPropagation();
      zone.classList.remove('cfg-upload-compact--active');
      handleDocsFiles(e.dataTransfer && e.dataTransfer.files);
    });
  }());

  /* ── Assets: documents view and import view ── */
  function renderAssetsView() {
    document.getElementById('wz-assets-desc-docs').hidden = !!editingId;
    document.getElementById('wz-assets-desc-import').hidden = !editingId;
  }

  function setAssetsMode(mode) {
    assetsMode = mode;
    ['docs', 'import'].forEach(function(name) {
      document.getElementById('wz-assets-panel-' + name).hidden = name !== mode;
    });
    renderAssetsView();
  }

  /* Only the shown view is applied on save, so switching clears the one left. */
  document.getElementById('wz-assets-to-import').addEventListener('click', function() {
    docFiles = [];
    docsToRemove = [];
    renderDocs();
    setAssetsMode('import');
  });
  document.getElementById('wz-assets-to-docs').addEventListener('click', function() {
    resetContentUpload();
    setAssetsMode('docs');
  });

  /* ── Assets: Import content ── */
  function showContentError(message) {
    var errEl = document.getElementById('wz-content-error');
    if (!errEl) return;
    errEl.textContent = message || '';
    errEl.style.display = message ? 'block' : 'none';
  }

  function setContentRejected(rejected) {
    document.getElementById('wz-content-chip').classList.toggle('cfg-spec-chip--error', rejected);
    document.getElementById('wz-content-choose').hidden = !rejected;
    document.getElementById('wz-content-remove').hidden = rejected;
  }

  function resetContentUpload() {
    contentZipFile = null;
    var input = document.getElementById('wz-content-input');
    var chip  = document.getElementById('wz-content-chip');
    if (input) input.value = '';
    if (chip)  chip.classList.remove('visible');
    setContentRejected(false);
    showContentError('');
  }

  /* The rejected ZIP stays listed but is not sent again; another file must be chosen. */
  function markContentRejected() {
    contentZipFile = null;
    document.getElementById('wz-content-input').value = '';
    document.getElementById('wz-content-sub').textContent = 'Not uploaded';
    setContentRejected(true);
  }

  function contentZipProblem(f) {
    if (!/\.zip$/i.test(f.name)) return 'Unsupported file type. Accepted: .zip';
    if (!f.size) return 'The selected ZIP is empty.';
    return '';
  }

  function handleContentZipFile(f) {
    if (!f) return;
    var problem = contentZipProblem(f);
    if (problem) { resetContentUpload(); showContentError(problem); return; }
    contentZipFile = f;
    document.getElementById('wz-content-name').textContent = f.name;
    document.getElementById('wz-content-sub').textContent = fmtSize(f.size) + ' · Applied when you save';
    document.getElementById('wz-content-chip').classList.add('visible');
    setContentRejected(false);
    showContentError('');
  }

  function confirmReplaceContent() {
    var modal = document.getElementById('cfg-replace-content-modal');
    var confirmBtn = document.getElementById('cfg-replace-content-confirm');
    var cancelBtn = document.getElementById('cfg-replace-content-cancel');
    var opener = document.activeElement;
    document.getElementById('cfg-replace-content-api').textContent = v('wz-name');
    document.getElementById('cfg-replace-content-zip').textContent = contentZipFile.name;
    return new Promise(function(resolve) {
      function done(ok) {
        modal.style.display = 'none';
        confirmBtn.removeEventListener('click', onOk);
        cancelBtn.removeEventListener('click', onCancel);
        modal.removeEventListener('click', onOverlay);
        modal.removeEventListener('keydown', onKeydown);
        if (opener) opener.focus();
        resolve(ok);
      }
      function onOk() { done(true); }
      function onCancel() { done(false); }
      function onOverlay(e) { if (e.target === modal) done(false); }
      /* The dialog has two controls, so Tab and Shift+Tab both move to the other one. */
      function onKeydown(e) {
        if (e.key !== 'Tab') return;
        e.preventDefault();
        (document.activeElement === cancelBtn ? confirmBtn : cancelBtn).focus();
      }
      confirmBtn.addEventListener('click', onOk);
      cancelBtn.addEventListener('click', onCancel);
      modal.addEventListener('click', onOverlay);
      modal.addEventListener('keydown', onKeydown);
      modal.style.display = 'flex';
      cancelBtn.focus();
    });
  }

  (function() {
    var input  = document.getElementById('wz-content-input');
    var zone   = document.getElementById('wz-content-zone');
    var remove = document.getElementById('wz-content-remove');
    if (input) input.addEventListener('change', function(e) {
      handleContentZipFile(e.target.files && e.target.files[0]);
    });
    if (remove) remove.addEventListener('click', resetContentUpload);
    document.getElementById('wz-content-choose').addEventListener('click', function() { input.click(); });
    if (zone) {
      zone.addEventListener('dragover', function(e) {
        e.preventDefault(); e.stopPropagation();
        zone.classList.add('cfg-upload-zone--active');
      });
      zone.addEventListener('dragleave', function(e) {
        if (!zone.contains(e.relatedTarget)) zone.classList.remove('cfg-upload-zone--active');
      });
      zone.addEventListener('drop', function(e) {
        e.preventDefault(); e.stopPropagation();
        zone.classList.remove('cfg-upload-zone--active');
        handleContentZipFile(e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files[0]);
      });
    }
  }());

  /* ── API Detail Drawer ── */
  function openDrawer(api) {
    if (!api) return;
    var ti = typeInfo(api.apiType);
    var av = document.getElementById('drw-avatar');
    av.className = 'cfg-drawer-avatar ' + ti.av;
    av.textContent = initials(api.apiName).toUpperCase();
    document.getElementById('drw-name').textContent   = api.apiName;
    document.getElementById('drw-handle').textContent = '/' + api.apiHandle;
    var metaRow = document.getElementById('drw-meta-row');
    var statusClass = api.apiStatus === 'PUBLISHED'   ? 'cfg-status-badge cfg-status-published'   :
                      api.apiStatus === 'DEPRECATED'  ? 'cfg-status-badge cfg-status-deprecated'  :
                                                        'cfg-status-badge cfg-status-draft';
    var statusLabel = api.apiStatus === 'PUBLISHED'   ? '<span class="cfg-status-dot"></span>Published'  :
                      api.apiStatus === 'DEPRECATED'  ? '<span class="cfg-status-dot"></span>Deprecated' :
                                                        '<span class="cfg-status-dot"></span>Draft';
    metaRow.innerHTML =
      '<span class="cfg-type-badge '+ti.tb+'">'+esc(ti.label)+'</span>' +
      '<span class="'+statusClass+'">'+statusLabel+'</span>';
    document.getElementById('drw-desc').textContent = api.apiDescription || '';
    var grid = document.getElementById('drw-grid');
    function row(lbl, val, mono) {
      return '<span class="cfg-drawer-lbl">'+esc(lbl)+'</span><span class="cfg-drawer-val'+(mono?' cfg-drawer-val--mono':'')+'">'+esc(val||'—')+'</span>';
    }
    var polNames = (api.subscriptionPlans||[]).map(function(p){ return typeof p === 'string' ? p : (p.displayName||p.planName||''); }).filter(Boolean);
    grid.innerHTML = [
      row('Version', api.apiVersion),
      row('Agent visibility', api.agentVisibility),
      row('Production URL', api.productionUrl, true),
      row('Sandbox URL', api.sandboxUrl, true),
      row('Tags', Array.isArray(api.tags) ? api.tags.join(', ') : api.tags),
      row('Plans', polNames.join(', ')),
    ].join('');
    document.getElementById('cfg-drawer-edit-btn').onclick = function() {
      document.getElementById('cfg-detail-drawer').classList.remove('open');
      showWizard(api);
    };
    document.getElementById('cfg-detail-drawer').classList.add('open');
  }
  document.getElementById('cfg-drawer-close').addEventListener('click', function() {
    document.getElementById('cfg-detail-drawer').classList.remove('open');
  });
  document.getElementById('cfg-drawer-close-foot').addEventListener('click', function() {
    document.getElementById('cfg-detail-drawer').classList.remove('open');
  });
  document.getElementById('cfg-detail-drawer').addEventListener('click', function(e) {
    if (e.target === this) this.classList.remove('open');
  });
}());
