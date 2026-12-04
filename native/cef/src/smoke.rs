use std::{
    io::{BufRead, BufReader, Write},
    path::{Path, PathBuf},
    process::{Command, Stdio},
    sync::mpsc::channel,
    thread,
    time::{Duration, Instant},
};

use serde_json::{Value, json};
use tauri::{AppHandle, Manager, Webview, Window};
use tauri_runtime_cef::WebviewCefExt;
use url::Url;
use uuid::Uuid;

use crate::{
    Result,
    cdp::{Cdp, InputOwner},
};

fn quit_after_proof(view: &Webview, proof: &Path) -> Result<()> {
    std::fs::write(proof, b"passed\n")?;
    let request = proof.with_extension("quit");
    wait("the runner to request Command-Q", || {
        Ok(request.exists().then_some(()))
    })?;
    crate::editor_smoke::quit(view)
}

pub fn start(
    app: &AppHandle,
    hub: Url,
    ui: Webview,
    panel: Webview,
    cdp: Cdp,
    owner: InputOwner,
    proof: PathBuf,
) -> Result<()> {
    let second_window = Window::builder(app, "profile-check")
        .title("Second profile")
        .inner_size(640.0, 480.0)
        .build()?;
    let second = crate::hub_view(
        &second_window,
        "hub-ui-b",
        hub.clone(),
        Uuid::new_v4(),
        640.0,
        480.0,
    )?;
    let contract_window = Window::builder(app, "browser-tool-contract")
        .title("Browser tool contract")
        .inner_size(640.0, 480.0)
        .visible(false)
        .build()?;
    let contract_id = Uuid::new_v4();
    let contract_pane =
        crate::pane::Pane::new(&contract_window, ui.clone(), Uuid::new_v4(), contract_id)?;
    let contract_view = app
        .get_webview(&format!("pane-{contract_id}"))
        .ok_or("Missing contract test pane")?;
    let contract_cdp = Cdp::new(contract_view)?;
    let first = Cdp::new(ui.clone())?;
    let second = Cdp::new(second)?;
    let app = app.clone();
    thread::spawn(move || {
        match run(&hub, &first, &second, &panel, &cdp, &owner)
            .and_then(|()| crate::editor_smoke::verify(&ui, &first, "#editor-smoke", "hub"))
            .and_then(|()| crate::editor_smoke::verify(&panel, &cdp, "input", "browser pane"))
            .and_then(|()| run_tool_contract(&hub, &contract_window, &contract_pane, &contract_cdp))
            .and_then(|()| check_notch_owner_session(&hub, &first))
            .and_then(|()| check_notch_file_transfer(&hub, &ui, &first))
            .and_then(|()| {
                #[cfg(target_os = "macos")]
                if crate::microphone::fake_recording().is_some()
                    && let Err(error) = verify_voice(&first, &cdp)
                {
                    // Report media failure after the independent Command-Q
                    // check has run with the popup still open.
                    eprintln!("CEF voice assertions failed before Quit: {error}");
                    std::fs::write(proof.with_extension("voice-error"), error.to_string())?;
                }
                if std::env::var("HARNESSLY_CEF_TEST_GOOGLE_PAGES").as_deref() == Ok("1") {
                    verify_google_pages(&contract_window, &contract_pane, &contract_cdp)?;
                }
                println!("CEF browser and input assertions passed");
                quit_after_proof(&ui, &proof)
            }) {
            Ok(()) => {}
            Err(error) => {
                eprintln!("CEF smoke failed: {error}");
                app.exit(1);
            }
        }
    });
    Ok(())
}

