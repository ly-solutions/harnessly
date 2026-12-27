# Desktop probes

What the native client's CI and the browser tests measure and drive pages with.

| File | What |
| --- | --- |
| `window-probe.swift` | the time to the first window on screen (`.github/workflows/native-cef.yml`, `native/cef/tests/check-local-network.sh`) |
| `host-ui-perf.js` | frames and input delay of the host's page (`native/cef/src/performance_smoke.rs`, `web/e2e-hub/desktop-perf.ts`) |
| `gpu-diagnostic.py` | what the GPU draws while it runs (`web/e2e-hub/desktop-perf.ts`) |
| `mcp_chrome.py`, `click-page.html` | open → snapshot → click → wait → evaluate through the `chrome_*` tools (`internal/agentbrowser/tools/chrome_test.go`, `native/cef/src/smoke.rs`) |
