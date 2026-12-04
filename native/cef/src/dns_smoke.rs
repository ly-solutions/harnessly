use std::{
    path::PathBuf,
    thread,
    time::{Duration, Instant},
};

use serde_json::{Value, json};
use tauri::{AppHandle, Webview};
use url::Url;

use crate::{Result, cdp::Cdp};

pub fn start(app: &AppHandle, ui: Webview, panel: Webview, pane_url: Url, proof: PathBuf) {
    let app = app.clone();
    thread::spawn(move || {
        let measure = || -> Result<()> {
            let ui = Cdp::new(ui)?;
            let hub = ready(&ui)?;
            if hub["path"] != "/signin" {
                return Err(format!("Expected the public sign-in page: {hub}").into());
            }
            let panel = Cdp::new(panel)?;
            panel.command(None, "Page.navigate", json!({"url": pane_url.as_str()}))?;
            let pane = ready(&panel)?;
            if pane["origin"] != pane_url.origin().ascii_serialization() || pane["bridge"] != false
            {
                return Err(format!("Public panel did not open in isolation: {pane}").into());
            }
            std::fs::write(
                proof,
                serde_json::to_vec_pretty(&json!({"hub": hub, "panel": pane}))?,
            )?;
            Ok(())
        };
        match measure() {
            Ok(()) => app.exit(0),
            Err(error) => {
                eprintln!("DNS comparison failed: {error}");
                app.exit(1);
            }
        }
    });
}

fn ready(cdp: &Cdp) -> Result<Value> {
    let deadline = Instant::now() + Duration::from_secs(50);
    while Instant::now() < deadline {
        let status = cdp.command(None, "Runtime.evaluate", json!({
            "returnByValue": true,
            "expression": r"(() => {
                const nav = performance.getEntriesByType('navigation')[0];
                if (location.protocol !== 'https:' || document.readyState !== 'complete' || !document.body?.innerText.trim() || !nav?.loadEventEnd) return null;
                return { origin: location.origin, path: location.pathname,
                    status: nav.responseStatus, bridge: Boolean(window.harnessly || window.ipc),
                    dnsMs: nav.domainLookupEnd - nav.domainLookupStart, responseMs: nav.responseStart, loadMs: nav.loadEventEnd };
            })()"
        }));
        if let Ok(status) = status {
            let page = &status["result"]["value"];
            if page.is_object()
                && page["status"]
                    .as_u64()
                    .is_some_and(|code| (200..300).contains(&code))
            {
                return Ok(page.clone());
            }
        }
        thread::sleep(Duration::from_millis(200));
    }
    Err("A public page did not finish loading".into())
}