fn verify_google_pages(window: &Window, pane: &crate::pane::Pane, cdp: &Cdp) -> Result<()> {
    const TAB: &str = "public-google-pages";
    pane.close("next-chat", Instant::now() + Duration::from_secs(12))?;
    window.show()?;
    window.set_focus()?;
    pane.select_tab(TAB)?;
    let bounds = serde_json::from_value(json!({"x": 0.0, "y": 0.0, "width": 640.0, "height": 480.0}))?;
    pane.show(TAB, bounds)?;
    for (name, address, service_host) in [
        ("Google Accounts", "https://accounts.google.com/ServiceLogin?hl=en", ""),
        ("Gmail", "https://mail.google.com/mail/u/0/", "mail.google.com"),
        ("Google Docs", "https://docs.google.com/document/u/0/", "docs.google.com"),
    ] {
        pane.navigate(Url::parse(address)?)?;
        let mut last = Value::Null;
        wait(name, || {
            let Ok(page) = eval(cdp, None, r"(() => {
                const email = document.querySelector('input[type=email], input[autocomplete=username], #identifierId');
                const next = new URLSearchParams(location.search).get('continue');
                let continuedHost = '';
                if (next) {
                    try { continuedHost = new URL(next).hostname; } catch {}
                }
                return {
                    host: location.hostname,
                    path: location.pathname,
                    title: document.title,
                    heading: document.querySelector('h1, [role=heading]')?.innerText.slice(0, 100),
                    body: document.body?.innerText.trim().slice(0, 240),
                    email: Boolean(email?.getClientRects().length),
                    continuedHost,
                    loaded: document.readyState !== 'loading',
                    bridge: typeof window.harnessly !== 'undefined' || typeof window.ipc !== 'undefined',
                };
            })()") else {
                return Ok(None);
            };
            last = page;
            let sign_in = last["host"] == "accounts.google.com" && last["email"] == true
                && (service_host.is_empty() || last["continuedHost"] == service_host);
            let docs_landing = service_host == "docs.google.com"
                && last["host"] == "workspace.google.com"
                && last["path"].as_str().is_some_and(|path| path.starts_with("/products/docs"));
            Ok(
                (last["loaded"] == true && last["bridge"] == false && (sign_in || docs_landing))
                    .then_some(()),
            )
        }).map_err(|error| format!("{error} (last Google page: {last})"))?;
        println!("Passed: signed-out {name} opens in the isolated browser pane");
    }
    window.hide()?;
    Ok(())
}

fn check_notch_owner_session(hub: &Url, cdp: &Cdp) -> Result<()> {
    let workspace = crate::spaces::Workspace {
        id: Uuid::new_v4(),
        name: "Notch fixture".into(),
        url: hub.clone(),
        icon: hub.clone(),
        signed_in: true,
        account_email: None,
        sso: None,
        browser_profile: Uuid::new_v4(),
    };
    let session = tauri::webview::Cookie::build(("hl_session", "notch_fixture_owner"))
        .path("/")
        .http_only(true)
        .build();
    crate::signin::install_session(cdp, &workspace, session)?;
    let answer = json!({
        "opId": "870fc98e-1b7d-4310-ac99-882127b30d49",
        "conversationId": "tab-notch-fixture",
        "questionId": "q:notch-fixture",
        "answers": [{"i": 0, "choices": [1]}, {"i": 1, "choices": [], "text": "My answer"}],
    });
    let send = |device| crate::signin::post_as_workspace_owner(
        cdp, &workspace, "agents/api/v2/cmd/answer", Some("notch-machine"), device, &answer,
    );
    if send("dv_wrong_owner").is_ok() || send("dv_notch_fixture")?["r"] != "accepted" {
        return Err("The notch answer did not enforce the paired workspace owner".into());
    }
    println!("Passed: notch choice and text, paired-owner check in the hosted CEF session");
    Ok(())
}

fn check_notch_file_transfer(hub: &Url, view: &Webview, cdp: &Cdp) -> Result<()> {
    let stage = tempfile::tempdir()?;
    let path = stage.path().join("notch-fixture.txt");
    let contents = "Selected chat attachment";
    std::fs::write(&path, contents)?;
    crate::xpc::notch_file_handoff_for_smoke(
        view,
        cdp,
        hub,
        json!({
            "version": 1, "workspaceId": Uuid::new_v4(), "deviceId": "dv_notch_fixture",
            "machineId": "notch-machine", "conversationId": "tab-notch-fixture",
            "dropId": Uuid::new_v4(), "name": "notch-fixture.txt",
        }),
        path.to_str().ok_or("Invalid fixture path")?,
    )?;
    let delivered = wait("the chosen chat reads the supplied file", || {
        let value = eval(cdp, None, "window.notchDropEvidence ?? null")?;
        Ok((!value.is_null()).then_some(value))
    })?;
    if delivered != json!({"chat": "tab-notch-fixture", "name": "notch-fixture.txt", "text": contents}) {
        return Err("The file reached the wrong composer or could not be read".into());
    }
    println!("Passed: notch file handed off to the selected chat only");
    Ok(())
}

pub(crate) fn wait<T>(label: &str, mut check: impl FnMut() -> Result<Option<T>>) -> Result<T> {
    let deadline = Instant::now() + Duration::from_secs(18);
    loop {
        if let Some(result) = check()? {
            return Ok(result);
        }
        if Instant::now() >= deadline {
            return Err(format!("Timed out waiting for {label}").into());
        }
        thread::sleep(Duration::from_millis(100));
    }
}

