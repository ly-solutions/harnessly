use std::{
    collections::{BTreeMap, HashMap, HashSet},
    ffi::{CString, c_char, c_void},
    io::{Read, Seek, SeekFrom},
    process::Command,
    sync::atomic::{AtomicBool, Ordering},
    thread,
    time::{Duration, Instant},
};

use serde_json::{Value, json};
use tauri::{
    AppHandle, Manager, WebviewUrl, Window,
    webview::{NewWindowResponse, WebviewBuilder},
};

use crate::{
    Result,
    cdp::Cdp,
    desktop::{DesktopState, on_main},
};

unsafe extern "C" {
    fn hl_cef_diagnostics_display_rate(window: *const c_void) -> u32;
    fn hl_cef_diagnostics_clipboard(text: *const c_char);
}

static RUNNING: AtomicBool = AtomicBool::new(false);

pub fn copy(app: &AppHandle) {
    if RUNNING.swap(true, Ordering::AcqRel) {
        return;
    }
    let app = app.clone();
    thread::spawn(move || {
        let report = collect(&app);
        let result = on_main(app, move |_| {
            let text = CString::new(report)?;
            unsafe { hl_cef_diagnostics_clipboard(text.as_ptr()) };
            Ok(())
        });
        if let Err(error) = result {
            eprintln!("Could not copy desktop diagnostics: {error}");
        }
        RUNNING.store(false, Ordering::Release);
    });
}

fn collect(app: &AppHandle) -> String {
    let mut report = vec![format!(
        "Harnessly {} · macOS {}",
        app.package_info().version,
        std::env::consts::ARCH
    )];
    let focused = app
        .get_webview("workspace-picker")
        .filter(|view| view.window().is_focused().unwrap_or(false));
    let active = app.try_state::<DesktopState>().and_then(|state| {
        let state = state.lock().ok()?;
        state
            .windows
            .get(&state.active?)
            .map(|shell| shell.ui.clone())
    });
    let baseline = processes();
    let start = Instant::now();
    if let Some(view) = focused.or(active) {
        let window = view.window();
        if let Ok(rate) = on_main(app.clone(), move |_| {
            Ok(unsafe { hl_cef_diagnostics_display_rate(window.ns_window()?) })
        }) {
            report.push(format!("Display maximum: {rate} Hz"));
        }
        let metrics = Cdp::new(view).and_then(|cdp| {
            evaluate(&cdp, r#"new Promise(resolve => {
                const start = performance.now(), gaps = [];
                let prev = start;
                function paint(now) {
                    gaps.push(now - prev); prev = now;
                    if (now - start < 5000) return requestAnimationFrame(paint);
                    gaps.sort((a,b) => a-b);
                    resolve({fps:gaps.length*1000/(now-start),p95:gaps[Math.floor(gaps.length*.95)],frames:gaps.length});
                }
                requestAnimationFrame(paint);
            })"#)
        });
        match metrics {
            Ok(metrics) => report.push(format!("Main view, 5 s rAF: {metrics}")),
            Err(error) => report.push(format!("Main view frame sample unavailable: {error}")),
        }
    }
    if let Some(remainder) = Duration::from_secs(5).checked_sub(start.elapsed()) {
        thread::sleep(remainder);
    }
    let elapsed = start.elapsed().as_secs_f64();
    let after = processes();
    let mut roles = BTreeMap::<&str, (usize, f64, u64)>::new();
    for (pid, (role, cpu, rss)) in &after {
        let row = roles.entry(*role).or_default();
        row.0 += 1;
        if let Some((_, previous, _)) = baseline.get(pid) {
            row.1 += (cpu - previous).max(0.0) * 100.0 / elapsed;
        }
        row.2 += rss;
    }
    for (role, (count, cpu, rss)) in roles {
        report.push(format!(
            "{role}: {count} process(es), {cpu:.1}% CPU, {:.1} MiB RSS",
            rss as f64 / 1024.0
        ));
    }
    let started_gpu = after
        .iter()
        .filter(|(pid, (role, _, _))| *role == "gpu-process" && !baseline.contains_key(pid))
        .count();
    report.push(format!(
        "New GPU process IDs during sample: {started_gpu}; GPU exits in recent CEF log: {}",
        gpu_exits()
    ));
    match gpu_report(app) {
        Ok(lines) => report.extend(lines),
        Err(error) => report.push(format!("chrome://gpu unavailable: {error}")),
    }
    report.join("\n")
}

fn evaluate(cdp: &Cdp, script: &str) -> Result<Value> {
    let reply = cdp.command(
        None,
        "Runtime.evaluate",
        json!({
            "expression": script, "awaitPromise": true, "returnByValue": true
        }),
    )?;
    Ok(reply["result"]["value"].clone())
}

