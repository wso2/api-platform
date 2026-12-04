/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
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
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package main

// page is the live view, sized for a projector.
//
// Every value rendered here arrives from a mock provider or the driver, so each one
// goes in through textContent rather than innerHTML -- a model name or an error body
// is untrusted input as far as this page is concerned, and the repo's output-encoding
// rule does not stop applying because the author also wrote the producer.
const page = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Model Failover — Live</title>
<style>
  :root {
    --orange: #ff7300; --orange-deep: #ef4223;
    --navy: #0f172a; --navy-deep: #060812; --card: #141c2e;
    --ink: #f8fafc; --ink-2: #94a3b8; --rule: #1e293b;
    --ok: #4ade80; --bad: #f87171; --warn: #fbbf24;
    --mono: ui-monospace, SFMono-Regular, "SF Mono", Menlo, monospace;
  }
  * { box-sizing: border-box; }
  body {
    margin: 0; background: var(--navy-deep); color: var(--ink);
    font-family: Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
    font-size: 17px; line-height: 1.5;
  }
  header {
    position: sticky; top: 0; z-index: 10;
    background: linear-gradient(90deg, var(--orange) 0%, var(--orange-deep) 100%);
    padding: 18px 28px; display: flex; align-items: baseline; gap: 18px;
  }
  header h1 { margin: 0; font-size: 26px; font-weight: 600; letter-spacing: -0.01em; }
  header .sub { font-size: 15px; opacity: 0.92; }
  header .status { margin-left: auto; font-family: var(--mono); font-size: 14px; opacity: 0.92; }
  main { padding: 24px 28px 64px; max-width: 1180px; margin: 0 auto; }
  .empty { color: var(--ink-2); padding: 56px 0; text-align: center; font-size: 19px; }

  .note {
    margin: 22px 0 12px; padding: 12px 18px; border-left: 4px solid var(--orange);
    background: rgba(255,115,0,0.10); border-radius: 0 8px 8px 0; font-size: 18px;
  }
  .note .t { font-family: var(--mono); font-size: 13px; color: var(--ink-2); margin-right: 10px; }

  .card {
    background: var(--card); border: 1px solid var(--rule); border-radius: 12px;
    padding: 18px 20px; margin-bottom: 16px;
  }
  .card.rescued { border-left: 5px solid var(--ok); }
  .card.direct  { border-left: 5px solid var(--rule); }
  .card.failed  { border-left: 5px solid var(--bad); }

  .row1 { display: flex; align-items: baseline; gap: 14px; flex-wrap: wrap; }
  .time { font-family: var(--mono); font-size: 13px; color: var(--ink-2); }
  .tag {
    font-size: 12px; letter-spacing: 0.08em; text-transform: uppercase;
    font-weight: 700; color: var(--orange); background: rgba(255,115,0,0.14);
    padding: 3px 9px; border-radius: 4px;
  }
  .label { font-size: 18px; }
  .verdict { margin-left: auto; font-family: var(--mono); font-size: 15px; }
  .verdict b { font-size: 19px; }
  .ok { color: var(--ok); } .bad { color: var(--bad); } .warn { color: var(--warn); }
  .muted { color: var(--ink-2); }

  table { width: 100%; border-collapse: collapse; margin-top: 14px; font-size: 15px; }
  th {
    text-align: left; font-size: 11px; letter-spacing: 0.09em; text-transform: uppercase;
    color: var(--ink-2); font-weight: 600; padding: 6px 10px 6px 0; border-bottom: 1px solid var(--rule);
  }
  td { padding: 9px 10px 9px 0; border-bottom: 1px solid rgba(30,41,59,0.6); vertical-align: top; }
  tr:last-child td { border-bottom: none; }
  .n { font-family: var(--mono); color: var(--ink-2); width: 30px; }
  .mono { font-family: var(--mono); }
  .shape-x { color: var(--warn); font-weight: 600; }

  .served { margin-top: 12px; font-size: 16px; }
  .body {
    margin-top: 8px; font-family: var(--mono); font-size: 13px; color: var(--ink-2);
    background: rgba(0,0,0,0.3); padding: 10px 12px; border-radius: 6px;
    white-space: pre-wrap; word-break: break-all;
  }
</style>
</head>
<body>
<header>
  <h1>Model Failover</h1>
  <span class="sub">what the gateway actually did, per request</span>
  <span class="status" id="status">connecting…</span>
</header>
<main><div id="feed"><p class="empty">Waiting for the first request…</p></div></main>