// Smoke tests evaluate only fixed fixture code. Real browser operations use the
// DOMSnapshot, Page and Input methods in Cdp.
pub(crate) fn eval(cdp: &Cdp, session: Option<&str>, expression: &str) -> Result<Value> {
    let response = cdp.command(session, "Runtime.evaluate", json!({
        "expression": expression, "returnByValue": true, "awaitPromise": true, "userGesture": true
    }))?;
    if let Some(error) = response.get("exceptionDetails") {
        return Err(format!("Fixture script failed: {error}").into());
    }
    Ok(response["result"]["value"].clone())
}

#[cfg(target_os = "macos")]
fn verify_voice(hub: &Cdp, pane: &Cdp) -> Result<()> {
    let capture_denial = r#"async (location) => {
        try {
            const stream = await location.navigator.mediaDevices.getUserMedia({ audio: true });
            stream.getTracks().forEach(track => track.stop());
            return 'granted';
        } catch (error) {
            return error.name;
        }
    }"#;
    let iframe = eval(
        hub,
        None,
        &format!("({capture_denial})(document.getElementById('same').contentWindow)"),
    )?;
    let pane = eval(pane, None, &format!("({capture_denial})(window)"))?;
    if iframe != "NotAllowedError" || pane != "NotAllowedError" {
        return Err(
            format!("Unexpected microphone permissions: iframe={iframe}, pane={pane}").into(),
        );
    }
    eval(hub, None, "void window.startVoiceSmoke()")?;
    let result = wait("non-silent microphone capture and WebRTC playback", || {
        let signal = eval(hub, None, "window.voiceSmoke ?? null")?;
        Ok((!signal.is_null()).then_some(signal))
    })?;
    if result != json!({ "samples": true, "sent": true, "played": true }) {
        return Err(format!("Voice smoke failed: {result}").into());
    }
    println!(
        "Passed: hub microphone, AudioWorklet, bidirectional WebRTC playback; iframe and pane denied"
    );
    Ok(())
}

