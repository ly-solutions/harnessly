use std::{
    fs::File,
    io::Write,
    path::Path,
    sync::mpsc::channel,
    thread,
    time::{Duration, Instant},
};

use base64::{Engine as _, engine::general_purpose::STANDARD};
use serde_json::{Value, json};
use tauri::{AppHandle, Webview, WebviewUrl, Window, webview::WebviewBuilder};
use tauri_runtime_cef::{DevToolsProtocol, WebviewCefExt};

use crate::{Result, cdp::Cdp, desktop::on_main, smoke::eval};

const SCRIPT: &str = include_str!("../../../tools/desktop-bench/host-ui-perf.js");

fn start_interaction_trace(
    ui: &Webview,
    cdp: &Cdp,
    capture_invalidations: bool,
) -> Result<std::sync::mpsc::Receiver<String>> {
    let (tx, rx) = channel();
    ui.on_dev_tools_protocol(move |message| {
        let DevToolsProtocol::Message(bytes) = message else {
            return;
        };
        let Ok(message) = serde_json::from_slice::<Value>(&bytes) else {
            return;
        };
        if message["method"] == "Tracing.tracingComplete"
            && let Some(stream) = message["params"]["stream"].as_str()
        {
            let _ = tx.send(stream.to_owned());
        }
    })?;
    let mut categories = vec![
        "devtools.timeline",
        "blink.user_timing",
        "cc",
        "viz",
        "toplevel",
    ];
    if capture_invalidations {
        categories.extend([
            "disabled-by-default-devtools.timeline.invalidationTracking",
            "disabled-by-default-devtools.timeline.stack",
        ]);
    }
    cdp.command(
        None,
        "Tracing.start",
        json!({
            "transferMode": "ReturnAsStream",
            "traceConfig": { "includedCategories": categories },
        }),
    )?;
    Ok(rx)
}

fn finish_interaction_trace(
    cdp: &Cdp,
    path: &Path,
    rx: std::sync::mpsc::Receiver<String>,
) -> Result<()> {
    cdp.command(None, "Tracing.end", json!({}))?;
    let stream = rx.recv_timeout(Duration::from_secs(12))?;
    let mut trace = File::create(path)?;
    loop {
        let part = cdp.command(
            None,
            "IO.read",
            json!({"handle": stream, "size": 1_048_576}),
        )?;
        let data = part["data"]
            .as_str()
            .ok_or("Trace stream returned no data")?;
        if part["base64Encoded"] == true {
            trace.write_all(&STANDARD.decode(data)?)?;
        } else {
            trace.write_all(data.as_bytes())?;
        }
        if part["eof"] == true {
            break;
        }
    }
    cdp.command(None, "IO.close", json!({"handle": stream}))?;
    Ok(())
}

