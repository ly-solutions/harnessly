// Compiled only in the signed CI test app. The release build has no CDP test driver.
use std::{
    env, fs,
    path::PathBuf,
    sync::Mutex,
    thread,
    time::{Duration, Instant},
};

use serde_json::{Value, json};
use tauri::{AppHandle, Manager, Webview};

#[cfg(target_os = "macos")]
use crate::editor_smoke;
use crate::{Result, cdp::Cdp, desktop::DesktopState};
#[cfg(target_os = "macos")]
use uuid::Uuid;

static NOTIFICATION: Mutex<Option<(String, bool)>> = Mutex::new(None);

pub fn record_notification(chat: &str, shown: bool) {
    if !chat.is_empty() && env::var_os("HARNESSLY_CEF_ONBOARDING_SMOKE").is_some() {
        *NOTIFICATION.lock().unwrap() = Some((chat.to_owned(), shown));
    }
}

pub fn start(app: &AppHandle, proof: PathBuf) -> Result<()> {
    fs::write(proof.with_extension("pid"), std::process::id().to_string())?;
    let app = app.clone();
    thread::spawn(move || {
        let run = run(&app, &proof).and_then(|report| {
            fs::write(proof, serde_json::to_vec(&report)?)?;
            if let Some(finish) = env::var_os("HARNESSLY_CEF_JOURNEY_FINISH").map(PathBuf::from) {
                wait("device approval checks", 180, || {
                    Ok(finish.exists().then_some(()))
                })?;
            }
            Ok(())
        });
        match run {
            Ok(()) => app.exit(0),
            Err(error) => {
                eprintln!("Desktop onboarding journey failed: {error}");
                app.exit(1);
            }
        }
    });
    Ok(())
}

pub fn start_relaunch(app: &AppHandle, proof: PathBuf) -> Result<()> {
    let ui = view(app, "ui")?;
    let app = app.clone();
    thread::spawn(move || {
        let measure = || -> Result<()> {
            let chat = Cdp::new(ui)?;
            let mut last = Value::Null;
            let document = wait("interactive hub after relaunch", 45, || {
                last = evaluate(
                    &chat,
                    r"(() => {
                        const field = document.querySelector('.hx-composer__input');
                        const nav = performance.getEntriesByType('navigation')[0];
                        return {
                            ready: Boolean(field && !field.disabled && field.getClientRects().length),
                            path: location.pathname, visibility: document.visibilityState,
                            documentReadyMs: performance.now(), responseStartMs: nav?.responseStart,
                            firstPaint: performance.getEntriesByType('paint').map(p => [p.name, p.startTime]),
                            transferBytes: performance.getEntriesByType('resource').reduce((n, r) => n + r.transferSize, 0)
                        };
                    })()",
                )?;
                Ok((last["ready"] == true).then(|| last.clone()))
            }).map_err(|error| format!("{error}, last document: {last}"))?;
            crate::startup_mark("hub_interactive");
            fs::write(proof, serde_json::to_vec(&document)?)?;
            Ok(())
        };
        match measure() {
            Ok(()) => app.exit(0),
            Err(error) => {
                eprintln!("Desktop startup measurement failed: {error}");
                app.exit(1);
            }
        }
    });
    Ok(())
}

fn wait<T>(label: &str, seconds: u64, mut check: impl FnMut() -> Result<Option<T>>) -> Result<T> {
    let until = Instant::now() + Duration::from_secs(seconds);
    while Instant::now() < until {
        if let Some(value) = check()? {
            return Ok(value);
        }
        thread::sleep(Duration::from_millis(150));
    }
    Err(format!("Timed out waiting for {label}").into())
}

fn evaluate(cdp: &Cdp, js: &str) -> Result<Value> {
    let answer = cdp.command(
        None,
        "Runtime.evaluate",
        json!({
            "expression": js, "returnByValue": true, "awaitPromise": true, "userGesture": true
        }),
    )?;
    if let Some(error) = answer.get("exceptionDetails") {
        return Err(format!("Desktop journey script failed: {error}").into());
    }
    Ok(answer["result"]["value"].clone())
}

fn when(cdp: &Cdp, label: &str, seconds: u64, js: &str) -> Result<Value> {
    let mut last_timeout = None;
    wait(label, seconds, || match evaluate(cdp, js) {
        Ok(value) => Ok((value != Value::Bool(false) && !value.is_null()).then_some(value)),
        Err(error)
            if [
                "timed out",
                "Inspected target navigated or closed",
                "Execution context was destroyed",
            ]
            .iter()
            .any(|reason| error.to_string().contains(reason)) =>
        {
            last_timeout = Some(error.to_string());
            Ok(None)
        }
        Err(error) => Err(format!("{label}: {error}").into()),
    })
    .map_err(|error| match last_timeout {
        Some(timeout) => format!("{error} (last CDP error: {timeout})").into(),
        None => error,
    })
}