fn run(
    hub: &Url,
    a: &Cdp,
    b: &Cdp,
    panel: &Webview,
    browser: &Cdp,
    owner: &InputOwner,
) -> Result<()> {
    for profile in [a, b] {
        let signal = wait("page-initiated handshake and iframe checks", || {
            let status = eval(profile, None, "window.fixtureResult || null")?;
            Ok((!status.is_null()).then_some(status))
        })
        .map_err(|error| {
            let state = eval(
                profile,
                None,
                r#"({
                url: location.href,
                ready: document.readyState,
                bridge: typeof window.harnessly,
                tauri: typeof window.__TAURI_INTERNALS__,
                ipc: typeof window.ipc,
                frames: window.fixtureState,
                handshake: window.fixtureHandshake
            })"#,
            );
            format!("{error}; document state: {state:?}")
        })?;
        let expected = json!({
            "protocol": 2, "mainIpc": "object",
            "same": ["undefined", "undefined"],
            "opaque": ["undefined", "undefined", true],
            "cross": ["undefined", "undefined"],
        });
        if signal != expected {
            return Err(format!("Unexpected bridge or frame isolation: {signal}").into());
        }
    }
    eval(
        &a,
        None,
        "document.cookie = 'profile=a; path=/'; localStorage.profile = 'a'",
    )?;
    eval(
        &b,
        None,
        "document.cookie = 'profile=b; path=/'; localStorage.profile = 'b'",
    )?;
    for (profile, expected) in [(&a, "a"), (&b, "b")] {
        let state = eval(
            profile,
            None,
            "Promise.all([fetch('/cookie').then(r => r.text()), localStorage.profile])",
        )?;
        if state != json!([format!("profile={expected}"), expected]) {
            return Err(
                format!("Profile {expected} exposed another profile's state: {state}").into(),
            );
        }
    }
    println!("Passed: hub handshake, frame boundaries, same-origin profile isolation");

    browser.start_observing(Instant::now() + Duration::from_secs(8));
    browser.open(&hub.join("/panel")?)?;
    wait("browser panel", || {
        let value = eval(&browser, None, "document.title")?;
        Ok((value == "Panel").then_some(()))
    })?;
    if eval(
        &browser,
        None,
        "[typeof harnessly, typeof ipc, document.cookie]",
    )? != json!(["undefined", "undefined", ""])
    {
        return Err("The browser panel inherited the hub bridge or profile".into());
    }
    eval(
        &browser,
        None,
        "console.warn('panel fixture warning'); fetch('/cookie?hide=fixture').then(r => r.text())",
    )?;
    wait("browser console and network observations", || {
        let console = browser.observation_text(false, false)?;
        let network = browser.observation_text(true, false)?;
        if network.contains("hide=fixture") {
            return Err("Network observation retained the query string".into());
        }
        Ok(
            (console.contains("panel fixture warning") && network.contains("/cookie"))
                .then_some(()),
        )
    })?;
    let snapshot = browser.snapshot(None)?;
    if !snapshot["strings"]
        .as_array()
        .is_some_and(|strings| strings.contains(&json!("Panel fixture")))
    {
        return Err("The browser snapshot did not include fixture text".into());
    }
    let document = browser.document()?;
    browser.click(&owner, &document, 120.0, 60.0)?;
    browser.type_text(&owner, &document, "Input from Rust")?;
    if eval(&browser, None, "document.querySelector('input').value")? != "Input from Rust" {
        return Err("CDP input was not received by the panel".into());
    }

    browser.command(None, "Target.setDiscoverTargets", json!({"discover": true}))?;
    let target = wait("OOPIF target", || {
        let targets = browser.command(None, "Target.getTargets", json!({}))?;
        let target = targets["targetInfos"]
            .as_array()
            .into_iter()
            .flatten()
            .find(|target| {
                target["type"] == "iframe"
                    && target["url"]
                        .as_str()
                        .is_some_and(|url| url.ends_with("/oopif"))
            });
        Ok(target
            .and_then(|target| target["targetId"].as_str())
            .map(str::to_owned))
    })?;
    let session = browser.command(
        None,
        "Target.attachToTarget",
        json!({"targetId": target, "flatten": true}),
    )?;
    let session = session["sessionId"]
        .as_str()
        .ok_or("Missing OOPIF CDP session")?;
    if !browser.snapshot(Some(session))?["strings"]
        .as_array()
        .is_some_and(|strings| strings.contains(&json!("Cross-site frame")))
    {
        return Err("The OOPIF snapshot did not include fixture text".into());
    }
    browser.command(
        None,
        "Target.detachFromTarget",
        json!({"sessionId": session}),
    )?;

    eval(
        &browser,
        None,
        "window.open('/popup', '_blank', 'width=400,height=300'); true",
    )?;
    wait("native popup", || {
        let (tx, rx) = channel();
        panel.with_cef_webview(move |webview| {
            let _ = tx.send(
                webview
                    .popups()
                    .iter()
                    .any(|popup| popup.opener().is_some()),
            );
        })?;
        Ok(rx.recv_timeout(Duration::from_secs(4))?.then_some(()))
    })?;
    println!(
        "Passed: child browser, Rust CDP open/snapshot/click/type, console/network, OOPIF and popup"
    );

    #[cfg(target_os = "macos")]
    {
        let window = panel.window();
        let event_window = window.clone();
        let (tx, rx) = channel();
        window.run_on_main_thread(move || {
            let _ = tx.send(
                crate::takeover::post_test_click(&event_window).map_err(|error| error.to_string()),
            );
        })?;
        rx.recv_timeout(Duration::from_secs(4))??;
        wait("human takeover", || {
            Ok(owner.generation().is_err().then_some(()))
        })?;
        match browser.type_text(&owner, &document, "blocked") {
            Err(error) if error.to_string().starts_with("needs_permission:") => {}
            _ => return Err("Agent input passed after the native mouse event".into()),
        }
        owner.agent();
        owner.generation()?;
        browser.snapshot(None)?;
        println!("Passed: native AppKit click revokes agent input");
    }
    Ok(())
}