pub fn run(app: &AppHandle, ui: &Webview, cdp: &Cdp, proof: &Path) -> Result<Value> {
    eval(cdp, None, SCRIPT)?;
    let (tx, rx) = channel();
    ui.with_cef_webview(move |view| {
        let _ = tx.send(view.snapshot().parent_matches);
    })?;
    let windowed = rx.recv_timeout(Duration::from_secs(8))? == Some(true);
    if !windowed {
        return Err("The app did not create its native NSView child".into());
    }
    let timing = eval(
        cdp,
        None,
        r#"window.harnesslyPerformanceFixture.run(
        document.querySelector('.hx-feed'),
        window.harnesslyPerformanceFixture.toggleHubPanel
    )"#,
    )?;
    eval(
        cdp,
        None,
        "window.harnesslyPerformanceFixture.input(document.querySelector('.hx-composer__input')); true",
    )?;
    for character in "latency baseline".chars() {
        cdp.command(
            None,
            "Input.dispatchKeyEvent",
            json!({
                "type": "char", "text": character.to_string()
            }),
        )?;
        thread::sleep(Duration::from_millis(32));
    }
    let input = eval(
        cdp,
        None,
        "new Promise(resolve => requestAnimationFrame(() => resolve(window.harnesslyInputFrameMs)))",
    )?;
    let drag_file = proof.with_file_name("perf-50mib.bin");
    let point = eval(
        cdp,
        None,
        "window.harnesslyPerformanceFixture.observeFileDrop()",
    )?;
    let event = |kind, x: f64| {
        cdp.command(
            None,
            "Input.dispatchDragEvent",
            json!({
                "type": kind, "x": x, "y": point["y"],
                "data": {"items": [], "files": [drag_file], "dragOperationsMask": 1}
            }),
        )
    };
    let x = point["x"].as_f64().ok_or("The composer is not visible")?;
    let trace = start_interaction_trace(ui, cdp, false)?;
    eval(cdp, None, "performance.mark('harnessly-drag-start').name")?;
    event("dragEnter", x)?;
    for index in 0..32 {
        event("dragOver", x + f64::from(index % 10))?;
        thread::sleep(Duration::from_millis(16));
    }
    eval(cdp, None, "performance.mark('harnessly-drag-end').name")?;
    event("drop", x)?;
    let file_drop = crate::smoke::wait("preview of the 50 MiB attachment", || {
        let data = eval(cdp, None, "window.harnesslyFileDrop()")?;
        Ok((!data.is_null()).then_some(data))
    })?;
    if file_drop["bytes"] != 50 * 1024 * 1024 {
        return Err("The drop did not contain the measured 50 MiB file".into());
    }
    crate::smoke::wait("the benchmark upload to settle", || {
        let idle = eval(
            cdp,
            None,
            "!document.querySelector('.hx-attach[data-status=uploading]')",
        )?;
        Ok((idle == true).then_some(()))
    })?;
    eval(
        cdp,
        None,
        r"new Promise(resolve => {
            performance.mark('harnessly-pane-start');
            window.harnesslyPerformanceFixture
                .measurePanels(window.harnesslyPerformanceFixture.toggleHubPanel)
                .then(result => { performance.mark('harnessly-pane-end'); resolve(result); });
        })",
    )?;
    finish_interaction_trace(cdp, &proof.with_extension("pane-trace.json"), trace)?;
    if std::env::var_os("HARNESSLY_TEST_MAC_PERF_DIAGNOSTICS").is_some() {
        let diagnostics = start_interaction_trace(ui, cdp, true)?;
        let _ = eval(
            cdp,
            None,
            "window.harnesslyPerformanceFixture.measurePanels(window.harnesslyPerformanceFixture.toggleHubPanel, 2)",
        )?;
        finish_interaction_trace(
            cdp,
            &proof.with_extension("pane-invalidation.json"),
            diagnostics,
        )?;
    }
    let address = eval(cdp, None, "location.href")?;
    let web_gpu = eval(cdp, None, "window.harnesslyPerformanceFixture.gpu()")?;
    // Let the harness sample an idle, visible chat before creating the GPU page.
    let ready = proof.with_extension("gpu-ready");
    std::fs::write(&ready, b"ready")?;
    let deadline = Instant::now() + Duration::from_secs(35);
    while !proof.with_extension("gpu-done").exists() {
        if Instant::now() >= deadline {
            return Err("The idle CPU sample did not finish".into());
        }
        thread::sleep(Duration::from_millis(100));
    }
    let gpu_page = on_main(app.clone(), |app| {
        let window = Window::builder(app, "performance-gpu")
            .visible(false)
            .build()?;
        Ok(window.add_child(
            WebviewBuilder::new(
                "performance-gpu",
                WebviewUrl::External("chrome://gpu/".parse()?),
            )
            .disable_drag_drop_handler()
            .devtools(false)
            .auto_resize(),
        )?)
    })?;
    let gpu = Cdp::new(gpu_page)?;
    let gpu_status = crate::smoke::wait("CEF chrome://gpu", || {
        let text = eval(&gpu, None, r#"(() => {
            function text(root) {
                return (root.innerText || root.textContent || '') + Array.from(root.querySelectorAll('*'),
                    el => el.shadowRoot ? text(el.shadowRoot) : '').join('\n');
            }
            const report = text(document.body);
            return report.includes('Graphics Feature Status') ? report.slice(0, 36000) : null;
        })()"#)?;
        Ok((!text.is_null()).then_some(text))
    }).unwrap_or_else(|error| json!({"error": error.to_string()}));
    Ok(json!({
        "windowedNSView": windowed, "address": address, "frames": timing,
        "keyToNextFrameMs": input, "fileDrop": file_drop, "webGPU": web_gpu, "chromeGpu": gpu_status
    }))
}