fn click(cdp: &Cdp, selector: &str) -> Result<()> {
    let label = format!("click {selector}");
    let target = serde_json::to_string(selector)?;
    when(
        cdp,
        &label,
        25,
        &format!(
            "(() => {{ const button = document.querySelector({target}); return Boolean(button && !button.disabled && button.getClientRects().length); }})()"
        ),
    )?;
    evaluate(
        cdp,
        &format!("document.querySelector({target}).click(); true"),
    )
    .map_err(|error| format!("{label} was not acknowledged: {error}"))?;
    Ok(())
}

fn view(app: &AppHandle, label: &str) -> Result<Webview> {
    wait(label, 30, || {
        Ok(app.webviews().into_iter().find_map(|(name, view)| {
            (name == label || name.starts_with(&format!("{label}-"))).then_some(view)
        }))
    })
}

fn send_prompt(chat: &Cdp, prompt: &str) -> Result<()> {
    const FIELD: &str = "document.querySelector('.hx-stage .hx-composer__input')";
    when(
        chat,
        "an enabled chat input",
        20,
        &format!(
            "(() => {{ const field = {FIELD}; return Boolean(field && !field.disabled); }})()"
        ),
    )?;
    evaluate(
        chat,
        &format!("(() => {{ const field = {FIELD}; field.focus(); field.select(); }})()"),
    )?;
    chat.command(None, "Input.insertText", json!({"text": prompt}))?;
    let expected = serde_json::to_string(prompt)?;
    when(
        chat,
        "the composer received the full prompt",
        15,
        &format!("{FIELD}?.value === {expected}"),
    )?;
    let position = when(
        chat,
        "the visible Send button can receive a click",
        25,
        r"(async () => {
            const candidate = () => {
                for (const button of document.querySelectorAll('.hx-stage .hx-composer button:has([data-i=arrow-up])')) {
                    if (button.disabled || button.getAttribute('aria-busy') === 'true') continue;
                    const rect = button.getBoundingClientRect();
                    const x = Math.round(rect.left + rect.width / 2);
                    const y = Math.round(rect.top + rect.height / 2);
                    if (button.contains(document.elementFromPoint(x, y))) return {button, x, y};
                }
                return null;
            };
            const first = candidate();
            if (!first) return false;
            await new Promise(requestAnimationFrame);
            const next = candidate();
            if (!next || next.button !== first.button || next.x !== first.x || next.y !== first.y) return false;
            window.__desktopJourneySendClicked = false;
            next.button.addEventListener('click', event => { window.__desktopJourneySendClicked = event.isTrusted; }, {once: true});
            return [next.x, next.y];
        })()",
    )
    .map_err(|error| {
        let state = evaluate(chat, r"(() => ({
            path: location.pathname,
            focused: document.hasFocus(),
            draftLength: document.querySelector('.hx-stage .hx-composer__input')?.value.length,
            sendStatus: document.querySelector('.hx-composer__send-status')?.textContent?.trim(),
            toast: document.querySelector('.hx-toast__text')?.textContent?.trim(),
            buttons: Array.from(document.querySelectorAll('.hx-stage .hx-composer button:has([data-i=arrow-up])'), button => {
                const {left, top, width, height} = button.getBoundingClientRect();
                const at = document.elementFromPoint(left + width / 2, top + height / 2);
                return {disabled: button.disabled, busy: button.getAttribute('aria-busy'), width, height,
                    coveredBy: at && !button.contains(at) ? `${at.tagName}.${at.className}` : null};
            })
        }))()"
        );
        format!("{error} (send state: {state:?})")
    })?;
    dispatch_click(chat, &position)?;
    when(
        chat,
        "Send received the trusted click",
        10,
        "window.__desktopJourneySendClicked === true",
    )?;
    Ok(())
}

fn dispatch_click(chat: &Cdp, position: &Value) -> Result<()> {
    let x = position[0]
        .as_i64()
        .ok_or("Missing native click x coordinate")?;
    let y = position[1]
        .as_i64()
        .ok_or("Missing native click y coordinate")?;
    for (event, buttons) in [("mousePressed", 1), ("mouseReleased", 0)] {
        chat.command(
            None,
            "Input.dispatchMouseEvent",
            json!({"type": event, "x": x, "y": y, "button": "left", "buttons": buttons, "clickCount": 1}),
        )?;
    }
    Ok(())
}

fn dismiss_whats_new(chat: &Cdp) -> Result<()> {
    if evaluate(
        chat,
        "(() => { const card = document.querySelector('.hx-news'); return Boolean(card && getComputedStyle(card).visibility === 'visible'); })()",
    )? != json!(true)
    {
        return Ok(());
    }
    let position = when(
        chat,
        "the What's New card stays beside the native browser",
        12,
        r"(() => {
            const card = document.querySelector('.hx-news');
            if (!card || getComputedStyle(card).visibility !== 'visible') return [];
            const button = card.querySelector('.hx-news__x');
            const slot = document.querySelector('.hx-native-browser__surface');
            if (!button || !slot) return false;
            const overlay = card.getBoundingClientRect();
            const surface = slot.getBoundingClientRect();
            if (overlay.left < surface.right && overlay.right > surface.left &&
                overlay.top < surface.bottom && overlay.bottom > surface.top) return false;
            const rect = button.getBoundingClientRect();
            const x = Math.round(rect.left + rect.width / 2);
            const y = Math.round(rect.top + rect.height / 2);
            return button.contains(document.elementFromPoint(x, y)) ? [x, y] : false;
        })()",
    )?;
    if position.as_array().is_some_and(|point| !point.is_empty()) {
        dispatch_click(chat, &position)?;
        when(
            chat,
            "the What's New card closed after the click",
            5,
            "!document.querySelector('.hx-news')",
        )?;
    }
    Ok(())
}