fn gpu_report(app: &AppHandle) -> Result<Vec<String>> {
    let (window, cdp) = on_main(app.clone(), |app| {
        let window = Window::builder(app, "desktop-gpu-diagnostics")
            .visible(false)
            .build()?;
        let result: Result<Cdp> = window
            .add_child(
                WebviewBuilder::new(
                    "desktop-gpu-diagnostics",
                    WebviewUrl::External("chrome://gpu/".parse()?),
                )
                .on_navigation(|url| url.as_str() == "chrome://gpu/")
                .on_new_window(|_, _| NewWindowResponse::Deny)
                .disable_drag_drop_handler()
                .devtools(false)
                .auto_resize(),
            )
            .map_err(Into::into)
            .and_then(Cdp::new);
        match result {
            Ok(cdp) => Ok((window, cdp)),
            Err(error) => {
                let _ = window.destroy();
                Err(error)
            }
        }
    })?;
    let result = (|| {
        let deadline = Instant::now() + Duration::from_secs(8);
        loop {
            let text = evaluate(
                &cdp,
                r#"(() => {
                function contents(root) {
                    return (root.innerText || root.textContent || '') + Array.from(root.querySelectorAll('*'),
                        element => element.shadowRoot ? contents(element.shadowRoot) : '').join('\n');
                }
                const text = contents(document.body);
                return text.includes('Graphics Feature Status') ? text.split('\n').filter(line =>
                    /compositing|rasterization|gl_renderer|angle|metal|swiftshader|webgl|video decode/i.test(line)
                ).slice(0, 28).map(line => line.slice(0, 240)) : null;
            })()"#,
            )?;
            if let Some(lines) = text.as_array() {
                return Ok(lines
                    .iter()
                    .filter_map(Value::as_str)
                    .map(str::to_owned)
                    .collect());
            }
            if Instant::now() >= deadline {
                return Err("CEF did not expose GPU feature status".into());
            }
            thread::sleep(Duration::from_millis(150));
        }
    })();
    let _ = on_main(app.clone(), move |_| Ok(window.destroy()?));
    result
}

fn gpu_exits() -> usize {
    let Some(root) = std::env::var_os("HARNESSLY_CEF_HOME")
        .map(std::path::PathBuf::from)
        .or_else(|| dirs::data_dir().map(|directory| directory.join("ru.harnessly.desktop")))
    else {
        return 0;
    };
    let Ok(mut log) = std::fs::File::open(root.join("cef").join("cef.log")) else {
        return 0;
    };
    let size = log.metadata().map_or(0, |metadata| metadata.len());
    if log
        .seek(SeekFrom::Start(size.saturating_sub(256 * 1024)))
        .is_err()
    {
        return 0;
    }
    let mut tail = Vec::new();
    let _ = log.take(256 * 1024).read_to_end(&mut tail);
    String::from_utf8_lossy(&tail)
        .lines()
        .filter(|line| line.contains("GPU process exited"))
        .count()
}

fn processes() -> HashMap<u32, (&'static str, f64, u64)> {
    let Ok(ps) = Command::new("/bin/ps")
        .args(["-axo", "pid=,ppid=,time=,rss=,command="])
        .output()
    else {
        return HashMap::new();
    };
    let rows: Vec<_> = String::from_utf8_lossy(&ps.stdout)
        .lines()
        .filter_map(|line| {
            let mut fields = line.split_whitespace();
            let pid = fields.next()?.parse::<u32>().ok()?;
            let parent = fields.next()?.parse::<u32>().ok()?;
            let cpu = fields.next()?.split(':').try_fold(0.0, |sum, field| {
                Some(sum * 60.0 + field.parse::<f64>().ok()?)
            })?;
            let rss = fields.next()?.parse::<u64>().ok()?;
            let role = fields
                .find_map(|field| match field {
                    "--type=gpu-process" => Some("gpu-process"),
                    "--type=renderer" => Some("renderer"),
                    "--type=utility" => Some("utility"),
                    _ => None,
                })
                .unwrap_or(if pid == std::process::id() {
                    "browser"
                } else {
                    "helper"
                });
            Some((pid, parent, role, cpu, rss))
        })
        .collect();
    let mut family = HashSet::from([std::process::id()]);
    loop {
        let before = family.len();
        for &(pid, parent, _, _, _) in &rows {
            if family.contains(&parent) {
                family.insert(pid);
            }
        }
        if family.len() == before {
            break;
        }
    }
    rows.into_iter()
        .filter(|(pid, ..)| family.contains(pid))
        .map(|(pid, _, role, cpu, rss)| (pid, (role, cpu, rss)))
        .collect()
}