fn run_tool_contract(
    hub: &Url,
    window: &Window,
    pane: &crate::pane::Pane,
    cdp: &Cdp,
) -> Result<()> {
    let chat = "contract-chat";
    let args = |value: Value| value.as_object().cloned().expect("tool arguments object");
    let deadline = || Instant::now() + Duration::from_secs(12);
    let href = hub.join("/desktop-browser-contract")?;
    let suite =
        Path::new(env!("CARGO_MANIFEST_DIR")).join("../../tools/desktop-bench/mcp_chrome.py");
    let mut child = Command::new("python3")
        .arg(suite)
        .args(["--stdio", "--conformance", "--page", href.as_str()])
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .spawn()?;
    let result = (|| -> Result<()> {
        let output = child.stdout.take().ok_or("Missing conformance requests")?;
        let mut input = child.stdin.take().ok_or("Missing conformance replies")?;
        for line in BufReader::new(output).lines() {
            let request: Value = serde_json::from_str(&line?)?;
            let result = match request["method"].as_str() {
                Some("initialize") => json!({}),
                Some("tools/call") => {
                    let name = request["params"]["name"]
                        .as_str()
                        .ok_or("Missing tool name")?;
                    let arguments = request["params"]["arguments"]
                        .as_object()
                        .cloned()
                        .ok_or("Missing tool arguments")?;
                    let result = pane.tool(name, chat, arguments, deadline())?;
                    if name == "chrome_open" {
                        window.show()?;
                        let bounds = serde_json::from_value(
                            json!({"x": 0.0, "y": 0.0, "width": 500.0, "height": 400.0}),
                        )?;
                        pane.show(chat, bounds)?;
                        wait("shared browser fixture", || {
                            Ok((eval(cdp, None, "document.title")? == "waiting").then_some(()))
                        })?;
                    }
                    Value::Object(result)
                }
                _ => return Err("Unsupported conformance request".into()),
            };
            writeln!(
                input,
                "{}",
                json!({"jsonrpc": "2.0", "id": request["id"], "result": result})
            )?;
            input.flush()?;
        }
        Ok(())
    })();
    if result.is_err() {
        let _ = child.kill();
    }
    let status = child.wait()?;
    result?;
    if !status.success() {
        return Err(format!("Shared Chrome MCP conformance failed: {status}").into());
    }

    let snapshot = pane.tool("chrome_snapshot", chat, args(json!({})), deadline())?;
    let snapshot = snapshot["content"][0]["text"]
        .as_str()
        .ok_or("Missing snapshot text")?;
    let field = snapshot
        .lines()
        .find(|line| line.contains("textbox Input for browser contract"))
        .and_then(|line| line.strip_prefix('['))
        .and_then(|line| line.split_once(']'))
        .map(|(id, _)| id)
        .ok_or("Browser input had no accessibility reference")?;
    match pane.tool(
        "chrome_snapshot",
        "unrelated-chat",
        args(json!({})),
        deadline(),
    ) {
        Err(error) if error.starts_with("target_closed:") => {}
        _ => return Err("A different conversation could read the active native tab".into()),
    }
    pane.tool("chrome_close_tab", chat, args(json!({})), deadline())?;
    let history = cdp.command(None, "Page.getNavigationHistory", json!({}))?;
    if history["currentIndex"] != 0
        || history["entries"]
            .as_array()
            .is_none_or(|entries| entries.len() != 1 || entries[0]["url"] != "about:blank")
    {
        return Err("A closed conversation left entries in the browser history".into());
    }
    pane.tool(
        "chrome_open",
        "next-chat",
        args(json!({"url": href})),
        deadline(),
    )?;
    match pane.tool(
        "chrome_type",
        "next-chat",
        args(json!({"id": field, "text": "stale"})),
        deadline(),
    ) {
        Err(error) if error.starts_with("stale_document:") => {}
        _ => return Err("An element ref survived a new conversation's tab".into()),
    }
    println!("Passed: shared Chrome MCP conformance and native conversation isolation");
    Ok(())
}

pub fn start_local_picker(app: &AppHandle, proof: PathBuf) -> Result<()> {
    let expected = std::env::var("HARNESSLY_CEF_LOCAL_URL")?;
    let picker = app
        .get_webview("workspace-picker")
        .ok_or("The local workspace picker was not created")?;
    let cdp = Cdp::new(picker.clone())?;
    let app = app.clone();
    thread::spawn(move || {
        let result: Result<()> = (|| {
            let expected = serde_json::to_string(&expected)?;
            let script = format!("document.querySelector('#hub-url')?.value === {expected}");
            let until = Instant::now() + Duration::from_secs(30);
            loop {
                let result = eval(&cdp, None, &script);
                if matches!(result, Ok(Value::Bool(true))) {
                    crate::editor_smoke::verify(&picker, &cdp, "#hub-url", "workspace picker")?;
                    println!("Passed: local picker IPC and prefilled hub link");
                    return quit_after_proof(&picker, &proof);
                }
                if Instant::now() >= until {
                    return Err(format!("Local picker did not bootstrap: {result:?}").into());
                }
                thread::sleep(Duration::from_millis(150));
            }
        })();
        match result {
            Ok(()) => {}
            Err(error) => {
                eprintln!("Desktop picker smoke failed: {error}");
                app.exit(1);
            }
        }
    });
    Ok(())
}