fn exercise_chat_voice(chat: &Cdp) -> Result<()> {
    evaluate(
        chat,
        r"(() => {
            window.voiceFixtureStatus = {};
            const devices = navigator.mediaDevices;
            const capture = devices.getUserMedia.bind(devices);
            devices.getUserMedia = (...args) => {
                window.voiceFixtureStatus.capture = 'started';
                return capture(...args).then(stream => {
                    window.voiceFixtureStatus.capture = stream.getAudioTracks().map(track => ({
                        ready: track.readyState, muted: track.muted
                    }));
                    return stream;
                }, error => {
                    window.voiceFixtureStatus.capture = error.name;
                    throw error;
                });
            };
            const play = HTMLMediaElement.prototype.play;
            HTMLMediaElement.prototype.play = function (...args) {
                if (this instanceof HTMLAudioElement && this.srcObject instanceof MediaStream) {
                    window.voiceFixtureAudio = this;
                }
                return play.apply(this, args).catch(error => {
                    window.voiceFixtureStatus.playback = error.name;
                    throw error;
                });
            };
        })()",
    )?;
    let position = when(
        chat,
        "an enabled chat voice button",
        25,
        r"(() => {
            const button = document.querySelector('.hx-stage .hx-voice-btn');
            if (!button || button.disabled || button.hasAttribute('data-off')) return false;
            const rect = button.getBoundingClientRect();
            const x = Math.round(rect.left + rect.width / 2);
            const y = Math.round(rect.top + rect.height / 2);
            return button.contains(document.elementFromPoint(x, y)) ? [x, y] : false;
        })()",
    )?;
    for event in ["mousePressed", "mouseReleased"] {
        chat.command(
            None,
            "Input.dispatchMouseEvent",
            json!({"type": event, "x": position[0], "y": position[1], "button": "left", "clickCount": 1}),
        )?;
    }
    when(
        chat,
        "the hosted voice mode playing the provider's WebRTC reply",
        30,
        r"(() => {
            const audio = window.voiceFixtureAudio;
            return Boolean(audio && audio.currentTime > 0.1 && !audio.paused && !audio.muted);
        })()",
    )
    .map_err(|error| {
        let state = evaluate(
            chat,
            r"({
            status: window.voiceFixtureStatus,
            audioTime: window.voiceFixtureAudio?.currentTime,
            pressed: document.querySelector('.hx-voice-btn')?.getAttribute('aria-pressed'),
            requests: performance.getEntriesByType('resource').filter(entry =>
                new URL(entry.name).pathname.includes('/voice/live')
            ).map(entry => [new URL(entry.name).pathname, entry.responseStatus])
        })",
        );
        format!("{error} (voice: {state:?})")
    })?;
    evaluate(chat, "window.dispatchEvent(new Event('hx-voice-end'))")?;
    println!("Desktop journey: the hosted chat started voice and played real audio");
    Ok(())
}

