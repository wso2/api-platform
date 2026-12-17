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

// Settings → Agents: list, add/edit wizard and row actions. agent-document.js builds the flat JSON sent.
(function () {
  var panel = document.getElementById('cfg-agents');
  var Doc = window.cfgAgentDocument;
  if (!panel || !Doc) return;

  function el(id) { return document.getElementById(id); }
  function val(id) { var e = el(id); return e ? e.value.trim() : ''; }
  function setVal(id, value) { var e = el(id); if (e) e.value = value || ''; }
  function show(id, on) { var e = el(id); if (e) e.style.display = on ? '' : 'none'; }
  function showModal(id, on) { var e = el(id); if (e) e.style.display = on ? 'flex' : 'none'; }
  function checked(id) { var e = el(id); return Boolean(e && e.checked); }
  function fileOf(id) { var e = el(id); return e && e.files && e.files[0] ? e.files[0] : null; }
  function clearFile(id) { var e = el(id); if (e) e.value = ''; }
  function url(path) { return window.apiPortalApi.root(path); }
  function csrf() { return { 'X-CSRF-Token': window.apiPortalApi.csrfToken() }; }
  function agentPath(id) { return '/agents/' + encodeURIComponent(id); }
  function alertMsg(message, type) { return typeof showAlert === 'function' ? showAlert(message, type) : Promise.resolve(); }

  var rows = [];
  try { rows = JSON.parse((el('cfg-agents-data') || {}).textContent || '[]'); } catch (e) { rows = []; }
  function rowOf(id) { return rows.filter(function (r) { return r.apiId === id; })[0] || null; }

  async function getAgent(id) {
    var res = await fetch(url(agentPath(id)), { headers: csrf() });
    if (!res.ok) throw new Error(Doc.errorMessages(await res.json().catch(function () { return {}; }), res.statusText)[0]);
    return res.json();
  }

  function showErrors(boxId, messages) {
    var box = el(boxId);
    if (!box) return;
    box.innerHTML = '';
    if (!messages || !messages.length) { box.style.display = 'none'; return; }
    var title = document.createElement('p');
    title.className = 'ag-errors-title';
    title.textContent = messages.length === 1 ? 'Fix this and try again:' : 'Fix these ' + messages.length + ' problems and try again:';
    var ul = document.createElement('ul');
    messages.forEach(function (m) { var li = document.createElement('li'); li.textContent = m; ul.appendChild(li); });
    box.appendChild(title);
    box.appendChild(ul);
    box.style.display = '';
  }

  // ── Errors under their fields ────────────────────────────────────────────
  var FIELD_TARGETS = {
    handle: 'ag-handle', name: 'ag-name', version: 'ag-version', description: 'ag-desc', thumbnail: 'ag-thumb-input',
    models: 'ag-models', agentId: 'ag-agent-id',
    labels: 'ag-labels', tags: 'ag-tags-wrap', plans: 'ag-plans-wrap', skills: 'ag-skills',
    'a2a.productionUrl': 'ag-a2a-prod', 'a2a.sandboxUrl': 'ag-a2a-sandbox', 'a2a.cardUrl': 'ag-a2a-card-url',
    'rest.productionUrl': 'ag-rest-prod', 'rest.sandboxUrl': 'ag-rest-sandbox', 'rest.protocol': 'ag-rest-protocol',
    'owners.technicalOwner': 'ag-tech-owner', 'owners.technicalOwnerEmail': 'ag-tech-email',
    'owners.businessOwner': 'ag-biz-owner', 'owners.businessOwnerEmail': 'ag-biz-email',
  };
  function targetOf(key) {
    if (!key) return null;
    var file = /^file\.(a2a|rest|event|local)$/.exec(key);
    if (file) return panel.querySelector('[data-ag-file="' + file[1] + '"]');
    return FIELD_TARGETS[key] ? el(FIELD_TARGETS[key]) : null;
  }
  function clearFieldErrors() {
    panel.querySelectorAll('.ag-field-error').forEach(function (n) { n.remove(); });
    panel.querySelectorAll('.cfg-form-input--error').forEach(function (n) { n.classList.remove('cfg-form-input--error'); });
  }
  // `after`: put the note right after the target instead of at the end of its form group.
  function fieldError(target, message, after) {
    var note = document.createElement('p');
    note.className = 'cfg-field-error ag-field-error';
    note.setAttribute('role', 'alert');
    note.textContent = message;
    if (after) {
      target.insertAdjacentElement('afterend', note);
    } else {
      (target.closest('.cfg-form-group') || target.parentNode).appendChild(note);
    }
    if (/^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName)) target.classList.add('cfg-form-input--error');
    for (var fold = target.closest('details'); fold; fold = fold.parentElement && fold.parentElement.closest('details')) {
      fold.open = true;
    }
  }
  // Returns the messages no field claims.
  function placeErrors(messages, doc) {
    clearFieldErrors();
    var rest = [];
    var firstStep = null;
    messages.forEach(function (message) {
      var target = targetOf(Doc.fieldFor(message, doc));
      if (!target) { rest.push(message); return; }
      var step = target.closest('.cfg-wizard-step');
      var index = step ? Number(step.id.replace('ag-wstep-', '')) : null;
      if (index !== null && (firstStep === null || index < firstStep)) firstStep = index;
      fieldError(target, message);
    });
    if (firstStep !== null && firstStep !== state.step) goTo(firstStep);
    return rest;
  }

  // ── Labels ───────────────────────────────────────────────────────────────
  // The chosen values, or null when the page has no picker (no labels, or they could not be loaded).
  function pickerValues(id) {
    var root = el(id);
    if (!root) return null;
    return Array.prototype.slice.call(root.querySelectorAll('.cfg-label-toggle[aria-pressed="true"]'))
      .map(function (b) { return b.dataset.value; });
  }
  function setPicker(id, values) {
    var root = el(id);
    if (!root) return;
    root.querySelectorAll('.cfg-label-toggle').forEach(function (b) {
      var on = values.indexOf(b.dataset.value) !== -1;
      b.setAttribute('aria-pressed', on ? 'true' : 'false');
      b.classList.toggle('selected', on);
    });
  }
  (function () {
    var root = el('ag-labels');
    if (!root) return;
    root.addEventListener('click', function (e) {
      var chip = e.target.closest('.cfg-label-toggle');
      if (!chip) return;
      var on = chip.getAttribute('aria-pressed') === 'true';
      chip.setAttribute('aria-pressed', on ? 'false' : 'true');
      chip.classList.toggle('selected', !on);
    });
  }());

  // ── Tags ─────────────────────────────────────────────────────────────────
  var tagChips = window.cfgChipInput ? window.cfgChipInput.create({
    wrapId: 'ag-tags-wrap', chipsId: 'ag-tags-chips', inputId: 'ag-tags-input',
  }) : null;

  // ── Subscription plans ───────────────────────────────────────────────────
  var allPlans = [];
  try { allPlans = JSON.parse((el('cfg-plans-data') || {}).textContent || '[]') || []; } catch (e) { allPlans = []; }
  var planChips = [];
  function planOf(handle) {
    return allPlans.filter(function (p) { return p.planName === handle; })[0] || { planName: handle, displayName: handle };
  }
  function renderPlanChips() {
    var box = el('ag-plans-chips');
    if (!box) return;
    box.innerHTML = '';
    planChips.forEach(function (handle) {
      var chip = document.createElement('span');
      chip.className = 'cfg-chip';
      chip.appendChild(document.createTextNode(planOf(handle).displayName || handle));
      var remove = document.createElement('button');
      remove.type = 'button';
      remove.className = 'cfg-chip-remove';
      remove.title = 'Remove';
      remove.innerHTML = '<i class="bi bi-x"></i>';
      remove.addEventListener('click', function (e) {
        e.stopPropagation();
        planChips = planChips.filter(function (h) { return h !== handle; });
        renderPlanChips();
      });
      chip.appendChild(remove);
      box.appendChild(chip);
    });
  }
  function showPlanDropdown(query) {
    var dd = el('ag-plans-dropdown');
    if (!dd) return;
    var q = String(query || '').toLowerCase().trim();
    var matches = allPlans.filter(function (p) {
      if (planChips.indexOf(p.planName) !== -1) return false;
      // A deprecated plan can't be added; one the agent already offers stays as its chip.
      if (p.deprecated) return false;
      return !q || [p.displayName, p.planName, p.description].some(function (t) {
        return String(t || '').toLowerCase().indexOf(q) !== -1;
      });
    });
    dd.innerHTML = '';
    if (!matches.length) {
      var none = document.createElement('div');
      none.className = 'cfg-chip-dd-empty';
      none.textContent = 'No matching plans';
      dd.appendChild(none);
    }
    matches.forEach(function (p) {
      var item = document.createElement('div');
      item.className = 'cfg-chip-dd-item';
      var name = document.createElement('div');
      name.className = 'cfg-chip-dd-name';
      name.textContent = p.displayName || p.planName;
      item.appendChild(name);
      if (p.description) {
        var desc = document.createElement('div');
        desc.className = 'cfg-chip-dd-desc';
        desc.textContent = p.description;
        item.appendChild(desc);
      }
      item.addEventListener('mousedown', function (e) {
        e.preventDefault();
        if (planChips.indexOf(p.planName) === -1) planChips.push(p.planName);
        renderPlanChips();
        el('ag-plans-search').value = '';
        dd.style.display = 'none';
      });
      dd.appendChild(item);
    });
    dd.style.display = 'block';
  }
  (function () {
    var search = el('ag-plans-search');
    if (!search) return;
    el('ag-plans-wrap').addEventListener('click', function () { search.focus(); });
    search.addEventListener('focus', function () { showPlanDropdown(search.value); });
    search.addEventListener('input', function () { showPlanDropdown(search.value); });
    search.addEventListener('blur', function () { setTimeout(function () { el('ag-plans-dropdown').style.display = 'none'; }, 160); });
    search.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { el('ag-plans-dropdown').style.display = 'none'; search.blur(); }
    });
  }());

  // ── Wizard state ─────────────────────────────────────────────────────────
  var STEPS = 4;
  function lastStep() { return STEPS - 1; }
  var state = null;

  function freshState(agent) {
    return {
      step: 0,
      editId: agent ? agent.id : null,
      agent: agent,
      form: Doc.formFromAgent(agent),
      docs: [],
      docsToRemove: [],
      existingDocs: agent ? ((rowOf(agent.id) || {}).existingDocs || []) : [],
      handleTouched: Boolean(agent),
      // The fields a newly chosen card filled, with the value it gave.
      cardFilled: {},
      // True once the agent is saved while the wizard stays open: the list behind it is out of date.
      listStale: false,
      assetsMode: 'docs',
      contentZip: null,
      thumbChange: { action: 'none' },
      thumbCurrent: agent && (rowOf(agent.id) || {}).thumbnailFileName
        ? { name: rowOf(agent.id).thumbnailFileName, src: rowOf(agent.id).thumbnailUrl } : null,
    };
  }

  function cardInForce() {
    return checked('ag-use-a2a') && (Boolean(fileOf('ag-a2a-file')) || state.form.hasFile.A2A);
  }

  // Raised by every wizard or row action, so an Edit still loading can't replace a newer one.
  var openRequest = 0;

  function openWizard(agent) {
    openRequest++;
    state = freshState(agent);
    var f = state.form;
    el('ag-card-skills-list').innerHTML = '';
    el('ag-wz-title').textContent = agent ? 'Edit Agent' : 'Add Agent';
    setVal('ag-name', f.displayName);
    setVal('ag-version', f.version);
    setVal('ag-desc', f.description);
    setVal('ag-handle', f.handle);
    el('ag-handle').readOnly = Boolean(agent);
    setVal('ag-agent-id', f.agentId);
    renderThumbnail();
    resetContentUpload();
    setAssetsMode('docs');
    if (tagChips) tagChips.set(f.tags);
    // New agents land in the default view.
    setPicker('ag-labels', agent ? f.labels : ['default']);
    renderModels(f.models);
    planChips = f.subscriptionPlans.slice();
    renderPlanChips();
    setVal('ag-tech-owner', f.owners.technicalOwner);
    setVal('ag-tech-email', f.owners.technicalOwnerEmail);
    setVal('ag-biz-owner', f.owners.businessOwner);
    setVal('ag-biz-email', f.owners.businessOwnerEmail);
    setVisibility(f.agentVisibility);

    el('ag-use-a2a').checked = Boolean(f.a2a);
    setVal('ag-a2a-prod', f.a2a && f.a2a.productionUrl);
    setVal('ag-a2a-sandbox', f.a2a && f.a2a.sandboxUrl);
    setVal('ag-a2a-card-url', f.a2a && f.a2a.cardUrl);
    el('ag-use-rest').checked = Boolean(f.rest);
    setVal('ag-rest-prod', f.rest && f.rest.productionUrl);
    setVal('ag-rest-sandbox', f.rest && f.rest.sandboxUrl);
    setVal('ag-rest-protocol', f.rest && f.rest.protocol);
    el('ag-use-event').checked = f.event;
    el('ag-use-local').checked = f.local;
    clearFile('ag-docs-input');
    FILE_KINDS.forEach(function (kind) { setFile(kind, null); });

    renderSkills(f.skills);
    renderDocs();
    syncInterfaces();
    // Optional sections start folded unless they hold something.
    openFold('ag-fold-labels', agent && (f.labels.length || f.tags.length));
    openFold('ag-fold-owners', agent && Object.keys(f.owners).some(function (k) { return f.owners[k]; }));
    openFold('ag-fold-plans', f.subscriptionPlans.length);
    showErrors('ag-wz-errors', []);
    clearFieldErrors();
    show('cfg-agents-list', false);
    show('cfg-agents-wizard', true);
    goTo(0);
  }

  function closeWizard() {
    if (state && state.listStale) { window.location.reload(); return; }
    openRequest++;
    state = null;
    show('cfg-agents-wizard', false);
    show('cfg-agents-list', true);
  }

  function setVisibility(value) {
    el('ag-vis-visible').classList.toggle('active', value !== 'HIDDEN');
    el('ag-vis-hidden').classList.toggle('active', value === 'HIDDEN');
  }
  el('ag-vis-visible').addEventListener('click', function () { setVisibility('VISIBLE'); });
  el('ag-vis-hidden').addEventListener('click', function () { setVisibility('HIDDEN'); });

  // Handle follows the name until edited by hand.
  // As the API and MCP wizards do: name and version.
  function autoHandle() {
    if (!state || state.handleTouched || state.editId) return;
    var name = val('ag-name').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
    var version = val('ag-version').toLowerCase().replace(/[^a-z0-9.]+/g, '-').replace(/^-|-$/g, '');
    setVal('ag-handle', name && version ? name + '-' + version : name || version);
  }

  // ── Thumbnail ─────────────────────────────────────────────────────────────
  var thumbObjectUrl = null;
  function setThumbPreview(src) {
    var box = el('ag-thumb-preview');
    box.className = 'cfg-thumb-preview';
    box.textContent = '';
    if (src) {
      var img = document.createElement('img');
      img.src = src;
      img.alt = '';
      box.appendChild(img);
      return;
    }
    box.classList.add('cfg-api-avatar', 'cfg-api-avatar--agent');
    box.textContent = val('ag-name').substring(0, 2).toUpperCase() || '?';
  }
  function renderThumbnail() {
    var change = state.thumbChange;
    var current = state.thumbCurrent;
    var tag = el('ag-thumb-tag');
    var name = el('ag-thumb-name');
    if (change.action === 'replace') {
      setThumbPreview(thumbObjectUrl);
      name.textContent = change.file.name;
      tag.textContent = 'Replaced when you save';
    } else if (change.action === 'remove') {
      setThumbPreview(null);
      name.textContent = current.name;
      tag.textContent = 'Removed when you save';
    } else {
      setThumbPreview(current && current.src);
      name.textContent = current ? current.name : 'No thumbnail';
    }
    tag.hidden = change.action === 'none';
    name.classList.toggle('cfg-thumb-name--removed', change.action === 'remove');
    el('ag-thumb-undo').hidden = change.action !== 'remove';
    el('ag-thumb-remove').hidden = change.action === 'remove' || (change.action === 'none' && !current);
  }
  el('ag-thumb-input').addEventListener('change', function (e) {
    var file = e.target.files && e.target.files[0];
    e.target.value = '';
    if (!file || !state) return;
    if (thumbObjectUrl && !(state.thumbCurrent && state.thumbCurrent.src === thumbObjectUrl)) URL.revokeObjectURL(thumbObjectUrl);
    thumbObjectUrl = URL.createObjectURL(file);
    state.thumbChange = { action: 'replace', file: file };
    renderThumbnail();
  });
  el('ag-thumb-remove').addEventListener('click', function () {
    state.thumbChange = state.thumbCurrent ? { action: 'remove' } : { action: 'none' };
    renderThumbnail();
  });
  el('ag-thumb-undo').addEventListener('click', function () {
    state.thumbChange = { action: 'none' };
    renderThumbnail();
  });

  el('ag-name').addEventListener('input', function () {
    if (state && state.thumbChange.action !== 'replace') renderThumbnail();
    autoHandle();
  });
  el('ag-version').addEventListener('input', autoHandle);
  el('ag-handle').addEventListener('input', function () { if (state) state.handleTouched = true; });

  function openFold(id, on) { var e = el(id); if (e) e.open = Boolean(on); }

  // With A2A the card supplies skills and the listing fields; plans need A2A or REST.
  function syncInterfaces() {
    panel.querySelectorAll('.ag-iface').forEach(function (section) {
      var box = section.querySelector('input[type="checkbox"]');
      section.querySelector('.ag-iface-body').style.display = box.checked ? '' : 'none';
      section.classList.toggle('is-on', box.checked);
    });
    var card = cardInForce();
    var a2a = checked('ag-use-a2a');
    show('ag-fold-plans', a2a || checked('ag-use-rest'));
    panel.querySelectorAll('.ag-listing-required').forEach(function (n) { n.style.display = a2a ? 'none' : ''; });
    show('ag-sec-skills', !a2a);
    show('ag-sec-card-skills', card);
    if (card) renderCardSkills();
  }

  var LISTING_FIELDS = { displayName: 'ag-name', version: 'ag-version', description: 'ag-desc' };

  // A chosen card fills fields that are empty or still hold what a card chosen before it filled. A saved
  // agent's name, version and description are its own: a new card doesn't change them.
  async function readCardValues() {
    var file = fileOf('ag-a2a-file');
    if (!file) return;
    var run = state;
    var card;
    try { card = JSON.parse(await file.text()); } catch (e) { card = null; }
    if (run !== state || file !== fileOf('ag-a2a-file')) return;
    if (!card || typeof card !== 'object') return;
    var next = cardListingValues(card);
    Object.keys(LISTING_FIELDS).forEach(function (key) {
      var id = LISTING_FIELDS[key];
      var current = val(id);
      if (current && current !== state.cardFilled[key]) return;
      setVal(id, next[key]);
      // Read back: an input may normalize what it is given.
      state.cardFilled[key] = val(id);
    });
    autoHandle();
    if (state.thumbChange.action !== 'replace') renderThumbnail();
  }

  // Fields still holding the removed card's values go back to their opening values.
  function forgetChosenCard() {
    var opened = Doc.formFromAgent(state.agent);
    Object.keys(LISTING_FIELDS).forEach(function (key) {
      var id = LISTING_FIELDS[key];
      if (state.cardFilled[key] && val(id) === state.cardFilled[key]) setVal(id, opened[key]);
    });
    state.cardFilled = {};
  }

  ['ag-use-a2a', 'ag-use-rest', 'ag-use-event', 'ag-use-local'].forEach(function (id) {
    el(id).addEventListener('change', syncInterfaces);
  });

  function dropZone(zone, activeClass, onFiles) {
    zone.addEventListener('dragover', function (e) { e.preventDefault(); zone.classList.add(activeClass); });
    zone.addEventListener('dragleave', function (e) {
      if (!zone.contains(e.relatedTarget)) zone.classList.remove(activeClass);
    });
    zone.addEventListener('drop', function (e) {
      e.preventDefault();
      zone.classList.remove(activeClass);
      onFiles(e.dataTransfer && e.dataTransfer.files);
    });
  }

  // ── Definition files ─────────────────────────────────────────────────────
  var FILE_KINDS = ['a2a', 'rest', 'event', 'local'];
  var FILE_TYPE = { a2a: 'A2A', rest: 'REST', event: 'EVENT', local: 'LOCAL' };
  var FILE_EXT = { a2a: /\.json$/i, rest: /\.(ya?ml|json)$/i, event: /\.(ya?ml|json)$/i, local: /\.(md|markdown)$/i };

  function setFile(kind, file) {
    var input = el('ag-' + kind + '-file');
    if (!file) input.value = '';
    el('ag-' + kind + '-name').textContent = file ? file.name : '';
    el('ag-' + kind + '-chip').classList.toggle('visible', Boolean(file));
    show('ag-' + kind + '-onfile', !file && Boolean(state && state.form.hasFile[FILE_TYPE[kind]]));
  }
  function acceptFile(kind, file) {
    if (!file) return false;
    if (!FILE_EXT[kind].test(file.name)) {
      alertMsg('"' + file.name + '" is not a file this field takes. Use ' + el('ag-' + kind + '-file').accept + '.', 'error');
      return false;
    }
    return true;
  }
  FILE_KINDS.forEach(function (kind) {
    var input = el('ag-' + kind + '-file');
    var wrap = panel.querySelector('[data-ag-file="' + kind + '"]');
    var zone = wrap.querySelector('.ag-file-zone');
    input.addEventListener('change', function () {
      var file = input.files && input.files[0];
      var ok = acceptFile(kind, file);
      setFile(kind, ok ? file : null);
      syncInterfaces();
      if (kind === 'a2a') { if (ok) readCardValues(); else forgetChosenCard(); }
    });
    wrap.querySelector('.ag-file-remove').addEventListener('click', function () {
      setFile(kind, null);
      syncInterfaces();
      if (kind === 'a2a') forgetChosenCard();
    });
    dropZone(zone, 'cfg-upload-compact--active', function (files) {
      if (!files || !files.length || !acceptFile(kind, files[0])) return;
      var one = new DataTransfer();
      one.items.add(files[0]);
      input.files = one.files;
      setFile(kind, files[0]);
      syncInterfaces();
      if (kind === 'a2a') readCardValues();
    });
  });

  // ── Skills from the Agent Card (read-only) ───────────────────────────────
  async function cardSkills() {
    var file = fileOf('ag-a2a-file');
    if (file) {
      try {
        var card = JSON.parse(await file.text());
        return Array.isArray(card && card.skills) ? card.skills : [];
      } catch (e) {
        return null;
      }
    }
    if (!state || !state.agent || !state.form.hasFile.A2A) return [];
    // The stored card is fetched once per wizard run.
    if (!state.storedCardSkills) {
      state.storedCardSkills = fetch(url(agentPath(state.agent.id) + '/assets?type=AGENT_CARD'))
        .then(function (res) {
          if (!res.ok) throw new Error(res.statusText);
          return res.json();
        })
        .then(function (card) { return Array.isArray(card && card.skills) ? card.skills : []; })
        .catch(function () { return UNREAD; });
    }
    return state.storedCardSkills;
  }

  // As the server does, a long description is cut to what a listing may hold.
  var MAX_DESCRIPTION = 1023;
  function cardListingValues(card) {
    var text = function (value) { return typeof value === 'string' ? value.trim() : ''; };
    return { displayName: text(card.name), version: text(card.version),
      description: text(card.description).slice(0, MAX_DESCRIPTION) };
  }
  var UNREAD = 'unread';
  var skillsRender = 0;
  async function renderCardSkills() {
    var ticket = ++skillsRender;
    var skills = await cardSkills();
    if (ticket !== skillsRender) return;
    var list = el('ag-card-skills-list');
    list.innerHTML = '';
    if (skills === UNREAD) {
      el('ag-card-skills-count').textContent = '';
      var unread = document.createElement('li');
      unread.className = 'ag-card-skills-empty';
      unread.textContent = 'The stored Agent Card could not be read. Reload the page to see its skills.';
      list.appendChild(unread);
      return;
    }
    el('ag-card-skills-count').textContent = skills && skills.length ? String(skills.length) : '';
    if (!skills || !skills.length) {
      var empty = document.createElement('li');
      empty.className = 'ag-card-skills-empty';
      empty.textContent = skills ? 'The Agent Card lists no skills.' : 'The Agent Card could not be read as JSON. The portal checks it when you save.';
      list.appendChild(empty);
      return;
    }
    skills.forEach(function (skill) {
      var li = document.createElement('li');
      li.className = 'ag-card-skill';
      var name = document.createElement('p');
      name.className = 'ag-card-skill-name';
      name.textContent = (skill && (skill.name || skill.id)) || 'Unnamed skill';
      li.appendChild(name);
      if (skill && skill.description) {
        var desc = document.createElement('p');
        desc.className = 'ag-card-skill-desc';
        desc.textContent = skill.description;
        li.appendChild(desc);
      }
      var tags = Array.isArray(skill && skill.tags) ? skill.tags.filter(Boolean) : [];
      if (tags.length) {
        var row = document.createElement('div');
        row.className = 'ag-card-skill-tags';
        tags.forEach(function (t) {
          var chip = document.createElement('span');
          chip.className = 'ag-card-skill-tag';
          chip.textContent = String(t);
          row.appendChild(chip);
        });
        li.appendChild(row);
      }
      list.appendChild(li);
    });
  }

  // ── Skills editor ────────────────────────────────────────────────────────
  function skillRow(skill, index) {
    var wrap = document.createElement('div');
    wrap.className = 'cfg-form-section ag-skill';
    wrap.innerHTML =
      '<div class="ag-skill-head"><p class="cfg-form-section-title">Skill ' + (index + 1) + '</p>'
      + '<button type="button" class="cfg-btn-ghost cfg-btn-sm ag-skill-remove">Remove</button></div>'
      + '<div class="cfg-form-grid">'
      + '<div class="cfg-form-group"><label>Name <span class="required">*</span></label><input type="text" class="cfg-form-input ag-skill-name"></div>'
      + '<div class="cfg-form-group"><label>ID <span class="required">*</span></label><input type="text" class="cfg-form-input cfg-form-input--mono ag-skill-id"></div>'
      + '<div class="cfg-form-group cfg-form-group-full"><label>Description <span class="required">*</span></label><textarea rows="2" class="cfg-form-input ag-skill-desc"></textarea></div>'
      + '<div class="cfg-form-group cfg-form-group-full"><label>Example prompts</label><textarea rows="2" class="cfg-form-input ag-skill-examples"></textarea>'
      + '<p class="cfg-field-hint">One per line. Shown on the agent page and used by AI tools.</p></div>'
      + '</div>';
    wrap.querySelector('.ag-skill-name').value = skill.name || '';
    wrap.querySelector('.ag-skill-id').value = skill.id || '';
    wrap.querySelector('.ag-skill-desc').value = skill.description || '';
    wrap.querySelector('.ag-skill-examples').value = (skill.examples || []).join('\n');
    wrap.dataset.idTouched = skill.id ? 'true' : 'false';
    wrap.querySelector('.ag-skill-name').addEventListener('input', function (e) {
      if (wrap.dataset.idTouched !== 'true') wrap.querySelector('.ag-skill-id').value = Doc.skillId(e.target.value);
    });
    wrap.querySelector('.ag-skill-id').addEventListener('input', function () { wrap.dataset.idTouched = 'true'; });
    wrap.querySelector('.ag-skill-remove').addEventListener('click', function () {
      renderSkills(readSkills().filter(function (_, i) { return i !== index; }));
    });
    return wrap;
  }
  function renderSkills(skills) {
    var root = el('ag-skills');
    root.innerHTML = '';
    skills.forEach(function (s, i) { root.appendChild(skillRow(s, i)); });
    show('ag-skills-empty', !skills.length);
  }
  function readSkills() {
    return Array.prototype.slice.call(el('ag-skills').querySelectorAll('.ag-skill')).map(function (row) {
      return {
        name: row.querySelector('.ag-skill-name').value,
        id: row.querySelector('.ag-skill-id').value,
        description: row.querySelector('.ag-skill-desc').value,
        examples: row.querySelector('.ag-skill-examples').value.split('\n'),
      };
    });
  }
  el('ag-add-skill').addEventListener('click', function () {
    renderSkills(readSkills().concat([{ name: '', id: '', description: '', examples: [] }]));
  });

  // ── Models ───────────────────────────────────────────────────────────────
  function modelRow(model, index) {
    var row = document.createElement('div');
    row.className = 'ag-model';
    row.innerHTML =
      '<input type="text" class="cfg-form-input ag-model-provider" placeholder="Provider, e.g. Anthropic" aria-label="Model provider">'
      + '<input type="text" class="cfg-form-input cfg-form-input--mono ag-model-name" placeholder="Model, e.g. claude-sonnet-4-5" aria-label="Model name">'
      + '<button type="button" class="cfg-action-btn ag-model-remove" aria-label="Remove model"><i class="bi bi-x-lg"></i></button>';
    row.querySelector('.ag-model-provider').value = model.provider || '';
    row.querySelector('.ag-model-name').value = model.name || '';
    row.querySelector('.ag-model-remove').addEventListener('click', function () {
      renderModels(readModels().filter(function (_, i) { return i !== index; }));
    });
    return row;
  }
  function renderModels(models) {
    var root = el('ag-models');
    root.innerHTML = '';
    // Always one row to type into; empty rows are dropped on save.
    (models.length ? models : [{ provider: '', name: '' }]).forEach(function (m, i) { root.appendChild(modelRow(m, i)); });
  }
  function readModels() {
    return Array.prototype.slice.call(el('ag-models').querySelectorAll('.ag-model')).map(function (row) {
      return { provider: row.querySelector('.ag-model-provider').value, name: row.querySelector('.ag-model-name').value };
    });
  }
  el('ag-add-model').addEventListener('click', function () {
    renderModels(readModels().concat([{ provider: '', name: '' }]));
    var rows = el('ag-models').querySelectorAll('.ag-model-provider');
    if (rows.length) rows[rows.length - 1].focus();
  });

  // ── Documentation ────────────────────────────────────────────────────────
  function docItem(name, onRemove) {
    var item = document.createElement('div');
    item.className = 'cfg-docs-item';
    var label = document.createElement('span');
    label.textContent = name;
    var remove = document.createElement('button');
    remove.type = 'button';
    remove.className = 'cfg-action-btn';
    remove.setAttribute('aria-label', 'Remove ' + name);
    remove.innerHTML = '<i class="bi bi-x-lg"></i>';
    remove.addEventListener('click', onRemove);
    item.appendChild(label);
    item.appendChild(remove);
    return item;
  }
  function isRemoved(doc) {
    return state.docsToRemove.some(function (r) { return r.fileName === doc.name && r.type === doc.type; });
  }
  function renderDocs() {
    var keptExisting = state.existingDocs.filter(function (doc) { return !isRemoved(doc); });
    show('ag-docs-empty', !keptExisting.length && !state.docs.length);
    var existing = el('ag-existing-docs');
    existing.innerHTML = '';
    keptExisting.forEach(function (doc) {
      existing.appendChild(docItem(doc.name, function () {
        state.docsToRemove.push({ fileName: doc.name, type: doc.type });
        renderDocs();
      }));
    });
    var added = el('ag-docs-list');
    added.innerHTML = '';
    state.docs.forEach(function (file, i) {
      added.appendChild(docItem(file.name, function () { state.docs.splice(i, 1); renderDocs(); }));
    });
  }
  function addDocs(files) {
    var rejected = [];
    Array.prototype.slice.call(files || []).forEach(function (f) {
      if (!/\.md$/i.test(f.name)) { rejected.push(f.name); return; }
      state.docs = state.docs.filter(function (d) { return d.name !== f.name; });
      state.docs.push(f);
    });
    renderDocs();
    if (rejected.length) alertMsg('Only .md files are accepted. Skipped: ' + rejected.join(', '), 'error');
  }
  el('ag-docs-input').addEventListener('change', function (e) {
    addDocs(e.target.files);
    e.target.value = '';
  });
  dropZone(el('ag-docs-zone'), 'cfg-upload-compact--active', addDocs);

  // ── Steps ────────────────────────────────────────────────────────────────
  function goTo(step) {
    state.step = step;
    var wizard = el('cfg-agents-wizard');
    if (wizard && wizard.scrollIntoView) wizard.scrollIntoView({ block: 'start' });
    for (var i = 0; i < STEPS; i += 1) {
      show('ag-wstep-' + i, i === step);
      var marker = panel.querySelector('[data-ag-step="' + i + '"]');
      marker.classList.remove('cfg-step--active', 'cfg-step--done');
      var circle = marker.querySelector('.cfg-step-circle');
      if (i < step) { marker.classList.add('cfg-step--done'); circle.innerHTML = '<i class="bi bi-check" style="font-size:.75rem;line-height:1;"></i>'; }
      else { if (i === step) marker.classList.add('cfg-step--active'); circle.textContent = String(i + 1); }
    }
    show('ag-wz-prev', step > 0);
    el('ag-wz-next').textContent = step === lastStep() ? (state.editId ? 'Save changes' : 'Save agent') : 'Next';
    showErrors('ag-wz-errors', []);
  }

  // Client-side checks only; the server checks the rest.
  function stepProblems(step) {
    var problems = [];
    var file = function (kind) { return panel.querySelector('[data-ag-file="' + kind + '"]'); };
    if (step === 0) {
      var any = ['ag-use-a2a', 'ag-use-rest', 'ag-use-event', 'ag-use-local'].some(checked);
      if (!any) {
        problems.push({ target: el('ag-wstep-0').querySelector('.cfg-wstep-desc'), after: true,
          message: 'Pick at least one way to use the agent.' });
      }
      if (checked('ag-use-a2a') && !val('ag-a2a-prod')) {
        problems.push({ target: el('ag-a2a-prod'), message: 'Give the A2A interface a production URL.' });
      }
      if (checked('ag-use-a2a') && !fileOf('ag-a2a-file') && !state.form.hasFile.A2A) {
        problems.push({ target: file('a2a'), message: 'Upload the Agent Card for A2A.' });
      }
      if (checked('ag-use-rest') && !val('ag-rest-prod')) {
        problems.push({ target: el('ag-rest-prod'), message: 'Give the REST interface a production URL.' });
      }
      if (checked('ag-use-rest') && !fileOf('ag-rest-file') && !state.form.hasFile.REST) {
        problems.push({ target: file('rest'), message: 'Upload the OpenAPI document for REST.' });
      }
      if (checked('ag-use-event') && !fileOf('ag-event-file') && !state.form.hasFile.EVENT) {
        problems.push({ target: file('event'), message: 'Upload the AsyncAPI document for Events.' });
      }
      if (checked('ag-use-local') && !fileOf('ag-local-file') && !state.form.hasFile.LOCAL) {
        problems.push({ target: file('local'), message: 'Upload the setup guide for running it yourself (Markdown).' });
      }
      if (any && !checked('ag-use-a2a') && !checked('ag-use-rest') && planChips.length) {
        problems.push({ target: el('ag-wstep-0').querySelector('.cfg-wstep-desc'), after: true,
          message: 'This agent has subscription plans, which need an A2A or REST interface. To drop them, keep A2A or REST '
            + 'ticked, remove the plans in Details → Subscription plans, then untick it.' });
      }
    }
    if (step === 1) {
      if (!val('ag-handle')) problems.push({ target: el('ag-handle'), message: 'Give the agent a handle.' });
      if (!checked('ag-use-a2a')) {
        [['ag-name', 'Give the agent a name.'], ['ag-version', 'Give the agent a version.']].forEach(function (entry) {
          if (!val(entry[0])) problems.push({ target: el(entry[0]), message: entry[1] });
        });
      }
    }
    return problems;
  }

  function showProblems(problems) {
    clearFieldErrors();
    showErrors('ag-wz-errors', []);
    problems.forEach(function (p) { fieldError(p.target, p.message, p.after); });
    var first = problems[0] && problems[0].target;
    if (first && first.scrollIntoView) first.scrollIntoView({ block: 'center' });
  }

  function readForm() {
    if (tagChips) tagChips.commit();
    var f = state.form;
    return {
      handle: val('ag-handle'),
      displayName: val('ag-name'), version: val('ag-version'), description: val('ag-desc'),
      models: readModels(), agentId: val('ag-agent-id'),
      status: f.status,
      agentVisibility: el('ag-vis-hidden').classList.contains('active') ? 'HIDDEN' : 'VISIBLE',
      tags: tagChips ? tagChips.get() : [],
      labels: pickerValues('ag-labels'),
      subscriptionPlans: planChips.slice(),
      owners: { technicalOwner: val('ag-tech-owner'), technicalOwnerEmail: val('ag-tech-email'),
        businessOwner: val('ag-biz-owner'), businessOwnerEmail: val('ag-biz-email') },
      a2a: checked('ag-use-a2a') ? { productionUrl: val('ag-a2a-prod'), sandboxUrl: val('ag-a2a-sandbox'),
        cardUrl: val('ag-a2a-card-url') } : null,
      rest: checked('ag-use-rest') ? { productionUrl: val('ag-rest-prod'), sandboxUrl: val('ag-rest-sandbox'),
        protocol: val('ag-rest-protocol') } : null,
      event: checked('ag-use-event'),
      local: checked('ag-use-local'),
      skills: readSkills(),
    };
  }

  async function save() {
    var form = readForm();
    var doc = Doc.applyForm(state.agent, form);
    var fd = new FormData();
    fd.append('metadata', JSON.stringify(doc));
    // An unticked interface's file is not sent, so the server drops it.
    [['ag-a2a-file', form.a2a, 'A2A'], ['ag-rest-file', form.rest, 'REST'], ['ag-event-file', form.event, 'EVENT'],
      ['ag-local-file', form.local, 'LOCAL']].forEach(function (entry) {
      var file = fileOf(entry[0]);
      if (file && entry[1]) fd.append(Doc.FILE_FIELDS[entry[2]], file);
    });
    var importing = state.assetsMode === 'import' && Boolean(state.contentZip);
    if (importing && state.editId && !(await confirmReplaceContent())) return;
    if (state.thumbChange.action === 'replace') fd.append('thumbnail', state.thumbChange.file);
    if (state.editId && state.thumbChange.action === 'remove') fd.append('removeThumbnail', 'true');
    if (state.assetsMode === 'docs') {
      state.docs.forEach(function (file) { fd.append('docs', file); });
      if (state.editId && state.docsToRemove.length) fd.append('docsToRemove', JSON.stringify(state.docsToRemove));
    }

    var next = el('ag-wz-next');
    next.disabled = true;
    clearFieldErrors();
    var editId = state.editId;
    var contentZip = state.contentZip;
    // Lock the page so the wizard can't change under the save.
    var page = document.querySelector('.cfg-layout');
    if (page) page.inert = true;
    try {
      var res = await fetch(url(editId ? agentPath(editId) : '/agents'), {
        method: editId ? 'PUT' : 'POST', headers: csrf(), body: fd,
      });
      if (res.ok) {
        var saved = editId ? 'Agent updated' : 'Agent created';
        rememberThumbnail(editId || doc.id, state.thumbChange);
        if (importing) {
          var contentError = await importContent(editId || doc.id, contentZip);
          if (contentError) {
            await reopenAfterContentError(editId || doc.id, saved, contentError);
            return;
          }
        }
        await alertMsg(saved + ' successfully.', 'success');
        window.location.reload();
        return;
      }
      var messages = Doc.errorMessages(await res.json().catch(function () { return {}; }), res.statusText);
      var unplaced = placeErrors(messages, doc);
      showErrors('ag-wz-errors', unplaced);
      alertMsg('Failed: ' + (messages.length === 1 ? messages[0] : messages.length + ' problems. See the form.'), 'error');
    } catch (e) {
      showErrors('ag-wz-errors', [e.message]);
      alertMsg('Error: ' + e.message, 'error');
    } finally {
      if (page) page.inert = false;
      next.disabled = false;
    }
  }

  // So a wizard reopened after a failed content upload shows the thumbnail just saved.
  function rememberThumbnail(handle, change) {
    if (change.action === 'none') return;
    var row = rowOf(handle);
    if (!row) { row = { apiId: handle }; rows.push(row); }
    row.thumbnailFileName = change.action === 'replace' ? change.file.name : '';
    row.thumbnailUrl = change.action === 'replace' ? thumbObjectUrl : '';
  }

  async function reopenAfterContentError(handle, saved, contentError) {
    var step = state.step;
    try {
      openWizard(await getAgent(handle));
    } catch (e) {
      await alertMsg(saved + ', but the content was not uploaded: ' + contentError, 'error');
      window.location.reload();
      return;
    }
    state.listStale = true;
    goTo(step);
    setAssetsMode('import');
    el('ag-content-error').textContent = 'Not uploaded: ' + contentError;
    show('ag-content-error', true);
    alertMsg(saved + ', but the content was not uploaded. Choose another ZIP and save again.', 'error');
  }

  // Resolves true when the admin confirms replacing all content.
  function confirmReplaceContent() {
    var modal = el('cfg-replace-content-modal');
    if (!modal) return Promise.resolve(true);
    var confirmBtn = el('cfg-replace-content-confirm');
    var cancelBtn = el('cfg-replace-content-cancel');
    var opener = document.activeElement;
    el('cfg-replace-content-api').textContent = val('ag-name') || state.editId;
    el('cfg-replace-content-zip').textContent = state.contentZip.name;
    return new Promise(function (resolve) {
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

  el('ag-wz-next').addEventListener('click', function () {
    var problems = stepProblems(state.step);
    if (problems.length) { showProblems(problems); return; }
    clearFieldErrors();
    if (state.step < lastStep()) goTo(state.step + 1); else save();
  });
  el('ag-wz-prev').addEventListener('click', function () { if (state.step > 0) goTo(state.step - 1); });
  el('ag-wz-cancel').addEventListener('click', closeWizard);
  el('ag-wz-back-link').addEventListener('click', function (e) { e.preventDefault(); closeWizard(); });
  el('ag-add-btn').addEventListener('click', function () { openWizard(null); });

  // ── Assets ───────────────────────────────────────────────────────────────
  function setAssetsMode(mode) {
    if (state) state.assetsMode = mode;
    el('ag-assets-panel-docs').hidden = mode !== 'docs';
    el('ag-assets-panel-import').hidden = mode !== 'import';
  }
  el('ag-assets-to-import').addEventListener('click', function () {
    state.docs = [];
    state.docsToRemove = [];
    renderDocs();
    setAssetsMode('import');
  });
  el('ag-assets-to-docs').addEventListener('click', function () {
    resetContentUpload();
    setAssetsMode('docs');
  });
  function resetContentUpload() {
    if (state) state.contentZip = null;
    clearFile('ag-content-input');
    el('ag-content-chip').classList.remove('visible');
    show('ag-content-error', false);
  }
  function pickContentZip(file) {
    if (!file) return;
    var problem = !/\.zip$/i.test(file.name) ? 'Unsupported file type. Accepted: .zip'
      : !file.size ? 'The selected ZIP is empty.' : '';
    if (problem) {
      // A ZIP chosen before is dropped too, as for APIs.
      resetContentUpload();
      el('ag-content-error').textContent = problem;
      show('ag-content-error', true);
      return;
    }
    state.contentZip = file;
    el('ag-content-name').textContent = file.name;
    el('ag-content-chip').classList.add('visible');
    show('ag-content-error', false);
  }
  el('ag-content-input').addEventListener('change', function (e) { pickContentZip(e.target.files && e.target.files[0]); });
  el('ag-content-remove').addEventListener('click', resetContentUpload);
  dropZone(el('ag-content-zone'), 'cfg-upload-zone--active', function (files) { pickContentZip(files && files[0]); });
  // '' on success, else the reasons.
  async function importContent(handle, file) {
    try {
      var fd = new FormData();
      fd.append('content', file);
      var res = await fetch(url(agentPath(handle) + '/assets'), { method: 'PUT', headers: csrf(), body: fd });
      if (res.ok) return '';
      return Doc.errorMessages(await res.json().catch(function () { return {}; }), res.statusText).join(' ');
    } catch (e) {
      return e.message;
    }
  }

  // The sidebar leaves the wizard: an Edit still loading is dropped, and an out-of-date list is reloaded.
  document.addEventListener('cfg:panel-shown', function () {
    openRequest++;
    if (state && state.listStale) window.location.reload();
  });

  // ── Row actions ──────────────────────────────────────────────────────────
  async function setStatus(id, name, status) {
    try {
      var doc = Doc.withStatus(await getAgent(id), status);
      if (!doc) {
        await alertMsg('Failed: this agent could not be read. Reload the page and try again.', 'error');
        return;
      }
      var fd = new FormData();
      fd.append('metadata', JSON.stringify(doc));
      var res = await fetch(url(agentPath(id)), { method: 'PUT', headers: csrf(), body: fd });
      if (!res.ok) {
        await alertMsg('Failed: ' + Doc.errorMessages(await res.json().catch(function () { return {}; }), res.statusText).join(' '), 'error');
        return;
      }
      await alertMsg(name + (status === 'PUBLISHED' ? ' published.' : ' deprecated.'), 'success');
      window.location.reload();
    } catch (e) {
      await alertMsg('Error: ' + e.message, 'error');
    }
  }

  var pendingDeprecate = null;
  el('ag-deprecate-cancel').addEventListener('click', function () { showModal('ag-deprecate-modal', false); });
  ['ag-deprecate-modal', 'ag-delete-modal'].forEach(function (id) {
    el(id).addEventListener('click', function (e) {
      if (e.target === this) { showModal(id, false); pendingDeprecate = null; pendingDelete = null; }
    });
  });
  el('ag-deprecate-confirm').addEventListener('click', function () {
    if (!pendingDeprecate) return;
    showModal('ag-deprecate-modal', false);
    setStatus(pendingDeprecate.id, pendingDeprecate.name, 'DEPRECATED');
    pendingDeprecate = null;
  });

  // {id, name}, or an array of them for a bulk delete.
  var pendingDelete = null;
  el('ag-delete-cancel').addEventListener('click', function () { showModal('ag-delete-modal', false); });

  async function deleteOne(item) {
    try {
      var res = await fetch(url(agentPath(item.id)), { method: 'DELETE', headers: csrf() });
      if (res.ok) return null;
      return Doc.errorMessages(await res.json().catch(function () { return {}; }), res.statusText).join(' ');
    } catch (e) {
      return e.message;
    }
  }
  el('ag-delete-confirm').addEventListener('click', async function () {
    if (!pendingDelete) return;
    var items = Array.isArray(pendingDelete) ? pendingDelete : [pendingDelete];
    var bulk = Array.isArray(pendingDelete);
    pendingDelete = null;
    showModal('ag-delete-modal', false);
    var failures = [];
    await Promise.all(items.map(async function (item) {
      var reason = await deleteOne(item);
      if (reason) failures.push({ name: item.name, reason: reason });
    }));
    if (!failures.length) {
      await alertMsg(bulk ? 'Deleted.' : 'Agent deleted.', 'success');
    } else if (!bulk) {
      await alertMsg('Delete failed: ' + failures[0].reason, 'error');
      return;
    } else {
      await alertMsg(failures.length + ' of ' + items.length + ' agents could not be deleted: '
        + failures.map(function (f) { return f.name + ' (' + f.reason + ')'; }).join('; '), 'error');
    }
    window.location.reload();
  });

  // ── Bulk selection ───────────────────────────────────────────────────────
  (function () {
    var tbody = el('cfg-agents-tbody');
    var selectAll = el('ag-select-all');
    if (!tbody || !selectAll) return;
    function selected() { return Array.prototype.slice.call(tbody.querySelectorAll('.ag-row-check:checked')); }
    function sync() {
      var checks = selected();
      var all = tbody.querySelectorAll('.ag-row-check');
      el('ag-bulk-bar').style.display = checks.length ? 'flex' : 'none';
      el('ag-bulk-bar-count').textContent = checks.length + ' agent' + (checks.length === 1 ? '' : 's') + ' selected';
      selectAll.checked = all.length > 0 && checks.length === all.length;
      selectAll.indeterminate = checks.length > 0 && checks.length < all.length;
    }
    selectAll.addEventListener('change', function () {
      var on = selectAll.checked;
      tbody.querySelectorAll('.ag-row-check').forEach(function (c) { c.checked = on; });
      sync();
    });
    tbody.addEventListener('change', function (e) { if (e.target.classList.contains('ag-row-check')) sync(); });
    el('ag-bulk-delete-btn').addEventListener('click', function () {
      var checks = selected();
      if (!checks.length) return;
      pendingDelete = checks.map(function (c) { return { id: c.dataset.id, name: c.dataset.name }; });
      el('ag-delete-name').textContent = checks.length + ' selected agent' + (checks.length === 1 ? '' : 's');
      showModal('ag-delete-modal', true);
    });
  }());

  // ── Type badges ──────────────────────────────────────────────────────────
  var KIND_CLASS = { 'A2A': 'a2a', 'REST': 'rest', 'Events': 'event', 'Run it yourself': 'local' };
  panel.querySelectorAll('td.ag-kinds').forEach(function (cell) {
    var kinds = String(cell.dataset.kinds || '').split(' + ').filter(Boolean);
    cell.textContent = '';
    var row = document.createElement('div');
    row.className = 'ag-kind-badges';
    kinds.forEach(function (kind) {
      var badge = document.createElement('span');
      badge.className = 'cfg-type-badge ag-type-badge ag-type-badge--' + (KIND_CLASS[kind] || 'other');
      badge.textContent = kind;
      row.appendChild(badge);
    });
    cell.appendChild(row);
  });

  panel.addEventListener('click', async function (e) {
    var button = e.target.closest('.ag-edit, .ag-status, .ag-delete');
    if (!button) return;
    document.querySelectorAll('.cfg-dropdown').forEach(function (d) { d.style.display = 'none'; });
    var id = button.dataset.id;
    var request = ++openRequest;
    if (button.classList.contains('ag-edit')) {
      try {
        var agent = await getAgent(id);
        if (request === openRequest) openWizard(agent);
      } catch (err) {
        if (request === openRequest) await alertMsg('Error: ' + err.message, 'error');
      }
    } else if (button.classList.contains('ag-status')) {
      if (button.dataset.status === 'DEPRECATED') {
        pendingDeprecate = { id: id, name: button.dataset.name };
        el('ag-deprecate-name').textContent = button.dataset.name;
        showModal('ag-deprecate-modal', true);
      } else {
        setStatus(id, button.dataset.name, button.dataset.status);
      }
    } else if (button.classList.contains('ag-delete')) {
      pendingDelete = { id: id, name: button.dataset.name };
      el('ag-delete-name').textContent = button.dataset.name;
      showModal('ag-delete-modal', true);
    }
  });
})();
