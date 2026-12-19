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
/*
 * Builds the flat JSON Settings → Agents sends from its form (no DOM, no network): the shape GET /agents/{id}
 * returns, as for MCP servers. On edit the GET response is the base, so fields the form doesn't show are kept.
 */
(function (root) {
  var FILE_FIELDS = { A2A: 'a2aDefinition', REST: 'restDefinition', EVENT: 'eventDefinition', LOCAL: 'localDefinition' };
  var OWNER_FIELDS = ['technicalOwner', 'technicalOwnerEmail', 'businessOwner', 'businessOwnerEmail'];
  // The A2A well-known card path (A2A section 8.2): the card URL an A2A agent gets when none is given.
  var CARD_PATH = '/.well-known/agent-card.json';

  function present(value) {
    if (value === undefined || value === null) return false;
    if (typeof value === 'string') return value.trim() !== '';
    if (Array.isArray(value)) return value.length > 0;
    if (typeof value === 'object') return Object.keys(value).length > 0;
    return true;
  }

  function clone(value) {
    return value === undefined ? undefined : JSON.parse(JSON.stringify(value));
  }

  function str(value) {
    return typeof value === 'string' ? value.trim() : '';
  }

  function list(values) {
    return (Array.isArray(values) ? values : []).map(str).filter(Boolean);
  }

  // The card URL an A2A agent with this production URL gets when it gives none, or ''.
  function defaultCardUrl(productionUrl) {
    var parsed;
    try { parsed = new URL(str(productionUrl)); } catch (e) { return ''; }
    if (!/^https?:$/.test(parsed.protocol)) return '';
    // As the server does: the path only, with no query or fragment.
    return parsed.origin + parsed.pathname.replace(/\/+$/, '') + CARD_PATH;
  }

  // Form values for an agent from GET /agents/{id}, or empty ones for a new agent.
  function formFromAgent(agent) {
    var a = agent || {};
    var fields = a.agent || {};
    var byType = {};
    (Array.isArray(fields.interfaces) ? fields.interfaces : []).forEach(function (i) { if (i && i.type) byType[i.type] = i; });
    var types = Array.isArray(fields.types) ? fields.types : [];
    var endpoint = function (i, key) { return (i && i.endpoints && i.endpoints[key]) || ''; };
    var a2aProduction = endpoint(byType.A2A, 'productionUrl');
    var a2aCard = byType.A2A ? str(byType.A2A.cardUrl) : '';
    return {
      handle: a.id || '',
      displayName: a.name || '',
      version: a.version || '',
      description: a.description || '',
      models: (Array.isArray(fields.models) ? fields.models : []).filter(function (m) { return m && typeof m === 'object'; })
        .map(function (m) { return { provider: str(m.provider), name: str(m.name) }; }),
      agentId: fields.agentId || '',
      owners: OWNER_FIELDS.reduce(function (out, key) {
        out[key] = (a.owners && a.owners[key]) || '';
        return out;
      }, {}),
      status: a.status || 'PUBLISHED',
      agentVisibility: a.agentVisibility || 'VISIBLE',
      tags: list(a.tags),
      labels: list(a.labels),
      subscriptionPlans: (Array.isArray(a.subscriptionPlans) ? a.subscriptionPlans : [])
        .map(function (p) { return p && typeof p === 'object' ? str(p.id) : str(p); }).filter(Boolean),
      a2a: byType.A2A ? {
        productionUrl: a2aProduction, sandboxUrl: endpoint(byType.A2A, 'sandboxUrl'),
        // The default card URL the response shows is left out, so the field stays empty and automatic.
        cardUrl: a2aCard && a2aCard !== defaultCardUrl(a2aProduction) ? a2aCard : '',
      } : null,
      rest: byType.REST ? {
        productionUrl: endpoint(byType.REST, 'productionUrl'), sandboxUrl: endpoint(byType.REST, 'sandboxUrl'),
        protocol: byType.REST.protocol || '',
      } : null,
      event: Boolean(byType.EVENT),
      local: types.indexOf('LOCAL') !== -1,
      skills: (Array.isArray(fields.skills) ? fields.skills : []).map(function (s) {
        return { id: s.id || '', name: s.name || '', description: s.description || '',
          examples: list(s.examples) };
      }),
      // Each interface's definition file is required, so a stored interface has its file.
      hasFile: { A2A: Boolean(byType.A2A), REST: Boolean(byType.REST), EVENT: Boolean(byType.EVENT),
        LOCAL: types.indexOf('LOCAL') !== -1 },
    };
  }

  function skillId(name) {
    return str(name).toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 64);
  }

  // `base`: the GET response (null on create).
  function applyForm(base, form) {
    var out = clone(base) || {};
    var stored = out.agent || {};
    out.type = 'Agent';
    out.id = str(form.handle) || out.id;
    out.name = str(form.displayName);
    out.version = str(form.version);
    out.description = str(form.description);
    out.status = form.status === 'DEPRECATED' ? 'DEPRECATED' : 'PUBLISHED';
    out.agentVisibility = form.agentVisibility === 'HIDDEN' ? 'HIDDEN' : 'VISIBLE';
    // An explicit [] removes stored labels and tags, as for MCP servers. Without a label picker (null) labels
    // are left out, which keeps the stored ones.
    if (form.labels) out.labels = list(form.labels); else delete out.labels;
    out.tags = list(form.tags);
    // Only the owner fields filled in; none (an empty object) removes the stored ones.
    var owners = {};
    OWNER_FIELDS.forEach(function (key) { if (present(form.owners && form.owners[key])) owners[key] = str(form.owners[key]); });
    out.owners = owners;

    var interfaces = [];
    function endpoints(part) {
      var e = {};
      if (present(part.productionUrl)) e.productionUrl = str(part.productionUrl);
      if (present(part.sandboxUrl)) e.sandboxUrl = str(part.sandboxUrl);
      return e;
    }
    if (form.a2a) {
      var a2a = { type: 'A2A', endpoints: endpoints(form.a2a) };
      if (present(form.a2a.cardUrl)) a2a.cardUrl = str(form.a2a.cardUrl);
      interfaces.push(a2a);
    }
    if (form.rest) {
      var rest = { type: 'REST', endpoints: endpoints(form.rest) };
      if (present(form.rest.protocol)) rest.protocol = str(form.rest.protocol);
      interfaces.push(rest);
    }
    if (form.event) interfaces.push({ type: 'EVENT' });

    var types = [];
    if (form.a2a || form.rest) types.push('API');
    if (form.event) types.push('EVENT');
    if (form.local) types.push('LOCAL');
    // Plans go with API use; without it an empty list removes them.
    out.subscriptionPlans = types.indexOf('API') !== -1
      ? list(form.subscriptionPlans).map(function (id) { return { id: id }; })
      : [];

    var agent = {};
    // Kept from the stored agent: the form doesn't show them.
    ['provider', 'annotations'].forEach(function (key) { if (present(stored[key])) agent[key] = clone(stored[key]); });
    agent.types = types;
    if (interfaces.length) agent.interfaces = interfaces;
    var models = (form.models || []).map(function (m) {
      var model = {};
      if (present(m && m.provider)) model.provider = str(m.provider);
      if (present(m && m.name)) model.name = str(m.name);
      return model;
    }).filter(function (m) { return Object.keys(m).length; });
    if (models.length) agent.models = models;
    if (present(form.agentId)) agent.agentId = str(form.agentId);
    // With A2A the Agent Card supplies the skills.
    if (!form.a2a) {
      var skills = (form.skills || []).filter(function (s) { return present(s.name) || present(s.description); })
        .map(function (s) {
          var skill = { id: str(s.id) || skillId(s.name), name: str(s.name), description: str(s.description) };
          var examples = list(s.examples);
          if (examples.length) skill.examples = examples;
          // Keep the fields the form doesn't show.
          var before = (Array.isArray(stored.skills) ? stored.skills : []).filter(function (x) { return x && x.id === skill.id; })[0];
          ['tags', 'inputModes', 'outputModes'].forEach(function (key) {
            if (before && present(before[key])) skill[key] = clone(before[key]);
          });
          return skill;
        });
      if (skills.length) agent.skills = skills;
    }
    out.agent = agent;
    return out;
  }

  // The GET response with a new status, to send back.
  function withStatus(agent, status) {
    if (!agent || typeof agent !== 'object' || !agent.id) return null;
    var out = clone(agent);
    out.status = status;
    return out;
  }

  function errorMessages(body, fallback) {
    var errors = body && Array.isArray(body.errors) ? body.errors : [];
    var messages = errors.map(function (e) { return e && e.message; }).filter(present);
    if (messages.length) return messages;
    var single = body && (body.description || body.message || body.error);
    return [present(single) ? String(single) : fallback || 'Something went wrong.'];
  }

  // Maps a server message ("Field '<flat name>' ...") to a form field key, or null.
  var PATH_KEYS = {
    id: 'handle',
    name: 'name',
    version: 'version',
    description: 'description',
    'agent.agentId': 'agentId',
    labels: 'labels',
    tags: 'tags',
    subscriptionPlans: 'plans',
    a2aDefinition: 'file.a2a',
    restDefinition: 'file.rest',
    eventDefinition: 'file.event',
    localDefinition: 'file.local',
  };
  OWNER_FIELDS.forEach(function (key) { PATH_KEYS['owners.' + key] = 'owners.' + key; });
  function fieldFor(message, sent) {
    if (/^Thumbnail must be a PNG or JPEG image/.test(str(message))) return 'thumbnail';
    var match = /^Field '([^']+)'/.exec(str(message));
    if (!match) return null;
    var path = match[1];
    var iface = /^agent\.interfaces\[(\d+)\]\.(?:endpoints\.(productionUrl|sandboxUrl)|(cardUrl|protocol))$/.exec(path);
    if (iface) {
      var list = sent && sent.agent && Array.isArray(sent.agent.interfaces) ? sent.agent.interfaces : [];
      var entry = list[Number(iface[1])];
      var kind = entry && { A2A: 'a2a', REST: 'rest' }[entry.type];
      return kind ? kind + '.' + (iface[2] || iface[3]) : null;
    }
    if (/^agent\.skills(\[|\.|$)/.test(path)) return 'skills';
    if (/^agent\.models(\[|$)/.test(path)) return 'models';
    if (/^tags(\[|$)/.test(path)) return 'tags';
    if (/^labels(\[|$)/.test(path)) return 'labels';
    if (/^subscriptionPlans(\[|$)/.test(path)) return 'plans';
    return PATH_KEYS[path] || null;
  }

  var api = {
    FILE_FIELDS: FILE_FIELDS, OWNER_FIELDS: OWNER_FIELDS, CARD_PATH: CARD_PATH, defaultCardUrl: defaultCardUrl,
    formFromAgent: formFromAgent, applyForm: applyForm, withStatus: withStatus, skillId: skillId,
    errorMessages: errorMessages, fieldFor: fieldFor,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  if (root) root.cfgAgentDocument = api;
})(typeof window !== 'undefined' ? window : null);
