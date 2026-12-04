(function () {
  if (window !== window.top || location.origin !== __HARNESSLY_HUB_ORIGIN__) return;
  const invoke = (command, args) => window.__TAURI_INTERNALS__.invoke(command, args);
  const eventNames = {
    'browser.pane': 'harnessly:pane-browser',
    'notify.open': 'harnessly:notification-click',
    'quick.prompt': 'harnessly:quick-prompt',
  };
  let info;
  let handshake;
  const bridge = Object.freeze({
    ready() {
      if (!handshake) {
        handshake = invoke('bridge_ready').then(value => {
          info = value;
          return value;
        }, error => {
          handshake = undefined;
          throw error;
        });
      }
      return handshake;
    },
    has(name) {
      return !!info && (info.methods.includes(name) || info.events.includes(name));
    },
    async call(method, params = {}) {
      if (!info) await bridge.ready();
      if (!info.methods.includes(method)) throw new Error('Unavailable desktop capability: ' + method);
      return invoke('bridge_call', { method, params });
    },
    on(name, callback) {
      const type = eventNames[name];
      if (!type || typeof callback !== 'function') return () => {};
      const listener = event => callback(event.detail);
      window.addEventListener(type, listener);
      return () => window.removeEventListener(type, listener);
    }
  });
  Object.defineProperty(window, 'harnessly', { value: bridge });
  if (!window.electronAPI) {
    Object.defineProperty(window, 'electronAPI', {
      value: Object.freeze({
        openExternal: url => bridge.call('external.open', { url }),
        showNotification: (title, body) => bridge.call('notify.show', { title, body }),
        setDockBadge: count => bridge.call('dock.badge', { count }),
      })
    });
  }
})();