<script>
(function () {
  var feed = document.getElementById('feed');
  var statusEl = document.getElementById('status');

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  }

  function cardClass(it) {
    if (it.status >= 400) return 'card failed';
    return (it.attempts > 1) ? 'card rescued' : 'card direct';
  }

  function verdictWord(it) {
    if (it.status >= 400) return ['bad', 'not rescued'];
    if (it.attempts > 1) return ['ok', 'rescued'];
    return ['muted', 'served first try'];
  }

  function renderNote(it) {
    var n = el('div', 'note');
    n.appendChild(el('span', 't', it.at));
    n.appendChild(el('span', null, it.note));
    return n;
  }

  function renderCard(it) {
    var card = el('div', cardClass(it));

    var row = el('div', 'row1');
    row.appendChild(el('span', 'time', it.at));
    if (it.scenario) row.appendChild(el('span', 'tag', it.scenario));
    row.appendChild(el('span', 'label', it.label || ''));

    var v = el('span', 'verdict');
    var klass = verdictWord(it)[0], word = verdictWord(it)[1];
    var strong = el('b', klass, it.status);
    v.appendChild(el('span', 'muted', 'client saw '));
    v.appendChild(strong);
    // 0 means Envoy never stamped a count, which happens when the POLICY authored
    // the response — the exhausted-chain case. Saying "0 attempts" there reads as
    // "nothing was tried", the opposite of what happened.
    var attemptText = (it.attempts === 0)
      ? '  ·  gateway-authored  ·  '
      : '  ·  ' + it.attempts + ' attempt' + (it.attempts === 1 ? '' : 's') + '  ·  ';
    v.appendChild(el('span', 'muted', attemptText));
    v.appendChild(el('span', klass, word));
    row.appendChild(v);
    card.appendChild(row);

    if (it.tried && it.tried.length) {
      var t = el('table');
      var head = el('tr');
      ['', 'provider', 'model sent', 'wire shape', 'credential', ''].forEach(function (h) {
        head.appendChild(el('th', null, h));
      });
      t.appendChild(head);

      it.tried.forEach(function (a, i) {
        var tr = el('tr');
        tr.appendChild(el('td', 'n', i + 1));
        tr.appendChild(el('td', null, a.provider));
        tr.appendChild(el('td', 'mono', a.model || '—'));

        // Highlight when the body shape does not match the provider's own vendor:
        // that means no transformer ran, which is the cross-vendor failure mode.
        var mismatch = a.bodyShape && a.vendor && a.bodyShape !== a.vendor;
        tr.appendChild(el('td', mismatch ? 'mono shape-x' : 'mono muted',
          a.bodyShape + (mismatch ? '  ✗ expected ' + a.vendor : '')));

        tr.appendChild(el('td', 'mono muted',
          a.authHeader ? (a.authHeader + ' ' + a.authMasked) : '(none)'));
        tr.appendChild(el('td', a.status === 200 ? 'mono ok' : 'mono bad',
          a.status + (a.status === 200 ? ' ✓' : ' ✗')));
        t.appendChild(tr);
      });
      card.appendChild(t);
    } else {
      card.appendChild(el('div', 'served muted', 'No upstream attempt reached a provider.'));
    }

    if (it.servedBy) {
      var s = el('div', 'served');
      s.appendChild(el('span', 'muted', 'served by '));
      s.appendChild(el('span', 'ok', it.servedBy));
      card.appendChild(s);
    }
    if (it.body) card.appendChild(el('div', 'body', it.body));

    return card;
  }

  function render(data) {
    var items = data.timeline || [];
    if (!items.length) {
      feed.replaceChildren(el('p', 'empty', 'Waiting for the first request…'));
      return;
    }
    var frag = document.createDocumentFragment();
    items.forEach(function (it) {
      frag.appendChild(it.kind === 'note' ? renderNote(it) : renderCard(it));
    });
    feed.replaceChildren(frag);
  }

  function poll() {
    fetch('/api/timeline', { cache: 'no-store' })
      .then(function (r) { return r.json(); })
      .then(function (d) {
        var pending = (d.pending || []).length;
        statusEl.textContent = 'live' + (pending ? '  ·  ' + pending + ' attempt(s) in flight' : '');
        render(d);
      })
      .catch(function () { statusEl.textContent = 'disconnected'; });
  }

  poll();
  setInterval(poll, 700);
})();
</script>
</body>
</html>`
