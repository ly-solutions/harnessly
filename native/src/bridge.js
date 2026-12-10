// The desktop shell's bridge for the Harnessly web page: window.harnessly of the top frame (the app views' SDK of the
// same name lives in their own frames). Calls from a page outside the origin the app was pointed at are refused by the
// ACL.
//
// It is the contract of native/bridge/schema.json: ready() answers the protocol, the shell and the methods
// and events it has, has(name) tells whether one is here, call(method, params) runs a method, on(event, cb) follows an
// event. The page asks instead of guessing from the shell's name or version.
(function () {
  if (window !== window.top || window.harnessly) return;
  var invoke = function (cmd, args) {
    var ipc = window.__TAURI_INTERNALS__;
    return ipc ? ipc.invoke(cmd, args || {}) : Promise.reject(new Error('desktop bridge unavailable'));
  };
  var p = function (o) { return o || {}; };

  // Paths of dragged files (dropped_files.rs): the shell reads them from the system's drag pasteboard when a drag of
  // files enters the page, before the drop, so files.path can answer at once inside the page's drop handler.
  var dragged = [];
  var lastAsked = 0;
  var askDragged = function (event) {
    var types = event.dataTransfer && event.dataTransfer.types;
    if (!types || Array.prototype.indexOf.call(types, 'Files') < 0) return;
    var now = Date.now();
    if (now - lastAsked < 250) return;
    lastAsked = now;
    invoke('dropped_files').then(function (files) { dragged = Array.isArray(files) ? files : []; }, function () {});
  };
  window.addEventListener('dragenter', askDragged, true);
  window.addEventListener('dragover', askDragged, true);
  var pathForFile = function (file) {
    if (!file) return '';
    for (var i = 0; i < dragged.length; i++) {
      if (dragged[i].name === file.name && dragged[i].size === file.size) return dragged[i].path;
    }
    return '';
  };

  // The pane's browser on this computer (pane_browser.rs): a site of the browser tab opens in a webview of the window,
  // over the box the page keeps for it. Its moves come back as the 'harnessly:pane-browser' event of the window.
  var paneOn = window.__HARNESSLY_PANE_BROWSER__ === true;
  var windowEvent = function (name, payload) {
    return function (cb) {
      var listener = function (e) { cb(payload ? payload(e) : {}); };
      window.addEventListener(name, listener);
      return function () { window.removeEventListener(name, listener); };
    };
  };

  // The methods and events of the schema this shell has, one entry each (tools/native-bridge.mjs checks the names).
  /* schema:methods */
  var methods = {
    'external.open': function (a) { return invoke('open_external', { url: String(p(a).url) }); },
    'notify.show': function (a) {
      return invoke('show_notification', { title: String(p(a).title), body: String(p(a).body) });
    },
    'notify.show.v2': function (a) {
      a = p(a);
      return invoke('show_notification', {
        title: String(a.title), body: String(a.body), chat: String(a.chat || ''), url: String(a.url || ''),
      });
    },
    'window.new': function () { return invoke('open_new_window'); },
    'window.close': function () { return invoke('close_window'); },
    'dock.badge': function (a) { return invoke('set_dock_badge', { count: Number(p(a).count) || 0 }); },
    'app.locale': function (a) { return invoke('set_locale', { locale: String(p(a).locale) }); },
    'app.theme': function (a) { return invoke('set_native_theme', { theme: String(p(a).theme) }); },
    'updates.check': function () { return invoke('check_for_updates'); },
    'updates.install': function () { return invoke('install_update'); },
    'tray.status': function (a) {
      a = p(a);
      var chats = Array.isArray(a.chats) ? a.chats : [];
      return invoke('set_tray_status', {
        status: {
          working: Number(a.working) >>> 0,
          waiting: Number(a.waiting) >>> 0,
          chats: chats.map(function (c) {
            c = p(c);
            return { id: String(c.id || ''), title: String(c.title || ''), state: String(c.state || '') };
          }),
        },
      });
    },
    // The device token lives in the system's keychain, one per server: the shell takes the server from the page's origin.
    'device.token.set': function (a) { return invoke('device_token_set', { token: String(p(a).token) }); },
    'device.token.get': function () { return invoke('device_token_get'); },
    'device.token.clear': function () { return invoke('device_token_clear'); },
    'system.resources': function () { return invoke('get_system_resources'); },
    'files.path': function (a) { return Promise.resolve(pathForFile(p(a).file)); },
    'browser.pane.open.v2': function (a) {
      a = p(a);
      return invoke('pane_browser_open', { tab: String(a.tab), url: String(a.url), bounds: a.bounds });
    },
    'browser.pane.bounds': function (a) {
      a = p(a);
      return invoke('pane_browser_bounds', { tab: String(a.tab), bounds: a.bounds, visible: a.visible === true });
    },
    'browser.pane.go': function (a) { return invoke('pane_browser_go', { tab: String(p(a).tab), url: String(p(a).url) }); },
    'browser.pane.history': function (a) {
      return invoke('pane_browser_history', { tab: String(p(a).tab), step: Number(p(a).step) | 0 });
    },
    'browser.pane.close': function (a) { return invoke('pane_browser_close', { tab: String(p(a).tab) }); },
    // Push of the iOS app (plugins/push): the device's APNs token, asked once the person allows notifications.
    'push.token': function () { return invoke('plugin:harnessly-push|token'); },
    // This computer as a device of the hub (device.rs): the hub's agents reach it with the window closed, with the rights
    // the person turns on here; every right turned on is asked again in the app's own dialog.
    'hub.device.begin': function () { return invoke('device_begin'); },
    'hub.device.finish': function (a) { return invoke('device_finish', { id: String(p(a).id) }); },
    'hub.device.status': function () { return invoke('device_status'); },
    'hub.device.grants': function (a) { return invoke('device_set_grants', { grants: p(p(a).grants) }); },
    'hub.device.folder': function () { return invoke('device_choose_folder'); },
    'hub.device.forget': function () { return invoke('device_forget'); },
    'hub.device.reconnect': function () { return invoke('device_reconnect'); },
  };
  /* schema:events */
  var events = {
    // A click on a notification this window showed (notification_clicks.rs).
    'notify.action': windowEvent('harnessly:notification-click'),
    'notify.open': windowEvent('harnessly:notification-click', function (e) {
      var d = p(e.detail), out = {};
      if (typeof d.chat === 'string' && d.chat) out.chat = d.chat;
      if (typeof d.url === 'string' && d.url) out.url = d.url;
      return out;
    }),
    // A chat picked in the menu-bar menu and the quick prompt's global hotkey (tray.rs, hotkey.rs).
    'chat.open': windowEvent('harnessly:chat-open', function (e) { return { chat: String(p(e.detail).chat || '') }; }),
    'quick.prompt': windowEvent('harnessly:quick-prompt'),
    'browser.pane': windowEvent('harnessly:pane-browser', function (e) { return e.detail; }),
    // A tap on a push (iOS): the plugin keeps the notification until the page takes it, so a tap that launched the app
    // is read at the subscription and a later one on the plugin's 'harnessly:push-open' signal.
    'push.open': function (cb) {
      var take = function () {
        invoke('plugin:harnessly-push|opened').then(function (open) { if (open && open.tabId) cb(open); }, function () {});
      };
      window.addEventListener('harnessly:push-open', take);
      take();
      return function () { window.removeEventListener('harnessly:push-open', take); };
    },
  };
  /* schema:end */
  // Push is the iOS app's: the desktop shells notify through notify.show and the browser's Web Push.
  if ((window.__HARNESSLY_SHELL__ || {}).os !== 'ios') {
    delete methods['push.token'];
    delete events['push.open'];
  } else {
    // No menu bar, global hotkey or self-update on iOS: the App Store updates the app.
    ['updates.install', 'tray.status'].forEach(function (name) { delete methods[name]; });
    delete events['chat.open'];
    delete events['quick.prompt'];
  }
  if (!paneOn) {
    Object.keys(methods).forEach(function (name) { if (name.indexOf('browser.pane.') === 0) delete methods[name]; });
    delete events['browser.pane'];
  }
  // The hub reaches a computer through the app on macOS only (screen capture, open, the keychain).
  if ((window.__HARNESSLY_SHELL__ || {}).os !== 'macos') {
    Object.keys(methods).forEach(function (name) { if (name.indexOf('hub.device.') === 0) delete methods[name]; });
  }

  var own = function (table, name) { return Object.prototype.hasOwnProperty.call(table, name); };
  var ua = navigator.userAgent;
  var shell = window.__HARNESSLY_SHELL__ || {};
  var info = Object.freeze({
    protocol: 2,
    shell: Object.freeze({
      kind: 'tauri',
      version: String(shell.version || ''),
      os: String(shell.os || (/Mac/.test(ua) ? 'macos' : /Win/.test(ua) ? 'windows' : 'linux')),
      arch: String(shell.arch || ''),
    }),
    methods: Object.freeze(Object.keys(methods)),
    events: Object.freeze(Object.keys(events)),
  });
  var bridge = Object.freeze({
    ready: function () { return Promise.resolve(info); },
    has: function (name) { return own(methods, name) || own(events, name); },
    call: function (method, params) {
      return own(methods, method) ? methods[method](params) : Promise.reject(new Error('not in this shell: ' + method));
    },
    on: function (event, cb) {
      return own(events, event) && typeof cb === 'function' ? events[event](cb) : function () {};
    },
  });
  Object.defineProperty(window, 'harnessly', { value: bridge, configurable: false, writable: false });
})();
