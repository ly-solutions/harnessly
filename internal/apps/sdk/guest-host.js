// The host of a standalone app opened by link (/apps/guest/<token>/). A guest has no account, no chat and no agent: the
// page is the app's view in a sandboxed frame and this script, which does the little of the bridge a guest is given:
// the handshake, the link's own storage (read-only unless the owner made the link writable), links out, the theme.
// Everything else a view may ask of a host (chat, tools, panes, flows, documents) is refused with permission_denied.
// The same page serves a member of a space at the hub with every machine off (/apps/space/<space>/<app>/, cfg.member):
// the storage is then the person's own area and the space's, by the scope the view names.
//
// Written like the page's bridge (web/app/next/features/app-views/bridge.ts) so a view cannot tell the two apart: the
// view's shim sends ui/initialize with the nonce the page carries, the answer hands over one end of a MessageChannel,
// and everything after goes over that port.
(function () {
  'use strict';
  var meta = document.querySelector('meta[name="hl-guest"]');
  var cfg = {};
  try {
    cfg = JSON.parse((meta && meta.getAttribute('content')) || '{}');
  } catch (e) {
    cfg = {};
  }
  var frame = document.getElementById('view');
  if (!frame || !cfg.nonce) return;

  var PROTOCOL = '2025-11-21';
  var STORAGE = {
    'harnessly/storage.get': 'get',
    'harnessly/storage.set': 'set',
    'harnessly/storage.delete': 'delete',
    'harnessly/storage.keys': 'keys',
  };
  // The page's --hx-* tokens, resolved through web/app/next/features/app-views/theme.ts (THEME_TOKENS): a guest page has
  // no tokens.css of its own. theme-source.test.ts fails when this drifts; regenerate with UPDATE_GUEST_TOKENS=1.
  var TOKENS = {
    "light": {
      "--t-bg": "#f6f6f8",
      "--t-surface": "#ffffff",
      "--t-surface-hover": "rgba(12, 14, 34, 0.04)",
      "--t-text": "#0c0e22",
      "--t-text-secondary": "#6e6e7a",
      "--t-text-muted": "#9a9aa6",
      "--t-border": "#eeeef1",
      "--t-border-strong": "#e3e3e8",
      "--t-accent": "#7b61ff",
      "--t-danger": "#ef4444",
      "--t-success": "#22c55e",
      "--t-warning": "#f59e0b",
      "--t-info": "#3b82f6",
      "--t-font": "'Inter Variable', 'Inter', system-ui, -apple-system, 'Segoe UI', sans-serif",
      "--t-font-mono": "'JetBrains Mono Variable', ui-monospace, 'SFMono-Regular', Menlo, monospace",
      "--t-text-xs": "13px",
      "--t-text-sm": "14px",
      "--t-text-md": "15px",
      "--t-text-lg": "17px",
      "--t-text-xl": "20px",
      "--t-text-2xl": "28px",
      "--t-radius": "8px",
      "--t-radius-card": "12px",
      "--t-card-bg": "color-mix(in oklab, #0c0e22 4%, transparent)",
      "--t-card-line": "color-mix(in oklab, #0c0e22 7%, transparent)",
      "--t-label-size": "11px",
      "--t-number-size": "24px",
      "--t-tone-good": "#22c55e",
      "--t-tone-good-fg": "#15803d",
      "--t-tone-good-soft": "rgba(34, 197, 94, 0.12)",
      "--t-tone-bad": "#c9373c",
      "--t-tone-bad-fg": "#a52e32",
      "--t-tone-bad-soft": "color-mix(in oklab, #c9373c 16%, transparent)",
      "--t-tone-warn": "#f59e0b",
      "--t-tone-warn-fg": "#9a5b00",
      "--t-tone-warn-soft": "rgba(245, 158, 11, 0.14)",
      "--t-tone-accent": "#7b61ff",
      "--t-tone-accent-fg": "#7b61ff",
      "--t-tone-accent-soft": "rgba(123, 97, 255, 0.12)"
    },
    "dark": {
      "--t-bg": "oklch(0.19 0 0)",
      "--t-surface": "oklch(0.19 0 0)",
      "--t-surface-hover": "oklch(1 0 0 / 0.05)",
      "--t-text": "oklch(0.98 0 0)",
      "--t-text-secondary": "oklch(0.68 0 0)",
      "--t-text-muted": "oklch(0.5 0 0)",
      "--t-border": "oklch(1 0 0 / 0.08)",
      "--t-border-strong": "oklch(1 0 0 / 0.14)",
      "--t-accent": "oklch(0.72 0.17 285)",
      "--t-danger": "oklch(0.72 0.19 22)",
      "--t-success": "oklch(0.79 0.18 155)",
      "--t-warning": "#f59e0b",
      "--t-info": "#6ea8ff",
      "--t-font": "'Inter Variable', 'Inter', system-ui, -apple-system, 'Segoe UI', sans-serif",
      "--t-font-mono": "'JetBrains Mono Variable', ui-monospace, 'SFMono-Regular', Menlo, monospace",
      "--t-text-xs": "13px",
      "--t-text-sm": "14px",
      "--t-text-md": "15px",
      "--t-text-lg": "17px",
      "--t-text-xl": "20px",
      "--t-text-2xl": "28px",
      "--t-radius": "8px",
      "--t-radius-card": "12px",
      "--t-card-bg": "color-mix(in oklab, oklch(0.98 0 0) 4%, transparent)",
      "--t-card-line": "color-mix(in oklab, oklch(0.98 0 0) 7%, transparent)",
      "--t-label-size": "11px",
      "--t-number-size": "24px",
      "--t-tone-good": "oklch(0.79 0.18 155)",
      "--t-tone-good-fg": "#86e0a3",
      "--t-tone-good-soft": "oklch(0.79 0.18 155 / 0.14)",
      "--t-tone-bad": "#ef6b62",
      "--t-tone-bad-fg": "#f2a7a0",
      "--t-tone-bad-soft": "color-mix(in oklab, #ef6b62 16%, transparent)",
      "--t-tone-warn": "#f59e0b",
      "--t-tone-warn-fg": "#fbbf5e",
      "--t-tone-warn-soft": "rgba(245, 158, 11, 0.14)",
      "--t-tone-accent": "oklch(0.72 0.17 285)",
      "--t-tone-accent-fg": "oklch(0.72 0.17 285)",
      "--t-tone-accent-soft": "oklch(0.55 0.24 285 / 0.16)"
    }
  };

  var mode = function () {
    return window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  };
  var context = function () {
    var m = mode();
    return {
      theme: m,
      styles: { variables: TOKENS[m] },
      locale: cfg.locale || 'en',
      displayMode: 'inline',
      platform: 'web',
      harnessly: {
        app: { id: cfg.app, version: cfg.version },
        target: 'app',
        view: cfg.view,
        theme: { mode: m, tokens: TOKENS[m] },
        locale: cfg.locale || 'en',
        chat: null,
        user: null,
        guest: !cfg.member,
      },
    };
  };

  var port = null;

  // The page of a check (`harnessly app check`) tells the app's log how the view loaded: the handshake, what the view
  // wrote to its console, and a wait that ran out. A guest's own link reports nothing.
  var started = Date.now();
  var queue = [];
  var report = function (level, text) {
    if (!cfg.check) return;
    queue.push({ level: level, text: String(text).slice(0, 1000) });
    if (queue.length > 40) queue.shift();
  };
  var flush = function () {
    if (!cfg.check || queue.length === 0) return;
    var lines = queue;
    queue = [];
    fetch('__guest/report', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ lines: lines }) }).catch(function () {});
  };
  if (cfg.check) {
    window.setInterval(flush, 250);
    report('load', 'check page opened');
    window.setTimeout(function () {
      if (port === null) report('error', 'no handshake in 8 s: the view did not load its SDK, or it failed before ui/initialize');
    }, 8000);
    frame.addEventListener('load', function () {
      report('load', 'frame loaded after ' + (Date.now() - started) + ' ms');
    });
  }

  var refuse = function (id, code, message, version) {
    var data = { code: code };
    if (typeof version === 'number') data.version = version;
    port.postMessage({ jsonrpc: '2.0', id: id, error: { code: code === 'invalid_params' ? -32602 : -32000, message: message, data: data } });
  };

  // The storage calls go to the link's own route; the runtime checks the link, the app's right and the write flag again.
  var storage = function (id, op, params) {
    if (typeof params.key !== 'string' && op !== 'keys') return refuse(id, 'invalid_params', 'key is a text');
    fetch('__guest/storage', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ op: op, scope: cfg.member ? params.scope : undefined, key: params.key || '', value: params.value, ifVersion: params.ifVersion }),
    })
      .then(function (res) {
        return res.json().then(function (body) {
          return { ok: res.ok, body: body };
        });
      })
      .then(function (r) {
        if (!r.ok) return refuse(id, (r.body && r.body.error) || 'host_unavailable', (r.body && r.body.message) || 'refused', r.body && r.body.version);
        if (op === 'get') return port.postMessage({ jsonrpc: '2.0', id: id, result: { value: r.body.value === undefined ? null : r.body.value, version: r.body.version || 0 } });
        if (op === 'keys') return port.postMessage({ jsonrpc: '2.0', id: id, result: { keys: r.body.keys || [] } });
        port.postMessage({ jsonrpc: '2.0', id: id, result: op === 'set' ? { version: r.body.version || 0 } : {} });
      })
      .catch(function () {
        refuse(id, 'host_unavailable', 'the machine did not answer');
      });
  };

  var onPort = function (event) {
    var m = event.data;
    if (!m || m.jsonrpc !== '2.0' || typeof m.method !== 'string') return;
    var id = m.id;
    var params = m.params && typeof m.params === 'object' ? m.params : {};
    var reply = function (result) {
      if (id !== undefined) port.postMessage({ jsonrpc: '2.0', id: id, result: result });
    };
    var deny = function (code, message) {
      report('bridge', m.method + ' — ' + code + ': ' + message);
      if (id !== undefined) refuse(id, code, message);
    };
    if (m.method === 'harnessly/debug.log') {
      if (typeof params.text === 'string') report(params.level === 'warn' ? 'warn' : 'error', params.text);
      return reply({});
    }
    if (m.method === 'ui/notifications/initialized' || m.method === 'ui/notifications/size-changed' || m.method === 'harnessly/ui.toast') {
      return reply({});
    }
    if (m.method === 'ui/open-link') {
      if (typeof params.url !== 'string' || !/^https:\/\//i.test(params.url)) return deny('invalid_params', 'url is an https address');
      window.open(params.url, '_blank', 'noopener,noreferrer');
      return reply({});
    }
    if (Object.prototype.hasOwnProperty.call(STORAGE, m.method)) {
      if (id === undefined) return;
      return storage(id, STORAGE[m.method], params);
    }
    deny('permission_denied', cfg.member ? 'with every machine off the app has no chat, no agent and no tools here' : 'a guest of a shared app has no chat, no agent and no tools');
  };

  window.addEventListener('message', function (event) {
    // Only the frame this page made, and only until it holds a port: after that the frame's window is not heard.
    if (port !== null || event.source !== frame.contentWindow || event.origin !== 'null') return;
    var m = event.data;
    if (!m || m.jsonrpc !== '2.0' || m.method !== 'ui/initialize' || m.id === undefined) return;
    if (!m.params || m.params.nonce !== cfg.nonce) return;
    var channel = new MessageChannel();
    port = channel.port1;
    report('load', 'handshake ok after ' + (Date.now() - started) + ' ms');
    port.onmessage = onPort;
    port.start();
    frame.contentWindow.postMessage(
      {
        jsonrpc: '2.0',
        id: m.id,
        result: {
          protocolVersion: PROTOCOL,
          hostInfo: { name: 'harnessly', version: cfg.member ? 'hub' : 'guest' },
          hostCapabilities: { openLinks: {} },
          hostContext: context(),
        },
      },
      '*',
      [channel.port2],
    );
  });
})();