fn check_notch_question(chat: &Cdp, hub: &str, workspace: uuid::Uuid, conversation: &str) -> Result<(String, String)> {
    let hub = serde_json::to_string(hub)?;
    let machine = evaluate(chat, &format!(r"(
        async () => {{
            const opened = new URLSearchParams(location.search).get('c')?.match(/^agent:([^:]+):tab-/)?.[1];
            if (opened) return opened;
            const response = await fetch(new URL('/agents/api/v2/machines', {hub}));
            if (!response.ok) return null;
            const machines = await response.json();
            return Array.isArray(machines) && machines.length === 1 ? machines[0].id : null;
        }}
    )()"))?;
    let machine = machine.as_str().ok_or("The hosted chat did not name its runtime")?;
    let device = when(chat, "the current workspace's paired Mac", 20, &format!(r"(
        async () => {{
            const response = await fetch(new URL('/api/me/devices', {hub}));
            if (!response.ok) return null;
            const {{ devices }} = await response.json();
            return devices?.find(device => device.os === 'macos' && device.online)?.id ?? null;
        }}
    )()"))?;
    let device = device.as_str().ok_or("The signed-in workspace did not list its Mac")?;
    send_prompt(chat, "askquestions please")?;
    let question = when(
        chat,
        "the test agent's open question",
        35,
        "document.querySelector('.hx-stage .hx-ask[data-state=open]')?.dataset.questionId ?? null",
    )?;
    let question = question.as_str().ok_or("The question did not expose its ID")?;
    let mut request = json!({
        "version": 1, "workspaceId": workspace, "deviceId": "dv_wrong_owner",
        "machineId": machine, "conversationId": conversation, "questionId": question,
        "opId": uuid::Uuid::new_v4(),
        "answers": [{"i": 0, "choices": [1]}, {"i": 1, "choices": [0, 2]}]
    });
    if crate::xpc::answer_question_for_smoke(request.clone())? {
        return Err("The App accepted an answer for a Mac the workspace does not own".into());
    }
    request["deviceId"] = json!(device);
    if !crate::xpc::answer_question_for_smoke(request)? {
        return Err("The App did not submit the valid notch answer under the owner's session".into());
    }
    when(
        chat,
        "the agent receives both notch answers",
        35,
        "document.body?.innerText.includes('Fake agent reply: got crust Thick and toppings Cheese, Basil')",
    )?;
    println!("Desktop journey: notch answer reached Claude through the workspace owner's session");
    Ok((machine.to_owned(), device.to_owned()))
}

fn check_notch_file(chat: &Cdp, workspace: uuid::Uuid, machine: &str, device: &str, conversation: &str) -> Result<()> {
    use std::{io::Write, os::unix::fs::OpenOptionsExt};

    struct Stage(PathBuf);
    impl Drop for Stage {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    let id = uuid::Uuid::new_v4();
    let root = dirs::data_dir().ok_or("The test runner has no Application Support folder")?;
    let directory = root.join("Harnessly Agent").join("Notch Drops").join(id.to_string().to_uppercase());
    fs::create_dir_all(&directory)?;
    let stage = Stage(directory);
    let name = "notch-attachment-check.txt";
    fs::OpenOptions::new().create_new(true).write(true).mode(0o600)
        .open(stage.0.join(name))?.write_all(b"Notch drop test fixture\n")?;
    let payload = json!({
        "version": 1, "workspaceId": workspace, "deviceId": device, "machineId": machine,
        "conversationId": conversation, "dropId": id, "name": name,
    });
    if !crate::xpc::attach_notch_file_for_smoke(payload)? {
        return Err("The App did not attach the staged file to the selected chat".into());
    }
    let attachment = ".hx-stage .hx-attach[data-status=ready][title='notch-attachment-check.txt']";
    let selector = serde_json::to_string(attachment)?;
    when(chat, "the dropped file uploaded in the selected draft", 40,
         &format!("Boolean(document.querySelector({selector}))"))?;
    click(chat, &format!("{attachment} .hx-attach__x"))?;
    println!("Desktop journey: notch drop reached the selected chat draft through its normal upload flow");
    Ok(())
}

#[cfg(target_os = "macos")]
fn check_workspace_switch(
    app: &AppHandle,
    picker: &Cdp,
    first: &Webview,
    first_id: Uuid,
    second_hub: &str,
) -> Result<()> {
    let first_cdp = Cdp::new(first.clone())?;
    first.window().show()?;
    first.window().set_focus()?;
    when(
        &first_cdp,
        "workspace switcher on the first workspace",
        25,
        "Boolean(document.querySelector('.hx-desktop-workspaces')?.getClientRects().length)",
    )?;
    let proof = env::var_os("HARNESSLY_CEF_ONBOARDING_SMOKE")
        .ok_or("Missing desktop journey proof path")?;
    let workspace_menu = env::var_os("HARNESSLY_CEF_JOURNEY_WORKSPACE_CLICK").is_some();
    if workspace_menu {
        let mut focus = proof.clone();
        focus.push(".second-focus");
        fs::write(focus, b"ready")?;
        editor_smoke::wait_for_active_window(first, "first workspace before switching")?;
        let button = when(
            &first_cdp,
            "clickable workspace switcher in the first workspace",
            15,
            r"(() => {
                const button = document.querySelector('.hx-desktop-workspaces');
                const rect = button?.getBoundingClientRect();
                if (!rect) return false;
                const x = Math.round(rect.left + rect.width / 2);
                const y = Math.round(rect.top + rect.height / 2);
                return button.contains(document.elementFromPoint(x, y)) ? [x, y] : false;
            })()",
        )?;
        let (origin_x, origin_y) = editor_smoke::content_origin(first)?;
        let x = button[0].as_f64().ok_or("Missing workspace button x coordinate")?;
        let y = button[1].as_f64().ok_or("Missing workspace button y coordinate")?;
        let mut menu = proof.clone();
        menu.push(".second-menu");
        let mut pending = menu.clone();
        pending.push(".tmp");
        fs::write(&pending, serde_json::to_vec(&[origin_x + x, origin_y + y])?)?;
        fs::rename(pending, menu)?;
        let mut open = proof.clone();
        open.push(".second-open");
        wait("the visible workspace switcher is ready for its click", 65, || {
            Ok(std::path::Path::new(&open).is_file().then_some(()))
        })?;
        dispatch_click(&first_cdp, &button)?;
        let mut selected = proof.clone();
        selected.push(".second-selected");
        wait("the native workspace menu selection", 65, || {
            Ok(std::path::Path::new(&selected).is_file().then_some(()))
        })?;
    } else {
        editor_smoke::key(first, b'N', 45, true)?;
    }
    let picker_window = app.get_webview("workspace-picker").ok_or("Workspace picker was closed")?.window();
    let wait_for_add_form = |label| {
        wait(label, 20, || {
            Ok((picker_window.is_visible()?
                && evaluate(picker, "document.querySelector('[data-step=add] input')?.value === ''")? == json!(true))
                .then_some(()))
        })
    };
    wait_for_add_form("the workspace add form opened with an empty address")?;
    let mut marker = proof;
    marker.push(".second-ready");
    fs::write(marker, b"ready")?;
    let hub = serde_json::to_string(second_hub)?;
    when(
        picker,
        "second hub prefilled through the OS deep link",
        60,
        &format!(
            "(() => {{ const url = document.querySelector('[data-step=add] input')?.value; return Boolean(url && new URL(url).href === new URL({hub}).href); }})()"
        ),
    )?;
    if app
        .state::<DesktopState>()
        .lock()
        .unwrap()
        .registry
        .views()
        .len()
        != 1
    {
        return Err(
            "Opening the deep link should wait for confirmation before adding another workspace"
                .into(),
        );
    }
    click(picker, "[data-step=add] button[type=submit]")?;
    click(picker, "[data-step=sign-in] button.primary")?;
    when(
        picker,
        "second hub completed SSO",
        110,
        "Boolean(document.querySelector('[data-step=permissions] footer button.primary'))",
    )?;
    click(picker, "[data-step=permissions] footer button.primary")?;
    let second_id = wait("second active workspace", 20, || {
        let state = app.state::<DesktopState>();
        let desktop = state.lock().unwrap();
        Ok(desktop.active.filter(|id| *id != first_id))
    })?;
    let second = app
        .get_webview(&format!("ui-{second_id}"))
        .ok_or("The second workspace has no window")?;
    let second_cdp = Cdp::new(second.clone())?;
    when(
        &second_cdp,
        "second hub session in its own profile",
        40,
        "fetch('/api/me').then(async response => response.ok && (await response.json()).user.email === 'other@example.com')",
    )?;
    editor_smoke::key(&second, b'1', 18, false)?;
    wait("Command-1 activates the first workspace", 12, || {
        Ok((app.state::<DesktopState>().lock().unwrap().active == Some(first_id)).then_some(()))
    })?;
    when(
        &first_cdp,
        "first hub session after Command-1",
        30,
        "fetch('/api/me').then(async response => response.ok && (await response.json()).user.email === 'owner@example.com')",
    )?;
    editor_smoke::key(first, b'2', 19, false)?;
    wait("Command-2 activates the second workspace", 12, || {
        Ok((app.state::<DesktopState>().lock().unwrap().active == Some(second_id)).then_some(()))
    })?;
    // The remaining browser-side checks exercise the first hub.
    editor_smoke::key(&second, b'1', 18, false)?;
    wait("return to the first hub for its device checks", 12, || {
        Ok((app.state::<DesktopState>().lock().unwrap().active == Some(first_id)).then_some(()))
    })?;
    if workspace_menu {
        println!("Desktop journey: the visible workspace menu added a second hub with its own profile");
        editor_smoke::wait_for_active_window(first, "first workspace after switching")?;
        editor_smoke::key(first, b'N', 45, true)?;
        wait_for_add_form("Command-Shift-N opened the add-workspace form")?;
        editor_smoke::key(first, b'1', 18, false)?;
        wait("Command-1 returned from Add to the first workspace", 12, || {
            Ok((!picker_window.is_visible()?).then_some(()))
        })?;
    }
    println!(
        "Desktop journey: second hub added through the OS deep link and switched with Command-1/2"
    );
    Ok(())
}

fn run(app: &AppHandle, proof: &std::path::Path) -> Result<Value> {
    let hub = env::var("HARNESSLY_CEF_JOURNEY_HUB")?;
    let picker_view = app
        .get_webview("workspace-picker")
        .ok_or("The local workspace picker was not created")?;
    let picker = Cdp::new(picker_view.clone())
        .map_err(|error| format!("Attach to the local picker: {error}"))?;
    let hub_json = serde_json::to_string(&hub)?;
    when(
        &picker,
        "prefilled hub address",
        25,
        &format!(
            "(() => {{ const prefill = document.querySelector('#hub-url')?.value; return Boolean(prefill && new URL(prefill).href === new URL({hub_json}).href); }})()"
        ),
    )?;
    println!("Desktop journey: hub URL appeared in the local picker");
    let site = env::var("HARNESSLY_CEF_JOURNEY_BROWSER")?;
    click(&picker, "[data-step=add] button[type=submit]")?;
    println!("Desktop journey: requested workspace discovery");
    click(&picker, "[data-step=sign-in] button.primary")?;
    println!("Desktop journey: opened the system sign-in request");
    when(
        &picker,
        "sign-in recovery controls while approval is pending",
        15,
        "['open', 'copy', 'cancel'].every(action => { const button = document.querySelector(`[data-sign-in-action='${action}']`); return button && !button.disabled && button.getClientRects().length; })",
    )?;
    click(&picker, "[data-sign-in-action=copy]")?;
    when(
        &picker,
        "confirmation that the sign-in link was copied",
        10,
        "document.querySelector('[data-step=sign-in] [role=status]')?.textContent === 'Ссылка скопирована.'",
    )?;
    when(
        &picker,
        "SSO exchange and device permission choices",
        110,
        "(() => { const modes = [...document.querySelectorAll('[data-step=permissions] [data-permission] select')]; return modes.length === 3 && modes.every(mode => mode.value === 'ask' && !mode.disabled) && document.querySelector('#folder-choices')?.hidden; })()",
    )
    .map_err(|error| {
        let picker_state = evaluate(
            &picker,
            "({step: document.querySelector('[data-step]')?.dataset.step, hidden: document.hidden, modes: [...document.querySelectorAll('[data-permission] select')].map(mode => ({value: mode.value, disabled: mode.disabled})), access: document.querySelector('.access-status')?.textContent})",
        );
        format!("{error} (picker: {picker_state:?})")
    })?;
    let clipboard = env::var_os("HARNESSLY_CEF_JOURNEY_CLIPBOARD").is_some();
    if clipboard {
        crate::editor_smoke::wait_for_active_window(
            &picker_view,
            "workspace picker after browser return",
        )?;
    }
    click(&picker, "[data-step=permissions] button.primary")?;
    println!("Desktop journey: discovery, consent, SSO exchange and permission screen");

    let ui = view(app, "ui")?;
    let chat = Cdp::new(ui.clone())?;
    when(
        &chat,
        "the home composer has a machine and its conversation list",
        100,
        r#"location.pathname !== '/signin' && Boolean(document.querySelector('.hx-stage .hx-dock[data-start-state="ready"] .hx-composer__input'))"#,
    )
    .map_err(|error| {
        let state = evaluate(
            &chat,
            r"({ path: location.pathname, visibility: document.visibilityState,
                startState: document.querySelector('.hx-stage .hx-dock')?.dataset.startState,
                apiBase: document.querySelector('meta[name=api-base]')?.content,
                fleet: performance.getEntriesByType('resource').map(entry => {
                    const path = new URL(entry.name).pathname;
                    return [path, entry.responseStatus];
                }).filter(([path]) => /\/api\/v2\/(machines|hello)$/.test(path)).slice(-8) })",
        );
        format!("{error} (home composer: {state:?})")
    })?;
    if clipboard {
        crate::editor_smoke::wait_for_active_window(&ui, "hosted workspace after opening")?;
        crate::editor_smoke::verify(&ui, &chat, ".hx-stage .hx-composer__input", "chat composer")?;
    }
    #[cfg(target_os = "macos")]
    let workspace_switch = if let Ok(second_hub) = env::var("HARNESSLY_CEF_JOURNEY_SECOND_HUB") {
        let first = app
            .state::<DesktopState>()
            .lock()
            .unwrap()
            .active
            .ok_or("The first workspace is not open")?;
        check_workspace_switch(app, &picker, &ui, first, &second_hub)?;
        true
    } else {
        false
    };
    #[cfg(not(target_os = "macos"))]
    let workspace_switch = false;

    evaluate(
        &chat,
        r"(() => {
            window.__desktopJourneyToasts = [];
            new MutationObserver(() => {
                for (const toast of document.querySelectorAll('.hx-toast__text')) {
                    const text = toast.textContent.trim().slice(0, 160);
                    const history = window.__desktopJourneyToasts;
                    if (text && !history.includes(text) && history.length < 8) history.push(text);
                }
            }).observe(document.body, { childList: true, subtree: true });
            return true;
        })()",
    )?;
    send_prompt(&chat, "Desktop journey chat")?;
    let id = when(
        &chat,
        "created conversation with an agent reply",
        110,
        r"document.body?.innerText.includes('Fake agent reply: Desktop journey chat') && (new URLSearchParams(location.search).get('c')?.match(/^agent:[^:]+:(tab-[^:]+)$/)?.[1] ?? location.pathname.match(/\/c\/(tab-[^/]+)$/)?.[1])",
    )
    .map_err(|error| {
        let state = evaluate(
            &chat,
            r"({ path: location.pathname, hasConversation: new URLSearchParams(location.search).has('c'),
                draftLength: document.querySelector('.hx-stage .hx-composer__input')?.value.length,
                creating: document.querySelector('.hx-dock')?.dataset.creating,
                dockNotice: document.querySelector('.hx-dockbar__title')?.textContent?.trim(),
                toasts: window.__desktopJourneyToasts,
                create: performance.getEntriesByType('resource').filter(entry =>
                    new URL(entry.name).pathname.endsWith('/cmd/conversation.create')
                ).map(entry => entry.responseStatus) })",
        );
        format!("{error} (composer: {state:?})")
    })?;
    println!("Desktop journey: chat answered through the real hub and runtime");
    if clipboard && env::var_os("HARNESSLY_CEF_JOURNEY_CLIPBOARD_ONLY").is_some() {
        return Ok(json!({ "clipboard": true, "chat": true }));
    }
    let with_voice = env::var_os("HARNESSLY_CEF_JOURNEY_VOICE").is_some();
    if with_voice {
        exercise_chat_voice(&chat)?;
    }
    if std::env::var_os("HARNESSLY_TEST_MAC_PERF").is_some() {
        return crate::performance_smoke::run(app, &ui, &chat, proof);
    }
    let id = id.as_str().ok_or("Missing chat identifier")?;

    let external = env::var("HARNESSLY_CEF_TEST_EXTERNAL_PAGE").ok();
    let external_origin = if let Some(external) = external {
        let cdp = Cdp::new(view(app, "pane")?)?;
        let origin = url::Url::parse(&external)?.origin().ascii_serialization();
        let expected = serde_json::to_string(&origin)?;
        when(
            &cdp,
            "external HTTPS page opened by the conversation's CLI",
            60,
            &format!(
                "location.origin === {expected} && document.readyState === 'complete' && Boolean(document.title && document.body?.innerText.trim()) && typeof window.harnessly === 'undefined' && typeof window.ipc === 'undefined'"
            ),
        ).map_err(|error| {
            let document = evaluate(&cdp, "({href:location.href.split(/[?#]/,1)[0],title:document.title,state:document.readyState})");
            let frame = cdp.command(None, "Page.getFrameTree", json!({})).map(|tree| {
                let root = &tree["frameTree"]["frame"];
                let address = |key| root[key].as_str().and_then(|url| url.split(['?', '#']).next());
                json!({ "url": address("url"), "unreachableUrl": address("unreachableUrl") })
            });
            let bridge_error = evaluate(&chat, "document.querySelector('.hx-native-browser__error')?.textContent?.trim().slice(0,200)");
            format!("{error}, native pane document: {document:?}, main frame: {frame:?}, bridge error: {bridge_error:?}")
        })?;
        println!("Desktop journey: the CLI opened {origin} in the native pane");
        Some(origin)
    } else {
        if evaluate(&chat, "Boolean(document.querySelector('.hx-pane .hx-tl'))")? != json!(true) {
            click(&chat, "button.hx-header__tools[aria-pressed=false]")?;
        }
        click(&chat, ".hx-tl button[id$='-agent-browser']")?;
        None
    };
    when(
        &chat,
        "native browser selector",
        20,
        "Boolean(document.querySelector('.hx-native-browser'))",
    )?;
    if external_origin.is_none()
        && evaluate(
            &chat,
            "Boolean(document.querySelector('.hx-native-browser__locations'))",
        )? == json!(true)
    {
        click(&chat, ".hx-native-browser__locations button:nth-of-type(2)")?;
    }
    when(
        &chat,
        "Mac browser address bar",
        20,
        "Boolean(document.querySelector('.hx-native-browser__body input'))",
    )?;
    evaluate(
        &chat,
        "(() => { const field = document.querySelector('.hx-native-browser__body input'); field.focus(); field.select(); })()",
    )?;
    chat.command(None, "Input.insertText", json!({"text": site}))?;
    evaluate(
        &chat,
        "document.querySelector('.hx-native-browser__body form').requestSubmit()",
    )?;
    let browser = Cdp::new(view(app, "pane")?)?;
    when(
        &browser,
        "test site in the isolated native pane",
        30,
        "document.title === 'Desktop journey site' && typeof window.harnessly === 'undefined' && typeof window.ipc === 'undefined'",
    )?;
    dismiss_whats_new(&chat)?;
    let workspace_id = wait("visible native browser bounds", 15, || {
        let desktop = app.state::<DesktopState>();
        let desktop = desktop.lock().unwrap();
        let Some(id) = desktop.active else {
            return Ok(None);
        };
        let visible = desktop
            .windows
            .get(&id)
            .and_then(|shell| shell.browser_pane())
            .is_some_and(|pane| pane.browser_is_visible());
        Ok(visible.then_some(id))
    })
    .map_err(|error| {
        let geometry = evaluate(
            &chat,
            r"(() => {
                const slot = document.querySelector('.hx-native-browser__body .hx-agent-browser__view');
                const rect = slot?.getBoundingClientRect();
                const x = rect && Math.max(0, Math.ceil(rect.left));
                const y = rect && Math.max(0, Math.ceil(rect.top));
                const right = rect && Math.floor(Math.min(rect.right, innerWidth));
                const bottom = rect && Math.floor(Math.min(rect.bottom, innerHeight));
                const dx = Math.min(8, (right-x)/2);
                const dy = Math.min(8, (bottom-y)/2);
                const hits = rect && [[x+dx,y+dy],[right-dx,y+dy],[(x+right)/2,(y+bottom)/2],[x+dx,bottom-dy],[right-dx,bottom-dy]]
                    .map(([px,py]) => { const hit = document.elementFromPoint(px,py); return {
                        inside: Boolean(hit && slot.contains(hit)), target: hit?.className?.toString().slice(0,120) }; });
                return { visibility: document.visibilityState, focused: document.hasFocus(),
                    viewport: [innerWidth, innerHeight], bounds: rect && [x,y,right-x,bottom-y], hits,
                    moving: Boolean(slot?.closest('.hx-pane[data-panim], .hx-pane[data-resizing]')),
                    modals: [...document.querySelectorAll('[aria-modal=true], dialog[open]')].filter(el => el.getClientRects().length).length };
            })()",
        );
        format!("{error} (hosted browser slot: {geometry:?})")
    })?;
    println!("Desktop journey: hosted web opened a visible native CEF pane");

    let (machine, device) = check_notch_question(&chat, &hub, workspace_id, id)?;
    evaluate(&chat, "window.__desktopJourneyChatDocument = true")?;
    evaluate(&browser, "window.__desktopJourneyBrowserDocument = true")?;
    check_notch_file(&chat, workspace_id, &machine, &device, id)?;
    when(
        &chat,
        "the chat document and its browser stay mounted after notch drop",
        15,
        "window.__desktopJourneyChatDocument === true && Boolean(document.querySelector('.hx-native-browser'))",
    )?;
    when(
        &browser,
        "the native browser document survives reopening the current chat",
        15,
        "window.__desktopJourneyBrowserDocument === true && document.title === 'Desktop journey site'",
    )?;
    wait("native browser stays visible after reopening the current chat", 15, || {
        let state = app.state::<crate::desktop::DesktopState>();
        let desktop = state.lock().unwrap();
        let visible = desktop
            .windows
            .get(&workspace_id)
            .and_then(|shell| shell.browser_pane())
            .is_some_and(|pane| pane.browser_is_visible());
        Ok(visible.then_some(()))
    })?;
    println!("Desktop journey: reopening the current chat kept its native browser after notch drop");

    evaluate(
        &chat,
        r"(() => {
            const key = 'hx-notify';
            const oldValue = localStorage.getItem(key);
            const newValue = JSON.stringify({...JSON.parse(oldValue || '{}'), system: true});
            localStorage.setItem(key, newValue);
            window.dispatchEvent(new StorageEvent('storage', {key, oldValue, newValue, storageArea: localStorage}));
            return true;
        })()",
    )?;
    when(
        &chat,
        "the live chat is free of the answered question and uploaded draft",
        20,
        r"Boolean(document.querySelector('.hx-stage .hx-composer__input')) &&
            !document.querySelector('.hx-stage .hx-ask[data-state=open], .hx-stage .hx-attach')",
    )?;
    let prompt = "Desktop journey notification long";
    let quoted = serde_json::to_string(prompt)?;
    *NOTIFICATION.lock().unwrap() = None;
    send_prompt(&chat, prompt)?;
    when(
        &chat,
        "the runtime accepted the notification test message",
        20,
        &format!(
            "Array.from(document.querySelectorAll('.hx-stage .hx-msg-user[data-send=sent]')).some(message => message.textContent.includes({quoted}))"
        ),
    )
    .map_err(|error| {
        let state = evaluate(
            &chat,
            r"({draftLength: document.querySelector('.hx-stage .hx-composer__input')?.value.length,
                sends: Array.from(document.querySelectorAll('.hx-stage .hx-msg-user[data-send]')).map(message => message.dataset.send).slice(-8),
                toast: document.querySelector('.hx-toast__text')?.textContent?.trim()})",
        );
        format!("{error} (notification test send: {state:?})")
    })?;
    let window = ui.window();
    window.hide()?;
    wait("background notification state", 10, || {
        Ok((!window.is_focused()?).then_some(()))
    })?;
    let reply = serde_json::to_string(&format!("Fake agent reply: {prompt}"))?;
    when(
        &chat,
        "the notification test reply arrived while the chat was in the background",
        45,
        &format!("document.body.innerText.includes({reply})"),
    )?;
    println!("Desktop journey: the notification test reply arrived in the background chat");
    let delivery = wait(
        "native notification from the background chat reply",
        80,
        || {
            let notification = NOTIFICATION.lock().unwrap();
            Ok(notification.as_ref().and_then(|(found, shown)| {
                (found == id).then_some(if *shown { "accepted" } else { "suppressed" })
            }))
        },
    )?;
    println!("Desktop journey: native notification request received from the background chat");
    Ok(json!({
        "workspaceId": workspace_id.to_string(),
        "conversationId": id,
        "onboarding": true,
        "chat": true,
        "clipboard": clipboard,
        "voice": with_voice,
        "browser": true,
        "browserSurvivesAttachment": true,
        "externalPage": external_origin,
        "notificationRequest": delivery,
        "workspaceSwitch": workspace_switch,
    }))
}
